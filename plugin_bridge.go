package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/epub"
	"github.com/CorrectRoadH/Files/internal/formats"
	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/internal/media"
	"github.com/CorrectRoadH/Files/internal/veracrypt"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
	"golang.org/x/sys/unix"
)

func (s *server) services(a account, pluginID string, req sdk.Request, data plugins.Data, progress report, revision string) plugins.Bridge {
	usedService := false
	return func(ctx context.Context, method string, args []json.RawMessage) (any, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		group, _, _ := strings.Cut(method, ".")
		switch group {
		case "store", "collections", "secrets", "cache":
			return data.Call(ctx, method, args)
		case "exec":
			if method != "exec.run" {
				return nil, plugins.ErrDenied
			}
			return s.execPluginCommand(ctx, a, pluginID, req, args)
		case "http":
			if method != "http.fetch" {
				return nil, plugins.ErrDenied
			}
			return s.fetchPluginHTTP(ctx, a, req, args)
		case "jobs":
			var percent int
			var label string
			if len(args) != 2 || json.Unmarshal(args[0], &percent) != nil || json.Unmarshal(args[1], &label) != nil || len(label) > 512 || percent < 0 || percent > 100 {
				return nil, plugins.ErrInvalid
			}
			if progress != nil {
				progress(percent, label)
			}
			return nil, nil
		}
		if !slices.Contains(req.Location.Capabilities, "localFD") {
			return nil, plugins.ErrDenied
		}
		switch method {
		case "files.writeText", "files.writeBase64", "files.mkdir":
			if a.Conservative() {
				return nil, plugins.ErrDenied
			}
			if !fsroot.LocalPath(req.Directory) || len(args) == 0 {
				return nil, plugins.ErrInvalid
			}
			var name string
			if json.Unmarshal(args[0], &name) != nil || !fsroot.Segment(name) || strings.HasPrefix(name, ".files-") {
				return nil, plugins.ErrInvalid
			}
			destPath := appendCopy(req.Directory, name)
			if !fsroot.LocalPath(destPath) {
				return nil, plugins.ErrInvalid
			}
			if !a.allow(destPath, "write") {
				return nil, plugins.ErrDenied
			}
			switch method {
			case "files.mkdir":
				if len(args) != 1 {
					return nil, plugins.ErrInvalid
				}
				s.mutations.Lock()
				err := a.local.Mkdir(destPath)
				s.mutations.Unlock()
				if err != nil {
					return nil, err
				}
				s.fileEvent(a, "created", destPath, nil)
				return map[string]any{"name": name, "path": destPath}, nil
			case "files.writeText":
				if len(args) < 2 || len(args) > 3 {
					return nil, plugins.ErrInvalid
				}
				var content string
				if json.Unmarshal(args[1], &content) != nil || len(content) > 4<<20 || !utf8.ValidString(content) {
					return nil, plugins.ErrInvalid
				}
				var overwrite bool
				if len(args) == 3 && string(args[2]) != "null" && json.Unmarshal(args[2], &overwrite) != nil {
					return nil, plugins.ErrInvalid
				}
				overwrote, err := s.writePluginFile(ctx, a, req.Directory, name, []byte(content), overwrite)
				if err != nil {
					return nil, err
				}
				event := "created"
				if overwrote {
					event = "updated"
				}
				s.fileEvent(a, event, destPath, nil)
				return map[string]any{"name": name, "path": destPath, "size": len(content)}, nil
			case "files.writeBase64":
				if len(args) < 2 || len(args) > 3 {
					return nil, plugins.ErrInvalid
				}
				var rawB64 string
				if json.Unmarshal(args[1], &rawB64) != nil {
					return nil, plugins.ErrInvalid
				}
				var overwrite bool
				if len(args) == 3 && string(args[2]) != "null" && json.Unmarshal(args[2], &overwrite) != nil {
					return nil, plugins.ErrInvalid
				}
				if strings.HasPrefix(rawB64, "data:") {
					if idx := strings.Index(rawB64, ";base64,"); idx > 0 {
						rawB64 = rawB64[idx+len(";base64,"):]
					}
				}
				if base64.StdEncoding.DecodedLen(len(rawB64)) > (16<<20)+3 {
					return nil, plugins.ErrInvalid
				}
				decoded, err := base64.StdEncoding.DecodeString(rawB64)
				if err != nil || len(decoded) > 16<<20 {
					return nil, plugins.ErrInvalid
				}
				overwrote, err := s.writePluginFile(ctx, a, req.Directory, name, decoded, overwrite)
				if err != nil {
					return nil, err
				}
				event := "created"
				if overwrote {
					event = "updated"
				}
				s.fileEvent(a, event, destPath, nil)
				return map[string]any{"name": name, "path": destPath, "size": len(decoded)}, nil
			}
		}
		var idx int
		if len(args) == 0 || json.Unmarshal(args[0], &idx) != nil || idx < 0 || idx >= len(req.Items) {
			return nil, plugins.ErrInvalid
		}
		item := req.Items[idx]
		if !a.allow(item.Path, "download") {
			return nil, plugins.ErrDenied
		}
		current, e := a.local.stat(item.Path)
		if e != nil || current.Version != item.Version {
			return nil, plugins.ErrStale
		}
		if (method == "files.list" || method == "files.hash") && len(args) > 1 {
			var relative []string
			if !item.Directory || len(args) != 2 || json.Unmarshal(args[1], &relative) != nil ||
				len(relative) == 0 || !fsroot.LocalPath(relative) {
				return nil, plugins.ErrInvalid
			}
			path := append(slices.Clone(item.Path), relative...)
			if !a.allow(path, "download") {
				return nil, plugins.ErrDenied
			}
			entry, err := a.local.stat(path)
			if err != nil {
				return nil, err
			}
			item.Path, item.Entry = path, entry
		}
		switch method {
		case "files.stat":
			return library.Stat(ctx, a.local.root, item.Path, true)
		case "files.list":
			if !item.Directory {
				return nil, plugins.ErrInvalid
			}
			rows, err := a.local.List(ctx, plugins.Input{Path: item.Path})
			if err != nil {
				return nil, err
			}
			rows = slices.DeleteFunc(rows, func(entry plugins.Entry) bool {
				return !a.allow(appendCopy(item.Path, entry.Name), "download")
			})
			return rows, nil
		case "files.archive":
			entries, e := library.Archive(ctx, a.local.root, item.Path)
			if e != nil {
				return nil, e
			}
			list := []plugins.Entry{}
			for _, entry := range entries {
				list = append(list, plugins.Entry{Name: entry.Name, Size: entry.Size, Directory: entry.Directory})
			}
			return list, nil
		case "files.rename":
			if a.Conservative() {
				return nil, plugins.ErrDenied
			}
			if len(args) != 2 || len(item.Path) == 0 {
				return nil, plugins.ErrInvalid
			}
			var newName string
			if json.Unmarshal(args[1], &newName) != nil || !fsroot.Segment(newName) || strings.HasPrefix(newName, ".files-") {
				return nil, plugins.ErrInvalid
			}
			destPath := appendCopy(item.Path[:len(item.Path)-1], newName)
			if !a.allow(item.Path, "delete") || !a.allow(destPath, "write") {
				return nil, plugins.ErrDenied
			}
			if err := a.local.MoveWithLock(ctx, item.Path, destPath, item.Version, &s.mutations); err != nil {
				return nil, err
			}
			s.fileEvent(a, "moved", item.Path, destPath)
			return map[string]any{"name": newName, "path": destPath}, nil
		case "services.request":
			if usedService || progress != nil || len(args) != 1 || req.Hook != "run" {
				return nil, plugins.ErrDenied
			}
			usedService = true
			return s.requestService(ctx, a, revision, item, req)
		}
		f, info, e := a.local.open(item.Path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		if info.Version != item.Version {
			return nil, plugins.ErrStale
		}
		switch method {
		case "files.hash":
			h := sha256.New()
			n, e := io.Copy(h, guardedReader{ctx, f})
			st, statErr := f.Stat()
			if e != nil || n != info.Size || statErr != nil || fileInfo(st).Version != item.Version {
				return nil, plugins.ErrStale
			}
			return hex.EncodeToString(h.Sum(nil)), nil
		case "files.text":
			if info.Size > 1<<20 {
				return nil, plugins.ErrInvalid
			}
			b, e := io.ReadAll(io.LimitReader(f, info.Size+1))
			if e != nil || !utf8.Valid(b) || int64(len(b)) != info.Size {
				return nil, plugins.ErrInvalid
			}
			return string(b), nil
		case "files.ebook":
			var chapter int
			if len(args) > 1 && json.Unmarshal(args[1], &chapter) != nil {
				return nil, plugins.ErrInvalid
			}
			return ebook(ctx, f, info.Size, chapter)
		case "files.comic":
			if len(args) < 2 || len(args) > 4 {
				return nil, plugins.ErrInvalid
			}
			var op string
			if json.Unmarshal(args[1], &op) != nil {
				return nil, plugins.ErrInvalid
			}
			switch op {
			case "info":
				return formats.InspectComic(ctx, f, item.Name)
			case "page":
				var pageIndex, maxDim int
				if len(args) > 2 && string(args[2]) != "null" {
					if json.Unmarshal(args[2], &pageIndex) != nil || pageIndex < 0 {
						return nil, plugins.ErrInvalid
					}
				}
				if len(args) > 3 && string(args[3]) != "null" {
					if json.Unmarshal(args[3], &maxDim) != nil || maxDim < 0 {
						return nil, plugins.ErrInvalid
					}
				}
				return formats.ReadComicPage(ctx, f, item.Name, pageIndex, maxDim)
			default:
				return nil, plugins.ErrInvalid
			}
		case "files.adobe":
			if len(args) < 2 || len(args) > 3 {
				return nil, plugins.ErrInvalid
			}
			var op string
			if json.Unmarshal(args[1], &op) != nil {
				return nil, plugins.ErrInvalid
			}
			switch op {
			case "info":
				return formats.InspectAdobe(ctx, f, item.Name)
			case "render":
				var maxDim int
				if len(args) > 2 && string(args[2]) != "null" {
					if json.Unmarshal(args[2], &maxDim) != nil || maxDim < 0 {
						return nil, plugins.ErrInvalid
					}
				}
				return formats.RenderAdobe(ctx, f, item.Name, maxDim)
			default:
				return nil, plugins.ErrInvalid
			}
		case "files.readBase64":
			if len(args) < 1 || len(args) > 3 {
				return nil, plugins.ErrInvalid
			}
			var offset int64
			if len(args) > 1 && string(args[1]) != "null" {
				if json.Unmarshal(args[1], &offset) != nil || offset < 0 {
					return nil, plugins.ErrInvalid
				}
			}
			length := int64(65536)
			if len(args) > 2 && string(args[2]) != "null" {
				if json.Unmarshal(args[2], &length) != nil || length < 0 || length > 2<<20 {
					return nil, plugins.ErrInvalid
				}
			}
			if offset >= info.Size {
				return map[string]any{
					"base64": "",
					"size":   info.Size,
					"offset": offset,
					"read":   0,
					"eof":    true,
				}, nil
			}
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				return nil, err
			}
			buf, err := io.ReadAll(io.LimitReader(guardedReader{ctx, f}, length))
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"base64": base64.StdEncoding.EncodeToString(buf),
				"size":   info.Size,
				"offset": offset,
				"read":   len(buf),
				"eof":    offset+int64(len(buf)) >= info.Size,
			}, nil
		case "files.mediaInfo":
			if len(args) != 1 {
				return nil, plugins.ErrInvalid
			}
			return media.Inspect(ctx, f, item.Name)
		case "vault.inspect":
			if item.Directory || info.Size < 256*1024 || strings.TrimSpace(req.Input) == "" {
				return nil, plugins.ErrInvalid
			}
			// Pure userspace header inspection supporting plain password or JSON form
			// {password, pim, keyfiles, hash, hidden}.
			trimmed := strings.TrimSpace(req.Input)
			if strings.HasPrefix(trimmed, "{") {
				var form struct {
					Password string `json:"password"`
					PIM      any    `json:"pim"`
					Keyfiles string `json:"keyfiles"`
					Hash     string `json:"hash"`
					Hidden   bool   `json:"hidden"`
				}
				if err := json.Unmarshal([]byte(trimmed), &form); err != nil {
					return nil, plugins.ErrInvalid
				}
				if form.Password != "" && !validSecret(form.Password) {
					return nil, plugins.ErrInvalid
				}
				var pim int
				switch v := form.PIM.(type) {
				case float64:
					pim = int(v)
				case string:
					if s := strings.TrimSpace(v); s != "" {
						n, err := strconv.Atoi(s)
						if err != nil {
							return nil, plugins.ErrInvalid
						}
						pim = n
					}
				}
				if pim < 0 || pim > 10000 {
					return nil, plugins.ErrInvalid
				}
				keyfiles, err := loadVaultKeyfiles(a, form.Keyfiles, nil)
				if err != nil {
					return nil, err
				}
				defer wipeKeyfiles(keyfiles)
				if form.Password == "" && len(keyfiles) == 0 {
					return nil, plugins.ErrInvalid
				}
				hdr, e := veracrypt.InspectWithOptions(f, veracrypt.OpenOptions{
					Password: form.Password,
					PIM:      pim,
					Keyfiles: keyfiles,
					Hash:     strings.ToLower(strings.TrimSpace(form.Hash)),
					Hidden:   form.Hidden,
				})
				if e != nil {
					return nil, e
				}
				return hdr.FormatText(), nil
			}
			if !validSecret(req.Input) {
				return nil, plugins.ErrInvalid
			}
			hdr, e := veracrypt.Inspect(f, req.Input)
			if e != nil {
				return nil, e
			}
			return hdr.FormatText(), nil
		}
		return nil, plugins.ErrDenied
	}
}

