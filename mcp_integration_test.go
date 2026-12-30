package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/internal/trash"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpTestTransport struct {
	base http.RoundTripper
	auth string
}

func (tr mcpTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+tr.auth)
	return tr.base.RoundTrip(r)
}

func testMCPClient(t *testing.T, endpoint *httptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "files-tests", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: endpoint.URL + "/mcp",
		HTTPClient: &http.Client{Transport: mcpTestTransport{base: endpoint.Client().Transport, auth: token}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func testMCPSettings(t *testing.T, h http.Handler, settings mcpSettings) {
	t.Helper()
	postWithCookie(t, h, "admin-session", "mcp/save", settings, 200)
}

func TestMCPStreamableHTTP(t *testing.T) {
	const public = "https://files.example.test"
	const issuer = "https://login.example.test/oidc"
	const browser = "https://agent.example.test"
	t.Setenv("FILES_PUBLIC_URL", public)
	t.Setenv("FILES_OIDC_ISSUER", issuer)
	t.Setenv("FILES_ADMIN", "a")
	db, _ := newTestDB(t)
	local := testLocal(t)
	for _, dir := range []string{"docs", "private", "docs/sub"} {
		if err := local.root.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for file, data := range map[string]string{
		"docs/note.txt": "first\n中文\nlast\n", "private/note.txt": "secret",
		"docs/data.bin": "\x00\x01", "docs/large.txt": strings.Repeat("x", mcpTextLimit+10),
	} {
		if err := local.root.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"docs/link": "../private", "docs/symlink.txt": "../private/note.txt"} {
		if err := local.root.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("inside.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "archive"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := local.root.WriteFile("docs/archive.zip", archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	app := testServer(t, db, local)
	h := app.handler()
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("admin-session")); err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(h)
	t.Cleanup(endpoint.Close)

	probe := func(method, path, authorization, origin string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if authorization != "" {
			r.Header.Set("Authorization", "Bearer "+authorization)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d, want %d, body=%s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	probe("POST", "/mcp", "", "", 404)
	probe("GET", metadataPath, "", "", 404)
	initial := postWithCookie(t, h, "admin-session", "mcp/settings", object{}, 200)
	var config mcpSettingsView
	if err := json.Unmarshal(initial.Body.Bytes(), &config); err != nil || config.Enabled || config.AllowWrite || config.AllowDelete ||
		config.Endpoint != public+"/mcp" || config.AllowedRoots == nil || config.AllowedOrigins == nil {
		t.Fatalf("unsafe settings defaults: %+v (%v)", config, err)
	}
	postWithCookie(t, h, "admin-session", "mcp/save", object{"allowedRoots": []string{"../private"}}, 400)
	postWithCookie(t, h, "admin-session", "mcp/save", object{"allowedOrigins": []string{"*"}}, 400)
	postWithCookie(t, h, "admin-session", "mcp/create-token", object{"label": " ", "days": 1}, 400)
	r := httptest.NewRequest("POST", "/api/mcp/save", strings.NewReader(`{"enabled":true}`))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "files_session", Value: "admin-session"})
	wrec := httptest.NewRecorder()
	h.ServeHTTP(wrec, r)
	if wrec.Code != 403 {
		t.Fatalf("CSRF guard status = %d", wrec.Code)
	}

	config.mcpSettings = mcpSettings{Enabled: true, AllowedRoots: []string{"docs"}, AllowedOrigins: []string{browser}}
	testMCPSettings(t, h, config.mcpSettings)
	meta := probe("GET", metadataPath, "", "", 200)
	var metadata struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Methods  []string `json:"bearer_methods_supported"`
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &metadata); err != nil || metadata.Resource != public+"/mcp" ||
		!slices.Equal(metadata.Servers, []string{issuer}) || !slices.Equal(metadata.Methods, []string{"header"}) {
		t.Fatalf("bad protected resource metadata: %s", meta.Body)
	}
	probe("GET", metadataPath+"/mcp", "", "", 200)
	probe("POST", "/mcp", "", "https://evil.example.test", 403)
	unauth := probe("POST", "/mcp", "invalid", "", 401)
	if got := unauth.Header().Get("WWW-Authenticate"); got != `Bearer resource_metadata="`+public+metadataPath+`"` {
		t.Fatalf("bearer challenge: %q", got)
	}
	if _, err := db.Exec("INSERT INTO files_api_tokens VALUES('api-id','a',$1,'ordinary API',9999999999)", tokenHash("ordinary-api")); err != nil {
		t.Fatal(err)
	}
	probe("POST", "/mcp", "ordinary-api", "", 401)
	postWithCookie(t, h, "", "mcp/settings", object{}, 401)
	created := postWithCookie(t, h, "admin-session", "mcp/create-token", object{"label": "Go client", "days": 1}, 201)
	var credential struct{ ID, Token string }
	if err := json.Unmarshal(created.Body.Bytes(), &credential); err != nil || credential.ID == "" || !strings.HasPrefix(credential.Token, "files_mcp_") {
		t.Fatal("invalid token creation response")
	}
	list := postWithCookie(t, h, "admin-session", "mcp/tokens", object{}, 200)
	if strings.Contains(list.Body.String(), credential.Token) || !strings.Contains(list.Body.String(), credential.ID) {
		t.Fatal("token list does not conceal the secret")
	}
	var stored string
	if err := db.QueryRow("SELECT digest FROM files_mcp_tokens WHERE id=$1", credential.ID).Scan(&stored); err != nil ||
		stored != tokenHash(credential.Token) {
		t.Fatal("token not stored as a digest")
	}
	api := httptest.NewRequest("POST", "/api/session", strings.NewReader("{}"))
	api.Header.Set("Content-Type", "application/json")
	api.Header.Set("X-Requested-With", "XMLHttpRequest")
	api.Header.Set("Authorization", "Bearer "+credential.Token)
	wrec = httptest.NewRecorder()
	h.ServeHTTP(wrec, api)
	if wrec.Code != 401 {
		t.Fatalf("MCP token accepted on normal API: %d", wrec.Code)
	}
	for _, origin := range []string{browser, public} {
		headers := probe("POST", "/mcp", credential.Token, origin, 200).Header()
		if headers.Get("Mcp-Session-Id") != "" || headers.Get("Access-Control-Allow-Origin") != origin {
			t.Fatal("unexpected session or CORS headers")
		}
	}
	probe("POST", "/mcp", credential.Token, "null", 403)
	probe("GET", "/mcp", credential.Token, "", 405)

	session := testMCPClient(t, endpoint, credential.Token)
	checkTools := func(want []string) {
		t.Helper()
		tools, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tools.Tools {
			names = append(names, tool.Name)
			if tool.OutputSchema == nil || tool.InputSchema == nil || tool.Annotations == nil ||
				tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint ||
				tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint != (tool.Name == "trash_file") {
				t.Fatalf("invalid tool metadata for %s: %+v", tool.Name, tool.Annotations)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Fatalf("tools = %v, want %v", names, want)
		}
	}
	checkTools([]string{"list_directory", "read_file", "search_files", "stat_file"})
	config.AllowWrite = true
	testMCPSettings(t, h, config.mcpSettings)
	checkTools([]string{"list_directory", "mkdir", "move_file", "read_file", "rename_file", "search_files", "stat_file", "write_file"})
	config.AllowDelete = true
	testMCPSettings(t, h, config.mcpSettings)
	checkTools([]string{"list_directory", "mkdir", "move_file", "read_file", "rename_file", "search_files", "stat_file", "trash_file", "write_file"})

	call := func(name string, args object, wantError bool, out any) {
		t.Helper()
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError != wantError {
			t.Fatalf("%s: isError=%v, result=%+v", name, res.IsError, res)
		}
		if wantError {
			return
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil || string(raw) == "null" || len(res.Content) == 0 {
			t.Fatalf("%s: missing structured response or summary", name)
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s: invalid structured response: %v", name, err)
			}
		}
	}
	var directory mcpDirectory
	call("list_directory", object{"path": "docs", "limit": 2, "offset": 1, "sort": "-name"}, false, &directory)
	if len(directory.Entries) != 2 || directory.Total != 5 || directory.Entries[0].Name != "note.txt" {
		t.Fatalf("bad directory pagination: %+v", directory)
	}
	call("list_directory", object{"path": ""}, true, nil)
	for _, path := range []string{"private/note.txt", "docs/../private/note.txt", "docs/link/note.txt", "docs/symlink.txt", "docs/data.bin"} {
		call("read_file", object{"path": path}, true, nil)
	}
	call("search_files", object{"query": "note", "path": "private"}, true, nil)
	var search mcpSearchOutput
	call("search_files", object{"query": "note ext:txt"}, false, &search)
	if len(search.Hits) != 1 || !slices.Equal(search.Hits[0].Path, []string{"docs", "note.txt"}) {
		t.Fatalf("search escaped scope or missed hit: %+v", search)
	}
	call("search_files", object{"query": "last type:file", "path": "docs", "content": true}, false, &search)
	if len(search.Hits) != 1 || !strings.Contains(search.Hits[0].Snippet, "last") {
		t.Fatalf("content search failed: %+v", search)
	}

	var contents mcpText
	call("read_file", object{"path": "docs/note.txt", "startLine": 2, "endLine": 2}, false, &contents)
	if contents.Text != "中文\n" {
		t.Fatalf("wrong line content: %+v", contents)
	}
	call("read_file", object{"path": "docs/note.txt", "offset": 6, "maxBytes": 4}, false, &contents)
	if contents.Text != "中" || contents.NextOffset == nil || *contents.NextOffset != 9 {
		t.Fatalf("broken UTF-8 byte pagination: %+v", contents)
	}
	call("read_file", object{"path": "docs/note.txt", "offset": 7}, true, nil)
	call("read_file", object{"path": "docs/large.txt"}, false, &contents)
	if len(contents.Text) != mcpTextLimit || !contents.Truncated {
		t.Fatalf("text limit: len=%d truncated=%v", len(contents.Text), contents.Truncated)
	}
	var stat mcpStat
	call("stat_file", object{"path": "docs/note.txt", "sha256": true}, false, &stat)
	if stat.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("first\n中文\nlast\n"))) || stat.Entry.Extension != "txt" {
		t.Fatalf("wrong stat data: %+v", stat)
	}
	call("stat_file", object{"path": "docs/archive.zip"}, false, &stat)
	if len(stat.Archive) != 1 || stat.Archive[0].Name != "inside.txt" {
		t.Fatalf("wrong archive preview: %+v", stat)
	}

	templates, err := session.ListResourceTemplates(t.Context(), nil)
	if err != nil || !slices.ContainsFunc(templates.ResourceTemplates, func(t *mcp.ResourceTemplate) bool { return t.URITemplate == "files:///{path}" }) {
		t.Fatalf("resource template missing: %v", err)
	}
	for uri, want := range map[string]string{"files:///docs/note.txt": "first\n中文\nlast\n", "files:///docs%2Fnote.txt": "first\n中文\nlast\n", "files:///docs": `"entries"`} {
		res, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if err != nil || len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, want) {
			t.Fatalf("resource %s: %+v %v", uri, res, err)
		}
	}
	for _, uri := range []string{"files:///private/note.txt", "files:///docs/%2e%2e/private/note.txt", "files:///docs%2F..%2Fprivate%2Fnote.txt", "files:///docs/link/note.txt"} {
		if _, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Fatalf("resource escaped scope: %s", uri)
		}
	}

	call("mkdir", object{"path": "docs/dest"}, false, nil)
	call("mkdir", object{"path": "private/dest"}, true, nil)
	call("write_file", object{"path": "docs/new.txt", "text": "audit-secret-text"}, false, nil)
	call("write_file", object{"path": "docs/new.txt", "text": "clobber"}, true, nil)
	call("write_file", object{"path": "docs/symlink.txt", "text": "clobber", "overwrite": true}, true, nil)
	call("write_file", object{"path": "docs/new.txt", "text": "replacement", "overwrite": true}, false, nil)
	call("rename_file", object{"path": "docs/new.txt", "name": "note.txt"}, true, nil)
	call("rename_file", object{"path": "docs/new.txt", "name": "renamed.txt"}, false, nil)
	call("move_file", object{"path": "docs/renamed.txt", "destination": "private/no.txt"}, true, nil)
	call("move_file", object{"path": "docs/renamed.txt", "destination": "docs/dest/moved.txt"}, false, nil)
	call("search_files", object{"query": "moved"}, false, &search)
	if len(search.Hits) != 1 || !slices.Equal(search.Hits[0].Path, []string{"docs", "dest", "moved.txt"}) {
		t.Fatalf("search index was not notified: %+v", search)
	}
	call("trash_file", object{"path": "docs/dest/moved.txt"}, false, nil)
	if _, err := local.root.Stat("docs/dest/moved.txt"); !os.IsNotExist(err) {
		t.Fatalf("file was not removed from its original path: %v", err)
	}
	trashed, err := trash.List(t.Context(), local.root)
	if err != nil || len(trashed) != 1 || !slices.Equal(trashed[0].Path, []string{"docs", "dest", "moved.txt"}) {
		t.Fatalf("trash contents: %+v (%v)", trashed, err)
	}
	rows, err := db.Query("SELECT action FROM files_activity WHERE username='a' AND action LIKE 'MCP %'")
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(actions, "\n")
	if strings.Contains(log, "audit-secret-text") || strings.Contains(log, credential.Token) ||
		!strings.Contains(log, `MCP trash_file path="docs/dest/moved.txt" destination="" result=success`) ||
		!strings.Contains(log, `MCP read_file path="private/note.txt" destination="" result=error`) {
		t.Fatalf("unexpected audit events: %s", log)
	}
	postWithCookie(t, h, "admin-session", "mcp/revoke-token", object{"id": credential.ID}, 200)
	probe("POST", "/mcp", credential.Token, "", 401)

	var expiry int64
	expiring := postWithCookie(t, h, "admin-session", "mcp/create-token", object{"label": "expiring", "days": 1}, 201)
	if err := json.Unmarshal(expiring.Body.Bytes(), &credential); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT expires FROM files_mcp_tokens WHERE id=$1", credential.ID).Scan(&expiry); err != nil || expiry <= time.Now().Unix() {
		t.Fatalf("token expiry not persisted: %v", err)
	}
	if _, err := db.Exec("UPDATE files_mcp_tokens SET expires=1 WHERE id=$1", credential.ID); err != nil {
		t.Fatal(err)
	}
	probe("POST", "/mcp", credential.Token, "", 401)
	config.Enabled = false
	testMCPSettings(t, h, config.mcpSettings)
	probe("POST", "/mcp", credential.Token, "", 404)
	probe("GET", metadataPath, "", "", 404)
}

