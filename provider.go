package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/plugins"
	"golang.org/x/sys/unix"
)

type Local struct{ root *os.Root }

func (Local) Info() plugins.Capability {
	return plugins.Capability{ID: "local", Label: "本地文件", Enabled: true}
}

func (l Local) List(ctx context.Context, in plugins.Input) ([]plugins.Entry, error) {
	return l.entries(ctx, in.Path, false)
}

var errIncompleteCopy = errors.New("目录包含不可访问的条目、链接或特殊文件，未复制该目录")

// The browser omits unsupported entries. A copy must not appear successful
// when it silently drops a user file. Never copy Files' own working data.
func (l Local) entries(ctx context.Context, path []string, copying bool) ([]plugins.Entry, error) {
	if !fsroot.LocalPath(path) {
		return nil, plugins.ErrInvalid
	}
	dir, err := l.directory(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	items, err := file.ReadDir(10001)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(items) > 10000 {
		return nil, errors.New("directory too large")
	}
	entries := make([]plugins.Entry, 0, len(items))
	dirFD := int(file.Fd())
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := item.Name()
		if strings.HasPrefix(name, ".files-") {
			continue
		}
		if !fsroot.Segment(name) {
			if copying {
				return nil, errIncompleteCopy
			}
			continue
		}
		if dt := item.Type(); dt != 0 && dt != fs.ModeDir {
			if copying {
				return nil, errIncompleteCopy
			}
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if copying {
				return nil, errIncompleteCopy
			}
			continue
		}
		kind := st.Mode & unix.S_IFMT
		if kind != unix.S_IFDIR && kind != unix.S_IFREG {
			if copying {
				return nil, errIncompleteCopy
			}
			continue
		}
		if st.Mode&0777 == 0 {
			if copying {
				return nil, errIncompleteCopy
			}
			continue
		}
		entries = append(entries, fileInfoStat(name, &st))
	}
	runtime.KeepAlive(file)
	return entries, nil
}

func entryVersion(size, mtimeNs int64, dev, ino uint64, ctimSec, ctimNsec int64) string {
	var buf [48]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(size))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(mtimeNs))
	binary.LittleEndian.PutUint64(buf[16:24], dev)
	binary.LittleEndian.PutUint64(buf[24:32], ino)
	binary.LittleEndian.PutUint64(buf[32:40], uint64(ctimSec))
	binary.LittleEndian.PutUint64(buf[40:48], uint64(ctimNsec))
	sum := sha256.Sum256(buf[:])
	return hex.EncodeToString(sum[:])
}

func fileInfo(st os.FileInfo) plugins.Entry {
	var dev, ino uint64
	var ctimSec, ctimNsec int64
	if meta, ok := st.Sys().(*syscall.Stat_t); ok {
		dev = uint64(meta.Dev)
		ino = uint64(meta.Ino)
		ctimSec = int64(meta.Ctim.Sec)
		ctimNsec = int64(meta.Ctim.Nsec)
	}
	mtime := st.ModTime()
	return plugins.Entry{
		Name:      st.Name(),
		Directory: st.IsDir(),
		Size:      st.Size(),
		Modified:  mtime.UnixMilli(),
		Version:   entryVersion(st.Size(), mtime.UnixNano(), dev, ino, ctimSec, ctimNsec),
	}
}

func fileInfoStat(name string, st *unix.Stat_t) plugins.Entry {
	mtime := time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec))
	return plugins.Entry{
		Name:      name,
		Directory: st.Mode&unix.S_IFMT == unix.S_IFDIR,
		Size:      st.Size,
		Modified:  mtime.UnixMilli(),
		Version:   entryVersion(st.Size, mtime.UnixNano(), uint64(st.Dev), uint64(st.Ino), int64(st.Ctim.Sec), int64(st.Ctim.Nsec)),
	}
}
func (l Local) stat(path []string) (plugins.Entry, error) {
	dir, name, e := l.parent(path)
	if e != nil {
		return plugins.Entry{}, e
	}
	defer dir.Close()
	st, e := dir.Lstat(name)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) || errors.Is(e, os.ErrPermission) {
			return plugins.Entry{}, e
		}
		return plugins.Entry{}, plugins.ErrInvalid
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		return plugins.Entry{}, plugins.ErrInvalid
	}
	return fileInfo(st), nil
}
func (l Local) open(path []string) (*os.File, plugins.Entry, error) {
	dir, name, e := l.parent(path)
	if e != nil {
		return nil, plugins.Entry{}, e
	}
	defer dir.Close()
	st, e := dir.Lstat(name)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) || errors.Is(e, os.ErrPermission) {
			return nil, plugins.Entry{}, e
		}
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	if !st.Mode().IsRegular() {
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	f, e := dir.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, plugins.Entry{}, e
	}
	stat, e := f.Stat()
	if e != nil || !stat.Mode().IsRegular() || !os.SameFile(st, stat) {
		f.Close()
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	return f, fileInfo(st), nil
}

