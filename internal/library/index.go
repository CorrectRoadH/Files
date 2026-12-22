package library

import (
	"container/list"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	indexTTL        = 20 * time.Second
	maxCachedTrees  = 32
	maxIndexEntries = defaultMaxIndexEntries
)

type indexKey struct {
	rootPath string
	dirKey   string
}

type indexSnapshot struct {
	key     indexKey
	dev     uint64
	ino     uint64
	modTime time.Time
	mtimeNs int64
	ctimeNs int64
	builtAt time.Time
	snap    *compactSnapshot
}

type inflightCacheBuild struct {
	mu      sync.Mutex
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	snap    *compactSnapshot
	err     error
}

type searchIndexCache struct {
	mu         sync.Mutex
	lru        *list.List
	items      map[indexKey]*list.Element
	inflight   map[indexKey]*inflightCacheBuild
	maxSize    int
	maxEntries int
	ttl        time.Duration
	now        func() time.Time

	hits   atomic.Int64
	misses atomic.Int64
	builds atomic.Int64
}

func newSearchIndexCache(maxSize int, ttl time.Duration) *searchIndexCache {
	return &searchIndexCache{
		lru:      list.New(),
		items:    make(map[indexKey]*list.Element, maxSize),
		inflight: make(map[indexKey]*inflightCacheBuild),
		maxSize:  maxSize,
		ttl:      ttl,
		now:      time.Now,
	}
}

var defaultSearchIndex = newSearchIndexCache(maxCachedTrees, indexTTL)

func (c *searchIndexCache) effectiveMaxEntries() int {
	if c.maxEntries > 0 {
		return c.maxEntries
	}
	return configuredMaxIndexEntries()
}

func (c *searchIndexCache) get(key indexKey, dev, ino uint64, modTime time.Time) *indexSnapshot {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	el, ok := c.items[key]
	if !ok {
		c.misses.Add(1)
		return nil
	}
	entry := el.Value.(*indexSnapshot)
	if now.Sub(entry.builtAt) >= c.ttl || entry.dev != dev || entry.ino != ino || !entry.modTime.Equal(modTime) {
		c.lru.Remove(el)
		delete(c.items, key)
		c.misses.Add(1)
		return nil
	}
	c.lru.MoveToFront(el)
	c.hits.Add(1)
	return entry
}

// getAncestorSubtree looks for an unexpired, non-truncated ancestor snapshot
// whose recorded (dev, ino, mtimeNs, ctimeNs) for dirKey still match disk.
func (c *searchIndexCache) getAncestorSubtree(rootPath string, dir []string, dev, ino uint64, mtimeNs, ctimeNs int64) (*compactSnapshot, int32, bool) {
	if len(dir) == 0 {
		return nil, -1, false
	}
	dirKey := strings.Join(dir, "/")
	now := c.now()

	c.mu.Lock()
	defer c.mu.Unlock()

	for prefixLen := len(dir) - 1; prefixLen >= 0; prefixLen-- {
		ancKey := indexKey{
			rootPath: rootPath,
			dirKey:   strings.Join(dir[:prefixLen], "/"),
		}
		el, ok := c.items[ancKey]
		if !ok {
			continue
		}
		entry := el.Value.(*indexSnapshot)
		if now.Sub(entry.builtAt) >= c.ttl {
			c.lru.Remove(el)
			delete(c.items, ancKey)
			continue
		}
		if entry.snap == nil || entry.snap.truncated {
			continue
		}
		scopeIdx, exists := entry.snap.dirMap[dirKey]
		if !exists {
			continue
		}
		sd := entry.snap.dirs[scopeIdx]
		if sd.dev != dev || sd.ino != ino || sd.mtimeNs != mtimeNs || sd.ctimeNs != ctimeNs || !sd.complete {
			continue
		}
		c.lru.MoveToFront(el)
		c.hits.Add(1)
		return entry.snap, scopeIdx, true
	}
	return nil, -1, false
}

// peek checks whether an unexpired cached snapshot (exact or ancestor) already
// covers (root, dir) without triggering a build.
func (c *searchIndexCache) peek(ctx context.Context, root *os.Root, dir []string) (*compactSnapshot, int32, bool) {
	if root == nil {
		return nil, -1, false
	}
	f, err := open(ctx, root, dir)
	if err != nil {
		return nil, -1, false
	}
	var st unix.Stat_t
	statErr := unix.Fstat(int(f.Fd()), &st)
	f.Close()
	if statErr != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, -1, false
	}
	dev := uint64(st.Dev)
	ino := uint64(st.Ino)
	mtimeNs, ctimeNs := statTimesNs(&st)
	modTime := time.Unix(st.Mtim.Sec, st.Mtim.Nsec)
	rootPath := filepath.Clean(root.Name())
	key := indexKey{rootPath: rootPath, dirKey: strings.Join(dir, "/")}

	if entry := c.get(key, dev, ino, modTime); entry != nil && entry.snap != nil {
		return entry.snap, 0, true
	}
	return c.getAncestorSubtree(rootPath, dir, dev, ino, mtimeNs, ctimeNs)
}

