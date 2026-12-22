package library

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waitUntilReady(t *testing.T, idx *SearchIndex, timeout time.Duration) IndexStatus {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := idx.Status()
		if st.Ready && !st.Indexing {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("SearchIndex did not become ready within %v: %+v", timeout, idx.Status())
	return IndexStatus{}
}

func TestQueryParsingAndFilters(t *testing.T) {
	// Invalid queries
	for _, bad := range []string{"", "   ", strings.Repeat("a", 513)} {
		_, err := ParseQuery(bad)
		if err == nil {
			t.Fatalf("expected error for %q", bad)
		}
		if msg, ok := UserMessage(err); !ok || msg == "" {
			t.Fatalf("expected UserMessage for %v", err)
		}
	}
	if _, err := ParseQuery("[invalid"); err == nil {
		t.Fatal("expected error for invalid wildcard pattern")
	} else if msg, ok := UserMessage(err); !ok || msg == "" {
		t.Fatalf("expected UserMessage for bad pattern, got %v", err)
	}

	// ext: filter
	pq, err := ParseQuery("ext:pdf,.md report")
	check(t, err)
	if pq.KindFilter != "file" || pq.ContentQuery != "report" || len(pq.Exts) != 2 {
		t.Fatalf("unexpected ext query: %+v", pq)
	}
	if !pq.MatchFilters(false, "pdf", 10) || !pq.MatchFilters(false, "md", 10) {
		t.Fatal("expected pdf and md to match")
	}
	if pq.MatchFilters(false, "txt", 10) || pq.MatchFilters(true, "", 0) {
		t.Fatal("unexpected filter match")
	}

	// type: filters
	pqDir, err := ParseQuery("type:dir 2026")
	check(t, err)
	if !pqDir.MatchFilters(true, "", 0) || pqDir.MatchFilters(false, "txt", 10) {
		t.Fatalf("type:dir filter mismatch: %+v", pqDir)
	}
	pqImg, err := ParseQuery("type:图片")
	check(t, err)
	if !pqImg.MatchFilters(false, "png", 100) || pqImg.MatchFilters(false, "pdf", 100) {
		t.Fatalf("type:图片 filter mismatch: %+v", pqImg)
	}
	if pqImg.ContentQuery != "" {
		t.Fatalf("filter-only query should have empty ContentQuery, got %q", pqImg.ContentQuery)
	}

	// size: filters
	pqSize, err := ParseQuery("size:>1k size:<=10k")
	check(t, err)
	if pqSize.MatchFilters(false, "txt", 1024) {
		t.Fatal("size:>1k should reject 1024 bytes")
	}
	if !pqSize.MatchFilters(false, "txt", 1025) || !pqSize.MatchFilters(false, "txt", 10*1024) {
		t.Fatal("size range should match 1025..10240")
	}
	if pqSize.MatchFilters(false, "txt", 10*1024+1) {
		t.Fatal("size:<=10k should reject 10241 bytes")
	}

	// Multi-token & path matching
	pqMulti, err := ParseQuery("2026 report")
	check(t, err)
	if _, ok := pqMulti.MatchEntry("report.pdf", "archive/2026", "pdf", false, 100, 3); !ok {
		t.Fatal("multi-token should match across parent + name")
	}
	if _, ok := pqMulti.MatchEntry("unrelated.txt", "archive/2026/report", "txt", false, 100, 4); ok {
		t.Fatal("multi-token must not match when no token matches basename")
	}

	pqPath, err := ParseQuery("docs/report")
	check(t, err)
	if !pqPath.HasPathToken {
		t.Fatal("expected HasPathToken")
	}
	if _, ok := pqPath.MatchEntry("report_q1.pdf", "team/docs", "pdf", false, 100, 3); !ok {
		t.Fatal("path token should match team/docs/report_q1.pdf")
	}
	if _, ok := pqPath.MatchEntry("other.pdf", "team/docs/report", "pdf", false, 100, 4); ok {
		t.Fatal("path token without trailing slash should anchor last segment to basename")
	}

	// Binary extensions & FileExt
	if !IsLikelyBinaryExt("mp4") || !IsLikelyBinaryExt("jpg") || !IsLikelyBinaryExt("zip") {
		t.Fatal("expected media/archive extensions to be binary")
	}
	if IsLikelyBinaryExt("txt") || IsLikelyBinaryExt("go") || IsLikelyBinaryExt("pdf") || IsLikelyBinaryExt("docx") {
		t.Fatal("expected text/doc extensions not to be skipped as binary")
	}
	if FileExt("Report.PDF") != "pdf" || FileExt(".gitignore") != "" || FileExt("README") != "" {
		t.Fatal("unexpected FileExt result")
	}
}

func TestRelevanceRankingAndRankHits(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("a/b/c", 0700))
	check(t, r.WriteFile("report.pdf", []byte("stem"), 0600))
	check(t, r.WriteFile("report_2026.pdf", []byte("prefix"), 0600))
	check(t, r.WriteFile("q1_report.pdf", []byte("boundary"), 0600))
	check(t, r.WriteFile("myreport.pdf", []byte("substr"), 0600))
	check(t, r.WriteFile("a/b/c/report.pdf", []byte("deep"), 0600))
	check(t, r.MkdirAll("report", 0700))

	res, err := SearchDetailed(ctx, r, SearchOptions{Query: "report"})
	check(t, err)
	if len(res.Hits) != 6 || res.Total != 6 {
		t.Fatalf("unexpected hit count: total=%d hits=%+v", res.Total, res.Hits)
	}
	gotOrder := make([]string, len(res.Hits))
	for i, h := range res.Hits {
		gotOrder[i] = strings.Join(h.Path, "/")
	}
	// Exact dir ("report") > exact stem ("report.pdf") > deep stem ("a/b/c/report.pdf") >
	// prefix ("report_2026.pdf") > boundary ("q1_report.pdf") > substring ("myreport.pdf").
	want := []string{
		"report",
		"report.pdf",
		"a/b/c/report.pdf",
		"report_2026.pdf",
		"q1_report.pdf",
		"myreport.pdf",
	}
	if !slices.Equal(gotOrder, want) {
		t.Fatalf("ranking mismatch:\n got=%v\nwant=%v", gotOrder, want)
	}

	// Test exported RankHits with content-only hit + limit cap.
	pq, err := ParseQuery("report")
	check(t, err)
	ranked := RankHits([]Hit{
		{Path: []string{"notes.txt"}, Name: "notes.txt", Size: 50, Snippet: "mentions report inside"},
		{Path: []string{"myreport.pdf"}, Name: "myreport.pdf", Size: 50},
		{Path: []string{"report.pdf"}, Name: "report.pdf", Size: 50},
	}, pq, 2)
	if len(ranked) != 2 || ranked[0].Name != "report.pdf" || ranked[1].Name != "myreport.pdf" {
		t.Fatalf("RankHits unexpected: %+v", ranked)
	}
}

