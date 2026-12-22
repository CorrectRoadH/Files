package formats

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"container/list"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type ComicPage struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
}

type ComicInfo struct {
	Format string      `json:"format"`
	Total  int         `json:"total"`
	Pages  []ComicPage `json:"pages"`
}

const (
	maxComicPages      = 5000
	maxComicPageBytes  = 32 << 20 // 32 MiB
	maxComicScanItems  = 50000
	maxRarListBytes    = 16 << 20 // 16 MiB
	comicCacheCapacity = 16
)

var (
	errUnsupportedComic = errors.New("unsupported or invalid comic archive")
	errComicNoPages     = errors.New("comic archive contains no supported image pages")
	errCBRToolMissing   = errors.New("7zz or 7z is required to read CBR archives")
)

var comicImageExts = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".gif":  true,
	".bmp":  true,
	".avif": true,
}

type comicEntry struct {
	name          string // normalized forward-slash display path
	rawName       string // original archive path
	size          int64
	dataOffset    int64  // direct payload byte offset (TAR data or ZIP compressed data)
	dataSize      int64  // uncompressed payload byte length
	compSize      int64  // ZIP compressed byte length
	zipMethod     uint16 // ZIP compression method
	zipCRC32      uint32 // ZIP entry CRC-32
	hasDataOffset bool   // true when O(1) offset read is populated
	tarIndex      int    // sequential entry index in tar stream
}

type comicCacheKey struct {
	devMajor  uint32
	devMinor  uint32
	ino       uint64
	size      uint64
	mtimeSec  int64
	mtimeNsec uint32
	ctimeSec  int64
	ctimeNsec uint32
	ext       string
}

type comicCacheItem struct {
	key     comicCacheKey
	format  string
	entries []comicEntry
}

type comicIndexLRU struct {
	mu     sync.Mutex
	cap    int
	ll     *list.List
	items  map[comicCacheKey]*list.Element
	hits   uint64
	misses uint64
}

func newComicIndexLRU(capacity int) *comicIndexLRU {
	return &comicIndexLRU{
		cap:   capacity,
		ll:    list.New(),
		items: make(map[comicCacheKey]*list.Element, capacity),
	}
}

func (c *comicIndexLRU) get(key comicCacheKey) (string, []comicEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		c.hits++
		it := el.Value.(*comicCacheItem)
		return it.format, it.entries, true
	}
	c.misses++
	return "", nil, false
}

func (c *comicIndexLRU) put(key comicCacheKey, format string, entries []comicEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		it := el.Value.(*comicCacheItem)
		it.format = format
		it.entries = entries
		return
	}
	it := &comicCacheItem{key: key, format: format, entries: entries}
	el := c.ll.PushFront(it)
	c.items[key] = el
	if c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		if oldest != nil {
			c.ll.Remove(oldest)
			delete(c.items, oldest.Value.(*comicCacheItem).key)
		}
	}
}

func (c *comicIndexLRU) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	clear(c.items)
	c.hits = 0
	c.misses = 0
}

func (c *comicIndexLRU) stats() (hits, misses uint64, length int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, c.ll.Len()
}

var comicCache = newComicIndexLRU(comicCacheCapacity)

