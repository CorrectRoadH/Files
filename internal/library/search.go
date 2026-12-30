package library

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type Hit struct {
	Path      []string `json:"path"`
	Name      string   `json:"name"`
	Directory bool     `json:"directory"`
	Size      int64    `json:"size"`
	Modified  int64    `json:"modified,omitempty"`
	Snippet   string   `json:"snippet,omitempty"`
}

type SearchOptions struct {
	RootPrefix []string
	Dir        []string
	Query      string
	Content    bool
	Allow      func([]string) bool
	Limit      int
	OnProgress func(SearchProgress)
	OnHits     func(hits []Hit, replace bool)
}

type SearchProgress struct {
	Indexing bool `json:"indexing"`
	Indexed  int  `json:"indexed"`
	Scanned  int  `json:"scanned"`
}

type SearchResult struct {
	Hits           []Hit  `json:"hits"`
	Total          int    `json:"total"`
	Truncated      bool   `json:"truncated"`
	TruncateReason string `json:"truncateReason,omitempty"`
	Indexing       bool   `json:"indexing"`
	Indexed        int    `json:"indexed"`
	Scanned        int    `json:"scanned"`
	ElapsedMs      int64  `json:"elapsedMs"`
}

type IndexStatus struct {
	Ready     bool   `json:"ready"`
	Indexing  bool   `json:"indexing"`
	Indexed   int    `json:"indexed"`
	Truncated bool   `json:"truncated"`
	UpdatedAt int64  `json:"updatedAt"`
	LastError string `json:"lastError,omitempty"`
}

const (
	maxHits            = 500
	maxText            = 4 << 20
	maxDocument        = 32 << 20
	contentReadBudget  = 256 << 20
	maxPDFSubprocesses = 64
	binarySniffBytes   = 4096
)

func Search(ctx context.Context, root *os.Root, dir []string, q string, content bool, allow func([]string) bool) ([]Hit, error) {
	res, err := SearchDetailed(ctx, root, SearchOptions{
		Dir:     dir,
		Query:   q,
		Content: content,
		Allow:   allow,
	})
	if err != nil {
		return nil, err
	}
	return res.Hits, nil
}

