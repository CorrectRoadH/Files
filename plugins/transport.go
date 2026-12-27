package plugins

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// rcloneCryptKey is rclone's well-known public AES-256 key used by
// `rclone obscure` (fs/config/obscure) to obfuscate config passwords.
var rcloneCryptKey = []byte{
	0x9c, 0x93, 0x5b, 0x48, 0x73, 0x0a, 0x55, 0x4d,
	0x6b, 0xfd, 0x7c, 0x63, 0xc8, 0x86, 0xa9, 0x2b,
	0xd3, 0x90, 0x19, 0x8e, 0xb8, 0x12, 0x8a, 0xfb,
	0xf4, 0xde, 0x16, 0x2b, 0x8b, 0x95, 0xf6, 0x38,
}

// rcloneObscure reproduces `rclone obscure` in pure Go (AES-256-CTR with a
// random 16-byte IV prefix, encoded with unpadded URL-safe base64), eliminating
// the `rclone obscure -` subprocess spawn on every remote operation.
func rcloneObscure(plain string) (string, error) {
	block, err := aes.NewCipher(rcloneCryptKey)
	if err != nil {
		return "", err
	}
	plaintext := []byte(plain)
	out := make([]byte, aes.BlockSize+len(plaintext))
	iv := out[:aes.BlockSize]
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	cipher.NewCTR(block, iv).XORKeyStream(out[aes.BlockSize:], plaintext)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

var hostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)

func endpoint(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Scheme == "https" || u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))
}

// ParseVaultPath parses a slash-separated relative container path inside the
// user's local file tree and verifies every path segment. VeraCrypt containers
// commonly omit file extensions (e.g. "small") or use custom names, so any
// valid relative path is accepted.
func ParseVaultPath(raw string) ([]string, bool) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" {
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

