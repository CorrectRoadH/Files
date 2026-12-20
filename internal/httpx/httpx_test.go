package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func decodeErrBody(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json body %q: %v", rec.Body.String(), err)
	}
	return body["error"]
}

func TestSendFailDenyBadInput(t *testing.T) {
	rec := httptest.NewRecorder()
	Send(rec, 201, map[string]int{"n": 7})
	if rec.Code != 201 || strings.TrimSpace(rec.Body.String()) != `{"n":7}` {
		t.Fatalf("Send: code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	Fail(rec, 418, "teapot")
	if rec.Code != 418 || decodeErrBody(t, rec) != "teapot" {
		t.Fatalf("Fail: code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	Deny(rec)
	if rec.Code != 403 || decodeErrBody(t, rec) != "没有此操作的权限" {
		t.Fatalf("Deny: code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	BadInput(rec)
	if rec.Code != 400 || decodeErrBody(t, rec) != "路径或参数无效" {
		t.Fatalf("BadInput: code=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestDecode(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	var p payload
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"ok"}`))
	if !Decode(r, &p) || p.Name != "ok" {
		t.Fatalf("Decode valid failed: %+v", p)
	}

	for _, raw := range []string{
		`{"name":"ok","extra":1}`,
		`{"name":"ok"} {"name":"second"}`,
		`{"name":"ok"} trailing`,
		``,
		`{bad`,
	} {
		var out payload
		req := httptest.NewRequest("POST", "/", strings.NewReader(raw))
		if Decode(req, &out) {
			t.Fatalf("Decode accepted invalid payload: %q", raw)
		}
	}
}

func TestResultError(t *testing.T) {
	incomplete := errors.New("incomplete copy")
	cases := []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"exist", fmt.Errorf("wrap: %w", fs.ErrExist), 409, "同名文件或目录已存在，未覆盖"},
		{"not-exist", fmt.Errorf("wrap: %w", os.ErrNotExist), 404, "文件或目录不存在"},
		{"permission", fmt.Errorf("wrap: %w", os.ErrPermission), 403, "没有此操作的权限"},
		{"canceled", fmt.Errorf("wrap: %w", context.Canceled), 408, "操作已取消或超时"},
		{"deadline", fmt.Errorf("wrap: %w", context.DeadlineExceeded), 408, "操作已取消或超时"},
		{"incomplete", fmt.Errorf("wrap: %w", incomplete), 422, incomplete.Error()},
		{"fallback", errors.New("boom"), 422, "操作失败，请检查路径、权限和目标目录"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			ResultError(rec, tc.err, incomplete)
			if rec.Code != tc.status {
				t.Fatalf("status=%d, want %d", rec.Code, tc.status)
			}
			if got := decodeErrBody(t, rec); got != tc.msg {
				t.Fatalf("msg=%q, want %q", got, tc.msg)
			}
		})
	}
}
