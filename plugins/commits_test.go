package plugins

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestResolveCommitEndpoint(t *testing.T) {
	ep, ok := resolveCommitEndpoint(Official, "apps/smb/index.ts")
	if !ok {
		t.Fatal("expected official raw catalog source to resolve commit endpoint")
	}
	want := "https://api.github.com/repos/CorrectRoadH/Files/commits?sha=main&path=plugins%2Fapps%2Fsmb&per_page=20"
	if ep.kind != "github" || ep.url != want || ep.filePath != "plugins/apps/smb/index.ts" {
		t.Fatalf("got (%s, %s, %s), want (github, %s)", ep.kind, ep.url, ep.filePath, want)
	}

	ep2, ok := resolveCommitEndpoint("https://github.com/org/exts", "extensions/demo/index.ts")
	if !ok {
		t.Fatal("expected github repo source to resolve")
	}
	want2 := "https://api.github.com/repos/org/exts/commits?path=extensions%2Fdemo&per_page=20"
	if ep2.kind != "github" || ep2.url != want2 || ep2.filePath != "extensions/demo/index.ts" {
		t.Fatalf("got (%s, %s, %s), want (github, %s)", ep2.kind, ep2.url, ep2.filePath, want2)
	}

	ep3, ok := resolveCommitEndpoint("https://git.example.com/org/exts", "extensions/demo/index.ts")
	if !ok {
		t.Fatal("expected gitea repo source to resolve")
	}
	want3 := "https://git.example.com/api/v1/repos/org/exts/commits?path=extensions%2Fdemo&limit=20"
	if ep3.kind != "gitea" || ep3.url != want3 || ep3.filePath != "extensions/demo/index.ts" {
		t.Fatalf("got (%s, %s, %s), want (gitea, %s)", ep3.kind, ep3.url, ep3.filePath, want3)
	}

	if _, ok := resolveCommitEndpoint(LocalDev, "apps/smb/index.ts"); ok {
		t.Fatal("local://dev should not resolve remote commits")
	}
}

