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
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"golang.org/x/crypto/bcrypt"
)

//go:embed web/dist
var assets embed.FS

type server struct {
	db         *sql.DB
	local      Local
	providers  []plugins.Provider
	slots      chan struct{}
	loginSlots chan struct{}
}

func newServer(db *sql.DB, l Local, providers ...plugins.Provider) *server {
	return &server{db, l, append([]plugins.Provider{l}, providers...), make(chan struct{}, 4), make(chan struct{}, 2)}
}

func randomID() string { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }

func tokenHash(raw string) string { h := sha256.Sum256([]byte(raw)); return hex.EncodeToString(h[:]) }

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	send(w, status, map[string]string{"error": msg})
}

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
	mux.HandleFunc("POST /api/{action}", s.api)
	mux.HandleFunc("POST /api/providers/{id}/{action}", s.api)
	static, _ := fs.Sub(assets, "web/dist")
	mux.Handle("GET /", http.FileServerFS(static))
	return http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}))
}

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	isUpload := r.PathValue("id") == "local" && r.PathValue("action") == "upload"
	if (isUpload && media != "application/octet-stream") || (!isUpload && media != "application/json") || r.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		fail(w, 403, "请求被拒绝")
		return
	}
	if !isUpload {
		r.Body = http.MaxBytesReader(w, r.Body, 65536)
	}
	ctx := r.Context()
	action, id := r.PathValue("action"), r.PathValue("id")
	if action == "login" && id == "" {
		s.login(w, r)
		return
	}
	cookie, err := r.Cookie("files_session")
	var user string
	if err != nil || s.db.QueryRowContext(ctx, "SELECT username FROM files_sessions WHERE token=$1 AND expires>$2", tokenHash(cookie.Value), time.Now().Unix()).Scan(&user) != nil {
		fail(w, 401, "请登录")
		return
	}
	if isUpload {
		s.upload(w, r)
		return
	}
	if id == "" {
		switch action {
		case "catalog", "check-updates":
			items, err := plugins.Catalog(ctx, action == "check-updates")
			if err != nil {
				fail(w, 502, "无法获取官方目录，保留当前插件列表")
				return
			}
			send(w, 200, items)
		case "session":
			s.session(ctx, w, user)
		case "logout":
			if _, err := s.db.ExecContext(ctx, "DELETE FROM files_sessions WHERE token=$1", tokenHash(cookie.Value)); err != nil {
				fail(w, 500, "退出失败")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "files_session", Path: "/", HttpOnly: true, MaxAge: -1})
			send(w, 200, true)
		default:
			fail(w, 404, "接口不存在")
		}
		return
	}
	for _, p := range s.providers {
		if p.Info().ID == id {
			s.provider(w, r, user, p, action)
			return
		}
	}
	fail(w, 404, "找不到插件")
}

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	select {
	case s.loginSlots <- struct{}{}:
		defer func() { <-s.loginSlots }()
	default:
		fail(w, 429, "请稍后重试")
		return
	}
	var auth struct{ User, Password string }
	var hash string
	ctx := r.Context()
	if !decode(r, &auth) || len(auth.Password) > 72 || s.db.QueryRowContext(ctx, "SELECT password_hash FROM files_accounts WHERE username=$1", auth.User).Scan(&hash) != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(auth.Password)) != nil {
		fail(w, 401, "账号或密码错误")
		return
	}
	token := randomID()
	now := time.Now().Unix()
	s.db.ExecContext(ctx, "DELETE FROM files_sessions WHERE expires<=$1", now)
	if _, err := s.db.ExecContext(ctx, "INSERT INTO files_sessions VALUES($1,$2,$3)", tokenHash(token), auth.User, now+28800); err != nil {
		fail(w, 500, "登录失败")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "files_session", Value: token, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, Path: "/", MaxAge: 28800})
	s.session(ctx, w, auth.User)
}

func (s *server) session(ctx context.Context, w http.ResponseWriter, user string) {
	var caps []plugins.Capability
	result := map[string]any{"user": user}
	for _, p := range s.providers {
		c := p.Info()
		if c.Configurable {
			store := scopedStore{s.db, user, c.ID}
			if _, err := store.Get(ctx, "enabled", &c.Enabled); err != nil {
				fail(w, 500, "无法加载插件")
				return
			}
			if c.Enabled {
				var profile plugins.Profile
				if ok, err := store.Get(ctx, "profile", &profile); err != nil {
					fail(w, 500, "无法加载配置")
					return
				} else if ok {
					c.Profile = &profile
				}
			}
		}
		caps = append(caps, c)
	}
	result["providers"] = caps
	send(w, 200, result)
}

func (s *server) provider(w http.ResponseWriter, r *http.Request, user string, p plugins.Provider, action string) {
	var in plugins.Input
	if !decode(r, &in) || !plugins.ValidPath(in.Path) || !plugins.ValidPath(in.Destination) {
		fail(w, 400, "路径或参数无效")
		return
	}
	c := p.Info()
	ctx := r.Context()
	if adapter, ok := p.(plugins.Configurable); ok {
		store := scopedStore{s.db, user, c.ID}
		if action == "enable" {
			if store.Set(ctx, "enabled", in.Enabled) != nil {
				fail(w, 500, "无法变更状态")
				return
			}
			s.session(ctx, w, user)
			return
		}
		if _, err := store.Get(ctx, "enabled", &c.Enabled); err != nil || !c.Enabled {
			fail(w, 403, "插件已停用")
			return
		}
		if action == "save" || action == "forget" {
			var err error
			if action == "save" {
				err = adapter.Configure(ctx, store, in.Profile)
			} else {
				err = store.Delete(ctx, "profile")
			}
			if err != nil {
				fail(w, 400, "请检查连接配置")
				return
			}
			s.session(ctx, w, user)
			return
		}
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 429, "请稍后重试")
		return
	}
	if c.ID == "local" {
		switch action {
		case "mkdir":
			result(w, true, s.local.Mkdir(in.Path))
			return
		case "move":
			result(w, true, s.local.Move(in.Path, in.Destination))
			return
		case "trash":
			result(w, true, s.local.Trash(in.Path))
			return
		case "trash-list":
			items, err := s.local.TrashList(ctx)
			result(w, items, err)
			return
		case "restore":
			result(w, true, s.local.Restore(in.ID))
			return
		}
	}
	switch action {
	case "list":
		entries, err := p.List(ctx, in)
		if err != nil {
			fail(w, 422, "无法打开目录，请检查路径、连接和权限")
			return
		}
		send(w, 200, entries)
	case "read", "import":
		if len(in.Path) == 0 || in.Size < 0 || in.Size > plugins.MaxRead || action == "import" && !c.Importable && c.ID != "local" {
			fail(w, 400, "文件无效或超过 32 MiB")
			return
		}
		data, err := p.Read(ctx, in)
		if err != nil || int64(len(data)) != in.Size {
			fail(w, 422, "文件读取失败，请刷新目录")
			return
		}
		name := in.Path[len(in.Path)-1]
		if action == "import" {
			err = s.local.Import(ctx, in.Destination, name, data)
			if errors.Is(err, fs.ErrExist) {
				fail(w, 409, "同名文件已存在，未覆盖")
				return
			}
			if err != nil {
				fail(w, 422, "无法写入目标目录")
				return
			}
			send(w, 200, true)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Write(data)
	default:
		fail(w, 404, "未知操作")
	}
}
