package plugins

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func loadCatalogPackage(t *testing.T, id string) (*Program, Package) {
	t.Helper()
	list, err := parse([]byte(read(t, "catalog.json")))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		if p.ID == id {
			prog, err := compile(t.Context(), p, read(t, p.File))
			if err != nil {
				t.Fatalf("compile %s: %v", id, err)
			}
			return prog, p
		}
	}
	t.Fatalf("package %s not found in catalog.json", id)
	return nil, Package{}
}

func TestChecksumPlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "checksum")
	ctx := t.Context()

	// Single small file: matches=true, background=false.
	small := []sdk.Item{{Entry: Entry{Name: "a.bin", Size: 1024}, Path: []string{"docs", "a.bin"}}}
	r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: small}, nil)
	if err != nil || !r.Matched {
		t.Fatalf("matches small: %+v %v", r, err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: small}, nil)
	if err != nil || r.Background {
		t.Fatalf("small file should not background: %+v %v", r, err)
	}

	// Single large (>8 MiB) file or multiple files: background=true.
	large := []sdk.Item{{Entry: Entry{Name: "big.iso", Size: 9 << 20}, Path: []string{"big.iso"}}}
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: large}, nil)
	if err != nil || !r.Background {
		t.Fatalf("large file should background: %+v %v", r, err)
	}
	multi := []sdk.Item{
		{Entry: Entry{Name: "a.txt", Size: 12}, Path: []string{"dir", "a.txt"}},
		{Entry: Entry{Name: "b.txt", Size: 24}, Path: []string{"dir", "b.txt"}},
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: multi}, nil)
	if err != nil || !r.Background {
		t.Fatalf("multiple files should background: %+v %v", r, err)
	}

	// Directory rejected by matches.
	r, err = prog.Call(ctx, sdk.Request{Hook: "matches", Items: []sdk.Item{{Entry: Entry{Name: "dir", Directory: true}}}}, nil)
	if err != nil || r.Matched {
		t.Fatalf("directory should not match: %+v %v", r, err)
	}

	// Run reports progress via jobs.report and returns structured list + detail + copy action.
	var reported []int
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "hash", Items: multi}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "jobs.report":
			var pct int
			_ = json.Unmarshal(args[0], &pct)
			reported = append(reported, pct)
			return nil, nil
		case "files.hash":
			var idx int
			_ = json.Unmarshal(args[0], &idx)
			if idx == 0 {
				return "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111", nil
			}
			return "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222", nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 2 {
		t.Fatalf("checksum run: %+v %v", r, err)
	}
	if len(reported) < 3 || reported[len(reported)-1] != 100 {
		t.Fatalf("expected jobs.report progress ending at 100, got %v", reported)
	}
	first := r.View.List.Items[0]
	if first.Title != "a.txt" || !strings.HasPrefix(first.Subtitle, "aaaa1111") || first.Action == nil || first.Action.Copy != first.Subtitle || first.Detail == nil || !first.Detail.Code {
		t.Fatalf("unexpected checksum list item: %+v", first)
	}
	if len(r.View.List.Actions) != 1 || !strings.Contains(r.View.List.Actions[0].Copy, "a.txt") || !strings.Contains(r.View.List.Actions[0].Copy, "b.txt") {
		t.Fatalf("expected copy-all action: %+v", r.View.List.Actions)
	}
}

func TestDuplicatesPlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "duplicates")
	ctx := t.Context()
	items := []sdk.Item{
		{Entry: Entry{Name: "a.bin", Size: 100}, Path: []string{"a.bin"}},
		{Entry: Entry{Name: "b.bin", Size: 100}, Path: []string{"b.bin"}},
		{Entry: Entry{Name: "unique.bin", Size: 200}, Path: []string{"unique.bin"}},
	}
	r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: items}, nil)
	if err != nil || !r.Matched {
		t.Fatalf("matches: %+v %v", r, err)
	}
	// Small set (<=6 files, <=8 MiB): background=false; >8 MiB: background=true.
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: items}, nil)
	if err != nil || r.Background {
		t.Fatalf("small set should not background: %+v %v", r, err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: []sdk.Item{
		{Entry: Entry{Name: "x.bin", Size: 5 << 20}},
		{Entry: Entry{Name: "y.bin", Size: 5 << 20}},
	}}, nil)
	if err != nil || !r.Background {
		t.Fatalf(">8 MiB set should background: %+v %v", r, err)
	}

	hashed := 0
	var reported []int
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "scan", Items: items}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "jobs.report":
			var pct int
			_ = json.Unmarshal(args[0], &pct)
			reported = append(reported, pct)
			return nil, nil
		case "files.hash":
			hashed++
			var idx int
			_ = json.Unmarshal(args[0], &idx)
			if idx == 0 || idx == 1 {
				return "deadbeef000011112222333344445555", nil
			}
			t.Fatalf("unexpected hash of unique-size file idx=%d", idx)
		}
		return nil, nil
	})
	if err != nil || hashed != 2 || r.View == nil || r.View.Kind != "list" || len(r.View.List.Sections) != 1 || len(r.View.List.Sections[0].Items) != 2 {
		t.Fatalf("duplicates run: hashed=%d res=%+v err=%v", hashed, r, err)
	}
	if len(reported) < 3 || reported[len(reported)-1] != 100 {
		t.Fatalf("expected jobs.report progress ending at 100, got %v", reported)
	}
	if !strings.Contains(r.View.List.Title, "1 组") || r.View.List.Sections[0].Items[0].Detail == nil {
		t.Fatalf("unexpected duplicates list view: %+v", r.View.List)
	}

	// No duplicates found -> structured empty state + success toast.
	noDup := []sdk.Item{
		{Entry: Entry{Name: "one.bin", Size: 100}},
		{Entry: Entry{Name: "two.bin", Size: 200}},
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "scan", Items: noDup}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "jobs.report" {
			return nil, nil
		}
		t.Fatalf("unexpected call %s when sizes are distinct", method)
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "list" || r.View.List.Empty == nil || len(r.View.List.Items) != 0 || len(r.View.List.Sections) != 0 || r.Toast == nil || r.Toast.Tone != "success" {
		t.Fatalf("duplicates empty state: %+v %v", r, err)
	}
}

func TestSelectionSizePlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "selection-size")
	ctx := t.Context()

	items := []sdk.Item{
		{Entry: Entry{Name: "photos", Directory: true}},
		{Entry: Entry{Name: "readme.md", Size: 500}},
	}
	r, err := prog.Call(ctx, sdk.Request{Hook: "background", Items: items}, nil)
	if err != nil || !r.Background {
		t.Fatalf("directory selection should background: %+v %v", r, err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "background", Items: items[1:]}, nil)
	if err != nil || r.Background {
		t.Fatalf("files-only selection should not background: %+v %v", r, err)
	}

	var reported []int
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "size", Items: items}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "jobs.report":
			var pct int
			_ = json.Unmarshal(args[0], &pct)
			reported = append(reported, pct)
			return nil, nil
		case "files.stat":
			return map[string]any{"size": 1500, "files": 3, "folders": 2, "modified": "2026-12-19T00:00:00Z"}, nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "grid" || len(r.View.Grid.Items) != 4 {
		t.Fatalf("selection-size grid: %+v %v", r, err)
	}
	if len(reported) < 3 || reported[len(reported)-1] != 100 {
		t.Fatalf("expected jobs.report progress, got %v", reported)
	}
	if r.View.Grid.Items[1].Value != "4" || r.View.Grid.Items[2].Value != "3" || r.View.Grid.Items[3].Subtitle != "photos" || r.View.Grid.Items[3].Progress == nil || *r.View.Grid.Items[3].Progress != 75.0 {
		t.Fatalf("unexpected grid metrics: %+v", r.View.Grid.Items)
	}
	if len(r.View.Grid.Actions) < 2 || r.View.Grid.Actions[1].Copy != "2000" {
		t.Fatalf("expected copy total actions: %+v", r.View.Grid.Actions)
	}
}

func TestInspectorPlugin(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	prog, pkg := loadCatalogPackage(t, "inspector")
	if _, err := m.db.Exec(`INSERT INTO files_extensions VALUES('a','inspector','t','d','s',1,'r1')`); err != nil {
		t.Fatal(err)
	}
	data := m.Data("a", pkg.ID, "r1")

	// Settings validation accepts 1..80 and rejects out-of-range values.
	if _, err := prog.Call(ctx, sdk.Request{Hook: "settings", Profile: map[string]string{"limit": "25"}}, data.Call); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	for _, bad := range []string{"0", "81", "abc"} {
		if _, err := prog.Call(ctx, sdk.Request{Hook: "settings", Profile: map[string]string{"limit": bad}}, data.Call); err == nil {
			t.Fatalf("invalid limit %q was accepted", bad)
		}
	}

	// Record event and inspect page list view.
	if _, err := prog.Call(ctx, sdk.Request{Hook: "onEvent", Event: json.RawMessage(`{"type":"moved","path":["a.txt"],"destination":["sub","a.txt"]}`)}, data.Call); err != nil {
		t.Fatal(err)
	}
	r, err := prog.Call(ctx, sdk.Request{Hook: "page", Profile: map[string]string{"limit": "10"}}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 1 || !strings.Contains(r.View.List.Items[0].Title, "a.txt") || r.View.List.Items[0].Detail == nil {
		t.Fatalf("inspector page: %+v %v", r, err)
	}

	// Single item version inspection returns structured detail with metadata + copy actions.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "version",
		Items:  []sdk.Item{{Entry: Entry{Name: "doc.txt", Size: 42, Version: "v-123", Modified: 1700000000000}, Path: []string{"docs", "doc.txt"}}},
	}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "detail" || len(r.View.Detail.Metadata) < 4 || len(r.View.Detail.Actions) < 2 {
		t.Fatalf("inspector single detail: %+v %v", r, err)
	}

	// Multi-item version inspection returns structured list with details.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "version",
		Items: []sdk.Item{
			{Entry: Entry{Name: "a.txt", Size: 10, Version: "v1"}, Path: []string{"a.txt"}},
			{Entry: Entry{Name: "dir", Directory: true, Version: "v2"}, Path: []string{"dir"}},
		},
	}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 2 || r.View.List.Items[0].Detail == nil {
		t.Fatalf("inspector multi list: %+v %v", r, err)
	}

	// Clear action removes all entries and returns detail + toast.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "clear"}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "detail" || r.Toast == nil || r.Toast.Tone != "info" {
		t.Fatalf("inspector clear: %+v %v", r, err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "page"}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 0 || r.View.List.Empty == nil {
		t.Fatalf("inspector empty page after clear: %+v %v", r, err)
	}
}

