package main

import (
	"errors"
	"net/http"
	"os"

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
	return unix.Renameat2(int(a.Fd()), name, int(b.Fd()), target, unix.RENAME_NOREPLACE)
}

func (l Local) Move(from, to []string) error {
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
	return move(a, name, b, target)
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