// pureReadSeeker wraps *bytes.Reader without implementing io.ReaderAt so we can
// test the non-ReaderAt buffered Office path in ExtractStreamText.
type pureReadSeeker struct {
	r *bytes.Reader
}

func (p pureReadSeeker) Read(b []byte) (int, error)             { return p.r.Read(b) }
func (p pureReadSeeker) Seek(off int64, whence int) (int64, error) { return p.r.Seek(off, whence) }

func TestBinarySkipAndFourKiBNULSniffBudget(t *testing.T) {
	ctx := t.Context()

	// 1. Known binary extension spends 0 budget.
	budget := int64(10 << 20)
	text := ExtractStreamText(ctx, bytes.NewReader([]byte("secret needle in fake mp4")), "video.mp4", 25, &budget)
	if text != "" || budget != 10<<20 {
		t.Fatalf("expected binary ext skip with 0 budget used, got text=%q budget=%d", text, budget)
	}

	// 2. Unknown extension 2 MiB binary with NUL byte inside first 4 KiB spends <= 4 KiB.
	blob := bytes.Repeat([]byte("A"), 2<<20)
	blob[1024] = 0
	copy(blob[2048:], "secret needle")
	budget = int64(10 << 20)
	text = ExtractStreamText(ctx, bytes.NewReader(blob), "opaque.dat", int64(len(blob)), &budget)
	spent := (10 << 20) - budget
	if text != "" || spent > binarySniffBytes {
		t.Fatalf("expected 4 KiB sniff stop, got text=%q spent=%d", text, spent)
	}

	// 3. Plain text larger than 4 KiB reads cleanly across sniff + remainder.
	bigText := bytes.Repeat([]byte("hello "), 1200)
	bigText = append(bigText, []byte("UNIQUE_TAIL_TOKEN")...)
	budget = int64(10 << 20)
	text = ExtractStreamText(ctx, bytes.NewReader(bigText), "notes.log", int64(len(bigText)), &budget)
	if ExtractExcerpt(text, "unique_tail_token") == "" {
		t.Fatalf("expected excerpt from >4KiB text file, got len=%d", len(text))
	}

	// 4. Office docx over pure io.ReadSeeker (no io.ReaderAt).
	docxBytes := zipData(t, []string{"word/document.xml"}, 0600, "<p><t>Encrypted Vault Docx</t></p>")
	budget = int64(10 << 20)
	text = ExtractStreamText(ctx, pureReadSeeker{bytes.NewReader(docxBytes)}, "memo.docx", int64(len(docxBytes)), &budget)
	if ExtractExcerpt(text, "vault docx") != "Encrypted Vault Docx" {
		t.Fatalf("pure ReadSeeker docx extraction failed: %q", text)
	}

	// 5. End-to-end content search skips binary files and preserves budget for real text files.
	r := fixture(t)
	check(t, r.WriteFile("huge.mp4", []byte("hidden_keyword_123"), 0600))
	check(t, r.WriteFile("blob.dat", append(bytes.Repeat([]byte("x"), 200), append([]byte{0}, []byte("hidden_keyword_123")...)...), 0600))
	check(t, r.WriteFile("readme.txt", []byte("contains hidden_keyword_123 here"), 0600))

	res, err := SearchDetailed(ctx, r, SearchOptions{Query: "hidden_keyword_123", Content: true})
	check(t, err)
	if len(res.Hits) != 1 || res.Hits[0].Name != "readme.txt" {
		t.Fatalf("expected only readme.txt content hit, got %+v", res.Hits)
	}
}

func TestPDFTextCacheRoundtripAndInvalidation(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("FILES_CACHE_DIR", cacheDir)
	t.Setenv("FILES_ROOT", "")

	r := fixture(t)
	check(t, r.WriteFile("spec.pdf", []byte("%PDF-1.4 fake bytes"), 0600))

	f, err := r.Open("spec.pdf")
	check(t, err)
	if _, ok := readPDFTextCache(f); ok {
		f.Close()
		t.Fatal("expected initial cache miss")
	}
	writePDFTextCache(f, "quarterly financial summary")
	got, ok := readPDFTextCache(f)
	if !ok || got != "quarterly financial summary" {
		f.Close()
		t.Fatalf("expected cache hit, got ok=%v text=%q", ok, got)
	}

	// Cached PDF must NOT consume pdfsLeft (even when pdfsLeft == 0!).
	budget := int64(1 << 20)
	pdfsLeft := 0
	info, err := f.Stat()
	check(t, err)
	extracted, hitCap := extractPDFText(t.Context(), f, info.Size(), &budget, &pdfsLeft)
	f.Close()
	if hitCap || extracted != "quarterly financial summary" || pdfsLeft != 0 {
		t.Fatalf("cached PDF failed or consumed pdfsLeft: text=%q hitCap=%v pdfsLeft=%d", extracted, hitCap, pdfsLeft)
	}

	// Modifying the PDF invalidates the cache key.
	check(t, r.WriteFile("spec.pdf", []byte("%PDF-1.4 updated content bytes"), 0600))
	f2, err := r.Open("spec.pdf")
	check(t, err)
	defer f2.Close()
	if _, ok := readPDFTextCache(f2); ok {
		t.Fatal("expected cache miss after file modification")
	}

	// Safety check: cache must refuse to operate when FILES_CACHE_DIR is inside FILES_ROOT.
	t.Setenv("FILES_ROOT", r.Name())
	t.Setenv("FILES_CACHE_DIR", filepath.Join(r.Name(), "inner-cache"))
	if dir := openCacheSubdir("text-extract", true); dir != nil {
		dir.Close()
		t.Fatal("openCacheSubdir must refuse cache inside FILES_ROOT")
	}
}

