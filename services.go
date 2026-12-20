package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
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
			return s.fetchPluginHTTP(ctx, args)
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
		switch method {
		case "files.stat":
			return library.Stat(ctx, a.local.root, item.Path, true)
		case "files.list":
			if !item.Directory {
				return nil, plugins.ErrInvalid
			}
			return a.local.List(ctx, plugins.Input{Path: item.Path})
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
		case "vault.inspect":
			if !strings.HasSuffix(strings.ToLower(item.Name), ".hc") || !validSecret(req.Input) {
				return nil, plugins.ErrInvalid
			}
			// Standard volume metadata only. One user-entered password is read on stdin.
			out, e := runFileTool(ctx, f, "cryptsetup", req.Input, 16384, "tcryptDump", "--veracrypt", "--tries=1", "/proc/self/fd/3")
			if e != nil {
				return nil, e
			}
			var text []string
			for _, line := range strings.Split(string(out), "\n") {
				key, _, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				switch strings.TrimSpace(key) {
				case "Version", "Driver req.", "Sector size", "MK bits", "Cipher chain", "Cipher mode", "PBKDF2 hash":
					text = append(text, strings.TrimSpace(line))
				}
			}
			if len(text) == 0 {
				return "已验证卷口令，未挂载。", nil
			}
			return strings.Join(text, "\n"), nil
		}
		return nil, plugins.ErrDenied
	}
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

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func (s *server) pluginStateDir(username, pluginID string) (string, error) {
	base := strings.TrimSpace(os.Getenv("FILES_PLUGIN_STATE_DIR"))
	if base == "" {
		if dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); dbURL != "" && (os.Getenv("DATABASE_DRIVER") == "" || os.Getenv("DATABASE_DRIVER") == "sqlite") {
			if abs, err := filepath.Abs(dbURL); err == nil {
				base = filepath.Join(filepath.Dir(abs), "plugin-state")
			}
		}
	}
	if base == "" {
		stateHome := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
		if stateHome == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", plugins.ErrUnavailable
			}
			stateHome = filepath.Join(home, ".local", "state")
		}
		base = filepath.Join(stateHome, "files", "plugin-state")
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", plugins.ErrInvalid
	}
	if rootAbs, err := filepath.Abs(s.local.root.Name()); err == nil {
		if absBase == rootAbs || strings.HasPrefix(absBase, rootAbs+string(os.PathSeparator)) {
			return "", plugins.ErrInvalid
		}
	}
	userHash := sha256.Sum256([]byte("Files/state/" + username))
	dir := filepath.Join(absBase, hex.EncodeToString(userHash[:16]), pluginID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *server) execPluginCommand(ctx context.Context, a account, pluginID string, req sdk.Request, args []json.RawMessage) (any, error) {
	if len(args) == 0 || len(args) > 3 {
		return nil, plugins.ErrInvalid
	}
	var command string
	if json.Unmarshal(args[0], &command) != nil || command == "" || len(command) > 512 || strings.ContainsAny(command, "\x00\r\n") {
		return nil, plugins.ErrInvalid
	}
	var argv []string
	if len(args) >= 2 && string(args[1]) != "null" {
		if json.Unmarshal(args[1], &argv) != nil || len(argv) > 64 {
			return nil, plugins.ErrInvalid
		}
		for _, a := range argv {
			if len(a) > 4096 || strings.ContainsRune(a, 0) {
				return nil, plugins.ErrInvalid
			}
		}
	}
	var opts struct {
		Stdin      string            `json:"stdin"`
		Env        map[string]string `json:"env"`
		FileIndex  *int              `json:"fileIndex"`
		MaxBytes   int               `json:"maxBytes"`
		TimeoutSec int               `json:"timeoutSec"`
		StateDir   bool              `json:"stateDir"`
		StateFiles map[string]string `json:"stateFiles"`
	}
	if len(args) >= 3 && string(args[2]) != "null" {
		if json.Unmarshal(args[2], &opts) != nil || len(opts.Stdin) > 1<<20 || len(opts.Env) > 32 || len(opts.StateFiles) > 8 {
			return nil, plugins.ErrInvalid
		}
	}
	bin, err := exec.LookPath(command)
	if err != nil {
		return nil, plugins.ErrUnavailable
	}
	var extraFile *os.File
	var aliasDir string
	var aliasPath string
	if opts.FileIndex != nil {
		idx := *opts.FileIndex
		if idx < 0 || idx >= len(req.Items) {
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
		if item.Directory {
			dirRoot, e := a.local.directory(item.Path)
			if e != nil {
				return nil, e
			}
			defer dirRoot.Close()
			f, e := dirRoot.Open(".")
			if e != nil {
				return nil, e
			}
			extraFile = f
		} else {
			f, info, e := a.local.open(item.Path)
			if e != nil {
				return nil, e
			}
			if info.Version != item.Version {
				f.Close()
				return nil, plugins.ErrStale
			}
			extraFile = f
		}
		defer extraFile.Close()
		for _, arg := range argv {
			if arg == "{file}" {
				aliasDir, err = os.MkdirTemp("", "files-exec-*")
				if err != nil {
					return nil, err
				}
				defer os.RemoveAll(aliasDir)
				aliasPath = filepath.Join(aliasDir, item.Name)
				if err := os.Symlink("/proc/self/fd/3", aliasPath); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	resolvedArgs := make([]string, len(argv))
	for i, arg := range argv {
		switch arg {
		case "{fd}":
			if extraFile == nil {
				return nil, plugins.ErrInvalid
			}
			resolvedArgs[i] = "/proc/self/fd/3"
		case "{file}":
			if aliasPath == "" {
				return nil, plugins.ErrInvalid
			}
			resolvedArgs[i] = aliasPath
		default:
			resolvedArgs[i] = arg
		}
	}
	var statePath string
	if opts.StateDir || len(opts.StateFiles) > 0 {
		statePath, err = s.pluginStateDir(a.Username, pluginID)
		if err != nil {
			return nil, err
		}
		if len(opts.StateFiles) > 0 {
			stateRoot, err := os.OpenRoot(statePath)
			if err != nil {
				return nil, err
			}
			for rel, content := range opts.StateFiles {
				parts := strings.Split(rel, "/")
				if len(parts) == 0 || len(parts) > 8 || len(content) > 64<<10 || !plugins.ValidPath(parts) {
					stateRoot.Close()
					return nil, plugins.ErrInvalid
				}
				if len(parts) > 1 {
					if err := stateRoot.MkdirAll(strings.Join(parts[:len(parts)-1], "/"), 0700); err != nil {
						stateRoot.Close()
						return nil, err
					}
				}
				if err := stateRoot.WriteFile(rel, []byte(content), 0600); err != nil {
					stateRoot.Close()
					return nil, err
				}
			}
			stateRoot.Close()
		}
	}
	env := []string{"LC_ALL=C.UTF-8", "PATH=" + os.Getenv("PATH")}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		env = append(env, "HOME="+home)
	}
	if statePath != "" {
		env = append(env, "FILES_PLUGIN_STATE_DIR="+statePath)
	}
	for k, v := range opts.Env {
		if !envKeyPattern.MatchString(k) || len(v) > 4096 || strings.ContainsRune(v, 0) {
			return nil, plugins.ErrInvalid
		}
		if statePath != "" {
			v = strings.ReplaceAll(v, "{stateDir}", statePath)
		}
		env = append(env, k+"="+v)
	}
	timeout := 45 * time.Second
	if opts.TimeoutSec > 0 {
		timeout = time.Duration(min(opts.TimeoutSec, 120)) * time.Second
	}
	maxBytes := 2 << 20
	if opts.MaxBytes > 0 {
		maxBytes = min(opts.MaxBytes, 8<<20)
	}
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(subCtx, bin, resolvedArgs...)
	cmd.Dir = "/"
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = time.Second
	if extraFile != nil {
		cmd.ExtraFiles = []*os.File{extraFile}
	}
	if opts.Stdin != "" {
		cmd.Stdin = strings.NewReader(opts.Stdin)
	}
	stdout := &boundedWriter{max: maxBytes, cancel: cancel}
	stderr := &boundedWriter{max: 256 << 10, cancel: cancel}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	exitCode := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return nil, plugins.ErrUnavailable
		}
	}
	return map[string]any{
		"exitCode": exitCode,
		"stdout":   stdout.buf.String(),
		"stderr":   stderr.buf.String(),
	}, nil
}

func (s *server) fetchPluginHTTP(ctx context.Context, args []json.RawMessage) (any, error) {
	if len(args) == 0 || len(args) > 2 {
		return nil, plugins.ErrInvalid
	}
	var rawURL string
	if json.Unmarshal(args[0], &rawURL) != nil || len(rawURL) > 4096 {
		return nil, plugins.ErrInvalid
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return nil, plugins.ErrInvalid
	}
	loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, plugins.ErrInvalid
	}
	var opts struct {
		Method     string            `json:"method"`
		Headers    map[string]string `json:"headers"`
		Body       string            `json:"body"`
		TimeoutSec int               `json:"timeoutSec"`
	}
	if len(args) >= 2 && string(args[1]) != "null" {
		if json.Unmarshal(args[1], &opts) != nil || len(opts.Body) > 1<<20 || len(opts.Headers) > 32 {
			return nil, plugins.ErrInvalid
		}
	}
	method := strings.ToUpper(strings.TrimSpace(opts.Method))
	if method == "" {
		method = "GET"
	}
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD":
	default:
		return nil, plugins.ErrInvalid
	}
	timeout := 15 * time.Second
	if opts.TimeoutSec > 0 {
		timeout = time.Duration(min(opts.TimeoutSec, 60)) * time.Second
	}
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var bodyReader io.Reader
	if opts.Body != "" {
		bodyReader = strings.NewReader(opts.Body)
	}
	req, err := http.NewRequestWithContext(subCtx, method, rawURL, bodyReader)
	if err != nil {
		return nil, plugins.ErrInvalid
	}
	for k, v := range opts.Headers {
		if strings.ContainsAny(k+v, "\r\n\x00") || len(k) == 0 || len(k) > 128 || len(v) > 8192 {
			return nil, plugins.ErrInvalid
		}
		req.Header.Set(k, v)
	}
	client := http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, plugins.ErrUnavailable
	}
	defer resp.Body.Close()
	const maxResp = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResp+1))
	if err != nil || len(data) > maxResp {
		return nil, plugins.ErrInvalid
	}
	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headers[strings.ToLower(k)] = vals[0]
		}
	}
	return map[string]any{
		"status":  resp.StatusCode,
		"ok":      resp.StatusCode >= 200 && resp.StatusCode < 300,
		"headers": headers,
		"text":    string(data),
	}, nil
}

