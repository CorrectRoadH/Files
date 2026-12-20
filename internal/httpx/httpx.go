// Package httpx provides shared JSON response, error mapping, and strict JSON
// request decoding helpers for HTTP handlers.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
)

// Send writes a JSON response with the given HTTP status code.
func Send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Fail writes a JSON error payload {"error": msg} with the given HTTP status code.
func Fail(w http.ResponseWriter, status int, msg string) {
	Send(w, status, map[string]string{"error": msg})
}

// Deny responds with HTTP 403 and the standard permission-denied error message.
func Deny(w http.ResponseWriter) {
	Fail(w, http.StatusForbidden, "没有此操作的权限")
}

// BadInput responds with HTTP 400 and the standard invalid-input error message.
func BadInput(w http.ResponseWriter) {
	Fail(w, http.StatusBadRequest, "路径或参数无效")
}

// Decode strictly decodes a single JSON value from r.Body into out, rejecting
// unknown fields and trailing data.
func Decode(r *http.Request, out any) bool {
	return DecodeReader(r.Body, out)
}

// DecodeReader strictly decodes a single JSON value from r into out, rejecting
// unknown fields and trailing data.
func DecodeReader(r io.Reader, out any) bool {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
}

// ResultError maps filesystem and context errors to structured HTTP responses.
func ResultError(w http.ResponseWriter, err error, incompleteCopyErr error) {
	switch {
	case incompleteCopyErr != nil && errors.Is(err, incompleteCopyErr):
		Fail(w, http.StatusUnprocessableEntity, incompleteCopyErr.Error())
	case errors.Is(err, fs.ErrExist):
		Fail(w, http.StatusConflict, "同名文件或目录已存在，未覆盖")
	case errors.Is(err, os.ErrNotExist):
		Fail(w, http.StatusNotFound, "文件或目录不存在")
	case errors.Is(err, os.ErrPermission):
		Fail(w, http.StatusForbidden, "没有此操作的权限")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		Fail(w, http.StatusRequestTimeout, "操作已取消或超时")
	default:
		Fail(w, http.StatusUnprocessableEntity, "操作失败，请检查路径、权限和目标目录")
	}
}
