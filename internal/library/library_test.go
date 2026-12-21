package library

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(t.TempDir())
	check(t, err)
	t.Cleanup(func() { r.Close() })
	return r
}

func TestSearchAndStat(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()
	for _, dir := range []string{"docs/visible", "docs/private", "docs/.files-trash", "docs/.hidden"} {
		check(t, r.MkdirAll(dir, 0700))
		check(t, r.WriteFile(dir+"/笔记.TXT", []byte("你好 FileS 世界"), 0600))
	}
	check(t, r.Symlink("private", "docs/link"))
	check(t, unix.Mkfifo(r.Name()+"/docs/pipe", 0600))
	allow := func(p []string) bool {
		if len(p) > 2 && p[1] == "private" {
			t.Fatal("visited denied subtree")
		}
		return len(p) < 2 || p[1] != "private"
	}
	for _, q := range []string{"笔记", "*.txt", "?记.TXT", "files"} {
		hits, err := Search(ctx, r, []string{"docs"}, q, q == "files", allow)
		check(t, err)
		if len(hits) != 1 || strings.Join(hits[0].Path, "/") != "docs/visible/笔记.TXT" || hits[0].Directory || hits[0].Size != int64(len("你好 FileS 世界")) {
			t.Fatalf("%s: %+v", q, hits)
		}
		if q == "files" && hits[0].Snippet != "你好 FileS 世界" {
			t.Fatal(hits)
		}
	}
	if _, err := Search(ctx, r, []string{"docs", "private"}, "*", true, allow); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	d, err := Stat(ctx, r, nil, true)
	check(t, err)
	if d.Kind != "volume" || d.Files != 2 || d.Folders != 3 || d.Size != int64(2*len("你好 FileS 世界")) || d.Total == 0 || d.Free > d.Total || d.Owner == "" || d.Mode == "" || d.Modified.IsZero() {
		t.Fatal(d)
	}
	d, err = Stat(ctx, r, []string{"docs"}, false)
	check(t, err)
	if d.Kind != "directory" || d.Files != 0 {
		t.Fatal(d)
	}
	d, err = Stat(ctx, r, []string{"docs", "visible", "笔记.TXT"}, false)
	check(t, err)
	if d.Kind != "file" || d.Size != int64(len("你好 FileS 世界")) {
		t.Fatal(d)
	}
	for _, p := range [][]string{{"docs", "pipe"}, {"docs", "link", "笔记.TXT"}, {"docs", ".files-trash"}, {".."}, {"docs/visible"}, {""}, {"docs", ".hidden"}} {
		if _, err := Stat(ctx, r, p, false); err == nil {
			t.Fatal(p)
		}
		if err := Zip(ctx, r, [][]string{p}, io.Discard); err == nil {
			t.Fatal(p)
		}
	}
}

func TestSearchSkipsZeroModeInaccessibleEntries(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	check(t, r.MkdirAll("visible", 0700))
	check(t, r.WriteFile("visible/doc.txt", []byte("shared needle"), 0600))
	check(t, r.MkdirAll("masked", 0700))
	check(t, r.WriteFile("masked/secret.txt", []byte("shared needle"), 0600))
	check(t, r.WriteFile("masked-file.txt", []byte("shared needle"), 0600))

	check(t, r.Chmod("masked", 0000))
	t.Cleanup(func() { _ = r.Chmod("masked", 0700) })
	check(t, r.Chmod("masked-file.txt", 0000))
	t.Cleanup(func() { _ = r.Chmod("masked-file.txt", 0600) })

	// Name search for "masked" must skip 0000-mode entries without failing.
	hits, err := Search(ctx, r, nil, "masked", false, nil)
	check(t, err)
	if len(hits) != 0 {
		t.Fatalf("expected 0000-mode entries to be skipped, got %+v", hits)
	}

	// Content search must find only the visible file and ignore masked dirs/files.
	hits, err = Search(ctx, r, nil, "shared needle", true, func([]string) bool { return true })
	check(t, err)
	if len(hits) != 1 || strings.Join(hits[0].Path, "/") != "visible/doc.txt" {
		t.Fatalf("unexpected content hits: %+v", hits)
	}
}

