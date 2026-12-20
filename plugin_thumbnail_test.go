package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestCBZ(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range []struct {
		name string
		col  color.RGBA
	}{
		{"page_2.png", color.RGBA{0, 200, 0, 255}},
		{"page_1.png", color.RGBA{220, 40, 40, 255}},
	} {
		w, err := zw.Create(p.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(makeTestPNG(t, 20, 30, p.col)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestPSD(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("8BPS")
	_ = binary.Write(&buf, binary.BigEndian, uint16(1))
	buf.Write(make([]byte, 6))
	_ = binary.Write(&buf, binary.BigEndian, uint16(3))
	_ = binary.Write(&buf, binary.BigEndian, uint32(h))
	_ = binary.Write(&buf, binary.BigEndian, uint32(w))
	_ = binary.Write(&buf, binary.BigEndian, uint16(8))
	_ = binary.Write(&buf, binary.BigEndian, uint16(3)) // RGB
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // Color Mode Data
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // Image Resources
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // Layer & Mask
	_ = binary.Write(&buf, binary.BigEndian, uint16(0)) // Image Data: Raw RGB
	for ch := 0; ch < 3; ch++ {
		val := byte(40 + ch*70)
		buf.Write(bytes.Repeat([]byte{val}, w*h))
	}
	return buf.Bytes()
}

func TestPluginThumbnailsAndMediaPreviewEndToEnd(t *testing.T) {
	t.Setenv("FILES_CACHE_DIR", t.TempDir())

	db, _ := newTestDB(t)
	l := testLocal(t)
	dir := l.root.Name()
	if err := os.WriteFile(filepath.Join(dir, "manga.cbz"), makeTestCBZ(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "art.psd"), makeTestPSD(t, 16, 12), 0o600); err != nil {
		t.Fatal(err)
	}

	comicRev := seedPlugin(t, db, "comic")
	adobeRev := seedPlugin(t, db, "adobe")

	app := testServer(t, db, l)
	h := sessionHandler(t, app)
	cookie := &http.Cookie{Name: "files_session", Value: "test"}

	// 1. Verify /api/session exposes thumbnails and fileTypes on installed apps.
	sessBody := api(t, h, "session", object{}, 200)
	var sess struct {
		Apps []struct {
			ID         string   `json:"id"`
			Thumbnails []string `json:"thumbnails"`
			FileTypes  []struct {
				Label string `json:"label"`
			} `json:"fileTypes"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(sessBody, &sess); err != nil {
		t.Fatal(err)
	}
	foundComic, foundAdobe := false, false
	for _, a := range sess.Apps {
		if a.ID == "comic" && len(a.Thumbnails) == 3 && len(a.FileTypes) == 3 {
			foundComic = true
		}
		if a.ID == "adobe" && len(a.Thumbnails) == 4 && len(a.FileTypes) == 3 {
			foundAdobe = true
		}
	}
	if !foundComic || !foundAdobe {
		t.Fatalf("expected comic & adobe thumbnails/fileTypes in /api/session, got %+v", sess.Apps)
	}

	// 2. Verify /api/media/thumbnail routes .cbz and .psd through plugin onThumbnail + caches + returns ETag.
	for _, filename := range []string{"manga.cbz", "art.psd"} {
		q := url.Values{"path": {`["` + filename + `"]`}}.Encode()
		req := httptest.NewRequest("GET", "/api/media/thumbnail?"+q, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("thumbnail %s failed: %d %s", filename, rec.Code, rec.Body.String())
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/") || rec.Body.Len() < 32 {
			t.Fatalf("unexpected thumbnail response for %s: ct=%q len=%d", filename, rec.Header().Get("Content-Type"), rec.Body.Len())
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("missing ETag for %s thumbnail", filename)
		}
		// Second request with If-None-Match hits 304.
		req304 := httptest.NewRequest("GET", "/api/media/thumbnail?"+q, nil)
		req304.AddCookie(cookie)
		req304.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		h.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("expected 304 for %s, got %d", filename, rec304.Code)
		}
	}

	// 3. Verify /api/plugins/invoke onOpen for comic and adobe returns ui.media views!
	listBody := api(t, h, "providers/local/list", object{"path": []string{}}, 200)
	var listed []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(listBody, &listed); err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{}
	for _, e := range listed {
		versions[e.Name] = e.Version
	}

	for _, tc := range []struct {
		id, rev, file, wantKind string
	}{
		{"comic", comicRev, "manga.cbz", "comic"},
		{"adobe", adobeRev, "art.psd", "image"},
	} {
		body := api(t, h, "plugins/invoke", object{
			"plugin":    tc.id,
			"revision":  tc.rev,
			"hook":      "onOpen",
			"directory": []string{},
			"paths":     [][]string{{tc.file}},
			"versions":  []string{versions[tc.file]},
		}, 200)
		var out struct {
			Result struct {
				View struct {
					Kind  string `json:"kind"`
					Media struct {
						Kind string `json:"kind"`
						Src  string `json:"src"`
					} `json:"media"`
				} `json:"view"`
			} `json:"result"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		if out.Result.View.Kind != "media" || out.Result.View.Media.Kind != tc.wantKind || !strings.HasPrefix(out.Result.View.Media.Src, "data:image/") {
			t.Fatalf("unexpected %s onOpen result: %s", tc.id, string(body))
		}
	}
}
