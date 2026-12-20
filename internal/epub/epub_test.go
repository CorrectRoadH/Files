package epub

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func buildEPUBFile(t *testing.T, entries map[string][]byte, flags map[string]uint16) (*os.File, int64) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		h := &zip.FileHeader{Name: name}
		if f, ok := flags[name]; ok {
			h.Flags = f
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "test-*.epub")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err := f.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	return f, int64(buf.Len())
}

const stdContainer = `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`

func TestReadBookCoverVariants(t *testing.T) {
	want := []byte("fake-cover-image-bytes")

	cases := []struct {
		name string
		opf  string
	}{
		{
			name: "epub3-cover-image",
			opf:  `<package version="3.0"><manifest><item id="c1" href="img/front.png" media-type="image/png" properties="cover-image"/></manifest></package>`,
		},
		{
			name: "epub2-meta-cover",
			opf:  `<package version="2.0"><metadata><meta name="cover" content="cov-id"/></metadata><manifest><item id="cov-id" href="img/front.png" media-type="image/jpeg"/></manifest></package>`,
		},
		{
			name: "fallback-cover-href",
			opf:  `<package version="2.0"><manifest><item id="x" href="img/cover.png" media-type="image/png"/></manifest></package>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			imgPath := "OEBPS/img/front.png"
			if tc.name == "fallback-cover-href" {
				imgPath = "OEBPS/img/cover.png"
			}
			f, _ := buildEPUBFile(t, map[string][]byte{
				"META-INF/container.xml": []byte(stdContainer),
				"OEBPS/content.opf":      []byte(tc.opf),
				imgPath:                  want,
			}, nil)
			got, err := ReadBookCover(t.Context(), f)
			if err != nil {
				t.Fatalf("ReadBookCover failed: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("cover mismatch: got %q want %q", got, want)
			}
		})
	}
}

func TestReadChapterTextStripsActiveContent(t *testing.T) {
	opf := `<?xml version="1.0"?>
<package version="3.0">
  <metadata><title>Test Book</title></metadata>
  <manifest>
    <item id="ch1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/>
    <item id="ch2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="ch1"/>
    <itemref idref="ch2"/>
  </spine>
</package>`
	ch1 := `<html><head><title>Hidden Head</title><style>body { color: red; }</style></head><body><h1>Chapter One</h1><script>alert('xss')</script><p>Hello &amp; welcome.</p><p>Second paragraph.</p></body></html>`
	ch2 := `<html><body><div>End of book.</div></body></html>`

	f, size := buildEPUBFile(t, map[string][]byte{
		"META-INF/container.xml": []byte(stdContainer),
		"OEBPS/content.opf":      []byte(opf),
		"OEBPS/text/ch1.xhtml":   []byte(ch1),
		"OEBPS/text/ch2.xhtml":   []byte(ch2),
	}, nil)

	got, err := ReadChapterText(t.Context(), f, size, 0)
	if err != nil {
		t.Fatalf("chapter 0 failed: %v", err)
	}
	if got.BookTitle != "Test Book" || got.Index != 0 || got.Total != 2 {
		t.Fatalf("unexpected chapter metadata: %+v", got)
	}
	if strings.Contains(got.Text, "Hidden Head") || strings.Contains(got.Text, "color: red") || strings.Contains(got.Text, "alert") {
		t.Fatalf("active/head content leaked into plain text: %q", got.Text)
	}
	if !strings.Contains(got.Text, "Chapter One") || !strings.Contains(got.Text, "Hello & welcome.") || !strings.Contains(got.Text, "Second paragraph.") {
		t.Fatalf("missing expected chapter text: %q", got.Text)
	}

	got2, err := ReadChapterText(t.Context(), f, size, 1)
	if err != nil || got2.Text != "End of book." || got2.Index != 1 {
		t.Fatalf("chapter 1 unexpected: %+v err=%v", got2, err)
	}

	if _, err := ReadChapterText(t.Context(), f, size, -1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for negative chapter, got %v", err)
	}
	if _, err := ReadChapterText(t.Context(), f, size, 2); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for out-of-range chapter, got %v", err)
	}
}

func TestEPUBSecurityGuards(t *testing.T) {
	t.Run("path-traversal-in-container", func(t *testing.T) {
		f, size := buildEPUBFile(t, map[string][]byte{
			"META-INF/container.xml": []byte(`<container><rootfiles><rootfile full-path="../evil.opf"/></rootfiles></container>`),
		}, nil)
		if _, err := ReadBookCover(t.Context(), f); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
		if _, err := ReadChapterText(t.Context(), f, size, 0); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
	})

	t.Run("path-traversal-in-manifest", func(t *testing.T) {
		opf := `<package><manifest><item id="c" href="../../etc/passwd" media-type="image/png" properties="cover-image"/><item id="ch" href="https://evil.example/a.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="ch"/></spine></package>`
		f, size := buildEPUBFile(t, map[string][]byte{
			"META-INF/container.xml": []byte(stdContainer),
			"OEBPS/content.opf":      []byte(opf),
		}, nil)
		if _, err := ReadBookCover(t.Context(), f); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected cover traversal rejection, got %v", err)
		}
		if _, err := ReadChapterText(t.Context(), f, size, 0); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected external URL rejection, got %v", err)
		}
	})

	t.Run("encrypted-entry-rejected", func(t *testing.T) {
		opf := `<package><manifest><item id="c" href="cover.png" media-type="image/png" properties="cover-image"/></manifest></package>`
		f, _ := buildEPUBFile(t, map[string][]byte{
			"META-INF/container.xml": []byte(stdContainer),
			"OEBPS/content.opf":      []byte(opf),
			"OEBPS/cover.png":        []byte("secret"),
		}, map[string]uint16{"OEBPS/cover.png": 1})
		if _, err := ReadBookCover(t.Context(), f); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected encrypted cover rejection, got %v", err)
		}
	})

	t.Run("context-canceled", func(t *testing.T) {
		f, size := buildEPUBFile(t, map[string][]byte{
			"META-INF/container.xml": []byte(stdContainer),
		}, nil)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := ReadBookCover(ctx, f); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if _, err := ReadChapterText(ctx, f, size, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}
