package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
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

// fakeRclone creates an executable mock rclone backed by a real directory on
// disk so tests exercise every Transport method, streaming download/upload,
// writable provider API, and background job progress parsing end-to-end.
func fakeRclone(t *testing.T, remoteRoot string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "rclone-mock")
	script := `#!/usr/bin/env python3
import json, os, shutil, sys

ROOT = ` + strconvQuote(remoteRoot) + `
args = sys.argv[1:]
if not args:
    sys.exit(2)
cmd = args[0]

def strip_flags(xs):
    out = []
    i = 0
    while i < len(xs):
        a = xs[i]
        if a.startswith('--'):
            if a in ('--retries','--low-level-retries','--contimeout','--timeout','--count','--stats','--stats-log-level'):
                i += 2
            else:
                i += 1
        else:
            out.append(a)
            i += 1
    return out

def resolve(spec):
    assert spec.startswith('files:'), spec
    rel = spec[len('files:'):].lstrip('/')
    return os.path.normpath(os.path.join(ROOT, rel))

if cmd == 'obscure':
    sys.stdout.write('obscured:' + sys.stdin.read().strip())
    sys.exit(0)

pos = strip_flags(args[1:])
if cmd == 'lsjson':
    target = resolve(pos[0])
    if '--stat' in args:
        if not os.path.exists(target):
            sys.exit(3)
        st = os.stat(target)
        is_dir = os.path.isdir(target)
        json.dump({'Name': os.path.basename(target), 'IsDir': is_dir, 'Size': 0 if is_dir else st.st_size}, sys.stdout)
        sys.exit(0)
    if not os.path.isdir(target):
        sys.exit(3)
    items = []
    for name in sorted(os.listdir(target)):
        full = os.path.join(target, name)
        is_dir = os.path.isdir(full)
        items.append({'Name': name, 'IsDir': is_dir, 'Size': 0 if is_dir else os.path.getsize(full)})
    json.dump(items, sys.stdout)
    sys.exit(0)

if cmd == 'cat':
    target = resolve(pos[0])
    with open(target, 'rb') as f:
        shutil.copyfileobj(f, sys.stdout.buffer)
    sys.exit(0)

if cmd == 'rcat':
    target = resolve(pos[0])
    os.makedirs(os.path.dirname(target), exist_ok=True)
    with open(target, 'wb') as f:
        shutil.copyfileobj(sys.stdin.buffer, f)
    sys.exit(0)

if cmd == 'mkdir':
    os.makedirs(resolve(pos[0]), exist_ok=True)
    sys.exit(0)

if cmd == 'moveto':
    src, dst = resolve(pos[0]), resolve(pos[1])
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    shutil.move(src, dst)
    sys.exit(0)

if cmd == 'deletefile':
    os.remove(resolve(pos[0]))
    sys.exit(0)

if cmd == 'purge':
    shutil.rmtree(resolve(pos[0]))
    sys.exit(0)

if cmd in ('copy', 'copyto'):
    src_spec, dst_spec = pos[0], pos[1]
    src = resolve(src_spec) if src_spec.startswith('files:') else src_spec
    dst = resolve(dst_spec) if dst_spec.startswith('files:') else dst_spec
    if cmd == 'copyto':
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        shutil.copy2(src, dst)
        sz = os.path.getsize(dst)
    else:
        shutil.copytree(src, dst, dirs_exist_ok=True)
        sz = 1024
    sys.stderr.write(json.dumps({'level': 'notice', 'stats': {'bytes': sz, 'totalBytes': sz, 'speed': 1048576, 'transferring': [{'name': os.path.basename(src)}]}}) + '\n')
    sys.exit(0)

sys.exit(2)
`
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func waitForJobDone(t *testing.T, h http.Handler, jobID string) job {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		raw := api(t, h, "jobs/list", object{}, 200)
		var list []job
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		for _, j := range list {
			if j.ID == jobID && j.Status != "queued" && j.Status != "running" {
				return j
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job %s timed out", jobID)
	return job{}
}

func TestSMBWriteStreamingAndBackgroundJobs(t *testing.T) {
	remoteRoot := t.TempDir()
	shareDir := filepath.Join(remoteRoot, "Photos")
	if err := os.MkdirAll(filepath.Join(shareDir, "Trip2026"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "Trip2026", "hello.txt"), []byte("hello from nas"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "big.bin"), bytes.Repeat([]byte("A"), 256*1024), 0644); err != nil {
		t.Fatal(err)
	}

	mockBin := fakeRclone(t, remoteRoot)
	t.Setenv("RCLONE_BIN", mockBin)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))

	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	defer app.close()
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "smb")

	// Connect with empty share (lists all shares on the server)
	var conn struct {
		Location plugins.Location
		Entries  []plugins.Entry
	}
	raw := api(t, h, "providers/smb/connect", plugins.Input{
		Revision: rev,
		Label:    "飞牛",
		Profile:  plugins.Profile{"host": "127.0.0.1", "port": "445", "share": "", "user": "ctrdh", "domain": "WORKGROUP"},
		Secrets:  plugins.Profile{"password": "secret"},
	}, 200)
	if err := json.Unmarshal(raw, &conn); err != nil || !conn.Location.SavedSecret || len(conn.Entries) != 1 || conn.Entries[0].Name != "Photos" {
		t.Fatalf("unexpected connect result: %s", raw)
	}
	locID := conn.Location.ID

	// Guard: mutating directly at share-root depth 1 must be rejected
	api(t, h, "providers/smb/mkdir", plugins.Input{ID: locID, Revision: rev, Path: []string{"NewShare"}}, 400)
	api(t, h, "providers/smb/delete", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos"}}, 400)

	// Write ops inside share: mkdir, text-save, text-read, upload, rename, delete
	api(t, h, "providers/smb/mkdir", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos", "Docs"}}, 200)
	api(t, h, "providers/smb/text-save", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos", "Docs", "note.md"}, Text: "nas notes"}, 200)
	tr := api(t, h, "providers/smb/text-read", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos", "Docs", "note.md"}}, 200)
	if !strings.Contains(string(tr), "nas notes") {
		t.Fatalf("text-read mismatch: %s", tr)
	}
	// Streaming upload via POST /api/providers/smb/upload
	q := url.Values{}
	q.Set("location", locID)
	q.Set("revision", rev)
	q.Set("path", `["Photos","Docs","up.bin"]`)
	upReq := httptest.NewRequest("POST", "/api/providers/smb/upload?"+q.Encode(), strings.NewReader("streamed-upload-data"))
	upReq.Header.Set("Content-Type", "application/octet-stream")
	upReq.Header.Set("X-Requested-With", "XMLHttpRequest")
	upReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	if upRec.Code != 200 {
		t.Fatalf("upload failed: %d %s", upRec.Code, upRec.Body.String())
	}
	// Streaming download via GET /api/media/download?provider=smb
	dlReq := httptest.NewRequest("GET", "/api/media/download?provider=smb&location="+url.QueryEscape(locID)+"&path="+url.QueryEscape(`["Photos","Docs","up.bin"]`), nil)
	dlReq.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != 200 || dlRec.Body.String() != "streamed-upload-data" {
		t.Fatalf("streaming download failed: %d %q", dlRec.Code, dlRec.Body.String())
	}
	// Rename & delete
	api(t, h, "providers/smb/move", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos", "Docs", "up.bin"}, Destination: []string{"Photos", "Docs", "renamed.bin"}}, 200)
	api(t, h, "providers/smb/delete", plugins.Input{ID: locID, Revision: rev, Path: []string{"Photos", "Docs", "renamed.bin"}}, 200)
	if _, err := os.Stat(filepath.Join(shareDir, "Docs", "renamed.bin")); !os.IsNotExist(err) {
		t.Fatal("expected deleted remote file to be gone")
	}

	// Background Job 1: SMB → Local (folder + file!)
	var sub struct{ ID string }
	raw = api(t, h, "jobs/submit", object{
		"operation":   "remote-to-local",
		"provider":    "smb",
		"locationId":  locID,
		"revision":    rev,
		"paths":       [][]string{{"Photos", "Trip2026"}, {"Photos", "big.bin"}},
		"destination": []string{},
	}, 202)
	_ = json.Unmarshal(raw, &sub)
	j := waitForJobDone(t, h, sub.ID)
	if j.Status != "done" || j.Progress != 100 {
		t.Fatalf("remote-to-local job failed: %+v", j)
	}
	got, err := l.root.ReadFile("Trip2026/hello.txt")
	if err != nil || string(got) != "hello from nas" {
		t.Fatalf("copied folder file mismatch: %q %v", got, err)
	}
	gotBig, err := l.root.ReadFile("big.bin")
	if err != nil || len(gotBig) != 256*1024 {
		t.Fatalf("copied big file mismatch: len=%d err=%v", len(gotBig), err)
	}

	// Conflict check: copying again to same local destination fails cleanly without staging leftovers
	raw = api(t, h, "jobs/submit", object{
		"operation":   "remote-to-local",
		"provider":    "smb",
		"locationId":  locID,
		"revision":    rev,
		"paths":       [][]string{{"Photos", "big.bin"}},
		"destination": []string{},
	}, 202)
	_ = json.Unmarshal(raw, &sub)
	j = waitForJobDone(t, h, sub.ID)
	if j.Status != "failed" || !strings.Contains(j.Message, "同名") {
		t.Fatalf("expected conflict failure, got: %+v", j)
	}

	// Background Job 2: Local → SMB (nested local folder → remote share!)
	if err := l.Mkdir([]string{"LocalExport"}); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("LocalExport/local.txt", []byte("from local disk"), 0644); err != nil {
		t.Fatal(err)
	}
	raw = api(t, h, "jobs/submit", object{
		"operation":   "local-to-remote",
		"provider":    "smb",
		"locationId":  locID,
		"revision":    rev,
		"paths":       [][]string{{"LocalExport"}},
		"destination": []string{"Photos"},
	}, 202)
	_ = json.Unmarshal(raw, &sub)
	j = waitForJobDone(t, h, sub.ID)
	if j.Status != "done" || j.Progress != 100 {
		t.Fatalf("local-to-remote job failed: %+v", j)
	}
	pushed, err := os.ReadFile(filepath.Join(shareDir, "LocalExport", "local.txt"))
	if err != nil || string(pushed) != "from local disk" {
		t.Fatalf("local-to-remote copied file mismatch: %q %v", pushed, err)
	}

	// Cross-location plugin invocation: remote-capable plugin works on remote SMB files
	remoteScript := `export function run(ctx) { return { text: '/' + ctx.items[0].path.join('/') }; }`
	remotePkg := plugins.Package{
		Manifest: sdk.Manifest{
			ID: "remote-echo", Name: "Remote Echo", Description: "test", Version: "1.0.0",
			Actions: []sdk.Action{{
				ID: "echo", Label: "Echo", Kind: "any", Slots: []string{"menu"},
				Localities: []string{"local", "remote"},
			}},
		},
		API: 1, File: "remote-echo/index.ts", SHA256: plugins.Digest(remoteScript),
	}
	remoteDesc, _ := json.Marshal(remotePkg)
	remoteRev := remotePkg.Revision(plugins.Official)
	if _, err := db.Exec(`INSERT INTO files_extensions VALUES('a','remote-echo',$1,$2,$3,1,$4)`,
		plugins.Official, string(remoteDesc), remoteScript, remoteRev); err != nil {
		t.Fatal(err)
	}
	echoOut := api(t, h, "plugins/invoke", object{
		"plugin":      "remote-echo",
		"revision":    remoteRev,
		"hook":        "run",
		"action":      "echo",
		"provider":    "smb",
		"locationId":  locID,
		"directory":   []string{"Photos", "Trip2026"},
		"paths":       [][]string{{"Photos", "Trip2026", "hello.txt"}},
		"remoteItems": []plugins.Entry{{Name: "hello.txt", Size: 14}},
	}, 200)
	if !strings.Contains(string(echoOut), "Photos/Trip2026/hello.txt") {
		t.Fatalf("expected remote plugin invocation on remote SMB item, got %s", echoOut)
	}
	// Local-only plugin (checksum) must be denied on remote SMB location
	hashRev := seedPlugin(t, db, "checksum")
	api(t, h, "plugins/invoke", object{
		"plugin":      "checksum",
		"revision":    hashRev,
		"hook":        "run",
		"action":      "hash",
		"provider":    "smb",
		"locationId":  locID,
		"directory":   []string{"Photos", "Trip2026"},
		"paths":       [][]string{{"Photos", "Trip2026", "hello.txt"}},
		"remoteItems": []plugins.Entry{{Name: "hello.txt", Size: 14}},
	}, 403)
}

func TestVeraCryptBackgroundTransferJobs(t *testing.T) {
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	db, _ := newTestDB(t)
	l := testLocal(t)
	app := testServer(t, db, l)
	defer app.close()
	h := sessionHandler(t, app)
	rev := seedPlugin(t, db, "veracrypt")

	// Create 4 MiB VeraCrypt vault
	var created struct{ Location plugins.Location }
	raw := api(t, h, "providers/veracrypt/create", plugins.Input{
		Revision: rev,
		Path:     []string{"jobs.hc"},
		Size:     4 << 20,
		Label:    "任务保险箱",
		Secrets:  plugins.Profile{"password": "vault-job-pass"},
	}, 200)
	_ = json.Unmarshal(raw, &created)
	locID := created.Location.ID

	// Create a local nested folder and copy it into VeraCrypt via background job
	if err := l.Mkdir([]string{"SecretFolder"}); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("SecretFolder/diary.txt", []byte("top secret diary"), 0644); err != nil {
		t.Fatal(err)
	}
	var sub struct{ ID string }
	raw = api(t, h, "jobs/submit", object{
		"operation":   "local-to-remote",
		"provider":    "veracrypt",
		"locationId":  locID,
		"revision":    rev,
		"paths":       [][]string{{"SecretFolder"}},
		"destination": []string{},
	}, 202)
	_ = json.Unmarshal(raw, &sub)
	if j := waitForJobDone(t, h, sub.ID); j.Status != "done" {
		t.Fatalf("local-to-veracrypt job failed: %+v", j)
	}

	// Copy the folder back out from VeraCrypt to a different local folder via background job
	if err := l.Mkdir([]string{"Restored"}); err != nil {
		t.Fatal(err)
	}
	raw = api(t, h, "jobs/submit", object{
		"operation":   "remote-to-local",
		"provider":    "veracrypt",
		"locationId":  locID,
		"revision":    rev,
		"paths":       [][]string{{"SecretFolder"}},
		"destination": []string{"Restored"},
	}, 202)
	_ = json.Unmarshal(raw, &sub)
	if j := waitForJobDone(t, h, sub.ID); j.Status != "done" {
		t.Fatalf("veracrypt-to-local job failed: %+v", j)
	}
	got, err := l.root.ReadFile("Restored/SecretFolder/diary.txt")
	if err != nil || string(got) != "top secret diary" {
		t.Fatalf("restored vault file mismatch: %q %v", got, err)
	}
}
