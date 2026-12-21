package plugins

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	commitCacheTTL = 3 * time.Minute
	maxCommitResp  = 512 << 10
	maxLegacyProbe = 8
)

var commitSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

type Commit struct {
	SHA         string `json:"sha"`
	FullSHA     string `json:"-"`
	Message     string `json:"message"`
	Author      string `json:"author,omitempty"`
	Date        string `json:"date,omitempty"`
	CommittedAt string `json:"-"`
	URL         string `json:"url,omitempty"`
}

type CommitLog struct {
	Commits    []Commit `json:"commits"`
	Supported  bool     `json:"supported"`
	SinceLast  bool     `json:"sinceLast,omitempty"`
	BaseCommit string   `json:"baseCommit,omitempty"`
}

type commitCacheEntry struct {
	items   []Commit
	expires time.Time
}

type headCommitKey struct {
	user, source, id string
}

type headCommitEntry struct {
	sha      string
	revision string
	expires  time.Time
}

type legacyBaseKey struct {
	source, id, revision string
}

type commitEndpoint struct {
	kind     string // "github" | "gitea"
	url      string
	latest   string
	accept   string
	host     string
	owner    string
	repo     string
	filePath string
	dirPath  string
	repoSrc  bool
}

func (m *Manager) invalidateCommitCache() {
	m.mu.Lock()
	m.commitCache = nil
	m.headCommits = nil
	m.mu.Unlock()
}

