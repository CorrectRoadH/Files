// Package library operates on account-relative Linux paths. The caller owns the
// root and authorizes bulk operations before handing them to this package.
package library

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
)

var (
	errUnsafe       = errors.New("路径或文件类型不受支持")
	errLimit        = errors.New("超出文件数量、路径深度或大小限制")
	errInvalidQuery = errors.New("请输入有效的搜索词")

	ErrLimit             = errLimit
	ErrUnsafePath        = errors.New("压缩包包含不安全的路径")
	ErrUnsupportedEntry  = errors.New("压缩包包含符号链接或特殊文件，暂不支持解压")
	ErrUnsupportedFormat = errors.New("仅支持 ZIP、TAR、TAR.GZ、7z 和 RAR 压缩包")
	ErrCorruptArchive    = errors.New("压缩包损坏或格式无效")
	ErrDuplicateEntry    = errors.New("压缩包包含重复或冲突的文件路径")
)

// UserMessage returns a user-facing Chinese error message when err is a known
// library validation or archive error.
func UserMessage(err error) (string, bool) {
	switch {
	case errors.Is(err, errInvalidQuery):
		return errInvalidQuery.Error(), true
	case errors.Is(err, path.ErrBadPattern):
		return "通配符格式无效", true
	case errors.Is(err, errUnsafe):
		return errUnsafe.Error(), true
	case errors.Is(err, ErrPasswordRequired):
		return ErrPasswordRequired.Error(), true
	case errors.Is(err, ErrSevenZipMissing):
		return ErrSevenZipMissing.Error(), true
	case errors.Is(err, ErrLimit):
		return ErrLimit.Error(), true
	case errors.Is(err, ErrUnsafePath):
		return ErrUnsafePath.Error(), true
	case errors.Is(err, ErrUnsupportedEntry):
		return ErrUnsupportedEntry.Error(), true
	case errors.Is(err, ErrUnsupportedFormat):
		return ErrUnsupportedFormat.Error(), true
	case errors.Is(err, ErrCorruptArchive), errors.Is(err, zip.ErrChecksum), errors.Is(err, zip.ErrFormat), errors.Is(err, gzip.ErrChecksum), errors.Is(err, gzip.ErrHeader):
		return ErrCorruptArchive.Error(), true
	case errors.Is(err, ErrDuplicateEntry):
		return ErrDuplicateEntry.Error(), true
	default:
		return "", false
	}
}

func validSegment(s string) bool {
	return s != "" && len(s) <= 255 && s[0] != '.' && utf8.ValidString(s) && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func valid(parts []string) bool {
	if len(parts) > 64 {
		return false
	}
	for _, s := range parts {
		if !validSegment(s) {
			return false
		}
	}
	return true
}

// openDirVerified opens a child directory without following symlinks and
// verifies its identity against an earlier Fstatat result, skipping 0000-mode
// entries (such as systemd InaccessiblePaths masks).
func openDirVerified(parentFD int, name string, expected *unix.Stat_t) (*os.File, unix.Stat_t, error) {
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, unix.Stat_t{}, err
	}
	var actual unix.Stat_t
	if err := unix.Fstat(fd, &actual); err != nil {
		unix.Close(fd)
		return nil, unix.Stat_t{}, err
	}
	if actual.Dev != expected.Dev || actual.Ino != expected.Ino ||
		actual.Mode&unix.S_IFMT != unix.S_IFDIR || actual.Mode&0777 == 0 {
		unix.Close(fd)
		return nil, unix.Stat_t{}, errUnsafe
	}
	return os.NewFile(uintptr(fd), name), actual, nil
}

// Resolve one component at a time. O_NOFOLLOW must apply to ancestors too.
// Check the type before opening so even a named pipe cannot stall traversal.
func child(parent *os.File, name string) (*os.File, error) {
	fd := int(parent.Fd())
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, err
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG, unix.S_IFDIR:
	default:
		return nil, errUnsafe
	}
	n, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	var actual unix.Stat_t
	if unix.Fstat(n, &actual) != nil || actual.Dev != st.Dev || actual.Ino != st.Ino || actual.Mode&unix.S_IFMT != st.Mode&unix.S_IFMT {
		unix.Close(n)
		return nil, errUnsafe
	}
	return os.NewFile(uintptr(n), name), nil
}

