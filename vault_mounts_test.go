package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
)

func TestVeraCryptEndToEndLifecycle(t *testing.T) {
	db, _ := newTestDB(t)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	// 1. Create a 4 MiB VeraCrypt volume via provider API (auto-mounts!).
	raw := api(t, h, "providers/veracrypt/create", object{
		"revision": rev,
		"path":     []string{"secret.hc"},
		"size":     4 << 20,
		"label":    "私密卷",
		"secrets":  map[string]string{"password": "vault-pw-123"},
		"remember": true,
	}, 200)
	var created struct {
		Location plugins.Location `json:"location"`
		Entries  []plugins.Entry  `json:"entries"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.Location.ID == "" || !created.Location.Mounted || created.Location.SavedSecret {
		t.Fatalf("unexpected create response (must be mounted and never savedSecret): %s", raw)
	}
	locID := created.Location.ID
	if locs, err := app.apps.Data("a", "veracrypt", rev).Locations(t.Context()); err != nil || len(locs) != 0 {
		t.Fatalf("veracrypt must never persist locations or secrets to DB, got %+v (err=%v)", locs, err)
	}

	// 2. Verify session exposes veracrypt as writable provider with mounted location.
	sess := string(api(t, h, "session", object{}, 200))
	if !strings.Contains(sess, `"mounted":true`) || !strings.Contains(sess, `"writable":true`) {
		t.Fatalf("session missing mounted writable vault: %s", sess)
	}

	// 3. Mkdir, text-save, text-read, binary upload, move, import out, media stream.
	api(t, h, "providers/veracrypt/mkdir", object{"id": locID, "revision": rev, "path": []string{"笔记"}}, 200)
	api(t, h, "providers/veracrypt/text-save", object{
		"id": locID, "revision": rev,
		"path": []string{"笔记", "diary.md"}, "text": "hello encrypted world", "overwrite": false,
	}, 200)
	readResp := string(api(t, h, "providers/veracrypt/text-read", object{
		"id": locID, "revision": rev, "path": []string{"笔记", "diary.md"},
	}, 200))
	if !strings.Contains(readResp, "hello encrypted world") {
		t.Fatalf("unexpected text-read: %s", readResp)
	}

	// Binary upload directly into vault (no plaintext on host disk).
	upReq := httptest.NewRequest("POST", "/api/providers/veracrypt/upload?location="+locID+"&dir="+url.QueryEscape("笔记")+"&name=clip.txt", strings.NewReader("streamed-upload-bytes"))
	upReq.Header.Set("Content-Type", "application/octet-stream")
	upReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	upReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != 200 {
		t.Fatalf("upload failed: %d %s", upRec.Code, upRec.Body.String())
	}

	// Rename inside vault
	api(t, h, "providers/veracrypt/move", object{
		"id": locID, "revision": rev,
		"path": []string{"笔记", "clip.txt"}, "destination": []string{"笔记", "renamed.txt"},
	}, 200)

	// Media download/range stream directly from mounted vault
	dlReq := httptest.NewRequest("GET", "/api/media/download?provider=veracrypt&location="+locID+"&path="+url.QueryEscape(`["笔记","renamed.txt"]`), nil)
	dlReq.Header.Set("Range", "bytes=0-7")
	dlReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != 206 || dlRec.Body.String() != "streamed" {
		t.Fatalf("vault media range failed: %d %q", dlRec.Code, dlRec.Body.String())
	}

	// Copy out (import) to local files
	api(t, h, "providers/veracrypt/import", object{
		"id": locID, "revision": rev,
		"path": []string{"笔记", "renamed.txt"}, "destination": []string{},
	}, 200)

	// Delete file inside vault while mounted
	api(t, h, "providers/veracrypt/delete", object{"id": locID, "revision": rev, "path": []string{"笔记", "renamed.txt"}}, 200)

	// Unmount: must vanish from session locations and refuse auto-remount (409).
	api(t, h, "providers/veracrypt/unmount", object{"id": locID, "revision": rev}, 200)
	if app.vaults.IsMounted("a", locID) {
		t.Fatal("vault still mounted after unmount")
	}
	sessAfter := string(api(t, h, "session", object{}, 200))
	if strings.Contains(sessAfter, locID) || strings.Contains(sessAfter, "私密卷") {
		t.Fatalf("unmounted vault must disappear from sidebar session: %s", sessAfter)
	}
	api(t, h, "providers/veracrypt/list", object{"id": locID, "revision": rev, "path": []string{"笔记"}}, 409)

	// Explicit reconnect with password works and sees diary.md (and deleted renamed.txt stays deleted).
	reconn := api(t, h, "providers/veracrypt/connect", object{
		"revision": rev,
		"profile":  map[string]string{"path": "secret.hc"},
		"secrets":  map[string]string{"password": "vault-pw-123"},
		"remember": true,
	}, 200)
	var reconnected struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(reconn, &reconnected); err != nil || !reconnected.Location.Mounted || reconnected.Location.SavedSecret {
		t.Fatalf("unexpected reconnect response: %s", reconn)
	}
	listResp := string(api(t, h, "providers/veracrypt/list", object{"id": reconnected.Location.ID, "revision": rev, "path": []string{"笔记"}}, 200))
	if strings.Contains(listResp, "renamed.txt") || !strings.Contains(listResp, "diary.md") {
		t.Fatalf("reconnect list mismatch: %s", listResp)
	}
}

func TestVeraCryptExtensionlessContainer(t *testing.T) {
	db, _ := newTestDB(t)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	l := testLocal(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	// Create an extensionless VeraCrypt volume named "small" (no .hc forced!).
	raw := api(t, h, "providers/veracrypt/create", object{
		"revision": rev,
		"path":     []string{"small"},
		"size":     4 << 20,
		"secrets":  map[string]string{"password": "pw-extensionless"},
		"remember": true,
	}, 200)
	var created struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.Location.ID == "" || created.Location.Label != "small" {
		t.Fatalf("unexpected extensionless create: %s", raw)
	}
	// Verify file on disk is literally "small" (not "small.hc").
	if _, err := l.root.Stat("small"); err != nil {
		t.Fatalf("expected extensionless container file 'small' on disk: %v", err)
	}
	// Unmount and reconnect by path "small".
	api(t, h, "providers/veracrypt/unmount", object{"id": created.Location.ID, "revision": rev}, 200)
	connRaw := api(t, h, "providers/veracrypt/connect", object{
		"revision": rev,
		"profile":  map[string]string{"path": "small"},
		"secrets":  map[string]string{"password": "pw-extensionless"},
		"remember": true,
	}, 200)
	if !strings.Contains(string(connRaw), `"mounted":true`) {
		t.Fatalf("expected extensionless connect to succeed: %s", connRaw)
	}
}

func TestVeraCryptPIMKeyfilesSerpentCascade(t *testing.T) {
	db, _ := newTestDB(t)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	l := testLocal(t)
	// Create a local keyfile inside the user's file tree.
	if err := l.root.Mkdir("keys", 0o700); err != nil {
		t.Fatal(err)
	}
	kf, err := l.root.Create("keys/secret.key")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = kf.Write([]byte("super-random-keyfile-entropy-0123456789"))
	kf.Close()

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	// 1. Keyfile-only (empty password!) + PIM=2 + Serpent + BLAKE2s container.
	raw := api(t, h, "providers/veracrypt/create", object{
		"revision": rev,
		"path":     []string{"serpent-kf"},
		"size":     4 << 20,
		"cipher":   "serpent",
		"hash":     "blake2s",
		"pim":      2,
		"profile":  map[string]string{"keyfiles": `["keys/secret.key"]`},
		"secrets":  map[string]string{},
		"remember": true,
	}, 200)
	var created struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.Location.ID == "" {
		t.Fatalf("unexpected create response: %s", raw)
	}
	locID := created.Location.ID

	// Save a markdown note inside the Serpent+BLAKE2s+PIM+Keyfile volume.
	api(t, h, "providers/veracrypt/text-save", object{
		"id": locID, "revision": rev, "path": []string{"diary.md"}, "text": "# Hello\n**Serpent + Keyfile + PIM**", "overwrite": true,
	}, 200)

	// Unmount: list must fail with 409 (no auto-remount).
	api(t, h, "providers/veracrypt/unmount", object{"id": locID, "revision": rev}, 200)
	api(t, h, "providers/veracrypt/list", object{"id": locID, "revision": rev}, 409)

	// Reconnect explicitly with keyfile + PIM=2 + hash=blake2s.
	reconnKF := api(t, h, "providers/veracrypt/connect", object{
		"revision": rev,
		"profile":  map[string]string{"path": "serpent-kf", "pim": "2", "hash": "blake2s", "keyfiles": `["keys/secret.key"]`},
		"secrets":  map[string]string{},
	}, 200)
	var kfMount struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(reconnKF, &kfMount); err != nil || !kfMount.Location.Mounted || kfMount.Location.SavedSecret {
		t.Fatalf("unexpected keyfile reconnect: %s", reconnKF)
	}
	listResp := string(api(t, h, "providers/veracrypt/list", object{"id": kfMount.Location.ID, "revision": rev}, 200))
	if !strings.Contains(listResp, "diary.md") {
		t.Fatalf("expected diary.md after explicit reconnect with keyfile+PIM: %s", listResp)
	}

	// Verify stat reports cipher=serpent, hash=blake2s, pim=2.
	statResp := string(api(t, h, "providers/veracrypt/stat", object{"id": kfMount.Location.ID, "revision": rev}, 200))
	if !strings.Contains(statResp, `"cipher":"serpent"`) || !strings.Contains(statResp, `"hash":"blake2s"`) || !strings.Contains(statResp, `"pim":2`) {
		t.Fatalf("unexpected stat: %s", statResp)
	}

	// 2. Uploaded temporary keyfile + AES-Twofish-Serpent cascade + read-only mount.
	uploadedKF := base64.StdEncoding.EncodeToString([]byte("ephemeral-upload-keyfile-bytes"))
	raw2 := api(t, h, "providers/veracrypt/create", object{
		"revision":    rev,
		"path":        []string{"cascade.hc"},
		"size":        4 << 20,
		"cipher":      "aes-twofish-serpent",
		"hash":        "sha256",
		"pim":         1,
		"secrets":     map[string]string{"password": "pw-cascade"},
		"keyfileData": []string{uploadedKF},
	}, 200)
	var created2 struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(raw2, &created2); err != nil || created2.Location.ID == "" {
		t.Fatalf("unexpected cascade create: %s", raw2)
	}
	api(t, h, "providers/veracrypt/unmount", object{"id": created2.Location.ID, "revision": rev}, 200)
	// Reconnect read-only with uploaded keyfile + PIM=1.
	roRaw := api(t, h, "providers/veracrypt/connect", object{
		"revision":    rev,
		"profile":     map[string]string{"path": "cascade.hc", "pim": "1", "hash": "sha256", "hidden": "false", "readOnly": "true"},
		"secrets":     map[string]string{"password": "pw-cascade"},
		"keyfileData": []string{uploadedKF},
	}, 200)
	var roMount struct {
		Location plugins.Location `json:"location"`
	}
	if err := json.Unmarshal(roRaw, &roMount); err != nil || !roMount.Location.Mounted {
		t.Fatalf("expected cascade read-only mount to succeed: %s", roRaw)
	}
	// Attempting to write to read-only mount must fail with 403.
	api(t, h, "providers/veracrypt/mkdir", object{"id": roMount.Location.ID, "revision": rev, "path": []string{"blocked"}}, 403)
}
