package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func (s *server) pluginAPI(w http.ResponseWriter, r *http.Request, a account) {
	ctx, user, action := r.Context(), a.Username, r.PathValue("action")
	if action == "invoke" {
		s.invoke(w, r, a)
		return
	}
	var in plugins.Change
	if !decode(r, &in) {
		badInput(w)
		return
	}
	var err error
	switch action {
	case "retained":
		records, e := s.apps.Retained(ctx, user)
		if e != nil {
			pluginFailure(w, e)
			return
		}
		send(w, 200, records)
		return
	case "sources":
		urls, e := s.apps.Sources(ctx, user)
		if e != nil {
			pluginFailure(w, e)
			return
		}
		send(w, 200, urls)
		return
	case "catalog", "check-updates":
		cat, e := s.apps.Catalog(ctx, user, in.Source, in.Token, action == "check-updates")
		if e != nil {
			pluginFailure(w, e)
			return
		}
		locale := plugins.RequestLocale(r)
		for i := range cat.Packages {
			cat.Packages[i].Manifest = plugins.LocalizeManifest(cat.Packages[i].Manifest, locale)
		}
		send(w, 200, cat)
		return
	case "add-source", "remove-source":
		err = s.apps.Source(ctx, user, in.Source, action == "remove-source")
	case "install":
		err = s.apps.Install(ctx, user, in)
	case "enable", "remove", "erase-retained":
		err = s.apps.Change(ctx, user, action, in)
	default:
		fail(w, 404, "接口不存在")
		return
	}
	if err != nil {
		pluginFailure(w, err)
		return
	}
	if action == "install" || action == "remove" || action == "enable" {
		s.jobs.revoke(user, in.ID)
		if in.ID == "veracrypt" || action == "remove" {
			s.vaults.UnmountUser(user)
		}
	}
	s.session(ctx, w, r, a.Principal)
}

func (s *server) remoteAPI(w http.ResponseWriter, r *http.Request, a account, id string, in plugins.Input) {
	prog, ctx, release, e := s.apps.Acquire(r.Context(), a.Username, id, in.Revision)
	if e != nil {
		pluginFailure(w, e)
		return
	}
	defer release()
	p, action := prog.Manifest(), r.PathValue("action")
	data := s.apps.Data(a.Username, p.ID, in.Revision)
	if p.Provider && plugins.TransportKind(p) == "vault" {
		s.vaultAPI(w, r, a, prog, data, in)
		return
	}
	if p.Provider && slices.Contains([]string{"mkdir", "move", "delete", "text-read", "text-save"}, action) {
		s.remoteWriteAPI(w, r, a, p, data, in, action)
		return
	}
	if action == "forget" {
		if e = data.Forget(ctx, in.ID); e != nil {
			pluginFailure(w, e)
			return
		}
		send(w, 200, true)
		return
	}
	if !p.Provider && action != "save" || !slices.Contains([]string{"save", "connect", "list", "read", "import"}, action) {
		badInput(w)
		return
	}
	if action != "save" && action != "connect" && (in.ID == "" || in.Profile != nil || in.Remember) {
		badInput(w)
		return
	}
	if action == "save" || action == "connect" {
		if len(in.Path) > 0 {
			badInput(w)
			return
		}
		if len(p.Fields) == 0 {
			badInput(w)
			return
		}
	}
	in, e = data.Resolve(ctx, p, in, action != "save")
	if e != nil {
		pluginFailure(w, e)
		return
	}
	req := sdk.Request{User: a.Username, Locale: plugins.RequestLocale(r), Profile: in.Profile, Directory: in.Path}
	if (action == "save" || action == "connect") && prog.Has("settings") {
		req.Hook = "settings"
		if _, e = prog.Call(ctx, req, data.Call); e != nil {
			pluginFailure(w, e)
			return
		}
	}
	if action == "save" {
		l, e := data.Save(ctx, p, in)
		if e != nil {
			pluginFailure(w, e)
			return
		}
		send(w, 200, l)
		return
	}
	req.Hook = "list"
	if action == "read" || action == "import" {
		if len(in.Path) == 0 || in.Size < 0 || in.Size > plugins.MaxRead {
			fail(w, 400, "远程文件无效或超过 32 MiB")
			return
		}
		req.Hook = "read"
	}
	kind := plugins.TransportKind(p)
	var content []byte
	called := false
	bridge := func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		if strings.HasPrefix(method, "storage.") {
			if called || len(args) != 0 {
				return nil, plugins.ErrDenied
			}
			called = true
			if method == "storage.list" && req.Hook == "list" {
				return s.transport.List(ctx, kind, in)
			}
			if method == "storage.read" && req.Hook == "read" {
				var err error
				content, err = s.transport.Read(ctx, kind, in)
				return nil, err
			}
			return nil, plugins.ErrDenied
		}
		return data.Call(ctx, method, args)
	}
	output, e := prog.Call(ctx, req, bridge)
	if e != nil || !called || ctx.Err() != nil {
		fail(w, 422, "连接失败，请检查服务地址、凭据、权限及 rclone 安装")
		return
	}
	if req.Hook == "list" {
		if output.Entries == nil {
			output.Entries = []plugins.Entry{}
		}
		if action == "connect" {
			loc, e := data.Save(ctx, p, in)
			if e != nil {
				pluginFailure(w, e)
				return
			}
			send(w, 200, map[string]any{"location": loc, "entries": output.Entries})
			return
		}
		send(w, 200, output.Entries)
		return
	}
	if int64(len(content)) != in.Size {
		fail(w, 409, "远程文件已改变")
		return
	}
	name := in.Path[len(in.Path)-1]
	if action == "import" {
		path := appendCopy(in.Destination, name)
		if !a.allow(path, "write") {
			deny(w)
			return
		}
		err := a.local.Import(ctx, in.Destination, name, content)
		if err == nil {
			s.fileEvent(a, "created", path, nil)
		}
		result(w, true, err)
		return
	}
	attachment(w, name)
	w.Write(content)
}

