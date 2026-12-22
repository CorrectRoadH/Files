package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestThumbCacheIsolation(t *testing.T) {
	data := t.TempDir()
	private := t.TempDir()
	t.Setenv("FILES_ROOT", data)
	key := strings.Repeat("a", 64) + ".png"
	alias := filepath.Join(private, "alias")
	if err := os.Symlink(data, alias); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"", "relative", data, filepath.Join(data, "subdir"), alias} {
		t.Setenv("FILES_CACHE_DIR", base)
		writeThumbCache(key, []byte("private image"))
		if _, ok := readThumbCache(key); ok {
			t.Fatal("cache exposed", base)
		}
	}
	if files, err := os.ReadDir(data); err != nil || len(files) != 0 {
		t.Fatal("modified file root", files, err)
	}

	t.Setenv("FILES_CACHE_DIR", private)
	dir := filepath.Join(private, "thumbnails")
	if err := os.Symlink(data, dir); err != nil {
		t.Fatal(err)
	}
	writeThumbCache(key, []byte("private image"))
	if files, err := os.ReadDir(data); err != nil || len(files) != 0 {
		t.Fatal("followed cache symlink", files, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	writeThumbCache(key, []byte("cached"))
	if b, ok := readThumbCache(key); !ok || string(b) != "cached" {
		t.Fatal("missing cache hit")
	}
	link := strings.Repeat("b", 64) + ".png"
	if err := os.Symlink(key, filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	if _, ok := readThumbCache(link); ok {
		t.Fatal("followed cache file symlink")
	}
	// Sparse files trigger size-based eviction without filling the test disk.
	unrelated := filepath.Join(dir, "holiday.png")
	if err := os.WriteFile(unrelated, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{unrelated, filepath.Join(dir, key)} {
		if err := os.Truncate(file, maxCacheBytes+1); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := readThumbCache(key); ok {
		t.Fatal("oversized entry returned")
	}
	cache := openThumbCache(false)
	if cache == nil {
		t.Fatal("failed to open cache")
	}
	defer cache.Close()
	pruneThumbCache(cache)
	if _, err := os.Lstat(filepath.Join(dir, key)); !os.IsNotExist(err) {
		t.Fatal("failed to evict own entry", err)
	}
	for _, file := range []string{unrelated, filepath.Join(dir, link)} {
		if _, err := os.Lstat(file); err != nil {
			t.Fatal("evicted unrelated entry", err)
		}
	}
}

func TestThumbCacheKeyTracksRewrites(t *testing.T) {
	f := fixture(t, "old")
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	before, ok := cacheKey(f, "image.png")
	if !ok {
		t.Fatal("missing initial cache key")
	}
	// Preserve size and mtime as some import tools do.
	time.Sleep(5 * time.Millisecond)
	if _, err := f.WriteAt([]byte("new"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(f.Name(), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if after, ok := cacheKey(f, "image.png"); !ok || after == before {
		t.Fatal("stale cache key")
	}
}

func TestThumbCachePinnedRootEnvSwitchAndSingleflight(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	t.Setenv("FILES_ROOT", "")
	t.Setenv("FILES_CACHE_DIR", dir1)

	key := strings.Repeat("c", 64) + ".png"
	writeThumbCache(key, []byte("from-dir1"))
	if b, ok := readThumbCache(key); !ok || string(b) != "from-dir1" {
		t.Fatalf("expected hit from dir1, got ok=%v data=%q", ok, b)
	}

	// Switching FILES_CACHE_DIR transparently invalidates the cached *os.Root.
	t.Setenv("FILES_CACHE_DIR", dir2)
	if _, ok := readThumbCache(key); ok {
		t.Fatal("stale cached root leaked hit across FILES_CACHE_DIR switch")
	}
	writeThumbCache(key, []byte("from-dir2"))
	if b, ok := readThumbCache(key); !ok || string(b) != "from-dir2" {
		t.Fatalf("expected hit from dir2, got ok=%v data=%q", ok, b)
	}

	// Singleflight concurrency + ReadThumbCache miss -> Thumbnail dedup on a RAW image.
	var rawBuf bytes.Buffer
	rawBuf.WriteString("II*\x00RAWHEADER")
	srcImg := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := range 200 {
		for x := range 400 {
			srcImg.Set(x, y, color.RGBA{R: 50, G: 150, B: 220, A: 255})
		}
	}
	if err := jpeg.Encode(&rawBuf, srcImg, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	f := fixture(t, "")
	if _, err := f.Write(rawBuf.Bytes()); err != nil {
		t.Fatal(err)
	}

	if _, ok := ReadThumbCache(f, "shot.dng"); ok {
		t.Fatal("expected initial cache miss")
	}
	const workers = 8
	results := make([][]byte, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = Thumbnail(t.Context(), f, "shot.dng")
		}(i)
	}
	wg.Wait()
	for i := range workers {
		if errs[i] != nil || len(results[i]) == 0 {
			t.Fatalf("worker %d failed: err=%v len=%d", i, errs[i], len(results[i]))
		}
		if !bytes.Equal(results[i], results[0]) {
			t.Fatalf("worker %d received inconsistent thumbnail bytes", i)
		}
	}
	if cached, ok := ReadThumbCache(f, "shot.dng"); !ok || !bytes.Equal(cached, results[0]) {
		t.Fatal("expected populated cache after singleflight")
	}
}
