package library

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultMaxIndexEntries     = 2_000_000
	minMaxIndexEntries         = 10
	maxMaxIndexEntries         = 10_000_000
	defaultRefreshInterval     = 15 * time.Minute
	defaultNotifyDebounce      = 200 * time.Millisecond
	maxNotifyDelay             = 2 * time.Second
	progressivePublishEntries  = 5_000
	progressivePublishInterval = 500 * time.Millisecond
	minIncrementalReuseAge     = 2 * time.Second
	maxDirtyDirsBeforeFull     = 64
	maxInlineFlushDirtyDirs    = 16
	inlineFlushTimeout         = 5 * time.Second

	indexDiskMagic   = "FSIDX001"
	indexDiskVersion = uint32(1)
	maxIndexFileSize = 512 << 20
)

var searchIndexCacheName = regexp.MustCompile(`^[0-9a-f]{64}\.idx$`)

func configuredMaxIndexEntries() int {
	raw := strings.TrimSpace(os.Getenv("FILES_SEARCH_MAX_ENTRIES"))
	if raw == "" {
		return defaultMaxIndexEntries
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return defaultMaxIndexEntries
	}
	if v < minMaxIndexEntries {
		return minMaxIndexEntries
	}
	if v > maxMaxIndexEntries {
		return maxMaxIndexEntries
	}
	return v
}

func toLowerReuse(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			return strings.ToLower(s)
		}
		if c >= 0x80 {
			low := strings.ToLower(s)
			if low == s {
				return s
			}
			return low
		}
	}
	return s
}

func statTimesNs(st *unix.Stat_t) (mtimeNs, ctimeNs int64) {
	return st.Mtim.Nano(), st.Ctim.Nano()
}

func statMtimeMs(st *unix.Stat_t) int64 {
	return st.Mtim.Sec*1000 + st.Mtim.Nsec/1_000_000
}

type dirNode struct {
	parent     int32
	name       string
	lowerName  string
	relPath    string
	lowerPath  string
	depth      int16
	complete   bool
	hasSubdirs bool
	dev        uint64
	ino        uint64
	mtimeNs    int64
	ctimeNs    int64
	entryIdx   int32
	startIdx   int32
	endIdx     int32
	subDirEnd  int32
}

type indexedEntry struct {
	name      string
	lowerName string
	ext       string
	size      int64
	mtimeMs   int64
	parentDir int32
	dirIdx    int32
	skipTo    int32
	depth     int16
	isDir     bool
}

type compactSnapshot struct {
	rootPath       string
	basePrefix     []string
	dirs           []dirNode
	entries        []indexedEntry
	dirMap         map[string]int32
	builtAt        time.Time
	updatedAt      time.Time
	truncated      bool
	truncateReason string
	partial        bool
}

func (s *compactSnapshot) entryPath(e indexedEntry, skipPrefix int) []string {
	total := int(e.depth)
	relLen := total - skipPrefix
	if relLen <= 0 {
		return nil
	}
	p := make([]string, relLen)
	p[relLen-1] = e.name
	d := e.parentDir
	idx := relLen - 2
	for idx >= 0 && d > 0 {
		p[idx] = s.dirs[d].name
		d = s.dirs[d].parent
		idx--
	}
	for idx >= 0 {
		p[idx] = s.basePrefix[skipPrefix+idx]
		idx--
	}
	return p
}

func (s *compactSnapshot) dirPath(dirIdx int32, skipPrefix int) []string {
	if dirIdx < 0 || int(dirIdx) >= len(s.dirs) {
		return nil
	}
	d := s.dirs[dirIdx]
	total := int(d.depth)
	relLen := total - skipPrefix
	if relLen <= 0 {
		return nil
	}
	p := make([]string, relLen)
	cur := dirIdx
	idx := relLen - 1
	for idx >= 0 && cur > 0 {
		p[idx] = s.dirs[cur].name
		cur = s.dirs[cur].parent
		idx--
	}
	for idx >= 0 {
		p[idx] = s.basePrefix[skipPrefix+idx]
		idx--
	}
	return p
}

func (s *compactSnapshot) buildDirMap() {
	m := make(map[string]int32, len(s.dirs))
	for i := range s.dirs {
		m[s.dirs[i].relPath] = int32(i)
	}
	s.dirMap = m
}

// snapshotBuilder constructs a compactSnapshot in DFS pre-order.
type snapshotBuilder struct {
	rootPath   string
	basePrefix []string
	maxEntries int
	now        func() time.Time

	prev     *compactSnapshot
	canReuse bool

	dirs           []dirNode
	entries        []indexedEntry
	extPool        map[string]string
	openStack      []int32
	truncated      bool
	truncateReason string

	onPublish         func(*compactSnapshot)
	lastPublishCount  int
	lastPublishTime   time.Time
	reusedDirsCount   int64
	scannedDirsCount  int64
}

func newSnapshotBuilder(rootPath string, basePrefix []string, maxEntries int, now func() time.Time, prev *compactSnapshot, canReuse bool, onPublish func(*compactSnapshot)) *snapshotBuilder {
	initDirs := 64
	initEntries := 256
	if prev != nil {
		if len(prev.dirs) > initDirs {
			initDirs = len(prev.dirs)
		}
		if len(prev.entries) > initEntries {
			initEntries = len(prev.entries)
		}
	}
	return &snapshotBuilder{
		rootPath:        rootPath,
		basePrefix:      slices.Clone(basePrefix),
		maxEntries:      maxEntries,
		now:             now,
		prev:            prev,
		canReuse:        canReuse && prev != nil,
		dirs:            make([]dirNode, 0, initDirs),
		entries:         make([]indexedEntry, 0, initEntries),
		extPool:         make(map[string]string, 64),
		openStack:       make([]int32, 0, 64),
		onPublish:       onPublish,
		lastPublishTime: now(),
	}
}

func (b *snapshotBuilder) internExt(lowerName string) string {
	dot := strings.LastIndexByte(lowerName, '.')
	if dot <= 0 || dot == len(lowerName)-1 {
		return ""
	}
	raw := lowerName[dot+1:]
	if s, ok := b.extPool[raw]; ok {
		return s
	}
	cloned := strings.Clone(raw)
	b.extPool[cloned] = cloned
	return cloned
}

func (b *snapshotBuilder) markTruncated(reason string) {
	if !b.truncated {
		b.truncated = true
		b.truncateReason = reason
	}
}

func (b *snapshotBuilder) maybePublish() {
	if b.onPublish == nil {
		return
	}
	n := len(b.entries)
	if n == 0 || n == b.lastPublishCount {
		return
	}
	now := b.now()
	if n-b.lastPublishCount < progressivePublishEntries && now.Sub(b.lastPublishTime) < progressivePublishInterval {
		return
	}
	b.lastPublishCount = n
	b.lastPublishTime = now

	dirsCopy := make([]dirNode, len(b.dirs))
	copy(dirsCopy, b.dirs)
	entriesCopy := make([]indexedEntry, len(b.entries))
	copy(entriesCopy, b.entries)

	endEnt := int32(len(entriesCopy))
	endDir := int32(len(dirsCopy))
	for _, dIdx := range b.openStack {
		dirsCopy[dIdx].endIdx = endEnt
		dirsCopy[dIdx].subDirEnd = endDir
		if eIdx := dirsCopy[dIdx].entryIdx; eIdx >= 0 && int(eIdx) < len(entriesCopy) {
			entriesCopy[eIdx].skipTo = endEnt
		}
	}

	snap := &compactSnapshot{
		rootPath:       b.rootPath,
		basePrefix:     slices.Clone(b.basePrefix),
		dirs:           dirsCopy,
		entries:        entriesCopy,
		builtAt:        now,
		updatedAt:      now,
		truncated:      b.truncated,
		truncateReason: b.truncateReason,
		partial:        true,
	}
	snap.buildDirMap()
	b.onPublish(snap)
}

func (b *snapshotBuilder) finalize(builtAt, updatedAt time.Time) *compactSnapshot {
	snap := &compactSnapshot{
		rootPath:       b.rootPath,
		basePrefix:     slices.Clone(b.basePrefix),
		dirs:           b.dirs,
		entries:        b.entries,
		builtAt:        builtAt,
		updatedAt:      updatedAt,
		truncated:      b.truncated,
		truncateReason: b.truncateReason,
		partial:        false,
	}
	snap.buildDirMap()
	return snap
}

func matchDirStat(st *unix.Stat_t, old *dirNode) bool {
	mtimeNs, ctimeNs := statTimesNs(st)
	return uint64(st.Dev) == old.dev &&
		uint64(st.Ino) == old.ino &&
		mtimeNs == old.mtimeNs &&
		ctimeNs == old.ctimeNs
}

func buildCompactSnapshot(ctx context.Context, rootDir *os.File, rootPath string, basePrefix []string, maxEntries int, now func() time.Time, prev *compactSnapshot, allowReuse bool, onPublish func(*compactSnapshot)) (*compactSnapshot, int64, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	var rootSt unix.Stat_t
	if err := unix.Fstat(int(rootDir.Fd()), &rootSt); err != nil {
		return nil, 0, 0, err
	}
	if rootSt.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, 0, 0, errUnsafe
	}
	startTime := now()
	canReuse := allowReuse && prev != nil && !prev.partial && startTime.Sub(prev.builtAt) > minIncrementalReuseAge

	b := newSnapshotBuilder(rootPath, basePrefix, maxEntries, now, prev, canReuse, onPublish)
	rootRel := strings.Join(basePrefix, "/")
	rootMtimeNs, rootCtimeNs := statTimesNs(&rootSt)
	b.dirs = append(b.dirs, dirNode{
		parent:    -1,
		relPath:   rootRel,
		lowerPath: toLowerReuse(rootRel),
		depth:     int16(len(basePrefix)),
		dev:       uint64(rootSt.Dev),
		ino:       uint64(rootSt.Ino),
		mtimeNs:   rootMtimeNs,
		ctimeNs:   rootCtimeNs,
		entryIdx:  -1,
		startIdx:  0,
	})
	oldRootIdx := int32(-1)
	if canReuse && len(prev.dirs) > 0 && prev.dirs[0].relPath == rootRel && matchDirStat(&rootSt, &prev.dirs[0]) {
		oldRootIdx = 0
	} else if prev != nil && len(prev.dirs) > 0 && prev.dirs[0].relPath == rootRel {
		// Even if root mtime changed, pass oldRootIdx so unchanged child dirs can still reuse.
		oldRootIdx = 0
	}

	// Verify parent complete flag reflects root completeness.
	b.openStack = append(b.openStack, 0)
	err := b.walkDir(ctx, rootDir, &rootSt, 0, oldRootIdx)
	b.openStack = b.openStack[:len(b.openStack)-1]
	b.dirs[0].endIdx = int32(len(b.entries))
	b.dirs[0].subDirEnd = int32(len(b.dirs))
	if b.truncated {
		b.dirs[0].complete = false
	}
	if err != nil {
		return nil, b.reusedDirsCount, b.scannedDirsCount, err
	}
	finishTime := now()
	return b.finalize(finishTime, finishTime), b.reusedDirsCount, b.scannedDirsCount, nil
}

