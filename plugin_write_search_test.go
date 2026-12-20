package main

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func seedCustomPlugin(t *testing.T, db *sql.DB, user string, m sdk.Manifest, code string, enabled int) string {
	t.Helper()
	pkg := plugins.Package{
		Manifest: m,
		API:      sdk.Protocol,
		File:     "apps/" + m.ID + ".js",
		SHA256:   plugins.Digest(code),
	}
	raw, err := json.Marshal(pkg)
	if err != nil {
		t.Fatal(err)
	}
	rev := pkg.Revision(plugins.Official)
	if _, err := db.Exec(
		"INSERT INTO files_extensions(username,id,source,descriptor,script,enabled,revision) VALUES($1,$2,$3,$4,$5,$6,$7)",
		user, pkg.ID, plugins.Official, string(raw), code, enabled, rev,
	); err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestPluginFilesWriteReadRenameMediaInfoEndToEnd(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	dir := l.root.Name()

	// Seed an initial sample binary file and a PNG image for readBase64 + mediaInfo.
	sampleBytes := []byte("0123456789ABCDEF")
	if err := os.WriteFile(filepath.Join(dir, "sample.bin"), sampleBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pic.png"), makeTestPNG(t, 24, 16, color.RGBA{10, 120, 200, 255}), 0o600); err != nil {
		t.Fatal(err)
	}

	pluginCode := `
export function run(ctx) {
	switch (ctx.action) {
	case "mkdir_and_write": {
		const mk = ctx.files.mkdir("notes");
		const w1 = ctx.files.writeText("hello.txt", "initial content");
		let dupBlocked = false;
		try {
			ctx.files.writeText("hello.txt", "should fail", false);
		} catch (e) {
			dupBlocked = true;
		}
		const w2 = ctx.files.writeText("hello.txt", "overwritten content", true);
		const binPayload = "data:application/octet-stream;base64,AAECAwQF";
		const w3 = ctx.files.writeBase64("raw.bin", binPayload, false);
		return {
			text: JSON.stringify({ mk, w1, dupBlocked, w2, w3 }),
			refresh: true,
			navigate: ["notes"]
		};
	}
	case "bad_name": {
		ctx.files.writeText(".files-evil", "nope");
		return { text: "unreachable" };
	}
	case "rename_item": {
		const res = ctx.files.rename(0, ctx.input);
		return { text: JSON.stringify(res), refresh: true };
	}
	case "read_chunks": {
		const c1 = ctx.files.readBase64(0, 0, 6);
		const c2 = ctx.files.readBase64(0, 6, 100);
		const c3 = ctx.files.readBase64(0, 999, 10);
		return { text: JSON.stringify({ c1, c2, c3 }) };
	}
	case "probe_media": {
		const info = ctx.files.mediaInfo(0);
		return { text: JSON.stringify(info) };
	}
	default:
		return { text: "unknown" };
	}
}
`
	rev := seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "fs_writer",
		Name:        "FS Writer",
		Version:     "1.0.0",
		Description: "Tests write, rename, readBase64, mediaInfo",
		Permissions: []string{"files.read", "files.write"},
		Actions: []sdk.Action{
			{ID: "mkdir_and_write", Label: "Mkdir & Write", Slots: []string{"command", "background"}, Kind: "background"},
			{ID: "bad_name", Label: "Bad Name", Slots: []string{"command"}, Kind: "background"},
			{ID: "rename_item", Label: "Rename", Slots: []string{"menu"}, Kind: "any"},
			{ID: "read_chunks", Label: "Read Chunks", Slots: []string{"menu"}, Kind: "file"},
			{ID: "probe_media", Label: "Probe Media", Slots: []string{"menu"}, Kind: "file"},
		},
	}, pluginCode, 1)

	app := testServer(t, db, l)
	h := sessionHandler(t, app)

	// 1. Test mkdir, writeText (create, duplicate reject, atomic overwrite), writeBase64 (with data: prefix), Refresh & Navigate.
	body := api(t, h, "plugins/invoke", object{
		"plugin":    "fs_writer",
		"revision":  rev,
		"hook":      "run",
		"action":    "mkdir_and_write",
		"directory": []string{},
		"paths":     [][]string{},
	}, 200)

	var invokeResp struct {
		Result struct {
			Text     string   `json:"text"`
			Refresh  bool     `json:"refresh"`
			Navigate []string `json:"navigate"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &invokeResp); err != nil {
		t.Fatal(err)
	}
	if !invokeResp.Result.Refresh || len(invokeResp.Result.Navigate) != 1 || invokeResp.Result.Navigate[0] != "notes" {
		t.Fatalf("expected refresh=true navigate=[notes], got %+v", invokeResp.Result)
	}
	var payload struct {
		Mk         struct{ Name string; Path []string } `json:"mk"`
		W1         struct{ Name string; Size int }      `json:"w1"`
		DupBlocked bool                                 `json:"dupBlocked"`
		W2         struct{ Name string; Size int }      `json:"w2"`
		W3         struct{ Name string; Size int }      `json:"w3"`
	}
	if err := json.Unmarshal([]byte(invokeResp.Result.Text), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.DupBlocked {
		t.Fatalf("expected duplicate writeText without overwrite to be blocked")
	}
	if payload.Mk.Name != "notes" || payload.W1.Size != len("initial content") || payload.W2.Size != len("overwritten content") || payload.W3.Size != 6 {
		t.Fatalf("unexpected write results: %+v", payload)
	}

	// Verify actual disk state.
	if st, err := os.Stat(filepath.Join(dir, "notes")); err != nil || !st.IsDir() {
		t.Fatalf("expected notes directory on disk, err=%v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "hello.txt")); err != nil || string(got) != "overwritten content" {
		t.Fatalf("unexpected hello.txt content: %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "raw.bin")); err != nil || !bytes.Equal(got, []byte{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("unexpected raw.bin bytes: %v err=%v", got, err)
	}

	// 2. Reject internal .files- prefix writes.
	api(t, h, "plugins/invoke", object{
		"plugin":    "fs_writer",
		"revision":  rev,
		"hook":      "run",
		"action":    "bad_name",
		"directory": []string{},
		"paths":     [][]string{},
	}, 422)

	// Helper to fetch current file versions.
	versions := func() map[string]string {
		t.Helper()
		listBody := api(t, h, "providers/local/list", object{"path": []string{}}, 200)
		var listed []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(listBody, &listed); err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, e := range listed {
			m[e.Name] = e.Version
		}
		return m
	}

	// 3. Test files.readBase64 chunked reading & EOF semantics.
	vers := versions()
	chunkBody := api(t, h, "plugins/invoke", object{
		"plugin":    "fs_writer",
		"revision":  rev,
		"hook":      "run",
		"action":    "read_chunks",
		"directory": []string{},
		"paths":     [][]string{{"sample.bin"}},
		"versions":  []string{vers["sample.bin"]},
	}, 200)
	var chunkResp struct {
		Result struct{ Text string } `json:"result"`
	}
	if err := json.Unmarshal(chunkBody, &chunkResp); err != nil {
		t.Fatal(err)
	}
	type b64Chunk struct {
		Base64 string `json:"base64"`
		Size   int64  `json:"size"`
		Offset int64  `json:"offset"`
		Read   int    `json:"read"`
		EOF    bool   `json:"eof"`
	}
	var chunks struct {
		C1 b64Chunk `json:"c1"`
		C2 b64Chunk `json:"c2"`
		C3 b64Chunk `json:"c3"`
	}
	if err := json.Unmarshal([]byte(chunkResp.Result.Text), &chunks); err != nil {
		t.Fatal(err)
	}
	d1, _ := base64.StdEncoding.DecodeString(chunks.C1.Base64)
	d2, _ := base64.StdEncoding.DecodeString(chunks.C2.Base64)
	if string(d1) != "012345" || chunks.C1.EOF || chunks.C1.Read != 6 || chunks.C1.Size != 16 {
		t.Fatalf("unexpected c1: %+v decoded=%q", chunks.C1, string(d1))
	}
	if string(d2) != "6789ABCDEF" || !chunks.C2.EOF || chunks.C2.Read != 10 {
		t.Fatalf("unexpected c2: %+v decoded=%q", chunks.C2, string(d2))
	}
	if chunks.C3.Base64 != "" || chunks.C3.Read != 0 || !chunks.C3.EOF || chunks.C3.Offset != 999 {
		t.Fatalf("unexpected c3: %+v", chunks.C3)
	}

	// 4. Test files.rename on a regular file.
	renameBody := api(t, h, "plugins/invoke", object{
		"plugin":    "fs_writer",
		"revision":  rev,
		"hook":      "run",
		"action":    "rename_item",
		"directory": []string{},
		"paths":     [][]string{{"hello.txt"}},
		"versions":  []string{vers["hello.txt"]},
		"input":     "renamed.txt",
	}, 200)
	var renameResp struct {
		Result struct {
			Text    string `json:"text"`
			Refresh bool   `json:"refresh"`
		} `json:"result"`
	}
	if err := json.Unmarshal(renameBody, &renameResp); err != nil {
		t.Fatal(err)
	}
	if !renameResp.Result.Refresh || !strings.Contains(renameResp.Result.Text, `"renamed.txt"`) {
		t.Fatalf("unexpected rename response: %+v", renameResp.Result)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected hello.txt to be gone after rename")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "renamed.txt")); err != nil || string(got) != "overwritten content" {
		t.Fatalf("unexpected renamed.txt content: %q err=%v", string(got), err)
	}

	// 5. Test files.mediaInfo on pic.png (when ffprobe is installed).
	if _, err := exec.LookPath("ffprobe"); err == nil {
		mediaBody := api(t, h, "plugins/invoke", object{
			"plugin":    "fs_writer",
			"revision":  rev,
			"hook":      "run",
			"action":    "probe_media",
			"directory": []string{},
			"paths":     [][]string{{"pic.png"}},
			"versions":  []string{vers["pic.png"]},
		}, 200)
		var mediaResp struct {
			Result struct{ Text string } `json:"result"`
		}
		if err := json.Unmarshal(mediaBody, &mediaResp); err != nil {
			t.Fatal(err)
		}
		var info struct {
			Format  string `json:"format"`
			Streams []struct {
				CodecType string `json:"codec_type"`
				CodecName string `json:"codec_name"`
				Width     int    `json:"width"`
				Height    int    `json:"height"`
			} `json:"streams"`
		}
		if err := json.Unmarshal([]byte(mediaResp.Result.Text), &info); err != nil {
			t.Fatal(err)
		}
		if info.Format == "" || len(info.Streams) == 0 || info.Streams[0].Width != 24 || info.Streams[0].Height != 16 {
			t.Fatalf("unexpected mediaInfo: %+v", info)
		}
	}
}

func TestPluginSearchEndpointEndToEnd(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	if err := os.MkdirAll(filepath.Join(l.root.Name(), "userb"), 0o750); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, l)
	// Configure account 'b' as a non-admin user scoped to "userb".
	if _, err := db.Exec(
		`INSERT INTO files_identity(username,policy,security) VALUES('b','{"user":"b","admin":false,"root":["userb"],"grants":["read"]}','{}') ON CONFLICT(username) DO UPDATE SET policy=excluded.policy`,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'b',9999999999)", tokenHash("userb-session")); err != nil {
		t.Fatal(err)
	}

	// Plugin 1: enabled search plugin reading from store.
	code1 := `
export function run(ctx) {
	ctx.store.set("bookmark", { title: "Design Spec", path: ["docs", "spec.md"] });
	return { text: "saved" };
}
export function onSearch(ctx) {
	const bm = ctx.store.get("bookmark");
	if (!bm) return { hits: [] };
	if (!bm.title.toLowerCase().includes(ctx.input.toLowerCase())) return { hits: [] };
	return {
		hits: [{
			title: bm.title,
			subtitle: "dir:" + ctx.directory.join("/"),
			snippet: "Matched " + ctx.input,
			icon: "book",
			path: bm.path,
			value: "bm-1"
		}]
	};
}
`
	rev1 := seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "alpha_search",
		Name:        "Alpha Search",
		Version:     "1.0.0",
		Description: "Search plugin 1",
		Permissions: []string{"store"},
		Actions:     []sdk.Action{{ID: "seed", Label: "Seed", Slots: []string{"command"}, Kind: "background"}},
		Search:      true,
	}, code1, 1)

	// Plugin 2: enabled search plugin returning 35 hits (to test 50-hit cap together with plugin 3).
	code2 := `
export function onSearch(ctx) {
	if (ctx.input === "flood") {
		const hits = [];
		for (let i = 0; i < 35; i++) {
			hits.push({ title: "Flood A " + i, icon: "search" });
		}
		return { hits };
	}
	return { hits: [{ title: "Beta Hit for " + ctx.input, icon: "tag", value: "beta" }] };
}
`
	seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "beta_search",
		Name:        "Beta Search",
		Version:     "1.0.0",
		Description: "Search plugin 2",
		Permissions: []string{},
		Search:      true,
	}, code2, 1)

	// Plugin 3: enabled search plugin returning 30 hits on "flood".
	code3 := `
export function onSearch(ctx) {
	if (ctx.input !== "flood") return { hits: [] };
	const hits = [];
	for (let i = 0; i < 30; i++) {
		hits.push({ title: "Flood B " + i, icon: "file" });
	}
	return { hits };
}
`
	seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "gamma_search",
		Name:        "Gamma Search",
		Version:     "1.0.0",
		Description: "Search plugin 3",
		Permissions: []string{},
		Search:      true,
	}, code3, 1)

	// Plugin 4: disabled search plugin must be skipped.
	code4 := `export function onSearch(ctx) { return { hits: [{ title: "DISABLED_SHOULD_NOT_APPEAR" }] }; }`
	seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "disabled_search",
		Name:        "Disabled Search",
		Version:     "1.0.0",
		Description: "Disabled",
		Permissions: []string{},
		Search:      true,
	}, code4, 0)

	h := sessionHandler(t, app)

	// Seed bookmark via alpha_search run hook.
	api(t, h, "plugins/invoke", object{
		"plugin":    "alpha_search",
		"revision":  rev1,
		"hook":      "run",
		"action":    "seed",
		"directory": []string{},
		"paths":     [][]string{},
	}, 200)

	// 1. Admin searches "design" in directory ["work"].
	raw := api(t, h, "plugins/search", object{
		"query":     "design",
		"directory": []string{"work"},
	}, 200)
	var hits []pluginSearchHit
	if err := json.Unmarshal(raw, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits (alpha + beta), got %d: %+v", len(hits), hits)
	}
	if hits[0].Plugin != "alpha_search" || hits[0].PluginName != "Alpha Search" || hits[0].Title != "Design Spec" || hits[0].Subtitle != "dir:work" || len(hits[0].Path) != 2 {
		t.Fatalf("unexpected alpha hit: %+v", hits[0])
	}
	if hits[1].Plugin != "beta_search" || hits[1].Title != "Beta Hit for design" {
		t.Fatalf("unexpected beta hit: %+v", hits[1])
	}

	// 2. Empty/whitespace query returns empty array.
	emptyRaw := api(t, h, "plugins/search", object{"query": "   "}, 200)
	if strings.TrimSpace(string(emptyRaw)) != "[]" {
		t.Fatalf("expected [] for empty query, got %s", string(emptyRaw))
	}

	// 3. Invalid directory returns 400.
	api(t, h, "plugins/search", object{"query": "design", "directory": []string{".."}}, 400)
	api(t, h, "plugins/search", object{"query": "design", "directory": []string{".files-bad"}}, 400)

	// 4. Total hits capped at 50 across multiple plugins.
	floodRaw := api(t, h, "plugins/search", object{"query": "flood"}, 200)
	var floodHits []pluginSearchHit
	if err := json.Unmarshal(floodRaw, &floodHits); err != nil {
		t.Fatal(err)
	}
	if len(floodHits) != 50 {
		t.Fatalf("expected total hits capped at 50, got %d", len(floodHits))
	}

	// 5. Non-admin gets empty [] with HTTP 200 cleanly (no 403 error).
	req := httptest.NewRequest("POST", "/api/plugins/search", bytes.NewReader([]byte(`{"query":"design"}`)))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "files_session", Value: "userb-session"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("expected non-admin /api/plugins/search to return 200 [], got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Direct invoke of onSearch hook also works when search:true.
	directRaw := api(t, h, "plugins/invoke", object{
		"plugin":    "alpha_search",
		"revision":  rev1,
		"hook":      "onSearch",
		"directory": []string{},
		"paths":     [][]string{},
		"input":     "Spec",
	}, 200)
	if !strings.Contains(string(directRaw), "Design Spec") {
		t.Fatalf("expected direct onSearch invoke to return hit, got %s", string(directRaw))
	}
}
