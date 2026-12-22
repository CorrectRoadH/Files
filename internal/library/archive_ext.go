package library

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
)

var (
	ErrPasswordRequired = errors.New("压缩包已加密，请输入正确密码")
	ErrSevenZipMissing  = errors.New("服务器未安装 7z/7zz，暂不支持加密压缩包或 7z/RAR 格式")
	errSevenZipMissing  = ErrSevenZipMissing
)

var findSevenZip = sync.OnceValues(func() (string, error) {
	for _, bin := range []string{"7zz", "7z"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p, nil
		}
	}
	return "", errSevenZipMissing
})

func isSevenZipExt(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".7z") || strings.HasSuffix(lower, ".rar")
}

func isZipExt(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".zip")
}

func validPassword(pw string) bool {
	return len(pw) <= 256 && !strings.ContainsAny(pw, "\x00\r\n")
}

// ArchiveWithPassword inspects ZIP, TAR, TAR.GZ, 7z and RAR archives, accepting an optional password.
func ArchiveWithPassword(ctx context.Context, root *os.Root, parts []string, password string) ([]ArchiveEntry, error) {
	if !validPassword(password) {
		return nil, errUnsafe
	}
	if len(parts) == 0 {
		return nil, errUnsafe
	}
	name := parts[len(parts)-1]
	if isSevenZipExt(name) {
		return listWithSevenZip(ctx, root, parts, password)
	}
	entries := []ArchiveEntry{}
	err := scan(ctx, root, parts, false, func(e ArchiveEntry, _ io.Reader) error {
		entries = append(entries, e)
		return nil
	})
	if errors.Is(err, ErrPasswordRequired) {
		if password == "" {
			return nil, ErrPasswordRequired
		}
		return listWithSevenZip(ctx, root, parts, password)
	}
	// Only fall back to 7z for .zip (e.g. non-standard headers or containers rejected
	// by archive/zip). Never fall back for .tar/.tar.gz/.tgz: 7z l only inspects the
	// outer gzip container without verifying its checksum and would mask corrupt streams.
	if errors.Is(err, ErrCorruptArchive) && isZipExt(name) {
		if _, toolErr := findSevenZip(); toolErr == nil {
			if fallback, fbErr := listWithSevenZip(ctx, root, parts, password); fbErr == nil || errors.Is(fbErr, ErrPasswordRequired) {
				return fallback, fbErr
			}
		}
	}
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// ExtractWithPassword safely extracts an archive into a new destination folder without overwriting.
func ExtractWithPassword(ctx context.Context, root *os.Root, parts, destination []string, password string) error {
	if !validPassword(password) {
		return errUnsafe
	}
	if len(parts) == 0 || len(destination) == 0 || !fsroot.LocalPath(destination) {
		return ErrUnsafePath
	}
	name := parts[len(parts)-1]
	if isSevenZipExt(name) {
		return extractWithSevenZip(ctx, root, parts, destination, password)
	}
	err := extractNative(ctx, root, parts, destination)
	if errors.Is(err, ErrPasswordRequired) {
		if password == "" {
			return ErrPasswordRequired
		}
		return extractWithSevenZip(ctx, root, parts, destination, password)
	}
	if errors.Is(err, errNeedSevenZip) {
		return extractWithSevenZip(ctx, root, parts, destination, password)
	}
	if errors.Is(err, ErrCorruptArchive) && isZipExt(name) {
		if _, toolErr := findSevenZip(); toolErr == nil {
			if fbErr := extractWithSevenZip(ctx, root, parts, destination, password); fbErr == nil || errors.Is(fbErr, ErrPasswordRequired) {
				return fbErr
			}
		}
	}
	return err
}

func listWithSevenZip(ctx context.Context, root *os.Root, parts []string, password string) ([]ArchiveEntry, error) {
	tool, err := findSevenZip()
	if err != nil {
		return nil, err
	}
	f, err := openLocal(ctx, root, parts)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errUnsafe
	}
	if info.Size() > maxPreviewArchive {
		return nil, errLimit
	}
	rawEntries, err := runSevenZipList(ctx, tool, f, password, true)
	if err != nil {
		return nil, err
	}
	out := make([]ArchiveEntry, len(rawEntries))
	for i, e := range rawEntries {
		out[i] = e.ArchiveEntry
	}
	return out, nil
}

const maxSevenZipListBytes = 64 << 20

type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if rem := b.limit - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	return b.buf.String()
}

type eofTrackingReader struct {
	r   io.Reader
	eof bool
}

func (e *eofTrackingReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if errors.Is(err, io.EOF) {
		e.eof = true
	}
	return n, err
}

