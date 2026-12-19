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

	"github.com/CorrectRoadH/Files/plugins"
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
	if err = bootstrap(ctx, db, env("FILES_ADMIN"), env("FILES_PASSWORD")); err != nil {
		return err
	}
	os.Unsetenv("FILES_PASSWORD")
	bin := env("RCLONE_BIN")
	if bin == "" {
		bin = "rclone"
	}
	port := env("FILES_PORT")
	if port == "" {
		port = "8317"
	}
	listen, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return err
	}
	srv := http.Server{Handler: newServer(db, Local{root}, plugins.SMB{Binary: bin}).handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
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
	log.Printf("Files http://%s", listen.Addr())
	err = srv.Serve(listen)
	stop()
	<-done
	if !errors.Is(err, http.ErrServerClosed) {
		return err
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
	fmt.Println("Verified accounts and plugin data. Sign in again on the target.")
	return nil
}
