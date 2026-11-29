# Files attached to a task: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Agents hand over deliverable files through `report_done(files: [...])`; foreman copies them as a snapshot, and the user sees them (preview) and downloads them from the task modal.

**Architecture:** New table `task_files` (migration 024) + a small package `internal/taskfiles` that safely copies a file from the project's folders (os.OpenRoot). `team.AttachFiles` (like `LeaveForUser`) is called by MCP after a successful `report_done`. Web: `GET /api/tasks/{id}/files`, `GET /api/task-files/{id}` (serving shared with `serveFile`), `attachments` on the card on the board. UI: new module `task-files.js` and the Files tab in the modal.

**Tech Stack:** Go 1.24+ (os.OpenRoot), SQLite (modernc), JS vanilla (module ES).

**Spec:** `docs/superpowers/specs/2026-10-08-foreman-task-files-design.md`

## Global Constraints

- Everything the user sees and the texts for agents are in English; code comments in Romanian.
- `go vet ./...` and `go build -race ./...` pass; `go test ./...` passes.
- JS: copy the file as `.mjs` and run `node --check` (on `.js` it does not catch the errors).
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- Max 20 files per `report_done`, each path 1-500 characters; max 50 MB per file.
- Only files from the project's folders (`project_folders`); HTML/SVG are never served inline.
- No new dependencies.
- The repo has foreign uncommitted changes (the command rules): every commit adds ONLY the task's files (`git add <paths>`, `git commit -- <paths>`).

## Review Focus

1. **Absolute path in another folder of the project** (the agent writes in its folder, but hands over `/abs/folder2/x.md`): it must be accepted and shown absolute. Test in Task 2.
2. **The same file handed over twice** (after send back): the second handover is a new version, the first appears under "earlier versions", it is not overwritten on disk. Test in Task 1 (store) and Task 4 (API).
3. **Successful report, all files fail**: the report stays made, the agent gets `Not attached: ...` without a tool error. Test in Task 3.
4. **`.html` or `.svg` file handed over**: served with `Content-Security-Policy: sandbox` and `attachment`, not inline. Test in Task 4.
5. **Large text file (e.g. 30 MB log)**: the preview asks only for the first MB (Range) and shows "Download to see the rest". Verified in Task 5 (Range is covered by `http.ServeContent`; API test in Task 4).

---

### Task 1: Migration 024 + store `task_files`

**Files:**
- Create: `internal/store/migrations/024_task_files.sql`
- Create: `internal/store/task_files.go`
- Create: `internal/store/task_files_test.go`
- Modify: `internal/config/config.go` (after `ProjectFilesDir`, line ~54)

**Interfaces:**
- Produces:
  - `type TaskFile struct { ID, TaskID, ProjectID int64; AgentID *int64; AgentName, Path, Name, Stored string; Size int64; Mime string; CreatedAt time.Time }` (JSON tags: `id, taskId, projectId, agentId, agentName, path, name, size, mime, createdAt`; `Stored` with `json:"-"`)
  - `func (s *Store) AddTaskFile(f *TaskFile) error` (sets ID and CreatedAt)
  - `func (s *Store) GetTaskFile(id int64) (TaskFile, error)` (`ErrNotFound` when missing)
  - `func (s *Store) ListTaskFiles(taskID int64) ([]TaskFile, error)` (newest first; non-nil)
  - `func (s *Store) ListDescendantFiles(taskID int64) ([]TaskFile, error)` (the sub-tasks' files, recursively; ordered by `tasks.number`, then id desc; non-nil)
  - `func (s *Store) CountTaskFiles(projectID int64) (map[int64]int, error)` (distinct paths per task)
  - `func (s *Store) CountTaskFilesTree(taskID int64) (int, error)` (rows on the task + descendants; fingerprint for the UI)
  - `func config.TaskFilesDir(projectsRoot string, projectID, taskID int64) string` -> `<root>/<pid>/task-files/<taskID>`

- [ ] **Step 1: The migration**

`internal/store/migrations/024_task_files.sql`:
```sql
-- Files handed over by agents on a task (report_done files): copies (snapshot) in projects/<pid>/task-files/<task>/
CREATE TABLE task_files (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id    INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  agent_name  TEXT NOT NULL DEFAULT '',
  path        TEXT NOT NULL,
  name        TEXT NOT NULL,
  stored      TEXT NOT NULL,
  size        INTEGER NOT NULL,
  mime        TEXT NOT NULL,
  created_at  TEXT NOT NULL
);
CREATE INDEX task_files_task ON task_files(task_id, path, id);
CREATE INDEX task_files_project ON task_files(project_id);
```

- [ ] **Step 2: The failing test**

`internal/store/task_files_test.go`:
```go
package store

import "testing"

func TestTaskFiles(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	parent := Task{ProjectID: p.ID, Title: "Docs", AssigneeID: lead.ID}
	if err := s.CreateTask(&parent); err != nil {
		t.Fatal(err)
	}
	child := Task{ProjectID: p.ID, Title: "Logo", AssigneeID: lead.ID, ParentTaskID: &parent.ID}
	if err := s.CreateTask(&child); err != nil {
		t.Fatal(err)
	}
	grand := Task{ProjectID: p.ID, Title: "Icon", AssigneeID: lead.ID, ParentTaskID: &child.ID}
	if err := s.CreateTask(&grand); err != nil {
		t.Fatal(err)
	}
	add := func(task Task, path string) TaskFile {
		f := TaskFile{TaskID: task.ID, ProjectID: p.ID, AgentID: &lead.ID, AgentName: lead.Name,
			Path: path, Name: path, Stored: "x-" + path, Size: 3, Mime: "text/plain"}
		if err := s.AddTaskFile(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	v1 := add(parent, "report.md")
	v2 := add(parent, "report.md") // the second handover: a new version
	add(child, "logo.png")
	add(grand, "icon.svg")

	got, err := s.GetTaskFile(v2.ID)
	if err != nil || got.Path != "report.md" || got.AgentName != lead.Name || got.CreatedAt.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.GetTaskFile(9999); err != ErrNotFound {
		t.Fatalf("lipsa: %v", err)
	}
	list, _ := s.ListTaskFiles(parent.ID)
	if len(list) != 2 || list[0].ID != v2.ID || list[1].ID != v1.ID {
		t.Fatalf("ordinea: %+v", list)
	}
	desc, _ := s.ListDescendantFiles(parent.ID)
	if len(desc) != 2 || desc[0].TaskID != child.ID || desc[1].TaskID != grand.ID {
		t.Fatalf("descendenti: %+v", desc)
	}
	if empty, _ := s.ListDescendantFiles(grand.ID); empty == nil || len(empty) != 0 {
		t.Fatalf("fara descendenti: %+v", empty)
	}
	counts, _ := s.CountTaskFiles(p.ID)
	if counts[parent.ID] != 1 || counts[child.ID] != 1 {
		t.Fatalf("cai distincte: %v", counts)
	}
	if n, _ := s.CountTaskFilesTree(parent.ID); n != 4 {
		t.Fatalf("arbore: %d", n)
	}
}
```

- [ ] **Step 3: Run, it must fail**

Run: `go test ./internal/store -run TestTaskFiles`
Expected: FAIL (`undefined: TaskFile`)

- [ ] **Step 4: The implementation**

`internal/store/task_files.go`:
```go
package store

import (
	"database/sql"
	"strings"
	"time"
)

// TaskFile is a file handed over by an agent on a task (a copy made at report_done).
type TaskFile struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"taskId"`
	ProjectID int64     `json:"projectId"`
	AgentID   *int64    `json:"agentId"`
	AgentName string    `json:"agentName"` // the name at the time of handover
	Path      string    `json:"path"`      // relative to the agent's folder when it is in it, otherwise absolute
	Name      string    `json:"name"`
	Stored    string    `json:"-"` // the name on disk, in task-files/<task>/
	Size      int64     `json:"size"`
	Mime      string    `json:"mime"`
	CreatedAt time.Time `json:"createdAt"`
}

