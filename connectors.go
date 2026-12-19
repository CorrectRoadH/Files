package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
)

type adapter struct {
	Executable string   `json:"executable"`
	Users      []string `json:"users"`
}

func configuredServices(local Local) (map[string]adapter, error) {
	file := os.Getenv("FILES_PLUGIN_SERVICES")
	if file == "" {
		return nil, nil
	}
	invalid := errors.New("invalid FILES_PLUGIN_SERVICES configuration")
	root, e := filepath.EvalSymlinks(local.root.Name())
	if e != nil {
		return nil, invalid
	}
	trusted := func(path string, executable bool) (string, bool) {
		if !filepath.IsAbs(path) {
			return "", false
		}
		real, e := filepath.EvalSymlinks(path)
		if e != nil || real == root || strings.HasPrefix(real, root+"/") {
			return "", false
		}
		info, e := os.Stat(real)
		return real, e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0022 == 0 && (!executable || info.Mode().Perm()&0111 != 0)
	}
	file, ok := trusted(file, false)
	if !ok {
		return nil, invalid
	}
	config, err := os.Open(file)
	if err != nil {
		return nil, invalid
	}
	defer config.Close()
	raw, e := io.ReadAll(io.LimitReader(config, 65537))
	if e != nil || len(raw) > 65536 {
		return nil, invalid
	}
	var services map[string]adapter
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&services) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, invalid
	}
	for key, binding := range services {
		if _, e := hex.DecodeString(key); e != nil || len(key) != 64 || len(binding.Users) == 0 {
			return nil, invalid
		}
		binary, ok := trusted(binding.Executable, true)
		if !ok {
			return nil, invalid
		}
		binding.Executable = binary
		services[key] = binding
	}
	return services, nil
}

func (s *server) requestService(ctx context.Context, a account, revision string, item sdk.Item, req sdk.Request) (sdk.Result, error) {
	var result sdk.Result
	binding, ok := s.adapters[revision]
	if !ok || !a.adminBrowser() || !slices.Contains(binding.Users, a.Username) {
		return result, plugins.ErrDenied
	}
	var f *os.File
	var err error
	if item.Directory {
		dir, e := a.local.directory(item.Path)
		if e != nil {
			return result, e
		}
		defer dir.Close()
		budget := 200000
		if err := regularTree(ctx, dir, 0, &budget); err != nil {
			return result, err
		}
		f, err = dir.Open(".")
	} else {
		f, _, err = a.local.open(item.Path)
	}
	if err != nil {
		return result, err
	}
	defer f.Close()
	if st, e := f.Stat(); e != nil || fileInfo(st).Version != item.Version {
		return result, plugins.ErrStale
	}
	input, err := json.Marshal(map[string]any{"protocol": 1, "user": tokenHash(a.Username), "action": req.Action, "name": item.Name, "directory": item.Directory, "size": item.Size, "input": req.Input, "browse": req.Browse})
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binding.Executable)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8"}
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{f}
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	out := &boundedWriter{max: 2 << 20, cancel: cancel}
	cmd.Stdout = out
	if cmd.Run() != nil || json.Unmarshal(out.buf.Bytes(), &result) != nil {
		return sdk.Result{}, plugins.ErrInvalid
	}
	return result, ctx.Err()
}

func regularTree(ctx context.Context, root *os.Root, depth int, left *int) error {
	if depth > 64 {
		return plugins.ErrInvalid
	}
	dir, e := root.Open(".")
	if e != nil {
		return e
	}
	defer dir.Close()
	for {
		entries, e := dir.ReadDir(256)
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		*left -= len(entries)
		if *left < 0 {
			return plugins.ErrInvalid
		}
		for _, ent := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			info, e := root.Lstat(ent.Name())
			if e != nil || !localPath([]string{ent.Name()}) || !info.IsDir() && !info.Mode().IsRegular() {
				return plugins.ErrInvalid
			}
			if info.IsDir() {
				sub, e := descend(root, []string{ent.Name()})
				if e != nil {
					return e
				}
				e = regularTree(ctx, sub, depth+1, left)
				sub.Close()
				if e != nil {
					return e
				}
			}
		}
	}
}
