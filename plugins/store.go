package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const LocalDev = "local://dev"

var repoSlug = regexp.MustCompile(`^/[a-zA-Z0-9._-]+/[a-zA-Z0-9._-]+$`)

type extensionManifest struct {
	sdk.Manifest
	API   int    `json:"api"`
	Entry string `json:"entry,omitempty"`
}

func isRepoSource(source string) bool {
	if source == LocalDev || source == Official || strings.HasSuffix(source, "/catalog.json") {
		return false
	}
	u, err := url.Parse(source)
	return err == nil && u.Scheme == "https" && repoSlug.MatchString(u.Path)
}

func parseRepo(source string) (host, owner, repo string, ok bool) {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || !repoSlug.MatchString(u.Path) {
		return "", "", "", false
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) != 2 || !Segment(parts[0]) || !Segment(parts[1]) {
		return "", "", "", false
	}
	return u.Host, parts[0], parts[1], true
}

func buildExtensionPackage(dirName string, manifestRaw, scriptRaw []byte, filePrefix string) (Package, error) {
	if len(manifestRaw) == 0 || len(manifestRaw) > 64<<10 || !utf8.Valid(manifestRaw) {
		return Package{}, invalid
	}
	if len(scriptRaw) == 0 || len(scriptRaw) > MaxScript || !utf8.Valid(scriptRaw) {
		return Package{}, invalid
	}
	var em extensionManifest
	d := json.NewDecoder(bytes.NewReader(manifestRaw))
	d.DisallowUnknownFields()
	if d.Decode(&em) != nil || d.Decode(new(any)) != io.EOF {
		return Package{}, invalid
	}
	if em.API == 0 {
		em.API = sdk.Protocol
	}
	if em.ID == "" {
		em.ID = dirName
	}
	if em.Entry == "" {
		em.Entry = "index.ts"
	}
	if em.Permissions == nil {
		em.Permissions = []string{}
	}
	file := filePrefix + dirName + "/" + em.Entry
	p := Package{
		Manifest: em.Manifest,
		API:      em.API,
		File:     file,
		SHA256:   Digest(string(scriptRaw)),
	}
	if !p.valid() {
		return Package{}, invalid
	}
	return p, nil
}

func marshalCatalog(pkgs []Package) ([]byte, error) {
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].ID < pkgs[j].ID })
	if pkgs == nil {
		pkgs = []Package{}
	}
	return json.Marshal(map[string]any{"schema": 2, "plugins": pkgs})
}

func (m *Manager) loadDevCatalog() ([]byte, error) {
	if m.devDir == "" {
		return nil, invalid
	}
	root, err := os.OpenRoot(m.devDir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	// Support pointing FILES_PLUGIN_DEV at either a repo root containing extensions/
	// or directly at an extensions/ directory.
	baseDir := "."
	if st, err := root.Lstat("extensions"); err == nil && st.IsDir() {
		baseDir = "extensions"
	}
	f, err := root.Open(baseDir)
	if err != nil {
		return nil, ErrUnavailable
	}
	entries, err := f.ReadDir(129)
	f.Close()
	if err != nil && err != io.EOF {
		return nil, ErrUnavailable
	}
	prefix := ""
	if baseDir == "extensions" {
		prefix = "extensions/"
	}
	var pkgs []Package
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || !idPattern.MatchString(entry.Name()) {
			continue
		}
		dir := prefix + entry.Name()
		manifestRaw, err := root.ReadFile(dir + "/manifest.json")
		if err != nil {
			continue
		}
		var probe struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(manifestRaw, &probe)
		if probe.Entry == "" {
			probe.Entry = "index.ts"
		}
		if !safeFile.MatchString(probe.Entry) || strings.Contains(probe.Entry, "/") {
			return nil, invalid
		}
		scriptRaw, err := root.ReadFile(dir + "/" + probe.Entry)
		if err != nil {
			return nil, invalid
		}
		p, err := buildExtensionPackage(entry.Name(), manifestRaw, scriptRaw, prefix)
		if err != nil || seen[p.ID] {
			return nil, invalid
		}
		seen[p.ID] = true
		pkgs = append(pkgs, p)
	}
	return marshalCatalog(pkgs)
}