func (b *snapshotBuilder) hitMaxEntries() bool {
	if len(b.entries) >= b.maxEntries {
		b.markTruncated(fmt.Sprintf("文件数量超过索引上限（%d 项），仅搜索已索引部分", b.maxEntries))
		return true
	}
	return false
}

func (b *snapshotBuilder) appendLeafReusedDir(parentDirIdx int32, oldDirIdx int32, childRel string, childDepth int16, st *unix.Stat_t) bool {
	if b.hitMaxEntries() {
		return false
	}
	oldDir := &b.prev.dirs[oldDirIdx]
	oldEnt := &b.prev.entries[oldDir.entryIdx]

	newEntryIdx := int32(len(b.entries))
	newDirIdx := int32(len(b.dirs))
	mtimeNs, ctimeNs := statTimesNs(st)

	b.dirs[parentDirIdx].hasSubdirs = true
	b.dirs = append(b.dirs, dirNode{
		parent:     parentDirIdx,
		name:       oldDir.name,
		lowerName:  oldDir.lowerName,
		relPath:    childRel,
		lowerPath:  oldDir.lowerPath,
		depth:      childDepth,
		complete:   true,
		hasSubdirs: false,
		dev:        uint64(st.Dev),
		ino:        uint64(st.Ino),
		mtimeNs:    mtimeNs,
		ctimeNs:    ctimeNs,
		entryIdx:   newEntryIdx,
		startIdx:   newEntryIdx + 1,
	})
	b.entries = append(b.entries, indexedEntry{
		name:      oldEnt.name,
		lowerName: oldEnt.lowerName,
		size:      st.Size,
		mtimeMs:   statMtimeMs(st),
		parentDir: parentDirIdx,
		dirIdx:    newDirIdx,
		depth:     childDepth,
		isDir:     true,
	})

	complete := true
	for i := int(oldDir.startIdx); i < int(oldDir.endIdx); i++ {
		if b.hitMaxEntries() {
			complete = false
			break
		}
		oe := b.prev.entries[i]
		b.entries = append(b.entries, indexedEntry{
			name:      oe.name,
			lowerName: oe.lowerName,
			ext:       b.internExt(oe.lowerName),
			size:      oe.size,
			mtimeMs:   oe.mtimeMs,
			parentDir: newDirIdx,
			dirIdx:    -1,
			skipTo:    int32(len(b.entries) + 1),
			depth:     childDepth + 1,
			isDir:     false,
		})
	}
	endEnt := int32(len(b.entries))
	b.dirs[newDirIdx].endIdx = endEnt
	b.dirs[newDirIdx].subDirEnd = int32(len(b.dirs))
	b.dirs[newDirIdx].complete = complete
	b.entries[newEntryIdx].skipTo = endEnt
	b.reusedDirsCount++
	b.maybePublish()
	return complete
}

func (b *snapshotBuilder) walkDir(ctx context.Context, dir *os.File, dirSt *unix.Stat_t, curDirIdx int32, oldDirIdx int32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	curDepth := b.dirs[curDirIdx].depth
	curRel := b.dirs[curDirIdx].relPath
	fd := int(dir.Fd())

	// Fast path: reuse direct regular files when directory (dev, ino, mtimeNs, ctimeNs)
	// match a complete prior snapshot older than minIncrementalReuseAge.
	if oldDirIdx >= 0 && b.canReuse && b.prev.dirs[oldDirIdx].complete && matchDirStat(dirSt, &b.prev.dirs[oldDirIdx]) {
		b.reusedDirsCount++
		oldDir := &b.prev.dirs[oldDirIdx]
		complete := true
		for i := int(oldDir.startIdx); i < int(oldDir.endIdx); {
			if err := ctx.Err(); err != nil {
				return err
			}
			oe := b.prev.entries[i]
			if !oe.isDir {
				if b.hitMaxEntries() {
					complete = false
					break
				}
				b.entries = append(b.entries, indexedEntry{
					name:      oe.name,
					lowerName: oe.lowerName,
					ext:       b.internExt(oe.lowerName),
					size:      oe.size,
					mtimeMs:   oe.mtimeMs,
					parentDir: curDirIdx,
					dirIdx:    -1,
					skipTo:    int32(len(b.entries) + 1),
					depth:     curDepth + 1,
					isDir:     false,
				})
				b.maybePublish()
				i++
				continue
			}

			oldChildDirIdx := oe.dirIdx
			i = int(oe.skipTo)
			childDepth := curDepth + 1
			if childDepth > 64 {
				b.markTruncated("部分目录嵌套超过 64 层，已跳过深层目录")
				complete = false
				continue
			}
			if b.hitMaxEntries() {
				complete = false
				break
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, oe.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if isSkippableWalkErr(err) {
					continue
				}
				return err
			}
			if st.Mode&0777 == 0 || st.Mode&unix.S_IFMT != unix.S_IFDIR {
				continue
			}
			childRel := joinRel(curRel, oe.name)
			oldChild := &b.prev.dirs[oldChildDirIdx]
			if !oldChild.hasSubdirs && oldChild.complete && matchDirStat(&st, oldChild) {
				if !b.appendLeafReusedDir(curDirIdx, oldChildDirIdx, childRel, childDepth, &st) {
					complete = false
					break
				}
				continue
			}
			sub, actualSt, err := openDirVerified(fd, oe.name, &st)
			if err != nil {
				if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
					continue
				}
				return err
			}
			childComplete, err := b.descendOpenedDir(ctx, sub, &actualSt, curDirIdx, oe.name, childRel, childDepth, oldChildDirIdx)
			sub.Close()
			if err != nil {
				return err
			}
			if !childComplete {
				complete = false
			}
			if b.hitMaxEntries() {
				complete = false
				break
			}
		}
		b.dirs[curDirIdx].complete = complete
		return ctx.Err()
	}

	// Full ReadDir path for cold scan or modified directory.
	b.scannedDirsCount++
	var oldChildDirs map[string]int32
	if oldDirIdx >= 0 && b.prev != nil {
		oldDir := &b.prev.dirs[oldDirIdx]
		for i := int(oldDir.startIdx); i < int(oldDir.endIdx); {
			oe := b.prev.entries[i]
			if oe.isDir {
				if oldChildDirs == nil {
					oldChildDirs = make(map[string]int32, 8)
				}
				oldChildDirs[oe.name] = oe.dirIdx
				i = int(oe.skipTo)
			} else {
				i++
			}
		}
	}

	complete := true
	for {
		dirEntries, err := dir.ReadDir(128)
		if err == io.EOF {
			b.dirs[curDirIdx].complete = complete
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				b.dirs[curDirIdx].complete = false
				return ctx.Err()
			}
			return err
		}
		for _, de := range dirEntries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := de.Name()
			if !validSegment(name) {
				continue
			}
			childDepth := curDepth + 1
			if childDepth > 64 {
				b.markTruncated("部分目录嵌套超过 64 层，已跳过深层目录")
				complete = false
				continue
			}
			if b.hitMaxEntries() {
				complete = false
				b.dirs[curDirIdx].complete = false
				return ctx.Err()
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if isSkippableWalkErr(err) {
					continue
				}
				return err
			}
			if st.Mode&0777 == 0 {
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				lowerName := toLowerReuse(name)
				b.entries = append(b.entries, indexedEntry{
					name:      name,
					lowerName: lowerName,
					ext:       b.internExt(lowerName),
					size:      st.Size,
					mtimeMs:   statMtimeMs(&st),
					parentDir: curDirIdx,
					dirIdx:    -1,
					skipTo:    int32(len(b.entries) + 1),
					depth:     childDepth,
					isDir:     false,
				})
				b.maybePublish()
			case unix.S_IFDIR:
				childRel := joinRel(curRel, name)
				oldChildDirIdx := int32(-1)
				if oldChildDirs != nil {
					if idx, ok := oldChildDirs[name]; ok {
						oldChildDirIdx = idx
					}
				}
				if oldChildDirIdx >= 0 && b.canReuse {
					oldChild := &b.prev.dirs[oldChildDirIdx]
					if !oldChild.hasSubdirs && oldChild.complete && matchDirStat(&st, oldChild) {
						if !b.appendLeafReusedDir(curDirIdx, oldChildDirIdx, childRel, childDepth, &st) {
							complete = false
							b.dirs[curDirIdx].complete = false
							return ctx.Err()
						}
						continue
					}
				}
				sub, actualSt, err := openDirVerified(fd, name, &st)
				if err != nil {
					if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
						continue
					}
					return err
				}
				childComplete, walkErr := b.descendOpenedDir(ctx, sub, &actualSt, curDirIdx, name, childRel, childDepth, oldChildDirIdx)
				sub.Close()
				if walkErr != nil {
					return walkErr
				}
				if !childComplete {
					complete = false
				}
				if b.hitMaxEntries() {
					complete = false
					b.dirs[curDirIdx].complete = false
					return ctx.Err()
				}
			default:
				// Skip symlinks, FIFOs, sockets, and devices.
				continue
			}
		}
	}
}

