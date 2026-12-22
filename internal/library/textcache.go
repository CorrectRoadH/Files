package library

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
	maxTextCacheEntries = 4000
	maxTextCacheBytes   = 256 << 20
	textPruneInterval   = 5 * time.Minute
	textPruneEveryN     = 64
)

var (
	textCacheMu          sync.Mutex
	textCacheWritesSince int
	textCacheLastPrune   time.Time
	textCacheName        = regexp.MustCompile(`^[0-9a-f]{64}\.txt$`)
)

// openCacheSubdir pins FILES_CACHE_DIR/<subDir> using os.Root traversal so
// symlinks or parent renames cannot redirect cache writes or pruning.
func openCacheSubdir(subDir string, create bool) *os.Root {
	base := filepath.Clean(os.Getenv("FILES_CACHE_DIR"))
	if !filepath.IsAbs(base) || base == "/" {
		return nil
	}
	target := filepath.Join(base, subDir)
	if exposed := os.Getenv("FILES_ROOT"); exposed != "" {
		root, err := filepath.EvalSymlinks(exposed)
		if err != nil || !filepath.IsAbs(root) || target == root || strings.HasPrefix(target, root+"/") {
			return nil
		}
	}
	dir, err := os.OpenRoot("/")
	if err != nil {
		return nil
	}
	for part := range strings.SplitSeq(target[1:], "/") {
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

func pdfTextCacheKey(f *os.File) (string, bool) {
	if f == nil {
		return "", false
	}
	var st unix.Statx_t
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &st); err != nil {
		return "", false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size == 0 {
		return "", false
	}
	raw := fmt.Sprintf("pdf-v1:%d:%d:%d:%d:%d:%d:%d:%d",
		st.Dev_major, st.Dev_minor, st.Ino, st.Size, st.Mtime.Sec, st.Mtime.Nsec, st.Ctime.Sec, st.Ctime.Nsec)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]) + ".txt", true
}

func readPDFTextCache(f *os.File) (string, bool) {
	key, ok := pdfTextCacheKey(f)
	if !ok || !textCacheName.MatchString(key) {
		return "", false
	}
	dir := openCacheSubdir("text-extract", false)
	if dir == nil {
		return "", false
	}
	defer dir.Close()
	info, err := dir.Lstat(key)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxText {
		return "", false
	}
	cf, err := dir.OpenFile(key, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer cf.Close()
	actual, err := cf.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(cf, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return "", false
	}
	return string(data), true
}

func writePDFTextCache(f *os.File, text string) {
	key, ok := pdfTextCacheKey(f)
	if !ok || !textCacheName.MatchString(key) || len(text) > maxText {
		return
	}
	textCacheMu.Lock()
	defer textCacheMu.Unlock()
	dir := openCacheSubdir("text-extract", true)
	if dir == nil {
		return
	}
	defer dir.Close()
	tmp := ".tmp-" + rand.Text()
	cf, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	_, err = io.WriteString(cf, text)
	if closeErr := cf.Close(); err != nil || closeErr != nil || dir.Rename(tmp, key) != nil {
		_ = dir.Remove(tmp)
		return
	}
	textCacheWritesSince++
	if textCacheWritesSince >= textPruneEveryN || time.Since(textCacheLastPrune) >= textPruneInterval {
		textCacheWritesSince = 0
		textCacheLastPrune = time.Now()
		pruneTextCache(dir)
	}
}

func pruneTextCache(dir *os.Root) {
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
		if !textCacheName.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		info, err := dir.Lstat(e.Name())
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		list = append(list, item{name: e.Name(), size: info.Size(), mtime: info.ModTime().UnixNano()})
		total += info.Size()
	}
	if len(list) <= maxTextCacheEntries && total <= maxTextCacheBytes {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mtime < list[j].mtime })
	for _, it := range list {
		if len(list) <= maxTextCacheEntries*3/4 && total <= maxTextCacheBytes*3/4 {
			break
		}
		if dir.Remove(it.name) == nil {
			total -= it.size
			list = list[1:]
		}
	}
}
