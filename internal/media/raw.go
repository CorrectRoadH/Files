package media

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxRAWScan = 64 << 20

var rawExts = map[string]bool{
	".dng": true, ".cr2": true, ".cr3": true, ".nef": true, ".arw": true,
	".orf": true, ".rw2": true, ".raf": true, ".pef": true, ".srw": true,
}

func isRAW(name string) bool {
	return rawExts[strings.ToLower(filepath.Ext(name))]
}

// rawThumbnail extracts the largest valid embedded JPEG preview from a camera RAW container.
func rawThumbnail(ctx context.Context, file *os.File) ([]byte, error) {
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
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errMedia
	}
	scanSize := min(st.Size(), int64(maxRAWScan))
	buf := make([]byte, scanSize)
	n, err := file.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		return nil, errMedia
	}
	buf = buf[:n]

	type rawCandidate struct {
		off  int
		area int
	}
	var candidates []rawCandidate
	// Scan for JPEG SOI markers (0xFF 0xD8 0xFF) via DecodeConfig first so tiny
	// EXIF thumbnails are never decoded when a larger embedded preview exists.
	for i := 0; i+3 < len(buf); i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if buf[i] != 0xFF || buf[i+1] != 0xD8 || buf[i+2] != 0xFF {
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(buf[i:]))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageDim || cfg.Height > maxImageDim || int64(cfg.Width)*int64(cfg.Height) > maxImagePixel {
			continue
		}
		candidates = append(candidates, rawCandidate{off: i, area: cfg.Width * cfg.Height})
		// A preview >= 1024px wide is already plenty for a 384px thumbnail.
		if cfg.Width >= 1024 || cfg.Height >= 1024 {
			break
		}
	}
	slices.SortFunc(candidates, func(a, b rawCandidate) int { return b.area - a.area })
	var best image.Image
	for _, c := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		img, err := jpeg.Decode(bytes.NewReader(buf[c.off:]))
		if err == nil {
			best = img
			break
		}
	}
	if best == nil {
		return nil, errMedia
	}
	scaled := scaleImage(best, thumbMaxDim)
	var out bytes.Buffer
	if err := png.Encode(&out, scaled); err != nil || out.Len() > 1<<20 {
		return nil, errMedia
	}
	return out.Bytes(), nil
}
