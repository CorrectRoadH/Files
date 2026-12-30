package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/CorrectRoadH/Files/internal/library"
	"github.com/CorrectRoadH/Files/plugins"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpTextLimit = 256 << 10
	mcpListLimit = 200
)

var (
	mcpSchemas  = mcp.NewSchemaCache()
	errMCPPath  = errors.New("access denied or invalid path")
	errMCPText  = errors.New("binary files are unsupported; use a UTF-8 text file or PDF")
	errMCPRange = errors.New("invalid read range; choose byte offsets or 1-based line numbers")
	errMCPBusy  = errors.New("server busy; retry later")
)

type mcpAccess struct {
	s        *server
	a        account
	settings mcpSettings
}

type mcpTarget struct {
	Path string `json:"path" jsonschema:"Path relative to the token account's root, using / separators"`
}

func addMCPTool[In, Out any](server *mcp.Server, name, description string, readOnly, destructive bool, handle func(context.Context, In) (Out, string, error)) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{
		ReadOnlyHint: readOnly, DestructiveHint: new(destructive), IdempotentHint: readOnly, OpenWorldHint: new(false),
	}}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, summary, err := handle(ctx, in)
		if err != nil {
			return nil, out, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: summary}}}, out, nil
	})
}

func (x mcpAccess) server() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "Files", Version: "1"}, &mcp.ServerOptions{SchemaCache: mcpSchemas})
	server.AddReceivingMiddleware(x.audit)
	addMCPTool(server, "list_directory", "List entries in an allowed directory.", true, false, x.list)
	addMCPTool(server, "search_files", "Search Files' index. Supports ext:, type: and optional text/PDF search.", true, false, x.search)
	addMCPTool(server, "read_file", "Read bounded UTF-8 text or extract PDF text.", true, false, x.read)
	addMCPTool(server, "stat_file", "Inspect file metadata, archive entries or compute SHA-256.", true, false, x.stat)
	if x.canWrite() {
		addMCPTool(server, "write_file", "Write a UTF-8 text file. Set overwrite explicitly to replace an existing file.", false, false, x.write)
		addMCPTool(server, "mkdir", "Create one directory under an existing parent.", false, false, x.mkdir)
		addMCPTool(server, "rename_file", "Rename a file or directory in its current parent.", false, false, x.rename)
		addMCPTool(server, "move_file", "Move a file or directory to a new path without overwriting.", false, false, x.move)
	}
	if x.canTrash() {
		addMCPTool(server, "trash_file", "Move a file or directory to the Files recycle bin.", false, true, x.trash)
	}
	server.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: "files:///{path}", Name: "File or directory"}, x.readResource)
	server.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: "files:///{+path}", Name: "Nested file or directory"}, x.readResource)
	return server
}

var mcpTokenInPath = regexp.MustCompile(`files_(mcp_)?[A-Z2-7]{26}`)

func mcpAuditPath(raw string) string {
	if len(raw) > 1024 {
		return "[path too long]"
	}
	return mcpTokenInPath.ReplaceAllString(raw, "[redacted]")
}

func (x mcpAccess) audit(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		var name, path, destination string
		switch req := req.(type) {
		case *mcp.CallToolRequest:
			if req.Params == nil {
				return result, err
			}
			switch req.Params.Name {
			case "list_directory", "search_files", "read_file", "stat_file", "write_file", "mkdir", "rename_file", "move_file", "trash_file":
				name = req.Params.Name
			default:
				name = "unknown_tool"
			}
			var args struct {
				Path        string `json:"path"`
				Destination string `json:"destination"`
				Name        string `json:"name"`
			}
			if json.Unmarshal(req.Params.Arguments, &args) == nil {
				path, destination = args.Path, args.Destination
				if name == "rename_file" && args.Name != "" {
					if end := strings.LastIndexByte(path, '/'); end >= 0 {
						destination = path[:end+1] + args.Name
					} else {
						destination = args.Name
					}
				}
			}
		case *mcp.ReadResourceRequest:
			if req.Params == nil {
				return result, err
			}
			name = "resources/read"
			if parsed, ok := mcpResourcePath(req.Params.URI); ok {
				path = parsed
			}
		default:
			return result, err
		}
		outcome := "success"
		call, _ := result.(*mcp.CallToolResult)
		if err != nil || (call != nil && call.IsError) {
			outcome = "error"
		}
		action := fmt.Sprintf("MCP %s path=%q destination=%q result=%s", name, mcpAuditPath(path), mcpAuditPath(destination), outcome)
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if auditErr := x.s.auth.RecordMCPActivity(auditCtx, x.a.Username, action); auditErr != nil {
			slog.Error("MCP activity recording failed", "tool", name)
		}
		return result, err
	}
}