func zipData(t *testing.T, names []string, mode os.FileMode, content string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		h := &zip.FileHeader{Name: name}
		h.SetMode(mode)
		w, err := z.CreateHeader(h)
		check(t, err)
		_, err = io.WriteString(w, content)
		check(t, err)
	}
	check(t, z.Close())
	return b.Bytes()
}

func TestOffice(t *testing.T) {
	r := fixture(t)
	for ext, part := range map[string]string{"docx": "word/document.xml", "xlsx": "xl/sharedStrings.xml", "pptx": "ppt/slides/slide1.xml", "odt": "content.xml"} {
		data := zipData(t, []string{part}, 0600, "<p><t>你</t><t>好 &amp; 世界</t></p>")
		check(t, r.WriteFile("sample."+ext, data, 0600))
	}
	check(t, r.WriteFile("binary", []byte("你好 & 世界\x00"), 0600))
	hits, err := Search(t.Context(), r, nil, "你好 & 世界", true, nil)
	check(t, err)
	if len(hits) != 4 {
		t.Fatal(hits)
	}
	for _, hit := range hits {
		if hit.Snippet != "你好 & 世界" || hit.Path[0] != hit.Name {
			t.Fatal(hit)
		}
	}
}

func TestZipRoundtripAndNoReplace(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()
	check(t, r.MkdirAll("a/b/empty", 0700))
	check(t, r.WriteFile("a/b/中文", []byte("hello"), 0600))
	check(t, r.WriteFile("other", []byte("2"), 0600))
	check(t, r.WriteFile("a/b/.files-temp", []byte("private"), 0600))
	var b bytes.Buffer
	check(t, Zip(ctx, r, [][]string{{"a", "b"}, {"other"}}, &b))
	check(t, r.WriteFile("data.zip", b.Bytes(), 0600))
	src := []string{"data.zip"}
	entries, err := Archive(ctx, r, src)
	check(t, err)
	if len(entries) != 4 || entries[0].Name != "b" || !entries[0].Directory {
		t.Fatal(entries)
	}
	result := make(chan error, 2)
	for range 2 {
		go func() { result <- Extract(ctx, r, src, []string{"out"}) }()
	}
	a, c := <-result, <-result
	if (a == nil) == (c == nil) || !errors.Is(errors.Join(a, c), os.ErrExist) {
		t.Fatal(a, c)
	}
	data, err := r.ReadFile("out/b/中文")
	check(t, err)
	if string(data) != "hello" {
		t.Fatal(string(data))
	}
	if _, err := r.Stat("out/b/empty"); err != nil {
		t.Fatal(err)
	}
	if err := Extract(ctx, r, src, []string{"other"}); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	check(t, r.Symlink("a", "redirect"))
	for _, p := range [][]string{nil, {"redirect", "escape"}, {"..", "outside"}, {".files-test"}} {
		if err := Extract(ctx, r, src, p); err == nil {
			t.Fatal(p)
		}
	}
}

func TestInvalidZip(t *testing.T) {
	for _, name := range []string{"../outside", "a/../b", "/etc/file", "C:/x", "a\\b", "a//b", ".files-trash/x", ".files-versions/x", "link", "fifo", "duplicate", "broken"} {
		t.Run(name, func(t *testing.T) {
			r := fixture(t)
			mode := os.FileMode(0600)
			switch name {
			case "link":
				mode |= os.ModeSymlink
			case "fifo":
				mode |= os.ModeNamedPipe
			case "duplicate":
				name = "ok"
			}
			data := zipData(t, []string{"ok", name}, mode, "test data")
			if name == "broken" {
				data[bytes.Index(data, []byte("test data"))] ^= 1
			}
			check(t, r.WriteFile("test.zip", data, 0600))
			src := []string{"test.zip"}
			entries, err := Archive(t.Context(), r, src)
			if name == "link" {
				check(t, err)
				if len(entries) != 2 || !entries[1].Symlink {
					t.Fatalf("expected symlink entry in preview, got %+v", entries)
				}
			} else if err == nil && name != "broken" {
				t.Fatal("preview accepted invalid path")
			}
			if err := Extract(t.Context(), r, src, []string{"out"}); err == nil {
				t.Fatal("extracted")
			}
			files, err := os.ReadDir(r.Name())
			check(t, err)
			if len(files) != 1 {
				t.Fatal(files)
			}
		})
	}
}