func SearchDetailed(ctx context.Context, root *os.Root, opts SearchOptions) (SearchResult, error) {
	start := time.Now()
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	pq, err := ParseQuery(opts.Query)
	if err != nil {
		return SearchResult{}, err
	}
	if !valid(opts.Dir) {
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

	if !opts.Content {
		res, ok, err := defaultSearchIndex.searchDetailed(ctx, root, opts, pq)
		if err != nil {
			return SearchResult{}, err
		}
		if ok {
			return res, nil
		}
	} else if snap, scopeIdx, ok := defaultSearchIndex.peek(ctx, root, opts.Dir); ok {
		return executeIndexedSearch(ctx, root, 0, snap, scopeIdx, opts, pq, limit, false, start)
	}

	return searchFallbackWalk(ctx, root, opts, pq, limit, start)
}

func executeIndexedSearch(
	ctx context.Context,
	openRoot *os.Root,
	openStripPrefix int,
	snap *compactSnapshot,
	scopeDirIdx int32,
	opts SearchOptions,
	pq ParsedQuery,
	limit int,
	isIndexing bool,
	start time.Time,
) (SearchResult, error) {
	wantContent := opts.Content && pq.ContentQuery != "" && !pq.Wildcard
	var matchedIdx map[int32]struct{}
	if wantContent {
		matchedIdx = make(map[int32]struct{}, 64)
	}

	nameHits, total, err := searchSnapshot(ctx, snap, scopeDirIdx, opts.RootPrefix, pq, opts.Allow, limit, matchedIdx)
	if err != nil {
		return SearchResult{}, err
	}

	indexedCount := len(snap.entries)
	if opts.OnProgress != nil {
		opts.OnProgress(SearchProgress{
			Indexing: isIndexing,
			Indexed:  indexedCount,
			Scanned:  0,
		})
	}
	if opts.OnHits != nil && len(nameHits) > 0 {
		opts.OnHits(append([]Hit(nil), nameHits...), true)
	}

	scopeDir := snap.dirs[scopeDirIdx]
	truncated := snap.truncated && !scopeDir.complete
	truncateReason := ""
	if truncated {
		truncateReason = snap.truncateReason
	}
	if total > limit {
		truncated = true
		if truncateReason == "" {
			truncateReason = fmt.Sprintf("匹配结果过多，仅显示相关性最高的前 %d 项", limit)
		}
	}

	if !wantContent || len(nameHits) >= limit || openRoot == nil {
		return SearchResult{
			Hits:           nameHits,
			Total:          total,
			Truncated:      truncated,
			TruncateReason: truncateReason,
			Indexing:       isIndexing,
			Indexed:        indexedCount,
			Scanned:        0,
			ElapsedMs:      time.Since(start).Milliseconds(),
		}, nil
	}

	allHits := nameHits
	contentRes, err := scanSnapshotContent(ctx, openRoot, openStripPrefix, snap, scopeDirIdx, opts, pq, limit, limit-len(allHits), matchedIdx, isIndexing)
	if err != nil {
		return SearchResult{}, err
	}
	allHits = append(allHits, contentRes.hits...)
	total += contentRes.total
	if contentRes.truncated {
		truncated = true
		if truncateReason == "" {
			truncateReason = contentRes.truncateReason
		}
	}
	if len(allHits) == 0 {
		allHits = []Hit{}
	}
	return SearchResult{
		Hits:           allHits,
		Total:          total,
		Truncated:      truncated,
		TruncateReason: truncateReason,
		Indexing:       isIndexing,
		Indexed:        indexedCount,
		Scanned:        contentRes.scanned,
		ElapsedMs:      time.Since(start).Milliseconds(),
	}, nil
}

type contentScanOutcome struct {
	hits           []Hit
	total          int
	scanned        int
	truncated      bool
	truncateReason string
}

func scanSnapshotContent(
	ctx context.Context,
	openRoot *os.Root,
	openStripPrefix int,
	snap *compactSnapshot,
	scopeDirIdx int32,
	opts SearchOptions,
	pq ParsedQuery,
	totalLimit int,
	remainingLimit int,
	matchedIdx map[int32]struct{},
	isIndexing bool,
) (contentScanOutcome, error) {
	var out contentScanOutcome
	if remainingLimit <= 0 {
		return out, nil
	}

	scopeDir := snap.dirs[scopeDirIdx]
	startIdx := int(scopeDir.startIdx)
	endIdx := int(scopeDir.endIdx)
	entries := snap.entries
	skipPrefix := len(opts.RootPrefix)
	indexedCount := len(entries)

	budget := int64(contentReadBudget)
	pdfsLeft := maxPDFSubprocesses
	skippedPDFByCap := false

	var batch []Hit
	lastBatchTime := time.Now()
	lastProgressTime := time.Now()
	lastProgressScanned := 0

	// 1-slot cached parent dir fd avoids re-traversing from root for files in
	// the same directory.
	cachedParentIdx := int32(-1)
	var cachedParentFile *os.File
	closeCachedParent := func() {
		if cachedParentFile != nil {
			cachedParentFile.Close()
			cachedParentFile = nil
			cachedParentIdx = -1
		}
	}
	defer closeCachedParent()

	flushBatch := func() {
		if opts.OnHits != nil && len(batch) > 0 {
			opts.OnHits(append([]Hit(nil), batch...), false)
		}
		batch = batch[:0]
		lastBatchTime = time.Now()
	}

	for i := startIdx; i < endIdx; {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		e := entries[i]
		if e.isDir {
			if opts.Allow != nil {
				p := snap.entryPath(e, skipPrefix)
				if !opts.Allow(p) {
					i = int(e.skipTo)
					continue
				}
			}
			i++
			continue
		}

		if _, already := matchedIdx[int32(i)]; already {
			i++
			continue
		}
		if e.size <= 0 || IsLikelyBinaryExt(e.ext) || !pq.MatchFilters(false, e.ext, e.size) {
			i++
			continue
		}
		if (e.ext == "pdf" || isOfficeExt(e.ext)) && e.size > maxDocument {
			i++
			continue
		}
		if budget <= 0 {
			out.truncated = true
			out.truncateReason = "已达到内容搜索读取上限（256 MB），仅显示部分结果"
			break
		}

		relPath := snap.entryPath(e, skipPrefix)
		if opts.Allow != nil && !opts.Allow(relPath) {
			i++
			continue
		}

		// Open parent directory once per directory run, then open child safely.
		if cachedParentIdx != e.parentDir {
			closeCachedParent()
			parentParts := snap.dirPath(e.parentDir, openStripPrefix)
			pf, err := open(ctx, openRoot, parentParts)
			if err != nil {
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				i++
				continue
			}
			cachedParentFile = pf
			cachedParentIdx = e.parentDir
		}

		f, err := child(cachedParentFile, e.name)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			i++
			continue
		}
		info, statErr := f.Stat()
		if statErr != nil || info.IsDir() || info.Mode().Perm() == 0 || info.Size() <= 0 {
			f.Close()
			i++
			continue
		}

		out.scanned++
		var text string
		if e.ext == "pdf" {
			var hitCap bool
			text, hitCap = extractPDFText(ctx, f, info.Size(), &budget, &pdfsLeft)
			if hitCap {
				skippedPDFByCap = true
			}
		} else {
			text = ExtractStreamText(ctx, f, e.name, info.Size(), &budget)
		}
		f.Close()

		if err := ctx.Err(); err != nil {
			return out, err
		}

		if snippet := ExtractExcerpt(text, pq.ContentQuery); snippet != "" {
			h := Hit{
				Path:      relPath,
				Name:      e.name,
				Directory: false,
				Size:      info.Size(),
				Modified:  info.ModTime().UnixMilli(),
				Snippet:   snippet,
			}
			out.hits = append(out.hits, h)
			out.total++
			batch = append(batch, h)
			if len(batch) >= 8 || time.Since(lastBatchTime) >= 150*time.Millisecond {
				flushBatch()
			}
			if len(out.hits) >= remainingLimit {
				flushBatch()
				out.truncated = true
				out.truncateReason = fmt.Sprintf("匹配结果过多，仅显示前 %d 项", totalLimit)
				break
			}
		}

		if opts.OnProgress != nil && (out.scanned-lastProgressScanned >= 16 || time.Since(lastProgressTime) >= 200*time.Millisecond) {
			lastProgressScanned = out.scanned
			lastProgressTime = time.Now()
			opts.OnProgress(SearchProgress{
				Indexing: isIndexing,
				Indexed:  indexedCount,
				Scanned:  out.scanned,
			})
		}
		i++
	}

	flushBatch()
	if opts.OnProgress != nil && out.scanned != lastProgressScanned {
		opts.OnProgress(SearchProgress{
			Indexing: isIndexing,
			Indexed:  indexedCount,
			Scanned:  out.scanned,
		})
	}
	if !out.truncated && skippedPDFByCap {
		out.truncated = true
		out.truncateReason = fmt.Sprintf("已达到单次 PDF 解析上限（%d 个），其余 PDF 未解析", maxPDFSubprocesses)
	}
	return out, ctx.Err()
}