func comicFileCacheKey(file *os.File, name string) (comicCacheKey, bool) {
	if file == nil {
		return comicCacheKey{}, false
	}
	var st unix.Statx_t
	err := unix.Statx(int(file.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &st)
	runtime.KeepAlive(file)
	if err != nil {
		return comicCacheKey{}, false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return comicCacheKey{}, false
	}
	return comicCacheKey{
		devMajor:  st.Dev_major,
		devMinor:  st.Dev_minor,
		ino:       st.Ino,
		size:      st.Size,
		mtimeSec:  st.Mtime.Sec,
		mtimeNsec: st.Mtime.Nsec,
		ctimeSec:  st.Ctime.Sec,
		ctimeNsec: st.Ctime.Nsec,
		ext:       strings.ToLower(filepath.Ext(name)),
	}, true
}

func detectComicFormat(file *os.File, name string) (string, error) {
	if file == nil {
		return "", errUnsupportedComic
	}
	var hdr [512]byte
	n, _ := file.ReadAt(hdr[:], 0)
	b := hdr[:n]

	// Check container magic signatures first (handles misnamed .cbr/.cbz archives).
	if len(b) >= 4 && b[0] == 'P' && b[1] == 'K' && (b[2] == 0x03 || b[2] == 0x05 || b[2] == 0x07) {
		return "CBZ", nil
	}
	if len(b) >= 7 && bytes.Equal(b[:7], []byte{'R', 'a', 'r', '!', 0x1a, 0x07, 0x00}) {
		return "CBR", nil
	}
	if len(b) >= 8 && bytes.Equal(b[:8], []byte{'R', 'a', 'r', '!', 0x1a, 0x07, 0x01, 0x00}) {
		return "CBR", nil
	}
	if len(b) >= 263 && (bytes.Equal(b[257:263], []byte("ustar\x00")) || bytes.Equal(b[257:263], []byte("ustar "))) {
		return "CBT", nil
	}

	switch strings.ToLower(filepath.Ext(name)) {
	case ".cbz":
		return "CBZ", nil
	case ".cbr":
		return "CBR", nil
	case ".cbt":
		return "CBT", nil
	default:
		return "", errUnsupportedComic
	}
}

func normalizeComicEntryPath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", false
	}
	p := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasSuffix(p, "/") {
		return "", false
	}
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return "", false
	}

	parts := strings.Split(p, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", false
		}
		if strings.EqualFold(seg, "__MACOSX") || strings.HasPrefix(seg, ".") {
			return "", false
		}
		cleanParts = append(cleanParts, seg)
	}
	if len(cleanParts) == 0 {
		return "", false
	}

	cleaned := strings.Join(cleanParts, "/")
	ext := strings.ToLower(path.Ext(cleaned))
	if !comicImageExts[ext] {
		return "", false
	}
	return cleaned, true
}