func TestParseCommitsJSON(t *testing.T) {
	raw := `[{"sha":"abcdef1234567890","html_url":"https://github.com/CorrectRoadH/Files/commit/abcdef1","commit":{"message":"feat(smb): support browse root\n\ndetails","author":{"name":"CorrectRoadH","date":"2026-12-20T01:00:00Z"},"committer":{"date":"2026-12-20T02:00:00Z"}}}]`
	items, err := parseCommitsJSON("github", []byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(items) != 1 || items[0].SHA != "abcdef1" || items[0].FullSHA != "abcdef1234567890" || items[0].Message != "feat(smb): support browse root" || items[0].Author != "CorrectRoadH" || items[0].CommittedAt != "2026-12-20T02:00:00Z" {
		t.Fatalf("unexpected commits: %+v", items)
	}
}

func TestCommitsSinceLastUpdate(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()

	scriptV1 := `export function run(ctx: Files.Context) { return ctx.ui.message('v1'); }`
	scriptV2 := `export function run(ctx: Files.Context) { return ctx.ui.message('v2'); }`
	scriptV3 := `export function run(ctx: Files.Context) { return ctx.ui.message('v3'); }`

	makePkg := func(version, script string) Package {
		return Package{
			Manifest: sdk.Manifest{
				ID:          "demo",
				Name:        "Demo",
				Description: "Demo plugin",
				Version:     version,
				Permissions: []string{},
				Actions:     []sdk.Action{{ID: "go", Label: "Go", Kind: "background", Slots: []string{"toolbar"}}},
			},
			API:    sdk.Protocol,
			File:   "apps/demo/index.ts",
			SHA256: Digest(script),
		}
	}

	c1 := "1111111111111111111111111111111111111111"
	c2 := "2222222222222222222222222222222222222222"
	c3 := "3333333333333333333333333333333333333333"
	c4 := "4444444444444444444444444444444444444444"

	currentPkg := makePkg("1.0.0", scriptV1)
	currentScript := scriptV1
	upstreamCommits := `[
		{"sha":"` + c1 + `","commit":{"message":"init v1","author":{"name":"dev","date":"2026-12-18T10:00:00Z"}}}
	]`
	commitAPICalls := 0

	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.String(), Official+"?check="):
			data, _ := json.Marshal(map[string]any{"schema": 1, "plugins": []Package{currentPkg}})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
		case r.URL.String() == "https://raw.githubusercontent.com/CorrectRoadH/Files/main/plugins/apps/demo/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(currentScript))}, nil
		case r.URL.Host == "api.github.com" && strings.Contains(r.URL.Path, "/commits"):
			commitAPICalls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(upstreamCommits))}, nil
		case r.URL.String() == "https://raw.githubusercontent.com/CorrectRoadH/Files/"+c1+"/plugins/apps/demo/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(scriptV1))}, nil
		case r.URL.String() == "https://raw.githubusercontent.com/CorrectRoadH/Files/"+c2+"/plugins/apps/demo/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(scriptV2))}, nil
		case r.URL.String() == "https://raw.githubusercontent.com/CorrectRoadH/Files/"+c3+"/plugins/apps/demo/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(scriptV3))}, nil
		default:
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
	})

	// 1. Fresh install: Commits returns recent commits with SinceLast=false.
	cat, err := m.Catalog(ctx, "a", Official, "", true)
	if err != nil || len(cat.Packages) != 1 {
		t.Fatalf("catalog v1: %+v %v", cat, err)
	}
	log1, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !log1.Supported || log1.SinceLast || len(log1.Commits) != 1 || log1.Commits[0].SHA != "1111111" {
		t.Fatalf("fresh install commits: %+v %v", log1, err)
	}

	// Installing right after Commits reuses cached head commit without extra API calls.
	beforeCalls := commitAPICalls
	if err := m.Install(ctx, "a", Change{ID: "demo", Source: Official, Revision: cat.Packages[0].Revision}); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if commitAPICalls != beforeCalls {
		t.Fatalf("expected Install to reuse cached head commit, made %d extra API calls", commitAPICalls-beforeCalls)
	}

	// 2. Two new commits land (c2, c3) -> Commits returns ONLY c3 and c2 (not c1!).
	currentPkg = makePkg("1.1.0", scriptV3)
	currentScript = scriptV3
	upstreamCommits = `[
		{"sha":"` + c3 + `","commit":{"message":"feat: v3 polish","author":{"name":"dev","date":"2026-12-20T12:00:00Z"}}},
		{"sha":"` + c2 + `","commit":{"message":"feat: v2 change","author":{"name":"dev","date":"2026-12-19T12:00:00Z"}}},
		{"sha":"` + c1 + `","commit":{"message":"init v1","author":{"name":"dev","date":"2026-12-18T10:00:00Z"}}}
	]`
	cat2, err := m.Catalog(ctx, "a", Official, "", true)
	if err != nil || !cat2.Packages[0].Update {
		t.Fatalf("catalog v3: %+v %v", cat2, err)
	}
	log2, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !log2.Supported || !log2.SinceLast || log2.BaseCommit != "1111111" {
		t.Fatalf("update commits header: %+v %v", log2, err)
	}
	if len(log2.Commits) != 2 || log2.Commits[0].SHA != "3333333" || log2.Commits[1].SHA != "2222222" {
		t.Fatalf("expected only c3 & c2 after c1, got %+v", log2.Commits)
	}

	// Update to v3 -> records c3 as InstalledCommit.
	if err := m.Install(ctx, "a", Change{ID: "demo", Source: Official, Revision: cat2.Packages[0].Revision}); err != nil {
		t.Fatalf("install v3: %v", err)
	}

	// 3. Metadata-only catalog update (description changed, no new commit in plugin dir) -> 0 commits, SinceLast=true.
	currentPkg.Description = "Updated description only"
	cat3, err := m.Catalog(ctx, "a", Official, "", true)
	if err != nil || !cat3.Packages[0].Update {
		t.Fatalf("catalog metadata update: %+v %v", cat3, err)
	}
	log3, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !log3.Supported || !log3.SinceLast || log3.BaseCommit != "3333333" || len(log3.Commits) != 0 {
		t.Fatalf("expected 0 commits for metadata-only update, got %+v %v", log3, err)
	}

	// 4. Legacy installation (no InstalledCommit or InstalledAt in descriptor) ->
	//    probes historical script and still returns ONLY commits after the installed script!
	legacyPkg := makePkg("1.0.5", scriptV2)
	legacyDesc, _ := json.Marshal(descriptor{Package: legacyPkg})
	if _, err := m.db.ExecContext(ctx,
		`UPDATE files_extensions SET descriptor=$1, script=$2, revision=$3 WHERE username='a' AND id='demo'`,
		string(legacyDesc), scriptV2, legacyPkg.Revision(Official),
	); err != nil {
		t.Fatal(err)
	}
	currentPkg = makePkg("1.2.0", scriptV3)
	upstreamCommits = `[
		{"sha":"` + c4 + `","commit":{"message":"docs: tweak","author":{"name":"dev","date":"2026-12-20T14:00:00Z"}}},
		{"sha":"` + c3 + `","commit":{"message":"feat: v3 polish","author":{"name":"dev","date":"2026-12-20T12:00:00Z"}}},
		{"sha":"` + c2 + `","commit":{"message":"feat: v2 change","author":{"name":"dev","date":"2026-12-19T12:00:00Z"}}},
		{"sha":"` + c1 + `","commit":{"message":"init v1","author":{"name":"dev","date":"2026-12-18T10:00:00Z"}}}
	]`
	if _, err := m.Catalog(ctx, "a", Official, "", true); err != nil {
		t.Fatal(err)
	}
	logLegacy, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !logLegacy.Supported || !logLegacy.SinceLast || logLegacy.BaseCommit != "2222222" {
		t.Fatalf("legacy commit detection failed: %+v %v", logLegacy, err)
	}
	if len(logLegacy.Commits) != 2 || logLegacy.Commits[0].SHA != "4444444" || logLegacy.Commits[1].SHA != "3333333" {
		t.Fatalf("expected only c4 & c3 after legacy c2, got %+v", logLegacy.Commits)
	}

	// 5. Timestamp fallback when InstalledCommit is not in the returned window (e.g. force-push or >20 commits).
	tsDesc, _ := json.Marshal(descriptor{
		Package:         legacyPkg,
		InstalledCommit: "9999999999999999999999999999999999999999",
		InstalledAt:     1797768000, // 2026-12-20T12:00:00Z
	})
	if _, err := m.db.ExecContext(ctx,
		`UPDATE files_extensions SET descriptor=$1 WHERE username='a' AND id='demo'`,
		string(tsDesc),
	); err != nil {
		t.Fatal(err)
	}
	logTS, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !logTS.Supported || !logTS.SinceLast || len(logTS.Commits) != 1 || logTS.Commits[0].SHA != "4444444" {
		t.Fatalf("timestamp fallback failed: %+v %v", logTS, err)
	}

	// 6. After uninstall (retained descriptor=''), Commits treats it as a fresh install again.
	if err := m.Change(ctx, "a", "remove", Change{ID: "demo", Revision: legacyPkg.Revision(Official)}); err != nil {
		t.Fatalf("remove demo: %v", err)
	}
	logRemoved, err := m.Commits(ctx, "a", Official, "demo", "")
	if err != nil || !logRemoved.Supported || logRemoved.SinceLast || len(logRemoved.Commits) != 4 {
		t.Fatalf("reinstall commits should be unfiltered: %+v %v", logRemoved, err)
	}
}

