package media

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	maxCacheEntries = 4000
	maxCacheBytes   = 256 << 20
)

var cacheMu sync.Mutex

func cacheDir() string {
	if dir := strings.TrimSpace(os.Getenv("FILES_CACHE_DIR")); dir != "" {
		return filepath.Join(dir, "thumbnails")
	}
	return ""
}

func cacheKey(file *os.File, name string) (string, bool) {
	if file == nil {
		return "", false
	}
	var st unix.Statx_t
	if err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &st); err != nil {
		return "", false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size == 0 {
		return "", false
	}
	ext := strings.ToLower(filepath.Ext(name))
	raw := fmt.Sprintf("v1:%d:%d:%d:%d:%d:%d:%s",
		st.Dev_major, st.Dev_minor, st.Ino, st.Size, st.Mtime.Sec, st.Mtime.Nsec, ext)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]) + ".png", true
}

func readThumbCache(key string) ([]byte, bool) {
	dir := cacheDir()
	if dir == "" || key == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil || len(data) == 0 || len(data) > 1<<20 {
		return nil, false
	}
	return data, true
}

func writeThumbCache(key string, data []byte) {
	dir := cacheDir()
	if dir == "" || key == "" || len(data) == 0 || len(data) > 1<<20 {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	tmp := filepath.Join(dir, ".tmp-"+rand.Text())
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return
	}
	dst := filepath.Join(dir, key)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return
	}
	pruneThumbCache(dir)
}

func pruneThumbCache(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name  string
		size  int64
		mtime int64
	}
	var list []item
	var total int64
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, item{name: e.Name(), size: info.Size(), mtime: info.ModTime().UnixNano()})
		total += info.Size()
	}
	if len(list) <= maxCacheEntries && total <= maxCacheBytes {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mtime < list[j].mtime })
	for _, it := range list {
		if len(list) <= maxCacheEntries*3/4 && total <= maxCacheBytes*3/4 {
			break
		}
		if os.Remove(filepath.Join(dir, it.name)) == nil {
			total -= it.size
			list = list[1:]
		}
	}
}
