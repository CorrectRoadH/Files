package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/CorrectRoadH/Files/internal/documents"
	"github.com/CorrectRoadH/Files/internal/identity"
	"github.com/CorrectRoadH/Files/internal/sharing"
	"github.com/CorrectRoadH/Files/internal/uploads"
	"github.com/CorrectRoadH/Files/plugins"
)

//go:embed web/dist
var assets embed.FS

type server struct {
	uploads   *uploads.Manager
	stage     string
	db        *sql.DB
	local     Local
	auth      *identity.Service
	shares    *sharing.Service
	docs      documents.Service
	apps      *plugins.Manager
	adapters  map[string]adapter
	transport plugins.Transport
	jobs      *jobQueue
	slots     chan struct{}
	mutations sync.Mutex
	ctx       context.Context
	cancel    context.CancelFunc
	workers   sync.WaitGroup
}

func newServer(db *sql.DB, l Local) (*server, error) {
	adapters, e := configuredServices(l)
	if e != nil {
		return nil, e
	}
	auth, e := identity.New(db)
	if e != nil {
		return nil, e
	}
	shares, e := sharing.New(db, auth, l.root)
	if e != nil {
		return nil, e
	}
	stage, e := os.MkdirTemp("", "files-uploads-*")
	if e != nil {
		return nil, e
	}
	uploader, e := uploads.New(stage)
	if e != nil {
		os.Remove(stage)
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &server{adapters: adapters, uploads: uploader, stage: stage, db: db, local: l, auth: auth, shares: shares, apps: plugins.NewManager(db, os.Getenv("FILES_PLUGIN_ORIGINS")), transport: plugins.Transport{Binary: os.Getenv("RCLONE_BIN")}, jobs: newJobQueue(db), slots: make(chan struct{}, 8), ctx: ctx, cancel: cancel}, nil
}
func (s *server) close() {
	s.cancel()
	s.apps.Close()
	s.workers.Wait()
	s.uploads.Close()
	os.Remove(s.stage)
}

func randomID() string            { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func tokenHash(raw string) string { h := sha256.Sum256([]byte(raw)); return hex.EncodeToString(h[:]) }
func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	send(w, status, map[string]string{"error": msg})
}
func deny(w http.ResponseWriter)     { fail(w, 403, "没有此操作的权限") }
func badInput(w http.ResponseWriter) { fail(w, 400, "路径或参数无效") }
func decode(r *http.Request, out any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { send(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if s.db.PingContext(r.Context()) != nil {
			fail(w, 503, "database unavailable")
			return
		}
		send(w, 200, map[string]string{"status": "ready"})
	})
	s.auth.Register(mux)
	s.shares.Register(mux)
	mux.HandleFunc("POST /api/{action}", s.api)
	mux.HandleFunc("POST /api/providers/{id}/{action}", s.api)
	for _, group := range []string{"plugins", "library", "documents", "jobs", "workspace", "uploads"} {
		mux.HandleFunc("POST /api/"+group+"/{action}", s.api)
	}
	mux.HandleFunc("GET /api/media/{action}", s.media)
	static, _ := fs.Sub(assets, "web/dist")
	mux.Handle("GET /", http.FileServerFS(static))
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; frame-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}))
}

type account struct {
	identity.Principal
	local Local
}

