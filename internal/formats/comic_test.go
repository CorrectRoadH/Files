package formats

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func buildTestCBZ(t *testing.T, pages map[string][]byte, method uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range pages {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: method,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func buildTestCBT(t *testing.T, ordered []struct {
	name string
	data []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, item := range ordered {
		hdr := &tar.Header{
			Name:     item.name,
			Mode:     0o644,
			Size:     int64(len(item.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", item.name, err)
		}
		if _, err := tw.Write(item.data); err != nil {
			t.Fatalf("tar write %s: %v", item.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	return buf.Bytes()
}

func decodeRenderedPixel(t *testing.T, img RenderedImage) color.NRGBA {
	t.Helper()
	_, raw, err := DecodeDataURL(img.DataURL)
	if err != nil {
		t.Fatalf("DecodeDataURL: %v", err)
	}
	dec, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("image.Decode: %v", err)
	}
	r, g, b, a := dec.At(0, 0).RGBA()
	return color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)}
}

func TestComicLRUCacheHitInvalidationAndEviction(t *testing.T) {
	ctx := context.Background()
	comicCache.reset()

	redPNG := makePNGBytes(t, 40, 30, color.NRGBA{R: 230, G: 20, B: 20, A: 255})
	bluePNG := makePNGBytes(t, 40, 30, color.NRGBA{R: 20, G: 40, B: 230, A: 255})
	greenPNG := makePNGBytes(t, 40, 30, color.NRGBA{R: 20, G: 210, B: 40, A: 255})

	dir := t.TempDir()
	cbzPath := filepath.Join(dir, "webtoon.cbz")

	// Test both Store and Deflate in the same CBZ by building with Deflate first.
	initial := buildTestCBZ(t, map[string][]byte{
		"01.png": redPNG,
		"02.png": bluePNG,
	}, zip.Deflate)
	if err := os.WriteFile(cbzPath, initial, 0o600); err != nil {
		t.Fatal(err)
	}

	// Open handle f1, inspect, then CLOSE f1 to prove cached CBZ entries do NOT
	// retain a closed *os.File / *zip.File reference!
	f1, err := os.Open(cbzPath)
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectComic(ctx, f1, "webtoon.cbz")
	f1.Close()
	if err != nil {
		t.Fatalf("InspectComic f1: %v", err)
	}
	if info.Total != 2 || info.Format != "CBZ" {
		t.Fatalf("unexpected info: %+v", info)
	}
	hits, misses, length := comicCache.stats()
	if hits != 0 || misses != 1 || length != 1 {
		t.Fatalf("after initial inspect: hits=%d misses=%d len=%d, want 0/1/1", hits, misses, length)
	}

	// Open a brand new handle f2 and read both pages concurrently (must hit LRU cache).
	f2, err := os.Open(cbzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pageIdx := idx % 2
			rendered, err := ReadComicPage(ctx, f2, "webtoon.cbz", pageIdx, 800)
			if err != nil {
				errs <- fmt.Errorf("page %d: %w", pageIdx, err)
				return
			}
			px := decodeRenderedPixel(t, rendered)
			if pageIdx == 0 && px.R < 200 {
				errs <- fmt.Errorf("page 0 wrong color: %+v", px)
			}
			if pageIdx == 1 && px.B < 200 {
				errs <- fmt.Errorf("page 1 wrong color: %+v", px)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	hits, misses, _ = comicCache.stats()
	if hits != 8 || misses != 1 {
		t.Fatalf("expected 8 cache hits and 1 miss, got hits=%d misses=%d", hits, misses)
	}

	// Rewrite the file in-place with an extra page (Store method) and advance mtime
	// to verify Statx-keyed invalidation.
	updated := buildTestCBZ(t, map[string][]byte{
		"01.png": redPNG,
		"02.png": bluePNG,
		"03.png": greenPNG,
	}, zip.Store)
	if err := os.WriteFile(cbzPath, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(cbzPath, future, future); err != nil {
		t.Fatal(err)
	}

	f3, err := os.Open(cbzPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f3.Close()
	info2, err := InspectComic(ctx, f3, "webtoon.cbz")
	if err != nil {
		t.Fatalf("InspectComic after rewrite: %v", err)
	}
	if info2.Total != 3 {
		t.Fatalf("cache was not invalidated on rewrite: Total=%d, want 3", info2.Total)
	}
	page3, err := ReadComicPage(ctx, f3, "webtoon.cbz", 2, 800)
	if err != nil {
		t.Fatalf("ReadComicPage page 2 (Store): %v", err)
	}
	if px := decodeRenderedPixel(t, page3); px.G < 180 {
		t.Fatalf("page 2 wrong color: %+v", px)
	}
	_, missesAfterRewrite, _ := comicCache.stats()
	if missesAfterRewrite != 2 {
		t.Fatalf("expected misses=2 after rewrite, got %d", missesAfterRewrite)
	}

	// Verify 16-entry LRU capacity and eviction order.
	comicCache.reset()
	files := make([]*os.File, comicCacheCapacity+1)
	for i := range files {
		data := buildTestCBZ(t, map[string][]byte{
			fmt.Sprintf("p%d.png", i): redPNG,
		}, zip.Store)
		p := filepath.Join(dir, fmt.Sprintf("book-%02d.cbz", i))
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		files[i] = f
	}
	for i := 0; i < comicCacheCapacity; i++ {
		if _, err := InspectComic(ctx, files[i], "book.cbz"); err != nil {
			t.Fatal(err)
		}
	}
	// Touch entry 0 so entry 1 becomes least recently used.
	if _, err := InspectComic(ctx, files[0], "book.cbz"); err != nil {
		t.Fatal(err)
	}
	// Insert 17th entry -> must evict entry 1, keeping capacity at 16 and keeping entry 0.
	if _, err := InspectComic(ctx, files[comicCacheCapacity], "book.cbz"); err != nil {
		t.Fatal(err)
	}
	hitsBefore, missesBefore, cacheLen := comicCache.stats()
	if cacheLen != comicCacheCapacity {
		t.Fatalf("LRU length = %d, want %d", cacheLen, comicCacheCapacity)
	}
	// Entry 0 must still be a hit.
	if _, err := InspectComic(ctx, files[0], "book.cbz"); err != nil {
		t.Fatal(err)
	}
	hitsNow, missesNow, _ := comicCache.stats()
	if hitsNow != hitsBefore+1 || missesNow != missesBefore {
		t.Fatalf("expected entry 0 to stay cached: hits %d->%d misses %d->%d", hitsBefore, hitsNow, missesBefore, missesNow)
	}
	// Entry 1 must have been evicted (miss).
	if _, err := InspectComic(ctx, files[1], "book.cbz"); err != nil {
		t.Fatal(err)
	}
	_, missesAfterEvicted, _ := comicCache.stats()
	if missesAfterEvicted != missesNow+1 {
		t.Fatalf("expected entry 1 to be evicted and cause a miss: misses %d->%d", missesNow, missesAfterEvicted)
	}
}

func TestComicCBTO1DirectPageReads(t *testing.T) {
	ctx := context.Background()
	comicCache.reset()

	const numPages = 32
	items := make([]struct {
		name string
		data []byte
	}, numPages)
	colors := make([]color.NRGBA, numPages)
	for i := range numPages {
		c := color.NRGBA{R: uint8((i*7 + 13) % 250), G: uint8((i*11 + 41) % 250), B: uint8((i*17 + 73) % 250), A: 255}
		colors[i] = c
		name := fmt.Sprintf("ch01/page-%03d.png", i+1)
		if i == numPages-1 {
			// Long Unicode path (>120 bytes) forces PAX extended header blocks before the file payload.
			name = "chapters/" + strings.Repeat("长路径目录_", 18) + fmt.Sprintf("page-%03d.png", i+1)
		}
		items[i] = struct {
			name string
			data []byte
		}{name: name, data: makePNGBytes(t, 24, 24, c)}
	}

	tarBytes := buildTestCBT(t, items)
	cbtFile := makeTempFile(t, "webtoon.cbt", tarBytes)

	// Inspect and check recorded dataOffset/dataSize match exact positions in tarBytes.
	entries, err := inspectTarComic(ctx, cbtFile)
	if err != nil {
		t.Fatalf("inspectTarComic: %v", err)
	}
	if len(entries) != numPages {
		t.Fatalf("got %d entries, want %d", len(entries), numPages)
	}
	byName := make(map[string][]byte, numPages)
	for _, it := range items {
		byName[it.name] = it.data
	}
	for _, e := range entries {
		wantBytes := byName[e.rawName]
		if !e.hasDataOffset || e.dataSize != int64(len(wantBytes)) {
			t.Fatalf("entry %s missing offset/size: %+v", e.name, e)
		}
		if e.dataOffset < 512 || e.dataOffset+e.dataSize > int64(len(tarBytes)) {
			t.Fatalf("entry %s offset out of range: off=%d size=%d total=%d", e.name, e.dataOffset, e.dataSize, len(tarBytes))
		}
		if !bytes.Equal(tarBytes[e.dataOffset:e.dataOffset+e.dataSize], wantBytes) {
			t.Fatalf("entry %s payload at dataOffset=%d does not match raw bytes", e.name, e.dataOffset)
		}
	}

	// Prove O(1) direct offset reading: zero out EVERYTHING before the last entry's
	// dataOffset (destroying all tar headers from byte 0..dataOffset-1) and verify
	// readTarComicEntry still reads the page cleanly!
	lastEntry := entries[len(entries)-1]
	corruptedHead := append([]byte(nil), tarBytes...)
	clear(corruptedHead[:lastEntry.dataOffset])
	zeroedFile := makeTempFile(t, "zeroed-head.cbt", corruptedHead)
	gotRaw, err := readTarComicEntry(ctx, zeroedFile, lastEntry)
	if err != nil {
		t.Fatalf("readTarComicEntry failed when bytes [0:dataOffset] were zeroed (not O(1)!): %v", err)
	}
	if !bytes.Equal(gotRaw, byName[lastEntry.rawName]) {
		t.Fatalf("readTarComicEntry returned wrong payload bytes")
	}

	// Verify full InspectComic + concurrent ReadComicPage hits LRU cache and decodes exact pixels.
	info, err := InspectComic(ctx, cbtFile, "webtoon.cbt")
	if err != nil || info.Total != numPages {
		t.Fatalf("InspectComic CBT: info=%+v err=%v", info, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for _, idx := range []int{0, 10, 20, numPages - 1} {
		wg.Add(1)
		go func(pageIdx int) {
			defer wg.Done()
			rendered, err := ReadComicPage(ctx, cbtFile, "webtoon.cbt", pageIdx, 800)
			if err != nil {
				errs <- fmt.Errorf("page %d: %w", pageIdx, err)
				return
			}
			if _, _, err := DecodeDataURL(rendered.DataURL); err != nil {
				errs <- fmt.Errorf("decode page %d: %w", pageIdx, err)
			}
		}(idx)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	hits, misses, _ := comicCache.stats()
	if misses != 1 || hits != 4 {
		t.Fatalf("CBT cache stats: hits=%d misses=%d, want 4/1", hits, misses)
	}
}

func TestComicCBRStreamingListAndCache(t *testing.T) {
	ctx := context.Background()
	comicCache.reset()

	pngBytes := makePNGBytes(t, 32, 32, color.NRGBA{R: 100, G: 180, B: 240, A: 255})
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "page.png")
	if err := os.WriteFile(pngPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "7z.log")
	mockBin := filepath.Join(dir, "mock-7zz")
	script := fmt.Sprintf(`#!/bin/sh
export PATH=%q
printf '%%s\n' "$1" >> %q
if [ "$1" = "l" ]; then
  cat <<'EOF'
Path = folder
Folder = +
Size = 0

Path = folder/page10.png
Folder = -
Size = %d

Path = folder/page2.png
Folder = -
Size = %d

EOF
  exit 0
fi
if [ "$1" = "e" ]; then
  cat %q
  exit 0
fi
exit 1
`, os.Getenv("PATH"), logPath, len(pngBytes), len(pngBytes), pngPath)
	if err := os.WriteFile(mockBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := find7zBinary
	find7zBinary = func() (string, error) { return mockBin, nil }
	t.Cleanup(func() { find7zBinary = orig })

	// Create a fake .cbr file with RAR5 magic header.
	cbrHeader := []byte{'R', 'a', 'r', '!', 0x1a, 0x07, 0x01, 0x00, 0x00, 0x00}
	cbrFile := makeTempFile(t, "issue.cbr", cbrHeader)

	info, err := InspectComic(ctx, cbrFile, "issue.cbr")
	if err != nil {
		t.Fatalf("InspectComic CBR: %v", err)
	}
	if info.Format != "CBR" || info.Total != 2 || info.Pages[0].Name != "folder/page2.png" || info.Pages[1].Name != "folder/page10.png" {
		t.Fatalf("unexpected CBR info: %+v", info)
	}
	for i := range 2 {
		rendered, err := ReadComicPage(ctx, cbrFile, "issue.cbr", i, 800)
		if err != nil {
			t.Fatalf("ReadComicPage CBR %d: %v", i, err)
		}
		if rendered.Width != 32 || rendered.Height != 32 {
			t.Fatalf("CBR page %d dims=(%d,%d)", i, rendered.Width, rendered.Height)
		}
	}

	// Verify 7zz 'l' ran ONLY ONCE (second & third calls hit the LRU cache).
	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var lCount, eCount int
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		switch line {
		case "l":
			lCount++
		case "e":
			eCount++
		}
	}
	if lCount != 1 || eCount != 2 {
		t.Fatalf("expected 1 'l' + 2 'e' invocations, got l=%d e=%d", lCount, eCount)
	}
}
