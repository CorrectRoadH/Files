package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/internal/identity"
	"github.com/CorrectRoadH/Files/plugins"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

const schema = `
CREATE TABLE IF NOT EXISTS files_accounts (username TEXT PRIMARY KEY, password_hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_sessions (token TEXT PRIMARY KEY, username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE, expires BIGINT NOT NULL);
CREATE INDEX IF NOT EXISTS files_expiry ON files_sessions(expires);
CREATE TABLE IF NOT EXISTS files_mcp_settings (id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_plugin_data (
 username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,
 plugin TEXT NOT NULL, name TEXT NOT NULL, value TEXT NOT NULL,
 PRIMARY KEY (username,plugin,name)
);`

func openDB(ctx context.Context, driver, dsn string) (*sql.DB, error) {
	switch driver {
	case "", "sqlite":
		driver = "sqlite3"
		if dsn == "" || !filepath.IsAbs(dsn) {
			return nil, errors.New("use an absolute SQLite file path")
		}
		f, err := os.OpenFile(dsn, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		f.Close()
		u := url.URL{Scheme: "file", Path: dsn, RawQuery: "_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_txlock=immediate"}
		dsn = u.String()
	case "postgresql":
		if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
			return nil, errors.New("DATABASE_URL must be a PostgreSQL URL")
		}
		driver = "pgx"
	default:
		return nil, errors.New("unknown DATABASE_DRIVER")
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, errors.New("invalid database configuration")
	}
	db.SetMaxOpenConns(8)
	if driver == "sqlite3" {
		db.SetMaxOpenConns(1)
		if _, err := db.ExecContext(ctx, "PRAGMA temp_store=MEMORY; PRAGMA cache_size=-16000;"); err != nil {
			db.Close()
			return nil, errors.New("cannot initialize Files database, check connection and schema privileges")
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err == nil {
		if _, err = tx.ExecContext(ctx, schema+identity.Schema()+plugins.Schema+jobsSchema); err == nil {
			// Retire the built-in official clipboard plugin now that Copy Path is native.
			_, err = tx.ExecContext(ctx, `DELETE FROM files_extensions WHERE id='clipboard' AND source=$1`, plugins.Official)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
	}
	if err != nil {
		db.Close()
		return nil, errors.New("cannot initialize Files database, check connection and schema privileges")
	}
	return db, nil
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

type scopedStore struct {
	db           *sql.DB
	user, plugin string
}

func (s scopedStore) Get(ctx context.Context, k string, out any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM files_plugin_data WHERE username=$1 AND plugin=$2 AND name=$3", s.user, s.plugin, k).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s scopedStore) Set(ctx context.Context, k string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil || !identifier.MatchString(k) || len(raw) > 16384 {
		return errors.New("invalid plugin record")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM files_plugin_data WHERE username=$1 AND plugin=$2 AND name<>$3", s.user, s.plugin, k).Scan(&n); err != nil {
		return err
	}
	if n >= 64 {
		return errors.New("plugin quota exceeded")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO files_plugin_data(username,plugin,name,value) VALUES ($1,$2,$3,$4)
 ON CONFLICT(username,plugin,name) DO UPDATE SET value=excluded.value`, s.user, s.plugin, k, string(raw))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s scopedStore) Delete(ctx context.Context, k string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM files_plugin_data WHERE username=$1 AND plugin=$2 AND name=$3", s.user, s.plugin, k)
	return err
}

// migrate copies durable data from a stopped Files SQLite database. VACUUM INTO
// creates a consistent backup including committed pages still in the WAL.

func migrate(ctx context.Context, src, dst *sql.DB, backup string) error {
	if !filepath.IsAbs(backup) {
		return errors.New("absolute backup path required")
	}
	f, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	f.Close()
	if _, err = src.ExecContext(ctx, "VACUUM INTO ?", backup); err != nil {
		return err
	}
	snapshot, err := openSource(ctx, backup)
	if err != nil {
		return err
	}
	defer snapshot.Close()
	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	tables := map[string][]string{
		"files_accounts":     {"username", "password_hash"},
		"files_plugin_data":  {"username", "plugin", "name", "value"},
		"files_jobs":         {"id", "username", "created", "data"},
		"files_mcp_settings": {"id", "data"},
	}
	order := []string{"files_accounts", "files_plugin_data", "files_jobs", "files_mcp_settings"}
	var companions []string
	for _, group := range []map[string][]string{identity.MigrationTables(), plugins.MigrationTables()} {
		for name, cols := range group {
			tables[name] = cols
			companions = append(companions, name)
		}
	}
	sort.Strings(companions)
	order = append(order, companions...)
	// All identifiers come from the host's static schema, never from the source file.
	if _, err = tx.ExecContext(ctx, "LOCK TABLE "+strings.Join(order, ",")+",files_sessions IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	var n int
	for _, name := range append(order, "files_sessions") {
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil || n != 0 {
			return errors.New("destination must be empty")
		}
	}
	var identityTables int
	if err = snapshot.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('files_identity','files_identity_init')").Scan(&identityTables); err != nil || identityTables == 1 {
		return errors.New("incomplete account metadata")
	}
	if identityTables == 2 {
		if err = snapshot.QueryRowContext(ctx, "SELECT count(*) FROM files_identity").Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			if err = snapshot.QueryRowContext(ctx, "SELECT count(*) FROM files_identity_init WHERE id='bootstrap'").Scan(&n); err != nil || n != 1 {
				return errors.New("missing account initialization state")
			}
		}
	}
	for _, name := range order {
		if err = snapshot.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n); err != nil {
			return err
		}
		if n == 0 && name != "files_accounts" && name != "files_plugin_data" {
			if _, required := identity.MigrationTables()[name]; required && identityTables > 0 && name != "files_mcp_tokens" {
				return errors.New("incomplete identity schema")
			}
			continue
		}
		cols := tables[name]
		params, check := []string{}, []string{}
		for i, col := range cols {
			tag := "$" + strconv.Itoa(i+1)
			params = append(params, tag)
			check = append(check, col+"="+tag)
		}
		fields := strings.Join(cols, ",")
		rows, e := snapshot.QueryContext(ctx, "SELECT "+fields+" FROM "+name)
		if e != nil {
			return e
		}
		count := 0
		for rows.Next() {
			args, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range args {
				ptrs[i] = &args[i]
			}
			if err = rows.Scan(ptrs...); err != nil {
				rows.Close()
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO "+name+"("+fields+") VALUES("+strings.Join(params, ",")+")", args...); err != nil {
				rows.Close()
				return fmt.Errorf("copying %s failed: %w", name, err)
			}
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+name+" WHERE "+strings.Join(check, " AND "), args...).Scan(&n); err != nil || n != 1 {
				rows.Close()
				return fmt.Errorf("verification failed for %s", name)
			}
			count++
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil || n != count {
			return fmt.Errorf("row count mismatch for %s", name)
		}
	}
	return tx.Commit()
}

func openSource(ctx context.Context, src string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: src, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var n int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM files_accounts").Scan(&n) != nil || n == 0 {
		db.Close()
		return nil, errors.New("expected populated Files SQLite database")
	}
	return db, nil
}

func recordScheduleActivity(ctx context.Context, db *sql.DB, key plugins.ScheduleKey, outcome string) error {
	action := "Plugin schedule " + key.Plugin + "/" + key.ID + " " + outcome
	if _, err := db.ExecContext(ctx, "INSERT INTO files_activity(id,username,action,created) VALUES($1,$2,$3,$4)",
		randomID(), key.User, action, time.Now().Unix()); err != nil {
		return err
	}
	var count int
	const maxRows = 5000
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM files_activity").Scan(&count); err != nil || count <= maxRows {
		return err
	}
	_, err := db.ExecContext(ctx, "DELETE FROM files_activity WHERE id NOT IN (SELECT id FROM files_activity ORDER BY created DESC,id DESC LIMIT $1)", maxRows)
	return err
}
