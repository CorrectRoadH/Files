package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestMediaViewValidation(t *testing.T) {
	validPNG := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	validJPEG := "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQH/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q=="
	validWebP := "data:image/webp;base64,UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA="
	validGIF := "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"

	// Valid single image via data URL
	if err := validateView(&sdk.View{
		Kind: "media",
		Media: &sdk.MediaView{
			Title:    "Artwork.psd",
			Subtitle: "1920 × 1080",
			Kind:     "image",
			Mode:     "single",
			Src:      validPNG,
			Caption:  "Composite preview",
			Metadata: []sdk.MetaField{{Label: "Format", Value: "PSD", Tags: []sdk.Tag{{Text: "RGB", Tone: "accent"}}}},
			Actions:  []sdk.ActionItem{{Label: "Refresh", Value: "refresh", Primary: true}},
			Toast:    &sdk.Toast{Title: "Loaded", Tone: "success"},
		},
	}); err != nil {
		t.Fatalf("expected valid image media view, got %v", err)
	}

	// Valid comic with slides
	if err := validateView(&sdk.View{
		Kind: "media",
		Media: &sdk.MediaView{
			Title:   "Issue 01",
			Kind:    "comic",
			Mode:    "scroll",
			Current: 0,
			Total:   3,
			Slides: []sdk.MediaSlide{
				{Title: "Page 1", DataURL: validJPEG, Width: 800, Height: 1200},
				{Title: "Page 2", DataURL: validWebP, Width: 800, Height: 1200},
				{Title: "Page 3", DataURL: validGIF, Width: 800, Height: 1200},
			},
		},
	}); err != nil {
		t.Fatalf("expected valid comic media view, got %v", err)
	}

	// Valid same-origin /api/media/ URL
	if err := validateView(&sdk.View{
		Kind: "media",
		Media: &sdk.MediaView{
			Kind: "video",
			Src:  "/api/media/stream?path=%5B%22demo.mp4%22%5D",
		},
	}); err != nil {
		t.Fatalf("expected valid /api/media/ url, got %v", err)
	}

	// New icon names allowed in list/grid views
	for _, icon := range []string{"image", "film", "layers", "palette", "book-open"} {
		if err := validateView(&sdk.View{
			Kind: "list",
			List: &sdk.ListView{
				Items: []sdk.ListItem{{Title: "Item", Icon: icon}},
			},
		}); err != nil {
			t.Fatalf("expected icon %q to be valid, got %v", icon, err)
		}
	}

	// Reject unsafe URLs in Src and Slides
	unsafeURLs := []string{
		"data:image/svg+xml;base64,PHN2Zy8+",
		"data:image/svg+xml,<svg/>",
		"data:text/html;base64,PHNjcmlwdD4=",
		"data:image/png;base64,",
		"http://example.com/a.png",
		"https://example.com/a.png",
		"//example.com/a.png",
		"javascript:alert(1)",
		"/api/media/../secret",
		"/api/media/stream?x=1\nEvil: 1",
		"/api/media/stream?x=1 with space",
		"/other/path.png",
	}
	for _, bad := range unsafeURLs {
		if err := validateView(&sdk.View{
			Kind:  "media",
			Media: &sdk.MediaView{Kind: "image", Src: bad},
		}); err == nil {
			t.Fatalf("expected unsafe src %q to be rejected", bad)
		}
		if err := validateView(&sdk.View{
			Kind: "media",
			Media: &sdk.MediaView{
				Kind:   "comic",
				Slides: []sdk.MediaSlide{{Title: "bad", DataURL: bad}},
			},
		}); err == nil {
			t.Fatalf("expected unsafe slide dataUrl %q to be rejected", bad)
		}
	}

	// Reject missing both Src and Slides
	if err := validateView(&sdk.View{
		Kind:  "media",
		Media: &sdk.MediaView{Kind: "image", Title: "empty"},
	}); err == nil {
		t.Fatal("expected empty media view without src or slides to be rejected")
	}

	// Reject invalid kind, mode, negative counts, too many slides, too many actions
	invalidCases := []*sdk.MediaView{
		nil,
		{Kind: "iframe", Src: validPNG},
		{Kind: "image", Mode: "grid", Src: validPNG},
		{Kind: "comic", Current: -1, Src: validPNG},
		{Kind: "comic", Total: -1, Src: validPNG},
		{Kind: "comic", Slides: []sdk.MediaSlide{{DataURL: validPNG, Width: -1}}},
		{Kind: "comic", Slides: make([]sdk.MediaSlide, 65)},
		{Kind: "image", Src: validPNG, Actions: make([]sdk.ActionItem, 17)},
	}
	for i, mv := range invalidCases {
		if err := validateView(&sdk.View{Kind: "media", Media: mv}); err == nil {
			t.Fatalf("case %d: expected invalid media view to be rejected", i)
		}
	}
}

