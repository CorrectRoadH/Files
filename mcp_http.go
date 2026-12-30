package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/identity"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const metadataPath = "/.well-known/oauth-protected-resource"

type mcpSettings struct {
	Enabled        bool     `json:"enabled"`
	AllowWrite     bool     `json:"allowWrite"`
	AllowDelete    bool     `json:"allowDelete"`
	AllowedRoots   []string `json:"allowedRoots"`
	AllowedOrigins []string `json:"allowedOrigins"`
}

type mcpSettingsView struct {
	mcpSettings
	Endpoint string `json:"endpoint"`
}

func (s *server) loadMCPSettings(ctx context.Context) (mcpSettings, error) {
	var settings mcpSettings
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT data FROM files_mcp_settings WHERE id='global'").Scan(&raw)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &settings)
		if err == nil && !settings.normalize() {
			err = errors.New("invalid MCP settings")
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if settings.AllowedRoots == nil {
		settings.AllowedRoots = []string{}
	}
	if settings.AllowedOrigins == nil {
		settings.AllowedOrigins = []string{}
	}
	return settings, err
}

func mcpPath(path string) ([]string, bool) {
	if path == "" {
		return nil, true
	}
	parts := strings.Split(path, "/")
	return parts, fsroot.LocalPath(parts)
}

func mcpOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || raw != u.Scheme+"://"+u.Host ||
		(u.Scheme != "http" && u.Scheme != "https") || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return ""
		}
		port = strconv.FormatUint(n, 10)
	}
	host := strings.ToLower(u.Hostname())
	if port == "443" && u.Scheme == "https" || port == "80" && u.Scheme == "http" {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return u.Scheme + "://" + host
}

func (c *mcpSettings) normalize() bool {
	if len(c.AllowedOrigins) > 64 || len(c.AllowedRoots) > 64 {
		return false
	}
	for _, root := range c.AllowedRoots {
		if _, ok := mcpPath(root); !ok || root == "" {
			return false
		}
	}
	for i, origin := range c.AllowedOrigins {
		c.AllowedOrigins[i] = mcpOrigin(origin)
		if c.AllowedOrigins[i] == "" {
			return false
		}
	}
	slices.Sort(c.AllowedOrigins)
	c.AllowedOrigins = slices.Compact(c.AllowedOrigins)
	slices.Sort(c.AllowedRoots)
	c.AllowedRoots = slices.Compact(c.AllowedRoots)
	return true
}

func mcpPublicURL() string { return strings.TrimSuffix(os.Getenv("FILES_PUBLIC_URL"), "/") }

func (s *server) mcpAdmin(w http.ResponseWriter, r *http.Request, a account) {
	if !a.adminBrowser() {
		httpx.Deny(w)
		return
	}
	ctx := r.Context()
	endpoint := mcpPublicURL() + "/mcp"
	var err error
	switch r.PathValue("action") {
	case "settings":
		var in struct{}
		if !decode(r, &in) {
			badInput(w)
			return
		}
		var settings mcpSettings
		settings, err = s.loadMCPSettings(ctx)
		if err == nil {
			send(w, 200, mcpSettingsView{settings, endpoint})
		}
	case "save":
		settings := mcpSettings{AllowedRoots: []string{}, AllowedOrigins: []string{}}
		if !decode(r, &settings) || !settings.normalize() {
			badInput(w)
			return
		}
		if settings.AllowedRoots == nil {
			settings.AllowedRoots = []string{}
		}
		if settings.AllowedOrigins == nil {
			settings.AllowedOrigins = []string{}
		}
		raw, _ := json.Marshal(settings)
		_, err = s.db.ExecContext(ctx, `INSERT INTO files_mcp_settings(id,data) VALUES('global',$1)
			ON CONFLICT(id) DO UPDATE SET data=excluded.data`, string(raw))
		if err == nil {
			send(w, 200, mcpSettingsView{settings, endpoint})
		}
	case "tokens":
		var in struct{}
		if !decode(r, &in) {
			badInput(w)
			return
		}
		var tokens any
		tokens, err = s.auth.ListMCPTokens(ctx, a.Username)
		if err == nil {
			send(w, 200, tokens)
		}
	case "create-token":
		var in struct {
			Label string `json:"label"`
			Days  int    `json:"days"`
		}
		if !decode(r, &in) {
			badInput(w)
			return
		}
		token, raw, createErr := s.auth.CreateMCPToken(ctx, a.Username, in.Label, in.Days)
		if createErr == nil {
			send(w, 201, struct {
				ID    string `json:"id"`
				Token string `json:"token"`
			}{token.ID, raw})
		} else if errors.Is(createErr, identity.ErrInvalidMCPToken) {
			badInput(w)
		} else {
			err = createErr
		}
	case "revoke-token":
		var in struct {
			ID string `json:"id"`
		}
		if !decode(r, &in) || in.ID == "" || len(in.ID) > 64 {
			badInput(w)
			return
		}
		err = s.auth.RevokeMCPToken(ctx, a.Username, in.ID)
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, 404, "令牌不存在")
			return
		}
		if err == nil {
			send(w, 200, true)
		}
	default:
		http.NotFound(w, r)
	}
	if err != nil {
		fail(w, 500, "无法访问 MCP 设置或令牌")
	}
}

