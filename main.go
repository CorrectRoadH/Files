package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	env := os.Getenv
	dbURL, driver := env("DATABASE_URL"), env("DATABASE_DRIVER")
	if len(os.Args) > 1 {
		if len(os.Args) != 4 || os.Args[1] != "migrate" || driver != "postgresql" {
			return errors.New("usage: DATABASE_DRIVER=postgresql files migrate /absolute/source.sqlite /absolute/backup.sqlite")
		}
		return offline(ctx, os.Args[2], os.Args[3], dbURL)
	}
	if err := defaultPaths(driver); err != nil {
		return err
	}
	dbURL = env("DATABASE_URL")
	rootPath, err := filepath.EvalSymlinks(env("FILES_ROOT"))
	if err != nil || !filepath.IsAbs(rootPath) || rootPath == "/" {
		return errors.New("select an absolute dedicated FILES_ROOT directory")
	}
	if driver == "" || driver == "sqlite" {
		dir, err := filepath.EvalSymlinks(filepath.Dir(dbURL))
		if err != nil || !filepath.IsAbs(dbURL) || dir == rootPath || strings.HasPrefix(dir, rootPath+"/") {
			return errors.New("set DATABASE_URL to an absolute file outside FILES_ROOT")
		}
		if info, err := os.Lstat(dbURL); err == nil && !info.Mode().IsRegular() {
			return errors.New("expected a regular database file")
		}
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	db, err := openDB(ctx, driver, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	app, err := newServer(db, Local{root})
	if err != nil {
		return err
	}
	defer app.close()
	if err = app.auth.Initialize(ctx, env("FILES_ADMIN"), env("FILES_PASSWORD")); err != nil {
		return err
	}
	if err = app.auth.EnsureOIDCAdmin(ctx, env("FILES_ADMIN"), env("FILES_OIDC_ISSUER"), env("FILES_OIDC_ADMIN_SUBJECT")); err != nil {
		return err
	}
	os.Unsetenv("FILES_PASSWORD")

	host := env("FILES_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := env("FILES_PORT")
	if port == "" {
		port = "8317"
	}
	listen, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	// Per-route read/write deadlines are enforced in server.handler() via
	// http.ResponseController so long media streams/transcodes and slow downloads
	// are not killed by a flat server-wide WriteTimeout.
	srv := http.Server{Handler: app.handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if srv.Shutdown(shutdown) != nil {
			srv.Close()
		}
	}()
	log.Printf("Files http://localhost:%d", listen.Addr().(*net.TCPAddr).Port)
	err = srv.Serve(listen)
	stop()
	<-done
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Only create the default directories. An explicitly configured mount must
// already exist, so a missing disk cannot silently redirect writes.
func defaultPaths(driver string) error {
	sqlite := driver == "" || driver == "sqlite"
	if os.Getenv("FILES_ROOT") != "" && (!sqlite || os.Getenv("DATABASE_URL") != "") {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return errors.New("set FILES_ROOT and DATABASE_URL or provide a home directory")
	}
	if os.Getenv("FILES_ROOT") == "" {
		dir := filepath.Join(home, "Files")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err := os.Setenv("FILES_ROOT", dir); err != nil {
			return err
		}
	}
	if sqlite && os.Getenv("DATABASE_URL") == "" {
		state := os.Getenv("XDG_STATE_HOME")
		if !filepath.IsAbs(state) {
			state = filepath.Join(home, ".local", "state")
		}
		dir := filepath.Join(state, "files")
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		return os.Setenv("DATABASE_URL", filepath.Join(dir, "files.sqlite"))
	}
	return nil
}

func offline(ctx context.Context, src, backup, dsn string) error {
	if !filepath.IsAbs(src) {
		return errors.New("absolute SQLite source required")
	}
	db, err := openSource(ctx, src)
	if err != nil {
		return err
	}
	defer db.Close()
	target, err := openDB(ctx, "postgresql", dsn)
	if err != nil {
		return err
	}
	defer target.Close()
	if err = migrate(ctx, db, target, backup); err != nil {
		return err
	}
	fmt.Println("Verified accounts, plugin packages and data. Sign in again on the target.")
	return nil
}
