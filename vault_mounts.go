package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/veracrypt"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const vaultIdleTimeout = 30 * time.Minute

type mountKey struct {
	user string
	id   string
}

type mountedVault struct {
	vol       *veracrypt.Volume
	fs        *veracrypt.FS
	vaultPath []string
	lastUsed  time.Time
}

type vaultManager struct {
	mu     sync.Mutex
	mounts map[mountKey]*mountedVault
	stop   chan struct{}
	done   chan struct{}
}

func newVaultManager() *vaultManager {
	m := &vaultManager{
		mounts: make(map[mountKey]*mountedVault),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	go m.reapLoop()
	return m
}

func (m *vaultManager) reapLoop() {
	defer close(m.done)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-ticker.C:
			m.mu.Lock()
			for k, mv := range m.mounts {
				if now.Sub(mv.lastUsed) > vaultIdleTimeout {
					_ = mv.vol.Close()
					delete(m.mounts, k)
				}
			}
			m.mu.Unlock()
		}
	}
}

func (m *vaultManager) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	<-m.done
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, mv := range m.mounts {
		_ = mv.vol.Close()
		delete(m.mounts, k)
	}
}

func (m *vaultManager) IsMounted(user, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.mounts[mountKey{user: user, id: id}]
	return ok
}

func (m *vaultManager) Get(user, id string) (*mountedVault, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mv, ok := m.mounts[mountKey{user: user, id: id}]
	if ok {
		mv.lastUsed = time.Now()
	}
	return mv, ok
}

func (m *vaultManager) Register(user, id string, vaultPath []string, vol *veracrypt.Volume, fsys *veracrypt.FS) *mountedVault {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := mountKey{user: user, id: id}
	if old, ok := m.mounts[key]; ok {
		_ = old.vol.Close()
	}
	mv := &mountedVault{
		vol:       vol,
		fs:        fsys,
		vaultPath: append([]string{}, vaultPath...),
		lastUsed:  time.Now(),
	}
	m.mounts[key] = mv
	return mv
}

func (m *vaultManager) Unmount(user, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := mountKey{user: user, id: id}
	if mv, ok := m.mounts[key]; ok {
		_ = mv.vol.Close()
		delete(m.mounts, key)
	}
}

func (m *vaultManager) UnmountUser(user string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, mv := range m.mounts {
		if k.user == user {
			_ = mv.vol.Close()
			delete(m.mounts, k)
		}
	}
}

func (s *server) ensureVaultMounted(a account, locID string, vaultPath []string, password string, writable bool) (*mountedVault, error) {
	if mv, ok := s.vaults.Get(a.Username, locID); ok {
		if slices.Equal(mv.vaultPath, vaultPath) && (!writable || !mv.vol.ReadOnly()) {
			return mv, nil
		}
		s.vaults.Unmount(a.Username, locID)
	}
	if password == "" {
		return nil, veracrypt.ErrInvalidPassword
	}
	var f *os.File
	var err error
	readOnly := !writable
	if writable {
		f, _, err = a.local.openRW(vaultPath)
		if err != nil && errors.Is(err, os.ErrPermission) {
			readOnly = true
			f, _, err = a.local.open(vaultPath)
		}
	} else {
		f, _, err = a.local.open(vaultPath)
	}
	if err != nil {
		return nil, err
	}
	vol, err := veracrypt.Open(f, password, readOnly)
	if err != nil {
		f.Close()
		return nil, err
	}
	fsys, err := veracrypt.OpenFS(vol)
	if err != nil {
		vol.Close()
		return nil, err
	}
	return s.vaults.Register(a.Username, locID, vaultPath, vol, fsys), nil
}

func vaultEntriesToSDK(entries []veracrypt.Entry, writable bool) []plugins.Entry {
	rights := []string{"read", "download"}
	if writable {
		rights = append(rights, "write", "delete")
	}
	out := make([]plugins.Entry, 0, len(entries))
	for _, e := range entries {
		ver := tokenHash(e.Name + ":" + strconv.FormatInt(e.Size, 10) + ":" + strconv.FormatInt(e.Modified.UnixNano(), 10))
		out = append(out, plugins.Entry{
			Name:      e.Name,
			Directory: e.Directory,
			Size:      e.Size,
			Modified:  e.Modified.UnixMilli(),
			Version:   ver,
			Rights:    rights,
		})
	}
	return out
}