func TestMCPPDFRead(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext unavailable")
	}
	t.Setenv("FILES_ADMIN", "a")
	db, _ := newTestDB(t)
	local := testLocal(t)
	stream := "BT /F1 18 Tf 30 180 Td (Hello MCP PDF) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 250 250] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, value := range objects {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, value)
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Root 1 0 R /Size %d >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	if err := local.root.WriteFile("test.pdf", pdf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	app := testServer(t, db, local)
	h := app.handler()
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999)", tokenHash("admin-session")); err != nil {
		t.Fatal(err)
	}
	testMCPSettings(t, h, mcpSettings{Enabled: true})
	_, raw, err := app.auth.CreateMCPToken(t.Context(), "a", "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(h)
	t.Cleanup(endpoint.Close)
	session := testMCPClient(t, endpoint, raw)
	root, err := session.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "files:///"})
	if err != nil || len(root.Contents) != 1 || !strings.Contains(root.Contents[0].Text, "test.pdf") {
		t.Fatalf("read root directory resource: %+v %v", root, err)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_file", Arguments: object{"path": "test.pdf"}})
	if err != nil || res.IsError || !strings.Contains(fmt.Sprint(res.StructuredContent), "Hello MCP PDF") {
		t.Fatalf("read PDF: %+v %v", res, err)
	}
}

