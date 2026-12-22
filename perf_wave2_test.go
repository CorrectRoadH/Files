package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/internal/media"
	"github.com/CorrectRoadH/Files/plugins"
)

func TestGzipMiddleware(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	// Create 40 files so /api/providers/local/list JSON easily exceeds 1 KiB.
	for i := range 40 {
		name := fmt.Sprintf("item-%02d-long-filename.txt", i)
		if err := l.root.WriteFile(name, []byte("hello gzip test payload"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	waitForIndexReady(t, h, "test")

	// 1. Large JSON (>1 KiB) with Accept-Encoding: gzip must be gzipped.
	req := httptest.NewRequest(http.MethodPost, "/api/providers/local/list", strings.NewReader(`{"path":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	req.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("list failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", rec.Header().Get("Vary"))
	}
	gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid gzip payload: %v", err)
	}
	plain, err := io.ReadAll(gr)
	gr.Close()
	if err != nil {
		t.Fatal(err)
	}
	var entries []plugins.Entry
	if err := json.Unmarshal(plain, &entries); err != nil || len(entries) != 40 {
		t.Fatalf("decompressed list mismatch: len=%d err=%v", len(entries), err)
	}

	// 2. Small JSON (<1 KiB) must NOT be gzipped.
	smallReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	smallReq.Header.Set("Accept-Encoding", "gzip")
	smallRec := httptest.NewRecorder()
	h.ServeHTTP(smallRec, smallReq)
	if smallRec.Code != 200 || smallRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected small response uncompressed, got code=%d ce=%q", smallRec.Code, smallRec.Header().Get("Content-Encoding"))
	}

	// 3. Accept-Encoding: gzip;q=0 must NOT be gzipped.
	q0Req := httptest.NewRequest(http.MethodPost, "/api/providers/local/list", strings.NewReader(`{"path":[]}`))
	q0Req.Header.Set("Content-Type", "application/json")
	q0Req.Header.Set("X-Requested-With", "XMLHttpRequest")
	q0Req.Header.Set("Accept-Encoding", "gzip;q=0")
	q0Req.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	q0Rec := httptest.NewRecorder()
	h.ServeHTTP(q0Rec, q0Req)
	if q0Rec.Code != 200 || q0Rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected gzip;q=0 uncompressed, got code=%d ce=%q", q0Rec.Code, q0Rec.Header().Get("Content-Encoding"))
	}

	// 4. Bypassed routes: /api/library/search-stream & /api/media/download & Range requests must NOT be gzipped.
	streamReq := httptest.NewRequest(http.MethodPost, "/api/library/search-stream", strings.NewReader(`{"path":[],"query":"item"}`))
	streamReq.Header.Set("Content-Type", "application/json")
	streamReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	streamReq.Header.Set("Accept-Encoding", "gzip")
	streamReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	streamRec := httptest.NewRecorder()
	h.ServeHTTP(streamRec, streamReq)
	if streamRec.Code != 200 || streamRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("search-stream must bypass gzip, got code=%d ce=%q", streamRec.Code, streamRec.Header().Get("Content-Encoding"))
	}
	st := parseNDJSONStream(t, streamRec.Body.Bytes())
	if st.done == nil || len(st.hits) != 40 {
		t.Fatalf("unexpected search-stream result: hits=%d done=%+v", len(st.hits), st.done)
	}

	dlReq := httptest.NewRequest(http.MethodGet, "/api/media/download?path="+url.QueryEscape(`["item-00-long-filename.txt"]`), nil)
	dlReq.Header.Set("Accept-Encoding", "gzip")
	dlReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != 200 || dlRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("media download must bypass gzip, got code=%d ce=%q", dlRec.Code, dlRec.Header().Get("Content-Encoding"))
	}

	// 5. Unwrap() exposes underlying ResponseWriter for http.ResponseController.
	baseRec := httptest.NewRecorder()
	gzw := newGzipResponseWriter(baseRec)
	if gzw.Unwrap() != baseRec {
		t.Fatal("gzipResponseWriter.Unwrap did not return base ResponseWriter")
	}
}

func TestLocalListAndFileInfoVersionParity(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	for _, d := range []string{"team/visible", "team/hidden", "team/nodl"} {
		if err := l.root.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.root.WriteFile("team/doc.txt", []byte("version-parity"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Symlink("doc.txt", "team/link.txt"); err != nil {
		t.Fatal(err)
	}

	// Verify Local.entries (unix.Fstatat + fileInfoStat) matches l.stat (fileInfo) bit-for-bit.
	entries, err := l.List(t.Context(), plugins.Input{Path: []string{"team"}})
	if err != nil {
		t.Fatal(err)
	}
	var listedDoc plugins.Entry
	for _, e := range entries {
		if e.Name == "link.txt" {
			t.Fatal("symlink should be skipped by List")
		}
		if e.Name == "doc.txt" {
			listedDoc = e
		}
	}
	stattedDoc, err := l.stat([]string{"team", "doc.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if listedDoc.Version == "" || listedDoc.Version != stattedDoc.Version || listedDoc.Modified != stattedDoc.Modified || listedDoc.Size != stattedDoc.Size {
		t.Fatalf("version parity mismatch: listed=%+v statted=%+v", listedDoc, stattedDoc)
	}

	// Verify admin fast path & non-admin single-pathBuf ACL filtering via HTTP.
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	api(t, h, "admin/create", object{
		"account": object{
			"user":   "scoped",
			"root":   []string{"team"},
			"grants": []string{"read", "download"},
			"rules": []object{
				{"path": []string{"hidden"}, "deny": []string{"read"}},
				{"path": []string{"nodl"}, "deny": []string{"download"}},
			},
		},
		"password": "temporary-test-password",
	}, 200)
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'scoped',9999999999)", tokenHash("scoped-sess")); err != nil {
		t.Fatal(err)
	}

	// Admin gets allRights on all 4 non-symlink entries.
	adminRaw := api(t, h, "providers/local/list", object{"path": []string{"team"}}, 200)
	var adminEntries []plugins.Entry
	if err := json.Unmarshal(adminRaw, &adminEntries); err != nil || len(adminEntries) != 4 {
		t.Fatalf("admin list mismatch: len=%d err=%v", len(adminEntries), err)
	}
	for _, e := range adminEntries {
		if !slices.Equal(e.Rights, allRights) {
			t.Fatalf("expected allRights for admin entry %s, got %v", e.Name, e.Rights)
		}
	}

	// Non-admin sees visible, nodl (read-only), doc.txt (read+download), NEVER hidden.
	userRec := postWithCookie(t, h, "scoped-sess", "providers/local/list", object{"path": []string{}}, 200)
	var userEntries []plugins.Entry
	if err := json.Unmarshal(userRec.Body.Bytes(), &userEntries); err != nil {
		t.Fatal(err)
	}
	rightsByName := map[string][]string{}
	for _, e := range userEntries {
		rightsByName[e.Name] = e.Rights
	}
	if _, ok := rightsByName["hidden"]; ok {
		t.Fatal("denied read directory exposed to non-admin")
	}
	if !slices.Equal(rightsByName["nodl"], []string{"read"}) {
		t.Fatalf("expected [read] on nodl, got %v", rightsByName["nodl"])
	}
	if !slices.Equal(rightsByName["doc.txt"], []string{"read", "download"}) {
		t.Fatalf("expected [read download] on doc.txt, got %v", rightsByName["doc.txt"])
	}
}

func TestThumbnailImmutableCacheControl(t *testing.T) {
	t.Setenv("FILES_CACHE_DIR", t.TempDir())
	db, _ := newTestDB(t)
	l := testLocal(t)
	pngBytes := makeTestPNG(t, 24, 24, color.RGBA{20, 140, 220, 255})
	if err := l.root.WriteFile("photo.png", pngBytes, 0600); err != nil {
		t.Fatal(err)
	}
	app := testServer(t, db, l)
	// Pre-seed the disk thumbnail cache so the test validates Cache-Control /
	// ETag / 304 behavior without requiring ffmpeg on CI runners.
	f, st, err := l.open([]string{"photo.png"})
	if err != nil {
		t.Fatal(err)
	}
	media.WriteThumbCache(f, "photo.png", pngBytes)
	f.Close()

	h := sessionHandler(t, app)
	cookie := &http.Cookie{Name: "files_session", Value: "test"}

	pathQ := url.QueryEscape(`["photo.png"]`)

	// Without ?v=: standard 1h cache.
	r1 := httptest.NewRequest(http.MethodGet, "/api/media/thumbnail?path="+pathQ, nil)
	r1.AddCookie(cookie)
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != 200 || w1.Header().Get("Cache-Control") != "private, max-age=3600" {
		t.Fatalf("expected 1h cache without v, got %d cc=%q", w1.Code, w1.Header().Get("Cache-Control"))
	}

	// With matching ?v=<version>: 24h immutable cache (both on 200 cache hit and 304).
	r2 := httptest.NewRequest(http.MethodGet, "/api/media/thumbnail?path="+pathQ+"&v="+url.QueryEscape(st.Version), nil)
	r2.AddCookie(cookie)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != 200 || w2.Header().Get("Cache-Control") != "private, max-age=86400, immutable" {
		t.Fatalf("expected immutable cache with matching v, got %d cc=%q", w2.Code, w2.Header().Get("Cache-Control"))
	}

	r304 := httptest.NewRequest(http.MethodGet, "/api/media/thumbnail?path="+pathQ+"&v="+url.QueryEscape(st.Version), nil)
	r304.AddCookie(cookie)
	r304.Header.Set("If-None-Match", w2.Header().Get("ETag"))
	w304 := httptest.NewRecorder()
	h.ServeHTTP(w304, r304)
	if w304.Code != http.StatusNotModified || w304.Header().Get("Cache-Control") != "private, max-age=86400, immutable" {
		t.Fatalf("expected 304 with immutable cache, got %d cc=%q", w304.Code, w304.Header().Get("Cache-Control"))
	}

	// With stale ?v=mismatch: falls back to standard 1h cache.
	r3 := httptest.NewRequest(http.MethodGet, "/api/media/thumbnail?path="+pathQ+"&v=stale-version", nil)
	r3.AddCookie(cookie)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, r3)
	if w3.Code != 200 || w3.Header().Get("Cache-Control") != "private, max-age=3600" {
		t.Fatalf("expected 1h cache on stale v, got %d cc=%q", w3.Code, w3.Header().Get("Cache-Control"))
	}
}

func TestJobsListSummaryMode(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "checksum")

	api(t, h, "documents/create", object{"path": []string{"a.txt"}, "text": "alpha"}, 200)
	api(t, h, "documents/create", object{"path": []string{"b.txt"}, "text": "beta"}, 200)

	var out invocationResult
	raw := api(t, h, "plugins/invoke", invocation{
		Plugin:   "checksum",
		Revision: rev,
		Hook:     "run",
		Action:   "hash",
		Paths:    [][]string{{"a.txt"}, {"b.txt"}},
	}, 200)
	if err := json.Unmarshal(raw, &out); err != nil || out.Job == "" {
		t.Fatalf("expected queued checksum job, got %s (%v)", raw, err)
	}

	// Poll with summary: true until done.
	var summaryList []job
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if err := json.Unmarshal(api(t, h, "jobs/list", object{"summary": true}, 200), &summaryList); err != nil {
			t.Fatal(err)
		}
		if len(summaryList) == 1 && summaryList[0].Status == "done" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(summaryList) != 1 || summaryList[0].Status != "done" || !summaryList[0].HasResult || summaryList[0].Result != nil {
		t.Fatalf("expected summary job with hasResult=true and nil Result, got %+v", summaryList)
	}

	// Legacy jobs/list without summary still returns full Result AND hasResult=true.
	var fullList []job
	if err := json.Unmarshal(api(t, h, "jobs/list", object{}, 200), &fullList); err != nil {
		t.Fatal(err)
	}
	if len(fullList) != 1 || !fullList[0].HasResult || fullList[0].Result == nil || fullList[0].Result.View == nil {
		t.Fatalf("expected full job with Result and hasResult=true, got %+v", fullList)
	}
}

func TestSQLitePragmasAndVaultPurgeCache(t *testing.T) {
	db, _ := newTestDB(t)
	var syncMode, tempStore, cacheSize int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 1 {
		t.Fatalf("expected PRAGMA synchronous=1 (NORMAL), got %d (err=%v)", syncMode, err)
	}
	if err := db.QueryRow("PRAGMA temp_store").Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("expected PRAGMA temp_store=2 (MEMORY), got %d (err=%v)", tempStore, err)
	}
	if err := db.QueryRow("PRAGMA cache_size").Scan(&cacheSize); err != nil || cacheSize != -16000 {
		t.Fatalf("expected PRAGMA cache_size=-16000, got %d (err=%v)", cacheSize, err)
	}

	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	api(t, h, "session", object{}, 200)
	if _, ok := app.vaultPurged.Load("a\x00" + rev); !ok {
		t.Fatal("expected vaultPurged cache entry after first session call")
	}
	// Second poll succeeds cleanly using cached purge marker.
	api(t, h, "session", object{}, 200)
}