func TestRealWorldZipCompatibility(t *testing.T) {
	r := fixture(t)
	ctx := t.Context()

	gbkName, err := simplifiedchinese.GB18030.NewEncoder().String("源码/说明文档.txt")
	check(t, err)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, mode os.FileMode, nonUTF8 bool, content string) {
		h := &zip.FileHeader{Name: name, NonUTF8: nonUTF8}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		check(t, err)
		if content != "" {
			_, err = io.WriteString(w, content)
			check(t, err)
		}
	}
	// Root ./, duplicate explicit dirs, dotfiles (.git, .gitignore, .DS_Store),
	// leading ./, colon in non-drive name, and GBK-encoded Chinese path.
	add("./", os.ModeDir|0755, false, "")
	add("./src/", os.ModeDir|0755, false, "")
	add("src/", os.ModeDir|0755, false, "")
	add("./.gitignore", 0644, false, "dist/\n")
	add(".git/HEAD", 0644, false, "ref: refs/heads/main\n")
	add("src/.DS_Store", 0644, false, "mac")
	add("src/log_12:30:00.txt", 0644, false, "ok")
	add(gbkName, 0644, true, "你好世界")
	check(t, zw.Close())

	// Also place the archive inside a dotfolder to verify openLocal works.
	check(t, r.MkdirAll(".archives", 0700))
	check(t, r.WriteFile(".archives/huana.zip", buf.Bytes(), 0600))
	src := []string{".archives", "huana.zip"}

	entries, err := Archive(ctx, r, src)
	check(t, err)
	if len(entries) != 6 {
		t.Fatalf("expected 6 deduplicated entries, got %d: %+v", len(entries), entries)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	for _, want := range []string{"src", ".gitignore", ".git/HEAD", "src/.DS_Store", "src/log_12:30:00.txt", "源码/说明文档.txt"} {
		found := false
		for _, got := range names {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing entry %q in %+v", want, names)
		}
	}

	check(t, Extract(ctx, r, src, []string{".archives", "out"}))
	got, err := r.ReadFile(".archives/out/源码/说明文档.txt")
	check(t, err)
	if string(got) != "你好世界" {
		t.Fatalf("gbk extracted content = %q", got)
	}
	gotGit, err := r.ReadFile(".archives/out/.git/HEAD")
	check(t, err)
	if string(gotGit) != "ref: refs/heads/main\n" {
		t.Fatalf(".git/HEAD = %q", gotGit)
	}
}

