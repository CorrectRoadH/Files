package plugins

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins/sdk"
	_ "github.com/mattn/go-sqlite3"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func fixture(t *testing.T) *Manager {
	t.Helper()
	db, e := sql.Open("sqlite3", filepath.Join(t.TempDir(), "data.db")+"?_foreign_keys=on")
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, e = db.Exec("CREATE TABLE files_accounts(username TEXT PRIMARY KEY); INSERT INTO files_accounts VALUES('a'),('b'); CREATE TABLE files_plugin_data(username TEXT,plugin TEXT);" + Schema)
	if e != nil {
		t.Fatal(e)
	}
	m := NewManager(db, "https://git.example.org")
	t.Cleanup(m.Close)
	return m
}
func read(t *testing.T, name string) string {
	b, e := os.ReadFile(name)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestCatalog(t *testing.T) {
	if !newer("1.10.0", "1.9.9") || newer("1.0.0", "2.0.0") || newer("1.0.0", "1.0.0") {
		t.Fatal("invalid version comparison")
	}
	list, e := parse([]byte(read(t, "catalog.json")))
	if e != nil || len(list) == 0 {
		t.Fatal(e)
	}
	for _, p := range list {
		pr, e := compile(t.Context(), p, read(t, p.File))
		if e != nil {
			t.Fatal(p.ID, e)
		}
		if p.ID == "checksum" {
			req := sdk.Request{Hook: "matches", Items: []sdk.Item{{Entry: Entry{Name: "test"}}}}
			r, e := pr.Call(t.Context(), req, nil)
			if e != nil || !r.Matched {
				t.Fatal(r, e)
			}
			req.Hook = "run"
			r, e = pr.Call(t.Context(), req, func(_ context.Context, m string, a []json.RawMessage) (any, error) {
				if m == "jobs.report" {
					return nil, nil
				}
				if m != "files.hash" || string(a[0]) != "0" {
					t.Fatal(m, a)
				}
				return "abcd", nil
			})
			if e != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 1 || r.View.List.Items[0].Subtitle != "abcd" || r.View.List.Items[0].Detail == nil {
				t.Fatal(r, e)
			}
		}
	}
	for _, raw := range []string{`{}`, `{"schema":2,"plugins":[]}`, `{"schema":1,"plugins":[{}]}`, `{"schema":1,"plugins":[],"extra":true}`} {
		if _, err := parse([]byte(raw)); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
	for _, s := range []string{"file:///tmp/catalog.json", "https://evil.example/path/catalog.json", "https://raw.githubusercontent.com/org/project/main/../catalog.json", "https://raw.githubusercontent.com/org/project/main/catalog.json?x=2", "https://raw.githubusercontent.com/org/project/main/keys%2fsub/catalog.json", "https://token@raw.githubusercontent.com/repo/main/plugins/catalog.json"} {
		if _, e := Normalize(s, nil); e == nil {
			t.Fatal("untrusted", s)
		}
	}
	if s, e := Normalize("CorrectRoadH/Files", nil); e != nil || s != Official {
		t.Fatal(s, e)
	}
}

func TestInstallLifecycle(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	raw := read(t, "catalog.json")
	pkgs, _ := parse([]byte(raw))
	var p Package
	for _, pkg := range pkgs {
		if pkg.ID == "inspector" {
			p = pkg
		}
	}
	script := read(t, p.File)
	hits := 0
	offline := false
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if offline {
			return nil, ErrUnavailable
		}
		var b string
		if strings.HasPrefix(r.URL.String(), Official+"?check=") {
			if r.URL.Query().Get("check") == "" || r.Header.Get("Authorization") != "" {
				t.Fatal("invalid metadata refresh")
			}
			data, _ := json.Marshal(map[string]any{"schema": 1, "plugins": []Package{p}})
			b = string(data)
		} else if strings.HasSuffix(r.URL.Path, "/"+p.File) && r.URL.RawQuery == "" {
			hits++
			b = script
		} else if r.URL.Host == "api.github.com" && strings.Contains(r.URL.Path, "/commits") {
			b = `[{"sha":"1111111222222233333334444444555555566666","commit":{"message":"init","author":{"name":"dev","date":"2026-12-20T01:00:00Z"}}}]`
		} else {
			t.Fatal("unexpected request", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})
	list, e := m.Installed(ctx, "a")
	if e != nil || len(list) != 0 {
		t.Fatal("not empty")
	}
	refresh := func() Change {
		cat, e := m.Catalog(ctx, "a", Official, "", true)
		if e != nil || len(cat.Packages) != 1 {
			t.Fatal(cat, e)
		}
		return Change{ID: p.ID, Revision: cat.Packages[0].Revision, Source: Official}
	}
	c := refresh()
	if hits != 0 {
		t.Fatal("catalog fetched code without a click")
	}
	if e = m.Install(ctx, "a", c); e != nil || hits != 1 {
		t.Fatal(e, hits)
	}
	pr, life, done, e := m.Acquire(ctx, "a", c.ID, c.Revision)
	if e != nil {
		t.Fatal(e)
	}
	defer done()
	d := m.Data("a", c.ID, c.Revision)
	_, e = pr.Call(life, sdk.Request{Hook: "onEvent", Event: json.RawMessage(`{"type":"created","path":["file"]}`)}, d.Call)
	if e != nil {
		t.Fatal(e)
	}
	result, e := pr.Call(life, sdk.Request{Hook: "page"}, d.Call)
	if e != nil || result.View == nil || result.View.Kind != "list" || len(result.View.List.Items) != 1 || result.View.List.Items[0].Title != "file" || len(result.View.List.Items[0].Tags) == 0 || result.View.List.Items[0].Tags[0].Text != "新建" {
		t.Fatal(result, e)
	}
	p.Version = "9.9.9"
	upgrade := refresh()
	if m.Install(ctx, "a", c) == nil {
		t.Fatal("stale consent")
	}
	script += " garbage"
	if m.Install(ctx, "a", upgrade) == nil {
		t.Fatal("accepted corrupt download")
	}
	if life.Err() != nil {
		t.Fatal("failed update stopped working code")
	}
	script = read(t, p.File)
	if e = m.Change(ctx, "a", "enable", c); e != nil {
		t.Fatal(e)
	}
	select {
	case <-life.Done():
	case <-time.After(time.Second):
		t.Fatal("not cancelled")
	}
	if e = m.Install(ctx, "a", upgrade); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = m.Acquire(ctx, "a", p.ID, upgrade.Revision); !errors.Is(e, ErrStale) {
		t.Fatal("enabled after update")
	}
	if _, _, _, e = m.Acquire(ctx, "b", p.ID, upgrade.Revision); e == nil {
		t.Fatal("user leak")
	}
	upgrade.Enabled = true
	if e = m.Change(ctx, "a", "enable", upgrade); e != nil {
		t.Fatal(e)
	}
	offline = true
	cat, e := m.Catalog(ctx, "a", Official, "", true)
	if e != nil || len(cat.Packages) != 1 || cat.Error == "" {
		t.Fatal(cat, e)
	}
	m.Close()
	m = NewManager(m.db, "")
	t.Cleanup(m.Close)
	pr, life, stop, e := m.Acquire(ctx, "a", p.ID, upgrade.Revision)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	result, e = pr.Call(life, sdk.Request{Hook: "page"}, m.Data("a", p.ID, upgrade.Revision).Call)
	if e != nil || result.View == nil || result.View.Kind != "list" || len(result.View.List.Items) != 1 {
		t.Fatal(result, e)
	}
	if _, e = m.db.Exec("UPDATE files_extensions SET script='broken'"); e != nil {
		t.Fatal(e)
	}
	if _, _, _, e = m.Acquire(ctx, "a", p.ID, upgrade.Revision); e == nil {
		t.Fatal("did not detect corruption")
	}
	upgrade.Erase = true
	if e = m.Change(ctx, "a", "remove", upgrade); e != nil {
		t.Fatal(e)
	}
	if l, e := m.Installed(ctx, "a"); e != nil || len(l) != 0 {
		t.Fatal(l, e)
	}
	if _, e = d.Call(ctx, "store.set", []json.RawMessage{[]byte(`"foo"`), []byte("42")}); e == nil {
		t.Fatal("resurrected removed records")
	}
}

func TestRuntimeIsolation(t *testing.T) {
	for _, code := range []string{
		"export function run(c){ c.secrets.get('a') }",
		"export function run(){ eval('1') }",
		"export function run(){ return process.env }",
		"export function run(){ for (;;) {} }",
	} {
		p := Package{Manifest: sdk.Manifest{Actions: []sdk.Action{{ID: "action"}}}, SHA256: Digest(code), File: "test.js"}
		pr, e := compile(t.Context(), p, code)
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		_, e = pr.Call(ctx, sdk.Request{Hook: "run"}, func(context.Context, string, []json.RawMessage) (any, error) {
			t.Fatal("untrusted access")
			return nil, nil
		})
		cancel()
		if e == nil {
			t.Fatal(code)
		}
	}
}

func TestPersistence(t *testing.T) {
	m := fixture(t)
	defer m.Close()
	_, e := m.db.Exec(`INSERT INTO files_extensions VALUES('a','app','test','d','s',1,'r')`)
	if e != nil {
		t.Fatal(e)
	}
	d := m.Data("a", "app", "r")
	call := func(name string, values ...any) string {
		var args []json.RawMessage
		for _, value := range values {
			b, _ := json.Marshal(value)
			args = append(args, b)
		}
		v, e := d.Call(t.Context(), name, args)
		if e != nil {
			t.Fatal(name, e)
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	call("store.set", "theme", "dark")
	if call("store.compareAndSet", "theme", "light", "blue") != "false" || call("store.get", "theme") != `"dark"` {
		t.Fatal("lost update")
	}
	if call("store.compareAndSet", "theme", "dark", "blue") != "true" {
		t.Fatal("CAS failed")
	}
	if _, e = d.Call(t.Context(), "store.batch", []json.RawMessage{[]byte(`[{"key":"theme","delete":true},{"key":"bad/key","value":true}]`)}); e == nil || call("store.get", "theme") != `"blue"` {
		t.Fatal("non-atomic batch")
	}
	call("collections.set", "books", "a", 1)
	call("collections.set", "books", "ab", 2)
	if call("collections.list", "books", map[string]any{"prefix": "a", "offset": 1, "limit": 1}) != `[{"key":"ab","value":2}]` {
		t.Fatal("paging")
	}
	call("cache.set", "temp", 2, 5)
	if _, e = m.db.Exec("UPDATE files_documents SET expires=1 WHERE bucket='cache'"); e != nil || call("cache.get", "temp") != "null" {
		t.Fatal("expired entry")
	}
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	call("secrets.set", "token", "never-cleartext")
	var raw string
	if e = m.db.QueryRow("SELECT value FROM files_documents WHERE bucket='secrets'").Scan(&raw); e != nil || strings.Contains(raw, "never-cleartext") || call("secrets.get", "token") != `"never-cleartext"` {
		t.Fatal("secret protection")
	}
	if _, e = m.Data("b", "app", "r").decrypt("secrets", "token", raw); e == nil {
		t.Fatal("cross-account decryption")
	}
}

func TestRetainedNamespace(t *testing.T) {
	m, ctx := fixture(t), t.Context()
	list, e := parse([]byte(read(t, "catalog.json")))
	if e != nil {
		t.Fatal(e)
	}
	p := list[0]
	source := "https://git.example.org/apps/catalog.json"
	if e = m.Source(ctx, "a", source, false); e != nil {
		t.Fatal(e)
	}
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		b := read(t, "catalog.json")
		if !strings.HasSuffix(r.URL.Path, "/catalog.json") {
			b = read(t, p.File)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(b))}, nil
	})
	choose := func(url string) Change {
		cat, e := m.Catalog(ctx, "a", url, "", true)
		if e != nil || len(cat.Packages) == 0 {
			t.Fatal(e)
		}
		return Change{ID: p.ID, Source: url, Revision: cat.Packages[0].Revision}
	}
	first := choose(Official)
	if e = m.Install(ctx, "a", first); e != nil {
		t.Fatal(e)
	}
	d := m.Data("a", p.ID, first.Revision)
	if _, e = d.Call(ctx, "store.set", []json.RawMessage{[]byte(`"k"`), []byte("1")}); e != nil {
		t.Fatal(e)
	}
	if e = m.Change(ctx, "a", "remove", first); e != nil {
		t.Fatal(e)
	}
	if kept, e := m.Retained(ctx, "a"); e != nil || len(kept) != 1 || kept[0].Source != Official {
		t.Fatal(kept, e)
	}
	if kept, e := m.Retained(ctx, "b"); e != nil || len(kept) > 0 {
		t.Fatal("cross-account leak")
	}
	second := choose(source)
	if e = m.Install(ctx, "a", second); !errors.Is(e, ErrStale) {
		t.Fatal("conflicting source inherited data", e)
	}
	if e = m.Install(ctx, "a", first); e != nil {
		t.Fatal(e)
	}
	if e = m.Change(ctx, "a", "erase-retained", first); !errors.Is(e, ErrStale) {
		t.Fatal("stale purge removed active app", e)
	}
	v, e := d.Call(ctx, "store.get", []json.RawMessage{[]byte(`"k"`)})
	if e != nil || string(v.(json.RawMessage)) != "1" {
		t.Fatal("reinstall lost data", e)
	}
	if e = m.Change(ctx, "a", "remove", first); e != nil {
		t.Fatal(e)
	}
	if e = m.Change(ctx, "a", "erase-retained", first); e != nil {
		t.Fatal(e)
	}
	if e = m.Install(ctx, "a", second); e != nil {
		t.Fatal(e)
	}
	v, e = m.Data("a", p.ID, second.Revision).Call(ctx, "store.get", []json.RawMessage{[]byte(`"k"`)})
	if e != nil || v.(json.RawMessage) != nil {
		t.Fatal("retained data after erasure", e)
	}
}

func TestRepoStoreDiscoveryAndLocalDev(t *testing.T) {
	// 1. Normalize Raycast-style GitHub/Gitea repo URLs & wildcard origins.
	if s, err := Normalize("acme/extensions", nil); err != nil || s != "https://github.com/acme/extensions" {
		t.Fatalf("github shortcut: %q %v", s, err)
	}
	if s, err := Normalize("https://git.example.org/ctrdh/Files-plugins-internal.git", []string{"https://git.example.org"}); err != nil || s != "https://git.example.org/ctrdh/Files-plugins-internal" {
		t.Fatalf("gitea repo: %q %v", s, err)
	}
	if s, err := Normalize("https://any.example/team/store", []string{"*"}); err != nil || s != "https://any.example/team/store" {
		t.Fatalf("wildcard origin: %q %v", s, err)
	}

	// 2. Gitea repository auto-discovery (extensions/<id>/manifest.json + index.ts, zero catalog.json).
	m := fixture(t)
	ctx := t.Context()
	repoURL := "https://git.example.org/ctrdh/internal"
	if err := m.Source(ctx, "a", repoURL, false); err != nil {
		t.Fatal(err)
	}
	version := "1.0.0"
	script := `export function run(ctx: Files.Context) { return ctx.ui.message('hello v1'); }`
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "token gitea-secret" {
			return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("unauthorized"))}, nil
		}
		switch r.URL.Path {
		case "/api/v1/repos/ctrdh/internal/contents/extensions":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"name":"hello","type":"dir"}]`))}, nil
		case "/api/v1/repos/ctrdh/internal/raw/extensions/hello/manifest.json":
			manifest := `{"id":"hello","name":"Hello","description":"Raycast style","version":"` + version + `","permissions":[],"actions":[{"id":"greet","label":"Greet","kind":"background","slots":["toolbar"]}]}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(manifest))}, nil
		case "/api/v1/repos/ctrdh/internal/raw/extensions/hello/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(script))}, nil
		default:
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
	})
	cat, err := m.Catalog(ctx, "a", repoURL, "gitea-secret", true)
	if err != nil || cat.Error != "" || len(cat.Packages) != 1 || cat.Packages[0].ID != "hello" || cat.Packages[0].Version != "1.0.0" {
		t.Fatalf("gitea discovery: %+v %v", cat, err)
	}
	if err := m.Install(ctx, "a", Change{ID: "hello", Source: repoURL, Revision: cat.Packages[0].Revision, Token: "gitea-secret"}); err != nil {
		t.Fatalf("install from gitea repo: %v", err)
	}
	// Bump version in repo -> check updates -> upgrade.
	version = "1.0.1"
	script = `export function run(ctx: Files.Context) { return ctx.ui.message('hello v2'); }`
	cat2, err := m.Catalog(ctx, "a", repoURL, "gitea-secret", true)
	if err != nil || len(cat2.Packages) != 1 || !cat2.Packages[0].Update {
		t.Fatalf("expected update: %+v %v", cat2, err)
	}
	if err := m.Install(ctx, "a", Change{ID: "hello", Source: repoURL, Revision: cat2.Packages[0].Revision, Token: "gitea-secret"}); err != nil {
		t.Fatalf("upgrade from gitea repo: %v", err)
	}

	// 3. Local dev directory (FILES_PLUGIN_DEV) hot reload without bumping version.
	devDir := t.TempDir()
	extDir := filepath.Join(devDir, "extensions", "localdemo")
	if err := os.MkdirAll(extDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "manifest.json"), []byte(`{"name":"Local Demo","description":"Dev","version":"1.0.0","actions":[{"id":"ping","label":"Ping","kind":"background","slots":["toolbar"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "index.ts"), []byte(`export function run(ctx: Files.Context) { return ctx.ui.message('dev-1'); }`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILES_PLUGIN_DEV", devDir)
	mDev := fixture(t)
	sources, err := mDev.Sources(ctx, "a")
	if err != nil || len(sources) < 2 || sources[1] != LocalDev {
		t.Fatalf("expected local://dev source, got %v %v", sources, err)
	}
	devCat, err := mDev.Catalog(ctx, "a", LocalDev, "", true)
	if err != nil || len(devCat.Packages) != 1 || devCat.Packages[0].ID != "localdemo" {
		t.Fatalf("dev catalog: %+v %v", devCat, err)
	}
	if err := mDev.Install(ctx, "a", Change{ID: "localdemo", Source: LocalDev, Revision: devCat.Packages[0].Revision}); err != nil {
		t.Fatalf("install dev plugin: %v", err)
	}
	// Modify index.ts in-place without bumping version -> refresh sees Update=true and reloads.
	if err := os.WriteFile(filepath.Join(extDir, "index.ts"), []byte(`export function run(ctx: Files.Context) { return ctx.ui.message('dev-2'); }`), 0600); err != nil {
		t.Fatal(err)
	}
	devCat2, err := mDev.Catalog(ctx, "a", LocalDev, "", true)
	if err != nil || len(devCat2.Packages) != 1 || !devCat2.Packages[0].Update {
		t.Fatalf("expected dev reload update: %+v %v", devCat2, err)
	}
	if err := mDev.Install(ctx, "a", Change{ID: "localdemo", Source: LocalDev, Revision: devCat2.Packages[0].Revision}); err != nil {
		t.Fatalf("reload dev plugin: %v", err)
	}
}

func TestOfficialDownloadFallback(t *testing.T) {
	m := fixture(t)
	for _, file := range []string{"", "apps/comic/index.ts"} {
		path := file
		if path == "" {
			path = "catalog.json"
		}
		calls := 0
		m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected credential")
			}
			if calls == 1 && r.URL.Host == "raw.githubusercontent.com" {
				return nil, ErrUnavailable
			}
			if r.URL.String() != "https://api.github.com/repos/CorrectRoadH/Files/contents/plugins/"+path+"?ref=main" || r.Header.Get("Accept") != "application/vnd.github.raw+json" {
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		})
		b, err := m.download(t.Context(), Official, file, "", 32)
		if err != nil || string(b) != "ok" || calls != 2 {
			t.Fatal(file, string(b), calls, err)
		}
	}
}
