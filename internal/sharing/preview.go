package sharing

import (
	"bytes"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"unicode/utf8"
)

// Never serve original bytes inline. Only a partial UTF-8 excerpt or a
// downsampled PNG is available to viewers, regardless of file extension.
func preview(w http.ResponseWriter, f *os.File) {
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20+1))
	if err == nil {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && len(raw) <= 8<<20 && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= 8000000 {
			if src, _, err := image.Decode(bytes.NewReader(raw)); err == nil {
				scale := max(2, (max(cfg.Width, cfg.Height)+479)/480)
				dst := image.NewRGBA(image.Rect(0, 0, cfg.Width/scale, cfg.Height/scale))
				if !dst.Bounds().Empty() {
					for y := range dst.Bounds().Dy() {
						for x := range dst.Bounds().Dx() {
							dst.Set(x, y, src.At(x*scale, y*scale))
						}
					}
					w.Header().Set("Content-Type", "image/png")
					png.Encode(w, dst)
					return
				}
			}
		}
		sample := raw[:min(4096, len(raw))]
		if len(sample) < len(raw) {
			for len(sample) > 0 && !utf8.RuneStart(raw[len(sample)]) {
				sample = sample[:len(sample)-1]
			}
		}
		if utf8.Valid(sample) && !bytes.ContainsRune(sample, 0) {
			runes := []rune(string(sample))
			if len(runes) > 1 {
				respond(w, 200, object{"text": string(runes[:min(512, len(runes)/2)]) + "…"})
				return
			}
		}
	}
	fail(w, 415, "仅支持文本摘录和 JPEG、PNG 缩略图")
}
