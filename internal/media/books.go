package media

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	maxEPUBSize   = 256 << 20
	maxCoverSize  = 16 << 20
	maxXMLSize    = 2 << 20
	thumbMaxDim   = 384
	maxImageDim   = 16384
	maxImagePixel = 64_000_000
)

func pdfThumbnail(ctx context.Context, file *os.File) ([]byte, error) {
	if file == nil {
		return nil, errMedia
	}
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, errMedia
	}
	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-subCtx.Done():
		return nil, subCtx.Err()
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errMedia
	}
	input, err := os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
	runtime.KeepAlive(file)
	if err != nil {
		return nil, errMedia
	}
	defer input.Close()

	cmd := exec.CommandContext(subCtx, tool, "-png", "-f", "1", "-l", "1", "-scale-to", strconv.Itoa(thumbMaxDim), "-singlefile")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = input
	out := &output{limit: 1 << 20, cancel: cancel}
	cmd.Stdout = out
	err = cmd.Run()
	if out.overflow {
		return nil, errMedia
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if subCtx.Err() != nil {
		return nil, subCtx.Err()
	}
	if err != nil || out.buf.Len() == 0 {
		return nil, errMedia
	}
	return out.buf.Bytes(), nil
}

func epubThumbnail(ctx context.Context, file *os.File) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if file == nil {
		return nil, errMedia
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxEPUBSize {
		return nil, errMedia
	}
	z, err := zip.NewReader(file, st.Size())
	if err != nil || len(z.File) > 10000 {
		return nil, errMedia
	}
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		files[path.Clean(strings.TrimPrefix(f.Name, "/"))] = f
	}
	containerRaw, err := readZipFile(files["META-INF/container.xml"], maxXMLSize)
	if err != nil {
		return nil, errMedia
	}
	var container struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if xml.Unmarshal(containerRaw, &container) != nil || len(container.Rootfiles) == 0 {
		return nil, errMedia
	}
	opfPath := path.Clean(strings.TrimPrefix(container.Rootfiles[0].FullPath, "/"))
	opfRaw, err := readZipFile(files[opfPath], maxXMLSize)
	if err != nil {
		return nil, errMedia
	}
	coverHref := findEPUBCoverHref(opfRaw)
	if coverHref == "" {
		return nil, errMedia
	}
	coverPath := path.Clean(path.Join(path.Dir(opfPath), coverHref))
	coverRaw, err := readZipFile(files[coverPath], maxCoverSize)
	if err != nil {
		return nil, errMedia
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(coverRaw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageDim || cfg.Height > maxImageDim || int64(cfg.Width)*int64(cfg.Height) > maxImagePixel {
		return nil, errMedia
	}
	img, _, err := image.Decode(bytes.NewReader(coverRaw))
	if err != nil {
		return nil, errMedia
	}
	scaled := scaleImage(img, thumbMaxDim)
	var out bytes.Buffer
	if err := png.Encode(&out, scaled); err != nil {
		return nil, errMedia
	}
	if out.Len() > 1<<20 {
		return nil, errMedia
	}
	return out.Bytes(), nil
}

func readZipFile(f *zip.File, limit int64) ([]byte, error) {
	if f == nil || f.Flags&1 != 0 || f.UncompressedSize64 > uint64(limit) {
		return nil, errMedia
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errMedia
	}
	return data, nil
}

func findEPUBCoverHref(opfRaw []byte) string {
	var pkg struct {
		Metadata struct {
			Meta []struct {
				Name    string `xml:"name,attr"`
				Content string `xml:"content,attr"`
			} `xml:"meta"`
		} `xml:"metadata"`
		Manifest struct {
			Items []struct {
				ID         string `xml:"id,attr"`
				Href       string `xml:"href,attr"`
				MediaType  string `xml:"media-type,attr"`
				Properties string `xml:"properties,attr"`
			} `xml:"item"`
		} `xml:"manifest"`
	}
	if xml.Unmarshal(opfRaw, &pkg) != nil {
		return ""
	}
	// EPUB 3: manifest item with properties="cover-image"
	for _, item := range pkg.Manifest.Items {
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
	for _, m := range pkg.Metadata.Meta {
		if strings.EqualFold(m.Name, "cover") && m.Content != "" {
			coverID = m.Content
			break
		}
	}
	if coverID != "" {
		for _, item := range pkg.Manifest.Items {
			if item.ID == coverID && strings.HasPrefix(item.MediaType, "image/") {
				return item.Href
			}
		}
	}
	// Fallback: image item with "cover" in ID or href
	for _, item := range pkg.Manifest.Items {
		if strings.HasPrefix(item.MediaType, "image/") &&
			(strings.Contains(strings.ToLower(item.ID), "cover") || strings.Contains(strings.ToLower(item.Href), "cover")) {
			return item.Href
		}
	}
	return ""
}

func scaleImage(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	if w <= maxDim && h <= maxDim {
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
		return dst
	}
	nw, nh := maxDim, maxDim
	if w >= h {
		nh = max(1, h*maxDim/w)
	} else {
		nw = max(1, w*maxDim/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		sy := b.Min.Y + y*h/nh
		for x := range nw {
			sx := b.Min.X + x*w/nw
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}