// searchFallbackWalk walks root/opts.Dir directly using Fstatat-first
// traversal: regular files are NEVER opened unless content extraction is
// required and passes binary/filter/budget checks, and limits gracefully
// truncate instead of discarding hits.
func searchFallbackWalk(ctx context.Context, root *os.Root, opts SearchOptions, pq ParsedQuery, limit int, start time.Time) (SearchResult, error) {
	f, err := open(ctx, root, opts.Dir)
	if err != nil {
		return SearchResult{}, err
	}
	defer f.Close()

	var rootSt unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &rootSt); err != nil {
		return SearchResult{}, err
	}
	if rootSt.Mode&unix.S_IFMT != unix.S_IFDIR {
		return SearchResult{Hits: []Hit{}, ElapsedMs: time.Since(start).Milliseconds()}, nil
	}

	state := &fallbackWalkState{
		pq:               pq,
		allow:            opts.Allow,
		wantContent:      opts.Content && pq.ContentQuery != "" && !pq.Wildcard,
		limit:            limit,
		remaining:        configuredMaxIndexEntries(),
		budget:           contentReadBudget,
		pdfsLeft:         maxPDFSubprocesses,
		onHits:           opts.OnHits,
		onProgress:       opts.OnProgress,
		lastBatchTime:    time.Now(),
		lastProgressTime: time.Now(),
	}

	if err := state.walkDir(ctx, f, opts.Dir, toLowerReuse(strings.Join(opts.Dir, "/"))); err != nil {
		return SearchResult{}, err
	}
	state.flushBatch()
	if opts.OnProgress != nil && state.scanned != state.lastProgressScanned {
		opts.OnProgress(SearchProgress{Scanned: state.scanned})
	}
	if !state.truncated && state.skippedPDFByCap {
		state.truncated = true
		state.truncateReason = fmt.Sprintf("已达到单次 PDF 解析上限（%d 个），其余 PDF 未解析", maxPDFSubprocesses)
	}

	ranked := RankHits(state.hits, pq, limit)
	if state.total > limit {
		state.truncated = true
		if state.truncateReason == "" {
			state.truncateReason = fmt.Sprintf("匹配结果过多，仅显示相关性最高的前 %d 项", limit)
		}
	}
	return SearchResult{
		Hits:           ranked,
		Total:          state.total,
		Truncated:      state.truncated,
		TruncateReason: state.truncateReason,
		Scanned:        state.scanned,
		ElapsedMs:      time.Since(start).Milliseconds(),
	}, ctx.Err()
}

