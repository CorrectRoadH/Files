package media

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, contents string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "authorized")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err = f.WriteString(contents); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGuards(t *testing.T) {
	f := fixture(t, "#EXTM3U\n#EXTINF:1,\nfile:///invalid\n")
	for _, name := range []string{"a.m3u8", "a.svg", "a.html", "a.mp4", "a.mkv"} {
		if _, err := Inspect(t.Context(), f, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, track := range []int{-2, -1, 65536} {
		if _, err := Subtitle(t.Context(), f, "v.mp4", track); err == nil {
			t.Errorf("accepted track %d", track)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Thumbnail(ctx, f, "a.png"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestTools(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	img := fixture(t, "")
	if err := png.Encode(img, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	if info, err := Inspect(t.Context(), img, "a.png"); err != nil || info.Streams[0].Width != 16 {
		t.Fatal(info, err)
	}
	if _, err := Thumbnail(t.Context(), img, "a.png"); err != nil {
		t.Fatal(err)
	}
	srt := fixture(t, "1\n00:00:00,100 --> 00:00:00,800\n你好\n")
	check := func(file *os.File, name string, index int) {
		t.Helper()
		b, err := Subtitle(t.Context(), file, name, index)
		if err != nil || !bytes.Contains(b, []byte("你好")) {
			t.Fatalf("%q %v", b, err)
		}
	}
	check(srt, "a.SRT", -1)
	path := filepath.Join(t.TempDir(), "sample.mkv")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "color=blue:size=160x90:duration=1",
		"-f", "lavfi", "-i", "sine=duration=1", "-i", srt.Name(),
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-metadata:s:a:1", "language=zho",
		"-c:v", "ffv1", "-c:a", "pcm_s16le", "-c:s", "srt", path)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v", log, err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	os.Remove(path)
	file.Seek(10, 0)
	info, err := Inspect(t.Context(), file, "sample.MKV")
	if err != nil || info.Duration < 0.9 || len(info.Streams) != 4 || info.Streams[2].Tags.Language != "zho" || info.Streams[3].Type != "subtitle" {
		t.Fatalf("%+v %v", info, err)
	}
	check(file, "sample.mkv", 3)
	if _, err := Subtitle(t.Context(), file, "sample.mkv", 1); err == nil {
		t.Fatal("accepted audio as subtitle")
	}
	b, err := Thumbnail(t.Context(), file, "sample.mkv")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width != 384 || cfg.Height != 216 {
		t.Fatal(cfg, err)
	}
	if _, err := run(t.Context(), file, "matroska", "ffprobe", 1, "-show_streams"); !errors.Is(err, errMedia) {
		t.Fatalf("expected errMedia on output overflow, got %v", err)
	}
	if off, _ := file.Seek(0, 1); off != 10 {
		t.Fatal("changed caller offset", off)
	}
}

func TestEPUBCoverThumbnail(t *testing.T) {
	var cover bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 600, 900))
	for y := range 900 {
		for x := range 600 {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	if err := png.Encode(&cover, img); err != nil {
		t.Fatal(err)
	}
	var epub bytes.Buffer
	zw := zip.NewWriter(&epub)
	add := func(name string, data []byte) {
		t.Helper()
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	}
	add("META-INF/container.xml", []byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))
	add("OEBPS/content.opf", []byte(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><manifest><item id="cover" href="images/cover.png" media-type="image/png" properties="cover-image"/></manifest></package>`))
	add("OEBPS/images/cover.png", cover.Bytes())
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f := fixture(t, "")
	if _, err := f.Write(epub.Bytes()); err != nil {
		t.Fatal(err)
	}
	thumb, err := Thumbnail(t.Context(), f, "book.epub")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || cfg.Width != 256 || cfg.Height != 384 {
		t.Fatalf("unexpected epub thumbnail size %+v err=%v", cfg, err)
	}
}

func TestRAWThumbnailAndCache(t *testing.T) {
	t.Setenv("FILES_CACHE_DIR", t.TempDir())
	var rawBuf bytes.Buffer
	rawBuf.WriteString("II*\x00RAWHEADERPADDING0123456789")
	srcImg := image.NewRGBA(image.Rect(0, 0, 800, 400))
	for y := range 400 {
		for x := range 800 {
			srcImg.Set(x, y, color.RGBA{R: 180, G: 90, B: 40, A: 255})
		}
	}
	if err := jpeg.Encode(&rawBuf, srcImg, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	f := fixture(t, "")
	if _, err := f.Write(rawBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	first, err := Thumbnail(t.Context(), f, "photo.dng")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(first))
	if err != nil || cfg.Width != 384 || cfg.Height != 192 {
		t.Fatalf("unexpected raw thumbnail size %+v err=%v", cfg, err)
	}
	second, err := Thumbnail(t.Context(), f, "photo.dng")
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("expected cached thumbnail hit, err=%v", err)
	}
}

func TestEPUBOversizedCoverRejected(t *testing.T) {
	// Craft a minimal valid PNG IHDR claiming 20000x20000 pixels (exceeds maxImageDim/maxImagePixel)
	// with tiny compressed size so decoding without DecodeConfig would OOM.
	var tinyPNG bytes.Buffer
	tinyPNG.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := []byte{
		0x00, 0x00, 0x4e, 0x20, // width = 20000
		0x00, 0x00, 0x4e, 0x20, // height = 20000
		8, 6, 0, 0, 0,          // 8-bit RGBA
	}
	writeChunk := func(typ string, payload []byte) {
		var hdr [4]byte
		hdr[0] = byte(len(payload) >> 24)
		hdr[1] = byte(len(payload) >> 16)
		hdr[2] = byte(len(payload) >> 8)
		hdr[3] = byte(len(payload))
		tinyPNG.Write(hdr[:])
		tinyPNG.WriteString(typ)
		tinyPNG.Write(payload)
		tinyPNG.Write([]byte{0, 0, 0, 0})
	}
	writeChunk("IHDR", ihdr)
	writeChunk("IEND", nil)

	var epub bytes.Buffer
	zw := zip.NewWriter(&epub)
	add := func(name string, data []byte) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("META-INF/container.xml", []byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))
	add("OEBPS/content.opf", []byte(`<?xml version="1.0"?><package xmlns="http://www.idpf.org/opf" version="3.0"><manifest><item id="cover" href="cover.png" media-type="image/png" properties="cover-image"/></manifest></package>`))
	add("OEBPS/cover.png", tinyPNG.Bytes())
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f := fixture(t, "")
	if _, err := f.Write(epub.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, err := Thumbnail(t.Context(), f, "bomb.epub"); err == nil {
		t.Fatal("expected oversized EPUB cover to be rejected")
	}
}

func TestSniffAndTranscode(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	path := filepath.Join(t.TempDir(), "real.mkv")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "color=red:size=160x90:duration=1",
		"-f", "lavfi", "-i", "sine=duration=1",
		"-c:v", "ffv1", "-c:a", "pcm_s16le", path)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v", log, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Even if renamed to .mp4, sniffDemuxer detects the real matroska header.
	if got := sniffDemuxer(f, "misnamed.mp4"); got != "matroska" {
		t.Fatalf("expected matroska, got %q", got)
	}
	info, err := Inspect(t.Context(), f, "misnamed.mp4")
	if err != nil || len(info.Streams) != 2 {
		t.Fatalf("inspect misnamed failed: %+v %v", info, err)
	}
	var out bytes.Buffer
	if err := Transcode(t.Context(), f, "misnamed.mp4", 0, &out); err != nil {
		t.Fatalf("transcode failed: %v", err)
	}
	if !bytes.Contains(out.Bytes()[:min(64, out.Len())], []byte("ftyp")) {
		t.Fatalf("expected fmp4 output, got %d bytes", out.Len())
	}
	if err := Transcode(t.Context(), fixture(t, "#EXTM3U\n"), "bad.m3u8", 0, &out); err == nil {
		t.Fatal("expected playlist transcode to be rejected")
	}
}