func TestCommitsSinceLastUpdateGiteaLegacyAndManifestOnly(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()

	repoURL := "https://git.example.org/ctrdh/internal"
	if err := m.Source(ctx, "a", repoURL, false); err != nil {
		t.Fatal(err)
	}

	scriptV1 := `export function run(ctx: Files.Context) { return ctx.ui.message('v1'); }`
	scriptV2 := `export function run(ctx: Files.Context) { return ctx.ui.message('v2'); }`
	manifestV1 := `{"id":"reader","name":"Reader","description":"v1","version":"1.0.0","permissions":[],"actions":[{"id":"go","label":"Go","kind":"background","slots":["toolbar"]}]}`
	manifestV2 := `{"id":"reader","name":"Reader","description":"v2","version":"1.1.0","permissions":[],"actions":[{"id":"go","label":"Go","kind":"background","slots":["toolbar"]}]}`

	c1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	c2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	c3 := "cccccccccccccccccccccccccccccccccccccccc"

	curManifest := manifestV2
	curScript := scriptV2
	commitsJSON := `[
		{"sha":"` + c3 + `","commit":{"message":"feat(reader): v2","author":{"name":"dev","date":"2026-12-20T16:00:00Z"}}},
		{"sha":"` + c2 + `","commit":{"message":"chore(reader): v1.1 manifest","author":{"name":"dev","date":"2026-12-19T16:00:00Z"}}},
		{"sha":"` + c1 + `","commit":{"message":"feat(reader): init","author":{"name":"dev","date":"2026-12-18T16:00:00Z"}}}
	]`

	blobV1 := gitBlobSHA1([]byte(scriptV1))
	blobV2 := gitBlobSHA1([]byte(scriptV2))

	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "token gitea-pat" {
			return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("unauthorized"))}, nil
		}
		switch r.URL.Path {
		case "/api/v1/repos/ctrdh/internal/contents/extensions":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"name":"reader","type":"dir"}]`))}, nil
		case "/api/v1/repos/ctrdh/internal/raw/extensions/reader/manifest.json":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(curManifest))}, nil
		case "/api/v1/repos/ctrdh/internal/raw/extensions/reader/index.ts":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(curScript))}, nil
		case "/api/v1/repos/ctrdh/internal/commits":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(commitsJSON))}, nil
		case "/api/v1/repos/ctrdh/internal/contents/extensions/reader/index.ts":
			ref := r.URL.Query().Get("ref")
			blob := blobV2
			if ref == c1 || ref == c2 {
				blob = blobV1
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"sha":"` + blob + `"}`))}, nil
		default:
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found"))}, nil
		}
	})

	// Seed a legacy installed row at v1 (scriptV1, no InstalledCommit/InstalledAt).
	legacyPkg, err := buildExtensionPackage("reader", []byte(manifestV1), []byte(scriptV1), "extensions/")
	if err != nil {
		t.Fatal(err)
	}
	legacyDesc, _ := json.Marshal(descriptor{Package: legacyPkg})
	if _, err := m.db.ExecContext(ctx,
		`INSERT INTO files_extensions(username,id,source,descriptor,script,enabled,revision) VALUES('a','reader',$1,$2,$3,1,$4)`,
		repoURL, string(legacyDesc), scriptV1, legacyPkg.Revision(repoURL),
	); err != nil {
		t.Fatal(err)
	}

	cat, err := m.Catalog(ctx, "a", repoURL, "gitea-pat", true)
	if err != nil || len(cat.Packages) != 1 || !cat.Packages[0].Update {
		t.Fatalf("gitea catalog: %+v %v", cat, err)
	}

	// Legacy blob matching via Gitea contents API finds c2 (most recent commit with scriptV1)
	// and returns ONLY c3!
	log, err := m.Commits(ctx, "a", repoURL, "reader", "gitea-pat")
	if err != nil || !log.Supported || !log.SinceLast || log.BaseCommit != "bbbbbbb" {
		t.Fatalf("gitea legacy commits: %+v %v", log, err)
	}
	if len(log.Commits) != 1 || log.Commits[0].SHA != "ccccccc" {
		t.Fatalf("expected only c3, got %+v", log.Commits)
	}
}
