package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/plugins"
	"github.com/CorrectRoadH/Files/plugins/sdk"
	"golang.org/x/sys/unix"
)

const jobsSchema = `CREATE TABLE IF NOT EXISTS files_jobs (
 id TEXT NOT NULL PRIMARY KEY, username TEXT NOT NULL REFERENCES files_accounts(username) ON DELETE CASCADE,
 created BIGINT NOT NULL, data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS files_jobs_owner ON files_jobs(username,created);`

type report func(int, string)

// part maps progress within one item onto its parent batch.
func (r report) part(index, count int) report {
	if r == nil || count <= 1 {
		return r
	}
	return func(pct int, msg string) { r((index*100+min(pct, 99))/count, msg) }
}

type job struct {
	ID        string      `json:"id"`
	Label     string      `json:"label"`
	Status    string      `json:"status"`
	Created   int64       `json:"created"`
	Progress  int         `json:"progress"`
	Message   string      `json:"message"`
	Result    *sdk.Result `json:"result,omitempty"`
	HasResult bool        `json:"hasResult,omitempty"`
	Output    []string    `json:"output,omitempty"`
	Retry     bool        `json:"retry"`
	Plugin    string      `json:"plugin,omitempty"`
}
type jobRequest struct {
	Invocation    *invocation     `json:"invocation,omitempty"`
	ApprovedInput bool            `json:"approvedInput,omitempty"`
	Remote        *remoteTransfer `json:"remote,omitempty"`
	Operation     string          `json:"operation,omitempty"`
	Paths         [][]string      `json:"paths,omitempty"`
	Destination   []string        `json:"destination,omitempty"`
	Versions      []string        `json:"versions,omitempty"`
	Root          []string        `json:"root"`
	Completed     int             `json:"completed"`
}
type jobRecord struct {
	Job     job        `json:"job"`
	Request jobRequest `json:"request"`
}

// List-only fields are derived after records has checked the account and roots.
// Never serialize the invocation, provider profile, versions or request itself.
type jobListing struct {
	job
	Operation string   `json:"operation,omitempty"`
	Source    []string `json:"source,omitempty"`
	Target    []string `json:"target,omitempty"`
	Completed int      `json:"completed,omitempty"`
	Total     int      `json:"total,omitempty"`
}

func (r jobRequest) destinationProblem() string {
	if r.Remote != nil || (r.Operation != "move" && r.Operation != "import") || r.Completed < 0 || r.Completed >= len(r.Paths) {
		return ""
	}
	src := r.Paths[r.Completed]
	if len(src) == 0 {
		return ""
	}
	if r.Operation == "move" && slices.Equal(src[:len(src)-1], r.Destination) {
		return "源项目已在目标文件夹中"
	}
	if len(r.Destination) >= len(src) && slices.Equal(r.Destination[:len(src)], src) {
		return "目标不能是源文件夹本身或其子目录"
	}
	return ""
}

func (r jobRecord) listing() jobListing {
	req := r.Request
	out := jobListing{job: r.Job, Operation: req.Operation, Completed: req.Completed, Total: len(req.Paths)}
	if len(req.Paths) == 0 {
		return out
	}
	out.Source = req.Paths[min(max(0, req.Completed), len(req.Paths)-1)]
	if req.Operation != "trash" && len(out.Source) > 0 {
		out.Target = appendCopy(req.Destination, out.Source[len(out.Source)-1])
	}
	return out
}

type currentJob struct {
	user, plugin string
	cancel       context.CancelFunc
}
type jobQueue struct {
	mu      sync.Mutex
	slots   chan struct{}
	running map[string]currentJob
	db      *sql.DB
}

func newJobQueue(db *sql.DB) *jobQueue {
	return &jobQueue{db: db, slots: make(chan struct{}, 3), running: make(map[string]currentJob)}
}
func (q *jobQueue) revoke(user, plugin string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, c := range q.running {
		if c.user == user && c.plugin == plugin {
			c.cancel()
		}
	}
}
func (q *jobQueue) save(ctx context.Context, user string, rec jobRecord, create bool) error {
	b, e := json.Marshal(rec)
	if e != nil || len(b) > 1<<20 {
		return plugins.ErrInvalid
	}
	if create {
		_, e = q.db.ExecContext(ctx, "INSERT INTO files_jobs VALUES($1,$2,$3,$4)", rec.Job.ID, user, rec.Job.Created, string(b))
	} else {
		_, e = q.db.ExecContext(ctx, "UPDATE files_jobs SET data=$1 WHERE id=$2 AND username=$3", string(b), rec.Job.ID, user)
	}
	return e
}