// CanMutateRemotePath reports whether a mutating operation (mkdir, upload,
// rename, delete, or copy-into) is permitted at path for the given transport.
// For SMB with an empty share (server share root), top-level shares themselves
// cannot be created, renamed, or deleted; operations must target inside a share.
func CanMutateRemotePath(kind string, p Profile, path []string) bool {
	if !ValidPath(path) || len(path) == 0 {
		return false
	}
	if kind == "smb" && p["share"] == "" && len(path) < 2 {
		return false
	}
	return true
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

func (s Transport) bin() string {
	if s.Binary != "" {
		return s.Binary
	}
	return "rclone"
}

func (s Transport) command(ctx context.Context, env []string, stdin string, limit int64, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, s.bin(), args...)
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
func (s Transport) setup(ctx context.Context, kind string, p Profile, secrets Profile) ([]string, error) {
	password := secrets["password"]
	if !validateTransport(kind, p) || len(password) == 0 || len(password) > 1024 || strings.ContainsAny(password, "\x00\r\n") {
		return nil, ErrInvalid
	}
	env := []string{"RCLONE_CONFIG_FILES_TYPE=" + kind}
	if kind == "s3" {
		env = append(env,
			"RCLONE_CONFIG_FILES_PROVIDER=Other",
			"RCLONE_CONFIG_FILES_ENDPOINT="+p["endpoint"],
			"RCLONE_CONFIG_FILES_REGION="+p["region"],
			"RCLONE_CONFIG_FILES_ACCESS_KEY_ID="+p["accessKey"],
			"RCLONE_CONFIG_FILES_SECRET_ACCESS_KEY="+password,
			"RCLONE_CONFIG_FILES_FORCE_PATH_STYLE=true",
			"RCLONE_CONFIG_FILES_NO_CHECK_BUCKET=true",
		)
		return env, nil
	}
	var obscured string
	if s.Binary == "" || filepath.Base(s.Binary) == "rclone" {
		var err error
		obscured, err = rcloneObscure(password)
		if err != nil {
			return nil, err
		}
	} else {
		pass, err := s.command(ctx, nil, password+"\n", 4096, "obscure", "-")
		if err != nil {
			return nil, err
		}
		obscured = string(bytes.TrimSpace(pass))
	}
	env = append(env, "RCLONE_CONFIG_FILES_USER="+p["user"], "RCLONE_CONFIG_FILES_PASS="+obscured)
	if kind == "webdav" {
		env = append(env, "RCLONE_CONFIG_FILES_URL="+p["url"], "RCLONE_CONFIG_FILES_VENDOR=other")
	} else {
		env = append(env, "RCLONE_CONFIG_FILES_HOST="+p["host"], "RCLONE_CONFIG_FILES_PORT="+p["port"], "RCLONE_CONFIG_FILES_DOMAIN="+p["domain"])
	}
	return env, nil
}

func remoteTarget(kind string, p Profile, path []string) string {
	parts := append([]string(nil), path...)
	switch kind {
	case "s3":
		parts = append([]string{p["bucket"]}, parts...)
	case "smb":
		if p["share"] != "" {
			parts = append([]string{p["share"]}, parts...)
		}
	}
	return "files:" + strings.Join(parts, "/")
}

func quickArgs(args ...string) []string {
	return append(args, "--retries", "1", "--low-level-retries", "1", "--contimeout", "8s", "--timeout", "15s")
}

func (s Transport) List(ctx context.Context, kind string, in Input) ([]Entry, error) {
	if !ValidPath(in.Path) {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return nil, err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	data, err := s.command(ctx, env, "", 4<<20, quickArgs("lsjson", target, "--no-mimetype", "--no-modtime")...)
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

func (s Transport) Stat(ctx context.Context, kind string, in Input) (Entry, error) {
	if !ValidPath(in.Path) || len(in.Path) == 0 {
		return Entry{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return Entry{}, err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	stat, err := s.command(ctx, env, "", 16384, quickArgs("lsjson", target, "--stat", "--no-mimetype", "--no-modtime")...)
	if err != nil {
		return Entry{}, err
	}
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if json.Unmarshal(stat, &item) != nil || !Segment(item.Name) {
		return Entry{}, ErrInvalid
	}
	return Entry{Name: item.Name, Directory: item.IsDir, Size: max(0, item.Size)}, nil
}

func (s Transport) Read(ctx context.Context, kind string, in Input) ([]byte, error) {
	if !ValidPath(in.Path) || len(in.Path) == 0 || in.Size < 0 || in.Size > MaxRead {
		return nil, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return nil, err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	stat, err := s.command(ctx, env, "", 8192, quickArgs("lsjson", target, "--stat", "--no-mimetype", "--no-modtime")...)
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if err != nil || json.Unmarshal(stat, &item) != nil || item.IsDir || item.Name != in.Path[len(in.Path)-1] || item.Size != in.Size {
		return nil, ErrInvalid
	}
	data, err := s.command(ctx, env, "", in.Size, quickArgs("cat", target, "--count", strconv.FormatInt(in.Size+1, 10))...)
	if err != nil || int64(len(data)) != in.Size {
		return nil, ErrInvalid
	}
	return data, nil
}

// ReadText reads a remote regular file up to maxBytes into memory for editing.
func (s Transport) ReadText(ctx context.Context, kind string, in Input, maxBytes int64) (string, error) {
	if !ValidPath(in.Path) || len(in.Path) == 0 || maxBytes <= 0 {
		return "", ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return "", err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	stat, err := s.command(ctx, env, "", 8192, quickArgs("lsjson", target, "--stat", "--no-mimetype", "--no-modtime")...)
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if err != nil || json.Unmarshal(stat, &item) != nil || item.IsDir || item.Size < 0 || item.Size > maxBytes {
		return "", ErrInvalid
	}
	data, err := s.command(ctx, env, "", maxBytes, quickArgs("cat", target, "--count", strconv.FormatInt(item.Size+1, 10))...)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// StreamRead streams a remote regular file of any size directly to w without
// buffering the entire file in memory.
func (s Transport) StreamRead(ctx context.Context, kind string, in Input, beforeWrite func(Entry), w io.Writer) error {
	if !ValidPath(in.Path) || len(in.Path) == 0 {
		return ErrInvalid
	}
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	statCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	stat, err := s.command(statCtx, env, "", 16384, quickArgs("lsjson", target, "--stat", "--no-mimetype", "--no-modtime")...)
	cancel()
	var item struct {
		IsDir bool
		Size  int64
		Name  string
	}
	if err != nil || json.Unmarshal(stat, &item) != nil || item.IsDir || !Segment(item.Name) {
		return ErrInvalid
	}
	if beforeWrite != nil {
		beforeWrite(Entry{Name: item.Name, Size: max(0, item.Size)})
	}
	cmd := exec.CommandContext(ctx, s.bin(), "cat", target, "--retries", "2", "--low-level-retries", "2", "--contimeout", "10s", "--timeout", "2m")
	cmd.Env = append([]string{"RCLONE_CONFIG=/dev/null", "PATH=" + os.Getenv("PATH")}, env...)
	cmd.Stdout = w
	if err := cmd.Run(); err != nil {
		return errors.New("remote stream failed")
	}
	return nil
}

// StreamWrite streams r directly into a remote file via `rclone rcat`.
func (s Transport) StreamWrite(ctx context.Context, kind string, in Input, r io.Reader) error {
	if !CanMutateRemotePath(kind, in.Profile, in.Path) {
		return ErrInvalid
	}
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	cmd := exec.CommandContext(ctx, s.bin(), "rcat", target, "--retries", "2", "--low-level-retries", "2", "--contimeout", "10s", "--timeout", "5m")
	cmd.Env = append([]string{"RCLONE_CONFIG=/dev/null", "PATH=" + os.Getenv("PATH")}, env...)
	cmd.Stdin = r
	if err := cmd.Run(); err != nil {
		return errors.New("remote write failed")
	}
	return nil
}

// Mkdir creates a directory on the remote storage.
func (s Transport) Mkdir(ctx context.Context, kind string, in Input) error {
	if !CanMutateRemotePath(kind, in.Profile, in.Path) {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	_, err = s.command(ctx, env, "", 65536, quickArgs("mkdir", target)...)
	return err
}

// Move renames or moves a remote file or directory to destPath.
func (s Transport) Move(ctx context.Context, kind string, in Input, destPath []string) error {
	if !CanMutateRemotePath(kind, in.Profile, in.Path) || !CanMutateRemotePath(kind, in.Profile, destPath) {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	src := remoteTarget(kind, in.Profile, in.Path)
	dst := remoteTarget(kind, in.Profile, destPath)
	_, err = s.command(ctx, env, "", 65536, "moveto", src, dst, "--retries", "1", "--low-level-retries", "2", "--contimeout", "10s", "--timeout", "2m")
	return err
}

// Delete removes a remote file or recursively removes a remote directory.
func (s Transport) Delete(ctx context.Context, kind string, in Input, isDir bool) error {
	if !CanMutateRemotePath(kind, in.Profile, in.Path) {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	target := remoteTarget(kind, in.Profile, in.Path)
	op := "deletefile"
	if isDir {
		op = "purge"
	}
	_, err = s.command(ctx, env, "", 65536, op, target, "--retries", "1", "--low-level-retries", "2", "--contimeout", "10s", "--timeout", "2m")
	return err
}

// CopyToLocal streams a remote file or directory to localDest using rclone copy/copyto
// and reports live progress parsed from rclone's JSON stats log.
func (s Transport) CopyToLocal(ctx context.Context, kind string, in Input, localDest string, isDir bool, onProgress func(int, string)) error {
	if !ValidPath(in.Path) || len(in.Path) == 0 || localDest == "" {
		return ErrInvalid
	}
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	src := remoteTarget(kind, in.Profile, in.Path)
	subcmd := "copyto"
	if isDir {
		subcmd = "copy"
	}
	return s.runWithProgress(ctx, env, onProgress,
		subcmd, src, localDest,
		"--use-json-log", "--stats", "500ms", "--stats-log-level", "NOTICE",
		"--retries", "2", "--low-level-retries", "3", "--contimeout", "10s", "--timeout", "2m",
	)
}

// CopyFromLocal streams a local file or directory to the remote target using
// rclone copy/copyto and reports live progress.
func (s Transport) CopyFromLocal(ctx context.Context, kind string, in Input, localSrc string, isDir bool, onProgress func(int, string)) error {
	if !CanMutateRemotePath(kind, in.Profile, in.Path) || localSrc == "" {
		return ErrInvalid
	}
	env, err := s.setup(ctx, kind, in.Profile, in.Secrets)
	if err != nil {
		return err
	}
	dst := remoteTarget(kind, in.Profile, in.Path)
	subcmd := "copyto"
	if isDir {
		subcmd = "copy"
	}
	return s.runWithProgress(ctx, env, onProgress,
		subcmd, localSrc, dst,
		"--use-json-log", "--stats", "500ms", "--stats-log-level", "NOTICE",
		"--retries", "2", "--low-level-retries", "3", "--contimeout", "10s", "--timeout", "2m",
	)
}

type rcloneLogLine struct {
	Stats *struct {
		Bytes        int64   `json:"bytes"`
		TotalBytes   int64   `json:"totalBytes"`
		Speed        float64 `json:"speed"`
		Transfers    int     `json:"transfers"`
		TotalTrans   int     `json:"totalTransfers"`
		Transferring []struct {
			Name string `json:"name"`
		} `json:"transferring"`
	} `json:"stats"`
}

func formatHumanBytes(n float64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%.0f B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", n/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", n/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GiB", n/(1024*1024*1024))
	}
}

// TransferProgress describes the measured stream, not the whole job.
func TransferProgress(name string, bytes, total int64, speed float64) string {
	msg := formatHumanBytes(float64(bytes))
	if total > 0 {
		msg += " / " + formatHumanBytes(float64(total))
	}
	if speed > 0 {
		msg += " · " + formatHumanBytes(speed) + "/s"
		if seconds := float64(total-bytes) / speed; seconds > 0 && seconds < 86400*365 {
			eta := max(1, int(seconds+0.5))
			msg += " · 当前传输剩余约 "
			switch {
			case eta >= 3600:
				msg += fmt.Sprintf("%d 小时 %d 分钟", eta/3600, eta/60%60)
			case eta >= 60:
				msg += fmt.Sprintf("%d 分钟 %d 秒", eta/60, eta%60)
			default:
				msg += fmt.Sprintf("%d 秒", eta)
			}
		}
	}
	if name != "" && len(name)+len(msg) < 460 {
		msg = name + " · " + msg
	}
	return msg
}

func (s Transport) runWithProgress(ctx context.Context, env []string, onProgress func(int, string), args ...string) error {
	cmd := exec.CommandContext(ctx, s.bin(), args...)
	cmd.Env = append([]string{"RCLONE_CONFIG=/dev/null", "PATH=" + os.Getenv("PATH")}, env...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.New("remote transport failed")
	}
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for scanner.Scan() {
		if onProgress == nil {
			continue
		}
		var line rcloneLogLine
		if json.Unmarshal(scanner.Bytes(), &line) != nil || line.Stats == nil {
			continue
		}
		st := line.Stats
		pct := 0
		if st.TotalBytes > 0 {
			pct = int(min(99, st.Bytes*100/st.TotalBytes))
		} else if st.TotalTrans > 0 {
			pct = int(min(99, st.Transfers*100/st.TotalTrans))
		}
		name := ""
		if len(st.Transferring) > 0 {
			name = st.Transferring[0].Name
		}
		onProgress(pct, TransferProgress(name, st.Bytes, st.TotalBytes, st.Speed))
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("remote transfer failed")
	}
	return nil
}
