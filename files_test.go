package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
)

func newTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "files.db")
	db, err := openDB(t.Context(), "sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec("INSERT INTO files_accounts VALUES ('a','hash1'),('b','hash2')"); err != nil {
		t.Fatal(err)
	}
	return db, file
}

func checkStore(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	a := scopedStore{db, "a", "smb"}
	if err := a.Set(ctx, "profile", plugins.Profile{"share": "中文"}); err != nil {
		t.Fatal(err)
	}
	var p plugins.Profile
	for _, s := range []scopedStore{{db, "a", "other"}, {db, "b", "smb"}} {
		if ok, err := s.Get(ctx, "profile", &p); err != nil || ok {
			t.Fatal("scope leak", err)
		}
	}
	if err := a.Set(ctx, "bad/key", 1); err == nil {
		t.Fatal("accepted invalid key")
	}
	if err := a.Set(ctx, "big", strings.Repeat("a", 16385)); err == nil {
		t.Fatal("accepted oversize record")
	}
	if ok, err := a.Get(ctx, "profile", &p); !ok || err != nil || p["share"] != "中文" {
		t.Fatal("record mismatch", err)
	}
	if err := a.Delete(ctx, "profile"); err != nil {
		t.Fatal(err)
	}
	if ok, err := a.Get(ctx, "profile", &p); err != nil || ok {
		t.Fatal("delete failed", err)
	}
}

func TestSQLiteStore(t *testing.T) { db, _ := newTestDB(t); checkStore(t, db) }

func TestPostgresMigration(t *testing.T) {
	dsn := os.Getenv("FILES_TEST_PG")
	if dsn == "" {
		t.Skip("set FILES_TEST_PG to an empty isolated database")
	}
	ctx := t.Context()
	db, src := newTestDB(t)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ('key','a',111); INSERT INTO files_plugin_data VALUES ('a','smb','profile','{}')"); err != nil {
		t.Fatal(err)
	}
	rev := seedPlugin(t, db, "inspector")
	seedData(t, db, "inspector", rev, false)

	// Migrate two live shares of the same file. Both the opaque link token and
	// the recipient policy must survive, but the owner's session must not.
	l := testLocal(t)
	if err := l.root.WriteFile("报告.txt", []byte("shared content"), 0600); err != nil {
		t.Fatal(err)
	}
	h := sessionHandler(t, testServer(t, db, l))
	type link struct{ ID, URL string }
	create := func(recipient, password string) link {
		t.Helper()
		raw := api(t, h, "shares/create", object{"path": []string{"报告.txt"}, "recipient": recipient, "password": password, "download": recipient == ""}, 200)
		var share link
		if json.Unmarshal(raw, &share) != nil || share.ID == "" || share.URL == "" {
			t.Fatal("missing share")
		}
		return share
	}
	public := create("", "shared password")
	private := create("b", "")
	_, token, ok := strings.Cut(public.URL, "/#/share/")
	if !ok || token == "" {
		t.Fatal("invalid public link")
	}
	db.Close()
	source, err := openSource(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	// Give every test run a new schema, including on a shared development server.
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	namespace := "files_test_" + randomID()[:16]
	if _, err = admin.ExecContext(ctx, "CREATE SCHEMA "+namespace); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP SCHEMA " + namespace + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test connection")
	}
	q := u.Query()
	q.Set("search_path", namespace)
	u.RawQuery = q.Encode()
	target, err := openDB(ctx, "postgresql", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	backup := src + ".bak"
	if err = migrate(ctx, source, target, backup); err != nil {
		t.Fatal(err)
	}
	restored, err := openSource(ctx, backup)
	if err != nil {
		t.Fatal(err)
	}
	restored.Close()
	if err = migrate(ctx, source, target, src+".second"); err == nil {
		t.Fatal("overwrote existing database")
	}
	var n int
	if err = target.QueryRow("SELECT count(*) FROM files_sessions").Scan(&n); err != nil || n != 0 {
		t.Fatal("migrated sessions", err)
	}
	checkStore(t, target)
	seedData(t, target, "inspector", rev, true)

	migrated := testServer(t, target, l)
	h = migrated.handler()
	api(t, h, "shares/list", object{}, 401)
	api(t, h, "shared/open", object{"token": token, "password": "wrong"}, 403)
	publicRequest := object{"token": token, "password": "shared password"}
	if raw := api(t, h, "shared/download", publicRequest, 200); string(raw) != "shared content" {
		t.Fatal("share no longer points to the original file")
	}
	h = sessionHandler(t, migrated)
	api(t, h, "shared/open", object{"id": private.ID}, 403)
	api(t, h, "shares/revoke", object{"id": public.ID}, 200)
	api(t, h, "shared/open", publicRequest, 403)
	if _, err = target.Exec("UPDATE files_sessions SET username='b' WHERE token=$1", tokenHash("test")); err != nil {
		t.Fatal(err)
	}
	var entries struct{ Received []link }
	if raw := api(t, h, "shares/list", object{}, 200); json.Unmarshal(raw, &entries) != nil || len(entries.Received) != 1 || entries.Received[0].ID != private.ID {
		t.Fatal("missing recipient share")
	}
	api(t, h, "shared/open", object{"id": private.ID}, 200)
	api(t, h, "shared/download", object{"id": private.ID}, 403)
}