const taskFileCols = `id, task_id, project_id, agent_id, agent_name, path, name, stored, size, mime, created_at`

func scanTaskFile(row interface{ Scan(...any) error }) (TaskFile, error) {
	var f TaskFile
	var agent sql.NullInt64
	var at string
	err := row.Scan(&f.ID, &f.TaskID, &f.ProjectID, &agent, &f.AgentName, &f.Path, &f.Name, &f.Stored, &f.Size, &f.Mime, &at)
	if agent.Valid {
		id := agent.Int64
		f.AgentID = &id
	}
	f.CreatedAt = parseTime(at)
	return f, err
}

func (s *Store) AddTaskFile(f *TaskFile) error {
	ts := now()
	var agent sql.NullInt64
	if f.AgentID != nil {
		agent = sql.NullInt64{Int64: *f.AgentID, Valid: true}
	}
	res, err := s.db.Exec(`INSERT INTO task_files (task_id, project_id, agent_id, agent_name, path, name, stored, size, mime, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.TaskID, f.ProjectID, agent, f.AgentName, f.Path, f.Name, f.Stored, f.Size, f.Mime, ts)
	if err != nil {
		return err
	}
	f.ID, err = res.LastInsertId()
	f.CreatedAt = parseTime(ts)
	return err
}

func (s *Store) GetTaskFile(id int64) (TaskFile, error) {
	f, err := scanTaskFile(s.db.QueryRow(`SELECT `+taskFileCols+` FROM task_files WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return TaskFile{}, ErrNotFound
	}
	return f, err
}

// ListTaskFiles: the task's files, newest first; the list is always non-nil.
func (s *Store) ListTaskFiles(taskID int64) ([]TaskFile, error) {
	return s.queryTaskFiles(`SELECT `+taskFileCols+` FROM task_files WHERE task_id = ? ORDER BY id DESC`, taskID)
}

// ListDescendantFiles: the sub-tasks' files (recursively), in the order of the task numbers.
func (s *Store) ListDescendantFiles(taskID int64) ([]TaskFile, error) {
	return s.queryTaskFiles(`WITH RECURSIVE sub(id) AS (
			SELECT id FROM tasks WHERE parent_task_id = ?
			UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_task_id = sub.id)
		SELECT `+prefixCols("f.", taskFileCols)+` FROM task_files f JOIN tasks t ON t.id = f.task_id
		WHERE f.task_id IN (SELECT id FROM sub) ORDER BY t.number, f.id DESC`, taskID)
}

