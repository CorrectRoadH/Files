package media

import (
	"os"
	"path/filepath"
	"strings"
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
