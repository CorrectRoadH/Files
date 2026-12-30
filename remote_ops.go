package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/veracrypt"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

type remoteTransfer struct {
	Direction  string `json:"direction"`  // "to-local" | "from-local"
	Provider   string `json:"provider"`   // "smb" | "webdav" | "s3" | "veracrypt"
	LocationID string `json:"locationId"` // saved provider location id
	Revision   string `json:"revision"`   // pinned plugin revision
}

// providerUpload streams an uploaded file directly into a writable storage
// provider (VeraCrypt FAT container or rclone SMB/WebDAV/S3).
func (s *server) providerUpload(w http.ResponseWriter, r *http.Request, a account, id string) {
	if id == "veracrypt" {
		s.vaultUpload(w, r, a, id)
		return
	}
	if !a.adminBrowser() || a.Conservative() || !a.allow(nil, "write") {
		httpx.Deny(w)
		return
	}
	q := r.URL.Query()
	locID := q.Get("location")
	rev := q.Get("revision")
	var relPath []string
	if locID == "" || rev == "" || json.Unmarshal([]byte(q.Get("path")), &relPath) != nil || len(relPath) == 0 || !fsroot.ValidPath(relPath) {
		httpx.BadInput(w)
		return
	}
	prog, ctx, release, e := s.apps.Acquire(r.Context(), a.Username, id, rev)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	defer release()
	p := prog.Manifest()
	kind := plugins.TransportKind(p)
	if !p.Provider || kind == "" || kind == "vault" {
		httpx.BadInput(w)
		return
	}
	data := s.apps.Data(a.Username, p.ID, rev)
	in, e := data.Resolve(ctx, p, plugins.Input{ID: locID, Revision: rev, Path: relPath}, true)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	if !plugins.CanMutateRemotePath(kind, in.Profile, relPath) {
		httpx.Fail(w, 400, "请先进入具体的共享目录再上传文件")
		return
	}
	if e := s.transport.StreamWrite(ctx, kind, in, r.Body); e != nil {
		httpx.Fail(w, 422, "上传到远程存储失败，请检查权限和连接状态")
		return
	}
	httpx.Send(w, 200, true)
}

// remoteMedia streams downloads and inline media directly from rclone-backed
// providers (SMB, WebDAV, S3) without buffering in memory or enforcing a 32 MiB cap.
func (s *server) remoteMedia(w http.ResponseWriter, r *http.Request, a account, provID string) {
	if !a.adminBrowser() {
		httpx.Deny(w)
		return
	}
	q := r.URL.Query()
	locID := q.Get("location")
	var relPath []string
	if locID == "" || json.Unmarshal([]byte(q.Get("path")), &relPath) != nil || len(relPath) == 0 || !fsroot.ValidPath(relPath) {
		httpx.BadInput(w)
		return
	}
	ctx := r.Context()
	apps, e := s.apps.Installed(ctx, a.Username)
	if e != nil {
		httpx.Fail(w, 500, "无法加载插件")
		return
	}
	var app *plugins.Installed
	for i := range apps {
		if apps[i].ID == provID && apps[i].Enabled && apps[i].Provider {
			app = &apps[i]
			break
		}
	}
	if app == nil {
		httpx.Fail(w, 404, "远程存储插件未启用")
		return
	}
	kind := plugins.TransportKind(app.Manifest)
	if kind == "" || kind == "vault" {
		httpx.BadInput(w)
		return
	}
	data := s.apps.Data(a.Username, app.ID, app.Revision)
	in, e := data.Resolve(ctx, app.Manifest, plugins.Input{ID: locID, Revision: app.Revision, Path: relPath}, true)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	action := r.PathValue("action")
	switch action {
	case "download":
		err := s.transport.StreamRead(ctx, kind, in, func(entry plugins.Entry) {
			attachment(w, entry.Name)
			if entry.Size >= 0 {
				w.Header().Set("Content-Length", strconv.FormatInt(entry.Size, 10))
			}
		}, w)
		if err != nil && w.Header().Get("Content-Disposition") == "" {
			httpx.Fail(w, 422, "无法下载远程文件")
		}
	case "stream":
		name := relPath[len(relPath)-1]
		mimeType := safeMediaExt(name)
		if mimeType == "" {
			httpx.Fail(w, 415, "不支持的媒体格式")
			return
		}
		if mimeType == "application/pdf" {
			var magicChecked bool
			var magicBuf [5]byte
			var magicLen int
			pw := &pdfCheckWriter{
				w: w,
				onReady: func(entry plugins.Entry) {
					w.Header().Set("Content-Type", mimeType)
					w.Header().Set("Content-Security-Policy", mediaCSP(mimeType))
					if entry.Size >= 0 {
						w.Header().Set("Content-Length", strconv.FormatInt(entry.Size, 10))
					}
				},
				checked: &magicChecked,
				buf:     &magicBuf,
				n:       &magicLen,
			}
			err := s.transport.StreamRead(ctx, kind, in, func(entry plugins.Entry) {
				pw.entry = entry
			}, pw)
			if err != nil && !pw.started {
				if errors.Is(err, errBadPDF) {
					httpx.Fail(w, 415, "不支持的媒体格式")
				} else {
					httpx.Fail(w, 422, "无法读取远程媒体文件")
				}
			} else if !pw.started {
				httpx.Fail(w, 415, "不支持的媒体格式")
			}
			return
		}
		err := s.transport.StreamRead(ctx, kind, in, func(entry plugins.Entry) {
			w.Header().Set("Content-Type", mimeType)
			w.Header().Set("Content-Security-Policy", mediaCSP(mimeType))
			if entry.Size >= 0 {
				w.Header().Set("Content-Length", strconv.FormatInt(entry.Size, 10))
			}
		}, w)
		if err != nil && w.Header().Get("Content-Type") == "" {
			httpx.Fail(w, 422, "无法读取远程媒体文件")
		}
	default:
		httpx.Fail(w, 422, "远程存储暂不支持服务端转码或缩略图")
	}
}