func mcpPrefix(parts, prefix []string) bool {
	return len(prefix) <= len(parts) && slices.Equal(parts[:len(prefix)], prefix)
}

func (x mcpAccess) allowed(parts []string, action string) bool {
	if !x.a.allow(parts, action) {
		return false
	}
	if len(x.settings.AllowedRoots) == 0 {
		return true
	}
	full := slices.Concat(x.a.Root, parts)
	for _, allowed := range x.settings.AllowedRoots {
		if mcpPrefix(full, strings.Split(allowed, "/")) {
			return true
		}
	}
	return false
}

func (x mcpAccess) target(raw, action string) ([]string, error) {
	parts, ok := mcpPath(raw)
	if !ok || !x.allowed(parts, action) {
		return nil, errMCPPath
	}
	return parts, nil
}

func mcpFileError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("file or directory not found")
	case errors.Is(err, os.ErrExist):
		return errors.New("destination already exists")
	case errors.Is(err, os.ErrPermission), errors.Is(err, plugins.ErrDenied), errors.Is(err, plugins.ErrInvalid):
		return errMCPPath
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("operation canceled or timed out")
	default:
		return errors.New("file operation failed")
	}
}

type mcpEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
	Modified  int64  `json:"modified"`
	Extension string `json:"extension"`
}

func newMCPEntry(entry plugins.Entry) mcpEntry {
	var extension string
	if !entry.Directory {
		extension = library.FileExt(entry.Name)
	}
	return mcpEntry{entry.Name, entry.Directory, entry.Size, entry.Modified, extension}
}

type mcpListInput struct {
	Path   string `json:"path,omitempty" jsonschema:"Directory relative to the account root. Empty means the account root."`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum entries to return, up to 200"`
	Offset int    `json:"offset,omitempty" jsonschema:"Skip this many entries after sorting"`
	Sort   string `json:"sort,omitempty" jsonschema:"name (default), size, modified, or extension; prefix with - for descending"`
}

type mcpDirectory struct {
	Entries []mcpEntry `json:"entries"`
	Total   int        `json:"total"`
}

func (x mcpAccess) list(ctx context.Context, in mcpListInput) (mcpDirectory, string, error) {
	var out mcpDirectory
	parts, err := x.target(in.Path, "read")
	if err != nil {
		return out, "", err
	}
	limit, err := mcpLimit(in.Limit)
	if err != nil {
		return out, "", err
	}
	key := strings.TrimPrefix(in.Sort, "-")
	if !slices.Contains([]string{"", "name", "size", "modified", "extension"}, key) || in.Offset < 0 {
		return out, "", errors.New("invalid sort or offset")
	}
	entries, err := x.a.local.List(ctx, plugins.Input{Path: parts})
	if err != nil {
		return out, "", mcpFileError(err)
	}
	out.Entries = make([]mcpEntry, 0, len(entries))
	for _, entry := range entries {
		if x.allowed(appendCopy(parts, entry.Name), "read") {
			out.Entries = append(out.Entries, newMCPEntry(entry))
		}
	}
	slices.SortFunc(out.Entries, func(a, b mcpEntry) int {
		order := 0
		switch key {
		case "size":
			order = cmp.Compare(a.Size, b.Size)
		case "modified":
			order = cmp.Compare(a.Modified, b.Modified)
		case "extension":
			order = strings.Compare(a.Extension, b.Extension)
		}
		if order == 0 {
			order = strings.Compare(a.Name, b.Name)
		}
		if strings.HasPrefix(in.Sort, "-") {
			return -order
		}
		return order
	})
	out.Total = len(out.Entries)
	offset := min(in.Offset, out.Total)
	out.Entries = out.Entries[offset:min(offset+limit, out.Total)]
	return out, fmt.Sprintf("%d of %d entries.", len(out.Entries), out.Total), nil
}

