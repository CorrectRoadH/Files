package library

import (
	"container/list"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	indexTTL        = 20 * time.Second
	maxCachedTrees  = 32
	maxIndexEntries = 100000
)

var errSnapshotTooLarge = errors.New("snapshot exceeds cache limit")

type indexKey struct {
	rootPath string
	dirKey   string
}

type indexEntry struct {
	name      string
	lowerName string
	relPath   []string
	directory bool
	size      int64
	// skipTo holds the index immediately following this directory's subtree
	// in pre-order traversal so denied subtrees can be pruned in O(1).
	skipTo int
}

type indexSnapshot struct {
	key     indexKey
	dev     uint64
	ino     uint64
	modTime time.Time
	builtAt time.Time
	entries []indexEntry
}

type searchIndexCache struct {
	mu      sync.Mutex
	lru     *list.List
	items   map[indexKey]*list.Element
	maxSize int
	ttl     time.Duration
	now     func() time.Time

	hits   atomic.Int64
	misses atomic.Int64
	builds atomic.Int64
}

func newSearchIndexCache(maxSize int, ttl time.Duration) *searchIndexCache {
	return &searchIndexCache{
		lru:     list.New(),
		items:   make(map[indexKey]*list.Element, maxSize),
		maxSize: maxSize,
		ttl:     ttl,
		now:     time.Now,
	}
}

var defaultSearchIndex = newSearchIndexCache(maxCachedTrees, indexTTL)

func (c *searchIndexCache) get(key indexKey, dev, ino uint64, modTime time.Time) *indexSnapshot {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[key]
	if !ok {
		c.misses.Add(1)
		return nil
	}
	snap := el.Value.(*indexSnapshot)
	if now.Sub(snap.builtAt) >= c.ttl || snap.dev != dev || snap.ino != ino || !snap.modTime.Equal(modTime) {
		c.lru.Remove(el)
		delete(c.items, key)
		c.misses.Add(1)
		return nil
	}
	c.lru.MoveToFront(el)
	c.hits.Add(1)
	return snap
}

func (c *searchIndexCache) put(snap *indexSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[snap.key]; ok {
		el.Value = snap
		c.lru.MoveToFront(el)
		return
	}
	el := c.lru.PushFront(snap)
	c.items[snap.key] = el
	for c.lru.Len() > c.maxSize {
		back := c.lru.Back()
		if back == nil {
			break
		}
		old := back.Value.(*indexSnapshot)
		delete(c.items, old.key)
		c.lru.Remove(back)
	}
}

func (c *searchIndexCache) search(ctx context.Context, root *os.Root, dir []string, q string, wildcard bool, allow func([]string) bool) ([]Hit, bool, error) {
	f, err := open(ctx, root, dir)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		return nil, false, nil
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, false, nil
	}
	dev := uint64(st.Dev)
	ino := uint64(st.Ino)
	modTime := info.ModTime()
	key := indexKey{
		rootPath: root.Name(),
		dirKey:   strings.Join(dir, "/"),
	}

	snap := c.get(key, dev, ino, modTime)
	if snap == nil {
		entries, cacheable, buildErr := buildIndexSnapshot(ctx, f, dir)
		if buildErr != nil {
			return nil, false, buildErr
		}
		if !cacheable {
			return nil, false, nil
		}
		snap = &indexSnapshot{
			key:     key,
			dev:     dev,
			ino:     ino,
			modTime: modTime,
			builtAt: c.now(),
			entries: entries,
		}
		c.builds.Add(1)
		c.put(snap)
	}

	hits := []Hit{}
	entries := snap.entries
	for i := 0; i < len(entries); {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		e := entries[i]
		if !allow(e.relPath) {
			if e.directory {
				i = e.skipTo
			} else {
				i++
			}
			continue
		}
		match := strings.Contains(e.lowerName, q)
		if wildcard {
			match, _ = path.Match(q, e.lowerName)
		}
		if match {
			p := make([]string, len(e.relPath))
			copy(p, e.relPath)
			hits = append(hits, Hit{
				Path:      p,
				Name:      e.name,
				Directory: e.directory,
				Size:      e.size,
			})
			if len(hits) >= maxHits {
				break
			}
		}
		i++
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return hits, true, nil
}

func buildIndexSnapshot(ctx context.Context, dir *os.File, parts []string) ([]indexEntry, bool, error) {
	remaining := maxIndexEntries
	entries := make([]indexEntry, 0, 64)
	err := buildIndexSnapshotWalk(ctx, dir, parts, &remaining, &entries)
	if errors.Is(err, errSnapshotTooLarge) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return entries, true, nil
}

func buildIndexSnapshotWalk(ctx context.Context, dir *os.File, parts []string, remaining *int, entries *[]indexEntry) error {
	fd := int(dir.Fd())
	for {
		dirEntries, err := dir.ReadDir(128)
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				return ctx.Err()
			}
			return err
		}
		for _, de := range dirEntries {
			if err := ctx.Err(); err != nil {
				return err
			}
			(*remaining)--
			if *remaining < 0 {
				return errSnapshotTooLarge
			}
			name := de.Name()
			p := append(parts[:len(parts):len(parts)], name)
			if len(p) > 64 {
				return errSnapshotTooLarge
			}
			if !valid(p) {
				continue
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
					continue
				}
				return err
			}
			if os.FileMode(st.Mode).Perm() == 0 {
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				if len(*entries) >= maxIndexEntries {
					return errSnapshotTooLarge
				}
				*entries = append(*entries, indexEntry{
					name:      name,
					lowerName: strings.ToLower(name),
					relPath:   p,
					directory: false,
					size:      st.Size,
				})
			case unix.S_IFDIR:
				sub, err := child(dir, name)
				if err != nil {
					if errors.Is(err, errUnsafe) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
						continue
					}
					return err
				}
				subInfo, statErr := sub.Stat()
				if statErr != nil || !subInfo.IsDir() || subInfo.Mode().Perm() == 0 {
					sub.Close()
					continue
				}
				if len(*entries) >= maxIndexEntries {
					sub.Close()
					return errSnapshotTooLarge
				}
				dirIdx := len(*entries)
				*entries = append(*entries, indexEntry{
					name:      name,
					lowerName: strings.ToLower(name),
					relPath:   p,
					directory: true,
					size:      subInfo.Size(),
				})
				walkErr := buildIndexSnapshotWalk(ctx, sub, p, remaining, entries)
				sub.Close()
				if walkErr != nil {
					return walkErr
				}
				(*entries)[dirIdx].skipTo = len(*entries)
			default:
				// Safely skip symlinks, named pipes, sockets, and devices.
				continue
			}
		}
	}
}
