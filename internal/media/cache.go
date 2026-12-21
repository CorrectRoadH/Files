package media

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxCacheEntries = 4000
	maxCacheBytes   = 256 << 20
	maxCacheItem    = 2 << 20
	pruneInterval   = 5 * time.Minute
	pruneEveryN     = 64
)

var (
	cacheMu          sync.Mutex
	cacheWritesSince int
	cacheLastPrune   time.Time
)

var cacheName = regexp.MustCompile(`^[0-9a-f]{64}\.png$`)

// Cache writes and eviction must stay out of the file browser. Pin the
// directory so renaming a parent cannot redirect a write or pruning pass.
func openThumbCache(create bool) *os.Root {
	base := filepath.Clean(os.Getenv("FILES_CACHE_DIR"))
	if !filepath.IsAbs(base) || base == "/" {
		return nil
	}
	path := filepath.Join(base, "thumbnails")
	if exposed := os.Getenv("FILES_ROOT"); exposed != "" {
		root, err := filepath.EvalSymlinks(exposed)
		if err != nil || !filepath.IsAbs(root) || path == root || strings.HasPrefix(path, root+"/") {
			return nil
		}
	}
	dir, err := os.OpenRoot("/")
	if err != nil {
		return nil
	}
	for part := range strings.SplitSeq(path[1:], "/") {
		info, err := dir.Lstat(part)
		if create && os.IsNotExist(err) && dir.Mkdir(part, 0700) == nil {
			info, err = dir.Lstat(part)
		}
		if err != nil || !info.IsDir() {
			dir.Close()
			return nil
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			next.Close()
			return nil
		}
		dir = next
	}
	info, err := dir.Stat(".")
	if err != nil || info.Mode().Perm()&0077 != 0 {
		dir.Close()
		return nil
	}
	return dir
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
	raw := fmt.Sprintf("v1:%d:%d:%d:%d:%d:%d:%d:%d:%s",
		st.Dev_major, st.Dev_minor, st.Ino, st.Size, st.Mtime.Sec, st.Mtime.Nsec, st.Ctime.Sec, st.Ctime.Nsec, ext)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]) + ".png", true
}

// ReadThumbCache returns a cached thumbnail for file if present.
func ReadThumbCache(file *os.File, name string) ([]byte, bool) {
	key, ok := cacheKey(file, name)
	if !ok {
		return nil, false
	}
	return readThumbCache(key)
}

// WriteThumbCache stores a thumbnail for file in the host thumbnail cache.
func WriteThumbCache(file *os.File, name string, data []byte) {
	key, ok := cacheKey(file, name)
	if !ok {
		return
	}
	writeThumbCache(key, data)
}

func readThumbCache(key string) ([]byte, bool) {
	if !cacheName.MatchString(key) {
		return nil, false
	}
	dir := openThumbCache(false)
	if dir == nil {
		return nil, false
	}
	defer dir.Close()
	info, err := dir.Lstat(key)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxCacheItem {
		return nil, false
	}
	f, err := dir.OpenFile(key, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, false
	}
	return data, true
}

func writeThumbCache(key string, data []byte) {
	if !cacheName.MatchString(key) || len(data) == 0 || len(data) > maxCacheItem {
		return
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	dir := openThumbCache(true)
	if dir == nil {
		return
	}
	defer dir.Close()
	tmp := ".tmp-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil || dir.Rename(tmp, key) != nil {
		_ = dir.Remove(tmp)
		return
	}
	cacheWritesSince++
	if cacheWritesSince >= pruneEveryN || time.Since(cacheLastPrune) >= pruneInterval {
		cacheWritesSince = 0
		cacheLastPrune = time.Now()
		pruneThumbCache(dir)
	}
}

func pruneThumbCache(dir *os.Root) {
	f, err := dir.Open(".")
	if err != nil {
		return
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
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
		if !cacheName.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		info, err := dir.Lstat(e.Name())
		if err != nil || !info.Mode().IsRegular() {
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
		if dir.Remove(it.name) == nil {
			total -= it.size
			list = list[1:]
		}
	}
}