func (s *server) writePluginFile(ctx context.Context, a account, dirParts []string, name string, data []byte, overwrite bool) (bool, error) {
	if !overwrite {
		err := a.local.publishWithLock(ctx, dirParts, name, bytes.NewReader(data), int64(len(data)), &s.mutations)
		return false, err
	}
	dir, err := a.local.directory(dirParts)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	tmp := ".files-write-" + randomID()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	defer dir.Remove(tmp)
	n, err := io.Copy(f, guardedReader{ctx, bytes.NewReader(data)})
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	if n != int64(len(data)) {
		return false, plugins.ErrInvalid
	}
	dirFile, err := dir.Open(".")
	if err != nil {
		return false, err
	}
	defer dirFile.Close()
	s.mutations.Lock()
	existed := false
	if err = ctx.Err(); err == nil {
		st, statErr := dir.Lstat(name)
		if statErr == nil {
			if !st.Mode().IsRegular() {
				err = plugins.ErrInvalid
			} else {
				existed = true
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			err = statErr
		}
	}
	if err == nil {
		err = unix.Renameat(int(dirFile.Fd()), tmp, int(dirFile.Fd()), name)
		runtime.KeepAlive(dirFile)
	}
	s.mutations.Unlock()
	if err != nil {
		return false, err
	}
	return existed, nil
}

func validSecret(secret string) bool {
	return secret != "" && len(secret) <= 1024 && !strings.ContainsAny(secret, "\x00\r\n")
}

type boundedWriter struct {
	buf    bytes.Buffer
	max    int
	cancel context.CancelFunc
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if len(p) > b.max-b.buf.Len() {
		b.cancel()
		return 0, plugins.ErrInvalid
	}
	return b.buf.Write(p)
}

func runFileTool(ctx context.Context, file *os.File, bin, password string, limit int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=" + os.Getenv("PATH")}
	cmd.ExtraFiles = []*os.File{file}
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(password + "\n")
	out := &boundedWriter{max: limit, cancel: cancel}
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	if e := cmd.Run(); e != nil {
		return nil, errors.New("工具执行失败")
	}
	return out.buf.Bytes(), ctx.Err()
}

// Parse only EPUB container metadata and the selected spine entry. Return
// plain text so a book cannot load scripts, stylesheets or remote resources.
func ebook(ctx context.Context, file *os.File, size int64, chapter int) (sdk.Result, error) {
	var result sdk.Result
	ch, err := epub.ReadChapterText(ctx, file, size, chapter)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, plugins.ErrInvalid
	}
	result.Text = ch.Text
	result.Title = ch.BookTitle + " · " + strconv.Itoa(ch.Index+1) + " / " + strconv.Itoa(ch.Total)
	if ch.Index > 0 {
		result.Choices = append(result.Choices, sdk.Choice{Label: "上一章", Value: strconv.Itoa(ch.Index - 1)})
	}
	if ch.Index+1 < ch.Total {
		result.Choices = append(result.Choices, sdk.Choice{Label: "下一章", Value: strconv.Itoa(ch.Index + 1)})
	}
	return result, nil
}