func TestPersistentBinaryIndexSaveLoadRoundtripAndCorruption(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("FILES_CACHE_DIR", cacheDir)
	t.Setenv("FILES_ROOT", "")

	r := fixture(t)
	check(t, r.MkdirAll("Docs/SubDir", 0700))
	check(t, r.MkdirAll(".hidden", 0700))
	check(t, r.WriteFile("Docs/Report_2026.PDF", []byte("pdfdata"), 0600))
	check(t, r.WriteFile("Docs/SubDir/笔记.md", []byte("mddata"), 0600))
	check(t, r.WriteFile(".hidden/secret.pdf", []byte("hidden"), 0600))
	check(t, r.WriteFile("Docs/noperm.txt", []byte("np"), 0000))
	check(t, r.Symlink("Docs", "link_docs"))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(r.Name(), "Docs/noperm.txt"), 0600) })

	idx1 := NewSearchIndex(r)
	idx1.Start()
	st1 := waitUntilReady(t, idx1, 5*time.Second)
	if st1.Indexed != 4 { // Docs, Docs/SubDir, Docs/Report_2026.PDF, Docs/SubDir/笔记.md
		t.Fatalf("expected 4 indexed entries, got %+v", st1)
	}
	idx1.Close()

	// Verify persisted binary snapshot file exists with 0600 perms.
	cacheFile := filepath.Join(cacheDir, "search", searchIndexCacheKey(r.Name()))
	info, err := os.Stat(cacheFile)
	check(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 cache file, got %v", info.Mode().Perm())
	}

	// Restart: load persisted snapshot synchronously inside Start()!
	idx2 := NewSearchIndex(r)
	idx2.Start()
	defer idx2.Close()

	// Immediately ready from disk cache (even before background reconcile completes).
	st2 := idx2.Status()
	if !st2.Ready || st2.Indexed != 4 {
		t.Fatalf("expected immediate Ready from disk cache, got %+v", st2)
	}
	res, err := idx2.Search(t.Context(), r, SearchOptions{Query: "ext:md 笔记"})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "Docs/SubDir/笔记.md" {
		t.Fatalf("unexpected search hits after disk reload: %+v", res)
	}
	waitUntilReady(t, idx2, 5*time.Second)

	// Corrupt checksum in cached file -> must reject cleanly and rebuild from disk.
	raw, err := os.ReadFile(cacheFile)
	check(t, err)
	raw[len(raw)-1] ^= 0xff
	check(t, os.WriteFile(cacheFile, raw, 0600))

	if _, ok := loadSnapshotFromCache(r.Name(), idx2.rootDev, idx2.rootIno, idx2.hasRootStat, defaultMaxIndexEntries); ok {
		t.Fatal("expected corrupted snapshot checksum to be rejected")
	}

	// Wrong dev/ino must also reject cached snapshot.
	raw[len(raw)-1] ^= 0xff
	check(t, os.WriteFile(cacheFile, raw, 0600))
	if _, ok := loadSnapshotFromCache(r.Name(), idx2.rootDev, idx2.rootIno+999, true, defaultMaxIndexEntries); ok {
		t.Fatal("expected dev/ino mismatch to reject cached snapshot")
	}
}

