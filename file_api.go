package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CorrectRoadH/Files/internal/documents"
	"github.com/CorrectRoadH/Files/internal/formats"
	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/internal/media"
	"github.com/CorrectRoadH/Files/internal/trash"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func (s *server) upload(w http.ResponseWriter, r *http.Request, a account) {
	dir := r.URL.Query()["dir"]
	name := r.URL.Query().Get("name")
	path := appendCopy(dir, name)
	if !fsroot.LocalPath(path) {
		httpx.BadInput(w)
		return
	}
	if !a.allow(path, "write") {
		httpx.Deny(w)
		return
	}
	const maxUpload = 16 << 30
	err := a.local.publish(r.Context(), dir, name, http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		httpx.Fail(w, 413, "文件超过 16 GiB")
		return
	}
	if err == nil {
		s.fileEvent(a, "created", path, nil)
	}
	result(w, true, err)
}

var allRights = []string{"read", "download", "write", "delete"}

func (s *server) localAPI(w http.ResponseWriter, r *http.Request, a account, in plugins.Input) {
	ctx, action := r.Context(), r.PathValue("action")
	if !fsroot.LocalPath(in.Path) {
		httpx.BadInput(w)
		return
	}
	if !a.allow(in.Path, "read") {
		httpx.Deny(w)
		return
	}
	l := a.local
	switch action {
	case "list":
		entries, e := l.List(ctx, in)
		if e != nil {
			result(w, nil, e)
			return
		}
		filtered := entries[:0]
		fileNames := make([]string, 0, len(entries))
		if a.Admin && !a.Conservative() {
			if len(in.Path) < 64 {
				for _, entry := range entries {
					entry.Rights = allRights
					if !entry.Directory {
						fileNames = append(fileNames, entry.Name)
					}
					filtered = append(filtered, entry)
				}
			}
		} else if len(in.Path) < 64 {
			pathBuf := make([]string, len(in.Path)+1)
			copy(pathBuf, in.Path)
			for _, entry := range entries {
				pathBuf[len(in.Path)] = entry.Name
				if !a.Allow(pathBuf, "read") {
					continue
				}
				rights := make([]string, 1, 4)
				rights[0] = "read"
				canDownload := a.Allow(pathBuf, "download")
				if canDownload {
					rights = append(rights, "download")
				}
				if a.Allow(pathBuf, "write") {
					rights = append(rights, "write")
				}
				if a.Allow(pathBuf, "delete") {
					rights = append(rights, "delete")
				}
				entry.Rights = rights
				if !entry.Directory && canDownload {
					fileNames = append(fileNames, entry.Name)
				}
				filtered = append(filtered, entry)
			}
		}
		if counts := documents.Counts(l.root, in.Path, fileNames); len(counts) > 0 {
			for i := range filtered {
				if !filtered[i].Directory {
					filtered[i].Versions = counts[filtered[i].Name]
				}
			}
		}
		httpx.Send(w, 200, filtered)
	case "read":
		if !a.allow(in.Path, "download") {
			httpx.Deny(w)
			return
		}
		f, item, e := l.open(in.Path)
		if e != nil {
			result(w, nil, e)
			return
		}
		defer f.Close()
		if item.Size != in.Size {
			httpx.Fail(w, 409, "文件已改变，请刷新目录")
			return
		}
		attachment(w, item.Name)
		w.Header().Set("Content-Length", strconv.FormatInt(item.Size, 10))
		_, _ = copyWithContext(ctx, w, f)
	case "trash-list", "trash-entries", "trash-text", "trash-restore-to", "trash-purge", "trash-empty":
		s.trashAPI(w, r, a, in)
	case "restore":
		if a.Conservative() || a.Token || !a.allow(nil, "write") || !a.allow(nil, "delete") || !trash.ValidID(in.ID) {
			httpx.Deny(w)
			return
		}
		s.mutations.Lock()
		meta, e := trash.Inspect(l.root, in.ID)
		if e != nil {
			s.mutations.Unlock()
			result(w, nil, e)
			return
		}
		if !a.allow(meta.Path, "write") {
			s.mutations.Unlock()
			httpx.Deny(w)
			return
		}
		restored, e := trash.Restore(l.root, in.ID)
		s.mutations.Unlock()
		if e == nil {
			s.fileEvent(a, "restored", restored, nil)
		}
		result(w, true, e)
	case "mkdir", "trash":
		s.mutations.Lock()
		ev, e := s.mutate(ctx, a, action, in.Path, in.Destination)
		s.mutations.Unlock()
		if errors.Is(e, plugins.ErrDenied) {
			httpx.Deny(w)
			return
		}
		if e == nil && ev.kind != "" {
			s.fileEvent(a, ev.kind, ev.path, ev.to)
		}
		result(w, true, e)
	case "move":
		ev, e := s.moveLocal(ctx, a, in.Path, in.Destination)
		if errors.Is(e, plugins.ErrDenied) {
			httpx.Deny(w)
			return
		}
		if e == nil && ev.kind != "" {
			s.fileEvent(a, ev.kind, ev.path, ev.to)
		}
		result(w, true, e)
	case "import":
		ev, e := s.importLocal(ctx, a, in.Path, in.Destination)
		if errors.Is(e, plugins.ErrDenied) {
			httpx.Deny(w)
			return
		}
		if e == nil && ev.kind != "" {
			s.fileEvent(a, ev.kind, ev.path, ev.to)
		}
		result(w, true, e)
	default:
		httpx.Fail(w, 404, "未知操作")
	}
}

