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
	"math"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	maxEntries        = 100000
	maxExpanded       = 4 << 30
	maxArchive        = maxExpanded + 64<<20
	maxPreviewArchive = 16 << 30
	maxZipCentralDir  = 64 << 20
)

var errNeedSevenZip = errors.New("need 7z fallback")

type ArchiveEntry struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory"`
	Symlink   bool   `json:"symlink,omitempty"`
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

func readZip(ctx context.Context, f *os.File, size int64, preview bool) (*zip.Reader, error) {
	limit := int64(maxArchive)
	if preview {
		limit = maxPreviewArchive
	}
	if size > limit {
		return nil, errLimit
	}
	source := &zipSource{ctx, f, maxZipCentralDir}
	z, err := zip.NewReader(source, size)
	if err != nil {
		if errors.Is(err, errLimit) || ctx.Err() != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrCorruptArchive, err)
	}
	if len(z.File) > maxEntries {
		return nil, errLimit
	}
	source.left = limit
	return z, nil
}

func decodeArchiveName(raw string) (string, error) {
	if utf8.ValidString(raw) {
		return raw, nil
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().String(raw)
	if err != nil || !utf8.ValidString(decoded) {
		return "", ErrUnsafePath
	}
	return decoded, nil
}

func cleanArchivePath(raw string, isDir bool) (string, bool, error) {
	n, err := decodeArchiveName(raw)
	if err != nil {
		return "", false, err
	}
	if isDir && (n == "." || n == "./") {
		return "", true, nil
	}
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	if isDir {
		n = strings.TrimSuffix(n, "/")
		if n == "" || n == "." {
			return "", true, nil
		}
	}
	return n, false, nil
}

func hasDrivePrefix(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	s := parts[0]
	return len(s) >= 2 && s[1] == ':' && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z'))
}

type entryKind uint8

const (
	implicitDir entryKind = iota + 1
	explicitDir
	regularFile
)

type archiveLimits struct {
	seen       map[string]entryKind
	expanded   int64
	ignoreSize bool
}

func (l *archiveLimits) add(e ArchiveEntry) error {
	_, err := l.addEntry(e)
	return err
}

func (l *archiveLimits) addEntry(e ArchiveEntry) (bool, error) {
	if e.Size < 0 || (!l.ignoreSize && e.Size > maxExpanded-l.expanded) {
		return false, errLimit
	}
	parts := strings.Split(e.Name, "/")
	if len(e.Name) > 4095 || !fsroot.LocalPath(parts) || hasDrivePrefix(parts) || (e.Directory && e.Size != 0) {
		return false, ErrUnsafePath
	}
	// Count implicit parents as well. An archive can otherwise create many
	// times more inodes than its entry count suggests.
	for parent := path.Dir(e.Name); parent != "."; parent = path.Dir(parent) {
		switch l.seen[parent] {
		case regularFile:
			return false, ErrDuplicateEntry
		case 0:
			l.seen[parent] = implicitDir
		}
	}
	if prev := l.seen[e.Name]; prev != 0 {
		if prev == explicitDir && e.Directory {
			return false, nil
		}
		if !(prev == implicitDir && e.Directory) {
			return false, ErrDuplicateEntry
		}
	}
	if e.Directory {
		l.seen[e.Name] = explicitDir
	} else {
		l.seen[e.Name] = regularFile
	}
	if len(l.seen) > maxEntries {
		return false, errLimit
	}
	if !l.ignoreSize {
		l.expanded += e.Size
	}
	return true, nil
}

type consumeEntry func(ArchiveEntry, io.Reader) error

func scan(ctx context.Context, root *os.Root, parts []string, needContent bool, consume consumeEntry) error {
	if len(parts) == 0 {
		return ErrUnsafePath
	}
	f, err := openLocal(ctx, root, parts)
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
	name := strings.ToLower(info.Name())
	if strings.HasSuffix(name, ".zip") {
		z, err := readZip(ctx, f, info.Size(), !needContent)
		if err != nil {
			return err
		}
		limits := archiveLimits{seen: make(map[string]entryKind), ignoreSize: !needContent}
		for _, item := range z.File {
			if err := ctx.Err(); err != nil {
				return err
			}
			mode := item.Mode()
			if item.Flags&1 != 0 {
				return ErrPasswordRequired
			}
			isSymlink := mode.Type() == os.ModeSymlink
			if !mode.IsRegular() && mode.Type() != os.ModeDir {
				if !isSymlink || needContent {
					return ErrUnsupportedEntry
				}
			}
			if needContent && item.Method != zip.Store && item.Method != zip.Deflate {
				return errNeedSevenZip
			}
			if item.UncompressedSize64 > math.MaxInt64 || (needContent && item.UncompressedSize64 > maxExpanded) {
				return errLimit
			}
			cleanName, skip, err := cleanArchivePath(item.Name, mode.IsDir())
			if err != nil {
				return err
			}
			if skip {
				continue
			}
			entrySize := int64(item.UncompressedSize64)
			if isSymlink {
				entrySize = 0
			}
			e := ArchiveEntry{Name: cleanName, Size: entrySize, Directory: mode.IsDir(), Symlink: isSymlink}
			added, err := limits.addEntry(e)
			if err != nil {
				return err
			}
			if !added {
				continue
			}
			if !needContent {
				if err := consume(e, nil); err != nil {
					return err
				}
				continue
			}
			r, err := item.Open()
			if err != nil {
				return fmt.Errorf("%w: %v", ErrCorruptArchive, err)
			}
			err = consume(e, r)
			closeErr := r.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return fmt.Errorf("%w: %v", ErrCorruptArchive, closeErr)
			}
		}
		return ctx.Err()
	}
	if info.Size() > maxArchive {
		return errLimit
	}
	limits := archiveLimits{seen: make(map[string]entryKind)}
	var input io.Reader = checkedReader{ctx, f}
	switch {
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		gz, err := gzip.NewReader(input)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: %v", ErrCorruptArchive, err)
		}
		defer gz.Close()
		input = gz
	case strings.HasSuffix(name, ".tar"):
	default:
		return ErrUnsupportedFormat
	}
	// Include padding, extended headers and trailing gzip data in the budget.
	stream := &io.LimitedReader{R: checkedReader{ctx, input}, N: maxArchive + 1}
	tr := tar.NewReader(stream)
	for count := 0; ; count++ {
		h, err := tr.Next()
		if err == io.EOF {
			if _, err = io.Copy(io.Discard, stream); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("%w: %v", ErrCorruptArchive, err)
			}
			if stream.N == 0 {
				return errLimit
			}
			return ctx.Err()
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: %v", ErrCorruptArchive, err)
		}
		if count >= maxEntries {
			return errLimit
		}
		isSymlink := h.Typeflag == tar.TypeSymlink || h.Typeflag == tar.TypeLink
		if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg {
			if !isSymlink || needContent {
				return ErrUnsupportedEntry
			}
		}
		cleanName, skip, err := cleanArchivePath(h.Name, h.Typeflag == tar.TypeDir)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		entrySize := h.Size
		if isSymlink {
			entrySize = 0
		}
		e := ArchiveEntry{Name: cleanName, Size: entrySize, Directory: h.Typeflag == tar.TypeDir, Symlink: isSymlink}
		added, err := limits.addEntry(e)
		if err != nil {
			return err
		}
		if !added {
			continue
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
	if len(destination) == 0 || !fsroot.LocalPath(destination) {
		return ErrUnsafePath
	}
	parent, err := openLocal(ctx, root, destination[:len(destination)-1])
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

var precompressedZipExts = map[string]struct{}{
	"jpg": {}, "jpeg": {}, "png": {}, "webp": {}, "avif": {}, "heic": {},
	"mp4": {}, "mkv": {}, "mov": {}, "webm": {},
	"mp3": {}, "flac": {}, "aac": {}, "m4a": {}, "ogg": {}, "opus": {},
	"zip": {}, "gz": {}, "tgz": {}, "bz2": {}, "xz": {}, "zst": {}, "7z": {}, "rar": {},
	"pdf": {}, "woff2": {}, "deb": {}, "apk": {}, "epub": {},
}

func isPrecompressedZipExt(name string) bool {
	ext := FileExt(name)
	if ext == "" {
		return false
	}
	_, ok := precompressedZipExts[ext]
	return ok
}

func Zip(ctx context.Context, root *os.Root, paths [][]string, out io.Writer) error {
	return ZipAllowed(ctx, root, paths, out, valid)
}

// ZipAllowed streams the selected paths and skips descendants rejected by allow.
func ZipAllowed(ctx context.Context, root *os.Root, paths [][]string, out io.Writer, allow func([]string) bool) error {
	if len(paths) == 0 || len(paths) > maxEntries {
		return errUnsafe
	}
	zw := zip.NewWriter(out)
	limits := archiveLimits{seen: make(map[string]entryKind), ignoreSize: true}
	remaining := 100000
	for _, parts := range paths {
		if len(parts) == 0 || !allow(parts) {
			return errUnsafe
		}
		f, err := openLocal(ctx, root, parts)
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
			if err = limits.add(ArchiveEntry{Name: h.Name, Size: size, Directory: info.IsDir()}); err != nil {
				return err
			}
			if info.IsDir() {
				h.Name += "/"
			} else if isPrecompressedZipExt(info.Name()) {
				h.Method = zip.Store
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
			err = walk(ctx, f, parts, &remaining, allow, write)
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