func (q *jobQueue) records(ctx context.Context, a account) ([]jobRecord, error) {
	q.mu.Lock()
	liveBefore := make(map[string]struct{}, len(q.running))
	for id := range q.running {
		liveBefore[id] = struct{}{}
	}
	q.mu.Unlock()

	rows, e := q.db.QueryContext(ctx, "SELECT data FROM files_jobs WHERE username=$1 ORDER BY created DESC,id DESC LIMIT 80", a.Username)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []jobRecord{}
	var suspectLive []int
	for rows.Next() {
		var raw string
		var r jobRecord
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if json.Unmarshal([]byte(raw), &r) != nil || !slices.Equal(a.Root, r.Request.Root) {
			continue
		}
		if (r.Job.Plugin != "" || r.Request.Remote != nil) && !a.adminBrowser() {
			continue
		}
		if r.Request.Remote != nil {
			if r.Request.Remote.Direction == "to-local" && (!a.allow(r.Request.Destination, "read") || !a.allow(r.Job.Output, "read")) {
				continue
			}
			if r.Request.Remote.Direction == "from-local" && slices.ContainsFunc(r.Request.Paths, func(path []string) bool { return !a.allow(path, "read") }) {
				continue
			}
		} else if !a.allow(r.Request.Destination, "read") || !a.allow(r.Job.Output, "read") || slices.ContainsFunc(r.Request.Paths, func(path []string) bool { return !a.allow(path, "read") }) {
			continue
		}
		if _, live := liveBefore[r.Job.ID]; !live && (r.Job.Status == "queued" || r.Job.Status == "running") {
			suspectLive = append(suspectLive, len(out))
		}
		// Older records can have a generic failure for a provably invalid move.
		if r.Job.Status == "failed" && r.Job.Message == "操作失败，请检查文件和权限" {
			if problem := r.Request.destinationProblem(); problem != "" {
				r.Job.Message, r.Job.Retry = problem, false
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(suspectLive) > 0 {
		q.mu.Lock()
		for _, idx := range suspectLive {
			if _, live := q.running[out[idx].Job.ID]; !live {
				// Replaying a partially committed mutation after an unclean shutdown
				// could target a new file. Let the owner inspect and retry explicitly.
				out[idx].Job.Status = "interrupted"
				out[idx].Job.Message = "服务中断，请核对已完成的项目"
				out[idx].Job.Retry = true
			}
		}
		q.mu.Unlock()
	}
	return out, nil
}
func (s *server) queuePlugin(a account, in invocation, label string) (string, error) {
	return s.enqueue(a, label, jobRequest{Invocation: &in, Root: a.Root})
}
func (s *server) queuePluginApproved(a account, in invocation, label string) (string, error) {
	return s.enqueue(a, label, jobRequest{Invocation: &in, ApprovedInput: true, Root: a.Root})
}
func (s *server) enqueue(a account, label string, input jobRequest) (string, error) {
	q := s.jobs
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, c := range q.running {
		if c.user == a.Username {
			n++
		}
	}
	if n >= 12 || len(q.running) >= 64 {
		return "", plugins.ErrQuota
	}
	j := job{ID: randomID(), Label: label, Created: time.Now().UnixMilli(), Status: "queued"}
	if input.Invocation != nil {
		if !a.adminBrowser() || (input.Invocation.Input != "" && !input.ApprovedInput) {
			return "", plugins.ErrDenied
		}
		j.Plugin = input.Invocation.Plugin
	}
	if input.Remote != nil {
		if !a.adminBrowser() {
			return "", plugins.ErrDenied
		}
		j.Plugin = input.Remote.Provider
	}
	rec := jobRecord{Job: j, Request: input}
	if e := q.save(s.ctx, a.Username, rec, true); e != nil {
		return "", e
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Minute)
	q.running[j.ID] = currentJob{a.Username, j.Plugin, cancel}
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		defer cancel()
		s.process(ctx, a.Username, &rec)
	}()
	return j.ID, nil
}

// The caller holds q.mu, so jobs cannot enter or leave the live set while
// selecting old records. A long-running job may predate many finished jobs.
func (q *jobQueue) pruneLocked(user string) {
	rows, err := q.db.Query("SELECT id FROM files_jobs WHERE username=$1 ORDER BY created DESC,id DESC LIMIT 1000 OFFSET 64", user)
	if err != nil {
		return
	}
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return
		}
		if _, live := q.running[id]; !live {
			stale = append(stale, id)
		}
	}
	rows.Close()
	for _, id := range stale {
		_, _ = q.db.Exec("DELETE FROM files_jobs WHERE username=$1 AND id=$2", user, id)
	}
}

