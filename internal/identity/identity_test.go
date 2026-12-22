package identity

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

const password = "long-enough-42"

type fixture struct {
	*Service
	mux *http.ServeMux
	t   *testing.T
}

func setup(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "team"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILES_ROOT", root)
	t.Setenv("FILES_PUBLIC_URL", "")
	t.Setenv("FILES_PORT", "8317")
	t.Setenv("FILES_HOST", "")
	t.Setenv("FILES_MASTER_KEY", "")
	t.Setenv("FILES_OIDC_ISSUER", "")
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec("CREATE TABLE files_accounts(username TEXT PRIMARY KEY,password_hash TEXT NOT NULL);CREATE TABLE files_sessions(token TEXT PRIMARY KEY,username TEXT NOT NULL,expires BIGINT NOT NULL)")
	if err != nil {
		t.Fatal(err)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO files_accounts VALUES('admin',$1)", string(h)); err != nil {
		t.Fatal(err)
	}
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Register(mux)
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.Login(w, r); ok {
			send(w, 200, object{})
		}
	})
	return &fixture{s, mux, t}
}

func (f *fixture) post(path string, v any, status int, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest("POST", f.origin+"/api/"+path, strings.NewReader(encode(v)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	r.Header.Set("Origin", f.origin)
	r.RemoteAddr = "127.0.0.1:55123"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("%s: status %d, want %d", path, w.Code, status)
	}
	return w
}

func (f *fixture) login(user string) *http.Cookie {
	f.t.Helper()
	return f.post("login", object{"user": user, "password": password}, 200).Result().Cookies()[0]
}

func TestPermissions(t *testing.T) {
	f := setup(t)
	admin := f.login("admin")
	f.post("admin/list", object{}, 401)
	f.post("admin/update", object{"account": policy{User: "admin", Admin: true, Disabled: true}}, 400, admin)
	g := group{Name: "limited", Rules: []Rule{{Path: []string{"hidden"}, Deny: []string{"read", "download"}}}}
	f.post("admin/group", object{"group": g}, 200, admin)
	a := policy{User: "member", Groups: []string{"limited"}, Grants: []string{"read", "write", "download"}, Rules: []Rule{{Path: []string{"docs"}, Deny: []string{"write"}}}}
	if err := os.Symlink("team", filepath.Join(f.root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, root := range [][]string{nil, {".."}, {"team/.."}, {"absent"}, {".files-trash"}, {"alias"}} {
		a.Root = root
		f.post("admin/create", object{"account": a, "password": password}, 400, admin)
	}
	a.Root = []string{"team"}
	f.post("admin/create", object{"account": a, "password": password}, 200, admin)
	f.post("admin/create", object{"account": a, "password": password}, 400, admin)
	member := f.login("member")
	f.post("admin/list", object{}, 403, member)
	s, err := New(f.db)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Lookup(t.Context(), "member")
	if err != nil || p.Admin || p.ReadOnly || !p.Conservative() {
		t.Fatal(p, err)
	}
	for _, v := range []struct {
		path   []string
		action string
		want   bool
	}{
		{nil, "read", true}, {nil, "delete", false}, {nil, "other", false}, {[]string{"hidden", "file"}, "read", false}, {[]string{"hidden"}, "download", false}, {[]string{"hidden-2"}, "read", true}, {[]string{"docs", "dir"}, "write", false}, {[]string{"docs"}, "download", true}, {[]string{".files-internal"}, "read", false},
	} {
		if p.Allow(v.path, v.action) != v.want {
			t.Error(v)
		}
	}
	f.post("admin/remove-group", object{"group": g}, 400, admin)
	g.Rules = nil
	f.post("admin/group", object{"group": g}, 200, admin)
	f.post("account/list", object{}, 401, member)
	member = f.login("member")
	a.Disabled = true
	f.post("admin/update", object{"account": a}, 200, admin)
	f.post("account/list", object{}, 401, member)
	if _, err = s.Lookup(t.Context(), "member"); err == nil {
		t.Fatal("disabled account")
	}
	if _, err = f.db.Exec("INSERT INTO files_accounts VALUES('later','x')"); err != nil {
		t.Fatal(err)
	}
	s, err = New(f.db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Lookup(t.Context(), "later"); err == nil {
		t.Fatal("late account promoted")
	}
	if p.Allow([]string{"bad\nname"}, "read") || p.Allow(make([]string, 65), "read") {
		t.Fatal("accepted control char or excessive path depth")
	}
	if err := bcrypt.CompareHashAndPassword(dummyHash, []byte("probe")); err != bcrypt.ErrMismatchedHashAndPassword {
		t.Fatalf("dummyHash must be a valid bcrypt hash, got %v", err)
	}
	f.post("login", object{"user": "nobody", "password": password}, 401)
}

func TestTokensAndPassword(t *testing.T) {
	f := setup(t)
	c := f.login("admin")
	w := f.post("account/token", object{"current": password, "label": "backup"}, 200, c)
	var result struct{ Token string }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Token == "" {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", f.origin+"/api/account/list", strings.NewReader("{}"))
	r.Header.Set("Authorization", "Bearer "+result.Token)
	p, err := f.Authenticate(r)
	if err != nil || !p.Token || p.Username != "admin" {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	w = httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code == 200 {
		t.Fatal("bearer granted account management")
	}
	w = f.post("account/list", object{}, 200, c)
	if strings.Contains(w.Body.String(), result.Token) {
		t.Fatal("token leaked")
	}
	var data struct{ Tokens []tokenInfo }
	if err = json.Unmarshal(w.Body.Bytes(), &data); err != nil || len(data.Tokens) != 1 {
		t.Fatal(err)
	}
	f.post("account/revoke", object{"id": data.Tokens[0].ID}, 200, c)
	if _, err = f.Authenticate(r); err == nil {
		t.Fatal("revoked token")
	}
	f.post("account/password", object{"current": password, "password": password + "new"}, 200, c)
	f.post("account/list", object{}, 401, c)
	f.post("login", object{"user": "admin", "password": password}, 401)
	f.post("login", object{"user": "admin", "password": password + "new"}, 200)
}

func TestSecondFactor(t *testing.T) {
	f := setup(t)
	c := f.login("admin")
	w := f.post("account/totp-start", object{"current": password}, 400, c)
	if !strings.Contains(w.Body.String(), "FILES_MASTER_KEY") {
		t.Fatal("missing key warning")
	}
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	w = f.post("account/totp-start", object{"current": password}, 200, c)
	var info struct{ Secret string }
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(info.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	flow := w.Result().Cookies()[0]
	w = f.post("account/totp-confirm", object{"code": code}, 200, c, flow)
	var result struct{ Codes []string }
	if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Codes) != 8 {
		t.Fatal(err)
	}
	var raw string
	if err = f.db.QueryRow("SELECT security FROM files_identity").Scan(&raw); err != nil || strings.Contains(raw, info.Secret) || strings.Contains(raw, result.Codes[0]) {
		t.Fatal("secret storage")
	}
	f.post("account/list", object{}, 401, c)
	login := object{"user": "admin", "password": password, "code": code}
	f.post("login", login, 401)
	login["code"] = result.Codes[0]
	f.post("login", login, 200)
	f.post("login", login, 401)
}

func TestChallenges(t *testing.T) {
	f := setup(t)
	c := f.login("admin")
	w := f.post("account/register", object{"current": password}, 200, c)
	if !strings.Contains(w.Body.String(), `"userVerification":"required"`) {
		t.Fatal("missing user verification")
	}
	flow := w.Result().Cookies()[0]
	f.post("account/save-key", object{"credential": object{}}, 400, c, flow)
	if len(f.flows) != 0 {
		t.Fatal("challenge not consumed")
	}
	r := httptest.NewRequest("POST", f.origin+"/api/account/logout-all", strings.NewReader("{}"))
	r.Header.Set("Origin", "https://other.invalid")
	r.Header.Set("X-Requested-With", "XMLHttpRequest")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(c)
	w = httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	f.post("account/list", object{}, 200, c)
	r = httptest.NewRequest("GET", f.origin+"/api/account/oidc/callback?state=wrong&code=test", nil)
	w = httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 303 || w.Header().Get("Location") != "/?login=failed" || len(w.Result().Cookies()) != 0 {
		t.Fatal("invalid state accepted")
	}
}

func TestPublicIP(t *testing.T) {
	f := setup(t)
	for _, origin := range []string{"http://192.0.2.1:8317", "https://[2001:db8::1]"} {
		t.Setenv("FILES_PUBLIC_URL", origin)
		s, err := New(f.db)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		s.Register(mux)
		mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) { s.Login(w, r) })
		ip := fixture{s, mux, t}
		c := ip.login("admin")
		ip.post("account/list", object{}, 200, c)
		ip.post("account/register", object{"current": password}, 400, c)
		if c.Secure != strings.HasPrefix(origin, "https://") {
			t.Fatal("wrong cookie transport")
		}
	}
}

func TestSetupBoundary(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("DELETE FROM files_accounts"); err != nil {
		t.Fatal(err)
	}
	for _, remote := range []string{"192.0.2.1:55123", "127.0.0.1:55123"} {
		r := httptest.NewRequest("POST", f.origin+"/api/account/setup", strings.NewReader(encode(object{"user": "owner", "password": password})))
		r.RemoteAddr = remote
		r.Header.Set("Origin", f.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		if strings.HasPrefix(remote, "127.") {
			r.Header.Set("X-Forwarded-For", "192.0.2.1")
		}
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(remote, w.Code)
		}
	}
	if err := f.Initialize(t.Context(), "", ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILES_HOST", "0.0.0.0")
	if err := f.Initialize(t.Context(), "", ""); err == nil {
		t.Fatal("unauthenticated remote setup")
	}
	f.post("account/setup", object{"user": "owner", "password": password}, 403)
	t.Setenv("FILES_HOST", "127.0.0.1")
	t.Setenv("FILES_PUBLIC_URL", "https://files.example.com")
	if err := f.Initialize(t.Context(), "", ""); err == nil {
		t.Fatal("unauthenticated proxied setup")
	}
	if err := f.Initialize(t.Context(), "owner", password); err != nil {
		t.Fatal(err)
	}
	if p, err := f.Lookup(t.Context(), "owner"); err != nil || !p.Admin {
		t.Fatal(p, err)
	}
	if err := f.Initialize(t.Context(), "other", password); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Lookup(t.Context(), "other"); err == nil {
		t.Fatal("repeated setup")
	}
}

func TestInitialSetup(t *testing.T) {
	f := setup(t)
	if _, err := f.db.Exec("DELETE FROM files_accounts"); err != nil {
		t.Fatal(err)
	}
	w := f.post("account/options", object{}, 200)
	if !strings.Contains(w.Body.String(), `"requiresSetup":true`) {
		t.Fatalf("expected requiresSetup=true, got %s", w.Body.String())
	}
	f.post("account/setup", object{"user": "owner", "password": "short"}, 400)
	w = f.post("account/setup", object{"user": "owner", "password": password}, 200)
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after setup")
	}
	f.post("admin/list", object{}, 200, cookies[0])
	f.post("account/setup", object{"user": "attacker", "password": password}, 403)
	w = f.post("account/options", object{}, 200)
	if !strings.Contains(w.Body.String(), `"requiresSetup":false`) {
		t.Fatalf("expected requiresSetup=false, got %s", w.Body.String())
	}
}

func TestAdminResetPasswordAndTOTP(t *testing.T) {
	f := setup(t)
	t.Setenv("FILES_MASTER_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	adminCookie := f.login("admin")
	if err := os.Mkdir(filepath.Join(f.root, "staff"), 0700); err != nil {
		t.Fatal(err)
	}
	f.post("admin/create", object{
		"account":  policy{User: "alice", Root: []string{"staff"}, Grants: []string{"read"}},
		"password": password,
	}, 200, adminCookie)

	// Enable TOTP for alice.
	aliceCookie := f.login("alice")
	w := f.post("account/totp-start", object{"current": password}, 200, aliceCookie)
	var start struct{ Secret string }
	if err := json.Unmarshal(w.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(start.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	flow := w.Result().Cookies()[0]
	f.post("account/totp-confirm", object{"code": code}, 200, aliceCookie, flow)

	// admin/list reports alice in totpUsers.
	w = f.post("admin/list", object{}, 200, adminCookie)
	if !strings.Contains(w.Body.String(), `"totpUsers":["alice"]`) {
		t.Fatalf("expected alice in totpUsers: %s", w.Body.String())
	}
	// Login without TOTP fails.
	f.post("login", object{"user": "alice", "password": password}, 401)

	// Admin resets alice's TOTP -> alice can log in with password alone.
	f.post("admin/reset-totp", object{"user": "nonexistent"}, 400, adminCookie)
	f.post("admin/reset-totp", object{"user": "alice"}, 200, adminCookie)
	aliceCookie = f.login("alice")

	// Admin resets alice's password -> old session revoked, old password fails, new password works.
	f.post("admin/reset-password", object{"user": "alice", "password": "short"}, 400, adminCookie)
	const nextPass = "reset-password-2026"
	f.post("admin/reset-password", object{"user": "alice", "password": nextPass}, 200, adminCookie)
	f.post("account/list", object{}, 401, aliceCookie)
	f.post("login", object{"user": "alice", "password": password}, 401)
	f.post("login", object{"user": "alice", "password": nextPass}, 200)
}

func TestActivityPruningAndReadOnlyList(t *testing.T) {
	f := setup(t)
	origMax := maxActivityRows
	maxActivityRows = 10
	t.Cleanup(func() { maxActivityRows = origMax })

	admin := f.login("admin")
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 25 {
		if err := audit(t.Context(), tx, "admin", "action-"+string(rune('a'+(i%26)))); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := f.db.QueryRow("SELECT count(*) FROM files_activity").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 10 {
		t.Fatalf("expected files_activity pruned to 10 rows, got %d", count)
	}

	// Read-only account/list and admin/list succeed cleanly without s.write.
	f.post("account/list", object{}, 200, admin)
	w := f.post("admin/list", object{}, 200, admin)
	if !strings.Contains(w.Body.String(), `"users"`) || !strings.Contains(w.Body.String(), `"events"`) {
		t.Fatalf("unexpected admin/list payload: %s", w.Body.String())
	}
}
