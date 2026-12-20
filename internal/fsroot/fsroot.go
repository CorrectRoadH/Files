// Package fsroot provides strict path validation and symlink-refusing directory
// traversal inside a scoped *os.Root.
package fsroot

import (
	"errors"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalid is returned when a path segment, depth, or filesystem entry type
// is invalid (including symlinks and non-directory components during Descend).
var ErrInvalid = errors.New("invalid path")

// Segment reports whether s is a valid single path component.
// It matches plugins.Segment.
func Segment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && utf8.ValidString(s) && s != "." && s != ".." &&
		!strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// ValidPath reports whether parts is a valid relative path of at most 64
// components. It matches plugins.ValidPath.
func ValidPath(parts []string) bool {
	if len(parts) > 64 {
		return false
	}
	for _, part := range parts {
		if !Segment(part) {
			return false
		}
	}
	return true
}

// LocalPath reports whether parts is a valid local user path, rejecting
// internal ".files-" prefixed segments.
func LocalPath(parts []string) bool {
	if !ValidPath(parts) {
		return false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".files-") {
			return false
		}
	}
	return true
}

// Descend pins each directory step by step without following symlinks, even
// when they point back into the exported tree.
func Descend(root *os.Root, parts []string) (*os.Root, error) {
	if root == nil {
		return nil, ErrInvalid
	}
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		if !Segment(part) {
			dir.Close()
			return nil, ErrInvalid
		}
		st, err := dir.Lstat(part)
		if err != nil {
			dir.Close()
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				return nil, err
			}
			return nil, ErrInvalid
		}
		if !st.IsDir() {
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
