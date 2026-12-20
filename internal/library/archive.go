package library

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
)

const (
	maxEntries  = 10000
	maxExpanded = 1 << 30
	maxArchive  = maxExpanded + 32<<20
)

type ArchiveEntry struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory"`
}

// Limit central directory reads before archive/zip materializes its file list.
type zipSource struct {
	ctx  context.Context
	file *os.File
	left int64
}

func (s *zipSource) ReadAt(p []byte, offset int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > s.left {
		return 0, errLimit
	}
	n, err := s.file.ReadAt(p, offset)
	s.left -= int64(n)
	return n, err
}

func readZip(ctx context.Context, f *os.File, size int64) (*zip.Reader, error) {
	if size > maxArchive {
		return nil, errLimit
	}
	source := &zipSource{ctx, f, 4 << 20}
	z, err := zip.NewReader(source, size)
	if err != nil {
		return nil, err
	}
	if len(z.File) > maxEntries {
		return nil, errLimit
	}
	source.left = maxArchive
	return z, nil
}

type entryKind uint8

const (
	implicitDir entryKind = iota + 1
	explicitDir
	regularFile
)

type archiveLimits struct {
	seen     map[string]entryKind
	expanded int64
}

func (l *archiveLimits) add(e ArchiveEntry) error {
	if e.Size < 0 || e.Size > maxExpanded-l.expanded {
		return errLimit
	}
	if len(e.Name) > 4095 || !valid(strings.Split(e.Name, "/")) || strings.Contains(e.Name, ":") || (e.Directory && e.Size != 0) {
		return errUnsafe
	}
	// Count implicit parents as well. An archive can otherwise create many
	// times more inodes than its entry count suggests.
	for parent := path.Dir(e.Name); parent != "."; parent = path.Dir(parent) {
		switch l.seen[parent] {
		case regularFile:
			return errUnsafe
		case 0:
			l.seen[parent] = implicitDir
		}
	}
	if prev := l.seen[e.Name]; prev != 0 && !(prev == implicitDir && e.Directory) {
		return errUnsafe
	}
	if e.Directory {
		l.seen[e.Name] = explicitDir
	} else {
		l.seen[e.Name] = regularFile
	}
	if len(l.seen) > maxEntries {
		return errLimit
	}
	l.expanded += e.Size
	return nil
}

type consumeEntry func(ArchiveEntry, io.Reader) error

func scan(ctx context.Context, root *os.Root, parts []string, needContent bool, consume consumeEntry) error {
	if len(parts) == 0 {
		return errUnsafe
	}
	f, err := open(ctx, root, parts)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errUnsafe
	}
	if info.Size() > maxArchive {
		return errLimit
	}
	limits := archiveLimits{seen: make(map[string]entryKind)}
	name := strings.ToLower(info.Name())
	if strings.HasSuffix(name, ".zip") {
		z, err := readZip(ctx, f, info.Size())
		if err != nil {
			return err
		}
		for _, item := range z.File {
			if err := ctx.Err(); err != nil {
				return err
			}
			mode := item.Mode()
			if item.Flags&1 != 0 {
				return ErrPasswordRequired
			}
			if (!mode.IsRegular() && mode.Type() != os.ModeDir) || (item.Method != zip.Store && item.Method != zip.Deflate) {
				return errUnsafe
			}
			if item.UncompressedSize64 > maxExpanded {
				return errLimit
			}
			e := ArchiveEntry{strings.TrimSuffix(item.Name, "/"), int64(item.UncompressedSize64), mode.IsDir()}
			if err := limits.add(e); err != nil {
				return err
			}
			if !needContent {
				if err := consume(e, nil); err != nil {
					return err
				}
				continue
			}
			r, err := item.Open()
			if err != nil {
				return err
			}
			err = consume(e, r)
			closeErr := r.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return ctx.Err()
	}
	var input io.Reader = checkedReader{ctx, f}
	switch {
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		gz, err := gzip.NewReader(input)
		if err != nil {
			return err
		}
		defer gz.Close()
		input = gz
	case strings.HasSuffix(name, ".tar"):
	default:
		return errors.New("仅支持 ZIP、TAR 和 TAR.GZ")
	}
	// Include padding, extended headers and trailing gzip data in the budget.
	stream := &io.LimitedReader{R: checkedReader{ctx, input}, N: maxArchive + 1}
	tr := tar.NewReader(stream)
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			if _, err = io.Copy(io.Discard, stream); err != nil {
				return err
			}
			if stream.N == 0 {
				return errLimit
			}
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if count >= maxEntries {
			return errLimit
		}
		if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
			return errUnsafe
		}
		n := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			if h.Name == "." || (n == "" && h.Name == "./") {
				continue
			}
			n = strings.TrimSuffix(n, "/")
		}
		e := ArchiveEntry{n, h.Size, h.Typeflag == tar.TypeDir}
		if err := limits.add(e); err != nil {
			return err
		}
		if err := consume(e, tr); err != nil {
			return err
		}
	}
}