type fallbackWalkState struct {
	pq                  ParsedQuery
	allow               func([]string) bool
	wantContent         bool
	limit               int
	remaining           int
	budget              int64
	pdfsLeft            int
	skippedPDFByCap     bool
	scanned             int
	total               int
	hits                []Hit
	batch               []Hit
	truncated           bool
	truncateReason      string
	stopWalk            bool
	onHits              func([]Hit, bool)
	onProgress          func(SearchProgress)
	lastBatchTime       time.Time
	lastProgressTime    time.Time
	lastProgressScanned int
}

func (s *fallbackWalkState) flushBatch() {
	if s.onHits != nil && len(s.batch) > 0 {
		s.onHits(append([]Hit(nil), s.batch...), false)
	}
	s.batch = s.batch[:0]
	s.lastBatchTime = time.Now()
}

func (s *fallbackWalkState) walkDir(ctx context.Context, dir *os.File, parts []string, parentLower string) error {
	fd := int(dir.Fd())
	for !s.stopWalk {
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
				return ctx.Err()
			}
			return err
		}
		for _, entry := range entries {
			if s.stopWalk {
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			if !validSegment(name) {
				continue
			}
			if len(parts)+1 > 64 {
				if !s.truncated {
					s.truncated = true
					s.truncateReason = "部分目录嵌套超过 64 层，已跳过深层目录"
				}
				continue
			}
			s.remaining--
			if s.remaining < 0 {
				if !s.truncated {
					s.truncated = true
					s.truncateReason = "文件数量超过扫描上限，仅显示已扫描部分的结果"
				}
				s.stopWalk = true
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

			kind := st.Mode & unix.S_IFMT
			if kind != unix.S_IFREG && kind != unix.S_IFDIR {
				continue
			}
			isDir := kind == unix.S_IFDIR
			p := append(parts[:len(parts):len(parts)], name)

			if isDir {
				if s.allow != nil && !s.allow(p) {
					continue
				}
				sub, actualSt, err := openDirVerified(fd, name, &st)
				if err != nil {
					if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
						continue
					}
					return err
				}
				lowerName := toLowerReuse(name)
				if _, ok := s.pq.MatchEntry(lowerName, parentLower, "", true, actualSt.Size, len(p)); ok {
					h := Hit{
						Path:      p,
						Name:      name,
						Directory: true,
						Size:      actualSt.Size,
						Modified:  statMtimeMs(&actualSt),
					}
					s.recordHit(h)
				}
				if !s.stopWalk {
					childLower := joinRel(parentLower, lowerName)
					walkErr := s.walkDir(ctx, sub, p, childLower)
					sub.Close()
					if walkErr != nil {
						return walkErr
					}
				} else {
					sub.Close()
				}
				continue
			}

			// Regular file: never open unless content search needs it.
			lowerName := toLowerReuse(name)
			ext := FileExt(lowerName)
			_, nameMatch := s.pq.MatchEntry(lowerName, parentLower, ext, false, st.Size, len(p))

			var snippet string
			needContent := s.wantContent && !nameMatch && st.Size > 0 &&
				!IsLikelyBinaryExt(ext) &&
				s.pq.MatchFilters(false, ext, st.Size) &&
				(!(ext == "pdf" || isOfficeExt(ext)) || st.Size <= maxDocument)

			if !nameMatch && !needContent {
				continue
			}
			if s.allow != nil && !s.allow(p) {
				continue
			}

			if needContent {
				if s.budget <= 0 {
					if !s.truncated {
						s.truncated = true
						s.truncateReason = "已达到内容搜索读取上限（256 MB），仅显示部分结果"
					}
					continue
				}
				file, err := child(dir, name)
				if err != nil {
					if isSkippableWalkErr(err) || errors.Is(err, errUnsafe) {
						continue
					}
					return err
				}
				info, statErr := file.Stat()
				if statErr != nil || info.IsDir() || info.Mode().Perm() == 0 || info.Size() <= 0 {
					file.Close()
					continue
				}
				s.scanned++
				var text string
				if ext == "pdf" {
					var hitCap bool
					text, hitCap = extractPDFText(ctx, file, info.Size(), &s.budget, &s.pdfsLeft)
					if hitCap {
						s.skippedPDFByCap = true
					}
				} else {
					text = ExtractStreamText(ctx, file, name, info.Size(), &s.budget)
				}
				file.Close()
				if err := ctx.Err(); err != nil {
					return err
				}
				snippet = ExtractExcerpt(text, s.pq.ContentQuery)
				if s.onProgress != nil && (s.scanned-s.lastProgressScanned >= 16 || time.Since(s.lastProgressTime) >= 200*time.Millisecond) {
					s.lastProgressScanned = s.scanned
					s.lastProgressTime = time.Now()
					s.onProgress(SearchProgress{Scanned: s.scanned})
				}
			}

			if nameMatch || snippet != "" {
				s.recordHit(Hit{
					Path:      p,
					Name:      name,
					Directory: false,
					Size:      st.Size,
					Modified:  statMtimeMs(&st),
					Snippet:   snippet,
				})
			}
		}
	}
	return ctx.Err()
}

