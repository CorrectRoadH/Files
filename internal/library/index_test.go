package library

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func hitPaths(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = strings.Join(h.Path, "/")
	}
	sort.Strings(out)
	return out
}

func TestFilenameSearchCacheHitAndAllowIsolation(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("shared/public", 0700))
	check(t, r.MkdirAll("shared/secret", 0700))
	check(t, r.MkdirAll("shared/.hidden", 0700))
	check(t, r.WriteFile("shared/public/report.pdf", []byte("pub"), 0600))
	check(t, r.WriteFile("shared/secret/report.pdf", []byte("sec"), 0600))
	check(t, r.WriteFile("shared/.hidden/report.pdf", []byte("hid"), 0600))
	check(t, r.WriteFile("shared/public/noperm.pdf", []byte("np"), 0000))
	check(t, r.Symlink("secret", "shared/link"))

	// Restore 0600 on cleanup so t.TempDir() removal always succeeds.
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(r.Name(), "shared/public/noperm.pdf"), 0600)
	})

	buildsBefore := defaultSearchIndex.builds.Load()
	hitsBefore := defaultSearchIndex.hits.Load()

	// Caller 1: denied access to shared/secret; must never even evaluate allow on descendants.
	allowPublicOnly := func(p []string) bool {
		if len(p) > 2 && p[1] == "secret" {
			t.Fatalf("allow called on descendant of denied directory: %v", p)
		}
		return len(p) < 2 || p[1] != "secret"
	}

	hits1, err := Search(ctx, r, []string{"shared"}, "*.pdf", false, allowPublicOnly)
	check(t, err)
	if got := hitPaths(hits1); len(got) != 1 || got[0] != "shared/public/report.pdf" {
		t.Fatalf("caller1 unexpected hits: %v", got)
	}
	if defaultSearchIndex.builds.Load() != buildsBefore+1 {
		t.Fatalf("expected 1 snapshot build, got %d", defaultSearchIndex.builds.Load()-buildsBefore)
	}

	// Caller 2: allowed access to everything; must hit the cache and see both reports (still excluding .hidden, link, 0000).
	hits2, err := Search(ctx, r, []string{"shared"}, "*.pdf", false, nil)
	check(t, err)
	got2 := hitPaths(hits2)
	if len(got2) != 2 || got2[0] != "shared/public/report.pdf" || got2[1] != "shared/secret/report.pdf" {
		t.Fatalf("caller2 unexpected hits: %v", got2)
	}
	if defaultSearchIndex.builds.Load() != buildsBefore+1 {
		t.Fatalf("expected cache hit without rebuild, builds=%d", defaultSearchIndex.builds.Load()-buildsBefore)
	}
	if defaultSearchIndex.hits.Load() < hitsBefore+1 {
		t.Fatalf("expected cache hit counter to increment")
	}

	// Caller 1 again on cached snapshot: still must NOT leak shared/secret/report.pdf.
	hits3, err := Search(ctx, r, []string{"shared"}, "report", false, allowPublicOnly)
	check(t, err)
	if got := hitPaths(hits3); len(got) != 1 || got[0] != "shared/public/report.pdf" {
		t.Fatalf("caller1 second query leaked paths: %v", got)
	}
	if defaultSearchIndex.builds.Load() != buildsBefore+1 {
		t.Fatalf("expected cache hit on third query, builds=%d", defaultSearchIndex.builds.Load()-buildsBefore)
	}
}

func TestFilenameSearchCacheInvalidatesOnMtimeChange(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("docs", 0700))
	check(t, r.WriteFile("docs/alpha.pdf", []byte("a"), 0600))

	hits, err := Search(ctx, r, []string{"docs"}, "*.pdf", false, nil)
	check(t, err)
	if got := hitPaths(hits); len(got) != 1 || got[0] != "docs/alpha.pdf" {
		t.Fatalf("initial hits: %v", got)
	}

	// Create a new file and explicitly bump directory mtime to avoid coarse filesystem tick ambiguity.
	check(t, r.WriteFile("docs/beta.pdf", []byte("b"), 0600))
	docsPath := filepath.Join(r.Name(), "docs")
	future := time.Now().Add(2 * time.Second)
	check(t, os.Chtimes(docsPath, future, future))

	buildsBefore := defaultSearchIndex.builds.Load()
	hits, err = Search(ctx, r, []string{"docs"}, "*.pdf", false, nil)
	check(t, err)
	got := hitPaths(hits)
	if len(got) != 2 || got[0] != "docs/alpha.pdf" || got[1] != "docs/beta.pdf" {
		t.Fatalf("expected refreshed hits with beta.pdf, got %v", got)
	}
	if defaultSearchIndex.builds.Load() != buildsBefore+1 {
		t.Fatalf("expected rebuild after mtime change, got %d", defaultSearchIndex.builds.Load()-buildsBefore)
	}
}

