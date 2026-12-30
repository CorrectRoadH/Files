package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

func Schema() string {
	return `
CREATE TABLE IF NOT EXISTS files_identity_init(id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS files_identity(username TEXT PRIMARY KEY REFERENCES files_accounts(username) ON DELETE CASCADE, policy TEXT NOT NULL, security TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_groups(name TEXT PRIMARY KEY, rules TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_api_tokens(id TEXT PRIMARY KEY,username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,digest TEXT UNIQUE NOT NULL,label TEXT NOT NULL,expires BIGINT NOT NULL);
CREATE TABLE IF NOT EXISTS files_mcp_tokens(id TEXT PRIMARY KEY,username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,digest TEXT UNIQUE NOT NULL,label TEXT NOT NULL,expires BIGINT NOT NULL);
CREATE INDEX IF NOT EXISTS files_mcp_tokens_user ON files_mcp_tokens(username);
CREATE TABLE IF NOT EXISTS files_passkeys(id TEXT PRIMARY KEY,username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,credential TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_activity(id TEXT PRIMARY KEY,username TEXT NOT NULL,action TEXT NOT NULL,created BIGINT NOT NULL);
CREATE INDEX IF NOT EXISTS files_activity_time ON files_activity(created);
`
}

func MigrationTables() map[string][]string {
	return map[string][]string{
		"files_identity_init": {"id"}, "files_identity": {"username", "policy", "security"}, "files_groups": {"name", "rules"},
		"files_api_tokens": {"id", "username", "digest", "label", "expires"}, "files_mcp_tokens": {"id", "username", "digest", "label", "expires"}, "files_passkeys": {"id", "username", "credential"}, "files_activity": {"id", "username", "action", "created"},
	}
}

type Service struct {
	db                     *sql.DB
	root, origin, loopback string
	secure                 bool
	wa                     *webauthn.WebAuthn
	slots                  chan struct{}
	mu                     sync.Mutex
	flows                  map[string]flow
	failures               map[string]attempt
	oidcIssuer             string
	oidcProvider           any
	oidcExpires            time.Time
}

type Rule struct {
	Path []string `json:"path"`
	Deny []string `json:"deny"`
}

type policy struct {
	User     string   `json:"user"`
	Admin    bool     `json:"admin"`
	Disabled bool     `json:"disabled"`
	Root     []string `json:"root"`
	Grants   []string `json:"grants"`
	Groups   []string `json:"groups"`
	Rules    []Rule   `json:"rules"`
	Subject  string   `json:"subject"`
	Issuer   string   `json:"issuer"`
}

type Principal struct {
	Username               string
	Admin, ReadOnly, Token bool
	Root                   []string
	grants                 []string
	rules                  []Rule
}

var actions = []string{"read", "download", "write", "delete"}
var denied = errors.New("访问被拒绝")
var invalid = errors.New("请检查输入、目录和权限设置")

func validPath(path []string) bool {
	if len(path) > 64 {
		return false
	}
	for _, v := range path {
		if v == "" || v == "." || v == ".." || len(v) > 255 || !utf8.ValidString(v) || strings.ContainsAny(v, "/\\") || strings.IndexFunc(v, unicode.IsControl) >= 0 || strings.HasPrefix(v, ".files-") {
			return false
		}
	}
	return true
}

func (p Principal) Allow(path []string, action string) bool {
	if !validPath(path) || !slices.Contains(actions, action) {
		return false
	}
	if p.Admin {
		return true
	}
	if !slices.Contains(p.grants, action) {
		return false
	}
	for _, r := range p.rules {
		if len(r.Path) <= len(path) && slices.Equal(path[:len(r.Path)], r.Path) && slices.Contains(r.Deny, action) {
			return false
		}
	}
	return true
}