// Check the effective target, including the basename added when copying
// into a directory. Apply the same policy at submission, retry and execution.
func (a account) canMutate(op string, item plugins.Entry, path, to []string) bool {
	if len(path) == 0 || !a.allow(path, "read") || !fsroot.LocalPath(to) || (a.Conservative() && (item.Directory || op == "trash")) {
		return false
	}
	switch op {
	case "trash":
		return a.allow(path, "delete")
	case "move":
		return len(to) > 0 && a.allow(path, "delete") && a.allow(to, "write") && a.allow(path, "download") && a.allow(to, "download")
	case "import":
		return a.allow(path, "download") && a.allow(appendCopy(to, item.Name), "write")
	default:
		return false
	}
}

type pendingEvent struct {
	kind     string
	path, to []string
}

func (s *server) mutate(ctx context.Context, a account, op string, path, to []string) (pendingEvent, error) {
	if len(path) == 0 || !a.allow(path, "read") || !fsroot.LocalPath(to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	if op == "mkdir" {
		if !a.allow(path, "write") {
			return pendingEvent{}, plugins.ErrDenied
		}
		if e := a.local.Mkdir(path); e != nil {
			return pendingEvent{}, e
		}
		return pendingEvent{kind: "created", path: path}, nil
	}
	item, e := a.local.stat(path)
	if e != nil {
		return pendingEvent{}, e
	}
	if !a.canMutate(op, item, path, to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	switch op {
	case "trash":
		if e = a.local.Trash(path); e == nil {
			return pendingEvent{kind: "trashed", path: path}, nil
		}
	case "move":
		if e = a.local.MoveContext(ctx, path, to); e == nil {
			return pendingEvent{kind: "moved", path: path, to: to}, nil
		}
	case "import":
		dest := appendCopy(to, item.Name)
		if e = a.local.copy(ctx, path, to); e == nil {
			return pendingEvent{kind: "created", path: dest}, nil
		}
	default:
		return pendingEvent{}, plugins.ErrInvalid
	}
	return pendingEvent{}, e
}

// moveLocal validates move permissions unlocked and delegates to MoveWithLock
// so cross-mount EXDEV moves never hold s.mutations across slow file copies.
func (s *server) moveLocal(ctx context.Context, a account, path, to []string) (pendingEvent, error) {
	if len(path) == 0 || !a.allow(path, "read") || !fsroot.LocalPath(to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	item, e := a.local.stat(path)
	if e != nil {
		return pendingEvent{}, e
	}
	if !a.canMutate("move", item, path, to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	if e = a.local.MoveWithLock(ctx, path, to, "", &s.mutations); e != nil {
		return pendingEvent{}, e
	}
	return pendingEvent{kind: "moved", path: path, to: to}, nil
}

// importLocal stages the copy unlocked and acquires s.mutations only for the
// final atomic publication into the destination directory.
func (s *server) importLocal(ctx context.Context, a account, path, to []string) (pendingEvent, error) {
	if len(path) == 0 || !a.allow(path, "read") || !fsroot.LocalPath(to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	item, e := a.local.stat(path)
	if e != nil {
		return pendingEvent{}, e
	}
	if !a.canMutate("import", item, path, to) {
		return pendingEvent{}, plugins.ErrDenied
	}
	dest := appendCopy(to, item.Name)
	if e = a.local.copyItemWithLock(ctx, item, path, to, &s.mutations); e != nil {
		return pendingEvent{}, e
	}
	return pendingEvent{kind: "created", path: dest}, nil
}

func (l Local) copy(ctx context.Context, path, dest []string) error {
	return l.copyWithLock(ctx, path, dest, nil)
}

func (l Local) copyWithLock(ctx context.Context, path, dest []string, commitMu *sync.Mutex) error {
	item, e := l.stat(path)
	if e != nil {
		return e
	}
	return l.copyItemWithLock(ctx, item, path, dest, commitMu)
}

func (l Local) copyItemWithLock(ctx context.Context, item plugins.Entry, path, dest []string, commitMu *sync.Mutex) error {
	return l.copyToWithLock(ctx, item, path, dest, item.Name, commitMu, nil, nil, nil)
}

func (l Local) copyToWithLock(ctx context.Context, item plugins.Entry, path, dest []string, targetName string, commitMu *sync.Mutex, progress report, preCommit, postCommit func() error) error {
	if !item.Directory {
		f, st, e := l.open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		return l.publishWithHooks(ctx, dest, targetName, measuredReader(ctx, f, st, progress), st.Size, commitMu, preCommit, postCommit)
	}
	if !fsroot.LocalPath(appendCopy(dest, targetName)) {
		return plugins.ErrInvalid
	}
	if len(dest) >= len(path) && slices.Equal(dest[:len(path)], path) {
		return plugins.ErrInvalid
	}
	parent, e := l.directory(dest)
	if e != nil {
		return e
	}
	defer parent.Close()
	tmp := ".files-copy-" + randomID()
	if e = parent.Mkdir(tmp, 0700); e != nil {
		return e
	}
	defer parent.RemoveAll(tmp)
	staged, e := fsroot.Descend(parent, []string{tmp})
	if e != nil {
		return e
	}
	remaining := 100000
	e = l.copyContents(ctx, path, staged, len(dest)+1, &remaining, progress)
	closeErr := staged.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if commitMu != nil {
		commitMu.Lock()
	}
	e = ctx.Err()
	if e == nil && preCommit != nil {
		e = preCommit()
	}
	if e == nil {
		e = move(parent, tmp, parent, targetName)
	}
	if e == nil && postCommit != nil {
		e = postCommit()
	}
	if commitMu != nil {
		commitMu.Unlock()
	}
	return e
}

func (l Local) copyContents(ctx context.Context, path []string, stageDir *os.Root, depth int, remaining *int, progress report) error {
	entries, e := l.entries(ctx, path, true)
	if e != nil {
		return e
	}
	*remaining -= len(entries)
	if *remaining < 0 || len(entries) > 0 && depth >= 64 {
		return plugins.ErrInvalid
	}
	for i, item := range entries {
		part := progress.part(i, len(entries))
		if e = ctx.Err(); e != nil {
			return e
		}
		from := appendCopy(path, item.Name)
		if !fsroot.LocalPath(from) || !fsroot.LocalPath([]string{item.Name}) {
			return plugins.ErrInvalid
		}
		if item.Directory {
			if e = stageDir.Mkdir(item.Name, 0750); e != nil {
				return e
			}
			subDir, e := stageDir.OpenRoot(item.Name)
			if e != nil {
				return e
			}
			e = l.copyContents(ctx, from, subDir, depth+1, remaining, part)
			closeErr := subDir.Close()
			if e != nil {
				return e
			}
			if closeErr != nil {
				return closeErr
			}
		} else {
			if e = l.copyStagedFile(ctx, from, stageDir, item.Name, part); e != nil {
				return e
			}
		}
	}
	return nil
}

func (l Local) copyStagedFile(ctx context.Context, from []string, stageDir *os.Root, name string, progress report) error {
	src, st, e := l.open(from)
	if e != nil {
		return e
	}
	defer src.Close()
	dst, e := stageDir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	n, copyErr := copyWithContext(ctx, dst, measuredReader(ctx, src, st, progress))
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != st.Size {
		return plugins.ErrInvalid
	}
	return nil
}

func attachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
}
func (a account) searchAllow(content bool) func([]string) bool {
	if a.Admin && !a.Conservative() {
		return nil
	}
	return func(p []string) bool {
		return a.allow(p, "read") && (!content || a.allow(p, "download"))
	}
}

func nonNilHits(hits []library.Hit) []library.Hit {
	if hits == nil {
		return []library.Hit{}
	}
	return hits
}

func searchQueryMessage(err error) string {
	if msg, ok := library.UserMessage(err); ok {
		return msg
	}
	if errors.Is(err, path.ErrBadPattern) {
		return "通配符格式无效"
	}
	if err != nil {
		return err.Error()
	}
	return "请输入有效的搜索词"
}

func searchFail(w http.ResponseWriter, err error) {
	if msg, ok := library.UserMessage(err); ok {
		httpx.Fail(w, 422, msg)
		return
	}
	if errors.Is(err, path.ErrBadPattern) {
		httpx.Fail(w, 422, "通配符格式无效")
		return
	}
	result(w, nil, err)
}

func hasDotSegment(parts []string) bool {
	for _, seg := range parts {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

type libraryInput struct {
	Path, Destination  []string
	Paths              [][]string
	Query, Password    string
	Content, Recursive bool
	Detailed           bool
	Provider           string
	Location           string
}

func (s *server) library(w http.ResponseWriter, r *http.Request, a account) {
	var in libraryInput
	if !httpx.Decode(r, &in) || !fsroot.LocalPath(in.Destination) {
		httpx.BadInput(w)
		return
	}
	ctx, root, action := r.Context(), a.local.root, r.PathValue("action")
	switch action {
	case "search":
		s.handleSearch(w, r, a, in)
		return
	case "search-stream":
		s.handleSearchStream(w, r, a, in)
		return
	case "search-status":
		if !fsroot.LocalPath(in.Path) {
			httpx.BadInput(w)
			return
		}
		if !a.allow(in.Path, "read") {
			httpx.Deny(w)
			return
		}
		st := s.searchIndex.Status()
		if !a.Admin {
			st.Indexed = 0
			st.LastError = ""
		}
		httpx.Send(w, 200, st)
		return
	case "search-reindex":
		if !a.adminBrowser() {
			httpx.Deny(w)
			return
		}
		s.searchIndex.TriggerReindex()
		httpx.Send(w, 200, s.searchIndex.Status())
		return
	}
	if !fsroot.LocalPath(in.Path) {
		httpx.BadInput(w)
		return
	}
	if !a.allow(in.Path, "read") {
		httpx.Deny(w)
		return
	}
	switch action {
	case "stat":
		if in.Recursive && a.Conservative() {
			httpx.Deny(w)
			return
		}
		d, e := library.Stat(ctx, root, in.Path, in.Recursive)
		if !a.Admin {
			d.Free = 0
			d.Total = 0
			d.Owner = ""
		}
		result(w, d, e)
	case "archive", "extract":
		if !a.allow(in.Path, "download") {
			httpx.Deny(w)
			return
		}
		if action == "archive" {
			items, e := library.ArchiveWithPassword(ctx, root, in.Path, in.Password)
			if msg, ok := library.UserMessage(e); ok {
				httpx.Fail(w, 422, msg)
				return
			}
			result(w, items, e)
			return
		}
		if a.Conservative() || len(in.Destination) == 0 || !a.allow(in.Destination, "write") {
			httpx.Deny(w)
			return
		}
		e := library.ExtractWithPassword(ctx, root, in.Path, in.Destination, in.Password)
		if msg, ok := library.UserMessage(e); ok {
			httpx.Fail(w, 422, msg)
			return
		}
		if e == nil {
			s.fileEvent(a, "created", in.Destination, nil)
		}
		result(w, true, e)
	case "zip":
		if len(in.Paths) == 0 || len(in.Paths) > 500 {
			httpx.Deny(w)
			return
		}
		for _, path := range in.Paths {
			if len(path) == 0 || !a.allow(path, "download") {
				httpx.Deny(w)
				return
			}
			if _, e := a.local.stat(path); e != nil {
				httpx.BadInput(w)
				return
			}
		}
		a.streamZip(w, ctx, in.Paths, "Files.zip")
	default:
		httpx.Fail(w, 404, "未知操作")
	}
}

type searchStreamStatus struct {
	Type     string `json:"type"`
	Indexing bool   `json:"indexing"`
	Indexed  int    `json:"indexed"`
	Scanned  int    `json:"scanned"`
}

type searchStreamHits struct {
	Type    string        `json:"type"`
	Hits    []library.Hit `json:"hits"`
	Replace bool          `json:"replace"`
}

type searchStreamDone struct {
	Type           string `json:"type"`
	Total          int    `json:"total"`
	Truncated      bool   `json:"truncated"`
	TruncateReason string `json:"truncateReason,omitempty"`
	Indexing       bool   `json:"indexing"`
	Indexed        int    `json:"indexed"`
	Scanned        int    `json:"scanned"`
	ElapsedMs      int64  `json:"elapsedMs"`
}

type searchStreamError struct {
	Type  string `json:"type"`
	Error string `json:"error"`
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request, a account, in libraryInput) {
	ctx := r.Context()
	switch in.Provider {
	case "", "local":
		if !fsroot.LocalPath(in.Path) {
			httpx.BadInput(w)
			return
		}
		if !a.allow(in.Path, "read") || (in.Content && !a.allow(in.Path, "download")) {
			httpx.Deny(w)
			return
		}
		if _, err := library.ParseQuery(in.Query); err != nil {
			httpx.Fail(w, 422, searchQueryMessage(err))
			return
		}
		if in.Content {
			releaseHeavy, ok := s.acquireHeavySlot()
			if !ok {
				httpx.Fail(w, 429, "请求较多，请稍后重试")
				return
			}
			defer releaseHeavy()
		}
		res, err := s.searchIndex.Search(ctx, a.local.root, library.SearchOptions{
			RootPrefix: a.Root,
			Dir:        in.Path,
			Query:      in.Query,
			Content:    in.Content,
			Allow:      a.searchAllow(in.Content),
		})
		if err != nil {
			searchFail(w, err)
			return
		}
		res.Hits = nonNilHits(res.Hits)
		if !a.Admin {
			res.Indexed = 0
		}
		if in.Detailed {
			httpx.Send(w, 200, res)
			return
		}
		httpx.Send(w, 200, res.Hits)
	case "veracrypt":
		if !a.adminBrowser() {
			httpx.Deny(w)
			return
		}
		if in.Location == "" || !fsroot.ValidPath(in.Path) {
			httpx.BadInput(w)
			return
		}
		mv, ok := s.vaults.Get(a.Username, in.Location)
		if !ok {
			httpx.Fail(w, 409, "加密卷未挂载或已自动锁定，请重新挂载")
			return
		}
		if _, err := library.ParseQuery(in.Query); err != nil {
			httpx.Fail(w, 422, searchQueryMessage(err))
			return
		}
		if in.Content {
			releaseHeavy, ok := s.acquireHeavySlot()
			if !ok {
				httpx.Fail(w, 429, "请求较多，请稍后重试")
				return
			}
			defer releaseHeavy()
		}
		res, err := s.searchVault(ctx, mv, library.SearchOptions{
			Dir:     in.Path,
			Query:   in.Query,
			Content: in.Content,
		})
		if err != nil {
			searchFail(w, err)
			return
		}
		res.Hits = nonNilHits(res.Hits)
		if in.Detailed {
			httpx.Send(w, 200, res)
			return
		}
		httpx.Send(w, 200, res.Hits)
	default:
		httpx.BadInput(w)
	}
}

func (s *server) handleSearchStream(w http.ResponseWriter, r *http.Request, a account, in libraryInput) {
	var mv *mountedVault
	switch in.Provider {
	case "", "local":
		if !fsroot.LocalPath(in.Path) {
			httpx.BadInput(w)
			return
		}
		if !a.allow(in.Path, "read") || (in.Content && !a.allow(in.Path, "download")) {
			httpx.Deny(w)
			return
		}
		if hasDotSegment(in.Path) {
			httpx.Fail(w, 422, "路径或文件类型不受支持")
			return
		}
		if len(in.Path) > 0 {
			d, err := a.local.directory(in.Path)
			if err != nil {
				searchFail(w, err)
				return
			}
			d.Close()
		}
	case "veracrypt":
		if !a.adminBrowser() {
			httpx.Deny(w)
			return
		}
		if in.Location == "" || !fsroot.ValidPath(in.Path) {
			httpx.BadInput(w)
			return
		}
		var ok bool
		mv, ok = s.vaults.Get(a.Username, in.Location)
		if !ok {
			httpx.Fail(w, 409, "加密卷未挂载或已自动锁定，请重新挂载")
			return
		}
		if len(in.Path) > 0 {
			st, err := mv.fs.Stat(in.Path)
			if err != nil {
				vaultError(w, err)
				return
			}
			if !st.Directory {
				httpx.BadInput(w)
				return
			}
		}
	default:
		httpx.BadInput(w)
		return
	}

	if _, err := library.ParseQuery(in.Query); err != nil {
		httpx.Fail(w, 422, searchQueryMessage(err))
		return
	}

	if in.Content {
		releaseHeavy, ok := s.acquireHeavySlot()
		if !ok {
			httpx.Fail(w, 429, "请求较多，请稍后重试")
			return
		}
		defer releaseHeavy()
	}

	ctx := r.Context()
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	var writeMu sync.Mutex
	writeEvent := func(ev any) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return
		}
		b = append(b, '\n')
		_, _ = w.Write(b)
		_ = rc.Flush()
	}

	var streamedHits atomic.Bool
	opts := library.SearchOptions{
		RootPrefix: a.Root,
		Dir:        in.Path,
		Query:      in.Query,
		Content:    in.Content,
		Allow:      a.searchAllow(in.Content),
		OnProgress: func(p library.SearchProgress) {
			indexed := p.Indexed
			if mv == nil && !a.Admin {
				indexed = 0
			}
			writeEvent(searchStreamStatus{
				Type:     "status",
				Indexing: p.Indexing,
				Indexed:  indexed,
				Scanned:  p.Scanned,
			})
		},
		OnHits: func(hits []library.Hit, replace bool) {
			streamedHits.Store(true)
			writeEvent(searchStreamHits{
				Type:    "hits",
				Hits:    nonNilHits(hits),
				Replace: replace,
			})
		},
	}

	var (
		res library.SearchResult
		err error
	)
	if mv != nil {
		res, err = s.searchVault(ctx, mv, opts)
	} else {
		res, err = s.searchIndex.Search(ctx, a.local.root, opts)
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		msg := "搜索失败，请稍后重试"
		if m, ok := library.UserMessage(err); ok {
			msg = m
		}
		writeEvent(searchStreamError{
			Type:  "error",
			Error: msg,
		})
		return
	}
	if !streamedHits.Load() {
		writeEvent(searchStreamHits{
			Type:    "hits",
			Hits:    nonNilHits(res.Hits),
			Replace: true,
		})
	}
	indexed := res.Indexed
	if mv == nil && !a.Admin {
		indexed = 0
	}
	writeEvent(searchStreamDone{
		Type:           "done",
		Total:          res.Total,
		Truncated:      res.Truncated,
		TruncateReason: res.TruncateReason,
		Indexing:       res.Indexing,
		Indexed:        indexed,
		Scanned:        res.Scanned,
		ElapsedMs:      res.ElapsedMs,
	})
}

type zipResponse struct {
	http.ResponseWriter
	sent bool
}

func (z *zipResponse) Write(b []byte) (int, error) { z.sent = true; return z.ResponseWriter.Write(b) }

func (a account) streamZip(w http.ResponseWriter, ctx context.Context, paths [][]string, name string) {
	attachment(w, name)
	w.Header().Set("Content-Type", "application/zip")
	out := &zipResponse{ResponseWriter: w}
	allow := func(path []string) bool { return a.allow(path, "download") }
	if e := library.ZipAllowed(ctx, a.local.root, paths, out, allow); e != nil {
		if out.sent {
			panic(http.ErrAbortHandler)
		}
		w.Header().Del("Content-Disposition")
		result(w, nil, e)
	}
}

func (s *server) media(w http.ResponseWriter, r *http.Request) {
	a, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	defer a.local.root.Close()
	if prov := r.URL.Query().Get("provider"); prov != "" {
		if prov == "veracrypt" {
			s.vaultMedia(w, r, a)
		} else {
			s.remoteMedia(w, r, a, prov)
		}
		return
	}
	var path []string
	if json.Unmarshal([]byte(r.URL.Query().Get("path")), &path) != nil || len(path) == 0 || !fsroot.LocalPath(path) {
		httpx.BadInput(w)
		return
	}
	if !a.allow(path, "download") {
		httpx.Deny(w)
		return
	}
	if r.PathValue("action") == "download" {
		if entry, err := a.local.stat(path); err == nil && entry.Directory {
			a.streamZip(w, r.Context(), [][]string{path}, entry.Name+".zip")
			return
		}
	}
	f, item, e := a.local.open(path)
	if e != nil {
		httpx.Fail(w, 404, "文件不存在")
		return
	}
	defer f.Close()
	name := item.Name
	ctx := r.Context()
	switch r.PathValue("action") {
	case "download", "stream":
		if r.PathValue("action") == "download" {
			attachment(w, name)
		} else {
			kind := safeMedia(f, name)
			if kind == "" {
				httpx.Fail(w, 415, "不支持的媒体格式")
				return
			}
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Content-Security-Policy", mediaCSP(kind))
		}
		st, e := f.Stat()
		if e != nil {
			httpx.Fail(w, 404, "文件无法读取")
			return
		}
		http.ServeContent(w, r, name, st.ModTime(), f)
	case "transcode":
		if safeMedia(f, name) == "" {
			httpx.Fail(w, 415, "不支持的媒体格式")
			return
		}
		var startSec float64
		if raw := r.URL.Query().Get("t"); raw != "" {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || v < 0 || v > 86400 {
				httpx.BadInput(w)
				return
			}
			startSec = v
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'; base-uri 'none'")
		out := &zipResponse{ResponseWriter: w}
		if e := media.Transcode(ctx, f, name, startSec, out); e != nil && !out.sent {
			httpx.Fail(w, 422, "无法转码播放此媒体文件")
		}
	case "info":
		data, e := media.Inspect(ctx, f, name)
		result(w, data, e)
	case "thumbnail", "subtitle":
		var data []byte
		mimeType := "image/png"
		if r.PathValue("action") == "thumbnail" {
			etag := `"` + item.Version + `"`
			cacheControl := "private, max-age=3600"
			if item.Version != "" && r.URL.Query().Get("v") == item.Version {
				cacheControl = "private, max-age=86400, immutable"
			}
			if r.Header.Get("If-None-Match") == etag {
				w.Header().Set("Cache-Control", cacheControl)
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if cached, ok := media.ReadThumbCache(f, name); ok {
				w.Header().Set("Cache-Control", cacheControl)
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Type", detectThumbMIME(cached))
				w.Write(cached)
				return
			}
			data, e = media.Thumbnail(ctx, f, name)
			if e == nil {
				mimeType = detectThumbMIME(data)
			} else if ctx.Err() == nil && a.adminBrowser() {
				data, mimeType, e = s.pluginThumbnail(ctx, a, plugins.RequestLocale(r), path, item, f)
			}
			if e == nil {
				w.Header().Set("Cache-Control", cacheControl)
				w.Header().Set("ETag", etag)
			}
		} else {
			track, err := strconv.Atoi(r.URL.Query().Get("track"))
			if err != nil {
				httpx.BadInput(w)
				return
			}
			data, e = media.Subtitle(ctx, f, name, track)
			mimeType = "text/vtt; charset=utf-8"
		}
		if e != nil {
			httpx.Fail(w, 422, "无法读取媒体轨道或缩略图")
			return
		}
		w.Header().Set("Content-Type", mimeType)
		w.Write(data)
	default:
		httpx.Fail(w, 404, "接口不存在")
	}
}

func detectThumbMIME(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	}
	switch t := http.DetectContentType(data); t {
	case "image/png", "image/jpeg", "image/webp":
		return t
	default:
		return "image/png"
	}
}

func (s *server) pluginThumbnail(ctx context.Context, a account, locale string, path []string, item plugins.Entry, f *os.File) ([]byte, string, error) {
	if !a.adminBrowser() {
		return nil, "", plugins.ErrDenied
	}
	if locale == "" {
		locale = "zh-CN"
	}
	ext := itemExt(item.Name, item.Directory)
	if ext == "" {
		return nil, "", plugins.ErrInvalid
	}
	app, ok, err := s.apps.ThumbnailPlugin(ctx, a.Username, ext)
	if err != nil || !ok {
		return nil, "", plugins.ErrInvalid
	}
	prog, life, release, err := s.apps.Acquire(ctx, a.Username, app.ID, app.Revision)
	if err != nil {
		return nil, "", err
	}
	defer release()
	callCtx, cancel := context.WithTimeout(life, 15*time.Second)
	defer cancel()
	locCtx, err := s.locationContext(callCtx, a, "local", "")
	if err != nil {
		return nil, "", err
	}
	data := s.apps.Data(a.Username, app.ID, app.Revision)
	var profile map[string]string
	if !app.Provider && len(app.Fields) > 0 {
		if locs, err := data.Locations(callCtx); err == nil {
			for _, l := range locs {
				if l.ID == "settings" {
					profile = l.Profile
					break
				}
			}
		}
	}
	dir := []string{}
	if len(path) > 1 {
		dir = append([]string(nil), path[:len(path)-1]...)
	}
	entry := item
	entry.Rights = a.rights(path)
	req := sdk.Request{
		Hook:      "onThumbnail",
		User:      a.Username,
		Locale:    locale,
		Location:  locCtx,
		Directory: dir,
		Items:     []sdk.Item{{Entry: entry, Path: path, Ext: ext}},
		Profile:   profile,
	}
	res, err := prog.Call(callCtx, req, s.services(a, app.ID, req, data, nil, app.Revision))
	if err != nil || res.Thumbnail == "" {
		if err != nil {
			logPluginFailure(err)
			return nil, "", err
		}
		return nil, "", plugins.ErrInvalid
	}
	mimeType, raw, err := formats.DecodeDataURL(res.Thumbnail)
	if err != nil || len(raw) == 0 {
		return nil, "", plugins.ErrInvalid
	}
	switch mimeType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return nil, "", plugins.ErrInvalid
	}
	media.WriteThumbCache(f, item.Name, raw)
	return raw, mimeType, nil
}
func safeMediaExt(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".pdf" {
		return "application/pdf"
	}
	return map[string]string{
		".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".bmp": "image/bmp",
		".mp4": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mkv": "video/x-matroska", ".mov": "video/quicktime", ".m4v": "video/mp4", ".3gp": "video/3gpp",
		".ts": "video/mp2t", ".m2ts": "video/mp2t", ".flv": "video/x-flv",
		".avi": "video/x-msvideo", ".wmv": "video/x-ms-wmv", ".mpg": "video/mpeg", ".mpeg": "video/mpeg",
		".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".opus": "audio/ogg", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".wav": "audio/wav", ".flac": "audio/flac", ".wma": "audio/x-ms-wma", ".mka": "audio/x-matroska",
	}[ext]
}

func (s *server) vaultMedia(w http.ResponseWriter, r *http.Request, a account) {
	if !a.adminBrowser() {
		httpx.Deny(w)
		return
	}
	locID := r.URL.Query().Get("location")
	var path []string
	if locID == "" || json.Unmarshal([]byte(r.URL.Query().Get("path")), &path) != nil || len(path) == 0 || !fsroot.ValidPath(path) {
		httpx.BadInput(w)
		return
	}
	mv, ok := s.vaults.Get(a.Username, locID)
	if !ok {
		httpx.Fail(w, 409, "加密卷未挂载")
		return
	}
	fr, err := mv.fs.OpenFile(path)
	if err != nil {
		httpx.Fail(w, 404, "文件不存在")
		return
	}
	name := fr.Name()
	switch r.PathValue("action") {
	case "download":
		attachment(w, name)
		http.ServeContent(w, r, name, fr.ModTime(), fr)
	case "stream":
		kind := safeMediaExt(name)
		if kind == "" {
			httpx.Fail(w, 415, "不支持的媒体格式")
			return
		}
		if kind == "application/pdf" {
			var magic [5]byte
			n, _ := fr.Read(magic[:])
			_, _ = fr.Seek(0, io.SeekStart)
			if n < 5 || string(magic[:]) != "%PDF-" {
				httpx.Fail(w, 415, "不支持的媒体格式")
				return
			}
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Content-Security-Policy", mediaCSP(kind))
		http.ServeContent(w, r, name, fr.ModTime(), fr)
	default:
		httpx.Fail(w, 422, "加密卷暂不支持服务端转码或缩略图")
	}
}

func mediaCSP(kind string) string {
	if kind == "application/pdf" {
		return "default-src 'none'; object-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; base-uri 'none'"
	}
	return "default-src 'none'; frame-ancestors 'self'; base-uri 'none'"
}

func safeMedia(f *os.File, name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".pdf" {
		b := make([]byte, 5)
		if _, e := f.ReadAt(b, 0); e == nil && string(b) == "%PDF-" {
			return "application/pdf"
		}
		return ""
	}
	return map[string]string{
		".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".bmp": "image/bmp",
		".mp4": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mkv": "video/x-matroska", ".mov": "video/quicktime", ".m4v": "video/mp4", ".3gp": "video/3gpp",
		".ts": "video/mp2t", ".m2ts": "video/mp2t", ".flv": "video/x-flv",
		".avi": "video/x-msvideo", ".wmv": "video/x-ms-wmv", ".mpg": "video/mpeg", ".mpeg": "video/mpeg",
		".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".opus": "audio/ogg", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".wav": "audio/wav", ".flac": "audio/flac", ".wma": "audio/x-ms-wma", ".mka": "audio/x-matroska",
	}[ext]
}
