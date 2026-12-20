// Package trash provides safe, recoverable trash inspection, targeted restore,
// permanent deletion and empty operations inside a scoped *os.Root.
package trash

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/fsroot"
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

// ValidID reports whether id is a valid 64-character lowercase hex trash ID.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

func randomID() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func moveNoReplace(src *os.Root, name string, dst *os.Root, target string) error {
	info, err := src.Lstat(name)
	if err != nil {
		return err
	}
	if !(info.IsDir() || info.Mode().IsRegular()) {
		return ErrInvalid
	}
	srcDir, err := src.Open(".")
	if err != nil {
		return err
	}
	defer srcDir.Close()
	dstDir, err := dst.Open(".")
	if err != nil {
		return err
	}
	defer dstDir.Close()
	return fsroot.RenameNoReplace(int(srcDir.Fd()), name, int(dstDir.Fd()), target)
}

// trashBases returns open handles to every existing .files-trash directory
// under root: root/.files-trash plus <top-level-dir>/.files-trash for
// separately mounted volumes (e.g. bindfs sub-mounts under a read-only root).
func trashBases(root *os.Root) []*os.Root {
	var bases []*os.Root
	if b, err := fsroot.Descend(root, []string{DirName}); err == nil {
		bases = append(bases, b)
	}
	f, err := root.Open(".")
	if err != nil {
		return bases
	}
	entries, _ := f.ReadDir(256)
	f.Close()
	for _, entry := range entries {
		name := entry.Name()
		if !fsroot.Segment(name) || strings.HasPrefix(name, ".files-") {
			continue
		}
		st, err := root.Lstat(name)
		if err != nil || !st.IsDir() {
			continue
		}
		if b, err := fsroot.Descend(root, []string{name, DirName}); err == nil {
			bases = append(bases, b)
		}
	}
	return bases
}

// findSlot locates a trashed item across root/.files-trash and per-volume
// .files-trash directories, returning open handles to both base and slot.
func findSlot(root *os.Root, id string) (*os.Root, *os.Root, error) {
	bases := trashBases(root)
	var lastErr error = fs.ErrNotExist
	for i, base := range bases {
		slot, err := fsroot.Descend(base, []string{id})
		if err == nil {
			for j, other := range bases {
				if j != i {
					other.Close()
				}
			}
			return base, slot, nil
		}
		base.Close()
		lastErr = err
	}
	return nil, nil, lastErr
}

// trashParentFor chooses the container root for creating .files-trash when
// trashing parts. On single-filesystem roots it uses root; when parts[0] lives
// on a separate mountpoint (st_dev differs, e.g. bindfs mounts) or root is
// read-only, it keeps .files-trash on the same volume so Trash remains an O(1)
// same-device rename without writing to a read-only parent or OS disk.
func trashParentFor(root *os.Root, parts []string) (*os.Root, bool, error) {
	if len(parts) >= 2 {
		if vol, err := fsroot.Descend(root, parts[:1]); err == nil {
			if !fsroot.SameDevice(root, vol) {
				return vol, true, nil
			}
			// Same device: check if root is writable; if not (e.g. read-only root
			// over a writable sub-directory), fall back to vol.
			if err := root.Mkdir(DirName, 0700); err == nil || errors.Is(err, fs.ErrExist) {
				vol.Close()
				return root, false, nil
			} else if errors.Is(err, unix.EROFS) || errors.Is(err, fs.ErrPermission) {
				return vol, true, nil
			} else {
				vol.Close()
				return nil, false, err
			}
		}
	}
	return root, false, nil
}

