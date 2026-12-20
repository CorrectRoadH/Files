package plugins

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"time"
)

const commitCacheTTL = 3 * time.Minute
const maxCommitResp = 256 << 10

type Commit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
	Author  string `json:"author,omitempty"`
	Date    string `json:"date,omitempty"`
	URL     string `json:"url,omitempty"`
}

type commitCacheEntry struct {
	items   []Commit
	expires time.Time
}

type commitEndpoint struct {
	kind   string // "github" | "gitea"
	url    string
	accept string
}

// resolveCommitEndpoint maps a validated plugin source + catalog file path to
// the upstream GitHub or Gitea commits API endpoint for that plugin's folder/file.
func resolveCommitEndpoint(source, file string) (commitEndpoint, bool) {
	if source == LocalDev || file == "" || !safeFile.MatchString(file) {
		return commitEndpoint{}, false
	}
	targetPath := func(prefix, rel string) string {
		full := path.Clean(strings.TrimPrefix(prefix+rel, "/"))
		dir := path.Dir(full)
		// When a plugin lives in its own directory (e.g. plugins/apps/smb/index.ts
		// or extensions/smb/index.ts), query the directory so manifest & sibling
		// commits are included too.
		if dir != "." && dir != "" && dir != "plugins" && dir != "plugins/apps" && dir != "extensions" {
			return dir
		}
		return full
	}

	if isRepoSource(source) {
		host, owner, repo, ok := parseRepo(source)
		if !ok {
			return commitEndpoint{}, false
		}
		rel := file
		if !strings.HasPrefix(rel, "extensions/") && !strings.HasPrefix(rel, "plugins/") {
			rel = "plugins/" + rel
		}
		qPath := targetPath("", rel)
		if host == "github.com" {
			return commitEndpoint{
				kind:   "github",
				url:    "https://api.github.com/repos/" + owner + "/" + repo + "/commits?path=" + url.QueryEscape(qPath) + "&per_page=20",
				accept: "application/vnd.github+json",
			}, true
		}
		return commitEndpoint{
			kind:   "gitea",
			url:    "https://" + host + "/api/v1/repos/" + owner + "/" + repo + "/commits?path=" + url.QueryEscape(qPath) + "&limit=20",
			accept: "application/json",
		}, true
	}

	if strings.HasPrefix(source, "https://raw.githubusercontent.com/") {
		rest := strings.TrimPrefix(source, "https://raw.githubusercontent.com/")
		parts := strings.SplitN(rest, "/", 4)
		if len(parts) != 4 {
			return commitEndpoint{}, false
		}
		owner, repo, ref, catPath := parts[0], parts[1], parts[2], parts[3]
		baseDir := strings.TrimSuffix(catPath, "catalog.json")
		qPath := targetPath(baseDir, file)
		return commitEndpoint{
			kind: "github",
			url: "https://api.github.com/repos/" + owner + "/" + repo +
				"/commits?sha=" + url.QueryEscape(ref) +
				"&path=" + url.QueryEscape(qPath) + "&per_page=20",
			accept: "application/vnd.github+json",
		}, true
	}

	return commitEndpoint{}, false
}

func parseCommitsJSON(kind string, raw []byte) ([]Commit, error) {
	if kind == "gitea" {
		var rows []struct {
			SHA     string `json:"sha"`
			HTMLURL string `json:"html_url"`
			Created string `json:"created"`
			Commit  struct {
				Message string `json:"message"`
				Author  struct {
					Name string `json:"name"`
					Date string `json:"date"`
				} `json:"author"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, invalid
		}
		out := make([]Commit, 0, len(rows))
		for _, r := range rows {
			if r.SHA == "" {
				continue
			}
			msg := strings.TrimSpace(strings.SplitN(r.Commit.Message, "\n", 2)[0])
			date := r.Commit.Author.Date
			if date == "" {
				date = r.Created
			}
			out = append(out, Commit{
				SHA:     shortSHA(r.SHA),
				Message: msg,
				Author:  strings.TrimSpace(r.Commit.Author.Name),
				Date:    date,
				URL:     safeHTTPURL(r.HTMLURL),
			})
		}
		return out, nil
	}

	var rows []struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
				Date string `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, invalid
	}
	out := make([]Commit, 0, len(rows))
	for _, r := range rows {
		if r.SHA == "" {
			continue
		}
		msg := strings.TrimSpace(strings.SplitN(r.Commit.Message, "\n", 2)[0])
		out = append(out, Commit{
			SHA:     shortSHA(r.SHA),
			Message: msg,
			Author:  strings.TrimSpace(r.Commit.Author.Name),
			Date:    r.Commit.Author.Date,
			URL:     safeHTTPURL(r.HTMLURL),
		})
	}
	return out, nil
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func safeHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return u.String()
}

// Commits fetches recent upstream Git commits touching a plugin's files so
// administrators can review real change history before installing or updating.
func (m *Manager) Commits(ctx context.Context, user, source, id, token string) ([]Commit, error) {
	norm, err := Normalize(source, m.origins)
	if err != nil || source != norm {
		return nil, invalid
	}
	var rawCatalog string
	if err := m.db.QueryRowContext(ctx, `SELECT catalog FROM files_sources WHERE username=$1 AND source=$2`, user, norm).Scan(&rawCatalog); err != nil {
		return []Commit{}, nil
	}
	pkgs, err := parse([]byte(rawCatalog))
	if err != nil {
		return []Commit{}, nil
	}
	var targetFile string
	for _, p := range pkgs {
		if p.ID == id {
			targetFile = p.File
			break
		}
	}
	if targetFile == "" {
		return []Commit{}, nil
	}
	ep, ok := resolveCommitEndpoint(norm, targetFile)
	if !ok {
		return []Commit{}, nil
	}
	cacheKey := ep.url
	if token == "" {
		m.mu.Lock()
		if entry, exists := m.commitCache[cacheKey]; exists && time.Now().Before(entry.expires) {
			items := append([]Commit(nil), entry.items...)
			m.mu.Unlock()
			return items, nil
		}
		m.mu.Unlock()
	}
	raw, _, err := m.httpGet(ctx, ep.url, token, ep.accept, maxCommitResp)
	if err != nil {
		return nil, err
	}
	items, err := parseCommitsJSON(ep.kind, raw)
	if err != nil {
		return nil, err
	}
	if token == "" {
		m.mu.Lock()
		if m.commitCache == nil {
			m.commitCache = map[string]commitCacheEntry{}
		}
		m.commitCache[cacheKey] = commitCacheEntry{
			items:   append([]Commit(nil), items...),
			expires: time.Now().Add(commitCacheTTL),
		}
		m.mu.Unlock()
	}
	return items, nil
}