func TestThumbnailDataURLValidation(t *testing.T) {
	valid := []string{
		"data:image/png;base64,iVBORw0KGgo=",
		"data:image/jpeg;base64,/9j/4AAQ",
		"data:image/webp;base64,UklGRh4=",
	}
	for _, s := range valid {
		if !ValidateThumbnailDataURL(s) {
			t.Fatalf("expected valid thumbnail data URL %q", s)
		}
	}
	invalid := []string{
		"",
		"data:image/png;base64,",
		"data:image/gif;base64,R0lGODlh",
		"data:image/svg+xml;base64,PHN2Zy8+",
		"http://example.com/thumb.png",
		"javascript:alert(1)",
		"/api/media/thumbnail?x=1",
		"data:image/png;base64," + strings.Repeat("A", 3<<20),
	}
	for _, s := range invalid {
		if ValidateThumbnailDataURL(s) {
			t.Fatalf("expected invalid thumbnail data URL %q to be rejected", s[:min(len(s), 48)])
		}
	}
}

func TestManifestThumbnailsAndFileTypesValidation(t *testing.T) {
	basePkg := func() Package {
		return Package{
			API:    sdk.Protocol,
			File:   "apps/demo.js",
			SHA256: Digest("export function onThumbnail() { return null; }"),
			Manifest: sdk.Manifest{
				ID:          "comic_reader",
				Name:        "Comic Reader",
				Version:     "1.0.0",
				Description: "Reads CBZ/CBR",
				Permissions: []string{"files.read"},
				Thumbnails:  []string{"cbz", "cbr"},
				FileTypes: []sdk.FileTypeBadge{
					{Extensions: []string{"cbz", "cbr"}, Label: "COMIC", Tone: "orange"},
					{Extensions: []string{"psd", "psb"}, Label: "PSD", Tone: "blue"},
				},
			},
		}
	}

	if !basePkg().valid() {
		t.Fatal("expected valid manifest with thumbnails and fileTypes")
	}

	// All allowed tones should pass
	for _, tone := range []string{"blue", "indigo", "purple", "orange", "amber", "green", "teal", "red", "pink", "slate"} {
		p := basePkg()
		p.FileTypes = []sdk.FileTypeBadge{{Extensions: []string{"cbz"}, Label: "CBZ", Tone: tone}}
		if !p.valid() {
			t.Fatalf("expected tone %q to be valid", tone)
		}
	}

	// Invalid thumbnails: too many (>32) or bad segment
	p := basePkg()
	p.Thumbnails = make([]string, 33)
	for i := range p.Thumbnails {
		p.Thumbnails[i] = "cbz"
	}
	if p.valid() {
		t.Fatal("expected >32 thumbnails to be rejected")
	}
	for _, badExt := range []string{"", "..", "a/b", "cbz\n"} {
		p := basePkg()
		p.Thumbnails = []string{badExt}
		if p.valid() {
			t.Fatalf("expected invalid thumbnail ext %q to be rejected", badExt)
		}
	}

	// Invalid fileTypes: too many (>16), bad extensions, bad label, bad tone
	p = basePkg()
	p.FileTypes = make([]sdk.FileTypeBadge, 17)
	for i := range p.FileTypes {
		p.FileTypes[i] = sdk.FileTypeBadge{Extensions: []string{"cbz"}, Label: "CBZ", Tone: "blue"}
	}
	if p.valid() {
		t.Fatal("expected >16 fileTypes to be rejected")
	}

	badBadges := []sdk.FileTypeBadge{
		{Extensions: nil, Label: "CBZ", Tone: "blue"},
		{Extensions: make([]string, 17), Label: "CBZ", Tone: "blue"},
		{Extensions: []string{"../cbz"}, Label: "CBZ", Tone: "blue"},
		{Extensions: []string{"cbz"}, Label: "", Tone: "blue"},
		{Extensions: []string{"cbz"}, Label: "   ", Tone: "blue"},
		{Extensions: []string{"cbz"}, Label: "TOOLONG", Tone: "blue"},
		{Extensions: []string{"cbz"}, Label: "A\tB", Tone: "blue"},
		{Extensions: []string{"cbz"}, Label: "CBZ", Tone: "neon"},
	}
	for i := range badBadges[1].Extensions {
		badBadges[1].Extensions[i] = "cbz"
	}
	for i, badge := range badBadges {
		p := basePkg()
		p.FileTypes = []sdk.FileTypeBadge{badge}
		if p.valid() {
			t.Fatalf("case %d: expected invalid fileType badge %+v to be rejected", i, badge)
		}
	}
}