func readSlot(slot *os.Root, id string) (Record, error) {
	var rec Record
	metaInfo, err := slot.Lstat("metadata.json")
	if err != nil || !metaInfo.Mode().IsRegular() || metaInfo.Size() > 1<<17 {
		return rec, ErrInvalid
	}
	raw, err := slot.ReadFile("metadata.json")
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.ID != id || len(rec.Path) == 0 || !fsroot.LocalPath(rec.Path) {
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

// Inspect loads the metadata record for a single trashed item.
func Inspect(root *os.Root, id string) (Record, error) {
	if !ValidID(id) {
		return Record{}, ErrInvalid
	}
	base, slot, err := findSlot(root, id)
	if err != nil {
		return Record{}, err
	}
	defer base.Close()
	defer slot.Close()
	return readSlot(slot, id)
}

// Trash moves the regular file or directory at parts into the scoped trash.
func Trash(root *os.Root, parts []string) error {
	if len(parts) == 0 || !fsroot.LocalPath(parts) {
		return ErrInvalid
	}
	parent, err := fsroot.Descend(root, parts[:len(parts)-1])
	if err != nil {
		return err
	}
	defer parent.Close()
	name := parts[len(parts)-1]
	info, err := parent.Lstat(name)
	if err != nil {
		return err
	}
	if !(info.IsDir() || info.Mode().IsRegular()) {
		return ErrInvalid
	}
	container, owned, err := trashParentFor(root, parts)
	if err != nil {
		return err
	}
	if owned {
		defer container.Close()
	}
	if err = container.Mkdir(DirName, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	base, err := fsroot.Descend(container, []string{DirName})
	if err != nil {
		return err
	}
	defer base.Close()
	id := randomID()
	if err = base.Mkdir(id, 0700); err != nil {
		return err
	}
	slot, err := fsroot.Descend(base, []string{id})
	if err != nil {
		return err
	}
	defer slot.Close()
	raw, err := json.Marshal(struct {
		ID      string    `json:"id"`
		Path    []string  `json:"path"`
		Deleted time.Time `json:"deleted"`
	}{
		ID:      id,
		Path:    parts,
		Deleted: time.Now().UTC(),
	})
	if err != nil {
		_ = base.Remove(id)
		return err
	}
	if err = slot.WriteFile("metadata.json", raw, 0600); err != nil {
		_ = base.Remove(id)
		return err
	}
	if err = moveNoReplace(parent, name, slot, "item"); err != nil {
		_ = slot.Remove("metadata.json")
		_ = base.Remove(id)
		return err
	}
	return nil
}

// Restore moves a trashed item back to its original path without overwriting
// existing entries, returning the restored path.
func Restore(root *os.Root, id string) ([]string, error) {
	if !ValidID(id) {
		return nil, ErrInvalid
	}
	base, slot, err := findSlot(root, id)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	defer slot.Close()
	rec, err := readSlot(slot, id)
	if err != nil {
		return nil, err
	}
	parent, err := fsroot.Descend(root, rec.Path[:len(rec.Path)-1])
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if err = moveNoReplace(slot, "item", parent, rec.Path[len(rec.Path)-1]); err != nil {
		return nil, err
	}
	_ = slot.Remove("metadata.json")
	_ = base.Remove(id)
	return rec.Path, nil
}

// List returns up to MaxList valid trash entries sorted newest first.
func List(ctx context.Context, root *os.Root) ([]Record, error) {
	records := []Record{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bases := trashBases(root)
	seen := make(map[string]struct{})
	for _, base := range bases {
		func() {
			defer base.Close()
			f, err := base.Open(".")
			if err != nil {
				return
			}
			defer f.Close()
			items, err := f.ReadDir(MaxList + 1)
			if err != nil && !errors.Is(err, io.EOF) {
				return
			}
			if len(items) > MaxList {
				items = items[:MaxList]
			}
			for _, item := range items {
				if ctx.Err() != nil {
					return
				}
				if !idPattern.MatchString(item.Name()) {
					continue
				}
				if _, dup := seen[item.Name()]; dup {
					continue
				}
				slot, err := fsroot.Descend(base, []string{item.Name()})
				if err != nil {
					continue
				}
				rec, err := readSlot(slot, item.Name())
				slot.Close()
				if err == nil {
					seen[item.Name()] = struct{}{}
					records = append(records, rec)
				}
			}
		}()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Deleted.After(records[j].Deleted) })
	if len(records) > MaxList {
		records = records[:MaxList]
	}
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
	base, slot, err := findSlot(root, id)
	if err != nil {
		return err
	}
	defer base.Close()
	_, err = readSlot(slot, id)
	slot.Close()
	if err != nil {
		return err
	}
	return base.RemoveAll(id)
}

// Empty permanently deletes all valid trash items inside root and per-volume trash dirs.
func Empty(ctx context.Context, root *os.Root) (EmptyResult, error) {
	var res EmptyResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	bases := trashBases(root)
	for _, base := range bases {
		part, err := emptyBase(ctx, base)
		base.Close()
		res.Deleted += part.Deleted
		res.Skipped += part.Skipped
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

func emptyBase(ctx context.Context, base *os.Root) (EmptyResult, error) {
	var res EmptyResult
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
// using atomic renameat2(RENAME_NOREPLACE) (with FUSE/bindfs fallback) so existing files are never overwritten.
func RestoreTo(ctx context.Context, root *os.Root, id string, destinationDir []string, newName string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(id) || !fsroot.LocalPath(destinationDir) {
		return nil, ErrInvalid
	}
	base, slot, err := findSlot(root, id)
	if err != nil {
		return nil, err
	}
	defer base.Close()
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
	if !fsroot.LocalPath(targetPath) {
		return nil, ErrInvalid
	}
	dst, err := fsroot.Descend(root, destinationDir)
	if err != nil {
		return nil, err
	}
	defer dst.Close()
	if err := moveNoReplace(slot, "item", dst, name); err != nil {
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
	if !idPattern.MatchString(id) || !fsroot.LocalPath(relPath) {
		return nil, ErrInvalid
	}
	base, slot, err := findSlot(root, id)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	defer slot.Close()
	rec, err := readSlot(slot, id)
	if err != nil || !rec.Directory {
		return nil, ErrInvalid
	}
	target, err := fsroot.Descend(slot, append([]string{"item"}, relPath...))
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
		if !fsroot.Segment(item.Name()) || strings.HasPrefix(item.Name(), ".files-") {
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
	if !idPattern.MatchString(id) || !fsroot.LocalPath(relPath) {
		return "", ErrInvalid
	}
	base, slot, err := findSlot(root, id)
	if err != nil {
		return "", err
	}
	defer base.Close()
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
		dir, err := fsroot.Descend(slot, append([]string{"item"}, relPath[:len(relPath)-1]...))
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
