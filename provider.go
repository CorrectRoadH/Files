package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxRead = 32 << 20

var invalid = errors.New("invalid provider input")

type Entry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
}
type Profile struct {
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Share  string `json:"share"`
	User   string `json:"user"`
	Domain string `json:"domain"`
}
type Input struct {
	ID          string   `json:"id"`
	Path        []string `json:"path"`
	Destination []string `json:"destination"`
	Size        int64    `json:"size"`
	Profile     Profile  `json:"profile"`
	Password    string   `json:"password"`
	Enabled     bool     `json:"enabled"`
}
type Capability struct {
	Profile      *Profile `json:"profile,omitempty"`
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Configurable bool     `json:"configurable"`
	Enabled      bool     `json:"enabled"`
	Importable   bool     `json:"importable"`
}
type Provider interface {
	Info() Capability
	List(context.Context, Input) ([]Entry, error)
	Read(context.Context, Input) ([]byte, error)
}
type Configurable interface {
	Configure(context.Context, Store, Profile) error
}

func segment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && s != "." && s != ".." && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validPath(parts []string) bool {
	if len(parts) > 64 {
		return false
	}
	for _, part := range parts {
		if !segment(part) {
			return false
		}
	}
	return true
}

type Local struct{ root *os.Root }

func (Local) Info() Capability { return Capability{ID: "local", Label: "本地文件", Enabled: true} }

func (l Local) List(ctx context.Context, in Input) ([]Entry, error) {
	if !validPath(in.Path) {
		return nil, invalid
	}
	dir, err := l.directory(in.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	items, err := file.ReadDir(10001)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(items) > 10000 {
		return nil, errors.New("directory too large")
	}
	entries := []Entry{}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !segment(item.Name()) || (len(in.Path) == 0 && item.Name() == trashName) {
			continue
		}
		info, err := dir.Lstat(item.Name())
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			entries = append(entries, Entry{item.Name(), info.IsDir(), info.Size()})
		}
	}
	return entries, nil
}

func (l Local) Read(ctx context.Context, in Input) ([]byte, error) {
	if !validPath(in.Path) || len(in.Path) == 0 || in.Size < 0 || in.Size > maxRead {
		return nil, invalid
	}
	dir, name, err := l.parent(in.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	stat, err := dir.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != in.Size {
		return nil, invalid
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, stat) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, in.Size+1))
	if err != nil || int64(len(data)) != in.Size {
		return nil, invalid
	}
	return data, ctx.Err()
}

func (l Local) Import(ctx context.Context, destination []string, name string, data []byte) error {
	if !segment(name) || len(destination) >= 64 || !localPath(append(destination, name)) {
		return invalid
	}
	dir, err := l.directory(destination)
	if err != nil {
		return err
	}
	defer dir.Close()
	temp := ".files-" + randomID()
	f, err := dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(temp)
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return dir.Link(temp, name)
}

type SMB struct{ binary string }

func (SMB) Info() Capability {
	return Capability{ID: "smb", Label: "SMB", Enabled: true, Configurable: true, Importable: true}
}

var hostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func (p Profile) valid() bool {
	return len(p.Host) <= 253 && (hostname.MatchString(p.Host) || net.ParseIP(p.Host) != nil) && p.Port > 0 && p.Port <= 65535 && segment(p.Share) && segment(p.User) && (p.Domain == "" || segment(p.Domain))
}

func (SMB) Configure(ctx context.Context, store Store, p Profile) error {
	if !p.valid() {
		return invalid
	}
	return store.Set(ctx, "profile", p)
}

type boundedOutput struct {
	Buffer bytes.Buffer
	limit  int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if int64(b.Buffer.Len()+len(p)) > b.limit {
		return 0, invalid
	}
	return b.Buffer.Write(p)
}

func (s SMB) command(ctx context.Context, env []string, stdin string, limit int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.binary, args...)
	cmd.Env = append([]string{"RCLONE_CONFIG=/dev/null", "PATH=" + os.Getenv("PATH")}, env...)
	cmd.Stdin = strings.NewReader(stdin)
	out := &boundedOutput{limit: limit}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("SMB request failed")
	}
	return out.Buffer.Bytes(), nil
}

func (s SMB) remote(ctx context.Context, in Input, read bool) ([]byte, error) {
	p := in.Profile
	if !p.valid() || !validPath(in.Path) || len(in.Password) == 0 || len(in.Password) > 1024 || strings.ContainsAny(in.Password, "\x00\r\n") {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pass, err := s.command(ctx, nil, in.Password+"\n", 4096, "obscure", "-")
	if err != nil {
		return nil, err
	}
	if p.Domain == "" {
		p.Domain = "WORKGROUP"
	}
	env := []string{"RCLONE_CONFIG_FILES_TYPE=smb", "RCLONE_CONFIG_FILES_HOST=" + p.Host, "RCLONE_CONFIG_FILES_PORT=" + strconv.Itoa(p.Port), "RCLONE_CONFIG_FILES_USER=" + p.User, "RCLONE_CONFIG_FILES_DOMAIN=" + p.Domain, "RCLONE_CONFIG_FILES_PASS=" + string(bytes.TrimSpace(pass))}
	target := "files:" + strings.Join(append([]string{p.Share}, in.Path...), "/")
	run := func(limit int64, args ...string) ([]byte, error) {
		return s.command(ctx, env, "", limit, append(args, "--retries", "1", "--low-level-retries", "1", "--contimeout", "8s", "--timeout", "15s")...)
	}
	if !read {
		return run(4<<20, "lsjson", target, "--no-mimetype", "--no-modtime")
	}
	if len(in.Path) == 0 || in.Size < 0 || in.Size > maxRead {
		return nil, invalid
	}
	stat, err := run(8192, "lsjson", target, "--stat", "--no-mimetype", "--no-modtime")
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if err != nil || json.Unmarshal(stat, &item) != nil || item.IsDir || item.Name != in.Path[len(in.Path)-1] || item.Size != in.Size {
		return nil, invalid
	}
	data, err := run(in.Size, "cat", target, "--count", strconv.FormatInt(in.Size+1, 10))
	if err != nil || int64(len(data)) != in.Size {
		return nil, invalid
	}
	return data, nil
}

func (s SMB) Read(ctx context.Context, in Input) ([]byte, error) { return s.remote(ctx, in, true) }

func (s SMB) List(ctx context.Context, in Input) ([]Entry, error) {
	data, err := s.remote(ctx, in, false)
	if err != nil {
		return nil, err
	}
	var items []struct {
		Name  string
		IsDir bool
		Size  int64
	}
	if json.Unmarshal(data, &items) != nil || len(items) > 10000 {
		return nil, invalid
	}
	entries := []Entry{}
	for _, item := range items {
		if segment(item.Name) {
			entries = append(entries, Entry{item.Name, item.IsDir, item.Size})
		}
	}
	return entries, nil
}
