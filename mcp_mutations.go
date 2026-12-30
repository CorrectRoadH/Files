package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/CorrectRoadH/Files/internal/fsroot"
)

func (x mcpAccess) canWrite() bool {
	return x.settings.AllowWrite && !x.a.Conservative() && x.a.allow(nil, "write")
}

func (x mcpAccess) canTrash() bool {
	return x.settings.AllowDelete && !x.a.Conservative() && x.a.allow(nil, "delete")
}

type mcpMutation struct {
	Path        string `json:"path"`
	Destination string `json:"destination,omitempty"`
}

type mcpWriteInput struct {
	Path      string `json:"path" jsonschema:"File path relative to the account root"`
	Text      string `json:"text" jsonschema:"UTF-8 text up to 256 KiB"`
	Overwrite bool   `json:"overwrite,omitempty" jsonschema:"Allow replacing an existing file"`
}

func (x mcpAccess) write(ctx context.Context, in mcpWriteInput) (mcpMutation, string, error) {
	out := mcpMutation{Path: in.Path}
	path, err := x.target(in.Path, "write")
	if err != nil || len(path) == 0 || !x.canWrite() {
		return out, "", errMCPPath
	}
	if len(in.Text) > mcpTextLimit {
		return out, "", errors.New("text exceeds 256 KiB")
	}
	if !mcpValidText([]byte(in.Text)) {
		return out, "", errMCPText
	}
	kind := "created"
	if in.Overwrite {
		kind, err = x.overwrite(ctx, path, in.Text)
	} else {
		err = x.a.local.publishWithLock(ctx, path[:len(path)-1], path[len(path)-1], strings.NewReader(in.Text), int64(len(in.Text)), &x.s.mutations)
	}
	if err != nil {
		return out, "", mcpFileError(err)
	}
	x.s.fileEvent(x.a, kind, path, nil)
	return out, "File written.", nil
}

func (x mcpAccess) overwrite(ctx context.Context, path []string, data string) (string, error) {
	dir, name, err := x.a.local.parent(path)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	temp := ".files-" + randomID()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer dir.Remove(temp)
	_, writeErr := copyWithContext(ctx, f, strings.NewReader(data))
	if writeErr == nil {
		writeErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", err
	}

	x.s.mutations.Lock()
	defer x.s.mutations.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	kind := "updated"
	switch info, err := dir.Lstat(name); {
	case errors.Is(err, os.ErrNotExist):
		kind = "created"
	case err != nil:
		return "", err
	case !info.Mode().IsRegular():
		return "", os.ErrPermission
	}
	return kind, dir.Rename(temp, name)
}

func (x mcpAccess) mkdir(ctx context.Context, in mcpTarget) (mcpMutation, string, error) {
	out := mcpMutation{Path: in.Path}
	path, err := x.target(in.Path, "write")
	if err != nil || len(path) == 0 || !x.canWrite() {
		return out, "", errMCPPath
	}
	return x.mutate(ctx, "mkdir", "Directory created.", out, path)
}

type mcpRenameInput struct {
	Path string `json:"path" jsonschema:"Current path relative to the account root"`
	Name string `json:"name" jsonschema:"New name inside the same directory"`
}

func (x mcpAccess) rename(ctx context.Context, in mcpRenameInput) (mcpMutation, string, error) {
	path, ok := mcpPath(in.Path)
	if !ok || len(path) == 0 || !fsroot.Segment(in.Name) {
		return mcpMutation{}, "", errMCPPath
	}
	return x.move(ctx, mcpMoveInput{in.Path, strings.Join(appendCopy(path[:len(path)-1], in.Name), "/")})
}

type mcpMoveInput struct {
	Path        string `json:"path" jsonschema:"Source path relative to the account root"`
	Destination string `json:"destination" jsonschema:"New path including the destination name"`
}

func (x mcpAccess) move(ctx context.Context, in mcpMoveInput) (mcpMutation, string, error) {
	out := mcpMutation{Path: in.Path, Destination: in.Destination}
	path, err := x.target(in.Path, "write")
	to, destErr := x.target(in.Destination, "write")
	if err != nil || destErr != nil || len(path) == 0 || len(to) == 0 || !x.canWrite() {
		return out, "", errMCPPath
	}
	if slices.Equal(path, to) {
		return out, "", errors.New("source and destination are the same")
	}
	event, err := x.s.moveLocal(ctx, x.a, path, to)
	if err != nil {
		return out, "", mcpFileError(err)
	}
	x.s.fileEvent(x.a, event.kind, event.path, event.to)
	return out, "File or directory moved.", nil
}

func (x mcpAccess) trash(ctx context.Context, in mcpTarget) (mcpMutation, string, error) {
	out := mcpMutation{Path: in.Path}
	path, err := x.target(in.Path, "delete")
	if err != nil || len(path) == 0 || !x.canTrash() {
		return out, "", errMCPPath
	}
	return x.mutate(ctx, "trash", "Moved to the recycle bin.", out, path)
}

func (x mcpAccess) mutate(ctx context.Context, op, summary string, out mcpMutation, path []string) (mcpMutation, string, error) {
	x.s.mutations.Lock()
	event, err := x.s.mutate(ctx, x.a, op, path, nil)
	x.s.mutations.Unlock()
	if err != nil {
		return out, "", mcpFileError(err)
	}
	x.s.fileEvent(x.a, event.kind, event.path, event.to)
	return out, summary, nil
}