func TestClipboardPlugin(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	prog, pkg := loadCatalogPackage(t, "clipboard")
	if _, err := m.db.Exec(`INSERT INTO files_extensions VALUES('a','clipboard','t','d','s',1,'r1')`); err != nil {
		t.Fatal(err)
	}
	data := m.Data("a", pkg.ID, "r1")

	// Empty history shows empty state + searchPlaceholder.
	r, err := prog.Call(ctx, sdk.Request{Hook: "run", Action: "history"}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || r.View.List.Empty == nil || r.View.List.SearchPlaceholder == "" || len(r.View.List.Items) != 0 {
		t.Fatalf("clipboard empty history: %+v %v", r, err)
	}

	// Copy name adds item and returns list + copy/remove actions + success toast.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "name",
		Items:  []sdk.Item{{Entry: Entry{Name: "report.pdf", Size: 100}, Path: []string{"work", "report.pdf"}}},
	}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 1 || r.Toast == nil || r.Toast.Tone != "success" {
		t.Fatalf("clipboard name: %+v %v", r, err)
	}
	item := r.View.List.Items[0]
	if item.Title != "report.pdf" || len(item.Actions) != 2 || item.Actions[0].Copy != "report.pdf" || !strings.HasPrefix(item.Actions[1].Value, "remove:") {
		t.Fatalf("unexpected clipboard item actions: %+v", item)
	}
	removeVal := item.Actions[1].Value

	// Copy current folder adds second entry.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "folder", Directory: []string{"work", "2026"}}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 2 || r.View.List.Items[0].Title != "/work/2026" {
		t.Fatalf("clipboard folder: %+v %v", r, err)
	}

	// Remove single item updates history with toast.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "history", Input: removeVal}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 1 || r.Toast == nil || r.Toast.Tone != "info" {
		t.Fatalf("clipboard remove: %+v %v", r, err)
	}

	// Clear removes all remaining items with toast.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "history", Input: "clear"}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 0 || r.Toast == nil || r.Toast.Tone != "info" {
		t.Fatalf("clipboard clear: %+v %v", r, err)
	}
}

func TestVeraCryptPlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "veracrypt")
	ctx := t.Context()

	hc := []sdk.Item{{Entry: Entry{Name: "secret.hc", Size: 10 << 20}, Path: []string{"vault", "secret.hc"}}}
	r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: hc}, nil)
	if err != nil || !r.Matched {
		t.Fatalf("veracrypt matches: %+v %v", r, err)
	}
	small := []sdk.Item{{Entry: Entry{Name: "small", Size: 4 << 20}, Path: []string{"small"}}}
	if r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: small}, nil); err != nil || !r.Matched {
		t.Fatalf("veracrypt should match extensionless container: %+v %v", r, err)
	}
	tiny := []sdk.Item{{Entry: Entry{Name: "test.txt", Size: 128}, Path: []string{"test.txt"}}}
	if r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: tiny}, nil); err != nil || r.Matched {
		t.Fatalf("veracrypt should not match tiny text file: %+v %v", r, err)
	}

	// Empty input -> structured 5-field inspect form (password, pim, keyfiles, hash, hidden).
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "inspect", Items: hc}, nil)
	if err != nil || r.View == nil || r.View.Kind != "form" || r.View.Form == nil || len(r.View.Form.Fields) != 5 {
		t.Fatalf("expected 5-field inspect form: %+v %v", r, err)
	}
	wantFields := []string{"password", "pim", "keyfiles", "hash", "hidden"}
	for i, id := range wantFields {
		if r.View.Form.Fields[i].ID != id {
			t.Fatalf("inspect form field %d = %q, want %q", i, r.View.Form.Fields[i].ID, id)
		}
	}

	// With form JSON (or plain password) -> vault.inspect formatted as structured detail metadata.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "inspect", Items: hc, Input: `{"password":"passphrase","pim":"2","keyfiles":"","hash":"blake2s","hidden":false}`}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "vault.inspect" {
			return "Version: 5\nCipher chain: aes\nCipher mode: xts-plain64\nPBKDF2 hash: blake2s\nPIM: 2", nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "detail" || len(r.View.Detail.Metadata) < 8 || r.Toast == nil || r.Toast.Tone != "success" {
		t.Fatalf("veracrypt inspect detail: %+v %v", r, err)
	}
	if r.View.Detail.Metadata[3].Label != "卷版本" || r.View.Detail.Metadata[3].Value != "5" {
		t.Fatalf("unexpected veracrypt metadata: %+v", r.View.Detail.Metadata)
	}
}