func (b *snapshotBuilder) descendOpenedDir(ctx context.Context, sub *os.File, actualSt *unix.Stat_t, parentDirIdx int32, name, childRel string, childDepth int16, oldChildDirIdx int32) (bool, error) {
	lowerName := toLowerReuse(name)
	newEntryIdx := int32(len(b.entries))
	newDirIdx := int32(len(b.dirs))
	mtimeNs, ctimeNs := statTimesNs(actualSt)

	b.dirs[parentDirIdx].hasSubdirs = true
	b.dirs = append(b.dirs, dirNode{
		parent:    parentDirIdx,
		name:      name,
		lowerName: lowerName,
		relPath:   childRel,
		lowerPath: toLowerReuse(childRel),
		depth:     childDepth,
		dev:       uint64(actualSt.Dev),
		ino:       uint64(actualSt.Ino),
		mtimeNs:   mtimeNs,
		ctimeNs:   ctimeNs,
		entryIdx:  newEntryIdx,
		startIdx:  newEntryIdx + 1,
	})
	b.entries = append(b.entries, indexedEntry{
		name:      name,
		lowerName: lowerName,
		size:      actualSt.Size,
		mtimeMs:   statMtimeMs(actualSt),
		parentDir: parentDirIdx,
		dirIdx:    newDirIdx,
		depth:     childDepth,
		isDir:     true,
	})

	b.openStack = append(b.openStack, newDirIdx)
	err := b.walkDir(ctx, sub, actualSt, newDirIdx, oldChildDirIdx)
	b.openStack = b.openStack[:len(b.openStack)-1]

	endEnt := int32(len(b.entries))
	b.dirs[newDirIdx].endIdx = endEnt
	b.dirs[newDirIdx].subDirEnd = int32(len(b.dirs))
	b.entries[newEntryIdx].skipTo = endEnt
	b.maybePublish()
	return b.dirs[newDirIdx].complete, err
}

func joinRel(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func isSkippableWalkErr(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, unix.ELOOP) ||
		errors.Is(err, unix.ENOTDIR) ||
		errors.Is(err, unix.ESTALE)
}

// patchCompactSnapshot rebuilds a snapshot by rescanning only dirty directories
// on disk while copying untouched subtrees directly in RAM with zero syscalls.
func patchCompactSnapshot(ctx context.Context, root *os.Root, prev *compactSnapshot, dirtyPaths []string, maxEntries int, now func() time.Time) (*compactSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if prev == nil || len(prev.dirs) == 0 {
		return nil, errors.New("missing base snapshot")
	}

	// Normalize dirty paths against prev.dirMap: if a dirty directory does not
	// exist in prev yet, lift it to its deepest existing ancestor so ReadDir
	// discovers the new subtree.
	dirtySet := make(map[string]struct{}, len(dirtyPaths))
	for _, raw := range dirtyPaths {
		cur := strings.Trim(raw, "/")
		for {
			if _, ok := prev.dirMap[cur]; ok {
				dirtySet[cur] = struct{}{}
				break
			}
			if cur == "" {
				dirtySet[""] = struct{}{}
				break
			}
			if slash := strings.LastIndexByte(cur, '/'); slash >= 0 {
				cur = cur[:slash]
			} else {
				cur = ""
			}
		}
	}

	// Mark all strict ancestors of dirty directories so we walk into them in RAM.
	ancestorSet := make(map[string]struct{}, len(dirtySet)*2)
	for p := range dirtySet {
		cur := p
		for cur != "" {
			if slash := strings.LastIndexByte(cur, '/'); slash >= 0 {
				cur = cur[:slash]
			} else {
				cur = ""
			}
			ancestorSet[cur] = struct{}{}
		}
	}

	b := newSnapshotBuilder(prev.rootPath, prev.basePrefix, maxEntries, now, prev, true, nil)

	// Start with root dir node.
	rootDir := prev.dirs[0]
	b.dirs = append(b.dirs, dirNode{
		parent:    -1,
		relPath:   rootDir.relPath,
		lowerPath: rootDir.lowerPath,
		depth:     rootDir.depth,
		dev:       rootDir.dev,
		ino:       rootDir.ino,
		mtimeNs:   rootDir.mtimeNs,
		ctimeNs:   rootDir.ctimeNs,
		entryIdx:  -1,
		startIdx:  0,
	})

	err := b.patchDir(ctx, root, 0, 0, dirtySet, ancestorSet)
	b.dirs[0].endIdx = int32(len(b.entries))
	b.dirs[0].subDirEnd = int32(len(b.dirs))
	if err != nil {
		return nil, err
	}
	return b.finalize(prev.builtAt, now()), nil
}

func (b *snapshotBuilder) patchDir(ctx context.Context, root *os.Root, newDirIdx, oldDirIdx int32, dirtySet, ancestorSet map[string]struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	oldDir := &b.prev.dirs[oldDirIdx]

	if _, isDirty := dirtySet[oldDir.relPath]; isDirty {
		return b.rescanDirtyDir(ctx, root, newDirIdx, oldDirIdx, dirtySet, ancestorSet)
	}

	// Not dirty itself, must be an ancestor of a dirty dir: copy direct files
	// and untouched child subtrees in RAM, descend into dirty/ancestor children.
	complete := oldDir.complete
	for i := int(oldDir.startIdx); i < int(oldDir.endIdx); {
		if err := ctx.Err(); err != nil {
			return err
		}
		oe := b.prev.entries[i]
		if !oe.isDir {
			if b.hitMaxEntries() {
				complete = false
				break
			}
			b.entries = append(b.entries, indexedEntry{
				name:      oe.name,
				lowerName: oe.lowerName,
				ext:       b.internExt(oe.lowerName),
				size:      oe.size,
				mtimeMs:   oe.mtimeMs,
				parentDir: newDirIdx,
				dirIdx:    -1,
				skipTo:    int32(len(b.entries) + 1),
				depth:     oe.depth,
				isDir:     false,
			})
			i++
			continue
		}

		oldChildDirIdx := oe.dirIdx
		i = int(oe.skipTo)
		oldChild := &b.prev.dirs[oldChildDirIdx]
		_, childDirty := dirtySet[oldChild.relPath]
		_, childAnc := ancestorSet[oldChild.relPath]

		if !childDirty && !childAnc {
			if !b.copySubtreeInRAM(newDirIdx, oldChildDirIdx) {
				complete = false
				break
			}
			continue
		}

		if childDirty {
			// Verify the dirty child still exists before adding its node.
			parts := splitNonEmpty(oldChild.relPath)
			sub, err := open(ctx, root, parts)
			if err != nil {
				if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
					continue
				}
				return err
			}
			var actualSt unix.Stat_t
			if statErr := unix.Fstat(int(sub.Fd()), &actualSt); statErr != nil || actualSt.Mode&unix.S_IFMT != unix.S_IFDIR || actualSt.Mode&0777 == 0 {
				sub.Close()
				continue
			}
			if b.hitMaxEntries() {
				sub.Close()
				complete = false
				break
			}
			newChildEntryIdx := int32(len(b.entries))
			newChildDirIdx := int32(len(b.dirs))
			mtimeNs, ctimeNs := statTimesNs(&actualSt)
			b.dirs[newDirIdx].hasSubdirs = true
			b.dirs = append(b.dirs, dirNode{
				parent:    newDirIdx,
				name:      oldChild.name,
				lowerName: oldChild.lowerName,
				relPath:   oldChild.relPath,
				lowerPath: oldChild.lowerPath,
				depth:     oldChild.depth,
				dev:       uint64(actualSt.Dev),
				ino:       uint64(actualSt.Ino),
				mtimeNs:   mtimeNs,
				ctimeNs:   ctimeNs,
				entryIdx:  newChildEntryIdx,
				startIdx:  newChildEntryIdx + 1,
			})
			b.entries = append(b.entries, indexedEntry{
				name:      oldChild.name,
				lowerName: oldChild.lowerName,
				size:      actualSt.Size,
				mtimeMs:   statMtimeMs(&actualSt),
				parentDir: newDirIdx,
				dirIdx:    newChildDirIdx,
				depth:     oldChild.depth,
				isDir:     true,
			})
			err = b.rescanOpenedDirtyDir(ctx, sub, &actualSt, newChildDirIdx, oldChildDirIdx, dirtySet, ancestorSet)
			sub.Close()
			endEnt := int32(len(b.entries))
			b.dirs[newChildDirIdx].endIdx = endEnt
			b.dirs[newChildDirIdx].subDirEnd = int32(len(b.dirs))
			b.entries[newChildEntryIdx].skipTo = endEnt
			if err != nil {
				return err
			}
			continue
		}

		// childAnc (not itself dirty): create child node and recurse in RAM.
		if b.hitMaxEntries() {
			complete = false
			break
		}
		newChildEntryIdx := int32(len(b.entries))
		newChildDirIdx := int32(len(b.dirs))
		b.dirs[newDirIdx].hasSubdirs = true
		b.dirs = append(b.dirs, dirNode{
			parent:    newDirIdx,
			name:      oldChild.name,
			lowerName: oldChild.lowerName,
			relPath:   oldChild.relPath,
			lowerPath: oldChild.lowerPath,
			depth:     oldChild.depth,
			dev:       oldChild.dev,
			ino:       oldChild.ino,
			mtimeNs:   oldChild.mtimeNs,
			ctimeNs:   oldChild.ctimeNs,
			entryIdx:  newChildEntryIdx,
			startIdx:  newChildEntryIdx + 1,
		})
		b.entries = append(b.entries, indexedEntry{
			name:      oe.name,
			lowerName: oe.lowerName,
			size:      oe.size,
			mtimeMs:   oe.mtimeMs,
			parentDir: newDirIdx,
			dirIdx:    newChildDirIdx,
			depth:     oe.depth,
			isDir:     true,
		})
		err := b.patchDir(ctx, root, newChildDirIdx, oldChildDirIdx, dirtySet, ancestorSet)
		endEnt := int32(len(b.entries))
		b.dirs[newChildDirIdx].endIdx = endEnt
		b.dirs[newChildDirIdx].subDirEnd = int32(len(b.dirs))
		b.entries[newChildEntryIdx].skipTo = endEnt
		if err != nil {
			return err
		}
	}
	b.dirs[newDirIdx].complete = complete
	return ctx.Err()
}

