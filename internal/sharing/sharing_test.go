package sharing

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/internal/identity"
	_ "github.com/mattn/go-sqlite3"
)

const origin = "https://share.example"

type fixture struct {
	t    *testing.T
	db   *sql.DB
	root string
	mux  *http.ServeMux
}

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func setup(t *testing.T) *fixture {
	root := t.TempDir()
	t.Setenv("FILES_ROOT", root)
	t.Setenv("FILES_PUBLIC_URL", origin)
	check(t, os.Mkdir(filepath.Join(root, "folder"), 0700))
	check(t, os.WriteFile(filepath.Join(root, "folder", "file"), []byte("private content"), 0600))
	db, e := sql.Open("sqlite3", ":memory:")
	check(t, e)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, e = db.Exec(`CREATE TABLE files_accounts(username TEXT PRIMARY KEY,password_hash TEXT NOT NULL);
 CREATE TABLE files_sessions(token TEXT PRIMARY KEY,username TEXT NOT NULL,expires BIGINT NOT NULL);
 INSERT INTO files_accounts VALUES('alice',''),('bob','');` + Schema())
	check(t, e)
	for _, user := range []string{"alice", "bob"} {
		_, e = db.Exec("INSERT INTO files_sessions VALUES($1,$2,$3)", digest(user+"-cookie"), user, time.Now().Unix()+600)
		check(t, e)
	}
	auth, e := identity.New(db)
	check(t, e)
	fs, e := os.OpenRoot(root)
	check(t, e)
	t.Cleanup(func() { fs.Close() })
	s, e := New(db, auth, fs)
	check(t, e)
	mux := http.NewServeMux()
	s.Register(mux)
	return &fixture{t, db, root, mux}
}
func (f *fixture) call(status int, user, action string, in input, options ...func(*http.Request)) *httptest.ResponseRecorder {
	f.t.Helper()
	raw, e := json.Marshal(in)
	check(f.t, e)
	req := httptest.NewRequest("POST", origin+"/api/"+action, bytes.NewReader(raw))
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	if action == "shared/upload" {
		req = httptest.NewRequest("POST", origin+"/api/"+action, strings.NewReader("upload"))
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Files-Share", base64.RawURLEncoding.EncodeToString(raw))
	}
	if user != "" {
		req.AddCookie(&http.Cookie{Name: "files_session", Value: user + "-cookie"})
	}
	for _, opt := range options {
		opt(req)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != status || strings.Contains(w.Body.String(), f.root) {
		f.t.Fatalf("%s expected %d, got %d %s", action, status, w.Code, w.Body.String())
	}
	return w
}
func (f *fixture) create(in input) (string, string) {
	f.t.Helper()
	w := f.call(200, "alice", "shares/create", in)
	var out struct{ ID, URL string }
	check(f.t, json.Unmarshal(w.Body.Bytes(), &out))
	token, ok := strings.CutPrefix(out.URL, origin+"/#/share/")
	if !ok || len(token) < 40 || token == out.ID {
		f.t.Fatal("invalid link")
	}
	return out.ID, token
}
func TestNamed(t *testing.T) {
	f := setup(t)
	id, token := f.create(input{Path: []string{"folder", "file"}, Recipient: "bob", Password: "secret", Download: true})
	var hash, d string
	check(t, f.db.QueryRow("SELECT password_hash,digest FROM files_shares").Scan(&hash, &d))
	if hash == "" || hash == "secret" || d != digest(token) {
		t.Fatal("unsafe storage")
	}
	for _, user := range []string{"alice", "bob"} {
		list := f.call(200, user, "shares/list", input{}).Body.String()
		if !strings.Contains(list, id) || strings.Contains(list, token) || strings.Contains(list, hash) {
			t.Fatal(list)
		}
	}
	in := input{Token: token, Password: "secret"}
	for _, user := range []string{"", "alice", "forged"} {
		f.call(403, user, "shared/download", in)
	}
	f.call(200, "bob", "shared/open", in)
	f.call(403, "bob", "shared/download", input{ID: id, Password: "bad"})
	in = input{ID: id, Password: "secret"}
	if f.call(200, "bob", "shared/download", in).Body.String() != "private content" {
		t.Fatal("wrong file")
	}
	f.call(403, "bob", "shares/revoke", in)
	f.call(200, "alice", "shares/revoke", in)
	f.call(403, "bob", "shared/download", in)
	f.call(403, "bob", "shared/open", input{Token: token, Password: "secret"})
}
func TestFolder(t *testing.T) {
	f := setup(t)
	folder := filepath.Join(f.root, "folder")
	check(t, os.Symlink("file", filepath.Join(folder, "link")))
	check(t, os.Mkdir(filepath.Join(folder, ".files-trash"), 0700))
	id, token := f.create(input{Path: []string{"folder"}, Upload: true})
	f.call(403, "bob", "shared/open", input{ID: id})
	w := f.call(200, "", "shared/open", input{Token: token})
	if strings.Contains(w.Body.String(), "link") || strings.Contains(w.Body.String(), "trash") || !strings.Contains(w.Body.String(), "file") {
		t.Fatal(w.Body.String())
	}
	for _, name := range []string{"link", ".files-trash", "..", "a/b", "a\\b", ".", "\x00"} {
		status := 400
		if name == "link" {
			status = 403
		}
		f.call(status, "", "shared/open", input{Token: token, Path: []string{name}})
		conflict := 403
		if name == "link" {
			conflict = 409
		}
		f.call(conflict, "", "shared/upload", input{Token: token, Name: name})
	}
	in := input{Token: token, Path: []string{"file"}}
	f.call(403, "", "shared/download", in)
	if strings.Contains(f.call(200, "", "shared/preview", in).Body.String(), "private content") {
		t.Fatal("raw preview")
	}
	in = input{Token: token, Name: "new"}
	f.call(200, "", "shared/upload", in)
	f.call(409, "", "shared/upload", in)
	b, e := os.ReadFile(filepath.Join(folder, "new"))
	check(t, e)
	if string(b) != "upload" {
		t.Fatal("upload")
	}
	var img bytes.Buffer
	check(t, png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 64, 64))))
	check(t, os.WriteFile(filepath.Join(folder, "image"), img.Bytes(), 0600))
	preview := f.call(200, "", "shared/preview", input{Token: token, Path: []string{"image"}})
	cfg, e := png.DecodeConfig(preview.Body)
	check(t, e)
	if cfg.Width >= 64 {
		t.Fatal("original image")
	}
	check(t, os.Rename(folder, folder+"old"))
	check(t, os.Mkdir(folder, 0700))
	f.call(403, "", "shared/upload", in)
}
func TestIdentityAndRevocation(t *testing.T) {
	f := setup(t)
	set := func(policy string) {
		_, e := f.db.Exec("UPDATE files_identity SET policy=$1 WHERE username='alice'", policy)
		check(t, e)
	}
	set(`{"root":["folder"],"grants":["read","download"]}`)
	_, token := f.create(input{Path: []string{"file"}, Download: true})
	in := input{Token: token}
	f.call(200, "", "shared/download", in)
	for _, policy := range []string{`{"disabled":true}`, `{"admin":true}`, `{"root":["folder"],"grants":["read"]}`} {
		set(policy)
		f.call(403, "", "shared/download", in)
	}
	set(`{"root":["folder"],"grants":["read","download"]}`)
	file := filepath.Join(f.root, "folder", "file")
	check(t, os.Remove(file))
	check(t, os.WriteFile(file, []byte("different"), 0600))
	f.call(403, "", "shared/download", in)
	check(t, os.Rename(file, file+"old"))
	check(t, os.Symlink("fileold", file))
	f.call(403, "", "shared/download", in)
}
func TestGuards(t *testing.T) {
	f := setup(t)
	in := input{Path: []string{"folder"}}
	f.call(401, "forged", "shares/create", in)
	f.call(403, "alice", "shares/create", in, func(r *http.Request) { r.Header.Del("X-Requested-With") })
	f.call(403, "alice", "shares/create", in, func(r *http.Request) { r.Header.Set("Origin", "https://bad.example") })
	_, token := f.create(in)
	_, e := f.db.Exec("UPDATE files_shares SET expires=1")
	check(t, e)
	f.call(403, "", "shared/open", input{Token: token})
}

