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
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

type AdobeLayer struct {
	Name      string `json:"name"`
	Visible   bool   `json:"visible"`
	Opacity   int    `json:"opacity"`
	BlendMode string `json:"blendMode,omitempty"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Group     bool   `json:"group,omitempty"`
}

type AdobeInfo struct {
	Format        string       `json:"format"`
	Width         int          `json:"width"`
	Height        int          `json:"height"`
	ColorMode     string       `json:"colorMode,omitempty"`
	Depth         int          `json:"depth,omitempty"`
	Channels      int          `json:"channels,omitempty"`
	ResolutionDPI int          `json:"resolutionDpi,omitempty"`
	Creator       string       `json:"creator,omitempty"`
	Pages         int          `json:"pages,omitempty"`
	Layers        []AdobeLayer `json:"layers,omitempty"`
	HasPreview    bool         `json:"hasPreview"`
}

const (
	psdMaxCompositeDim    = 20000
	psdMaxCompositePixels = 64_000_000
	psdMaxLayers          = 256
	psdMaxThumbBytes      = 8 << 20
	psdMaxXMPBytes        = 2 << 20
	xmpHeadScanBytes      = 4 << 20
	xmpTailScanBytes      = 2 << 20
	aiHeadMetaBytes       = 64 << 10
)

var (
	errUnsupportedAdobe = errors.New("unsupported or invalid Adobe file")
	errNoAdobePreview   = errors.New("no renderable preview available in Adobe file")
)

var inddMagic = []byte{0x06, 0x06, 0xed, 0xf5, 0xd8, 0x1d, 0x46, 0xe5, 0xbd, 0x31, 0xef, 0xe7, 0xfe, 0x74, 0xb7, 0x1d}

var psdColorModeNames = map[int]string{
	0: "Bitmap",
	1: "Grayscale",
	2: "Indexed",
	3: "RGB",
	4: "CMYK",
	7: "Multichannel",
	8: "Duotone",
	9: "Lab",
}

var psdBlendModeNames = map[string]string{
	"pass": "pass-through",
	"norm": "normal",
	"diss": "dissolve",
	"dark": "darken",
	"mul ": "multiply",
	"idiv": "color-burn",
	"lbrn": "linear-burn",
	"dkCl": "darker-color",
	"lite": "lighten",
	"scrn": "screen",
	"div ": "color-dodge",
	"lddg": "linear-dodge",
	"lgCl": "lighter-color",
	"over": "overlay",
	"sLit": "soft-light",
	"hLit": "hard-light",
	"vLit": "vivid-light",
	"lLit": "linear-light",
	"pLit": "pin-light",
	"hMix": "hard-mix",
	"diff": "difference",
	"smud": "exclusion",
	"fsub": "subtract",
	"fdiv": "divide",
	"hue ": "hue",
	"sat ": "saturation",
	"colr": "color",
	"lum ": "luminosity",
}

var psbLongAddlKeys = map[string]bool{
	"LMsk": true, "Lr16": true, "Lr32": true, "Layr": true,
	"Mt16": true, "Mt32": true, "Mtrn": true, "Alph": true,
	"FMsk": true, "lnk2": true, "FEid": true, "FXid": true,
	"PxSD": true, "cinf": true, "lnk3": true, "PxSc": true,
}

func detectAdobeKind(file *os.File, name string) (string, error) {
	if file == nil {
		return "", errUnsupportedAdobe
	}
	var hdr [1024]byte
	n, _ := file.ReadAt(hdr[:], 0)
	b := hdr[:n]

	if len(b) >= 6 && bytes.Equal(b[:4], []byte("8BPS")) {
		v := binary.BigEndian.Uint16(b[4:6])
		if v == 1 {
			return "PSD", nil
		}
		if v == 2 {
			return "PSB", nil
		}
	}
	if len(b) >= len(inddMagic) && bytes.Equal(b[:len(inddMagic)], inddMagic) {
		return "INDD", nil
	}

	switch strings.ToLower(filepath.Ext(name)) {
	case ".psd":
		return "PSD", nil
	case ".psb":
		return "PSB", nil
	case ".ai":
		return "AI", nil
	case ".indd":
		return "INDD", nil
	default:
		return "", errUnsupportedAdobe
	}
}

// InspectAdobe parses metadata, dimensions, layers, and preview availability
// for Photoshop (.psd/.psb), Illustrator (.ai), and InDesign (.indd) files.
func InspectAdobe(ctx context.Context, file *os.File, name string) (AdobeInfo, error) {
	if err := ctx.Err(); err != nil {
		return AdobeInfo{}, err
	}
	kind, err := detectAdobeKind(file, name)
	if err != nil {
		return AdobeInfo{}, err
	}
	switch kind {
	case "PSD", "PSB":
		parsed, err := parsePSD(ctx, file)
		if err != nil {
			return AdobeInfo{}, err
		}
		return parsed.info, nil
	case "AI":
		return inspectAI(ctx, file)
	case "INDD":
		info, _, err := inspectINDD(ctx, file)
		return info, err
	default:
		return AdobeInfo{}, errUnsupportedAdobe
	}
}

// RenderAdobe renders a Photoshop (.psd/.psb), Illustrator (.ai), or InDesign (.indd)
// file to a normalized data URL scaled to maxDim.
func RenderAdobe(ctx context.Context, file *os.File, name string, maxDim int) (RenderedImage, error) {
	if err := ctx.Err(); err != nil {
		return RenderedImage{}, err
	}
	kind, err := detectAdobeKind(file, name)
	if err != nil {
		return RenderedImage{}, err
	}
	baseName := filepath.Base(name)
	if baseName == "." || baseName == "/" {
		baseName = name
	}

	switch kind {
	case "PSD", "PSB":
		return renderPSD(ctx, file, baseName, maxDim)
	case "AI":
		return renderAI(ctx, file, baseName, maxDim)
	case "INDD":
		return renderINDD(ctx, file, baseName, maxDim)
	default:
		return RenderedImage{}, errUnsupportedAdobe
	}
}

// ---------------------------------------------------------------------------
// PSD / PSB Pure-Go Binary Parser & Renderer
// ---------------------------------------------------------------------------

type parsedPSD struct {
	info            AdobeInfo
	version         uint16
	colorMode       int
	channels        int
	width           int
	height          int
	depth           int
	palette         []byte // 768 bytes for indexed color
	thumbJPEG       []byte
	thumbIsBGR      bool
	hasLayers       bool
	hasMergedAlpha  bool
	imageDataOffset int64
	fileSize        int64
}

func readAtExact(r io.ReaderAt, buf []byte, off int64) error {
	if off < 0 {
		return io.ErrUnexpectedEOF
	}
	n, err := r.ReadAt(buf, off)
	if err != nil && (!errors.Is(err, io.EOF) || n < len(buf)) {
		return err
	}
	if n < len(buf) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func parsePSD(ctx context.Context, file *os.File) (*parsedPSD, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := st.Size()
	if fileSize < 26 {
		return nil, errUnsupportedAdobe
	}

	var hdr [26]byte
	if err := readAtExact(file, hdr[:], 0); err != nil {
		return nil, fmt.Errorf("%w: %v", errUnsupportedAdobe, err)
	}
	if !bytes.Equal(hdr[0:4], []byte("8BPS")) {
		return nil, errUnsupportedAdobe
	}

	version := binary.BigEndian.Uint16(hdr[4:6])
	if version != 1 && version != 2 {
		return nil, fmt.Errorf("%w: unsupported PSD version %d", errUnsupportedAdobe, version)
	}
	channels := int(binary.BigEndian.Uint16(hdr[12:14]))
	height := int(binary.BigEndian.Uint32(hdr[14:18]))
	width := int(binary.BigEndian.Uint32(hdr[18:22]))
	depth := int(binary.BigEndian.Uint16(hdr[22:24]))
	colorMode := int(binary.BigEndian.Uint16(hdr[24:26]))

	if channels < 1 || channels > 56 || width <= 0 || height <= 0 || width > 300000 || height > 300000 {
		return nil, fmt.Errorf("%w: invalid PSD header dimensions or channels", errUnsupportedAdobe)
	}
	switch depth {
	case 1, 8, 16, 32:
	default:
		return nil, fmt.Errorf("%w: unsupported PSD bit depth %d", errUnsupportedAdobe, depth)
	}

	formatName := "PSD"
	if version == 2 {
		formatName = "PSB"
	}

	p := &parsedPSD{
		version:   version,
		colorMode: colorMode,
		channels:  channels,
		width:     width,
		height:    height,
		depth:     depth,
		fileSize:  fileSize,
		info: AdobeInfo{
			Format:    formatName,
			Width:     width,
			Height:    height,
			ColorMode: psdColorModeNames[colorMode],
			Depth:     depth,
			Channels:  channels,
		},
	}

	pos := int64(26)

	// Section 2: Color Mode Data
	if pos+4 > fileSize {
		return nil, fmt.Errorf("%w: truncated color mode section", errUnsupportedAdobe)
	}
	var len4 [4]byte
	if err := readAtExact(file, len4[:], pos); err != nil {
		return nil, err
	}
	cmLen := int64(binary.BigEndian.Uint32(len4[:]))
	pos += 4
	if cmLen < 0 || pos+cmLen > fileSize {
		return nil, fmt.Errorf("%w: invalid color mode data length", errUnsupportedAdobe)
	}
	if colorMode == 2 && cmLen == 768 {
		p.palette = make([]byte, 768)
		if err := readAtExact(file, p.palette, pos); err != nil {
			return nil, err
		}
	}
	pos += cmLen

	// Section 3: Image Resources
	if pos+4 > fileSize {
		return nil, fmt.Errorf("%w: truncated image resources section", errUnsupportedAdobe)
	}
	if err := readAtExact(file, len4[:], pos); err != nil {
		return nil, err
	}
	resLen := int64(binary.BigEndian.Uint32(len4[:]))
	pos += 4
	resEnd := pos + resLen
	if resLen < 0 || resEnd > fileSize {
		return nil, fmt.Errorf("%w: invalid image resources length", errUnsupportedAdobe)
	}
	parsePSDResources(file, pos, resEnd, p)
	pos = resEnd

	// Section 4: Layer and Mask Information
	var layerSecLen int64
	if version == 1 {
		if pos+4 > fileSize {
			return nil, fmt.Errorf("%w: truncated layer section", errUnsupportedAdobe)
		}
		if err := readAtExact(file, len4[:], pos); err != nil {
			return nil, err
		}
		layerSecLen = int64(binary.BigEndian.Uint32(len4[:]))
		pos += 4
	} else {
		if pos+8 > fileSize {
			return nil, fmt.Errorf("%w: truncated PSB layer section", errUnsupportedAdobe)
		}
		var len8 [8]byte
		if err := readAtExact(file, len8[:], pos); err != nil {
			return nil, err
		}
		u := binary.BigEndian.Uint64(len8[:])
		if u > uint64(fileSize-pos-8) {
			return nil, fmt.Errorf("%w: invalid PSB layer section length", errUnsupportedAdobe)
		}
		layerSecLen = int64(u)
		pos += 8
	}

	layerSecEnd := pos + layerSecLen
	if layerSecLen < 0 || layerSecEnd > fileSize {
		return nil, fmt.Errorf("%w: invalid layer section bounds", errUnsupportedAdobe)
	}
	if layerSecLen > 0 {
		parsePSDLayers(ctx, file, pos, layerSecEnd, version, p)
	}
	pos = layerSecEnd

	// Section 5: Image Data
	p.imageDataOffset = pos
	p.info.HasPreview = len(p.thumbJPEG) > 0 || p.canDecodeComposite(file)
	return p, nil
}

func parsePSDResources(file *os.File, start, end int64, p *parsedPSD) {
	cur := start
	var hdr [6]byte
	var len4 [4]byte
	for cur+12 <= end {
		if err := readAtExact(file, hdr[:], cur); err != nil {
			return
		}
		sig := string(hdr[0:4])
		if sig != "8BIM" && sig != "MeSa" && sig != "AgHg" && sig != "DCSR" && sig != "PHUT" {
			return
		}
		resID := binary.BigEndian.Uint16(hdr[4:6])
		cur += 6

		// Pascal string name, padded to even total length (1 + nameLen).
		var nameLenBuf [1]byte
		if err := readAtExact(file, nameLenBuf[:], cur); err != nil {
			return
		}
		nameLen := int64(nameLenBuf[0])
		nameTotal := 1 + nameLen
		if nameTotal%2 != 0 {
			nameTotal++
		}
		cur += nameTotal
		if cur+4 > end {
			return
		}

		if err := readAtExact(file, len4[:], cur); err != nil {
			return
		}
		dataSize := int64(binary.BigEndian.Uint32(len4[:]))
		cur += 4
		if dataSize < 0 || cur+dataSize > end {
			return
		}

		if sig == "8BIM" {
			switch resID {
			case 1005: // ResolutionInfo
				if dataSize >= 8 {
					var buf [8]byte
					if readAtExact(file, buf[:], cur) == nil {
						hResFixed := binary.BigEndian.Uint32(buf[0:4])
						hResUnit := binary.BigEndian.Uint16(buf[4:6])
						dpi := float64(hResFixed) / 65536.0
						if hResUnit == 2 { // pixels per cm
							dpi *= 2.54
						}
						if dpi > 0 && dpi < 100000 {
							p.info.ResolutionDPI = int(math.Round(dpi))
						}
					}
				}
			case 1036, 1033: // Thumbnail resource (1036 RGB, 1033 BGR)
				if dataSize > 28 && dataSize <= psdMaxThumbBytes {
					// Prefer 1036 over 1033.
					if resID == 1036 || len(p.thumbJPEG) == 0 {
						var thdr [28]byte
						if readAtExact(file, thdr[:], cur) == nil {
							thumbFmt := binary.BigEndian.Uint32(thdr[0:4])
							if thumbFmt == 1 { // kJpegRGB
								jpegLen := dataSize - 28
								if compSize := int64(binary.BigEndian.Uint32(thdr[20:24])); compSize > 0 && compSize <= jpegLen {
									jpegLen = compSize
								}
								raw := make([]byte, jpegLen)
								if readAtExact(file, raw, cur+28) == nil && matchesImageMagic("image/jpeg", raw) {
									p.thumbJPEG = raw
									p.thumbIsBGR = resID == 1033
								}
							}
						}
					}
				}
			case 1060: // XMP metadata
				if dataSize > 0 && dataSize <= psdMaxXMPBytes {
					raw := make([]byte, dataSize)
					if readAtExact(file, raw, cur) == nil {
						if creator := extractXMPValue(raw, "xmp:CreatorTool"); creator != "" {
							p.info.Creator = creator
						}
						if p.info.ColorMode == "" {
							if cm := extractXMPValue(raw, "photoshop:ColorMode"); cm != "" {
								if cmID, err := strconv.Atoi(cm); err == nil {
									p.info.ColorMode = psdColorModeNames[cmID]
								}
							}
						}
					}
				}
			}
		}

		cur += dataSize
		if dataSize%2 != 0 {
			cur++
		}
	}
}

func parsePSDLayers(ctx context.Context, file *os.File, start, end int64, version uint16, p *parsedPSD) {
	cur := start
	var layerInfoLen int64
	if version == 1 {
		if cur+4 > end {
			return
		}
		var b [4]byte
		if readAtExact(file, b[:], cur) != nil {
			return
		}
		layerInfoLen = int64(binary.BigEndian.Uint32(b[:]))
		cur += 4
	} else {
		if cur+8 > end {
			return
		}
		var b [8]byte
		if readAtExact(file, b[:], cur) != nil {
			return
		}
		u := binary.BigEndian.Uint64(b[:])
		if u > uint64(end-cur-8) {
			return
		}
		layerInfoLen = int64(u)
		cur += 8
	}
	if layerInfoLen <= 2 {
		return
	}
	layerInfoEnd := min(end, cur+layerInfoLen)

	var cntBuf [2]byte
	if readAtExact(file, cntBuf[:], cur) != nil {
		return
	}
	cur += 2
	rawCount := int16(binary.BigEndian.Uint16(cntBuf[:]))
	layerCount := int(rawCount)
	if rawCount < 0 {
		p.hasMergedAlpha = true
		layerCount = -layerCount
	}
	if layerCount <= 0 {
		return
	}
	p.hasLayers = true

	maxParse := min(layerCount, psdMaxLayers)
	layers := make([]AdobeLayer, 0, min(maxParse, 32))
	chEntrySize := int64(6)
	if version == 2 {
		chEntrySize = 10
	}

	for i := 0; i < maxParse; i++ {
		if i%32 == 0 && ctx.Err() != nil {
			break
		}
		if cur+18 > layerInfoEnd {
			break
		}
		var rec [18]byte
		if readAtExact(file, rec[:], cur) != nil {
			break
		}
		cur += 18

		top := int32(binary.BigEndian.Uint32(rec[0:4]))
		left := int32(binary.BigEndian.Uint32(rec[4:8]))
		bottom := int32(binary.BigEndian.Uint32(rec[8:12]))
		right := int32(binary.BigEndian.Uint32(rec[12:16]))
		numCh := int(binary.BigEndian.Uint16(rec[16:18]))

		w := int(int64(right) - int64(left))
		h := int(int64(bottom) - int64(top))
		if w < 0 {
			w = 0
		}
		if h < 0 {
			h = 0
		}

		chBytes := int64(numCh) * chEntrySize
		if chBytes < 0 || cur+chBytes+16 > layerInfoEnd {
			break
		}
		cur += chBytes

		var tail [16]byte
		if readAtExact(file, tail[:], cur) != nil {
			break
		}
		cur += 16

		if !bytes.Equal(tail[0:4], []byte("8BIM")) {
			break
		}
		blendKey := string(tail[4:8])
		blendName := psdBlendModeNames[blendKey]
		if blendName == "" {
			blendName = strings.TrimSpace(blendKey)
		}
		opacity := int(math.Round(float64(tail[8]) * 100.0 / 255.0))
		flags := tail[10]
		visible := (flags & 2) == 0

		extraLen := int64(binary.BigEndian.Uint32(tail[12:16]))
		extraEnd := cur + extraLen
		if extraLen < 0 || extraEnd > layerInfoEnd {
			break
		}

		layerName, isGroup, isDividerEnd := parsePSDLayerExtra(file, cur, extraEnd, version)
		cur = extraEnd

		if isDividerEnd {
			continue
		}
		layers = append(layers, AdobeLayer{
			Name:      layerName,
			Visible:   visible,
			Opacity:   opacity,
			BlendMode: blendName,
			Width:     w,
			Height:    h,
			Group:     isGroup,
		})
	}
	if len(layers) > 0 {
		p.info.Layers = layers
	}
}

func parsePSDLayerExtra(file *os.File, start, end int64, version uint16) (name string, isGroup bool, isDividerEnd bool) {
	cur := start
	var len4 [4]byte

	// 1. Layer mask / adjustment layer data
	if cur+4 > end || readAtExact(file, len4[:], cur) != nil {
		return "", false, false
	}
	maskLen := int64(binary.BigEndian.Uint32(len4[:]))
	cur += 4 + maskLen
	if maskLen < 0 || cur > end {
		return "", false, false
	}

	// 2. Layer blending ranges data
	if cur+4 > end || readAtExact(file, len4[:], cur) != nil {
		return "", false, false
	}
	blendLen := int64(binary.BigEndian.Uint32(len4[:]))
	cur += 4 + blendLen
	if blendLen < 0 || cur > end {
		return "", false, false
	}

	// 3. Pascal string layer name, padded to a multiple of 4 bytes.
	if cur+1 > end {
		return "", false, false
	}
	var nl [1]byte
	if readAtExact(file, nl[:], cur) != nil {
		return "", false, false
	}
	nameLen := int(nl[0])
	if cur+1+int64(nameLen) > end {
		return "", false, false
	}
	if nameLen > 0 {
		nb := make([]byte, nameLen)
		if readAtExact(file, nb, cur+1) == nil {
			name = strings.TrimRight(string(nb), "\x00")
		}
	}
	totalPascal := int64(1 + nameLen)
	if rem := totalPascal % 4; rem != 0 {
		totalPascal += 4 - rem
	}
	cur += totalPascal

	// 4. Additional Layer Information blocks
	for cur+12 <= end {
		var hdr [8]byte
		if readAtExact(file, hdr[:], cur) != nil {
			break
		}
		sig := string(hdr[0:4])
		if sig != "8BIM" && sig != "8B64" {
			// Some writers pad additional layer blocks to 4 bytes instead of 2; try +2 alignment.
			if cur+14 <= end && readAtExact(file, hdr[:], cur+2) == nil {
				sig2 := string(hdr[0:4])
				if sig2 == "8BIM" || sig2 == "8B64" {
					cur += 2
					sig = sig2
				} else {
					break
				}
			} else {
				break
			}
		}
		key := string(hdr[4:8])
		cur += 8

		var blockLen int64
		if version == 2 && psbLongAddlKeys[key] {
			if cur+8 > end {
				break
			}
			var b8 [8]byte
			if readAtExact(file, b8[:], cur) != nil {
				break
			}
			u := binary.BigEndian.Uint64(b8[:])
			if u > uint64(end-cur-8) {
				break
			}
			blockLen = int64(u)
			cur += 8
		} else {
			if cur+4 > end {
				break
			}
			if readAtExact(file, len4[:], cur) != nil {
				break
			}
			blockLen = int64(binary.BigEndian.Uint32(len4[:]))
			cur += 4
		}
		if blockLen < 0 || cur+blockLen > end {
			break
		}

		switch key {
		case "luni":
			if blockLen >= 4 && blockLen <= 4096 {
				buf := make([]byte, blockLen)
				if readAtExact(file, buf, cur) == nil {
					if uName, ok := decodePSDUnicodeString(buf); ok {
						name = uName
					}
				}
			}
		case "lsct", "lsdk":
			if blockLen >= 4 {
				var b4 [4]byte
				if readAtExact(file, b4[:], cur) == nil {
					divType := binary.BigEndian.Uint32(b4[:])
					if divType == 1 || divType == 2 {
						isGroup = true
					} else if divType == 3 {
						isDividerEnd = true
					}
				}
			}
		}

		cur += blockLen
		if blockLen%2 != 0 {
			cur++
		}
	}

	return name, isGroup, isDividerEnd
}

func decodePSDUnicodeString(buf []byte) (string, bool) {
	if len(buf) < 4 {
		return "", false
	}
	charCount := int(binary.BigEndian.Uint32(buf[0:4]))
	if charCount < 0 || 4+charCount*2 > len(buf) {
		return "", false
	}
	u16 := make([]uint16, charCount)
	for i := 0; i < charCount; i++ {
		u16[i] = binary.BigEndian.Uint16(buf[4+i*2 : 6+i*2])
	}
	s := string(utf16.Decode(u16))
	return strings.TrimRight(s, "\x00"), true
}

func (p *parsedPSD) canDecodeComposite(file *os.File) bool {
	if p.imageDataOffset+2 > p.fileSize {
		return false
	}
	if p.width > psdMaxCompositeDim || p.height > psdMaxCompositeDim || int64(p.width)*int64(p.height) > psdMaxCompositePixels {
		return false
	}
	switch p.depth {
	case 1, 8, 16:
	default:
		return false
	}
	switch p.colorMode {
	case 0:
		if p.depth != 1 {
			return false
		}
	case 1:
		if p.depth != 8 && p.depth != 16 {
			return false
		}
	case 2:
		if p.depth != 8 || len(p.palette) != 768 {
			return false
		}
	case 3:
		if (p.depth != 8 && p.depth != 16) || p.channels < 3 {
			return false
		}
	case 4:
		if (p.depth != 8 && p.depth != 16) || p.channels < 4 {
			return false
		}
	default:
		return false
	}
	var compBuf [2]byte
	if readAtExact(file, compBuf[:], p.imageDataOffset) != nil {
		return false
	}
	comp := binary.BigEndian.Uint16(compBuf[:])
	return comp == 0 || comp == 1
}

func (p *parsedPSD) decodeComposite(ctx context.Context, file *os.File) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !p.canDecodeComposite(file) {
		return nil, errNoAdobePreview
	}

	var compBuf [2]byte
	if err := readAtExact(file, compBuf[:], p.imageDataOffset); err != nil {
		return nil, err
	}
	compression := binary.BigEndian.Uint16(compBuf[:])
	dataPos := p.imageDataOffset + 2

	baseChannels := 1
	switch p.colorMode {
	case 3:
		baseChannels = 3
	case 4:
		baseChannels = 4
	}
	useAlpha := false
	if p.colorMode == 1 || p.colorMode == 3 || p.colorMode == 4 {
		if p.channels >= baseChannels+1 && (p.hasMergedAlpha || (!p.hasLayers && p.channels == baseChannels+1)) {
			useAlpha = true
		}
	}
	neededChannels := baseChannels
	if useAlpha {
		neededChannels = baseChannels + 1
	}

	var rowBytes int
	switch p.depth {
	case 1:
		rowBytes = (p.width + 7) / 8
	case 8:
		rowBytes = p.width
	case 16:
		rowBytes = p.width * 2
	}

	planeSize := p.width * p.height
	planes := make([][]byte, neededChannels)
	for c := 0; c < neededChannels; c++ {
		planes[c] = make([]byte, planeSize)
	}

	switch compression {
	case 0: // Raw
		rowBuf := make([]byte, rowBytes)
		for c := 0; c < neededChannels; c++ {
			chOff := dataPos + int64(c)*int64(p.height)*int64(rowBytes)
			plane := planes[c]
			for y := 0; y < p.height; y++ {
				if y%256 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				if err := readAtExact(file, rowBuf, chOff+int64(y)*int64(rowBytes)); err != nil {
					return nil, err
				}
				unpackPSDRowTo8Bit(plane[y*p.width:(y+1)*p.width], rowBuf, p.width, p.depth)
			}
		}

	case 1: // PackBits RLE
		totalRows := p.channels * p.height
		entryBytes := 2
		if p.version == 2 {
			entryBytes = 4
		}
		tableSize := int64(totalRows) * int64(entryBytes)
		if dataPos+tableSize > p.fileSize {
			return nil, io.ErrUnexpectedEOF
		}
		tableBuf := make([]byte, tableSize)
		if err := readAtExact(file, tableBuf, dataPos); err != nil {
			return nil, err
		}
		rowCounts := make([]int, totalRows)
		for i := 0; i < totalRows; i++ {
			if p.version == 1 {
				rowCounts[i] = int(binary.BigEndian.Uint16(tableBuf[i*2 : i*2+2]))
			} else {
				u := binary.BigEndian.Uint32(tableBuf[i*4 : i*4+4])
				if u > uint32(rowBytes*2+64) {
					return nil, errUnsupportedAdobe
				}
				rowCounts[i] = int(u)
			}
		}

		cur := dataPos + tableSize
		rowBuf := make([]byte, rowBytes)
		var compRow []byte
		for c := 0; c < neededChannels; c++ {
			plane := planes[c]
			for y := 0; y < p.height; y++ {
				if y%256 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				rLen := rowCounts[c*p.height+y]
				if rLen < 0 || cur+int64(rLen) > p.fileSize {
					return nil, io.ErrUnexpectedEOF
				}
				if cap(compRow) < rLen {
					compRow = make([]byte, rLen)
				}
				compRow = compRow[:rLen]
				if err := readAtExact(file, compRow, cur); err != nil {
					return nil, err
				}
				cur += int64(rLen)
				decodePackBitsRow(rowBuf, compRow)
				unpackPSDRowTo8Bit(plane[y*p.width:(y+1)*p.width], rowBuf, p.width, p.depth)
			}
		}

	default:
		return nil, errNoAdobePreview
	}

	return p.composeImage(planes, useAlpha), nil
}

func unpackPSDRowTo8Bit(dst, src []byte, width, depth int) {
	switch depth {
	case 8:
		copy(dst, src[:width])
	case 16:
		for x := 0; x < width; x++ {
			dst[x] = src[x*2]
		}
	case 1:
		for x := 0; x < width; x++ {
			bit := (src[x>>3] >> uint(7-(x&7))) & 1
			if bit != 0 {
				dst[x] = 0 // 1 = black in PSD Bitmap
			} else {
				dst[x] = 255
			}
		}
	}
}

func decodePackBitsRow(dst, src []byte) {
	clear(dst)
	si, di := 0, 0
	for si < len(src) && di < len(dst) {
		n := int8(src[si])
		si++
		if n >= 0 {
			count := int(n) + 1
			availSrc := len(src) - si
			availDst := len(dst) - di
			nCopy := min(count, min(availSrc, availDst))
			copy(dst[di:di+nCopy], src[si:si+nCopy])
			si += min(count, availSrc)
			di += nCopy
		} else if n != -128 {
			if si >= len(src) {
				break
			}
			val := src[si]
			si++
			count := int(-n) + 1
			end := min(di+count, len(dst))
			for di < end {
				dst[di] = val
				di++
			}
		}
	}
}

func (p *parsedPSD) composeImage(planes [][]byte, useAlpha bool) image.Image {
	w, h := p.width, p.height
	n := w * h
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix

	switch p.colorMode {
	case 0, 1: // Bitmap / Grayscale
		gPlane := planes[0]
		var aPlane []byte
		if useAlpha {
			aPlane = planes[1]
		}
		for i := 0; i < n; i++ {
			g := gPlane[i]
			a := byte(255)
			if aPlane != nil {
				a = aPlane[i]
			}
			off := i * 4
			pix[off] = g
			pix[off+1] = g
			pix[off+2] = g
			pix[off+3] = a
		}

	case 2: // Indexed
		idxPlane := planes[0]
		pal := p.palette
		for i := 0; i < n; i++ {
			idx := int(idxPlane[i])
			off := i * 4
			pix[off] = pal[idx]
			pix[off+1] = pal[256+idx]
			pix[off+2] = pal[512+idx]
			pix[off+3] = 255
		}

	case 3: // RGB / RGBA
		rPlane, gPlane, bPlane := planes[0], planes[1], planes[2]
		var aPlane []byte
		if useAlpha {
			aPlane = planes[3]
		}
		for i := 0; i < n; i++ {
			a := byte(255)
			if aPlane != nil {
				a = aPlane[i]
			}
			off := i * 4
			pix[off] = rPlane[i]
			pix[off+1] = gPlane[i]
			pix[off+2] = bPlane[i]
			pix[off+3] = a
		}

	case 4: // CMYK (Adobe inverted: 255 = 0% ink, 0 = 100% ink)
		cPlane, mPlane, yPlane, kPlane := planes[0], planes[1], planes[2], planes[3]
		var aPlane []byte
		if useAlpha {
			aPlane = planes[4]
		}
		for i := 0; i < n; i++ {
			c := 255 - int(cPlane[i])
			m := 255 - int(mPlane[i])
			y := 255 - int(yPlane[i])
			k := 255 - int(kPlane[i])
			a := byte(255)
			if aPlane != nil {
				a = aPlane[i]
			}
			off := i * 4
			pix[off] = uint8(((255 - c) * (255 - k)) / 255)
			pix[off+1] = uint8(((255 - m) * (255 - k)) / 255)
			pix[off+2] = uint8(((255 - y) * (255 - k)) / 255)
			pix[off+3] = a
		}
	}

	return img
}

func renderPSDThumb(ctx context.Context, p *parsedPSD, name string, maxDim int) (RenderedImage, error) {
	if len(p.thumbJPEG) == 0 {
		return RenderedImage{}, errNoAdobePreview
	}
	if p.thumbIsBGR {
		img, _, err := image.Decode(bytes.NewReader(p.thumbJPEG))
		if err != nil {
			return RenderedImage{}, err
		}
		swapped := swapRedBlue(img)
		scaled := downsample(swapped, maxDim)
		mimeType, dataURL, w, h, err := encodeDataURL(scaled, true)
		if err != nil {
			return RenderedImage{}, err
		}
		return RenderedImage{Name: name, Width: w, Height: h, Mime: mimeType, DataURL: dataURL}, nil
	}

	mimeType, dataURL, w, h, err := normalizeImageBytesCtx(ctx, p.thumbJPEG, maxDim)
	if err != nil {
		return RenderedImage{}, err
	}
	return RenderedImage{Name: name, Width: w, Height: h, Mime: mimeType, DataURL: dataURL}, nil
}

func swapRedBlue(src image.Image) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(bl >> 8),
				G: uint8(g >> 8),
				B: uint8(r >> 8),
				A: uint8(a >> 8),
			})
		}
	}
	return dst
}

func renderPSD(ctx context.Context, file *os.File, name string, maxDim int) (RenderedImage, error) {
	p, err := parsePSD(ctx, file)
	if err != nil {
		return RenderedImage{}, err
	}
	maxDim = clampMaxDim(maxDim)

	// Fast path: thumbnail requests prefer the embedded 8BIM JPEG thumbnail when present.
	if maxDim <= thumbThreshold && len(p.thumbJPEG) > 0 {
		if rendered, err := renderPSDThumb(ctx, p, name, maxDim); err == nil {
			return rendered, nil
		}
	}

	// Primary path: decode composite merged image and downsample.
	if img, err := p.decodeComposite(ctx, file); err == nil {
		scaled := downsample(img, maxDim)
		mimeType, dataURL, w, h, encErr := encodeDataURL(scaled, !hasTransparency(scaled))
		if encErr == nil {
			return RenderedImage{
				Name:    name,
				Width:   w,
				Height:  h,
				Mime:    mimeType,
				DataURL: dataURL,
			}, nil
		}
	}

	// Fallback: 8BIM JPEG thumbnail when composite is unavailable or exceeds limits.
	if len(p.thumbJPEG) > 0 {
		return renderPSDThumb(ctx, p, name, maxDim)
	}
	return RenderedImage{}, errNoAdobePreview
}

// ---------------------------------------------------------------------------
// Adobe Illustrator (.ai)
// ---------------------------------------------------------------------------

var (
	reMediaBox   = regexp.MustCompile(`/MediaBox\s*\[\s*(-?[0-9]+(?:\.[0-9]+)?)\s+(-?[0-9]+(?:\.[0-9]+)?)\s+(-?[0-9]+(?:\.[0-9]+)?)\s+(-?[0-9]+(?:\.[0-9]+)?)\s*\]`)
	rePDFPageObj = regexp.MustCompile(`/Type\s*/Page\b`)
)

func readBoundedRegions(file *os.File, headLimit, tailLimit int64) ([]byte, []byte, error) {
	st, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	size := st.Size()
	if size <= 0 {
		return nil, nil, errUnsupportedAdobe
	}

	hLen := min(size, headLimit)
	head := make([]byte, hLen)
	if err := readAtExact(file, head, 0); err != nil {
		return nil, nil, err
	}

	if size <= headLimit {
		return head, nil, nil
	}

	tStart := max(headLimit, size-tailLimit)
	tLen := size - tStart
	if tLen <= 0 {
		return head, nil, nil
	}
	tail := make([]byte, tLen)
	if err := readAtExact(file, tail, tStart); err != nil {
		return head, nil, nil
	}
	return head, tail, nil
}

func isPDFCompatibleAI(file *os.File) bool {
	var hdr [1024]byte
	n, _ := file.ReadAt(hdr[:], 0)
	return bytes.Contains(hdr[:n], []byte("%PDF-"))
}

func inspectAI(ctx context.Context, file *os.File) (AdobeInfo, error) {
	if err := ctx.Err(); err != nil {
		return AdobeInfo{}, err
	}
	st, err := file.Stat()
	if err != nil {
		return AdobeInfo{}, err
	}
	if st.Size() <= 0 {
		return AdobeInfo{}, errUnsupportedAdobe
	}

	isPDF := isPDFCompatibleAI(file)
	headMetaLen := min(st.Size(), int64(aiHeadMetaBytes))
	headMeta := make([]byte, headMetaLen)
	if err := readAtExact(file, headMeta, 0); err != nil {
		return AdobeInfo{}, err
	}

	info := AdobeInfo{Format: "AI"}

	// Parse DSC comments from first 64 KiB.
	if creator := extractDSCComment(headMeta, "%%Creator:"); creator != "" {
		info.Creator = creator
	}
	if w, h := extractDSCBoundingBox(headMeta); w > 0 && h > 0 {
		info.Width = w
		info.Height = h
	}
	if info.Width == 0 || info.Height == 0 {
		if m := reMediaBox.FindSubmatch(headMeta); len(m) == 5 {
			x1, _ := strconv.ParseFloat(string(m[1]), 64)
			y1, _ := strconv.ParseFloat(string(m[2]), 64)
			x2, _ := strconv.ParseFloat(string(m[3]), 64)
			y2, _ := strconv.ParseFloat(string(m[4]), 64)
			if x2 > x1 && y2 > y1 {
				info.Width = int(math.Round(x2 - x1))
				info.Height = int(math.Round(y2 - y1))
			}
		}
	}

	// Bounded XMP scan for CreatorTool, NPages, and embedded xmpGImg preview.
	xmpMeta, xmpImg := scanFileXMP(file)
	if info.Creator == "" && xmpMeta.creator != "" {
		info.Creator = xmpMeta.creator
	}
	if info.Width == 0 && xmpMeta.width > 0 {
		info.Width = xmpMeta.width
	}
	if info.Height == 0 && xmpMeta.height > 0 {
		info.Height = xmpMeta.height
	}
	if xmpMeta.pages > 0 {
		info.Pages = xmpMeta.pages
	}

	if isPDF {
		if info.Pages == 0 {
			if n, err := countPDFPagesWithPDFInfo(ctx, file); err == nil && n > 0 {
				info.Pages = n
			} else {
				info.Pages = countPDFPagesHeuristic(headMeta)
			}
		}
		if info.Pages == 0 {
			info.Pages = 1
		}
	} else if info.Pages == 0 {
		info.Pages = 1
	}

	if (info.Width == 0 || info.Height == 0) && len(xmpImg) > 0 {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(xmpImg)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			info.Width = cfg.Width
			info.Height = cfg.Height
		}
	}

	_, hasPDFToPPM := exec.LookPath("pdftoppm")
	info.HasPreview = (isPDF && hasPDFToPPM == nil) || len(xmpImg) > 0
	return info, nil
}

func extractDSCComment(buf []byte, prefix string) string {
	idx := bytes.Index(buf, []byte(prefix))
	if idx < 0 {
		return ""
	}
	rest := buf[idx+len(prefix):]
	end := bytes.IndexAny(rest, "\r\n")
	if end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(string(rest))
}

func extractDSCBoundingBox(buf []byte) (int, int) {
	for _, prefix := range []string{"%%HiResBoundingBox:", "%%BoundingBox:"} {
		val := extractDSCComment(buf, prefix)
		if val == "" || strings.Contains(val, "(atend)") {
			continue
		}
		fields := strings.Fields(val)
		if len(fields) < 4 {
			continue
		}
		x1, err1 := strconv.ParseFloat(fields[0], 64)
		y1, err2 := strconv.ParseFloat(fields[1], 64)
		x2, err3 := strconv.ParseFloat(fields[2], 64)
		y2, err4 := strconv.ParseFloat(fields[3], 64)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil && x2 > x1 && y2 > y1 {
			return int(math.Round(x2 - x1)), int(math.Round(y2 - y1))
		}
	}
	return 0, 0
}

func countPDFPagesHeuristic(buf []byte) int {
	return len(rePDFPageObj.FindAllIndex(buf, -1))
}

func countPDFPagesWithPDFInfo(ctx context.Context, file *os.File) (int, error) {
	tool, err := exec.LookPath("pdfinfo")
	if err != nil {
		return 0, err
	}
	subCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	select {
	case externalToolSlots <- struct{}{}:
		defer func() { <-externalToolSlots }()
	case <-subCtx.Done():
		return 0, subCtx.Err()
	}

	dup, err := openFDForChild(file)
	if err != nil {
		return 0, err
	}
	defer dup.Close()

	cmd := exec.CommandContext(subCtx, tool, "-")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = dup
	out := &limitedBuffer{limit: 256 << 10, cancel: cancel}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return 0, err
	}
	for _, line := range strings.Split(out.buf.String(), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Pages:"))); err == nil && n > 0 {
				return n, nil
			}
		}
	}
	return 0, errNoAdobePreview
}

func renderPDFWithPDFToPPM(ctx context.Context, file *os.File, maxDim int) ([]byte, error) {
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, err
	}
	subCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	select {
	case externalToolSlots <- struct{}{}:
		defer func() { <-externalToolSlots }()
	case <-subCtx.Done():
		return nil, subCtx.Err()
	}

	dup, err := openFDForChild(file)
	if err != nil {
		return nil, err
	}
	defer dup.Close()

	dim := strconv.Itoa(clampMaxDim(maxDim))
	cmd := exec.CommandContext(subCtx, tool, "-png", "-r", "150", "-singlefile", "-f", "1", "-l", "1", "-scale-to", dim)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.Stdin = dup
	out := &limitedBuffer{limit: 16 << 20, cancel: cancel}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.overflow || out.buf.Len() == 0 {
		return nil, errNoAdobePreview
	}
	return out.buf.Bytes(), nil
}

func renderAI(ctx context.Context, file *os.File, name string, maxDim int) (RenderedImage, error) {
	if err := ctx.Err(); err != nil {
		return RenderedImage{}, err
	}
	maxDim = clampMaxDim(maxDim)

	if isPDFCompatibleAI(file) {
		if renderedPNG, err := renderPDFWithPDFToPPM(ctx, file, maxDim); err == nil {
			mimeType, dataURL, w, h, normErr := normalizeImageBytesCtx(ctx, renderedPNG, maxDim)
			if normErr == nil {
				return RenderedImage{
					Name:    name,
					Width:   w,
					Height:  h,
					Mime:    mimeType,
					DataURL: dataURL,
				}, nil
			}
		}
	}

	_, xmpImg := scanFileXMP(file)
	if len(xmpImg) > 0 {
		mimeType, dataURL, w, h, err := normalizeImageBytesCtx(ctx, xmpImg, maxDim)
		if err != nil {
			return RenderedImage{}, err
		}
		return RenderedImage{
			Name:    name,
			Width:   w,
			Height:  h,
			Mime:    mimeType,
			DataURL: dataURL,
		}, nil
	}

	return RenderedImage{}, errNoAdobePreview
}

// ---------------------------------------------------------------------------
// Adobe InDesign (.indd) & Shared XMP Helpers
// ---------------------------------------------------------------------------

type xmpSummary struct {
	creator string
	width   int
	height  int
	pages   int
}

func scanFileXMP(file *os.File) (xmpSummary, []byte) {
	head, tail, err := readBoundedRegions(file, xmpHeadScanBytes, xmpTailScanBytes)
	if err != nil {
		return xmpSummary{}, nil
	}
	var sum xmpSummary
	var img []byte

	for _, chunk := range [][]byte{head, tail} {
		if len(chunk) == 0 {
			continue
		}
		if sum.creator == "" {
			sum.creator = extractXMPValue(chunk, "xmp:CreatorTool")
		}
		if sum.width == 0 {
			if v, err := strconv.Atoi(extractXMPValue(chunk, "xmpGImg:width")); err == nil && v > 0 {
				sum.width = v
			}
		}
		if sum.height == 0 {
			if v, err := strconv.Atoi(extractXMPValue(chunk, "xmpGImg:height")); err == nil && v > 0 {
				sum.height = v
			}
		}
		if sum.pages == 0 {
			if v, err := strconv.Atoi(extractXMPValue(chunk, "xmpTPg:NPages")); err == nil && v > 0 {
				sum.pages = v
			}
		}
		if len(img) == 0 {
			if rawB64 := extractXMPValue(chunk, "xmpGImg:image"); rawB64 != "" {
				if decoded, ok := decodeXMPBase64Image(rawB64); ok {
					img = decoded
				}
			}
		}
	}
	return sum, img
}

// extractXMPValue extracts a tag's text content (`<tag>value</tag>`) or attribute value (`tag="value"`).
func extractXMPValue(buf []byte, tag string) string {
	openTag := []byte("<" + tag)
	closeTag := []byte("</" + tag + ">")
	if idx := bytes.Index(buf, openTag); idx >= 0 {
		after := buf[idx+len(openTag):]
		if len(after) > 0 && (after[0] == '>' || after[0] == ' ' || after[0] == '\t' || after[0] == '\r' || after[0] == '\n') {
			gt := bytes.IndexByte(after, '>')
			if gt >= 0 && (gt == 0 || after[gt-1] != '/') {
				body := after[gt+1:]
				if end := bytes.Index(body, closeTag); end >= 0 {
					return strings.TrimSpace(string(body[:end]))
				}
			}
		}
	}

	// Fallback: XML attribute syntax (e.g. xmp:CreatorTool="Adobe InDesign").
	attrPrefix := []byte(tag + "=\"")
	if idx := bytes.Index(buf, attrPrefix); idx >= 0 {
		rest := buf[idx+len(attrPrefix):]
		if end := bytes.IndexByte(rest, '"'); end >= 0 && end <= 8<<20 {
			return strings.TrimSpace(string(rest[:end]))
		}
	}
	attrPrefixSingle := []byte(tag + "='")
	if idx := bytes.Index(buf, attrPrefixSingle); idx >= 0 {
		rest := buf[idx+len(attrPrefixSingle):]
		if end := bytes.IndexByte(rest, '\''); end >= 0 && end <= 8<<20 {
			return strings.TrimSpace(string(rest[:end]))
		}
	}
	return ""
}

func decodeXMPBase64Image(encoded string) ([]byte, bool) {
	// XMP often escapes newlines as &#xA; / &#xD; / &#10; / &#13;.
	cleaned := strings.NewReplacer(
		"&#xA;", "",
		"&#xa;", "",
		"&#xD;", "",
		"&#xd;", "",
		"&#10;", "",
		"&#13;", "",
		"\r", "",
		"\n", "",
		"\t", "",
		" ", "",
	).Replace(encoded)

	if len(cleaned) == 0 || base64.StdEncoding.DecodedLen(len(cleaned)) > maxDataURLDecodedBytes+4 {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
		if err != nil {
			return nil, false
		}
	}
	if len(raw) == 0 || len(raw) > maxDataURLDecodedBytes {
		return nil, false
	}
	switch detectImageMime(raw) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return raw, true
	default:
		return nil, false
	}
}

func inspectINDD(ctx context.Context, file *os.File) (AdobeInfo, []byte, error) {
	if err := ctx.Err(); err != nil {
		return AdobeInfo{}, nil, err
	}
	st, err := file.Stat()
	if err != nil {
		return AdobeInfo{}, nil, err
	}
	if st.Size() <= 0 {
		return AdobeInfo{}, nil, errUnsupportedAdobe
	}

	xmpMeta, xmpImg := scanFileXMP(file)
	info := AdobeInfo{
		Format:     "INDD",
		Width:      xmpMeta.width,
		Height:     xmpMeta.height,
		Creator:    xmpMeta.creator,
		Pages:      xmpMeta.pages,
		HasPreview: len(xmpImg) > 0,
	}
	if (info.Width == 0 || info.Height == 0) && len(xmpImg) > 0 {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(xmpImg)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			info.Width = cfg.Width
			info.Height = cfg.Height
		}
	}
	return info, xmpImg, nil
}

func renderINDD(ctx context.Context, file *os.File, name string, maxDim int) (RenderedImage, error) {
	_, xmpImg, err := inspectINDD(ctx, file)
	if err != nil {
		return RenderedImage{}, err
	}
	if len(xmpImg) == 0 {
		return RenderedImage{}, errNoAdobePreview
	}
	mimeType, dataURL, w, h, err := normalizeImageBytesCtx(ctx, xmpImg, maxDim)
	if err != nil {
		return RenderedImage{}, err
	}
	return RenderedImage{
		Name:    name,
		Width:   w,
		Height:  h,
		Mime:    mimeType,
		DataURL: dataURL,
	}, nil
}