func TestSearchIndexIncrementalMtimeReuse(t *testing.T) {
	r := fixture(t)
	check(t, r.MkdirAll("stable/leaf", 0700))
	check(t, r.MkdirAll("changing", 0700))
	for i := range 5 {
		check(t, r.WriteFile(fmt.Sprintf("stable/leaf/f%d.txt", i), []byte("ok"), 0600))
	}
	check(t, r.WriteFile("changing/old.txt", []byte("old"), 0600))

	var fakeNow atomic.Int64
	baseTime := time.Unix(1_700_000_000, 0)
	fakeNow.Store(baseTime.UnixNano())

	idx := NewSearchIndex(r)
	idx.now = func() time.Time { return time.Unix(0, fakeNow.Load()) }
	idx.Start()
	defer idx.Close()

	waitUntilReady(t, idx, 5*time.Second)
	if idx.fullBuilds.Load() != 1 {
		t.Fatalf("expected 1 initial build, got %d", idx.fullBuilds.Load())
	}

	// Advance fake clock past 2s reuse threshold and modify only "changing".
	fakeNow.Store(baseTime.Add(5 * time.Second).UnixNano())
	check(t, r.WriteFile("changing/new_report.txt", []byte("new"), 0600))
	future := time.Now().Add(2 * time.Second)
	check(t, os.Chtimes(filepath.Join(r.Name(), "changing"), future, future))

	idx.TriggerReindex()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if idx.fullBuilds.Load() >= 2 && !idx.Status().Indexing {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if idx.fullBuilds.Load() < 2 {
		t.Fatalf("expected second full build, got %d", idx.fullBuilds.Load())
	}
	if idx.reusedDirs.Load() == 0 {
		t.Fatalf("expected unchanged directories to be reused, reusedDirs=%d", idx.reusedDirs.Load())
	}

	// Both newly added file in "changing" and reused files in "stable/leaf" must be found.
	resNew, err := idx.Search(t.Context(), r, SearchOptions{Query: "new_report"})
	check(t, err)
	if len(resNew.Hits) != 1 || resNew.Hits[0].Name != "new_report.txt" {
		t.Fatalf("missing new file after incremental reindex: %+v", resNew.Hits)
	}
	resOld, err := idx.Search(t.Context(), r, SearchOptions{Query: "f3.txt"})
	check(t, err)
	if len(resOld.Hits) != 1 || strings.Join(resOld.Hits[0].Path, "/") != "stable/leaf/f3.txt" {
		t.Fatalf("missing reused file after incremental reindex: %+v", resOld.Hits)
	}
}

func TestSearchIndexNotifyTargetedUpdateAndDebounce(t *testing.T) {
	r := fixture(t)
	check(t, r.MkdirAll("a/b", 0700))
	check(t, r.MkdirAll("other", 0700))
	check(t, r.WriteFile("a/b/init.txt", []byte("1"), 0600))
	check(t, r.WriteFile("other/keep.txt", []byte("2"), 0600))

	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()
	waitUntilReady(t, idx, 5*time.Second)

	// 1. Create file -> Notify -> immediate Search sees it without sleeping!
	check(t, r.WriteFile("a/b/fresh_upload.pdf", []byte("pdf"), 0600))
	idx.Notify([]string{"a", "b"})
	res, err := idx.Search(t.Context(), r, SearchOptions{Query: "fresh_upload"})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "a/b/fresh_upload.pdf" {
		t.Fatalf("expected immediate Notify visibility, got %+v", res.Hits)
	}

	// 2. Delete file -> Notify -> immediate Search no longer returns it.
	check(t, r.Remove("a/b/fresh_upload.pdf"))
	idx.Notify([]string{"a", "b"})
	res, err = idx.Search(t.Context(), r, SearchOptions{Query: "fresh_upload"})
	check(t, err)
	if len(res.Hits) != 0 {
		t.Fatalf("expected deleted file gone after Notify, got %+v", res.Hits)
	}

	// 3. New nested directory not yet in dirMap -> Notify lifts to existing ancestor and indexes it.
	check(t, r.MkdirAll("a/newdir/deep", 0700))
	check(t, r.WriteFile("a/newdir/deep/item.md", []byte("hi"), 0600))
	idx.Notify([]string{"a", "newdir", "deep"})
	res, err = idx.Search(t.Context(), r, SearchOptions{Query: "item.md"})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "a/newdir/deep/item.md" {
		t.Fatalf("expected newly created nested dir indexed, got %+v", res.Hits)
	}

	// 4. Untouched sibling subtree remained intact.
	res, err = idx.Search(t.Context(), r, SearchOptions{Query: "keep.txt"})
	check(t, err)
	if len(res.Hits) != 1 {
		t.Fatalf("untouched sibling lost: %+v", res.Hits)
	}

	// 5. Debounce coalesces burst of Notify calls into a minimal number of patch builds.
	patchesBefore := idx.patchBuilds.Load()
	for i := range 50 {
		check(t, r.WriteFile(fmt.Sprintf("other/bulk_%d.txt", i), []byte("x"), 0600))
		idx.Notify([]string{"other"})
	}
	time.Sleep(350 * time.Millisecond)
	patchesDelta := idx.patchBuilds.Load() - patchesBefore
	if patchesDelta < 1 || patchesDelta > 3 {
		t.Fatalf("expected debounced patch count in [1..3], got %d", patchesDelta)
	}
}

func TestSearchIndexRootPrefixNonAdminIsolation(t *testing.T) {
	r := fixture(t)
	check(t, r.MkdirAll("users/alice/docs", 0700))
	check(t, r.MkdirAll("users/alice/private", 0700))
	check(t, r.MkdirAll("users/bob/docs", 0700))
	check(t, r.WriteFile("users/alice/docs/plan.pdf", []byte("alice"), 0600))
	check(t, r.WriteFile("users/alice/docs/memo.txt", []byte("project phoenix roadmap"), 0600))
	check(t, r.WriteFile("users/alice/private/plan.pdf", []byte("secret"), 0600))
	check(t, r.WriteFile("users/bob/docs/plan.pdf", []byte("bob"), 0600))
	check(t, r.WriteFile("users/bob/docs/bob.txt", []byte("project phoenix secret bob"), 0600))

	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()
	waitUntilReady(t, idx, 5*time.Second)

	aliceRoot, err := r.OpenRoot("users/alice")
	check(t, err)
	defer aliceRoot.Close()

	allowAlice := func(p []string) bool {
		if len(p) > 1 && p[0] == "private" {
			t.Fatalf("allow called on descendant of denied dir: %v", p)
		}
		return len(p) == 0 || p[0] != "private"
	}

	// Filename search scoped to Alice's RootPrefix: sees only docs/plan.pdf with relative path.
	res, err := idx.Search(t.Context(), aliceRoot, SearchOptions{
		RootPrefix: []string{"users", "alice"},
		Query:      "plan.pdf",
		Allow:      allowAlice,
	})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "docs/plan.pdf" {
		t.Fatalf("RootPrefix isolation failed: %+v", res.Hits)
	}

	// Subdir search inside Alice's RootPrefix: path remains relative to RootPrefix.
	res, err = idx.Search(t.Context(), aliceRoot, SearchOptions{
		RootPrefix: []string{"users", "alice"},
		Dir:        []string{"docs"},
		Query:      "plan",
		Allow:      allowAlice,
	})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "docs/plan.pdf" {
		t.Fatalf("RootPrefix + Dir isolation failed: %+v", res.Hits)
	}

	// RootPrefix segments must NOT match multi-token queries as if they were visible folders.
	res, err = idx.Search(t.Context(), aliceRoot, SearchOptions{
		RootPrefix: []string{"users", "alice"},
		Query:      "alice plan",
		Allow:      allowAlice,
	})
	check(t, err)
	if len(res.Hits) != 0 {
		t.Fatalf("RootPrefix leaked into parentLowerPath matching: %+v", res.Hits)
	}

	// Content search scoped to Alice's RootPrefix: finds only Alice's memo, never Bob's.
	res, err = idx.Search(t.Context(), aliceRoot, SearchOptions{
		RootPrefix: []string{"users", "alice"},
		Query:      "project phoenix",
		Content:    true,
		Allow:      allowAlice,
	})
	check(t, err)
	if len(res.Hits) != 1 || strings.Join(res.Hits[0].Path, "/") != "docs/memo.txt" || !strings.Contains(res.Hits[0].Snippet, "phoenix") {
		t.Fatalf("RootPrefix content isolation failed: %+v", res.Hits)
	}
}

func TestGracefulTruncationNoDoubleWalkAndNoLostHits(t *testing.T) {
	r := fixture(t)
	for i := range 45 {
		check(t, r.WriteFile(fmt.Sprintf("item_%02d.txt", i), []byte("data"), 0600))
	}

	// 1. SearchIndex with low maxEntries keeps partial hits and marks Truncated.
	idx := NewSearchIndex(r)
	idx.maxEntries = 15
	idx.Start()
	defer idx.Close()
	st := waitUntilReady(t, idx, 5*time.Second)
	if !st.Truncated || st.Indexed != 15 {
		t.Fatalf("expected truncated status at 15, got %+v", st)
	}
	res, err := idx.Search(t.Context(), r, SearchOptions{Query: "item_"})
	check(t, err)
	if !res.Truncated || res.TruncateReason == "" || len(res.Hits) != 15 {
		t.Fatalf("expected 15 partial hits + Truncated=true, got %+v", res)
	}

	// 2. searchIndexCache keeps truncated snapshot in 1 build (NO discard, NO double-walk).
	cache := newSearchIndexCache(4, time.Minute)
	cache.maxEntries = 12
	pq, err := ParseQuery("item_")
	check(t, err)
	res2, ok, err := cache.searchDetailed(t.Context(), r, SearchOptions{Query: "item_"}, pq)
	check(t, err)
	if !ok || !res2.Truncated || len(res2.Hits) != 12 || cache.builds.Load() != 1 {
		t.Fatalf("expected 1 build with 12 partial hits, ok=%v builds=%d res=%+v", ok, cache.builds.Load(), res2)
	}
	// Second query hits cache without rebuilding.
	_, ok, err = cache.searchDetailed(t.Context(), r, SearchOptions{Query: "item_0"}, pq)
	check(t, err)
	if !ok || cache.builds.Load() != 1 {
		t.Fatalf("expected cached truncated snapshot hit, builds=%d", cache.builds.Load())
	}

	// 3. Depth > 64 truncates gracefully without failing or discarding shallow hits.
	rDeep := fixture(t)
	check(t, rDeep.WriteFile("shallow_match.txt", []byte("ok"), 0600))
	cur := rDeep.Name()
	for i := range 67 {
		cur = filepath.Join(cur, fmt.Sprintf("d%d", i))
	}
	check(t, os.MkdirAll(cur, 0700))
	check(t, os.WriteFile(filepath.Join(cur, "too_deep.txt"), []byte("deep"), 0600))

	idxDeep := NewSearchIndex(rDeep)
	idxDeep.Start()
	defer idxDeep.Close()
	stDeep := waitUntilReady(t, idxDeep, 5*time.Second)
	if !stDeep.Truncated {
		t.Fatalf("expected Truncated=true for depth > 64, got %+v", stDeep)
	}
	resDeep, err := idxDeep.Search(t.Context(), rDeep, SearchOptions{Query: "shallow_match"})
	check(t, err)
	if len(resDeep.Hits) != 1 || !resDeep.Truncated || resDeep.TruncateReason == "" {
		t.Fatalf("expected shallow hit preserved with truncation notice, got %+v", resDeep)
	}
}

func TestStreamingCallbacksFilenameAndContent(t *testing.T) {
	r := fixture(t)
	check(t, r.MkdirAll("notes", 0700))
	check(t, r.WriteFile("notes/nebula_guide.txt", []byte("nebula filename and content"), 0600))
	check(t, r.WriteFile("notes/alpha.txt", []byte("deep space nebula discovery"), 0600))
	docxBytes := zipData(t, []string{"word/document.xml"}, 0600, "<p><t>Office nebula report</t></p>")
	check(t, r.WriteFile("notes/beta.docx", docxBytes, 0600))
	check(t, r.WriteFile("notes/video.mp4", []byte("nebula binary mp4"), 0600))

	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()
	waitUntilReady(t, idx, 5*time.Second)

	type hitEvent struct {
		hits    []Hit
		replace bool
	}
	var events []hitEvent
	var progresses []SearchProgress

	res, err := idx.Search(t.Context(), r, SearchOptions{
		Query:   "nebula",
		Content: true,
		OnHits: func(hits []Hit, replace bool) {
			events = append(events, hitEvent{hits: hits, replace: replace})
		},
		OnProgress: func(p SearchProgress) {
			progresses = append(progresses, p)
		},
	})
	check(t, err)

	if len(res.Hits) != 3 {
		t.Fatalf("expected 3 hits (1 filename + 2 content), got %+v", res.Hits)
	}
	if res.Scanned != 2 { // alpha.txt + beta.docx; nebula_guide.txt skipped as already matched, video.mp4 skipped as binary
		t.Fatalf("expected Scanned=2, got %d", res.Scanned)
	}
	if len(events) < 2 {
		t.Fatalf("expected at least 2 OnHits events (replace=true then replace=false), got %+v", events)
	}
	if !events[0].replace || len(events[0].hits) != 1 || events[0].hits[0].Name != "nebula_guide.txt" {
		t.Fatalf("first OnHits should be replace=true filename match, got %+v", events[0])
	}
	seen := map[string]int{}
	for _, ev := range events {
		for _, h := range ev.hits {
			seen[h.Name]++
		}
	}
	if len(seen) != 3 || seen["nebula_guide.txt"] != 1 || seen["alpha.txt"] != 1 || seen["beta.docx"] != 1 {
		t.Fatalf("unexpected streamed hits or duplicates: %+v", seen)
	}
	if len(progresses) == 0 || progresses[len(progresses)-1].Scanned != 2 {
		t.Fatalf("expected progress updates ending with Scanned=2, got %+v", progresses)
	}
}

func TestProgressivePublishingAndDetachedClientCancel(t *testing.T) {
	// 1. Verify progressive publishing produces valid partial snapshots with skipTo/dirMap.
	r := fixture(t)
	for d := range 25 {
		dir := fmt.Sprintf("d%02d", d)
		check(t, r.MkdirAll(dir, 0700))
		for f := range 210 {
			check(t, r.WriteFile(fmt.Sprintf("%s/f%03d.txt", dir, f), []byte("x"), 0600))
		}
	}

	rootFile, err := r.Open(".")
	check(t, err)
	defer rootFile.Close()

	var partials []*compactSnapshot
	snap, _, _, err := buildCompactSnapshot(t.Context(), rootFile, r.Name(), nil, defaultMaxIndexEntries, time.Now, nil, false, func(partial *compactSnapshot) {
		partials = append(partials, partial)
	})
	check(t, err)
	if len(partials) == 0 {
		t.Fatal("expected at least one progressive partial snapshot for >5000 entries")
	}
	for _, p := range partials {
		if !p.partial || len(p.entries) == 0 {
			t.Fatalf("invalid partial snapshot: partial=%v entries=%d", p.partial, len(p.entries))
		}
		// Ensure partial snapshot is safely searchable with ACL skipTo pruning.
		pq, err := ParseQuery("f001")
		check(t, err)
		hits, _, err := searchSnapshot(t.Context(), p, 0, nil, pq, func(path []string) bool {
			return len(path) == 0 || path[0] != "d00"
		}, 100, nil)
		check(t, err)
		for _, h := range hits {
			if len(h.Path) > 0 && h.Path[0] == "d00" {
				t.Fatalf("partial snapshot skipTo failed to prune d00: %+v", h)
			}
		}
	}
	if len(snap.entries) != 25+25*210 {
		t.Fatalf("unexpected final entry count: %d", len(snap.entries))
	}

	// 2. Client ctx cancellation must NEVER abort the background SearchIndex build.
	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := idx.Search(canceledCtx, r, SearchOptions{Query: "f001"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	st := waitUntilReady(t, idx, 10*time.Second)
	if st.Indexed != 25+25*210 {
		t.Fatalf("background build did not complete after client cancel: %+v", st)
	}
}

func TestDefaultSearchIndexSubtreeReuseAndSingleflight(t *testing.T) {
	r := fixture(t)
	check(t, r.MkdirAll("top/sub/deep", 0700))
	check(t, r.WriteFile("top/root.txt", []byte("r"), 0600))
	check(t, r.WriteFile("top/sub/deep/target.pdf", []byte("p"), 0600))

	cache := newSearchIndexCache(8, time.Minute)
	pq, err := ParseQuery("target.pdf")
	check(t, err)

	// Build root snapshot once.
	res1, ok, err := cache.searchDetailed(t.Context(), r, SearchOptions{Query: "target.pdf"}, pq)
	check(t, err)
	if !ok || len(res1.Hits) != 1 || cache.builds.Load() != 1 {
		t.Fatalf("initial build failed: ok=%v builds=%d hits=%+v", ok, cache.builds.Load(), res1.Hits)
	}

	// Query subdirectory ["top", "sub"]: must reuse root snapshot's subtree with 0 extra builds!
	hitsBefore := cache.hits.Load()
	res2, ok, err := cache.searchDetailed(t.Context(), r, SearchOptions{Dir: []string{"top", "sub"}, Query: "target.pdf"}, pq)
	check(t, err)
	if !ok || len(res2.Hits) != 1 || strings.Join(res2.Hits[0].Path, "/") != "top/sub/deep/target.pdf" {
		t.Fatalf("subtree search failed: ok=%v res=%+v", ok, res2)
	}
	if cache.builds.Load() != 1 || cache.hits.Load() <= hitsBefore {
		t.Fatalf("expected O(1) ancestor subtree reuse, builds=%d hits=%d", cache.builds.Load(), cache.hits.Load())
	}

	// Singleflight concurrency on a fresh cache.
	sfCache := newSearchIndexCache(8, time.Minute)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, ok, err := sfCache.searchDetailed(t.Context(), r, SearchOptions{Query: "target.pdf"}, pq)
			if err != nil || !ok || len(res.Hits) != 1 {
				t.Errorf("concurrent search error: ok=%v err=%v hits=%+v", ok, err, res.Hits)
			}
		}()
	}
	wg.Wait()
	if sfCache.builds.Load() != 1 {
		t.Fatalf("expected singleflight to share 1 build, got %d", sfCache.builds.Load())
	}
}

func TestSearchIndexConcurrentRace(t *testing.T) {
	r := fixture(t)
	for i := range 6 {
		dir := fmt.Sprintf("grp%d", i)
		check(t, r.MkdirAll(dir, 0700))
		for j := range 10 {
			check(t, r.WriteFile(fmt.Sprintf("%s/doc_%d.txt", dir, j), []byte(fmt.Sprintf("group %d document %d content", i, j)), 0600))
		}
	}

	idx := NewSearchIndex(r)
	idx.notifyDebounce = 20 * time.Millisecond
	idx.Start()
	defer idx.Close()

	var wg sync.WaitGroup
	// Concurrent readers (filename, content, status)
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				_ = idx.Status()
				content := id%3 == 0 && i%5 == 0
				q := "doc_5"
				if content {
					q = "document 5"
				}
				res, err := idx.Search(t.Context(), r, SearchOptions{
					Query:   q,
					Content: content,
					Allow: func(p []string) bool {
						return id%2 == 0 || len(p) == 0 || p[0] != "grp0"
					},
				})
				if err != nil {
					t.Errorf("reader %d error: %v", id, err)
					return
				}
				if id%2 != 0 {
					for _, h := range res.Hits {
						if len(h.Path) > 0 && h.Path[0] == "grp0" {
							t.Errorf("reader %d saw denied path %v", id, h.Path)
							return
						}
					}
				}
			}
		}(g)
	}

	// Concurrent mutators (Notify + TriggerReindex)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 15 {
			name := fmt.Sprintf("grp1/dyn_%d.txt", i)
			_ = r.WriteFile(name, []byte("dynamic content"), 0600)
			idx.Notify([]string{"grp1"})
			if i%5 == 0 {
				idx.TriggerReindex()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	wg.Wait()
	waitUntilReady(t, idx, 5*time.Second)
	res, err := idx.Search(t.Context(), r, SearchOptions{Query: "dyn_14"})
	check(t, err)
	if len(res.Hits) != 1 {
		t.Fatalf("expected final dynamic file indexed, got %+v", res.Hits)
	}
}