func (s *server) scope(p identity.Principal) (account, error) {
	if !p.Admin && len(p.Root) == 0 || !localPath(p.Root) {
		return account{}, plugins.ErrDenied
	}
	root, e := s.local.directory(p.Root)
	if e != nil {
		return account{}, e
	}
	return account{p, Local{root}}, nil
}
func (a account) allow(path []string, action string) bool {
	if !localPath(path) || !a.Allow(path, action) {
		return false
	}
	for i := 0; i <= len(path); i++ {
		if !a.Allow(path[:i], "read") {
			return false
		}
	}
	return true
}
func (a account) rights(path []string) []string {
	out := []string{}
	for _, right := range []string{"read", "download", "write", "delete"} {
		if a.allow(path, right) {
			out = append(out, right)
		}
	}
	return out
}
func (a account) adminBrowser() bool { return a.Admin && !a.Token }
func (s *server) authenticate(w http.ResponseWriter, r *http.Request) (account, bool) {
	p, e := s.auth.Authenticate(r)
	if e != nil {
		fail(w, 401, "请登录")
		return account{}, false
	}
	a, e := s.scope(p)
	if e != nil {
		deny(w)
		return account{}, false
	}
	return a, true
}

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	action, id := r.PathValue("action"), r.PathValue("id")
	upload := id == "local" && action == "upload" || r.URL.Path == "/api/uploads/chunk"
	if upload && media != "application/octet-stream" || !upload && media != "application/json" || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		deny(w)
		return
	}
	if !upload && !strings.HasPrefix(r.URL.Path, "/api/documents/") {
		r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	}
	ctx := r.Context()
	if r.URL.Path == "/api/login" {
		if user, ok := s.auth.Login(w, r); ok {
			p, e := s.auth.Lookup(ctx, user)
			if e != nil {
				deny(w)
				return
			}
			s.session(ctx, w, p)
		}
		return
	}
	a, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	defer a.local.root.Close()
	switch r.URL.Path {
	case "/api/session":
		s.session(ctx, w, a.Principal)
		return
	case "/api/logout":
		c, e := r.Cookie("files_session")
		if a.Token || e != nil {
			deny(w)
			return
		}
		if _, e = s.db.ExecContext(ctx, "DELETE FROM files_sessions WHERE token=$1", tokenHash(c.Value)); e != nil {
			fail(w, 500, "退出失败")
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "files_session", Path: "/", HttpOnly: true, MaxAge: -1})
		send(w, 200, true)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 429, "请求较多，请稍后重试")
		return
	}
	switch r.Pattern {
	case "POST /api/documents/{action}":
		var path []string
		if action == "create" || action == "save" || action == "restore" {
			s.mutations.Lock()
			path = s.docs.Handle(w, r, a.local.root, a.allow)
			s.mutations.Unlock()
		} else {
			path = s.docs.Handle(w, r, a.local.root, a.allow)
		}
		if len(path) > 0 {
			event := "updated"
			if action == "create" {
				event = "created"
			}
			s.fileEvent(a, event, path, nil)
		}
	case "POST /api/library/{action}":
		s.library(w, r, a)
	case "POST /api/uploads/{action}":
		s.chunks(w, r, a)
	case "POST /api/workspace/{action}":
		s.workspace(w, r, a)
	case "POST /api/jobs/{action}":
		s.jobAPI(w, r, a)
	case "POST /api/plugins/{action}":
		if !a.adminBrowser() {
			deny(w)
			return
		}
		s.pluginAPI(w, r, a)
	case "POST /api/providers/{id}/{action}":
		if upload {
			s.upload(w, r, a)
			return
		}
		var in plugins.Input
		if !decode(r, &in) || !plugins.ValidPath(in.Path) || !localPath(in.Destination) {
			badInput(w)
			return
		}
		if id == "local" {
			s.localAPI(w, r, a, in)
			return
		}
		if !a.adminBrowser() {
			deny(w)
			return
		}
		s.remoteAPI(w, r, a, id, in)
	default:
		fail(w, 404, "接口不存在")
	}
}

func (s *server) session(ctx context.Context, w http.ResponseWriter, p identity.Principal) {
	a := account{Principal: p}
	cap := s.local.Info()
	cap.Writable = a.allow(nil, "write")
	caps := []plugins.Capability{cap}
	apps := []plugins.Installed{}
	if a.adminBrowser() {
		var e error
		apps, e = s.apps.Installed(ctx, p.Username)
		if e != nil {
			fail(w, 500, "无法加载插件")
			return
		}
		for _, app := range apps {
			if !app.Enabled {
				continue
			}
			locations, e := s.apps.Data(p.Username, app.ID, app.Revision).Locations(ctx)
			if e != nil {
				fail(w, 500, "无法读取插件配置")
				return
			}
			caps = append(caps, plugins.Capability{ID: app.ID, Label: app.Name, Manifest: &app.Manifest, Enabled: true, Configurable: len(app.Fields) > 0 || app.Provider, Locations: locations, Importable: app.Provider, Revision: app.Revision})
		}
	}
	send(w, 200, map[string]any{"user": p.Username, "admin": a.adminBrowser(), "providers": caps, "apps": apps, "canRemember": a.adminBrowser() && plugins.CanRemember(), "rights": a.rights(nil), "restricted": a.Conservative()})
}

func pluginFailure(w http.ResponseWriter, e error) {
	switch {
	case errors.Is(e, plugins.ErrStale):
		fail(w, 409, e.Error())
	case errors.Is(e, plugins.ErrDenied):
		deny(w)
	case errors.Is(e, plugins.ErrUnavailable), errors.Is(e, plugins.ErrQuota), errors.Is(e, plugins.ErrSecret):
		fail(w, 422, e.Error())
	case errors.Is(e, context.Canceled), errors.Is(e, context.DeadlineExceeded):
		fail(w, 408, "插件请求已取消或超时")
	default:
		fail(w, 422, "插件操作失败，请检查来源、版本、输入和权限")
	}
}