func (s *Store) queryTaskFiles(q string, args ...any) ([]TaskFile, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskFile{}
	for rows.Next() {
		f, err := scanTaskFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// CountTaskFiles: per task of the project, how many distinct paths were handed over (without versions).
func (s *Store) CountTaskFiles(projectID int64) (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT task_id, COUNT(DISTINCT path) FROM task_files WHERE project_id = ? GROUP BY task_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// CountTaskFilesTree: the rows of the task and of the descendants (a cheap fingerprint for the Files tab).
func (s *Store) CountTaskFilesTree(taskID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`WITH RECURSIVE sub(id) AS (
			SELECT ? UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_task_id = sub.id)
		SELECT COUNT(*) FROM task_files WHERE task_id IN (SELECT id FROM sub)`, taskID).Scan(&n)
	return n, err
}
```

`prefixCols` does not exist in store; add it also in `task_files.go`:
```go
// prefixCols: "a, b" -> "f.a, f.b" (for JOINs)
func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = prefix + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}
```
(`"strings"` is already in the import above).

`internal/config/config.go`, after `ProjectFilesDir`:
```go
// TaskFilesDir: the copies of the files handed over on a task (report_done files).
func TaskFilesDir(projectsRoot string, projectID, taskID int64) string {
	return filepath.Join(projectsRoot, strconv.FormatInt(projectID, 10), "task-files", strconv.FormatInt(taskID, 10))
}
```

- [ ] **Step 5: Run, it must pass**

Run: `go test ./internal/store && go vet ./internal/store ./internal/config`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/store/migrations/024_task_files.sql internal/store/task_files.go internal/store/task_files_test.go internal/config/config.go
git commit -m "store: task_files (files delivered on a task)" -- internal/store/migrations/024_task_files.sql internal/store/task_files.go internal/store/task_files_test.go internal/config/config.go
```

---

### Task 2: The `internal/taskfiles` package (safe copying)

**Files:**
- Create: `internal/taskfiles/copy.go`
- Create: `internal/taskfiles/open_unix.go`, `internal/taskfiles/open_windows.go`
- Create: `internal/taskfiles/copy_test.go`

**Interfaces:**
- Produces:
  - `const MaxSize = 50 << 20`
  - `type Copied struct { Path, Name, Stored, Mime string; Size int64 }`
  - `func Copy(roots []string, home, raw, destDir string) (Copied, error)`: `roots` = all the project's folders (including `home`); `home` = the agent's folder; `raw` = the handed-over path; `destDir` = `config.TaskFilesDir(...)`. The errors have short texts for the agent: `outside the project folders; put deliverables in your folder`, `not found`, `not a regular file`, `larger than 50 MB`, `empty path`.

- [ ] **Step 1: The failing test**

`internal/taskfiles/copy_test.go`:
```go
package taskfiles

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopy(t *testing.T) {
	home, other, outside, dest := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	roots := []string{home, other}
	write(t, filepath.Join(home, "docs", "report.md"), []byte("# Report\n"))
	write(t, filepath.Join(other, "logo.png"), []byte("\x89PNG\r\n\x1a\n0000"))
	write(t, filepath.Join(outside, "secret.txt"), []byte("key"))

	c, err := Copy(roots, home, "docs/report.md", dest)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != filepath.Join("docs", "report.md") || c.Name != "report.md" || c.Size != 9 {
		t.Fatalf("%+v", c)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, c.Stored)); string(got) != "# Report\n" {
		t.Fatalf("copia: %q", got)
	}
	// the same file once more: another name on disk (the old version stays)
	c2, err := Copy(roots, home, "./docs/report.md", dest)
	if err != nil || c2.Stored == c.Stored {
		t.Fatalf("%+v %v", c2, err)
	}
	// absolute path in another folder of the project: accepted, shown absolute
	abs := filepath.Join(other, "logo.png")
	c3, err := Copy(roots, home, abs, dest)
	if err != nil || c3.Path != abs || c3.Mime != "image/png" {
		t.Fatalf("%+v %v", c3, err)
	}

	bad := map[string]string{
		filepath.Join(outside, "secret.txt"): "outside the project folders",
		"../" + filepath.Base(outside) + "/secret.txt": "outside the project folders",
		"missing.md": "not found",
		"docs":       "not a regular file",
		" ":          "empty path",
	}
	for raw, want := range bad {
		if _, err := Copy(roots, home, raw, dest); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v (vreau %q)", raw, err, want)
		}
	}
}

func TestCopySymlinkOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink-uri pe Windows cer drepturi")
	}
	home, outside, dest := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(outside, "id_rsa"), []byte("key"))
	if err := os.Symlink(filepath.Join(outside, "id_rsa"), filepath.Join(home, "key.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "dir")); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"key.txt", "dir/id_rsa"} {
		if _, err := Copy([]string{home}, home, raw, dest); err == nil {
			t.Errorf("%s: symlink spre exterior acceptat", raw)
		}
	}
}

func TestCopyTooLarge(t *testing.T) {
	home, dest := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, "big.log"), bytes.Repeat([]byte("a"), MaxSize+1))
	if _, err := Copy([]string{home}, home, "big.log", dest); err == nil || !strings.Contains(err.Error(), "larger than 50 MB") {
		t.Fatalf("%v", err)
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 0 {
		t.Fatalf("a ramas o copie partiala: %v", entries)
	}
}
```

- [ ] **Step 2: Run, it must fail**

Run: `go test ./internal/taskfiles`
Expected: FAIL (package without code: `undefined: Copy`)

- [ ] **Step 3: The implementation**

`internal/taskfiles/open_unix.go`:
```go
//go:build !windows

package taskfiles

import "syscall"

// oNonblock: at open we do not block on a FIFO (we check the type only after Lstat).
const oNonblock = syscall.O_NONBLOCK
```

`internal/taskfiles/open_windows.go`:
```go
//go:build windows

package taskfiles

const oNonblock = 0
```

`internal/taskfiles/copy.go`:
```go
// Package taskfiles copies the files handed over by agents on a task (report_done files).
// The copying is done by foreman, so we check that the file is in a folder of the project:
// otherwise an agent could "hand over" any file on the machine, and the UI would serve it.
package taskfiles

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"foreman/internal/store"
)

// MaxSize: how large a handed-over file can be (as for upload).
const MaxSize = 50 << 20

// Copied describes the copy made.
type Copied struct {
	Path   string // the path to show: relative to home when it is in it, otherwise absolute
	Name   string
	Stored string // the copy's name in destDir
	Mime   string
	Size   int64
}

var (
	errOutside    = errors.New("outside the project folders; put deliverables in your folder")
	errNotFound   = errors.New("not found")
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("larger than 50 MB")
	errEmpty      = errors.New("empty path")
)

// Copy copies the file raw (relative to home or absolute) into destDir.
// roots are the project's folders; the file must be under one of them.
func Copy(roots []string, home, raw, destDir string) (Copied, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return Copied{}, errEmpty
	}
	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(home, raw)
	}
	abs = filepath.Clean(abs)
	root, rel, ok := within(roots, abs)
	if !ok {
		return Copied{}, errOutside
	}
	display := abs
	if r, ok := relTo(home, abs); ok {
		display = r
	}

	// through os.Root: ".." and the symlinks that leave the root are refused by Go
	r, err := os.OpenRoot(root)
	if err != nil {
		return Copied{}, errNotFound
	}
	defer r.Close()
	lst, err := r.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Copied{}, errNotFound
		}
		return Copied{}, errOutside // e.g. a component is a symlink to the outside
	}
	if !lst.Mode().IsRegular() {
		return Copied{}, errNotRegular // folder, symlink, FIFO, device
	}
	if lst.Size() > MaxSize {
		return Copied{}, errTooLarge
	}
	src, err := r.OpenFile(rel, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return Copied{}, errOutside
	}
	defer src.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return Copied{}, err
	}
	name := store.CleanFileName(filepath.Base(abs))
	stored := randomPrefix() + "-" + name
	dst, err := os.OpenFile(filepath.Join(destDir, stored), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return Copied{}, err
	}
	// the file can grow between Lstat and reading: we copy at most MaxSize+1 bytes
	head := make([]byte, 512)
	n, _ := io.ReadFull(src, head)
	head = head[:n]
	size, err := io.Copy(dst, io.MultiReader(bytes.NewReader(head), io.LimitReader(src, MaxSize+1-int64(n))))
	cerr := dst.Close()
	if err == nil {
		err = cerr
	}
	if err == nil && size > MaxSize {
		err = errTooLarge
	}
	if err != nil {
		os.Remove(filepath.Join(destDir, stored))
		return Copied{}, err
	}
	return Copied{Path: display, Name: name, Stored: stored, Mime: detectMime(name, head), Size: size}, nil
}

// within looks for the root that contains abs and returns the path relative to it.
func within(roots []string, abs string) (root, rel string, ok bool) {
	for _, r := range roots {
		if rel, ok := relTo(r, abs); ok {
			return filepath.Clean(r), rel, true
		}
	}
	return "", "", false
}

// relTo: abs relative to dir, only if it is strictly under dir.
func relTo(dir, abs string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func detectMime(name string, head []byte) string {
	if m := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); m != "" {
		return m
	}
	return http.DetectContentType(head)
}

func randomPrefix() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	return hex.EncodeToString(b)
}
```

Note: `mime.TypeByExtension(".md")` can be empty on some systems; then `DetectContentType` gives `text/plain; charset=utf-8`. The UI decides the Markdown preview by extension (Task 5), so it is fine.

- [ ] **Step 4: Run, it must pass**

Run: `go test ./internal/taskfiles && go vet ./internal/taskfiles && GOOS=windows go build ./internal/taskfiles`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/taskfiles
git commit -m "taskfiles: copiere sigura a fisierelor predate" -- internal/taskfiles
```

---

### Task 3: `team.AttachFiles` + the `files` parameter in MCP + prompt

**Files:**
- Create: `internal/team/task_files.go`
- Create: `internal/team/task_files_test.go`
- Modify: `internal/mcp/server.go` (`Backend` interface ~line 59; `case "report_done"` ~line 183; validation next to `validLeftForUser` ~line 286)
- Modify: `internal/mcp/tools.go:72-84` (`reportTool`)
- Modify: `internal/mcp/server_test.go` (fakeBackend ~line 41; new test after `TestReportDoneLeftForUser`)
- Modify: `internal/prompt/prompt.go` (new const next to `howLeftForUser` ~line 91; used at lines ~180 and ~188)

**Interfaces:**
- Consumes: `store.AddTaskFile`, `store.TaskFile`, `config.TaskFilesDir`, `taskfiles.Copy`, `taskfiles.Copied`, `t.todoTask`, `t.taskMsg`, `t.emit`, `t.filesRoot`.
- Produces:
  - `func (t *Team) AttachFiles(c mcp.Caller, ref string, paths []string) (string, error)`; answer: `Attached N files.` + optional ` Not attached: <path> (<reason>); ...`
  - in `mcp.Backend`: `AttachFiles(c Caller, task string, paths []string) (string, error)`
  - `const mcp.MaxFiles = 20`
  - eveniment `task_events.kind = "files_attached"`

- [ ] **Step 1: The failing team test**

`internal/team/task_files_test.go`:
```go
package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/config"
	"foreman/internal/store"
)