func TestTopKLimitEnvOverrideAndEdgeCases(t *testing.T) {
	// 1. FILES_SEARCH_MAX_ENTRIES env var override & clamping
	t.Setenv("FILES_SEARCH_MAX_ENTRIES", "15")
	if got := configuredMaxIndexEntries(); got != 15 {
		t.Fatalf("expected env maxEntries 15, got %d", got)
	}
	t.Setenv("FILES_SEARCH_MAX_ENTRIES", "1")
	if got := configuredMaxIndexEntries(); got != minMaxIndexEntries {
		t.Fatalf("expected clamped min %d, got %d", minMaxIndexEntries, got)
	}
	t.Setenv("FILES_SEARCH_MAX_ENTRIES", "")

	// 2. Top-K min-heap keeps the exact highest-ranked hits when Total > Limit.
	r := fixture(t)
	check(t, r.MkdirAll("deep/sub", 0700))
	check(t, r.WriteFile("alpha.txt", []byte("exact stem"), 0600))
	check(t, r.WriteFile("alpha_01.txt", []byte("prefix"), 0600))
	check(t, r.WriteFile("deep/sub/alpha.txt", []byte("deep stem"), 0600))
	for i := range 30 {
		check(t, r.WriteFile(fmt.Sprintf("deep/sub/zz_myalpha_%02d.txt", i), []byte("sub"), 0600))
	}

	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()
	waitUntilReady(t, idx, 5*time.Second)

	res, err := idx.Search(t.Context(), r, SearchOptions{Query: "alpha", Limit: 3})
	check(t, err)
	if len(res.Hits) != 3 || res.Total != 33 || !res.Truncated || res.TruncateReason == "" {
		t.Fatalf("unexpected top-K result: total=%d truncated=%v reason=%q hits=%+v", res.Total, res.Truncated, res.TruncateReason, res.Hits)
	}
	if res.Hits[0].Name != "alpha.txt" || strings.Join(res.Hits[1].Path, "/") != "deep/sub/alpha.txt" || res.Hits[2].Name != "alpha_01.txt" {
		t.Fatalf("top-K heap did not keep highest-ranked hits: %+v", res.Hits)
	}

	// 3. Notify(nil) for root changes and Notify for a deleted directory.
	check(t, r.WriteFile("root_brand_new.md", []byte("root"), 0600))
	idx.Notify(nil)
	resRoot, err := idx.Search(t.Context(), r, SearchOptions{Query: "root_brand_new"})
	check(t, err)
	if len(resRoot.Hits) != 1 {
		t.Fatalf("expected root Notify to index root_brand_new.md, got %+v", resRoot.Hits)
	}

	check(t, r.MkdirAll("ephemeral", 0700))
	check(t, r.WriteFile("ephemeral/temp.txt", []byte("t"), 0600))
	idx.Notify([]string{"ephemeral"})
	resEph, err := idx.Search(t.Context(), r, SearchOptions{Query: "temp.txt"})
	check(t, err)
	if len(resEph.Hits) != 1 {
		t.Fatalf("expected ephemeral/temp.txt, got %+v", resEph.Hits)
	}
	check(t, r.RemoveAll("ephemeral"))
	idx.Notify([]string{"ephemeral"})
	resGone, err := idx.Search(t.Context(), r, SearchOptions{Query: "temp.txt"})
	check(t, err)
	if len(resGone.Hits) != 0 {
		t.Fatalf("expected deleted dir gone after Notify, got %+v", resGone.Hits)
	}

	// 4. Non-existent Dir -> os.ErrNotExist; denied Dir -> os.ErrPermission;
	// brand-new Dir created without prior Notify -> falls back cleanly.
	if _, err := idx.Search(t.Context(), r, SearchOptions{Dir: []string{"does_not_exist"}, Query: "alpha"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	if _, err := idx.Search(t.Context(), r, SearchOptions{
		Dir:   []string{"deep"},
		Query: "alpha",
		Allow: func(p []string) bool { return len(p) == 0 },
	}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected os.ErrPermission, got %v", err)
	}
	check(t, r.MkdirAll("unnotified_dir", 0700))
	check(t, r.WriteFile("unnotified_dir/surprise.txt", []byte("s"), 0600))
	resFallback, err := idx.Search(t.Context(), r, SearchOptions{Dir: []string{"unnotified_dir"}, Query: "surprise"})
	check(t, err)
	if len(resFallback.Hits) != 1 || strings.Join(resFallback.Hits[0].Path, "/") != "unnotified_dir/surprise.txt" {
		t.Fatalf("expected fallback search on unnotified_dir, got %+v", resFallback.Hits)
	}

	// 5. Direct searchFallbackWalk with content + streaming callbacks + graceful limit.
	rWalk := fixture(t)
	for i := range 10 {
		check(t, rWalk.WriteFile(fmt.Sprintf("doc_%02d.txt", i), []byte("fallback needle match"), 0600))
	}
	check(t, rWalk.WriteFile("skip.mp4", []byte("fallback needle match"), 0600))
	pq, err := ParseQuery("fallback needle")
	check(t, err)
	streamed := 0
	walkRes, err := searchFallbackWalk(t.Context(), rWalk, SearchOptions{
		Query:   "fallback needle",
		Content: true,
		Limit:   4,
		OnHits: func(hits []Hit, _ bool) {
			streamed += len(hits)
		},
	}, pq, 4, time.Now())
	check(t, err)
	if len(walkRes.Hits) != 4 || !walkRes.Truncated || walkRes.TruncateReason == "" || streamed != 4 {
		t.Fatalf("unexpected fallback walk result: hits=%d truncated=%v reason=%q streamed=%d", len(walkRes.Hits), walkRes.Truncated, walkRes.TruncateReason, streamed)
	}
}

func TestSearchIndexDetectsExternalWritesWithoutNotify(t *testing.T) {
	// 1. Start on an initially empty root, write directly to disk bypassing Notify
	// (simulating TestMediaAndLibrary / external SSH/SMB writes), and search immediately.
	r := fixture(t)
	idx := NewSearchIndex(r)
	idx.Start()
	defer idx.Close()
	waitUntilReady(t, idx, 5*time.Second)

	check(t, r.WriteFile("doc.txt", []byte("A quick brown fox"), 0600))
	res, err := idx.Search(t.Context(), r, SearchOptions{
		Query:   "brown",
		Content: true,
	})
	check(t, err)
	if len(res.Hits) != 1 || res.Hits[0].Name != "doc.txt" || !strings.Contains(res.Hits[0].Snippet, "brown") {
		t.Fatalf("expected external write to empty root to be detected immediately, got %+v", res)
	}

	// 2. External write to an existing non-empty subdirectory (with mtime change)
	// without calling Notify must also be detected on scoped search.
	check(t, r.MkdirAll("sub/unchanged", 0700))
	check(t, r.WriteFile("sub/unchanged/keep.txt", []byte("keep"), 0600))
	check(t, r.WriteFile("sub/init.txt", []byte("init"), 0600))
	idx.Notify(nil)
	_, err = idx.Search(t.Context(), r, SearchOptions{Query: "init.txt"})
	check(t, err)

	check(t, r.WriteFile("sub/external_drop.pdf", []byte("pdf"), 0600))
	future := time.Now().Add(2 * time.Second)
	check(t, os.Chtimes(filepath.Join(r.Name(), "sub"), future, future))

	resSub, err := idx.Search(t.Context(), r, SearchOptions{
		Dir:   []string{"sub"},
		Query: "external_drop",
	})
	check(t, err)
	if len(resSub.Hits) != 1 || strings.Join(resSub.Hits[0].Path, "/") != "sub/external_drop.pdf" {
		t.Fatalf("expected external write to subdir to be detected, got %+v", resSub)
	}
	resKeep, err := idx.Search(t.Context(), r, SearchOptions{
		Dir:   []string{"sub"},
		Query: "keep.txt",
	})
	check(t, err)
	if len(resKeep.Hits) != 1 {
		t.Fatalf("expected unchanged child subtree preserved, got %+v", resKeep)
	}
}

func TestStatSkipsZeroModeAndZipUsesStoreForPrecompressed(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("visible", 0700))
	check(t, r.WriteFile("visible/note.txt", []byte("hello world"), 0600))
	check(t, r.WriteFile("visible/photo.jpg", []byte("fakejpegbytes"), 0600))
	check(t, r.WriteFile("visible/clip.MP4", []byte("fakemp4bytes"), 0600))
	check(t, r.WriteFile("visible/doc.pdf", []byte("%PDF-1.4"), 0600))
	check(t, r.MkdirAll("masked_dir", 0700))
	check(t, r.WriteFile("masked_dir/secret.txt", []byte("nope"), 0600))
	check(t, r.WriteFile("masked_file.txt", []byte("nope"), 0600))

	check(t, r.Chmod("masked_dir", 0000))
	t.Cleanup(func() { _ = r.Chmod("masked_dir", 0700) })
	check(t, r.Chmod("masked_file.txt", 0000))
	t.Cleanup(func() { _ = r.Chmod("masked_file.txt", 0600) })

	// Stat(recursive=true) skips 0000-mode entries without failing and counts only visible entries.
	d, err := Stat(ctx, r, nil, true)
	check(t, err)
	wantSize := int64(len("hello world") + len("fakejpegbytes") + len("fakemp4bytes") + len("%PDF-1.4"))
	if d.Files != 4 || d.Folders != 1 || d.Size != wantSize {
		t.Fatalf("unexpected recursive Stat: %+v (want files=4 folders=1 size=%d)", d, wantSize)
	}

	// Zip uses zip.Store for pre-compressed media/archive/pdf extensions and zip.Deflate for text.
	var buf bytes.Buffer
	check(t, Zip(ctx, r, [][]string{{"visible"}}, &buf))
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	check(t, err)
	methods := map[string]uint16{}
	for _, f := range zr.File {
		methods[f.Name] = f.Method
	}
	if methods["visible/note.txt"] != zip.Deflate {
		t.Fatalf("expected Deflate for note.txt, got %d", methods["visible/note.txt"])
	}
	for _, stored := range []string{"visible/photo.jpg", "visible/clip.MP4", "visible/doc.pdf"} {
		if methods[stored] != zip.Store {
			t.Fatalf("expected Store for %s, got %d", stored, methods[stored])
		}
	}
}