func TestSettingsValidation(t *testing.T) {
	manifest := sdk.Manifest{
		ID: "cfg-test",
		Fields: []sdk.Field{
			{Key: "limit", Label: "条数", Type: "number", Required: true, Default: "20"},
			{Key: "endpoint", Label: "地址", Type: "url", Required: false},
			{Key: "mode", Label: "模式", Type: "select", Options: []sdk.Choice{{Label: "A", Value: "a"}, {Label: "B", Value: "b"}}},
			{Key: "flag", Label: "开关", Type: "checkbox", Default: "false"},
			{Key: "password", Label: "口令", Type: "password", Required: true},
		},
	}

	// Valid non-provider settings save (secret not required when requireSecret=false).
	clean, err := cleanProfile(manifest, map[string]string{
		"limit":    " 42 ",
		"endpoint": "https://example.com",
		"mode":     "a",
		"flag":     "true",
	}, nil, false)
	if err != nil || clean["limit"] != "42" || clean["flag"] != "true" {
		t.Fatalf("valid profile rejected: %+v %v", clean, err)
	}

	// Rejects non-integer number, invalid url, invalid select option, invalid checkbox, password in profile, unknown field.
	badCases := []struct {
		name    string
		fields  Profile
		secrets Profile
		reqSec  bool
	}{
		{"bad-number", Profile{"limit": "12.5"}, nil, false},
		{"bad-url", Profile{"limit": "10", "endpoint": "http://evil.example"}, nil, false},
		{"bad-select", Profile{"limit": "10", "mode": "c"}, nil, false},
		{"bad-checkbox", Profile{"limit": "10", "flag": "yes"}, nil, false},
		{"password-in-profile", Profile{"limit": "10", "password": "leak"}, nil, false},
		{"unknown-field", Profile{"limit": "10", "extra": "1"}, nil, false},
		{"missing-required-secret", Profile{"limit": "10"}, nil, true},
	}
	for _, tc := range badCases {
		if _, err := cleanProfile(manifest, tc.fields, tc.secrets, tc.reqSec); err == nil {
			t.Fatalf("case %s should fail", tc.name)
		}
	}
}

func TestDiskUsagePlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "disk-usage")
	ctx := t.Context()

	// Rank selected folder + file.
	r, err := prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "rank",
		Items: []sdk.Item{
			{Entry: Entry{Name: "photos", Directory: true}},
			{Entry: Entry{Name: "notes.txt", Size: 500}},
		},
	}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "jobs.report":
			return nil, nil
		case "files.stat":
			return map[string]any{"size": 1500, "files": 3, "folders": 1, "modified": "2026-12-19T00:00:00Z"}, nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 2 || r.View.List.Items[0].Title != "photos" || r.View.List.Items[0].Action == nil || len(r.View.List.Items[0].Action.Navigate) != 1 || r.View.List.Items[0].Action.Navigate[0] != "photos" {
		t.Fatalf("rank: %+v %v", r, err)
	}

	// Directory extension breakdown.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "dir-types",
		Items:  []sdk.Item{{Entry: Entry{Name: "media", Directory: true}}},
	}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "files.list" {
			return []Entry{
				{Name: "a.mp4", Size: 800},
				{Name: "b.mp4", Size: 200},
				{Name: "cover.png", Size: 100},
				{Name: "sub", Directory: true},
			}, nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "detail" || len(r.View.Detail.Metadata) != 2 || !strings.HasPrefix(r.View.Detail.Metadata[0].Label, ".mp4") {
		t.Fatalf("dir-types: %+v %v", r, err)
	}
}

func TestTextToolsPlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "text-tools")
	ctx := t.Context()

	// CSV table preview.
	r, err := prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "structure",
		Items:  []sdk.Item{{Entry: Entry{Name: "data.csv", Size: 64}}},
	}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "files.text" {
			return "姓名,金额,备注\n\"张,三\",120,OK\n李四,80,完成\n", nil
		}
		return nil, nil
	})
	if err != nil || len(r.Columns) != 3 || len(r.Rows) != 2 || r.Rows[0][0] != "张,三" {
		t.Fatalf("csv structure: %+v %v", r, err)
	}

	// Diff two files.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "diff",
		Items: []sdk.Item{
			{Entry: Entry{Name: "v1.txt", Size: 20}},
			{Entry: Entry{Name: "v2.txt", Size: 20}},
		},
	}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		if method == "files.text" {
			var idx int
			_ = json.Unmarshal(args[0], &idx)
			if idx == 0 {
				return "line1\nold\nline3", nil
			}
			return "line1\nnew\nline3", nil
		}
		return nil, nil
	})
	if err != nil || len(r.Rows) != 2 || r.Rows[0][0] != "-" || r.Rows[1][0] != "+" {
		t.Fatalf("diff: %+v %v", r, err)
	}
}

