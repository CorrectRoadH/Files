package plugins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const Schema = `
CREATE TABLE IF NOT EXISTS files_sources (
 username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,
 source TEXT NOT NULL, catalog TEXT NOT NULL, checked BIGINT NOT NULL,
 PRIMARY KEY(username,source)
);
CREATE TABLE IF NOT EXISTS files_extensions (
 username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,
 id TEXT NOT NULL, source TEXT NOT NULL, descriptor TEXT NOT NULL, script TEXT NOT NULL,
 enabled BIGINT NOT NULL, revision TEXT NOT NULL, PRIMARY KEY(username,id)
);
CREATE TABLE IF NOT EXISTS files_documents (
 username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,
 plugin TEXT NOT NULL, bucket TEXT NOT NULL, name TEXT NOT NULL,
 value TEXT NOT NULL, expires BIGINT NOT NULL,
 PRIMARY KEY(username,plugin,bucket,name)
);
CREATE INDEX IF NOT EXISTS files_documents_ttl ON files_documents(expires);
`

func MigrationTables() map[string][]string {
	return map[string][]string{
		"files_sources":    {"username", "source", "catalog", "checked"},
		"files_extensions": {"username", "id", "source", "descriptor", "script", "enabled", "revision"},
		"files_documents":  {"username", "plugin", "bucket", "name", "value", "expires"},
	}
}

type Manager struct {
	db          *sql.DB
	client      http.Client
	origins     []string
	devDir      string
	mu          sync.Mutex
	active      map[scope]*instance
	commitCache map[string]commitCacheEntry
	headCommits map[headCommitKey]headCommitEntry
	legacyBase  map[legacyBaseKey]string
}
type scope struct{ user, id string }
type instance struct {
	revision string
	program  *Program
	ctx      context.Context
	cancel   context.CancelFunc
}
type Retained struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Revision string `json:"revision"`
}

type descriptor struct {
	Package
	Probe           *bool  `json:"probe,omitempty"`
	InstalledCommit string `json:"installedCommit,omitempty"`
	InstalledAt     int64  `json:"installedAt,omitempty"`
}

type Installed struct {
	Package
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Enabled  bool   `json:"enabled"`
	Probe    bool   `json:"probe"`
	Damaged  bool   `json:"damaged,omitempty"`
}
type Change struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Enabled  bool   `json:"enabled"`
	Erase    bool   `json:"erase"`
	Token    string `json:"token"`
}

func NewManager(db *sql.DB, origins string) *Manager {
	devDir := strings.TrimSpace(os.Getenv("FILES_PLUGIN_DEV"))
	if devDir != "" {
		if abs, err := filepath.Abs(devDir); err == nil {
			if st, err := os.Stat(abs); err == nil && st.IsDir() {
				devDir = abs
			} else {
				devDir = ""
			}
		} else {
			devDir = ""
		}
	}
	return &Manager{db: db, client: http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		origins: strings.FieldsFunc(origins, func(r rune) bool { return r == ',' || r == ' ' }), devDir: devDir, active: make(map[scope]*instance)}
}
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.active {
		m.cancel(k)
	}
}
func (m *Manager) cancel(k scope) {
	if old := m.active[k]; old != nil {
		old.cancel()
		delete(m.active, k)
	}
}

