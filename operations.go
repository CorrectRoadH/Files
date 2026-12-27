package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/httpx"
	"github.com/CorrectRoadH/Files/internal/trash"
	"github.com/CorrectRoadH/Files/plugins"
)

// Thin delegates for sibling files outside this package refactor.
func localPath(p []string) bool                               { return fsroot.LocalPath(p) }
func descend(root *os.Root, parts []string) (*os.Root, error) { return fsroot.Descend(root, parts) }

func (l Local) directory(parts []string) (*os.Root, error) {
	if !fsroot.LocalPath(parts) {
		return nil, plugins.ErrInvalid
	}
	return fsroot.Descend(l.root, parts)
}

func (l Local) parent(parts []string) (*os.Root, string, error) {
	if len(parts) == 0 || !fsroot.LocalPath(parts) {
		return nil, "", plugins.ErrInvalid
	}
	n := len(parts) - 1
	dir, err := l.directory(parts[:n])
	return dir, parts[n], err
}

// moveEntryFn allows tests to simulate EXDEV cross-mount rename failures.
var moveEntryFn = move

func move(src *os.Root, name string, dst *os.Root, target string) error {
	info, err := src.Lstat(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			return err
		}
		return plugins.ErrInvalid
	}
	if !(info.IsDir() || info.Mode().IsRegular()) {
		return plugins.ErrInvalid
	}
	a, err := src.Open(".")
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := dst.Open(".")
	if err != nil {
		return err
	}
	defer b.Close()
	return fsroot.RenameNoReplace(int(a.Fd()), name, int(b.Fd()), target)
}

func (l Local) Move(from, to []string) error {
	return l.MoveContext(context.Background(), from, to)
}

func (l Local) MoveContext(ctx context.Context, from, to []string) error {
	return l.MoveWithLock(ctx, from, to, "", nil)
}

// MoveWithLock moves from -> to. Same-filesystem moves use an atomic rename
// under commitMu; cross-mount moves (EXDEV, e.g. across bindfs mountpoints)
// stage a verified copy unlocked into to's parent directory and acquire
// commitMu only for the final publish and source cleanup.
func (l Local) MoveWithLock(ctx context.Context, from, to []string, expectedVersion string, commitMu *sync.Mutex) error {
	return l.moveWithProgress(ctx, from, to, expectedVersion, commitMu, nil)
}

func (l Local) moveWithProgress(ctx context.Context, from, to []string, expectedVersion string, commitMu *sync.Mutex, progress report) error {
	if len(from) == 0 || len(to) == 0 {
		return plugins.ErrInvalid
	}
	if len(to) >= len(from) && slices.Equal(to[:len(from)], from) {
		return plugins.ErrInvalid
	}
	a, name, err := l.parent(from)
	if err != nil {
		return err
	}
	defer a.Close()
	b, target, err := l.parent(to)
	if err != nil {
		return err
	}
	defer b.Close()

	// Fast same-filesystem path.
	if commitMu != nil {
		commitMu.Lock()
	}
	var item plugins.Entry
	if expectedVersion != "" {
		item, err = l.stat(from)
		if err == nil && item.Version != expectedVersion {
			err = plugins.ErrStale
		}
	}
	if err == nil {
		err = moveEntryFn(a, name, b, target)
	}
	if commitMu != nil {
		commitMu.Unlock()
	}
	if err == nil || !errors.Is(err, unix.EXDEV) {
		return err
	}

	// Cross-filesystem move (EXDEV): verify destination does not exist, stage
	// copy unlocked, then publish and remove source under commitMu.
	if _, statErr := b.Lstat(target); statErr == nil {
		return unix.EEXIST
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if expectedVersion == "" {
		item, err = l.stat(from)
		if err != nil {
			return err
		}
	}
	return l.copyToWithLock(ctx, item, from, to[:len(to)-1], target, commitMu, progress, func() error {
		if expectedVersion != "" {
			cur, stErr := l.stat(from)
			if stErr != nil || cur.Version != expectedVersion {
				return plugins.ErrStale
			}
		}
		return nil
	}, func() error {
		return a.RemoveAll(name)
	})
}

func (l Local) Mkdir(parts []string) error {
	dir, name, err := l.parent(parts)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Mkdir(name, 0750)
}

func (l Local) Trash(parts []string) error { return trash.Trash(l.root, parts) }

func (l Local) Restore(id string) error {
	_, err := trash.Restore(l.root, id)
	return err
}

func result(w http.ResponseWriter, v any, err error) {
	if err != nil {
		httpx.ResultError(w, err, errIncompleteCopy)
		return
	}
	httpx.Send(w, http.StatusOK, v)
}
