package uploads

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type gatedReader struct {
	start  chan struct{}
	resume chan struct{}
	r      io.Reader
}

func (r *gatedReader) Read(b []byte) (int, error) {
	if r.start != nil {
		close(r.start)
		r.start = nil
		<-r.resume
	}
	return r.r.Read(b)
}
func TestConcurrentAppend(t *testing.T) {
	m, e := New("")
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	s, e := m.Create("u", nil, nil, []string{"test"}, 4)
	if e != nil {
		t.Fatal(e)
	}
	start, resume := make(chan struct{}), make(chan struct{})
	// Hold the first write in its body reader while sending a duplicate offset.
	body := gatedReader{start, resume, strings.NewReader("abcd")}
	done := make(chan error, 1)
	go func() { _, err := m.Append(t.Context(), "u", nil, s.ID, 0, &body); done <- err }()
	<-start
	_, err := m.Append(t.Context(), "u", nil, s.ID, 0, strings.NewReader("bad!"))
	close(resume)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if !errors.Is(err, ErrOffsetMismatch) {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(s.tempFile); e != nil || string(b) != "abcd" {
		t.Fatal("duplicate overwrote a chunk", e)
	}
}

func TestResumableAndFolderUpload(t *testing.T) {
	ctx := t.Context()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	mgr, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Create folder-tree resumable upload: uploads/album/day1/photo.txt
	s, err := mgr.Create("alice", nil, []string{"uploads"}, []string{"album", "day1", "photo.txt"}, 11)
	if err != nil {
		t.Fatal(err)
	}
	// Wrong user cannot access session.
	if _, err := mgr.Status("bob", nil, s.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user leak: %v", err)
	}
	// Wrong offset is rejected.
	if _, err := mgr.Append(ctx, "alice", nil, s.ID, 5, strings.NewReader("world")); !errors.Is(err, ErrOffsetMismatch) {
		t.Fatalf("expected ErrOffsetMismatch, got %v", err)
	}
	// First chunk.
	s, err = mgr.Append(ctx, "alice", nil, s.ID, 0, strings.NewReader("hello "))
	if err != nil || s.Offset != 6 {
		t.Fatalf("chunk 1: %+v %v", s, err)
	}
	// Premature complete fails.
	if _, err := mgr.Complete(ctx, "alice", nil, root, s.ID, nil); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("expected ErrIncomplete, got %v", err)
	}
	// Second chunk resumes at offset 6.
	s, err = mgr.Append(ctx, "alice", nil, s.ID, 6, strings.NewReader("world"))
	if err != nil || s.Offset != 11 {
		t.Fatalf("chunk 2: %+v %v", s, err)
	}
	published, err := mgr.Complete(ctx, "alice", nil, root, s.ID, func([]string, string) bool { return true })
	if err != nil || strings.Join(published, "/") != "uploads/album/day1/photo.txt" {
		t.Fatalf("Complete: %v %v", published, err)
	}
	data, err := root.ReadFile("uploads/album/day1/photo.txt")
	if err != nil || string(data) != "hello world" {
		t.Fatalf("file content mismatch: %q %v", data, err)
	}

	// Uploading same target again must refuse overwrite.
	s2, err := mgr.Create("alice", nil, []string{"uploads"}, []string{"album", "day1", "photo.txt"}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Append(ctx, "alice", nil, s2.ID, 0, strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Complete(ctx, "alice", nil, root, s2.ID, nil); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected ErrExist, got %v", err)
	}
	if err := mgr.Cancel("alice", nil, s2.ID); err != nil {
		t.Fatal(err)
	}
}

func TestUploadGuards(t *testing.T) {
	mgr, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	for _, bad := range [][]string{{".."}, {".files-trash", "a"}, {"a/b"}, {""}} {
		if _, err := mgr.Create("alice", nil, nil, bad, 1); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid path %v: %v", bad, err)
		}
	}
	if _, err := mgr.Create("alice", nil, nil, []string{"huge"}, MaxFileSize+1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("accepted oversize file: %v", err)
	}
}

func TestPerUserSessionQuota(t *testing.T) {
	mgr, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	for i := range MaxUserSessions {
		if _, err := mgr.Create("alice", nil, nil, []string{"f-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))}, 1); err != nil {
			t.Fatalf("alice session %d failed: %v", i, err)
		}
	}
	if _, err := mgr.Create("alice", nil, nil, []string{"overflow"}, 1); !errors.Is(err, ErrQuota) {
		t.Fatalf("expected ErrQuota for alice, got %v", err)
	}
	// Another user must still be able to upload.
	if _, err := mgr.Create("bob", nil, nil, []string{"ok.txt"}, 1); err != nil {
		t.Fatalf("bob blocked by alice quota: %v", err)
	}
}

func TestSameVolumeStagingAndCleanStale(t *testing.T) {
	ctx := t.Context()
	rootDir := t.TempDir()
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	mgr, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	s, err := mgr.CreateInRoot("alice", nil, root, []string{"media"}, []string{"video.bin"}, 9)
	if err != nil {
		t.Fatal(err)
	}
	if !s.inRoot || !strings.Contains(s.tempFile, StageDirName) {
		t.Fatalf("expected in-root same-volume staging under %s, got %+v", StageDirName, s)
	}
	if _, err := mgr.Append(ctx, "alice", nil, s.ID, 0, strings.NewReader("123456789")); err != nil {
		t.Fatal(err)
	}
	published, err := mgr.Complete(ctx, "alice", nil, root, s.ID, nil)
	if err != nil || strings.Join(published, "/") != "media/video.bin" {
		t.Fatalf("Complete failed: %v %v", published, err)
	}
	data, err := root.ReadFile("media/video.bin")
	if err != nil || string(data) != "123456789" {
		t.Fatalf("content mismatch: %q %v", data, err)
	}
	// Stale temp file older than SessionTTL should be swept by CleanStale.
	stale := filepath.Join(rootDir, StageDirName, "up-abandoned")
	if err := os.WriteFile(stale, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-SessionTTL - time.Minute)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	mgr.CleanStale(root)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale upload temp file to be removed, err=%v", err)
	}
}
