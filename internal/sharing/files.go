package sharing

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/identity"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sys/unix"
)

var unavailable = errors.New("分享不可用")

func segment(v string) bool {
	return v != "" && v != "." && v != ".." && len(v) <= 255 && utf8.ValidString(v) && !strings.ContainsAny(v, "/\\") && !strings.HasPrefix(v, ".files-") && strings.IndexFunc(v, unicode.IsControl) < 0
}
func valid(path []string) bool {
	if len(path) > 64 {
		return false
	}
	for _, v := range path {
		if !segment(v) {
			return false
		}
	}
	return true
}

// Pin each component without opening devices or following links. Include birth
// times so deleting a file and reusing its inode cannot revive a link.
func fingerprint(f *os.File) (string, bool, error) {
	var st unix.Statx_t
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err != nil || st.Mask&unix.STATX_BTIME == 0 {
		return "", false, unavailable
	}
	dir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	if !dir && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1) {
		return "", false, unavailable
	}
	return fmt.Sprintf("%d:%d:%d:%d:%d/", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec), dir, nil
}
func next(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
func proc(f *os.File) string { return fmt.Sprintf("/proc/self/fd/%d", f.Fd()) }

func (s *Service) resolve(p identity.Principal, d details, path []string) (*os.File, string, bool, error) {
	if !valid(p.Root) || !valid(path) || len(d.Path)+len(path) > 64 {
		return nil, "", false, unavailable
	}
	rel := slices.Concat(d.Path, path)
	for i := 0; i <= len(rel); i++ {
		if !p.Allow(rel[:i], "read") {
			return nil, "", false, unavailable
		}
	}
	if d.Download && !p.Allow(rel, "download") || d.Upload && !p.Allow(rel, "write") {
		return nil, "", false, unavailable
	}
	f, err := s.root.Open(".")
	if err != nil {
		return nil, "", false, err
	}
	var chain strings.Builder
	all := slices.Concat(p.Root, rel)
	boundary := len(all) - len(path)
	for i := 0; ; i++ {
		id, dir, err := fingerprint(f)
		if err != nil {
			f.Close()
			return nil, "", false, err
		}
		if i <= boundary {
			chain.WriteString(id)
		}
		if i == boundary && (dir && p.Conservative() || !dir && (d.Upload || len(path) > 0) || d.Identity != "" && (d.Identity != chain.String() || d.Directory != dir)) {
			f.Close()
			return nil, "", false, unavailable
		}
		if i == len(all) {
			opened, err := os.Open(proc(f))
			f.Close()
			return opened, chain.String(), dir, err
		}
		child, err := next(f, all[i])
		f.Close()
		if err != nil {
			return nil, "", false, err
		}
		f = child
	}
}

type entry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
}

func listing(r *http.Request, f *os.File) ([]entry, error) {
	names, err := f.Readdirnames(10001)
	if err != nil && err != io.EOF || len(names) > 10000 {
		return nil, unavailable
	}
	entries := []entry{}
	for _, name := range names {
		if r.Context().Err() != nil {
			return nil, unavailable
		}
		if !segment(name) {
			continue
		}
		child, err := next(f, name)
		if err != nil {
			continue
		}
		_, dir, err := fingerprint(child)
		info, e := child.Stat()
		child.Close()
		if err == nil && e == nil {
			entries = append(entries, entry{name, dir, info.Size()})
		}
	}
	slices.SortFunc(entries, func(a, b entry) int {
		if a.Directory != b.Directory {
			if a.Directory {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return entries, nil
}

func (s *Service) access(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	in, _, ok := s.parse(w, r, action == "upload")
	if !ok {
		return
	}
	h, p, ok := s.authorize(r, in)
	if !ok {
		denied(w)
		return
	}
	if h.Protected {
		if in.Password == "" {
			fail(w, 403, "请输入分享密码")
			return
		}
		if !s.allowPasswordTry(h.ID) {
			fail(w, 429, "密码尝试过于频繁，请稍后再试")
			return
		}
		select {
		case s.slots <- struct{}{}:
		default:
			fail(w, 429, "请稍后再试")
			return
		}
		err := bcrypt.CompareHashAndPassword([]byte(h.hash), []byte(in.Password))
		<-s.slots
		if err != nil {
			fail(w, 403, "分享密码错误")
			return
		}
		s.clearPasswordTry(h.ID)
		h, p, ok = s.authorize(r, in)
		if !ok {
			denied(w)
			return
		}
	}
	f, _, dir, err := s.resolve(p, h.data, in.Path)
	if err != nil {
		denied(w)
		return
	}
	defer f.Close()
	name := h.Name
	if len(in.Path) > 0 {
		name = in.Path[len(in.Path)-1]
	}
	switch action {
	case "open":
		info, err := f.Stat()
		if err != nil {
			denied(w)
			return
		}
		entries := []entry{}
		if dir {
			entries, err = listing(r, f)
			if err != nil {
				fail(w, 400, "目录不可用或超过一万项")
				return
			}
		}
		respond(w, 200, object{"item": entry{name, dir, info.Size()}, "entries": entries, "download": h.Download, "upload": h.Upload && dir, "owner": h.Owner, "expires": h.Expires})
	case "download":
		if dir || !h.Download {
			denied(w)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Security-Policy", "sandbox")
		if _, err := io.Copy(w, f); err != nil {
			panic(http.ErrAbortHandler)
		}
	case "preview":
		if dir {
			denied(w)
			return
		}
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		default:
			fail(w, 429, "请稍后再试")
			return
		}
		preview(w, f)
	case "upload":
		if !dir || !h.Upload || !segment(in.Name) || len(h.data.Path)+len(in.Path) >= 64 {
			denied(w)
			return
		}
		s.upload(w, r, in, f)
	default:
		denied(w)
	}
}

// Anonymous staging keeps partial files invisible. Publish by fd only after
// rechecking the live share and destination. linkat never replaces a name.
func (s *Service) upload(w http.ResponseWriter, r *http.Request, in input, dir *os.File) {
	const limit = 1 << 30
	fd, err := unix.Openat(int(dir.Fd()), ".", unix.O_TMPFILE|unix.O_WRONLY|unix.O_CLOEXEC, 0600)
	if err != nil {
		fail(w, 400, "目标目录不支持安全上传")
		return
	}
	tmp := os.NewFile(uintptr(fd), "upload")
	defer tmp.Close()
	if _, err = io.Copy(tmp, http.MaxBytesReader(w, r.Body, limit)); err != nil || tmp.Sync() != nil {
		fail(w, 400, "上传失败，文件最大为 1 GiB")
		return
	}
	h, p, ok := s.authorize(r, in)
	if !ok || !h.Upload || !p.Allow(slices.Concat(h.data.Path, in.Path, []string{in.Name}), "write") {
		denied(w)
		return
	}
	current, _, isDir, err := s.resolve(p, h.data, in.Path)
	if err != nil {
		denied(w)
		return
	}
	defer current.Close()
	before, e := dir.Stat()
	after, err := current.Stat()
	if e != nil || err != nil || !isDir || !os.SameFile(before, after) || r.Context().Err() != nil {
		denied(w)
		return
	}
	if err = unix.Linkat(unix.AT_FDCWD, proc(tmp), int(current.Fd()), in.Name, unix.AT_SYMLINK_FOLLOW); err != nil {
		fail(w, 409, "文件已存在或无法保存")
		return
	}
	respond(w, 200, object{})
}
