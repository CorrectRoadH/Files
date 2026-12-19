package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var _ Provider = SMB{}
var _ Configurable = SMB{}

type SMB struct{ Binary string }

func (SMB) Info() Capability {
	return Capability{ID: "smb", Label: "SMB", Enabled: true, Configurable: true, Importable: true}
}

var hostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func (p Profile) valid() bool {
	return len(p.Host) <= 253 && (hostname.MatchString(p.Host) || net.ParseIP(p.Host) != nil) && p.Port > 0 && p.Port <= 65535 && Segment(p.Share) && Segment(p.User) && (p.Domain == "" || Segment(p.Domain))
}

func (SMB) Configure(ctx context.Context, store Store, p Profile) error {
	if !p.valid() {
		return ErrInvalid
	}
	return store.Set(ctx, "profile", p)
}

type boundedOutput struct {
	Buffer bytes.Buffer
	limit  int64
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if int64(b.Buffer.Len()+len(p)) > b.limit {
		return 0, ErrInvalid
	}
	return b.Buffer.Write(p)
}

func (s SMB) command(ctx context.Context, env []string, stdin string, limit int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.Binary, args...)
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
	if !p.valid() || !ValidPath(in.Path) || len(in.Password) == 0 || len(in.Password) > 1024 || strings.ContainsAny(in.Password, "\x00\r\n") {
		return nil, ErrInvalid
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
	if len(in.Path) == 0 || in.Size < 0 || in.Size > MaxRead {
		return nil, ErrInvalid
	}
	stat, err := run(8192, "lsjson", target, "--stat", "--no-mimetype", "--no-modtime")
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if err != nil || json.Unmarshal(stat, &item) != nil || item.IsDir || item.Name != in.Path[len(in.Path)-1] || item.Size != in.Size {
		return nil, ErrInvalid
	}
	data, err := run(in.Size, "cat", target, "--count", strconv.FormatInt(in.Size+1, 10))
	if err != nil || int64(len(data)) != in.Size {
		return nil, ErrInvalid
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
		return nil, ErrInvalid
	}
	entries := []Entry{}
	for _, item := range items {
		if Segment(item.Name) {
			entries = append(entries, Entry{item.Name, item.IsDir, item.Size})
		}
	}
	return entries, nil
}
