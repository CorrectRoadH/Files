package main

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/CorrectRoadH/Files/internal/fsroot"
	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/plugins"
)

const (
	maxVaultSearchDepth   = 64
	maxVaultSearchEntries = 100000
	maxVaultSearchHits    = 500
	maxVaultContentBudget = 128 << 20
)

type vaultEntry struct {
	path            []string
	parentLowerPath string
	name            string
	lowerName       string
	ext             string
	directory       bool
	size            int64
	modified        int64
	depth           int
}

// vaultSearchSnapshot lives strictly in RAM on mountedVault and is dropped on
// any vault mutation, unmount, logout, or idle timeout.
type vaultSearchSnapshot struct {
	entries        []vaultEntry
	truncated      bool
	truncateReason string
}

func (mv *mountedVault) getOrBuildSearchSnapshot(ctx context.Context, onProgress func(library.SearchProgress)) (*vaultSearchSnapshot, error) {
	mv.searchMu.RLock()
	snap := mv.searchCache
	gen := mv.searchGen
	mv.searchMu.RUnlock()
	if snap != nil {
		return snap, nil
	}

	built := &vaultSearchSnapshot{
		entries: make([]vaultEntry, 0, 128),
	}
	lastProgress := time.Now()
	var walk func(dir []string, parentLower string, depth int) error
	walk = func(dir []string, parentLower string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxVaultSearchDepth {
			built.truncated = true
			if built.truncateReason == "" {
				built.truncateReason = "部分目录层级超过 64 层，已跳过更深目录"
			}
			return nil
		}
		items, err := mv.fs.List(dir)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !fsroot.Segment(item.Name) {
				continue
			}
			if len(built.entries) >= maxVaultSearchEntries {
				built.truncated = true
				built.truncateReason = "加密卷条目数超过 100,000，仅展示部分结果"
				return nil
			}
			p := appendCopy(dir, item.Name)
			lowerName := strings.ToLower(item.Name)
			ext := ""
			if !item.Directory {
				ext = library.FileExt(item.Name)
			}
			built.entries = append(built.entries, vaultEntry{
				path:            p,
				parentLowerPath: parentLower,
				name:            item.Name,
				lowerName:       lowerName,
				ext:             ext,
				directory:       item.Directory,
				size:            item.Size,
				modified:        item.Modified.UnixMilli(),
				depth:           depth,
			})
			if onProgress != nil && (len(built.entries)%1024 == 0 || time.Since(lastProgress) >= 250*time.Millisecond) {
				lastProgress = time.Now()
				onProgress(library.SearchProgress{
					Indexing: true,
					Indexed:  len(built.entries),
					Scanned:  0,
				})
			}
			if item.Directory {
				childParent := lowerName
				if parentLower != "" {
					childParent = parentLower + "/" + lowerName
				}
				if err := walk(p, childParent, depth+1); err != nil {
					return err
				}
				if len(built.entries) >= maxVaultSearchEntries {
					return nil
				}
			}
		}
		return nil
	}

	if err := walk(nil, "", 1); err != nil {
		return nil, err
	}

	mv.searchMu.Lock()
	if mv.searchGen == gen {
		mv.searchCache = built
	}
	mv.searchMu.Unlock()
	return built, nil
}

