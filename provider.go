package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"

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
	entries := []plugins.Entry{}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if strings.HasPrefix(item.Name(), ".files-") {
			continue
		}
		info, err := dir.Lstat(item.Name())
		if err == nil && fsroot.Segment(item.Name()) && (info.IsDir() || info.Mode().IsRegular()) {
			if info.Mode().Perm() == 0 {
				if copying {
					return nil, errIncompleteCopy
				}
				continue
			}
			entries = append(entries, fileInfo(info))
		} else if copying {
			return nil, errIncompleteCopy
		}
	}
	return entries, nil
}

func fileInfo(st os.FileInfo) plugins.Entry {
	key := fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
	if meta, ok := st.Sys().(*syscall.Stat_t); ok {
		key += fmt.Sprintf(":%d:%d:%d:%d", meta.Dev, meta.Ino, meta.Ctim.Sec, meta.Ctim.Nsec)
	}
	return plugins.Entry{Name: st.Name(), Directory: st.IsDir(), Size: st.Size(), Modified: st.ModTime().UnixMilli(), Version: tokenHash(key)}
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
	n, e := io.Copy(f, guardedReader{ctx, input})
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