func TestAttachFiles(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	home := f.p.Folders[0].Path
	if err := os.WriteFile(filepath.Join(home, "report.md"), []byte("# R"), 0o644); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "Write report", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "report written"); err != nil {
		t.Fatal(err)
	}
	text, err := f.tm.AttachFiles(c, "", []string{"report.md", "report.md", "/etc/hosts", "nope.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Attached 1 file.") || !strings.Contains(text, "/etc/hosts (outside the project folders") ||
		!strings.Contains(text, "nope.md (not found)") {
		t.Fatalf("%q", text)
	}
	files, _ := f.st.ListTaskFiles(task.ID)
	if len(files) != 1 || files[0].Path != "report.md" || files[0].AgentName != "Rook" {
		t.Fatalf("%+v", files)
	}
	copy := filepath.Join(config.TaskFilesDir(root, f.p.ID, task.ID), files[0].Stored)
	if got, err := os.ReadFile(copy); err != nil || string(got) != "# R" {
		t.Fatalf("copia: %q %v", got, err)
	}
	events, _ := f.st.ListTaskEvents(task.ID)
	last := events[len(events)-1]
	if last.Kind != "files_attached" || last.Actor != "Rook" || !strings.Contains(last.Body, "report.md") {
		t.Fatalf("%+v", last)
	}
	// everything fails: no tool error, no new event
	text, err = f.tm.AttachFiles(c, "", []string{"nope.md"})
	if err != nil || !strings.Contains(text, "No files attached.") {
		t.Fatalf("%q %v", text, err)
	}
	if again, _ := f.st.ListTaskEvents(task.ID); len(again) != len(events) {
		t.Fatal("eveniment scris fara fisiere")
	}
	// a foreign agent cannot attach
	if _, err := f.tm.AttachFiles(f.workerCaller(f.vera, 0), task.Ref(), []string{"report.md"}); err == nil {
		t.Fatal("agent strain a atasat")
	}
}
```

If `f.p.Folders` is empty in the fixture (the project comes from `CreateProject`, which calls `defaultFolders`), read the project with `f.st.GetProject(f.p.ID)` and take `Folders[0].Path`.

- [ ] **Step 2: Run, it must fail**

Run: `go test ./internal/team -run TestAttachFiles`
Expected: FAIL (`f.tm.AttachFiles undefined`)

- [ ] **Step 3: The implementation in team**

`internal/team/task_files.go`:
```go
package team

import (
	"errors"
	"fmt"
	"strings"

	"foreman/internal/config"
	"foreman/internal/mcp"
	"foreman/internal/store"
	"foreman/internal/taskfiles"
)

// AttachFiles copies the files handed over at report_done and links them to the task.
// A file that cannot be copied breaks nothing: the agent learns which one and why.
func (t *Team) AttachFiles(c mcp.Caller, ref string, paths []string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, a, err := t.todoTask(c, ref)
	if err != nil {
		return "", err
	}
	if t.filesRoot == "" {
		return "", errors.New("files cannot be attached in this setup")
	}
	p, err := t.st.GetProject(task.ProjectID)
	if err != nil {
		return "", err
	}
	roots := make([]string, 0, len(p.Folders))
	for _, f := range p.Folders {
		roots = append(roots, f.Path)
	}
	home := store.HomeFolder(a, p.Folders).Path
	dest := config.TaskFilesDir(t.filesRoot, p.ID, task.ID)

	var attached, failed []string
	seen := map[string]bool{}
	for _, raw := range paths {
		key := strings.TrimSpace(raw)
		if seen[key] {
			continue
		}
		seen[key] = true
		cp, err := taskfiles.Copy(roots, home, raw, dest)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		agentID := a.ID
		tf := store.TaskFile{TaskID: task.ID, ProjectID: p.ID, AgentID: &agentID, AgentName: a.Name,
			Path: cp.Path, Name: cp.Name, Stored: cp.Stored, Size: cp.Size, Mime: cp.Mime}
		if err := t.st.AddTaskFile(&tf); err != nil {
			removeQuiet(dest, cp.Stored)
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		attached = append(attached, cp.Path)
	}

	out := "No files attached."
	if n := len(attached); n > 0 {
		out = fmt.Sprintf("Attached %d %s.", n, plural(n, "file", "files"))
		t.taskMsg(task, "files_attached", a.Name, actorUser,
			fmt.Sprintf("%s attached %d %s", a.Name, n, plural(n, "file", "files")),
			"- "+strings.Join(attached, "\n- "))
		t.emit(c.ProjectID, "task", task)
	}
	if len(failed) > 0 {
		out += " Not attached: " + strings.Join(failed, "; ") + "."
	}
	return out, nil
}
```

In the same file, the cleanup helper:
```go
// removeQuiet deletes a copy left without a row in the database.
func removeQuiet(dir, name string) {
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
		log.Printf("task files: cannot remove %s: %v", name, err)
	}
}
```
(add `"log"`, `"os"`, `"path/filepath"` to the import).

- [ ] **Step 4: Run the team test**

Run: `go test ./internal/team -run TestAttachFiles`
Expected: PASS

- [ ] **Step 5: The failing MCP test**

In `internal/mcp/server_test.go`, in fakeBackend (after `LeaveForUser`):
```go
func (f *fakeBackend) AttachFiles(c Caller, task string, paths []string) (string, error) {
	f.calls = append(f.calls, "attach|"+task+"|"+strings.Join(paths, ";"))
	return "Attached 2 files.", f.err
}
```
New test, after `TestReportDoneLeftForUser`:
```go
func TestReportDoneFiles(t *testing.T) {
	fb, ts := setup(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":["docs/a.md","b.png"]}}}`
	_, resp := rpc(t, ts, "worker", body)
	text, isErr := toolText(t, resp)
	if isErr || !strings.Contains(text, "Attached 2 files.") {
		t.Fatalf("%q %v", text, isErr)
	}
	if got := fb.calls[len(fb.calls)-1]; got != "attach||docs/a.md;b.png" {
		t.Fatalf("apel = %q", got)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("%q", fmt.Sprint("f", i, ".md"))
	}
	before := len(fb.calls)
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":[`+strings.Join(many, ",")+`]}}}`)
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "at most 20") {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != before {
		t.Fatal("report_done a rulat desi files era invalid")
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":[" "]}}}`)
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("cale goala acceptata")
	}
}
```

- [ ] **Step 6: Run, it must fail**

Run: `go test ./internal/mcp -run TestReportDoneFiles`
Expected: FAIL (the files are not attached: the text does not contain `Attached 2 files.`)

- [ ] **Step 7: The MCP implementation**

`internal/mcp/server.go`, in `Backend` after `LeaveForUser`:
```go
	AttachFiles(c Caller, task string, paths []string) (string, error)
```
Next to `validLeftForUser`:
```go
// MaxFiles: how many files an agent can hand over in a report
const MaxFiles = 20

func validFiles(paths []string) error {
	if len(paths) > MaxFiles {
		return fmt.Errorf("files: at most %d files", MaxFiles)
	}
	for _, p := range paths {
		n := len([]rune(strings.TrimSpace(p)))
		if n == 0 || n > 500 {
			return errors.New("files: each path must be 1-500 characters")
		}
	}
	return nil
}
```
`case "report_done":` becomes:
```go
	case "report_done":
		left := argList(p.Arguments, "left_for_user")
		if err := validLeftForUser(left); err != nil {
			return toolResult(err.Error(), true)
		}
		files := argList(p.Arguments, "files")
		if err := validFiles(files); err != nil {
			return toolResult(err.Error(), true)
		}
		text, err = s.backend.ReportDone(c, arg("task"), arg("summary"))
		if err == nil && len(left) > 0 {
			// the report went through: the items are left on the same task (empty task = the current task)
			extra, lerr := s.backend.LeaveForUser(c, arg("task"), left)
			if lerr != nil {
				text += " Note: the items for the user were NOT saved (" + lerr.Error() + "). Write them in your next comment_task so the user sees them: " + strings.Join(left, "; ") + "."
			} else {
				text += " " + extra
			}
		}
		if err == nil && len(files) > 0 {
			// the files are copied after the report; a failure does not cancel the report
			extra, ferr := s.backend.AttachFiles(c, arg("task"), files)
			if ferr != nil {
				text += " Note: the files were NOT attached (" + ferr.Error() + ")."
			} else {
				text += " " + extra
			}
		}
```

`internal/mcp/tools.go`, in `reportTool.InputSchema` after `left_for_user`:
```go
		"files": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Optional: up to 20 files you produced as the deliverable of this task (documents, images, exports), relative to your folder. They are copied and attached to the task. Do not list code you changed; it is already shown as changes.",
		},