func TestRuntimeMediaAndOnThumbnailHook(t *testing.T) {
	// 1. Declaring thumbnails requires onThumbnail export at compile time.
	missingCode := `export function onOpen(ctx) { return ctx.ui.message('hi'); }`
	missingPkg := Package{
		API:    sdk.Protocol,
		File:   "apps/thumb.js",
		SHA256: Digest(missingCode),
		Manifest: sdk.Manifest{
			ID:          "thumb_missing",
			Name:        "Thumb Missing",
			Version:     "1.0.0",
			Permissions: []string{"files.read"},
			Preview:     []string{"cbz"},
			Thumbnails:  []string{"cbz"},
		},
	}
	if _, err := compile(t.Context(), missingPkg, missingCode); !errors.Is(err, ErrMissing) {
		t.Fatalf("expected ErrMissing when onThumbnail is absent, got %v", err)
	}

	// 2. Valid plugin with onThumbnail, onOpen -> ui.media, files.comic & files.adobe.
	code := `
export function onThumbnail(ctx) {
  const page = ctx.files.comic(0, 'page', 0, 384);
  return { thumbnail: page.dataUrl };
}
export function onOpen(ctx) {
  const info = ctx.files.comic(0, 'info');
  const page = ctx.files.comic(0, 'page', 0, 1600);
  const adobe = ctx.files.adobe(0, 'info');
  return ctx.ui.media({
    title: ctx.target.name,
    kind: 'comic',
    mode: 'single',
    current: 0,
    total: info.pages,
    slides: [{ title: 'Page 1', dataUrl: page.dataUrl, width: page.width, height: page.height }],
    metadata: [{ label: 'Format', value: adobe.format }]
  });
}
`
	pkg := Package{
		API:    sdk.Protocol,
		File:   "apps/comic.js",
		SHA256: Digest(code),
		Manifest: sdk.Manifest{
			ID:          "comic_demo",
			Name:        "Comic Demo",
			Version:     "1.0.0",
			Permissions: []string{"files.read"},
			Preview:     []string{"cbz"},
			Thumbnails:  []string{"cbz"},
		},
	}
	prog, err := compile(t.Context(), pkg, code)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}

	// Test large (>1 MiB) media payload passes the raised 12 MiB decode/return cap.
	bigPNG := "data:image/png;base64," + strings.Repeat("AAAA", 400000) // ~1.6 MB
	bridge := func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "files.comic":
			var op string
			_ = json.Unmarshal(args[1], &op)
			if op == "info" {
				return map[string]any{"pages": 5, "format": "cbz"}, nil
			}
			return map[string]any{"dataUrl": bigPNG, "width": 1200, "height": 1800}, nil
		case "files.adobe":
			return map[string]any{"format": "PSD"}, nil
		default:
			t.Fatalf("unexpected bridge method: %s", method)
			return nil, nil
		}
	}

	req := sdk.Request{
		Hook:  "onThumbnail",
		Items: []sdk.Item{{Entry: Entry{Name: "vol1.cbz"}, Ext: "cbz"}},
	}
	res, err := prog.Call(t.Context(), req, bridge)
	if err != nil || res.Thumbnail != bigPNG {
		t.Fatalf("onThumbnail failed: res=%d bytes err=%v", len(res.Thumbnail), err)
	}

	req.Hook = "onOpen"
	res, err = prog.Call(t.Context(), req, bridge)
	if err != nil || res.View == nil || res.View.Kind != "media" || res.View.Media == nil || len(res.View.Media.Slides) != 1 || res.View.Media.Total != 5 {
		t.Fatalf("onOpen ui.media failed: res=%+v err=%v", res, err)
	}

	// 3. Reject unsafe thumbnail returned by onThumbnail (svg+xml).
	badThumbCode := `export function onThumbnail() { return { thumbnail: 'data:image/svg+xml;base64,PHN2Zy8+' }; }`
	badThumbPkg := Package{
		API:    sdk.Protocol,
		File:   "apps/bad.js",
		SHA256: Digest(badThumbCode),
		Manifest: sdk.Manifest{
			ID:          "bad_thumb",
			Name:        "Bad Thumb",
			Version:     "1.0.0",
			Permissions: []string{},
			Thumbnails:  []string{"cbz"},
		},
	}
	badProg, err := compile(t.Context(), badThumbPkg, badThumbCode)
	if err != nil {
		t.Fatalf("compile bad_thumb failed: %v", err)
	}
	if _, err := badProg.Call(t.Context(), sdk.Request{Hook: "onThumbnail"}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for svg thumbnail, got %v", err)
	}

	// 4. files.comic and files.adobe require files.read permission.
	noPermCode := `export function onThumbnail(ctx) { ctx.files.comic(0, 'info'); return null; }`
	noPermPkg := Package{
		API:    sdk.Protocol,
		File:   "apps/noperm.js",
		SHA256: Digest(noPermCode),
		Manifest: sdk.Manifest{
			ID:          "no_perm",
			Name:        "No Perm",
			Version:     "1.0.0",
			Permissions: []string{},
			Thumbnails:  []string{"cbz"},
		},
	}
	noPermProg, err := compile(t.Context(), noPermPkg, noPermCode)
	if err != nil {
		t.Fatalf("compile no_perm failed: %v", err)
	}
	if _, err := noPermProg.Call(t.Context(), sdk.Request{Hook: "onThumbnail"}, bridge); !errors.Is(err, ErrDenied) {
		t.Fatalf("expected ErrDenied without files.read, got %v", err)
	}
}

