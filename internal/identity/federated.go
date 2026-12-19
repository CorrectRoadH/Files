package identity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/oauth2"
)

// Short-lived challenges stay in memory and are consumed before verification.
type flow struct {
	expires                                   time.Time
	kind, user, secret, nonce, state, binding string
	session                                   *webauthn.SessionData
}

func (s *Service) begin(w http.ResponseWriter, r *http.Request, f flow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, v := range s.flows {
		if now.After(v.expires) {
			delete(s.flows, id)
		}
	}
	if len(s.flows) >= 2048 {
		var oldestID string
		var oldest time.Time
		for id, v := range s.flows {
			// Prefer evicting unauthenticated flows so unauthenticated traffic cannot lock out authenticated users.
			if v.binding != "" && f.binding == "" {
				continue
			}
			if oldestID == "" || v.expires.Before(oldest) {
				oldestID = id
				oldest = v.expires
			}
		}
		if oldestID == "" {
			return denied
		}
		delete(s.flows, oldestID)
	}
	if f.kind == "register" || f.kind == "totp" {
		cookie, err := r.Cookie("files_session")
		if err != nil {
			return denied
		}
		f.binding = digest(cookie.Value)
	}
	id := random()
	f.expires = now.Add(5 * time.Minute)
	s.flows[id] = f
	mode := http.SameSiteStrictMode
	if f.kind == "oidc" {
		mode = http.SameSiteLaxMode
	}
	http.SetCookie(w, &http.Cookie{Name: "files_flow", Value: id, Path: "/api/account/", MaxAge: 300, HttpOnly: true, SameSite: mode, Secure: s.secure || r.TLS != nil})
	return nil
}

func (s *Service) consume(r *http.Request, kind string) (flow, error) {
	c, err := r.Cookie("files_flow")
	if err != nil {
		return flow{}, denied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.flows[c.Value]
	delete(s.flows, c.Value)
	if !ok || f.kind != kind || time.Now().After(f.expires) {
		return flow{}, denied
	}
	if f.binding != "" {
		cookie, err := r.Cookie("files_session")
		if err != nil || digest(cookie.Value) != f.binding {
			return flow{}, denied
		}
	}
	return f, nil
}

var needDomain = errors.New("通行密钥需要 localhost 或配置 FILES_PUBLIC_URL 的 HTTPS 域名")

type webUser struct {
	name string
	keys []webauthn.Credential
}

func (u webUser) WebAuthnID() []byte                         { h := sha256.Sum256([]byte("Files/" + u.name)); return h[:] }
func (u webUser) WebAuthnName() string                       { return u.name }
func (u webUser) WebAuthnDisplayName() string                { return u.name }
func (u webUser) WebAuthnCredentials() []webauthn.Credential { return u.keys }
func loadWebUser(ctx context.Context, tx *sql.Tx, user string) (webUser, error) {
	keys, err := list(ctx, tx, "SELECT credential FROM files_passkeys WHERE username=$1", func(r *sql.Rows, c *webauthn.Credential) error {
		var raw string
		if err := r.Scan(&raw); err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), c)
	}, user)
	return webUser{user, keys}, err
}

func (s *Service) challenge(w http.ResponseWriter, r *http.Request, tx *sql.Tx, user, kind string) (any, error) {
	if s.wa == nil || r.Header.Get("Origin") == s.loopback && s.loopback != "" {
		return nil, needDomain
	}
	u, err := loadWebUser(r.Context(), tx, user)
	if err != nil {
		return nil, err
	}
	var opts any
	var session *webauthn.SessionData
	if kind == "register" {
		var ids []protocol.CredentialDescriptor
		for _, c := range u.keys {
			ids = append(ids, c.Descriptor())
		}
		opts, session, err = s.wa.BeginRegistration(u, webauthn.WithExclusions(ids))
	} else {
		opts, session, err = s.wa.BeginLogin(u)
	}
	if err != nil {
		return nil, denied
	}
	return opts, s.begin(w, r, flow{user: user, kind: kind, session: session})
}