func TestZipPreviewAllowsUnsupportedCompressionMethod(t *testing.T) {
	r := fixture(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.RegisterCompressor(9, func(w io.Writer) (io.WriteCloser, error) {
		return nopWriteCloser{w}, nil
	})
	h := &zip.FileHeader{Name: "src/.env", Method: 9}
	h.SetMode(0644)
	w, err := zw.CreateHeader(h)
	check(t, err)
	_, err = io.WriteString(w, "raw-bytes")
	check(t, err)
	check(t, zw.Close())

	check(t, r.WriteFile("deflate64.zip", buf.Bytes(), 0600))
	entries, err := Archive(t.Context(), r, []string{"deflate64.zip"})
	check(t, err)
	if len(entries) != 1 || entries[0].Name != "src/.env" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestTar(t *testing.T) {
	for _, name := range []string{"ok.tar", "ok.tar.gz", "ok.tgz", "bad.tar", "corrupt.tar", "link.tar", "large.tar", "bad.tgz"} {
		t.Run(name, func(t *testing.T) {
			r := fixture(t)
			var buf bytes.Buffer
			var out io.Writer = &buf
			var gz *gzip.Writer
			if strings.HasSuffix(name, "gz") {
				gz = gzip.NewWriter(&buf)
				out = gz
			}
			tw := tar.NewWriter(out)
			if strings.HasPrefix(name, "ok") {
				check(t, tw.WriteHeader(&tar.Header{Name: ".", Typeflag: tar.TypeDir, Mode: 0700}))
			}
			h := &tar.Header{Name: "./dir/hello", Typeflag: tar.TypeReg, Mode: 0600, Size: 3}
			switch name {
			case "bad.tar":
				h.Name = "../outside"
			case "link.tar":
				h.Typeflag = tar.TypeLink
				h.Linkname = "other"
				h.Size = 0
			case "large.tar":
				h.Size = maxExpanded + 1
			}
			check(t, tw.WriteHeader(h))
			if h.Size == 3 {
				_, err := tw.Write([]byte("abc"))
				check(t, err)
			}
			if name != "large.tar" {
				check(t, tw.Close())
			}
			if gz != nil {
				check(t, gz.Close())
			}
			data := buf.Bytes()
			switch name {
			case "bad.tgz":
				data[len(data)-1] ^= 1
			case "corrupt.tar":
				data[0] ^= 1
			}
			check(t, r.WriteFile(name, data, 0600))
			p := []string{name}
			entries, err := Archive(t.Context(), r, p)
			extractErr := Extract(t.Context(), r, p, []string{"out"})
			if strings.HasPrefix(name, "ok") {
				check(t, err)
				check(t, extractErr)
				if len(entries) != 1 || entries[0].Name != "dir/hello" || entries[0].Size != 3 {
					t.Fatal(entries)
				}
				content, err := r.ReadFile("out/dir/hello")
				check(t, err)
				if string(content) != "abc" {
					t.Fatal(string(content))
				}
			} else if name == "link.tar" {
				check(t, err)
				if len(entries) != 1 || !entries[0].Symlink {
					t.Fatalf("expected symlink in tar preview, got %+v", entries)
				}
				if !errors.Is(extractErr, ErrUnsupportedEntry) {
					t.Fatalf("expected ErrUnsupportedEntry on extract, got %v", extractErr)
				}
			} else if err == nil || extractErr == nil {
				t.Fatal(err, extractErr)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	r := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := []string{"file.zip"}
	_, a := Search(ctx, r, nil, "abc", true, nil)
	_, b := Stat(ctx, r, nil, true)
	_, c := Archive(ctx, r, p)
	for _, err := range []error{a, b, c, Zip(ctx, r, [][]string{p}, io.Discard), Extract(ctx, r, p, []string{"out"})} {
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func TestArchiveLimits(t *testing.T) {
	l := archiveLimits{seen: make(map[string]entryKind)}
	check(t, l.add(ArchiveEntry{Name: "a/b", Size: maxExpanded}))
	check(t, l.add(ArchiveEntry{Name: "a", Directory: true}))
	for _, entry := range []ArchiveEntry{{Name: "a/b/c"}, {Name: "a"}, {Name: "b", Size: 1}, {Name: "x", Size: -1}} {
		if err := l.add(entry); err == nil {
			t.Fatal(entry)
		}
	}
	for i := 0; i < maxEntries-2; i++ {
		check(t, l.add(ArchiveEntry{Name: fmt.Sprint(i)}))
	}
	if err := l.add(ArchiveEntry{Name: "extra/path"}); !errors.Is(err, errLimit) {
		t.Fatal(err)
	}
}

func TestPDFWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is optional")
	}
	const page = "BT /F1 12 Tf 20 100 Td (Searchable words) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 300] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page), page),
	}
	var pdf, offsets bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	for i, obj := range objects {
		fmt.Fprintf(&offsets, "%010d 00000 n \n", pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&pdf, "xref\n0 6\n0000000000 65535 f \n%strailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", offsets.String(), pdf.Len())
	r := fixture(t)
	check(t, r.WriteFile("document.pdf", pdf.Bytes(), 0600))
	hits, err := Search(t.Context(), r, nil, "searchable words", true, nil)
	check(t, err)
	if len(hits) != 1 || hits[0].Snippet != "Searchable words" {
		t.Fatal(hits)
	}
}

func TestSevenZipListingAndEncryptedZipGuard(t *testing.T) {
	raw := []byte(strings.Join([]string{
		"Path = docs",
		"Folder = +",
		"Size = 0",
		"Encrypted = -",
		"",
		"Path = ./docs/readme.txt",
		"Folder = -",
		"Size = 42",
		"Encrypted = +",
		"",
	}, "\n"))
	entries, encrypted, err := parseSevenZipListing(raw)
	check(t, err)
	if !encrypted || len(entries) != 2 || entries[0].Name != "docs" || !entries[0].Directory || entries[1].Name != "docs/readme.txt" || entries[1].Size != 42 {
		t.Fatalf("unexpected 7z listing: entries=%+v encrypted=%v", entries, encrypted)
	}
	bad := []byte("Path = ../escape.txt\nFolder = -\nSize = 5\n\n")
	if _, _, err := parseSevenZipListing(bad); err == nil {
		t.Fatal("accepted path traversal in 7z listing")
	}
	link := []byte("Path = link\nFolder = -\nSize = 0\nMode = lrwxrwxrwx\n\n")
	if _, _, err := parseSevenZipListing(link); err == nil {
		t.Fatal("accepted symlink in 7z listing")
	}
	// Encrypted ZIP without password should return ErrPasswordRequired.
	r := fixture(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "secret.txt", Flags: 1}
	w, err := zw.CreateHeader(h)
	check(t, err)
	_, err = io.WriteString(w, "cipher")
	check(t, err)
	check(t, zw.Close())
	check(t, r.WriteFile("enc.zip", buf.Bytes(), 0600))
	if _, err := Archive(t.Context(), r, []string{"enc.zip"}); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("expected ErrPasswordRequired, got %v", err)
	}
}

func TestEncryptedArchiveRoundTrip(t *testing.T) {
	tool, err := findSevenZip()
	if err != nil {
		t.Skip("7z unavailable")
	}
	r := fixture(t)
	check(t, r.Mkdir("中文", 0700))
	check(t, r.WriteFile("中文/a.txt", []byte("example text"), 0600))
	check(t, r.WriteFile("中文/b.txt", []byte("second"), 0600))
	const password = "test-archive-pass"
	cmd := exec.CommandContext(t.Context(), tool, "a", "-mhe=on", "-p", "protected.7z", "中文")
	cmd.Dir = r.Name()
	cmd.Stdin = strings.NewReader(password + "\n" + password + "\n")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	src := []string{"protected.7z"}
	if _, err := ArchiveWithPassword(t.Context(), r, src, ""); !errors.Is(err, ErrPasswordRequired) {
		t.Fatal("missing prompt", err)
	}
	entries, err := ArchiveWithPassword(t.Context(), r, src, password)
	check(t, err)
	if len(entries) != 3 || !entries[0].Directory {
		t.Fatal(entries)
	}
	dst := []string{"unpacked"}
	if err := ExtractWithPassword(t.Context(), r, src, dst, "incorrect"); !errors.Is(err, ErrPasswordRequired) {
		t.Fatal("wrong password accepted", err)
	}
	if _, err := r.Stat("unpacked"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial tree", err)
	}
	check(t, ExtractWithPassword(t.Context(), r, src, dst, password))
	for _, name := range []string{"中文/a.txt", "中文/b.txt"} {
		want, err := r.ReadFile(name)
		check(t, err)
		got, err := r.ReadFile("unpacked/" + name)
		check(t, err)
		if !bytes.Equal(got, want) {
			t.Fatal(name)
		}
	}
	if err := ExtractWithPassword(t.Context(), r, src, dst, password); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote output", err)
	}
}

func TestCorruptArchiveSevenZipFallbackPolicy(t *testing.T) {
	toolDir := t.TempDir()
	marker := toolDir + "/invoked"
	fake7z := toolDir + "/fake-7z"
	script := fmt.Sprintf(`#!/bin/sh
: > %q
case "$1" in
  l)
    printf 'Path = rescued.txt\nFolder = -\nSize = 3\nEncrypted = -\n\n'
    ;;
  x)
    printf 'abc'
    ;;
  *)
    exit 1
    ;;
esac
`, marker)
	check(t, os.WriteFile(fake7z, []byte(script), 0700))

	origFind := findSevenZip
	findSevenZip = func() (string, error) { return fake7z, nil }
	t.Cleanup(func() { findSevenZip = origFind })

	buildTar := func(gzipped bool) []byte {
		var buf bytes.Buffer
		var out io.Writer = &buf
		var gz *gzip.Writer
		if gzipped {
			gz = gzip.NewWriter(&buf)
			out = gz
		}
		tw := tar.NewWriter(out)
		check(t, tw.WriteHeader(&tar.Header{Name: "dir/hello", Typeflag: tar.TypeReg, Mode: 0600, Size: 3}))
		_, err := tw.Write([]byte("abc"))
		check(t, err)
		check(t, tw.Close())
		if gz != nil {
			check(t, gz.Close())
		}
		return buf.Bytes()
	}

	t.Run("corrupt tar and gzip never fall back to 7z", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{
				name: "bad.tgz",
				data: func() []byte {
					d := buildTar(true)
					d[len(d)-1] ^= 1
					return d
				}(),
			},
			{
				name: "bad.tar.gz",
				data: func() []byte {
					d := buildTar(true)
					d[len(d)-1] ^= 1
					return d
				}(),
			},
			{
				name: "corrupt.tar",
				data: func() []byte {
					d := buildTar(false)
					d[0] ^= 1
					return d
				}(),
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_ = os.Remove(marker)
				r := fixture(t)
				check(t, r.WriteFile(tc.name, tc.data, 0600))
				p := []string{tc.name}
				if entries, err := Archive(t.Context(), r, p); !errors.Is(err, ErrCorruptArchive) {
					t.Fatalf("Archive(%s) = (%+v, %v), want ErrCorruptArchive", tc.name, entries, err)
				}
				if err := Extract(t.Context(), r, p, []string{"out"}); !errors.Is(err, ErrCorruptArchive) {
					t.Fatalf("Extract(%s) = %v, want ErrCorruptArchive", tc.name, err)
				}
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("7z fallback was invoked for %s", tc.name)
				}
			})
		}
	})

	t.Run("zip still falls back to 7z when native reader rejects it", func(t *testing.T) {
		_ = os.Remove(marker)
		r := fixture(t)
		check(t, r.WriteFile("quirky.zip", []byte("not-a-standard-zip-header"), 0600))
		p := []string{"quirky.zip"}
		entries, err := Archive(t.Context(), r, p)
		check(t, err)
		if len(entries) != 1 || entries[0].Name != "rescued.txt" || entries[0].Size != 3 {
			t.Fatalf("unexpected fallback entries: %+v", entries)
		}
		check(t, Extract(t.Context(), r, p, []string{"out"}))
		got, err := r.ReadFile("out/rescued.txt")
		check(t, err)
		if string(got) != "abc" {
			t.Fatalf("extracted fallback content = %q", got)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("expected 7z fallback to be invoked for .zip: %v", err)
		}
	})
}
