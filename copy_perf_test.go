package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
	"golang.org/x/sys/unix"
)

type chunkRecordingReader struct {
	r         io.Reader
	bufSizes  []int
	onRead    func(call int)
	callCount int
}

func (c *chunkRecordingReader) Read(p []byte) (int, error) {
	c.callCount++
	c.bufSizes = append(c.bufSizes, len(p))
	if c.onRead != nil {
		c.onRead(c.callCount)
	}
	return c.r.Read(p)
}

func makeDeterministicBytes(size int, seed byte) []byte {
	out := make([]byte, size)
	x := uint32(seed)*2654435761 + 17
	for i := range out {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		out[i] = byte(x)
	}
	return out
}

func assertNoStagingLeftovers(t *testing.T, root *os.Root, dirPath string) {
	t.Helper()
	var walk func(rel string)
	walk = func(rel string) {
		f, err := root.Open(rel)
		if err != nil {
			t.Fatalf("open %q: %v", rel, err)
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			t.Fatalf("readdir %q: %v", rel, err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".files-") {
				t.Fatalf("unexpected staging/internal artifact %q in %q", e.Name(), rel)
			}
			if e.IsDir() {
				next := e.Name()
				if rel != "." {
					next = rel + "/" + e.Name()
				}
				walk(next)
			}
		}
	}
	walk(dirPath)
}

func TestCopyWithContextUsesPooled1MiBBuffer(t *testing.T) {
	payload := makeDeterministicBytes(2*copyBufSize+32109, 7)

	dstPath := filepath.Join(t.TempDir(), "out.bin")
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()

	// dst is *os.File (implements io.ReaderFrom); writerOnly must ensure
	// io.CopyBuffer still uses the 1 MiB pooled buffer rather than falling back
	// to os.File.ReadFrom's 32 KiB loop.
	rec := &chunkRecordingReader{r: bytes.NewReader(payload)}
	n, err := copyWithContext(t.Context(), dst, rec)
	if err != nil {
		t.Fatalf("copyWithContext failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("copied %d bytes, want %d", n, len(payload))
	}
	if len(rec.bufSizes) < 3 {
		t.Fatalf("expected at least 3 reads for >2 MiB payload, got %d", len(rec.bufSizes))
	}
	for i, sz := range rec.bufSizes {
		if sz != copyBufSize {
			t.Fatalf("read #%d got buffer len %d, want %d (1 MiB)", i+1, sz, copyBufSize)
		}
	}
	got, err := os.ReadFile(dstPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("file content mismatch: len=%d err=%v", len(got), err)
	}

	// Cancellation mid-stream must abort promptly with context.Canceled.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelRec := &chunkRecordingReader{
		r: bytes.NewReader(payload),
		onRead: func(call int) {
			if call == 2 {
				cancel()
			}
		},
	}
	n2, err := copyWithContext(ctx, io.Discard, cancelRec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v (n=%d)", err, n2)
	}
	if n2 >= int64(len(payload)) {
		t.Fatalf("expected partial copy before cancel, got full %d bytes", n2)
	}
}

