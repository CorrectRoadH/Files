package documents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
)

const retention = 30

type entry struct {
	ID       string    `json:"id"`
	Size     int       `json:"size"`
	Modified time.Time `json:"modified"`
}
type index struct {
	dir     *os.File
	key     string
	Digest  string  `json:"digest"`
	Entries []entry `json:"entries"`
}

// Count is a listing hint. Only inspect stat metadata and the small index.
// Content access separately checks the current document and snapshot hashes.
func Count(root *os.Root, path []string) int {
	if !validPath(path) {
		return 0
	}
	dir, name, err := parent(root, path)
	if err != nil {
		return 0
	}
	defer dir.Close()
	f, err := open(dir, name, unix.O_PATH)
	if err != nil {
		return 0
	}
	defer f.Close()
	st, err := metadata(f)
	if err != nil {
		return 0
	}
	h, err := openHistory(dir, name, identity(st), false)
	if err != nil || h.dir == nil {
		return 0
	}
	defer h.dir.Close()
	return len(h.Entries)
}

// Counts is a directory-batched version of Count that opens dirPath and its
// .files-versions directory at most once. When .files-versions does not exist,
// it short-circuits in O(1) instead of descending per file.
func Counts(root *os.Root, dirPath []string, names []string) map[string]int {
	if len(names) == 0 || !fsroot.LocalPath(dirPath) {
		return nil
	}
	dir, err := openDir(root, dirPath)
	if err != nil {
		return nil
	}
	defer dir.Close()
	base, err := historyDir(dir, ".files-versions", false)
	if err != nil {
		return nil
	}
	defer base.Close()
	dirEntries, err := base.ReadDir(-1)
	if err != nil || len(dirEntries) == 0 {
		return nil
	}
	existing := make(map[string]struct{}, len(dirEntries))
	for _, e := range dirEntries {
		// Accept DT_UNKNOWN (Type()==0) as well as directories for FUSE mounts.
		if e.IsDir() || e.Type() == 0 {
			existing[e.Name()] = struct{}{}
		}
	}
	if len(existing) == 0 {
		return nil
	}
	out := make(map[string]int, min(len(existing), len(names)))
	for _, name := range names {
		if !fsroot.Segment(name) || strings.HasPrefix(name, ".files-") {
			continue
		}
		key := digest(name)
		if _, ok := existing[key]; !ok {
			continue
		}
		sub, err := historyDir(base, key, false)
		if err != nil {
			continue
		}
		f, err := open(dir, name, unix.O_PATH)
		if err != nil {
			sub.Close()
			continue
		}
		st, err := metadata(f)
		f.Close()
		if err != nil {
			sub.Close()
			continue
		}
		h := &index{dir: sub, key: identity(st), Entries: []entry{}}
		if err := h.read(); err == nil && len(h.Entries) > 0 {
			out[name] = len(h.Entries)
		}
		sub.Close()
	}
	return out
}