// resolveCommitEndpoint maps a validated plugin source + catalog file path to
// the upstream GitHub or Gitea commits API endpoint for that plugin's folder/file.
func resolveCommitEndpoint(source, file string) (commitEndpoint, bool) {
	if source == LocalDev || file == "" || !safeFile.MatchString(file) {
		return commitEndpoint{}, false
	}
	targetPath := func(prefix, rel string) (fullFile, queryPath string) {
		full := path.Clean(strings.TrimPrefix(prefix+rel, "/"))
		dir := path.Dir(full)
		// When a plugin lives in its own directory (e.g. plugins/apps/smb/index.ts
		// or extensions/smb/index.ts), query the directory so manifest & sibling
		// commits are included too.
		if dir != "." && dir != "" && dir != "plugins" && dir != "plugins/apps" && dir != "extensions" {
			return full, dir
		}
		return full, full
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
		fullFile, qPath := targetPath("", rel)
		if host == "github.com" {
			base := "https://api.github.com/repos/" + owner + "/" + repo + "/commits?path=" + url.QueryEscape(qPath)
			return commitEndpoint{
				kind:     "github",
				url:      base + "&per_page=20",
				latest:   base + "&per_page=1",
				accept:   "application/vnd.github+json",
				host:     host,
				owner:    owner,
				repo:     repo,
				filePath: fullFile,
				dirPath:  qPath,
				repoSrc:  true,
			}, true
		}
		base := "https://" + host + "/api/v1/repos/" + owner + "/" + repo + "/commits?path=" + url.QueryEscape(qPath)
		return commitEndpoint{
			kind:     "gitea",
			url:      base + "&limit=20",
			latest:   base + "&limit=1",
			accept:   "application/json",
			host:     host,
			owner:    owner,
			repo:     repo,
			filePath: fullFile,
			dirPath:  qPath,
			repoSrc:  true,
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
		fullFile, qPath := targetPath(baseDir, file)
		base := "https://api.github.com/repos/" + owner + "/" + repo +
			"/commits?sha=" + url.QueryEscape(ref) +
			"&path=" + url.QueryEscape(qPath)
		return commitEndpoint{
			kind:     "github",
			url:      base + "&per_page=20",
			latest:   base + "&per_page=1",
			accept:   "application/vnd.github+json",
			host:     "github.com",
			owner:    owner,
			repo:     repo,
			filePath: fullFile,
			dirPath:  qPath,
			repoSrc:  false,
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
				Committer struct {
					Date string `json:"date"`
				} `json:"committer"`
			} `json:"commit"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, invalid
		}
		out := make([]Commit, 0, len(rows))
		for _, r := range rows {
			sha := strings.TrimSpace(r.SHA)
			if sha == "" {
				continue
			}
			msg := strings.TrimSpace(strings.SplitN(r.Commit.Message, "\n", 2)[0])
			date := r.Commit.Author.Date
			if date == "" {
				date = r.Created
			}
			committed := r.Commit.Committer.Date
			if committed == "" {
				committed = date
			}
			out = append(out, Commit{
				SHA:         shortSHA(sha),
				FullSHA:     sha,
				Message:     msg,
				Author:      strings.TrimSpace(r.Commit.Author.Name),
				Date:        date,
				CommittedAt: committed,
				URL:         safeHTTPURL(r.HTMLURL),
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
			Committer struct {
				Date string `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, invalid
	}
	out := make([]Commit, 0, len(rows))
	for _, r := range rows {
		sha := strings.TrimSpace(r.SHA)
		if sha == "" {
			continue
		}
		msg := strings.TrimSpace(strings.SplitN(r.Commit.Message, "\n", 2)[0])
		committed := r.Commit.Committer.Date
		if committed == "" {
			committed = r.Commit.Author.Date
		}
		out = append(out, Commit{
			SHA:         shortSHA(sha),
			FullSHA:     sha,
			Message:     msg,
			Author:      strings.TrimSpace(r.Commit.Author.Name),
			Date:        r.Commit.Author.Date,
			CommittedAt: committed,
			URL:         safeHTTPURL(r.HTMLURL),
		})
	}
	return out, nil
}

func shortSHA(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func matchesCommitSHA(full, target string) bool {
	full = strings.ToLower(strings.TrimSpace(full))
	target = strings.ToLower(strings.TrimSpace(target))
	if full == "" || target == "" {
		return false
	}
	if full == target {
		return true
	}
	if len(target) >= 7 && strings.HasPrefix(full, target) {
		return true
	}
	if len(full) >= 7 && strings.HasPrefix(target, full) {
		return true
	}
	return false
}

func commitTimestamp(c Commit) int64 {
	for _, raw := range []string{c.CommittedAt, c.Date} {
		if raw == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func gitBlobSHA1(data []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func safeHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return u.String()
}

func cloneCommits(in []Commit) []Commit {
	if len(in) == 0 {
		return []Commit{}
	}
	return append([]Commit(nil), in...)
}

func (m *Manager) recordHeadCommit(user, source, id, revision, sha string) {
	if sha == "" || !commitSHAPattern.MatchString(sha) {
		return
	}
	m.mu.Lock()
	if m.headCommits == nil {
		m.headCommits = map[headCommitKey]headCommitEntry{}
	}
	m.headCommits[headCommitKey{user: user, source: source, id: id}] = headCommitEntry{
		sha:      sha,
		revision: revision,
		expires:  time.Now().Add(commitCacheTTL),
	}
	m.mu.Unlock()
}

// resolveInstallCommit returns the upstream head commit SHA for a plugin being
// installed or updated, reusing cached commit metadata when available and
// falling back to a fast best-effort single-commit lookup.
func (m *Manager) resolveInstallCommit(ctx context.Context, user, source string, p Package, revision, token string) string {
	now := time.Now()
	m.mu.Lock()
	if entry, ok := m.headCommits[headCommitKey{user: user, source: source, id: p.ID}]; ok && entry.revision == revision && now.Before(entry.expires) {
		m.mu.Unlock()
		return entry.sha
	}
	m.mu.Unlock()

	ep, ok := resolveCommitEndpoint(source, p.File)
	if !ok {
		return ""
	}
	if token == "" {
		m.mu.Lock()
		if entry, exists := m.commitCache[ep.url]; exists && now.Before(entry.expires) && len(entry.items) > 0 && commitSHAPattern.MatchString(entry.items[0].FullSHA) {
			sha := entry.items[0].FullSHA
			m.mu.Unlock()
			return sha
		}
		m.mu.Unlock()
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	raw, _, err := m.httpGet(lookupCtx, ep.latest, token, ep.accept, maxCommitResp)
	if err != nil {
		return ""
	}
	items, err := parseCommitsJSON(ep.kind, raw)
	if err != nil || len(items) == 0 || !commitSHAPattern.MatchString(items[0].FullSHA) {
		return ""
	}
	return items[0].FullSHA
}

func (m *Manager) commitMatchesScript(ctx context.Context, ep commitEndpoint, sha, token, wantSHA256, wantBlob string) bool {
	if !commitSHAPattern.MatchString(sha) {
		return false
	}
	if ep.kind == "github" && token == "" {
		rawURL := "https://raw.githubusercontent.com/" + ep.owner + "/" + ep.repo + "/" + sha + "/" + ep.filePath
		body, _, err := m.httpGet(ctx, rawURL, "", "text/plain, */*", MaxScript)
		if err != nil {
			return false
		}
		return Digest(string(body)) == wantSHA256
	}
	var contentURL, accept string
	if ep.kind == "github" {
		contentURL = "https://api.github.com/repos/" + ep.owner + "/" + ep.repo + "/contents/" + ep.filePath + "?ref=" + url.QueryEscape(sha)
		accept = "application/vnd.github+json"
	} else {
		contentURL = "https://" + ep.host + "/api/v1/repos/" + ep.owner + "/" + ep.repo + "/contents/" + ep.filePath + "?ref=" + url.QueryEscape(sha)
		accept = "application/json"
	}
	raw, _, err := m.httpGet(ctx, contentURL, token, accept, maxCommitResp)
	if err != nil {
		return false
	}
	var meta struct {
		SHA string `json:"sha"`
	}
	if json.Unmarshal(raw, &meta) != nil || meta.SHA == "" {
		return false
	}
	return strings.EqualFold(meta.SHA, wantBlob)
}

func (m *Manager) commitMatchesRepoManifest(ctx context.Context, ep commitEndpoint, source, id, instScript, instRevision, sha, token string) bool {
	if !commitSHAPattern.MatchString(sha) || ep.dirPath == "" || ep.dirPath == ep.filePath {
		return false
	}
	manifestPath := path.Join(ep.dirPath, "manifest.json")
	var manifestRaw []byte
	if ep.kind == "github" && token == "" {
		rawURL := "https://raw.githubusercontent.com/" + ep.owner + "/" + ep.repo + "/" + sha + "/" + manifestPath
		body, _, err := m.httpGet(ctx, rawURL, "", "application/json, text/plain, */*", 64<<10)
		if err != nil {
			return false
		}
		manifestRaw = body
	} else {
		var contentURL, accept string
		if ep.kind == "github" {
			contentURL = "https://api.github.com/repos/" + ep.owner + "/" + ep.repo + "/contents/" + manifestPath + "?ref=" + url.QueryEscape(sha)
			accept = "application/vnd.github+json"
		} else {
			contentURL = "https://" + ep.host + "/api/v1/repos/" + ep.owner + "/" + ep.repo + "/contents/" + manifestPath + "?ref=" + url.QueryEscape(sha)
			accept = "application/json"
		}
		raw, _, err := m.httpGet(ctx, contentURL, token, accept, 128<<10)
		if err != nil {
			return false
		}
		var meta struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		if json.Unmarshal(raw, &meta) != nil || meta.Content == "" {
			return false
		}
		cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(meta.Content)
		decoded, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return false
		}
		manifestRaw = decoded
	}
	prefix := ""
	if strings.HasPrefix(ep.filePath, "extensions/") {
		prefix = "extensions/"
	}
	pkg, err := buildExtensionPackage(id, manifestRaw, []byte(instScript), prefix)
	if err != nil {
		return false
	}
	return pkg.Revision(source) == instRevision
}

func (m *Manager) findLegacyBaseCommit(
	ctx context.Context,
	ep commitEndpoint,
	source, id string,
	instPkg Package,
	instScript, instRevision string,
	targetPkg Package,
	allCommits []Commit,
	token string,
) (string, bool) {
	key := legacyBaseKey{source: source, id: id, revision: instRevision}
	m.mu.Lock()
	cached := m.legacyBase[key]
	m.mu.Unlock()
	if cached != "" {
		for _, c := range allCommits {
			if matchesCommitSHA(c.FullSHA, cached) {
				return c.FullSHA, true
			}
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	scriptChanged := instPkg.SHA256 != targetPkg.SHA256
	startIdx := 0
	if instRevision != targetPkg.Revision(source) {
		startIdx = 1
	}
	wantBlob := gitBlobSHA1([]byte(instScript))

	probed := 0
	for i := startIdx; i < len(allCommits) && probed < maxLegacyProbe; i++ {
		if probeCtx.Err() != nil {
			break
		}
		sha := allCommits[i].FullSHA
		if !commitSHAPattern.MatchString(sha) {
			continue
		}
		probed++
		var matched bool
		if scriptChanged {
			matched = m.commitMatchesScript(probeCtx, ep, sha, token, instPkg.SHA256, wantBlob)
		} else if ep.repoSrc {
			matched = m.commitMatchesRepoManifest(probeCtx, ep, source, id, instScript, instRevision, sha, token)
		}
		if matched {
			m.mu.Lock()
			if m.legacyBase == nil {
				m.legacyBase = map[legacyBaseKey]string{}
			}
			if len(m.legacyBase) >= 256 {
				m.legacyBase = map[legacyBaseKey]string{}
			}
			m.legacyBase[key] = sha
			m.mu.Unlock()
			return sha, true
		}
	}
	return "", false
}

// Commits fetches upstream Git commits touching a plugin's files so
// administrators can review real change history before installing or updating.
// When the plugin is already installed from the same source, only commits after
// the last installed/updated point are returned.
func (m *Manager) Commits(ctx context.Context, user, source, id, token string) (CommitLog, error) {
	norm, err := Normalize(source, m.origins)
	if err != nil || source != norm {
		return CommitLog{}, invalid
	}
	var rawCatalog string
	if err := m.db.QueryRowContext(ctx, `SELECT catalog FROM files_sources WHERE username=$1 AND source=$2`, user, norm).Scan(&rawCatalog); err != nil {
		return CommitLog{Commits: []Commit{}, Supported: false}, nil
	}
	pkgs, err := parse([]byte(rawCatalog))
	if err != nil {
		return CommitLog{Commits: []Commit{}, Supported: false}, nil
	}
	var targetPkg Package
	for _, p := range pkgs {
		if p.ID == id {
			targetPkg = p
			break
		}
	}
	if targetPkg.ID == "" {
		return CommitLog{Commits: []Commit{}, Supported: false}, nil
	}
	ep, ok := resolveCommitEndpoint(norm, targetPkg.File)
	if !ok {
		return CommitLog{Commits: []Commit{}, Supported: false}, nil
	}

	var allCommits []Commit
	fromCache := false
	cacheKey := ep.url
	if token == "" {
		m.mu.Lock()
		if entry, exists := m.commitCache[cacheKey]; exists && time.Now().Before(entry.expires) {
			allCommits = cloneCommits(entry.items)
			fromCache = true
		}
		m.mu.Unlock()
	}
	if !fromCache {
		raw, _, err := m.httpGet(ctx, ep.url, token, ep.accept, maxCommitResp)
		if err != nil {
			return CommitLog{}, err
		}
		items, err := parseCommitsJSON(ep.kind, raw)
		if err != nil {
			return CommitLog{}, err
		}
		allCommits = items
		if token == "" {
			m.mu.Lock()
			if m.commitCache == nil {
				m.commitCache = map[string]commitCacheEntry{}
			}
			m.commitCache[cacheKey] = commitCacheEntry{
				items:   cloneCommits(items),
				expires: time.Now().Add(commitCacheTTL),
			}
			m.mu.Unlock()
		}
	}

	if len(allCommits) > 0 {
		m.recordHeadCommit(user, norm, id, targetPkg.Revision(norm), allCommits[0].FullSHA)
	}

	var instDescRaw, instScript, instRevision string
	err = m.db.QueryRowContext(
		ctx,
		`SELECT descriptor, script, revision FROM files_extensions WHERE username=$1 AND id=$2 AND source=$3 AND descriptor<>''`,
		user, id, norm,
	).Scan(&instDescRaw, &instScript, &instRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return CommitLog{Commits: cloneCommits(allCommits), Supported: true, SinceLast: false}, nil
	}
	if err != nil {
		return CommitLog{}, err
	}

	var instDesc descriptor
	if json.Unmarshal([]byte(instDescRaw), &instDesc) != nil || instDesc.ID != id {
		return CommitLog{Commits: cloneCommits(allCommits), Supported: true, SinceLast: false}, nil
	}

	// Tier 1: exact commit SHA recorded on last install/update.
	if instDesc.InstalledCommit != "" {
		for idx, c := range allCommits {
			if matchesCommitSHA(c.FullSHA, instDesc.InstalledCommit) {
				return CommitLog{
					Commits:    cloneCommits(allCommits[:idx]),
					Supported:  true,
					SinceLast:  true,
					BaseCommit: shortSHA(instDesc.InstalledCommit),
				}, nil
			}
		}
	}

	// Tier 2: content/blob match when no installed commit SHA was recorded yet
	// (legacy installations or installations done while the commits API was unavailable).
	if instDesc.InstalledCommit == "" && Digest(instScript) == instDesc.SHA256 {
		if !ep.repoSrc && instDesc.SHA256 == targetPkg.SHA256 {
			base := ""
			if len(allCommits) > 0 {
				base = allCommits[0].SHA
			}
			return CommitLog{
				Commits:    []Commit{},
				Supported:  true,
				SinceLast:  true,
				BaseCommit: base,
			}, nil
		}
		if baseSHA, found := m.findLegacyBaseCommit(ctx, ep, norm, id, instDesc.Package, instScript, instRevision, targetPkg, allCommits, token); found {
			for idx, c := range allCommits {
				if matchesCommitSHA(c.FullSHA, baseSHA) {
					return CommitLog{
						Commits:    cloneCommits(allCommits[:idx]),
						Supported:  true,
						SinceLast:  true,
						BaseCommit: shortSHA(baseSHA),
					}, nil
				}
			}
		}
	}

	// Tier 3: install/update timestamp fallback (e.g. >20 commits, force-push,
	// or content probe missed).
	if instDesc.InstalledAt > 0 {
		filtered := make([]Commit, 0, len(allCommits))
		for _, c := range allCommits {
			if ts := commitTimestamp(c); ts > instDesc.InstalledAt {
				filtered = append(filtered, c)
			}
		}
		return CommitLog{
			Commits:    filtered,
			Supported:  true,
			SinceLast:  true,
			BaseCommit: shortSHA(instDesc.InstalledCommit),
		}, nil
	}

	return CommitLog{Commits: cloneCommits(allCommits), Supported: true, SinceLast: false}, nil
}