```

- [ ] **Step 8: Prompt**

`internal/prompt/prompt.go`, after `howLeftForUser`:
```go
const howFiles = `When the task asks for a file as its result (a document, an image, an export), save it in your folder ` +
	`and list its path in files when you call report_done, so the user can open it from the task.`
```
At the lines where `howLeftForUser` is added (~180 and ~188), also add `howFiles`: `how = append(how, howSubLead, howLeftForUser, howFiles)` and `how = append(how, howLeftForUser, howFiles)`.

If there are prompt tests that compare the exact text (`grep -rn "howLeftForUser\|left_for_user when you call" internal/prompt/*_test.go`), update them to contain `howFiles` too.

- [ ] **Step 9: Run everything**

Run: `go test ./internal/mcp ./internal/team ./internal/prompt && go vet ./...`
Expected: PASS

- [ ] **Step 10: Commit**

```bash
git add internal/team/task_files.go internal/team/task_files_test.go internal/mcp/server.go internal/mcp/tools.go internal/mcp/server_test.go internal/prompt/prompt.go
git commit -m "mcp: report_done files attaches deliverables to the task" -- internal/team/task_files.go internal/team/task_files_test.go internal/mcp/server.go internal/mcp/tools.go internal/mcp/server_test.go internal/prompt/prompt.go
```
(also add the test files in `internal/prompt` if you modified them. Before the commit, `git diff --stat` on the files above: when the plan was written none of them had foreign changes; if one has now, stop and ask.)

---

### Task 4: API (list, serving) + the count on the card

**Files:**
- Create: `internal/web/api_task_files.go`
- Create: `internal/web/task_files_test.go`
- Modify: `internal/web/api_files.go:176-211` (extract `serveStored`)
- Modify: `internal/web/server.go` (the routes, next to `GET /api/tasks/{id}/flow`, line ~122)
- Modify: `internal/web/api_tasks.go` (`getTask`: the `filesCount` field, next to `changesCount` ~line 79 and 133)
- Modify: `internal/web/api_projects.go:209-213` (`taskView.Attachments`) and ~line 380/401 (the filling)

**Interfaces:**
- Consumes: `store.ListTaskFiles`, `store.ListDescendantFiles`, `store.GetTaskFile`, `store.CountTaskFiles`, `store.CountTaskFilesTree`, `config.TaskFilesDir`.
- Produces (JSON for Task 5):
  - `GET /api/tasks/{id}/files` -> `{"files":[fileGroup], "subtasks":[{"taskId","ref","title","files":[fileGroup]}]}` where `fileGroup` = `{"id","path","name","size","mime","agentName","createdAt","versions":[{"id","size","agentName","createdAt"}]}`
  - `GET /api/task-files/{id}` (and `?download=1`)
  - `GET /api/tasks/{id}` gets `"filesCount": <int>` (rows on the task + descendants)
  - the tasks in the project get `"attachments": <int>` (distinct paths per task)

- [ ] **Step 1: The failing test**

`internal/web/task_files_test.go`:
```go
package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"foreman/internal/config"
	"foreman/internal/store"
)

// addTaskFile writes a copy on disk and its row, as after report_done files.
func (e *env) addTaskFile(t *testing.T, task store.Task, path, mime, content string) store.TaskFile {
	t.Helper()
	dir := config.TaskFilesDir(e.dirs.Projects, task.ProjectID, task.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stored := fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(path))
	if err := os.WriteFile(filepath.Join(dir, stored), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f := store.TaskFile{TaskID: task.ID, ProjectID: task.ProjectID, AgentName: "Rook", Path: path,
		Name: filepath.Base(path), Stored: stored, Size: int64(len(content)), Mime: mime}
	if err := e.st.AddTaskFile(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestTaskFilesAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	w := e.addWorker(t, p.ID, "Rook")
	parent := store.Task{ProjectID: p.ID, Title: "Docs", AssigneeID: w.ID}
	if err := e.st.CreateTask(&parent); err != nil {
		t.Fatal(err)
	}
	child := store.Task{ProjectID: p.ID, Title: "Logo", AssigneeID: w.ID, ParentTaskID: &parent.ID}
	if err := e.st.CreateTask(&child); err != nil {
		t.Fatal(err)
	}
	old := e.addTaskFile(t, parent, "docs/report.md", "text/markdown", "# v1")
	cur := e.addTaskFile(t, parent, "docs/report.md", "text/markdown", "# v2!")
	page := e.addTaskFile(t, parent, "site/index.html", "text/html; charset=utf-8", "<script>alert(1)</script>")
	pdf := e.addTaskFile(t, parent, "out/a.pdf", "application/pdf", "%PDF-1.4")
	e.addTaskFile(t, child, "logo.png", "image/png", "png")

	code, raw := e.do(t, "GET", "/api/tasks/"+itoa(parent.ID)+"/files", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	var res struct {
		Files []struct {
			ID       int64  `json:"id"`
			Path     string `json:"path"`
			Versions []struct {
				ID int64 `json:"id"`
			} `json:"versions"`
		} `json:"files"`
		Subtasks []struct {
			Ref   string `json:"ref"`
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		} `json:"subtasks"`
	}
	json.Unmarshal(raw, &res)
	if len(res.Files) != 3 || res.Files[2].ID != cur.ID || len(res.Files[2].Versions) != 1 || res.Files[2].Versions[0].ID != old.ID {
		t.Fatalf("grupare: %s", raw)
	}
	if len(res.Subtasks) != 1 || res.Subtasks[0].Ref != child.Ref() || res.Subtasks[0].Files[0].Path != "logo.png" {
		t.Fatalf("sub-task-uri: %s", raw)
	}

	get := func(path string, hdr map[string]string) *http.Response {
		req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Body.Close() })
		return r
	}
	r := get("/api/task-files/"+itoa(page.ID), nil)
	if r.Header.Get("Content-Security-Policy") != "sandbox" || !strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("html: %v", r.Header)
	}
	r = get("/api/task-files/"+itoa(pdf.ID), nil)
	if r.Header.Get("Content-Security-Policy") != "" || !strings.HasPrefix(r.Header.Get("Content-Disposition"), "inline") {
		t.Fatalf("pdf: %v", r.Header)
	}
	r = get("/api/task-files/"+itoa(pdf.ID)+"?download=1", nil)
	if !strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %v", r.Header)
	}
	r = get("/api/task-files/"+itoa(cur.ID), map[string]string{"Range": "bytes=0-1"})
	if body, _ := io.ReadAll(r.Body); r.StatusCode != http.StatusPartialContent || string(body) != "# " {
		t.Fatalf("range: %d %q", r.StatusCode, body)
	}
	if code, _ := e.do(t, "GET", "/api/task-files/99999", nil); code != http.StatusNotFound {
		t.Fatalf("lipsa: %d", code)
	}

	// the fingerprint from GET /api/tasks/{id} and the count on the card
	code, raw = e.do(t, "GET", "/api/tasks/"+itoa(parent.ID), nil)
	if code != 200 || !strings.Contains(string(raw), `"filesCount":5`) {
		t.Fatalf("filesCount: %s", raw)
	}
	code, raw = e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	if code != 200 || !strings.Contains(string(raw), `"attachments":3`) {
		t.Fatalf("attachments pe card: %s", raw)
	}
}
```
`itoa` already exists in `internal/web/server_test.go:147`.

- [ ] **Step 2: Run, it must fail**

Run: `go test ./internal/web -run TestTaskFilesAPI`
Expected: FAIL (404 on `/api/tasks/{id}/files`)

- [ ] **Step 3: Shared `serveStored`**

In `internal/web/api_files.go`, replace the body after `defer f.Close()` in `serveFile` with a call and add the helper:
```go
	serveStored(w, r, f, a.Name, a.Mime, a.CreatedAt, false)
}

// serveStored sends a file stored by us (uploaded by the user or handed over by an agent).
// Inline only the types from inlineTypes; the rest (HTML, SVG...) are downloaded, in a sandbox,
// so that a file written by an agent does not run on the app's origin.
func serveStored(w http.ResponseWriter, r *http.Request, f io.ReadSeeker, name, mimeType string, mod time.Time, download bool) {
	base, _, _ := strings.Cut(mimeType, ";")
	base = strings.TrimSpace(base)
	disposition := "attachment"
	if inlineTypes[base] && !download {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", normalizeMime(mimeType)) // also for files stored earlier
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Chrome's PDF viewer does not work under sandbox; the other types stay in the sandbox
	if base != "application/pdf" {
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	http.ServeContent(w, r, name, mod, f)
}
```
(add `"time"` to the import if it is missing). Run `go test ./internal/web -run 'File'` so that the existing tests on `serveFile` pass unchanged.

- [ ] **Step 4: The handlers**

`internal/web/api_task_files.go`:
```go
package web

import (
	"net/http"
	"os"
	"path/filepath"
	"time"

	"foreman/internal/config"
	"foreman/internal/store"
)

// fileVersion: an older handover of the same path.
type fileVersion struct {
	ID        int64     `json:"id"`
	Size      int64     `json:"size"`
	AgentName string    `json:"agentName"`
	CreatedAt time.Time `json:"createdAt"`
}

// fileGroup: the latest version of a path, with the older versions.
type fileGroup struct {
	store.TaskFile
	Versions []fileVersion `json:"versions"`
}

// groupFiles: the list comes newest first; the first occurrence of a path is the current version.
// The order of the groups = the order of the current versions (newest first).
func groupFiles(list []store.TaskFile) []fileGroup {
	out := []fileGroup{}
	at := map[string]int{} // path -> index in out
	for _, f := range list {
		if i, ok := at[f.Path]; ok {
			out[i].Versions = append(out[i].Versions, fileVersion{ID: f.ID, Size: f.Size, AgentName: f.AgentName, CreatedAt: f.CreatedAt})
			continue
		}
		at[f.Path] = len(out)
		out = append(out, fileGroup{TaskFile: f, Versions: []fileVersion{}})
	}
	return out
}

type subtaskFiles struct {
	TaskID int64       `json:"taskId"`
	Ref    string      `json:"ref"`
	Title  string      `json:"title"`
	Files  []fileGroup `json:"files"`
}

// getTaskFiles: the modal's Files tab (the files of the task and of the sub-tasks).
func (s *Server) getTaskFiles(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetTask(id); err != nil {
		fail(w, err)
		return
	}
	own, err := s.st.ListTaskFiles(id)
	if err != nil {
		fail(w, err)
		return
	}
	desc, err := s.st.ListDescendantFiles(id)
	if err != nil {
		fail(w, err)
		return
	}
	// desc comes ordered by task: we group by task keeping the order
	subs := []subtaskFiles{}
	var cur []store.TaskFile
	flush := func() {
		if len(cur) == 0 {
			return
		}
		sub := subtaskFiles{TaskID: cur[0].TaskID, Files: groupFiles(cur)}
		if t, err := s.st.GetTask(sub.TaskID); err == nil {
			sub.Ref, sub.Title = t.Ref(), t.Title
		}
		subs = append(subs, sub)
		cur = nil
	}
	for _, f := range desc {
		if len(cur) > 0 && cur[0].TaskID != f.TaskID {
			flush()
		}
		cur = append(cur, f)
	}
	flush()
	writeJSON(w, http.StatusOK, map[string]any{"files": groupFiles(own), "subtasks": subs})
}

// serveTaskFile: a handed-over file; ?download=1 forces the download.
func (s *Server) serveTaskFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	tf, err := s.st.GetTaskFile(id)
	if err != nil {
		fail(w, err)
		return
	}
	f, err := os.Open(filepath.Join(config.TaskFilesDir(s.dirs.Projects, tf.ProjectID, tf.TaskID), tf.Stored))
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "the file is missing from disk")
			return
		}
		fail(w, err)
		return
	}
	defer f.Close()
	serveStored(w, r, f, tf.Name, tf.Mime, tf.CreatedAt, r.URL.Query().Get("download") == "1")
}
```

`internal/web/server.go`, after the `/flow` route:
```go
	mux.HandleFunc("GET /api/tasks/{id}/files", s.getTaskFiles)
	mux.HandleFunc("GET /api/task-files/{id}", s.serveTaskFile)
```

`internal/web/api_tasks.go`, in `getTask` after `changesCount`:
```go
	filesCount, err := s.st.CountTaskFilesTree(id)
	if err != nil {
		fail(w, err)
		return
	}
```
and in `writeJSON`, after `"changesCount": changesCount,`:
```go
		"filesCount":   filesCount, // cheap fingerprint for the Files tab (task + sub-tasks)
```

`internal/web/api_projects.go`: in `taskView` add
```go
	Attachments  int    `json:"attachments"` // distinct paths handed over on the task (report_done files)
```
after `changed, err := s.st.CountChangedFiles(p.ID)` (+ the error check):
```go
	attached, err := s.st.CountTaskFiles(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
```
and `views[i] = taskView{Task: t, FilesChanged: changed[t.ID], Attachments: attached[t.ID]}`.

- [ ] **Step 5: Run**

Run: `go test ./internal/web && go vet ./internal/web`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/web/api_task_files.go internal/web/task_files_test.go internal/web/api_files.go internal/web/server.go internal/web/api_tasks.go internal/web/api_projects.go
git commit -m "web: API for files delivered on a task" -- internal/web/api_task_files.go internal/web/task_files_test.go internal/web/api_files.go internal/web/server.go internal/web/api_tasks.go internal/web/api_projects.go
```

---

### Task 5: UI: the label on the card + the Files tab with preview

**Files:**
- Create: `internal/web/static/js/task-files.js`
- Modify: `internal/web/static/js/task-modal.js` (tabs ~line 60-69; `applyTab` ~line 351; new sync next to `syncChanges` ~line 388)
- Modify: `internal/web/static/js/workspace.js:1053-1068` (card)
- Modify: `internal/web/static/app.css` (new styles at the end)

**Interfaces:**
- Consumes: `GET /api/tasks/{id}/files`, `GET /api/task-files/{id}`, `data.filesCount`, `t.attachments`; `renderMarkdown(text)` from `md.js`; `el`, `toast` from `ui.js`; `api` from `api.js`.
- Produces: `export function taskFilesView()` -> `{ el, show(data), error(msg) }`.

- [ ] **Step 1: The `task-files.js` module**

`internal/web/static/js/task-files.js`:
```js
import { el } from "./ui.js";
import { renderMarkdown } from "./md.js";

// How much text is shown in the preview (the rest is downloaded).
const PREVIEW_BYTES = 1 << 20;

// The extensions shown as text (besides the text/* mimes).
const TEXT_EXT = new Set(["txt", "md", "markdown", "json", "yaml", "yml", "csv", "tsv", "log", "xml", "ini", "toml",
  "go", "php", "js", "mjs", "ts", "py", "rb", "java", "kt", "sql", "sh", "css", "scss", "env", "conf"]);
const IMAGE_MIME = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);

function ext(name) {
  const i = name.lastIndexOf(".");
  return i < 0 ? "" : name.slice(i + 1).toLowerCase();
}

// kindOfFile: how the file is shown in the preview ("image" | "pdf" | "markdown" | "text" | "none").
// HTML and SVG are never shown (written by agents, they would run on the app's origin).
export function kindOfFile(f) {
  const base = (f.mime || "").split(";")[0].trim();
  const e = ext(f.name);
  if (e === "html" || e === "htm" || e === "svg" || base === "text/html" || base === "image/svg+xml") return "none";
  if (IMAGE_MIME.has(base)) return "image";
  if (base === "application/pdf") return "pdf";
  if (e === "md" || e === "markdown") return "markdown";
  if (base.startsWith("text/") || TEXT_EXT.has(e) || base === "application/json") return "text";
  return "none";
}

function size(n) {
  if (n < 1024) return `${n} B`;
  if (n < 1 << 20) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1 << 20)).toFixed(1)} MB`;
}

function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric" });
}

const url = (id, download) => `/api/task-files/${id}${download ? "?download=1" : ""}`;

// taskFilesView: the "Files" tab of a task. A click on a row opens the preview in place of the list (with Back).
export function taskFilesView() {
  const root = el("div", { class: "tfiles" });
  let last = null;       // the last response shown
  let previewId = null;  // the open file (stays open on refresh)
  const open = new Set(); // paths with "earlier versions" expanded

  function show(data) {
    last = data;
    if (previewId != null) {
      const f = findFile(previewId);
      if (f) return; // the preview stays; the list is redrawn on Back
      previewId = null;
    }
    renderList();
  }

  function error(msg) {
    root.replaceChildren(el("p", { class: "hint" }, `Could not load the files: ${msg}`));
  }

  function findFile(id) {
    const groups = [...last.files, ...last.subtasks.flatMap((s) => s.files)];
    for (const g of groups) {
      if (g.id === id) return g;
      const v = g.versions.find((x) => x.id === id);
      if (v) return { ...g, ...v, versions: [] };
    }
    return null;
  }

  function renderList() {
    const nodes = [];
    if (last.files.length) nodes.push(el("ul", { class: "tfiles-list" }, last.files.map(row)));
    else nodes.push(el("p", { class: "hint" }, "No files were attached to this task."));
    if (last.subtasks.length) {
      nodes.push(el("h4", { class: "tfiles-sub-head" }, "From subtasks"));
      for (const s of last.subtasks) {
        nodes.push(el("div", { class: "tfiles-sub" },
          el("div", { class: "tfiles-sub-title" }, el("span", { class: "task-id" }, s.ref), " ", s.title),
          el("ul", { class: "tfiles-list" }, s.files.map(row))));
      }
    }
    root.replaceChildren(...nodes);
  }

  function row(g) {
    const dir = g.path.includes("/") ? g.path.slice(0, g.path.lastIndexOf("/") + 1) : "";
    const versions = g.versions.length
      ? el("button", { type: "button", class: "link small", onclick: () => { open.has(g.path) ? open.delete(g.path) : open.add(g.path); renderList(); } },
        `${g.versions.length} earlier ${g.versions.length === 1 ? "version" : "versions"}`)
      : null;
    return el("li", { class: "tfiles-row" },
      el("button", { type: "button", class: "tfiles-main", title: g.path, onclick: () => preview(g.id) },
        el("span", { class: "tfiles-name" }, g.name),
        dir ? el("span", { class: "tfiles-dir" }, dir) : null),
      el("span", { class: "tfiles-meta" }, `${size(g.size)} · ${g.agentName} · ${ago(g.createdAt)}`),
      versions,
      el("a", { class: "btn ghost small", href: url(g.id, true), download: g.name }, "Download"),
      open.has(g.path) ? el("ul", { class: "tfiles-versions" }, g.versions.map((v) => el("li", {},
        el("button", { type: "button", class: "link small", onclick: () => preview(v.id) }, ago(v.createdAt)),
        el("span", { class: "tfiles-meta" }, ` ${size(v.size)} · ${v.agentName} `),
        el("a", { class: "link small", href: url(v.id, true), download: g.name }, "Download")))) : null);
  }

  async function preview(id) {
    const f = findFile(id);
    if (!f) return;
    previewId = id;
    const back = el("button", { type: "button", class: "btn ghost small", onclick: () => { previewId = null; renderList(); } }, "← Back");
    const head = el("div", { class: "tfiles-preview-head" }, back,
      el("span", { class: "tfiles-name" }, f.name), el("span", { class: "tfiles-dir" }, f.path),
      el("span", { class: "grow" }),
      el("a", { class: "btn ghost small", href: url(id, true), download: f.name }, "Download"));
    const body = el("div", { class: "tfiles-preview-body" }, el("p", { class: "hint" }, "Loading..."));
    root.replaceChildren(head, body);
    const kind = kindOfFile(f);
    if (kind === "image") { body.replaceChildren(el("img", { src: url(id), alt: f.name })); return; }
    if (kind === "pdf") { body.replaceChildren(el("iframe", { src: url(id), title: f.name })); return; }
    if (kind === "none") { body.replaceChildren(el("p", { class: "hint" }, "No preview for this file type.")); return; }
    try {
      // only the first MB: a 30 MB log is not loaded in the modal
      const res = await fetch(url(id), { headers: { Range: `bytes=0-${PREVIEW_BYTES - 1}` } });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const text = await res.text();
      if (previewId !== id) return;
      const more = f.size > PREVIEW_BYTES ? el("p", { class: "hint" }, "Showing the first 1 MB. Download to see the rest.") : null;
      body.replaceChildren(kind === "markdown" ? el("div", { class: "md" }, renderMarkdown(text)) : el("pre", { class: "tfiles-text" }, text), more);
    } catch (err) {
      if (previewId === id) body.replaceChildren(el("p", { class: "hint" }, `Could not load the file: ${err.message}`));
    }
  }

  return { el: root, show, error };
}
```

Check in `md.js` what `renderMarkdown` returns (a node or a list of nodes): `sed -n 85,95p internal/web/static/js/md.js`. If it returns an array, `el("div", { class: "md" }, renderMarkdown(text))` is correct (el() accepts arrays, see `top.map(...)` in task-modal.js); if it returns an element, likewise. Also check that a class `link`/`small` exists in app.css (`grep -n "\.link\b" internal/web/static/app.css`); if not, use `btn ghost small` everywhere.

- [ ] **Step 2: The tab in the modal**

In `task-modal.js`:
- import: `import { taskFilesView } from "./task-files.js";`
- next to `chgCount`/`chgSeq`:
```js
  let filesCount = null;  // the filesCount for which the Files tab was loaded (null = not loaded)
  let filesSeq = 0;       // like seq, for the Files request
  const filesView = taskFilesView();
```
- after `tabChg`:
```js
  const filesPane = el("div", { id: `files-${taskId}`, role: "tabpanel", hidden: true }, filesView.el);
  const tabFiles = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": filesPane.id, hidden: true, onclick: () => setTab("files") }, "Files");
```
- in `tabsSection`: the tab list becomes `tabHist, tabConv, tabChg, tabFiles, tabFlow`, and the panes `convPane, histPane, chgPane, filesPane, flowPane`.
- the comment at `let tab`: add `"files"`.
- `applyTab`:
```js
    const names = ["conversation", "history", "changes", "files", "flow"];
    const tabs = [tabConv, tabHist, tabChg, tabFiles, tabFlow];
    const panes = [convPane, histPane, chgPane, filesPane, flowPane];
```
and after `syncChanges();` add `syncFiles();`.
- new function next to `syncChanges`:
```js
  // syncFiles: the Files tab appears only when files exist (on the task or on sub-tasks);
  // /files is requested when the tab is open and filesCount changed
  async function syncFiles() {
    if (!data) return;
    const count = data.filesCount || 0;
    tabFiles.hidden = count === 0;
    if (count === 0 && tab === "files") { setTab("conversation"); return; }
    if (tab !== "files" || count === filesCount) return;
    const my = ++filesSeq;
    try {
      const res = await api(`/api/tasks/${taskId}/files`);
      if (destroyed || my !== filesSeq) return;
      filesCount = count;
      filesView.show(res);
    } catch (err) {
      if (destroyed || my !== filesSeq) return;
      filesCount = null;
      filesView.error(err.message);
    }
  }
```
- find the place where `syncChanges()` is called after every `load()` (line ~363, in `render`) and add `syncFiles();` right after it, so the button appears even without a tab change.
- if there is an automatic choice of the initial tab (`tab === null` at the first response, `grep -n "tab === null\|tab = \"" internal/web/static/js/task-modal.js`), do not change it; Files opens only on click or with `initialTab: "files"`.

- [ ] **Step 3: The label on the card**

In `workspace.js`, in `task-foot`, right after the line with `kids.length ? ... subtasks ...`:
```js
        t.attachments > 0 ? el("span", { class: "task-meta", title: `${t.attachments} attached ${t.attachments === 1 ? "file" : "files"}` }, `📎 ${t.attachments}`) : null,
```

- [ ] **Step 4: CSS**

At the end of `internal/web/static/app.css` (use the color variables already defined; check the names with `grep -n "^  --" internal/web/static/app.css | head -30` and replace `--muted`, `--line`, `--panel` with the existing ones):
```css
/* Files: the files handed over on a task */
.tfiles-list { list-style: none; margin: 0; padding: 0; }
.tfiles-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px 0; border-bottom: 1px solid var(--line); }
.tfiles-main { display: flex; align-items: baseline; gap: 6px; min-width: 0; flex: 1; background: none; border: 0; padding: 0; color: inherit; font: inherit; text-align: left; cursor: pointer; }
.tfiles-main:hover .tfiles-name { text-decoration: underline; }
.tfiles-name { font-weight: 600; overflow-wrap: anywhere; }
.tfiles-dir, .tfiles-meta { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.tfiles-versions { list-style: none; flex-basis: 100%; margin: 4px 0 0 12px; padding: 0; display: grid; gap: 4px; }
.tfiles-sub-head { margin: 16px 0 4px; font-size: 13px; color: var(--muted); }
.tfiles-sub { margin-bottom: 8px; }
.tfiles-sub-title { font-size: 13px; margin: 6px 0 2px; }
.tfiles-preview-head { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-bottom: 8px; }
.tfiles-preview-body img { max-width: 100%; height: auto; display: block; border-radius: 6px; }
.tfiles-preview-body iframe { width: 100%; height: 70vh; border: 1px solid var(--line); border-radius: 6px; background: #fff; }
.tfiles-text { max-height: 60vh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; font-size: 12px; padding: 12px; border-radius: 6px; background: var(--panel); }
```

- [ ] **Step 5: JS syntax check**

Run:
```bash
cd internal/web/static/js && for f in task-files task-modal workspace; do cp $f.js /tmp/check-$f.mjs && node --check /tmp/check-$f.mjs || echo "FAIL $f"; done
```
Expected: no `FAIL` output.

- [ ] **Step 6: Visual check**

Build and start a test instance (free port, another database, so you do not touch `~/.foreman`):
```bash
go build -o /tmp/foreman-test ./cmd/foreman && /tmp/foreman-test --help
```
Use the real flags from `--help` for the port and the data folder. Create a project on a temporary folder, a task, then insert 4 files (a `.png`, a `.md`, a 2 MB `.log`, a `.html`) and a sub-task with a file, through `sqlite3` + copies in `task-files/<task>/` (the same shape as in `addTaskFile` in Task 4). Open the modal with headless Chrome through CDP (see the memory "Verifica UI-ul cu screenshot-uri") and take screenshots for: the card with `📎 N`; the Files tab (list + From subtasks); image preview; Markdown preview; log preview with "Showing the first 1 MB"; HTML with "No preview". Also check the phone width (390px): the rows wrap, no horizontal scroll.

- [ ] **Step 7: Commit**

```bash
git add internal/web/static/js/task-files.js internal/web/static/js/task-modal.js internal/web/static/js/workspace.js internal/web/static/app.css
git commit -m "ui: the Files tab with preview and the card label" -- internal/web/static/js/task-files.js internal/web/static/js/task-modal.js internal/web/static/js/workspace.js internal/web/static/app.css
```
(before, `git diff --stat` on these files: if they have foreign changes, stop and ask.)

---

### Task 6: Final verification + CLAUDE.md

**Files:**
- Modify: `agentdash/CLAUDE.md` (the "Status" section, after the line "Done (command rules, ...)")
- Modify: `docs/superpowers/specs/2026-10-08-foreman-task-files-design.md` (Status)

- [ ] **Step 1: The checks from the conventions**

Run:
```bash
go vet ./... && go build -race ./... && go test ./... && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```
Expected: all pass.

- [ ] **Step 2: CLAUDE.md and spec**

In `CLAUDE.md`, after the paragraph "Done (command rules, ...)":
```
Done (task files, spec in docs/superpowers/specs/2026-10-08-foreman-task-files-design.md): report_done files
(max 20) copies the deliverables as a snapshot in projects/<pid>/task-files/<task>/ (task_files, migration 024; package
internal/taskfiles, only from the project's folders, through os.OpenRoot); the Files tab in the modal (image/PDF/
Markdown/text preview, Download, versions, "From subtasks"), the 📎 N label on the card; HTML/SVG are not served inline.
```
In spec: `Status: implemented (2026-10-08).`

- [ ] **Step 3: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-08-foreman-task-files-design.md
git commit -m "docs: task files done" -- CLAUDE.md docs/superpowers/specs/2026-10-08-foreman-task-files-design.md
```
