// Package uploads provides resumable chunked uploads and folder-tree uploads
// with atomic no-overwrite publication into a scoped *os.Root.
package uploads

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"golang.org/x/sys/unix"
)

const (
	StageDirName    = ".files-uploads"
	MaxFileSize     = 16 << 30 // 16 GiB
	MaxSessions     = 128
	MaxUserSessions = 32
	SessionTTL      = 6 * time.Hour
	MaxPathDepth    = 64
)

var (
	ErrInvalid        = errors.New("上传参数或路径无效")
	ErrNotFound       = errors.New("上传会话不存在或已过期")
	ErrOffsetMismatch = errors.New("上传偏移量不匹配")
	ErrTooLarge       = errors.New("文件超过 16 GiB 限制")
	ErrQuota          = errors.New("并发上传会话过多，请稍后重试")
	ErrIncomplete     = errors.New("上传尚未完成")
)

type Session struct {
	ID        string    `json:"id"`
	User      string    `json:"-"`
	Root      []string  `json:"-"`
	Dir       []string  `json:"dir"`
	RelPath   []string  `json:"relPath"`
	Size      int64     `json:"size"`
	Offset    int64     `json:"offset"`
	ExpiresAt time.Time `json:"expiresAt"`
	tempFile  string
	stageVol  []string // nil = root/.files-uploads, [vol] = vol/.files-uploads; used only when inRoot is true
	tempName  string
	inRoot    bool
	busy      bool
}

type Manager struct {
	mu       sync.Mutex
	stageDir string
	ownStage bool
	sessions map[string]*Session
}

func New(stageDir string) (*Manager, error) {
	own := stageDir == ""
	if own {
		dir, err := os.MkdirTemp("", "files-uploads-*")
		if err != nil {
			return nil, err
		}
		stageDir = dir
	} else if err := os.MkdirAll(stageDir, 0700); err != nil {
		return nil, err
	}
	return &Manager{
		stageDir: stageDir, ownStage: own,
		sessions: make(map[string]*Session),
	}, nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		_ = os.Remove(s.tempFile)
		delete(m.sessions, id)
	}
	if m.ownStage {
		_ = os.Remove(m.stageDir)
	}
}

func (m *Manager) pruneLocked(now time.Time) {
	for id, s := range m.sessions {
		if !s.busy && now.After(s.ExpiresAt) {
			_ = os.Remove(s.tempFile)
			delete(m.sessions, id)
		}
	}
}

// Create starts a new resumable upload session staged in the manager's stageDir.
func (m *Manager) Create(user string, rootScope, dir, relPath []string, size int64) (Session, error) {
	return m.CreateInRoot(user, rootScope, nil, dir, relPath, size)
}

// CreateInRoot starts a resumable upload session. When root is provided and
// writable on the destination volume, chunks are staged under that volume's
// hidden .files-uploads directory so Complete publishes via O(1) atomic rename
// without double disk I/O or /tmp exhaustion.
func (m *Manager) CreateInRoot(user string, rootScope []string, root *os.Root, dir, relPath []string, size int64) (Session, error) {
	if user == "" || size < 0 || len(relPath) == 0 || !fsroot.LocalPath(dir) || !fsroot.LocalPath(relPath) || len(dir)+len(relPath) > MaxPathDepth {
		return Session{}, ErrInvalid
	}
	if size > MaxFileSize {
		return Session{}, ErrTooLarge
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.pruneLocked(now)
	if len(m.sessions) >= MaxSessions {
		return Session{}, ErrQuota
	}
	userCount := 0
	for _, existing := range m.sessions {
		if existing.User == user {
			userCount++
		}
	}
	if userCount >= MaxUserSessions {
		return Session{}, ErrQuota
	}
	id := rand.Text()
	tempName := "up-" + id
	var tmpPath string
	var stageVol []string
	inRoot := false
	if root != nil && m.ownStage {
		full := slices.Concat(dir, relPath)
		if p, vol, ok := createStageFileInRoot(root, full, tempName); ok {
			tmpPath = p
			stageVol = vol
			inRoot = true
		}
	}
	if tmpPath == "" {
		tmpPath = filepath.Join(m.stageDir, tempName)
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return Session{}, err
		}
		_ = f.Close()
	}
	s := &Session{
		ID:        id,
		User:      user,
		Root:      slices.Clone(rootScope),
		Dir:       slices.Clone(dir),
		RelPath:   slices.Clone(relPath),
		Size:      size,
		Offset:    0,
		ExpiresAt: now.Add(SessionTTL),
		tempFile:  tmpPath,
		stageVol:  stageVol,
		tempName:  tempName,
		inRoot:    inRoot,
	}
	m.sessions[id] = s
	return *s, nil
}

