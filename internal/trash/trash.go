// Package trash provides safe, recoverable trash inspection, targeted restore,
// permanent deletion and empty operations inside a scoped *os.Root.
package trash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	DirName    = ".files-trash"
	MaxList    = 10000
	MaxPreview = 4 << 20
)

var (
	ErrInvalid     = errors.New("回收站项目或路径无效")
	ErrUnsupported = errors.New("仅支持预览不超过 4 MiB 的 UTF-8 文本")
	idPattern      = regexp.MustCompile("^[0-9a-f]{64}$")
)

type Record struct {
	ID        string    `json:"id"`
	Path      []string  `json:"path"`
	Deleted   time.Time `json:"deleted"`
	Directory bool      `json:"directory"`
	Size      int64     `json:"size"`
}

type Entry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
}

type EmptyResult struct {
	Deleted int `json:"deleted"`
	Skipped int `json:"skipped"`
}

func validSegment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && utf8.ValidString(s) && s != "." && s != ".." &&
		!strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validUserPath(parts []string) bool {
	if len(parts) > 64 {
		return false
	}
	for _, p := range parts {
		if !validSegment(p) || strings.HasPrefix(p, ".files-") {
			return false
		}
	}
	return true
}

func descend(root *os.Root, parts []string) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		if !validSegment(part) {
			dir.Close()
			return nil, ErrInvalid
		}
		st, err := dir.Lstat(part)
		if err != nil || !st.IsDir() {
			dir.Close()
			return nil, ErrInvalid
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(st, actual) {
			next.Close()
			return nil, ErrInvalid
		}
		dir = next
	}
	return dir, nil
}

func readSlot(slot *os.Root, id string) (Record, error) {
	var rec Record
	metaInfo, err := slot.Lstat("metadata.json")
	if err != nil || !metaInfo.Mode().IsRegular() || metaInfo.Size() > 1<<17 {
		return rec, ErrInvalid
	}
	raw, err := slot.ReadFile("metadata.json")
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.ID != id || len(rec.Path) == 0 || !validUserPath(rec.Path) {
		return rec, ErrInvalid
	}
	itemInfo, err := slot.Lstat("item")
	if err != nil || !(itemInfo.IsDir() || itemInfo.Mode().IsRegular()) {
		return rec, ErrInvalid
	}
	rec.Directory = itemInfo.IsDir()
	rec.Size = itemInfo.Size()
	return rec, nil
}

// List returns up to MaxList valid trash entries sorted newest first.
func List(ctx context.Context, root *os.Root) ([]Record, error) {
	records := []Record{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := root.Lstat(DirName); errors.Is(err, fs.ErrNotExist) {
		return records, nil
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return nil, err
	}
	defer base.Close()
	f, err := base.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(MaxList + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(items) > MaxList {
		items = items[:MaxList]
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !idPattern.MatchString(item.Name()) {
			continue
		}
		slot, err := descend(base, []string{item.Name()})
		if err != nil {
			continue
		}
		rec, err := readSlot(slot, item.Name())
		slot.Close()
		if err == nil {
			records = append(records, rec)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Deleted.After(records[j].Deleted) })
	return records, nil
}

// Purge permanently deletes a single trash item by ID.
func Purge(ctx context.Context, root *os.Root, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !idPattern.MatchString(id) {
		return ErrInvalid
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return err
	}
	defer base.Close()
	slot, err := descend(base, []string{id})
	if err != nil {
		return err
	}
	_, err = readSlot(slot, id)
	slot.Close()
	if err != nil {
		return err
	}
	return base.RemoveAll(id)
}

// Empty permanently deletes all valid trash items inside root.
func Empty(ctx context.Context, root *os.Root) (EmptyResult, error) {
	var res EmptyResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if _, err := root.Lstat(DirName); errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return res, err
	}
	defer base.Close()
	// Re-open the directory handle across deletion passes so removing entries
	// never causes filesystems to skip remaining entries past a ReadDir batch.
	seenSkipped := make(map[string]struct{})
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		f, err := base.Open(".")
		if err != nil {
			return res, err
		}
		batch, readErr := f.ReadDir(256)
		f.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return res, readErr
		}
		if len(batch) == 0 {
			return res, nil
		}
		progressed := false
		for _, item := range batch {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			name := item.Name()
			if _, already := seenSkipped[name]; already {
				continue
			}
			if !idPattern.MatchString(name) {
				seenSkipped[name] = struct{}{}
				res.Skipped++
				continue
			}
			if err := base.RemoveAll(name); err != nil {
				seenSkipped[name] = struct{}{}
				res.Skipped++
			} else {
				res.Deleted++
				progressed = true
			}
		}
		if !progressed {
			// If more than 256 unremovable entries exist, finish counting them once.
			if !errors.Is(readErr, io.EOF) {
				f, err := base.Open(".")
				if err != nil {
					return res, err
				}
				rest, _ := f.ReadDir(MaxList + 1)
				f.Close()
				for _, item := range rest {
					name := item.Name()
					if _, already := seenSkipped[name]; already {
						continue
					}
					if !idPattern.MatchString(name) {
						seenSkipped[name] = struct{}{}
						res.Skipped++
						continue
					}
					if err := base.RemoveAll(name); err != nil {
						seenSkipped[name] = struct{}{}
						res.Skipped++
					} else {
						res.Deleted++
					}
				}
			}
			return res, nil
		}
	}
}

