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
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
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
var grants = []string{"files.read", "files.write", "files.metadata", "store", "cache", "collections", "secrets", "storage.smb", "storage.webdav", "storage.s3", "storage.vault", "events", "vault", "services", "exec", "network", "ui.custom", "schedule"}
var Slots = []string{"menu", "selection", "background", "toolbar", "inspector", "preview", "result", "settings", "page", "command"}
var Events = []string{"created", "updated", "moved", "trashed", "restored", "jobCompleted", "jobFailed"}
var fileTypeTones = []string{"blue", "indigo", "purple", "orange", "amber", "green", "teal", "red", "pink", "slate"}

func Digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// LocalPath reports whether parts is a valid local user path, rejecting
// internal ".files-" prefixed segments.
func LocalPath(parts []string) bool {
	if !ValidPath(parts) {
		return false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".files-") {
			return false
		}
	}
	return true
}
func (p Package) Revision(source string) string {
	b, _ := json.Marshal(p)
	return Digest(source + "\n" + string(b))
}
func validText(s string, n int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= n && !strings.ContainsAny(s, "\x00\r\n")
}

var hotkeyKeyPattern = regexp.MustCompile(`^([A-Z0-9]|F([1-9]|1[0-9]|2[0-4])|ArrowUp|ArrowDown|ArrowLeft|ArrowRight|Enter|Space|Backspace|Delete|Home|End|PageUp|PageDown|Tab|[.,/;'\[\]\\\-=` + "`" + `])$`)