func TestFileNotesPlugin(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	prog, pkg := loadCatalogPackage(t, "file-notes")
	if _, err := m.db.Exec(`INSERT INTO files_extensions VALUES('a','file-notes','t','d','s',1,'r1')`); err != nil {
		t.Fatal(err)
	}
	data := m.Data("a", pkg.ID, "r1")

	item := sdk.Item{Entry: Entry{Name: "invoice.pdf"}, Path: []string{"2026", "invoice.pdf"}}
	// Form when input empty.
	r, err := prog.Call(ctx, sdk.Request{Hook: "run", Action: "edit", Items: []sdk.Item{item}}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "form" || len(r.View.Form.Fields) == 0 {
		t.Fatalf("expected form, got %+v %v", r, err)
	}
	// Save note with tags (form JSON payload).
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "edit", Items: []sdk.Item{item}, Input: `{"note":"机票报销 #财务 #2026"}`}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "detail" || r.Toast == nil || r.Toast.Tone != "success" {
		t.Fatalf("save note: %+v %v", r, err)
	}
	// Move event migrates note automatically.
	_, err = prog.Call(ctx, sdk.Request{
		Hook:  "onEvent",
		Event: json.RawMessage(`{"type":"moved","path":["2026","invoice.pdf"],"destination":["archive","invoice.pdf"]}`),
	}, data.Call)
	if err != nil {
		t.Fatal(err)
	}
	// Filter by tag finds moved path.
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "filter", Input: `{"query":"#财务"}`}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 1 || r.View.List.Items[0].Subtitle != "archive/invoice.pdf" {
		t.Fatalf("filter after move: %+v %v", r, err)
	}
	// Page lists note with split-pane detail.
	r, err = prog.Call(ctx, sdk.Request{Hook: "page"}, data.Call)
	if err != nil || r.View == nil || r.View.Kind != "list" || len(r.View.List.Items) != 1 || r.View.List.Items[0].Detail == nil {
		t.Fatalf("page: %+v %v", r, err)
	}

	// Folder move cascades to descendant notes; trash + restore toggles prefix.
	_, err = prog.Call(ctx, sdk.Request{
		Hook:  "onEvent",
		Event: json.RawMessage(`{"type":"moved","path":["archive"],"destination":["done","2026"]}`),
	}, data.Call)
	if err != nil {
		t.Fatal(err)
	}
	_, err = prog.Call(ctx, sdk.Request{
		Hook:  "onEvent",
		Event: json.RawMessage(`{"type":"trashed","path":["done"]}`),
	}, data.Call)
	if err != nil {
		t.Fatal(err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "page"}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 1 || r.View.List.Items[0].Subtitle != "done/2026/invoice.pdf" || !strings.HasPrefix(r.View.List.Items[0].Detail.Body, "[已移入回收站] ") {
		t.Fatalf("folder trash cascade: %+v %v", r, err)
	}
	_, err = prog.Call(ctx, sdk.Request{
		Hook:  "onEvent",
		Event: json.RawMessage(`{"type":"restored","path":["done"]}`),
	}, data.Call)
	if err != nil {
		t.Fatal(err)
	}
	r, err = prog.Call(ctx, sdk.Request{Hook: "page"}, data.Call)
	if err != nil || r.View == nil || len(r.View.List.Items) != 1 || strings.HasPrefix(r.View.List.Items[0].Detail.Body, "[已移入回收站] ") {
		t.Fatalf("folder restore cascade: %+v %v", r, err)
	}
}