func (b *snapshotBuilder) rescanDirtyDir(ctx context.Context, root *os.Root, newDirIdx, oldDirIdx int32, dirtySet, ancestorSet map[string]struct{}) error {
	oldDir := &b.prev.dirs[oldDirIdx]
	parts := splitNonEmpty(oldDir.relPath)
	f, err := open(ctx, root, parts)
	if err != nil {
		if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
			b.dirs[newDirIdx].complete = false
			return nil
		}
		return err
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return err
	}
	mtimeNs, ctimeNs := statTimesNs(&st)
	b.dirs[newDirIdx].dev = uint64(st.Dev)
	b.dirs[newDirIdx].ino = uint64(st.Ino)
	b.dirs[newDirIdx].mtimeNs = mtimeNs
	b.dirs[newDirIdx].ctimeNs = ctimeNs
	return b.rescanOpenedDirtyDir(ctx, f, &st, newDirIdx, oldDirIdx, dirtySet, ancestorSet)
}

func (b *snapshotBuilder) rescanOpenedDirtyDir(ctx context.Context, dir *os.File, _ *unix.Stat_t, curDirIdx, oldDirIdx int32, dirtySet, ancestorSet map[string]struct{}) error {
	curDepth := b.dirs[curDirIdx].depth
	curRel := b.dirs[curDirIdx].relPath
	fd := int(dir.Fd())

	var oldChildDirs map[string]int32
	if oldDirIdx >= 0 {
		oldDir := &b.prev.dirs[oldDirIdx]
		for i := int(oldDir.startIdx); i < int(oldDir.endIdx); {
			oe := b.prev.entries[i]
			if oe.isDir {
				if oldChildDirs == nil {
					oldChildDirs = make(map[string]int32, 8)
				}
				oldChildDirs[oe.name] = oe.dirIdx
				i = int(oe.skipTo)
			} else {
				i++
			}
		}
	}

	complete := true
	for {
		dirEntries, err := dir.ReadDir(128)
		if err == io.EOF {
			b.dirs[curDirIdx].complete = complete
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				b.dirs[curDirIdx].complete = false
				return ctx.Err()
			}
			return err
		}
		for _, de := range dirEntries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := de.Name()
			if !validSegment(name) {
				continue
			}
			childDepth := curDepth + 1
			if childDepth > 64 {
				b.markTruncated("部分目录嵌套超过 64 层，已跳过深层目录")
				complete = false
				continue
			}
			if b.hitMaxEntries() {
				complete = false
				b.dirs[curDirIdx].complete = false
				return ctx.Err()
			}
			var st unix.Stat_t
			if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				if isSkippableWalkErr(err) {
					continue
				}
				return err
			}
			if st.Mode&0777 == 0 {
				continue
			}
			switch st.Mode & unix.S_IFMT {
			case unix.S_IFREG:
				lowerName := toLowerReuse(name)
				b.entries = append(b.entries, indexedEntry{
					name:      name,
					lowerName: lowerName,
					ext:       b.internExt(lowerName),
					size:      st.Size,
					mtimeMs:   statMtimeMs(&st),
					parentDir: curDirIdx,
					dirIdx:    -1,
					skipTo:    int32(len(b.entries) + 1),
					depth:     childDepth,
					isDir:     false,
				})
			case unix.S_IFDIR:
				childRel := joinRel(curRel, name)
				oldChildDirIdx := int32(-1)
				if oldChildDirs != nil {
					if idx, ok := oldChildDirs[name]; ok {
						oldChildDirIdx = idx
					}
				}
				_, childDirty := dirtySet[childRel]
				_, childAnc := ancestorSet[childRel]
				// If an existing child subdirectory is neither dirty nor an ancestor of
				// another dirty path, and its (dev, ino, mtime, ctime) did not change,
				// reuse its entire subtree in RAM with zero syscalls.
				if oldChildDirIdx >= 0 && !childDirty && !childAnc && b.prev.dirs[oldChildDirIdx].complete && matchDirStat(&st, &b.prev.dirs[oldChildDirIdx]) {
					if !b.copySubtreeInRAM(curDirIdx, oldChildDirIdx) {
						complete = false
						b.dirs[curDirIdx].complete = false
						return ctx.Err()
					}
					continue
				}
				sub, actualSt, err := openDirVerified(fd, name, &st)
				if err != nil {
					if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
						continue
					}
					return err
				}
				// For a brand-new or changed directory inside a dirty dir, walk it fully
				// (reusing any unchanged deeper subdirs if oldChildDirIdx >= 0 and not dirty).
				if childDirty || childAnc {
					newEntryIdx := int32(len(b.entries))
					newDirIdx := int32(len(b.dirs))
					lowerName := toLowerReuse(name)
					mtimeNs, ctimeNs := statTimesNs(&actualSt)
					b.dirs[curDirIdx].hasSubdirs = true
					b.dirs = append(b.dirs, dirNode{
						parent:    curDirIdx,
						name:      name,
						lowerName: lowerName,
						relPath:   childRel,
						lowerPath: toLowerReuse(childRel),
						depth:     childDepth,
						dev:       uint64(actualSt.Dev),
						ino:       uint64(actualSt.Ino),
						mtimeNs:   mtimeNs,
						ctimeNs:   ctimeNs,
						entryIdx:  newEntryIdx,
						startIdx:  newEntryIdx + 1,
					})
					b.entries = append(b.entries, indexedEntry{
						name:      name,
						lowerName: lowerName,
						size:      actualSt.Size,
						mtimeMs:   statMtimeMs(&actualSt),
						parentDir: curDirIdx,
						dirIdx:    newDirIdx,
						depth:     childDepth,
						isDir:     true,
					})
					walkErr := b.rescanOpenedDirtyDir(ctx, sub, &actualSt, newDirIdx, oldChildDirIdx, dirtySet, ancestorSet)
					sub.Close()
					endEnt := int32(len(b.entries))
					b.dirs[newDirIdx].endIdx = endEnt
					b.dirs[newDirIdx].subDirEnd = int32(len(b.dirs))
					b.entries[newEntryIdx].skipTo = endEnt
					if walkErr != nil {
						return walkErr
					}
					if !b.dirs[newDirIdx].complete {
						complete = false
					}
					if b.hitMaxEntries() {
						complete = false
						b.dirs[curDirIdx].complete = false
						return ctx.Err()
					}
				} else {
					savedCanReuse := b.canReuse
					b.canReuse = false
					childComplete, walkErr := b.descendOpenedDir(ctx, sub, &actualSt, curDirIdx, name, childRel, childDepth, oldChildDirIdx)
					b.canReuse = savedCanReuse
					sub.Close()
					if walkErr != nil {
						return walkErr
					}
					if !childComplete {
						complete = false
					}
					if b.hitMaxEntries() {
						complete = false
						b.dirs[curDirIdx].complete = false
						return ctx.Err()
					}
				}
			}
		}
	}
}

func (b *snapshotBuilder) copySubtreeInRAM(newParentDirIdx, oldDirIdx int32) bool {
	if b.hitMaxEntries() {
		return false
	}
	oldDir := &b.prev.dirs[oldDirIdx]
	oldEnt := &b.prev.entries[oldDir.entryIdx]
	descCount := int(oldDir.endIdx - oldDir.startIdx)

	// Fast flat copy with exact index remapping when the entire subtree fits.
	if len(b.entries)+1+descCount <= b.maxEntries {
		newEntryIdx := int32(len(b.entries))
		newDirIdx := int32(len(b.dirs))
		newStartIdx := newEntryIdx + 1
		dirDelta := newDirIdx - oldDirIdx
		entryDelta := newStartIdx - oldDir.startIdx

		b.dirs[newParentDirIdx].hasSubdirs = true
		b.entries = append(b.entries, indexedEntry{
			name:      oldEnt.name,
			lowerName: oldEnt.lowerName,
			size:      oldEnt.size,
			mtimeMs:   oldEnt.mtimeMs,
			parentDir: newParentDirIdx,
			dirIdx:    newDirIdx,
			skipTo:    oldDir.endIdx + entryDelta,
			depth:     oldEnt.depth,
			isDir:     true,
		})

		copiedRoot := *oldDir
		copiedRoot.parent = newParentDirIdx
		copiedRoot.entryIdx = newEntryIdx
		copiedRoot.startIdx = newStartIdx
		copiedRoot.endIdx = oldDir.endIdx + entryDelta
		copiedRoot.subDirEnd = oldDir.subDirEnd + dirDelta
		b.dirs = append(b.dirs, copiedRoot)

		for k := oldDirIdx + 1; k < oldDir.subDirEnd; k++ {
			d := b.prev.dirs[k]
			d.parent += dirDelta
			d.entryIdx += entryDelta
			d.startIdx += entryDelta
			d.endIdx += entryDelta
			d.subDirEnd += dirDelta
			b.dirs = append(b.dirs, d)
		}

		for j := oldDir.startIdx; j < oldDir.endIdx; j++ {
			e := b.prev.entries[j]
			e.parentDir += dirDelta
			if e.dirIdx >= 0 {
				e.dirIdx += dirDelta
			}
			e.skipTo += entryDelta
			b.entries = append(b.entries, e)
		}
		return true
	}

	// Capped recursive copy when hitting maxEntries mid-subtree.
	newEntryIdx := int32(len(b.entries))
	newDirIdx := int32(len(b.dirs))
	b.dirs[newParentDirIdx].hasSubdirs = true
	b.dirs = append(b.dirs, dirNode{
		parent:    newParentDirIdx,
		name:      oldDir.name,
		lowerName: oldDir.lowerName,
		relPath:   oldDir.relPath,
		lowerPath: oldDir.lowerPath,
		depth:     oldDir.depth,
		dev:       oldDir.dev,
		ino:       oldDir.ino,
		mtimeNs:   oldDir.mtimeNs,
		ctimeNs:   oldDir.ctimeNs,
		entryIdx:  newEntryIdx,
		startIdx:  newEntryIdx + 1,
	})
	b.entries = append(b.entries, indexedEntry{
		name:      oldEnt.name,
		lowerName: oldEnt.lowerName,
		size:      oldEnt.size,
		mtimeMs:   oldEnt.mtimeMs,
		parentDir: newParentDirIdx,
		dirIdx:    newDirIdx,
		depth:     oldEnt.depth,
		isDir:     true,
	})
	complete := true
	for i := int(oldDir.startIdx); i < int(oldDir.endIdx); {
		if b.hitMaxEntries() {
			complete = false
			break
		}
		oe := b.prev.entries[i]
		if !oe.isDir {
			b.entries = append(b.entries, indexedEntry{
				name:      oe.name,
				lowerName: oe.lowerName,
				ext:       oe.ext,
				size:      oe.size,
				mtimeMs:   oe.mtimeMs,
				parentDir: newDirIdx,
				dirIdx:    -1,
				skipTo:    int32(len(b.entries) + 1),
				depth:     oe.depth,
				isDir:     false,
			})
			i++
			continue
		}
		oldChildDirIdx := oe.dirIdx
		i = int(oe.skipTo)
		if !b.copySubtreeInRAM(newDirIdx, oldChildDirIdx) {
			complete = false
			break
		}
	}
	endEnt := int32(len(b.entries))
	b.dirs[newDirIdx].endIdx = endEnt
	b.dirs[newDirIdx].subDirEnd = int32(len(b.dirs))
	b.dirs[newDirIdx].complete = complete
	b.entries[newEntryIdx].skipTo = endEnt
	return complete
}