type revokeReader struct {
	*strings.Reader
	revoke func()
}

func (r *revokeReader) Read(b []byte) (int, error) {
	if r.revoke != nil {
		r.revoke()
		r.revoke = nil
	}
	return r.Reader.Read(b)
}
func TestRevokeDuringUpload(t *testing.T) {
	f := setup(t)
	id, token := f.create(input{Path: []string{"folder"}, Upload: true})
	f.call(403, "", "shared/upload", input{Token: token, Name: "partial"}, func(r *http.Request) {
		r.Body = io.NopCloser(&revokeReader{strings.NewReader("upload"), func() {
			f.call(200, "alice", "shares/revoke", input{ID: id})
		}})
	})
	if _, err := os.Stat(filepath.Join(f.root, "folder", "partial")); !os.IsNotExist(err) {
		t.Fatal("revoked upload persisted")
	}
}

func TestRestrictedSubtree(t *testing.T) {
	f := setup(t)
	check(t, os.Mkdir(filepath.Join(f.root, "folder", "sub"), 0700))
	_, e := f.db.Exec(`UPDATE files_identity SET policy='{"root":["folder"],"grants":["read"],"rules":[{"path":["sub","hidden"],"deny":["read"]}]}' WHERE username='alice'`)
	check(t, e)
	f.call(403, "alice", "shares/create", input{Path: []string{"sub"}})
	f.call(403, "alice", "shares/create", input{Path: []string{"file"}, Download: true})
}

func TestSharePasswordRateLimit(t *testing.T) {
	f := setup(t)
	_, token := f.create(input{Path: []string{"folder", "file"}, Password: "correct-password"})
	for range 10 {
		f.call(403, "", "shared/open", input{Token: token, Password: "wrong"})
	}
	// 11th attempt within 1 minute must be rate-limited.
	f.call(429, "", "shared/open", input{Token: token, Password: "wrong"})
}