// compareNaturalPath compares two slash-separated paths folder-aware and naturally
// (case-insensitive, with numeric runs compared by numeric value so page2 < page10).
func compareNaturalPath(a, b string) int {
	pa := strings.Split(a, "/")
	pb := strings.Split(b, "/")
	n := min(len(pa), len(pb))
	for i := 0; i < n; i++ {
		if c := compareNaturalString(pa[i], pb[i]); c != 0 {
			return c
		}
	}
	if len(pa) != len(pb) {
		if len(pa) < len(pb) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func compareNaturalString(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		da := isASCIIDigit(a[ia])
		db := isASCIIDigit(b[ib])
		if da && db {
			ja := ia
			for ja < len(a) && isASCIIDigit(a[ja]) {
				ja++
			}
			jb := ib
			for jb < len(b) && isASCIIDigit(b[jb]) {
				jb++
			}
			na := strings.TrimLeft(a[ia:ja], "0")
			nb := strings.TrimLeft(b[ib:jb], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			if (ja - ia) != (jb - ib) {
				if (ja - ia) < (jb - ib) {
					return -1
				}
				return 1
			}
			ia, ib = ja, jb
			continue
		}

		ca := asciiLower(a[ia])
		cb := asciiLower(b[ib])
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if ia < len(a) {
		return 1
	}
	if ib < len(b) {
		return -1
	}
	return strings.Compare(a, b)
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func sortAndCapComicEntries(entries []comicEntry) []comicEntry {
	sort.Slice(entries, func(i, j int) bool {
		c := compareNaturalPath(entries[i].name, entries[j].name)
		if c != 0 {
			return c < 0
		}
		return entries[i].rawName < entries[j].rawName
	})
	if len(entries) > maxComicPages {
		entries = entries[:maxComicPages]
	}
	return entries
}

func inspectZipComic(ctx context.Context, file *os.File) ([]comicEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() <= 0 {
		return nil, errUnsupportedComic
	}
	zr, err := zip.NewReader(file, st.Size())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
	}

	type zipCandidate struct {
		entry comicEntry
		zf    *zip.File
	}
	cands := make([]zipCandidate, 0, min(len(zr.File), maxComicPages))
	for i, f := range zr.File {
		if i >= maxComicScanItems {
			break
		}
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 == 0 || f.UncompressedSize64 > maxComicPageBytes {
			continue
		}
		clean, ok := normalizeComicEntryPath(f.Name)
		if !ok {
			continue
		}
		cands = append(cands, zipCandidate{
			entry: comicEntry{
				name:     clean,
				rawName:  f.Name,
				size:     int64(f.UncompressedSize64),
				dataSize: int64(f.UncompressedSize64),
			},
			zf: f,
		})
	}
	sort.Slice(cands, func(i, j int) bool {
		c := compareNaturalPath(cands[i].entry.name, cands[j].entry.name)
		if c != 0 {
			return c < 0
		}
		return cands[i].entry.rawName < cands[j].entry.rawName
	})
	if len(cands) > maxComicPages {
		cands = cands[:maxComicPages]
	}

	entries := make([]comicEntry, len(cands))
	fileSize := st.Size()
	for i, cand := range cands {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		e := cand.entry
		zf := cand.zf
		if zf.Flags&1 == 0 && (zf.Method == zip.Store || zf.Method == zip.Deflate) && zf.CompressedSize64 <= uint64(fileSize) {
			if off, offErr := zf.DataOffset(); offErr == nil && off >= 0 && off+int64(zf.CompressedSize64) <= fileSize {
				e.dataOffset = off
				e.compSize = int64(zf.CompressedSize64)
				e.zipMethod = zf.Method
				e.zipCRC32 = zf.CRC32
				e.hasDataOffset = true
			}
		}
		entries[i] = e
	}
	return entries, nil
}

func readZipComicEntry(ctx context.Context, file *os.File, entry comicEntry) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if entry.hasDataOffset {
		if entry.dataSize <= 0 || entry.dataSize > maxComicPageBytes {
			return nil, errImageTooLarge
		}
		sr := io.NewSectionReader(file, entry.dataOffset, entry.compSize)
		switch entry.zipMethod {
		case zip.Store:
			if entry.compSize != entry.dataSize {
				return nil, errUnsupportedComic
			}
			raw := make([]byte, entry.dataSize)
			if _, err := io.ReadFull(sr, raw); err != nil {
				return nil, err
			}
			if crc32.ChecksumIEEE(raw) != entry.zipCRC32 {
				return nil, zip.ErrChecksum
			}
			return raw, nil
		case zip.Deflate:
			rc := flate.NewReader(sr)
			raw, err := io.ReadAll(io.LimitReader(rc, maxComicPageBytes+1))
			closeErr := rc.Close()
			if err != nil {
				return nil, err
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if int64(len(raw)) > maxComicPageBytes {
				return nil, errImageTooLarge
			}
			if crc32.ChecksumIEEE(raw) != entry.zipCRC32 {
				return nil, zip.ErrChecksum
			}
			return raw, nil
		}
	}

	// Fallback for non-Store/Deflate methods or unavailable local header offset.
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(file, st.Size())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
	}
	for _, f := range zr.File {
		if f.Name == entry.rawName {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			raw, err := io.ReadAll(io.LimitReader(rc, maxComicPageBytes+1))
			rc.Close()
			if err != nil {
				return nil, err
			}
			if int64(len(raw)) > maxComicPageBytes {
				return nil, errImageTooLarge
			}
			return raw, nil
		}
	}
	return nil, errUnsupportedComic
}

func inspectTarComic(ctx context.Context, file *os.File) ([]comicEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() <= 0 {
		return nil, errUnsupportedComic
	}
	sr := io.NewSectionReader(file, 0, st.Size())
	tr := tar.NewReader(sr)

	var entries []comicEntry
	for idx := 0; idx < maxComicScanItems; idx++ {
		if idx%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > maxComicPageBytes {
			continue
		}
		clean, ok := normalizeComicEntryPath(hdr.Name)
		if !ok {
			continue
		}
		dataOff, err := sr.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
		}
		if dataOff < 0 || dataOff+hdr.Size > st.Size() {
			return nil, errUnsupportedComic
		}
		entries = append(entries, comicEntry{
			name:          clean,
			rawName:       hdr.Name,
			size:          hdr.Size,
			dataOffset:    dataOff,
			dataSize:      hdr.Size,
			hasDataOffset: true,
			tarIndex:      idx,
		})
	}
	return sortAndCapComicEntries(entries), nil
}

func readTarComicEntry(ctx context.Context, file *os.File, entry comicEntry) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if entry.dataSize <= 0 || entry.dataSize > maxComicPageBytes {
		return nil, errImageTooLarge
	}
	if !entry.hasDataOffset || entry.dataOffset < 0 {
		return nil, errUnsupportedComic
	}
	raw := make([]byte, entry.dataSize)
	sr := io.NewSectionReader(file, entry.dataOffset, entry.dataSize)
	if _, err := io.ReadFull(sr, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

var find7zBinary = func() (string, error) {
	if p, err := exec.LookPath("7zz"); err == nil {
		return p, nil
	}
	if p, err := exec.LookPath("7z"); err == nil {
		return p, nil
	}
	return "", errCBRToolMissing
}

func openFDForChild(file *os.File) (*os.File, error) {
	dup, err := os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(file.Fd()), 10))
	runtime.KeepAlive(file)
	if err != nil {
		return nil, err
	}
	return dup, nil
}