func TestEbookProgressQuotaAndMigration(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	prog, pkg := loadCatalogPackage(t, "ebook")
	if _, err := m.db.Exec(`INSERT INTO files_extensions VALUES('a','ebook','t','d','s',1,'r1')`); err != nil {
		t.Fatal(err)
	}
	data := m.Data("a", pkg.ID, "r1")

	// Seed a legacy per-version progress key and confirm migration works.
	if _, err := data.Call(ctx, "store.set", []json.RawMessage{json.RawMessage(`"ver-legacy"`), json.RawMessage(`4`)}); err != nil {
		t.Fatal(err)
	}
	var gotChapter int
	bridge := func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		if method == "files.ebook" {
			_ = json.Unmarshal(args[1], &gotChapter)
			return sdk.Result{
				Title: "测试书籍 · " + string(rune('1'+gotChapter)) + " / 6",
				Text:  "chapter text",
				Choices: []sdk.Choice{
					{Label: "上一章", Value: "3"},
					{Label: "下一章", Value: "5"},
				},
			}, nil
		}
		return data.Call(ctx, method, args)
	}
	res, err := prog.Call(ctx, sdk.Request{
		Hook:  "onOpen",
		Items: []sdk.Item{{Entry: Entry{Name: "legacy.epub", Size: 1000, Version: "ver-legacy"}, Path: []string{"books", "legacy.epub"}}},
	}, bridge)
	if err != nil || gotChapter != 4 {
		t.Fatalf("legacy migration: chapter=%d err=%v", gotChapter, err)
	}
	if res.View == nil || res.View.Kind != "detail" || res.View.Detail.Body != "chapter text" || len(res.View.Detail.Actions) != 2 || res.View.Detail.Actions[0].Label != "上一章" || res.View.Detail.Actions[1].Label != "下一章" || !res.View.Detail.Actions[1].Primary {
		t.Fatalf("ebook detail view: %+v", res)
	}

	// Opening >70 distinct books must never hit the 64-key store quota.
	for i := range 75 {
		_, err := prog.Call(ctx, sdk.Request{
			Hook:  "onOpen",
			Input: "2",
			Items: []sdk.Item{{Entry: Entry{Name: "book-" + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26))) + ".epub", Size: int64(2000 + i)}}},
		}, bridge)
		if err != nil {
			t.Fatalf("book %d failed: %v", i, err)
		}
	}
}

func TestTextToolsGuardsAndCSVQuotes(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "text-tools")
	ctx := t.Context()

	// Binary/media and >1 MiB files must not match stats/diff.
	for _, tc := range []sdk.Item{
		{Entry: Entry{Name: "photo.png", Size: 100}},
		{Entry: Entry{Name: "video.mp4", Size: 100}},
		{Entry: Entry{Name: "huge.txt", Size: 2 << 20}},
	} {
		r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Action: "stats", Items: []sdk.Item{tc}}, nil)
		if err != nil || r.Matched {
			t.Fatalf("unexpected match for %s: %+v %v", tc.Name, r, err)
		}
	}

	// Mid-cell quotes in CSV must not corrupt parsing.
	r, err := prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "structure",
		Items:  []sdk.Item{{Entry: Entry{Name: "items.csv", Size: 64}}},
	}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "files.text" {
			return "Item,Price\n15\" Monitor,299\nMouse,29\n", nil
		}
		return nil, nil
	})
	if err != nil || len(r.Rows) != 2 || r.Rows[0][0] != `15" Monitor` || r.Rows[0][1] != "299" {
		t.Fatalf("mid-cell CSV quote: %+v %v", r, err)
	}

	// Empty file reports 0 minutes in Raycast Grid view.
	r, err = prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "stats",
		Items:  []sdk.Item{{Entry: Entry{Name: "empty.txt", Size: 0}}},
	}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "files.text" {
			return "", nil
		}
		return nil, nil
	})
	if err != nil || r.View == nil || r.View.Kind != "grid" || len(r.View.Grid.Items) != 3 || r.View.Grid.Items[2].Value != "0 分钟" {
		t.Fatalf("empty stats: %+v %v", r, err)
	}
}

func TestUIViewValidationGuards(t *testing.T) {
	badProgress := 150.0
	for _, v := range []*sdk.View{
		{Kind: "unknown"},
		{Kind: "list", List: &sdk.ListView{Items: []sdk.ListItem{{Title: "x", Icon: "evil-svg"}}}},
		{Kind: "list", List: &sdk.ListView{Items: []sdk.ListItem{{Title: "x", Tags: []sdk.Tag{{Text: "a", Tone: "rainbow"}}}}}},
		{Kind: "list", List: &sdk.ListView{Items: []sdk.ListItem{{Title: "x", Action: &sdk.ActionItem{Label: "go", Browse: ".."}}}}},
		{Kind: "form", Form: &sdk.FormView{Fields: []sdk.FormField{{ID: "pw", Label: "P", Type: "password", DefaultValue: "secret"}}}},
		{Kind: "form", Form: &sdk.FormView{Fields: []sdk.FormField{{ID: "x", Label: "X", Type: "html"}}}},
		{Kind: "form", Form: &sdk.FormView{Fields: []sdk.FormField{{ID: "s", Label: "S", Type: "select", Options: []sdk.Choice{{Label: " ", Value: "a"}}}}}},
		{Kind: "detail", Detail: &sdk.DetailView{Metadata: []sdk.MetaField{{Label: "P", Progress: &badProgress}}}},
		{Kind: "grid", Grid: &sdk.GridView{Columns: 9, Items: []sdk.GridItem{{Title: "a"}}}},
	} {
		if err := validateView(v); err == nil {
			t.Fatalf("accepted unsafe view: %+v", v)
		}
	}
}