func (s *server) process(ctx context.Context, user string, rec *jobRecord) {
	q, j, input := s.jobs, &rec.Job, &rec.Request
	defer func() {
		q.mu.Lock()
		delete(q.running, j.ID)
		q.pruneLocked(user)
		q.mu.Unlock()
	}()
	var last time.Time
	var progress report = func(percent int, msg string) {
		if percent < 0 || percent > 100 || len(msg) > 512 {
			return
		}
		j.Progress, j.Message = percent, msg
		if time.Since(last) > 200*time.Millisecond {
			_ = q.save(ctx, user, *rec, false)
			last = time.Now()
		}
	}
	run := func() error {
		select {
		case q.slots <- struct{}{}:
			defer func() { <-q.slots }()
		case <-ctx.Done():
			return ctx.Err()
		}
		j.Status = "running"
		if len(input.Paths) > 0 {
			j.Progress = 100 * input.Completed / len(input.Paths)
		}
		if e := q.save(ctx, user, *rec, false); e != nil {
			return e
		}
		if input.Remote != nil {
			return s.runRemoteTransfer(ctx, user, rec, progress)
		}
		if input.Invocation != nil {
			p, e := s.auth.Lookup(ctx, user)
			if e != nil || !p.Admin || !slices.Equal(input.Root, p.Root) {
				return plugins.ErrDenied
			}
			a, e := s.scope(p)
			if e != nil {
				return e
			}
			defer a.local.root.Close()
			out, e := s.execute(ctx, a, *input.Invocation, progress)
			if e != nil {
				logPluginFailure(e)
				return e
			}
			raw, _ := json.Marshal(out.Result)
			if len(raw) > 256<<10 || out.Result.Password || out.Result.Prompt != "" || out.Result.Enqueue != nil {
				return plugins.ErrInvalid
			}
			j.Result = &out.Result
			return nil
		}
		for i := input.Completed; i < len(input.Paths); i++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			p, e := s.auth.Lookup(ctx, user)
			if e != nil || !slices.Equal(input.Root, p.Root) {
				return plugins.ErrDenied
			}
			a, e := s.scope(p)
			if e != nil {
				return e
			}
			path := input.Paths[i]
			if !a.allow(path, "read") {
				a.local.root.Close()
				return plugins.ErrDenied
			}
			var item plugins.Entry
			var ev pendingEvent
			if input.Operation == "move" {
				item, e = a.local.stat(path)
				if e == nil && (i >= len(input.Versions) || item.Version != input.Versions[i]) {
					e = plugins.ErrStale
				}
				dest := appendCopy(input.Destination, item.Name)
				if e == nil && !a.canMutate("move", item, path, dest) {
					e = plugins.ErrDenied
				}
				if e == nil {
					if e = a.local.moveWithProgress(ctx, path, dest, input.Versions[i], &s.mutations, progress.part(i, len(input.Paths))); e == nil {
						ev = pendingEvent{kind: "moved", path: path, to: dest}
					}
				}
			} else if input.Operation == "import" {
				item, e = a.local.stat(path)
				if e == nil && (i >= len(input.Versions) || item.Version != input.Versions[i]) {
					e = plugins.ErrStale
				}
				if e == nil && !a.canMutate("import", item, path, input.Destination) {
					e = plugins.ErrDenied
				}
				if e == nil {
					wantVer := input.Versions[i]
					if e = a.local.copyToWithLock(ctx, item, path, input.Destination, item.Name, &s.mutations, progress.part(i, len(input.Paths)), func() error {
						cur, stErr := a.local.stat(path)
						if stErr != nil || cur.Version != wantVer {
							return plugins.ErrStale
						}
						return nil
					}, nil); e == nil {
						ev = pendingEvent{kind: "created", path: appendCopy(input.Destination, item.Name)}
					}
				}
			} else {
				s.mutations.Lock()
				item, e = a.local.stat(path)
				if e == nil && (i >= len(input.Versions) || item.Version != input.Versions[i]) {
					e = plugins.ErrStale
				}
				dest := input.Destination
				if e == nil {
					ev, e = s.mutate(ctx, a, input.Operation, path, dest)
				}
				s.mutations.Unlock()
			}
			if e == nil && ev.kind != "" {
				s.fileEvent(a, ev.kind, ev.path, ev.to)
			}
			a.local.root.Close()
			if e != nil {
				return e
			}
			input.Completed = i + 1
			if input.Operation != "trash" {
				j.Output = appendCopy(input.Destination, item.Name)
			}
			progress(100*(i+1)/len(input.Paths), item.Name)
			if e = q.save(context.Background(), user, *rec, false); e != nil {
				return e
			}
		}
		return nil
	}
	e := run()
	event := "jobCompleted"
	j.Status, j.Progress, j.Message = "done", 100, "已完成"
	if e != nil {
		log.Printf("job failed id=%s op=%s err=%v", j.ID, input.Operation, e)
		j.Status, j.Message, j.Retry, event = "failed", "操作失败，请检查文件和权限", true, "jobFailed"
		if len(input.Paths) > 0 {
			j.Progress = input.Completed * 100 / len(input.Paths)
		} else {
			j.Progress = 0
		}
		switch {
		case errors.Is(e, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			j.Message = "任务超时，请检查连接或分批处理"
		case errors.Is(e, context.Canceled) || ctx.Err() != nil:
			j.Status = "cancelled"
			j.Message = "已取消，已完成的项目保留"
		case errors.Is(e, fs.ErrExist):
			j.Message = "目标有同名项目，未覆盖"
		case errors.Is(e, errIncompleteCopy):
			j.Message = errIncompleteCopy.Error()
		case errors.Is(e, plugins.ErrStale):
			j.Message = "文件或插件版本已改变，请重新选择"
			j.Retry = false
		case errors.Is(e, fs.ErrPermission) || errors.Is(e, plugins.ErrDenied):
			j.Message = "权限不足，无法完成此操作"
		case errors.Is(e, fs.ErrNotExist):
			j.Message = "源文件或目标目录不存在"
		case errors.Is(e, unix.ENOSPC):
			j.Message = "目标存储空间不足"
		case errors.Is(e, unix.EROFS):
			j.Message = "目标目录为只读，无法写入"
		case errors.Is(e, unix.ENOTDIR):
			j.Message = "路径中有一项不是文件夹"
		case errors.Is(e, unix.ENAMETOOLONG):
			j.Message = "文件名或路径过长"
		case errors.Is(e, unix.EIO):
			j.Message = "存储设备读写失败"
		case errors.Is(e, plugins.ErrInvalid):
			j.Message = "任务参数或路径无效，请重新选择"
			j.Retry = false
			if problem := input.destinationProblem(); problem != "" {
				j.Message = problem
			}
		case input.Remote != nil:
			j.Message = "远程传输失败，请检查连接、挂载状态和访问权限"
		case input.Invocation != nil:
			j.Message = "插件执行失败，请检查插件设置和输入"
		}
	}
	_ = q.save(context.Background(), user, *rec, false)
	if p, err := s.auth.Lookup(s.ctx, user); err == nil && p.Admin {
		s.emit(user, event, map[string]any{"type": event, "job": j.ID, "action": j.Label})
	}
}
func (a account) canQueue(req jobRequest, path []string, item plugins.Entry) bool {
	dest := req.Destination
	if req.Operation == "move" {
		dest = appendCopy(dest, item.Name)
	}
	return a.canMutate(req.Operation, item, path, dest)
}

