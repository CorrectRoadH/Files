package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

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
		if !slices.Contains(req.Location.Capabilities, "localFD") {
			return nil, plugins.ErrDenied
		}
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
	if statePath != "" {
		for i, arg := range resolvedArgs {
			if strings.Contains(arg, "{stateDir}") {
				resolvedArgs[i] = strings.ReplaceAll(arg, "{stateDir}", statePath)
			}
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