func Archive(ctx context.Context, root *os.Root, parts []string) ([]ArchiveEntry, error) {
	return ArchiveWithPassword(ctx, root, parts, "")
}

func copyExact(ctx context.Context, out io.Writer, in io.Reader, size int64) error {
	n, err := io.Copy(out, io.LimitReader(checkedReader{ctx, in}, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return errors.New("文件大小与声明不符")
	}
	return ctx.Err()
}

func Extract(ctx context.Context, root *os.Root, parts, destination []string) error {
	return ExtractWithPassword(ctx, root, parts, destination, "")
}

func extractNative(ctx context.Context, root *os.Root, parts, destination []string) error {
	return publishArchive(ctx, root, destination, func(consume consumeEntry) error {
		return scan(ctx, root, parts, true, consume)
	})
}

func publishArchive(ctx context.Context, root *os.Root, destination []string, source func(consumeEntry) error) error {
	if len(destination) == 0 || !valid(destination) {
		return errUnsafe
	}
	parent, err := open(ctx, root, destination[:len(destination)-1])
	if err != nil {
		return err
	}
	defer parent.Close()
	fd := int(parent.Fd())
	target := destination[len(destination)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(fd, target, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}
	// Pin the same parent for creation, cleanup and RENAME_NOREPLACE.
	base, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return err
	}
	defer base.Close()
	tmp := ".files-" + rand.Text()
	if err := base.Mkdir(tmp, 0700); err != nil {
		return err
	}
	defer base.RemoveAll(tmp)
	stage, err := base.OpenRoot(tmp)
	if err != nil {
		return err
	}
	defer stage.Close()
	err = source(func(e ArchiveEntry, r io.Reader) error {
		if len(destination)+strings.Count(e.Name, "/")+1 > 64 {
			return errLimit
		}
		if e.Directory {
			return stage.MkdirAll(e.Name, 0700)
		}
		if err := stage.MkdirAll(path.Dir(e.Name), 0700); err != nil {
			return err
		}
		out, err := stage.OpenFile(e.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		err = copyExact(ctx, out, r, e.Size)
		closeErr := out.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return fsroot.RenameNoReplace(fd, tmp, fd, target)
}

func Zip(ctx context.Context, root *os.Root, paths [][]string, out io.Writer) error {
	if len(paths) == 0 || len(paths) > maxEntries {
		return errUnsafe
	}
	zw := zip.NewWriter(out)
	limits := archiveLimits{seen: make(map[string]entryKind)}
	remaining := 100000
	for _, parts := range paths {
		if len(parts) == 0 {
			return errUnsafe
		}
		f, err := open(ctx, root, parts)
		if err != nil {
			return err
		}
		write := func(p []string, file *os.File, info os.FileInfo) error {
			h, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			h.Name = strings.Join(p[len(parts)-1:], "/")
			size := info.Size()
			if info.IsDir() {
				size = 0
			}
			if err = limits.add(ArchiveEntry{h.Name, size, info.IsDir()}); err != nil {
				return err
			}
			if info.IsDir() {
				h.Name += "/"
			} else {
				h.Method = zip.Deflate
			}
			w, err := zw.CreateHeader(h)
			if err != nil || info.IsDir() {
				return err
			}
			return copyExact(ctx, w, file, size)
		}
		info, err := f.Stat()
		if err == nil {
			err = write(parts, f, info)
		}
		if err == nil && info.IsDir() {
			err = walk(ctx, f, parts, &remaining, nil, write)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return zw.Close()
}