type invocation struct {
	Plugin    string     `json:"plugin"`
	Revision  string     `json:"revision"`
	Hook      string     `json:"hook"`
	Action    string     `json:"action"`
	Directory []string   `json:"directory"`
	Paths     [][]string `json:"paths"`
	Versions  []string   `json:"versions"`
	Input     string     `json:"input"`
	Browse    []string   `json:"browse"`
	Locale    string     `json:"locale,omitempty"`
}

func (a account) selection(in invocation) ([]sdk.Item, error) {
	if len(in.Paths) > 128 || len(in.Versions) != 0 && len(in.Versions) != len(in.Paths) || !a.allow(in.Directory, "read") || !plugins.ValidPath(in.Browse) || len(in.Input) > 8192 {
		return nil, plugins.ErrInvalid
	}
	dir, e := a.local.directory(in.Directory)
	if e != nil {
		return nil, e
	}
	dir.Close()
	items := []sdk.Item{}
	for i, path := range in.Paths {
		if len(path) == 0 || !a.allow(path, "download") || !slices.Equal(path[:len(path)-1], in.Directory) {
			return nil, plugins.ErrDenied
		}
		entry, e := a.local.stat(path)
		if e != nil || len(in.Versions) > 0 && in.Versions[i] != "" && in.Versions[i] != entry.Version {
			return nil, plugins.ErrStale
		}
		entry.Rights = a.rights(path)
		items = append(items, sdk.Item{Entry: entry, Path: path})
	}
	return items, nil
}
func matchesExt(name string, extensions []string) bool {
	if len(extensions) == 0 {
		return true
	}
	for _, ext := range extensions {
		if strings.HasSuffix(strings.ToLower(name), "."+strings.ToLower(strings.TrimPrefix(ext, "."))) {
			return true
		}
	}
	return false
}
func matchAction(act sdk.Action, items []sdk.Item) bool {
	if act.Kind == "background" {
		return len(items) == 0
	}
	if len(items) == 0 || len(items) > 1 && !act.Multiple {
		return false
	}
	for _, item := range items {
		if act.Kind == "file" && item.Directory || act.Kind == "directory" && !item.Directory || !matchesExt(item.Name, act.Extensions) {
			return false
		}
	}
	return true
}

type invocationResult struct {
	Result sdk.Result `json:"result"`
	Job    string     `json:"job,omitempty"`
}

func (s *server) invoke(w http.ResponseWriter, r *http.Request, a account) {
	var in invocation
	if !decode(r, &in) {
		badInput(w)
		return
	}
	in.Locale = plugins.RequestLocale(r)
	out, e := s.execute(r.Context(), a, in, nil)
	if e != nil {
		pluginFailure(w, e)
		return
	}
	send(w, 200, out)
}

