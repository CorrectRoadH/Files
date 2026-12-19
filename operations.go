package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"sort"
	"time"

	"golang.org/x/sys/unix"

	"github.com/CorrectRoadH/Files/plugins"
)

const trashName = ".files-trash"

var trashID = regexp.MustCompile("^[0-9a-f]{64}$")

func localPath(p []string) bool {
	return plugins.ValidPath(p) && (len(p) == 0 || p[0] != trashName)
}

// Pin each directory before the next lookup, refusing symlinks even when they
// point back into the exported tree.
func descend(root *os.Root, parts []string) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		if !plugins.Segment(part) {
			dir.Close()
			return nil, plugins.ErrInvalid
		}
		st, err := dir.Lstat(part)
		if err != nil || !st.IsDir() {
			dir.Close()
			return nil, plugins.ErrInvalid
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(st, actual) {
			next.Close()
			return nil, plugins.ErrInvalid
		}
		dir = next
	}
	return dir, nil
}

func (l Local) directory(parts []string) (*os.Root, error) {
	if !localPath(parts) {
		return nil, plugins.ErrInvalid
	}
	return descend(l.root, parts)
}

func (l Local) parent(parts []string) (*os.Root, string, error) {
	if len(parts) == 0 || !localPath(parts) {
		return nil, "", plugins.ErrInvalid
	}
	n := len(parts) - 1
	dir, err := l.directory(parts[:n])
	return dir, parts[n], err
}

func move(src *os.Root, name string, dst *os.Root, target string) error {
	info, err := src.Lstat(name)
	if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
		return plugins.ErrInvalid
	}
	a, err := src.Open(".")
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := dst.Open(".")
	if err != nil {
		return err
	}
	defer b.Close()
	return unix.Renameat2(int(a.Fd()), name, int(b.Fd()), target, unix.RENAME_NOREPLACE)
}

func (l Local) Move(from, to []string) error {
	a, name, err := l.parent(from)
	if err != nil {
		return err
	}
	defer a.Close()
	b, target, err := l.parent(to)
	if err != nil {
		return err
	}
	defer b.Close()
	return move(a, name, b, target)
}
func (l Local) Mkdir(parts []string) error {
	dir, name, err := l.parent(parts)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Mkdir(name, 0750)
}

type Trashed struct {
	ID      string    `json:"id"`
	Path    []string  `json:"path"`
	Deleted time.Time `json:"deleted"`
}

func (l Local) Trash(parts []string) error {
	parent, name, err := l.parent(parts)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = l.root.Mkdir(trashName, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	base, err := descend(l.root, []string{trashName})
	if err != nil {
		return err
	}
	defer base.Close()
	id := randomID()
	if err = base.Mkdir(id, 0700); err != nil {
		return err
	}
	slot, err := descend(base, []string{id})
	if err != nil {
		return err
	}
	defer slot.Close()
	raw, err := json.Marshal(Trashed{id, parts, time.Now().UTC()})
	if err != nil {
		return err
	}
	if err = slot.WriteFile("metadata.json", raw, 0600); err != nil {
		return err
	}
	if err = move(parent, name, slot, "item"); err != nil {
		slot.Remove("metadata.json")
		base.Remove(id)
	}
	return err
}
func trashRecord(slot *os.Root, id string) (Trashed, error) {
	var record Trashed
	info, err := slot.Lstat("metadata.json")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<17 {
		return record, plugins.ErrInvalid
	}
	raw, err := slot.ReadFile("metadata.json")
	if err != nil || json.Unmarshal(raw, &record) != nil || record.ID != id || len(record.Path) == 0 || !localPath(record.Path) {
		return record, plugins.ErrInvalid
	}
	_, err = slot.Lstat("item")
	return record, err
}
func (l Local) TrashList(ctx context.Context) ([]Trashed, error) {
	records := []Trashed{}
	if _, err := l.root.Lstat(trashName); errors.Is(err, fs.ErrNotExist) {
		return records, nil
	}
	base, err := descend(l.root, []string{trashName})
	if err != nil {
		return nil, err
	}
	defer base.Close()
	f, err := base.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !trashID.MatchString(item.Name()) {
			continue
		}
		slot, err := descend(base, []string{item.Name()})
		if err != nil {
			continue
		}
		record, err := trashRecord(slot, item.Name())
		slot.Close()
		if err == nil {
			records = append(records, record)
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Deleted.After(records[j].Deleted) })
	return records, nil
}
func (l Local) Restore(id string) error {
	if !trashID.MatchString(id) {
		return plugins.ErrInvalid
	}
	base, err := descend(l.root, []string{trashName})
	if err != nil {
		return err
	}
	defer base.Close()
	slot, err := descend(base, []string{id})
	if err != nil {
		return err
	}
	defer slot.Close()
	record, err := trashRecord(slot, id)
	if err != nil {
		return err
	}
	parent, name, err := l.parent(record.Path)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = move(slot, "item", parent, name); err != nil {
		return err
	}
	slot.Remove("metadata.json")
	base.Remove(id)
	return nil
}

func result(w http.ResponseWriter, v any, err error) {
	switch {
	case errors.Is(err, fs.ErrExist):
		fail(w, 409, "同名文件或目录已存在，未覆盖")
	case err != nil:
		fail(w, 422, "操作失败，请检查路径、权限和目标目录")
	default:
		send(w, 200, v)
	}
}

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 429, "请稍后重试")
		return
	}
	dir := r.URL.Query()["dir"]
	name := r.URL.Query().Get("name")
	if !localPath(dir) || !plugins.Segment(name) {
		fail(w, 400, "无效文件名")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, plugins.MaxRead))
	if err != nil {
		fail(w, 413, "上传失败，文件上限 32 MiB")
		return
	}
	result(w, true, s.local.Import(r.Context(), dir, name, data))
}
