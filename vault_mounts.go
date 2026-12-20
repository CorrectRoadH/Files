package main

import (
	"context"
	"encoding/base64"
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

const (
	maxVaultKeyfileBytes = 1 << 20
	maxVaultKeyfiles     = 32
	maxUploadedKeyfiles  = 8
)

func wipeKeyfiles(keys [][]byte) {
	for _, k := range keys {
		for i := range k {
			k[i] = 0
		}
	}
}

func parseVaultKeyfilePaths(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var out []string
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
			return nil, veracrypt.ErrInvalidVolume
		}
	} else {
		for _, part := range strings.Split(trimmed, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	if len(out) > maxVaultKeyfiles {
		return nil, veracrypt.ErrInvalidVolume
	}
	return out, nil
}

func loadVaultKeyfiles(a account, localSpec string, uploadedB64 []string) ([][]byte, error) {
	localPaths, err := parseVaultKeyfilePaths(localSpec)
	if err != nil {
		return nil, err
	}
	if len(uploadedB64) > maxUploadedKeyfiles || len(localPaths)+len(uploadedB64) > maxVaultKeyfiles {
		return nil, veracrypt.ErrInvalidVolume
	}
	var result [][]byte
	for _, rawPath := range localPaths {
		parts, ok := plugins.ParseVaultPath(rawPath)
		if !ok {
			wipeKeyfiles(result)
			return nil, veracrypt.ErrInvalidVolume
		}
		if !a.allow(parts, "download") {
			wipeKeyfiles(result)
			return nil, os.ErrPermission
		}
		f, st, err := a.local.open(parts)
		if err != nil {
			wipeKeyfiles(result)
			return nil, err
		}
		if st.Directory {
			f.Close()
			wipeKeyfiles(result)
			return nil, veracrypt.ErrInvalidVolume
		}
		buf, rerr := io.ReadAll(io.LimitReader(f, maxVaultKeyfileBytes))
		f.Close()
		if rerr != nil {
			wipeKeyfiles(result)
			return nil, rerr
		}
		result = append(result, buf)
	}
	for _, b64 := range uploadedB64 {
		clean := strings.TrimSpace(b64)
		if clean == "" {
			continue
		}
		if len(clean) > 2<<20 {
			wipeKeyfiles(result)
			return nil, veracrypt.ErrInvalidVolume
		}
		decoded, err := base64.StdEncoding.DecodeString(clean)
		if err != nil || len(decoded) > maxVaultKeyfileBytes {
			wipeKeyfiles(result)
			return nil, veracrypt.ErrInvalidVolume
		}
		result = append(result, decoded)
	}
	return result, nil
}

func parseVaultOpenOptions(a account, profile, secrets plugins.Profile, uploadedB64 []string, writable bool) (veracrypt.OpenOptions, error) {
	password := secrets["password"]
	var pim int
	if rawPIM := strings.TrimSpace(profile["pim"]); rawPIM != "" {
		n, err := strconv.Atoi(rawPIM)
		if err != nil || n < 0 || n > 10000 {
			return veracrypt.OpenOptions{}, veracrypt.ErrInvalidVolume
		}
		pim = n
	}
	keyfiles, err := loadVaultKeyfiles(a, profile["keyfiles"], uploadedB64)
	if err != nil {
		return veracrypt.OpenOptions{}, err
	}
	if password == "" && len(keyfiles) == 0 {
		return veracrypt.OpenOptions{}, veracrypt.ErrInvalidPassword
	}
	readOnly := !writable || profile["readOnly"] == "true"
	return veracrypt.OpenOptions{
		Password: password,
		PIM:      pim,
		Keyfiles: keyfiles,
		Hash:     strings.ToLower(strings.TrimSpace(profile["hash"])),
		Hidden:   profile["hidden"] == "true",
		ReadOnly: readOnly,
	}, nil
}

func (s *server) ensureVaultMounted(a account, locID string, vaultPath []string, profile, secrets plugins.Profile, uploadedB64 []string, writable bool) (*mountedVault, error) {
	wantReadOnly := !writable || profile["readOnly"] == "true"
	if mv, ok := s.vaults.Get(a.Username, locID); ok {
		if slices.Equal(mv.vaultPath, vaultPath) && (wantReadOnly || !mv.vol.ReadOnly()) {
			return mv, nil
		}
		s.vaults.Unmount(a.Username, locID)
	}
	opts, err := parseVaultOpenOptions(a, profile, secrets, uploadedB64, writable)
	if err != nil {
		return nil, err
	}
	defer wipeKeyfiles(opts.Keyfiles)
	var f *os.File
	if !opts.ReadOnly {
		f, _, err = a.local.openRW(vaultPath)
		if err != nil && errors.Is(err, os.ErrPermission) {
			opts.ReadOnly = true
			f, _, err = a.local.open(vaultPath)
		}
	} else {
		f, _, err = a.local.open(vaultPath)
	}
	if err != nil {
		return nil, err
	}
	vol, err := veracrypt.OpenWithOptions(f, opts)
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
		if password != "" && !validSecret(password) {
			httpx.Fail(w, 400, "请输入有效的加密卷密码")
			return
		}
		pim := in.PIM
		if pim == 0 && strings.TrimSpace(in.Profile["pim"]) != "" {
			n, err := strconv.Atoi(strings.TrimSpace(in.Profile["pim"]))
			if err != nil || n < 0 || n > 10000 {
				httpx.Fail(w, 400, "PIM 需为 1 到 10000 之间的整数")
				return
			}
			pim = n
		}
		if pim < 0 || pim > 10000 {
			httpx.Fail(w, 400, "PIM 需为 1 到 10000 之间的整数")
			return
		}
		keyfiles, err := loadVaultKeyfiles(a, in.Profile["keyfiles"], in.KeyfileData)
		if err != nil {
			vaultError(w, err)
			return
		}
		defer wipeKeyfiles(keyfiles)
		if password == "" && len(keyfiles) == 0 {
			httpx.Fail(w, 400, "请输入卷密码或至少选择一个密钥文件")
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
		hashName := strings.ToLower(strings.TrimSpace(in.Hash))
		if hashName == "" {
			hashName = strings.ToLower(strings.TrimSpace(in.Profile["hash"]))
		}
		vol, err := veracrypt.CreateWithOptions(f, veracrypt.CreateOptions{
			TotalSize: sizeBytes,
			Password:  password,
			PIM:       pim,
			Keyfiles:  keyfiles,
			Cipher:    strings.ToLower(strings.TrimSpace(in.Cipher)),
			Hash:      hashName,
			Label:     volLabel,
		})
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
		pimStr := ""
		if pim > 0 {
			pimStr = strconv.Itoa(pim)
		}
		saveProfile := plugins.Profile{
			"path":     relPath,
			"pim":      pimStr,
			"hash":     vol.Info().Hash,
			"keyfiles": strings.TrimSpace(in.Profile["keyfiles"]),
			"hidden":   "false",
			"readOnly": "false",
		}
		saveSecrets := plugins.Profile{}
		if password != "" {
			saveSecrets["password"] = password
		}
		saveIn := plugins.Input{
			Label:    volLabel,
			Profile:  saveProfile,
			Secrets:  saveSecrets,
			Remember: plugins.CanRemember() && len(in.KeyfileData) == 0,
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
		opts, err := parseVaultOpenOptions(a, resolved.Profile, resolved.Secrets, in.KeyfileData, writable)
		if err != nil {
			vaultError(w, err)
			return
		}
		defer wipeKeyfiles(opts.Keyfiles)
		// Verify unlock BEFORE saving location so bad passwords/keyfiles/PIM never pollute sidebar.
		var f *os.File
		if !opts.ReadOnly {
			f, _, err = a.local.openRW(vaultPath)
			if err != nil && errors.Is(err, os.ErrPermission) {
				opts.ReadOnly = true
				f, _, err = a.local.open(vaultPath)
			}
		} else {
			f, _, err = a.local.open(vaultPath)
		}
		if err != nil {
			vaultError(w, err)
			return
		}
		vol, err := veracrypt.OpenWithOptions(f, opts)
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
		if len(in.KeyfileData) > 0 {
			resolved.Remember = false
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
		mv, err = s.ensureVaultMounted(a, in.ID, vaultPath, resolved.Profile, resolved.Secrets, in.KeyfileData, writable)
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
			"pim":      info.PIM,
			"hidden":   info.Hidden,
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
