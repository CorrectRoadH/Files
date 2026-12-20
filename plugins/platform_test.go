package plugins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func makePackage(id, code string, m sdk.Manifest) Package {
	m.ID = id
	if m.Name == "" {
		m.Name = "Test Plugin"
	}
	if m.Version == "" {
		m.Version = "1.0.0"
	}
	return Package{
		Manifest: m,
		API:      sdk.Protocol,
		File:     "apps/" + id + ".js",
		SHA256:   Digest(code),
	}
}

func TestPlatformManifestValidation(t *testing.T) {
	code := `export function run(ctx) { return { text: "ok" }; }`
	pkg := makePackage("platform_manifest", code, sdk.Manifest{
		Permissions: []string{"files.read", "files.write"},
		Actions: []sdk.Action{{
			ID:    "cmd",
			Label: "Run Command",
			Slots: []string{"command", "toolbar"},
			Kind:  "background",
		}},
	})
	if !pkg.valid() {
		t.Fatalf("expected package with files.write permission and command slot to be valid")
	}

	// Unknown slot still rejected.
	badSlot := pkg
	badSlot.Actions = []sdk.Action{{
		ID:    "cmd",
		Label: "Run Command",
		Slots: []string{"nonexistent"},
		Kind:  "background",
	}}
	if badSlot.valid() {
		t.Fatalf("expected unknown slot to be rejected")
	}
}

func TestOnSearchCompileRequirement(t *testing.T) {
	ctx := context.Background()

	// Search: true without onSearch export must fail with ErrMissing.
	missingCode := `export function run(ctx) { return { text: "ok" }; }`
	pkgMissing := makePackage("search_missing", missingCode, sdk.Manifest{
		Permissions: []string{"store"},
		Search:      true,
	})
	if _, err := compile(ctx, pkgMissing, missingCode); !errors.Is(err, ErrMissing) {
		t.Fatalf("expected ErrMissing when search:true lacks onSearch, got %v", err)
	}

	// Search-only plugin (no actions/fields/page) with onSearch compiles cleanly.
	validCode := `export function onSearch(ctx) { return { hits: [{ title: "Hello", icon: "search" }] }; }`
	pkgValid := makePackage("search_only", validCode, sdk.Manifest{
		Permissions: []string{"store"},
		Search:      true,
	})
	if !pkgValid.valid() {
		t.Fatalf("expected search-only manifest to be valid")
	}
	prog, err := compile(ctx, pkgValid, validCode)
	if err != nil {
		t.Fatalf("expected search-only plugin to compile, got %v", err)
	}
	res, err := prog.Call(ctx, sdk.Request{Hook: "onSearch", Input: "hello"}, nil)
	if err != nil {
		t.Fatalf("onSearch call failed: %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Title != "Hello" || res.Hits[0].Icon != "search" {
		t.Fatalf("unexpected onSearch hits: %+v", res.Hits)
	}
}

func TestFilesWritePermissionAndHookGating(t *testing.T) {
	ctx := context.Background()
	code := `
export function run(ctx) { return ctx.files.writeText("a.txt", "hello"); }
export function matches(ctx) { ctx.files.writeText("a.txt", "hello"); return true; }
export function onOpen(ctx) { ctx.files.mkdir("dir"); return { text: "opened" }; }
export function page(ctx) { ctx.files.rename(0, "b.txt"); return { text: "paged" }; }
export function onSearch(ctx) { ctx.files.writeText("a.txt", "hello"); return { hits: [] }; }
export function onEvent(ctx) { ctx.files.writeBase64("a.bin", "AQID"); return {}; }
`
	stubBridge := func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		return map[string]any{"ok": method}, nil
	}

	// Without files.write permission: denied even in run.
	noWritePkg := makePackage("no_write", code, sdk.Manifest{
		Permissions: []string{"files.read", "events"},
		Actions:     []sdk.Action{{ID: "go", Label: "Go", Slots: []string{"command"}, Kind: "background"}},
		Preview:     []string{"txt"},
		Page:        "Page",
		Events:      []string{"created"},
		Search:      true,
	})
	noWriteProg, err := compile(ctx, noWritePkg, code)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	if _, err := noWriteProg.Call(ctx, sdk.Request{Hook: "run"}, stubBridge); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied without files.write, got %v", err)
	}

	// With files.write permission: allowed in run, onOpen, page; denied in matches, onSearch, onEvent.
	writePkg := makePackage("with_write", code, sdk.Manifest{
		Permissions: []string{"files.read", "files.write", "events"},
		Actions:     []sdk.Action{{ID: "go", Label: "Go", Slots: []string{"command"}, Kind: "background"}},
		Preview:     []string{"txt"},
		Page:        "Page",
		Events:      []string{"created"},
		Search:      true,
	})
	writeProg, err := compile(ctx, writePkg, code)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	for _, hook := range []string{"run", "onOpen", "page"} {
		if _, err := writeProg.Call(ctx, sdk.Request{Hook: hook}, stubBridge); err != nil {
			t.Fatalf("expected files.write allowed in %s, got %v", hook, err)
		}
	}
	for _, hook := range []string{"matches", "onSearch", "onEvent"} {
		if _, err := writeProg.Call(ctx, sdk.Request{Hook: hook}, stubBridge); !errors.Is(err, ErrDenied) {
			t.Fatalf("expected files.write denied in %s, got %v", hook, err)
		}
	}
}