func mcpLimit(limit int) (int, error) {
	if limit < 0 || limit > mcpListLimit {
		return 0, errors.New("limit must be between 1 and 200")
	}
	if limit == 0 {
		return 50, nil
	}
	return limit, nil
}

type mcpSearchInput struct {
	Query   string `json:"query" jsonschema:"Search keywords and optional filters such as ext:md,txt or type:pdf"`
	Path    string `json:"path,omitempty" jsonschema:"Optional directory prefix relative to the account root"`
	Content bool   `json:"content,omitempty" jsonschema:"Include indexed text and PDF content"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum results, up to 200"`
}

type mcpSearchOutput struct {
	Hits      []library.Hit `json:"hits"`
	Truncated bool          `json:"truncated"`
}

func (x mcpAccess) searchDirs(raw string, right string) ([][]string, error) {
	if raw != "" || len(x.settings.AllowedRoots) == 0 {
		path, err := x.target(raw, right)
		return [][]string{path}, err
	}
	var dirs [][]string
	for _, root := range x.settings.AllowedRoots {
		parts := strings.Split(root, "/")
		switch {
		case mcpPrefix(x.a.Root, parts):
			if x.a.allow(nil, right) {
				return [][]string{nil}, nil
			}
		case mcpPrefix(parts, x.a.Root):
			relative := parts[len(x.a.Root):]
			if x.a.allow(relative, right) && !slices.ContainsFunc(dirs, func(parent []string) bool {
				return mcpPrefix(relative, parent)
			}) {
				dirs = append(dirs, relative)
			}
		}
	}
	return dirs, nil
}

func (x mcpAccess) search(ctx context.Context, in mcpSearchInput) (mcpSearchOutput, string, error) {
	out := mcpSearchOutput{Hits: []library.Hit{}}
	if _, err := library.ParseQuery(in.Query); err != nil {
		return out, "", errors.New("invalid search query")
	}
	limit, err := mcpLimit(in.Limit)
	if err != nil {
		return out, "", err
	}
	right := "read"
	if in.Content {
		right = "download"
		release, ok := x.s.acquireHeavySlot()
		if !ok {
			return out, "", errMCPBusy
		}
		defer release()
	}
	dirs, err := x.searchDirs(in.Path, right)
	if err != nil {
		return out, "", err
	}
	for _, dir := range dirs {
		res, err := x.s.searchIndex.Search(ctx, x.a.local.root, library.SearchOptions{
			RootPrefix: x.a.Root, Dir: dir, Query: in.Query, Content: in.Content,
			Allow: x.a.searchAllow(in.Content), Limit: max(1, limit-len(out.Hits)),
		})
		if errors.Is(err, os.ErrNotExist) && in.Path == "" {
			continue
		}
		if err != nil {
			return out, "", mcpFileError(err)
		}
		for _, hit := range res.Hits {
			if !x.allowed(hit.Path, right) {
				continue
			}
			if len(out.Hits) == limit {
				out.Truncated = true
				break
			}
			out.Hits = append(out.Hits, hit)
		}
		out.Truncated = out.Truncated || res.Truncated
		if len(out.Hits) == limit && out.Truncated {
			break
		}
	}
	return out, fmt.Sprintf("%d matches.", len(out.Hits)), nil
}

type mcpReadInput struct {
	Path      string `json:"path" jsonschema:"File path relative to the account root"`
	StartLine int    `json:"startLine,omitempty" jsonschema:"First line to return, 1-based"`
	EndLine   int    `json:"endLine,omitempty" jsonschema:"Last line to return, inclusive"`
	Offset    *int64 `json:"offset,omitempty" jsonschema:"Byte offset, on a UTF-8 character boundary"`
	MaxBytes  *int   `json:"maxBytes,omitempty" jsonschema:"Maximum UTF-8 bytes to return, up to 262144"`
}

type mcpText struct {
	Text       string `json:"text"`
	Truncated  bool   `json:"truncated"`
	NextOffset *int64 `json:"nextOffset,omitempty"`
}