// remoteWriteAPI handles writable and text-editing operations on rclone-backed
// storage providers (SMB, WebDAV, S3).
func (s *server) remoteWriteAPI(w http.ResponseWriter, r *http.Request, a account, p sdk.Manifest, data plugins.Data, in plugins.Input, action string) {
	ctx := r.Context()
	kind := plugins.TransportKind(p)
	if action != "text-read" && (a.Conservative() || !a.allow(nil, "write")) {
		httpx.Deny(w)
		return
	}
	if in.ID == "" || in.Profile != nil || len(in.Path) == 0 {
		httpx.BadInput(w)
		return
	}
	var e error
	in, e = data.Resolve(ctx, p, in, true)
	if e != nil {
		pluginFailure(w, a.adminBrowser(), e)
		return
	}
	switch action {
	case "text-read":
		text, err := s.transport.ReadText(ctx, kind, in, 4<<20)
		if err != nil {
			httpx.Fail(w, 422, "无法读取远程文本文件（可能超过 4 MiB 或连接失败）")
			return
		}
		httpx.Send(w, 200, map[string]string{"text": text})
	case "text-save":
		if !plugins.CanMutateRemotePath(kind, in.Profile, in.Path) {
			httpx.Fail(w, 400, "请先进入具体的共享目录再创建或保存文件")
			return
		}
		if len(in.Text) > 4<<20 {
			httpx.Fail(w, 413, "文本文件超过 4 MiB 上限")
			return
		}
		if !in.Overwrite {
			if _, err := s.transport.Stat(ctx, kind, in); err == nil {
				httpx.Fail(w, 409, "同名文件已存在")
				return
			}
		}
		if err := s.transport.StreamWrite(ctx, kind, in, strings.NewReader(in.Text)); err != nil {
			httpx.Fail(w, 422, "保存到远程存储失败，请检查权限")
			return
		}
		httpx.Send(w, 200, true)
	case "mkdir":
		if !plugins.CanMutateRemotePath(kind, in.Profile, in.Path) {
			httpx.Fail(w, 400, "请先进入具体的共享目录再新建文件夹")
			return
		}
		if err := s.transport.Mkdir(ctx, kind, in); err != nil {
			httpx.Fail(w, 422, "新建远程文件夹失败，请检查权限")
			return
		}
		httpx.Send(w, 200, true)
	case "move":
		if !plugins.CanMutateRemotePath(kind, in.Profile, in.Path) || !plugins.CanMutateRemotePath(kind, in.Profile, in.Destination) {
			httpx.Fail(w, 400, "源路径或目标路径无效")
			return
		}
		if err := s.transport.Move(ctx, kind, in, in.Destination); err != nil {
			httpx.Fail(w, 422, "重命名或移动远程项目失败，请检查权限")
			return
		}
		httpx.Send(w, 200, true)
	case "delete":
		if !plugins.CanMutateRemotePath(kind, in.Profile, in.Path) {
			httpx.Fail(w, 400, "无法直接删除共享根目录")
			return
		}
		st, err := s.transport.Stat(ctx, kind, in)
		if err != nil {
			httpx.Fail(w, 404, "远程项目不存在或无法访问")
			return
		}
		if err := s.transport.Delete(ctx, kind, in, st.Directory); err != nil {
			httpx.Fail(w, 422, "删除远程项目失败，请检查权限")
			return
		}
		httpx.Send(w, 200, true)
	default:
		httpx.BadInput(w)
	}
}

