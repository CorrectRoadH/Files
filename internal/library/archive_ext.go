package library

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var (
	ErrPasswordRequired = errors.New("压缩包已加密，请输入正确密码")
	errSevenZipMissing  = errors.New("服务器未安装 7z/7zz，暂不支持加密压缩包或 7z/RAR 格式")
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
	if isSevenZipExt(parts[len(parts)-1]) {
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
	if len(parts) == 0 || len(destination) == 0 || !valid(destination) {
		return errUnsafe
	}
	if isSevenZipExt(parts[len(parts)-1]) {
		return extractWithSevenZip(ctx, root, parts, destination, password)
	}
	err := extractNative(ctx, root, parts, destination)
	if errors.Is(err, ErrPasswordRequired) {
		if password == "" {
			return ErrPasswordRequired
		}
		return extractWithSevenZip(ctx, root, parts, destination, password)
	}
	return err
}

func listWithSevenZip(ctx context.Context, root *os.Root, parts []string, password string) ([]ArchiveEntry, error) {
	tool, err := findSevenZip()
	if err != nil {
		return nil, err
	}
	f, err := open(ctx, root, parts)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errUnsafe
	}
	if info.Size() > maxArchive {
		return nil, errLimit
	}
	return runSevenZipList(ctx, tool, f, password)
}

func runSevenZipList(ctx context.Context, tool string, f *os.File, password string) ([]ArchiveEntry, error) {
	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fdPath := fmt.Sprintf("/proc/self/fd/%d", f.Fd())
	args := []string{"l", "-slt", "-ba", "-y", "-p" + password, "--", fdPath}
	cmd := exec.CommandContext(subCtx, tool, args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, limit: 8 << 20}
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
	err := cmd.Run()
	runtime.KeepAlive(f)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if looksLikePasswordError(stderr.String()) || looksLikePasswordError(stdout.String()) {
			return nil, ErrPasswordRequired
		}
		return nil, errUnsafe
	}
	entries, encrypted, err := parseSevenZipListing(stdout.Bytes())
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

// parseSevenZipListing parses `7z l -slt -ba` output and validates all safety and size invariants.
func parseSevenZipListing(raw []byte) ([]ArchiveEntry, bool, error) {
	limits := archiveLimits{seen: make(map[string]entryKind)}
	entries := []ArchiveEntry{}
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
		if b.hasLink || strings.HasPrefix(b.mode, "l") {
			return errUnsafe
		}
		clean := strings.TrimPrefix(b.path, "./")
		if b.folder {
			if b.path == "." || (clean == "" && b.path == "./") {
				return nil
			}
			clean = strings.TrimSuffix(clean, "/")
			b.size = 0
		}
		e := ArchiveEntry{Name: clean, Size: b.size, Directory: b.folder}
		if err := limits.add(e); err != nil {
			return err
		}
		entries = append(entries, e)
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
	srcFile, err := open(ctx, root, parts)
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
	entries, err := runSevenZipList(ctx, tool, srcFile, password)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if len(destination)+strings.Count(e.Name, "/")+1 > 64 {
			return errLimit
		}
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

	stageDir, err := stage.Open(".")
	if err != nil {
		return err
	}
	defer stageDir.Close()
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	fdPath := fmt.Sprintf("/proc/self/fd/%d", srcFile.Fd())
	outPath := fmt.Sprintf("/proc/self/fd/%d", stageDir.Fd())
	cmd := exec.CommandContext(subCtx, tool, "x", "-y", "-bd", "-snl", "-snh", "-p"+password, "-o"+outPath, "--", fdPath)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 << 10}
	err = cmd.Run()
	runtime.KeepAlive(srcFile)
	runtime.KeepAlive(stageDir)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if looksLikePasswordError(stderr.String()) {
			return ErrPasswordRequired
		}
		return errUnsafe
	}
	// Post-verify extracted tree contains only safe regular files/dirs within limits.
	remaining := maxEntries
	var total int64
	if err := walk(ctx, stageDir, nil, &remaining, nil, func(p []string, _ *os.File, i os.FileInfo) error {
		if !valid(p) {
			return errUnsafe
		}
		if !i.IsDir() {
			if !i.Mode().IsRegular() {
				return errUnsafe
			}
			total += i.Size()
			if total > maxExpanded {
				return errLimit
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return unix.Renameat2(fd, tmp, fd, target, unix.RENAME_NOREPLACE)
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
