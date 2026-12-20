package main

import (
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

	"github.com/CorrectRoadH/Files/internal/documents"
	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/internal/media"
	"github.com/CorrectRoadH/Files/plugins"
)

func (s *server) upload(w http.ResponseWriter, r *http.Request, a account) {
	dir := r.URL.Query()["dir"]
	name := r.URL.Query().Get("name")
	path := appendCopy(dir, name)
	if !localPath(path) {
		badInput(w)
		return
	}
	if !a.allow(path, "write") {
		deny(w)
		return
	}
	const maxUpload = 16 << 30
	err := a.local.publish(r.Context(), dir, name, http.MaxBytesReader(w, r.Body, maxUpload), r.ContentLength)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		fail(w, 413, "文件超过 16 GiB")
		return
	}
	if err == nil {
		s.fileEvent(a, "created", path, nil)
	}
	result(w, true, err)
}

func (s *server) localAPI(w http.ResponseWriter, r *http.Request, a account, in plugins.Input) {
	ctx, action := r.Context(), r.PathValue("action")
	if !localPath(in.Path) {
		badInput(w)
		return
	}
	if !a.allow(in.Path, "read") {
		deny(w)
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
		for _, entry := range entries {
			path := appendCopy(in.Path, entry.Name)
			if !a.allow(path, "read") {
				continue
			}
			entry.Rights = a.rights(path)
			if !entry.Directory && a.allow(path, "download") {
				entry.Versions = documents.Count(l.root, path)
			}
			filtered = append(filtered, entry)
		}
		send(w, 200, filtered)
	case "read":
		if !a.allow(in.Path, "download") {
			deny(w)
			return
		}
		f, item, e := l.open(in.Path)
		if e != nil {
			result(w, nil, e)
			return
		}
		defer f.Close()
		if item.Size != in.Size {
			fail(w, 409, "文件已改变，请刷新目录")
			return
		}
		attachment(w, item.Name)
		w.Header().Set("Content-Length", strconv.FormatInt(item.Size, 10))
		io.Copy(w, f)
	case "trash-list", "trash-entries", "trash-text", "trash-restore-to", "trash-purge", "trash-empty":
		s.trashAPI(w, r, a, in)
	case "restore":
		if a.Conservative() || a.Token || !a.allow(nil, "write") || !a.allow(nil, "delete") || !trashID.MatchString(in.ID) {
			deny(w)
			return
		}
		s.mutations.Lock()
		slot, e := descend(l.root, []string{trashName, in.ID})
		if e != nil {
			s.mutations.Unlock()
			result(w, nil, e)
			return
		}
		meta, e := trashRecord(slot, in.ID)
		slot.Close()
		if e != nil || !a.allow(meta.Path, "write") {
			s.mutations.Unlock()
			deny(w)
			return
		}
		e = l.Restore(in.ID)
		s.mutations.Unlock()
		if e == nil {
			s.fileEvent(a, "restored", meta.Path, nil)
		}
		result(w, true, e)
	case "mkdir", "move", "trash", "import":
		s.mutations.Lock()
		ev, e := s.mutate(ctx, a, action, in.Path, in.Destination)
		s.mutations.Unlock()
		if errors.Is(e, plugins.ErrDenied) {
			deny(w)
			return
		}
		if e == nil && ev.kind != "" {
			s.fileEvent(a, ev.kind, ev.path, ev.to)
		}
		result(w, true, e)
	default:
		fail(w, 404, "未知操作")
	}
}

