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
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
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
	// MCP configuration and scoped token digests are durable across backends.
	if _, err := db.Exec("INSERT INTO files_mcp_settings VALUES('global',$1)", `{"enabled":true,"allowedRoots":["Team"]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO files_mcp_tokens VALUES('test-mcp','a',$1,'Migration check',0)", tokenHash("files_mcp_migration")); err != nil {
		t.Fatal(err)
	}
	rev := seedPlugin(t, db, "inspector")
	seedData(t, db, "inspector", rev, false)
	spec := sdk.Schedule{ID: "daily", Label: "Daily", DefaultCron: "0 0 * * *"}
	timerRev := seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID: "timer", Name: "Timer", Version: "1.0.0", Permissions: []string{"schedule"}, Schedules: []sdk.Schedule{spec},
	}, "export function onSchedule() {}", 1)
	timerKey := plugins.ScheduleKey{User: "a", Plugin: "timer", Revision: timerRev, ID: spec.ID}
	sourceManager := plugins.NewManager(db, "")
	if err := sourceManager.SetSchedule(ctx, timerKey, "5 1 * * *", true); err != nil {
		t.Fatal(err)
	}
	sourceManager.Close()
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
	settings, err := (&server{db: target}).loadMCPSettings(ctx)
	if err != nil || !settings.Enabled || len(settings.AllowedRoots) != 1 || settings.AllowedRoots[0] != "Team" {
		t.Fatalf("MCP settings migration: %+v (%v)", settings, err)
	}
	var mcpDigest string
	if err := target.QueryRow("SELECT digest FROM files_mcp_tokens WHERE id='test-mcp'").Scan(&mcpDigest); err != nil || mcpDigest != tokenHash("files_mcp_migration") {
		t.Fatal("MCP token digest migration", err)
	}
	manager := plugins.NewManager(target, "")
	defer manager.Close()
	configs, err := manager.ScheduleConfigs(ctx, timerKey, []sdk.Schedule{spec})
	if err != nil || len(configs) != 1 || !configs[0].Enabled || configs[0].Cron != "5 1 * * *" {
		t.Fatalf("plugin schedule migration: %+v (%v)", configs, err)
	}
	tick := time.Date(2027, time.January, 2, 1, 5, 0, 0, time.UTC)
	tasks, err := manager.DueSchedules(ctx, tick)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("PostgreSQL due schedules: %+v (%v)", tasks, err)
	}
	unlock, err := manager.ClaimSchedule(ctx, tasks[0], spec.DefaultCron, tick, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ClaimSchedule(ctx, tasks[0], spec.DefaultCron, time.Time{}, time.Now(), time.Minute); !errors.Is(err, plugins.ErrScheduleBusy) {
		t.Fatalf("PostgreSQL manual claim ignored the active lease: %v", err)
	}
	if err := unlock(ctx); err != nil {
		t.Fatal(err)
	}
	checkStore(t, target)
	seedData(t, target, "inspector", rev, true)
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

func TestExecAndHTTPPluginPrimitivesEndToEnd(t *testing.T) {
	// Mock HTTP API + mock CLI executable to verify admin-approved exec/network plugins
	// loaded directly via Raycast-style FILES_PLUGIN_DEV without Go adapters.
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"greeting":"hello-http"}`))
	}))
	defer apiServer.Close()

	mockCLI := filepath.Join(t.TempDir(), "mock-tool")
	cliScript := `#!/bin/sh
set -eu
read -r line
test -f "$STATE_DIR/cred.json"
content="$(cat "$1")"
printf '%s|%s|%s' "$line" "$(basename "$1")" "$content"
`
	if err := os.WriteFile(mockCLI, []byte(cliScript), 0755); err != nil {
		t.Fatal(err)
	}

	devDir := t.TempDir()
	extDir := filepath.Join(devDir, "extensions", "demo")
	if err := os.MkdirAll(extDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "manifest.json"), []byte(`{
		"name": "Demo CLI+HTTP",
		"description": "Test exec and network",
		"version": "1.0.0",
		"permissions": ["exec", "network", "store"],
		"actions": [{"id": "go", "label": "Run", "kind": "file", "slots": ["menu"]}]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	script := `export function status(ctx: Files.Context): Files.SettingsStatus {
		if (ctx.store.get('broken')) ctx.store.set('forbidden', true);
		return {label:'已授权', tone:'success', detail:'账号状态来自插件存储'};
	}
	export function run(ctx: Files.Context) {
		if (ctx.input === 'enable-broken-status') { ctx.store.set('broken', true); return; }
		if (ctx.input.startsWith('bad/')) ctx.store.get(ctx.input);
		if (ctx.input) throw Error(ctx.input);
		const res = ctx.http.fetch(` + "`" + apiServer.URL + "`" + `);
		if (!res.ok) throw Error('http failed');
		const data = JSON.parse(res.text);
		const cli = ctx.exec.run(` + "`" + mockCLI + "`" + `, ['{file}'], {
			fileIndex: 0,
			stdin: data.greeting + '\n',
			stateDir: true,
			stateFiles: { 'cred.json': '{"ok":true}' },
			env: { STATE_DIR: '{stateDir}' },
		});
		if (cli.exitCode !== 0) throw Error('cli failed: ' + cli.stderr);
		return ctx.ui.message(cli.stdout, 'ok');
	}`
	if err := os.WriteFile(filepath.Join(extDir, "index.ts"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	// Unprivileged plugin lacking exec/network must be denied.
	deniedDir := filepath.Join(devDir, "extensions", "noperms")
	if err := os.MkdirAll(deniedDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deniedDir, "manifest.json"), []byte(`{
		"name": "NoPerms",
		"description": "Should be denied",
		"version": "1.0.0",
		"permissions": [],
		"actions": [{"id": "try", "label": "Try", "kind": "background", "slots": ["toolbar"]}]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deniedDir, "index.ts"), []byte(`export function run(ctx: Files.Context) { return ctx.ui.message(ctx.exec.run('echo', ['hi']).stdout); }`), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FILES_PLUGIN_DEV", devDir)
	t.Setenv("FILES_PLUGIN_STATE_DIR", t.TempDir())
	db, _ := newTestDB(t)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("test")); err != nil {
		t.Fatal(err)
	}
	l := testLocal(t)
	if err := l.root.WriteFile("book.epub", []byte("epub-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := testServer(t, db, l)
	h := srv.handler()
	post := func(route, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/"+route, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: got %d want %d body=%s", route, rec.Code, want, rec.Body.String())
		}
		return rec.Body.String()
	}

	rawCat := post("plugins/check-updates", `{"source":"local://dev"}`, 200)
	var cat plugins.Source
	if err := json.Unmarshal([]byte(rawCat), &cat); err != nil || len(cat.Packages) != 2 {
		t.Fatalf("dev catalog: %s %v", rawCat, err)
	}
	revs := map[string]string{}
	for _, pkg := range cat.Packages {
		revs[pkg.ID] = pkg.Revision
		post("plugins/install", `{"id":"`+pkg.ID+`","source":"local://dev","revision":"`+pkg.Revision+`"}`, 200)
	}

	out := post("plugins/invoke", `{"plugin":"demo","revision":"`+revs["demo"]+`","hook":"run","action":"go","directory":[],"paths":[["book.epub"]]}`, 200)
	if !strings.Contains(out, "hello-http|book.epub|epub-bytes") {
		t.Fatalf("unexpected invoke output: %s", out)
	}
	statusRoute := "providers/demo/status"
	statusInput := `{"revision":"` + revs["demo"] + `"}`
	if status := post(statusRoute, statusInput, 200); !strings.Contains(status, "已授权") || !strings.Contains(status, "success") {
		t.Fatalf("unexpected status: %s", status)
	}
	invokeWith := func(input string, code int) string {
		return post("plugins/invoke", `{"plugin":"demo","revision":"`+revs["demo"]+`","hook":"run","action":"go","directory":[],"paths":[["book.epub"]],"input":"`+input+`"}`, code)
	}
	for _, tc := range []struct{ input, diagnostic string }{
		{"bad/test-password", "invalid_input"},
		{"test-token-from-js", "script_error"},
	} {
		body := invokeWith(tc.input, 422)
		if !strings.Contains(body, tc.diagnostic) || strings.Contains(body, tc.input) {
			t.Fatalf("development error must diagnose without leaking input: %s", body)
		}
	}
	invokeWith("enable-broken-status", 200)
	post(statusRoute, statusInput, 403)

	// Plugin without exec permission must be denied with 403.
	post("plugins/invoke", `{"plugin":"noperms","revision":"`+revs["noperms"]+`","hook":"run","action":"try","directory":[],"paths":[]}`, 403)
}
