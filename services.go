package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func (s *server) services(a account, req sdk.Request, data plugins.Data, progress report, revision string) plugins.Bridge {
	usedService := false
	return func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		group, _, _ := strings.Cut(method, ".")
		switch group {
		case "store", "collections", "secrets", "cache":
			return data.Call(ctx, method, args)
		case "jobs":
			var percent int
			var label string
			if len(args) != 2 || json.Unmarshal(args[0], &percent) != nil || json.Unmarshal(args[1], &label) != nil || len(label) > 512 || percent < 0 || percent > 100 {
				return nil, plugins.ErrInvalid
			}
			if progress != nil {
				progress(percent, label)
			}
			return nil, nil
		}
		var idx int
		if len(args) == 0 || json.Unmarshal(args[0], &idx) != nil || idx < 0 || idx >= len(req.Items) {
			return nil, plugins.ErrInvalid
		}
		item := req.Items[idx]
		if !a.allow(item.Path, "download") {
			return nil, plugins.ErrDenied
		}
		current, e := a.local.stat(item.Path)
		if e != nil || current.Version != item.Version {
			return nil, plugins.ErrStale
		}
		switch method {
		case "files.stat":
			return library.Stat(ctx, a.local.root, item.Path, true)
		case "files.list":
			if !item.Directory {
				return nil, plugins.ErrInvalid
			}
			return a.local.List(ctx, plugins.Input{Path: item.Path})
		case "files.archive":
			entries, e := library.Archive(ctx, a.local.root, item.Path)
			if e != nil {
				return nil, e
			}
			list := []plugins.Entry{}
			for _, entry := range entries {
				list = append(list, plugins.Entry{Name: entry.Name, Size: entry.Size, Directory: entry.Directory})
			}
			return list, nil
		case "services.request":
			if usedService || progress != nil || len(args) != 1 || req.Hook != "run" {
				return nil, plugins.ErrDenied
			}
			usedService = true
			return s.requestService(ctx, a, revision, item, req)
		}
		f, info, e := a.local.open(item.Path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		if info.Version != item.Version {
			return nil, plugins.ErrStale
		}
		switch method {
		case "files.hash":
			h := sha256.New()
			n, e := io.Copy(h, guardedReader{ctx, f})
			st, statErr := f.Stat()
			if e != nil || n != info.Size || statErr != nil || fileInfo(st).Version != item.Version {
				return nil, plugins.ErrStale
			}
			return hex.EncodeToString(h.Sum(nil)), nil
		case "files.text":
			if info.Size > 1<<20 {
				return nil, plugins.ErrInvalid
			}
			b, e := io.ReadAll(io.LimitReader(f, info.Size+1))
			if e != nil || !utf8.Valid(b) || int64(len(b)) != info.Size {
				return nil, plugins.ErrInvalid
			}
			return string(b), nil
		case "files.ebook":
			var chapter int
			if len(args) > 1 && json.Unmarshal(args[1], &chapter) != nil {
				return nil, plugins.ErrInvalid
			}
			return ebook(ctx, f, info.Size, chapter)
		case "vault.inspect":
			if !strings.HasSuffix(strings.ToLower(item.Name), ".hc") || !validSecret(req.Input) {
				return nil, plugins.ErrInvalid
			}
			// Standard volume metadata only. One user-entered password is read on stdin.
			out, e := runFileTool(ctx, f, "cryptsetup", req.Input, 16384, "tcryptDump", "--veracrypt", "--tries=1", "/proc/self/fd/3")
			if e != nil {
				return nil, e
			}
			var text []string
			for _, line := range strings.Split(string(out), "\n") {
				key, _, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				switch strings.TrimSpace(key) {
				case "Version", "Driver req.", "Sector size", "MK bits", "Cipher chain", "Cipher mode", "PBKDF2 hash":
					text = append(text, strings.TrimSpace(line))
				}
			}
			if len(text) == 0 {
				return "已验证卷口令，未挂载。", nil
			}
			return strings.Join(text, "\n"), nil
		}
		return nil, plugins.ErrDenied
	}
}

func validSecret(secret string) bool {
	return secret != "" && len(secret) <= 1024 && !strings.ContainsAny(secret, "\x00\r\n")
}

