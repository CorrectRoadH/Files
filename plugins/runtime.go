package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/plugins/sdk"
	"github.com/MoeForge/moejs"
)

// Bridge receives only SDK method names that the manifest grants. The host
// still enforces per-request scope, item identities and hook-specific limits.
type Bridge func(context.Context, string, []json.RawMessage) (any, error)

var methods = map[string][]string{
	"session":     {"get", "set", "delete", "clear"},
	"store":       {"get", "set", "delete", "keys", "batch", "compareAndSet"},
	"collections": {"get", "set", "delete", "list"},
	"cache":       {"get", "set", "delete"},
	"secrets":     {"get", "set", "delete"},
	"jobs":        {"report", "cancelled", "enqueue"},
	"files":       {"text", "hash", "stat", "list", "ebook", "archive", "comic", "adobe", "readBase64", "mediaInfo", "writeText", "writeBase64", "mkdir", "rename"},
	"storage":     {"list", "read"},
	"vault":       {"inspect"},
	"services":    {"request"},
	"exec":        {"run"},
	"http":        {"fetch"},
	"ui":          {"message", "table", "prompt", "copy", "list", "detail", "form", "grid", "media", "toast", "pickPath", "custom"},
}

type Program struct {
	module   *moejs.Module
	manifest sdk.Manifest
}

var errScript = errors.New("插件执行失败，请检查版本、权限和输入")
var ErrDenied = errors.New("插件没有此权限")
var ErrMissing = errors.New("插件没有对应的处理函数")

// HookFailure carries validated manifest identifiers, never plugin exception text.
type HookFailure struct {
	Plugin, Hook, Action string
	Err                  error
}

func (e *HookFailure) Error() string { return e.Err.Error() }
func (e *HookFailure) Unwrap() error { return e.Err }

type diagnosticError struct {
	cause  error
	reason string
}

func (e diagnosticError) Error() string      { return e.cause.Error() }
func (e diagnosticError) Unwrap() error      { return e.cause }
func (e diagnosticError) SafeReason() string { return e.reason }

func IsScriptError(err error) bool { return errors.Is(err, errScript) }

