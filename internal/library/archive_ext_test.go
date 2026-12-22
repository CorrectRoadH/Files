package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installMockSevenZip(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-7zz")
	content := fmt.Sprintf("#!/bin/sh\nexport PATH=%q\n%s\n", os.Getenv("PATH"), script)
	if err := os.WriteFile(bin, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	orig := findSevenZip
	findSevenZip = func() (string, error) { return bin, nil }
	t.Cleanup(func() { findSevenZip = orig })
	return dir
}

func TestSevenZipStreamingListingReader(t *testing.T) {
	// Stream 2,000 entries through an io.Pipe without materializing a big buffer.
	pr, pw := io.Pipe()
	const count = 2000
	go func() {
		defer pw.Close()
		for i := range count {
			fmt.Fprintf(pw, "Path = dir/file-%04d.txt\nFolder = -\nSize = %d\nEncrypted = -\n\n", i, i+1)
		}
	}()
	entries, encrypted, err := parseSevenZipListingReader(pr, false)
	check(t, err)
	if encrypted {
		t.Fatal("expected encrypted=false")
	}
	if len(entries) != count {
		t.Fatalf("got %d entries, want %d", len(entries), count)
	}
	if entries[0].Name != "dir/file-0000.txt" || entries[0].Size != 1 || entries[count-1].Name != "dir/file-1999.txt" || entries[count-1].Size != count {
		t.Fatalf("unexpected boundary entries: first=%+v last=%+v", entries[0], entries[count-1])
	}
}

func TestSevenZipListPasswordAndErrorHandling(t *testing.T) {
	cases := []struct {
		name     string
		script   string
		password string
		wantErr  error
	}{
		{
			name: "password_error_on_stderr",
			script: `echo "ERROR: Wrong password : secret.7z" >&2
exit 2`,
			password: "bad",
			wantErr:  ErrPasswordRequired,
		},
		{
			name: "password_error_on_stdout",
			script: `echo "Enter password (will not be echoed):"
exit 2`,
			password: "",
			wantErr:  ErrPasswordRequired,
		},
		{
			name: "partial_listing_then_password_error",
			script: `printf 'Path = secret.txt\n'
echo "Can not open encrypted archive. Wrong password?" >&2
exit 2`,
			password: "wrong",
			wantErr:  ErrPasswordRequired,
		},
		{
			name: "unsafe_path_aborts_streaming_cleanly",
			script: `printf 'Path = ../escape.txt\nFolder = -\nSize = 5\n\n'
i=0
while [ $i -lt 5000 ]; do
  printf 'Path = pad/%d.txt\nFolder = -\nSize = 1\n\n' "$i"
  i=$((i + 1))
done`,
			password: "",
			wantErr:  ErrUnsafePath,
		},
		{
			name: "corrupt_archive_nonzero_exit",
			script: `echo "ERROR: Headers Error" >&2
exit 2`,
			password: "",
			wantErr:  ErrCorruptArchive,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			installMockSevenZip(t, tc.script)
			r := fixture(t)
			check(t, r.WriteFile("sample.7z", []byte("dummy"), 0600))
			_, err := ArchiveWithPassword(t.Context(), r, []string{"sample.7z"}, tc.password)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ArchiveWithPassword: got %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSevenZipSinglePassMultiFileExtraction(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations.log")
	script := fmt.Sprintf(`
log=%q
cmd="$1"
printf '%%s\n' "$*" >> "$log"
if [ "$cmd" = "l" ]; then
  cat <<'EOF'
Path = empty_dir
Folder = +
Size = 0
Encrypted = -

Path = a/b
Folder = +
Size = 0
Encrypted = -

Path = a/b/file1.txt
Folder = -
Size = 5
Encrypted = -

Path = a/b/file2.txt
Folder = -
Size = 6
Encrypted = -

Path = root.txt
Folder = -
Size = 4
Encrypted = -

Path = 中文/笔记.txt
Folder = -
Size = 12
Encrypted = -

Path = sub/file5.bin
Folder = -
Size = 3
Encrypted = -

EOF
  exit 0
fi
if [ "$cmd" = "x" ]; then
  outdir=""
  for arg in "$@"; do
    case "$arg" in
      -o*) outdir="${arg#-o}" ;;
    esac
  done
  if [ -z "$outdir" ]; then
    echo "missing -o outdir" >&2
    exit 1
  fi
  mkdir -p "$outdir/a/b" "$outdir/中文" "$outdir/sub"
  printf 'hello' > "$outdir/a/b/file1.txt"
  printf 'world!' > "$outdir/a/b/file2.txt"
  printf 'root' > "$outdir/root.txt"
  printf '你好世界' > "$outdir/中文/笔记.txt"
  printf 'bin' > "$outdir/sub/file5.bin"
  # Deliberately omit empty_dir on disk to verify listing empty dirs are preserved.
  echo "Everything is Ok"
  exit 0
fi
exit 1
`, logPath)

	installMockSevenZip(t, script)
	r := fixture(t)
	check(t, r.WriteFile("multi.7z", []byte("fake-7z"), 0600))

	check(t, ExtractWithPassword(t.Context(), r, []string{"multi.7z"}, []string{"out"}, ""))

	// Verify all files and empty directory exist with exact contents.
	wantFiles := map[string]string{
		"out/a/b/file1.txt": "hello",
		"out/a/b/file2.txt": "world!",
		"out/root.txt":      "root",
		"out/中文/笔记.txt":     "你好世界",
		"out/sub/file5.bin": "bin",
	}
	for p, want := range wantFiles {
		got, err := r.ReadFile(p)
		check(t, err)
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", p, got, want)
		}
	}
	st, err := r.Stat("out/empty_dir")
	check(t, err)
	if !st.IsDir() {
		t.Fatalf("out/empty_dir is not a directory")
	}

	// Verify 7zz was invoked once for 'l' and EXACTLY ONCE for 'x' (single pass, NOT 5 times).
	rawLog, err := os.ReadFile(logPath)
	check(t, err)
	lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	var listCalls, extractCalls int
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "l "):
			listCalls++
		case strings.HasPrefix(line, "x "):
			extractCalls++
			if strings.Contains(line, " -so ") {
				t.Fatalf("multi-file extraction used -so instead of -o: %s", line)
			}
			if !strings.Contains(line, " -o") {
				t.Fatalf("multi-file extraction missing -o flag: %s", line)
			}
		}
	}
	if listCalls != 1 || extractCalls != 1 {
		t.Fatalf("expected 1 list + 1 extract call, got list=%d extract=%d\nlog:\n%s", listCalls, extractCalls, rawLog)
	}

	// Re-extracting to existing destination must fail with os.ErrExist without running 'x' again.
	if err := ExtractWithPassword(t.Context(), r, []string{"multi.7z"}, []string{"out"}, ""); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist, got %v", err)
	}
	rawLog2, err := os.ReadFile(logPath)
	check(t, err)
	var extractCallsAfter int
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog2)), "\n") {
		if strings.HasPrefix(line, "x ") {
			extractCallsAfter++
		}
	}
	if extractCallsAfter != 1 {
		t.Fatalf("expected no second extract call when destination exists, got %d", extractCallsAfter)
	}
}