// safeLocalDir verifies every path segment inside a.local.root without following
// symlinks and returns the canonical OS path for external streaming tools (rclone).
func safeLocalDir(a account, relDir []string) (string, error) {
	if !fsroot.LocalPath(relDir) {
		return "", plugins.ErrInvalid
	}
	dir, err := a.local.directory(relDir)
	if err != nil {
		return "", err
	}
	rawPath := dir.Name()
	dir.Close()
	realRoot, err := filepath.EvalSymlinks(a.local.root.Name())
	if err != nil {
		return "", plugins.ErrInvalid
	}
	realPath, err := filepath.EvalSymlinks(rawPath)
	if err != nil {
		return "", plugins.ErrInvalid
	}
	expected := filepath.Join(append([]string{realRoot}, relDir...)...)
	if realPath != expected {
		return "", plugins.ErrInvalid
	}
	return realPath, nil
}

// safeLocalEntry verifies a regular file or directory inside a.local.root
// without following symlinks and returns its canonical OS path and stat entry.
func safeLocalEntry(a account, relPath []string) (string, plugins.Entry, error) {
	if len(relPath) == 0 || !fsroot.LocalPath(relPath) {
		return "", plugins.Entry{}, plugins.ErrInvalid
	}
	st, err := a.local.stat(relPath)
	if err != nil {
		return "", plugins.Entry{}, err
	}
	parentPath, err := safeLocalDir(a, relPath[:len(relPath)-1])
	if err != nil {
		return "", plugins.Entry{}, err
	}
	full := filepath.Join(parentPath, relPath[len(relPath)-1])
	fi, err := os.Lstat(full)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return "", plugins.Entry{}, plugins.ErrInvalid
	}
	return full, st, nil
}

func (s *server) resolveRemoteJob(ctx context.Context, a account, rt remoteTransfer) (sdk.Manifest, plugins.Input, string, context.Context, func(), error) {
	prog, pctx, release, err := s.apps.Acquire(ctx, a.Username, rt.Provider, rt.Revision)
	if err != nil {
		return sdk.Manifest{}, plugins.Input{}, "", nil, nil, err
	}
	p := prog.Manifest()
	kind := plugins.TransportKind(p)
	if !p.Provider || kind == "" {
		release()
		return sdk.Manifest{}, plugins.Input{}, "", nil, nil, plugins.ErrInvalid
	}
	if kind == "vault" {
		if !s.vaults.IsMounted(a.Username, rt.LocationID) {
			release()
			return sdk.Manifest{}, plugins.Input{}, "", nil, nil, errors.New("加密卷未挂载或已锁定，请先重新挂载")
		}
		return p, plugins.Input{ID: rt.LocationID, Revision: rt.Revision}, kind, pctx, release, nil
	}
	data := s.apps.Data(a.Username, p.ID, rt.Revision)
	in, err := data.Resolve(pctx, p, plugins.Input{ID: rt.LocationID, Revision: rt.Revision}, true)
	if err != nil {
		release()
		return sdk.Manifest{}, plugins.Input{}, "", nil, nil, err
	}
	return p, in, kind, pctx, release, nil
}