func mcpReadLines(ctx context.Context, r io.Reader, start, end int) ([]byte, bool, error) {
	reader := bufio.NewReader(r)
	out := make([]byte, 0, 4096)
	for line := 1; end == 0 || line <= end; {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		part, err := reader.ReadSlice('\n')
		if line >= start {
			if len(part) > mcpTextLimit-len(out) {
				return append(out, part[:mcpTextLimit-len(out)]...), true, nil
			}
			out = append(out, part...)
		}
		switch err {
		case io.EOF:
			return out, false, nil
		case bufio.ErrBufferFull:
			continue
		case nil:
			line++
		default:
			return nil, false, err
		}
	}
	return out, false, nil
}

func mcpValidText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, b := range data {
		if b < 32 && b != '\t' && b != '\n' && b != '\r' && b != '\f' {
			return false
		}
	}
	return true
}

func mcpTrimPartialRune(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	start := len(data) - 1
	for start > 0 && len(data)-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}
	if !utf8.FullRune(data[start:]) {
		return data[:start]
	}
	return data
}

func (x mcpAccess) read(ctx context.Context, in mcpReadInput) (mcpText, string, error) {
	var out mcpText
	parts, err := x.target(in.Path, "download")
	if err != nil {
		return out, "", err
	}
	lines := in.StartLine != 0 || in.EndLine != 0
	if in.StartLine < 0 || in.EndLine < 0 || (in.EndLine != 0 && in.EndLine < in.StartLine) ||
		(lines && (in.Offset != nil || in.MaxBytes != nil)) ||
		(in.Offset != nil && *in.Offset < 0) ||
		(in.MaxBytes != nil && (*in.MaxBytes < 1 || *in.MaxBytes > mcpTextLimit)) {
		return out, "", errMCPRange
	}
	f, entry, err := x.a.local.open(parts)
	if err != nil {
		return out, "", mcpFileError(err)
	}
	defer f.Close()

	var source io.ReaderAt = f
	size := entry.Size
	if library.FileExt(entry.Name) == "pdf" {
		release, ok := x.s.acquireHeavySlot()
		if !ok {
			return out, "", errMCPBusy
		}
		defer release()
		txt, err := library.ReadPDFText(ctx, f, size)
		if err != nil {
			return out, "", err
		}
		source, size = strings.NewReader(txt), int64(len(txt))
	}
	prefix := make([]byte, min(size, 4096))
	if _, err := source.ReadAt(prefix, 0); err != nil && err != io.EOF {
		return out, "", mcpFileError(err)
	}
	if int64(len(prefix)) < size {
		prefix = mcpTrimPartialRune(prefix)
	}
	if !mcpValidText(prefix) {
		return out, "", errMCPText
	}

	var data []byte
	if lines {
		const maxLineScan = 32 << 20
		lineReader := io.NewSectionReader(source, 0, min(size, maxLineScan))
		data, out.Truncated, err = mcpReadLines(ctx, lineReader, max(1, in.StartLine), in.EndLine)
		if lineReader.Size() < size {
			pos, _ := lineReader.Seek(0, io.SeekCurrent)
			out.Truncated = out.Truncated || pos == lineReader.Size()
		}
	} else {
		var offset int64
		limit := mcpTextLimit
		if in.Offset != nil {
			offset = *in.Offset
		}
		if in.MaxBytes != nil {
			limit = *in.MaxBytes
		}
		if offset > size {
			return out, "", errMCPRange
		}
		length := min(size-offset, int64(limit))
		data = make([]byte, length)
		var n int
		n, err = source.ReadAt(data, offset)
		data = data[:n]
		if err == io.EOF {
			err = nil
		}
		if offset < size && len(data) > 0 && !utf8.RuneStart(data[0]) {
			return out, "", errMCPRange
		}
		out.Truncated = offset+int64(len(data)) < size
		if out.Truncated {
			data = mcpTrimPartialRune(data)
			if len(data) == 0 {
				return out, "", errors.New("maxBytes is too small for the next UTF-8 character")
			}
			out.NextOffset = new(offset + int64(len(data)))
		}
	}
	if err != nil {
		return out, "", mcpFileError(err)
	}
	if out.Truncated {
		data = mcpTrimPartialRune(data)
	}
	if !mcpValidText(data) {
		return out, "", errMCPText
	}
	out.Text = string(data)
	return out, fmt.Sprintf("Read %d UTF-8 bytes.", len(data)), nil
}

