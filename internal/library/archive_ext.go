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

func runSevenZipList(ctx context.Context, tool string, f *os.File, password string, preview bool) ([]sevenZipEntry, error) {
	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(subCtx, tool, "l", "-slt", "-ba", "-y", "-sccUTF-8", "--", "/proc/self/fd/3")
	archiveCommand(cmd, f, password)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, limit: 64 << 20}
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if looksLikePasswordError(stderr.String()) || looksLikePasswordError(stdout.String()) {
			return nil, ErrPasswordRequired
		}
		return nil, ErrCorruptArchive
	}
	entries, encrypted, err := parseSevenZipListingRaw(stdout.Bytes(), preview)
	if err != nil {
		return nil, err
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
	parsed, encrypted, err := parseSevenZipListingRaw(raw, false)
	if err != nil {
		return nil, false, err
	}
	entries := make([]ArchiveEntry, len(parsed))
	for i, e := range parsed {
		entries[i] = e.ArchiveEntry
	}
	return entries, encrypted, nil
}

func parseSevenZipListingRaw(raw []byte, preview bool) ([]sevenZipEntry, bool, error) {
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

	sc := bufio.NewScanner(bytes.NewReader(raw))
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
	// Only Go chooses paths and creates files. The external decoder gets a
	// read-only descriptor, outputs one literal entry at a time on stdout
	// and cannot create links or choose a destination in the user's tree.
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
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
			cmd := exec.CommandContext(subCtx, tool, "x", "-so", "-spd", "-y", "-bsp0", "-sccUTF-8", "--", "/proc/self/fd/3", entry.rawPath)
			archiveCommand(cmd, srcFile, password)
			var stderr bytes.Buffer
			cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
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

func archiveCommand(cmd *exec.Cmd, f *os.File, password string) {
	cmd.ExtraFiles = []*os.File{f}
	cmd.Stdin = strings.NewReader(password + "\n")
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
}

type limitedWriter struct {
	w     *bytes.Buffer
	limit int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.w.Len()+len(p) > l.limit {
		return 0, errLimit
	}
	return l.w.Write(p)
}