func open(ctx context.Context, root *os.Root, parts []string) (*os.File, error) {
	return openChecked(ctx, root, parts, valid)
}

func openLocal(ctx context.Context, root *os.Root, parts []string) (*os.File, error) {
	return openChecked(ctx, root, parts, fsroot.LocalPath)
}

func openChecked(ctx context.Context, root *os.Root, parts []string, check func([]string) bool) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !check(parts) {
		return nil, errUnsafe
	}
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	for _, name := range parts {
		next, err := child(f, name)
		f.Close()
		if err != nil {
			return nil, err
		}
		f = next
	}
	return f, nil
}

type visitor func([]string, *os.File, os.FileInfo) error

// A denied directory is pruned before opening it. Search tolerates concurrent
// removal and unreadable entries. Counts and downloads propagate I/O errors.
func walk(ctx context.Context, dir *os.File, parts []string, remaining *int, allow func([]string) bool, visit visitor) error {
	for {
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			(*remaining)--
			if *remaining < 0 {
				return errLimit
			}
			p := append(parts[:len(parts):len(parts)], entry.Name())
			if len(p) > 64 {
				return errLimit
			}
			if !valid(p) || (allow != nil && !allow(p)) {
				continue
			}
			f, err := child(dir, entry.Name())
			if err != nil {
				if errors.Is(err, errUnsafe) || errors.Is(err, os.ErrNotExist) || (allow != nil && errors.Is(err, os.ErrPermission)) {
					continue
				}
				return err
			}
			info, err := f.Stat()
			if err == nil && allow != nil && info.Mode().Perm() == 0 {
				f.Close()
				continue
			}
			if err == nil {
				err = visit(p, f, info)
			}
			if err == nil && info.IsDir() {
				err = walk(ctx, f, p, remaining, allow, visit)
			}
			f.Close()
			if err != nil {
				return err
			}
		}
	}
}

type Details struct {
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	Mode     string    `json:"mode"`
	Owner    string    `json:"owner"`
	Files    int       `json:"files"`
	Folders  int       `json:"folders"`
	Free     uint64    `json:"free"`
	Total    uint64    `json:"total"`
	Kind     string    `json:"kind"`
}

func Stat(ctx context.Context, root *os.Root, path []string, recursive bool) (Details, error) {
	f, err := open(ctx, root, path)
	if err != nil {
		return Details{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Details{}, err
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return Details{}, err
	}
	st := info.Sys().(*syscall.Stat_t)
	d := Details{Modified: info.ModTime().UTC(), Mode: info.Mode().String(), Owner: fmt.Sprintf("%d:%d", st.Uid, st.Gid), Kind: "file", Free: fs.Bavail * uint64(fs.Bsize), Total: fs.Blocks * uint64(fs.Bsize)}
	if !info.IsDir() {
		d.Size = info.Size()
		return d, nil
	}
	d.Kind = "directory"
	if len(path) == 0 {
		d.Kind = "volume"
	}
	if recursive {
		remaining := 100000
		err = walkStat(ctx, f, len(path), &remaining, &d)
	}
	return d, err
}

// walkStat counts files, folders, and sizes using Fstatat without opening
// regular files, gracefully skipping mode 0000 (InaccessiblePaths) and
// EACCES/ENOENT entries while enforcing depth and entry count limits.
func walkStat(ctx context.Context, dir *os.File, depth int, remaining *int, d *Details) error {
	fd := int(dir.Fd())
	for {
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				return ctx.Err()
			}
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			(*remaining)--
			if *remaining < 0 {
				return errLimit
			}
			if depth+1 > 64 {
				return errLimit
			}
			name := entry.Name()
			if !validSegment(name) {
				continue
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if isSkippableWalkErr(err) {
					continue
				}
				return err
			}
			if st.Mode&0777 == 0 {
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				d.Files++
				d.Size += st.Size
			case unix.S_IFDIR:
				sub, _, err := openDirVerified(fd, name, &st)
				if err != nil {
					if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
						continue
					}
					return err
				}
				d.Folders++
				err = walkStat(ctx, sub, depth+1, remaining, d)
				sub.Close()
				if err != nil {
					return err
				}
			}
		}
	}
}

type checkedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r checkedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
