package plugins

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestCatalogTagsAndI18nValidation(t *testing.T) {
	raw, err := os.ReadFile("catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	pkgs, err := parse(raw)
	if err != nil {
		t.Fatalf("official catalog.json failed validation: %v", err)
	}
	if len(pkgs) < 10 {
		t.Fatalf("expected official plugins, got %d", len(pkgs))
	}
	for _, p := range pkgs {
		if len(p.Tags) == 0 {
			t.Errorf("official plugin %s missing tags", p.ID)
		}
		if _, ok := p.I18n["en"]; !ok {
			t.Errorf("official plugin %s missing en i18n pack", p.ID)
		}
	}

	// Verify localization fallback & revision stability
	var smb Package
	for _, p := range pkgs {
		if p.ID == "smb" {
			smb = p
			break
		}
	}
	revZh := smb.Revision(Official)
	en := LocalizeManifest(smb.Manifest, "en-US,en;q=0.9,zh-CN;q=0.8")
	if en.Name != "SMB Shares" {
		t.Fatalf("expected English name, got %q", en.Name)
	}
	zh := LocalizeManifest(smb.Manifest, "zh-CN,zh;q=0.9")
	if zh.Name != smb.Name {
		t.Fatalf("expected default Chinese name, got %q", zh.Name)
	}
	if smb.Revision(Official) != revZh {
		t.Fatal("localization must not mutate base package revision")
	}

	// Reject non-official tag
	bad := smb
	bad.Tags = []string{"custom-unapproved-tag"}
	if bad.valid() {
		t.Fatal("expected unapproved tag to fail validation")
	}
	// Reject > 4 tags
	tooMany := smb
	tooMany.Tags = []string{"storage", "security", "productivity", "analysis", "media"}
	if tooMany.valid() {
		t.Fatal("expected >4 tags to fail validation")
	}
	// Reject unknown field in i18n
	badI18n := smb
	badI18n.I18n = map[string]sdk.LocalePack{
		"en": {Fields: map[string]sdk.FieldLocale{"nonexistent": {Label: "Bad"}}},
	}
	if badI18n.valid() {
		t.Fatal("expected unknown i18n field key to fail validation")
	}
	// Reject invalid locale key
	badLang := smb
	badLang.I18n = map[string]sdk.LocalePack{
		"bad_lang!": {Name: "Bad"},
	}
	if badLang.valid() {
		t.Fatal("expected invalid locale key to fail validation")
	}
}

func TestRequestLocalePrecedence(t *testing.T) {
	// Browser sends en-US Accept-Language, but UI explicitly sends X-Files-Locale: zh-CN.
	req := httptest.NewRequest("POST", "/api/session", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9,zh-CN;q=0.8")
	req.Header.Set("X-Files-Locale", "zh-CN")
	if got := RequestLocale(req); got != "zh-CN" {
		t.Fatalf("expected X-Files-Locale zh-CN to win over Accept-Language, got %q", got)
	}
	// Explicit ?lang= overrides both headers.
	reqQ := httptest.NewRequest("GET", "/api/session?lang=en", nil)
	reqQ.Header.Set("X-Files-Locale", "zh-CN")
	if got := RequestLocale(reqQ); got != "en" {
		t.Fatalf("expected ?lang=en to win, got %q", got)
	}
	// Without X-Files-Locale, falls back to Accept-Language.
	reqAPI := httptest.NewRequest("POST", "/api/session", nil)
	reqAPI.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if got := RequestLocale(reqAPI); got != "en-US" {
		t.Fatalf("expected Accept-Language fallback en-US, got %q", got)
	}
}