func (m *Manager) readDevFile(file string) ([]byte, error) {
	if m.devDir == "" || !safeFile.MatchString(file) {
		return nil, invalid
	}
	root, err := os.OpenRoot(m.devDir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	data, err := root.ReadFile(file)
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(data) > MaxScript {
		return nil, invalid
	}
	return data, nil
}

func (m *Manager) httpGet(ctx context.Context, target, token, accept string, limit int) ([]byte, int, error) {
	if len(token) > 2048 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, 0, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
	if e != nil {
		return nil, 0, invalid
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("Cache-Control", "no-cache")
	if token != "" {
		if strings.HasPrefix(target, "https://api.github.com/") || strings.HasPrefix(target, "https://raw.githubusercontent.com/") {
			req.Header.Set("Authorization", "Bearer "+token)
		} else {
			// Gitea accepts "token <PAT>" on all versions.
			req.Header.Set("Authorization", "token "+token)
		}
	}
	resp, e := m.client.Do(req)
	if e != nil {
		return nil, 0, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, resp.StatusCode, ErrUnavailable
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if e != nil || len(b) > limit {
		return nil, resp.StatusCode, invalid
	}
	return b, resp.StatusCode, nil
}

func (m *Manager) repoRawURL(host, owner, repo, filePath string) (string, string) {
	if host == "github.com" {
		return "https://api.github.com/repos/" + owner + "/" + repo + "/contents/" + filePath, "application/vnd.github.raw+json"
	}
	return "https://" + host + "/api/v1/repos/" + owner + "/" + repo + "/raw/" + filePath, "application/json, text/plain, */*"
}

// discoverRepoCatalog implements Raycast-style Git repository discovery:
// reads extensions/<id>/manifest.json + entry script directly from GitHub or Gitea,
// falling back to plugins/catalog.json for traditional catalog repositories.
func (m *Manager) discoverRepoCatalog(ctx context.Context, source, token string) ([]byte, error) {
	host, owner, repo, ok := parseRepo(source)
	if !ok {
		return nil, invalid
	}
	var listURL, listAccept string
	if host == "github.com" {
		listURL = "https://api.github.com/repos/" + owner + "/" + repo + "/contents/extensions"
		listAccept = "application/vnd.github+json"
	} else {
		listURL = "https://" + host + "/api/v1/repos/" + owner + "/" + repo + "/contents/extensions"
		listAccept = "application/json"
	}
	raw, status, err := m.httpGet(ctx, listURL, token, listAccept, maxCatalog)
	if err != nil {
		if status == 404 {
			// Fall back to traditional plugins/catalog.json in the repo.
			catURL, catAccept := m.repoRawURL(host, owner, repo, "plugins/catalog.json")
			data, _, catErr := m.httpGet(ctx, catURL, token, catAccept, maxCatalog)
			if catErr != nil {
				return nil, catErr
			}
			return data, nil
		}
		return nil, err
	}
	var dirs []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &dirs) != nil {
		return nil, invalid
	}
	var pkgs []Package
	seen := map[string]bool{}
	for _, entry := range dirs {
		if entry.Type != "dir" || !idPattern.MatchString(entry.Name) {
			continue
		}
		if len(pkgs) >= 128 {
			return nil, invalid
		}
		mURL, mAccept := m.repoRawURL(host, owner, repo, "extensions/"+entry.Name+"/manifest.json")
		manifestRaw, mStatus, mErr := m.httpGet(ctx, mURL, token, mAccept, 64<<10)
		if mErr != nil {
			if mStatus == 404 {
				continue
			}
			return nil, mErr
		}
		var probe struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(manifestRaw, &probe)
		if probe.Entry == "" {
			probe.Entry = "index.ts"
		}
		if !safeFile.MatchString(probe.Entry) || strings.Contains(probe.Entry, "/") {
			return nil, invalid
		}
		sURL, sAccept := m.repoRawURL(host, owner, repo, "extensions/"+entry.Name+"/"+probe.Entry)
		scriptRaw, _, sErr := m.httpGet(ctx, sURL, token, sAccept, MaxScript)
		if sErr != nil {
			return nil, sErr
		}
		p, err := buildExtensionPackage(entry.Name, manifestRaw, scriptRaw, "extensions/")
		if err != nil || seen[p.ID] {
			return nil, invalid
		}
		seen[p.ID] = true
		pkgs = append(pkgs, p)
	}
	return marshalCatalog(pkgs)
}