type mcpRequestKey struct{}

func (s *server) mcpHandler(mux *http.ServeMux) http.Handler {
	publicURL := mcpPublicURL()
	publicOrigin := mcpOrigin(publicURL)
	publicHost := ""
	if u, err := url.Parse(publicURL); err == nil {
		publicHost = u.Host
	}
	issuer := os.Getenv("FILES_OIDC_ISSUER")
	metadata := publicOrigin != "" && issuer != ""
	getServer := func(r *http.Request) *mcp.Server {
		return r.Context().Value(mcpRequestKey{}).(mcpAccess).server()
	}
	options := mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: 4 << 20, PropagateRequestCancellation: true}
	handler := mcp.NewStreamableHTTPHandler(getServer, &options)
	// A loopback reverse proxy may preserve the explicitly configured public Host.
	options.DisableLocalhostProtection = true
	publicHandler := mcp.NewStreamableHTTPHandler(getServer, &options)

	serveMCP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.loadMCPSettings(r.Context())
		if err != nil {
			fail(w, 503, "MCP settings unavailable")
			return
		}
		if !settings.Enabled {
			http.NotFound(w, r)
			return
		}
		w.Header().Add("Vary", "Origin")
		if origins := r.Header.Values("Origin"); len(origins) != 0 {
			origin := mcpOrigin(origins[0])
			if len(origins) != 1 || origin == "" || (origin != publicOrigin && !slices.Contains(settings.AllowedOrigins, origin)) {
				fail(w, 403, "Origin forbidden")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origins[0])
			w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate, MCP-Protocol-Version")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") == http.MethodPost {
				w.Header().Set("Access-Control-Allow-Methods", "POST")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		p, err := s.auth.AuthenticateMCP(r)
		if err != nil {
			challenge := "Bearer"
			if metadata {
				challenge += ` resource_metadata="` + publicURL + metadataPath + `"`
			}
			w.Header().Set("WWW-Authenticate", challenge)
			fail(w, 401, "MCP bearer token required")
			return
		}
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		default:
			fail(w, 429, "Too many requests")
			return
		}
		a, err := s.scope(p)
		if err != nil {
			deny(w)
			return
		}
		defer a.local.root.Close()
		access := mcpAccess{s: s, a: a, settings: settings}
		r = r.WithContext(context.WithValue(r.Context(), mcpRequestKey{}, access))
		if publicHost != "" && strings.EqualFold(r.Host, publicHost) {
			publicHandler.ServeHTTP(w, r)
		} else {
			handler.ServeHTTP(w, r)
		}
	})

	serveMetadata := func(w http.ResponseWriter, r *http.Request) {
		settings, err := s.loadMCPSettings(r.Context())
		if err != nil {
			fail(w, 503, "MCP settings unavailable")
			return
		}
		if !settings.Enabled || !metadata {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		send(w, 200, map[string]any{
			"resource": publicURL + "/mcp", "authorization_servers": []string{issuer},
			"bearer_methods_supported": []string{"header"},
		})
	}
	mux.HandleFunc("GET "+metadataPath, serveMetadata)
	mux.HandleFunc("GET "+metadataPath+"/mcp", serveMetadata)
	return serveMCP
}
