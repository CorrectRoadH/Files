package plugins

import (
	"testing"
)

func TestResolveCommitEndpoint(t *testing.T) {
	ep, ok := resolveCommitEndpoint(Official, "apps/smb/index.ts")
	if !ok {
		t.Fatal("expected official raw catalog source to resolve commit endpoint")
	}
	want := "https://api.github.com/repos/CorrectRoadH/Files/commits?sha=main&path=plugins%2Fapps%2Fsmb&per_page=20"
	if ep.kind != "github" || ep.url != want {
		t.Fatalf("got (%s, %s), want (github, %s)", ep.kind, ep.url, want)
	}

	ep2, ok := resolveCommitEndpoint("https://github.com/org/exts", "extensions/demo/index.ts")
	if !ok {
		t.Fatal("expected github repo source to resolve")
	}
	want2 := "https://api.github.com/repos/org/exts/commits?path=extensions%2Fdemo&per_page=20"
	if ep2.kind != "github" || ep2.url != want2 {
		t.Fatalf("got (%s, %s), want (github, %s)", ep2.kind, ep2.url, want2)
	}

	ep3, ok := resolveCommitEndpoint("https://git.example.com/org/exts", "extensions/demo/index.ts")
	if !ok {
		t.Fatal("expected gitea repo source to resolve")
	}
	want3 := "https://git.example.com/api/v1/repos/org/exts/commits?path=extensions%2Fdemo&limit=20"
	if ep3.kind != "gitea" || ep3.url != want3 {
		t.Fatalf("got (%s, %s), want (gitea, %s)", ep3.kind, ep3.url, want3)
	}

	if _, ok := resolveCommitEndpoint(LocalDev, "apps/smb/index.ts"); ok {
		t.Fatal("local://dev should not resolve remote commits")
	}
}

func TestParseCommitsJSON(t *testing.T) {
	raw := `[{"sha":"abcdef1234567890","html_url":"https://github.com/CorrectRoadH/Files/commit/abcdef1","commit":{"message":"feat(smb): support browse root\n\ndetails","author":{"name":"CorrectRoadH","date":"2026-12-20T01:00:00Z"}}}]`
	items, err := parseCommitsJSON("github", []byte(raw))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(items) != 1 || items[0].SHA != "abcdef1" || items[0].Message != "feat(smb): support browse root" || items[0].Author != "CorrectRoadH" {
		t.Fatalf("unexpected commits: %+v", items)
	}
}
