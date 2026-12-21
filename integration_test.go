package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

type object = map[string]any

func sessionHandler(t *testing.T, app *server) http.Handler {
	t.Helper()
	if _, e := app.db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("test")); e != nil {
		t.Fatal(e)
	}
	return app.handler()
}
func api(t *testing.T, h http.Handler, route string, body any, status int) []byte {
	t.Helper()
	b, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "/api/"+route, bytes.NewReader(b))
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s: got %d want %d: %.256s", route, w.Code, status, w.Body.String())
	}
	return w.Body.Bytes()
}

func TestProviderLifecycle(t *testing.T) {
	if os.Getenv("FILES_TEST_REMOTE") != "1" {
		t.Skip("requires isolated SMB, WebDAV and S3 hosts")
	}
	for id, p := range map[string]plugins.Profile{
		"smb":    {"host": "127.0.0.1", "port": "21445", "share": "Books", "user": os.Getenv("FILES_TEST_SMB_USER")},
		"webdav": {"url": "http://127.0.0.1:18181", "user": "test"},
		"s3":     {"endpoint": "http://127.0.0.1:18182", "region": "us-east-1", "bucket": "test-bucket", "accessKey": "TestFiles"},
	} {
		t.Run(id, func(t *testing.T) {
			db, _ := newTestDB(t)
			t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
			l := testLocal(t)
			app := testServer(t, db, l)
			h := sessionHandler(t, app)
			rev := seedPlugin(t, db, id)
			base := "providers/" + id + "/"
			password := os.Getenv("FILES_TEST_SMB_PASSWORD")
			input := plugins.Input{Profile: p, Revision: rev, Label: "资料", Secrets: plugins.Profile{"password": password}, Remember: true}
			var reply struct {
				Location plugins.Location
				Entries  []plugins.Entry
			}
			data := api(t, h, base+"connect", input, 200)
			if json.Unmarshal(data, &reply) != nil || reply.Location.ID == "" || !reply.Location.SavedSecret || bytes.Contains(data, []byte(password)) {
				t.Fatal("connection projection")
			}
			input = plugins.Input{ID: reply.Location.ID, Revision: rev}
			if id == "smb" {
				input.Path = []string{"中文"}
			}
			var list []plugins.Entry
			if json.Unmarshal(api(t, h, base+"list", input, 200), &list) != nil || len(list) != 1 || list[0].Name != "example.txt" {
				t.Fatal(list)
			}
			input.Path = append(input.Path, list[0].Name)
			input.Size = list[0].Size
			data = api(t, h, base+"read", input, 200)
			if !bytes.Contains(data, []byte("from")) && !bytes.Contains(data, []byte("From")) {
				t.Fatal("read")
			}
			api(t, h, base+"import", input, 200)
			api(t, h, base+"import", input, 409)
			if b, e := l.root.ReadFile("example.txt"); e != nil || !bytes.Equal(b, data) {
				t.Fatal("copy", e)
			}
			data = api(t, h, "plugins/enable", object{"id": id, "revision": rev, "enabled": false}, 200)
			if bytes.Contains(data, []byte("资料")) {
				t.Fatal("disabled location exposed")
			}
			api(t, h, base+"read", input, 409)
		})
	}
}

