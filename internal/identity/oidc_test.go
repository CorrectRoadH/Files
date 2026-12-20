package identity

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestOIDC(t *testing.T) {
	f := setup(t)
	const issuer = "https://id.invalid"
	t.Setenv("FILES_OIDC_ISSUER", issuer)
	t.Setenv("FILES_OIDC_CLIENT_ID", "test")
	admin := f.login("admin")
	f.post("admin/update", object{"account": policy{User: "admin", Admin: true, Subject: "bound"}}, 200, admin)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	var nonce, subject, challenge string
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		var body object
		switch r.URL.String() {
		case issuer + "/.well-known/openid-configuration":
			body = object{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}}
		case issuer + "/keys":
			body = object{"keys": []object{{"kid": "test", "kty": "RSA", "alg": "RS256", "n": b64(key.N.Bytes()), "e": "AQAB"}}}
		case issuer + "/token":
			v := r.FormValue("code_verifier")
			h := sha256.Sum256([]byte(v))
			if v == "" || b64(h[:]) != challenge {
				t.Error("PKCE mismatch")
			}
			claims := object{"iss": issuer, "sub": subject, "aud": "test", "exp": time.Now().Add(time.Minute).Unix(), "nonce": nonce}
			msg := b64([]byte(`{"alg":"RS256","kid":"test"}`)) + "." + b64([]byte(encode(claims)))
			sum := sha256.Sum256([]byte(msg))
			sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
			if err != nil {
				return nil, err
			}
			body = object{"access_token": "example", "token_type": "Bearer", "id_token": msg + "." + b64(sig)}
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(encode(body)))}, nil
	})}
	ctx := oidc.ClientContext(t.Context(), client)
	for _, tc := range []struct {
		sub                 string
		wrongNonce, success bool
	}{{"other", false, false}, {"bound", true, false}, {"bound", false, true}} {
		subject = tc.sub
		r := httptest.NewRequestWithContext(ctx, "POST", f.origin+"/api/account/oidc", strings.NewReader("{}"))
		r.Header.Set("X-Requested-With", "XMLHttpRequest")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", f.origin)
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		var start struct{ URL string }
		if err = json.Unmarshal(w.Body.Bytes(), &start); err != nil || start.URL == "" {
			t.Fatal("OIDC start failed")
		}
		u, err := url.Parse(start.URL)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		nonce = q.Get("nonce")
		challenge = q.Get("code_challenge")
		if nonce == "" || challenge == "" || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" {
			t.Fatal("missing OIDC protection")
		}
		if tc.wrongNonce {
			nonce = "wrong"
		}
		r = httptest.NewRequestWithContext(ctx, "GET", q.Get("redirect_uri")+"?code=test&state="+q.Get("state"), nil)
		r.AddCookie(w.Result().Cookies()[0])
		w = httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if w.Code != 303 || (w.Header().Get("Location") == "/") != tc.success || (len(w.Result().Cookies()) != 0) != tc.success {
			t.Fatal(tc, w.Code)
		}
		if tc.success {
			f.post("account/list", object{}, 200, w.Result().Cookies()[0])
		}
	}
}

func TestEnsureOIDCAdmin(t *testing.T) {
	f := setup(t)
	const issuer = "https://auth.example.invalid/application/o/files/"
	t.Setenv("FILES_OIDC_ISSUER", issuer)
	t.Setenv("FILES_OIDC_CLIENT_ID", "files")

	// Bind admin via bootstrap env helper.
	if err := f.EnsureOIDCAdmin(t.Context(), "admin", issuer, "sub-ctrdh-123"); err != nil {
		t.Fatalf("EnsureOIDCAdmin first bind: %v", err)
	}
	// Idempotent re-run with same subject succeeds.
	if err := f.EnsureOIDCAdmin(t.Context(), "admin", issuer, "sub-ctrdh-123"); err != nil {
		t.Fatalf("EnsureOIDCAdmin idempotent: %v", err)
	}
	// Attempting to bind a different subject must NOT overwrite existing binding.
	if err := f.EnsureOIDCAdmin(t.Context(), "admin", issuer, "sub-other"); err != nil {
		t.Fatalf("EnsureOIDCAdmin non-overwrite: %v", err)
	}
	admin := f.login("admin")
	var listResp struct {
		Users []policy `json:"users"`
	}
	if err := json.Unmarshal(f.post("admin/list", object{}, 200, admin).Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Users) != 1 || listResp.Users[0].Issuer != issuer || listResp.Users[0].Subject != "sub-ctrdh-123" {
		t.Fatalf("unexpected bound admin policy: %+v", listResp.Users)
	}
}