func splitNonEmpty(rel string) []string {
	if rel == "" {
		return nil
	}
	return strings.Split(rel, "/")
}

// --- Binary Disk Persistence ---

func searchIndexCacheKey(rootPath string) string {
	sum := sha256.Sum256([]byte("search-idx-v1:" + filepath.Clean(rootPath)))
	return hex.EncodeToString(sum[:]) + ".idx"
}

func saveSnapshotToCache(snap *compactSnapshot) error {
	if snap == nil || snap.partial || os.Getenv("FILES_CACHE_DIR") == "" {
		return nil
	}
	key := searchIndexCacheKey(snap.rootPath)
	if !searchIndexCacheName.MatchString(key) {
		return nil
	}
	dir := openCacheSubdir("search", true)
	if dir == nil {
		return nil
	}
	defer dir.Close()

	tmp := ".tmp-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 64<<10)
	h := sha256.New()
	mw := io.MultiWriter(bw, h)

	writeErr := writeSnapshotBinary(mw, snap)
	if writeErr == nil {
		var sum [sha256.Size]byte
		h.Sum(sum[:0])
		_, writeErr = bw.Write(sum[:])
	}
	if writeErr == nil {
		writeErr = bw.Flush()
	}
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = dir.Remove(tmp)
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	if err := dir.Rename(tmp, key); err != nil {
		_ = dir.Remove(tmp)
		return err
	}
	return nil
}

func writeShortString(w io.Writer, s string, buf *[2]byte) error {
	if len(s) > 65535 {
		return errLimit
	}
	binary.LittleEndian.PutUint16(buf[:], uint16(len(s)))
	if _, err := w.Write(buf[:]); err != nil {
		return err
	}
	if len(s) > 0 {
		if _, err := io.WriteString(w, s); err != nil {
			return err
		}
	}
	return nil
}

func writeSnapshotBinary(w io.Writer, snap *compactSnapshot) error {
	var hdr [37]byte
	copy(hdr[0:8], indexDiskMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], indexDiskVersion)
	if snap.truncated {
		hdr[12] = 1
	}
	binary.LittleEndian.PutUint64(hdr[13:21], uint64(snap.builtAt.UnixNano()))
	binary.LittleEndian.PutUint64(hdr[21:29], uint64(snap.updatedAt.UnixNano()))
	binary.LittleEndian.PutUint32(hdr[29:33], uint32(len(snap.dirs)))
	binary.LittleEndian.PutUint32(hdr[33:37], uint32(len(snap.entries)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	var lenBuf [2]byte
	if err := writeShortString(w, snap.rootPath, &lenBuf); err != nil {
		return err
	}
	if err := writeShortString(w, snap.truncateReason, &lenBuf); err != nil {
		return err
	}

	var dbuf [55]byte
	for i := range snap.dirs {
		d := &snap.dirs[i]
		binary.LittleEndian.PutUint32(dbuf[0:4], uint32(d.parent))
		binary.LittleEndian.PutUint16(dbuf[4:6], uint16(d.depth))
		var flags byte
		if d.complete {
			flags |= 1
		}
		if d.hasSubdirs {
			flags |= 2
		}
		dbuf[6] = flags
		binary.LittleEndian.PutUint64(dbuf[7:15], d.dev)
		binary.LittleEndian.PutUint64(dbuf[15:23], d.ino)
		binary.LittleEndian.PutUint64(dbuf[23:31], uint64(d.mtimeNs))
		binary.LittleEndian.PutUint64(dbuf[31:39], uint64(d.ctimeNs))
		binary.LittleEndian.PutUint32(dbuf[39:43], uint32(d.entryIdx))
		binary.LittleEndian.PutUint32(dbuf[43:47], uint32(d.startIdx))
		binary.LittleEndian.PutUint32(dbuf[47:51], uint32(d.endIdx))
		binary.LittleEndian.PutUint32(dbuf[51:55], uint32(d.subDirEnd))
		if _, err := w.Write(dbuf[:]); err != nil {
			return err
		}
		if err := writeShortString(w, d.name, &lenBuf); err != nil {
			return err
		}
	}

	var ebuf [31]byte
	for i := range snap.entries {
		e := &snap.entries[i]
		binary.LittleEndian.PutUint64(ebuf[0:8], uint64(e.size))
		binary.LittleEndian.PutUint64(ebuf[8:16], uint64(e.mtimeMs))
		binary.LittleEndian.PutUint32(ebuf[16:20], uint32(e.parentDir))
		binary.LittleEndian.PutUint32(ebuf[20:24], uint32(e.dirIdx))
		binary.LittleEndian.PutUint32(ebuf[24:28], uint32(e.skipTo))
		binary.LittleEndian.PutUint16(ebuf[28:30], uint16(e.depth))
		if e.isDir {
			ebuf[30] = 1
		} else {
			ebuf[30] = 0
		}
		if _, err := w.Write(ebuf[:]); err != nil {
			return err
		}
		if err := writeShortString(w, e.name, &lenBuf); err != nil {
			return err
		}
	}
	return nil
}

func readShortString(r io.Reader, maxLen int, lenBuf *[2]byte) (string, error) {
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return "", err
	}
	n := int(binary.LittleEndian.Uint16(lenBuf[:]))
	if n > maxLen {
		return "", errors.New("string exceeds limit")
	}
	if n == 0 {
		return "", nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func loadSnapshotFromCache(rootPath string, expectedDev, expectedIno uint64, hasRootStat bool, maxEntries int) (*compactSnapshot, bool) {
	if os.Getenv("FILES_CACHE_DIR") == "" {
		return nil, false
	}
	key := searchIndexCacheKey(rootPath)
	if !searchIndexCacheName.MatchString(key) {
		return nil, false
	}
	dir := openCacheSubdir("search", false)
	if dir == nil {
		return nil, false
	}
	defer dir.Close()

	info, err := dir.Lstat(key)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 37+sha256.Size || info.Size() > maxIndexFileSize {
		return nil, false
	}
	f, err := dir.OpenFile(key, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, false
	}

	br := bufio.NewReaderSize(f, 64<<10)
	h := sha256.New()
	tr := io.TeeReader(br, h)

	snap, err := readSnapshotBinary(tr, filepath.Clean(rootPath), expectedDev, expectedIno, hasRootStat, maxEntries)
	if err != nil {
		return nil, false
	}
	var wantSum [sha256.Size]byte
	if _, err := io.ReadFull(br, wantSum[:]); err != nil {
		return nil, false
	}
	// Reject trailing garbage after checksum.
	var extra [1]byte
	if n, err := br.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return nil, false
	}
	var gotSum [sha256.Size]byte
	h.Sum(gotSum[:0])
	if gotSum != wantSum {
		return nil, false
	}
	return snap, true
}

func readSnapshotBinary(r io.Reader, expectedRootPath string, expectedDev, expectedIno uint64, hasRootStat bool, maxEntries int) (*compactSnapshot, error) {
	var hdr [37]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if string(hdr[0:8]) != indexDiskMagic {
		return nil, errors.New("bad magic")
	}
	if binary.LittleEndian.Uint32(hdr[8:12]) != indexDiskVersion {
		return nil, errors.New("unsupported version")
	}
	truncated := hdr[12]&1 != 0
	builtAtNs := int64(binary.LittleEndian.Uint64(hdr[13:21]))
	updatedAtNs := int64(binary.LittleEndian.Uint64(hdr[21:29]))
	dirCount := int(binary.LittleEndian.Uint32(hdr[29:33]))
	entryCount := int(binary.LittleEndian.Uint32(hdr[33:37]))

	maxCap := maxEntries
	if maxCap <= 0 {
		maxCap = defaultMaxIndexEntries
	}
	if dirCount < 1 || dirCount > maxCap+1 || entryCount < 0 || entryCount > maxCap {
		return nil, errors.New("invalid counts")
	}
	var lenBuf [2]byte
	storedRoot, err := readShortString(r, 4096, &lenBuf)
	if err != nil || filepath.Clean(storedRoot) != expectedRootPath {
		return nil, errors.New("root path mismatch")
	}
	truncateReason, err := readShortString(r, 1024, &lenBuf)
	if err != nil {
		return nil, err
	}

	dirs := make([]dirNode, dirCount)
	var dbuf [55]byte
	for i := 0; i < dirCount; i++ {
		if _, err := io.ReadFull(r, dbuf[:]); err != nil {
			return nil, err
		}
		name, err := readShortString(r, 255, &lenBuf)
		if err != nil {
			return nil, err
		}
		parent := int32(binary.LittleEndian.Uint32(dbuf[0:4]))
		depth := int16(binary.LittleEndian.Uint16(dbuf[4:6]))
		flags := dbuf[6]
		dev := binary.LittleEndian.Uint64(dbuf[7:15])
		ino := binary.LittleEndian.Uint64(dbuf[15:23])
		mtimeNs := int64(binary.LittleEndian.Uint64(dbuf[23:31]))
		ctimeNs := int64(binary.LittleEndian.Uint64(dbuf[31:39]))
		entryIdx := int32(binary.LittleEndian.Uint32(dbuf[39:43]))
		startIdx := int32(binary.LittleEndian.Uint32(dbuf[43:47]))
		endIdx := int32(binary.LittleEndian.Uint32(dbuf[47:51]))
		subDirEnd := int32(binary.LittleEndian.Uint32(dbuf[51:55]))

		if i == 0 {
			if parent != -1 || depth != 0 || entryIdx != -1 {
				return nil, errors.New("invalid root dir node")
			}
			if hasRootStat && (dev != expectedDev || ino != expectedIno) {
				return nil, errors.New("root dev/ino mismatch")
			}
		} else {
			if parent < 0 || int(parent) >= i || depth <= 0 || depth > 64 || !validSegment(name) {
				return nil, errors.New("invalid child dir node")
			}
			if entryIdx < 0 || int(entryIdx) >= entryCount {
				return nil, errors.New("invalid dir entryIdx")
			}
		}
		if startIdx < 0 || endIdx < startIdx || int(endIdx) > entryCount {
			return nil, errors.New("invalid dir entry range")
		}
		if subDirEnd <= int32(i) || int(subDirEnd) > dirCount {
			return nil, errors.New("invalid dir subDirEnd")
		}
		var relPath string
		if i > 0 {
			relPath = joinRel(dirs[parent].relPath, name)
		}
		dirs[i] = dirNode{
			parent:     parent,
			name:       name,
			lowerName:  toLowerReuse(name),
			relPath:    relPath,
			lowerPath:  toLowerReuse(relPath),
			depth:      depth,
			complete:   flags&1 != 0,
			hasSubdirs: flags&2 != 0,
			dev:        dev,
			ino:        ino,
			mtimeNs:    mtimeNs,
			ctimeNs:    ctimeNs,
			entryIdx:   entryIdx,
			startIdx:   startIdx,
			endIdx:     endIdx,
			subDirEnd:  subDirEnd,
		}
	}

	entries := make([]indexedEntry, entryCount)
	extPool := make(map[string]string, 64)
	var ebuf [31]byte
	for i := 0; i < entryCount; i++ {
		if _, err := io.ReadFull(r, ebuf[:]); err != nil {
			return nil, err
		}
		name, err := readShortString(r, 255, &lenBuf)
		if err != nil || !validSegment(name) {
			return nil, errors.New("invalid entry name")
		}
		size := int64(binary.LittleEndian.Uint64(ebuf[0:8]))
		mtimeMs := int64(binary.LittleEndian.Uint64(ebuf[8:16]))
		parentDir := int32(binary.LittleEndian.Uint32(ebuf[16:20]))
		dirIdx := int32(binary.LittleEndian.Uint32(ebuf[20:24]))
		skipTo := int32(binary.LittleEndian.Uint32(ebuf[24:28]))
		depth := int16(binary.LittleEndian.Uint16(ebuf[28:30]))
		isDir := ebuf[30] != 0

		if parentDir < 0 || int(parentDir) >= dirCount || depth <= 0 || depth > 64 {
			return nil, errors.New("invalid entry parent/depth")
		}
		if skipTo <= int32(i) || int(skipTo) > entryCount {
			return nil, errors.New("invalid entry skipTo")
		}
		if isDir {
			if dirIdx <= 0 || int(dirIdx) >= dirCount {
				return nil, errors.New("invalid dir entry dirIdx")
			}
		} else if dirIdx != -1 {
			return nil, errors.New("invalid file entry dirIdx")
		}

		lowerName := toLowerReuse(name)
		var ext string
		if !isDir {
			if dot := strings.LastIndexByte(lowerName, '.'); dot > 0 && dot < len(lowerName)-1 {
				raw := lowerName[dot+1:]
				if s, ok := extPool[raw]; ok {
					ext = s
				} else {
					cloned := strings.Clone(raw)
					extPool[cloned] = cloned
					ext = cloned
				}
			}
		}
		entries[i] = indexedEntry{
			name:      name,
			lowerName: lowerName,
			ext:       ext,
			size:      size,
			mtimeMs:   mtimeMs,
			parentDir: parentDir,
			dirIdx:    dirIdx,
			skipTo:    skipTo,
			depth:     depth,
			isDir:     isDir,
		}
	}

	snap := &compactSnapshot{
		rootPath:       expectedRootPath,
		dirs:           dirs,
		entries:        entries,
		builtAt:        time.Unix(0, builtAtNs),
		updatedAt:      time.Unix(0, updatedAtNs),
		truncated:      truncated,
		truncateReason: truncateReason,
		partial:        false,
	}
	snap.buildDirMap()
	return snap, nil
}

// --- Top-K Ranked Snapshot Search ---

type scoredEntryIdx struct {
	idx   int32
	score int
	depth int
	mtime int64
}

func betterScoredIdx(entries []indexedEntry, a, b scoredEntryIdx) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if a.depth != b.depth {
		return a.depth < b.depth
	}
	if a.mtime != b.mtime {
		return a.mtime > b.mtime
	}
	na, nb := entries[a.idx].name, entries[b.idx].name
	if len(na) != len(nb) {
		return len(na) < len(nb)
	}
	return na < nb
}

