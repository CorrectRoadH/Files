package main

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/CorrectRoadH/Files/internal/trash"
	"github.com/CorrectRoadH/Files/plugins"
	"golang.org/x/sys/unix"
)

func testLocal(t *testing.T) Local {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return Local{root}
}
func TestCopyPublishesOnlyCompleteTrees(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"src", "src/child", "src/.files-versions", "dest"} {
		must(l.root.Mkdir(dir, 0700))
	}
	must(l.root.WriteFile("src/child/.notes", []byte("hidden"), 0600))
	must(l.root.Symlink(".notes", "src/child/alias"))
	browse, err := l.List(ctx, plugins.Input{Path: []string{"src", "child"}})
	if err != nil || len(browse) != 1 || browse[0].Name != ".notes" {
		t.Fatal("unexpected listing", browse, err)
	}
	copyTree := func() error { return l.copy(ctx, []string{"src"}, []string{"dest"}) }
	if !errors.Is(copyTree(), errIncompleteCopy) {
		t.Fatal("reported success with a skipped link")
	}
	f, err := l.root.Open("dest")
	must(err)
	files, err := f.ReadDir(-1)
	f.Close()
	must(err)
	if len(files) != 0 {
		t.Fatal("partial directory or staging files left behind")
	}
	must(l.root.Remove("src/child/alias"))
	must(copyTree())
	if b, err := l.root.ReadFile("dest/src/child/.notes"); err != nil || string(b) != "hidden" {
		t.Fatal("missing dotfile", err)
	}
	if _, err := l.root.Stat("dest/src/.files-versions"); !os.IsNotExist(err) {
		t.Fatal("copied internal history", err)
	}
	if !errors.Is(copyTree(), fs.ErrExist) {
		t.Fatal("overwrote existing directory")
	}
}