func (s *fallbackWalkState) recordHit(h Hit) {
	s.total++
	s.hits = append(s.hits, h)
	s.batch = append(s.batch, h)
	if len(s.batch) >= 8 || time.Since(s.lastBatchTime) >= 150*time.Millisecond {
		s.flushBatch()
	}
	if len(s.hits) >= s.limit {
		s.flushBatch()
		s.truncated = true
		if s.truncateReason == "" {
			s.truncateReason = fmt.Sprintf("匹配结果过多，仅显示前 %d 项", s.limit)
		}
		s.stopWalk = true
	}
}

// ExtractExcerpt returns a whitespace-normalized excerpt surrounding the first
// case-insensitive occurrence of query in text, or "" if not found.
func ExtractExcerpt(text, query string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	pos := strings.Index(lower, q)
	if pos < 0 {
		return ""
	}
	// Case folding can change the byte length. Slice the original by rune.
	start := utf8.RuneCountInString(lower[:pos])
	first := max(0, start-48)
	last := start + utf8.RuneCountInString(q) + 80
	var result strings.Builder
	i := 0
	for _, r := range text {
		if i >= last {
			break
		}
		if i >= first {
			result.WriteRune(r)
		}
		i++
	}
	return strings.Join(strings.Fields(result.String()), " ")
}