func inspectRarComic(ctx context.Context, file *os.File) ([]comicEntry, error) {
	tool, err := find7zBinary()
	if err != nil {
		return nil, err
	}
	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	select {
	case externalToolSlots <- struct{}{}:
		defer func() { <-externalToolSlots }()
	case <-subCtx.Done():
		return nil, subCtx.Err()
	}

	dup, err := openFDForChild(file)
	if err != nil {
		return nil, err
	}
	defer dup.Close()

	cmd := exec.CommandContext(subCtx, tool, "l", "-slt", "-ba", "--", "/proc/self/fd/3")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{dup}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
	}

	var (
		entries      []comicEntry
		curPath      string
		curSize      int64
		isFolder     bool
		hasPath      bool
		scanned      int
		stoppedEarly bool
	)
	flush := func() {
		if !hasPath {
			return
		}
		scanned++
		if !isFolder && curSize > 0 && curSize <= maxComicPageBytes {
			if clean, ok := normalizeComicEntryPath(curPath); ok {
				entries = append(entries, comicEntry{
					name:     clean,
					rawName:  curPath,
					size:     curSize,
					dataSize: curSize,
				})
			}
		}
		curPath = ""
		curSize = 0
		isFolder = false
		hasPath = false
	}

	lr := &io.LimitedReader{R: stdout, N: maxRarListBytes + 1}
	scanner := bufio.NewScanner(lr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if scanned >= maxComicScanItems {
			stoppedEarly = true
			break
		}
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "Path = ") {
			if hasPath {
				flush()
				if scanned >= maxComicScanItems {
					stoppedEarly = true
					break
				}
			}
			curPath = strings.TrimPrefix(line, "Path = ")
			hasPath = true
		} else if strings.HasPrefix(line, "Size = ") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "Size = "))
			if sz, err := strconv.ParseInt(v, 10, 64); err == nil {
				curSize = sz
			}
		} else if strings.HasPrefix(line, "Folder = ") {
			isFolder = strings.TrimSpace(strings.TrimPrefix(line, "Folder = ")) == "+"
		} else if strings.HasPrefix(line, "Attributes = ") {
			attr := strings.TrimSpace(strings.TrimPrefix(line, "Attributes = "))
			if strings.HasPrefix(attr, "D") {
				isFolder = true
			}
		}
	}
	scanErr := scanner.Err()
	overflow := lr.N == 0
	if stoppedEarly || overflow || scanErr != nil {
		_ = stdout.Close()
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if overflow {
		return nil, errUnsupportedComic
	}
	if !stoppedEarly {
		if waitErr != nil {
			return nil, fmt.Errorf("%w: %v", errUnsupportedComic, waitErr)
		}
		if scanErr != nil {
			return nil, fmt.Errorf("%w: %v", errUnsupportedComic, scanErr)
		}
		flush()
	}

	return sortAndCapComicEntries(entries), nil
}

