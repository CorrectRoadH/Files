package identity

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
)

func localOnly() bool {
	host := os.Getenv("FILES_HOST")
	return os.Getenv("FILES_PUBLIC_URL") == "" && (host == "" || net.ParseIP(host).IsLoopback())
}

func (s *Service) localSetup(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || !localOnly() {
		return false
	}
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP"} {
		if r.Header.Get(header) != "" {
			return false
		}
	}
	origin := r.Header.Get("Origin")
	return origin == "http://"+r.Host && (origin == s.origin || origin == s.loopback)
}

func (s *Service) empty(ctx context.Context) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM files_accounts").Scan(&count)
	return err == nil && count == 0, err
}

// Initialize runs before listening. Only an unproxied loopback install can
// leave the first account for the browser to create.
func (s *Service) Initialize(ctx context.Context, user, password string) error {
	if empty, err := s.empty(ctx); err != nil || !empty {
		return err
	}
	if user == "" && password == "" && localOnly() {
		return nil
	}
	if !validName(user) || len(password) < 12 || len(password) > 72 {
		return errors.New("first run needs FILES_ADMIN and FILES_PASSWORD (12–72 bytes), or use loopback without a public URL")
	}
	return s.firstAdmin(ctx, user, password, "")
}

func (s *Service) firstAdmin(ctx context.Context, user, password, token string) error {
	if empty, err := s.empty(ctx); err != nil || !empty {
		return forbidden
	}
	if !validName(user) {
		return invalid
	}
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		// Recheck after taking the initialization lock, including on PostgreSQL.
		var count int
		if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM files_accounts").Scan(&count); e != nil {
			return e
		}
		if count != 0 {
			return forbidden
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO files_accounts VALUES($1,$2)", user, hash); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO files_identity VALUES($1,$2,'{}')", user, encode(policy{Admin: true})); e != nil {
			return e
		}
		if token != "" {
			if _, e := tx.ExecContext(ctx, "INSERT INTO files_sessions VALUES($1,$2,$3)", digest(token), user, time.Now().Unix()+28800); e != nil {
				return e
			}
		}
		return audit(ctx, tx, user, "初始化管理员")
	})
}

// EnsureOIDCAdmin declaratively binds an operator-configured OIDC (issuer, subject)
// pair onto the bootstrap admin account when it has no existing OIDC binding.
// It never creates accounts, never modifies non-admin users, and never overwrites
// an existing different OIDC binding.
func (s *Service) EnsureOIDCAdmin(ctx context.Context, user, issuer, subject string) error {
	if !oidcEnabled() || user == "" || issuer == "" || subject == "" {
		return nil
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("FILES_OIDC_ISSUER must be an https URL")
	}
	if !validName(user) || len(subject) > 256 || strings.TrimSpace(subject) != subject || strings.IndexFunc(subject, unicode.IsControl) >= 0 {
		return errors.New("invalid FILES_ADMIN or FILES_OIDC_ADMIN_SUBJECT")
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		users, err := accounts(ctx, tx)
		if err != nil {
			return err
		}
		var target *policy
		for i := range users {
			if users[i].Issuer == issuer && users[i].Subject == subject && users[i].User != user {
				return errors.New("FILES_OIDC_ADMIN_SUBJECT is already bound to another account")
			}
			if users[i].User == user {
				target = &users[i]
			}
		}
		if target == nil || !target.Admin {
			return nil
		}
		if target.Subject != "" {
			return nil
		}
		target.Issuer = issuer
		target.Subject = subject
		if _, err := tx.ExecContext(ctx, "UPDATE files_identity SET policy=$1 WHERE username=$2", encode(*target), user); err != nil {
			return err
		}
		return audit(ctx, tx, user, "引导绑定 OIDC")
	})
}