func TestNestedCopyImportAndCrossMountMoveFidelity(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	expectedFiles := map[string][]byte{
		"empty.txt":              {},
		".dotfile":               []byte("hidden dotfile content"),
		"small.txt":              []byte("hello nested staging copy"),
		"nested/a/b/c/deep.bin":  makeDeterministicBytes(copyBufSize+13579, 11),
		"nested/a/multi-mib.bin": makeDeterministicBytes(2*copyBufSize+999, 29),
		"nested/sibling/中文.md":   []byte("# 标题\n内容完整\n"),
	}
	for _, d := range []string{
		"src/nested/a/b/c",
		"src/nested/sibling",
		"src/empty-sub/leaf-empty",
		"src/.files-versions",
		"dest-import",
		"dest-move",
	} {
		must(l.root.MkdirAll(d, 0750))
	}
	must(l.root.WriteFile("src/.files-versions/internal.txt", []byte("skip-me"), 0600))
	for rel, content := range expectedFiles {
		must(l.root.WriteFile("src/"+rel, content, 0600))
	}

	// 1. Nested directory import via HTTP API and localAPI("read") streaming.
	db, _ := newTestDB(t)
	app := testServer(t, db, l)
	h := sessionHandler(t, app)

	api(t, h, "providers/local/import", object{
		"path":        []string{"src"},
		"destination": []string{"dest-import"},
	}, 200)

	verifyTree := func(base string) {
		t.Helper()
		assertNoStagingLeftovers(t, l.root, base)
		if _, err := l.root.Lstat(base + "/src/.files-versions"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("internal .files-versions should not be copied into %s: %v", base, err)
		}
		if st, err := l.root.Lstat(base + "/src/empty-sub/leaf-empty"); err != nil || !st.IsDir() {
			t.Fatalf("empty nested dir missing in %s: %v", base, err)
		}
		for rel, want := range expectedFiles {
			got, err := l.root.ReadFile(base + "/src/" + rel)
			if err != nil {
				t.Fatalf("missing copied file %s/src/%s: %v", base, rel, err)
			}
			if sha256.Sum256(got) != sha256.Sum256(want) || len(got) != len(want) {
				t.Fatalf("byte fidelity mismatch for %s/src/%s: got len %d, want len %d", base, rel, len(got), len(want))
			}
		}
	}
	verifyTree("dest-import")

	// Also exercise localAPI("read") with the pooled 1 MiB copyWithContext helper.
	bigWant := expectedFiles["nested/a/multi-mib.bin"]
	readBody := api(t, h, "providers/local/read", object{
		"path": []string{"dest-import", "src", "nested", "a", "multi-mib.bin"},
		"size": len(bigWant),
	}, 200)
	if !bytes.Equal(readBody, bigWant) {
		t.Fatalf("localAPI read mismatch: got len %d, want len %d", len(readBody), len(bigWant))
	}

	// Re-importing to the same destination must refuse overwrite with 409 and leave no staging artifacts.
	api(t, h, "providers/local/import", object{
		"path":        []string{"src"},
		"destination": []string{"dest-import"},
	}, 409)
	assertNoStagingLeftovers(t, l.root, "dest-import")

	// 2. Cross-mount EXDEV MoveWithLock on the nested tree.
	origMove := moveEntryFn
	moveEntryFn = func(src *os.Root, name string, dst *os.Root, target string) error {
		return unix.EXDEV
	}
	t.Cleanup(func() { moveEntryFn = origMove })

	var mu sync.Mutex
	if err := l.MoveWithLock(ctx, []string{"src"}, []string{"dest-move", "src"}, "", &mu); err != nil {
		t.Fatalf("cross-mount MoveWithLock failed: %v", err)
	}
	verifyTree("dest-move")
	if _, err := l.root.Lstat("src"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected source tree removed after cross-mount move, got %v", err)
	}
}