func TestOnSearchBridgeRestrictions(t *testing.T) {
	ctx := context.Background()
	fullPerms := []string{"store", "collections", "cache", "secrets", "exec", "network", "services", "vault", "files.read", "files.write"}

	allowedCode := `export function onSearch(ctx) {
		const a = ctx.store.get("k");
		const b = ctx.store.keys();
		const c = ctx.collections.get("col", "k");
		const d = ctx.collections.list("col");
		const e = ctx.cache.get("k");
		return { hits: [{ title: "ok:" + [a, b, c, d, e].length }] };
	}`
	prog, err := compile(ctx, makePackage("search_reads", allowedCode, sdk.Manifest{
		Permissions: fullPerms,
		Search:      true,
	}), allowedCode)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	bridge := func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		return method, nil
	}
	res, err := prog.Call(ctx, sdk.Request{Hook: "onSearch", Input: "q"}, bridge)
	if err != nil || len(res.Hits) != 1 || res.Hits[0].Title != "ok:5" {
		t.Fatalf("expected read methods allowed in onSearch, got res=%+v err=%v", res, err)
	}

	deniedSnippets := []struct {
		name string
		call string
	}{
		{"store.set", `ctx.store.set("k", 1)`},
		{"store.delete", `ctx.store.delete("k")`},
		{"store.batch", `ctx.store.batch([{key:"k", value:1}])`},
		{"store.compareAndSet", `ctx.store.compareAndSet("k", 1, 2)`},
		{"collections.set", `ctx.collections.set("c", "k", 1)`},
		{"collections.delete", `ctx.collections.delete("c", "k")`},
		{"cache.set", `ctx.cache.set("k", 1, 60)`},
		{"cache.delete", `ctx.cache.delete("k")`},
		{"secrets.get", `ctx.secrets.get("k")`},
		{"exec.run", `ctx.exec.run("echo", ["hi"])`},
		{"http.fetch", `ctx.http.fetch("https://example.com")`},
		{"services.request", `ctx.services.request(0)`},
		{"vault.inspect", `ctx.vault.inspect(0)`},
		{"files.writeText", `ctx.files.writeText("x.txt", "hi")`},
		{"files.mkdir", `ctx.files.mkdir("x")`},
	}
	for _, tc := range deniedSnippets {
		t.Run(tc.name, func(t *testing.T) {
			code := `export function onSearch(ctx) { ` + tc.call + `; return { hits: [] }; }`
			p, err := compile(ctx, makePackage("deny_search", code, sdk.Manifest{
				Permissions: fullPerms,
				Search:      true,
			}), code)
			if err != nil {
				t.Fatalf("compile failed: %v", err)
			}
			if _, err := p.Call(ctx, sdk.Request{Hook: "onSearch", Input: "q"}, bridge); !errors.Is(err, ErrDenied) {
				t.Fatalf("expected ErrDenied for %s in onSearch, got %v", tc.name, err)
			}
		})
	}
}

