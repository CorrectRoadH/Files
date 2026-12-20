package main

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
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
	backup, err := l.TrashList(ctx)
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
	empty, err := l.TrashList(ctx)
	must(err)
	if len(empty) != 0 {
		t.Fatal("stale entry")
	}
}
func TestPathRestrictions(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	if err := l.root.Mkdir(trashName, 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Symlink(trashName, "alias"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{trashName, "alias", "../outside", ".", "..", "bad/name", ""} {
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
	if l.Import(ctx, nil, trashName, nil) == nil || l.Trash([]string{trashName}) == nil || l.Restore("../invalid") == nil {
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
