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
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	maxCacheEntries  = 4000
	maxCacheBytes    = 256 << 20
	maxCacheItem     = 2 << 20
	pruneInterval    = 5 * time.Minute
	pruneEveryN      = 64
	recentMissTTL    = 250 * time.Millisecond
	maxRecentMisses  = 256
)

type pinnedRoot struct {
	root      *os.Root
	cacheDir  string
	filesRoot string
	refs      atomic.Int32
}

func (p *pinnedRoot) release() {
	if p != nil && p.refs.Add(-1) == 0 {
		_ = p.root.Close()
	}
}

type recentMissKey struct {
	cacheDir  string
	filesRoot string
	key       string
}

var (
	cacheMu           sync.Mutex
	cacheWritesSince  int
	cacheLastPrune    time.Time
	thumbPruneRunning atomic.Bool

	thumbRootMu     sync.Mutex
	cachedThumbRoot *pinnedRoot

	recentMissMu sync.Mutex
	recentMisses = make(map[recentMissKey]time.Time)
)

var cacheName = regexp.MustCompile(`^[0-9a-f]{64}\.png$`)

func acquireThumbCache(create bool) *pinnedRoot {
	cacheDir := os.Getenv("FILES_CACHE_DIR")
	filesRoot := os.Getenv("FILES_ROOT")

	thumbRootMu.Lock()
	if cachedThumbRoot != nil {
		if cachedThumbRoot.cacheDir == cacheDir && cachedThumbRoot.filesRoot == filesRoot {
			p := cachedThumbRoot
			p.refs.Add(1)
			thumbRootMu.Unlock()
			return p
		}
		old := cachedThumbRoot
		cachedThumbRoot = nil
		thumbRootMu.Unlock()
		old.release()
		clearRecentMisses()
	} else {
		thumbRootMu.Unlock()
	}

	dir := openThumbCache(create)
	if dir == nil {
		return nil
	}

	thumbRootMu.Lock()
	if os.Getenv("FILES_CACHE_DIR") == cacheDir && os.Getenv("FILES_ROOT") == filesRoot {
		if cachedThumbRoot != nil && cachedThumbRoot.cacheDir == cacheDir && cachedThumbRoot.filesRoot == filesRoot {
			p := cachedThumbRoot
			p.refs.Add(1)
			thumbRootMu.Unlock()
			_ = dir.Close()
			return p
		}
		p := &pinnedRoot{root: dir, cacheDir: cacheDir, filesRoot: filesRoot}
		p.refs.Store(2) // 1 for cachedThumbRoot + 1 for caller
		cachedThumbRoot = p
		thumbRootMu.Unlock()
		return p
	}
	thumbRootMu.Unlock()

	p := &pinnedRoot{root: dir, cacheDir: cacheDir, filesRoot: filesRoot}
	p.refs.Store(1)
	return p
}

func invalidateThumbCache(p *pinnedRoot) {
	if p == nil {
		return
	}
	thumbRootMu.Lock()
	if cachedThumbRoot == p {
		cachedThumbRoot = nil
		thumbRootMu.Unlock()
		p.release()
		return
	}
	thumbRootMu.Unlock()
}

func markRecentMiss(key string) {
	mk := recentMissKey{
		cacheDir:  os.Getenv("FILES_CACHE_DIR"),
		filesRoot: os.Getenv("FILES_ROOT"),
		key:       key,
	}
	now := time.Now()
	recentMissMu.Lock()
	if len(recentMisses) >= maxRecentMisses {
		for k, ts := range recentMisses {
			if now.Sub(ts) > recentMissTTL {
				delete(recentMisses, k)
			}
		}
		if len(recentMisses) >= maxRecentMisses {
			clear(recentMisses)
		}
	}
	recentMisses[mk] = now
	recentMissMu.Unlock()
}

func consumeRecentMiss(key string) bool {
	mk := recentMissKey{
		cacheDir:  os.Getenv("FILES_CACHE_DIR"),
		filesRoot: os.Getenv("FILES_ROOT"),
		key:       key,
	}
	recentMissMu.Lock()
	ts, ok := recentMisses[mk]
	if ok {
		delete(recentMisses, mk)
	}
	recentMissMu.Unlock()
	return ok && time.Since(ts) <= recentMissTTL
}

func deleteRecentMiss(key string) {
	mk := recentMissKey{
		cacheDir:  os.Getenv("FILES_CACHE_DIR"),
		filesRoot: os.Getenv("FILES_ROOT"),
		key:       key,
	}
	recentMissMu.Lock()
	delete(recentMisses, mk)
	recentMissMu.Unlock()
}

func clearRecentMisses() {
	recentMissMu.Lock()
	clear(recentMisses)
	recentMissMu.Unlock()
}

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
	data, hit := readThumbCache(key)
	if !hit {
		markRecentMiss(key)
	}
	return data, hit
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
	p := acquireThumbCache(false)
	if p == nil {
		return nil, false
	}
	defer p.release()
	dir := p.root
	info, err := dir.Lstat(key)
	if err != nil {
		if !os.IsNotExist(err) {
			invalidateThumbCache(p)
		}
		return nil, false
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxCacheItem {
		return nil, false
	}
	f, err := dir.OpenFile(key, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		if !os.IsNotExist(err) {
			invalidateThumbCache(p)
		}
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
	var p *pinnedRoot
	for attempt := range 2 {
		p = acquireThumbCache(true)
		if p == nil {
			return
		}
		dir := p.root
		tmp := ".tmp-" + rand.Text()
		f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			invalidateThumbCache(p)
			p.release()
			if attempt == 0 {
				continue
			}
			return
		}
		_, err = f.Write(data)
		if closeErr := f.Close(); err != nil || closeErr != nil || dir.Rename(tmp, key) != nil {
			_ = dir.Remove(tmp)
			invalidateThumbCache(p)
			p.release()
			if attempt == 0 {
				continue
			}
			return
		}
		break
	}
	deleteRecentMiss(key)

	shouldPrune := false
	cacheMu.Lock()
	cacheWritesSince++
	if cacheWritesSince >= pruneEveryN || time.Since(cacheLastPrune) >= pruneInterval {
		cacheWritesSince = 0
		cacheLastPrune = time.Now()
		shouldPrune = true
	}
	cacheMu.Unlock()

	if shouldPrune && thumbPruneRunning.CompareAndSwap(false, true) {
		// Transfer caller's reference to the async prune goroutine so the pinned
		// *os.Root stays open for the entire pruning pass without blocking writers.
		go func(pr *pinnedRoot) {
			defer pr.release()
			defer thumbPruneRunning.Store(false)
			pruneThumbCache(pr.root)
		}(p)
		return
	}
	p.release()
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
