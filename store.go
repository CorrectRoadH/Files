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
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

const schema = `
CREATE TABLE IF NOT EXISTS files_accounts (username TEXT PRIMARY KEY, password_hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS files_sessions (token TEXT PRIMARY KEY, username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE, expires BIGINT NOT NULL);
CREATE INDEX IF NOT EXISTS files_expiry ON files_sessions(expires);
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
		u := url.URL{Scheme: "file", Path: dsn, RawQuery: "_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL&_txlock=immediate"}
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
	}
	tx, err := db.BeginTx(ctx, nil)
	if err == nil {
		if _, err = tx.ExecContext(ctx, schema); err == nil {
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

func bootstrap(ctx context.Context, db *sql.DB, user, password string) error {
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM files_accounts").Scan(&n); err != nil || n > 0 {
		return err
	}
	if !identifier.MatchString(user) || len(password) < 12 || len(password) > 72 {
		return errors.New("first run needs FILES_ADMIN and FILES_PASSWORD (12–72 bytes)")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO files_accounts VALUES ($1,$2)", user, string(hash))
	return err
}

// Store is bound by the host. An adapter cannot select a different user or plugin.
type Store interface {
	Get(context.Context, string, any) (bool, error)
	Set(context.Context, string, any) error
	Delete(context.Context, string) error
}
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
	if _, err = tx.ExecContext(ctx, "LOCK TABLE files_accounts,files_plugin_data IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM files_accounts").Scan(&n); err != nil || n != 0 {
		return errors.New("destination must be empty")
	}
	for _, table := range []struct {
		query, insert, check string
		columns              int
	}{
		{"SELECT username,password_hash FROM files_accounts", "INSERT INTO files_accounts VALUES($1,$2)", "SELECT count(*) FROM files_accounts WHERE username=$1 AND password_hash=$2", 2},
		{"SELECT username,plugin,name,value FROM files_plugin_data", "INSERT INTO files_plugin_data VALUES($1,$2,$3,$4)", "SELECT count(*) FROM files_plugin_data WHERE username=$1 AND plugin=$2 AND name=$3 AND value=$4", 4},
	} {
		rows, err := snapshot.QueryContext(ctx, table.query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			args := make([]any, table.columns)
			for i := range args {
				args[i] = new(string)
			}
			if err = rows.Scan(args...); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, table.insert, args...); err != nil {
				return err
			}
			if err = tx.QueryRowContext(ctx, table.check, args...).Scan(&n); err != nil || n != 1 {
				return fmt.Errorf("verification failed for %s", table.query)
			}
		}
		if err = rows.Err(); err != nil {
			return err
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