func TestListSkipsZeroModeInaccessibleEntries(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	if err := l.root.Mkdir("visible", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Mkdir("masked", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Chmod("masked", 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.root.Chmod("masked", 0700) })

	items, err := l.List(ctx, plugins.Input{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Name != "visible" {
		t.Fatalf("expected only visible entry, got %+v", items)
	}
	if err := l.root.Mkdir("dest", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := l.entries(ctx, nil, true); !errors.Is(err, errIncompleteCopy) {
		t.Fatalf("expected errIncompleteCopy for masked entry when copying, got %v", err)
	}
}

func TestTrashConflictAndRecovery(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(l.Mkdir([]string{"first"}))
	must(l.Import(ctx, []string{"first"}, "item", []byte("original")))
	must(l.Move([]string{"first"}, []string{"renamed"}))
	must(l.Trash([]string{"renamed"}))
	visible, err := l.List(ctx, plugins.Input{})
	must(err)
	if len(visible) != 0 {
		t.Fatal("hidden entries exposed", visible)
	}
	backup, err := trash.List(ctx, l.root)
	must(err)
	if len(backup) != 1 || backup[0].Path[0] != "renamed" {
		t.Fatal(backup)
	}
	must(l.Import(ctx, nil, "renamed", []byte("existing")))
	if !errors.Is(l.Restore(backup[0].ID), fs.ErrExist) {
		t.Fatal("restore clobbered destination")
	}
	must(l.Move([]string{"renamed"}, []string{"other"}))
	must(l.Restore(backup[0].ID))
	for name, expected := range map[string]string{"other": "existing", "renamed/item": "original"} {
		data, err := l.root.ReadFile(name)
		must(err)
		if string(data) != expected {
			t.Fatal("changed data")
		}
	}
	empty, err := trash.List(ctx, l.root)
	must(err)
	if len(empty) != 0 {
		t.Fatal("stale entry")
	}
}
func TestPathRestrictions(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	if err := l.root.Mkdir(trash.DirName, 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Symlink(trash.DirName, "alias"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{trash.DirName, "alias", "../outside", ".", "..", "bad/name", ""} {
		if _, err := l.List(ctx, plugins.Input{Path: []string{name}}); err == nil {
			t.Fatal(name)
		}
		if l.Mkdir([]string{name, "write"}) == nil {
			t.Fatal(name)
		}
		if l.Import(ctx, []string{name}, "write", nil) == nil {
			t.Fatal(name)
		}
	}
	if l.Import(ctx, nil, trash.DirName, nil) == nil || l.Trash([]string{trash.DirName}) == nil || l.Restore("../invalid") == nil {
		t.Fatal("reserved name accepted")
	}
}
func TestUploadRequiresSessionAndRefusesOverwrite(t *testing.T) {
	db, _ := newTestDB(t)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("test")); err != nil {
		t.Fatal(err)
	}
	l := testLocal(t)
	h := testServer(t, db, l).handler()
	for _, tc := range []struct {
		cookie bool
		status int
		data   string
	}{{false, 401, "not allowed"}, {true, 200, "saved"}, {true, 409, "conflict"}} {
		r := httptest.NewRequest("POST", "/api/providers/local/upload?name=file", strings.NewReader(tc.data))
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Content-Type", "application/octet-stream")
		if tc.cookie {
			r.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != tc.status {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	if b, err := l.root.ReadFile("file"); err != nil || string(b) != "saved" {
		t.Fatal(err)
	}
}

func TestHeavySlotsIsolatedFromFastSlots(t *testing.T) {
	db, _ := newTestDB(t)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("slot-test")); err != nil {
		t.Fatal(err)
	}
	l := testLocal(t)
	s := testServer(t, db, l)
	if cap(s.slots) != 16 || cap(s.heavySlots) != 4 {
		t.Fatalf("unexpected slot capacities: slots=%d heavySlots=%d", cap(s.slots), cap(s.heavySlots))
	}
	// Saturate all heavySlots.
	for range cap(s.heavySlots) {
		s.heavySlots <- struct{}{}
	}
	defer func() {
		for range cap(s.heavySlots) {
			<-s.heavySlots
		}
	}()

	h := s.handler()
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "files_session", Value: "slot-test"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// Fast indexed filename search must still succeed with 200 even while heavySlots are saturated.
	if rec := post("/api/library/search", `{"path":[],"query":"a"}`); rec.Code != 200 {
		t.Fatalf("expected 200 for fast indexed search while heavySlots full, got %d: %s", rec.Code, rec.Body.String())
	}
	// Heavy content search must return 429 while heavySlots are saturated.
	if rec := post("/api/library/search", `{"path":[],"query":"a","content":true}`); rec.Code != 429 {
		t.Fatalf("expected 429 for saturated heavy content search, got %d: %s", rec.Code, rec.Body.String())
	}
	// Heavy content search-stream must also return 429 JSON before streaming headers.
	if rec := post("/api/library/search-stream", `{"path":[],"query":"a","content":true}`); rec.Code != 429 {
		t.Fatalf("expected 429 for saturated heavy content search-stream, got %d: %s", rec.Code, rec.Body.String())
	}
	// Fast list must still succeed with 200.
	if rec := post("/api/providers/local/list", `{"path":[]}`); rec.Code != 200 {
		t.Fatalf("expected 200 for fast list while heavySlots full, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCopyStagesUnlockedAndLocksOnlyCommit(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	if err := l.root.MkdirAll("src/sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("src/sub/data.txt", []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Mkdir("dest", 0700); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	mu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- l.copyWithLock(ctx, []string{"src"}, []string{"dest"}, &mu)
	}()

	// Wait until staging directory appears while mu is still locked.
	stagedFound := false
	for !stagedFound {
		select {
		case err := <-done:
			t.Fatalf("copy finished before commit mutex released: %v", err)
		default:
		}
		f, err := l.root.Open("dest")
		if err != nil {
			t.Fatal(err)
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".files-copy-") {
				if b, err := l.root.ReadFile("dest/" + e.Name() + "/sub/data.txt"); err == nil && string(b) == "payload" {
					stagedFound = true
				}
			}
		}
	}

	// Destination must not be published until mu is unlocked.
	if _, err := l.root.Stat("dest/src"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination published before commit lock acquired: %v", err)
	}
	mu.Unlock()

	if err := <-done; err != nil {
		t.Fatalf("copyWithLock failed: %v", err)
	}
	if b, err := l.root.ReadFile("dest/src/sub/data.txt"); err != nil || string(b) != "payload" {
		t.Fatalf("unexpected copied file: %q %v", b, err)
	}
}

func TestMoveCrossMountEXDEV(t *testing.T) {
	l := testLocal(t)
	if err := l.root.MkdirAll("Home/backups/sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("Home/backups/sub/a.txt", []byte("backup-data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("Home/solo.txt", []byte("solo-data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.MkdirAll("HDD-Storage", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("HDD-Storage/taken.txt", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}

	orig := moveEntryFn
	moveEntryFn = func(src *os.Root, name string, dst *os.Root, target string) error {
		return unix.EXDEV
	}
	t.Cleanup(func() { moveEntryFn = orig })

	ctx := t.Context()
	// 1. Refuse overwriting existing destination and preserve source.
	if err := l.MoveContext(ctx, []string{"Home", "solo.txt"}, []string{"HDD-Storage", "taken.txt"}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected fs.ErrExist, got %v", err)
	}
	if b, err := l.root.ReadFile("Home/solo.txt"); err != nil || string(b) != "solo-data" {
		t.Fatalf("source lost after conflict: %q %v", b, err)
	}

	// 2. Refuse moving a directory into its own descendant.
	if err := l.MoveContext(ctx, []string{"Home", "backups"}, []string{"Home", "backups", "sub", "backups"}); !errors.Is(err, plugins.ErrInvalid) {
		t.Fatalf("expected ErrInvalid on self-descendant move, got %v", err)
	}

	// 3. Cross-mount move of a regular file succeeds and deletes source.
	var mu sync.Mutex
	if err := l.MoveWithLock(ctx, []string{"Home", "solo.txt"}, []string{"HDD-Storage", "solo.txt"}, "", &mu); err != nil {
		t.Fatalf("cross-mount file move failed: %v", err)
	}
	if b, err := l.root.ReadFile("HDD-Storage/solo.txt"); err != nil || string(b) != "solo-data" {
		t.Fatalf("moved file content mismatch: %q %v", b, err)
	}
	if _, err := l.root.Lstat("Home/solo.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source file still exists: %v", err)
	}

	// 4. Cross-mount move of a nested directory succeeds and deletes source tree.
	if err := l.MoveWithLock(ctx, []string{"Home", "backups"}, []string{"HDD-Storage", "backups"}, "", &mu); err != nil {
		t.Fatalf("cross-mount dir move failed: %v", err)
	}
	if b, err := l.root.ReadFile("HDD-Storage/backups/sub/a.txt"); err != nil || string(b) != "backup-data" {
		t.Fatalf("moved dir content mismatch: %q %v", b, err)
	}
	if _, err := l.root.Lstat("Home/backups"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source dir still exists: %v", err)
	}
}