func (s *server) searchVault(ctx context.Context, mv *mountedVault, opts library.SearchOptions) (library.SearchResult, error) {
	start := time.Now()
	pq, err := library.ParseQuery(opts.Query)
	if err != nil {
		return library.SearchResult{}, err
	}
	if !fsroot.ValidPath(opts.Dir) {
		return library.SearchResult{}, plugins.ErrInvalid
	}
	if len(opts.Dir) > 0 {
		st, err := mv.fs.Stat(opts.Dir)
		if err != nil {
			return library.SearchResult{}, err
		}
		if !st.Directory {
			return library.SearchResult{}, plugins.ErrInvalid
		}
	}

	limit := opts.Limit
	if limit <= 0 || limit > maxVaultSearchHits {
		limit = maxVaultSearchHits
	}

	snap, err := mv.getOrBuildSearchSnapshot(ctx, opts.OnProgress)
	if err != nil {
		return library.SearchResult{}, err
	}

	dirLen := len(opts.Dir)
	inScope := func(p []string) bool {
		return dirLen == 0 || (len(p) > dirLen && slices.Equal(p[:dirLen], opts.Dir))
	}

	// Phase 1: Filename and filter matching strictly in RAM.
	var nameHits []library.Hit
	matchedIndices := make(map[int]struct{})
	for i := range snap.entries {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return library.SearchResult{}, err
			}
		}
		e := &snap.entries[i]
		if !inScope(e.path) {
			continue
		}
		relDepth := e.depth - dirLen
		if relDepth < 1 {
			relDepth = 1
		}
		if _, ok := pq.MatchEntry(e.lowerName, e.parentLowerPath, e.ext, e.directory, e.size, relDepth); ok {
			matchedIndices[i] = struct{}{}
			nameHits = append(nameHits, library.Hit{
				Path:      slices.Clone(e.path),
				Name:      e.name,
				Directory: e.directory,
				Size:      e.size,
				Modified:  e.modified,
			})
		}
	}

	total := len(nameHits)
	truncated := snap.truncated
	truncateReason := snap.truncateReason

	ranked := library.RankHits(nameHits, pq, limit)
	if ranked == nil {
		ranked = []library.Hit{}
	}
	if total > limit {
		truncated = true
		truncateReason = "匹配结果超过 500 项，请缩小搜索范围或添加筛选条件"
	}

	if opts.OnHits != nil && (!opts.Content || len(ranked) > 0 || pq.ContentQuery == "" || len(ranked) >= limit) {
		opts.OnHits(ranked, true)
	}

	if !opts.Content || pq.ContentQuery == "" || len(ranked) >= limit {
		return library.SearchResult{
			Hits:           ranked,
			Total:          total,
			Truncated:      truncated,
			TruncateReason: truncateReason,
			Indexing:       false,
			Indexed:        len(snap.entries),
			Scanned:        0,
			ElapsedMs:      time.Since(start).Milliseconds(),
		}, nil
	}

	// Phase 2: In-RAM streaming content scan (never writes to FILES_CACHE_DIR or disk).
	allHits := make([]library.Hit, len(ranked), min(limit, len(ranked)+32))
	copy(allHits, ranked)

	budget := int64(maxVaultContentBudget)
	scanned := 0
	var batch []library.Hit
	lastProgress := time.Now()
	lastFlush := time.Now()

	flushBatch := func() {
		if len(batch) == 0 {
			return
		}
		if opts.OnHits != nil {
			opts.OnHits(batch, false)
		}
		batch = nil
		lastFlush = time.Now()
	}

	for i := range snap.entries {
		if err := ctx.Err(); err != nil {
			return library.SearchResult{}, err
		}
		e := &snap.entries[i]
		if e.directory || e.size <= 0 || !inScope(e.path) {
			continue
		}
		if _, already := matchedIndices[i]; already {
			continue
		}
		if !pq.MatchFilters(false, e.ext, e.size) {
			continue
		}
		if library.IsLikelyBinaryExt(e.ext) {
			continue
		}
		if budget <= 0 {
			truncated = true
			if truncateReason == "" {
				truncateReason = "已达到内容搜索读取上限，请缩小搜索范围"
			}
			break
		}

		scanned++
		if opts.OnProgress != nil && (scanned%16 == 0 || time.Since(lastProgress) >= 250*time.Millisecond) {
			lastProgress = time.Now()
			opts.OnProgress(library.SearchProgress{
				Indexing: false,
				Indexed:  len(snap.entries),
				Scanned:  scanned,
			})
		}

		fr, err := mv.fs.OpenFile(e.path)
		if err != nil {
			continue
		}
		text := library.ExtractStreamText(ctx, fr, e.name, e.size, &budget)
		if text == "" {
			continue
		}
		snippet := library.ExtractExcerpt(text, pq.ContentQuery)
		if snippet == "" {
			continue
		}

		hit := library.Hit{
			Path:      slices.Clone(e.path),
			Name:      e.name,
			Directory: false,
			Size:      e.size,
			Modified:  e.modified,
			Snippet:   snippet,
		}
		allHits = append(allHits, hit)
		total++
		batch = append(batch, hit)

		if len(batch) >= 8 || time.Since(lastFlush) >= 200*time.Millisecond {
			flushBatch()
		}
		if len(allHits) >= limit {
			truncated = true
			truncateReason = "匹配结果超过 500 项，请缩小搜索范围或添加筛选条件"
			break
		}
	}
	flushBatch()

	return library.SearchResult{
		Hits:           allHits,
		Total:          total,
		Truncated:      truncated,
		TruncateReason: truncateReason,
		Indexing:       false,
		Indexed:        len(snap.entries),
		Scanned:        scanned,
		ElapsedMs:      time.Since(start).Milliseconds(),
	}, nil
}