func excerpt(text, q string) string {
	return ExtractExcerpt(text, q)
}

func isOfficeExt(ext string) bool {
	switch ext {
	case "docx", "xlsx", "pptx", "odt", "ods", "odp":
		return true
	default:
		return false
	}
}

type limitedReaderAt struct {
	ctx  context.Context
	ra   io.ReaderAt
	left int64
}

func (s *limitedReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > s.left {
		return 0, errLimit
	}
	n, err := s.ra.ReadAt(p, offset)
	s.left -= int64(n)
	return n, err
}

// ExtractStreamText extracts searchable text from a stream (Office XML formats
// or plain text) while skipping known binary extensions and performing a 4 KiB
// NUL-byte pre-sniff before reading up to maxText (4 MiB).
func ExtractStreamText(ctx context.Context, r io.ReadSeeker, name string, size int64, budget *int64) string {
	if ctx.Err() != nil || r == nil || size <= 0 {
		return ""
	}
	localBudget := int64(maxDocument)
	if budget == nil {
		budget = &localBudget
	}
	if *budget <= 0 {
		return ""
	}
	ext := FileExt(name)
	if IsLikelyBinaryExt(ext) || ext == "pdf" {
		return ""
	}

	if isOfficeExt(ext) {
		if size > maxDocument || size > *budget {
			return ""
		}
		*budget -= size
		z, err := openOfficeZip(ctx, r, size)
		if err != nil {
			return ""
		}
		return extractOfficeZipText(ctx, z, budget)
	}

	maxRead := min(int64(maxText), *budget)
	if size < maxRead {
		maxRead = size
	}
	if maxRead <= 0 {
		return ""
	}

	// 4 KiB NUL-byte pre-sniff so unknown binary files stop after 4 KiB instead
	// of draining 4 MiB from the content search budget.
	firstCap := min(int64(binarySniffBytes), maxRead)
	sniffBuf := make([]byte, firstCap)
	n, err := io.ReadFull(checkedReader{ctx, r}, sniffBuf)
	*budget -= int64(n)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return ""
	}
	sniff := sniffBuf[:n]
	if n == 0 || bytes.IndexByte(sniff, 0) >= 0 {
		return ""
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || int64(n) >= maxRead || *budget <= 0 {
		return strings.ToValidUTF8(string(sniff), "\ufffd")
	}

	remLimit := min(maxRead-int64(n), *budget)
	rest, err := io.ReadAll(io.LimitReader(checkedReader{ctx, r}, remLimit))
	*budget -= int64(len(rest))
	if err != nil || bytes.IndexByte(rest, 0) >= 0 {
		return ""
	}
	if len(rest) == 0 {
		return strings.ToValidUTF8(string(sniff), "\ufffd")
	}
	var out strings.Builder
	out.Grow(len(sniff) + len(rest))
	out.Write(sniff)
	out.Write(rest)
	return strings.ToValidUTF8(out.String(), "\ufffd")
}