func TestMCPAccountACL(t *testing.T) {
	t.Setenv("FILES_ADMIN", "a")
	db, _ := newTestDB(t)
	local := testLocal(t)
	for _, dir := range []string{"Team", "Team/Shared", "Team/Shared/Hidden"} {
		if err := local.root.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"Team/Shared/readable.txt", "Team/Shared/metadata-only.txt", "Team/Shared/Hidden/secret.txt"} {
		if err := local.root.WriteFile(path, []byte("sample text"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := testServer(t, db, local)
	h := app.handler()
	if _, err := db.Exec(`UPDATE files_identity SET policy=$1 WHERE username='b'`, `{
		"root":["Team"],
		"grants":["read","download","write","delete"],
		"rules":[{"path":["Shared","metadata-only.txt"],"deny":["download"]},{"path":["Shared","Hidden"],"deny":["read"]}]
	}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO files_sessions VALUES ($1,'a',9999999999),($2,'b',9999999999)", tokenHash("admin-session"), tokenHash("user-session")); err != nil {
		t.Fatal(err)
	}
	testMCPSettings(t, h, mcpSettings{Enabled: true, AllowWrite: true, AllowDelete: true, AllowedRoots: []string{"Team/Shared"}})
	postWithCookie(t, h, "user-session", "mcp/settings", object{}, 403)
	postWithCookie(t, h, "user-session", "mcp/create-token", object{"label": "blocked"}, 403)
	_, raw, err := app.auth.CreateMCPToken(t.Context(), "b", "test", 0)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(h)
	t.Cleanup(endpoint.Close)
	session := testMCPClient(t, endpoint, raw)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 4 {
		t.Fatalf("restricted mode advertises mutable tools: %+v %v", tools, err)
	}
	for _, check := range []struct {
		name string
		path string
		fail bool
	}{
		{"read_file", "Shared/readable.txt", false},
		{"read_file", "Shared/metadata-only.txt", true},
		{"read_file", "Shared/Hidden/secret.txt", true},
		{"read_file", "Team/Shared/readable.txt", true},
		{"stat_file", "Shared/metadata-only.txt", false},
		{"stat_file", "Shared/Hidden", true},
	} {
		out, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: check.name, Arguments: object{"path": check.path}})
		if err != nil || out.IsError != check.fail {
			t.Fatalf("%s %s: %+v %v", check.name, check.path, out, err)
		}
	}
	search, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "search_files", Arguments: object{"query": "ext:txt", "content": true},
	})
	if err != nil || search.IsError || !strings.Contains(fmt.Sprint(search.StructuredContent), "readable.txt") ||
		strings.Contains(fmt.Sprint(search.StructuredContent), "metadata-only.txt") || strings.Contains(fmt.Sprint(search.StructuredContent), "secret.txt") {
		t.Fatalf("search ignored account ACL: %+v %v", search, err)
	}
}