type boundedWriter struct {
	buf    bytes.Buffer
	max    int
	cancel context.CancelFunc
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if len(p) > b.max-b.buf.Len() {
		b.cancel()
		return 0, plugins.ErrInvalid
	}
	return b.buf.Write(p)
}
func runFileTool(ctx context.Context, file *os.File, bin, password string, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=" + os.Getenv("PATH")}
	cmd.ExtraFiles = []*os.File{file}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(password + "\n")
	out := &boundedWriter{max: limit, cancel: cancel}
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	if e := cmd.Run(); e != nil {
		return nil, errors.New("工具执行失败")
	}
	return out.buf.Bytes(), ctx.Err()
}

// Parse only EPUB container metadata and the selected spine entry. Return
// plain text so a book cannot load scripts, stylesheets or remote resources.
func ebook(ctx context.Context, file *os.File, size int64, chapter int) (sdk.Result, error) {
	var result sdk.Result
	if size < 1 || size > 256<<20 || chapter < 0 {
		return result, plugins.ErrInvalid
	}
	z, e := zip.NewReader(file, size)
	if e != nil || len(z.File) > 10000 {
		return result, plugins.ErrInvalid
	}
	read := func(name string) ([]byte, error) {
		if ctx.Err() != nil || path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
			return nil, plugins.ErrInvalid
		}
		for _, entry := range z.File {
			if entry.Name != name {
				continue
			}
			if !entry.Mode().IsRegular() || entry.UncompressedSize64 > 2<<20 {
				return nil, plugins.ErrInvalid
			}
			r, e := entry.Open()
			if e != nil {
				return nil, e
			}
			defer r.Close()
			b, e := io.ReadAll(io.LimitReader(guardedReader{ctx, r}, (2<<20)+1))
			if len(b) > 2<<20 {
				return nil, plugins.ErrInvalid
			}
			return b, e
		}
		return nil, plugins.ErrInvalid
	}
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	b, e := read("META-INF/container.xml")
	if e != nil || xml.Unmarshal(b, &container) != nil || len(container.Root) == 0 {
		return result, plugins.ErrInvalid
	}
	pkg := container.Root[0].Path
	var doc struct {
		Title string `xml:"metadata>title"`
		Items []struct {
			ID   string `xml:"id,attr"`
			Href string `xml:"href,attr"`
		} `xml:"manifest>item"`
		Spine []struct {
			Ref string `xml:"idref,attr"`
		} `xml:"spine>itemref"`
	}
	b, e = read(pkg)
	if e != nil || xml.Unmarshal(b, &doc) != nil || chapter >= len(doc.Spine) {
		return result, plugins.ErrInvalid
	}
	href := ""
	for _, part := range doc.Items {
		if part.ID == doc.Spine[chapter].Ref {
			href = part.Href
			break
		}
	}
	ref, e := url.Parse(href)
	if href == "" || e != nil || ref.IsAbs() || ref.Host != "" || strings.HasPrefix(ref.Path, "/") {
		return result, plugins.ErrInvalid
	}
	b, e = read(path.Join(path.Dir(pkg), ref.Path))
	if e != nil {
		return result, e
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var body strings.Builder
	hidden := 0
	for {
		tok, e := dec.Token()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return result, plugins.ErrInvalid
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if hidden > 0 || v.Name.Local == "script" || v.Name.Local == "head" || v.Name.Local == "style" {
				hidden++
			}
		case xml.EndElement:
			if hidden > 0 {
				hidden--
			} else if v.Name.Local == "p" || v.Name.Local == "br" || v.Name.Local == "div" || strings.HasPrefix(v.Name.Local, "h") {
				body.WriteString("\n")
			}
		case xml.CharData:
			if hidden == 0 {
				body.Write(v)
			}
		}
	}
	result.Text = strings.TrimSpace(body.String())
	result.Title = doc.Title + " · " + strconv.Itoa(chapter+1) + " / " + strconv.Itoa(len(doc.Spine))
	if chapter > 0 {
		result.Choices = append(result.Choices, sdk.Choice{Label: "上一章", Value: strconv.Itoa(chapter - 1)})
	}
	if chapter+1 < len(doc.Spine) {
		result.Choices = append(result.Choices, sdk.Choice{Label: "下一章", Value: strconv.Itoa(chapter + 1)})
	}
	return result, nil
}