func (c *searchIndexCache) put(entry *indexSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if el, ok := c.items[entry.key]; ok {
		el.Value = entry
		c.lru.MoveToFront(el)
		return
	}
	el := c.lru.PushFront(entry)
	c.items[entry.key] = el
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

func (c *searchIndexCache) getOrBuild(ctx context.Context, root *os.Root, dir []string) (*compactSnapshot, int32, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, -1, false, err
	}
	f, err := open(ctx, root, dir)
	if err != nil {
		return nil, -1, false, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		f.Close()
		return nil, -1, false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		f.Close()
		return nil, -1, false, nil
	}

	dev := uint64(st.Dev)
	ino := uint64(st.Ino)
	mtimeNs, ctimeNs := statTimesNs(&st)
	modTime := time.Unix(st.Mtim.Sec, st.Mtim.Nsec)
	rootPath := filepath.Clean(root.Name())
	key := indexKey{
		rootPath: rootPath,
		dirKey:   strings.Join(dir, "/"),
	}

	if entry := c.get(key, dev, ino, modTime); entry != nil && entry.snap != nil {
		f.Close()
		return entry.snap, 0, true, nil
	}
	if snap, scopeIdx, ok := c.getAncestorSubtree(rootPath, dir, dev, ino, mtimeNs, ctimeNs); ok {
		f.Close()
		return snap, scopeIdx, true, nil
	}

	// Ref-counted singleflight build so concurrent requests share one walk and
	// cancelling one waiter does not abort the walk for other active waiters.
	c.mu.Lock()
	if el, ok := c.items[key]; ok {
		entry := el.Value.(*indexSnapshot)
		if c.now().Sub(entry.builtAt) < c.ttl && entry.dev == dev && entry.ino == ino && entry.modTime.Equal(modTime) && entry.snap != nil {
			c.lru.MoveToFront(el)
			c.hits.Add(1)
			c.mu.Unlock()
			f.Close()
			return entry.snap, 0, true, nil
		}
	}
	call, joining := c.inflight[key]
	if joining {
		call.mu.Lock()
		call.waiters++
		call.mu.Unlock()
		c.mu.Unlock()
		f.Close()
	} else {
		buildCtx, cancel := context.WithCancel(context.Background())
		call = &inflightCacheBuild{
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		c.inflight[key] = call
		maxEntries := c.effectiveMaxEntries()
		nowFn := c.now
		dirCopy := append([]string(nil), dir...)
		c.mu.Unlock()

		// Ownership of f transfers to the singleflight goroutine.
		go func() {
			defer f.Close()
			defer cancel()
			snap, _, _, buildErr := buildCompactSnapshot(buildCtx, f, rootPath, dirCopy, maxEntries, nowFn, nil, false, nil)
			if buildErr == nil && snap != nil {
				builtAt := nowFn()
				snap.builtAt = builtAt
				snap.updatedAt = builtAt
				c.builds.Add(1)
				c.put(&indexSnapshot{
					key:     key,
					dev:     dev,
					ino:     ino,
					modTime: modTime,
					mtimeNs: mtimeNs,
					ctimeNs: ctimeNs,
					builtAt: builtAt,
					snap:    snap,
				})
			}
			call.snap = snap
			call.err = buildErr
			c.mu.Lock()
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			c.mu.Unlock()
			close(call.done)
		}()
	}

	select {
	case <-call.done:
		if call.err != nil {
			if errors.Is(call.err, context.Canceled) && ctx.Err() != nil {
				return nil, -1, false, ctx.Err()
			}
			return nil, -1, false, call.err
		}
		if call.snap == nil {
			return nil, -1, false, nil
		}
		return call.snap, 0, true, nil
	case <-ctx.Done():
		call.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters == 0
		call.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return nil, -1, false, ctx.Err()
	}
}

func (c *searchIndexCache) searchDetailed(ctx context.Context, root *os.Root, opts SearchOptions, pq ParsedQuery) (SearchResult, bool, error) {
	start := time.Now()
	snap, scopeIdx, ok, err := c.getOrBuild(ctx, root, opts.Dir)
	if err != nil {
		return SearchResult{}, false, err
	}
	if !ok || snap == nil {
		return SearchResult{Hits: []Hit{}, ElapsedMs: time.Since(start).Milliseconds()}, true, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = maxHits
	}
	res, err := executeIndexedSearch(ctx, root, 0, snap, scopeIdx, opts, pq, limit, false, start)
	if err != nil {
		return SearchResult{}, false, err
	}
	return res, true, nil
}

// search is retained for internal callers and existing index_test.go tests.
func (c *searchIndexCache) search(ctx context.Context, root *os.Root, dir []string, q string, _ bool, allow func([]string) bool) ([]Hit, bool, error) {
	pq, err := ParseQuery(q)
	if err != nil {
		return nil, false, err
	}
	res, ok, err := c.searchDetailed(ctx, root, SearchOptions{
		Dir:   dir,
		Query: q,
		Allow: allow,
	}, pq)
	if err != nil || !ok {
		return nil, ok, err
	}
	return res.Hits, true, nil
}