func readRarComicEntry(ctx context.Context, file *os.File, rawName string) ([]byte, error) {
	tool, err := find7zBinary()
	if err != nil {
		return nil, err
	}
	if rawName == "" || strings.ContainsRune(rawName, '\x00') {
		return nil, errUnsupportedComic
	}

	subCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	select {
	case externalToolSlots <- struct{}{}:
		defer func() { <-externalToolSlots }()
	case <-subCtx.Done():
		return nil, subCtx.Err()
	}

	dup, err := openFDForChild(file)
	if err != nil {
		return nil, err
	}
	defer dup.Close()

	// Use -i!<member> to prevent 7zz from interpreting leading '@' as a listfile.
	cmd := exec.CommandContext(subCtx, tool, "e", "-so", "-bd", "-i!"+rawName, "--", "/proc/self/fd/3")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	cmd.ExtraFiles = []*os.File{dup}
	out := &limitedBuffer{limit: maxComicPageBytes, cancel: cancel}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if out.overflow {
			return nil, errImageTooLarge
		}
		return nil, fmt.Errorf("%w: %v", errUnsupportedComic, err)
	}
	if out.buf.Len() == 0 {
		return nil, errUnsupportedComic
	}
	return out.buf.Bytes(), nil
}

func inspectComicEntries(ctx context.Context, file *os.File, name string) (string, []comicEntry, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	key, cacheable := comicFileCacheKey(file, name)
	if cacheable {
		if format, entries, ok := comicCache.get(key); ok {
			return format, entries, nil
		}
	}
	format, err := detectComicFormat(file, name)
	if err != nil {
		return "", nil, err
	}
	var entries []comicEntry
	switch format {
	case "CBZ":
		entries, err = inspectZipComic(ctx, file)
	case "CBT":
		entries, err = inspectTarComic(ctx, file)
	case "CBR":
		entries, err = inspectRarComic(ctx, file)
	default:
		return "", nil, errUnsupportedComic
	}
	if err != nil {
		return "", nil, err
	}
	if cacheable {
		comicCache.put(key, format, entries)
	}
	return format, entries, nil
}

// InspectComic inspects a .cbz, .cbr, or .cbt comic archive and returns its
// naturally sorted page listing.
func InspectComic(ctx context.Context, file *os.File, name string) (ComicInfo, error) {
	format, entries, err := inspectComicEntries(ctx, file, name)
	if err != nil {
		return ComicInfo{}, err
	}
	pages := make([]ComicPage, len(entries))
	for i, e := range entries {
		pages[i] = ComicPage{
			Index: i,
			Name:  e.name,
			Size:  e.size,
		}
	}
	return ComicInfo{
		Format: format,
		Total:  len(pages),
		Pages:  pages,
	}, nil
}

// ReadComicPage extracts a single page by 0-based index from a .cbz, .cbr, or .cbt
// archive and normalizes it to maxDim as a data URL.
func ReadComicPage(ctx context.Context, file *os.File, name string, index int, maxDim int) (RenderedImage, error) {
	format, entries, err := inspectComicEntries(ctx, file, name)
	if err != nil {
		return RenderedImage{}, err
	}
	if len(entries) == 0 {
		return RenderedImage{}, errComicNoPages
	}
	if index < 0 || index >= len(entries) {
		return RenderedImage{}, fmt.Errorf("comic page index %d out of range [0, %d)", index, len(entries))
	}

	entry := entries[index]
	var raw []byte
	switch format {
	case "CBZ":
		raw, err = readZipComicEntry(ctx, file, entry)
		if err != nil {
			return RenderedImage{}, err
		}
	case "CBT":
		raw, err = readTarComicEntry(ctx, file, entry)
		if err != nil {
			return RenderedImage{}, err
		}
	case "CBR":
		raw, err = readRarComicEntry(ctx, file, entry.rawName)
		if err != nil {
			return RenderedImage{}, err
		}
	default:
		return RenderedImage{}, errUnsupportedComic
	}

	mimeType, dataURL, w, h, err := normalizeImageBytesCtx(ctx, raw, maxDim)
	if err != nil {
		return RenderedImage{}, err
	}
	return RenderedImage{
		Name:    entry.name,
		Index:   index,
		Total:   len(entries),
		Width:   w,
		Height:  h,
		Mime:    mimeType,
		DataURL: dataURL,
	}, nil
}