func TestMediaAndLibrary(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	for name, body := range map[string]string{"bad.pdf": "<html>", "good.pdf": "%PDF-1.6\ntest", "test.mp4": "0123456789", "hidden.html": "<script>", "doc.txt": "A quick brown fox"} {
		if e := l.root.WriteFile(name, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, tc := range []struct {
		name, action, kind string
		status             int
	}{
		{"bad.pdf", "stream", "", 415}, {"good.pdf", "stream", "application/pdf", 206}, {"test.mp4", "stream", "video/mp4", 206}, {"hidden.html", "stream", "", 415}, {"doc.txt", "download", "application/octet-stream", 206},
	} {
		b, _ := json.Marshal([]string{tc.name})
		r := httptest.NewRequest("GET", "/api/media/"+tc.action+"?path="+url.QueryEscape(string(b)), nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal("media without login", w.Code)
		}
		r.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
		r.Header.Set("Range", "bytes=1-3")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Code == 206 && (w.Header().Get("Content-Type") != tc.kind || w.Body.Len() != 3) {
			t.Fatal(tc, w.Code, w.Header())
		}
	}
	hit := api(t, h, "library/search", object{"path": []string{}, "query": "brown", "content": true}, 200)
	if !bytes.Contains(hit, []byte("doc.txt")) {
		t.Fatal(string(hit))
	}
	archive := api(t, h, "library/zip", object{"paths": [][]string{{"doc.txt"}, {"good.pdf"}}}, 200)
	z, e := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if e != nil || len(z.File) != 2 {
		t.Fatal(e)
	}
	l.root.WriteFile("bundle.zip", archive, 0600)
	api(t, h, "library/extract", object{"path": []string{"bundle.zip"}, "destination": []string{"new"}}, 200)
	if b, e := l.root.ReadFile("new/doc.txt"); e != nil || string(b) != "A quick brown fox" {
		t.Fatal("extraction")
	}
	l.root.WriteFile("corrupt.zip", []byte("not a zip archive"), 0600)
	if b := api(t, h, "library/archive", object{"path": []string{"corrupt.zip"}}, 422); !bytes.Contains(b, []byte("压缩包损坏或格式无效")) {
		t.Fatalf("expected specific archive error, got %s", b)
	}
	api(t, h, "documents/create", object{"path": []string{"notes.md"}, "text": "first"}, 200)
	var doc struct{ Text, Version string }
	json.Unmarshal(api(t, h, "documents/read", object{"path": []string{"notes.md"}}, 200), &doc)
	save := object{"path": []string{"notes.md"}, "text": "second", "version": doc.Version}
	api(t, h, "documents/save", save, 200)
	api(t, h, "documents/save", save, 409)
	if b := api(t, h, "documents/list", object{"path": []string{"notes.md"}}, 200); !bytes.Contains(b, []byte("modified")) {
		t.Fatal("history missing")
	}
	api(t, h, "providers/local/list", object{"path": []string{"new", ".files-versions"}}, 400)
}

func TestPluginCommandsEventsAndJobs(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	h := sessionHandler(t, testServer(t, db, l))
	event := seedPlugin(t, db, "inspector")
	rev := seedPlugin(t, db, "checksum")
	api(t, h, "documents/create", object{"path": []string{"a.txt"}, "text": "hello"}, 200)
	api(t, h, "documents/create", object{"path": []string{"b.txt"}, "text": "world"}, 200)
	args := invocation{Plugin: "inspector", Revision: event, Hook: "page"}
	if b := api(t, h, "plugins/invoke", args, 200); !bytes.Contains(b, []byte("a.txt")) {
		t.Fatal(string(b))
	}
	args = invocation{Plugin: "checksum", Revision: rev, Hook: "run", Action: "hash", Paths: [][]string{{"a.txt"}}}
	if b := api(t, h, "plugins/invoke", args, 200); !bytes.Contains(b, []byte(plugins.Digest("hello"))) {
		t.Fatal(string(b))
	}
	args.Versions = []string{"expired"}
	api(t, h, "plugins/invoke", args, 409)
	args.Versions = nil
	args.Paths = append(args.Paths, []string{"b.txt"})
	var out invocationResult
	if json.Unmarshal(api(t, h, "plugins/invoke", args, 200), &out) != nil || out.Job == "" {
		t.Fatal("no job")
	}
	var list []job
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if e := json.Unmarshal(api(t, h, "jobs/list", object{}, 200), &list); e != nil {
			t.Fatal(e)
		}
		if len(list) > 0 && list[0].Status == "done" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(list) != 1 || list[0].ID != out.Job || list[0].Result == nil || list[0].Result.View == nil || list[0].Result.View.Kind != "list" || len(list[0].Result.View.List.Items) != 2 {
		t.Fatal(list)
	}
	var result struct{ Items []plugins.Entry }
	if e := json.Unmarshal(api(t, h, "jobs/result", object{"id": out.Job}, 200), &result); e != nil || len(result.Items) != 2 {
		t.Fatal("missing result selection", result.Items, e)
	}
	if e := l.root.Remove("a.txt"); e != nil {
		t.Fatal(e)
	}
	if e := json.Unmarshal(api(t, h, "jobs/result", object{"id": out.Job}, 200), &result); e != nil || len(result.Items) != 0 {
		t.Fatal("stale result selection", result.Items, e)
	}
}

func TestDiskUsageAndSelectionSizeRunForeground(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	h := sessionHandler(t, testServer(t, db, l))
	diskRev := seedPlugin(t, db, "disk-usage")
	sizeRev := seedPlugin(t, db, "selection-size")

	api(t, h, "providers/local/mkdir", object{"path": []string{"photos"}}, 200)
	api(t, h, "documents/create", object{"path": []string{"photos", "a.txt"}, "text": "hello world"}, 200)
	api(t, h, "documents/create", object{"path": []string{"note.txt"}, "text": "hi"}, 200)

	var rankOut invocationResult
	rankArgs := invocation{
		Plugin:   "disk-usage",
		Revision: diskRev,
		Hook:     "run",
		Action:   "rank",
		Paths:    [][]string{{"photos"}, {"note.txt"}},
	}
	if err := json.Unmarshal(api(t, h, "plugins/invoke", rankArgs, 200), &rankOut); err != nil {
		t.Fatal(err)
	}
	if rankOut.Job != "" {
		t.Fatalf("disk-usage rank unexpectedly queued background job %q", rankOut.Job)
	}
	if rankOut.Result.View == nil || rankOut.Result.View.Kind != "list" || len(rankOut.Result.View.List.Items) != 2 {
		t.Fatalf("unexpected disk-usage rank result: %+v", rankOut.Result)
	}

	var sizeOut invocationResult
	sizeArgs := invocation{
		Plugin:   "selection-size",
		Revision: sizeRev,
		Hook:     "run",
		Action:   "size",
		Paths:    [][]string{{"photos"}, {"note.txt"}},
	}
	if err := json.Unmarshal(api(t, h, "plugins/invoke", sizeArgs, 200), &sizeOut); err != nil {
		t.Fatal(err)
	}
	if sizeOut.Job != "" {
		t.Fatalf("selection-size unexpectedly queued background job %q", sizeOut.Job)
	}
	if sizeOut.Result.View == nil || sizeOut.Result.View.Kind != "grid" || len(sizeOut.Result.View.Grid.Items) != 4 {
		t.Fatalf("unexpected selection-size result: %+v", sizeOut.Result)
	}

	var jobs []job
	if err := json.Unmarshal(api(t, h, "jobs/list", object{}, 200), &jobs); err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("expected zero background jobs, got %+v", jobs)
	}
}

func seedData(t *testing.T, db *sql.DB, id, rev string, existing bool) {
	t.Helper()
	data := plugins.NewManager(db, "").Data("a", id, rev)
	call := func(method string, v ...any) string {
		var args []json.RawMessage
		for _, value := range v {
			b, _ := json.Marshal(value)
			args = append(args, b)
		}
		x, e := data.Call(context.Background(), method, args)
		if e != nil {
			t.Fatal(method, e)
		}
		b, _ := json.Marshal(x)
		return string(b)
	}
	if existing && call("store.get", "keep") != `"intact"` {
		t.Fatal("missing migrated value")
	}
	call("store.set", "keep", "intact")
	call("collections.set", "library", "item", object{"n": 3})
	call("collections.set", "library", "中%文", "literal")
	if call("collections.list", "library", object{"prefix": "中%"}) != `[{"key":"中%文","value":"literal"}]` || call("store.keys") != `["keep"]` {
		t.Fatal("unexpected data page")
	}
	if call("collections.get", "library", "item") != `{"n":3}` {
		t.Fatal("bad collection value")
	}
	if call("store.compareAndSet", "keep", "miss", nil) != "false" {
		t.Fatal("CAS")
	}
}

func TestJobPruningPreservesActive(t *testing.T) {
	db, _ := newTestDB(t)
	q := newJobQueue(db)
	ctx := t.Context()
	for i := range 90 {
		id := randomID()
		if i == 0 {
			q.running[id] = currentJob{user: "a"}
		}
		if err := q.save(ctx, "a", jobRecord{Job: job{ID: id, Created: int64(i), Status: "done"}}, true); err != nil {
			t.Fatal(err)
		}
	}
	q.pruneLocked("a")
	var n int
	if err := db.QueryRow("SELECT count(*) FROM files_jobs WHERE username='a'").Scan(&n); err != nil || n != 65 {
		t.Fatal(n, err)
	}
	for id := range q.running {
		if err := db.QueryRow("SELECT count(*) FROM files_jobs WHERE id=$1", id).Scan(&n); err != nil || n != 1 {
			t.Fatal("active job pruned", n, err)
		}
	}
}

func TestServiceBinding(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := l.root.WriteFile("note.txt", []byte("approved"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	helper := dir + "/tool"
	if err := os.WriteFile(helper, []byte(`#!/bin/sh
set -eu
test "$#" = 0
test -z "${FILES_MASTER_KEY:-}"
printf '{"text":"%s"}' "$(cat <&3)"
`), 0700); err != nil {
		t.Fatal(err)
	}
	program := `export function run(ctx) { return ctx.services.request(0) }`
	var p plugins.Package
	p.ID, p.Name, p.Version, p.API, p.File, p.SHA256 = "tool", "Test", "1.0.0", 1, "v1.js", plugins.Digest(program)
	p.Permissions = []string{"services"}
	p.Actions = []sdk.Action{{ID: "check", Label: "Check", Kind: "file", Slots: []string{"menu"}}}
	revision := p.Revision(plugins.Official)
	spec, _ := json.Marshal(p)
	if _, e := db.Exec("INSERT INTO files_extensions VALUES('a',$1,$2,$3,$4,1,$5)", p.ID, plugins.Official, string(spec), program, revision); e != nil {
		t.Fatal(e)
	}
	config := dir + "/config.json"
	raw, _ := json.Marshal(map[string]adapter{revision: {Executable: helper, Users: []string{"a"}}})
	if e := os.WriteFile(config, raw, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("FILES_PLUGIN_SERVICES", config)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	in := invocation{Plugin: p.ID, Hook: "run", Revision: revision, Action: "check", Paths: [][]string{{"note.txt"}}}
	if b := api(t, h, "plugins/invoke", in, 200); !bytes.Contains(b, []byte("approved")) {
		t.Fatal(string(b))
	}
	app.adapters[revision] = adapter{Executable: helper, Users: []string{"b"}}
	api(t, h, "plugins/invoke", in, 403)
	delete(app.adapters, revision)
	api(t, h, "plugins/invoke", in, 403)
	t.Setenv("FILES_PLUGIN_SERVICES", l.root.Name()+"/note.txt")
	if _, err := configuredServices(l); err == nil {
		t.Fatal("accepted user-editable adapter config")
	}
}

func TestJobSubmissionChecksAccessBeforeEnqueue(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	h := sessionHandler(t, testServer(t, db, l))
	if err := l.root.Mkdir("team", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("team/note.txt", []byte("intact"), 0600); err != nil {
		t.Fatal(err)
	}
	api(t, h, "admin/create", object{"account": object{"user": "readonly", "root": []string{"team"}, "grants": []string{"read", "download"}}, "password": "temporary-test-only"}, 200)
	if _, err := db.Exec("UPDATE files_sessions SET username='readonly' WHERE token=$1", tokenHash("test")); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"move", "trash", "import"} {
		api(t, h, "jobs/submit", object{"operation": op, "paths": [][]string{{"note.txt"}}}, 403)
	}
	if string(bytes.TrimSpace(api(t, h, "jobs/list", object{}, 200))) != "[]" {
		t.Fatal("denied operation was queued")
	}
}