// topKHeap maintains the best K matches in a min-heap where heap[0] is the
// worst element currently kept.
type topKHeap struct {
	entries []indexedEntry
	items   []scoredEntryIdx
	limit   int
}

func (h *topKHeap) push(cand scoredEntryIdx) {
	if len(h.items) < h.limit {
		h.items = append(h.items, cand)
		h.siftUp(len(h.items) - 1)
		return
	}
	if h.limit == 0 || !betterScoredIdx(h.entries, cand, h.items[0]) {
		return
	}
	h.items[0] = cand
	h.siftDown(0)
}

func (h *topKHeap) siftUp(i int) {
	for i > 0 {
		p := (i - 1) / 2
		// Min-heap by quality: parent must be worse (not better) than child.
		if !betterScoredIdx(h.entries, h.items[p], h.items[i]) {
			break
		}
		h.items[p], h.items[i] = h.items[i], h.items[p]
		i = p
	}
}

func (h *topKHeap) siftDown(i int) {
	n := len(h.items)
	for {
		l := 2*i + 1
		if l >= n {
			break
		}
		worst := l
		if r := l + 1; r < n && betterScoredIdx(h.entries, h.items[worst], h.items[r]) {
			worst = r
		}
		if !betterScoredIdx(h.entries, h.items[i], h.items[worst]) {
			break
		}
		h.items[i], h.items[worst] = h.items[worst], h.items[i]
		i = worst
	}
}

func (h *topKHeap) sortedIndices() []scoredEntryIdx {
	slices.SortFunc(h.items, func(a, b scoredEntryIdx) int {
		if betterScoredIdx(h.entries, a, b) {
			return -1
		}
		if betterScoredIdx(h.entries, b, a) {
			return 1
		}
		return 0
	})
	return h.items
}

func stripLowerPrefix(fullLower, prefixLower string) string {
	if prefixLower == "" {
		return fullLower
	}
	if len(fullLower) <= len(prefixLower) {
		return ""
	}
	if strings.HasPrefix(fullLower, prefixLower) && fullLower[len(prefixLower)] == '/' {
		return fullLower[len(prefixLower)+1:]
	}
	return ""
}

// searchSnapshot queries a compactSnapshot in [startIdx, endIdx) with O(1)
// directory pruning, match-before-ACL on files, and top-K ranking without
// allocating []string paths for non-winning entries.
func searchSnapshot(
	ctx context.Context,
	snap *compactSnapshot,
	scopeDirIdx int32,
	rootPrefix []string,
	pq ParsedQuery,
	allow func([]string) bool,
	limit int,
	recordMatched map[int32]struct{},
) (hits []Hit, total int, err error) {
	if limit <= 0 {
		limit = maxHits
	}
	scopeDir := snap.dirs[scopeDirIdx]
	startIdx := int(scopeDir.startIdx)
	endIdx := int(scopeDir.endIdx)
	skipPrefix := len(rootPrefix)
	rootPrefixLower := toLowerReuse(strings.Join(rootPrefix, "/"))
	entries := snap.entries
	dirs := snap.dirs

	heap := topKHeap{
		entries: entries,
		items:   make([]scoredEntryIdx, 0, min(limit, 64)),
		limit:   limit,
	}

	for i := startIdx; i < endIdx; {
		if (i-startIdx)&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
		}
		e := entries[i]
		if e.isDir {
			if allow != nil {
				p := snap.entryPath(e, skipPrefix)
				if !allow(p) {
					i = int(e.skipTo)
					continue
				}
			}
			parentLower := stripLowerPrefix(dirs[e.parentDir].lowerPath, rootPrefixLower)
			relDepth := int(e.depth) - skipPrefix
			if score, ok := pq.MatchEntry(e.lowerName, parentLower, "", true, e.size, relDepth); ok {
				total++
				if recordMatched != nil {
					recordMatched[int32(i)] = struct{}{}
				}
				heap.push(scoredEntryIdx{
					idx:   int32(i),
					score: score,
					depth: relDepth,
					mtime: e.mtimeMs,
				})
			}
			i++
			continue
		}

		// Regular file: check query match FIRST before ever calling allow!
		parentLower := stripLowerPrefix(dirs[e.parentDir].lowerPath, rootPrefixLower)
		relDepth := int(e.depth) - skipPrefix
		if score, ok := pq.MatchEntry(e.lowerName, parentLower, e.ext, false, e.size, relDepth); ok {
			if allow != nil {
				p := snap.entryPath(e, skipPrefix)
				if !allow(p) {
					i++
					continue
				}
			}
			total++
			if recordMatched != nil {
				recordMatched[int32(i)] = struct{}{}
			}
			heap.push(scoredEntryIdx{
				idx:   int32(i),
				score: score,
				depth: relDepth,
				mtime: e.mtimeMs,
			})
		}
		i++
	}

	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}

	winners := heap.sortedIndices()
	hits = make([]Hit, len(winners))
	for i, w := range winners {
		e := entries[w.idx]
		hits[i] = Hit{
			Path:      snap.entryPath(e, skipPrefix),
			Name:      e.name,
			Directory: e.isDir,
			Size:      e.size,
			Modified:  e.mtimeMs,
		}
	}
	return hits, total, nil
}

