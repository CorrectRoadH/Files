package fsroot

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins"
	"golang.org/x/sys/unix"
)

func TestSegmentAndPaths(t *testing.T) {
	validSegments := []string{
		"a", "notes.txt", ".hidden", ".files-trash", "中文目录", strings.Repeat("x", 255),
	}
	for _, s := range validSegments {
		if !Segment(s) {
			t.Fatalf("expected valid segment: %q", s)
		}
		if Segment(s) != plugins.Segment(s) {
			t.Fatalf("Segment(%q) diverged from plugins.Segment", s)
		}
	}

	invalidSegments := []string{
		"", ".", "..", "a/b", "a\\b", "bad\x00name", "bad\nname",
		string([]byte{0xff, 0xfe}), strings.Repeat("x", 256),
	}
	for _, s := range invalidSegments {
		if Segment(s) {
			t.Fatalf("expected invalid segment: %q", s)
		}
		if Segment(s) != plugins.Segment(s) {
			t.Fatalf("Segment(%q) diverged from plugins.Segment", s)
		}
	}

	depth64 := make([]string, 64)
	for i := range depth64 {
		depth64[i] = "d"
	}
	depth65 := append(append([]string{}, depth64...), "d")

	if !ValidPath(nil) || !ValidPath([]string{}) || !ValidPath(depth64) || !ValidPath([]string{".files-trash", "x"}) {
		t.Fatal("ValidPath rejected valid paths")
	}
	if ValidPath(depth65) || ValidPath([]string{"a", ".."}) {
		t.Fatal("ValidPath accepted invalid paths")
	}
	if ValidPath(depth64) != plugins.ValidPath(depth64) || ValidPath(depth65) != plugins.ValidPath(depth65) {
		t.Fatal("ValidPath diverged from plugins.ValidPath")
	}

	if !LocalPath(nil) || !LocalPath([]string{"docs", ".hidden"}) || !LocalPath(depth64) {
		t.Fatal("LocalPath rejected valid local paths")
	}
	for _, bad := range [][]string{
		{".files-trash"},
		{"docs", ".files-versions"},
		{"a", ".."},
		depth65,
	} {
		if LocalPath(bad) {
			t.Fatalf("LocalPath accepted invalid path: %v", bad)
		}
	}
}

func TestDescend(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if err := root.MkdirAll("a/b", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("a/b/file.txt", []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("a", "link"); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("b", "a/inner-link"); err != nil {
		t.Fatal(err)
	}

	dir, err := Descend(root, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := dir.ReadFile("file.txt")
	dir.Close()
	if err != nil || string(data) != "ok" {
		t.Fatalf("Descend read failed: %q %v", data, err)
	}

	// Empty path returns an independent handle to root.
	same, err := Descend(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	same.Close()

	// Refuses symlinks (even pointing inside root), files, invalid segments, and missing dirs.
	for _, tc := range []struct {
		name string
		path []string
		want error
	}{
		{"top-symlink", []string{"link"}, ErrInvalid},
		{"nested-symlink", []string{"a", "inner-link"}, ErrInvalid},
		{"regular-file", []string{"a", "b", "file.txt"}, ErrInvalid},
		{"invalid-segment", []string{"a", ".."}, ErrInvalid},
		{"missing", []string{"a", "missing"}, os.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := Descend(root, tc.path)
			if d != nil {
				d.Close()
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Descend(%v): got %v, want %v", tc.path, err, tc.want)
			}
		})
	}

	if d, err := Descend(nil, nil); d != nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("Descend(nil): got %v, %v", d, err)
	}
}

func TestRenameNoReplaceFallback(t *testing.T) {
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := dir.WriteFile("src.txt", []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := dir.WriteFile("existing.txt", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	df, err := dir.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer df.Close()

	// Simulate FUSE/bindfs rejecting renameat2(RENAME_NOREPLACE) with EINVAL.
	orig := renameat2Fn
	renameat2Fn = func(int, string, int, string, uint) error { return unix.EINVAL }
	t.Cleanup(func() { renameat2Fn = orig })

	// Must refuse to overwrite existing destination.
	if err := RenameNoReplace(int(df.Fd()), "src.txt", int(df.Fd()), "existing.txt"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("expected fs.ErrExist on conflict, got %v", err)
	}
	if b, err := dir.ReadFile("existing.txt"); err != nil || string(b) != "keep" {
		t.Fatalf("existing file clobbered: %q %v", b, err)
	}

	// Must succeed when destination does not exist.
	if err := RenameNoReplace(int(df.Fd()), "src.txt", int(df.Fd()), "dst.txt"); err != nil {
		t.Fatalf("fallback rename failed: %v", err)
	}
	if b, err := dir.ReadFile("dst.txt"); err != nil || string(b) != "hello" {
		t.Fatalf("renamed content mismatch: %q %v", b, err)
	}
	if _, err := dir.Lstat("src.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after rename: %v", err)
	}
}
