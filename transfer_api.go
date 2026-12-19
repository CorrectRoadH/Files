package main

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/CorrectRoadH/Files/internal/trash"
	"github.com/CorrectRoadH/Files/internal/uploads"
	"github.com/CorrectRoadH/Files/plugins"
)

func (s *server) chunks(w http.ResponseWriter, r *http.Request, a account) {
	ctx := r.Context()
	var in struct {
		ID           string
		Dir, RelPath []string
		Size         int64
	}
	op := r.PathValue("action")
	if op != "chunk" && !decode(r, &in) {
		badInput(w)
		return
	}
	var out any
	var err error
	switch op {
	case "create":
		path := slices.Concat(in.Dir, in.RelPath)
		if !a.allow(path, "write") {
			deny(w)
			return
		}
		out, err = s.uploads.Create(a.Username, a.Root, in.Dir, in.RelPath, in.Size)
	case "chunk":
		offset, e := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		if e != nil || offset < 0 {
			badInput(w)
			return
		}
		out, err = s.uploads.Append(ctx, a.Username, a.Root, r.URL.Query().Get("id"), offset, http.MaxBytesReader(w, r.Body, 8<<20))
	case "status":
		out, err = s.uploads.Status(a.Username, a.Root, in.ID)
	case "cancel":
		err = s.uploads.Cancel(a.Username, a.Root, in.ID)
		out = true
	case "complete":
		var path []string
		path, err = s.uploads.Complete(ctx, a.Username, a.Root, a.local.root, in.ID, a.allow)
		if err == nil {
			s.fileEvent(a, "created", path, nil)
		}
		out = path
	default:
		badInput(w)
		return
	}
	if errors.Is(err, uploads.ErrOffsetMismatch) || errors.Is(err, uploads.ErrIncomplete) {
		fail(w, 409, "进度已变化，请继续上传")
		return
	}
	if errors.Is(err, uploads.ErrNotFound) {
		fail(w, 404, "上传会话不存在或已过期")
		return
	}
	result(w, out, err)
}

func (s *server) trashAPI(w http.ResponseWriter, r *http.Request, a account, in plugins.Input) {
	if a.Conservative() || !a.allow(nil, "delete") || a.Token {
		deny(w)
		return
	}
	root, ctx := a.local.root, r.Context()
	switch r.PathValue("action") {
	case "trash-list":
		list, e := trash.List(ctx, root)
		result(w, list, e)
	case "trash-entries":
		if !a.allow(nil, "download") {
			deny(w)
			return
		}
		list, e := trash.ListEntries(ctx, root, in.ID, in.Path)
		result(w, list, e)
	case "trash-text":
		if !a.allow(nil, "download") {
			deny(w)
			return
		}
		text, e := trash.ReadText(ctx, root, in.ID, in.Path)
		result(w, map[string]string{"text": text}, e)
	case "trash-purge":
		s.mutations.Lock()
		e := trash.Purge(ctx, root, in.ID)
		s.mutations.Unlock()
		result(w, true, e)
	case "trash-empty":
		s.mutations.Lock()
		outcome, e := trash.Empty(ctx, root)
		s.mutations.Unlock()
		result(w, outcome, e)
	case "trash-restore-to":
		if !a.allow(in.Destination, "write") || !a.allow(nil, "download") {
			deny(w)
			return
		}
		s.mutations.Lock()
		path, e := trash.RestoreTo(ctx, root, in.ID, in.Destination, in.Name)
		s.mutations.Unlock()
		if e == nil {
			s.fileEvent(a, "restored", path, nil)
		}
		result(w, path, e)
	default:
		badInput(w)
	}
}