// Check the effective target, including the basename added when copying
// into a directory. Apply the same policy at submission, retry and execution.
func (a account) canMutate(op string, item plugins.Entry, path, to []string) bool {
	if len(path) == 0 || !a.allow(path, "read") || !localPath(to) || (a.Conservative() && (item.Directory || op == "trash")) {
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
	if len(path) == 0 || !a.allow(path, "read") || !localPath(to) {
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
		if e = a.local.Move(path, to); e == nil {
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

func (l Local) copy(ctx context.Context, path, dest []string) error {
	item, e := l.stat(path)
	if e != nil {
		return e
	}
	if !item.Directory {
		f, st, e := l.open(path)
		if e != nil {
			return e
		}
		defer f.Close()
		return l.publish(ctx, dest, item.Name, f, st.Size)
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
	staged, e := descend(parent, []string{tmp})
	if e != nil {
		return e
	}
	defer staged.Close()
	remaining := 100000
	if e = l.copyContents(ctx, path, Local{staged}, nil, len(dest)+1, &remaining); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return move(parent, tmp, parent, item.Name)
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
	if !decode(r, &in) || !localPath(in.Path) || !localPath(in.Destination) {
		badInput(w)
		return
	}
	ctx, root, action := r.Context(), a.local.root, r.PathValue("action")
	if !a.allow(in.Path, "read") {
		deny(w)
		return
	}
	switch action {
	case "search":
		hits, e := library.Search(ctx, root, in.Path, in.Query, in.Content, func(path []string) bool { return a.allow(path, "read") && (!in.Content || a.allow(path, "download")) })
		result(w, hits, e)
	case "stat":
		if in.Recursive && a.Conservative() {
			deny(w)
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
			deny(w)
			return
		}
		if action == "archive" {
			items, e := library.ArchiveWithPassword(ctx, root, in.Path, in.Password)
			if errors.Is(e, library.ErrPasswordRequired) {
				fail(w, 422, e.Error())
				return
			}
			result(w, items, e)
			return
		}
		if a.Conservative() || len(in.Destination) == 0 || !a.allow(in.Destination, "write") {
			deny(w)
			return
		}
		e := library.ExtractWithPassword(ctx, root, in.Path, in.Destination, in.Password)
		if errors.Is(e, library.ErrPasswordRequired) {
			fail(w, 422, e.Error())
			return
		}
		if e == nil {
			s.fileEvent(a, "created", in.Destination, nil)
		}
		result(w, true, e)
	case "zip":
		if a.Conservative() || len(in.Paths) == 0 || len(in.Paths) > 500 {
			deny(w)
			return
		}
		for _, path := range in.Paths {
			if len(path) == 0 || !a.allow(path, "download") {
				deny(w)
				return
			}
			if _, e := a.local.stat(path); e != nil {
				badInput(w)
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
		fail(w, 404, "未知操作")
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
	var path []string
	if json.Unmarshal([]byte(r.URL.Query().Get("path")), &path) != nil || len(path) == 0 || !localPath(path) {
		badInput(w)
		return
	}
	if !a.allow(path, "download") {
		deny(w)
		return
	}
	f, item, e := a.local.open(path)
	if e != nil {
		fail(w, 404, "文件不存在")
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
				fail(w, 415, "不支持的媒体格式")
				return
			}
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'; base-uri 'none'")
		}
		st, e := f.Stat()
		if e != nil {
			fail(w, 404, "文件无法读取")
			return
		}
		http.ServeContent(w, r, name, st.ModTime(), f)
	case "transcode":
		if safeMedia(f, name) == "" {
			fail(w, 415, "不支持的媒体格式")
			return
		}
		var startSec float64
		if raw := r.URL.Query().Get("t"); raw != "" {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || v < 0 || v > 86400 {
				badInput(w)
				return
			}
			startSec = v
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'; base-uri 'none'")
		out := &zipResponse{ResponseWriter: w}
		if e := media.Transcode(ctx, f, name, startSec, out); e != nil && !out.sent {
			fail(w, 422, "无法转码播放此媒体文件")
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
			data, e = media.Thumbnail(ctx, f, name)
			if e == nil {
				w.Header().Set("Cache-Control", "private, max-age=3600")
				w.Header().Set("ETag", etag)
			}
		} else {
			track, err := strconv.Atoi(r.URL.Query().Get("track"))
			if err != nil {
				badInput(w)
				return
			}
			data, e = media.Subtitle(ctx, f, name, track)
			mimeType = "text/vtt; charset=utf-8"
		}
		if e != nil {
			fail(w, 422, "无法读取媒体轨道或缩略图")
			return
		}
		w.Header().Set("Content-Type", mimeType)
		w.Write(data)
	default:
		fail(w, 404, "接口不存在")
	}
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