// validHotkey checks that a plugin-declared hotkey is a safe TanStack Hotkeys
// chord containing at least one primary modifier (Mod/Control/Ctrl/Alt/Option/Meta/Command/Cmd)
// and a single valid key token so plugins cannot hijack plain typing keys.
func validHotkey(s string) bool {
	if len(s) == 0 || len(s) > 48 || strings.TrimSpace(s) != s || !utf8.ValidString(s) || strings.ContainsAny(s, " \t\x00\r\n") {
		return false
	}
	parts := strings.Split(s, "+")
	if len(parts) < 2 || len(parts) > 5 {
		return false
	}
	seenMod := map[string]bool{}
	hasPrimary := false
	for _, mod := range parts[:len(parts)-1] {
		switch mod {
		case "Mod", "CommandOrControl", "Control", "Ctrl", "Alt", "Option", "Meta", "Command", "Cmd":
			hasPrimary = true
		case "Shift":
		default:
			return false
		}
		if seenMod[mod] {
			return false
		}
		seenMod[mod] = true
	}
	if !hasPrimary {
		return false
	}
	return hotkeyKeyPattern.MatchString(parts[len(parts)-1])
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

var allowedIcons = []string{
	"activity", "archive", "book-open", "box", "boxes", "cloud", "copy",
	"database", "disc", "edit", "file-check", "file-text", "film", "folder",
	"folder-lock", "folder-open", "globe", "hard-drive", "image", "key",
	"layers", "lock", "network", "palette", "puzzle", "search", "server",
	"shield", "shield-check", "sparkles", "tag", "terminal", "usb", "wrench",
}

func validIcon(name string) bool {
	return name == "" || slices.Contains(allowedIcons, name)
}

func (p Package) valid() bool {
	if !validSchedules(p) || p.API != sdk.Protocol || p.ID == "local" || !idPattern.MatchString(p.ID) || !versionPattern.MatchString(p.Version) || len(p.File) > 256 || !safeFile.MatchString(p.File) || !digestRE.MatchString(p.SHA256) || !validText(p.Name, 128) || len(p.Description) > 1024 || !validIcon(p.Icon) || !validIcon(p.MountIcon) || !validIcon(p.MountedIcon) || len(p.Tags) > 4 || !allowedAll(p.Tags, officialTagIDs) || len(p.I18n) > 16 || len(p.Fields) > 32 || len(p.Actions) > 32 || len(p.Page) > 128 || !allowedAll(p.Permissions, grants) || !allowedAll(p.Events, Events) {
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
	actionSubmenuLen := map[string]int{}
	for _, a := range p.Actions {
		if !idPattern.MatchString(a.ID) || actions[a.ID] || !validText(a.Label, 128) || len(a.Slots) == 0 || !allowedAll(a.Slots, Slots) || !allowedAll(a.Localities, []string{"local", "remote", "virtual"}) || !slices.Contains([]string{"file", "directory", "any", "background"}, a.Kind) || a.Threshold < 0 {
			return false
		}
		if a.Hotkey != "" && !validHotkey(a.Hotkey) {
			return false
		}
		for _, seg := range a.Submenu {
			if !validText(seg, 64) {
				return false
			}
		}
		actions[a.ID] = true
		actionSubmenuLen[a.ID] = len(a.Submenu)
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
	if len(p.Thumbnails) > 32 {
		return false
	}
	for _, ext := range p.Thumbnails {
		if !Segment(ext) {
			return false
		}
	}
	if len(p.FileTypes) > 16 {
		return false
	}
	for _, ft := range p.FileTypes {
		if len(ft.Extensions) == 0 || len(ft.Extensions) > 16 || !validText(ft.Label, 6) || !utf8.ValidString(ft.Label) || strings.IndexFunc(ft.Label, unicode.IsControl) >= 0 || !slices.Contains(fileTypeTones, ft.Tone) {
			return false
		}
		for _, ext := range ft.Extensions {
			if !Segment(ext) {
				return false
			}
		}
	}
	for lang, pack := range p.I18n {
		if !localeKeyPattern.MatchString(lang) {
			return false
		}
		if pack.Name != "" && !validText(pack.Name, 128) {
			return false
		}
		if len(pack.Description) > 1024 || strings.ContainsAny(pack.Description, "\x00\r\n") {
			return false
		}
		if pack.Page != "" && !validText(pack.Page, 128) {
			return false
		}
		for fk, fl := range pack.Fields {
			if !fields[fk] || (fl.Label != "" && !validText(fl.Label, 128)) || len(fl.Hint) > 512 || strings.ContainsAny(fl.Hint, "\x00\r\n") {
				return false
			}
		}
		for ak, al := range pack.Actions {
			if !actions[ak] || (al != "" && !validText(al, 128)) {
				return false
			}
		}
		for ak, sub := range pack.Submenus {
			if !actions[ak] || len(sub) != actionSubmenuLen[ak] {
				return false
			}
			for _, seg := range sub {
				if !validText(seg, 64) {
					return false
				}
			}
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
	if len(data) > maxCatalog || !utf8.Valid(data) || d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || doc.Schema != 1 || doc.Plugins == nil || len(doc.Plugins) > 128 {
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

func originAllowed(host string, origins []string) bool {
	return slices.Contains(origins, "*") || slices.Contains(origins, "https://"+host)
}

// Normalize accepts owner/repository shortcuts, Raycast-style GitHub/Gitea
// repository URLs (auto-discovering extensions/<id>/manifest.json), and
// operator-approved HTTPS catalog.json URLs.
func Normalize(s string, origins []string) (string, error) {
	s = strings.TrimSpace(s)
	if s == LocalDev {
		return LocalDev, nil
	}
	if strings.HasPrefix(s, "https://github.com/") {
		s = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(s, "https://github.com/"), "/"), ".git")
		if strings.EqualFold(s, "CorrectRoadH/Files") {
			return Official, nil
		}
		if !strings.Contains(s, ":") && strings.Count(s, "/") == 1 {
			s = "https://github.com/" + s
		}
	} else if !strings.Contains(s, ":") && strings.Count(s, "/") == 1 {
		s = strings.TrimSuffix(s, ".git")
		if strings.EqualFold(s, "CorrectRoadH/Files") {
			return Official, nil
		}
		s = "https://github.com/" + s
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > 1024 || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", invalid
	}
	// Accept Raycast-style GitHub / Gitea repository URLs: https://<host>/<owner>/<repo>
	cleanPath := strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git")
	if !strings.HasSuffix(cleanPath, "/catalog.json") && repoSlug.MatchString(cleanPath) {
		parts := strings.Split(cleanPath[1:], "/")
		if !ValidPath(parts) {
			return "", invalid
		}
		if u.Host != "github.com" && !originAllowed(u.Host, origins) {
			return "", invalid
		}
		return "https://" + u.Host + cleanPath, nil
	}
	if u.String() != s || !sourcePath.MatchString(u.Path) || !ValidPath(strings.Split(u.Path[1:], "/")) {
		return "", invalid
	}
	if u.Host == "raw.githubusercontent.com" {
		if strings.Count(u.Path, "/") < 4 {
			return "", invalid
		}
	} else if !originAllowed(u.Host, origins) {
		return "", invalid
	}
	return u.String(), nil
}

func (m *Manager) download(ctx context.Context, source, file, token string, limit int) ([]byte, error) {
	if source == LocalDev {
		if file == "" {
			return m.loadDevCatalog()
		}
		return m.readDevFile(file)
	}
	if isRepoSource(source) {
		if file == "" {
			return m.discoverRepoCatalog(ctx, source, token)
		}
		if !safeFile.MatchString(file) {
			return nil, invalid
		}
		host, owner, repo, ok := parseRepo(source)
		if !ok {
			return nil, invalid
		}
		filePath := file
		if !strings.HasPrefix(filePath, "extensions/") && !strings.HasPrefix(filePath, "plugins/") {
			filePath = "plugins/" + filePath
		}
		target, accept := m.repoRawURL(host, owner, repo, filePath)
		data, _, err := m.httpGet(ctx, target, token, accept, limit)
		return data, err
	}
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
	accept := "application/json, text/plain, */*"
	if strings.HasPrefix(target, "https://api.github.com/") || strings.HasPrefix(target, "https://raw.githubusercontent.com/") {
		accept = "application/vnd.github.raw+json"
	}
	// The public raw CDN and GitHub Contents API can fail independently.
	// Keep the original time budget, source identity and integrity checks.
	if source == Official && token == "" {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		rawCtx, stop := context.WithTimeout(ctx, 6*time.Second)
		data, _, err := m.httpGet(rawCtx, target, "", accept, limit)
		stop()
		if !errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
			return data, err
		}
		path := "plugins/catalog.json"
		if file != "" {
			path = "plugins/" + file
		}
		api, mime := m.repoRawURL("github.com", "CorrectRoadH", "Files", path)
		data, _, err = m.httpGet(ctx, api+"?ref=main", "", mime, limit)
		return data, err
	}
	data, _, err := m.httpGet(ctx, target, token, accept, limit)
	return data, err
}