// CleanStale removes abandoned upload staging files older than SessionTTL under
// root/.files-uploads and any depth-1 volume .files-uploads directories.
func (m *Manager) CleanStale(root *os.Root) {
	if root == nil {
		return
	}
	cutoff := time.Now().Add(-SessionTTL)
	cleanDir := func(container *os.Root) {
		stage, err := fsroot.Descend(container, []string{StageDirName})
		if err != nil {
			return
		}
		defer stage.Close()
		f, err := stage.Open(".")
		if err != nil {
			return
		}
		entries, _ := f.ReadDir(512)
		f.Close()
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "up-") {
				continue
			}
			info, err := stage.Lstat(e.Name())
			if err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				_ = stage.Remove(e.Name())
			}
		}
	}
	cleanDir(root)
	f, err := root.Open(".")
	if err != nil {
		return
	}
	entries, _ := f.ReadDir(256)
	f.Close()
	for _, e := range entries {
		name := e.Name()
		if !fsroot.Segment(name) || strings.HasPrefix(name, ".files-") {
			continue
		}
		st, err := root.Lstat(name)
		if err != nil || !st.IsDir() {
			continue
		}
		if vol, err := fsroot.Descend(root, []string{name}); err == nil {
			cleanDir(vol)
			vol.Close()
		}
	}
}

func stageParentFor(root *os.Root, parts []string) (*os.Root, []string, bool) {
	if len(parts) >= 2 {
		if vol, err := fsroot.Descend(root, parts[:1]); err == nil {
			if !fsroot.SameDevice(root, vol) {
				return vol, []string{parts[0]}, true
			}
			if err := root.Mkdir(StageDirName, 0700); err == nil || errors.Is(err, fs.ErrExist) {
				vol.Close()
				return root, nil, false
			} else if errors.Is(err, unix.EROFS) || errors.Is(err, fs.ErrPermission) {
				return vol, []string{parts[0]}, true
			}
			vol.Close()
			return nil, nil, false
		}
	}
	return root, nil, false
}

func createStageFileInRoot(root *os.Root, fullPath []string, tempName string) (string, []string, bool) {
	container, vol, owned := stageParentFor(root, fullPath)
	if container == nil {
		return "", nil, false
	}
	if owned {
		defer container.Close()
	}
	if err := container.Mkdir(StageDirName, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", nil, false
	}
	stage, err := fsroot.Descend(container, []string{StageDirName})
	if err != nil {
		return "", nil, false
	}
	defer stage.Close()
	f, err := stage.OpenFile(tempName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", nil, false
	}
	_ = f.Close()
	return filepath.Join(stage.Name(), tempName), vol, true
}

func (m *Manager) Status(user string, rootScope []string, id string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now())
	s, ok := m.sessions[id]
	if !ok || s.User != user || !slices.Equal(s.Root, rootScope) {
		return Session{}, ErrNotFound
	}
	return *s, nil
}

// Append writes the next chunk starting at offset and returns the updated session offset.
func (m *Manager) Append(ctx context.Context, user string, rootScope []string, id string, offset int64, body io.Reader) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	m.mu.Lock()
	m.pruneLocked(time.Now())
	s, ok := m.sessions[id]
	if !ok || s.User != user || !slices.Equal(s.Root, rootScope) {
		m.mu.Unlock()
		return Session{}, ErrNotFound
	}
	if s.busy || offset != s.Offset {
		m.mu.Unlock()
		return Session{}, ErrOffsetMismatch
	}
	s.busy = true
	defer m.release(s)
	remaining := s.Size - s.Offset
	tmpPath := s.tempFile
	m.mu.Unlock()

	f, err := os.OpenFile(tmpPath, os.O_WRONLY, 0600)
	if err != nil {
		return Session{}, ErrNotFound
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return Session{}, err
	}
	n, err := copyWithPool(ctx, f, body, remaining+1)
	if err != nil {
		_ = f.Truncate(offset)
		return Session{}, err
	}
	if n > remaining {
		_ = f.Truncate(offset)
		return Session{}, ErrTooLarge
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok = m.sessions[id]
	if !ok || s.User != user || !slices.Equal(s.Root, rootScope) {
		return Session{}, ErrNotFound
	}
	if s.Offset != offset {
		return Session{}, ErrOffsetMismatch
	}
	s.Offset += n
	s.ExpiresAt = time.Now().Add(SessionTTL)
	return *s, nil
}

func (m *Manager) release(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.busy = false
}

// Cancel aborts an in-progress session and removes its temporary file.
func (m *Manager) Cancel(user string, rootScope []string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok || s.User != user || !slices.Equal(s.Root, rootScope) {
		return ErrNotFound
	}
	_ = os.Remove(s.tempFile)
	delete(m.sessions, id)
	return nil
}

