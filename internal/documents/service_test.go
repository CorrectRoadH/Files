package documents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type fixture struct {
	service Service
	root    *os.Root
	path    []string
	deny    string
}

func setup(t *testing.T) *fixture {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return &fixture{root: root, path: []string{"a.txt"}}
}
func (f *fixture) call(t *testing.T, action, text, version, id string, want int) []byte {
	t.Helper()
	b, err := json.Marshal(request{f.path, &text, version, id})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/documents/"+action, bytes.NewReader(b))
	r.SetPathValue("action", action)
	w := httptest.NewRecorder()
	changed := f.service.Handle(w, r, f.root, func(p []string, a string) bool { return a != f.deny })
	if w.Code != want {
		t.Fatalf("%s: got %d, want %d: %.200s", action, w.Code, want, w.Body.String())
	}
	event := want == 200 && (action == "save" || action == "restore" || action == "create")
	if (changed != nil) != event || (event && strings.Join(changed, "/") != strings.Join(f.path, "/")) {
		t.Fatalf("unexpected event %v", changed)
	}
	return w.Body.Bytes()
}
func (f *fixture) doc(t *testing.T, action, text, version, id string) document {
	t.Helper()
	var d document
	if err := json.Unmarshal(f.call(t, action, text, version, id, 200), &d); err != nil || d.Version == "" {
		t.Fatal("missing document", err)
	}
	return d
}
func (f *fixture) list(t *testing.T) []entry {
	t.Helper()
	var l []entry
	if err := json.Unmarshal(f.call(t, "list", "", "", "", 200), &l); err != nil || l == nil {
		t.Fatal("invalid history", err)
	}
	if Count(f.root, f.path) != len(l) {
		t.Fatal("count disagrees with list")
	}
	return l
}
func TestSaveRestoreAndReplace(t *testing.T) {
	f := setup(t)
	f.doc(t, "create", "first", "", "")
	f.call(t, "create", "overwrite", "", "", 409)
	if err := f.root.Chmod("a.txt", 0750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.root.Name(), "a.txt")
	attr := unix.Setxattr(file, "user.note", []byte("test"), 0)
	initial := f.doc(t, "read", "", "", "")
	next := f.doc(t, "save", "second", initial.Version, "")
	if next != f.doc(t, "read", "", "", "") {
		t.Fatal("save token mismatch")
	}
	st, err := f.root.Stat("a.txt")
	if err != nil || st.Mode().Perm() != 0750 {
		t.Fatal("mode lost")
	}
	if attr == nil {
		buf := make([]byte, 4)
		if _, err := unix.Getxattr(file, "user.note", buf); err != nil || string(buf) != "test" {
			t.Fatal("attribute lost")
		}
	}
	f.call(t, "save", "stale", initial.Version, "", 409)
	id := f.list(t)[0].ID
	if f.doc(t, "snapshot", "", "", id).Text != "first" {
		t.Fatal("wrong snapshot")
	}
	f.call(t, "restore", "", initial.Version, id, 409)
	restored := f.doc(t, "restore", "", next.Version, id)
	if restored.Text != "first" || restored.Version == initial.Version {
		t.Fatal("restore failed")
	}
	if l := f.list(t); len(l) != 2 || f.doc(t, "snapshot", "", "", l[0].ID).Text != "second" {
		t.Fatal("lost overwritten version")
	}
	if err := f.root.WriteFile("replacement", []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.root.Rename("replacement", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if len(f.list(t)) != 0 {
		t.Fatal("history inherited")
	}
	f.call(t, "snapshot", "", "", id, 404)
	f.call(t, "save", "stale", restored.Version, "", 409)
}
func TestRetentionAndCorruption(t *testing.T) {
	f := setup(t)
	d := f.doc(t, "create", "", "", "")
	for i := 1; i <= retention+2; i++ {
		d = f.doc(t, "save", fmt.Sprint(i), d.Version, "")
	}
	l := f.list(t)
	if len(l) != retention || f.doc(t, "snapshot", "", "", l[retention-1].ID).Text != "2" {
		t.Fatal("retention")
	}
	base := filepath.Join(".files-versions", digest("a.txt"))
	files, err := os.ReadDir(filepath.Join(f.root.Name(), base))
	if err != nil || len(files) != retention+1 {
		t.Fatal("orphaned files", len(files), err)
	}
	if err := f.root.WriteFile(filepath.Join(base, l[0].ID+".txt"), []byte("xx"), 0600); err != nil {
		t.Fatal(err)
	}
	f.call(t, "restore", "", d.Version, l[0].ID, 400)
	if f.doc(t, "read", "", "", "") != d {
		t.Fatal("corruption replaced current file")
	}
}
func TestAccessPathsAndFailures(t *testing.T) {
	f := setup(t)
	for _, path := range [][]string{nil, {"."}, {"..", "a"}, {"a/b"}, {"/a"}, {".files-trash", "a"}, {"x", ".files-versions"}} {
		f.path = path
		f.call(t, "read", "", "", "", 400)
	}
	f.path = []string{"a.txt"}
	for _, deny := range []string{"read", "download", "write"} {
		f.deny = deny
		f.call(t, "create", "", "", "", 403)
		if deny != "write" {
			f.call(t, "list", "", "", "", 403)
		}
	}
	f.deny = ""
	f.call(t, "create", "a\x00b", "", "", 422)
	f.call(t, "create", strings.Repeat("x", maxText+1), "", "", 422)
	d := f.doc(t, "create", strings.Repeat("x", maxText), "", "")
	if err := f.root.Symlink("a.txt", "link"); err != nil {
		t.Fatal(err)
	}
	f.path = []string{"link"}
	f.call(t, "read", "", "", "", 500)
	if err := f.root.Symlink(".", ".files-versions"); err != nil {
		t.Fatal(err)
	}
	f.path = []string{"a.txt"}
	f.call(t, "save", "lost", d.Version, "", 500)
	if d != f.doc(t, "read", "", "", "") {
		t.Fatal("failed save changed original")
	}
}
func TestCompetingSaves(t *testing.T) {
	f := setup(t)
	d := f.doc(t, "create", "original", "", "")
	results := make(chan error, 2)
	for _, v := range []string{"one", "two"} {
		go func() {
			_, err := f.service.execute(t.Context(), f.root, "save", request{Path: f.path, Text: &v, Version: d.Version}, true)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !((a == nil && b == conflict) || (a == conflict && b == nil)) || len(f.list(t)) != 1 {
		t.Fatal("expected one conflict", a, b)
	}
}

func TestIndexFailureAndCancellation(t *testing.T) {
	f := setup(t)
	d := f.doc(t, "create", "one", "", "")
	d = f.doc(t, "save", "two", d.Version, "")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	next := "three"
	if _, err := f.service.execute(ctx, f.root, "save", request{Path: f.path, Text: &next, Version: d.Version}, true); err != context.Canceled {
		t.Fatal(err)
	}
	if len(f.list(t)) != 1 {
		t.Fatal("canceled edit affected history")
	}
	base := filepath.Join(".files-versions", digest("a.txt"))
	files, err := os.ReadDir(filepath.Join(f.root.Name(), base))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".json") {
			if err := f.root.WriteFile(filepath.Join(base, file.Name()), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.call(t, "save", "three", d.Version, "", 400)
	if f.doc(t, "read", "", "", "") != d || Count(f.root, f.path) != 0 {
		t.Fatal("broken index affected current file")
	}
	if err := f.root.Symlink(".", "alias"); err != nil {
		t.Fatal(err)
	}
	f.path = []string{"alias", "a.txt"}
	f.call(t, "read", "", "", "", 500)
	r := httptest.NewRequest("POST", "/api/documents/read", strings.NewReader(`{"path":["a.txt"],"extra":1}`))
	r.SetPathValue("action", "read")
	w := httptest.NewRecorder()
	f.service.Handle(w, r, f.root, func([]string, string) bool { return true })
	if w.Code != 400 {
		t.Fatalf("expected 400 for unknown field, got %d", w.Code)
	}
}

func TestCountsBatchedReadDir(t *testing.T) {
	f := setup(t)
	names := []string{"a.txt"}
	for i := range 50 {
		name := fmt.Sprintf("plain_%02d.txt", i)
		if err := f.root.WriteFile(name, []byte("plain"), 0600); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}

	// No .files-versions yet -> nil
	if got := Counts(f.root, nil, names); got != nil {
		t.Fatalf("expected nil without .files-versions, got %v", got)
	}

	// Empty .files-versions directory -> short-circuits to nil
	if err := f.root.Mkdir(".files-versions", 0700); err != nil {
		t.Fatal(err)
	}
	if got := Counts(f.root, nil, names); got != nil {
		t.Fatalf("expected nil for empty .files-versions, got %v", got)
	}

	// Create and save a.txt twice -> only a.txt reported with count 2.
	d := f.doc(t, "create", "v1", "", "")
	d = f.doc(t, "save", "v2", d.Version, "")
	_ = f.doc(t, "save", "v3", d.Version, "")

	got := Counts(f.root, nil, names)
	if len(got) != 1 || got["a.txt"] != 2 {
		t.Fatalf("unexpected batched Counts: %v", got)
	}
}