func (s *server) jobAPI(w http.ResponseWriter, r *http.Request, a account) {
	if a.Token {
		deny(w)
		return
	}
	var in struct {
		ID          string
		IDs         []string
		Operation   string
		Paths       [][]string
		Destination []string
		Provider    string
		LocationID  string
		Revision    string
		Summary     bool
		History     bool
	}
	if !decode(r, &in) {
		badInput(w)
		return
	}
	op := r.PathValue("action")
	q := s.jobs
	if op == "submit" {
		if in.Operation == "remote-to-local" || in.Operation == "local-to-remote" {
			if !a.adminBrowser() || a.Conservative() {
				deny(w)
				return
			}
			if in.Provider == "" || in.LocationID == "" || in.Revision == "" || len(in.Paths) == 0 || len(in.Paths) > 500 {
				badInput(w)
				return
			}
			direction := "to-local"
			if in.Operation == "local-to-remote" {
				direction = "from-local"
			}
			rt := remoteTransfer{
				Direction:  direction,
				Provider:   in.Provider,
				LocationID: in.LocationID,
				Revision:   in.Revision,
			}
			p, baseIn, kind, _, release, err := s.resolveRemoteJob(r.Context(), a, rt)
			if err != nil {
				pluginFailure(w, a.adminBrowser(), err)
				return
			}
			release()
			locLabel := p.Name
			if locs, err := s.apps.Data(a.Username, p.ID, in.Revision).Locations(r.Context()); err == nil {
				for _, l := range locs {
					if l.ID == in.LocationID && l.Label != "" {
						locLabel = l.Label
						break
					}
				}
			}
			if direction == "to-local" {
				if !a.allow(in.Destination, "write") {
					deny(w)
					return
				}
				for _, path := range in.Paths {
					if len(path) == 0 || !plugins.ValidPath(path) {
						badInput(w)
						return
					}
				}
			} else {
				if !plugins.ValidPath(in.Destination) {
					badInput(w)
					return
				}
				for _, path := range in.Paths {
					if len(path) == 0 || !a.allow(path, "download") {
						deny(w)
						return
					}
					if _, err := a.local.stat(path); err != nil {
						badInput(w)
						return
					}
					if kind != "vault" && !plugins.CanMutateRemotePath(kind, baseIn.Profile, appendCopy(in.Destination, path[len(path)-1])) {
						fail(w, 400, "请先进入具体的共享目录再复制文件")
						return
					}
				}
			}
			label := "从 " + locLabel + " 复制 · " + in.Paths[0][len(in.Paths[0])-1]
			if direction == "from-local" {
				label = "复制到 " + locLabel + " · " + in.Paths[0][len(in.Paths[0])-1]
			}
			if len(in.Paths) > 1 {
				label += " 等"
			}
			req := jobRequest{
				Remote:      &rt,
				Operation:   in.Operation,
				Paths:       in.Paths,
				Destination: in.Destination,
				Root:        a.Root,
			}
			id, e := s.enqueue(a, label, req)
			if e != nil {
				pluginFailure(w, a.adminBrowser(), e)
				return
			}
			send(w, 202, map[string]string{"id": id})
			return
		}
		labels := map[string]string{"move": "移动", "import": "复制", "trash": "移入回收站"}
		if labels[in.Operation] == "" || len(in.Paths) == 0 || len(in.Paths) > 500 || !a.allow(in.Destination, "read") {
			badInput(w)
			return
		}
		req := jobRequest{Operation: in.Operation, Paths: in.Paths, Destination: in.Destination, Root: a.Root}
		for i, path := range in.Paths {
			if !a.allow(path, "read") || len(path) == 0 {
				deny(w)
				return
			}
			for _, other := range in.Paths[:i] {
				n := min(len(path), len(other))
				if slices.Equal(path[:n], other[:n]) {
					badInput(w)
					return
				}
			}
			st, e := a.local.stat(path)
			if e != nil {
				badInput(w)
				return
			}
			if !a.canQueue(req, path, st) {
				deny(w)
				return
			}
			req.Versions = append(req.Versions, st.Version)
		}
		id, e := s.enqueue(a, labels[in.Operation]+" · "+in.Paths[0][len(in.Paths[0])-1], req)
		if e != nil {
			pluginFailure(w, a.adminBrowser(), e)
			return
		}
		send(w, 202, map[string]string{"id": id})
		return
	}
	records, e := q.records(r.Context(), a)
	if e != nil {
		result(w, nil, e)
		return
	}
	// Only remove the completed records the user actually confirmed. Jobs
	// finishing between the confirmation and this request stay in history.
	if op == "dismiss" && in.IDs != nil {
		if len(in.IDs) == 0 || len(in.IDs) > 80 || in.ID != "" {
			badInput(w)
			return
		}
		args := []any{a.Username}
		var marks []string
		for _, rec := range records {
			if rec.Job.Status == "done" && slices.Contains(in.IDs, rec.Job.ID) {
				args = append(args, rec.Job.ID)
				marks = append(marks, "$"+strconv.Itoa(len(args)))
			}
		}
		if len(marks) != len(in.IDs) {
			fail(w, 409, "任务列表已变化，请刷新后重试")
			return
		}
		_, e = s.db.ExecContext(r.Context(), "DELETE FROM files_jobs WHERE username=$1 AND id IN ("+strings.Join(marks, ",")+")", args...)
		result(w, true, e)
		return
	}
	list := []jobListing{}
	for _, rec := range records {
		j := rec.Job
		if op == "list" {
			if in.History || len(list) < 40 || j.Status == "running" || j.Status == "queued" {
				row := rec.listing()
				row.HasResult = j.Result != nil
				if in.Summary {
					row.Result = nil
				}
				list = append(list, row)
			}
			continue
		}
		if in.ID != j.ID {
			continue
		}
		switch op {
		case "result":
			if j.Result == nil || rec.Request.Invocation == nil || !a.adminBrowser() {
				deny(w)
				return
			}
			// The historical result remains available even if its inputs moved.
			// Only offer follow-up commands for the exact original selection.
			inv := rec.Request.Invocation
			items, _ := a.selection(*inv)
			send(w, 200, map[string]any{"result": j.Result, "items": items, "directory": inv.Directory})
			return
		case "cancel":
			q.mu.Lock()
			if c, ok := q.running[in.ID]; ok && c.user == a.Username {
				c.cancel()
			}
			q.mu.Unlock()
			send(w, 200, true)
			return
		case "retry":
			if !j.Retry {
				badInput(w)
				return
			}
			req := rec.Request
			if req.Remote != nil {
				if !a.adminBrowser() || a.Conservative() {
					deny(w)
					return
				}
				if req.Remote.Direction == "to-local" && !a.allow(req.Destination, "write") {
					deny(w)
					return
				}
				if req.Remote.Direction == "from-local" {
					for i, path := range req.Paths {
						if i < req.Completed {
							continue
						}
						if !a.allow(path, "download") {
							deny(w)
							return
						}
						if _, err := a.local.stat(path); err != nil {
							pluginFailure(w, a.adminBrowser(), plugins.ErrStale)
							return
						}
					}
				}
			} else {
				for i, path := range req.Paths {
					if i < req.Completed {
						continue
					}
					st, err := a.local.stat(path)
					if err != nil || i >= len(req.Versions) || st.Version != req.Versions[i] {
						pluginFailure(w, a.adminBrowser(), plugins.ErrStale)
						return
					}
					if !a.canQueue(req, path, st) {
						deny(w)
						return
					}
				}
			}
			id, e := s.enqueue(a, j.Label, req)
			if errors.Is(e, plugins.ErrQuota) {
				fail(w, 429, "任务队列已满，请稍后重试")
				return
			}
			if e != nil {
				pluginFailure(w, a.adminBrowser(), e)
				return
			}
			send(w, 202, map[string]string{"id": id})
			return
		case "dismiss":
			if j.Status == "running" || j.Status == "queued" {
				badInput(w)
				return
			}
			_, e = s.db.ExecContext(r.Context(), "DELETE FROM files_jobs WHERE id=$1 AND username=$2", in.ID, a.Username)
			result(w, true, e)
			return
		}
	}
	if op == "list" {
		send(w, 200, list)
		return
	}
	fail(w, 404, "任务不存在")
}
