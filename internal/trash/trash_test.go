package trash

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fixture(t *testing.T) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func fakeID(seed string) string {
	h := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(h[:])
}

func seedTrashFile(t *testing.T, r *os.Root, id string, origPath []string, content string) {
	t.Helper()
	if err := r.MkdirAll(DirName+"/"+id, 0700); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(struct {
		ID      string    `json:"id"`
		Path    []string  `json:"path"`
		Deleted time.Time `json:"deleted"`
	}{id, origPath, time.Now().UTC()})
	if err := r.WriteFile(DirName+"/"+id+"/metadata.json", meta, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile(DirName+"/"+id+"/item", []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func seedTrashDir(t *testing.T, r *os.Root, id string, origPath []string) {
	t.Helper()
	if err := r.MkdirAll(DirName+"/"+id+"/item/sub", 0700); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(struct {
		ID      string    `json:"id"`
		Path    []string  `json:"path"`
		Deleted time.Time `json:"deleted"`
	}{id, origPath, time.Now().UTC()})
	if err := r.WriteFile(DirName+"/"+id+"/metadata.json", meta, 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile(DirName+"/"+id+"/item/sub/note.txt", []byte("hello trash"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile(DirName+"/"+id+"/item/bin.dat", []byte{0, 1, 2}, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestInspectRestoreToPurgeAndEmpty(t *testing.T) {
	ctx := t.Context()
	r := fixture(t)
	idFile := fakeID("file1")
	idDir := fakeID("dir1")
	idPurge := fakeID("purge1")
	seedTrashFile(t, r, idFile, []string{"old", "doc.txt"}, "important text")
	seedTrashDir(t, r, idDir, []string{"projects", "demo"})
	seedTrashFile(t, r, idPurge, []string{"temp.txt"}, "bye")

	list, err := List(ctx, r)
	if err != nil || len(list) != 3 {
		t.Fatalf("List: %+v %v", list, err)
	}

	// Browse deleted folder and read text before restoring.
	entries, err := ListEntries(ctx, r, idDir, nil)
	if err != nil || len(entries) != 2 || !entries[0].Directory || entries[0].Name != "sub" {
		t.Fatalf("ListEntries: %+v %v", entries, err)
	}
	txt, err := ReadText(ctx, r, idDir, []string{"sub", "note.txt"})
	if err != nil || txt != "hello trash" {
		t.Fatalf("ReadText dir: %q %v", txt, err)
	}
	if _, err := ReadText(ctx, r, idDir, []string{"bin.dat"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for binary, got %v", err)
	}
	txt, err = ReadText(ctx, r, idFile, nil)
	if err != nil || txt != "important text" {
		t.Fatalf("ReadText file: %q %v", txt, err)
	}

	// RestoreTo chosen destination with no-replace conflict guard.
	if err := r.MkdirAll("recovered", 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("recovered/doc.txt", []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreTo(ctx, r, idFile, []string{"recovered"}, ""); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected ErrExist, got %v", err)
	}
	target, err := RestoreTo(ctx, r, idFile, []string{"recovered"}, "doc-restored.txt")
	if err != nil || len(target) != 2 || target[1] != "doc-restored.txt" {
		t.Fatalf("RestoreTo renamed: %v %v", target, err)
	}
	data, err := r.ReadFile("recovered/doc-restored.txt")
	if err != nil || string(data) != "important text" {
		t.Fatalf("restored content mismatch: %q %v", data, err)
	}

	// Purge single item.
	if err := Purge(ctx, r, idPurge); err != nil {
		t.Fatal(err)
	}
	if err := Purge(ctx, r, "../bad"); err == nil {
		t.Fatal("accepted invalid purge ID")
	}

	// Empty remaining trash.
	res, err := Empty(ctx, r)
	if err != nil || res.Deleted != 1 || res.Skipped != 0 {
		t.Fatalf("Empty: %+v %v", res, err)
	}
	after, err := List(ctx, r)
	if err != nil || len(after) != 0 {
		t.Fatalf("expected empty trash, got %+v %v", after, err)
	}
}

func TestEmptyMoreThan256Items(t *testing.T) {
	ctx := t.Context()
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	const total = 310
	for i := range total {
		name := string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)%10)) + "-" + string(rune('0'+(i/260)%10))
		seedTrashFile(t, r, fakeID("batch-"+name), []string{"batch", name}, "data")
	}
	// Non-ID entry must be counted as skipped without blocking valid deletions.
	if err := r.WriteFile(DirName+"/stray.tmp", []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	res, err := Empty(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if res.Deleted != total || res.Skipped != 1 {
		t.Fatalf("Empty(>256): got deleted=%d skipped=%d, want %d/1", res.Deleted, res.Skipped, total)
	}
	remaining, err := List(ctx, r)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("remaining after Empty: %d err=%v", len(remaining), err)
	}
}

func TestTrashAndRestoreRoundTrip(t *testing.T) {
	ctx := t.Context()
	r := fixture(t)

	if err := r.MkdirAll("work/sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteFile("work/sub/doc.txt", []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Symlink("work", "link"); err != nil {
		t.Fatal(err)
	}

	// Refuse symlinks, internal paths, and empty paths.
	for _, bad := range [][]string{nil, {"link"}, {DirName}, {".files-tmp"}} {
		if err := Trash(r, bad); err == nil {
			t.Fatalf("Trash accepted invalid path: %v", bad)
		}
	}
	if err := Trash(r, []string{"missing"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing item, got %v", err)
	}

	// Trash a directory and verify Inspect & List.
	if err := Trash(r, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	list, err := List(ctx, r)
	if err != nil || len(list) != 1 || !list[0].Directory || len(list[0].Path) != 1 || list[0].Path[0] != "work" {
		t.Fatalf("List after Trash: %+v %v", list, err)
	}
	id := list[0].ID
	if !ValidID(id) || ValidID("not-a-hash") {
		t.Fatalf("ValidID mismatch for %q", id)
	}
	rec, err := Inspect(r, id)
	if err != nil || rec.ID != id || !rec.Directory || rec.Path[0] != "work" {
		t.Fatalf("Inspect: %+v %v", rec, err)
	}

	// Restore refuses to overwrite an existing file at original path.
	if err := r.WriteFile("work", []byte("conflict"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(r, id); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected fs.ErrExist on restore conflict, got %v", err)
	}
	if err := r.Remove("work"); err != nil {
		t.Fatal(err)
	}

	// Restore succeeds and returns the restored path.
	restored, err := Restore(r, id)
	if err != nil || len(restored) != 1 || restored[0] != "work" {
		t.Fatalf("Restore: %v %v", restored, err)
	}
	data, err := r.ReadFile("work/sub/doc.txt")
	if err != nil || string(data) != "original" {
		t.Fatalf("restored content mismatch: %q %v", data, err)
	}
	after, err := List(ctx, r)
	if err != nil || len(after) != 0 {
		t.Fatalf("trash not empty after Restore: %+v %v", after, err)
	}
	if _, err := Restore(r, "../bad"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Restore accepted invalid id: %v", err)
	}
}

func TestPerVolumeTrashUnderReadOnlyRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0555 directory permission checks")
	}
	rootDir := t.TempDir()
	volDir := filepath.Join(rootDir, "HDD-Storage")
	if err := os.MkdirAll(filepath.Join(volDir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volDir, "sub", "note.txt"), []byte("hello-nas"), 0600); err != nil {
		t.Fatal(err)
	}
	// Make root read-only like ZimaCube's /srv/files while HDD-Storage stays writable.
	if err := os.Chmod(rootDir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rootDir, 0700) })

	r, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	if err := Trash(r, []string{"HDD-Storage", "sub", "note.txt"}); err != nil {
		t.Fatalf("Trash under read-only root failed: %v", err)
	}
	ctx := t.Context()
	list, err := List(ctx, r)
	if err != nil || len(list) != 1 || len(list[0].Path) != 3 || list[0].Path[0] != "HDD-Storage" {
		t.Fatalf("List per-volume trash: %+v %v", list, err)
	}
	text, err := ReadText(ctx, r, list[0].ID, nil)
	if err != nil || text != "hello-nas" {
		t.Fatalf("ReadText per-volume trash: %q %v", text, err)
	}
	restored, err := Restore(r, list[0].ID)
	if err != nil || len(restored) != 3 || restored[2] != "note.txt" {
		t.Fatalf("Restore per-volume trash: %v %v", restored, err)
	}
	if b, err := r.ReadFile("HDD-Storage/sub/note.txt"); err != nil || string(b) != "hello-nas" {
		t.Fatalf("restored content mismatch: %q %v", b, err)
	}
}