func TestLocal(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	l := Local{root}
	if err = root.Symlink("/etc", "outside"); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][]string{{"outside"}, {".."}, {"a/b"}, {""}} {
		if _, err = l.List(ctx, plugins.Input{Path: p}); err == nil {
			t.Fatal("escaped", p)
		}
	}
	if err = l.Import(ctx, nil, "中文", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err = l.Import(ctx, nil, "中文", []byte("x")); !errors.Is(err, fs.ErrExist) {
		t.Fatal("overwrote existing", err)
	}
	b, err := l.Read(ctx, plugins.Input{Path: []string{"中文"}, Size: 3})
	if err != nil || string(b) != "abc" {
		t.Fatal(err)
	}
	if _, err = l.Read(ctx, plugins.Input{Path: []string{"中文"}, Size: 2}); err == nil {
		t.Fatal("ignored size change")
	}
}

func testServer(t *testing.T, db *sql.DB, l Local) *server {
	t.Helper()
	t.Setenv("FILES_ROOT", l.root.Name())
	app, e := newServer(db, l)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(app.close)
	return app
}
func seedPlugin(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	b, e := os.ReadFile("plugins/catalog.json")
	if e != nil {
		t.Fatal(e)
	}
	var doc struct{ Plugins []plugins.Package }
	if e = json.Unmarshal(b, &doc); e != nil {
		t.Fatal(e)
	}
	for _, p := range doc.Plugins {
		if p.ID != id {
			continue
		}
		code, e := os.ReadFile("plugins/" + p.File)
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(p)
		revision := p.Revision(plugins.Official)
		if _, e = db.Exec("INSERT INTO files_extensions VALUES('a',$1,$2,$3,$4,1,$5)", p.ID, plugins.Official, string(raw), string(code), revision); e != nil {
			t.Fatal(e)
		}
		return revision
	}
	t.Fatal("no test package", id)
	return ""
}

func TestSessionAndPlugin(t *testing.T) {
	db, _ := newTestDB(t)
	h := testServer(t, db, testLocal(t)).handler()
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("test")); err != nil {
		t.Fatal(err)
	}
	post := func(route, body string, cookie bool, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/"+route, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if cookie {
			req.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s status %d %s", route, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	post("session", "{}", false, 401)
	if session := post("session", "{}", true, 200); strings.Contains(session, "smb") || !strings.Contains(session, `"apps":[]`) {
		t.Fatal("bundled app", session)
	}
	rev := seedPlugin(t, db, "smb")
	resp := post("providers/smb/save", `{"revision":"`+rev+`","profile":{"host":"nas","user":"u","share":"Books","port":"445"},"secrets":{"password":"do-not-save"}}`, true, 200)
	if !strings.Contains(resp, "Books") || strings.Contains(resp, "do-not-save") {
		t.Fatal(resp)
	}
	if session := post("session", "{}", true, 200); !strings.Contains(session, "Books") || strings.Contains(session, "do-not-save") {
		t.Fatal(session)
	}
	resp = post("plugins/enable", `{"id":"smb","revision":"`+rev+`","enabled":false}`, true, 200)
	if strings.Contains(resp, "Books") {
		t.Fatal("disabled connection surfaced", resp)
	}
	post("providers/smb/list", `{"revision":"`+rev+`"}`, true, 409)
	post("providers/local/read", `{"path":[".."]}`, true, 400)
	post("logout", "{}", true, 200)
	post("session", "{}", true, 401)
}

func TestSMB(t *testing.T) {
	if os.Getenv("FILES_TEST_SMB") != "1" {
		t.Skip("requires isolated fixture")
	}
	s := plugins.Transport{Binary: os.Getenv("RCLONE_BIN")}
	i := plugins.Input{Profile: plugins.Profile{"host": "127.0.0.1", "port": "21445", "share": "Books", "user": os.Getenv("FILES_TEST_SMB_USER"), "domain": "WORKGROUP"}, Secrets: plugins.Profile{"password": os.Getenv("FILES_TEST_SMB_PASSWORD")}, Path: []string{"中文"}}
	entries, err := s.List(t.Context(), "smb", i)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	i.Path = append(i.Path, entries[0].Name)
	i.Size = entries[0].Size
	data, err := s.Read(t.Context(), "smb", i)
	if err != nil || string(data) != "Hello from Samba\n" {
		t.Fatal(string(data), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = s.Read(ctx, "smb", i); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSafeDefaults(t *testing.T) {
	if _, err := openDB(t.Context(), "sqlite", "relative.db"); err == nil {
		t.Fatal("relative path accepted")
	}
	db, _ := newTestDB(t)
	h := testServer(t, db, testLocal(t)).handler()
	for _, origin := range []string{"", "https://untrusted.example"} {
		r := httptest.NewRequest("POST", "http://localhost/api/login", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("X-Requested-With", "XMLHttpRequest")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal(w.Code)
		}
	}
}

func TestStoreQuotaAndCascade(t *testing.T) {
	db, _ := newTestDB(t)
	s := scopedStore{db, "a", "smb"}
	ctx := t.Context()
	for i := 0; i < 64; i++ {
		if err := s.Set(ctx, randomID(), i); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Set(ctx, "extra", true); err == nil {
		t.Fatal("quota bypassed")
	}
	if _, err := db.Exec("DELETE FROM files_accounts WHERE username='a'"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM files_plugin_data").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