func TestManagerThumbnailPluginLookup(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	code := `export function onThumbnail() { return { thumbnail: 'data:image/png;base64,iVBORw0KGgo=' }; }`
	pkg := Package{
		API:    sdk.Protocol,
		File:   "apps/comic.js",
		SHA256: Digest(code),
		Manifest: sdk.Manifest{
			ID:          "comic_thumb",
			Name:        "Comic Thumb",
			Version:     "1.0.0",
			Description: "Thumbnails for comics",
			Permissions: []string{"files.read"},
			Thumbnails:  []string{"cbz", "cbr"},
			FileTypes:   []sdk.FileTypeBadge{{Extensions: []string{"cbz"}, Label: "CBZ", Tone: "orange"}},
		},
	}
	catalogJSON, _ := json.Marshal(map[string]any{"schema": 1, "plugins": []Package{pkg}})
	m.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		body := string(catalogJSON)
		if strings.HasSuffix(r.URL.Path, "/apps/comic.js") {
			body = code
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	cat, err := m.Catalog(ctx, "a", Official, "", true)
	if err != nil || len(cat.Packages) != 1 {
		t.Fatalf("catalog failed: %+v %v", cat, err)
	}
	ch := Change{ID: pkg.ID, Source: Official, Revision: cat.Packages[0].Revision}
	if err := m.Install(ctx, "a", ch); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	app, ok, err := m.ThumbnailPlugin(ctx, "a", "CBZ")
	if err != nil || !ok || app.ID != "comic_thumb" {
		t.Fatalf("expected comic_thumb for CBZ, got %+v ok=%v err=%v", app, ok, err)
	}
	if _, ok, err := m.ThumbnailPlugin(ctx, "b", "cbz"); err != nil || ok {
		t.Fatalf("unexpected cross-user match: ok=%v err=%v", ok, err)
	}
	if err := m.Change(ctx, "a", "enable", Change{ID: pkg.ID, Revision: ch.Revision, Enabled: false}); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if _, ok, err := m.ThumbnailPlugin(ctx, "a", "cbz"); err != nil || ok {
		t.Fatalf("disabled plugin should not match: ok=%v err=%v", ok, err)
	}
}