func (s *Service) finishKey(r *http.Request, tx *sql.Tx, f flow, data json.RawMessage) error {
	ctx := r.Context()
	u, err := loadWebUser(ctx, tx, f.user)
	if err != nil {
		return err
	}
	req := r.Clone(ctx)
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	var key *webauthn.Credential
	if f.kind == "register" {
		key, err = s.wa.FinishRegistration(u, *f.session, req)
	} else {
		key, err = s.wa.FinishLogin(u, *f.session, req)
	}
	if err != nil || key.Authenticator.CloneWarning {
		return denied
	}
	id := base64.RawURLEncoding.EncodeToString(key.ID)
	if f.kind == "register" {
		_, err = tx.ExecContext(ctx, "INSERT INTO files_passkeys VALUES($1,$2,$3)", id, f.user, encode(key))
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE files_passkeys SET credential=$1 WHERE id=$2 AND username=$3", encode(key), id, f.user)
	}
	return err
}

func oidcEnabled() bool {
	return os.Getenv("FILES_OIDC_ISSUER") != "" && os.Getenv("FILES_OIDC_CLIENT_ID") != ""
}

func (s *Service) provider(ctx context.Context) (*oidc.Provider, oauth2.Config, error) {
	issuer := os.Getenv("FILES_OIDC_ISSUER")
	u, err := url.Parse(issuer)
	if !oidcEnabled() || err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, oauth2.Config{}, denied
	}
	s.mu.Lock()
	var p *oidc.Provider
	if s.oidcIssuer == issuer && time.Now().Before(s.oidcExpires) {
		p, _ = s.oidcProvider.(*oidc.Provider)
	}
	s.mu.Unlock()
	if p == nil {
		p, err = oidc.NewProvider(ctx, issuer)
		if err != nil {
			return nil, oauth2.Config{}, denied
		}
		s.mu.Lock()
		s.oidcIssuer = issuer
		s.oidcProvider = p
		s.oidcExpires = time.Now().Add(5 * time.Minute)
		s.mu.Unlock()
	}
	cfg := oauth2.Config{ClientID: os.Getenv("FILES_OIDC_CLIENT_ID"), ClientSecret: os.Getenv("FILES_OIDC_CLIENT_SECRET"), Endpoint: p.Endpoint(), RedirectURL: s.origin + "/api/account/oidc/callback", Scopes: []string{oidc.ScopeOpenID}}
	for _, ep := range []string{cfg.Endpoint.AuthURL, cfg.Endpoint.TokenURL} {
		u, err = url.Parse(ep)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, oauth2.Config{}, denied
		}
	}
	return p, cfg, nil
}

func (s *Service) startOIDC(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	_, cfg, err := s.provider(ctx)
	if err != nil {
		return nil, err
	}
	f := flow{kind: "oidc", state: random(), nonce: random(), secret: oauth2.GenerateVerifier()}
	return object{"url": cfg.AuthCodeURL(f.state, oidc.Nonce(f.nonce), oauth2.S256ChallengeOption(f.secret))}, s.begin(w, r, f)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	if err := s.finishOIDC(w, r); err != nil {
		http.Redirect(w, r, "/?login=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Service) finishOIDC(w http.ResponseWriter, r *http.Request) error {
	f, err := s.consume(r, "oidc")
	q := r.URL.Query()
	if err != nil || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 || q.Get("code") == "" {
		return denied
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	p, cfg, err := s.provider(ctx)
	if err != nil {
		return err
	}
	token, err := cfg.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(f.secret))
	if err != nil {
		return denied
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := p.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(f.nonce)) != 1 || id.Subject == "" {
		return denied
	}
	var user string
	rows, err := s.db.QueryContext(ctx, "SELECT username,policy FROM files_identity")
	if err != nil {
		return err
	}
	defer rows.Close()
	matches := func(raw string) bool {
		var a policy
		return json.Unmarshal([]byte(raw), &a) == nil && a.Issuer == id.Issuer && a.Subject == id.Subject
	}
	for rows.Next() {
		var name, raw string
		if err = rows.Scan(&name, &raw); err != nil {
			return err
		}
		if matches(raw) {
			if user != "" {
				return denied
			}
			user = name
		}
	}
	if rows.Err() != nil || user == "" {
		return denied
	}
	return s.issue(w, r.WithContext(ctx), user, "OIDC 登录", func(tx *sql.Tx) error {
		var raw string
		if tx.QueryRowContext(ctx, "SELECT policy FROM files_identity WHERE username=$1", user).Scan(&raw) != nil || !matches(raw) {
			return denied
		}
		return nil
	})
}