type mcpStatInput struct {
	Path   string `json:"path" jsonschema:"File or directory path relative to the account root"`
	SHA256 bool   `json:"sha256,omitempty" jsonschema:"Compute SHA-256 for a file of at most 64 MiB"`
}

type mcpStat struct {
	Entry            mcpEntry               `json:"entry"`
	SHA256           string                 `json:"sha256,omitempty"`
	Archive          []library.ArchiveEntry `json:"archive,omitempty"`
	ArchiveTruncated bool                   `json:"archiveTruncated,omitempty"`
	ArchiveError     string                 `json:"archiveError,omitempty"`
}

func (x mcpAccess) stat(ctx context.Context, in mcpStatInput) (mcpStat, string, error) {
	var out mcpStat
	parts, err := x.target(in.Path, "read")
	if err != nil {
		return out, "", err
	}
	if len(parts) == 0 {
		info, err := x.a.local.root.Stat(".")
		if err != nil {
			return out, "", mcpFileError(err)
		}
		out.Entry = mcpEntry{Name: ".", Directory: true, Modified: info.ModTime().UnixMilli()}
	} else {
		entry, err := x.a.local.stat(parts)
		if err != nil {
			return out, "", mcpFileError(err)
		}
		out.Entry = newMCPEntry(entry)
	}
	name := strings.ToLower(out.Entry.Name)
	isArchive := !out.Entry.Directory && slices.ContainsFunc([]string{".zip", ".tar", ".tar.gz", ".tgz"}, func(ext string) bool {
		return strings.HasSuffix(name, ext)
	})
	if in.SHA256 || isArchive && x.allowed(parts, "download") {
		if !x.allowed(parts, "download") {
			return out, "", errMCPPath
		}
		release, ok := x.s.acquireHeavySlot()
		if !ok {
			return out, "", errMCPBusy
		}
		defer release()
	}
	if in.SHA256 {
		if out.Entry.Directory || out.Entry.Size > 64<<20 {
			return out, "", errors.New("SHA-256 requires a regular file of at most 64 MiB")
		}
		f, entry, err := x.a.local.open(parts)
		if err != nil {
			return out, "", mcpFileError(err)
		}
		defer f.Close()
		h := sha256.New()
		n, err := copyWithContext(ctx, h, io.LimitReader(f, (64<<20)+1))
		if err != nil || n != entry.Size || n > 64<<20 {
			return out, "", errors.New("file changed or exceeded the SHA-256 size limit")
		}
		out.SHA256 = hex.EncodeToString(h.Sum(nil))
	}
	if isArchive && x.allowed(parts, "download") {
		if out.Entry.Size > 64<<20 {
			out.ArchiveError = "archive preview is limited to 64 MiB"
		} else {
			previewCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			entries, err := library.Archive(previewCtx, x.a.local.root, parts)
			if err != nil {
				out.ArchiveError = "archive preview unavailable"
			} else {
				out.Archive = entries[:min(len(entries), mcpListLimit)]
				out.ArchiveTruncated = len(entries) > len(out.Archive)
			}
		}
	}
	return out, "Metadata for " + out.Entry.Name + ".", nil
}

func mcpResourcePath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "files" || !strings.HasPrefix(uri, "files:///") ||
		u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(uri, "#") {
		return "", false
	}
	return strings.TrimPrefix(u.Path, "/"), true
}

func (x mcpAccess) readResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	raw, ok := mcpResourcePath(req.Params.URI)
	if !ok {
		return nil, mcp.ResourceNotFoundError(req.Params.URI)
	}
	parts, err := x.target(raw, "read")
	if err != nil {
		return nil, mcp.ResourceNotFoundError(req.Params.URI)
	}
	directory := len(parts) == 0
	if !directory {
		entry, err := x.a.local.stat(parts)
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		directory = entry.Directory
	}
	content := &mcp.ResourceContents{URI: req.Params.URI}
	if directory {
		out, _, err := x.list(ctx, mcpListInput{Path: raw, Limit: mcpListLimit})
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		text, _ := json.Marshal(out)
		content.Text = string(text)
		content.MIMEType = "application/json"
	} else {
		out, _, err := x.read(ctx, mcpReadInput{Path: raw})
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		content.Text = out.Text
		content.MIMEType = "text/plain"
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{content}}, nil
}