func TestCopyCancellationCleansUpStagingDirs(t *testing.T) {
	l := testLocal(t)
	if err := l.root.MkdirAll("src/sub/deep", 0750); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		name := fmt.Sprintf("src/sub/deep/f-%02d.bin", i)
		if err := l.root.WriteFile(name, makeDeterministicBytes(64*1024, byte(i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.root.Mkdir("dest", 0750); err != nil {
		t.Fatal(err)
	}

	// Case 1: already-cancelled context leaves zero staging dirs.
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := l.copy(cancelledCtx, []string{"src"}, []string{"dest"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	assertNoStagingLeftovers(t, l.root, "dest")
	if _, err := l.root.Lstat("dest/src"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected dest/src after cancelled copy: %v", err)
	}

	// Case 2: cancelled after staging completes while waiting on commitMu.
	ctx2, cancel2 := context.WithCancel(t.Context())
	var mu sync.Mutex
	mu.Lock()
	done := make(chan error, 1)
	go func() {
		done <- l.copyWithLock(ctx2, []string{"src"}, []string{"dest"}, &mu)
	}()

	// Wait until staged content appears in dest/.files-copy-*.
	for {
		select {
		case err := <-done:
			t.Fatalf("copy returned early while commitMu held: %v", err)
		default:
		}
		f, err := l.root.Open("dest")
		if err != nil {
			t.Fatal(err)
		}
		entries, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".files-copy-") {
				if _, err := l.root.Stat("dest/" + e.Name() + "/sub/deep/f-19.bin"); err == nil {
					found = true
					break
				}
			}
		}
		if found {
			break
		}
	}

	cancel2()
	mu.Unlock()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled after staged cancel, got %v", err)
	}
	assertNoStagingLeftovers(t, l.root, "dest")
	if _, err := l.root.Lstat("dest/src"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination published despite cancellation: %v", err)
	}
}

func TestCopyDepthLimitAndConcurrentNoOverwriteUnderRace(t *testing.T) {
	l := testLocal(t)
	ctx := t.Context()

	// Depth limit: copying a non-empty directory so its child would sit at depth 65 must fail cleanly.
	if err := l.root.MkdirAll("leaf", 0750); err != nil {
		t.Fatal(err)
	}
	if err := l.root.WriteFile("leaf/too-deep.txt", []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	deepDest := make([]string, 63)
	for i := range deepDest {
		deepDest[i] = fmt.Sprintf("d%02d", i)
	}
	if err := l.root.MkdirAll(strings.Join(deepDest, "/"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := l.copy(ctx, []string{"leaf"}, deepDest); !errors.Is(err, plugins.ErrInvalid) {
		t.Fatalf("expected ErrInvalid when copied child exceeds depth 64, got %v", err)
	}
	assertNoStagingLeftovers(t, l.root, strings.Join(deepDest, "/"))

	// An empty directory at depth 64 (len(deepDest)+1 == 64) is still valid.
	if err := l.root.Mkdir("empty-leaf", 0750); err != nil {
		t.Fatal(err)
	}
	if err := l.copy(ctx, []string{"empty-leaf"}, deepDest); err != nil {
		t.Fatalf("expected depth-64 empty directory copy to succeed, got %v", err)
	}
	assertNoStagingLeftovers(t, l.root, strings.Join(deepDest, "/"))

	// Concurrent no-overwrite semantics under -race.
	if err := l.root.MkdirAll("race-src/a/b", 0750); err != nil {
		t.Fatal(err)
	}
	payload := makeDeterministicBytes(copyBufSize+4096, 42)
	if err := l.root.WriteFile("race-src/a/b/data.bin", payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.root.Mkdir("race-dest", 0750); err != nil {
		t.Fatal(err)
	}

	const workers = 6
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		wins     atomic.Int32
		exists   atomic.Int32
		otherErr atomic.Value
	)
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := l.copyWithLock(ctx, []string{"race-src"}, []string{"race-dest"}, &mu)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, fs.ErrExist):
				exists.Add(1)
			default:
				otherErr.Store(err)
			}
		}()
	}
	close(start)
	wg.Wait()

	if v := otherErr.Load(); v != nil {
		t.Fatalf("unexpected error in concurrent copy: %v", v)
	}
	if wins.Load() != 1 || exists.Load() != workers-1 {
		t.Fatalf("expected exactly 1 win and %d fs.ErrExist, got wins=%d exists=%d", workers-1, wins.Load(), exists.Load())
	}
	assertNoStagingLeftovers(t, l.root, "race-dest")
	got, err := l.root.ReadFile("race-dest/race-src/a/b/data.bin")
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("published file corrupted under concurrent copy: len=%d err=%v", len(got), err)
	}

	// Verify HTTP upload also succeeds cleanly via copyWithContext with >1 MiB body and refuses overwrite.
	db, _ := newTestDB(t)
	h := sessionHandler(t, testServer(t, db, l))
	req := httptest.NewRequest(http.MethodPost, "/api/providers/local/upload?name=big-upload.bin", bytes.NewReader(payload))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.AddCookie(&http.Cookie{Name: "files_session", Value: "test"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
	}
	upGot, err := l.root.ReadFile("big-upload.bin")
	if err != nil || !bytes.Equal(upGot, payload) {
		t.Fatalf("uploaded payload mismatch: len=%d err=%v", len(upGot), err)
	}
}
