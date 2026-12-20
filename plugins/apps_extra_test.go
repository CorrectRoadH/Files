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

func TestDuplicatesPlugin(t *testing.T) {
	prog, _ := loadCatalogPackage(t, "duplicates")
	ctx := t.Context()
	items := []sdk.Item{
		{Entry: Entry{Name: "a.bin", Size: 100}},
		{Entry: Entry{Name: "b.bin", Size: 100}},
		{Entry: Entry{Name: "unique.bin", Size: 200}},
	}
	r, err := prog.Call(ctx, sdk.Request{Hook: "matches", Items: items}, nil)
	if err != nil || !r.Matched {
		t.Fatalf("matches: %+v %v", r, err)
	}
	hashed := 0
	r, err = prog.Call(ctx, sdk.Request{Hook: "run", Action: "scan", Items: items}, func(_ context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "jobs.report":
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
	if err != nil || hashed != 2 || len(r.Rows) != 3 || !strings.Contains(r.Rows[2][1], "1 组重复") {
		t.Fatalf("duplicates run: hashed=%d res=%+v err=%v", hashed, r, err)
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
	if err != nil || r.View == nil || r.View.Kind != "detail" || len(r.View.Detail.Metadata) != 2 || r.View.Detail.Metadata[0].Label != "photos" || r.View.Detail.Metadata[0].Progress == nil || *r.View.Detail.Metadata[0].Progress != 75.0 {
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
			return sdk.Result{Title: "ch", Text: "chapter"}, nil
		}
		return data.Call(ctx, method, args)
	}
	_, err := prog.Call(ctx, sdk.Request{
		Hook:  "onOpen",
		Items: []sdk.Item{{Entry: Entry{Name: "legacy.epub", Size: 1000, Version: "ver-legacy"}}},
	}, bridge)
	if err != nil || gotChapter != 4 {
		t.Fatalf("legacy migration: chapter=%d err=%v", gotChapter, err)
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
		{Kind: "detail", Detail: &sdk.DetailView{Metadata: []sdk.MetaField{{Label: "P", Progress: &badProgress}}}},
		{Kind: "grid", Grid: &sdk.GridView{Columns: 9, Items: []sdk.GridItem{{Title: "a"}}}},
	} {
		if err := validateView(v); err == nil {
			t.Fatalf("accepted unsafe view: %+v", v)
		}
	}
}