func compile(ctx context.Context, p Package, code string) (prog *Program, err error) {
	if len(code) == 0 || len(code) > MaxScript || !utf8.ValidString(code) || strings.ContainsRune(code, 0) || Digest(code) != p.SHA256 {
		return nil, invalid
	}
	defer func() {
		if recover() != nil {
			prog, err = nil, errScript
		}
	}()
	var mod *moejs.Module
	if strings.HasSuffix(p.File, ".ts") {
		mod, err = moejs.CompileTS(p.File, code)
	} else {
		mod, err = moejs.Compile(p.File, code)
	}
	if err != nil {
		return nil, errScript
	}
	pr := &Program{mod, p.Manifest}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rt, stop := runtimeFor(ctx)
	defer stop()
	if rt.Load(mod) != nil {
		return nil, errScript
	}
	var required []string
	if p.Provider {
		required = append(required, "list", "read")
	}
	if len(p.Actions) > 0 {
		required = append(required, "run")
	}
	if len(p.Preview) > 0 {
		required = append(required, "onOpen")
	}
	if len(p.Thumbnails) > 0 {
		required = append(required, "onThumbnail")
	}
	if len(p.Events) > 0 {
		required = append(required, "onEvent")
	}
	if p.Page != "" {
		required = append(required, "page")
	}
	if len(p.Schedules) > 0 {
		required = append(required, "onSchedule")
	}
	if p.Search {
		required = append(required, "onSearch")
	}
	if len(required) == 0 && len(p.Fields) == 0 {
		h, e := mod.Hook("status")
		if e != nil {
			return nil, invalid
		}
		if ok, e := rt.Has(h); e != nil || !ok {
			return nil, invalid
		}
	}
	for _, name := range required {
		h, e := mod.Hook(name)
		if e != nil {
			return nil, ErrMissing
		}
		if ok, e := rt.Has(h); e != nil || !ok {
			return nil, ErrMissing
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return pr, nil
}

func runtimeFor(ctx context.Context) (*moejs.Runtime, func()) {
	rt := moejs.NewRuntime(moejs.Options{DisableDynamicCode: true, MemoryLimit: 64 << 20, TimeZone: time.UTC, Locale: "zh-CN"})
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { rt.Interrupt(ctx.Err()); close(done) })
	return rt, func() {
		if !stop() {
			<-done
		}
	}
}

func (p *Program) Has(name string) bool {
	_, err := p.module.Hook(name)
	return err == nil
}

func (p *Program) allowed(group, method, hook string) bool {
	if hook == "status" {
		switch group {
		case "store", "cache", "secrets", "collections":
			return (method == "get" || method == "keys" || method == "list") && slices.Contains(p.manifest.Permissions, group)
		default:
			return false
		}
	}
	switch group {
	case "session":
		return interactiveHook(hook) || hook == "onBeforeClose" || hook == "onClose"
	case "ui":
		switch method {
		case "custom":
			return interactiveHook(hook) && slices.Contains(p.manifest.Permissions, "ui.custom")
		case "pickPath":
			return interactiveHook(hook)
		default:
			return true
		}
	case "jobs":
		if method == "enqueue" {
			return hook == "run" || hook == "page"
		}
		return true
	case "services", "vault":
		return hook == "run" && slices.Contains(p.manifest.Permissions, group)
	case "exec":
		return (hook == "run" || hook == "page" || hook == "onOpen" || hook == "onSchedule") && slices.Contains(p.manifest.Permissions, "exec")
	case "http":
		return (hook == "run" || hook == "page" || hook == "onOpen" || hook == "onSchedule") && slices.Contains(p.manifest.Permissions, "network")
	case "storage":
		return p.manifest.Provider && hook == method
	case "files":
		switch method {
		case "writeText", "writeBase64", "mkdir", "rename":
			return (hook == "run" || hook == "onOpen" || hook == "page" || hook == "onSchedule") && slices.Contains(p.manifest.Permissions, "files.write")
		case "stat":
			return slices.Contains(p.manifest.Permissions, "files.metadata") || slices.Contains(p.manifest.Permissions, "files.read")
		}
		return slices.Contains(p.manifest.Permissions, "files.read")
	}
	if hook == "onSearch" {
		if (group == "store" || group == "collections" || group == "cache") && (method == "get" || method == "keys" || method == "list") {
			return slices.Contains(p.manifest.Permissions, group)
		}
		return false
	}
	if (hook == "matches" || hook == "background" || hook == "match") && method != "get" && method != "keys" && method != "list" {
		return false
	}
	return slices.Contains(p.manifest.Permissions, group)
}

func (p *Program) Call(ctx context.Context, req sdk.Request, bridge Bridge) (out sdk.Result, err error) {
	defer func() {
		if err != nil {
			action := ""
			for _, declared := range p.manifest.Actions {
				if declared.ID == req.Action {
					action = declared.ID
					break
				}
			}
			err = &HookFailure{Plugin: p.manifest.ID, Hook: req.Hook, Action: action, Err: err}
		}
	}()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	h, err := p.module.Hook(req.Hook)
	if err != nil {
		return out, ErrMissing
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	rt, stop := runtimeFor(ctx)
	defer stop()
	defer func() {
		if recover() != nil {
			out, err = sdk.Result{}, errScript
		}
		if ctx.Err() != nil {
			out, err = sdk.Result{}, ctx.Err()
		}
	}()
	if rt.Load(p.module) != nil {
		return out, errScript
	}
	if req.Directory == nil {
		req.Directory = []string{}
	}
	if req.Items == nil {
		req.Items = []sdk.Item{}
	}
	if req.Browse == nil {
		req.Browse = []string{}
	}
	if req.Profile == nil {
		req.Profile = map[string]string{}
	}
	raw, err := json.Marshal(req)
	if err != nil || len(raw) > 1<<20 {
		return out, ErrInvalid
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return out, ErrInvalid
	}
	obj["protocol"] = sdk.Protocol
	obj["plugin"] = map[string]any{"id": p.manifest.ID, "version": p.manifest.Version, "permissions": p.manifest.Permissions}
	obj["isShare"] = false
	obj["kind"] = "background"
	obj["target"] = nil
	if len(req.Items) > 0 {
		obj["target"] = req.Items[0]
		obj["kind"] = "file"
		if req.Items[0].Directory {
			obj["kind"] = "directory"
		}
	}
	calls, budget := 0, 24<<20
	if slices.Contains(p.manifest.Permissions, "files.write") {
		budget = 48 << 20
	}
	var cause error
	for group, names := range methods {
		ns := make(map[string]any)
		for _, name := range names {
			ns[name] = moejs.NativeFunc(func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
				calls++
				if ctx.Err() != nil || calls > 512 || len(args) > 6 || budget < 0 {
					return moejs.Undefined(), ErrInvalid
				}
				if !p.allowed(group, name, req.Hook) {
					cause = ErrDenied
					return moejs.Undefined(), ErrDenied
				}
				values := make([]json.RawMessage, len(args))
				decodeOpts := moejs.DecodeOptions{MaxBytes: 64 << 10, MaxNodes: 4096}
				if group == "ui" {
					decodeOpts = moejs.DecodeOptions{MaxBytes: 12 << 20, MaxNodes: 65536}
				} else if group == "files" && (name == "writeText" || name == "writeBase64") {
					decodeOpts = moejs.DecodeOptions{MaxBytes: 24 << 20, MaxNodes: 4096}
				}
				for i, a := range args {
					if a.IsUndefined() {
						values[i] = json.RawMessage("null")
						continue
					}
					if e := rt.UnmarshalWith(a, &values[i], decodeOpts); e != nil {
						return moejs.Undefined(), ErrInvalid
					}
					budget -= len(values[i])
				}
				var value any
				var e error
				if group == "ui" {
					value, e = ui(name, values)
				} else if group == "jobs" && name == "cancelled" {
					value = ctx.Err() != nil
				} else if group == "jobs" && name == "enqueue" {
					value, e = enqueueResult(values)
				} else if bridge != nil {
					value, e = bridge(ctx, group+"."+name, values)
				} else {
					e = ErrDenied
				}
				if e != nil {
					cause = e
					return moejs.Undefined(), errScript
				}
				b, e := json.Marshal(value)
				budget -= len(b)
				if e != nil || budget < 0 {
					return moejs.Undefined(), ErrInvalid
				}
				return rt.ParseJSON(b)
			})
		}
		obj[group] = ns
	}
	input, e := rt.FromGo(obj)
	if e != nil {
		return out, errScript
	}
	v, e := rt.Call(h, input)
	if e != nil {
		if cause != nil {
			return out, cause
		}
		return out, diagnosticError{errScript, "JavaScript 钩子执行异常"}
	}
	if req.Hook == "status" {
		var status sdk.SettingsStatus
		if rt.UnmarshalWith(v, &status, moejs.DecodeOptions{MaxBytes: 4096, MaxNodes: 32}) != nil ||
			!validText(status.Label, 64) || !slices.Contains(uiTones, status.Tone) ||
			(status.Detail != "" && !validText(status.Detail, 512)) {
			return out, diagnosticError{ErrInvalid, "status 必须返回有效的 label、tone 和 detail"}
		}
		out.Status = &status
		return out, nil
	}
	if v.IsUndefined() || v.IsNull() {
		return out, nil
	}
	opts := moejs.DecodeOptions{MaxBytes: 12 << 20, MaxNodes: 120000}
	if req.Hook == "matches" || req.Hook == "match" || req.Hook == "background" {
		var ok bool
		if rt.UnmarshalWith(v, &ok, opts) != nil {
			return out, errScript
		}
		out.Matched = ok
		out.Background = ok
		return out, nil
	}
	if e = rt.UnmarshalWith(v, &out, opts); e != nil {
		return sdk.Result{}, diagnosticError{errScript, "JavaScript 钩子的返回值不符合 SDK 格式"}
	}
	out.Status = nil
	if len(out.Entries) > 10000 || len(out.Rows) > 10000 || len(out.Choices) > 128 || len(out.Title) > 256 || len(out.Prompt) > 1024 || len(out.Columns) > 64 {
		return sdk.Result{}, ErrInvalid
	}
	for _, item := range out.Entries {
		if !Segment(item.Name) || item.Size < 0 {
			return sdk.Result{}, ErrInvalid
		}
	}
	if out.View != nil {
		v := out.View
		if (v.Custom != nil || v.Kind == "custom") && !p.allowed("ui", "custom", req.Hook) ||
			(v.PickPath != nil || v.Kind == "pickPath") && !p.allowed("ui", "pickPath", req.Hook) {
			return sdk.Result{}, ErrDenied
		}
	}
	if err := validateView(out.View); err != nil {
		return sdk.Result{}, err
	}
	if err := validateToast(out.Toast); err != nil {
		return sdk.Result{}, err
	}
	if out.Thumbnail != "" && !ValidateThumbnailDataURL(out.Thumbnail) {
		return sdk.Result{}, ErrInvalid
	}
	if len(out.Navigate) > 0 && !LocalPath(out.Navigate) {
		return sdk.Result{}, ErrInvalid
	}
	if err := validateSearchHits(out.Hits); err != nil {
		return sdk.Result{}, err
	}
	if err := validateEnqueue(out.Enqueue); err != nil {
		return sdk.Result{}, err
	}
	return out, nil
}

func validateEnqueue(spec *sdk.EnqueueSpec) error {
	if spec == nil {
		return nil
	}
	if len(spec.Input) == 0 || len(spec.Input) > 8192 {
		return ErrInvalid
	}
	if spec.Label != "" && !validText(spec.Label, 128) {
		return ErrInvalid
	}
	return nil
}

func enqueueResult(args []json.RawMessage) (sdk.Result, error) {
	if len(args) < 1 || len(args) > 2 {
		return sdk.Result{}, ErrInvalid
	}
	var spec sdk.EnqueueSpec
	if json.Unmarshal(args[0], &spec.Input) != nil {
		return sdk.Result{}, ErrInvalid
	}
	if len(args) == 2 && string(args[1]) != "null" && json.Unmarshal(args[1], &spec.Label) != nil {
		return sdk.Result{}, ErrInvalid
	}
	if err := validateEnqueue(&spec); err != nil {
		return sdk.Result{}, err
	}
	return sdk.Result{Enqueue: &spec}, nil
}

func interactiveHook(hook string) bool { return hook == "run" || hook == "page" || hook == "onOpen" }

func ui(name string, args []json.RawMessage) (sdk.Result, error) {
	var r sdk.Result
	switch name {
	case "pickPath", "custom":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		view := sdk.View{Kind: name}
		if name == "pickPath" {
			if json.Unmarshal(args[0], &view.PickPath) != nil || view.PickPath == nil {
				return r, ErrInvalid
			}
			r.Title = view.PickPath.Title
		} else {
			if json.Unmarshal(args[0], &view.Custom) != nil || view.Custom == nil {
				return r, ErrInvalid
			}
			r.Title = view.Custom.Title
		}
		if err := validateView(&view); err != nil {
			return r, err
		}
		r.View = &view
		return r, nil
	case "list":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		var spec sdk.ListView
		if json.Unmarshal(args[0], &spec) != nil || validateList(&spec) != nil {
			return r, ErrInvalid
		}
		r.Title = spec.Title
		r.Toast = spec.Toast
		r.View = &sdk.View{Kind: "list", List: &spec}
		return r, nil
	case "detail":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		var spec sdk.DetailView
		if json.Unmarshal(args[0], &spec) != nil || validateDetail(&spec) != nil {
			return r, ErrInvalid
		}
		r.Title = spec.Title
		r.Toast = spec.Toast
		r.View = &sdk.View{Kind: "detail", Detail: &spec}
		return r, nil
	case "form":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		var spec sdk.FormView
		if json.Unmarshal(args[0], &spec) != nil || validateForm(&spec) != nil {
			return r, ErrInvalid
		}
		r.Title = spec.Title
		r.Toast = spec.Toast
		for _, field := range spec.Fields {
			if field.Type == "password" {
				r.Password = true
			}
		}
		r.View = &sdk.View{Kind: "form", Form: &spec}
		return r, nil
	case "grid":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		var spec sdk.GridView
		if json.Unmarshal(args[0], &spec) != nil || validateGrid(&spec) != nil {
			return r, ErrInvalid
		}
		r.Title = spec.Title
		r.Toast = spec.Toast
		r.View = &sdk.View{Kind: "grid", Grid: &spec}
		return r, nil
	case "media":
		if len(args) != 1 {
			return r, ErrInvalid
		}
		var spec sdk.MediaView
		if json.Unmarshal(args[0], &spec) != nil || validateMedia(&spec) != nil {
			return r, ErrInvalid
		}
		r.Title = spec.Title
		r.Toast = spec.Toast
		r.View = &sdk.View{Kind: "media", Media: &spec}
		return r, nil
	case "toast":
		if len(args) < 1 || len(args) > 2 {
			return r, ErrInvalid
		}
		var t sdk.Toast
		if json.Unmarshal(args[0], &t.Title) != nil {
			return r, ErrInvalid
		}
		if len(args) == 2 && string(args[1]) != "null" && json.Unmarshal(args[1], &t.Tone) != nil {
			return r, ErrInvalid
		}
		if validateToast(&t) != nil {
			return r, ErrInvalid
		}
		r.Toast = &t
		r.Text = t.Title
		return r, nil
	}
	var fields []any
	switch name {
	case "message":
		fields = []any{&r.Text, &r.Title}
	case "table":
		fields = []any{&r.Columns, &r.Rows, &r.Title}
	case "copy":
		fields = []any{&r.Copy, &r.Text}
	case "prompt":
		fields = []any{&r.Prompt, &r.Password, &r.Choices}
	}
	if len(args) == 0 || len(args) > len(fields) {
		return r, ErrInvalid
	}
	for i, a := range args {
		if json.Unmarshal(a, fields[i]) != nil {
			return r, ErrInvalid
		}
	}
	return r, nil
}