// --- Background Persistent SearchIndex ---

// SearchIndex maintains a persistent, incrementally reconciled, in-memory
// directory tree index for a root directory.
type SearchIndex struct {
	root        *os.Root
	rootPath    string
	rootDev     uint64
	rootIno     uint64
	hasRootStat bool

	maxEntries      int
	refreshInterval time.Duration
	notifyDebounce  time.Duration
	now             func() time.Time

	snap atomic.Pointer[compactSnapshot]

	mu              sync.Mutex
	started         bool
	closed          bool
	indexing        bool
	fullRunning     bool
	ready           bool
	lastError       string
	updatedAt       int64 // unix ms
	dirtyDirs       map[string]struct{}
	dirtyAll        bool
	dirtySeq        uint64
	appliedSeq      uint64
	dirtyFirstAt    time.Time
	dirtyDeadline   time.Time
	flushNow        bool
	wantFullReindex bool
	notifyCh        chan struct{}
	wakeCh          chan struct{}
	stopCtx         context.Context
	stopCancel      context.CancelFunc
	wg              sync.WaitGroup

	// Internal counters used for testing & diagnostics.
	fullBuilds  atomic.Int64
	patchBuilds atomic.Int64
	reusedDirs  atomic.Int64
	scannedDirs atomic.Int64
}

// NewSearchIndex constructs a background persistent search index for root.
// Call Start() to load any persisted cache and launch background indexing.
func NewSearchIndex(root *os.Root) *SearchIndex {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	idx := &SearchIndex{
		root:            root,
		maxEntries:      configuredMaxIndexEntries(),
		refreshInterval: defaultRefreshInterval,
		notifyDebounce:  defaultNotifyDebounce,
		now:             time.Now,
		dirtyDirs:       make(map[string]struct{}),
		notifyCh:        make(chan struct{}),
		wakeCh:          make(chan struct{}, 1),
		stopCtx:         stopCtx,
		stopCancel:      stopCancel,
	}
	if root != nil {
		idx.rootPath = filepath.Clean(root.Name())
		if info, err := root.Stat("."); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				idx.rootDev = uint64(st.Dev)
				idx.rootIno = uint64(st.Ino)
				idx.hasRootStat = true
			}
		}
	}
	return idx
}

func (idx *SearchIndex) wake() {
	select {
	case idx.wakeCh <- struct{}{}:
	default:
	}
}

func (idx *SearchIndex) broadcastLocked() {
	if idx.notifyCh != nil {
		close(idx.notifyCh)
	}
	idx.notifyCh = make(chan struct{})
}

// Start loads any persisted binary snapshot from FILES_CACHE_DIR immediately so
// queries work right after restart, then runs background incremental indexing.
func (idx *SearchIndex) Start() {
	if idx == nil || idx.root == nil {
		return
	}
	idx.mu.Lock()
	if idx.started || idx.closed {
		idx.mu.Unlock()
		return
	}
	idx.started = true
	rootPath := idx.rootPath
	rootDev, rootIno, hasRootStat := idx.rootDev, idx.rootIno, idx.hasRootStat
	maxEntries := idx.maxEntries
	idx.mu.Unlock()

	loaded, ok := loadSnapshotFromCache(rootPath, rootDev, rootIno, hasRootStat, maxEntries)

	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return
	}
	if ok && loaded != nil {
		idx.snap.Store(loaded)
		idx.ready = true
		idx.updatedAt = loaded.updatedAt.UnixMilli()
	}
	idx.indexing = true
	idx.wantFullReindex = true
	idx.broadcastLocked()
	idx.wg.Add(1)
	go idx.loop()
	idx.mu.Unlock()
	idx.wake()
}

// Close stops background indexing and waits for all background work to finish.
func (idx *SearchIndex) Close() {
	if idx == nil {
		return
	}
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return
	}
	idx.closed = true
	idx.stopCancel()
	idx.broadcastLocked()
	idx.mu.Unlock()
	idx.wg.Wait()
}

// Status returns the current readiness and progress state of the index.
func (idx *SearchIndex) Status() IndexStatus {
	if idx == nil {
		return IndexStatus{}
	}
	snap := idx.snap.Load()
	idx.mu.Lock()
	st := IndexStatus{
		Ready:     idx.ready,
		Indexing:  idx.indexing,
		UpdatedAt: idx.updatedAt,
		LastError: idx.lastError,
	}
	idx.mu.Unlock()
	if snap != nil {
		st.Indexed = len(snap.entries)
		st.Truncated = snap.truncated
	}
	return st
}

// TriggerReindex schedules an incremental reconciliation immediately.
func (idx *SearchIndex) TriggerReindex() {
	if idx == nil || idx.root == nil {
		return
	}
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return
	}
	idx.wantFullReindex = true
	idx.indexing = true
	if !idx.started {
		idx.started = true
		idx.wg.Add(1)
		go idx.loop()
	}
	idx.mu.Unlock()
	idx.wake()
}

// Notify marks one or more root-relative directories as modified so the index
// runs a debounced targeted rescan (or flushes immediately if a Search touches
// those paths).
func (idx *SearchIndex) Notify(dirs ...[]string) {
	if idx == nil || idx.root == nil || len(dirs) == 0 {
		return
	}
	now := idx.now()
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return
	}
	changed := false
	for _, d := range dirs {
		if len(d) > 0 && !valid(d) {
			continue
		}
		key := strings.Join(d, "/")
		if !idx.dirtyAll {
			idx.dirtyDirs[key] = struct{}{}
			if len(idx.dirtyDirs) > maxDirtyDirsBeforeFull {
				clear(idx.dirtyDirs)
				idx.dirtyAll = true
			}
		}
		changed = true
	}
	if !changed {
		idx.mu.Unlock()
		return
	}
	idx.dirtySeq++
	if idx.dirtyFirstAt.IsZero() {
		idx.dirtyFirstAt = now
	}
	deadline := now.Add(idx.notifyDebounce)
	maxDeadline := idx.dirtyFirstAt.Add(maxNotifyDelay)
	if deadline.After(maxDeadline) {
		deadline = maxDeadline
	}
	idx.dirtyDeadline = deadline
	idx.mu.Unlock()
	idx.wake()
}

func (idx *SearchIndex) loop() {
	defer func() {
		idx.mu.Lock()
		idx.indexing = false
		idx.fullRunning = false
		idx.broadcastLocked()
		idx.mu.Unlock()
		idx.wg.Done()
	}()

	ticker := time.NewTicker(idx.refreshInterval)
	defer ticker.Stop()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	for {
		if idx.stopCtx.Err() != nil {
			return
		}

		// Inspect pending work.
		idx.mu.Lock()
		wantFull := idx.wantFullReindex
		dirtyAll := idx.dirtyAll
		hasDirty := dirtyAll || len(idx.dirtyDirs) > 0
		flushNow := idx.flushNow
		deadline := idx.dirtyDeadline
		prev := idx.snap.Load()

		if wantFull || (dirtyAll && (flushNow || !idx.now().Before(deadline))) || (hasDirty && prev == nil) {
			idx.wantFullReindex = false
			idx.dirtyAll = false
			clear(idx.dirtyDirs)
			idx.dirtyFirstAt = time.Time{}
			idx.dirtyDeadline = time.Time{}
			idx.flushNow = false
			claimedSeq := idx.dirtySeq
			idx.indexing = true
			idx.fullRunning = true
			idx.mu.Unlock()

			stopDebounce()
			idx.runFullBuild(claimedSeq)
			continue
		}

		if hasDirty && (flushNow || !idx.now().Before(deadline)) {
			dirs := make([]string, 0, len(idx.dirtyDirs))
			for k := range idx.dirtyDirs {
				dirs = append(dirs, k)
			}
			clear(idx.dirtyDirs)
			idx.dirtyFirstAt = time.Time{}
			idx.dirtyDeadline = time.Time{}
			idx.flushNow = false
			claimedSeq := idx.dirtySeq
			idx.indexing = true
			idx.mu.Unlock()

			stopDebounce()
			idx.runPatchBuild(dirs, claimedSeq)
			continue
		}

		// Nothing ready to run immediately; arm debounce timer if dirty dirs are waiting.
		var waitDur time.Duration
		if hasDirty {
			waitDur = deadline.Sub(idx.now())
			if waitDur < time.Millisecond {
				waitDur = time.Millisecond
			}
		}
		idx.mu.Unlock()

		if waitDur > 0 {
			stopDebounce()
			debounceTimer = time.NewTimer(waitDur)
			debounceCh = debounceTimer.C
		} else {
			stopDebounce()
		}

		select {
		case <-idx.stopCtx.Done():
			return
		case <-idx.wakeCh:
		case <-debounceCh:
		case <-ticker.C:
			idx.mu.Lock()
			idx.wantFullReindex = true
			idx.indexing = true
			idx.mu.Unlock()
		}
	}
}

func (idx *SearchIndex) runFullBuild(claimedSeq uint64) {
	prev := idx.snap.Load()
	var onPublish func(*compactSnapshot)
	if prev == nil || prev.partial {
		// Cold scan: publish progressive partial snapshots so searches return live results immediately.
		onPublish = func(partial *compactSnapshot) {
			idx.snap.Store(partial)
			idx.mu.Lock()
			idx.broadcastLocked()
			idx.mu.Unlock()
		}
	}

	rootFile, err := idx.root.Open(".")
	var newSnap *compactSnapshot
	var reused, scanned int64
	if err == nil {
		newSnap, reused, scanned, err = buildCompactSnapshot(
			idx.stopCtx,
			rootFile,
			idx.rootPath,
			nil,
			idx.maxEntries,
			idx.now,
			prev,
			true,
			onPublish,
		)
		rootFile.Close()
	}

	idx.reusedDirs.Add(reused)
	idx.scannedDirs.Add(scanned)

	idx.mu.Lock()
	idx.fullRunning = false
	if err == nil && newSnap != nil {
		idx.snap.Store(newSnap)
		idx.ready = true
		idx.lastError = ""
		idx.updatedAt = newSnap.updatedAt.UnixMilli()
		idx.fullBuilds.Add(1)
		if claimedSeq > idx.appliedSeq {
			idx.appliedSeq = claimedSeq
		}
	} else if err != nil && !errors.Is(err, context.Canceled) {
		idx.lastError = err.Error()
	}
	if !idx.wantFullReindex && !idx.dirtyAll && len(idx.dirtyDirs) == 0 {
		idx.indexing = false
	}
	idx.broadcastLocked()
	idx.mu.Unlock()

	if err == nil && newSnap != nil && idx.stopCtx.Err() == nil {
		_ = saveSnapshotToCache(newSnap)
	}
}

