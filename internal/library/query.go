package library

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// ParsedQuery represents a parsed user search query with optional structured
// filters (ext:, type:, size:), wildcard support, and multi-token matching.
type ParsedQuery struct {
	Raw          string
	Text         string
	ContentQuery string
	Tokens       []string
	Wildcard     bool
	HasPathToken bool
	Exts         map[string]struct{}
	KindFilter   string // "", "dir", "file"
	MinSize      int64  // -1 if unset
	MaxSize      int64  // -1 if unset
}

var (
	imageExts   = []string{"png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "svg", "ico", "tif", "tiff", "heic", "heif", "raw", "cr2", "nef", "arw", "dng", "psd"}
	videoExts   = []string{"mp4", "mkv", "webm", "mov", "avi", "wmv", "flv", "m4v", "ts", "m2ts", "mpg", "mpeg", "3gp", "ogv", "rmvb", "vob"}
	audioExts   = []string{"mp3", "flac", "wav", "aac", "m4a", "ogg", "oga", "opus", "wma", "aiff", "ape", "dsf", "mka"}
	docExts     = []string{"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "odt", "ods", "odp", "md", "markdown", "txt", "rtf", "csv", "tsv", "epub", "org", "rst", "tex"}
	archiveExts = []string{"zip", "tar", "gz", "tgz", "bz2", "xz", "zst", "7z", "rar", "iso", "dmg", "cab", "deb", "rpm", "apk"}
	codeExts    = []string{"go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "py", "rs", "c", "h", "cc", "cpp", "hpp", "java", "kt", "swift", "rb", "php", "sh", "bash", "zsh", "nix", "sql", "html", "htm", "css", "scss", "json", "yaml", "yml", "toml", "xml", "ini", "conf", "env", "dockerfile", "makefile"}

	// binarySkipExts are extensions skipped outright during content search so
	// large media, image, archive, and container files never waste I/O or the
	// content read budget.
	binarySkipExts = buildExtSet(
		imageExts,
		videoExts,
		audioExts,
		archiveExts,
		[]string{
			"exe", "dll", "so", "dylib", "o", "a", "bin", "wasm", "pyc", "pyo",
			"class", "jar", "war", "ear", "woff", "woff2", "ttf", "otf", "eot",
			"sqlite", "sqlite3", "db", "db-wal", "db-shm", "mdb", "accdb",
			"hc", "tc", "vc", "vmdk", "qcow2", "vdi", "vhd", "vhdx", "img",
			"ai", "eps", "indd", "sketch", "fig", "blend", "fbx", "obj", "stl", "glb",
			"epub", "mobi", "azw3", "cbz", "cbr", "djvu",
			"pak", "bundle", "pkg", "msi", "appimage", "flatpak", "snap",
			"parquet", "arrow", "orc", "avro", "hdf5", "h5", "npy", "npz", "pt", "pth", "onnx", "safetensors", "gguf",
			"pcap", "pcapng", "core", "dmp",
		},
	)
)

func buildExtSet(groups ...[]string) map[string]struct{} {
	m := make(map[string]struct{}, 128)
	for _, g := range groups {
		for _, ext := range g {
			m[ext] = struct{}{}
		}
	}
	return m
}

// IsLikelyBinaryExt reports whether ext (lowercase, without leading dot) is a
// known binary format that should be skipped during plain-text content search.
func IsLikelyBinaryExt(ext string) bool {
	if ext == "" {
		return false
	}
	_, ok := binarySkipExts[ext]
	return ok
}

// FileExt returns the lowercase extension without the leading dot, or "" if none.
func FileExt(name string) string {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return ""
	}
	return strings.ToLower(name[dot+1:])
}

// ParseQuery parses a raw search string into structured filters and text tokens.
func ParseQuery(raw string) (ParsedQuery, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 512 {
		return ParsedQuery{}, errInvalidQuery
	}
	lower := strings.ToLower(trimmed)
	pq := ParsedQuery{
		Raw:     lower,
		MinSize: -1,
		MaxSize: -1,
	}

	fields := strings.Fields(lower)
	var textTokens []string
	hadFilter := false

	for _, field := range fields {
		if after, ok := strings.CutPrefix(field, "ext:"); ok && after != "" {
			added := false
			for _, part := range strings.Split(after, ",") {
				ext := strings.TrimPrefix(strings.TrimSpace(part), ".")
				if ext == "" || strings.ContainsAny(ext, "/\\") {
					continue
				}
				if pq.Exts == nil {
					pq.Exts = make(map[string]struct{}, 4)
				}
				pq.Exts[ext] = struct{}{}
				added = true
			}
			if added {
				if pq.KindFilter == "" {
					pq.KindFilter = "file"
				}
				hadFilter = true
				continue
			}
		}

		if after, ok := strings.CutPrefix(field, "type:"); ok && after != "" {
			if applyTypeFilter(&pq, after) {
				hadFilter = true
				continue
			}
		}

		if after, ok := strings.CutPrefix(field, "size:"); ok && after != "" {
			if applySizeFilter(&pq, after) {
				hadFilter = true
				continue
			}
		}

		if strings.ContainsRune(field, '/') {
			pq.HasPathToken = true
		}
		textTokens = append(textTokens, field)
	}

	pq.Tokens = textTokens
	pq.Text = strings.Join(textTokens, " ")
	if hadFilter {
		pq.ContentQuery = pq.Text
	} else {
		pq.ContentQuery = lower
	}

	if len(pq.Tokens) == 0 && len(pq.Exts) == 0 && pq.KindFilter == "" && pq.MinSize < 0 && pq.MaxSize < 0 {
		return ParsedQuery{}, errInvalidQuery
	}

	if len(pq.Tokens) == 1 && !pq.HasPathToken && strings.ContainsAny(pq.Tokens[0], "*?[") {
		if _, err := path.Match(pq.Tokens[0], ""); err != nil {
			return ParsedQuery{}, err
		}
		pq.Wildcard = true
	}

	return pq, nil
}

func applyTypeFilter(pq *ParsedQuery, val string) bool {
	addGroup := func(exts []string) {
		if pq.KindFilter == "" {
			pq.KindFilter = "file"
		}
		if pq.Exts == nil {
			pq.Exts = make(map[string]struct{}, len(exts))
		}
		for _, e := range exts {
			pq.Exts[e] = struct{}{}
		}
	}
	switch val {
	case "dir", "folder", "directory", "文件夹", "目录":
		pq.KindFilter = "dir"
		return true
	case "file", "文件":
		pq.KindFilter = "file"
		return true
	case "image", "img", "photo", "图片":
		addGroup(imageExts)
		return true
	case "video", "vid", "视频":
		addGroup(videoExts)
		return true
	case "audio", "music", "音频":
		addGroup(audioExts)
		return true
	case "doc", "docs", "document", "文档":
		addGroup(docExts)
		return true
	case "archive", "zip", "压缩包":
		addGroup(archiveExts)
		return true
	case "code", "代码":
		addGroup(codeExts)
		return true
	default:
		return false
	}
}

func applySizeFilter(pq *ParsedQuery, expr string) bool {
	var op string
	switch {
	case strings.HasPrefix(expr, ">="):
		op = ">="
		expr = expr[2:]
	case strings.HasPrefix(expr, "<="):
		op = "<="
		expr = expr[2:]
	case strings.HasPrefix(expr, ">"):
		op = ">"
		expr = expr[1:]
	case strings.HasPrefix(expr, "<"):
		op = "<"
		expr = expr[1:]
	default:
		return false
	}
	bytes, ok := parseByteSize(expr)
	if !ok {
		return false
	}
	if pq.KindFilter == "" {
		pq.KindFilter = "file"
	}
	switch op {
	case ">":
		if pq.MinSize < bytes+1 {
			pq.MinSize = bytes + 1
		}
	case ">=":
		if pq.MinSize < bytes {
			pq.MinSize = bytes
		}
	case "<":
		limit := bytes - 1
		if limit < 0 {
			limit = 0
		}
		if pq.MaxSize < 0 || limit < pq.MaxSize {
			pq.MaxSize = limit
		}
	case "<=":
		if pq.MaxSize < 0 || bytes < pq.MaxSize {
			pq.MaxSize = bytes
		}
	}
	return true
}

func parseByteSize(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || num < 0 {
		return 0, false
	}
	unit := strings.TrimSpace(s[i:])
	var mult float64
	switch unit {
	case "", "b":
		mult = 1
	case "k", "kb", "kib":
		mult = 1024
	case "m", "mb", "mib":
		mult = 1024 * 1024
	case "g", "gb", "gib":
		mult = 1024 * 1024 * 1024
	case "t", "tb", "tib":
		mult = 1024 * 1024 * 1024 * 1024
	default:
		return 0, false
	}
	res := num * mult
	if res > float64(1<<60) {
		return 0, false
	}
	return int64(res), true
}

// MatchFilters checks whether an entry satisfies the structured filters
// (type:, ext:, size:) without examining text tokens.
func (q ParsedQuery) MatchFilters(isDir bool, ext string, size int64) bool {
	if q.KindFilter == "dir" && !isDir {
		return false
	}
	if q.KindFilter == "file" && isDir {
		return false
	}
	if len(q.Exts) > 0 {
		if isDir {
			return false
		}
		if _, ok := q.Exts[ext]; !ok {
			return false
		}
	}
	if q.MinSize >= 0 {
		if isDir || size < q.MinSize {
			return false
		}
	}
	if q.MaxSize >= 0 {
		if isDir || size > q.MaxSize {
			return false
		}
	}
	return true
}

// MatchEntry tests whether an entry matches the query and returns a relevance
// score (higher is better).
func (q ParsedQuery) MatchEntry(lowerName, parentLowerPath, ext string, isDir bool, size int64, depth int) (int, bool) {
	if !q.MatchFilters(isDir, ext, size) {
		return 0, false
	}
	if len(q.Tokens) == 0 {
		return 200 - depth*5, true
	}
	if q.Wildcard {
		ok, _ := path.Match(q.Tokens[0], lowerName)
		if !ok {
			return 0, false
		}
		return 500 - depth*5 - min(len(lowerName), 120)/2, true
	}

	// Single non-path token: match basename only to avoid flooding children of
	// a matching directory and keep exact parity with traditional filename search.
	if len(q.Tokens) == 1 && !q.HasPathToken {
		tok := q.Tokens[0]
		idx := strings.Index(lowerName, tok)
		if idx < 0 {
			return 0, false
		}
		score := scoreSingleNameMatch(lowerName, tok, ext, isDir, idx)
		return score - depth*6 - min(len(lowerName), 120)/2, true
	}

	// Multi-token without path separators: all tokens must match within
	// (parentLowerPath + "/" + lowerName), and at least one token must match
	// lowerName so a matching ancestor folder doesn't flood all its descendants.
	if !q.HasPathToken {
		allInName := true
		anyInName := false
		for _, tok := range q.Tokens {
			if strings.Contains(lowerName, tok) {
				anyInName = true
			} else {
				allInName = false
			}
		}
		if !anyInName {
			return 0, false
		}
		if allInName {
			score := 580
			if lowerName == q.Text {
				score = 980
			} else if strings.HasPrefix(lowerName, q.Tokens[0]) {
				score = 780
			}
			return score - depth*6 - min(len(lowerName), 120)/2, true
		}
		if parentLowerPath == "" {
			return 0, false
		}
		for _, tok := range q.Tokens {
			if !strings.Contains(lowerName, tok) && !strings.Contains(parentLowerPath, tok) {
				return 0, false
			}
		}
		return 360 - depth*6 - min(len(lowerName), 120)/2, true
	}

	// Query contains at least one path token (e.g. "docs/report" or "2026/ 情报").
	fullPath := lowerName
	if parentLowerPath != "" {
		fullPath = parentLowerPath + "/" + lowerName
	}
	anchored := false
	for _, tok := range q.Tokens {
		if strings.ContainsRune(tok, '/') {
			trailingSlash := strings.HasSuffix(tok, "/")
			clean := strings.Trim(tok, "/")
			if clean == "" {
				anchored = true
				continue
			}
			if !strings.Contains(fullPath, clean) {
				return 0, false
			}
			if trailingSlash {
				// e.g. "docs/": match entries whose parent path includes "docs"
				if parentLowerPath == clean || strings.HasPrefix(parentLowerPath, clean+"/") || strings.Contains(parentLowerPath, "/"+clean+"/") || strings.HasSuffix(parentLowerPath, "/"+clean) {
					anchored = true
				}
			} else {
				lastSeg := clean[strings.LastIndexByte(clean, '/')+1:]
				if strings.Contains(lowerName, lastSeg) {
					anchored = true
				}
			}
		} else {
			inName := strings.Contains(lowerName, tok)
			if inName {
				anchored = true
			} else if !strings.Contains(parentLowerPath, tok) {
				return 0, false
			}
		}
	}
	if !anchored {
		return 0, false
	}
	score := 420
	if fullPath == strings.Trim(q.Text, "/") {
		score = 990
	} else if strings.HasSuffix(fullPath, strings.Trim(q.Text, "/")) {
		score = 720
	}
	return score - depth*6 - min(len(lowerName), 120)/2, true
}

func scoreSingleNameMatch(lowerName, tok, ext string, isDir bool, idx int) int {
	if lowerName == tok {
		if isDir {
			return 1015
		}
		return 1000
	}
	if !isDir && ext != "" {
		stemLen := len(lowerName) - len(ext) - 1
		if stemLen == len(tok) && strings.HasPrefix(lowerName, tok) {
			return 950
		}
	}
	if idx == 0 {
		if isDir {
			return 810
		}
		return 800
	}
	if isBoundary(lowerName, idx) {
		return 650
	}
	return 500
}

func isBoundary(s string, idx int) bool {
	if idx <= 0 {
		return true
	}
	prev := s[idx-1]
	switch prev {
	case ' ', '_', '-', '.', '/', '(', '[', '{':
		return true
	}
	// Treat ASCII <-> non-ASCII transitions (e.g. "2026情报") as boundaries.
	return (prev < 128) != (s[idx] < 128) || unicode.IsSpace(rune(prev))
}

type scoredHit struct {
	hit   Hit
	score int
	depth int
	mtime int64
}

func sortScoredHits(items []scoredHit, limit int) []Hit {
	if len(items) == 0 {
		return []Hit{}
	}
	slices.SortFunc(items, func(a, b scoredHit) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if a.depth != b.depth {
			return a.depth - b.depth
		}
		if a.mtime != b.mtime {
			if b.mtime > a.mtime {
				return 1
			}
			return -1
		}
		if len(a.hit.Name) != len(b.hit.Name) {
			return len(a.hit.Name) - len(b.hit.Name)
		}
		return strings.Compare(a.hit.Name, b.hit.Name)
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	out := make([]Hit, len(items))
	for i, it := range items {
		out[i] = it.hit
	}
	return out
}

// RankHits scores, sorts, and caps hits according to pq.
func RankHits(hits []Hit, pq ParsedQuery, limit int) []Hit {
	if len(hits) == 0 {
		return []Hit{}
	}
	if limit <= 0 {
		limit = maxHits
	}
	scored := make([]scoredHit, len(hits))
	for i, h := range hits {
		lowerName := toLowerReuse(h.Name)
		var parentLower string
		if len(h.Path) > 1 {
			parentLower = toLowerReuse(strings.Join(h.Path[:len(h.Path)-1], "/"))
		}
		var ext string
		if !h.Directory {
			ext = FileExt(lowerName)
		}
		depth := len(h.Path)
		score, ok := pq.MatchEntry(lowerName, parentLower, ext, h.Directory, h.Size, depth)
		if !ok {
			if h.Snippet != "" {
				score = 300 - depth*6 - min(len(lowerName), 120)/2
			} else {
				score = 100 - depth*6 - min(len(lowerName), 120)/2
			}
		} else if h.Snippet != "" {
			score += 50
		}
		scored[i] = scoredHit{
			hit:   h,
			score: score,
			depth: depth,
			mtime: h.Modified,
		}
	}
	return sortScoredHits(scored, limit)
}
