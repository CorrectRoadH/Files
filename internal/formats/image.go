package formats

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type RenderedImage struct {
	Name    string `json:"name,omitempty"`
	Index   int    `json:"index,omitempty"`
	Total   int    `json:"total,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Mime    string `json:"mime"`
	DataURL string `json:"dataUrl"`
}

const (
	maxDataURLDecodedBytes = 4 << 20 // 4 MiB
	defaultMaxDim          = 1800
	minMaxDim              = 64
	maxMaxDim              = 2400
	thumbThreshold         = 384
	maxDecodeDim           = 16384
	maxDecodePixels        = 64_000_000
	jpegQuality            = 86
	webpThumbPassthrough   = 256 << 10 // 256 KiB
)

var (
	errInvalidDataURL  = errors.New("invalid image data URL")
	errUnsupportedImg  = errors.New("unsupported or invalid image data")
	errImageTooLarge   = errors.New("image exceeds size limits")
	externalToolSlots  = make(chan struct{}, 4)
)

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
	cancel   context.CancelFunc
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.overflow = true
		if b.cancel != nil {
			b.cancel()
		}
		return 0, errImageTooLarge
	}
	return b.buf.Write(p)
}

func clampMaxDim(maxDim int) int {
	if maxDim <= 0 {
		return defaultMaxDim
	}
	if maxDim < minMaxDim {
		return minMaxDim
	}
	if maxDim > maxMaxDim {
		return maxMaxDim
	}
	return maxDim
}

// DecodeDataURL validates and decodes a base64 image data URL.
// It accepts only PNG, JPEG, WebP, and GIF payloads up to 4 MiB and verifies
// that the decoded magic bytes match the declared MIME type.
func DecodeDataURL(dataURL string) (mimeType string, raw []byte, err error) {
	var payload string
	switch {
	case strings.HasPrefix(dataURL, "data:image/png;base64,"):
		mimeType = "image/png"
		payload = dataURL[len("data:image/png;base64,"):]
	case strings.HasPrefix(dataURL, "data:image/jpeg;base64,"):
		mimeType = "image/jpeg"
		payload = dataURL[len("data:image/jpeg;base64,"):]
	case strings.HasPrefix(dataURL, "data:image/webp;base64,"):
		mimeType = "image/webp"
		payload = dataURL[len("data:image/webp;base64,"):]
	case strings.HasPrefix(dataURL, "data:image/gif;base64,"):
		mimeType = "image/gif"
		payload = dataURL[len("data:image/gif;base64,"):]
	default:
		return "", nil, errInvalidDataURL
	}

	if len(payload) == 0 {
		return "", nil, errInvalidDataURL
	}
	if base64.StdEncoding.DecodedLen(len(payload)) > maxDataURLDecodedBytes+4 {
		return "", nil, errImageTooLarge
	}

	raw, err = base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", errInvalidDataURL, err)
	}
	if len(raw) == 0 {
		return "", nil, errInvalidDataURL
	}
	if len(raw) > maxDataURLDecodedBytes {
		return "", nil, errImageTooLarge
	}

	if !matchesImageMagic(mimeType, raw) {
		return "", nil, fmt.Errorf("%w: magic bytes do not match %s", errInvalidDataURL, mimeType)
	}
	return mimeType, raw, nil
}

func matchesImageMagic(mimeType string, raw []byte) bool {
	switch mimeType {
	case "image/png":
		return len(raw) >= 8 && bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	case "image/jpeg":
		return len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF
	case "image/webp":
		return len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WEBP"))
	case "image/gif":
		return len(raw) >= 6 && (bytes.Equal(raw[:6], []byte("GIF87a")) || bytes.Equal(raw[:6], []byte("GIF89a")))
	default:
		return false
	}
}

func detectImageMime(raw []byte) string {
	switch {
	case matchesImageMagic("image/png", raw):
		return "image/png"
	case matchesImageMagic("image/jpeg", raw):
		return "image/jpeg"
	case matchesImageMagic("image/webp", raw):
		return "image/webp"
	case matchesImageMagic("image/gif", raw):
		return "image/gif"
	case len(raw) >= 2 && raw[0] == 'B' && raw[1] == 'M':
		return "image/bmp"
	case len(raw) >= 12 && bytes.Equal(raw[4:8], []byte("ftyp")) && (bytes.Contains(raw[8:min(len(raw), 32)], []byte("avif")) || bytes.Contains(raw[8:min(len(raw), 32)], []byte("avis"))):
		return "image/avif"
	default:
		return ""
	}
}

// downsample scales img down so its longest edge is at most maxDim (clamped to [64, 2400],
// defaulting to 1800 when <= 0). It never upscales. Uses area averaging in premultiplied
// RGBA space to preserve crisp detail and avoid alpha fringes.
func downsample(img image.Image, maxDim int) image.Image {
	if img == nil {
		return nil
	}
	maxDim = clampMaxDim(maxDim)
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxDim && h <= maxDim) {
		return img
	}

	nw, nh := maxDim, maxDim
	if w >= h {
		nh = max(1, (h*maxDim+w/2)/w)
	} else {
		nw = max(1, (w*maxDim+h/2)/h)
	}

	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	scaleX := float64(w) / float64(nw)
	scaleY := float64(h) / float64(nh)
	opaque := !hasTransparency(img)

	switch src := img.(type) {
	case *image.RGBA:
		areaDownsample(dst, w, h, nw, nh, scaleX, scaleY, opaque, func(sx, sy int) (float64, float64, float64, float64) {
			off := src.PixOffset(b.Min.X+sx, b.Min.Y+sy)
			return float64(src.Pix[off]), float64(src.Pix[off+1]), float64(src.Pix[off+2]), float64(src.Pix[off+3])
		})
	case *image.NRGBA:
		areaDownsample(dst, w, h, nw, nh, scaleX, scaleY, opaque, func(sx, sy int) (float64, float64, float64, float64) {
			off := src.PixOffset(b.Min.X+sx, b.Min.Y+sy)
			a := float64(src.Pix[off+3])
			af := a / 255.0
			return float64(src.Pix[off]) * af, float64(src.Pix[off+1]) * af, float64(src.Pix[off+2]) * af, a
		})
	case *image.YCbCr:
		areaDownsample(dst, w, h, nw, nh, scaleX, scaleY, true, func(sx, sy int) (float64, float64, float64, float64) {
			yi := src.YOffset(b.Min.X+sx, b.Min.Y+sy)
			ci := src.COffset(b.Min.X+sx, b.Min.Y+sy)
			r, g, bl := color.YCbCrToRGB(src.Y[yi], src.Cb[ci], src.Cr[ci])
			return float64(r), float64(g), float64(bl), 255.0
		})
	case *image.Gray:
		areaDownsample(dst, w, h, nw, nh, scaleX, scaleY, true, func(sx, sy int) (float64, float64, float64, float64) {
			v := float64(src.GrayAt(b.Min.X+sx, b.Min.Y+sy).Y)
			return v, v, v, 255.0
		})
	default:
		areaDownsample(dst, w, h, nw, nh, scaleX, scaleY, opaque, func(sx, sy int) (float64, float64, float64, float64) {
			r, g, bl, a := img.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
			return float64(r >> 8), float64(g >> 8), float64(bl >> 8), float64(a >> 8)
		})
	}
	return dst
}

func areaDownsample(
	dst *image.RGBA,
	w, h, nw, nh int,
	scaleX, scaleY float64,
	opaque bool,
	sample func(sx, sy int) (float64, float64, float64, float64),
) {
	for dy := 0; dy < nh; dy++ {
		sy0 := float64(dy) * scaleY
		sy1 := float64(dy+1) * scaleY
		iy0 := int(math.Floor(sy0))
		iy1 := int(math.Ceil(sy1)) - 1
		if iy0 < 0 {
			iy0 = 0
		}
		if iy1 >= h {
			iy1 = h - 1
		}

		rowOff := dy * dst.Stride
		for dx := 0; dx < nw; dx++ {
			sx0 := float64(dx) * scaleX
			sx1 := float64(dx+1) * scaleX
			ix0 := int(math.Floor(sx0))
			ix1 := int(math.Ceil(sx1)) - 1
			if ix0 < 0 {
				ix0 = 0
			}
			if ix1 >= w {
				ix1 = w - 1
			}

			var sumR, sumG, sumB, sumA, sumW float64
			for iy := iy0; iy <= iy1; iy++ {
				wy := math.Min(sy1, float64(iy+1)) - math.Max(sy0, float64(iy))
				if wy <= 0 {
					continue
				}
				for ix := ix0; ix <= ix1; ix++ {
					wx := math.Min(sx1, float64(ix+1)) - math.Max(sx0, float64(ix))
					if wx <= 0 {
						continue
					}
					wt := wx * wy
					r, g, bl, a := sample(ix, iy)
					sumR += r * wt
					sumG += g * wt
					sumB += bl * wt
					if !opaque {
						sumA += a * wt
					}
					sumW += wt
				}
			}
			off := rowOff + dx*4
			if sumW > 0 {
				inv := 1.0 / sumW
				dst.Pix[off] = clampByte(sumR * inv)
				dst.Pix[off+1] = clampByte(sumG * inv)
				dst.Pix[off+2] = clampByte(sumB * inv)
				if opaque {
					dst.Pix[off+3] = 255
				} else {
					a := clampByte(sumA * inv)
					// Preserve premultiplied RGBA invariant: r,g,b <= a.
					if dst.Pix[off] > a {
						dst.Pix[off] = a
					}
					if dst.Pix[off+1] > a {
						dst.Pix[off+1] = a
					}
					if dst.Pix[off+2] > a {
						dst.Pix[off+2] = a
					}
					dst.Pix[off+3] = a
				}
			}
		}
	}
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func hasTransparency(img image.Image) bool {
	if img == nil {
		return false
	}
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return !o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0xffff {
				return true
			}
		}
	}
	return false
}

// encodeDataURL encodes img as PNG (when transparent, small, or !preferJPEG) or JPEG
// (quality 86 when opaque and large). Ensures the encoded payload stays within 4 MiB.
func encodeDataURL(img image.Image, preferJPEG bool) (mimeType, dataURL string, width, height int, err error) {
	if img == nil {
		return "", "", 0, 0, errUnsupportedImg
	}
	b := img.Bounds()
	width, height = b.Dx(), b.Dy()
	if width <= 0 || height <= 0 {
		return "", "", 0, 0, errUnsupportedImg
	}

	transparent := hasTransparency(img)
	useJPEG := preferJPEG && !transparent && width*height > 128*128

	var buf bytes.Buffer
	if useJPEG {
		mimeType = "image/jpeg"
		if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return "", "", 0, 0, err
		}
		if buf.Len() > maxDataURLDecodedBytes {
			for _, q := range []int{75, 65, 55} {
				buf.Reset()
				if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
					return "", "", 0, 0, err
				}
				if buf.Len() <= maxDataURLDecodedBytes {
					break
				}
			}
		}
	} else {
		mimeType = "image/png"
		if err = png.Encode(&buf, img); err != nil {
			return "", "", 0, 0, err
		}
		if buf.Len() > maxDataURLDecodedBytes {
			buf.Reset()
			enc := png.Encoder{CompressionLevel: png.BestCompression}
			if err = enc.Encode(&buf, img); err != nil {
				return "", "", 0, 0, err
			}
		}
		if buf.Len() > maxDataURLDecodedBytes && !transparent {
			buf.Reset()
			mimeType = "image/jpeg"
			if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality}); err != nil {
				return "", "", 0, 0, err
			}
		}
	}

	if buf.Len() > maxDataURLDecodedBytes {
		return "", "", 0, 0, errImageTooLarge
	}

	dataURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	return mimeType, dataURL, width, height, nil
}

func normalizeImageBytes(raw []byte, maxDim int) (mimeType, dataURL string, width, height int, err error) {
	return normalizeImageBytesCtx(context.Background(), raw, maxDim)
}

func normalizeImageBytesCtx(ctx context.Context, raw []byte, maxDim int) (mimeType, dataURL string, width, height int, err error) {
	if len(raw) == 0 {
		return "", "", 0, 0, errUnsupportedImg
	}
	maxDim = clampMaxDim(maxDim)
	detected := detectImageMime(raw)

	switch detected {
	case "image/webp":
		w, h := parseWebPDimensions(raw)
		if maxDim > thumbThreshold && len(raw) <= maxDataURLDecodedBytes {
			dataURL = "data:image/webp;base64," + base64.StdEncoding.EncodeToString(raw)
			return "image/webp", dataURL, w, h, nil
		}
		if scaled, err := transcodeWithFFmpeg(ctx, raw, "webp_pipe", maxDim); err == nil {
			img, _, decErr := image.Decode(bytes.NewReader(scaled))
			if decErr == nil {
				return encodeDataURL(downsample(img, maxDim), true)
			}
		}
		if len(raw) <= webpThumbPassthrough {
			dataURL = "data:image/webp;base64," + base64.StdEncoding.EncodeToString(raw)
			return "image/webp", dataURL, w, h, nil
		}
		return "", "", 0, 0, errUnsupportedImg

	case "image/jpeg", "image/png", "image/gif":
		cfg, formatName, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			return "", "", 0, 0, fmt.Errorf("%w: %v", errUnsupportedImg, err)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxDecodeDim || cfg.Height > maxDecodeDim || int64(cfg.Width)*int64(cfg.Height) > maxDecodePixels {
			return "", "", 0, 0, errImageTooLarge
		}

		// Passthrough when already within bounds, not a thumbnail request, and <= 4 MiB.
		if maxDim > thumbThreshold && cfg.Width <= maxDim && cfg.Height <= maxDim && len(raw) <= maxDataURLDecodedBytes {
			dataURL = "data:" + detected + ";base64," + base64.StdEncoding.EncodeToString(raw)
			return detected, dataURL, cfg.Width, cfg.Height, nil
		}

		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return "", "", 0, 0, fmt.Errorf("%w: %v", errUnsupportedImg, err)
		}
		scaled := downsample(img, maxDim)
		preferJPEG := formatName == "jpeg" || maxDim <= thumbThreshold
		return encodeDataURL(scaled, preferJPEG)

	case "image/bmp":
		if scaled, err := transcodeWithFFmpeg(ctx, raw, "bmp_pipe", maxDim); err == nil {
			img, _, decErr := image.Decode(bytes.NewReader(scaled))
			if decErr == nil {
				return encodeDataURL(downsample(img, maxDim), true)
			}
		}
		return "", "", 0, 0, errUnsupportedImg

	case "image/avif":
		if scaled, err := transcodeWithFFmpeg(ctx, raw, "mov", maxDim); err == nil {
			img, _, decErr := image.Decode(bytes.NewReader(scaled))
			if decErr == nil {
				return encodeDataURL(downsample(img, maxDim), true)
			}
		}
		return "", "", 0, 0, errUnsupportedImg

	default:
		return "", "", 0, 0, errUnsupportedImg
	}
}

// parseWebPDimensions parses width and height from VP8, VP8L, or VP8X WebP containers.
func parseWebPDimensions(raw []byte) (int, int) {
	if len(raw) < 20 || !bytes.Equal(raw[:4], []byte("RIFF")) || !bytes.Equal(raw[8:12], []byte("WEBP")) {
		return 0, 0
	}
	chunk := string(raw[12:16])
	switch chunk {
	case "VP8 ":
		// Chunk payload starts at 20. Keyframe has 3-byte frame tag, then 0x9d 0x01 0x2a, then width/height LE16.
		if len(raw) >= 30 && raw[23] == 0x9d && raw[24] == 0x01 && raw[25] == 0x2a {
			w := int(binary.LittleEndian.Uint16(raw[26:28]) & 0x3FFF)
			h := int(binary.LittleEndian.Uint16(raw[28:30]) & 0x3FFF)
			return w, h
		}
	case "VP8L":
		// Chunk payload starts at 20: signature byte 0x2f, then 4 bytes packed 14-bit width-1 / height-1.
		if len(raw) >= 25 && raw[20] == 0x2f {
			bits := binary.LittleEndian.Uint32(raw[21:25])
			w := int(bits&0x3FFF) + 1
			h := int((bits>>14)&0x3FFF) + 1
			return w, h
		}
	case "VP8X":
		// Chunk payload starts at 20: 4 bytes flags, 3 bytes canvas width-1, 3 bytes canvas height-1.
		if len(raw) >= 30 {
			w := (int(raw[24]) | int(raw[25])<<8 | int(raw[26])<<16) + 1
			h := (int(raw[27]) | int(raw[28])<<8 | int(raw[29])<<16) + 1
			return w, h
		}
	}
	return 0, 0
}

func transcodeWithFFmpeg(ctx context.Context, raw []byte, demuxer string, maxDim int) ([]byte, error) {
	tool, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	subCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	select {
	case externalToolSlots <- struct{}{}:
		defer func() { <-externalToolSlots }()
	case <-subCtx.Done():
		return nil, subCtx.Err()
	}

	dim := strconv.Itoa(clampMaxDim(maxDim))
	vf := "scale=w='min(" + dim + ",iw)':h='min(" + dim + ",ih)':force_original_aspect_ratio=decrease"
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-f", demuxer, "-i", "pipe:0",
		"-frames:v", "1",
		"-vf", vf,
		"-f", "image2pipe", "-vcodec", "png", "pipe:1",
	}
	cmd := exec.CommandContext(subCtx, tool, args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(raw)
	out := &limitedBuffer{limit: 8 << 20, cancel: cancel}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.overflow || out.buf.Len() == 0 {
		return nil, errUnsupportedImg
	}
	return out.buf.Bytes(), nil
}