func TestActionItemNavigateAndResultNavigateValidation(t *testing.T) {
	// Valid ActionItem with Navigate only.
	if err := validateActionItem(sdk.ActionItem{
		Label:    "Open Folder",
		Navigate: []string{"docs", "2026"},
	}); err != nil {
		t.Fatalf("expected ActionItem with valid Navigate to pass, got %v", err)
	}

	// ActionItem with no trigger at all must fail.
	if err := validateActionItem(sdk.ActionItem{Label: "Empty"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty ActionItem, got %v", err)
	}

	// ActionItem with invalid Navigate paths must fail.
	for _, bad := range [][]string{{".."}, {"docs", ".."}, {".files-internal"}, {"a/b"}} {
		if err := validateActionItem(sdk.ActionItem{Label: "Bad", Navigate: bad}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for ActionItem.Navigate=%v, got %v", bad, err)
		}
	}

	// Result.Navigate and Result.Refresh via Program.Call.
	ctx := context.Background()
	okCode := `export function run(ctx) { return { text: "done", refresh: true, navigate: ["projects", "demo"] }; }`
	prog, err := compile(ctx, makePackage("nav_ok", okCode, sdk.Manifest{
		Actions: []sdk.Action{{ID: "go", Label: "Go", Slots: []string{"command"}, Kind: "background"}},
	}), okCode)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	res, err := prog.Call(ctx, sdk.Request{Hook: "run"}, nil)
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if !res.Refresh || len(res.Navigate) != 2 || res.Navigate[0] != "projects" || res.Navigate[1] != "demo" {
		t.Fatalf("unexpected result: %+v", res)
	}

	badCode := `export function run(ctx) { return { text: "bad", navigate: ["..", "etc"] }; }`
	badProg, err := compile(ctx, makePackage("nav_bad", badCode, sdk.Manifest{
		Actions: []sdk.Action{{ID: "go", Label: "Go", Slots: []string{"command"}, Kind: "background"}},
	}), badCode)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	if _, err := badProg.Call(ctx, sdk.Request{Hook: "run"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad Result.Navigate, got %v", err)
	}
}

func TestSearchHitValidation(t *testing.T) {
	// Valid hits up to 50.
	validHits := make([]sdk.SearchHit, 50)
	for i := range validHits {
		validHits[i] = sdk.SearchHit{
			Title:     "Hit",
			Subtitle:  "Sub",
			Snippet:   "Matched text",
			Icon:      "file",
			Path:      []string{"docs", "readme.md"},
			Directory: false,
			Value:     "item-1",
		}
	}
	if err := validateSearchHits(validHits); err != nil {
		t.Fatalf("expected 50 valid hits to pass, got %v", err)
	}

	// 51 hits rejected.
	if err := validateSearchHits(append(validHits, sdk.SearchHit{Title: "Overflow"})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected >50 hits to fail with ErrInvalid, got %v", err)
	}

	badCases := []struct {
		name string
		hit  sdk.SearchHit
	}{
		{"empty title", sdk.SearchHit{Title: "   "}},
		{"newline title", sdk.SearchHit{Title: "a\nb"}},
		{"long title", sdk.SearchHit{Title: strings.Repeat("a", 257)}},
		{"long subtitle", sdk.SearchHit{Title: "ok", Subtitle: strings.Repeat("s", 257)}},
		{"long snippet", sdk.SearchHit{Title: "ok", Snippet: strings.Repeat("s", 513)}},
		{"invalid icon", sdk.SearchHit{Title: "ok", Icon: "not-an-icon"}},
		{"traversal path", sdk.SearchHit{Title: "ok", Path: []string{"..", "secret"}}},
		{"internal path", sdk.SearchHit{Title: "ok", Path: []string{".files-tmp"}}},
		{"long value", sdk.SearchHit{Title: "ok", Value: strings.Repeat("v", 1025)}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateSearchHits([]sdk.SearchHit{tc.hit}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestWriteBase64LargePayloadBudget(t *testing.T) {
	ctx := context.Background()
	// 2 MiB binary -> ~2.67 MiB base64, well beyond default 64 KiB decodeOpts.
	raw := make([]byte, 2<<20)
	for i := range raw {
		raw[i] = byte(i % 251)
	}
	b64 := base64.StdEncoding.EncodeToString(raw)

	code := `export function run(ctx) {
		const chunk = ctx.input;
		// Repeat to create a ~2.7 MiB base64 payload inside JS.
		const full = "` + b64[:1024] + `".repeat(256);
		const res = ctx.files.writeBase64("big.bin", full, true);
		return { text: "wrote:" + res.len };
	}`
	pkg := makePackage("big_write", code, sdk.Manifest{
		Permissions: []string{"files.write"},
		Actions:     []sdk.Action{{ID: "go", Label: "Go", Slots: []string{"command"}, Kind: "background"}},
	})
	prog, err := compile(ctx, pkg, code)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	var gotLen int
	bridge := func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		if method != "files.writeBase64" {
			return nil, ErrDenied
		}
		var payload string
		if err := json.Unmarshal(args[1], &payload); err != nil {
			return nil, err
		}
		gotLen = len(payload)
		return map[string]any{"len": gotLen}, nil
	}
	res, err := prog.Call(ctx, sdk.Request{Hook: "run"}, bridge)
	if err != nil {
		t.Fatalf("large writeBase64 call failed: %v", err)
	}
	if gotLen != 1024*256 || res.Text != "wrote:262144" {
		t.Fatalf("unexpected large write result: gotLen=%d text=%q", gotLen, res.Text)
	}
}

func TestActionHotkeyValidation(t *testing.T) {
	good := []string{"Mod+Shift+C", "Alt+Shift+R", "Mod+Shift+M", "Control+Alt+F5", "Mod+."}
	for _, hk := range good {
		pkg := makePackage("hk_ok", `export function run() { return {}; }`, sdk.Manifest{
			Actions: []sdk.Action{{ID: "go", Label: "Go", Hotkey: hk, Slots: []string{"menu"}, Kind: "file"}},
		})
		if !pkg.valid() {
			t.Fatalf("expected valid hotkey %q to pass", hk)
		}
	}
	bad := []string{"A", "Shift+A", "Escape", "Mod+", "Mod+Mod+A", "Ctrl+A\n", "Mod+Shift+UnknownKey", "Mod+Shift+a"}
	for _, hk := range bad {
		pkg := makePackage("hk_bad", `export function run() { return {}; }`, sdk.Manifest{
			Actions: []sdk.Action{{ID: "go", Label: "Go", Hotkey: hk, Slots: []string{"menu"}, Kind: "file"}},
		})
		if pkg.valid() {
			t.Fatalf("expected invalid hotkey %q to fail", hk)
		}
	}
}
