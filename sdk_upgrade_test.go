package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestWorkspaceLocationIconsPreference(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)

	// Valid locationIcons must save cleanly without breaking subsequent saves.
	api(t, h, "workspace/save", object{
		"view":      "list",
		"sort":      "name",
		"favorites": [][]string{},
		"locationIcons": map[string]string{
			"smb:loc-1":             "server",
			"veracrypt:HDD/vault.hc": "shield-check",
		},
	}, 200)

	raw := api(t, h, "workspace/preferences", object{}, 200)
	var prefs preferences
	if err := json.Unmarshal(raw, &prefs); err != nil {
		t.Fatal(err)
	}
	if prefs.LocationIcons["smb:loc-1"] != "server" || prefs.LocationIcons["veracrypt:HDD/vault.hc"] != "shield-check" {
		t.Fatalf("unexpected locationIcons: %+v", prefs.LocationIcons)
	}

	// Invalid icon names must be rejected.
	api(t, h, "workspace/save", object{
		"view":          "list",
		"sort":          "name",
		"favorites":     [][]string{},
		"locationIcons": map[string]string{"smb:loc-1": "../evil"},
	}, 400)
}

func TestPluginHTTPFileUploadAndInteractiveEnqueue(t *testing.T) {
	db, _ := newTestDB(t)
	l := testLocal(t)
	dir := l.root.Name()

	payload := "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	if err := os.WriteFile(filepath.Join(dir, "book.epub"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotRawSlice string
	var gotMultipartParts []string
	var gotMultipartFile string
	var gotMultipartFilename string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "csrf", Value: "tok999", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/put-slice":
			if r.Method != "PUT" || r.ContentLength != 10 {
				http.Error(w, "bad length", 400)
				return
			}
			b, _ := io.ReadAll(r.Body)
			gotRawSlice = string(b)
			w.Header().Set("ETag", `"part-1"`)
			w.WriteHeader(200)
		case "/multipart":
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			for {
				part, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				b, _ := io.ReadAll(part)
				gotMultipartParts = append(gotMultipartParts, part.FormName()+":"+string(b))
				if part.FormName() == "file" {
					gotMultipartFile = string(b)
					gotMultipartFilename = part.FileName()
				}
				part.Close()
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"uploaded":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()

	pluginCode := `
export function run(ctx) {
	if (!ctx.input) {
		return ctx.ui.detail({
			title: "Confirm Upload",
			actions: [{ label: "Start", value: "confirm:ok", primary: true }],
		});
	}
	if (ctx.input === "confirm:ok") {
		return ctx.jobs.enqueue("do-upload:" + ctx.items[0].name, "Upload " + ctx.items[0].name);
	}
	if (ctx.input.startsWith("do-upload:")) {
		ctx.jobs.report(10, "logging in");
		const login = ctx.http.fetch("` + mock.URL + `/login", { method: "POST" });
		if (!login.ok || !Array.isArray(login.setCookies) || login.setCookies.length !== 2) {
			throw Error("missing setCookies");
		}
		ctx.jobs.report(40, "putting slice");
		const put = ctx.http.fetch("` + mock.URL + `/put-slice", {
			method: "PUT",
			fileIndex: 0,
			fileOffset: 5,
			fileLength: 10,
		});
		if (!put.ok || put.headers.etag !== '"part-1"') {
			throw Error("put failed");
		}
		ctx.jobs.report(75, "multipart upload");
		const mp = ctx.http.fetch("` + mock.URL + `/multipart", {
			method: "POST",
			fileIndex: 0,
			multipart: {
				fileField: "file",
				fileName: "renamed.epub",
				fields: [
					{ name: "metadata", value: "{\"title\":\"demo\"}", contentType: "application/json" }
				],
				afterFields: [
					{ name: "tail", value: "done" }
				],
			},
		});
		if (!mp.ok) throw Error("multipart failed");
		ctx.jobs.report(100, "done");
		return ctx.ui.detail({
			title: "Uploaded",
			body: JSON.stringify({ cookies: login.setCookies.length, etag: put.headers.etag, mp: mp.text }),
		});
	}
	return ctx.ui.detail({ title: "Unexpected" });
}
export function page(ctx) {
	return ctx.ui.detail({
		title: "Page",
		body: "input=" + ctx.input + "|browse=" + ctx.browse.join("/"),
	});
}
`
	rev := seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID:          "uploader_ext",
		Name:        "Uploader",
		Version:     "1.0.0",
		Description: "Tests http file upload, interactive enqueue, and interactive page",
		Permissions: []string{"network"},
		Page:        "Uploader Page",
		Actions: []sdk.Action{
			{ID: "upload", Label: "Upload", Slots: []string{"menu"}, Kind: "file"},
		},
	}, pluginCode, 1)

	app := testServer(t, db, l)
	h := sessionHandler(t, app)

	// Step 1: interactive foreground confirm step.
	step1 := api(t, h, "plugins/invoke", object{
		"plugin":    "uploader_ext",
		"revision":  rev,
		"hook":      "run",
		"action":    "upload",
		"directory": []string{},
		"paths":     [][]string{{"book.epub"}},
		"input":     "",
	}, 200)
	if !strings.Contains(string(step1), "Confirm Upload") {
		t.Fatalf("unexpected step1: %s", step1)
	}

	// Step 2: submit confirm:ok -> plugin calls ctx.jobs.enqueue -> returns job ID.
	step2 := api(t, h, "plugins/invoke", object{
		"plugin":    "uploader_ext",
		"revision":  rev,
		"hook":      "run",
		"action":    "upload",
		"directory": []string{},
		"paths":     [][]string{{"book.epub"}},
		"input":     "confirm:ok",
	}, 200)
	var enqResp struct {
		Job string `json:"job"`
	}
	if err := json.Unmarshal(step2, &enqResp); err != nil || enqResp.Job == "" {
		t.Fatalf("expected enqueued job ID, got %s", step2)
	}

	// Wait for background job completion.
	deadline := time.Now().Add(10 * time.Second)
	var finalStatus string
	for time.Now().Before(deadline) {
		raw := api(t, h, "jobs/list", object{}, 200)
		var jobs []job
		if err := json.Unmarshal(raw, &jobs); err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			if j.ID == enqResp.Job {
				finalStatus = j.Status
				break
			}
		}
		if finalStatus == "done" || finalStatus == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if finalStatus != "done" {
		t.Fatalf("expected job status=done, got %q", finalStatus)
	}
	if gotRawSlice != payload[5:15] {
		t.Fatalf("raw slice mismatch: got %q want %q", gotRawSlice, payload[5:15])
	}
	if gotMultipartFilename != "renamed.epub" || gotMultipartFile != payload {
		t.Fatalf("multipart file mismatch: name=%q data=%q", gotMultipartFilename, gotMultipartFile)
	}
	wantParts := []string{`metadata:{"title":"demo"}`, "file:" + payload, "tail:done"}
	if strings.Join(gotMultipartParts, "|") != strings.Join(wantParts, "|") {
		t.Fatalf("multipart part order mismatch: got %v want %v", gotMultipartParts, wantParts)
	}

	// Interactive page hook with input + browse.
	pageRaw := api(t, h, "plugins/invoke", object{
		"plugin":    "uploader_ext",
		"revision":  rev,
		"hook":      "page",
		"directory": []string{},
		"paths":     [][]string{},
		"input":     "pause:hash1",
		"browse":    []string{"sub"},
	}, 200)
	if !strings.Contains(string(pageRaw), "input=pause:hash1|browse=sub") {
		t.Fatalf("unexpected interactive page response: %s", pageRaw)
	}
}

func TestVerifyExternalPluginRepo(t *testing.T) {
	repo := strings.TrimSpace(os.Getenv("FILES_VERIFY_PLUGIN_REPO"))
	if repo == "" {
		t.Skip("set FILES_VERIFY_PLUGIN_REPO to verify an external Raycast-style plugin repo")
	}
	t.Setenv("FILES_PLUGIN_DEV", repo)
	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)

	catRaw := api(t, h, "plugins/catalog", object{"source": plugins.LocalDev}, 200)
	var cat struct {
		Packages []struct {
			ID       string `json:"id"`
			Version  string `json:"version"`
			Revision string `json:"revision"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(catRaw, &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Packages) == 0 {
		t.Fatalf("no packages discovered from %s: %s", repo, catRaw)
	}
	for _, pkg := range cat.Packages {
		t.Logf("installing & compiling %s@%s", pkg.ID, pkg.Version)
		api(t, h, "plugins/install", object{
			"source":   plugins.LocalDev,
			"id":       pkg.ID,
			"revision": pkg.Revision,
		}, 200)
	}
}
