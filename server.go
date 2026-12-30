package main

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/internal/documents"
	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/identity"
	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/internal/uploads"
	"github.com/CorrectRoadH/Files/plugins"
)

//go:embed web/dist
var assets embed.FS

type server struct {
	uploads        *uploads.Manager
	stage          string
	db             *sql.DB
	local          Local
	searchIndex    *library.SearchIndex
	auth           *identity.Service
	docs           documents.Service
	apps           *plugins.Manager
	pluginSessions plugins.Sessions
	adapters       map[string]adapter
	transport      plugins.Transport
	vaults         *vaultManager
	vaultPurged    sync.Map
	jobs           *jobQueue
	slots          chan struct{}
	heavySlots     chan struct{}
	mutations      sync.Mutex
	ctx            context.Context
	cancel         context.CancelFunc
	workers        sync.WaitGroup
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
	stage := strings.TrimSpace(os.Getenv("FILES_UPLOAD_DIR"))
	uploader, e := uploads.New(stage)
	if e != nil {
		return nil, e
	}
	uploader.CleanStale(l.root)
	searchIndex := library.NewSearchIndex(l.root)
	searchIndex.Start()
	ctx, cancel := context.WithCancel(context.Background())
	s := &server{
		adapters:    adapters,
		uploads:     uploader,
		stage:       stage,
		db:          db,
		local:       l,
		searchIndex: searchIndex,
		auth:        auth,
		apps:        plugins.NewManager(db, os.Getenv("FILES_PLUGIN_ORIGINS")),
		transport:   plugins.Transport{Binary: os.Getenv("RCLONE_BIN")},
		vaults:      newVaultManager(),
		jobs:        newJobQueue(db),
		slots:       make(chan struct{}, 16),
		heavySlots:  make(chan struct{}, 4),
		ctx:         ctx,
		cancel:      cancel,
	}
	s.workers.Go(s.scheduleLoop)
	return s, nil
}
func (s *server) close() {
	s.cancel()
	if s.searchIndex != nil {
		s.searchIndex.Close()
	}
	s.vaults.Close()
	s.apps.Close()
	s.workers.Wait()
	s.uploads.Close()
}

func (s *server) acquireHeavySlot() (func(), bool) {
	select {
	case s.heavySlots <- struct{}{}:
		return func() { <-s.heavySlots }, true
	default:
		return nil, false
	}
}