// RestoreTo moves a trashed item into destinationDir (with optional newName; defaults to original basename)
// using atomic renameat2(RENAME_NOREPLACE) so existing files are never overwritten.
func RestoreTo(ctx context.Context, root *os.Root, id string, destinationDir []string, newName string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(id) || !validUserPath(destinationDir) {
		return nil, ErrInvalid
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return nil, err
	}
	defer base.Close()
	slot, err := descend(base, []string{id})
	if err != nil {
		return nil, err
	}
	defer slot.Close()
	rec, err := readSlot(slot, id)
	if err != nil {
		return nil, err
	}
	name := newName
	if name == "" {
		name = rec.Path[len(rec.Path)-1]
	}
	targetPath := append(append([]string(nil), destinationDir...), name)
	if !validUserPath(targetPath) {
		return nil, ErrInvalid
	}
	dst, err := descend(root, destinationDir)
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	srcDir, err := slot.Open(".")
	if err != nil {
		return nil, err
	}
	defer srcDir.Close()
	dstDir, err := dst.Open(".")
	if err != nil {
		return nil, err
	}
	defer dstDir.Close()
	if err := unix.Renameat2(int(srcDir.Fd()), "item", int(dstDir.Fd()), name, unix.RENAME_NOREPLACE); err != nil {
		return nil, err
	}
	_ = slot.Remove("metadata.json")
	_ = base.Remove(id)
	return targetPath, nil
}

// ListEntries browses the contents of a trashed directory at relPath without restoring it.
func ListEntries(ctx context.Context, root *os.Root, id string, relPath []string) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(id) || !validUserPath(relPath) {
		return nil, ErrInvalid
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return nil, err
	}
	defer base.Close()
	slot, err := descend(base, []string{id})
	if err != nil {
		return nil, err
	}
	defer slot.Close()
	rec, err := readSlot(slot, id)
	if err != nil || !rec.Directory {
		return nil, ErrInvalid
	}
	target, err := descend(slot, append([]string{"item"}, relPath...))
	if err != nil {
		return nil, err
	}
	defer target.Close()
	f, err := target.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(MaxList + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(items) > MaxList {
		return nil, ErrInvalid
	}
	entries := []Entry{}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validSegment(item.Name()) || strings.HasPrefix(item.Name(), ".files-") {
			continue
		}
		info, err := target.Lstat(item.Name())
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			entries = append(entries, Entry{Name: item.Name(), Directory: info.IsDir(), Size: info.Size()})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Directory != entries[j].Directory {
			return entries[i].Directory
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

// ReadText reads up to 4 MiB of UTF-8 text from a trashed file or a file inside a trashed directory.
func ReadText(ctx context.Context, root *os.Root, id string, relPath []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !idPattern.MatchString(id) || !validUserPath(relPath) {
		return "", ErrInvalid
	}
	base, err := descend(root, []string{DirName})
	if err != nil {
		return "", err
	}
	defer base.Close()
	slot, err := descend(base, []string{id})
	if err != nil {
		return "", err
	}
	defer slot.Close()
	rec, err := readSlot(slot, id)
	if err != nil {
		return "", err
	}
	var parent *os.Root
	var fileName string
	if len(relPath) == 0 {
		if rec.Directory {
			return "", ErrInvalid
		}
		parent = slot
		fileName = "item"
	} else {
		if !rec.Directory {
			return "", ErrInvalid
		}
		dir, err := descend(slot, append([]string{"item"}, relPath[:len(relPath)-1]...))
		if err != nil {
			return "", err
		}
		defer dir.Close()
		parent = dir
		fileName = relPath[len(relPath)-1]
	}
	st, err := parent.Lstat(fileName)
	if err != nil || !st.Mode().IsRegular() {
		return "", ErrInvalid
	}
	if st.Size() > MaxPreview {
		return "", ErrUnsupported
	}
	f, err := parent.Open(fileName)
	if err != nil {
		return "", err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		return "", ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxPreview+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxPreview || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", ErrUnsupported
	}
	return string(data), ctx.Err()
}