func TestComicPluginAndThumbnails(t *testing.T) {
	m := fixture(t)
	ctx := t.Context()
	prog, pkg := loadCatalogPackage(t, "comic")
	if _, err := m.db.Exec(`INSERT INTO files_extensions VALUES('a','comic','t','d','s',1,'r1')`); err != nil {
		t.Fatal(err)
	}
	data := m.Data("a", pkg.ID, "r1")
	samplePNG := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	localLoc := sdk.LocationContext{
		ID: "local", Provider: "local", Locality: "local", Speed: "fast", Medium: "posix",
		Capabilities: []string{"read", "write", "localFD"},
	}
	remoteLoc := sdk.LocationContext{
		ID: "smb-1", Provider: "smb", Locality: "remote", Speed: "slow", Medium: "network",
		Capabilities: []string{"read"},
	}
	item := sdk.Item{Entry: Entry{Name: "vol1.cbz", Size: 2048}, Path: []string{"comics", "vol1.cbz"}, Ext: "cbz"}

	// Match only when localFD is available.
	if r, err := prog.Call(ctx, sdk.Request{Hook: "match", Location: localLoc, Items: []sdk.Item{item}}, nil); err != nil || !r.Matched {
		t.Fatalf("expected comic match on localFD: %+v %v", r, err)
	}
	if r, err := prog.Call(ctx, sdk.Request{Hook: "match", Location: remoteLoc, Items: []sdk.Item{item}}, nil); err != nil || r.Matched {
		t.Fatalf("expected comic NOT to match without localFD: %+v %v", r, err)
	}

	bridge := func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		if method == "files.comic" {
			var op string
			_ = json.Unmarshal(args[1], &op)
			if op == "info" {
				return map[string]any{
					"format": "CBZ",
					"total":  3,
					"pages": []map[string]any{
						{"index": 0, "name": "001.png", "size": 500},
						{"index": 1, "name": "002.png", "size": 600},
						{"index": 2, "name": "003.png", "size": 700},
					},
				}, nil
			}
			var page int
			if len(args) > 2 {
				_ = json.Unmarshal(args[2], &page)
			}
			return map[string]any{
				"name":    "00" + string(rune('1'+page)) + ".png",
				"index":   page,
				"total":   3,
				"width":   800,
				"height":  1200,
				"mime":    "image/png",
				"dataUrl": samplePNG,
			}, nil
		}
		return data.Call(ctx, method, args)
	}

	// Thumbnail hook returns validated dataUrl.
	thumb, err := prog.Call(ctx, sdk.Request{Hook: "onThumbnail", Location: localLoc, Items: []sdk.Item{item}}, bridge)
	if err != nil || thumb.Thumbnail != samplePNG {
		t.Fatalf("comic thumbnail: %+v %v", thumb, err)
	}

	// Single-page open, switch to scroll, and page TOC.
	r, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Items: []sdk.Item{item}}, bridge)
	if err != nil || r.View == nil || r.View.Kind != "media" || r.View.Media.Kind != "comic" || r.View.Media.Mode != "single" || r.View.Media.Total != 3 {
		t.Fatalf("comic single open: %+v %v", r, err)
	}
	rScroll, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Input: "mode:scroll", Items: []sdk.Item{item}}, bridge)
	if err != nil || rScroll.View == nil || rScroll.View.Kind != "media" || rScroll.View.Media.Mode != "scroll" || len(rScroll.View.Media.Slides) != 3 {
		t.Fatalf("comic scroll open: %+v %v", rScroll, err)
	}
	rToc, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Input: "toc", Items: []sdk.Item{item}}, bridge)
	if err != nil || rToc.View == nil || rToc.View.Kind != "list" || len(rToc.View.List.Items) != 3 {
		t.Fatalf("comic toc: %+v %v", rToc, err)
	}
}

