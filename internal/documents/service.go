// Package documents implements the authenticated, Linux-local text editor.
package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const maxText = 4 << 20

var (
	conflict    = errors.New("文件已更改，请重新加载后再试")
	invalid     = errors.New("文档请求无效")
	unsupported = errors.New("仅支持不超过 4 MiB 的 UTF-8 文本")
)

type Service struct{ mu sync.RWMutex }
type request struct {
	Path    []string `json:"path"`
	Text    *string  `json:"text"`
	Version string   `json:"version"`
	ID      string   `json:"id"`
}
type document struct {
	Text    string `json:"text"`
	Version string `json:"version"`
}

func validPath(path []string) bool {
	if len(path) == 0 || len(path) > 64 {
		return false
	}
	for _, p := range path {
		if p == "" || len(p) > 255 || p == "." || p == ".." || strings.HasPrefix(p, ".files-") || strings.ContainsAny(p, "/\\") || strings.IndexFunc(p, unicode.IsControl) >= 0 || !utf8.ValidString(p) {
			return false
		}
	}
	return true
}
func validText(s string) bool {
	return len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (s *Service) Handle(w http.ResponseWriter, r *http.Request, root *os.Root, allow func([]string, string) bool) []string {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(code int, message string) []string {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
		return nil
	}
	if r.Method != http.MethodPost {
		return fail(405, "仅支持 POST")
	}
	action := r.PathValue("action")
	write := action == "create" || action == "save" || action == "restore"
	if !write && action != "read" && action != "list" && action != "snapshot" {
		return fail(404, "未知操作")
	}
	// JSON can represent each byte as a six-byte Unicode escape.
	limit := int64(128 << 10)
	if action == "create" || action == "save" {
		limit += 6 * maxText
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return fail(413, unsupported.Error())
	}
	var req request
	if err != nil || !utf8.Valid(raw) {
		return fail(400, invalid.Error())
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !validPath(req.Path) {
		return fail(400, invalid.Error())
	}
	if allow == nil || !allow(req.Path, "read") || !allow(req.Path, "download") || (write && !allow(req.Path, "write")) {
		return fail(403, "没有文档访问权限")
	}
	if action == "save" || action == "create" {
		if req.Text == nil {
			return fail(400, invalid.Error())
		}
		if !validText(*req.Text) {
			return fail(422, unsupported.Error())
		}
	}
	result, err := s.execute(r.Context(), root, action, req, write)
	switch {
	case errors.Is(err, conflict), errors.Is(err, os.ErrExist):
		return fail(409, conflict.Error())
	case errors.Is(err, invalid):
		return fail(400, invalid.Error())
	case errors.Is(err, unsupported):
		return fail(422, unsupported.Error())
	case errors.Is(err, os.ErrNotExist):
		return fail(404, "文件或版本不存在")
	case err != nil:
		return fail(500, "无法读取或保存文档，请检查权限和版本目录")
	}
	_ = json.NewEncoder(w).Encode(result)
	if write {
		return req.Path
	}
	return nil
}

func (s *Service) execute(ctx context.Context, root *os.Root, action string, req request, write bool) (any, error) {
	if write {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else {
		s.mu.RLock()
		defer s.mu.RUnlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, name, err := parent(root, req.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if action == "create" {
		return publish(ctx, dir, name, *req.Text, nil, nil)
	}
	current, err := load(dir, name)
	if err != nil {
		return nil, err
	}
	defer current.file.Close()
	if action == "read" {
		return current.document, nil
	}
	if write && req.Version != current.Version {
		return nil, conflict
	}
	history, err := openHistory(dir, name, current.identity, write)
	if err != nil {
		return nil, err
	}
	if history.dir != nil {
		defer history.dir.Close()
	}
	if history.Digest != "" && history.Digest != digest(current.Text) {
		return nil, conflict
	}
	if action == "list" {
		return history.Entries, nil
	}
	if action == "save" {
		return publish(ctx, dir, name, *req.Text, current, history)
	}
	snap, err := history.snapshot(req.ID)
	if err != nil || action == "snapshot" {
		return snap, err
	}
	return publish(ctx, dir, name, snap.Text, current, history)
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func fd(f *os.File) int      { return int(f.Fd()) }
func open(dir *os.File, name string, flags int) (*os.File, error) {
	n, err := unix.Openat(fd(dir), name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(n), name), nil
}
func openDir(root *os.Root, path []string) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	for _, part := range path {
		next, err := open(dir, part, unix.O_DIRECTORY)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}
func parent(root *os.Root, path []string) (*os.File, string, error) {
	dir, err := openDir(root, path[:len(path)-1])
	if err != nil {
		return nil, "", err
	}
	return dir, path[len(path)-1], nil
}

type source struct {
	document
	file     *os.File
	identity string
	stat     unix.Statx_t
}

func metadata(f *os.File) (unix.Statx_t, error) {
	var st unix.Statx_t
	err := unix.Statx(fd(f), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st)
	if err != nil {
		return st, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size > maxText {
		return st, unsupported
	}
	return st, nil
}

// Rename changes ctime. Keep it in the optimistic token but out of the
// pre-published index key, which must survive the final atomic rename.
func identity(st unix.Statx_t) string {
	return digest(fmt.Sprint(st.Dev_major, st.Dev_minor, st.Ino, st.Btime, st.Mtime, st.Size))
}
func version(st unix.Statx_t, text string) string {
	return digest(identity(st) + fmt.Sprint(st.Ctime) + digest(text))
}
func load(dir *os.File, name string) (*source, error) {
	f, err := open(dir, name, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
		}
	}()
	st, err := metadata(f)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxText+1))
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 || len(b) > maxText {
		return nil, unsupported
	}
	after, err := metadata(f)
	if err != nil || st.Ctime != after.Ctime || uint64(len(b)) != st.Size {
		return nil, conflict
	}
	text := string(b)
	ok = true
	return &source{document{text, version(st, text)}, f, identity(st), st}, nil
}