func openOfficeZip(ctx context.Context, r io.ReadSeeker, size int64) (*zip.Reader, error) {
	if ra, ok := r.(io.ReaderAt); ok {
		src := &limitedReaderAt{ctx: ctx, ra: ra, left: maxZipCentralDir}
		z, err := zip.NewReader(src, size)
		if err != nil {
			return nil, err
		}
		if len(z.File) > maxEntries {
			return nil, errLimit
		}
		src.left = maxDocument
		return z, nil
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(checkedReader{ctx, r}, size+1))
	if err != nil || int64(len(data)) > size {
		return nil, errLimit
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(z.File) > maxEntries {
		return nil, errLimit
	}
	return z, nil
}

func extractOfficeZipText(ctx context.Context, z *zip.Reader, budget *int64) string {
	var text strings.Builder
	left := min(int64(maxText), *budget)
	for _, part := range z.File {
		if ctx.Err() != nil || left <= 0 {
			break
		}
		if !part.Mode().IsRegular() || !officePart(part.Name) {
			continue
		}
		rc, err := part.Open()
		if err != nil {
			continue
		}
		stream := &io.LimitedReader{R: checkedReader{ctx, rc}, N: left}
		decodeText(xml.NewDecoder(stream), &text)
		rc.Close()
		*budget -= left - stream.N
		left = stream.N
		text.WriteByte(' ')
	}
	return text.String()
}

func documentText(ctx context.Context, f *os.File, info os.FileInfo, budget *int64) string {
	return ExtractStreamText(ctx, f, info.Name(), info.Size(), budget)
}

func officePart(name string) bool {
	switch name {
	case "content.xml", "word/document.xml", "xl/sharedStrings.xml":
		return true
	}
	return strings.HasSuffix(name, ".xml") &&
		(strings.HasPrefix(name, "ppt/slides/slide") || strings.HasPrefix(name, "xl/worksheets/sheet"))
}

func decodeText(dec *xml.Decoder, b *strings.Builder) {
	for {
		tok, err := dec.RawToken()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.CharData:
			b.Write(t)
		case xml.EndElement:
			switch t.Name.Local {
			case "p", "br", "tab", "si", "c", "table-cell":
				b.WriteByte(' ')
			}
		}
	}
}

var findPDFToText = sync.OnceValues(func() (string, error) {
	return exec.LookPath("pdftotext")
})

// extractPDFText checks the pinned disk text cache first (cache hits do NOT
// consume pdfsLeft), falling back to pdftotext and populating the cache.
func extractPDFText(ctx context.Context, f *os.File, size int64, budget *int64, pdfsLeft *int) (string, bool) {
	if size <= 0 || size > maxDocument {
		return "", false
	}
	if cached, ok := readPDFTextCache(f); ok {
		if int64(len(cached)) > *budget {
			return "", false
		}
		*budget -= int64(len(cached))
		return cached, false
	}
	if *pdfsLeft <= 0 {
		return "", true
	}
	if size > *budget {
		return "", false
	}
	*pdfsLeft--
	*budget -= size
	text, ok := pdfTextRaw(ctx, f)
	if ok {
		writePDFTextCache(f, text)
	}
	*budget -= int64(len(text))
	return text, false
}

func pdfText(ctx context.Context, f *os.File) string {
	if cached, ok := readPDFTextCache(f); ok {
		return cached
	}
	text, ok := pdfTextRaw(ctx, f)
	if ok {
		writePDFTextCache(f, text)
	}
	return text
}

func pdfTextRaw(ctx context.Context, f *os.File) (string, bool) {
	tool, err := findPDFToText()
	if err != nil {
		return "", false
	}
	subCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(subCtx, tool, "-enc", "UTF-8", "-", "-")
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.Dir = "/"
	cmd.Stdin = f
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(stdout, maxText+1))
	truncated := len(data) > maxText
	if err != nil || truncated {
		cancel()
	}
	waitErr := cmd.Wait()
	if err != nil || ctx.Err() != nil {
		return "", false
	}
	if truncated {
		return strings.ToValidUTF8(string(data[:maxText]), ""), true
	}
	if waitErr != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(data), ""), true
}

// ReadPDFText extracts bounded UTF-8 text from an already opened PDF.
func ReadPDFText(ctx context.Context, f *os.File, size int64) (string, error) {
	if size <= 0 || size > maxDocument {
		return "", errors.New("PDF must be between 1 byte and 32 MiB")
	}
	var magic [5]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "%PDF-" {
		return "", errors.New("invalid PDF header")
	}
	if _, err := findPDFToText(); err != nil {
		return "", errors.New("PDF text extraction requires pdftotext")
	}
	text := pdfText(ctx, f)
	if text == "" {
		return "", errors.New("no extractable PDF text")
	}
	return text, nil
}