func (s *server) execute(parent context.Context, a account, in invocation, progress report) (invocationResult, error) {
	var out invocationResult
	prog, ctx, release, e := s.apps.Acquire(parent, a.Username, in.Plugin, in.Revision)
	if e != nil {
		return out, e
	}
	defer release()
	p := prog.Manifest()
	items, e := a.selection(in)
	if e != nil {
		return out, e
	}
	data := s.apps.Data(a.Username, p.ID, in.Revision)
	locale := in.Locale
	if locale == "" {
		locale = "zh-CN"
	}
	req := sdk.Request{User: a.Username, Locale: locale, Items: items, Directory: in.Directory, Action: in.Action, Input: in.Input, Browse: in.Browse}
	if !p.Provider {
		locs, e := data.Locations(ctx)
		if e != nil {
			return out, e
		}
		for _, l := range locs {
			if l.ID == "settings" {
				req.Profile = l.Profile
			}
		}
	}
	call := func(hook string) (sdk.Result, error) {
		req.Hook = hook
		c := ctx
		if hook != "run" || progress == nil {
			duration := 20 * time.Second
			if hook == "matches" || hook == "match" || hook == "background" || hook == "onBeforeClose" || hook == "onClose" {
				duration = 2 * time.Second
			}
			if hook == "run" && (slices.Contains(p.Permissions, "vault") || slices.Contains(p.Permissions, "services") || slices.Contains(p.Permissions, "exec") || slices.Contains(p.Permissions, "network")) {
				duration = 60 * time.Second
			}
			var cancel context.CancelFunc
			c, cancel = context.WithTimeout(ctx, duration)
			defer cancel()
		}
		return prog.Call(c, req, s.services(a, p.ID, req, data, progress, in.Revision))
	}
	switch in.Hook {
	case "run", "matches":
		idx := slices.IndexFunc(p.Actions, func(act sdk.Action) bool { return act.ID == in.Action })
		if idx < 0 {
			return out, plugins.ErrDenied
		}
		act := p.Actions[idx]
		matches := matchAction(act, items)
		if matches && prog.Has("matches") {
			r, e := call("matches")
			if e != nil {
				return out, e
			}
			matches = r.Matched
		}
		if in.Hook == "matches" {
			out.Result.Matched = matches
			return out, nil
		}
		if !matches {
			return out, plugins.ErrDenied
		}
		background := act.Background
		for _, item := range items {
			if act.Threshold > 0 && item.Size >= act.Threshold {
				background = true
			}
		}
		if prog.Has("background") {
			r, e := call("background")
			if e != nil {
				return out, e
			}
			background = background || r.Background
		}
		if background && progress == nil {
			if in.Input != "" {
				return out, plugins.ErrInvalid
			}
			in.Versions = nil
			for _, item := range items {
				in.Versions = append(in.Versions, item.Version)
			}
			out.Job, e = s.queuePlugin(a, in, p.Name+" · "+act.Label)
			return out, e
		}
	case "page":
		if p.Page == "" || len(items) != 0 {
			return out, plugins.ErrDenied
		}
	case "match", "onOpen", "onBeforeClose", "onClose":
		if len(items) != 1 || items[0].Directory || len(p.Preview) == 0 || !matchesExt(items[0].Name, p.Preview) {
			return out, plugins.ErrDenied
		}
		if in.Hook == "match" && !prog.Has("match") {
			out.Result.Matched = true
			return out, nil
		}
		if in.Hook == "onOpen" && prog.Has("match") {
			r, e := call("match")
			if e != nil || !r.Matched {
				return out, plugins.ErrDenied
			}
		}
		if !prog.Has(in.Hook) {
			return out, nil
		}
	default:
		return out, plugins.ErrDenied
	}
	out.Result, e = call(in.Hook)
	return out, e
}

func (s *server) fileEvent(a account, kind string, path, to []string) {
	if !a.adminBrowser() {
		return
	}
	s.emit(a.Username, kind, map[string]any{"type": kind, "path": path, "destination": to})
}
func (s *server) emit(user, kind string, event any) {
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	list, e := s.apps.Installed(ctx, user)
	if e != nil {
		return
	}
	raw, _ := json.Marshal(event)
	for _, app := range list {
		if !app.Enabled || !slices.Contains(app.Events, kind) {
			continue
		}
		program, life, release, e := s.apps.Acquire(ctx, user, app.ID, app.Revision)
		if e != nil {
			continue
		}
		req := sdk.Request{Hook: "onEvent", User: user, Locale: "zh-CN", Event: raw}
		_, _ = program.Call(life, req, s.apps.Data(user, app.ID, app.Revision).Call)
		release()
	}
}
