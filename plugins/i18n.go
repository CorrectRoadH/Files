package plugins

import (
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

// TagInfo describes an official curated plugin category tag.
// Plugins may only pick from OfficialTags so the marketplace stays consistent.
type TagInfo struct {
	ID    string            `json:"id"`
	Label string            `json:"label"`
	I18n  map[string]string `json:"-"`
}

// OfficialTags is the canonical taxonomy maintained by Files.
var OfficialTags = []TagInfo{
	{ID: "storage", Label: "存储与挂载", I18n: map[string]string{"en": "Storage"}},
	{ID: "security", Label: "加密与安全", I18n: map[string]string{"en": "Security"}},
	{ID: "productivity", Label: "效率工具", I18n: map[string]string{"en": "Productivity"}},
	{ID: "analysis", Label: "分析与统计", I18n: map[string]string{"en": "Analysis"}},
	{ID: "media", Label: "媒体与阅读", I18n: map[string]string{"en": "Media"}},
	{ID: "developer", Label: "开发与文本", I18n: map[string]string{"en": "Developer"}},
	{ID: "backup", Label: "备份与同步", I18n: map[string]string{"en": "Backup"}},
	{ID: "automation", Label: "后台任务", I18n: map[string]string{"en": "Background Jobs"}},
}

var officialTagIDs = func() []string {
	ids := make([]string, len(OfficialTags))
	for i, t := range OfficialTags {
		ids[i] = t.ID
	}
	return ids
}()

var localeKeyPattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// RequestLocale resolves the preferred BCP-47 locale from the HTTP request:
// explicit ?lang= query override > X-Files-Locale (active UI language) >
// Accept-Language header, defaulting to "zh-CN".
func RequestLocale(r *http.Request) string {
	if r == nil {
		return "zh-CN"
	}
	if q := strings.TrimSpace(r.URL.Query().Get("lang")); q != "" && localeKeyPattern.MatchString(q) {
		return q
	}
	if ui := strings.TrimSpace(r.Header.Get("X-Files-Locale")); ui != "" {
		return ResolveLocale(ui)
	}
	return ResolveLocale(r.Header.Get("Accept-Language"))
}

// ResolveLocale parses an Accept-Language header value and returns the highest-
// priority valid BCP-47 tag, defaulting to "zh-CN".
func ResolveLocale(header string) string {
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if tag == "" || tag == "*" {
			continue
		}
		tag = strings.ReplaceAll(tag, "_", "-")
		parts := strings.Split(tag, "-")
		parts[0] = strings.ToLower(parts[0])
		if len(parts) > 1 && len(parts[1]) == 2 {
			parts[1] = strings.ToUpper(parts[1])
		}
		norm := strings.Join(parts, "-")
		if localeKeyPattern.MatchString(norm) {
			return norm
		}
	}
	return "zh-CN"
}

func localeFallbacks(locale string) []string {
	norm := ResolveLocale(locale)
	out := []string{norm}
	if idx := strings.IndexByte(norm, '-'); idx > 0 {
		out = append(out, norm[:idx])
	}
	return out
}

// LocalizedTags returns the official tag list with labels localized for locale.
func LocalizedTags(locale string) []TagInfo {
	fallbacks := localeFallbacks(locale)
	out := make([]TagInfo, len(OfficialTags))
	for i, tag := range OfficialTags {
		label := tag.Label
		for _, fb := range fallbacks {
			if v, ok := tag.I18n[fb]; ok && v != "" {
				label = v
				break
			}
		}
		out[i] = TagInfo{ID: tag.ID, Label: label}
	}
	return out
}

// LocalizeManifest returns a copy of m with any matching locale overrides
// applied (falling back to the base manifest fields when omitted).
// Revision digests are always computed from the raw manifest before localization.
func LocalizeManifest(m sdk.Manifest, locale string) sdk.Manifest {
	if len(m.I18n) == 0 {
		return m
	}
	var pack sdk.LocalePack
	matched := false
	for _, fb := range localeFallbacks(locale) {
		if p, ok := m.I18n[fb]; ok {
			pack = p
			matched = true
			break
		}
	}
	if !matched {
		return m
	}
	out := m
	if pack.Name != "" {
		out.Name = pack.Name
	}
	if pack.Description != "" {
		out.Description = pack.Description
	}
	if pack.Page != "" {
		out.Page = pack.Page
	}
	if len(pack.Fields) > 0 && len(m.Fields) > 0 {
		fields := slices.Clone(m.Fields)
		for i := range fields {
			if fl, ok := pack.Fields[fields[i].Key]; ok {
				if fl.Label != "" {
					fields[i].Label = fl.Label
				}
				if fl.Hint != "" {
					fields[i].Hint = fl.Hint
				}
			}
		}
		out.Fields = fields
	}
	if (len(pack.Actions) > 0 || len(pack.Submenus) > 0) && len(m.Actions) > 0 {
		actions := slices.Clone(m.Actions)
		for i := range actions {
			if label, ok := pack.Actions[actions[i].ID]; ok && label != "" {
				actions[i].Label = label
			}
			if sub, ok := pack.Submenus[actions[i].ID]; ok && len(sub) == len(actions[i].Submenu) {
				actions[i].Submenu = slices.Clone(sub)
			}
		}
		out.Actions = actions
	}
	return out
}