func (p Principal) Conservative() bool { return len(p.rules) > 0 }
func encode(x any) string {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func New(db *sql.DB) (*Service, error) {
	origin := strings.TrimSuffix(os.Getenv("FILES_PUBLIC_URL"), "/")
	var loopback string
	if origin == "" {
		port := os.Getenv("FILES_PORT")
		if port == "" {
			port = "8317"
		}
		origin = "http://localhost:" + port
		loopback = "http://127.0.0.1:" + port
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host || !(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()) != nil)) {
		return nil, errors.New("FILES_PUBLIC_URL 需要 HTTPS 域名、IP 地址或 localhost")
	}
	var wa *webauthn.WebAuthn
	if net.ParseIP(u.Hostname()) == nil {
		wa, err = webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Files", RPOrigins: []string{origin}, AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired}})
		if err != nil {
			return nil, err
		}
	}
	s := &Service{db: db, loopback: loopback, root: os.Getenv("FILES_ROOT"), origin: origin, secure: u.Scheme == "https", wa: wa, slots: make(chan struct{}, 4), flows: make(map[string]flow), failures: make(map[string]attempt)}
	if _, err = db.Exec(Schema()); err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT INTO files_identity_init VALUES('bootstrap') ON CONFLICT DO NOTHING")
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 1 {
		if _, err = tx.Exec("INSERT INTO files_identity SELECT username,$1,'{}' FROM files_accounts", encode(policy{Admin: true})); err != nil {
			return nil, err
		}
	}
	return s, tx.Commit()
}

type query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) Lookup(ctx context.Context, user string) (Principal, error) {
	return s.lookup(ctx, s.db, user)
}

func (s *Service) lookup(ctx context.Context, q query, user string) (Principal, error) {
	var raw string
	var a policy
	if q.QueryRowContext(ctx, "SELECT policy FROM files_identity WHERE username=$1", user).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &a) != nil || a.Disabled {
		return Principal{}, denied
	}
	a.User = user
	return s.principal(ctx, q, a)
}

func (s *Service) principal(ctx context.Context, q query, a policy) (Principal, error) {
	p := Principal{Username: a.User, Admin: a.Admin, Root: a.Root, grants: a.Grants, rules: a.Rules}
	if a.Admin {
		if len(a.Root)+len(a.Groups)+len(a.Rules) > 0 {
			return Principal{}, invalid
		}
		return p, nil
	}
	if len(a.Root) == 0 || !validPath(a.Root) || !filepath.IsAbs(s.root) || len(a.Groups) > 64 {
		return Principal{}, invalid
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return Principal{}, invalid
	}
	defer root.Close()
	for i := range a.Root {
		info, err := root.Lstat(filepath.Join(a.Root[:i+1]...))
		if err != nil || !info.IsDir() {
			return Principal{}, invalid
		}
	}
	for _, name := range a.Groups {
		var raw string
		var rules []Rule
		if q.QueryRowContext(ctx, "SELECT rules FROM files_groups WHERE name=$1", name).Scan(&raw) != nil || json.Unmarshal([]byte(raw), &rules) != nil {
			return Principal{}, invalid
		}
		p.rules = append(p.rules, rules...)
	}
	if !validRules(p.rules) {
		return Principal{}, invalid
	}
	p.ReadOnly = !p.Allow(nil, "write") && !p.Allow(nil, "delete")
	return p, nil
}

func validRules(rules []Rule) bool {
	for _, r := range rules {
		if !validPath(r.Path) || len(r.Deny) == 0 {
			return false
		}
		for _, d := range r.Deny {
			if !slices.Contains(actions, d) {
				return false
			}
		}
	}
	return true
}

// Serialize mutations across instances, including concurrent last-admin changes.
func (s *Service) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE files_identity_init SET id=id WHERE id='bootstrap'"); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

var maxActivityRows = 5000

type activityStore interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func recordActivity(ctx context.Context, db activityStore, user, action string) error {
	if _, err := db.ExecContext(ctx, "INSERT INTO files_activity VALUES($1,$2,$3,$4)", random(), user, action, time.Now().Unix()); err != nil {
		return err
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM files_activity").Scan(&count); err != nil || count <= maxActivityRows {
		return nil
	}
	_, err := db.ExecContext(ctx, "DELETE FROM files_activity WHERE id NOT IN (SELECT id FROM files_activity ORDER BY created DESC, id DESC LIMIT $1)", maxActivityRows)
	return err
}

func audit(ctx context.Context, tx *sql.Tx, user, action string) error {
	return recordActivity(ctx, tx, user, action)
}
