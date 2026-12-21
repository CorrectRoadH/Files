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
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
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
		for _, entry := range entries {
			path := appendCopy(in.Path, entry.Name)
			if !a.allow(path, "read") {
				continue
			}
			entry.Rights = a.rights(path)
			if !entry.Directory && a.allow(path, "download") {
				fileNames = append(fileNames, entry.Name)
			}
			filtered = append(filtered, entry)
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
		io.Copy(w, f)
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
	return l.copyToWithLock(ctx, item, path, dest, item.Name, commitMu, nil, nil)
}

func (l Local) copyToWithLock(ctx context.Context, item plugins.Entry, path, dest []string, targetName string, commitMu *sync.Mutex, preCommit, postCommit func() error) error {
	if !item.Directory {
		f, st, e := l.open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		return l.publishWithHooks(ctx, dest, targetName, f, st.Size, commitMu, preCommit, postCommit)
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
	defer staged.Close()
	remaining := 100000
	if e = l.copyContents(ctx, path, Local{staged}, nil, len(dest)+1, &remaining); e != nil {
		return e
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
func (l Local) copyContents(ctx context.Context, path []string, staged Local, rel []string, depth int, remaining *int) error {
	entries, e := l.entries(ctx, path, true)
	if e != nil {
		return e
	}
	*remaining -= len(entries)
	if *remaining < 0 || len(entries) > 0 && depth >= 64 {
		return plugins.ErrInvalid
	}
	for _, item := range entries {
		from, to := appendCopy(path, item.Name), appendCopy(rel, item.Name)
		if item.Directory {
			if e = staged.Mkdir(to); e != nil {
				return e
			}
			if e = l.copyContents(ctx, from, staged, to, depth+1, remaining); e != nil {
				return e
			}
		} else {
			f, st, e := l.open(from)
			if e != nil {
				return e
			}
			e = staged.publish(ctx, rel, item.Name, f, st.Size)
			f.Close()
			if e != nil {
				return e
			}
		}
	}
	return nil
}

func attachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
}
func (s *server) library(w http.ResponseWriter, r *http.Request, a account) {
	var in struct {
		Path, Destination  []string
		Paths              [][]string
		Query, Password    string
		Content, Recursive bool
	}
	if !httpx.Decode(r, &in) || !fsroot.LocalPath(in.Path) || !fsroot.LocalPath(in.Destination) {
		httpx.BadInput(w)
		return
	}
	ctx, root, action := r.Context(), a.local.root, r.PathValue("action")
	if !a.allow(in.Path, "read") {
		httpx.Deny(w)
		return
	}
	switch action {
	case "search":
		hits, e := library.Search(ctx, root, in.Path, in.Query, in.Content, func(path []string) bool { return a.allow(path, "read") && (!in.Content || a.allow(path, "download")) })
		result(w, hits, e)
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
		if a.Conservative() || len(in.Paths) == 0 || len(in.Paths) > 500 {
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
		attachment(w, "Files.zip")
		w.Header().Set("Content-Type", "application/zip")
		out := &zipResponse{ResponseWriter: w}
		if e := library.Zip(ctx, root, in.Paths, out); e != nil {
			if out.sent {
				panic(http.ErrAbortHandler)
			}
			w.Header().Del("Content-Disposition")
			result(w, nil, e)
		}
	default:
		httpx.Fail(w, 404, "未知操作")
	}
}

type zipResponse struct {
	http.ResponseWriter
	sent bool
}

func (z *zipResponse) Write(b []byte) (int, error) { z.sent = true; return z.ResponseWriter.Write(b) }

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
			if r.Header.Get("If-None-Match") == etag {
				w.Header().Set("Cache-Control", "private, max-age=3600")
				w.Header().Set("ETag", etag)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if cached, ok := media.ReadThumbCache(f, name); ok {
				w.Header().Set("Cache-Control", "private, max-age=3600")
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
				w.Header().Set("Cache-Control", "private, max-age=3600")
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