// Parse only EPUB container metadata and the selected spine entry. Return
// plain text so a book cannot load scripts, stylesheets or remote resources.
func ebook(ctx context.Context, file *os.File, size int64, chapter int) (sdk.Result, error) {
	var result sdk.Result
	if size < 1 || size > 256<<20 || chapter < 0 {
		return result, plugins.ErrInvalid
	}
	z, e := zip.NewReader(file, size)
	if e != nil || len(z.File) > 10000 {
		return result, plugins.ErrInvalid
	}
	read := func(name string) ([]byte, error) {
		if ctx.Err() != nil || path.Clean(name) != name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") {
			return nil, plugins.ErrInvalid
		}
		for _, entry := range z.File {
			if entry.Name != name {
				continue
			}
			if !entry.Mode().IsRegular() || entry.UncompressedSize64 > 2<<20 {
				return nil, plugins.ErrInvalid
			}
			r, e := entry.Open()
			if e != nil {
				return nil, e
			}
			defer r.Close()
			b, e := io.ReadAll(io.LimitReader(guardedReader{ctx, r}, (2<<20)+1))
			if len(b) > 2<<20 {
				return nil, plugins.ErrInvalid
			}
			return b, e
		}
		return nil, plugins.ErrInvalid
	}
	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	b, e := read("META-INF/container.xml")
	if e != nil || xml.Unmarshal(b, &container) != nil || len(container.Root) == 0 {
		return result, plugins.ErrInvalid
	}
	pkg := container.Root[0].Path
	var doc struct {
		Title string `xml:"metadata>title"`
		Items []struct {
			ID   string `xml:"id,attr"`
			Href string `xml:"href,attr"`
		} `xml:"manifest>item"`
		Spine []struct {
			Ref string `xml:"idref,attr"`
		} `xml:"spine>itemref"`
	}
	b, e = read(pkg)
	if e != nil || xml.Unmarshal(b, &doc) != nil || chapter >= len(doc.Spine) {
		return result, plugins.ErrInvalid
	}
	href := ""
	for _, part := range doc.Items {
		if part.ID == doc.Spine[chapter].Ref {
			href = part.Href
			break
		}
	}
	ref, e := url.Parse(href)
	if href == "" || e != nil || ref.IsAbs() || ref.Host != "" || strings.HasPrefix(ref.Path, "/") {
		return result, plugins.ErrInvalid
	}
	b, e = read(path.Join(path.Dir(pkg), ref.Path))
	if e != nil {
		return result, e
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var body strings.Builder
	hidden := 0
	for {
		tok, e := dec.Token()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return result, plugins.ErrInvalid
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if hidden > 0 || v.Name.Local == "script" || v.Name.Local == "head" || v.Name.Local == "style" {
				hidden++
			}
		case xml.EndElement:
			if hidden > 0 {
				hidden--
			} else if v.Name.Local == "p" || v.Name.Local == "br" || v.Name.Local == "div" || strings.HasPrefix(v.Name.Local, "h") {
				body.WriteString("\n")
			}
		case xml.CharData:
			if hidden == 0 {
				body.Write(v)
			}
		}
	}
	result.Text = strings.TrimSpace(body.String())
	result.Title = doc.Title + " · " + strconv.Itoa(chapter+1) + " / " + strconv.Itoa(len(doc.Spine))
	if chapter > 0 {
		result.Choices = append(result.Choices, sdk.Choice{Label: "上一章", Value: strconv.Itoa(chapter - 1)})
	}
	if chapter+1 < len(doc.Spine) {
		result.Choices = append(result.Choices, sdk.Choice{Label: "下一章", Value: strconv.Itoa(chapter + 1)})
	}
	return result, nil
}
