package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

func (s *server) pluginAPI(w http.ResponseWriter, r *http.Request, a account) {
	ctx, user, action := r.Context(), a.Username, r.PathValue("action")
	if action == "schedules" || action == "schedule-save" || action == "schedule-run" {
		s.scheduleAPI(w, r, a, action)
		return
	}
	if action == "session-close" {
		var in invocation
		if !decode(r, &in) {
			badInput(w)
			return
		}
		s.pluginSessions.Close(in.sessionScope(user), in.SessionID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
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
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
		send(w, 200, records)
		return
	case "sources":
		urls, e := s.apps.Sources(ctx, user)
		if e != nil {
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
		send(w, 200, urls)
		return
	case "catalog", "check-updates":
		cat, e := s.apps.Catalog(ctx, user, in.Source, in.Token, action == "check-updates")
		if e != nil {
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
		locale := plugins.RequestLocale(r)
		for i := range cat.Packages {
			cat.Packages[i].Manifest = plugins.LocalizeManifest(cat.Packages[i].Manifest, locale)
		}
		send(w, 200, cat)
		return
	case "commits":
		commits, e := s.apps.Commits(ctx, user, in.Source, in.ID, in.Token)
		if e != nil {
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
		send(w, 200, commits)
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
		pluginFailure(w, a.adminBrowser(), err)
		return
	}
	if action == "install" || action == "remove" || action == "enable" {
		s.jobs.revoke(user, in.ID)
		s.pluginSessions.Revoke(user, in.ID)
		if in.ID == "veracrypt" || action == "remove" {
			s.vaults.UnmountUser(user)
		}
	}
	s.session(ctx, w, r, a.Principal)
}

func (s *server) remoteAPI(w http.ResponseWriter, r *http.Request, a account, id string, in plugins.Input) {
	prog, ctx, release, e := s.apps.Acquire(r.Context(), a.Username, id, in.Revision)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	defer release()
	p, action := prog.Manifest(), r.PathValue("action")
	data := s.apps.Data(a.Username, p.ID, in.Revision)
	if action == "status" {
		if !prog.Has("status") {
			send(w, 200, nil)
			return
		}
		statusCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		req := sdk.Request{Hook: "status", User: a.Username, Locale: plugins.RequestLocale(r)}
		profileID := in.ID
		if !p.Provider {
			profileID = "settings"
		}
		if profileID != "" && plugins.TransportKind(p) != "vault" {
			locations, err := data.Locations(statusCtx)
			if err != nil {
				pluginFailure(w, a.adminBrowser(), &plugins.HookFailure{Plugin: p.ID, Hook: "status", Err: err})
				return
			}
			for _, location := range locations {
				if location.ID == profileID {
					req.Profile = location.Profile
					break
				}
			}
		}
		res, err := prog.Call(statusCtx, req, data.Call)
		if err != nil {
			pluginFailure(w, a.adminBrowser(), err)
			return
		}
		send(w, 200, res.Status)
		return
	}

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
			pluginFailure(w, a.adminBrowser(), e)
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
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	req := sdk.Request{User: a.Username, Locale: plugins.RequestLocale(r), Profile: in.Profile, Directory: in.Path}
	if (action == "save" || action == "connect") && prog.Has("settings") {
		req.Hook = "settings"
		if _, e = prog.Call(ctx, req, data.Call); e != nil {
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
	}
	if action == "save" {
		l, e := data.Save(ctx, p, in)
		if e != nil {
			pluginFailure(w, a.adminBrowser(), e)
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
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	if !called || ctx.Err() != nil {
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
				pluginFailure(w, a.adminBrowser(), e)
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
	SessionID   string          `json:"sessionId,omitempty"`
	PickerID    string          `json:"pickerId,omitempty"`
	PickedPaths [][]string      `json:"pickedPaths,omitempty"`
	Plugin      string          `json:"plugin"`
	Revision    string          `json:"revision"`
	Hook        string          `json:"hook"`
	Action      string          `json:"action"`
	Provider    string          `json:"provider,omitempty"`
	LocationID  string          `json:"locationId,omitempty"`
	Directory   []string        `json:"directory"`
	Paths       [][]string      `json:"paths"`
	Versions    []string        `json:"versions"`
	RemoteItems []plugins.Entry `json:"remoteItems,omitempty"`
	Input       string          `json:"input"`
	Browse      []string        `json:"browse"`
	Locale      string          `json:"locale,omitempty"`
}

func itemExt(name string, dir bool) string {
	if dir {
		return ""
	}
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

func (s *server) locationContext(ctx context.Context, a account, provider, locID string) (sdk.LocationContext, error) {
	if provider == "" || provider == "local" {
		caps := []string{"read", "randomRead", "localFD"}
		if a.allow(nil, "write") && !a.Conservative() {
			caps = append(caps, "write")
		}
		if a.allow(nil, "delete") && !a.Conservative() {
			caps = append(caps, "trash")
		}
		if !a.Conservative() {
			caps = append(caps, "versions")
		}
		return sdk.LocationContext{
			ID:           "local",
			Provider:     "local",
			Label:        "本地文件",
			Locality:     "local",
			Speed:        "fast",
			Medium:       "posix",
			Capabilities: caps,
		}, nil
	}
	if !a.adminBrowser() || locID == "" {
		return sdk.LocationContext{}, plugins.ErrDenied
	}
	apps, err := s.apps.Installed(ctx, a.Username)
	if err != nil {
		return sdk.LocationContext{}, err
	}
	var app *plugins.Installed
	for i := range apps {
		if apps[i].ID == provider && apps[i].Enabled && apps[i].Provider {
			app = &apps[i]
			break
		}
	}
	if app == nil {
		return sdk.LocationContext{}, plugins.ErrDenied
	}
	kind := plugins.TransportKind(app.Manifest)
	var locs []plugins.Location
	if kind == "vault" {
		locs = s.vaults.Locations(a.Username)
	} else {
		locs, err = s.apps.Data(a.Username, app.ID, app.Revision).Locations(ctx)
		if err != nil {
			return sdk.LocationContext{}, err
		}
	}
	var loc *plugins.Location
	for i := range locs {
		if locs[i].ID == locID {
			loc = &locs[i]
			break
		}
	}
	if loc == nil {
		return sdk.LocationContext{}, plugins.ErrInvalid
	}
	canWrite := a.allow(nil, "write") && !a.Conservative()
	caps := []string{"read"}
	if canWrite {
		caps = append(caps, "write")
	}
	switch kind {
	case "vault":
		caps = append(caps, "randomRead")
		return sdk.LocationContext{ID: loc.ID, Provider: provider, Label: loc.Label, Locality: "virtual", Speed: "fast", Medium: "vault", Capabilities: caps}, nil
	case "s3":
		caps = append(caps, "randomRead")
		return sdk.LocationContext{ID: loc.ID, Provider: provider, Label: loc.Label, Locality: "remote", Speed: "slow", Medium: "object", Capabilities: caps}, nil
	default:
		return sdk.LocationContext{ID: loc.ID, Provider: provider, Label: loc.Label, Locality: "remote", Speed: "slow", Medium: "network", Capabilities: caps}, nil
	}
}

func (a account) selection(in invocation) ([]sdk.Item, error) {
	if len(in.Paths) > 128 || len(in.Versions) != 0 && len(in.Versions) != len(in.Paths) || !plugins.ValidPath(in.Browse) || len(in.Input) > 8192 {
		return nil, plugins.ErrInvalid
	}
	if in.Provider != "" && in.Provider != "local" {
		if !plugins.ValidPath(in.Directory) || len(in.RemoteItems) != len(in.Paths) {
			return nil, plugins.ErrInvalid
		}
		items := make([]sdk.Item, 0, len(in.Paths))
		for i, path := range in.Paths {
			if len(path) == 0 || !plugins.ValidPath(path) || !slices.Equal(path[:len(path)-1], in.Directory) {
				return nil, plugins.ErrInvalid
			}
			entry := in.RemoteItems[i]
			if entry.Name != path[len(path)-1] {
				return nil, plugins.ErrInvalid
			}
			items = append(items, sdk.Item{Entry: entry, Path: path, Ext: itemExt(entry.Name, entry.Directory)})
		}
		return items, nil
	}
	if !a.allow(in.Directory, "read") {
		return nil, plugins.ErrInvalid
	}
	dir, e := a.local.directory(in.Directory)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	adminFast := a.Admin && !a.Conservative()
	items := make([]sdk.Item, 0, len(in.Paths))
	for i, path := range in.Paths {
		if len(path) != len(in.Directory)+1 || !slices.Equal(path[:len(path)-1], in.Directory) {
			return nil, plugins.ErrDenied
		}
		if !adminFast && !a.allow(path, "download") {
			return nil, plugins.ErrDenied
		}
		if !fsroot.LocalPath(path) {
			return nil, plugins.ErrDenied
		}
		st, e := dir.Lstat(path[len(path)-1])
		if e != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
			return nil, plugins.ErrStale
		}
		entry := fileInfo(st)
		if len(in.Versions) > 0 && in.Versions[i] != "" && in.Versions[i] != entry.Version {
			return nil, plugins.ErrStale
		}
		if adminFast {
			entry.Rights = allRights
		} else {
			entry.Rights = a.rights(path)
		}
		items = append(items, sdk.Item{Entry: entry, Path: path, Ext: itemExt(entry.Name, entry.Directory)})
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
func matchAction(act sdk.Action, items []sdk.Item, locality string) bool {
	allowedLocalities := act.Localities
	if len(allowedLocalities) == 0 {
		allowedLocalities = []string{"local"}
	}
	if !slices.Contains(allowedLocalities, locality) {
		return false
	}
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

func (in invocation) sessionScope(user string) plugins.SessionScope {
	return plugins.SessionScope{User: user, Plugin: in.Plugin, Revision: in.Revision}
}

func (in invocation) pickerTarget() string {
	// Exclude mutable interaction inputs while retaining the original hook,
	// selection, versions, and location.
	base := in
	base.SessionID, base.PickerID, base.Input, base.Locale = "", "", "", ""
	base.PickedPaths, base.Browse = nil, nil
	raw, _ := json.Marshal(base)
	return plugins.Digest(string(raw))
}

func (a account) checkPickedPaths(paths [][]string, spec sdk.PickPathSpec) error {
	if len(paths) == 0 || len(paths) > 128 || !spec.Multiple && len(paths) != 1 {
		return plugins.ErrInvalid
	}
	for _, path := range paths {
		if path == nil || !plugins.ValidPath(path) || !a.allow(path, "read") {
			return plugins.ErrDenied
		}
		if len(path) == 0 {
			if spec.Mode == "file" {
				return plugins.ErrInvalid
			}
			continue
		}
		dir, name, err := a.local.parent(path)
		if err != nil {
			return plugins.ErrDenied
		}
		info, err := dir.Lstat(name)
		dir.Close()
		if err != nil || !info.IsDir() && !info.Mode().IsRegular() {
			return plugins.ErrDenied
		}
		if spec.Mode == "file" && info.IsDir() || spec.Mode == "directory" && !info.IsDir() {
			return plugins.ErrInvalid
		}
	}
	return nil
}

type invocationResult struct {
	SessionID string     `json:"sessionId,omitempty"`
	PickerID  string     `json:"pickerId,omitempty"`
	Result    sdk.Result `json:"result"`
	Job       string     `json:"job,omitempty"`
}

func (s *server) invoke(w http.ResponseWriter, r *http.Request, a account) {
	var in invocation
	if !decode(r, &in) {
		badInput(w)
		return
	}
	in.Locale = plugins.RequestLocale(r)
	interactive := in.Hook == "run" || in.Hook == "onOpen" || in.Hook == "page"
	closing := in.Hook == "onBeforeClose" || in.Hook == "onClose"
	if (in.SessionID != "" && !interactive && !closing) ||
		((in.PickerID != "" || in.PickedPaths != nil) && (!interactive || in.SessionID == "")) {
		pluginFailure(w, a.adminBrowser(), plugins.ErrInvalid)
		return
	}
	out, e := s.execute(r.Context(), a, in, nil)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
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
	locCtx, e := s.locationContext(ctx, a, in.Provider, in.LocationID)
	if e != nil {
		return out, e
	}
	items, e := a.selection(in)
	if e != nil {
		return out, e
	}
	data := s.apps.Data(a.Username, p.ID, in.Revision)
	locale := in.Locale
	if locale == "" {
		locale = "zh-CN"
	}
	req := sdk.Request{User: a.Username, Locale: locale, Location: locCtx, Items: items, Directory: in.Directory, Action: in.Action, Input: in.Input, Browse: in.Browse}
	if !p.Provider && len(p.Fields) > 0 {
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
	var flow plugins.Session
	scope := in.sessionScope(a.Username)
	interactive := in.Hook == "run" || in.Hook == "page" || in.Hook == "onOpen"
	openFlow := func() error {
		if flow.ID() != "" {
			return nil
		}
		var err error
		flow, err = s.pluginSessions.Open(scope, in.SessionID, time.Now())
		return err
	}
	defer func() {
		if in.SessionID == "" && flow.ID() != "" && out.SessionID == "" {
			s.pluginSessions.Close(scope, flow.ID())
		}
	}()
	call := func(hook string) (sdk.Result, error) {
		req.Hook = hook
		c := ctx
		if (hook != "run" && hook != "page") || progress == nil {
			duration := 20 * time.Second
			if hook == "matches" || hook == "match" || hook == "background" || hook == "onBeforeClose" || hook == "onClose" || hook == "onSearch" {
				duration = 2 * time.Second
			}
			if (hook == "run" || hook == "page") && (slices.Contains(p.Permissions, "vault") || slices.Contains(p.Permissions, "services") || slices.Contains(p.Permissions, "exec") || slices.Contains(p.Permissions, "network")) {
				duration = 60 * time.Second
			}
			if (hook == "run" || hook == "page") && slices.Contains(p.Permissions, "files.metadata") {
				duration = 2 * time.Minute
			}
			var cancel context.CancelFunc
			c, cancel = context.WithTimeout(ctx, duration)
			defer cancel()
		}
		bridge := s.services(a, p.ID, req, data, progress, in.Revision)
		return prog.Call(c, req, func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
			if strings.HasPrefix(method, "session.") && progress == nil {
				if interactive {
					if err := openFlow(); err != nil {
						return nil, err
					}
				}
				if flow.ID() != "" {
					return flow.Call(ctx, method, args)
				}
			}
			return bridge(ctx, method, args)
		})
	}
	var actionLabel string
	switch in.Hook {
	case "run", "matches":
		idx := slices.IndexFunc(p.Actions, func(act sdk.Action) bool { return act.ID == in.Action })
		if idx < 0 {
			return out, plugins.ErrDenied
		}
		act := p.Actions[idx]
		actionLabel = act.Label
		matches := matchAction(act, items, locCtx.Locality)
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
			in.SessionID, in.PickerID, in.PickedPaths = "", "", nil
			out.Job, e = s.queuePlugin(a, in, p.Name+" · "+act.Label)
			return out, e
		}
	case "page":
		if p.Page == "" || len(items) != 0 {
			return out, plugins.ErrDenied
		}
	case "onSearch":
		if !p.Search {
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
	if progress == nil && in.SessionID != "" {
		// An expired interactive flow still permits the preview's cleanup hook.
		if err := openFlow(); err != nil && interactive {
			return out, err
		}
	}
	if in.PickedPaths != nil || in.PickerID != "" {
		if flow.ID() == "" {
			return out, plugins.ErrDenied
		}
		spec, err := flow.Picker(in.PickerID, in.pickerTarget())
		if err != nil {
			return out, err
		}
		if err := a.checkPickedPaths(in.PickedPaths, spec); err != nil {
			return out, err
		}
		req.PickedPaths = in.PickedPaths
	}
	out.Result, e = call(in.Hook)
	if e == nil && out.Result.Enqueue != nil {
		if progress != nil {
			return invocationResult{}, plugins.ErrInvalid
		}
		if in.Hook != "run" && in.Hook != "page" {
			return invocationResult{}, plugins.ErrDenied
		}
		queued := in
		queued.Input = out.Result.Enqueue.Input
		queued.Browse = nil
		queued.SessionID, queued.PickerID, queued.PickedPaths = "", "", nil
		if in.Provider == "" || in.Provider == "local" {
			queued.Versions = nil
			for _, item := range items {
				queued.Versions = append(queued.Versions, item.Version)
			}
		}
		label := out.Result.Enqueue.Label
		if label == "" {
			if actionLabel != "" {
				label = p.Name + " · " + actionLabel
			} else {
				label = p.Name
			}
		}
		jobID, qerr := s.queuePluginApproved(a, queued, label)
		if qerr != nil {
			return invocationResult{}, qerr
		}
		return invocationResult{Job: jobID}, nil
	}
	if e == nil {
		if view := out.Result.View; view != nil && view.Kind == "pickPath" {
			if progress != nil {
				return invocationResult{}, plugins.ErrDenied
			}
			if err := openFlow(); err != nil {
				return invocationResult{}, err
			}
			out.PickerID, e = flow.AddPicker(in.pickerTarget(), *view.PickPath)
		}
		if e == nil {
			out.SessionID = flow.ID()
		}
	}
	return out, e
}

func parentDirPath(root, rel []string) []string {
	n := len(root)
	if len(rel) > 1 {
		n += len(rel) - 1
	}
	if n == 0 {
		return nil
	}
	out := make([]string, 0, n)
	out = append(out, root...)
	if len(rel) > 1 {
		out = append(out, rel[:len(rel)-1]...)
	}
	return out
}

func (s *server) fileEvent(a account, kind string, path, to []string) {
	if s.searchIndex != nil {
		var dirs [][]string
		if len(path) > 0 {
			dirs = append(dirs, parentDirPath(a.Root, path))
		} else if len(a.Root) > 0 {
			dirs = append(dirs, slices.Clone(a.Root))
		} else {
			dirs = append(dirs, nil)
		}
		if len(to) > 0 {
			toParent := parentDirPath(a.Root, to)
			if len(dirs) == 0 || !slices.Equal(dirs[0], toParent) {
				dirs = append(dirs, toParent)
			}
		}
		s.searchIndex.Notify(dirs...)
	}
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
		_, err := program.Call(life, req, s.apps.Data(user, app.ID, app.Revision).Call)
		release()
		if err != nil {
			logPluginFailure(err)
		}
	}
}

type pluginSearchRequest struct {
	Query     string   `json:"query"`
	Directory []string `json:"directory,omitempty"`
}

type pluginSearchHit struct {
	Plugin     string   `json:"plugin"`
	PluginName string   `json:"pluginName"`
	Title      string   `json:"title"`
	Subtitle   string   `json:"subtitle,omitempty"`
	Snippet    string   `json:"snippet,omitempty"`
	Icon       string   `json:"icon,omitempty"`
	Path       []string `json:"path,omitempty"`
	Directory  bool     `json:"directory,omitempty"`
	Value      string   `json:"value,omitempty"`
}

func readOnlyDataBridge(data plugins.Data) plugins.Bridge {
	return func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		switch method {
		case "store.get", "store.keys", "collections.get", "collections.list", "cache.get":
			return data.Call(ctx, method, args)
		default:
			return nil, plugins.ErrDenied
		}
	}
}

func (s *server) searchPlugins(w http.ResponseWriter, r *http.Request, a account) {
	if !a.adminBrowser() {
		send(w, 200, []pluginSearchHit{})
		return
	}
	var in pluginSearchRequest
	if !decode(r, &in) {
		badInput(w)
		return
	}
	query := strings.TrimSpace(in.Query)
	if len(query) > 1024 || !fsroot.LocalPath(in.Directory) {
		badInput(w)
		return
	}
	if query == "" {
		send(w, 200, []pluginSearchHit{})
		return
	}
	ctx := r.Context()
	apps, err := s.apps.Installed(ctx, a.Username)
	if err != nil {
		pluginFailure(w, a.adminBrowser(), err)
		return
	}
	var targets []plugins.Installed
	for _, app := range apps {
		if app.Enabled && !app.Damaged && app.Search {
			targets = append(targets, app)
		}
	}
	if len(targets) == 0 {
		send(w, 200, []pluginSearchHit{})
		return
	}
	locale := plugins.RequestLocale(r)
	searchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	dir := in.Directory
	if dir == nil {
		dir = []string{}
	}
	locCtx, _ := s.locationContext(searchCtx, a, "local", "")

	perPlugin := make([][]pluginSearchHit, len(targets))
	var wg sync.WaitGroup
	for i, app := range targets {
		wg.Add(1)
		go func(idx int, app plugins.Installed) {
			defer wg.Done()
			prog, life, release, err := s.apps.Acquire(searchCtx, a.Username, app.ID, app.Revision)
			if err != nil {
				return
			}
			defer release()
			data := s.apps.Data(a.Username, app.ID, app.Revision)
			var profile map[string]string
			if !app.Provider && len(app.Fields) > 0 {
				if locs, err := data.Locations(life); err == nil {
					for _, l := range locs {
						if l.ID == "settings" {
							profile = l.Profile
						}
					}
				}
			}
			req := sdk.Request{
				Hook:      "onSearch",
				User:      a.Username,
				Locale:    locale,
				Location:  locCtx,
				Directory: dir,
				Input:     query,
				Profile:   profile,
			}
			res, err := prog.Call(life, req, readOnlyDataBridge(data))
			if err != nil {
				logPluginFailure(err)
				return
			}
			if len(res.Hits) == 0 {
				return
			}
			pluginName := plugins.LocalizeManifest(app.Manifest, locale).Name
			hits := make([]pluginSearchHit, 0, len(res.Hits))
			for _, h := range res.Hits {
				hits = append(hits, pluginSearchHit{
					Plugin:     app.ID,
					PluginName: pluginName,
					Title:      h.Title,
					Subtitle:   h.Subtitle,
					Snippet:    h.Snippet,
					Icon:       h.Icon,
					Path:       h.Path,
					Directory:  h.Directory,
					Value:      h.Value,
				})
			}
			perPlugin[idx] = hits
		}(i, app)
	}
	wg.Wait()

	all := make([]pluginSearchHit, 0)
	for _, hits := range perPlugin {
		for _, h := range hits {
			if len(all) >= 50 {
				break
			}
			all = append(all, h)
		}
		if len(all) >= 50 {
			break
		}
	}
	send(w, 200, all)
}

type scheduleRequest struct {
	Plugin   string `json:"plugin"`
	Revision string `json:"revision"`
	ID       string `json:"id,omitempty"`
	Cron     string `json:"cron,omitempty"`
	Enabled  bool   `json:"enabled,omitempty"`
}

func (s *server) scheduleAPI(w http.ResponseWriter, r *http.Request, a account, action string) {
	var in scheduleRequest
	if !decode(r, &in) {
		badInput(w)
		return
	}
	if a.Conservative() || a.ReadOnly {
		deny(w)
		return
	}
	key := plugins.ScheduleKey{User: a.Username, Plugin: in.Plugin, Revision: in.Revision, ID: in.ID}
	if err := s.handleSchedule(w, r.Context(), action, key, in); err != nil {
		pluginFailure(w, true, err)
	}
}

func (s *server) handleSchedule(w http.ResponseWriter, parent context.Context, action string, key plugins.ScheduleKey, in scheduleRequest) error {
	if action == "schedule-run" {
		err := s.runSchedule(parent, plugins.ScheduledTask{ScheduleKey: key}, time.Time{})
		if err == nil {
			send(w, 200, map[string]bool{"ok": true})
		}
		return err
	}
	prog, ctx, release, err := s.apps.Acquire(parent, key.User, key.Plugin, key.Revision)
	if err != nil {
		return err
	}
	defer release()
	specs := prog.Manifest().Schedules
	if action == "schedule-save" {
		if _, ok := scheduleSpec(specs, key.ID); !ok {
			return plugins.ErrDenied
		}
		if err := s.apps.SetSchedule(ctx, key, in.Cron, in.Enabled); err != nil {
			return err
		}
	}
	configs, err := s.apps.ScheduleConfigs(ctx, key, specs)
	if err == nil {
		send(w, 200, configs)
	}
	return err
}

func scheduleSpec(specs []sdk.Schedule, id string) (sdk.Schedule, bool) {
	i := slices.IndexFunc(specs, func(spec sdk.Schedule) bool { return spec.ID == id })
	if i == -1 {
		return sdk.Schedule{}, false
	}
	return specs[i], true
}

func configuredScheduleTimeout() time.Duration {
	seconds, err := strconv.Atoi(os.Getenv("FILES_PLUGIN_SCHEDULE_TIMEOUT_SEC"))
	if err != nil || seconds < 1 || seconds > 600 {
		return time.Minute
	}
	return time.Duration(seconds) * time.Second
}

func (s *server) runSchedule(parent context.Context, task plugins.ScheduledTask, tick time.Time) (err error) {
	p, err := s.auth.Lookup(parent, task.User)
	if err != nil || !p.Admin || p.ReadOnly || p.Conservative() {
		return plugins.ErrDenied
	}
	a, err := s.scope(p)
	if err != nil {
		return err
	}
	defer a.local.root.Close()
	prog, ctx, release, err := s.apps.Acquire(parent, task.User, task.Plugin, task.Revision)
	if err != nil {
		return err
	}
	defer release()
	manifest := prog.Manifest()
	spec, ok := scheduleSpec(manifest.Schedules, task.ID)
	if !ok || !slices.Contains(manifest.Permissions, "schedule") {
		return plugins.ErrDenied
	}
	timeout := configuredScheduleTimeout()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := s.apps.ClaimSchedule(ctx, task, spec.DefaultCron, tick, time.Now(), timeout)
	if err != nil {
		return err
	}
	defer func() {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer cancel()
		outcome := "succeeded"
		if err != nil {
			outcome = "failed"
			if errors.Is(err, context.DeadlineExceeded) {
				outcome = "timed out"
			}
		}
		if e := recordScheduleActivity(auditCtx, s.db, task.ScheduleKey, outcome); e != nil {
			slog.Warn("plugin schedule activity write failed", "plugin", task.Plugin, "schedule", task.ID)
		}
		if e := unlock(auditCtx); e != nil {
			slog.Warn("plugin schedule lease release failed", "plugin", task.Plugin, "schedule", task.ID)
		}
	}()
	location, err := s.locationContext(ctx, a, "local", "")
	if err != nil {
		return err
	}
	data := s.apps.Data(task.User, task.Plugin, task.Revision)
	req := sdk.Request{Hook: "onSchedule", ScheduleID: task.ID, User: task.User, Locale: "zh-CN", Location: location}
	if !manifest.Provider && len(manifest.Fields) > 0 {
		locs, err := data.Locations(ctx)
		if err != nil {
			return err
		}
		for _, loc := range locs {
			if loc.ID == "settings" {
				req.Profile = loc.Profile
				break
			}
		}
	}
	_, err = prog.Call(ctx, req, s.services(a, task.Plugin, req, data, nil, task.Revision))
	return err
}

func (s *server) scheduleLoop() {
	ticks := time.NewTimer(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
	defer ticks.Stop()
	// Bound concurrent background invocations across minute boundaries.
	slots := make(chan struct{}, 8)
	var running sync.WaitGroup
	defer running.Wait()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticks.C:
			now := time.Now()
			ticks.Reset(time.Until(now.Truncate(time.Minute).Add(time.Minute)))
			s.pluginSessions.Expire(now)
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			tasks, err := s.apps.DueSchedules(ctx, now)
			cancel()
			if err != nil {
				if s.ctx.Err() == nil {
					slog.Warn("could not read due plugin schedules")
				}
				continue
			}
			for _, task := range tasks {
				select {
				case <-s.ctx.Done():
					return
				case slots <- struct{}{}:
				}
				running.Go(func() {
					defer func() { <-slots }()
					err := s.runSchedule(s.ctx, task, now)
					if err != nil && !errors.Is(err, plugins.ErrDenied) &&
						!errors.Is(err, plugins.ErrStale) && !errors.Is(err, plugins.ErrScheduleBusy) {
						logPluginFailure(err)
					}
				})
			}
		}
	}
}

// The fixed relay document has its own CSP. A srcdoc under the main app would
// inherit the app's script-src 'self' and block the plugin's inline scripts.
func customFrame(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; frame-ancestors 'self'; base-uri 'none'; form-action 'none'")
	w.Write([]byte(customFrameHTML))
}

const customFrameHTML = `<!doctype html>
<html><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"></head>
<body style="margin:0"><script>
(() => {
  let frame;
  let ready = false;
  const hostOrigin = location.origin;
  const csp = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; base-uri 'none'; form-action 'none';";
  const key = Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");
  let data;
  addEventListener("message", (event) => {
    const payload = event.data;
    if (!frame && event.source === parent && event.origin === hostOrigin &&
        payload?.type === "files:render" && typeof payload.html === "string") {
      data = payload.data;
      frame = document.createElement("iframe");
      frame.title = typeof payload.title === "string" ? payload.title : "Plugin view";
      frame.style.cssText = "display:block;width:100%;height:100vh;border:0";
      frame.setAttribute("sandbox", "allow-scripts");
      frame.referrerPolicy = "no-referrer";
      frame.srcdoc = '<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="' +
        csp + '"><script>(() => {' +
        'const freeze = (v) => { if (v && typeof v === "object") {' +
        'Object.values(v).forEach(freeze); Object.freeze(v); } return v; };' +
        'const channel = new MessageChannel(); channel.port1.onmessage = (event) => {' +
        'channel.port1.close(); const data = freeze(event.data);' +
        'Object.defineProperty(window, "filesData", { value: data });' +
        'dispatchEvent(new CustomEvent("files:data", { detail: data })); };' +
        'parent.postMessage({type:"files:ready", key:' + JSON.stringify(key) +
        '},"*",[channel.port2]); })();</' + 'script>' + payload.html;
      document.body.append(frame);
      return;
    }
    if (!frame || event.source !== frame.contentWindow || event.origin !== "null") return;
    if (payload?.type === "files:ready" && payload.key === key && !ready && event.ports.length === 1) {
      ready = true;
      const port = event.ports[0];
      port.postMessage(data);
      port.close();
      data = undefined;
    }
    if (payload?.type === "action" && typeof payload.value === "string" &&
        payload.value.length > 0 && payload.value.length <= 4096 && !event.ports.length) {
      parent.postMessage({type:"action", value:payload.value}, hostOrigin);
    }
  });
})();
</script></body></html>`
