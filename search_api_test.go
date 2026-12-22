package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/plugins"
)

func postWithCookie(t *testing.T, h http.Handler, cookie, route string, body any, wantStatus int) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/"+route, bytes.NewReader(b))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "files_session", Value: cookie})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s: got %d want %d body=%s", route, rec.Code, wantStatus, rec.Body.String())
	}
	return rec
}

func waitForIndexReady(t *testing.T, h http.Handler, cookie string) library.IndexStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec := postWithCookie(t, h, cookie, "library/search-status", object{}, 200)
		var st library.IndexStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.Ready && !st.Indexing {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for search index ready: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type parsedStream struct {
	statuses []searchStreamStatus
	hits     []library.Hit
	hitEvs   []searchStreamHits
	done     *searchStreamDone
	errEv    *searchStreamError
}

func parseNDJSONStream(t *testing.T, raw []byte) parsedStream {
	t.Helper()
	var out parsedStream
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var kind struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &kind); err != nil {
			t.Fatalf("invalid NDJSON line %q: %v", line, err)
		}
		switch kind.Type {
		case "status":
			var ev searchStreamStatus
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("bad status event %q: %v", line, err)
			}
			out.statuses = append(out.statuses, ev)
		case "hits":
			var ev searchStreamHits
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("bad hits event %q: %v", line, err)
			}
			out.hitEvs = append(out.hitEvs, ev)
			if ev.Replace {
				out.hits = append([]library.Hit(nil), ev.Hits...)
			} else {
				out.hits = append(out.hits, ev.Hits...)
			}
		case "done":
			var ev searchStreamDone
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("bad done event %q: %v", line, err)
			}
			out.done = &ev
		case "error":
			var ev searchStreamError
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("bad error event %q: %v", line, err)
			}
			out.errEv = &ev
		default:
			t.Fatalf("unexpected NDJSON event type %q in %q", kind.Type, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func makeMinimalDocx(t *testing.T, bodyText string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><w:document><w:body><w:p><w:r><w:t>` + bodyText + `</w:t></w:r></w:p></w:body></w:document>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSearchAPILegacyAndDetailed(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := l.root.MkdirAll("docs/reports", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("docs/reports/annual-2026.md", []byte("# 2026 Annual Report\nrevenue growth"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("docs/notes.txt", []byte("plain meeting notes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("photo.png", []byte("\x89PNG\r\n\x1a\nfake"), 0600); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	waitForIndexReady(t, h, "test")

	// Legacy response (detailed omitted / false): returns JSON array []Hit.
	legacyRaw := api(t, h, "library/search", object{"path": []string{}, "query": "annual"}, 200)
	var legacyHits []library.Hit
	if err := json.Unmarshal(legacyRaw, &legacyHits); err != nil {
		t.Fatalf("legacy search did not return array: %s (%v)", legacyRaw, err)
	}
	if len(legacyHits) != 1 || legacyHits[0].Name != "annual-2026.md" || !slices.Equal(legacyHits[0].Path, []string{"docs", "reports", "annual-2026.md"}) {
		t.Fatalf("unexpected legacy hits: %+v", legacyHits)
	}

	// Legacy zero-hit search must return [] (not null).
	emptyRaw := strings.TrimSpace(string(api(t, h, "library/search", object{"path": []string{}, "query": "no-such-file-xyz"}, 200)))
	if emptyRaw != "[]" {
		t.Fatalf("expected [] for zero hits, got %s", emptyRaw)
	}

	// Detailed response: returns SearchResult object.
	detRaw := api(t, h, "library/search", object{"path": []string{}, "query": "ext:md", "detailed": true}, 200)
	var det library.SearchResult
	if err := json.Unmarshal(detRaw, &det); err != nil {
		t.Fatalf("detailed search unmarshal failed: %s (%v)", detRaw, err)
	}
	if len(det.Hits) != 1 || det.Total != 1 || det.Hits[0].Name != "annual-2026.md" || det.Indexed < 4 {
		t.Fatalf("unexpected detailed result: %+v", det)
	}

	// Invalid queries return 422 with clear error message; invalid provider returns 400.
	if b := api(t, h, "library/search", object{"path": []string{}, "query": "   "}, 422); !bytes.Contains(b, []byte("搜索词")) {
		t.Fatalf("expected query error message, got %s", b)
	}
	api(t, h, "library/search", object{"path": []string{}, "query": "[unclosed"}, 422)
	api(t, h, "library/search", object{"path": []string{}, "query": "notes", "provider": "smb"}, 400)
}

func TestSearchStreamNDJSON(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := l.root.MkdirAll("sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("alpha-file.txt", []byte("nothing matching here"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("sub/story.txt", []byte("The quick cobalt dragon sleeps quietly."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("sub/spec.docx", makeMinimalDocx(t, "Project cobalt milestone document"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("sub/binary.dat", append([]byte{0x00, 0x01, 0x02}, []byte("cobalt")...), 0600); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	waitForIndexReady(t, h, "test")

	// Pre-flight validation errors must return JSON errors BEFORE streaming headers.
	for _, tc := range []struct {
		name   string
		body   object
		status int
	}{
		{"empty-query", object{"path": []string{}, "query": ""}, 422},
		{"bad-wildcard", object{"path": []string{}, "query": "[bad"}, 422},
		{"missing-dir", object{"path": []string{"nonexistent"}, "query": "alpha"}, 404},
		{"dot-dir", object{"path": []string{".hidden"}, "query": "alpha"}, 422},
		{"bad-provider", object{"path": []string{}, "query": "alpha", "provider": "s3"}, 400},
		{"unmounted-vault", object{"path": []string{}, "query": "alpha", "provider": "veracrypt", "location": "missing"}, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := postWithCookie(t, h, "test", "library/search-stream", tc.body, tc.status)
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("expected application/json error before streaming, got %q", rec.Header().Get("Content-Type"))
			}
		})
	}

	// 1. Filename streaming search.
	rec := postWithCookie(t, h, "test", "library/search-stream", object{
		"path":    []string{},
		"query":   "alpha",
		"content": false,
	}, 200)
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("expected ndjson content-type, got %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering: no, got %q", rec.Header().Get("X-Accel-Buffering"))
	}
	st := parseNDJSONStream(t, rec.Body.Bytes())
	if st.errEv != nil || st.done == nil {
		t.Fatalf("unexpected stream terminal state: done=%+v err=%+v", st.done, st.errEv)
	}
	if len(st.hits) != 1 || st.hits[0].Name != "alpha-file.txt" || st.done.Total != 1 {
		t.Fatalf("unexpected filename stream hits=%+v done=%+v", st.hits, st.done)
	}

	// 2. Content streaming search matches plain text and .docx while skipping NUL binary.
	rec = postWithCookie(t, h, "test", "library/search-stream", object{
		"path":    []string{},
		"query":   "cobalt",
		"content": true,
	}, 200)
	st = parseNDJSONStream(t, rec.Body.Bytes())
	if st.errEv != nil || st.done == nil {
		t.Fatalf("unexpected content stream terminal state: done=%+v err=%+v", st.done, st.errEv)
	}
	names := make([]string, 0, len(st.hits))
	for _, hit := range st.hits {
		names = append(names, hit.Name)
		if !strings.Contains(strings.ToLower(hit.Snippet), "cobalt") {
			t.Fatalf("expected snippet containing cobalt for %s, got %q", hit.Name, hit.Snippet)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"spec.docx", "story.txt"}) {
		t.Fatalf("unexpected content stream matches: %v (hits=%+v)", names, st.hits)
	}
}

func TestSearchStatusAndReindex(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := l.root.MkdirAll("team", 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("admin-only.txt", []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("team/shared.txt", []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	adminStatus := waitForIndexReady(t, h, "test")
	if !adminStatus.Ready || adminStatus.Indexed < 3 || adminStatus.UpdatedAt == 0 {
		t.Fatalf("unexpected admin status: %+v", adminStatus)
	}

	// Create non-admin account + session.
	api(t, h, "admin/create", object{
		"account":  object{"user": "member", "root": []string{"team"}, "grants": []string{"read", "download"}},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'member',9999999999)", tokenHash("member-sess")); err != nil {
		t.Fatal(err)
	}

	// Non-admin search-status must NOT leak global indexed count.
	nonAdminRec := postWithCookie(t, h, "member-sess", "library/search-status", object{}, 200)
	var nonAdminStatus library.IndexStatus
	if err := json.Unmarshal(nonAdminRec.Body.Bytes(), &nonAdminStatus); err != nil {
		t.Fatal(err)
	}
	if !nonAdminStatus.Ready || nonAdminStatus.Indexed != 0 || nonAdminStatus.LastError != "" {
		t.Fatalf("non-admin status leaked sensitive fields: %+v", nonAdminStatus)
	}

	// Non-admin search-reindex must be denied with 403.
	postWithCookie(t, h, "member-sess", "library/search-reindex", object{}, 403)

	// Admin search-reindex succeeds and returns status.
	reRec := postWithCookie(t, h, "test", "library/search-reindex", object{}, 200)
	var reStatus library.IndexStatus
	if err := json.Unmarshal(reRec.Body.Bytes(), &reStatus); err != nil {
		t.Fatal(err)
	}
	finalStatus := waitForIndexReady(t, h, "test")
	if !finalStatus.Ready || finalStatus.Indexed < 3 {
		t.Fatalf("unexpected status after reindex: %+v", finalStatus)
	}
}

func TestSearchNonAdminIsolationAndACL(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	for _, dir := range []string{"outside", "team/visible", "team/blocked", "team/nodownload"} {
		if err := l.root.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"outside/token-match.txt":         "findme outside root",
		"team/visible/token-match.txt":    "findme inside visible",
		"team/blocked/token-match.txt":    "findme inside blocked",
		"team/nodownload/token-match.txt": "findme inside nodownload",
	}
	for p, body := range files {
		if err := l.root.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	waitForIndexReady(t, h, "test")

	// Non-admin with Root=["team"], read+download grants, deny read on ["blocked"], deny download on ["nodownload"].
	api(t, h, "admin/create", object{
		"account": object{
			"user":   "alice",
			"root":   []string{"team"},
			"grants": []string{"read", "download"},
			"rules": []object{
				{"path": []string{"blocked"}, "deny": []string{"read"}},
				{"path": []string{"nodownload"}, "deny": []string{"download"}},
			},
		},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'alice',9999999999)", tokenHash("alice-sess")); err != nil {
		t.Fatal(err)
	}

	// Read-only user without download grant.
	api(t, h, "admin/create", object{
		"account": object{
			"user":   "reader",
			"root":   []string{"team"},
			"grants": []string{"read"},
		},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'reader',9999999999)", tokenHash("reader-sess")); err != nil {
		t.Fatal(err)
	}

	// 1. Filename search for alice: sees visible & nodownload (both readable), NEVER outside or blocked,
	//    and all hit paths are relative to Root=["team"] (not prefixed with "team").
	rec := postWithCookie(t, h, "alice-sess", "library/search", object{
		"path":     []string{},
		"query":    "token-match",
		"detailed": true,
	}, 200)
	var nameRes library.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &nameRes); err != nil {
		t.Fatal(err)
	}
	if nameRes.Indexed != 0 {
		t.Fatalf("non-admin detailed search should scrub Indexed, got %d", nameRes.Indexed)
	}
	gotPaths := make([]string, 0, len(nameRes.Hits))
	for _, hit := range nameRes.Hits {
		if len(hit.Path) > 0 && hit.Path[0] == "team" {
			t.Fatalf("hit path leaked RootPrefix: %+v", hit.Path)
		}
		gotPaths = append(gotPaths, strings.Join(hit.Path, "/"))
	}
	slices.Sort(gotPaths)
	if !slices.Equal(gotPaths, []string{"nodownload/token-match.txt", "visible/token-match.txt"}) {
		t.Fatalf("unexpected alice filename search paths: %v", gotPaths)
	}

	// 2. Content search for alice: ONLY visible (nodownload denies download, blocked denies read, outside is out of Root).
	rec = postWithCookie(t, h, "alice-sess", "library/search", object{
		"path":    []string{},
		"query":   "findme",
		"content": true,
	}, 200)
	var contentHits []library.Hit
	if err := json.Unmarshal(rec.Body.Bytes(), &contentHits); err != nil {
		t.Fatal(err)
	}
	if len(contentHits) != 1 || !slices.Equal(contentHits[0].Path, []string{"visible", "token-match.txt"}) {
		t.Fatalf("unexpected alice content hits: %+v", contentHits)
	}

	// 3. Stream search for alice respects the exact same RootPrefix & ACL isolation.
	rec = postWithCookie(t, h, "alice-sess", "library/search-stream", object{
		"path":    []string{},
		"query":   "findme",
		"content": true,
	}, 200)
	st := parseNDJSONStream(t, rec.Body.Bytes())
	if st.done == nil || st.done.Indexed != 0 || len(st.hits) != 1 || !slices.Equal(st.hits[0].Path, []string{"visible", "token-match.txt"}) {
		t.Fatalf("unexpected alice stream result: hits=%+v done=%+v", st.hits, st.done)
	}

	// 4. User without download grant gets 403 on content search & content search-stream.
	postWithCookie(t, h, "reader-sess", "library/search", object{"path": []string{}, "query": "findme", "content": true}, 403)
	postWithCookie(t, h, "reader-sess", "library/search-stream", object{"path": []string{}, "query": "findme", "content": true}, 403)
	// Searching denied directory directly returns 403.
	postWithCookie(t, h, "alice-sess", "library/search", object{"path": []string{"blocked"}, "query": "token"}, 403)
	postWithCookie(t, h, "alice-sess", "library/search-stream", object{"path": []string{"blocked"}, "query": "token"}, 403)
}

func TestSearchIndexNotifyMutations(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := l.root.MkdirAll("team", 0700); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	waitForIndexReady(t, h, "test")

	// Helper polling for search results after debounced Notify (~200ms).
	waitSearch := func(cookie, query string, wantPaths []string) {
		t.Helper()
		want := slices.Clone(wantPaths)
		slices.Sort(want)
		deadline := time.Now().Add(4 * time.Second)
		var last []string
		for {
			rec := postWithCookie(t, h, cookie, "library/search", object{"path": []string{}, "query": query}, 200)
			var hits []library.Hit
			if err := json.Unmarshal(rec.Body.Bytes(), &hits); err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(hits))
			for _, hit := range hits {
				got = append(got, strings.Join(hit.Path, "/"))
			}
			slices.Sort(got)
			if slices.Equal(got, want) {
				return
			}
			last = got
			if time.Now().After(deadline) {
				t.Fatalf("search(%q) timed out: got %v, want %v", query, last, want)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}

	// 1. Admin creates dir + document -> immediately reflected via Notify.
	api(t, h, "providers/local/mkdir", object{"path": []string{"inbox"}}, 200)
	api(t, h, "documents/create", object{"path": []string{"inbox", "fresh-alpha.md"}, "text": "created"}, 200)
	waitSearch("test", "fresh-alpha", []string{"inbox/fresh-alpha.md"})

	// 2. Admin moves file to another directory -> old path disappears, new path appears.
	api(t, h, "providers/local/mkdir", object{"path": []string{"archive"}}, 200)
	api(t, h, "providers/local/move", object{
		"path":        []string{"inbox", "fresh-alpha.md"},
		"destination": []string{"archive", "moved-beta.md"},
	}, 200)
	waitSearch("test", "fresh-alpha", nil)
	waitSearch("test", "moved-beta", []string{"archive/moved-beta.md"})

	// 3. Admin trashes file -> disappears from search.
	api(t, h, "providers/local/trash", object{"path": []string{"archive", "moved-beta.md"}}, 200)
	waitSearch("test", "moved-beta", nil)

	// 4. Non-admin creates a file -> Notify MUST still run (before admin-only plugin event check!).
	api(t, h, "admin/create", object{
		"account":  object{"user": "writer", "root": []string{"team"}, "grants": []string{"read", "download", "write", "delete"}},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'writer',9999999999)", tokenHash("writer-sess")); err != nil {
		t.Fatal(err)
	}
	postWithCookie(t, h, "writer-sess", "documents/create", object{"path": []string{"member-note.md"}, "text": "hello"}, 200)
	waitSearch("writer-sess", "member-note", []string{"member-note.md"})
	waitSearch("test", "member-note", []string{"team/member-note.md"})
}

func TestSearchVeraCryptVault(t *testing.T) {
	db, _ := newTestDB(t)
	cacheDir := t.TempDir()
	t.Setenv("FILES_CACHE_DIR", cacheDir)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	l := testLocal(t)
	if err := l.root.MkdirAll("team", 0700); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	// Create and auto-mount a 4 MiB VeraCrypt volume.
	raw := api(t, h, "providers/veracrypt/create", object{
		"revision": rev,
		"path":     []string{"vault.hc"},
		"size":     4 << 20,
		"label":    "私密卷",
		"secrets":  map[string]string{"password": "vault-search-pw"},
	}, 200)
	var created struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.Location.ID == "" {
		t.Fatalf("create vault failed: %s", raw)
	}
	locID := created.Location.ID

	// Populate vault with directories, markdown, text, and a binary file with NUL bytes.
	api(t, h, "providers/veracrypt/mkdir", object{"id": locID, "revision": rev, "path": []string{"笔记"}}, 200)
	api(t, h, "providers/veracrypt/text-save", object{
		"id": locID, "revision": rev,
		"path": []string{"笔记", "diary.md"}, "text": "Encrypted phoenix secret inside markdown.", "overwrite": false,
	}, 200)
	api(t, h, "providers/veracrypt/text-save", object{
		"id": locID, "revision": rev,
		"path": []string{"memo.txt"}, "text": "Plain vault phoenix memo.", "overwrite": false,
	}, 200)
	upReq := httptest.NewRequest(http.MethodPost, "/api/providers/veracrypt/upload?location="+locID+"&name=raw.bin", bytes.NewReader(append([]byte{0x00, 0x01, 0x02}, []byte("phoenix")...)))
	upReq.Header.Set("Content-Type", "application/octet-stream")
	upReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	upReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != 200 {
		t.Fatalf("vault upload failed: %d %s", upRec.Code, upRec.Body.String())
	}

	// 1. Filename + filter search inside mounted vault (legacy & detailed).
	var hits []library.Hit
	resRaw := api(t, h, "library/search", object{
		"path":     []string{},
		"query":    "ext:md",
		"provider": "veracrypt",
		"location": locID,
	}, 200)
	if err := json.Unmarshal(resRaw, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !slices.Equal(hits[0].Path, []string{"笔记", "diary.md"}) {
		t.Fatalf("unexpected vault filter hits: %+v", hits)
	}

	// Subfolder scoped search inside vault.
	detRaw := api(t, h, "library/search", object{
		"path":     []string{"笔记"},
		"query":    "diary",
		"detailed": true,
		"provider": "veracrypt",
		"location": locID,
	}, 200)
	var det library.SearchResult
	if err := json.Unmarshal(detRaw, &det); err != nil {
		t.Fatal(err)
	}
	if len(det.Hits) != 1 || det.Total != 1 || det.Hits[0].Name != "diary.md" {
		t.Fatalf("unexpected scoped vault detailed result: %+v", det)
	}

	// 2. Content streaming search inside vault matches diary.md & memo.txt, skips raw.bin.
	streamRec := postWithCookie(t, h, "test", "library/search-stream", object{
		"path":     []string{},
		"query":    "phoenix",
		"content":  true,
		"provider": "veracrypt",
		"location": locID,
	}, 200)
	st := parseNDJSONStream(t, streamRec.Body.Bytes())
	if st.errEv != nil || st.done == nil {
		t.Fatalf("vault stream failed: done=%+v err=%+v", st.done, st.errEv)
	}
	names := make([]string, 0, len(st.hits))
	for _, hit := range st.hits {
		names = append(names, hit.Name)
		if !strings.Contains(strings.ToLower(hit.Snippet), "phoenix") {
			t.Fatalf("expected phoenix snippet for %s, got %q", hit.Name, hit.Snippet)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"diary.md", "memo.txt"}) {
		t.Fatalf("unexpected vault content stream hits: %v", names)
	}

	// Verify ZERO vault data was written into FILES_CACHE_DIR (only local search cache subdir if any, never vault files/text-extract).
	if entries, err := os.ReadDir(filepath.Join(cacheDir, "text-extract")); err == nil && len(entries) > 0 {
		t.Fatalf("vault content search must never write to FILES_CACHE_DIR/text-extract, found %d files", len(entries))
	}

	// 3. Mutation invalidation: text-save, move, delete, mkdir invalidate RAM cache immediately.
	api(t, h, "providers/veracrypt/text-save", object{
		"id": locID, "revision": rev,
		"path": []string{"added-one.txt"}, "text": "hello", "overwrite": false,
	}, 200)
	hits = nil
	json.Unmarshal(api(t, h, "library/search", object{"path": []string{}, "query": "added-one", "provider": "veracrypt", "location": locID}, 200), &hits)
	if len(hits) != 1 || hits[0].Name != "added-one.txt" {
		t.Fatalf("expected added-one.txt after text-save invalidation, got %+v", hits)
	}

	api(t, h, "providers/veracrypt/move", object{
		"id": locID, "revision": rev,
		"path": []string{"added-one.txt"}, "destination": []string{"renamed-two.txt"},
	}, 200)
	hits = nil
	json.Unmarshal(api(t, h, "library/search", object{"path": []string{}, "query": "added-one", "provider": "veracrypt", "location": locID}, 200), &hits)
	if len(hits) != 0 {
		t.Fatalf("expected old name gone after move invalidation, got %+v", hits)
	}
	hits = nil
	json.Unmarshal(api(t, h, "library/search", object{"path": []string{}, "query": "renamed-two", "provider": "veracrypt", "location": locID}, 200), &hits)
	if len(hits) != 1 || hits[0].Name != "renamed-two.txt" {
		t.Fatalf("expected renamed-two.txt after move invalidation, got %+v", hits)
	}

	api(t, h, "providers/veracrypt/delete", object{"id": locID, "revision": rev, "path": []string{"renamed-two.txt"}}, 200)
	hits = nil
	json.Unmarshal(api(t, h, "library/search", object{"path": []string{}, "query": "renamed-two", "provider": "veracrypt", "location": locID}, 200), &hits)
	if len(hits) != 0 {
		t.Fatalf("expected renamed-two.txt gone after delete invalidation, got %+v", hits)
	}

	// 4. Non-admin user must receive 403 on VeraCrypt search & search-stream.
	api(t, h, "admin/create", object{
		"account":  object{"user": "bob", "root": []string{"team"}, "grants": []string{"read", "download"}},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'bob',9999999999)", tokenHash("bob-sess")); err != nil {
		t.Fatal(err)
	}
	postWithCookie(t, h, "bob-sess", "library/search", object{"path": []string{}, "query": "diary", "provider": "veracrypt", "location": locID}, 403)
	postWithCookie(t, h, "bob-sess", "library/search-stream", object{"path": []string{}, "query": "diary", "provider": "veracrypt", "location": locID}, 403)

	// 5. Unmount vault -> search & search-stream return 409 and cache is freed.
	api(t, h, "providers/veracrypt/unmount", object{"id": locID, "revision": rev}, 200)
	api(t, h, "library/search", object{"path": []string{}, "query": "diary", "provider": "veracrypt", "location": locID}, 409)
	api(t, h, "library/search-stream", object{"path": []string{}, "query": "diary", "provider": "veracrypt", "location": locID}, 409)
}
