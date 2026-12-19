// Package plugins verifies catalogs and runs downloadable Files modules.
package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const Official = "https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/catalog.json"
const MaxScript = 256 << 10
const maxCatalog = 512 << 10

type Package struct {
	sdk.Manifest
	API    int    `json:"api"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}
type Listing struct {
	Package
	Source    string `json:"source"`
	Revision  string `json:"revision"`
	Installed string `json:"installed,omitempty"`
	Update    bool   `json:"update,omitempty"`
	Conflict  bool   `json:"conflict,omitempty"`
}
type Source struct {
	URL      string    `json:"url"`
	Official bool      `json:"official"`
	Checked  int64     `json:"checked,omitempty"`
	Error    string    `json:"error,omitempty"`
	Packages []Listing `json:"packages"`
}

var idPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")
var fieldPattern = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_-]{0,47}$")
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,7})\.(0|[1-9][0-9]{0,7})\.(0|[1-9][0-9]{0,7})$`)
var safeFile = regexp.MustCompile(`^([a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-][a-zA-Z0-9._-]*\.(js|ts)$`)
var digestRE = regexp.MustCompile("^[0-9a-f]{64}$")
var sourcePath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+/catalog\.json$`)
var invalid = errors.New("插件目录或校验信息无效")
var ErrUnavailable = errors.New("无法下载，请检查来源、访问权限和网络")
var ErrStale = errors.New("插件版本或来源已变化，请重新检查更新")
var grants = []string{"files.read", "files.metadata", "store", "cache", "collections", "secrets", "storage.smb", "storage.webdav", "storage.s3", "events", "vault", "services"}
var Slots = []string{"menu", "selection", "background", "toolbar", "inspector", "preview", "result", "settings", "page"}
var Events = []string{"created", "updated", "moved", "trashed", "restored", "jobCompleted", "jobFailed"}

func Digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func (p Package) Revision(source string) string {
	b, _ := json.Marshal(p)
	return Digest(source + "\n" + string(b))
}
func validText(s string, n int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= n && !strings.ContainsAny(s, "\x00\r\n")
}
func allowedAll(names, allowed []string) bool {
	set := map[string]bool{}
	for _, name := range names {
		if set[name] || !slices.Contains(allowed, name) {
			return false
		}
		set[name] = true
	}
	return true
}
func (p Package) valid() bool {
	if p.API != sdk.Protocol || p.ID == "local" || !idPattern.MatchString(p.ID) || !versionPattern.MatchString(p.Version) || len(p.File) > 256 || !safeFile.MatchString(p.File) || !digestRE.MatchString(p.SHA256) || !validText(p.Name, 128) || len(p.Description) > 1024 || len(p.Fields) > 32 || len(p.Actions) > 32 || len(p.Page) > 128 || !allowedAll(p.Permissions, grants) || !allowedAll(p.Events, Events) {
		return false
	}
	transports := 0
	for _, g := range p.Permissions {
		if strings.HasPrefix(g, "storage.") {
			transports++
		}
	}
	if p.Provider && transports != 1 || !p.Provider && transports != 0 || len(p.Events) > 0 && !slices.Contains(p.Permissions, "events") {
		return false
	}
	fields := map[string]bool{}
	for _, f := range p.Fields {
		if fields[f.Key] || !fieldPattern.MatchString(f.Key) || !validText(f.Label, 128) || !slices.Contains([]string{"text", "number", "password", "url", "select", "checkbox"}, f.Type) || f.Type == "password" && (f.Default != "" || f.Key == p.LabelKey) || len(f.Hint) > 512 || len(f.Default) > 512 || len(f.Options) > 64 {
			return false
		}
		fields[f.Key] = true
	}
	if p.LabelKey != "" && !fields[p.LabelKey] {
		return false
	}
	actions := map[string]bool{}
	for _, a := range p.Actions {
		if !idPattern.MatchString(a.ID) || actions[a.ID] || !validText(a.Label, 128) || len(a.Slots) == 0 || !allowedAll(a.Slots, Slots) || !slices.Contains([]string{"file", "directory", "any", "background"}, a.Kind) || a.Threshold < 0 {
			return false
		}
		actions[a.ID] = true
		for _, ext := range a.Extensions {
			if !Segment(ext) {
				return false
			}
		}
	}
	for _, ext := range p.Preview {
		if !Segment(ext) {
			return false
		}
	}
	return true
}

func parse(data []byte) ([]Package, error) {
	var doc struct {
		Schema  int       `json:"schema"`
		Plugins []Package `json:"plugins"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if len(data) > maxCatalog || !utf8.Valid(data) || d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || doc.Schema != 2 || doc.Plugins == nil || len(doc.Plugins) > 128 {
		return nil, invalid
	}
	seen := map[string]bool{}
	for _, p := range doc.Plugins {
		if seen[p.ID] || !p.valid() {
			return nil, invalid
		}
		seen[p.ID] = true
	}
	return doc.Plugins, nil
}
func newer(version, current string) bool {
	a, b := strings.Split(version, "."), strings.Split(current, ".")
	if len(a) != 3 || len(b) != 3 {
		return false
	}
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Normalize accepts owner/repository shortcuts and operator-approved HTTPS
// catalog URLs. All artifacts are relative to the catalog, never arbitrary URLs.
func Normalize(s string, origins []string) (string, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "https://github.com/") {
		s = strings.TrimPrefix(s, "https://github.com/")
	}
	if !strings.Contains(s, ":") && strings.Count(s, "/") == 1 {
		s = "https://raw.githubusercontent.com/" + s + "/main/plugins/catalog.json"
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > 1024 || u.String() != s || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || !sourcePath.MatchString(u.Path) || !ValidPath(strings.Split(u.Path[1:], "/")) {
		return "", invalid
	}
	if u.Host == "raw.githubusercontent.com" {
		if strings.Count(u.Path, "/") < 4 {
			return "", invalid
		}
	} else if !slices.Contains(origins, "https://"+u.Host) {
		return "", invalid
	}
	return u.String(), nil
}

func (m *Manager) download(ctx context.Context, source, file, token string, limit int) ([]byte, error) {
	if file != "" && !safeFile.MatchString(file) {
		return nil, invalid
	}
	target := source
	if file != "" {
		target = strings.TrimSuffix(source, "catalog.json") + file
	}
	if len(token) > 2048 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, invalid
	}
	// GitHub's raw CDN can otherwise return the old catalog for five
	// minutes after a release. Keep this transport hint out of the stable
	// source identity, immutable script URLs and private requests.
	if file == "" && token == "" && strings.HasPrefix(target, "https://raw.githubusercontent.com/") {
		target += "?check=" + strconv.FormatInt(time.Now().Unix()/30, 10)
	}
	// Use the contents endpoint for private GitHub repositories. The browser
	// never receives a download URL carrying a credential.
	if token != "" && strings.HasPrefix(target, "https://raw.githubusercontent.com/") {
		parts := strings.SplitN(strings.TrimPrefix(target, "https://raw.githubusercontent.com/"), "/", 4)
		if len(parts) != 4 {
			return nil, invalid
		}
		target = "https://api.github.com/repos/" + parts[0] + "/" + parts[1] + "/contents/" + parts[3] + "?ref=" + parts[2]
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
	if e != nil {
		return nil, invalid
	}
	if strings.HasPrefix(target, "https://api.github.com/") || strings.HasPrefix(target, "https://raw.githubusercontent.com/") {
		req.Header.Set("Accept", "application/vnd.github.raw+json")
	} else {
		req.Header.Set("Accept", "application/json, text/plain, */*")
	}
	req.Header.Set("Cache-Control", "no-cache")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := m.client.Do(req)
	if e != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, ErrUnavailable
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if e != nil || len(b) > limit {
		return nil, invalid
	}
	return b, nil
}