func vaultError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, veracrypt.ErrInvalidPassword):
		httpx.Fail(w, 422, veracrypt.ErrInvalidPassword.Error())
	case errors.Is(err, veracrypt.ErrUnsupportedFS):
		httpx.Fail(w, 422, veracrypt.ErrUnsupportedFS.Error())
	case errors.Is(err, veracrypt.ErrNoSpace):
		httpx.Fail(w, 422, veracrypt.ErrNoSpace.Error())
	case errors.Is(err, veracrypt.ErrReadOnly):
		httpx.Fail(w, 403, veracrypt.ErrReadOnly.Error())
	case errors.Is(err, veracrypt.ErrNameInvalid):
		httpx.Fail(w, 400, veracrypt.ErrNameInvalid.Error())
	case errors.Is(err, fs.ErrExist):
		httpx.Fail(w, 409, "同名文件或目录已存在，未覆盖")
	case errors.Is(err, fs.ErrNotExist):
		httpx.Fail(w, 404, "文件或目录不存在")
	case errors.Is(err, os.ErrPermission):
		httpx.Deny(w)
	default:
		httpx.Fail(w, 422, "加密卷操作失败，请检查密码、路径与权限")
	}
}

func (s *server) vaultAPI(w http.ResponseWriter, r *http.Request, a account, prog *plugins.Program, data plugins.Data, in plugins.Input) {
	ctx, action := r.Context(), r.PathValue("action")
	p := prog.Manifest()
	switch action {
	case "forget":
		s.vaults.Unmount(a.Username, in.ID)
		if e := data.Forget(ctx, in.ID); e != nil {
			pluginFailure(w, e)
			return
		}
		httpx.Send(w, 200, true)
		return
	case "unmount":
		if in.ID == "" {
			httpx.BadInput(w)
			return
		}
		s.vaults.Unmount(a.Username, in.ID)
		httpx.Send(w, 200, true)
		return
	case "create":
		if a.Conservative() || !a.allow(in.Path, "write") || len(in.Path) == 0 {
			httpx.Deny(w)
			return
		}
		fileName := in.Path[len(in.Path)-1]
		if !fsroot.LocalPath(in.Path) || !a.allow(in.Path, "write") {
			httpx.BadInput(w)
			return
		}
		password := in.Secrets["password"]
		if !validSecret(password) {
			httpx.Fail(w, 400, "请输入有效的加密卷密码")
			return
		}
		sizeBytes := in.Size
		if sizeBytes == 0 {
			sizeBytes = 64 << 20
		}
		if sizeBytes < veracrypt.MinVolumeSize || sizeBytes > veracrypt.MaxVolumeSize || sizeBytes%veracrypt.SectorSize != 0 {
			httpx.Fail(w, 400, "加密卷大小需在 4 MiB 到 16 GiB 之间")
			return
		}
		dirParts := in.Path[:len(in.Path)-1]
		f, err := a.local.createExclusive(dirParts, fileName)
		if err != nil {
			vaultError(w, err)
			return
		}
		volLabel := strings.TrimSpace(in.Label)
		if volLabel == "" {
			volLabel = trimVaultExt(fileName)
		}
		vol, err := veracrypt.Create(f, sizeBytes, password, volLabel)
		if err != nil {
			f.Close()
			if d, derr := a.local.directory(dirParts); derr == nil {
				_ = d.Remove(fileName)
				d.Close()
			}
			vaultError(w, err)
			return
		}
		fsys, err := veracrypt.OpenFS(vol)
		if err != nil {
			vol.Close()
			vaultError(w, err)
			return
		}
		relPath := strings.Join(in.Path, "/")
		saveIn := plugins.Input{
			Label:    volLabel,
			Profile:  plugins.Profile{"path": relPath},
			Secrets:  plugins.Profile{"password": password},
			Remember: plugins.CanRemember(),
		}
		loc, err := data.Save(ctx, p, saveIn)
		if err != nil {
			vol.Close()
			pluginFailure(w, err)
			return
		}
		s.vaults.Register(a.Username, loc.ID, in.Path, vol, fsys)
		loc.Mounted = true
		s.fileEvent(a, "created", in.Path, nil)
		httpx.Send(w, 200, map[string]any{"location": loc, "entries": []plugins.Entry{}})
		return
	case "connect":
		if len(in.Path) > 0 {
			httpx.BadInput(w)
			return
		}
		resolved, err := data.Resolve(ctx, p, in, true)
		if err != nil {
			pluginFailure(w, err)
			return
		}
		vaultPath, ok := plugins.ParseVaultPath(resolved.Profile["path"])
		if !ok || !a.allow(vaultPath, "download") {
			httpx.Deny(w)
			return
		}
		writable := !a.Conservative() && a.allow(vaultPath, "write")
		// Verify unlock BEFORE saving location so bad passwords never pollute sidebar.
		var f *os.File
		readOnly := !writable
		if writable {
			f, _, err = a.local.openRW(vaultPath)
			if err != nil && errors.Is(err, os.ErrPermission) {
				readOnly = true
				f, _, err = a.local.open(vaultPath)
			}
		} else {
			f, _, err = a.local.open(vaultPath)
		}
		if err != nil {
			vaultError(w, err)
			return
		}
		vol, err := veracrypt.Open(f, resolved.Secrets["password"], readOnly)
		if err != nil {
			f.Close()
			vaultError(w, err)
			return
		}
		fsys, err := veracrypt.OpenFS(vol)
		if err != nil {
			vol.Close()
			vaultError(w, err)
			return
		}
		if resolved.Label == "" && in.ID == "" {
			resolved.Label = trimVaultExt(vaultPath[len(vaultPath)-1])
		}
		loc, err := data.Save(ctx, p, resolved)
		if err != nil {
			vol.Close()
			pluginFailure(w, err)
			return
		}
		mv := s.vaults.Register(a.Username, loc.ID, vaultPath, vol, fsys)
		loc.Mounted = true
		entries, err := mv.fs.List(nil)
		if err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, map[string]any{
			"location": loc,
			"entries":  vaultEntriesToSDK(entries, !mv.vol.ReadOnly()),
		})
		return
	}

	// All remaining actions operate on an existing location ID.
	if in.ID == "" {
		httpx.BadInput(w)
		return
	}
	mv, ok := s.vaults.Get(a.Username, in.ID)
	if !ok {
		resolved, err := data.Resolve(ctx, p, plugins.Input{ID: in.ID, Secrets: in.Secrets}, true)
		if err != nil {
			pluginFailure(w, err)
			return
		}
		vaultPath, valid := plugins.ParseVaultPath(resolved.Profile["path"])
		if !valid || !a.allow(vaultPath, "download") {
			httpx.Deny(w)
			return
		}
		writable := !a.Conservative() && a.allow(vaultPath, "write")
		mv, err = s.ensureVaultMounted(a, in.ID, vaultPath, resolved.Secrets["password"], writable)
		if err != nil {
			vaultError(w, err)
			return
		}
	}

	switch action {
	case "list":
		rawEntries, err := mv.fs.List(in.Path)
		if err != nil {
			vaultError(w, err)
			return
		}
		sdkEntries := vaultEntriesToSDK(rawEntries, !mv.vol.ReadOnly())
		// Run plugin list hook when available so plugin sorting/filtering applies consistently.
		req := sdk.Request{Hook: "list", User: a.Username, Locale: plugins.RequestLocale(r), Directory: in.Path}
		called := false
		bridge := func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
			if method == "storage.list" && !called && len(args) == 0 {
				called = true
				return sdkEntries, nil
			}
			return data.Call(ctx, method, args)
		}
		if out, err := prog.Call(ctx, req, bridge); err == nil && called && out.Entries != nil {
			httpx.Send(w, 200, out.Entries)
			return
		}
		httpx.Send(w, 200, sdkEntries)
	case "stat":
		free, total := mv.fs.FreeSpace()
		info := mv.vol.Info()
		httpx.Send(w, 200, map[string]any{
			"free":     free,
			"total":    total,
			"fsType":   mv.fs.Type(),
			"readOnly": mv.vol.ReadOnly(),
			"cipher":   info.Cipher,
			"hash":     info.Hash,
			"path":     strings.Join(mv.vaultPath, "/"),
		})
	case "read":
		if len(in.Path) == 0 {
			httpx.BadInput(w)
			return
		}
		fr, err := mv.fs.OpenFile(in.Path)
		if err != nil {
			vaultError(w, err)
			return
		}
		attachment(w, fr.Name())
		w.Header().Set("Content-Length", strconv.FormatInt(fr.Size(), 10))
		_, _ = io.Copy(w, fr)
	case "import":
		if len(in.Path) == 0 || !fsroot.LocalPath(in.Destination) {
			httpx.BadInput(w)
			return
		}
		fr, err := mv.fs.OpenFile(in.Path)
		if err != nil {
			vaultError(w, err)
			return
		}
		dstPath := appendCopy(in.Destination, fr.Name())
		if !a.allow(dstPath, "write") {
			httpx.Deny(w)
			return
		}
		err = a.local.publish(ctx, in.Destination, fr.Name(), fr, fr.Size())
		if err == nil {
			s.fileEvent(a, "created", dstPath, nil)
		}
		result(w, true, err)
	case "export":
		if mv.vol.ReadOnly() {
			httpx.Deny(w)
			return
		}
		if len(in.Path) == 0 || !fsroot.LocalPath(in.Path) || !a.allow(in.Path, "download") {
			httpx.Deny(w)
			return
		}
		f, item, err := a.local.open(in.Path)
		if err != nil {
			result(w, nil, err)
			return
		}
		defer f.Close()
		if _, err := mv.fs.WriteFile(in.Destination, item.Name, f, in.Overwrite); err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, true)
	case "mkdir":
		if mv.vol.ReadOnly() || len(in.Path) == 0 {
			httpx.Deny(w)
			return
		}
		if err := mv.fs.Mkdir(in.Path); err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, true)
	case "move":
		if mv.vol.ReadOnly() || len(in.Path) == 0 || len(in.Destination) == 0 {
			httpx.BadInput(w)
			return
		}
		if err := mv.fs.Move(in.Path, in.Destination); err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, true)
	case "delete":
		if mv.vol.ReadOnly() || len(in.Path) == 0 {
			httpx.BadInput(w)
			return
		}
		if err := mv.fs.Remove(in.Path); err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, true)
	case "text-read":
		if len(in.Path) == 0 {
			httpx.BadInput(w)
			return
		}
		raw, entry, err := mv.fs.Read(in.Path, 4<<20)
		if err != nil {
			vaultError(w, err)
			return
		}
		if !utf8.Valid(raw) {
			httpx.Fail(w, 415, "该文件不是 UTF-8 文本")
			return
		}
		httpx.Send(w, 200, map[string]any{
			"text":     string(raw),
			"size":     entry.Size,
			"modified": entry.Modified.UnixMilli(),
		})
	case "text-save":
		if mv.vol.ReadOnly() || len(in.Path) == 0 || len(in.Text) > 4<<20 {
			httpx.BadInput(w)
			return
		}
		dir := in.Path[:len(in.Path)-1]
		name := in.Path[len(in.Path)-1]
		if _, err := mv.fs.WriteFile(dir, name, strings.NewReader(in.Text), in.Overwrite); err != nil {
			vaultError(w, err)
			return
		}
		httpx.Send(w, 200, true)
	default:
		httpx.Fail(w, 404, "未知操作")
	}
}

func (s *server) vaultUpload(w http.ResponseWriter, r *http.Request, a account, id string) {
	if !a.adminBrowser() {
		httpx.Deny(w)
		return
	}
	locID := r.URL.Query().Get("location")
	dir := r.URL.Query()["dir"]
	name := r.URL.Query().Get("name")
	if locID == "" || !plugins.ValidPath(dir) || !plugins.Segment(name) {
		httpx.BadInput(w)
		return
	}
	mv, ok := s.vaults.Get(a.Username, locID)
	if !ok {
		httpx.Fail(w, 409, "加密卷未挂载，请重新解锁")
		return
	}
	if mv.vol.ReadOnly() {
		httpx.Deny(w)
		return
	}
	const maxFATFile = (4 << 30) - 1
	body := http.MaxBytesReader(w, r.Body, maxFATFile)
	if _, err := mv.fs.WriteFile(dir, name, body, false); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			httpx.Fail(w, 413, "单文件不能超过 4 GiB")
			return
		}
		vaultError(w, err)
		return
	}
	httpx.Send(w, 200, true)
}

func trimVaultExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".hc", ".tc", ".vc"} {
		if strings.HasSuffix(lower, ext) && len(name) > len(ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}
