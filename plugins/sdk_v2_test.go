package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func TestInteractiveSessionScopeQuotaAndExpiration(t *testing.T) {
	var sessions Sessions
	owner := SessionScope{"alice", "wizard", "revision-a"}
	now := time.Now()
	session, err := sessions.Open(owner, "", now)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, args ...string) (any, error) {
		raw := make([]json.RawMessage, len(args))
		for i := range args {
			raw[i] = json.RawMessage(args[i])
		}
		return session.Call(t.Context(), "session."+method, raw)
	}
	for i := range 32 {
		if ok, err := call("set", fmt.Sprintf(`"key%d"`, i), `{"ok":true}`); err != nil || ok != true {
			t.Fatalf("set %d: %v %v", i, ok, err)
		}
	}
	if ok, err := call("set", `"overflow"`, `false`); err != nil || ok != false {
		t.Fatalf("quota: %v %v", ok, err)
	}
	if _, err := call("set", `"bad/key"`, `1`); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key: %v", err)
	}
	if _, err := call("set", `"key0"`, `"`+strings.Repeat("x", 16<<10)+`"`); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize value: %v", err)
	}
	if got, err := call("get", `"key0"`); err != nil || string(got.(json.RawMessage)) != `{"ok":true}` {
		t.Fatalf("get: %s %v", got, err)
	}
	if ok, err := call("delete", `"key0"`); err != nil || ok != true {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, err := call("clear"); err != nil || ok != true {
		t.Fatalf("clear: %v %v", ok, err)
	}
	for _, other := range []SessionScope{
		{"bob", owner.Plugin, owner.Revision},
		{owner.User, "foreign", owner.Revision},
		{owner.User, owner.Plugin, "foreign"},
	} {
		if _, err := sessions.Open(other, session.ID(), now); !errors.Is(err, ErrStale) {
			t.Fatalf("foreign scope %+v: %v", other, err)
		}
		sessions.Close(other, session.ID())
	}
	if _, err := sessions.Open(owner, session.ID(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	sessions.Expire(now.Add(sessionTTL + time.Minute))
	if _, err := sessions.Open(owner, session.ID(), now.Add(sessionTTL+time.Minute)); !errors.Is(err, ErrStale) {
		t.Fatalf("expired session reopened: %v", err)
	}
}

func TestCustomViewPermissionAndLimits(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		granted    bool
		want       error
	}{
		{"helper denied", `return ctx.ui.custom({html:"<p>ok</p>"})`, false, ErrDenied},
		{"raw denied", `return {view:{kind:"custom",custom:{html:"<p>ok</p>"}}}`, false, ErrDenied},
		{"helper granted", `return ctx.ui.custom({html:"<p>ok</p>",data:{count:3},height:160})`, true, nil},
		{"invalid height", `return ctx.ui.custom({html:"<p>ok</p>",height:1201})`, true, ErrInvalid},
		{"HTML limit", `return ctx.ui.custom({html:"a".repeat(262145)})`, true, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := "export function run(ctx) {" + tc.code + "}"
			pkg := makePackage("custom", code, sdk.Manifest{Actions: []sdk.Action{{ID: "open", Label: "Open", Slots: []string{"command"}, Kind: "background"}}})
			if tc.granted {
				pkg.Permissions = []string{"ui.custom"}
			}
			prog, err := compile(t.Context(), pkg, code)
			if err != nil {
				t.Fatal(err)
			}
			out, err := prog.Call(t.Context(), sdk.Request{Hook: "run", Action: "open"}, nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if err == nil && (out.View.Custom == nil || string(out.View.Custom.Data) != `{"count":3}`) {
				t.Fatalf("custom data did not round-trip: %+v", out)
			}
		})
	}
}

func TestScheduleCronAndManifest(t *testing.T) {
	for _, expression := range []string{"@daily", "* * * *", "60 * * * *", "* * 0 * *", "* * * * 8", "*/0 * * * *", "10-2 * * * *", "1, * * * *", "0 1 2 3 4 5"} {
		if _, err := ParseCron(expression); err == nil {
			t.Fatalf("invalid expression accepted: %q", expression)
		}
	}
	cron, err := ParseCron("0,30 8-12/2 9 JAN MON-FRI")
	if err != nil {
		t.Fatal(err)
	}
	// January 9 is a Saturday, so each day field can independently match.
	for _, day := range []int{8, 9} {
		if !cron.Matches(time.Date(2027, time.January, day, 10, 30, 0, 0, time.UTC)) {
			t.Fatalf("January %d did not match", day)
		}
	}
	if cron.Matches(time.Date(2027, time.January, 10, 10, 30, 0, 0, time.UTC)) {
		t.Fatal("Sunday unexpectedly matched")
	}
	sunday, err := ParseCron("0 10 * * 7")
	if err != nil || !sunday.Matches(time.Date(2027, time.January, 10, 11, 0, 0, 0, time.FixedZone("offset", 3600))) {
		t.Fatalf("Sunday or UTC normalization failed: %v", err)
	}
	code := "export function onSchedule(ctx){ return {text:ctx.scheduleId}; }"
	pkg := makePackage("timer", code, sdk.Manifest{
		Schedules: []sdk.Schedule{{ID: "tick", Label: "Tick", DefaultCron: "* * * * *"}},
	})
	if pkg.valid() {
		t.Fatal("schedule manifest accepted without grant")
	}
	pkg.Permissions = []string{"schedule"}
	if !pkg.valid() {
		t.Fatal("valid schedule manifest rejected")
	}
	missing := "export function run(){}"
	missingPkg := makePackage("timer", missing, pkg.Manifest)
	if _, err := compile(t.Context(), missingPkg, missing); !errors.Is(err, ErrMissing) {
		t.Fatalf("missing onSchedule hook: %v", err)
	}
	prog, err := compile(t.Context(), pkg, code)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := prog.Call(t.Context(), sdk.Request{Hook: "onSchedule", ScheduleID: "tick"}, nil); err != nil || out.Text != "tick" {
		t.Fatalf("schedule hook: %+v %v", out, err)
	}
}