// Complete atomically publishes the finished upload into root without overwriting existing files.
// Missing intermediate directories for folder uploads are created safely with symlink rejection.
func (m *Manager) Complete(ctx context.Context, user string, rootScope []string, root *os.Root, id string, allow func([]string, string) bool) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pruneLocked(time.Now())
	s, ok := m.sessions[id]
	if !ok || s.User != user || !slices.Equal(s.Root, rootScope) {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	if s.busy || s.Offset != s.Size {
		m.mu.Unlock()
		return nil, ErrIncomplete
	}
	s.busy = true
	defer m.release(s)
	snap := *s
	m.mu.Unlock()

	fullPath := slices.Concat(snap.Dir, snap.RelPath)
	if !fsroot.LocalPath(fullPath) {
		return nil, ErrInvalid
	}
	if allow != nil {
		for i := 0; i <= len(fullPath); i++ {
			if !allow(fullPath[:i], "read") {
				return nil, os.ErrPermission
			}
		}
		if !allow(fullPath, "write") {
			return nil, os.ErrPermission
		}
	}

	parentDir, err := ensureDirs(root, fullPath[:len(fullPath)-1])
	if err != nil {
		return nil, err
	}
	defer parentDir.Close()

	name := fullPath[len(fullPath)-1]
	dirFD, err := parentDir.Open(".")
	if err != nil {
		return nil, err
	}
	defer dirFD.Close()

	// Fast O(1) same-volume atomic rename when chunks were staged in-root.
	if snap.inRoot && snap.tempName != "" {
		stagePath := append(slices.Clone(snap.stageVol), StageDirName)
		if stageRoot, serr := fsroot.Descend(root, stagePath); serr == nil {
			stageFD, fdErr := stageRoot.Open(".")
			if fdErr == nil {
				if sf, oerr := stageRoot.Open(snap.tempName); oerr == nil {
					st, stErr := sf.Stat()
					syncErr := sf.Sync()
					sf.Close()
					if stErr == nil && syncErr == nil && st.Size() == snap.Size {
						m.mu.Lock()
						if m.sessions[id] != s {
							m.mu.Unlock()
							stageFD.Close()
							stageRoot.Close()
							return nil, ErrNotFound
						}
						if err := ctx.Err(); err != nil {
							m.mu.Unlock()
							stageFD.Close()
							stageRoot.Close()
							return nil, err
						}
						renErr := fsroot.RenameNoReplace(int(stageFD.Fd()), snap.tempName, int(dirFD.Fd()), name)
						if renErr == nil {
							delete(m.sessions, id)
							m.mu.Unlock()
							stageFD.Close()
							stageRoot.Close()
							return fullPath, nil
						}
						m.mu.Unlock()
						if !errors.Is(renErr, unix.EXDEV) {
							stageFD.Close()
							stageRoot.Close()
							return nil, renErr
						}
					}
				}
				stageFD.Close()
			}
			stageRoot.Close()
		}
	}

	tmpName := ".files-up-" + rand.Text()
	dstFile, err := parentDir.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer parentDir.Remove(tmpName)

	srcFile, err := os.Open(snap.tempFile)
	if err != nil {
		dstFile.Close()
		return nil, ErrNotFound
	}
	n, copyErr := copyWithPool(ctx, dstFile, srcFile, snap.Size+1)
	srcFile.Close()
	syncErr := dstFile.Sync()
	closeErr := dstFile.Close()
	if copyErr != nil {
		return nil, copyErr
	}
	if syncErr != nil {
		return nil, syncErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if n != snap.Size {
		return nil, ErrIncomplete
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[id] != s {
		return nil, ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := fsroot.RenameNoReplace(int(dirFD.Fd()), tmpName, int(dirFD.Fd()), name); err != nil {
		return nil, err
	}

	_ = os.Remove(s.tempFile)
	delete(m.sessions, id)
	return fullPath, nil
}

func ensureDirs(root *os.Root, parts []string) (*os.Root, error) {
	if !fsroot.LocalPath(parts) {
		return nil, ErrInvalid
	}
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		if err := dir.Mkdir(part, 0750); err != nil && !errors.Is(err, os.ErrExist) {
			dir.Close()
			return nil, err
		}
		st, err := dir.Lstat(part)
		if err != nil || !st.IsDir() {
			dir.Close()
			return nil, ErrInvalid
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, err
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(st, actual) {
			next.Close()
			return nil, ErrInvalid
		}
		dir = next
	}
	return dir, nil
}

const copyBufSize = 1 << 20 // 1 MiB

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, copyBufSize)
		return &b
	},
}

// writerOnly hides *os.File's io.ReaderFrom implementation so io.CopyBuffer
// actually uses our pooled 1 MiB buffer instead of falling back to 32 KiB.
type writerOnly struct {
	io.Writer
}

func copyWithPool(ctx context.Context, dst io.Writer, src io.Reader, limit int64) (int64, error) {
	bufPtr := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bufPtr)
	return io.CopyBuffer(writerOnly{dst}, io.LimitReader(&ctxReader{ctx: ctx, r: src}, limit), *bufPtr)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
