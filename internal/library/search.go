package library

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Hit struct {
	Path      []string `json:"path"`
	Name      string   `json:"name"`
	Directory bool     `json:"directory"`
	Size      int64    `json:"size"`
	Snippet   string   `json:"snippet"`
}

const (
	maxHits     = 500
	maxText     = 4 << 20
	maxDocument = 32 << 20
)

func Search(ctx context.Context, root *os.Root, dir []string, q string, content bool, allow func([]string) bool) ([]Hit, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || len(q) > 512 {
		return nil, errors.New("请输入有效的搜索词")
	}
	wildcard := strings.ContainsAny(q, "*?[")
	if wildcard {
		if _, err := path.Match(q, ""); err != nil {
			return nil, err
		}
	}
	if !valid(dir) {
		return nil, errUnsafe
	}
	if allow == nil {
		allow = func([]string) bool { return true }
	}
	for i := 0; i <= len(dir); i++ {
		if !allow(dir[:i]) {
			return nil, os.ErrPermission
		}
	}
	if !content {
		if hits, ok, err := defaultSearchIndex.search(ctx, root, dir, q, wildcard, allow); err != nil {
			return nil, err
		} else if ok {
			return hits, nil
		}
	}
	f, err := open(ctx, root, dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	hits := []Hit{}
	full := errors.New("result limit")
	remaining := 100000
	budget := int64(256 << 20)
	// Tiny PDFs must not cause unbounded subprocess creation.
	pdfsLeft := 64
	err = walk(ctx, f, dir, &remaining, allow, func(p []string, file *os.File, info os.FileInfo) error {
		name := strings.ToLower(info.Name())
		match := strings.Contains(name, q)
		if wildcard {
			match, _ = path.Match(q, name)
		}
		var snippet string
		if content && !info.IsDir() && info.Size() > 0 && budget > 0 {
			var text string
			if strings.EqualFold(path.Ext(info.Name()), ".pdf") {
				if pdfsLeft > 0 && info.Size() <= maxDocument && info.Size() <= budget {
					pdfsLeft--
					budget -= info.Size()
					text = pdfText(ctx, file)
					budget -= int64(len(text))
				}
			} else {
				text = documentText(ctx, file, info, &budget)
			}
			snippet = excerpt(text, q)
		}
		if match || snippet != "" {
			hits = append(hits, Hit{p, info.Name(), info.IsDir(), info.Size(), snippet})
			if len(hits) >= maxHits {
				return full
			}
		}
		return ctx.Err()
	})
	if err != nil && err != full {
		return nil, err
	}
	return hits, ctx.Err()
}

func excerpt(text, q string) string {
	lower := strings.ToLower(text)
	pos := strings.Index(lower, q)
	if pos < 0 {
		return ""
	}
	// Case folding can change the byte length. Slice the original by rune.
	start := utf8.RuneCountInString(lower[:pos])
	first := max(0, start-48)
	last := start + utf8.RuneCountInString(q) + 80
	var result strings.Builder
	i := 0
	for _, r := range text {
		if i >= last {
			break
		}
		if i >= first {
			result.WriteRune(r)
		}
		i++
	}
	return strings.Join(strings.Fields(result.String()), " ")
}

func documentText(ctx context.Context, f *os.File, info os.FileInfo, budget *int64) string {
	ext := strings.ToLower(path.Ext(info.Name()))
	switch ext {
	case ".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp":
		if info.Size() > maxDocument || info.Size() > *budget {
			return ""
		}
		*budget -= info.Size()
		z, err := readZip(ctx, f, info.Size(), false)
		if err != nil {
			return ""
		}
		var text strings.Builder
		left := min(int64(maxText), *budget)
		for _, part := range z.File {
			if ctx.Err() != nil || left <= 0 {
				break
			}
			if !part.Mode().IsRegular() || !officePart(part.Name) {
				continue
			}
			r, err := part.Open()
			if err != nil {
				continue
			}
			stream := &io.LimitedReader{R: checkedReader{ctx, r}, N: left}
			decodeText(xml.NewDecoder(stream), &text)
			r.Close()
			*budget -= left - stream.N
			left = stream.N
			text.WriteByte(' ')
		}
		return text.String()
	default:
		data, err := io.ReadAll(io.LimitReader(checkedReader{ctx, f}, min(int64(maxText), *budget)))
		*budget -= int64(len(data))
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return ""
		}
		return strings.ToValidUTF8(string(data), "�")
	}
}

func officePart(name string) bool {
	switch name {
	case "content.xml", "word/document.xml", "xl/sharedStrings.xml":
		return true
	}
	return strings.HasSuffix(name, ".xml") &&
		(strings.HasPrefix(name, "ppt/slides/slide") || strings.HasPrefix(name, "xl/worksheets/sheet"))
}

func decodeText(dec *xml.Decoder, b *strings.Builder) {
	for {
		tok, err := dec.RawToken()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			switch t.Name.Local {
			case "p", "br", "tab", "si", "c", "table-cell":
				b.WriteByte(' ')
			}
		}
	}
}

var findPDFToText = sync.OnceValues(func() (string, error) {
	return exec.LookPath("pdftotext")
})

func pdfText(ctx context.Context, f *os.File) string {
	tool, err := findPDFToText()
	if err != nil {
		return ""
	}
	subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(subCtx, tool, "-enc", "UTF-8", "-", "-")
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.Dir = "/"
	cmd.Stdin = f
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(stdout, maxText+1))
	truncated := len(data) > maxText
	if err != nil || truncated {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil || ctx.Err() != nil {
		return ""
	}
	if truncated {
		return strings.ToValidUTF8(string(data[:maxText]), "")
	}
	if waitErr != nil {
		return ""
	}
	return strings.ToValidUTF8(string(data), "")
}