func randomID() string            { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func tokenHash(raw string) string { h := sha256.Sum256([]byte(raw)); return hex.EncodeToString(h[:]) }

// Thin delegates for sibling package-main files outside this refactor.
func send(w http.ResponseWriter, status int, v any)      { httpx.Send(w, status, v) }
func fail(w http.ResponseWriter, status int, msg string) { httpx.Fail(w, status, msg) }
func deny(w http.ResponseWriter)                         { httpx.Deny(w) }
func badInput(w http.ResponseWriter)                     { httpx.BadInput(w) }
func decode(r *http.Request, out any) bool               { return httpx.Decode(r, out) }

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { httpx.Send(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if s.db.PingContext(r.Context()) != nil {
			httpx.Fail(w, 503, "database unavailable")
			return
		}
		httpx.Send(w, 200, map[string]string{"status": "ready"})
	})
	s.auth.Register(mux)
	mcpHandler := s.mcpHandler(mux)
	mux.HandleFunc("POST /api/{action}", s.api)
	mux.HandleFunc("POST /api/providers/{id}/{action}", s.api)
	for _, group := range []string{"plugins", "library", "documents", "jobs", "workspace", "uploads", "mcp"} {
		mux.HandleFunc("POST /api/"+group+"/{action}", s.api)
	}
	mux.HandleFunc("GET /api/media/{action}", s.media)
	static, _ := fs.Sub(assets, "web/dist")
	mux.HandleFunc("GET /plugin-custom-frame", customFrame)
	mux.Handle("GET /", http.FileServerFS(static))
	originProtection := http.NewCrossOriginProtection()
	// The bearer-only MCP endpoint applies its own configured Origin policy.
	originProtection.AddInsecureBypassPattern("/mcp")
	return originProtection.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; connect-src 'self' blob:; style-src 'self' 'unsafe-inline' blob:; font-src 'self' blob: data:; img-src 'self' blob: data:; media-src 'self' blob:; frame-src 'self'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		applyRouteDeadlines(w, r)
		if r.URL.EscapedPath() == "/mcp" {
			mcpHandler.ServeHTTP(w, r)
			return
		}
		if shouldGzipRequest(r) {
			gzw := newGzipResponseWriter(w)
			defer gzw.Close()
			mux.ServeHTTP(gzw, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

const gzipMinBytes = 1024

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func shouldGzipRequest(r *http.Request) bool {
	if r.Method == http.MethodHead || r.Header.Get("Range") != "" {
		return false
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/media/") ||
		p == "/api/library/zip" ||
		p == "/api/library/search-stream" ||
		p == "/api/providers/local/read" ||
		(strings.HasPrefix(p, "/api/providers/") && strings.HasSuffix(p, "/read")) {
		return false
	}
	return acceptsGzip(r.Header.Get("Accept-Encoding"))
}

func acceptsGzip(header string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		coding, params, hasParams := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		if !hasParams {
			return true
		}
		q := 1.0
		for _, param := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(param, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		return q > 0
	}
	return false
}

func isCompressibleMIME(contentType string) bool {
	if contentType == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mt = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	switch strings.ToLower(mt) {
	case "application/json",
		"text/html",
		"text/css",
		"text/javascript",
		"application/javascript",
		"text/plain",
		"image/svg+xml",
		"application/xml",
		"text/xml":
		return true
	default:
		return false
	}
}

func addVaryAcceptEncoding(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

type gzipMode uint8

const (
	gzipUndecided gzipMode = iota
	gzipEnabled
	gzipPlain
)

type gzipResponseWriter struct {
	http.ResponseWriter
	mode        gzipMode
	status      int
	wroteHeader bool
	buf         []byte
	gz          *gzip.Writer
}

func newGzipResponseWriter(w http.ResponseWriter) *gzipResponseWriter {
	return &gzipResponseWriter{ResponseWriter: w}
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.status = code
	g.wroteHeader = true
	if code < 200 || code == http.StatusNoContent || code == http.StatusNotModified || g.Header().Get("Content-Encoding") != "" {
		g.mode = gzipPlain
		g.ResponseWriter.WriteHeader(code)
		return
	}
	ct := g.Header().Get("Content-Type")
	if ct != "" && !isCompressibleMIME(ct) {
		g.mode = gzipPlain
		g.ResponseWriter.WriteHeader(code)
		return
	}
}

func (g *gzipResponseWriter) startPlain() {
	g.mode = gzipPlain
	if g.wroteHeader {
		g.ResponseWriter.WriteHeader(g.status)
	}
	if len(g.buf) > 0 {
		_, _ = g.ResponseWriter.Write(g.buf)
		g.buf = nil
	}
}

func (g *gzipResponseWriter) startGzip() error {
	g.mode = gzipEnabled
	h := g.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	addVaryAcceptEncoding(h)
	status := g.status
	if !g.wroteHeader {
		status = http.StatusOK
		g.wroteHeader = true
	}
	g.ResponseWriter.WriteHeader(status)
	gw := gzipWriterPool.Get().(*gzip.Writer)
	gw.Reset(g.ResponseWriter)
	g.gz = gw
	if len(g.buf) > 0 {
		_, err := g.gz.Write(g.buf)
		g.buf = nil
		return err
	}
	return nil
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.status = http.StatusOK
		g.wroteHeader = true
	}
	switch g.mode {
	case gzipEnabled:
		return g.gz.Write(p)
	case gzipPlain:
		return g.ResponseWriter.Write(p)
	}
	if g.Header().Get("Content-Encoding") != "" {
		g.startPlain()
		return g.ResponseWriter.Write(p)
	}
	ct := g.Header().Get("Content-Type")
	if ct == "" && len(p) > 0 {
		ct = http.DetectContentType(p)
		g.Header().Set("Content-Type", ct)
	}
	if !isCompressibleMIME(ct) {
		g.startPlain()
		return g.ResponseWriter.Write(p)
	}
	if len(g.buf)+len(p) < gzipMinBytes {
		g.buf = append(g.buf, p...)
		return len(p), nil
	}
	if err := g.startGzip(); err != nil {
		return 0, err
	}
	return g.gz.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	switch g.mode {
	case gzipUndecided:
		g.startPlain()
	case gzipEnabled:
		_ = g.gz.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (g *gzipResponseWriter) Close() {
	switch g.mode {
	case gzipEnabled:
		if g.gz != nil {
			_ = g.gz.Close()
			g.gz.Reset(io.Discard)
			gzipWriterPool.Put(g.gz)
			g.gz = nil
		}
	case gzipUndecided:
		if g.wroteHeader || len(g.buf) > 0 {
			if g.status != 0 {
				g.ResponseWriter.WriteHeader(g.status)
			}
			if len(g.buf) > 0 {
				_, _ = g.ResponseWriter.Write(g.buf)
				g.buf = nil
			}
		}
	}
}

func applyRouteDeadlines(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/api/media/stream"),
		strings.HasPrefix(p, "/api/media/download"),
		strings.HasPrefix(p, "/api/media/transcode"),
		p == "/api/library/zip",
		p == "/api/providers/local/read":
		// Long streaming responses are bounded by request context and media timeouts.
		_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
		_ = rc.SetWriteDeadline(time.Time{})
	case p == "/api/library/search-stream":
		_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	case p == "/api/uploads/chunk",
		(strings.HasPrefix(p, "/api/providers/") && strings.HasSuffix(p, "/upload")):
		_ = rc.SetReadDeadline(time.Now().Add(30 * time.Minute))
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	default:
		_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
		_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	}
}

type account struct {
	identity.Principal
	local Local
}

func (s *server) scope(p identity.Principal) (account, error) {
	if !p.Admin && len(p.Root) == 0 || !fsroot.LocalPath(p.Root) {
		return account{}, plugins.ErrDenied
	}
	root, e := s.local.directory(p.Root)
	if e != nil {
		return account{}, e
	}
	return account{p, Local{root}}, nil
}
func (a account) allow(path []string, action string) bool {
	if !fsroot.LocalPath(path) || !a.Allow(path, action) {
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
		httpx.Fail(w, 401, "请登录")
		return account{}, false
	}
	a, e := s.scope(p)
	if e != nil {
		httpx.Deny(w)
		return account{}, false
	}
	return a, true
}

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	action, id := r.PathValue("action"), r.PathValue("id")
	upload := (r.Pattern == "POST /api/providers/{id}/{action}" && action == "upload") || r.URL.Path == "/api/uploads/chunk"
	if upload && media != "application/octet-stream" || !upload && media != "application/json" || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		httpx.Deny(w)
		return
	}
	if !upload && !strings.HasPrefix(r.URL.Path, "/api/documents/") {
		limit := int64(512 << 10)
		if action == "text-save" {
			limit = 5 << 20
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	ctx := r.Context()
	if r.URL.Path == "/api/login" {
		if user, ok := s.auth.Login(w, r); ok {
			p, e := s.auth.Lookup(ctx, user)
			if e != nil {
				httpx.Deny(w)
				return
			}
			s.session(ctx, w, r, p)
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
		s.session(ctx, w, r, a.Principal)
		return
	case "/api/logout":
		c, e := r.Cookie("files_session")
		if a.Token || e != nil {
			httpx.Deny(w)
			return
		}
		if _, e = s.db.ExecContext(ctx, "DELETE FROM files_sessions WHERE token=$1", tokenHash(c.Value)); e != nil {
			httpx.Fail(w, 500, "退出失败")
			return
		}
		s.vaults.UnmountUser(a.Username)
		http.SetCookie(w, &http.Cookie{Name: "files_session", Path: "/", HttpOnly: true, MaxAge: -1})
		httpx.Send(w, 200, true)
		return
	}
	pool := s.slots
	if r.Pattern == "POST /api/library/{action}" {
		switch action {
		case "zip", "extract", "archive":
			pool = s.heavySlots
		}
	}
	select {
	case pool <- struct{}{}:
		defer func() { <-pool }()
	default:
		httpx.Fail(w, 429, "请求较多，请稍后重试")
		return
	}
	switch r.Pattern {
	case "POST /api/mcp/{action}":
		s.mcpAdmin(w, r, a)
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
		if action == "search" {
			s.searchPlugins(w, r, a)
			return
		}
		if !a.adminBrowser() {
			httpx.Deny(w)
			return
		}
		s.pluginAPI(w, r, a)
	case "POST /api/providers/{id}/{action}":
		if upload {
			if id == "local" {
				s.upload(w, r, a)
			} else {
				s.providerUpload(w, r, a, id)
			}
			return
		}
		var in plugins.Input
		if !httpx.Decode(r, &in) || !fsroot.ValidPath(in.Path) || !fsroot.LocalPath(in.Destination) {
			httpx.BadInput(w)
			return
		}
		if id == "local" {
			s.localAPI(w, r, a, in)
			return
		}
		if !a.adminBrowser() {
			httpx.Deny(w)
			return
		}
		s.remoteAPI(w, r, a, id, in)
	default:
		httpx.Fail(w, 404, "接口不存在")
	}
}

func (s *server) session(ctx context.Context, w http.ResponseWriter, r *http.Request, p identity.Principal) {
	a := account{Principal: p}
	locale := plugins.RequestLocale(r)
	cap := s.local.Info()
	cap.Writable = a.allow(nil, "write")
	caps := []plugins.Capability{cap}
	apps := []plugins.Installed{}
	if a.adminBrowser() {
		var e error
		apps, e = s.apps.Installed(ctx, p.Username)
		if e != nil {
			httpx.Fail(w, 500, "无法加载插件")
			return
		}
		for i := range apps {
			apps[i].Manifest = plugins.LocalizeManifest(apps[i].Manifest, locale)
			app := apps[i]
			if !app.Enabled {
				continue
			}
			isVault := plugins.TransportKind(app.Manifest) == "vault"
			var locations []plugins.Location
			if isVault {
				// Purge any legacy persisted VeraCrypt location/secret rows once per
				// (user, revision) so vault credentials never remain on disk while
				// avoiding redundant DB queries on every 45s session poll.
				purgeKey := p.Username + "\x00" + app.Revision
				if _, done := s.vaultPurged.Load(purgeKey); !done {
					data := s.apps.Data(p.Username, app.ID, app.Revision)
					if legacy, lerr := data.Locations(ctx); lerr == nil {
						allCleared := true
						for _, old := range legacy {
							if data.Forget(ctx, old.ID) != nil {
								allCleared = false
							}
						}
						if allCleared {
							s.vaultPurged.Store(purgeKey, struct{}{})
						}
					}
				}
				locations = s.vaults.Locations(p.Username)
			} else {
				locations, e = s.apps.Data(p.Username, app.ID, app.Revision).Locations(ctx)
				if e != nil {
					httpx.Fail(w, 500, "无法读取插件配置")
					return
				}
			}
			m := app.Manifest
			caps = append(caps, plugins.Capability{ID: app.ID, Label: m.Name, Manifest: &m, Enabled: true, Configurable: !isVault || len(m.Schedules) > 0, Locations: locations, Importable: m.Provider, Writable: m.Provider && a.allow(nil, "write") && !a.Conservative(), Mountable: isVault, Revision: app.Revision})
		}
	}
	httpx.Send(w, 200, map[string]any{"user": p.Username, "admin": a.adminBrowser(), "providers": caps, "apps": apps, "pluginTags": plugins.LocalizedTags(locale), "locale": locale, "canRemember": a.adminBrowser() && plugins.CanRemember(), "rights": a.rights(nil), "restricted": a.Conservative()})
}

func logPluginFailure(e error) (int, string, string) {
	code, category, reason := 422, "operation_failed", "插件操作失败，请检查来源、版本、输入和权限"
	switch {
	case errors.Is(e, plugins.ErrScheduleBusy):
		code, category, reason = 409, "schedule_busy", plugins.ErrScheduleBusy.Error()
	case errors.Is(e, plugins.ErrStale):
		code, category, reason = 409, "stale", plugins.ErrStale.Error()
	case errors.Is(e, plugins.ErrDenied):
		code, category, reason = 403, "denied", plugins.ErrDenied.Error()
	case errors.Is(e, plugins.ErrUnavailable):
		category, reason = "unavailable", plugins.ErrUnavailable.Error()
	case errors.Is(e, plugins.ErrQuota):
		category, reason = "quota", plugins.ErrQuota.Error()
	case errors.Is(e, plugins.ErrSecret):
		category, reason = "secret_unavailable", plugins.ErrSecret.Error()
	case errors.Is(e, plugins.ErrInvalid):
		category, reason = "invalid_input", "插件输入、配置或返回值无效"
	case errors.Is(e, plugins.ErrMissing):
		category, reason = "missing_hook", plugins.ErrMissing.Error()
	case errors.Is(e, context.Canceled), errors.Is(e, context.DeadlineExceeded):
		code, category, reason = 408, "timeout", "插件请求已取消或超时"
	case plugins.IsScriptError(e):
		category, reason = "script_error", "JavaScript 插件执行异常"
	}
	var diagnostic interface{ SafeReason() string }
	if errors.As(e, &diagnostic) {
		reason = diagnostic.SafeReason()
	}
	var hook *plugins.HookFailure
	if !errors.As(e, &hook) {
		hook = &plugins.HookFailure{}
	}
	slog.Warn("plugin operation failed", "plugin", hook.Plugin, "hook", hook.Hook, "action", hook.Action, "err", category, "reason", reason)
	return code, category, reason
}

func pluginFailure(w http.ResponseWriter, admin bool, e error) {
	code, category, reason := logPluginFailure(e)
	// Plugin mutation and invocation APIs are authenticated administrator endpoints.
	if admin && strings.TrimSpace(os.Getenv("FILES_PLUGIN_DEV")) != "" {
		httpx.Fail(w, code, category+" · "+reason)
		return
	}
	switch category {
	case "denied":
		httpx.Deny(w)
	case "invalid_input", "script_error", "missing_hook", "operation_failed":
		httpx.Fail(w, code, "插件操作失败，请检查来源、版本、输入和权限")
	default:
		httpx.Fail(w, code, reason)
	}
}