func (m *Manager) Sources(ctx context.Context, user string) ([]string, error) {
	rows, e := m.db.QueryContext(ctx, "SELECT source FROM files_sources WHERE username=$1 ORDER BY source", user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	urls := []string{Official}
	if m.devDir != "" {
		urls = append(urls, LocalDev)
	}
	for rows.Next() {
		var u string
		if e := rows.Scan(&u); e != nil {
			return nil, e
		}
		if u != Official && u != LocalDev {
			urls = append(urls, u)
		}
	}
	return urls, rows.Err()
}
func (m *Manager) Source(ctx context.Context, user, source string, remove bool) error {
	u, e := Normalize(source, m.origins)
	if e != nil || u == Official || u == LocalDev {
		return invalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if remove {
		_, e = m.db.ExecContext(ctx, "DELETE FROM files_sources WHERE username=$1 AND source=$2", user, u)
	} else {
		urls, err := m.Sources(ctx, user)
		if err != nil || len(urls) >= 12 {
			return invalid
		}
		_, e = m.db.ExecContext(ctx, "INSERT INTO files_sources VALUES($1,$2,'',0) ON CONFLICT DO NOTHING", user, u)
	}
	return e
}

func (m *Manager) Catalog(ctx context.Context, user, source, token string, refresh bool) (Source, error) {
	out := Source{URL: source, Official: source == Official || source == LocalDev, Packages: []Listing{}}
	u, e := Normalize(source, m.origins)
	if e != nil || source != u || (u == LocalDev && m.devDir == "") {
		return out, invalid
	}
	var cached string
	e = m.db.QueryRowContext(ctx, "SELECT catalog,checked FROM files_sources WHERE username=$1 AND source=$2", user, u).Scan(&cached, &out.Checked)
	if e != nil && (!out.Official || !errors.Is(e, sql.ErrNoRows)) {
		return out, invalid
	}
	if refresh || (u == LocalDev && cached == "") {
		data, err := m.download(ctx, u, "", token, maxCatalog)
		if err == nil {
			_, err = parse(data)
		}
		if err != nil {
			out.Error = ErrUnavailable.Error()
			if errors.Is(err, invalid) {
				out.Error = invalid.Error()
			}
		} else {
			now := time.Now().Unix()
			var res sql.Result
			if out.Official {
				res, e = m.db.ExecContext(ctx, `INSERT INTO files_sources VALUES($1,$2,$3,$4) ON CONFLICT(username,source) DO UPDATE SET catalog=excluded.catalog, checked=excluded.checked`, user, u, string(data), now)
			} else {
				res, e = m.db.ExecContext(ctx, `UPDATE files_sources SET catalog=$1,checked=$2 WHERE username=$3 AND source=$4`, string(data), now, user, u)
			}
			if e != nil {
				return out, e
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return out, invalid
			}
			cached, out.Checked = string(data), now
			m.invalidateCommitCache()
		}
	}
	if cached == "" {
		return out, nil
	}
	packages, e := parse([]byte(cached))
	if e != nil {
		return out, e
	}
	installed, err := m.Installed(ctx, user)
	if err != nil {
		return out, err
	}
	retained, err := m.Retained(ctx, user)
	if err != nil {
		return out, err
	}
	for _, p := range packages {
		entry := Listing{Package: p, Source: u, Revision: p.Revision(u)}
		entry.Conflict = slices.ContainsFunc(retained, func(old Retained) bool { return old.ID == p.ID && old.Source != u })
		for _, item := range installed {
			if item.ID == p.ID {
				entry.Conflict = item.Source != u
				if !entry.Conflict {
					entry.Installed = item.Version
					entry.Update = entry.Revision != item.Revision || (item.Damaged && entry.Revision == item.Revision)
				}
			}
		}
		out.Packages = append(out.Packages, entry)
	}
	return out, nil
}

// Retained entries reserve their namespace until their owner explicitly
// erases them. A different source cannot inherit a former app's secrets.
func (m *Manager) Retained(ctx context.Context, user string) ([]Retained, error) {
	rows, err := m.db.QueryContext(ctx, "SELECT id,source,revision FROM files_extensions WHERE username=$1 AND descriptor='' ORDER BY id", user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Retained{}
	for rows.Next() {
		var r Retained
		if err := rows.Scan(&r.ID, &r.Source, &r.Revision); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *Manager) Installed(ctx context.Context, user string) ([]Installed, error) {
	rows, e := m.db.QueryContext(ctx, `SELECT id,source,descriptor,script,enabled,revision FROM files_extensions WHERE username=$1 AND descriptor<>'' ORDER BY id`, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []Installed{}
	for rows.Next() {
		var d Installed
		var id, desc, code string
		var enabled int
		if e := rows.Scan(&id, &d.Source, &desc, &code, &enabled, &d.Revision); e != nil {
			return nil, e
		}
		var record descriptor
		err := json.Unmarshal([]byte(desc), &record)
		d.Package = record.Package
		d.Probe = record.Probe == nil || *record.Probe
		d.Damaged = err != nil || d.ID != id || !d.valid() || d.Revision != d.RevisionForSource() || Digest(code) != d.SHA256
		if d.Damaged {
			d.ID = id
			if d.Name == "" {
				d.Name = id
			}
		}
		d.Enabled = enabled == 1 && !d.Damaged
		list = append(list, d)
	}
	return list, rows.Err()
}
func (d Installed) RevisionForSource() string { return d.Package.Revision(d.Source) }

func (m *Manager) Install(ctx context.Context, user string, c Change) error {
	if !idPattern.MatchString(c.ID) || !digestRE.MatchString(c.Revision) {
		return invalid
	}
	catalog, e := m.Catalog(ctx, user, c.Source, "", false)
	if e != nil {
		return e
	}
	var p Package
	for _, item := range catalog.Packages {
		if item.ID == c.ID && !item.Conflict && item.Revision == c.Revision {
			p = item.Package
			break
		}
	}
	if p.ID == "" {
		return ErrStale
	}
	data, e := m.download(ctx, c.Source, p.File, c.Token, MaxScript)
	if e != nil {
		return e
	}
	program, e := compile(ctx, p, string(data))
	if e != nil {
		return e
	}
	installedCommit := m.resolveInstallCommit(ctx, user, c.Source, p, c.Revision, c.Token)
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, e := m.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var cached string
	if tx.QueryRowContext(ctx, "SELECT catalog FROM files_sources WHERE username=$1 AND source=$2", user, c.Source).Scan(&cached) != nil {
		return ErrStale
	}
	all, e := parse([]byte(cached))
	if e != nil || !slices.ContainsFunc(all, func(p Package) bool { return p.ID == c.ID && p.Revision(c.Source) == c.Revision }) {
		return ErrStale
	}
	var source, previous, revision string
	var oldDesc descriptor
	err := tx.QueryRowContext(ctx, `SELECT source,descriptor,revision FROM files_extensions WHERE username=$1 AND id=$2`, user, c.ID).Scan(&source, &previous, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if source != c.Source {
			return ErrStale
		}
		if previous != "" && json.Unmarshal([]byte(previous), &oldDesc) != nil && revision != c.Revision {
			return ErrStale
		}
	} else {
		var n int
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM files_extensions WHERE username=$1", user).Scan(&n); e != nil || n >= 128 {
			return invalid
		}
	}
	installedAt := time.Now().Unix()
	if previous != "" && revision == c.Revision {
		if installedCommit == "" {
			installedCommit = oldDesc.InstalledCommit
		}
		if installedCommit == oldDesc.InstalledCommit && oldDesc.InstalledAt > 0 {
			installedAt = oldDesc.InstalledAt
		}
	}
	probe := program.Has("matches")
	raw, _ := json.Marshal(descriptor{
		Package:         p,
		Probe:           &probe,
		InstalledCommit: installedCommit,
		InstalledAt:     installedAt,
	})
	_, e = tx.ExecContext(ctx, `INSERT INTO files_extensions(username,id,source,descriptor,script,enabled,revision) VALUES($1,$2,$3,$4,$5,1,$6)
 ON CONFLICT(username,id) DO UPDATE SET descriptor=excluded.descriptor,script=excluded.script,revision=excluded.revision,enabled=CASE WHEN files_extensions.descriptor='' THEN 1 ELSE files_extensions.enabled END`, user, c.ID, c.Source, string(raw), string(data), c.Revision)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e == nil {
		m.cancel(scope{user, c.ID})
	}
	return e
}
func (m *Manager) Change(ctx context.Context, user, op string, c Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !idPattern.MatchString(c.ID) || !digestRE.MatchString(c.Revision) {
		return invalid
	}
	tx, e := m.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	args := []any{user, c.ID, c.Revision}
	query := " WHERE username=$1 AND id=$2 AND revision=$3"
	switch op {
	case "enable":
		flag := 0
		if c.Enabled {
			flag = 1
		}
		args = []any{flag, user, c.ID, c.Revision}
		query = "UPDATE files_extensions SET enabled=$1 WHERE username=$2 AND id=$3 AND revision=$4 AND descriptor<>''"
	case "remove", "erase-retained":
		if op == "erase-retained" {
			query += " AND descriptor=''"
			c.Erase = true
		} else {
			query += " AND descriptor<>''"
		}
		if c.Erase {
			query = "DELETE FROM files_extensions" + query
			for _, table := range []string{"files_documents", "files_plugin_data"} {
				if _, e = tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE username=$1 AND plugin=$2", user, c.ID); e != nil {
					return e
				}
			}
		} else {
			query = "UPDATE files_extensions SET descriptor='',script='',enabled=0" + query
		}
	default:
		return invalid
	}
	res, e := tx.ExecContext(ctx, query, args...)
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStale
	}
	if e = tx.Commit(); e == nil {
		m.cancel(scope{user, c.ID})
	}
	return e
}

// Acquire ties in-flight calls to both their request and the installed revision.
func (m *Manager) Acquire(ctx context.Context, user, id, revision string) (*Program, context.Context, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := scope{user, id}
	var source, desc, script, actual string
	e := m.db.QueryRowContext(ctx, "SELECT source,descriptor,script,revision FROM files_extensions WHERE username=$1 AND id=$2 AND enabled=1", user, id).Scan(&source, &desc, &script, &actual)
	var p Package
	if e != nil || actual != revision || json.Unmarshal([]byte(desc), &p) != nil || p.ID != id || p.Revision(source) != actual || !p.valid() || Digest(script) != p.SHA256 {
		return nil, nil, nil, ErrStale
	}
	a := m.active[key]
	if a == nil || a.revision != actual {
		m.cancel(key)
		program, err := compile(ctx, p, script)
		if err != nil {
			return nil, nil, nil, err
		}
		life, cancel := context.WithCancel(context.Background())
		a = &instance{actual, program, life, cancel}
		m.active[key] = a
	}
	c, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(a.ctx, cancel)
	return a.program, c, func() { stop(); cancel() }, nil
}

// ThumbnailPlugin returns the first installed, enabled, non-damaged plugin for
// user whose Thumbnails manifest list matches ext (case-insensitive, without dot).
func (m *Manager) ThumbnailPlugin(ctx context.Context, user, ext string) (Installed, bool, error) {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if ext == "" {
		return Installed{}, false, nil
	}
	apps, err := m.Installed(ctx, user)
	if err != nil {
		return Installed{}, false, err
	}
	for _, app := range apps {
		if !app.Enabled || app.Damaged {
			continue
		}
		for _, t := range app.Thumbnails {
			if strings.EqualFold(strings.TrimPrefix(t, "."), ext) {
				return app, true, nil
			}
		}
	}
	return Installed{}, false, nil
}
func (p *Program) Manifest() sdk.Manifest { return p.manifest }