// runRemoteTransfer executes a background remote↔local copy job for any storage
// provider (SMB, WebDAV, S3, or VeraCrypt), supporting arbitrary sizes and
// recursive directories with real-time progress and clean cancellation.
func (s *server) runRemoteTransfer(ctx context.Context, user string, rec *jobRecord, progress report) error {
	q, j, input := s.jobs, &rec.Job, &rec.Request
	rt := input.Remote
	p, err := s.auth.Lookup(ctx, user)
	if err != nil || !p.Admin || !slices.Equal(input.Root, p.Root) {
		return plugins.ErrDenied
	}
	a, err := s.scope(p)
	if err != nil {
		return err
	}
	defer a.local.root.Close()
	if a.Conservative() {
		return plugins.ErrDenied
	}

	_, baseIn, kind, pctx, release, err := s.resolveRemoteJob(ctx, a, *rt)
	if err != nil {
		return err
	}
	defer release()
	ctx = pctx

	var mv *mountedVault
	if kind == "vault" {
		var ok bool
		mv, ok = s.vaults.Get(a.Username, rt.LocationID)
		if !ok {
			return errors.New("加密卷已卸载或锁定，传输已中止")
		}
		if !a.allow(mv.vaultPath, "read") {
			return plugins.ErrDenied
		}
		if rt.Direction == "from-local" && (mv.vol.ReadOnly() || !a.allow(mv.vaultPath, "write")) {
			return plugins.ErrDenied
		}
	}

	total := len(input.Paths)
	for i := input.Completed; i < total; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		srcPath := input.Paths[i]
		name := srcPath[len(srcPath)-1]
		itemProgress := func(pct int, msg string) {
			overall := (i*100 + pct) / total
			if overall > 99 {
				overall = 99
			}
			if total > 1 {
				msg = fmt.Sprintf("[%d/%d] %s", i+1, total, msg)
			}
			progress(overall, msg)
		}

		switch rt.Direction {
		case "to-local":
			destPath := appendCopy(input.Destination, name)
			if !a.allow(destPath, "write") {
				return plugins.ErrDenied
			}
			if _, statErr := a.local.stat(destPath); statErr == nil {
				return fs.ErrExist
			}
			if kind == "vault" {
				if err := copyVaultItemToLocal(ctx, a.local, mv.fs, srcPath, input.Destination, itemProgress); err != nil {
					return err
				}
			} else {
				itemIn := baseIn
				itemIn.Path = srcPath
				st, err := s.transport.Stat(ctx, kind, itemIn)
				if err != nil {
					return err
				}
				destDirOS, err := safeLocalDir(a, input.Destination)
				if err != nil {
					return err
				}
				finalOS := filepath.Join(destDirOS, name)
				if _, lerr := os.Lstat(finalOS); lerr == nil {
					return fs.ErrExist
				}
				stageName := ".files-import-" + randomID()[:12]
				stageOS := filepath.Join(destDirOS, stageName)
				if st.Directory {
					if err := os.Mkdir(stageOS, 0700); err != nil {
						return err
					}
				}
				err = s.transport.CopyToLocal(ctx, kind, itemIn, stageOS, st.Directory, itemProgress)
				if err != nil {
					_ = os.RemoveAll(stageOS)
					return err
				}
				s.mutations.Lock()
				pubErr := publishStagedLocal(a.local, input.Destination, stageName, name)
				s.mutations.Unlock()
				if pubErr != nil {
					_ = os.RemoveAll(stageOS)
					return pubErr
				}
			}
			s.fileEvent(a, "created", destPath, nil)
			j.Output = destPath

		case "from-local":
			if !a.allow(srcPath, "download") {
				return plugins.ErrDenied
			}
			remoteDest := appendCopy(input.Destination, name)
			if kind == "vault" {
				err := copyLocalItemToVault(ctx, a.local, mv.fs, srcPath, input.Destination, itemProgress)
				mv.invalidateSearchCache()
				if err != nil {
					return err
				}
			} else {
				if !plugins.CanMutateRemotePath(kind, baseIn.Profile, remoteDest) {
					return plugins.ErrInvalid
				}
				localOS, st, err := safeLocalEntry(a, srcPath)
				if err != nil {
					return err
				}
				itemIn := baseIn
				itemIn.Path = remoteDest
				if err := s.transport.CopyFromLocal(ctx, kind, itemIn, localOS, st.Directory, itemProgress); err != nil {
					return err
				}
			}

		default:
			return plugins.ErrInvalid
		}

		input.Completed = i + 1
		progress(100*(i+1)/total, name)
		if err := q.save(context.Background(), user, *rec, false); err != nil {
			return err
		}
	}
	return nil
}

func measuredReader(ctx context.Context, r io.Reader, item plugins.Entry, on report) io.Reader {
	if on == nil || item.Size <= 0 {
		return r
	}
	return &progressReader{ctx: ctx, r: r, total: item.Size, name: item.Name, on: on}
}

type progressReader struct {
	started, last time.Time
	ctx           context.Context
	r             io.Reader
	total         int64
	read          int64
	name          string
	on            func(int, string)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	if p.ctx.Err() != nil {
		return 0, p.ctx.Err()
	}
	if p.started.IsZero() {
		p.started = time.Now()
	}
	n, err := p.r.Read(buf)
	if n > 0 {
		p.read += int64(n)
		if p.on != nil && p.total > 0 && time.Since(p.last) >= 250*time.Millisecond {
			p.last = time.Now()
			pct := int(min(99, float64(p.read)*100/float64(p.total)))
			msg := p.name
			if elapsed := p.last.Sub(p.started); elapsed >= 500*time.Millisecond {
				msg = plugins.TransferProgress(p.name, p.read, p.total, float64(p.read)/elapsed.Seconds())
			}
			p.on(pct, msg)
		}
	}
	return n, err
}

