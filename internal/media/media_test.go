package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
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
