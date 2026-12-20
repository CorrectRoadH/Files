// Package epub safely parses EPUB container metadata, cover images, and plain
// text chapters with strict size and path-traversal bounds.
package epub

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
)

const (
	MaxEPUBSize  = 256 << 20
	MaxXMLSize   = 2 << 20
	MaxCoverSize = 16 << 20
	maxZipFiles  = 10000
)

var ErrInvalid = errors.New("invalid epub")

// Chapter contains extracted plain-text content and metadata for one spine item.
type Chapter struct {
	BookTitle string
	Index     int
	Total     int
	Text      string
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type opfMeta struct {
	Name    string `xml:"name,attr"`
	Content string `xml:"content,attr"`
}

type opfItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

type opfSpineRef struct {
	Ref string `xml:"idref,attr"`
}

type opfPackage struct {
	Title    string        `xml:"metadata>title"`
	Meta     []opfMeta     `xml:"metadata>meta"`
	Manifest []opfItem     `xml:"manifest>item"`
	Spine    []opfSpineRef `xml:"spine>itemref"`
}

type book struct {
	opfDir string
	files  map[string]*zip.File
	pkg    opfPackage
}

func openBook(ctx context.Context, file *os.File, size int64) (*book, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil || size < 1 || size > MaxEPUBSize {
		return nil, ErrInvalid
	}
	z, err := zip.NewReader(file, size)
	if err != nil || len(z.File) > maxZipFiles {
		return nil, ErrInvalid
	}
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		if !f.Mode().IsRegular() || f.Flags&1 != 0 {
			continue
		}
		name := f.Name
		if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
			continue
		}
		cleaned := path.Clean(name)
		if cleaned != name || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			continue
		}
		if _, exists := files[cleaned]; !exists {
			files[cleaned] = f
		}
	}

	b := &book{files: files}
	containerRaw, err := b.readMember(ctx, "META-INF/container.xml", MaxXMLSize)
	if err != nil {
		return nil, err
	}
	var container struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if xml.Unmarshal(containerRaw, &container) != nil || len(container.Rootfiles) == 0 {
		return nil, ErrInvalid
	}
	opfPath := container.Rootfiles[0].FullPath
	if !safeArchivePath(opfPath) {
		return nil, ErrInvalid
	}
	opfRaw, err := b.readMember(ctx, opfPath, MaxXMLSize)
	if err != nil {
		return nil, err
	}
	if xml.Unmarshal(opfRaw, &b.pkg) != nil {
		return nil, ErrInvalid
	}
	b.opfDir = path.Dir(opfPath)
	return b, nil
}

func safeArchivePath(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	cleaned := path.Clean(name)
	return cleaned == name && cleaned != "." && cleaned != ".." && !strings.HasPrefix(cleaned, "../")
}

func resolveRelativePath(baseDir, href string) (string, error) {
	if href == "" {
		return "", ErrInvalid
	}
	ref, err := url.Parse(href)
	if err != nil || ref.IsAbs() || ref.Host != "" || ref.Path == "" || strings.HasPrefix(ref.Path, "/") || strings.Contains(ref.Path, "\\") {
		return "", ErrInvalid
	}
	joined := path.Clean(path.Join(baseDir, ref.Path))
	if !safeArchivePath(joined) {
		return "", ErrInvalid
	}
	return joined, nil
}

func (b *book) readMember(ctx context.Context, name string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !safeArchivePath(name) {
		return nil, ErrInvalid
	}
	f := b.files[name]
	if f == nil || !f.Mode().IsRegular() || f.Flags&1 != 0 || f.UncompressedSize64 > uint64(limit) {
		return nil, ErrInvalid
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(ctxReader{ctx: ctx, r: r}, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrInvalid
	}
	return data, nil
}

// ReadBookCover locates and returns the raw cover image bytes from an EPUB file.
func ReadBookCover(ctx context.Context, file *os.File) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, ErrInvalid
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > MaxEPUBSize {
		return nil, ErrInvalid
	}
	b, err := openBook(ctx, file, st.Size())
	if err != nil {
		return nil, err
	}
	coverHref := findCoverHref(b.pkg)
	if coverHref == "" {
		return nil, ErrInvalid
	}
	coverPath, err := resolveRelativePath(b.opfDir, coverHref)
	if err != nil {
		return nil, err
	}
	return b.readMember(ctx, coverPath, MaxCoverSize)
}

func findCoverHref(pkg opfPackage) string {
	// EPUB 3: manifest item with properties="cover-image"
	for _, item := range pkg.Manifest {
		if strings.HasPrefix(item.MediaType, "image/") {
			for _, prop := range strings.Fields(item.Properties) {
				if prop == "cover-image" {
					return item.Href
				}
			}
		}
	}
	// EPUB 2: <meta name="cover" content="cover-id" />
	var coverID string
	for _, m := range pkg.Meta {
		if strings.EqualFold(m.Name, "cover") && m.Content != "" {
			coverID = m.Content
			break
		}
	}
	if coverID != "" {
		for _, item := range pkg.Manifest {
			if item.ID == coverID && strings.HasPrefix(item.MediaType, "image/") {
				return item.Href
			}
		}
	}
	// Fallback: image item with "cover" in ID or href
	for _, item := range pkg.Manifest {
		if strings.HasPrefix(item.MediaType, "image/") &&
			(strings.Contains(strings.ToLower(item.ID), "cover") || strings.Contains(strings.ToLower(item.Href), "cover")) {
			return item.Href
		}
	}
	return ""
}

// ReadChapterText extracts plain text for the 0-based spine chapter index.
// Scripts, stylesheets, and document heads are stripped so no active content
// or remote resource references are returned.
func ReadChapterText(ctx context.Context, file *os.File, size int64, chapter int) (Chapter, error) {
	if err := ctx.Err(); err != nil {
		return Chapter{}, err
	}
	if file == nil || size < 1 || size > MaxEPUBSize || chapter < 0 {
		return Chapter{}, ErrInvalid
	}
	b, err := openBook(ctx, file, size)
	if err != nil {
		return Chapter{}, err
	}
	if chapter >= len(b.pkg.Spine) {
		return Chapter{}, ErrInvalid
	}
	href := ""
	refID := b.pkg.Spine[chapter].Ref
	for _, part := range b.pkg.Manifest {
		if part.ID == refID {
			href = part.Href
			break
		}
	}
	chapterPath, err := resolveRelativePath(b.opfDir, href)
	if err != nil {
		return Chapter{}, err
	}
	raw, err := b.readMember(ctx, chapterPath, MaxXMLSize)
	if err != nil {
		return Chapter{}, err
	}
	text, err := extractPlainText(raw)
	if err != nil {
		return Chapter{}, err
	}
	return Chapter{
		BookTitle: b.pkg.Title,
		Index:     chapter,
		Total:     len(b.pkg.Spine),
		Text:      text,
	}, nil
}

func extractPlainText(raw []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var body strings.Builder
	hidden := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", ErrInvalid
		}
		switch v := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(v.Name.Local)
			if hidden > 0 || name == "script" || name == "head" || name == "style" {
				hidden++
			}
		case xml.EndElement:
			if hidden > 0 {
				hidden--
			} else {
				name := strings.ToLower(v.Name.Local)
				if name == "p" || name == "br" || name == "div" || strings.HasPrefix(name, "h") {
					body.WriteString("\n")
				}
			}
		case xml.CharData:
			if hidden == 0 {
				body.Write(v)
			}
		}
	}
	return strings.TrimSpace(body.String()), nil
}