func copyVaultItemToLocal(ctx context.Context, local Local, vfs *veracrypt.FS, vaultPath []string, localDir []string, onProgress func(int, string)) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	st, err := vfs.Stat(vaultPath)
	if err != nil {
		return err
	}
	destPath := appendCopy(localDir, st.Name)
	if !st.Directory {
		fr, err := vfs.OpenFile(vaultPath)
		if err != nil {
			return err
		}
		dir, err := local.directory(localDir)
		if err != nil {
			return err
		}
		defer dir.Close()
		tmp := ".files-import-" + randomID()[:12]
		out, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, &progressReader{ctx: ctx, r: fr, total: st.Size, name: st.Name, on: onProgress})
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil {
			_ = dir.Remove(tmp)
			if copyErr != nil {
				return copyErr
			}
			return closeErr
		}
		dirFD, err := dir.Open(".")
		if err != nil {
			_ = dir.Remove(tmp)
			return err
		}
		defer dirFD.Close()
		if err := fsroot.RenameNoReplace(int(dirFD.Fd()), tmp, int(dirFD.Fd()), st.Name); err != nil {
			_ = dir.Remove(tmp)
			return err
		}
		return nil
	}
	if err := local.Mkdir(destPath); err != nil {
		return err
	}
	entries, err := vfs.List(vaultPath)
	if err != nil {
		return err
	}
	for i, child := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		childPath := appendCopy(vaultPath, child.Name)
		subProgress := func(pct int, msg string) {
			if onProgress != nil && len(entries) > 0 {
				onProgress((i*100+pct)/len(entries), msg)
			}
		}
		if err := copyVaultItemToLocal(ctx, local, vfs, childPath, destPath, subProgress); err != nil {
			return err
		}
	}
	return nil
}

func copyLocalItemToVault(ctx context.Context, local Local, vfs *veracrypt.FS, localPath []string, vaultDir []string, onProgress func(int, string)) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	st, err := local.stat(localPath)
	if err != nil {
		return err
	}
	destPath := appendCopy(vaultDir, st.Name)
	if !st.Directory {
		f, _, err := local.open(localPath)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = vfs.WriteFile(vaultDir, st.Name, &progressReader{ctx: ctx, r: f, total: st.Size, name: st.Name, on: onProgress}, false)
		return err
	}
	if err := vfs.Mkdir(destPath); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	entries, err := local.entries(ctx, localPath, true)
	if err != nil {
		return err
	}
	for i, child := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		childPath := appendCopy(localPath, child.Name)
		subProgress := func(pct int, msg string) {
			if onProgress != nil && len(entries) > 0 {
				onProgress((i*100+pct)/len(entries), msg)
			}
		}
		if err := copyLocalItemToVault(ctx, local, vfs, childPath, destPath, subProgress); err != nil {
			return err
		}
	}
	return nil
}

var errBadPDF = errors.New("not a valid pdf")

type pdfCheckWriter struct {
	w       http.ResponseWriter
	onReady func(plugins.Entry)
	entry   plugins.Entry
	checked *bool
	buf     *[5]byte
	n       *int
	started bool
}

func (p *pdfCheckWriter) Write(b []byte) (int, error) {
	if *p.checked {
		return p.w.Write(b)
	}
	need := 5 - *p.n
	take := min(len(b), need)
	copy(p.buf[*p.n:], b[:take])
	*p.n += take
	if *p.n < 5 {
		return len(b), nil
	}
	*p.checked = true
	if string(p.buf[:]) != "%PDF-" {
		return 0, errBadPDF
	}
	p.started = true
	if p.onReady != nil {
		p.onReady(p.entry)
	}
	if _, err := p.w.Write(p.buf[:]); err != nil {
		return 0, err
	}
	if take < len(b) {
		if _, err := p.w.Write(b[take:]); err != nil {
			return take, err
		}
	}
	return len(b), nil
}

func publishStagedLocal(local Local, destDir []string, stageName, finalName string) error {
	dir, err := local.directory(destDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	dirFD, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer dirFD.Close()
	return fsroot.RenameNoReplace(int(dirFD.Fd()), stageName, int(dirFD.Fd()), finalName)
}