func (l Local) openRW(path []string) (*os.File, plugins.Entry, error) {
	dir, name, e := l.parent(path)
	if e != nil {
		return nil, plugins.Entry{}, e
	}
	defer dir.Close()
	st, e := dir.Lstat(name)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) || errors.Is(e, os.ErrPermission) {
			return nil, plugins.Entry{}, e
		}
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	if !st.Mode().IsRegular() {
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	f, e := dir.OpenFile(name, os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, plugins.Entry{}, e
	}
	stat, e := f.Stat()
	if e != nil || !stat.Mode().IsRegular() || !os.SameFile(st, stat) {
		f.Close()
		return nil, plugins.Entry{}, plugins.ErrInvalid
	}
	return f, fileInfo(st), nil
}

func (l Local) createExclusive(dirParts []string, name string) (*os.File, error) {
	if !fsroot.LocalPath(appendCopy(dirParts, name)) {
		return nil, plugins.ErrInvalid
	}
	dir, e := l.directory(dirParts)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	return dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
}

func (l Local) Read(ctx context.Context, in plugins.Input) ([]byte, error) {
	if in.Size < 0 || in.Size > plugins.MaxRead {
		return nil, plugins.ErrInvalid
	}
	f, info, e := l.open(in.Path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if info.Size != in.Size {
		return nil, plugins.ErrInvalid
	}
	data, e := io.ReadAll(io.LimitReader(f, in.Size+1))
	if e != nil || int64(len(data)) != in.Size {
		return nil, plugins.ErrInvalid
	}
	return data, ctx.Err()
}

func (l Local) Import(ctx context.Context, destination []string, name string, data []byte) error {
	return l.publish(ctx, destination, name, bytes.NewReader(data), int64(len(data)))
}

const copyBufSize = 1 << 20 // 1 MiB

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, copyBufSize)
		return &b
	},
}

// writerOnly hides io.ReaderFrom on destinations such as *os.File and
// http.ResponseWriter so io.CopyBuffer always uses the pooled 1 MiB buffer
// instead of falling back to 32 KiB copies when src is wrapped in guardedReader.
type writerOnly struct{ io.Writer }

type guardedReader struct {
	ctx context.Context
	r   io.Reader
}

func (g guardedReader) Read(p []byte) (int, error) {
	if e := g.ctx.Err(); e != nil {
		return 0, e
	}
	return g.r.Read(p)
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bp)
	return io.CopyBuffer(writerOnly{dst}, guardedReader{ctx, src}, *bp)
}
func (l Local) publish(ctx context.Context, destination []string, name string, input io.Reader, size int64) error {
	return l.publishWithLock(ctx, destination, name, input, size, nil)
}

func (l Local) publishWithLock(ctx context.Context, destination []string, name string, input io.Reader, size int64, commitMu *sync.Mutex) error {
	return l.publishWithHooks(ctx, destination, name, input, size, commitMu, nil, nil)
}

func (l Local) publishWithHooks(ctx context.Context, destination []string, name string, input io.Reader, size int64, commitMu *sync.Mutex, preCommit, postCommit func() error) error {
	if !fsroot.LocalPath(appendCopy(destination, name)) {
		return plugins.ErrInvalid
	}
	dir, e := l.directory(destination)
	if e != nil {
		return e
	}
	defer dir.Close()
	tmp := ".files-" + randomID()
	f, e := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer dir.Remove(tmp)
	n, e := copyWithContext(ctx, f, input)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if size >= 0 && n != size {
		return plugins.ErrInvalid
	}
	if commitMu != nil {
		commitMu.Lock()
	}
	e = ctx.Err()
	if e == nil && preCommit != nil {
		e = preCommit()
	}
	if e == nil {
		e = dir.Link(tmp, name)
		if errors.Is(e, unix.EPERM) || errors.Is(e, unix.EOPNOTSUPP) || errors.Is(e, unix.ENOSYS) {
			e = move(dir, tmp, dir, name)
		}
	}
	if e == nil && postCommit != nil {
		e = postCommit()
	}
	if commitMu != nil {
		commitMu.Unlock()
	}
	return e
}
func appendCopy(path []string, name string) []string {
	return append(append([]string{}, path...), name)
}
