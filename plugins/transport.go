package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var hostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func endpoint(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))
}

// ParseVaultPath parses a slash-separated relative .hc path inside the user's
// local file tree and verifies every path segment.
func ParseVaultPath(raw string) ([]string, bool) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || !strings.HasSuffix(strings.ToLower(trimmed), ".hc") {
		return nil, false
	}
	parts := strings.Split(trimmed, "/")
	if !ValidPath(parts) {
		return nil, false
	}
	for _, seg := range parts {
		if strings.HasPrefix(seg, ".files-") {
			return nil, false
		}
	}
	return parts, true
}

func validateTransport(kind string, p Profile) bool {
	switch kind {
	case "smb":
		port, e := strconv.Atoi(p["port"])
		return e == nil && port > 0 && port <= 65535 && len(p["host"]) <= 253 && (hostname.MatchString(p["host"]) || net.ParseIP(p["host"]) != nil) && (p["share"] == "" || Segment(p["share"])) && Segment(p["user"]) && (p["domain"] == "" || Segment(p["domain"]))
	case "webdav":
		return endpoint(p["url"]) && Segment(p["user"])
	case "s3":
		return endpoint(p["endpoint"]) && Segment(p["bucket"]) && Segment(p["accessKey"]) && Segment(p["region"])
	case "vault":
		_, ok := ParseVaultPath(p["path"])
		return ok
	}
	return false
}

type Transport struct{ Binary string }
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

func (s Transport) command(ctx context.Context, env []string, stdin string, limit int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.Binary, args...)
	cmd.Env = append([]string{"RCLONE_CONFIG=/dev/null", "PATH=" + os.Getenv("PATH")}, env...)
	cmd.Stdin = strings.NewReader(stdin)
	out := &boundedOutput{limit: limit}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, errors.New("remote transport failed")
	}
	return out.Buffer.Bytes(), nil
}

// Only the installed transport grant and validated account profile determine
// connection details. A module cannot pass arbitrary flags, paths or commands.
func (s Transport) remote(ctx context.Context, kind string, in Input, read bool) ([]byte, error) {
	p := in.Profile
	password := in.Secrets["password"]
	if !validateTransport(kind, p) || !ValidPath(in.Path) || len(password) == 0 || len(password) > 1024 || strings.ContainsAny(password, "\x00\r\n") {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if s.Binary == "" {
		s.Binary = "rclone"
	}
	env := []string{"RCLONE_CONFIG_FILES_TYPE=" + kind}
	parts := in.Path
	if kind == "s3" {
		env = append(env, "RCLONE_CONFIG_FILES_PROVIDER=Other", "RCLONE_CONFIG_FILES_ENDPOINT="+p["endpoint"], "RCLONE_CONFIG_FILES_REGION="+p["region"], "RCLONE_CONFIG_FILES_ACCESS_KEY_ID="+p["accessKey"], "RCLONE_CONFIG_FILES_SECRET_ACCESS_KEY="+password, "RCLONE_CONFIG_FILES_FORCE_PATH_STYLE=true", "RCLONE_CONFIG_FILES_NO_CHECK_BUCKET=true")
		parts = append([]string{p["bucket"]}, parts...)
	} else {
		pass, err := s.command(ctx, nil, password+"\n", 4096, "obscure", "-")
		if err != nil {
			return nil, err
		}
		env = append(env, "RCLONE_CONFIG_FILES_USER="+p["user"], "RCLONE_CONFIG_FILES_PASS="+string(bytes.TrimSpace(pass)))
		if kind == "webdav" {
			env = append(env, "RCLONE_CONFIG_FILES_URL="+p["url"], "RCLONE_CONFIG_FILES_VENDOR=other")
		} else {
			env = append(env, "RCLONE_CONFIG_FILES_HOST="+p["host"], "RCLONE_CONFIG_FILES_PORT="+p["port"], "RCLONE_CONFIG_FILES_DOMAIN="+p["domain"])
			if p["share"] != "" {
				parts = append([]string{p["share"]}, parts...)
			}
		}
	}
	target := "files:" + strings.Join(parts, "/")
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

func (s Transport) Read(ctx context.Context, kind string, in Input) ([]byte, error) {
	return s.remote(ctx, kind, in, true)
}

func (s Transport) List(ctx context.Context, kind string, in Input) ([]Entry, error) {
	data, err := s.remote(ctx, kind, in, false)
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
			entries = append(entries, Entry{Name: item.Name, Directory: item.IsDir, Size: max(0, item.Size)})
		}
	}
	return entries, nil
}
