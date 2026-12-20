package formats

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func makeTempFile(t *testing.T, name string, data []byte) *os.File {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write temp %s: %v", name, err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatalf("open temp %s: %v", name, err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func makePNGBytes(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeJPEGBytes(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func makeGIFBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{R: 10, G: 20, B: 30, A: 255}, color.RGBA{R: 255, G: 255, B: 255, A: 255}}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

func makeSyntheticWebPVP8L(w, h int) []byte {
	// Minimal valid RIFF WEBP VP8L header with exact 14-bit width-1 / height-1.
	var payload [12]byte
	payload[0] = 0x2f
	bits := uint32((w - 1) & 0x3FFF)
	bits |= uint32((h-1)&0x3FFF) << 14
	binary.LittleEndian.PutUint32(payload[1:5], bits)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8L")
	binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload[:])
	return buf.Bytes()
}

func makeSyntheticWebPVP8X(w, h int) []byte {
	var payload [10]byte
	wm1 := w - 1
	hm1 := h - 1
	payload[4] = byte(wm1)
	payload[5] = byte(wm1 >> 8)
	payload[6] = byte(wm1 >> 16)
	payload[7] = byte(hm1)
	payload[8] = byte(hm1 >> 8)
	payload[9] = byte(hm1 >> 16)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(4+8+len(payload)))
	buf.WriteString("WEBP")
	buf.WriteString("VP8X")
	binary.Write(&buf, binary.LittleEndian, uint32(len(payload)))
	buf.Write(payload[:])
	return buf.Bytes()
}