func TestSevenZipSingleFileUsesDirectStdout(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "solo.log")
	script := fmt.Sprintf(`
log=%q
cmd="$1"
printf '%%s\n' "$*" >> "$log"
if [ "$cmd" = "l" ]; then
  cat <<'EOF'
Path = only.txt
Folder = -
Size = 9
Encrypted = -

EOF
  exit 0
fi
if [ "$cmd" = "x" ]; then
  printf 'solo-data'
  exit 0
fi
exit 1
`, logPath)

	installMockSevenZip(t, script)
	r := fixture(t)
	check(t, r.WriteFile("solo.rar", []byte("fake-rar"), 0600))

	check(t, ExtractWithPassword(t.Context(), r, []string{"solo.rar"}, []string{"out"}, ""))
	got, err := r.ReadFile("out/only.txt")
	check(t, err)
	if string(got) != "solo-data" {
		t.Fatalf("got %q, want solo-data", got)
	}
	rawLog, err := os.ReadFile(logPath)
	check(t, err)
	if !strings.Contains(string(rawLog), "x -so ") {
		t.Fatalf("expected single-file extraction to keep direct -so mode, log:\n%s", rawLog)
	}
}

func TestSevenZipSinglePassSecurityRejections(t *testing.T) {
	const twoFileList = `
Path = a.txt
Folder = -
Size = 3
Encrypted = -

Path = b.txt
Folder = -
Size = 3
Encrypted = -
`
	cases := []struct {
		name        string
		extractBody string
		wantErr     error
	}{
		{
			name: "symlink_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
ln -s /etc/passwd "$outdir/b.txt"
`,
			wantErr: ErrUnsupportedEntry,
		},
		{
			name: "hardlink_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
ln "$outdir/a.txt" "$outdir/b.txt"
`,
			wantErr: ErrUnsupportedEntry,
		},
		{
			name: "fifo_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
mkfifo "$outdir/b.txt"
`,
			wantErr: ErrUnsupportedEntry,
		},
		{
			name: "dot_files_path_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
printf 'bbb' > "$outdir/b.txt"
mkdir -p "$outdir/.files-evil"
printf 'x' > "$outdir/.files-evil/x"
`,
			wantErr: ErrUnsafePath,
		},
		{
			name: "missing_listed_file_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
`,
			wantErr: ErrCorruptArchive,
		},
		{
			name: "size_mismatch_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
printf 'bbbbbb' > "$outdir/b.txt"
`,
			wantErr: ErrCorruptArchive,
		},
		{
			name: "unlisted_extra_file_rejected",
			extractBody: `
printf 'aaa' > "$outdir/a.txt"
printf 'bbb' > "$outdir/b.txt"
printf 'ccc' > "$outdir/smuggled.txt"
`,
			wantErr: errUnsafe,
		},
		{
			name: "wrong_password_on_extract",
			extractBody: `
echo "ERROR: Data Error in encrypted file. Wrong password?" >&2
exit 2
`,
			wantErr: ErrPasswordRequired,
		},
		{
			name: "readonly_dir_with_symlink_cleaned_up",
			extractBody: `
mkdir -p "$outdir/ro"
ln -s /etc/hosts "$outdir/ro/evil"
chmod 0500 "$outdir/ro"
`,
			wantErr: ErrUnsupportedEntry,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			script := fmt.Sprintf(`
cmd="$1"
if [ "$cmd" = "l" ]; then
  cat <<'EOF'
%s
EOF
  exit 0
fi
if [ "$cmd" = "x" ]; then
  outdir=""
  for arg in "$@"; do
    case "$arg" in
      -o*) outdir="${arg#-o}" ;;
    esac
  done
  %s
  exit 0
fi
exit 1
`, twoFileList, tc.extractBody)

			installMockSevenZip(t, script)
			r := fixture(t)
			check(t, r.WriteFile("evil.7z", []byte("fake"), 0600))

			err := ExtractWithPassword(context.Background(), r, []string{"evil.7z"}, []string{"out"}, "pw")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err=%v, want %v", err, tc.wantErr)
			}
			// Destination must not be published on any failure.
			if _, statErr := r.Lstat("out"); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("destination leaked after failed extraction: statErr=%v", statErr)
			}
			// Verify no leftover staging artifacts inside root.
			entries, readErr := os.ReadDir(r.Name())
			check(t, readErr)
			if len(entries) != 1 || entries[0].Name() != "evil.7z" {
				t.Fatalf("unexpected files left in root: %v", entries)
			}
		})
	}
}
