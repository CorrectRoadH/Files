package main

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/CorrectRoadH/Files/plugins"
)

type Local struct{ root *os.Root }

func (Local) Info() plugins.Capability {
	return plugins.Capability{ID: "local", Label: "本地文件", Enabled: true}
}

func (l Local) List(ctx context.Context, in plugins.Input) ([]plugins.Entry, error) {
	if !plugins.ValidPath(in.Path) {
		return nil, plugins.ErrInvalid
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
	entries := []plugins.Entry{}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !plugins.Segment(item.Name()) || (len(in.Path) == 0 && item.Name() == trashName) {
			continue
		}
		info, err := dir.Lstat(item.Name())
		if err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			entries = append(entries, plugins.Entry{Name: item.Name(), Directory: info.IsDir(), Size: info.Size()})
		}
	}
	return entries, nil
}

func (l Local) Read(ctx context.Context, in plugins.Input) ([]byte, error) {
	if !plugins.ValidPath(in.Path) || len(in.Path) == 0 || in.Size < 0 || in.Size > plugins.MaxRead {
		return nil, plugins.ErrInvalid
	}
	dir, name, err := l.parent(in.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	stat, err := dir.Lstat(name)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != in.Size {
		return nil, plugins.ErrInvalid
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, stat) {
		return nil, plugins.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, in.Size+1))
	if err != nil || int64(len(data)) != in.Size {
		return nil, plugins.ErrInvalid
	}
	return data, ctx.Err()
}

func (l Local) Import(ctx context.Context, destination []string, name string, data []byte) error {
	if !plugins.Segment(name) || len(destination) >= 64 || !localPath(append(destination, name)) {
		return plugins.ErrInvalid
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
