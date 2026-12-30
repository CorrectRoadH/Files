package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"time"

	"github.com/CorrectRoadH/Files/internal/epub"
)

const (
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

func bookThumbnail(ctx context.Context, file *os.File, ext string) ([]byte, error) {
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
	var coverRaw []byte
	var err error
	switch ext {
	case ".epub":
		coverRaw, err = epub.ReadBookCover(ctx, file)
	case ".fb2":
		coverRaw, err = readFB2Cover(ctx, file)
	default:
		var st os.FileInfo
		st, err = file.Stat()
		if err == nil && !st.Mode().IsRegular() {
			err = errMedia
		}
		if err == nil {
			coverRaw, err = readMOBICover(ctx, file, st.Size())
		}
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, errMedia
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validCoverConfig(coverRaw) {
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

func validCoverConfig(raw []byte) bool {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width <= maxImageDim &&
		cfg.Height <= maxImageDim && int64(cfg.Width)*int64(cfg.Height) <= maxImagePixel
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
