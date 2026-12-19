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
	h := newServer(db, l, plugins.SMB{}).handler()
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
