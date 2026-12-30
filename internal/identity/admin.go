package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

type group struct {
	Name  string `json:"name"`
	Rules []Rule `json:"rules"`
}

type event struct {
	User    string `json:"user"`
	Action  string `json:"action"`
	Created int64  `json:"created"`
}

func validName(name string) bool {
	return name != "" && len(name) <= 128 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

func revoke(ctx context.Context, tx *sql.Tx, user string) error {
	for _, q := range []string{"DELETE FROM files_sessions WHERE username=$1", "DELETE FROM files_api_tokens WHERE username=$1", "DELETE FROM files_mcp_tokens WHERE username=$1"} {
		if _, err := tx.ExecContext(ctx, q, user); err != nil {
			return err
		}
	}
	return nil
}

func passwordHash(password string) (string, error) {
	if len(password) < 12 || len(password) > 72 {
		return "", invalid
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	return string(h), err
}

func list[T any](ctx context.Context, tx *sql.Tx, sqlText string, scan func(*sql.Rows, *T) error, args ...any) ([]T, error) {
	rows, err := tx.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		var x T
		if err = scan(rows, &x); err != nil {
			return nil, err
		}
		items = append(items, x)
	}
	return items, rows.Err()
}

func accounts(ctx context.Context, tx *sql.Tx) ([]policy, error) {
	return list(ctx, tx, "SELECT username,policy FROM files_identity ORDER BY username", func(r *sql.Rows, a *policy) error {
		var user, raw string
		if err := r.Scan(&user, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), a); err != nil {
			return err
		}
		a.User = user
		return nil
	})
}

func (s *Service) adminList(ctx context.Context, tx *sql.Tx) (any, error) {
	users, err := accounts(ctx, tx)
	if err != nil {
		return nil, err
	}
	groups, err := list(ctx, tx, "SELECT name,rules FROM files_groups ORDER BY name", func(r *sql.Rows, g *group) error {
		var raw string
		if err := r.Scan(&g.Name, &raw); err != nil {
			return err
		}
		return json.Unmarshal([]byte(raw), &g.Rules)
	})
	if err != nil {
		return nil, err
	}
	events, err := list(ctx, tx, "SELECT username,action,created FROM files_activity ORDER BY created DESC LIMIT 200", func(r *sql.Rows, e *event) error { return r.Scan(&e.User, &e.Action, &e.Created) })
	if err != nil {
		return nil, err
	}
	totpUsers, err := list(ctx, tx, "SELECT username,security FROM files_identity ORDER BY username", func(r *sql.Rows, u *string) error {
		var name, raw string
		if err := r.Scan(&name, &raw); err != nil {
			return err
		}
		var sec security
		if json.Unmarshal([]byte(raw), &sec) == nil && sec.Secret != "" {
			*u = name
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	enabledTOTP := totpUsers[:0]
	for _, u := range totpUsers {
		if u != "" {
			enabledTOTP = append(enabledTOTP, u)
		}
	}
	return object{"users": users, "groups": groups, "events": events, "issuer": os.Getenv("FILES_OIDC_ISSUER"), "totpUsers": enabledTOTP}, nil
}

func (s *Service) admin(ctx context.Context, tx *sql.Tx, actor, op string, in input, newHash string) (any, error) {
	if op == "list" {
		return s.adminList(ctx, tx)
	}
	users, err := accounts(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch op {
	case "group", "remove-group":
		g := in.Group
		if !validName(g.Name) || !validRules(g.Rules) {
			return nil, invalid
		}
		for _, a := range users {
			if slices.Contains(a.Groups, g.Name) {
				if op == "remove-group" {
					return nil, invalid
				}
				if err = revoke(ctx, tx, a.User); err != nil {
					return nil, err
				}
			}
		}
		if op == "group" {
			_, err = tx.ExecContext(ctx, "INSERT INTO files_groups VALUES($1,$2) ON CONFLICT(name) DO UPDATE SET rules=excluded.rules", g.Name, encode(g.Rules))
		} else {
			_, err = tx.ExecContext(ctx, "DELETE FROM files_groups WHERE name=$1", g.Name)
		}
		if err != nil {
			return nil, err
		}
		return object{}, audit(ctx, tx, actor, activity[op]+" · "+g.Name)
	case "reset-password":
		if !validName(in.User) || !slices.ContainsFunc(users, func(u policy) bool { return u.User == in.User }) || newHash == "" {
			return nil, invalid
		}
		if _, err = tx.ExecContext(ctx, "UPDATE files_accounts SET password_hash=$1 WHERE username=$2", newHash, in.User); err != nil {
			return nil, err
		}
		if err = revoke(ctx, tx, in.User); err != nil {
			return nil, err
		}
		s.mu.Lock()
		delete(s.failures, in.User)
		s.mu.Unlock()
		return object{}, audit(ctx, tx, actor, activity[op]+" · "+in.User)
	case "reset-totp":
		if !validName(in.User) || !slices.ContainsFunc(users, func(u policy) bool { return u.User == in.User }) {
			return nil, invalid
		}
		if err = (security{}).save(ctx, tx, in.User); err != nil {
			return nil, err
		}
		if err = revoke(ctx, tx, in.User); err != nil {
			return nil, err
		}
		s.mu.Lock()
		delete(s.failures, in.User)
		s.mu.Unlock()
		return object{}, audit(ctx, tx, actor, activity[op]+" · "+in.User)
	case "create", "update":
		a := in.Account
		if !validName(a.User) || len(a.Subject) > 255 {
			return nil, invalid
		}
		a.Issuer = ""
		if a.Subject != "" {
			a.Issuer = os.Getenv("FILES_OIDC_ISSUER")
			if a.Issuer == "" || in.Account.Issuer != "" && in.Account.Issuer != a.Issuer {
				return nil, invalid
			}
		}
		found, otherAdmin := false, false
		for _, other := range users {
			if other.User == a.User {
				found = true
				continue
			}
			if other.Admin && !other.Disabled {
				otherAdmin = true
			}
			if a.Subject != "" && other.Subject == a.Subject && other.Issuer == a.Issuer {
				return nil, invalid
			}
		}
		if found != (op == "update") || (!otherAdmin && (!a.Admin || a.Disabled)) {
			return nil, invalid
		}
		if _, err = s.principal(ctx, tx, a); err != nil {
			return nil, err
		}
		if !found {
			if newHash == "" {
				return nil, invalid
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO files_accounts VALUES($1,$2)", a.User, newHash); err != nil {
				return nil, err
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO files_identity VALUES($1,$2,'{}')", a.User, encode(a))
			if err != nil {
				return nil, err
			}
		} else {
			if _, err = tx.ExecContext(ctx, "UPDATE files_identity SET policy=$1 WHERE username=$2", encode(a), a.User); err != nil {
				return nil, err
			}
			if err = revoke(ctx, tx, a.User); err != nil {
				return nil, err
			}
		}
		return object{}, audit(ctx, tx, actor, activity[op]+" · "+a.User)
	}
	return nil, invalid
}