func TestDecodeDataURL(t *testing.T) {
	pngRaw := makePNGBytes(t, 16, 16, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	jpgRaw := makeJPEGBytes(t, 16, 16, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	gifRaw := makeGIFBytes(t, 8, 8)
	webpRaw := makeSyntheticWebPVP8L(320, 240)

	validCases := []struct {
		mime string
		raw  []byte
	}{
		{"image/png", pngRaw},
		{"image/jpeg", jpgRaw},
		{"image/gif", gifRaw},
		{"image/webp", webpRaw},
	}
	for _, tc := range validCases {
		du := "data:" + tc.mime + ";base64," + base64.StdEncoding.EncodeToString(tc.raw)
		gotMime, gotRaw, err := DecodeDataURL(du)
		if err != nil {
			t.Fatalf("DecodeDataURL(%s) unexpected error: %v", tc.mime, err)
		}
		if gotMime != tc.mime {
			t.Fatalf("DecodeDataURL(%s) mime=%q, want %q", tc.mime, gotMime, tc.mime)
		}
		if !bytes.Equal(gotRaw, tc.raw) {
			t.Fatalf("DecodeDataURL(%s) decoded bytes mismatch", tc.mime)
		}
	}

	// Reject SVG
	svgURL := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	if _, _, err := DecodeDataURL(svgURL); err == nil {
		t.Fatal("expected SVG data URL to be rejected")
	}

	// Reject mismatched magic (PNG header carrying JPEG bytes)
	badMagicURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(jpgRaw)
	if _, _, err := DecodeDataURL(badMagicURL); err == nil {
		t.Fatal("expected mismatched magic bytes to be rejected")
	}

	// Reject garbage payload
	if _, _, err := DecodeDataURL("data:image/png;base64,not-valid-base64!!!"); err == nil {
		t.Fatal("expected invalid base64 to be rejected")
	}

	// Reject oversize (> 4 MiB)
	oversize := make([]byte, maxDataURLDecodedBytes+10)
	copy(oversize, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	oversizeURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(oversize)
	if _, _, err := DecodeDataURL(oversizeURL); err == nil {
		t.Fatal("expected >4 MiB payload to be rejected")
	}
}

func TestWebPDimensionsAndPassthrough(t *testing.T) {
	vp8l := makeSyntheticWebPVP8L(801, 603)
	if w, h := parseWebPDimensions(vp8l); w != 801 || h != 603 {
		t.Fatalf("VP8L dims = (%d,%d), want (801,603)", w, h)
	}
	vp8x := makeSyntheticWebPVP8X(1921, 1081)
	if w, h := parseWebPDimensions(vp8x); w != 1921 || h != 1081 {
		t.Fatalf("VP8X dims = (%d,%d), want (1921,1081)", w, h)
	}

	mime, du, w, h, err := normalizeImageBytes(vp8x, 1200)
	if err != nil {
		t.Fatalf("normalizeImageBytes webp: %v", err)
	}
	if mime != "image/webp" || w != 1921 || h != 1081 {
		t.Fatalf("got (%s, %dx%d), want (image/webp, 1921x1081)", mime, w, h)
	}
	if _, _, err := DecodeDataURL(du); err != nil {
		t.Fatalf("DecodeDataURL webp passthrough: %v", err)
	}
}

func TestComicCBZAndCBT(t *testing.T) {
	ctx := context.Background()
	imgLarge := makePNGBytes(t, 800, 400, color.NRGBA{R: 20, G: 120, B: 220, A: 255})
	imgSmall := makeJPEGBytes(t, 120, 180, color.RGBA{R: 200, G: 80, B: 40, A: 255})
	imgAlpha := makePNGBytes(t, 100, 100, color.NRGBA{R: 10, G: 200, B: 50, A: 120})

	// Build CBZ archive with mixed paths, junk entries, and natural sort traps.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	addZip := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	addZip("ch1/page10.jpg", imgSmall)
	addZip("ch1/page2.png", imgLarge)
	addZip("ch1/Page1.PNG", imgAlpha)
	addZip("ch10/page1.jpg", imgSmall)
	addZip("ch2/page1.jpg", imgSmall)
	addZip("__MACOSX/ch1/._page1.png", imgSmall)
	addZip(".DS_Store", []byte("junk"))
	addZip("ch1/.hidden.jpg", imgSmall)
	addZip("ch1/readme.txt", []byte("hello"))
	addZip("ch1/empty.jpg", nil)
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	cbzFile := makeTempFile(t, "manga.cbz", zipBuf.Bytes())
	info, err := InspectComic(ctx, cbzFile, "manga.cbz")
	if err != nil {
		t.Fatalf("InspectComic CBZ: %v", err)
	}
	if info.Format != "CBZ" {
		t.Fatalf("Format=%q, want CBZ", info.Format)
	}
	wantNames := []string{
		"ch1/Page1.PNG",
		"ch1/page2.png",
		"ch1/page10.jpg",
		"ch2/page1.jpg",
		"ch10/page1.jpg",
	}
	if info.Total != len(wantNames) || len(info.Pages) != len(wantNames) {
		t.Fatalf("Total=%d pages=%v, want %d", info.Total, info.Pages, len(wantNames))
	}
	for i, want := range wantNames {
		if info.Pages[i].Name != want || info.Pages[i].Index != i {
			t.Fatalf("page[%d] = %+v, want name=%q index=%d", i, info.Pages[i], want, i)
		}
	}

	// Read page 1 (800x400) resized to maxDim=200 (thumbnail)
	rendered, err := ReadComicPage(ctx, cbzFile, "manga.cbz", 1, 200)
	if err != nil {
		t.Fatalf("ReadComicPage CBZ: %v", err)
	}
	if rendered.Name != "ch1/page2.png" || rendered.Index != 1 || rendered.Total != 5 {
		t.Fatalf("unexpected rendered metadata: %+v", rendered)
	}
	if rendered.Width != 200 || rendered.Height != 100 {
		t.Fatalf("resized dims=(%d,%d), want (200,100)", rendered.Width, rendered.Height)
	}
	if _, _, err := DecodeDataURL(rendered.DataURL); err != nil {
		t.Fatalf("DecodeDataURL rendered comic page: %v", err)
	}

	// Read transparent page 0 at thumbnail size -> must preserve PNG
	renderedAlpha, err := ReadComicPage(ctx, cbzFile, "manga.cbz", 0, 200)
	if err != nil {
		t.Fatalf("ReadComicPage alpha: %v", err)
	}
	if renderedAlpha.Mime != "image/png" {
		t.Fatalf("transparent page mime=%q, want image/png", renderedAlpha.Mime)
	}

	// Out-of-range page index
	if _, err := ReadComicPage(ctx, cbzFile, "manga.cbz", 99, 800); err == nil {
		t.Fatal("expected error on out-of-range comic page index")
	}
	if _, err := ReadComicPage(ctx, cbzFile, "manga.cbz", -1, 800); err == nil {
		t.Fatal("expected error on negative comic page index")
	}

	// Build CBT (TAR) archive
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	addTar := func(name string, data []byte) {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	addTar("page10.png", imgLarge)
	addTar("page2.jpg", imgSmall)
	addTar("__MACOSX/page1.jpg", imgSmall)
	addTar("page1.jpg", imgSmall)
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}

	cbtFile := makeTempFile(t, "issue.cbt", tarBuf.Bytes())
	cbtInfo, err := InspectComic(ctx, cbtFile, "issue.cbt")
	if err != nil {
		t.Fatalf("InspectComic CBT: %v", err)
	}
	if cbtInfo.Format != "CBT" || cbtInfo.Total != 3 {
		t.Fatalf("CBT info=%+v, want Format=CBT Total=3", cbtInfo)
	}
	if cbtInfo.Pages[0].Name != "page1.jpg" || cbtInfo.Pages[1].Name != "page2.jpg" || cbtInfo.Pages[2].Name != "page10.png" {
		t.Fatalf("CBT natural order wrong: %+v", cbtInfo.Pages)
	}

	cbtPage, err := ReadComicPage(ctx, cbtFile, "issue.cbt", 2, 400)
	if err != nil {
		t.Fatalf("ReadComicPage CBT: %v", err)
	}
	if cbtPage.Name != "page10.png" || cbtPage.Width != 400 || cbtPage.Height != 200 {
		t.Fatalf("CBT rendered=%+v", cbtPage)
	}
	if _, _, err := DecodeDataURL(cbtPage.DataURL); err != nil {
		t.Fatalf("DecodeDataURL CBT page: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Synthetic PSD / PSB Builder Helpers
// ---------------------------------------------------------------------------

type synthPSDLayer struct {
	top, left, bottom, right int32
	blendKey                 string
	opacity                  uint8
	hidden                   bool
	pascalName               string
	unicodeName              string
	dividerType              uint32 // 0=none, 1=open group, 2=closed group, 3=end group
}

type synthPSDOpts struct {
	version       uint16 // 1=PSD, 2=PSB
	channels      uint16
	width         uint32
	height        uint32
	depth         uint16
	colorMode     uint16
	palette       []byte
	dpi           uint32
	xmpCreator    string
	thumbJPEG     []byte
	thumbResID    uint16 // 1036 or 1033
	layers        []synthPSDLayer
	mergedAlpha   bool
	corruptLayers bool
	compression   uint16 // 0=Raw, 1=PackBits
	planes        [][]byte
}

func packBitsEncodeRow(src []byte) []byte {
	var out bytes.Buffer
	i := 0
	for i < len(src) {
		// Look for run of >= 3 identical bytes
		run := 1
		for i+run < len(src) && run < 128 && src[i+run] == src[i] {
			run++
		}
		if run >= 3 {
			out.WriteByte(byte(int8(-(run - 1))))
			out.WriteByte(src[i])
			i += run
			continue
		}
		// Literal run
		start := i
		for i < len(src) && i-start < 128 {
			if i+2 < len(src) && src[i] == src[i+1] && src[i] == src[i+2] {
				break
			}
			i++
		}
		litLen := i - start
		out.WriteByte(byte(litLen - 1))
		out.Write(src[start:i])
	}
	return out.Bytes()
}

func buildSyntheticPSD(opts synthPSDOpts) []byte {
	var buf bytes.Buffer
	if opts.version == 0 {
		opts.version = 1
	}

	// 1. Header (26 bytes)
	buf.WriteString("8BPS")
	binary.Write(&buf, binary.BigEndian, opts.version)
	buf.Write(make([]byte, 6))
	binary.Write(&buf, binary.BigEndian, opts.channels)
	binary.Write(&buf, binary.BigEndian, opts.height)
	binary.Write(&buf, binary.BigEndian, opts.width)
	binary.Write(&buf, binary.BigEndian, opts.depth)
	binary.Write(&buf, binary.BigEndian, opts.colorMode)

	// 2. Color Mode Data
	binary.Write(&buf, binary.BigEndian, uint32(len(opts.palette)))
	buf.Write(opts.palette)

	// 3. Image Resources
	var res bytes.Buffer
	writeRes := func(id uint16, data []byte) {
		res.WriteString("8BIM")
		binary.Write(&res, binary.BigEndian, id)
		res.Write([]byte{0, 0}) // empty Pascal string + pad
		binary.Write(&res, binary.BigEndian, uint32(len(data)))
		res.Write(data)
		if len(data)%2 != 0 {
			res.WriteByte(0)
		}
	}
	if opts.dpi > 0 {
		var rinfo [16]byte
		binary.BigEndian.PutUint32(rinfo[0:4], opts.dpi<<16)
		binary.BigEndian.PutUint16(rinfo[4:6], 1) // pixels/inch
		binary.BigEndian.PutUint16(rinfo[6:8], 2)
		binary.BigEndian.PutUint32(rinfo[8:12], opts.dpi<<16)
		binary.BigEndian.PutUint16(rinfo[12:14], 1)
		binary.BigEndian.PutUint16(rinfo[14:16], 2)
		writeRes(1005, rinfo[:])
	}
	if opts.xmpCreator != "" {
		xmp := `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description xmlns:xmp="http://ns.adobe.com/xap/1.0/"><xmp:CreatorTool>` + opts.xmpCreator + `</xmp:CreatorTool></rdf:Description></rdf:RDF></x:xmpmeta>`
		writeRes(1060, []byte(xmp))
	}
	if len(opts.thumbJPEG) > 0 {
		resID := opts.thumbResID
		if resID == 0 {
			resID = 1036
		}
		var th bytes.Buffer
		binary.Write(&th, binary.BigEndian, uint32(1)) // kJpegRGB
		binary.Write(&th, binary.BigEndian, uint32(64))
		binary.Write(&th, binary.BigEndian, uint32(64))
		binary.Write(&th, binary.BigEndian, uint32(64*3))
		binary.Write(&th, binary.BigEndian, uint32(64*64*3))
		binary.Write(&th, binary.BigEndian, uint32(len(opts.thumbJPEG)))
		binary.Write(&th, binary.BigEndian, uint16(24))
		binary.Write(&th, binary.BigEndian, uint16(1))
		th.Write(opts.thumbJPEG)
		writeRes(resID, th.Bytes())
	}
	binary.Write(&buf, binary.BigEndian, uint32(res.Len()))
	buf.Write(res.Bytes())

	// 4. Layer and Mask Information
	var layerSec bytes.Buffer
	if opts.corruptLayers {
		layerSec.Write([]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04})
	} else if len(opts.layers) > 0 {
		var layerInfo bytes.Buffer
		cnt := int16(len(opts.layers))
		if opts.mergedAlpha {
			cnt = -cnt
		}
		binary.Write(&layerInfo, binary.BigEndian, cnt)
		for _, l := range opts.layers {
			binary.Write(&layerInfo, binary.BigEndian, l.top)
			binary.Write(&layerInfo, binary.BigEndian, l.left)
			binary.Write(&layerInfo, binary.BigEndian, l.bottom)
			binary.Write(&layerInfo, binary.BigEndian, l.right)
			binary.Write(&layerInfo, binary.BigEndian, uint16(0)) // 0 channel records
			layerInfo.WriteString("8BIM")
			bk := l.blendKey
			if len(bk) != 4 {
				bk = "norm"
			}
			layerInfo.WriteString(bk)
			layerInfo.WriteByte(l.opacity)
			layerInfo.WriteByte(0) // clipping
			var flags byte
			if l.hidden {
				flags |= 2
			}
			layerInfo.WriteByte(flags)
			layerInfo.WriteByte(0) // filler

			var extra bytes.Buffer
			binary.Write(&extra, binary.BigEndian, uint32(0)) // mask len
			binary.Write(&extra, binary.BigEndian, uint32(0)) // blend ranges len
			// Pascal string padded to 4 bytes
			pn := l.pascalName
			if len(pn) > 255 {
				pn = pn[:255]
			}
			extra.WriteByte(byte(len(pn)))
			extra.WriteString(pn)
			total := 1 + len(pn)
			for total%4 != 0 {
				extra.WriteByte(0)
				total++
			}
			if l.unicodeName != "" {
				u16 := utf16.Encode([]rune(l.unicodeName))
				var luni bytes.Buffer
				binary.Write(&luni, binary.BigEndian, uint32(len(u16)))
				for _, v := range u16 {
					binary.Write(&luni, binary.BigEndian, v)
				}
				extra.WriteString("8BIMluni")
				binary.Write(&extra, binary.BigEndian, uint32(luni.Len()))
				extra.Write(luni.Bytes())
			}
			if l.dividerType != 0 {
				extra.WriteString("8BIMlsct")
				binary.Write(&extra, binary.BigEndian, uint32(4))
				binary.Write(&extra, binary.BigEndian, l.dividerType)
			}
			binary.Write(&layerInfo, binary.BigEndian, uint32(extra.Len()))
			layerInfo.Write(extra.Bytes())
		}
		if layerInfo.Len()%2 != 0 {
			layerInfo.WriteByte(0)
		}
		if opts.version == 1 {
			binary.Write(&layerSec, binary.BigEndian, uint32(layerInfo.Len()))
		} else {
			binary.Write(&layerSec, binary.BigEndian, uint64(layerInfo.Len()))
		}
		layerSec.Write(layerInfo.Bytes())
	}

	if opts.version == 1 {
		binary.Write(&buf, binary.BigEndian, uint32(layerSec.Len()))
	} else {
		binary.Write(&buf, binary.BigEndian, uint64(layerSec.Len()))
	}
	buf.Write(layerSec.Bytes())

	// 5. Image Data
	if len(opts.planes) > 0 {
		binary.Write(&buf, binary.BigEndian, opts.compression)
		rowBytes := int(opts.width) * int(opts.depth) / 8
		if opts.depth == 1 {
			rowBytes = (int(opts.width) + 7) / 8
		}
		if opts.compression == 0 {
			for _, pl := range opts.planes {
				buf.Write(pl)
			}
		} else if opts.compression == 1 {
			var compRows [][]byte
			for _, pl := range opts.planes {
				for y := 0; y < int(opts.height); y++ {
					row := pl[y*rowBytes : (y+1)*rowBytes]
					compRows = append(compRows, packBitsEncodeRow(row))
				}
			}
			for _, cr := range compRows {
				if opts.version == 1 {
					binary.Write(&buf, binary.BigEndian, uint16(len(cr)))
				} else {
					binary.Write(&buf, binary.BigEndian, uint32(len(cr)))
				}
			}
			for _, cr := range compRows {
				buf.Write(cr)
			}
		}
	}

	return buf.Bytes()
}

func TestPSDRawRGBAndThumb(t *testing.T) {
	ctx := context.Background()
	w, h := 16, 12
	rPlane := bytes.Repeat([]byte{240}, w*h)
	gPlane := bytes.Repeat([]byte{60}, w*h)
	bPlane := bytes.Repeat([]byte{30}, w*h)
	thumb := makeJPEGBytes(t, 40, 30, color.RGBA{R: 10, G: 200, B: 20, A: 255})

	data := buildSyntheticPSD(synthPSDOpts{
		version:     1,
		channels:    3,
		width:       uint32(w),
		height:      uint32(h),
		depth:       8,
		colorMode:   3, // RGB
		dpi:         300,
		xmpCreator:  "Adobe Photoshop 2025",
		thumbJPEG:   thumb,
		compression: 0,
		planes:      [][]byte{rPlane, gPlane, bPlane},
	})
	f := makeTempFile(t, "hero.psd", data)

	info, err := InspectAdobe(ctx, f, "hero.psd")
	if err != nil {
		t.Fatalf("InspectAdobe PSD: %v", err)
	}
	if info.Format != "PSD" || info.Width != w || info.Height != h || info.ColorMode != "RGB" || info.Depth != 8 || info.Channels != 3 {
		t.Fatalf("unexpected PSD info: %+v", info)
	}
	if info.ResolutionDPI != 300 || info.Creator != "Adobe Photoshop 2025" || !info.HasPreview {
		t.Fatalf("unexpected PSD resources: %+v", info)
	}

	// Full render (>384) -> decodes composite (16x12, reddish)
	full, err := RenderAdobe(ctx, f, "hero.psd", 1200)
	if err != nil {
		t.Fatalf("RenderAdobe PSD full: %v", err)
	}
	if full.Width != w || full.Height != h {
		t.Fatalf("full dims=(%d,%d), want (%d,%d)", full.Width, full.Height, w, h)
	}
	_, raw, err := DecodeDataURL(full.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL PSD full: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode full PSD png: %v", err)
	}
	r, g, b, a := img.At(0, 0).RGBA()
	if uint8(r>>8) != 240 || uint8(g>>8) != 60 || uint8(b>>8) != 30 || uint8(a>>8) != 255 {
		t.Fatalf("composite pixel=(%d,%d,%d,%d), want (240,60,30,255)", r>>8, g>>8, b>>8, a>>8)
	}

	// Thumbnail render (<=384) -> fast path uses 8BIM JPEG thumbnail (40x30, greenish)
	thumbRes, err := RenderAdobe(ctx, f, "hero.psd", 200)
	if err != nil {
		t.Fatalf("RenderAdobe PSD thumb: %v", err)
	}
	if thumbRes.Width != 40 || thumbRes.Height != 30 {
		t.Fatalf("thumb dims=(%d,%d), want (40,30) from 8BIM thumb", thumbRes.Width, thumbRes.Height)
	}
}

func TestPSDPackBitsRGBAUnicodeLayersAndGroups(t *testing.T) {
	ctx := context.Background()
	w, h := 20, 10
	rPlane := bytes.Repeat([]byte{100}, w*h)
	gPlane := bytes.Repeat([]byte{150}, w*h)
	bPlane := bytes.Repeat([]byte{200}, w*h)
	aPlane := bytes.Repeat([]byte{128}, w*h)

	data := buildSyntheticPSD(synthPSDOpts{
		version:     1,
		channels:    4,
		width:       uint32(w),
		height:      uint32(h),
		depth:       8,
		colorMode:   3,
		mergedAlpha: true,
		layers: []synthPSDLayer{
			{top: 0, left: 0, bottom: 10, right: 20, blendKey: "norm", opacity: 255, pascalName: "BG", unicodeName: "背景图层 🎨"},
			{top: 2, left: 4, bottom: 8, right: 16, blendKey: "mul ", opacity: 128, hidden: true, pascalName: "Shadow"},
			{top: 0, left: 0, bottom: 0, right: 0, blendKey: "pass", opacity: 255, pascalName: "Group 1", dividerType: 1},
			{top: 0, left: 0, bottom: 0, right: 0, blendKey: "norm", opacity: 255, pascalName: "</Layer group>", dividerType: 3},
		},
		compression: 1, // PackBits RLE
		planes:      [][]byte{rPlane, gPlane, bPlane, aPlane},
	})
	f := makeTempFile(t, "layers.psd", data)

	info, err := InspectAdobe(ctx, f, "layers.psd")
	if err != nil {
		t.Fatalf("InspectAdobe layers PSD: %v", err)
	}
	if len(info.Layers) != 3 {
		t.Fatalf("got %d layers (%+v), want 3 (divider end skipped)", len(info.Layers), info.Layers)
	}
	if info.Layers[0].Name != "背景图层 🎨" || !info.Layers[0].Visible || info.Layers[0].Opacity != 100 || info.Layers[0].Width != 20 || info.Layers[0].Height != 10 {
		t.Fatalf("layer[0] = %+v", info.Layers[0])
	}
	if info.Layers[1].Name != "Shadow" || info.Layers[1].Visible || info.Layers[1].Opacity != 50 || info.Layers[1].BlendMode != "multiply" || info.Layers[1].Width != 12 || info.Layers[1].Height != 6 {
		t.Fatalf("layer[1] = %+v", info.Layers[1])
	}
	if info.Layers[2].Name != "Group 1" || !info.Layers[2].Group || info.Layers[2].BlendMode != "pass-through" {
		t.Fatalf("layer[2] = %+v", info.Layers[2])
	}

	rendered, err := RenderAdobe(ctx, f, "layers.psd", 800)
	if err != nil {
		t.Fatalf("RenderAdobe RGBA RLE PSD: %v", err)
	}
	if rendered.Mime != "image/png" {
		t.Fatalf("RGBA PSD mime=%q, want image/png", rendered.Mime)
	}
	_, raw, err := DecodeDataURL(rendered.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL RGBA PSD: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode RGBA PSD: %v", err)
	}
	nrgba, ok := img.(*image.NRGBA)
	if !ok {
		t.Fatalf("expected *image.NRGBA from PNG, got %T", img)
	}
	c := nrgba.NRGBAAt(5, 5)
	if c.R != 100 || c.G != 150 || c.B != 200 || c.A != 128 {
		t.Fatalf("pixel=(%d,%d,%d,%d), want (100,150,200,128)", c.R, c.G, c.B, c.A)
	}
}

func TestPSDCMYKAndPSBAndFallbacks(t *testing.T) {
	ctx := context.Background()

	// 1. CMYK PSD (4 pixels: White, Red, Cyan, Black in Adobe inverted CMYK)
	cPlane := []byte{255, 255, 0, 255}
	mPlane := []byte{255, 0, 255, 255}
	yPlane := []byte{255, 0, 255, 255}
	kPlane := []byte{255, 255, 255, 0}
	cmykData := buildSyntheticPSD(synthPSDOpts{
		version:     1,
		channels:    4,
		width:       4,
		height:      1,
		depth:       8,
		colorMode:   4, // CMYK
		compression: 0,
		planes:      [][]byte{cPlane, mPlane, yPlane, kPlane},
	})
	fCMYK := makeTempFile(t, "print.psd", cmykData)
	infoCMYK, err := InspectAdobe(ctx, fCMYK, "print.psd")
	if err != nil || infoCMYK.ColorMode != "CMYK" || !infoCMYK.HasPreview {
		t.Fatalf("InspectAdobe CMYK: info=%+v err=%v", infoCMYK, err)
	}
	resCMYK, err := RenderAdobe(ctx, fCMYK, "print.psd", 800)
	if err != nil {
		t.Fatalf("RenderAdobe CMYK: %v", err)
	}
	_, rawCMYK, err := DecodeDataURL(resCMYK.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL CMYK: %v", err)
	}
	imgCMYK, _, err := image.Decode(bytes.NewReader(rawCMYK))
	if err != nil {
		t.Fatalf("decode CMYK png: %v", err)
	}
	wantRGB := [][3]uint8{
		{255, 255, 255}, // White
		{255, 0, 0},     // Red
		{0, 255, 255},   // Cyan
		{0, 0, 0},       // Black
	}
	for x, want := range wantRGB {
		r, g, b, _ := imgCMYK.At(x, 0).RGBA()
		if uint8(r>>8) != want[0] || uint8(g>>8) != want[1] || uint8(b>>8) != want[2] {
			t.Fatalf("CMYK pixel[%d]=(%d,%d,%d), want %v", x, r>>8, g>>8, b>>8, want)
		}
	}

	// 2. PSB v2 (64-bit layer lengths, 4-byte RLE row counts, 16-bit RGB)
	w, h := 8, 8
	r16 := make([]byte, w*h*2)
	g16 := make([]byte, w*h*2)
	b16 := make([]byte, w*h*2)
	for i := 0; i < w*h; i++ {
		r16[i*2] = 0x11
		g16[i*2] = 0x88
		b16[i*2] = 0xEE
	}
	psbData := buildSyntheticPSD(synthPSDOpts{
		version:   2,
		channels:  3,
		width:     uint32(w),
		height:    uint32(h),
		depth:     16,
		colorMode: 3,
		layers: []synthPSDLayer{
			{top: 0, left: 0, bottom: 8, right: 8, blendKey: "scrn", opacity: 255, pascalName: "PSBLayer", unicodeName: "大图层"},
		},
		compression: 1,
		planes:      [][]byte{r16, g16, b16},
	})
	fPSB := makeTempFile(t, "huge.psb", psbData)
	infoPSB, err := InspectAdobe(ctx, fPSB, "huge.psb")
	if err != nil {
		t.Fatalf("InspectAdobe PSB: %v", err)
	}
	if infoPSB.Format != "PSB" || infoPSB.Depth != 16 || len(infoPSB.Layers) != 1 || infoPSB.Layers[0].Name != "大图层" || infoPSB.Layers[0].BlendMode != "screen" {
		t.Fatalf("unexpected PSB info: %+v", infoPSB)
	}
	resPSB, err := RenderAdobe(ctx, fPSB, "huge.psb", 800)
	if err != nil {
		t.Fatalf("RenderAdobe PSB: %v", err)
	}
	_, rawPSB, err := DecodeDataURL(resPSB.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL PSB: %v", err)
	}
	imgPSB, _, _ := image.Decode(bytes.NewReader(rawPSB))
	r, g, b, _ := imgPSB.At(0, 0).RGBA()
	if uint8(r>>8) != 0x11 || uint8(g>>8) != 0x88 || uint8(b>>8) != 0xEE {
		t.Fatalf("PSB 16-bit pixel=(%x,%x,%x), want (11,88,ee)", r>>8, g>>8, b>>8)
	}

	// 3. Oversize canvas (25000x25000) + corrupt layer section -> falls back safely to 8BIM thumbnail
	thumb := makeJPEGBytes(t, 64, 48, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	hugeFallback := buildSyntheticPSD(synthPSDOpts{
		version:       2,
		channels:      3,
		width:         25000,
		height:        25000,
		depth:         8,
		colorMode:     3,
		thumbJPEG:     thumb,
		corruptLayers: true,
	})
	fHuge := makeTempFile(t, "billboard.psb", hugeFallback)
	infoHuge, err := InspectAdobe(ctx, fHuge, "billboard.psb")
	if err != nil || !infoHuge.HasPreview || infoHuge.Width != 25000 {
		t.Fatalf("InspectAdobe huge fallback: info=%+v err=%v", infoHuge, err)
	}
	resHuge, err := RenderAdobe(ctx, fHuge, "billboard.psb", 1200)
	if err != nil {
		t.Fatalf("RenderAdobe huge fallback: %v", err)
	}
	if resHuge.Width != 64 || resHuge.Height != 48 {
		t.Fatalf("huge fallback dims=(%d,%d), want (64,48)", resHuge.Width, resHuge.Height)
	}
}

func TestAdobeAIAndINDD(t *testing.T) {
	ctx := context.Background()
	previewJPG := makeJPEGBytes(t, 128, 96, color.RGBA{R: 220, G: 140, B: 20, A: 255})
	b64 := base64.StdEncoding.EncodeToString(previewJPG)
	// Insert XMP &#xA; line breaks inside base64 just like real Adobe apps do.
	wrappedB64 := b64[:32] + "&#xA;" + b64[32:64] + "\n" + b64[64:]

	// 1. PDF-compatible .ai with DSC + PDF pages + XMP fallback
	aiPDF := strings.Join([]string{
		"%PDF-1.6",
		"%!PS-Adobe-3.0",
		"%%Creator: Adobe Illustrator 28.0",
		"%%BoundingBox: 0 0 612 792",
		"1 0 obj << /Type /Pages /Count 2 >> endobj",
		"2 0 obj << /Type /Page /MediaBox [0 0 612 792] >> endobj",
		"3 0 obj << /Type /Page /MediaBox [0 0 612 792] >> endobj",
		`<x:xmpmeta><rdf:RDF><rdf:Description><xmpGImg:image>` + wrappedB64 + `</xmpGImg:image></rdf:Description></rdf:RDF></x:xmpmeta>`,
	}, "\n")
	fAIPDF := makeTempFile(t, "vector.ai", []byte(aiPDF))
	infoAI, err := InspectAdobe(ctx, fAIPDF, "vector.ai")
	if err != nil {
		t.Fatalf("InspectAdobe AI PDF: %v", err)
	}
	if infoAI.Format != "AI" || infoAI.Width != 612 || infoAI.Height != 792 || infoAI.Pages != 2 || infoAI.Creator != "Adobe Illustrator 28.0" || !infoAI.HasPreview {
		t.Fatalf("unexpected AI PDF info: %+v", infoAI)
	}
	resAI, err := RenderAdobe(ctx, fAIPDF, "vector.ai", 600)
	if err != nil {
		t.Fatalf("RenderAdobe AI PDF fallback: %v", err)
	}
	if resAI.Width != 128 || resAI.Height != 96 {
		t.Fatalf("AI render dims=(%d,%d), want (128,96)", resAI.Width, resAI.Height)
	}
	if _, _, err := DecodeDataURL(resAI.DataURL); err != nil {
		t.Fatalf("DecodeDataURL AI: %v", err)
	}

	// 2. Legacy non-PDF .ai with XMP preview
	aiLegacy := "%!PS-Adobe-3.0\n%%Creator: Adobe Illustrator 9.0\n%%BoundingBox: 10 20 310 220\n<xmpGImg:image>" + wrappedB64 + "</xmpGImg:image>\n"
	fAILegacy := makeTempFile(t, "legacy.ai", []byte(aiLegacy))
	infoLegacy, err := InspectAdobe(ctx, fAILegacy, "legacy.ai")
	if err != nil {
		t.Fatalf("InspectAdobe legacy AI: %v", err)
	}
	if infoLegacy.Width != 300 || infoLegacy.Height != 200 || !infoLegacy.HasPreview {
		t.Fatalf("unexpected legacy AI info: %+v", infoLegacy)
	}
	if _, err := RenderAdobe(ctx, fAILegacy, "legacy.ai", 300); err != nil {
		t.Fatalf("RenderAdobe legacy AI: %v", err)
	}

	// 3. Adobe InDesign .indd with InDesign magic + XMP packet
	var inddBuf bytes.Buffer
	inddBuf.Write(inddMagic)
	inddBuf.Write(make([]byte, 512))
	inddBuf.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF><rdf:Description>`)
	inddBuf.WriteString(`<xmp:CreatorTool>Adobe InDesign 19.2</xmp:CreatorTool>`)
	inddBuf.WriteString(`<xmpTPg:NPages>16</xmpTPg:NPages>`)
	inddBuf.WriteString(`<xmpGImg:width>128</xmpGImg:width>`)
	inddBuf.WriteString(`<xmpGImg:height>96</xmpGImg:height>`)
	inddBuf.WriteString(`<xmpGImg:image>` + wrappedB64 + `</xmpGImg:image>`)
	inddBuf.WriteString(`</rdf:Description></rdf:RDF></x:xmpmeta>`)

	fINDD := makeTempFile(t, "magazine.indd", inddBuf.Bytes())
	infoINDD, err := InspectAdobe(ctx, fINDD, "magazine.indd")
	if err != nil {
		t.Fatalf("InspectAdobe INDD: %v", err)
	}
	if infoINDD.Format != "INDD" || infoINDD.Width != 128 || infoINDD.Height != 96 || infoINDD.Pages != 16 || infoINDD.Creator != "Adobe InDesign 19.2" || !infoINDD.HasPreview {
		t.Fatalf("unexpected INDD info: %+v", infoINDD)
	}
	resINDD, err := RenderAdobe(ctx, fINDD, "magazine.indd", 80)
	if err != nil {
		t.Fatalf("RenderAdobe INDD: %v", err)
	}
	if resINDD.Width != 80 || resINDD.Height != 60 {
		t.Fatalf("INDD scaled dims=(%d,%d), want (80,60)", resINDD.Width, resINDD.Height)
	}
	if _, _, err := DecodeDataURL(resINDD.DataURL); err != nil {
		t.Fatalf("DecodeDataURL INDD: %v", err)
	}
}

func TestPSDIndexedGrayscaleAndBGRThumb(t *testing.T) {
	ctx := context.Background()

	// 1. Indexed color PSD (768-byte non-interleaved palette: 256R, 256G, 256B)
	pal := make([]byte, 768)
	pal[0], pal[256+0], pal[512+0] = 12, 34, 56
	pal[1], pal[256+1], pal[512+1] = 200, 150, 100
	idxData := buildSyntheticPSD(synthPSDOpts{
		version:     1,
		channels:    1,
		width:       2,
		height:      1,
		depth:       8,
		colorMode:   2, // Indexed
		palette:     pal,
		compression: 0,
		planes:      [][]byte{{0, 1}},
	})
	fIdx := makeTempFile(t, "indexed.psd", idxData)
	resIdx, err := RenderAdobe(ctx, fIdx, "indexed.psd", 800)
	if err != nil {
		t.Fatalf("RenderAdobe indexed PSD: %v", err)
	}
	_, rawIdx, err := DecodeDataURL(resIdx.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL indexed PSD: %v", err)
	}
	imgIdx, _, _ := image.Decode(bytes.NewReader(rawIdx))
	r0, g0, b0, _ := imgIdx.At(0, 0).RGBA()
	r1, g1, b1, _ := imgIdx.At(1, 0).RGBA()
	if uint8(r0>>8) != 12 || uint8(g0>>8) != 34 || uint8(b0>>8) != 56 {
		t.Fatalf("indexed[0]=(%d,%d,%d), want (12,34,56)", r0>>8, g0>>8, b0>>8)
	}
	if uint8(r1>>8) != 200 || uint8(g1>>8) != 150 || uint8(b1>>8) != 100 {
		t.Fatalf("indexed[1]=(%d,%d,%d), want (200,150,100)", r1>>8, g1>>8, b1>>8)
	}

	// 2. Grayscale 16-bit PSD
	grayData := buildSyntheticPSD(synthPSDOpts{
		version:     1,
		channels:    1,
		width:       2,
		height:      1,
		depth:       16,
		colorMode:   1, // Grayscale
		compression: 0,
		planes:      [][]byte{{0x40, 0x00, 0xC0, 0xFF}},
	})
	fGray := makeTempFile(t, "gray16.psd", grayData)
	resGray, err := RenderAdobe(ctx, fGray, "gray16.psd", 800)
	if err != nil {
		t.Fatalf("RenderAdobe grayscale 16-bit PSD: %v", err)
	}
	_, rawGray, _ := DecodeDataURL(resGray.DataURL)
	imgGray, _, _ := image.Decode(bytes.NewReader(rawGray))
	gr0, _, _, _ := imgGray.At(0, 0).RGBA()
	gr1, _, _, _ := imgGray.At(1, 0).RGBA()
	if uint8(gr0>>8) != 0x40 || uint8(gr1>>8) != 0xC0 {
		t.Fatalf("gray16=(%x,%x), want (40,c0)", gr0>>8, gr1>>8)
	}

	// 3. Photoshop 4.0 BGR thumbnail (resource 1033) swaps R and B
	bgrThumb := makeJPEGBytes(t, 32, 32, color.RGBA{R: 10, G: 20, B: 230, A: 255})
	psd1033 := buildSyntheticPSD(synthPSDOpts{
		version:    1,
		channels:   3,
		width:      25000,
		height:     25000,
		depth:      8,
		colorMode:  3,
		thumbJPEG:  bgrThumb,
		thumbResID: 1033,
	})
	f1033 := makeTempFile(t, "ps4.psd", psd1033)
	res1033, err := RenderAdobe(ctx, f1033, "ps4.psd", 200)
	if err != nil {
		t.Fatalf("RenderAdobe 1033 BGR thumb: %v", err)
	}
	_, raw1033, _ := DecodeDataURL(res1033.DataURL)
	img1033, _, _ := image.Decode(bytes.NewReader(raw1033))
	rr, _, bb, _ := img1033.At(16, 16).RGBA()
	// Original JPEG had R~10, B~230; after BGR->RGB swap, R should be high (>200) and B low (<40).
	if uint8(rr>>8) < 200 || uint8(bb>>8) > 40 {
		t.Fatalf("1033 BGR swap failed: R=%d B=%d", rr>>8, bb>>8)
	}
}

func TestDownsampleAndEncodeDataURL(t *testing.T) {
	// Never upscales
	small := image.NewRGBA(image.Rect(0, 0, 50, 40))
	out := downsample(small, 500)
	if out.Bounds().Dx() != 50 || out.Bounds().Dy() != 40 {
		t.Fatalf("downsample upscaled small image to %v", out.Bounds())
	}

	// Clamps maxDim to [64, 2400]
	if clampMaxDim(0) != 1800 || clampMaxDim(10) != 64 || clampMaxDim(9999) != 2400 {
		t.Fatalf("clampMaxDim unexpected results: %d %d %d", clampMaxDim(0), clampMaxDim(10), clampMaxDim(9999))
	}

	// Large opaque image with preferJPEG=true encodes as JPEG
	big := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			big.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 100, A: 255})
		}
	}
	mime, du, w, h, err := encodeDataURL(big, true)
	if err != nil {
		t.Fatalf("encodeDataURL big opaque: %v", err)
	}
	if mime != "image/jpeg" || w != 300 || h != 200 {
		t.Fatalf("got (%s, %dx%d), want (image/jpeg, 300x200)", mime, w, h)
	}
	if _, _, err := DecodeDataURL(du); err != nil {
		t.Fatalf("DecodeDataURL big opaque: %v", err)
	}
}

