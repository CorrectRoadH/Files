package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestPluginPickerContinuation(t *testing.T) {
	db, _ := newTestDB(t)
	local := testLocal(t)
	if err := os.MkdirAll(filepath.Join(local.root.Name(), "allowed", "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local.root.Name(), "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(local.root.Name(), "outside")); err != nil {
		t.Fatal(err)
	}
	rev := seedCustomPlugin(t, db, "a", sdk.Manifest{
		ID: "wizard", Name: "Wizard", Version: "1.0.0",
		Actions: []sdk.Action{{ID: "start", Label: "Start", Slots: []string{"command"}, Kind: "background"}},
	}, `export function run(ctx) {
		if (!ctx.pickedPaths) {
			ctx.session.set("step", "ready");
			return ctx.ui.pickPath({title:"Choose",mode:"directory"});
		}
		return ctx.ui.message(ctx.session.get("step") + ":" + ctx.pickedPaths[0].join("/"));
	}`, 1)
	app := testServer(t, db, local)
	h := sessionHandler(t, app)
	base := invocation{Plugin: "wizard", Revision: rev, Hook: "run", Action: "start"}
	var first invocationResult
	if err := json.Unmarshal(api(t, h, "plugins/invoke", base, 200), &first); err != nil {
		t.Fatal(err)
	}
	if first.SessionID == "" || first.PickerID == "" || first.Result.View.Kind != "pickPath" {
		t.Fatalf("picker handoff missing: %+v", first)
	}
	for _, tc := range []struct {
		path   []string
		status int
	}{
		{[]string{".."}, 403}, {[]string{"/etc"}, 403}, {[]string{"outside"}, 403},
		{[]string{"file.txt"}, 422}, {[]string{"allowed"}, 200},
	} {
		next := base
		next.SessionID, next.PickerID = first.SessionID, first.PickerID
		next.PickedPaths = [][]string{tc.path}
		result := api(t, h, "plugins/invoke", next, tc.status)
		if tc.status == 200 {
			var out invocationResult
			if err := json.Unmarshal(result, &out); err != nil || out.Result.Text != "ready:allowed" {
				t.Fatalf("lost session or path: %s %v", result, err)
			}
		}
	}
	changedTarget := base
	changedTarget.SessionID, changedTarget.PickerID = first.SessionID, first.PickerID
	changedTarget.Directory, changedTarget.PickedPaths = []string{"allowed"}, [][]string{{"allowed"}}
	api(t, h, "plugins/invoke", changedTarget, 403)
	api(t, h, "plugins/session-close", invocation{Plugin: "wizard", Revision: rev, SessionID: first.SessionID}, 204)
	base.SessionID = first.SessionID
	api(t, h, "plugins/invoke", base, 409)

	if _, err := db.Exec(`UPDATE files_identity SET policy=$1 WHERE username='b'`,
		`{"root":["allowed"],"grants":["read"],"rules":[{"path":["blocked"],"deny":["read"]}]}`); err != nil {
		t.Fatal(err)
	}
	p, err := app.auth.Lookup(t.Context(), "b")
	if err != nil {
		t.Fatal(err)
	}
	account, err := app.scope(p)
	if err != nil {
		t.Fatal(err)
	}
	defer account.local.root.Close()
	if err := account.checkPickedPaths([][]string{{"blocked"}}, sdk.PickPathSpec{Mode: "directory"}); !errors.Is(err, plugins.ErrDenied) {
		t.Fatalf("picked path bypassed read policy: %v", err)
	}
}

func TestPluginScheduleDefaultsLeaseAndManualEndpoint(t *testing.T) {
	db, _ := newTestDB(t)
	manifest := sdk.Manifest{
		ID: "scheduled", Name: "Scheduled", Version: "1.0.0", Permissions: []string{"schedule", "store"},
		Schedules: []sdk.Schedule{{ID: "tick", Label: "Tick", DefaultCron: "* * * * *"}},
	}
	rev := seedCustomPlugin(t, db, "a", manifest, `export function onSchedule(ctx) {
		ctx.store.set("last", ctx.scheduleId);
	}`, 1)
	s := testServer(t, db, testLocal(t))
	h := sessionHandler(t, s)
	now := time.Date(2027, time.January, 1, 1, 0, 0, 0, time.UTC)
	key := plugins.ScheduleKey{User: "a", Plugin: manifest.ID, Revision: rev, ID: "tick"}
	body := scheduleRequest{Plugin: key.Plugin, Revision: rev, ID: "tick"}
	configs := func() []plugins.ScheduleConfig {
		t.Helper()
		var result []plugins.ScheduleConfig
		if err := json.Unmarshal(api(t, h, "plugins/schedules", body, 200), &result); err != nil || len(result) != 1 {
			t.Fatalf("schedule configs: %+v %v", result, err)
		}
		return result
	}
	checkDue := func(count int) []plugins.ScheduledTask {
		t.Helper()
		tasks, err := s.apps.DueSchedules(t.Context(), now)
		if err != nil || len(tasks) != count {
			t.Fatalf("expected %d due, got %+v (%v)", count, tasks, err)
		}
		return tasks
	}
	if cfg := configs()[0]; cfg.Enabled || cfg.Cron != "* * * * *" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	checkDue(0)
	api(t, h, "plugins/schedule-run", body, 200)
	var result string
	if err := db.QueryRow("SELECT action FROM files_activity WHERE action LIKE 'Plugin schedule %'").Scan(&result); err != nil || result != "Plugin schedule scheduled/tick succeeded" {
		t.Fatalf("missing activity: %q %v", result, err)
	}
	if config := configs()[0]; config.Enabled {
		t.Fatal("manual trigger enabled recurrence")
	}
	checkDue(0)
	body.Enabled, body.Cron = true, "bad"
	api(t, h, "plugins/schedule-save", body, 422)
	body.Cron = "* * * * *"
	api(t, h, "plugins/schedule-save", body, 200)
	task := checkDue(1)[0]
	unlock, err := s.apps.ClaimSchedule(t.Context(), task, body.Cron, now, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	api(t, h, "plugins/schedule-run", body, 409)
	if err := unlock(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkDue(0)
	now = now.Add(time.Minute)
	checkDue(1)
	if err := s.runSchedule(t.Context(), task, now); err != nil {
		t.Fatal(err)
	}
	checkDue(0)
	appData := s.apps.Data("a", key.Plugin, rev)
	got, err := appData.Call(t.Context(), "store.get", []json.RawMessage{json.RawMessage(`"last"`)})
	if err != nil || string(got.(json.RawMessage)) != `"tick"` {
		t.Fatalf("schedule data write: %v (%v)", got, err)
	}
	// Changing account policy revokes execution even with an enabled task.
	if _, err := db.Exec("UPDATE files_identity SET policy=$1 WHERE username='a'", `{"admin":true,"disabled":true}`); err != nil {
		t.Fatal(err)
	}
	if err := s.runSchedule(t.Context(), task, time.Time{}); !errors.Is(err, plugins.ErrDenied) {
		t.Fatalf("disabled administrator ran plugin: %v", err)
	}
}