func historyDir(parent *os.File, name string, create bool) (*os.File, error) {
	if create {
		if err := unix.Mkdirat(fd(parent), name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return open(parent, name, unix.O_DIRECTORY)
}
func openHistory(dir *os.File, name, key string, create bool) (*index, error) {
	h := &index{key: key, Entries: []entry{}}
	base, err := historyDir(dir, ".files-versions", create)
	if err == nil {
		defer base.Close()
		h.dir, err = historyDir(base, digest(name), create)
	}
	if errors.Is(err, os.ErrNotExist) && !create {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	err = h.read()
	if err != nil {
		h.dir.Close()
		return nil, err
	}
	return h, nil
}
func validHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func (h *index) read() error {
	f, err := open(h.dir, h.key+".json", unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := metadata(f)
	if err != nil || st.Size > 16384 {
		return invalid
	}
	b := make([]byte, st.Size)
	if _, err := f.ReadAt(b, 0); err != nil {
		return err
	}
	if json.Unmarshal(b, h) != nil || !validHash(h.Digest) || len(h.Entries) == 0 || len(h.Entries) > retention {
		return invalid
	}
	seen := map[string]bool{}
	for _, v := range h.Entries {
		if !validHash(v.ID) || seen[v.ID] || v.Size < 0 || v.Size > maxText || v.Modified.IsZero() {
			return invalid
		}
		seen[v.ID] = true
	}
	return nil
}
func snapshotID(text string, t time.Time) string {
	return digest(t.UTC().Format(time.RFC3339Nano) + digest(text))
}
func (h *index) snapshot(id string) (document, error) {
	for _, v := range h.Entries {
		if v.ID != id {
			continue
		}
		snap, err := load(h.dir, id+".txt")
		if err != nil {
			return document{}, err
		}
		defer snap.file.Close()
		if len(snap.Text) != v.Size || snapshotID(snap.Text, v.Modified) != id {
			return document{}, invalid
		}
		return document{snap.Text, id}, nil
	}
	return document{}, os.ErrNotExist
}

func remove(dir *os.File, name string) { _ = unix.Unlinkat(fd(dir), name, 0) }
func writeFile(dir *os.File, name, text string, original *source) (*os.File, error) {
	f, err := open(dir, name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY)
	if err != nil {
		return nil, err
	}
	if _, err = f.WriteString(text); err == nil && original != nil {
		err = preserve(original, f)
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		f.Close()
		remove(dir, name)
		return nil, err
	}
	return f, nil
}

// Retain ownership, ordinary mode bits, ACLs and user metadata. Refuse
// privileged files rather than reattaching privileges to edited content.
func preserve(old *source, f *os.File) error {
	st := old.stat
	if st.Mode&07000 != 0 {
		return invalid
	}
	if int(st.Uid) != os.Geteuid() || int(st.Gid) != os.Getegid() {
		if err := f.Chown(int(st.Uid), int(st.Gid)); err != nil {
			if !errors.Is(err, unix.EPERM) {
				return err
			}
			// Non-root users editing a group-writable file owned by another UID
			// cannot chown to that UID; preserve the group when possible.
			if int(st.Gid) != os.Getegid() {
				_ = f.Chown(-1, int(st.Gid))
			}
		}
	}
	if err := f.Chmod(os.FileMode(st.Mode & 0777)); err != nil {
		return err
	}
	names := make([]byte, 65536)
	n, err := unix.Flistxattr(fd(old.file), names)
	if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
		return nil
	}
	if err != nil {
		return err
	}
	// A default directory ACL may have been inherited by the new file.
	if err := unix.Fremovexattr(fd(f), "system.posix_acl_access"); err != nil && !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) && !errors.Is(err, unix.EOPNOTSUPP) {
		return err
	}
	buf := make([]byte, 65536)
	for _, key := range strings.Split(string(names[:n]), "\x00") {
		if key == "" || key == "security.selinux" || key == "security.ima" {
			continue
		}
		if key != "system.posix_acl_access" && !strings.HasPrefix(key, "user.") {
			return invalid
		}
		size, err := unix.Fgetxattr(fd(old.file), key, buf)
		if err != nil {
			return err
		}
		if err = unix.Fsetxattr(fd(f), key, buf[:size], 0); err != nil {
			return err
		}
	}
	return nil
}

// Stage a complete replacement index before publishing the document. A
// failed rename leaves the old file and its index intact. Only prune after
// publication, when the new index is reachable.
func (h *index) stage(old *source, key, text string) (finish func(bool), err error) {
	now := time.Now().UTC()
	item := entry{snapshotID(old.Text, now), len(old.Text), now}
	next := index{Digest: digest(text), Entries: append([]entry{item}, h.Entries...)}
	if len(next.Entries) > retention {
		next.Entries = next.Entries[:retention]
	}
	b, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	snapshot := item.ID + ".txt"
	f, err := writeFile(h.dir, snapshot, old.Text, nil)
	if err != nil {
		return nil, err
	}
	f.Close()
	filename := key + ".json"
	idx, err := writeFile(h.dir, filename, string(b), nil)
	if err != nil {
		remove(h.dir, snapshot)
		return nil, err
	}
	idx.Close()
	finish = func(committed bool) {
		if !committed {
			remove(h.dir, filename)
			remove(h.dir, snapshot)
			return
		}
		if len(h.Entries) > 0 {
			remove(h.dir, h.key+".json")
		}
		if len(h.Entries) == retention {
			remove(h.dir, h.Entries[retention-1].ID+".txt")
		}
	}
	if err = h.dir.Sync(); err != nil {
		finish(false)
		return nil, err
	}
	return finish, nil
}

func publish(ctx context.Context, dir *os.File, name, text string, old *source, h *index) (document, error) {
	tmp := ".files-edit-" + rand.Text()
	f, err := writeFile(dir, tmp, text, old)
	if err != nil {
		return document{}, err
	}
	defer f.Close()
	committed := false
	defer func() {
		if !committed {
			remove(dir, tmp)
		}
	}()
	st, err := metadata(f)
	if err != nil {
		return document{}, err
	}
	if old != nil {
		finish, err := h.stage(old, identity(st), text)
		if err != nil {
			return document{}, err
		}
		defer func() { finish(committed) }()
		// Recheck after staging in case an external writer changed the file.
		check, err := open(dir, name, unix.O_PATH)
		if err != nil {
			return document{}, conflict
		}
		current, err := metadata(check)
		check.Close()
		if err != nil || identity(current) != old.identity || current.Ctime != old.stat.Ctime {
			return document{}, conflict
		}
	}
	if err = ctx.Err(); err != nil {
		return document{}, err
	}
	if old == nil {
		err = fsroot.RenameNoReplace(fd(dir), tmp, fd(dir), name)
	} else {
		err = unix.Renameat(fd(dir), tmp, fd(dir), name)
	}
	if err != nil {
		return document{}, err
	}
	committed = true
	_ = dir.Sync()
	if after, err := metadata(f); err == nil {
		st = after
	}
	return document{text, version(st, text)}, nil
}
