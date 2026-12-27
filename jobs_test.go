package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
)

func TestJobHistorySelectionAndDismiss(t *testing.T) {
	db, _ := newTestDB(t)
	app := testServer(t, db, testLocal(t))
	h := sessionHandler(t, app)
	var ids []string
	for i := 0; i < 45; i++ {
		id := fmt.Sprint("job-", i)
		req := jobRequest{Operation: "import", Paths: [][]string{{"first"}, {"docs", "last"}}, Destination: []string{"out"}, Completed: 2, Versions: []string{"private-version"}}
		j := job{ID: id, Created: int64(i), Status: "done"}
		if i == 44 {
			j.Status = "failed"
			req.Completed = 1
		} else if i == 43 {
			j.Status = "queued"
		} else {
			ids = append(ids, id)
		}
		if err := app.jobs.save(t.Context(), "a", jobRecord{Job: j, Request: req}, true); err != nil {
			t.Fatal(err)
		}
	}
	list := func(history bool) []jobListing {
		raw := api(t, h, "jobs/list", object{"history": history, "summary": true}, 200)
		var rows []jobListing
		if err := json.Unmarshal(raw, &rows); err != nil || bytes.Contains(raw, []byte("private-version")) {
			t.Fatalf("invalid summary: %v", err)
		}
		return rows
	}
	if n := len(list(false)); n != 40 {
		t.Fatalf("legacy list: %d", n)
	}
	rows := list(true)
	if len(rows) != 45 || rows[0].Completed != 1 || rows[0].Total != 2 || strings.Join(rows[0].Source, "/") != "docs/last" || strings.Join(rows[0].Target, "/") != "out/last" {
		t.Fatalf("unexpected summary: %+v", rows[0])
	}
	for _, id := range []string{"job-44", "job-43", "missing", ids[0]} {
		api(t, h, "jobs/dismiss", object{"ids": []string{ids[0], id}}, 409)
	}
	if len(list(true)) != 45 {
		t.Fatal("mixed selection deleted records")
	}
	api(t, h, "jobs/dismiss", object{"ids": ids[:42]}, 200)
	if remaining := list(true); len(remaining) != 3 || remaining[2].ID != ids[42] {
		t.Fatalf("removed an unselected record: %+v", remaining)
	}
}

func TestJobMeasuredTransfer(t *testing.T) {
	var percent int
	var text string
	var callback report = func(p int, msg string) { percent = p; text = msg }
	reader := &progressReader{ctx: t.Context(), r: strings.NewReader("abcd"), total: 8, name: "book", on: callback.part(1, 2), started: time.Now().Add(-2 * time.Second)}
	if _, err := reader.Read(make([]byte, 4)); err != nil {
		t.Fatal(err)
	}
	if percent != 75 || !strings.Contains(text, "/s") || !strings.Contains(text, "剩余约") {
		t.Fatal(percent, text)
	}
	if msg := plugins.TransferProgress("file", 10, 0, 2); strings.Contains(msg, "剩余") {
		t.Fatal(msg)
	}
	if msg := plugins.TransferProgress("file", 10, 30, 0); strings.Contains(msg, "剩余") || strings.Contains(msg, "/s") {
		t.Fatal(msg)
	}
}

func TestJobInvalidDestinationHistory(t *testing.T) {
	db, _ := newTestDB(t)
	app := testServer(t, db, testLocal(t))
	h := sessionHandler(t, app)
	for i, dest := range [][]string{{"docs"}, {"docs", "book", "nested"}} {
		j := job{ID: fmt.Sprint(i), Created: int64(i), Status: "failed", Message: "操作失败，请检查文件和权限", Retry: true}
		req := jobRequest{Operation: "move", Paths: [][]string{{"docs", "book"}}, Destination: dest}
		if err := app.jobs.save(t.Context(), "a", jobRecord{Job: j, Request: req}, true); err != nil {
			t.Fatal(err)
		}
	}
	var rows []jobListing
	if err := json.Unmarshal(api(t, h, "jobs/list", object{"summary": true}, 200), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !strings.Contains(rows[0].Message, "子目录") || !strings.Contains(rows[1].Message, "已在目标") || rows[0].Retry || rows[1].Retry {
		t.Fatalf("invalid destinations: %+v", rows)
	}
}