func TestAdobePluginPreviewAndLayers(t *testing.T) {
	ctx := t.Context()
	prog, _ := loadCatalogPackage(t, "adobe")
	samplePNG := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	localLoc := sdk.LocationContext{
		ID: "local", Provider: "local", Locality: "local", Speed: "fast", Medium: "posix",
		Capabilities: []string{"read", "write", "localFD"},
	}
	item := sdk.Item{Entry: Entry{Name: "poster.psd", Size: 4096}, Path: []string{"design", "poster.psd"}, Ext: "psd"}

	bridge := func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		if method == "files.adobe" {
			var op string
			_ = json.Unmarshal(args[1], &op)
			if op == "info" {
				return map[string]any{
					"format":        "PSD",
					"width":         1920,
					"height":        1080,
					"colorMode":     "RGB",
					"depth":         8,
					"channels":      4,
					"resolutionDpi": 300,
					"hasPreview":    true,
					"layers": []map[string]any{
						{"name": "Background", "visible": true, "opacity": 100, "blendMode": "norm", "width": 1920, "height": 1080},
						{"name": "Logo Group", "visible": false, "opacity": 80, "blendMode": "mul ", "width": 400, "height": 200, "group": true},
					},
				}, nil
			}
			return map[string]any{"width": 1920, "height": 1080, "mime": "image/png", "dataUrl": samplePNG}, nil
		}
		return nil, nil
	}

	thumb, err := prog.Call(ctx, sdk.Request{Hook: "onThumbnail", Location: localLoc, Items: []sdk.Item{item}}, bridge)
	if err != nil || thumb.Thumbnail != samplePNG {
		t.Fatalf("adobe thumbnail: %+v %v", thumb, err)
	}
	r, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Items: []sdk.Item{item}}, bridge)
	if err != nil || r.View == nil || r.View.Kind != "media" || r.View.Media.Kind != "image" || r.View.Media.Src != samplePNG {
		t.Fatalf("adobe preview: %+v %v", r, err)
	}
	rLayers, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Input: "layers", Items: []sdk.Item{item}}, bridge)
	if err != nil || rLayers.View == nil || rLayers.View.Kind != "list" || len(rLayers.View.List.Items) != 2 || rLayers.View.List.Items[1].Icon != "folder" {
		t.Fatalf("adobe layers: %+v %v", rLayers, err)
	}

	var wroteName, wroteData string
	exportBridge := func(c context.Context, method string, args []json.RawMessage) (any, error) {
		if method == "files.writeBase64" {
			_ = json.Unmarshal(args[0], &wroteName)
			_ = json.Unmarshal(args[1], &wroteData)
			return map[string]any{"name": wroteName, "size": 67}, nil
		}
		return bridge(c, method, args)
	}
	rExport, err := prog.Call(ctx, sdk.Request{Hook: "onOpen", Location: localLoc, Input: "export-png", Items: []sdk.Item{item}}, exportBridge)
	if err != nil || !rExport.Refresh || wroteName != "poster.png" || wroteData != samplePNG {
		t.Fatalf("adobe export-png: wroteName=%q refresh=%v res=%+v err=%v", wroteName, rExport.Refresh, rExport, err)
	}
}

func TestBatchRenamePlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "batch-rename")
	ctx := t.Context()
	items := []sdk.Item{
		{Entry: Entry{Name: "photo a.jpg", Size: 100}, Path: []string{"pics", "photo a.jpg"}},
		{Entry: Entry{Name: "photo b.jpg", Size: 200}, Path: []string{"pics", "photo b.jpg"}},
	}

	// Step 1: initial form.
	rForm, err := prog.Call(ctx, sdk.Request{Hook: "run", Action: "rename", Items: items}, nil)
	if err != nil || rForm.View == nil || rForm.View.Kind != "form" {
		t.Fatalf("batch-rename form: %+v %v", rForm, err)
	}

	// Step 2: preview list.
	rPrev, err := prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "rename",
		Items:  items,
		Input:  `{"mode":"template","template":"trip_{n:3}{ext}","start":"1"}`,
	}, nil)
	if err != nil || rPrev.View == nil || rPrev.View.Kind != "list" || len(rPrev.View.List.Items) != 2 || !strings.Contains(rPrev.View.List.Items[0].Title, "trip_001.jpg") {
		t.Fatalf("batch-rename preview: %+v %v", rPrev, err)
	}

	// Step 3: apply -> calls files.rename and returns refresh: true.
	var renamed []string
	rApply, err := prog.Call(ctx, sdk.Request{
		Hook:   "run",
		Action: "rename",
		Items:  items,
		Input:  `{"mode":"template","template":"trip_{n:3}{ext}","start":"1","apply":true}`,
	}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		if method != "files.rename" {
			t.Fatalf("unexpected bridge method %s", method)
		}
		var idx int
		var next string
		_ = json.Unmarshal(args[0], &idx)
		_ = json.Unmarshal(args[1], &next)
		renamed = append(renamed, next)
		return map[string]any{"name": next}, nil
	})
	if err != nil || !rApply.Refresh || len(renamed) != 2 || renamed[0] != "trip_001.jpg" || renamed[1] != "trip_002.jpg" {
		t.Fatalf("batch-rename apply: renamed=%v res=%+v err=%v", renamed, rApply, err)
	}
}

func TestFileNotesOnSearch(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "file-notes")
	ctx := t.Context()
	r, err := prog.Call(ctx, sdk.Request{Hook: "onSearch", Input: "#finance"}, func(_ context.Context, method string, _ []json.RawMessage) (any, error) {
		if method == "collections.list" {
			return []map[string]any{
				{"key": "n-1", "value": map[string]any{"path": "docs/invoice.pdf", "note": "Q4 receipt #finance", "tags": []string{"#finance"}, "updated": "2026-12-20T00:00:00Z"}},
				{"key": "n-2", "value": map[string]any{"path": "notes/todo.txt", "note": "buy milk #personal", "tags": []string{"#personal"}, "updated": "2026-12-20T00:00:00Z"}},
			}, nil
		}
		return nil, ErrDenied
	})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].Title != "invoice.pdf" || len(r.Hits[0].Path) != 2 || r.Hits[0].Path[0] != "docs" {
		t.Fatalf("file-notes onSearch: %+v %v", r, err)
	}
}