func runSevenZipList(ctx context.Context, tool string, f *os.File, password string, preview bool) ([]sevenZipEntry, error) {
	_, _ = f.Seek(0, io.SeekStart)
	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(subCtx, tool, "l", "-slt", "-ba", "-y", "-sccUTF-8", "--", "/proc/self/fd/3")
	archiveCommand(cmd, f, password)
	stderr := &boundedBuffer{limit: 64 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stdoutHead := &boundedBuffer{limit: 4 << 10}
	tracker := &eofTrackingReader{r: checkedReader{ctx: subCtx, r: stdout}}
	lr := &io.LimitedReader{R: io.TeeReader(tracker, stdoutHead), N: maxSevenZipListBytes + 1}

	entries, encrypted, parseErr := parseSevenZipListingReader(lr, preview)
	overflow := lr.N == 0
	if overflow || (parseErr != nil && !tracker.eof) {
		_ = stdout.Close()
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if waitErr != nil {
		if looksLikePasswordError(stderr.String()) || looksLikePasswordError(stdoutHead.String()) {
			return nil, ErrPasswordRequired
		}
		if overflow {
			return nil, errLimit
		}
		if parseErr != nil {
			return nil, parseErr
		}
		return nil, ErrCorruptArchive
	}
	if overflow {
		return nil, errLimit
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if encrypted && password == "" {
		return nil, ErrPasswordRequired
	}
	return entries, nil
}

func looksLikePasswordError(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "wrong password") ||
		strings.Contains(lower, "can not open encrypted archive") ||
		strings.Contains(lower, "enter password")
}

type sevenZipEntry struct {
	ArchiveEntry
	rawPath string
}

// parseSevenZipListing parses `7z l -slt -ba` output and validates all safety and size invariants.
func parseSevenZipListing(raw []byte) ([]ArchiveEntry, bool, error) {
	parsed, encrypted, err := parseSevenZipListingReader(bytes.NewReader(raw), false)
	if err != nil {
		return nil, false, err
	}
	entries := make([]ArchiveEntry, len(parsed))
	for i, e := range parsed {
		entries[i] = e.ArchiveEntry
	}
	return entries, encrypted, nil
}

func parseSevenZipListingReader(r io.Reader, preview bool) ([]sevenZipEntry, bool, error) {
	limits := archiveLimits{seen: make(map[string]entryKind), ignoreSize: preview}
	entries := []sevenZipEntry{}
	encrypted := false

	type block struct {
		path      string
		size      int64
		folder    bool
		hasSize   bool
		encrypted bool
		mode      string
		hasLink   bool
	}
	var cur block
	hasField := false

	flush := func() error {
		if !hasField {
			return nil
		}
		b := cur
		cur = block{}
		hasField = false
		if b.path == "" {
			return nil
		}
		if b.encrypted {
			encrypted = true
		}
		isLink := b.hasLink || strings.HasPrefix(b.mode, "l")
		if isLink && !preview {
			return ErrUnsupportedEntry
		}
		if !b.folder && !b.hasSize && !isLink {
			return ErrCorruptArchive
		}
		clean, skip, err := cleanArchivePath(b.path, b.folder)
		if err != nil {
			return err
		}
		if skip {
			return nil
		}
		if b.folder || isLink {
			b.size = 0
		}
		e := ArchiveEntry{Name: clean, Size: b.size, Directory: b.folder, Symlink: isLink}
		added, err := limits.addEntry(e)
		if err != nil {
			return err
		}
		if !added {
			return nil
		}
		entries = append(entries, sevenZipEntry{ArchiveEntry: e, rawPath: b.path})
		return nil
	}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return nil, false, err
			}
			continue
		}
		k, v, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		hasField = true
		switch k {
		case "Path":
			if cur.path != "" {
				return nil, false, errUnsafe
			}
			cur.path = v
		case "Size":
			if v != "" {
				n, err := strconv.ParseInt(v, 10, 64)
				if err != nil {
					return nil, false, errLimit
				}
				cur.size = n
				cur.hasSize = true
			}
		case "Folder":
			cur.folder = v == "+"
		case "Encrypted":
			cur.encrypted = v == "+"
		case "Attributes":
			fields := strings.Fields(v)
			if len(fields) > 0 && strings.HasPrefix(fields[0], "D") {
				cur.folder = true
			}
			for _, f := range fields {
				if strings.HasPrefix(f, "l") {
					cur.hasLink = true
				}
			}
		case "Mode":
			cur.mode = v
		case "Symbolic Link", "Hard Link":
			if v != "" {
				cur.hasLink = true
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, false, err
	}
	if err := flush(); err != nil {
		return nil, false, err
	}
	return entries, encrypted, nil
}

func extractWithSevenZip(ctx context.Context, root *os.Root, parts, destination []string, password string) error {
	tool, err := findSevenZip()
	if err != nil {
		return err
	}
	srcFile, err := openLocal(ctx, root, parts)
	if err != nil {
		return err
	}
	defer srcFile.Close()
	info, err := srcFile.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errUnsafe
	}
	if info.Size() > maxArchive {
		return errLimit
	}
	entries, err := runSevenZipList(ctx, tool, srcFile, password, false)
	if err != nil {
		return err
	}
	regularFiles := 0
	for _, entry := range entries {
		if !entry.Directory {
			regularFiles++
		}
	}
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if regularFiles <= 1 {
		return publishArchive(subCtx, root, destination, func(consume consumeEntry) error {
			for _, entry := range entries {
				if err := subCtx.Err(); err != nil {
					return err
				}
				if entry.Directory {
					if err := consume(entry.ArchiveEntry, nil); err != nil {
						return err
					}
					continue
				}
				if strings.HasPrefix(entry.rawPath, "@") || strings.HasPrefix(entry.Name, "@") {
					return errUnsafe
				}
				_, _ = srcFile.Seek(0, io.SeekStart)
				cmd := exec.CommandContext(subCtx, tool, "x", "-so", "-spd", "-y", "-bsp0", "-sccUTF-8", "--", "/proc/self/fd/3", entry.rawPath)
				archiveCommand(cmd, srcFile, password)
				stderr := &boundedBuffer{limit: 64 << 10}
				cmd.Stderr = stderr
				stream, err := cmd.StdoutPipe()
				if err != nil {
					return err
				}
				if err = cmd.Start(); err != nil {
					return err
				}
				readErr := consume(entry.ArchiveEntry, stream)
				stream.Close()
				if readErr != nil {
					cancel()
				}
				runErr := cmd.Wait()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if runErr != nil && looksLikePasswordError(stderr.String()) {
					return ErrPasswordRequired
				}
				if readErr != nil {
					return readErr
				}
				if runErr != nil {
					return errUnsafe
				}
			}
			return nil
		})
	}

	// Multi-file extraction: unpack in a single 7zz pass into a private 0700
	// temp directory, then safely walk the extracted tree with Fstatat +
	// openDirVerified and feed verified regular files into publishArchive.
	return publishArchive(subCtx, root, destination, func(consume consumeEntry) error {
		tmpDir, err := os.MkdirTemp("", "files-7z-*")
		if err != nil {
			return err
		}
		defer removeTempDirSafe(tmpDir)
		if err := os.Chmod(tmpDir, 0700); err != nil {
			return err
		}

		_, _ = srcFile.Seek(0, io.SeekStart)
		cmd := exec.CommandContext(subCtx, tool, "x", "-y", "-spd", "-bsp0", "-sccUTF-8", "-o"+tmpDir, "--", "/proc/self/fd/3")
		archiveCommand(cmd, srcFile, password)
		stdoutHead := &boundedBuffer{limit: 4 << 10}
		stderr := &boundedBuffer{limit: 64 << 10}
		cmd.Stdout = stdoutHead
		cmd.Stderr = stderr
		runErr := cmd.Run()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if runErr != nil {
			if looksLikePasswordError(stderr.String()) || looksLikePasswordError(stdoutHead.String()) {
				return ErrPasswordRequired
			}
			return errUnsafe
		}

		expectedFiles := make(map[string]int64, regularFiles)
		var expectedDirs []string
		for _, entry := range entries {
			if entry.Directory {
				expectedDirs = append(expectedDirs, entry.Name)
			} else {
				expectedFiles[entry.Name] = entry.Size
			}
		}

		tmpRoot, err := os.OpenRoot(tmpDir)
		if err != nil {
			return err
		}
		defer tmpRoot.Close()
		rootDir, err := tmpRoot.Open(".")
		if err != nil {
			return err
		}
		defer rootDir.Close()

		walkLimits := archiveLimits{seen: make(map[string]entryKind)}
		seenFiles := make(map[string]bool, len(expectedFiles))
		seenDirs := make(map[string]bool, len(expectedDirs))
		if err := walkExtractedTemp(subCtx, rootDir, nil, expectedFiles, seenFiles, seenDirs, &walkLimits, consume); err != nil {
			return err
		}
		if len(seenFiles) != len(expectedFiles) {
			return ErrCorruptArchive
		}
		for _, dirName := range expectedDirs {
			if seenDirs[dirName] {
				continue
			}
			entry := ArchiveEntry{Name: dirName, Directory: true}
			if _, err := walkLimits.addEntry(entry); err != nil {
				return err
			}
			if err := consume(entry, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

func walkExtractedTemp(
	ctx context.Context,
	dir *os.File,
	relParts []string,
	expectedFiles map[string]int64,
	seenFiles map[string]bool,
	seenDirs map[string]bool,
	limits *archiveLimits,
	consume consumeEntry,
) error {
	dirFD := int(dir.Fd())
	for {
		dirEntries, err := dir.ReadDir(128)
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		for _, de := range dirEntries {
			if err := ctx.Err(); err != nil {
				return err
			}
			rawName := de.Name()
			var st unix.Stat_t
			if err := unix.Fstatat(dirFD, rawName, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				return err
			}
			modeType := st.Mode & unix.S_IFMT
			if modeType != unix.S_IFREG && modeType != unix.S_IFDIR {
				return ErrUnsupportedEntry
			}
			if modeType == unix.S_IFREG && st.Nlink > 1 {
				return ErrUnsupportedEntry
			}
			if len(relParts)+1 > 64 {
				return errLimit
			}
			if strings.HasPrefix(rawName, ".files-") {
				return ErrUnsafePath
			}
			seg, err := decodeArchiveName(rawName)
			if err != nil {
				return err
			}
			parts := append(relParts[:len(relParts):len(relParts)], seg)
			if !fsroot.LocalPath(parts) || hasDrivePrefix(parts) {
				return ErrUnsafePath
			}
			relPath := strings.Join(parts, "/")
			if len(relPath) > 4095 {
				return ErrUnsafePath
			}

			if modeType == unix.S_IFDIR {
				subDir, _, err := openDirVerified(dirFD, rawName, &st)
				if err != nil {
					return err
				}
				entry := ArchiveEntry{Name: relPath, Size: 0, Directory: true}
				if _, err := limits.addEntry(entry); err != nil {
					subDir.Close()
					return err
				}
				seenDirs[relPath] = true
				if err := consume(entry, nil); err != nil {
					subDir.Close()
					return err
				}
				err = walkExtractedTemp(ctx, subDir, parts, expectedFiles, seenFiles, seenDirs, limits, consume)
				subDir.Close()
				if err != nil {
					return err
				}
				continue
			}

			if st.Size < 0 {
				return errUnsafe
			}
			if st.Size > maxExpanded-limits.expanded {
				return errLimit
			}
			expSize, ok := expectedFiles[relPath]
			if !ok {
				return errUnsafe
			}
			if st.Size != expSize {
				return ErrCorruptArchive
			}
			entry := ArchiveEntry{Name: relPath, Size: st.Size, Directory: false}
			if _, err := limits.addEntry(entry); err != nil {
				return err
			}

			regFD, err := unix.Openat(dirFD, rawName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
			if err != nil {
				return err
			}
			var actual unix.Stat_t
			if err := unix.Fstat(regFD, &actual); err != nil {
				unix.Close(regFD)
				return err
			}
			if actual.Mode&unix.S_IFMT != unix.S_IFREG || actual.Nlink > 1 {
				unix.Close(regFD)
				return ErrUnsupportedEntry
			}
			if actual.Dev != st.Dev || actual.Ino != st.Ino || actual.Size != st.Size {
				unix.Close(regFD)
				return errUnsafe
			}
			f := os.NewFile(uintptr(regFD), rawName)
			err = consume(entry, f)
			closeErr := f.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			seenFiles[relPath] = true
		}
	}
}

func removeTempDirSafe(tmpDir string) {
	if os.RemoveAll(tmpDir) == nil {
		return
	}
	if r, err := os.OpenRoot(tmpDir); err == nil {
		if d, err := r.Open("."); err == nil {
			chmodDirsWritable(d, 0)
			d.Close()
		}
		r.Close()
	}
	_ = os.RemoveAll(tmpDir)
}

func chmodDirsWritable(dir *os.File, depth int) {
	if depth > 64 {
		return
	}
	fd := int(dir.Fd())
	_ = unix.Fchmod(fd, 0700)
	for {
		entries, err := dir.ReadDir(128)
		if err != nil {
			return
		}
		for _, de := range entries {
			var st unix.Stat_t
			if unix.Fstatat(fd, de.Name(), &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
				continue
			}
			if st.Mode&unix.S_IFMT != unix.S_IFDIR {
				continue
			}
			subFD, err := unix.Openat(fd, de.Name(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
			if err != nil {
				_ = unix.Fchmodat(fd, de.Name(), 0700, 0)
				subFD, err = unix.Openat(fd, de.Name(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
				if err != nil {
					continue
				}
			}
			sub := os.NewFile(uintptr(subFD), de.Name())
			chmodDirsWritable(sub, depth+1)
			sub.Close()
		}
	}
}

func archiveCommand(cmd *exec.Cmd, f *os.File, password string) {
	cmd.ExtraFiles = []*os.File{f}
	cmd.Stdin = strings.NewReader(password + "\n")
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
}