func TestFilenameSearchWildcardAndSubstringParity(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("mix/SubDir", 0700))
	check(t, r.WriteFile("mix/Annual_Report_2026.PDF", []byte("pdf"), 0600))
	check(t, r.WriteFile("mix/SubDir/notes.txt", []byte("txt"), 0600))
	check(t, r.WriteFile("mix/SubDir/draft.pdf", []byte("pdf2"), 0600))

	cases := []struct {
		query string
		want  []string
	}{
		{"*.pdf", []string{"mix/Annual_Report_2026.PDF", "mix/SubDir/draft.pdf"}},
		{"report", []string{"mix/Annual_Report_2026.PDF"}},
		{"subdir", []string{"mix/SubDir"}},
		{"?raft.pdf", []string{"mix/SubDir/draft.pdf"}},
		{"notes", []string{"mix/SubDir/notes.txt"}},
	}

	for _, tc := range cases {
		hits, err := Search(ctx, r, []string{"mix"}, tc.query, false, nil)
		check(t, err)
		got := hitPaths(hits)
		if len(got) != len(tc.want) {
			t.Fatalf("query %q: got %v want %v", tc.query, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("query %q: got %v want %v", tc.query, got, tc.want)
			}
		}
	}
}

func TestSearchIndexCacheTTLAndLRUEviction(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cache := newSearchIndexCache(2, 20*time.Second)
	cache.now = func() time.Time { return now }

	r := fixture(t)
	ctx := t.Context()
	for _, d := range []string{"d1", "d2", "d3"} {
		check(t, r.MkdirAll(d, 0700))
		check(t, r.WriteFile(d+"/file.txt", []byte(d), 0600))
	}

	allowAll := func([]string) bool { return true }
	for _, d := range []string{"d1", "d2"} {
		hits, ok, err := cache.search(ctx, r, []string{d}, "file", false, allowAll)
		check(t, err)
		if !ok || len(hits) != 1 {
			t.Fatalf("%s: ok=%v hits=%v", d, ok, hits)
		}
	}
	// Access d1 so d2 becomes LRU.
	_, ok, err := cache.search(ctx, r, []string{"d1"}, "file", false, allowAll)
	check(t, err)
	if !ok || cache.hits.Load() != 1 {
		t.Fatalf("expected cache hit for d1, hits=%d", cache.hits.Load())
	}
	// Insert d3 -> evicts d2 (LRU).
	_, ok, err = cache.search(ctx, r, []string{"d3"}, "file", false, allowAll)
	check(t, err)
	if !ok {
		t.Fatal("d3 not cached")
	}
	cache.mu.Lock()
	_, hasD1 := cache.items[indexKey{r.Name(), "d1"}]
	_, hasD2 := cache.items[indexKey{r.Name(), "d2"}]
	_, hasD3 := cache.items[indexKey{r.Name(), "d3"}]
	cache.mu.Unlock()
	if !hasD1 || hasD2 || !hasD3 {
		t.Fatalf("unexpected LRU state: d1=%v d2=%v d3=%v", hasD1, hasD2, hasD3)
	}

	// Advance past TTL -> d1 must expire and rebuild.
	now = now.Add(21 * time.Second)
	buildsBefore := cache.builds.Load()
	_, ok, err = cache.search(ctx, r, []string{"d1"}, "file", false, allowAll)
	check(t, err)
	if !ok || cache.builds.Load() != buildsBefore+1 {
		t.Fatalf("expected TTL expiry rebuild, builds=%d", cache.builds.Load()-buildsBefore)
	}
}

func TestFilenameSearchConcurrentRace(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	for i := range 8 {
		dir := fmt.Sprintf("proj/mod%d", i)
		check(t, r.MkdirAll(dir, 0700))
		for j := range 10 {
			check(t, r.WriteFile(fmt.Sprintf("%s/doc_%d.pdf", dir, j), []byte("data"), 0600))
		}
	}

	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			allow := func(p []string) bool {
				if id%2 == 0 && len(p) >= 2 && p[1] == "mod0" {
					return false
				}
				return true
			}
			for range 20 {
				q := "*.pdf"
				if id%3 == 0 {
					q = "doc_5"
				}
				hits, err := Search(ctx, r, []string{"proj"}, q, false, allow)
				if err != nil {
					t.Errorf("goroutine %d search error: %v", id, err)
					return
				}
				if id%2 == 0 {
					for _, h := range hits {
						if len(h.Path) >= 2 && h.Path[1] == "mod0" {
							t.Errorf("goroutine %d saw denied path %v", id, h.Path)
							return
						}
					}
				}
			}
		}(g)
	}
	wg.Wait()
}