func (idx *SearchIndex) runPatchBuild(dirs []string, claimedSeq uint64) {
	prev := idx.snap.Load()
	if prev == nil || prev.partial {
		idx.runFullBuild(claimedSeq)
		return
	}

	newSnap, err := patchCompactSnapshot(idx.stopCtx, idx.root, prev, dirs, idx.maxEntries, idx.now)
	if err != nil && !errors.Is(err, context.Canceled) {
		// Fall back to full incremental build on unexpected patch error.
		idx.runFullBuild(claimedSeq)
		return
	}

	idx.mu.Lock()
	if err == nil && newSnap != nil {
		idx.snap.Store(newSnap)
		idx.ready = true
		idx.lastError = ""
		idx.updatedAt = newSnap.updatedAt.UnixMilli()
		idx.patchBuilds.Add(1)
		if claimedSeq > idx.appliedSeq {
			idx.appliedSeq = claimedSeq
		}
	}
	if !idx.wantFullReindex && !idx.dirtyAll && len(idx.dirtyDirs) == 0 {
		idx.indexing = false
	}
	idx.broadcastLocked()
	idx.mu.Unlock()

	if err == nil && newSnap != nil && idx.stopCtx.Err() == nil {
		_ = saveSnapshotToCache(newSnap)
	}
}

func pathsOverlap(a, b string) bool {
	if a == "" || b == "" || a == b {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (idx *SearchIndex) flushOverlappingDirty(ctx context.Context, fullScopeKey string) {
	idx.mu.Lock()
	if idx.closed || idx.fullRunning || idx.dirtyAll || idx.dirtySeq <= idx.appliedSeq || len(idx.dirtyDirs) == 0 || len(idx.dirtyDirs) > maxInlineFlushDirtyDirs {
		idx.mu.Unlock()
		return
	}
	overlaps := false
	for d := range idx.dirtyDirs {
		if pathsOverlap(d, fullScopeKey) {
			overlaps = true
			break
		}
	}
	if !overlaps {
		idx.mu.Unlock()
		return
	}
	targetSeq := idx.dirtySeq
	idx.flushNow = true
	ch := idx.notifyCh
	idx.mu.Unlock()
	idx.wake()

	timer := time.NewTimer(inlineFlushTimeout)
	defer timer.Stop()

	for {
		select {
		case <-ch:
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		}
		idx.mu.Lock()
		if idx.appliedSeq >= targetSeq || idx.closed || idx.fullRunning {
			idx.mu.Unlock()
			return
		}
		ch = idx.notifyCh
		idx.mu.Unlock()
	}
}

func (idx *SearchIndex) waitForInitialSnapshot(ctx context.Context, onProgress func(SearchProgress)) (*compactSnapshot, error) {
	if snap := idx.snap.Load(); snap != nil {
		return snap, nil
	}
	// Ensure a background build is running if Start() wasn't called yet.
	idx.mu.Lock()
	if !idx.started && !idx.closed && idx.root != nil {
		idx.started = true
		idx.indexing = true
		idx.wantFullReindex = true
		idx.wg.Add(1)
		go idx.loop()
		idx.mu.Unlock()
		idx.wake()
	} else {
		idx.mu.Unlock()
	}

	if onProgress != nil {
		onProgress(SearchProgress{Indexing: true, Indexed: 0, Scanned: 0})
	}

	for {
		idx.mu.Lock()
		if snap := idx.snap.Load(); snap != nil {
			idx.mu.Unlock()
			return snap, nil
		}
		if idx.closed || !idx.indexing {
			idx.mu.Unlock()
			return nil, nil
		}
		ch := idx.notifyCh
		idx.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Search executes a filename or filename+content search against the persistent
// background index, honoring RootPrefix isolation, Dir scoping, Allow ACLs,
// ranking, graceful truncation, and optional streaming callbacks.
func (idx *SearchIndex) Search(ctx context.Context, scopedRoot *os.Root, opts SearchOptions) (SearchResult, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	pq, err := ParseQuery(opts.Query)
	if err != nil {
		return SearchResult{}, err
	}
	if !valid(opts.Dir) || (len(opts.RootPrefix) > 0 && !valid(opts.RootPrefix)) {
		return SearchResult{}, errUnsafe
	}
	if len(opts.RootPrefix)+len(opts.Dir) > 64 {
		return SearchResult{}, errUnsafe
	}
	if opts.Allow != nil {
		for i := 0; i <= len(opts.Dir); i++ {
			if !opts.Allow(opts.Dir[:i]) {
				return SearchResult{}, os.ErrPermission
			}
		}
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = maxHits
	}

	if idx == nil || idx.root == nil {
		if scopedRoot == nil {
			return SearchResult{}, errUnsafe
		}
		return SearchDetailed(ctx, scopedRoot, opts)
	}

	fullScope := make([]string, 0, len(opts.RootPrefix)+len(opts.Dir))
	fullScope = append(fullScope, opts.RootPrefix...)
	fullScope = append(fullScope, opts.Dir...)
	fullScopeKey := strings.Join(fullScope, "/")

	// If targeted Notify dirties overlap our scope, flush immediately (<10ms)
	// so recently created/renamed/deleted files appear right away.
	idx.flushOverlappingDirty(ctx, fullScopeKey)
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}

	snap, err := idx.waitForInitialSnapshot(ctx, opts.OnProgress)
	if err != nil {
		return SearchResult{}, err
	}
	if snap == nil {
		if scopedRoot != nil {
			fallbackOpts := opts
			fallbackOpts.RootPrefix = nil
			return SearchDetailed(ctx, scopedRoot, fallbackOpts)
		}
		return SearchResult{Hits: []Hit{}, ElapsedMs: time.Since(start).Milliseconds()}, nil
	}

	// Verify scopedRoot and opts.Dir identity against the snapshot so deleted,
	// symlinked, or distinct-root scopes never serve stale or cross-root data.
	verifyRoot := scopedRoot
	verifyParts := opts.Dir
	if verifyRoot == nil {
		verifyRoot = idx.root
		verifyParts = fullScope
	}
	var scopeDev, scopeIno uint64
	var scopeMtimeNs, scopeCtimeNs int64
	hasScopeStat := false
	if verifyRoot != nil {
		sf, openErr := open(ctx, verifyRoot, verifyParts)
		if openErr != nil {
			return SearchResult{}, openErr
		}
		var st unix.Stat_t
		statErr := unix.Fstat(int(sf.Fd()), &st)
		sf.Close()
		if statErr != nil {
			return SearchResult{}, statErr
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return SearchResult{Hits: []Hit{}, ElapsedMs: time.Since(start).Milliseconds()}, nil
		}
		scopeDev = uint64(st.Dev)
		scopeIno = uint64(st.Ino)
		scopeMtimeNs, scopeCtimeNs = statTimesNs(&st)
		hasScopeStat = true
	}

	scopeDirIdx, foundScope := snap.dirMap[fullScopeKey]
	if foundScope && hasScopeStat {
		sd := snap.dirs[scopeDirIdx]
		if sd.dev != scopeDev || sd.ino != scopeIno {
			foundScope = false
		} else if !snap.partial && (sd.mtimeNs != scopeMtimeNs || sd.ctimeNs != scopeCtimeNs ||
			(sd.startIdx == sd.endIdx && idx.now().Sub(snap.updatedAt) <= minIncrementalReuseAge)) {
			// Detect external writes (SSH/SMB/Syncthing or direct fs writes) to
			// the searched scope directory using the Fstat we already performed,
			// patching only that directory while reusing unchanged subtrees in RAM.
			idx.Notify(fullScope)
			idx.flushOverlappingDirty(ctx, fullScopeKey)
			if err := ctx.Err(); err != nil {
				return SearchResult{}, err
			}
			if refreshed := idx.snap.Load(); refreshed != nil {
				snap = refreshed
				scopeDirIdx, foundScope = snap.dirMap[fullScopeKey]
				if foundScope {
					sd = snap.dirs[scopeDirIdx]
					if sd.dev != scopeDev || sd.ino != scopeIno {
						foundScope = false
					}
				}
			}
		}
	}

	isIndexing := idx.Status().Indexing || snap.partial

	if !foundScope {
		if snap.partial {
			// Cold scan hasn't reached this subdirectory yet; avoid starting a
			// competing HDD walk and report live indexing state.
			if opts.OnProgress != nil {
				opts.OnProgress(SearchProgress{Indexing: true, Indexed: len(snap.entries), Scanned: 0})
			}
			return SearchResult{
				Hits:      []Hit{},
				Indexing:  true,
				Indexed:   len(snap.entries),
				ElapsedMs: time.Since(start).Milliseconds(),
			}, nil
		}
		// Directory exists on disk but isn't in complete snapshot (or belongs to a
		// different root): trigger Notify if same root and fall back directly.
		if scopedRoot != nil {
			if len(fullScope) > 0 {
				idx.Notify(fullScope)
			}
			fallbackOpts := opts
			fallbackOpts.RootPrefix = nil
			return SearchDetailed(ctx, scopedRoot, fallbackOpts)
		}
		return SearchResult{Hits: []Hit{}, Indexed: len(snap.entries), Indexing: isIndexing, ElapsedMs: time.Since(start).Milliseconds()}, nil
	}

	openRoot := scopedRoot
	openStripPrefix := len(opts.RootPrefix)
	if openRoot == nil {
		openRoot = idx.root
		openStripPrefix = 0
	}

	return executeIndexedSearch(ctx, openRoot, openStripPrefix, snap, scopeDirIdx, opts, pq, limit, isIndexing, start)
}
