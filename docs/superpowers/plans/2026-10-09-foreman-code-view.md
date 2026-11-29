# Syntax highlighting, the Modified tab and the file modal — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Syntax-highlighted code (highlight.js) in markdown, diffs and previews; a Modified tab on the task; a modal that shows the file as it is now, with the lines changed by the task marked in the margin.

**Architecture:** The markers are computed in Go from `task_changes` (`store.FileMarkers`), over the diff hunks applied in order. Two new endpoints (`/api/tasks/{id}/modified`, `/api/tasks/{id}/file`) read only paths from `task_changes`, through `os.OpenRoot`. In the UI, a `highlight.js` module over highlight.js 11 (included in `static/vendor/`), a `file-view.js` module for the modal and a new tab in `task-modal.js`.

**Tech Stack:** Go (stdlib), vanilla JS (ES modules), highlight.js 11.9.0 (BSD-3, included in the binary).

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-code-view-design.md`

## Global Constraints

- `go vet ./...` and `go build -race ./...` must pass; `go test ./...` green.
- JS: copy the file as `.mjs` and run `node --check` (on `.js` it does not catch syntax errors).
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- Everything the user sees: English. Comments in the code: Romanian, without diacritics.
- No CDN at runtime: highlight.js is downloaded once and put in `internal/web/static/vendor/highlight/`.
- Limits: highlighting only up to 5000 lines / 500 KB; a file in the modal up to 1 MB; binary = a NUL byte in the first 8 KB.
- Commits: `area: short description`.

## Review Focus

1. A path with `..` or a symlink that leaves the project folder is never read — test in Task 2 (`../`) and `os.OpenRoot` (symlink).
2. A file changed on a sub-task opens from the parent task (`&task=`), but a `task=` that is not a sub-task of it gives 404 — test in Task 2.
3. A file with several successive edits on different lines has the markers on the correct lines in the final version — test in Task 1 (`TestFileMarkersShift`).
4. A very large diff does not block the UI: highlighting stops above 5000 lines — checked in Task 3 (`highlightInto` with the limit) and with the screenshot.
5. Text written by the agent cannot inject HTML through highlighting (highlight.js escapes the text) — checked in Task 3 with a ` ```html <script>` block in the screenshot.

---

### Task 1: The markers (`store.FileMarkers`)

**Files:**
- Create: `internal/store/markers.go`
- Test: `internal/store/markers_test.go`

**Interfaces:**
- Produces:

```go
// Markers: the lines (numbered from 1) of the file's current version.
type Markers struct {
	Added    []int `json:"added"`
	Modified []int `json:"modified"`
	Deleted  []int `json:"deleted"` // the line before which something was deleted (len+1 = at the end)
}
func FileMarkers(changes []TaskChange) (Markers, bool) // bool = exact
```

- [ ] **Step 1: The tests (they fail)**

`internal/store/markers_test.go`:

```go
package store

import (
	"slices"
	"testing"
)

func edit(hunks ...Hunk) TaskChange { return TaskChange{Kind: "edit", Patch: hunks} }

func TestFileMarkersCreate(t *testing.T) {
	m, ok := FileMarkers([]TaskChange{{Kind: "create", Patch: []Hunk{{0, 0, 1, 3, []string{"+a", "+b", "+c"}}}}})
	if !ok || !slices.Equal(m.Added, []int{1, 2, 3}) || len(m.Modified) != 0 || len(m.Deleted) != 0 {
		t.Fatalf("%+v %v", m, ok)
	}
}

func TestFileMarkersReplaceAndDelete(t *testing.T) {
	// line 2 replaced, line 5 deleted (a file of 6 lines)
	m, ok := FileMarkers([]TaskChange{edit(
		Hunk{1, 3, 1, 3, []string{" one", "-two", "+TWO", " three"}},
		Hunk{4, 3, 4, 2, []string{" four", "-five", " six"}},
	)})
	if !ok || !slices.Equal(m.Modified, []int{2}) || !slices.Equal(m.Deleted, []int{5}) || len(m.Added) != 0 {
		t.Fatalf("%+v", m)
	}
}

// the second edit adds two lines above: the first one's marker goes down by 2
func TestFileMarkersShift(t *testing.T) {
	m, _ := FileMarkers([]TaskChange{
		edit(Hunk{9, 3, 9, 3, []string{" a", "-b", "+B", " c"}}),          // line 10 modified
		edit(Hunk{1, 1, 1, 3, []string{" top", "+new1", "+new2"}}),         // two new lines after line 1
	})
	if !slices.Equal(m.Added, []int{2, 3}) || !slices.Equal(m.Modified, []int{12}) {
		t.Fatalf("%+v", m)
	}
}

// a line added, then edited again: it stays "added"
func TestFileMarkersAddedThenEdited(t *testing.T) {
	m, _ := FileMarkers([]TaskChange{
		edit(Hunk{1, 1, 1, 2, []string{" a", "+b"}}),
		edit(Hunk{1, 2, 1, 2, []string{" a", "-b", "+b2"}}),
	})
	if !slices.Equal(m.Added, []int{2}) || len(m.Modified) != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestFileMarkersNotExact(t *testing.T) {
	// without line numbers (fallback without structuredPatch) or truncated: no markers
	for _, c := range []TaskChange{
		{Kind: "edit", Patch: []Hunk{{0, 0, 0, 0, []string{"-x", "+y"}}}},
		{Kind: "edit", Truncated: true, Patch: []Hunk{{1, 1, 1, 1, []string{"-x", "+y"}}}},
		{Kind: "update"}, // Write over an existing file, without hunks
	} {
		if m, ok := FileMarkers([]TaskChange{c}); ok || len(m.Added)+len(m.Modified)+len(m.Deleted) != 0 {
			t.Fatalf("%+v: %+v %v", c, m, ok)
		}
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/store/ -run FileMarkers`
Expected: FAIL at compilation (`FileMarkers`, `Markers` undefined).

- [ ] **Step 3: The implementation**

`internal/store/markers.go`:

```go
package store

import "strings"

// Markers: the lines (numbered from 1) of the file's current version, changed by a task.
type Markers struct {
	Added    []int `json:"added"`
	Modified []int `json:"modified"`
	Deleted  []int `json:"deleted"` // the line before which something was deleted (len+1 = at the end)
}

// the bits of a line in the computation
const (
	markAdded    = 1
	markModified = 2
	markDeleted  = 4 // something was deleted right before the line
)

// FileMarkers applies in order the diff hunks of a file (a task's changes, already
// filtered by path) and returns the marked lines in the final version. exact=false when a hunk
// has no line numbers, is truncated or a Write rewrote the file without hunks: then it
// cannot be said where the lines are, so we return no markers.
func FileMarkers(changes []TaskChange) (Markers, bool) {
	var marks []uint8 // marks[i] = line i+1 of the current version; missing = unmarked
	for _, c := range changes {
		if c.Truncated || (c.Kind != "create" && len(c.Patch) == 0) {
			return Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}, false
		}
		// a change's hunks are in order; applied from bottom to top, the old positions stay valid
		for i := len(c.Patch) - 1; i >= 0; i-- {
			h := c.Patch[i]
			if h.OldStart == 0 && h.NewStart == 0 {
				return Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}, false
			}
			marks = applyHunk(marks, h)
		}
	}
	out := Markers{Added: []int{}, Modified: []int{}, Deleted: []int{}}
	for i, m := range marks {
		if m&markAdded != 0 {
			out.Added = append(out.Added, i+1)
		} else if m&markModified != 0 {
			out.Modified = append(out.Modified, i+1)
		}
		if m&markDeleted != 0 {
			out.Deleted = append(out.Deleted, i+1)
		}
	}
	return out, true
}

// applyHunk replaces in marks the hunk's old area with the new lines, marked.
func applyHunk(marks []uint8, h Hunk) []uint8 {
	pos := h.OldStart - 1 // the index of the hunk's first old line
	if h.OldLines == 0 {
		pos = h.OldStart // a hunk with only new lines: they come after line OldStart
	}
	if pos < 0 {
		pos = 0
	}
	for len(marks) < pos+h.OldLines+1 {
		marks = append(marks, 0) // the file is longer than what we know: the unmarked lines
	}
	old := marks[pos : pos+h.OldLines]
	next := []uint8{}
	oi := 0        // the current old line in the hunk
	pending := 0   // "-" lines not yet replaced by a "+"
	carry := uint8(0)
	for _, l := range h.Lines {
		if l == "" || strings.HasPrefix(l, "\\") {
			continue
		}
		switch l[0] {
		case '-':
			if oi < len(old) {
				carry |= old[oi] & markDeleted // a deletion marker on the removed line moves down
			}
			oi++
			pending++
		case '+':
			m := uint8(markAdded)
			if pending > 0 {
				pending--
				m = markModified
			}
			// a line added by the task and replaced by it too stays "added"
			if m == markModified && oi > 0 && oi-1 < len(old) && old[oi-1]&markAdded != 0 {
				m = markAdded
			}
			next = append(next, m|carry)
			carry = 0
		default: // context
			m := uint8(0)
			if oi < len(old) {
				m = old[oi]
			}
			oi++
			if pending > 0 {
				m |= markDeleted // lines were deleted without replacement, right before this line
				pending = 0
			}
			next = append(next, m|carry)
			carry = 0
		}
	}
	rest := marks[pos+h.OldLines:]
	if pending > 0 || carry != 0 {
		// a deletion at the end of the hunk: the marker moves to the first line after it
		if len(rest) == 0 {
			rest = []uint8{0}
		}
		rest = append([]uint8{rest[0] | markDeleted | carry}, rest[1:]...)
	}
	out := make([]uint8, 0, len(marks)-h.OldLines+len(next))
	out = append(out, marks[:pos]...)
	out = append(out, next...)
	return append(out, rest...)
}
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/store/ -run FileMarkers -v`
Expected: PASS on all five. If `TestFileMarkersReplaceAndDelete` gives `Deleted: [5]` but also an extra line from padding (`rest = []uint8{0}`), check: a marker on a line after the last real line appears as `len+1` (a deletion at the end), as the spec requires.

- [ ] **Step 5: Commit**

```bash
git add internal/store/markers.go internal/store/markers_test.go
git commit -m "store: a file's markers from the task's diffs (FileMarkers)"
```

---

### Task 2: The `/modified` and `/file` endpoints

**Files:**
- Create: `internal/web/api_code.go`
- Modify: `internal/web/server.go` (rutele)
- Test: `internal/web/code_test.go`

**Interfaces:**
- Consumes: `store.FileMarkers`, `store.Markers` (Task 1); `store.ListTaskChanges`, `store.Subtasks`, `store.HomeFolder`, `config.ProjectFilesDir`
- Produces:
  - `GET /api/tasks/{id}/modified` -> `{"files": [modifiedView]}`
  - `GET /api/tasks/{id}/file?path=&task=` -> `fileView`

```go
type modifiedView struct {
	TaskID  int64     `json:"taskId"`
	Ref     string    `json:"ref"`
	Path    string    `json:"path"`
	Added   int       `json:"added"`
	Removed int       `json:"removed"`
	Created bool      `json:"created"`
	Edits   int       `json:"edits"`
	Agent   string    `json:"agent"`
	At      time.Time `json:"at"`
}
type fileView struct {
	Path     string          `json:"path"`
	Content  string          `json:"content"`
	Exists   bool            `json:"exists"`
	Binary   bool            `json:"binary"`
	TooLarge bool            `json:"tooLarge"`
	Markers  store.Markers   `json:"markers"`
	Exact    bool            `json:"exact"`
	Runs     []runChangesView `json:"runs"` // the file's diffs, by run (like /changes)
}
```

- [ ] **Step 1: The tests (they fail)**

`internal/web/code_test.go`:

```go
package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/store"
)

// codeSetup: a project with a task of Beacon's and two files changed in the project folder.
func codeSetup(t *testing.T) (*env, store.Project, store.Agent, store.Task, string) {
	t.Helper()
	e := setup(t)
	dir := t.TempDir()
	p := e.createProject(t, dir)
	w := e.addWorker(t, p.ID, "Beacon")
	task := store.Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	if err := e.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(dir, "app"), 0o755)
	os.WriteFile(filepath.Join(dir, "app", "x.php"), []byte("<?php\n$a = 1;\n$b = 2;\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("nope"), 0o644)
	e.st.AddTaskChanges([]store.TaskChange{
		{TaskID: task.ID, RunID: "r1", AgentID: &w.ID, AgentName: "Beacon", Kind: "create", Tool: "Write", Path: "app/x.php",
			Patch: []store.Hunk{{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 2, Lines: []string{"+<?php", "+$a = 1;"}}}},
		{TaskID: task.ID, RunID: "r2", AgentID: &w.ID, AgentName: "Beacon", Kind: "edit", Tool: "Edit", Path: "app/x.php",
			Patch: []store.Hunk{{OldStart: 2, OldLines: 1, NewStart: 2, NewLines: 2, Lines: []string{" $a = 1;", "+$b = 2;"}}}},
	})
	return e, p, w, task, dir
}

func TestModifiedFiles(t *testing.T) {
	e, p, w, task, _ := codeSetup(t)
	sub := store.Task{ProjectID: p.ID, Title: "B", AssigneeID: w.ID, ParentTaskID: &task.ID}
	e.st.CreateTask(&sub)
	e.st.AddTaskChanges([]store.TaskChange{{TaskID: sub.ID, RunID: "r3", AgentName: "Beacon", Kind: "edit", Tool: "Edit", Path: "README.md",
		Patch: []store.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []string{"-a", "+b"}}}}})
	code, raw := e.do(t, "GET", "/api/tasks/"+itoa(task.ID)+"/modified", nil)
	var d struct{ Files []modifiedView }
	json.Unmarshal(raw, &d)
	if code != 200 || len(d.Files) != 2 {
		t.Fatalf("%d %s", code, raw)
	}
	f := d.Files[0]
	if f.Path != "app/x.php" || f.Added != 3 || f.Removed != 0 || !f.Created || f.Edits != 2 || f.Ref != "T-1" || f.Agent != "Beacon" {
		t.Fatalf("%+v", f)
	}
	if d.Files[1].Ref != "T-2" || d.Files[1].Path != "README.md" || d.Files[1].Added != 1 || d.Files[1].Removed != 1 {
		t.Fatalf("%+v", d.Files[1])
	}
}

func TestFileView(t *testing.T) {
	e, _, _, task, _ := codeSetup(t)
	code, raw := e.do(t, "GET", "/api/tasks/"+itoa(task.ID)+"/file?path=app/x.php", nil)
	var v fileView
	json.Unmarshal(raw, &v)
	if code != 200 || !v.Exists || !strings.Contains(v.Content, "$b = 2;") || !v.Exact || len(v.Markers.Added) != 3 || len(v.Runs) != 2 {
		t.Fatalf("%d %s", code, raw)
	}
	// paths that are not in task_changes, exits from the folder, a foreign sub-task: 404
	for _, q := range []string{"path=secret.txt", "path=../x.php", "path=app/../secret.txt", "path=app/x.php&task=99999"} {
		if code, raw := e.do(t, "GET", "/api/tasks/"+itoa(task.ID)+"/file?"+q, nil); code != http.StatusNotFound {
			t.Fatalf("%s: %d %s", q, code, raw)
		}
	}
}

func TestFileViewLimits(t *testing.T) {
	e, _, w, task, dir := codeSetup(t)
	os.WriteFile(filepath.Join(dir, "big.log"), []byte(strings.Repeat("x", 1<<20+1)), 0o644)
	os.WriteFile(filepath.Join(dir, "img.bin"), []byte("PNG\x00\x01"), 0o644)
	for _, p := range []string{"big.log", "img.bin", "gone.txt"} {
		e.st.AddTaskChanges([]store.TaskChange{{TaskID: task.ID, RunID: "r9", AgentID: &w.ID, AgentName: "Beacon", Kind: "edit", Tool: "Edit", Path: p,
			Patch: []store.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: []string{"-a", "+b"}}}}})
	}
	get := func(p string) fileView {
		_, raw := e.do(t, "GET", "/api/tasks/"+itoa(task.ID)+"/file?path="+p, nil)
		var v fileView
		json.Unmarshal(raw, &v)
		return v
	}
	if v := get("big.log"); !v.TooLarge || v.Content != "" {
		t.Fatalf("big: %+v", v.TooLarge)
	}
	if v := get("img.bin"); !v.Binary || v.Content != "" {
		t.Fatal("binar")
	}
	if v := get("gone.txt"); v.Exists || len(v.Runs) != 1 {
		t.Fatalf("lipsa: %+v", v)
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/web/ -run 'ModifiedFiles|FileView'`
Expected: FAIL at compilation (`modifiedView`, `fileView` undefined).

- [ ] **Step 3: The implementation**

`internal/web/api_code.go`:

```go
package web

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"foreman/internal/config"
	"foreman/internal/store"
)

const maxFileView = 1 << 20 // 1 MB: above that the modal does not show the content

type modifiedView struct {
	TaskID  int64     `json:"taskId"`
	Ref     string    `json:"ref"`
	Path    string    `json:"path"`
	Added   int       `json:"added"`
	Removed int       `json:"removed"`
	Created bool      `json:"created"`
	Edits   int       `json:"edits"`
	Agent   string    `json:"agent"`
	At      time.Time `json:"at"`
}

type fileView struct {
	Path     string           `json:"path"`
	Content  string           `json:"content"`
	Exists   bool             `json:"exists"`
	Binary   bool             `json:"binary"`
	TooLarge bool             `json:"tooLarge"`
	Markers  store.Markers    `json:"markers"`
	Exact    bool             `json:"exact"`
	Runs     []runChangesView `json:"runs"`
}

// taskTree returns the task and all its sub-tasks (recursively), in the order: the task, then by number.
func (s *Server) taskTree(task store.Task) ([]store.Task, error) {
	out := []store.Task{task}
	for i := 0; i < len(out); i++ {
		subs, err := s.st.Subtasks(out[i].ID)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(subs, func(a, b store.Task) int { return a.Number - b.Number })
		out = append(out, subs...)
	}
	return out, nil
}

// fileChanges: the task's file changes (without commands), by path, in order.
func fileChanges(changes []store.TaskChange) (map[string][]store.TaskChange, []string) {
	by := map[string][]store.TaskChange{}
	order := []string{}
	for _, c := range changes {
		if c.Kind == "command" || c.Path == "" {
			continue
		}
		if _, ok := by[c.Path]; !ok {
			order = append(order, c.Path)
		}
		by[c.Path] = append(by[c.Path], c)
	}
	return by, order
}

// getTaskModified: the files changed by the task and by its sub-tasks (the Modified tab).
func (s *Server) getTaskModified(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	task, err := s.st.GetTask(id)
	if err != nil {
		fail(w, err)
		return
	}
	tree, err := s.taskTree(task)
	if err != nil {
		fail(w, err)
		return
	}
	files := []modifiedView{}
	for _, tk := range tree {
		changes, err := s.st.ListTaskChanges(tk.ID)
		if err != nil {
			fail(w, err)
			return
		}
		by, order := fileChanges(changes)
		slices.Sort(order)
		for _, path := range order {
			cs := by[path]
			v := modifiedView{TaskID: tk.ID, Ref: tk.Ref(), Path: path, Created: cs[0].Kind == "create", Edits: len(cs)}
			for _, c := range cs {
				for _, h := range c.Patch {
					for _, l := range h.Lines {
						switch {
						case strings.HasPrefix(l, "+"):
							v.Added++
						case strings.HasPrefix(l, "-"):
							v.Removed++
						}
					}
				}
				v.Agent, v.At = c.AgentName, c.At
			}
			files = append(files, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// getTaskFile: the file as it is now on disk, with the task's markers. Only paths from task_changes.
func (s *Server) getTaskFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	task, err := s.st.GetTask(id)
	if err != nil {
		fail(w, err)
		return
	}
	// task=: a sub-task of the task in the URL (the files in the Modified tab can belong to sub-tasks)
	target := task
	if q := r.URL.Query().Get("task"); q != "" && q != strconv.FormatInt(id, 10) {
		tree, err := s.taskTree(task)
		if err != nil {
			fail(w, err)
			return
		}
		sub, _ := strconv.ParseInt(q, 10, 64)
		i := slices.IndexFunc(tree, func(t store.Task) bool { return t.ID == sub })
		if i < 0 {
			fail(w, store.ErrNotFound)
			return
		}
		target = tree[i]
	}
	path := r.URL.Query().Get("path")
	changes, err := s.st.ListTaskChanges(target.ID)
	if err != nil {
		fail(w, err)
		return
	}
	by, _ := fileChanges(changes)
	cs, ok := by[path]
	if !ok {
		fail(w, store.ErrNotFound)
		return
	}
	v := fileView{Path: path, Runs: groupChanges(cs)}
	v.Markers, v.Exact = store.FileMarkers(cs)
	content, err := s.readTaskFile(target.ProjectID, cs[len(cs)-1].AgentID, path)
	switch {
	case errors.Is(err, errOutside):
		fail(w, store.ErrNotFound)
		return
	case errors.Is(err, fs.ErrNotExist):
		// the file was deleted: the modal shows Diff
	case errors.Is(err, errTooLarge):
		v.Exists, v.TooLarge = true, true
	case err != nil:
		fail(w, err)
		return
	default:
		v.Exists = true
		head := content
		if len(head) > 8192 {
			head = head[:8192]
		}
		if strings.IndexByte(head, 0) >= 0 {
			v.Binary = true
		} else {
			v.Content = content
		}
	}
	writeJSON(w, http.StatusOK, v)
}

var (
	errOutside  = errors.New("the path is outside the project folders")
	errTooLarge = errors.New("the file is too large")
)

// readTaskFile reads a path from task_changes: relative to the agent's folder (or, if the agent no
// longer exists, to the project's folders in order), absolute only in a project folder.
// Reading goes through os.OpenRoot, so ".." and symlinks outside the folder are refused.
func (s *Server) readTaskFile(projectID int64, agentID *int64, path string) (string, error) {
	p, err := s.st.GetProject(projectID)
	if err != nil {
		return "", err
	}
	roots := []string{}
	if agentID != nil {
		if a, err := s.st.GetAgent(*agentID); err == nil {
			roots = append(roots, store.HomeFolder(a, p.Folders).Path)
		}
	}
	for _, f := range p.Folders {
		roots = append(roots, f.Path)
	}
	roots = append(roots, config.ProjectFilesDir(s.dirs.Projects, projectID))

	if filepath.IsAbs(path) {
		for _, root := range roots {
			rel, err := filepath.Rel(root, path)
			if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				return readIn(root, rel)
			}
		}
		return "", errOutside
	}
	if !filepath.IsLocal(path) {
		return "", errOutside
	}
	var last error = fs.ErrNotExist
	for _, root := range roots {
		txt, err := readIn(root, path)
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return txt, err
		}
		last = err
	}
	return "", last
}

// readIn reads rel from root through os.OpenRoot, with the maxFileView limit.
func readIn(root, rel string) (string, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer rt.Close()
	f, err := rt.Open(rel)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", errOutside // exit from root (symlink, ..) or another path error
		}
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFileView+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxFileView {
		return "", errTooLarge
	}
	return string(b), nil
}
```

Careful with `readIn`: `os.Root.Open` returns an error that is not `fs.ErrNotExist` also for a directory or for permissions; that becomes 404 (`errOutside`), which is acceptable for a path that is not a file.

`internal/web/server.go`, next to `GET /api/tasks/{id}/changes`:

```go
	mux.HandleFunc("GET /api/tasks/{id}/modified", s.getTaskModified)
	mux.HandleFunc("GET /api/tasks/{id}/file", s.getTaskFile)
```

- [ ] **Step 4: Run the tests**

Run: `go vet ./internal/web/ && go test ./internal/web/ -run 'ModifiedFiles|FileView' -v`
Expected: PASS. In `TestModifiedFiles`, `Added` for `app/x.php` is 3 (2 from create + 1 from edit).

- [ ] **Step 5: Commit**

```bash
git add internal/web/api_code.go internal/web/server.go internal/web/code_test.go
git commit -m "web: /modified and /file on a task (only paths from task_changes, through os.OpenRoot)"
```

---

### Task 3: Syntax highlighting

**Files:**
- Create: `internal/web/static/vendor/highlight/highlight.min.js`, `internal/web/static/vendor/highlight/LICENSE`
- Create: `internal/web/static/js/highlight.js`
- Modify: `internal/web/static/js/md.js`, `internal/web/static/js/changes.js`, `internal/web/static/js/task-files.js`, `internal/web/static/app.css`

**Interfaces:**
- Produces (`static/js/highlight.js`):
  - `languageFor(path: string): string|null`
  - `highlightInto(el: HTMLElement, text: string, language: string|null): void`
  - `highlightLine(text: string, language: string|null): DocumentFragment|string` — a highlighted fragment or the plain text

- [ ] **Step 1: The library**

```bash
V=internal/web/static/vendor/highlight && mkdir -p $V
curl -fsSL https://cdnjs.cloudflare.com/ajax/libs/highlight.js/11.9.0/es/highlight.min.js -o $V/highlight.min.js
curl -fsSL https://raw.githubusercontent.com/highlightjs/highlight.js/11.9.0/LICENSE -o $V/LICENSE
head -c 300 $V/highlight.min.js; grep -c "export" $V/highlight.min.js; wc -c $V/highlight.min.js
```

Expected: the file is an ES module (it contains `export`), ~120 KB; LICENSE starts with "BSD 3-Clause License". Check the languages with node:

```bash
cp $V/highlight.min.js /tmp/hl.mjs && node -e 'import("/tmp/hl.mjs").then(m => { const l = m.default.listLanguages(); console.log(l.length, ["php","javascript","typescript","go","python","sql","json","yaml","bash","css","xml","java","csharp","rust"].filter(x => !l.includes(x))) })'
```

Expected: `>= 30 []` (no language from the list is missing). If some are missing, use the `highlight.min.js` build (non-ES) of the same version and load it with `<script>` in `index.html`, and `highlight.js` uses `window.hljs`; note the decision in the ledger.

- [ ] **Step 2: The `highlight.js` module**

`internal/web/static/js/highlight.js`:

```js
import hljs from "../vendor/highlight/highlight.min.js";

// Above these limits we do not highlight: a huge diff or file must not block the page.
const MAX_LINES = 5000;
const MAX_BYTES = 500 * 1024;

// extension -> highlight.js language (only what exists in the "common" build)
const EXT = {
  php: "php", js: "javascript", mjs: "javascript", cjs: "javascript", jsx: "javascript",
  ts: "typescript", tsx: "typescript", go: "go", py: "python", rb: "ruby", java: "java",
  kt: "kotlin", swift: "swift", cs: "csharp", c: "c", h: "c", cpp: "cpp", hpp: "cpp", rs: "rust",
  sql: "sql", json: "json", yml: "yaml", yaml: "yaml", toml: "ini", ini: "ini", env: "ini",
  sh: "bash", bash: "bash", zsh: "bash", css: "css", scss: "scss", less: "less",
  html: "xml", htm: "xml", xml: "xml", svg: "xml", vue: "xml", svelte: "xml", twig: "xml",
  md: "markdown", diff: "diff", patch: "diff", lua: "lua", pl: "perl", r: "r",
};

// languageFor: the language by file name ("x.blade.php" -> php); null = unknown
export function languageFor(path) {
  const name = String(path || "").split(/[\\/]/).pop().toLowerCase();
  if (name === "dockerfile") return hljs.getLanguage("dockerfile") ? "dockerfile" : null;
  if (name === "makefile") return hljs.getLanguage("makefile") ? "makefile" : null;
  const ext = name.includes(".") ? name.split(".").pop() : "";
  const lang = EXT[ext] || null;
  return lang && hljs.getLanguage(lang) ? lang : null;
}

function tooBig(text) {
  if (text.length > MAX_BYTES) return true;
  let n = 0;
  for (let i = 0; i < text.length; i++) if (text.charCodeAt(i) === 10 && ++n > MAX_LINES) return true;
  return false;
}

// highlightInto: the highlighted text in el (highlight.js escapes the text; no HTML from the content gets in).
// language null = guessed among the usual languages; text too large = plain text.
export function highlightInto(el, text, language) {
  text = String(text ?? "");
  if (tooBig(text)) { el.textContent = text; return; }
  try {
    const res = language && hljs.getLanguage(language)
      ? hljs.highlight(text, { language, ignoreIllegals: true })
      : hljs.highlightAuto(text);
    el.innerHTML = res.value;
    el.classList.add("hljs");
  } catch {
    el.textContent = text;
  }
}

// highlightLine: a single line of code (without the +/- prefix), as a fragment; unknown = plain text
export function highlightLine(text, language) {
  if (!language || !hljs.getLanguage(language) || text.length > 2000) return text;
  try {
    const t = document.createElement("template");
    t.innerHTML = hljs.highlight(text, { language, ignoreIllegals: true }).value;
    return t.content;
  } catch {
    return text;
  }
}
```

- [ ] **Step 3: Applying it**

`md.js`, in the ``` block (`if (/^\s*```/.test(line))`): keep the tag (`const tag = /^\s*```\s*([\w#+.-]*)/.exec(line)[1].toLowerCase();` before `i++`), and for the block that is not a diff:

```js
      if (!diffy) {
        const pre = el("pre", { class: "md-pre" });
        const code = el("code", {});
        highlightInto(code, body.join("\n"), tag ? (languageFor("x." + tag) || tag) : null);
        pre.append(code);
        root.append(pre);
        continue;
      }
```

(`import { highlightInto, languageFor } from "./highlight.js";`; `languageFor("x.php")` turns extensions like `php`, `ts` into languages; a tag like `javascript` goes directly to `highlightInto`, which checks it with `hljs.getLanguage`.)

`changes.js`: `lineNode(text)` receives the language:

```js
  function lineNode(text, lang) {
    const c = text[0];
    const cls = c === "+" ? "diff-add" : c === "-" ? "diff-del" : c === "\\" ? "diff-meta" : "diff-ctx";
    if (text === "") return el("div", { class: `diff-line ${cls}` }, " ");
    if (c === "\\") return el("div", { class: `diff-line ${cls}` }, text);
    // the prefix (+, -, space) stays separate; the code after it is highlighted
    return el("div", { class: `diff-line ${cls}` }, el("span", { class: "diff-sign" }, c), highlightLine(text.slice(1), lang));
  }
```

and `diffNode(f)` computes `const lang = languageFor(f.path);` and calls `lineNode(line, lang)`. `diffNode` is exported for the file modal: `export function diffBlock(path, hunks)` which returns the same node (`diffNode({ path, hunks })`), defined at module level (take `hunkHeader`, `lineNode`, `diffNode` out of `changesView` to module level).

`task-files.js`: `el("pre", { class: "tfiles-text" }, text)` becomes

```js
(() => { const pre = el("pre", { class: "tfiles-text" }); highlightInto(pre, text, languageFor(f.name)); return pre; })()
```

`app.css`: the token colors, from the theme's variables (adapt the variable names to those in the file's `:root`: look for `--` in the first lines):

```css
/* syntax highlighting (highlight.js): the colors come from the theme, not from a highlight.js theme */
.hljs-keyword, .hljs-selector-tag, .hljs-built_in, .hljs-type { color: #c792ea; }
.hljs-string, .hljs-regexp, .hljs-addition, .hljs-attribute .hljs-string { color: #a5d6a7; }
.hljs-number, .hljs-literal, .hljs-symbol { color: #f9c784; }
.hljs-comment, .hljs-quote { color: #7d8799; font-style: italic; }
.hljs-title, .hljs-title.function_, .hljs-section { color: #82aaff; }
.hljs-variable, .hljs-template-variable, .hljs-params { color: #e0e6f0; }
.hljs-attr, .hljs-attribute, .hljs-property { color: #89ddff; }
.hljs-meta, .hljs-doctag { color: #ff9e80; }
.hljs-tag, .hljs-name { color: #f07178; }
.diff-sign { display: inline-block; width: 1.2em; opacity: .7; user-select: none; }
```

(Keep the contrast with the `.diff-add` / `.diff-del` backgrounds; if the theme already has variables for accent/green/blue, use them instead of the fixed colors.)

- [ ] **Step 4: Verification**

```bash
for f in highlight md changes task-files; do cp internal/web/static/js/$f.js /tmp/$f.mjs && node --check /tmp/$f.mjs || echo FAIL $f; done
go build ./... && go test ./internal/web/
```

Expected: no output from node, the tests pass (the static files are included through `embed`, they are not tested in Go).

- [ ] **Step 5: Commit**

```bash
git add internal/web/static
git commit -m "ui: syntax highlighting with highlight.js (markdown, diffs, previews)"
```

---

### Task 4: The Modified tab and the file modal

**Files:**
- Create: `internal/web/static/js/file-view.js`, `internal/web/static/js/modified.js`
- Modify: `internal/web/static/js/task-modal.js`, `internal/web/static/js/changes.js`, `internal/web/static/js/md.js`, `internal/web/static/app.css`

**Interfaces:**
- Consumes: `highlightInto`, `languageFor` (Task 3); `diffBlock(path, hunks)` from `changes.js` (Task 3); the endpoints from Task 2.
- Produces:
  - `openFileView({ taskId, subTaskId, path }): void` (`file-view.js`) — opens the modal over the task modal
  - `modifiedView({ onOpen }): { el, show(data), error(msg) }` (`modified.js`)
  - `changeStats(data, onOpen)` in `md.js`: the values get `path` and `open()`.

- [ ] **Step 1: `file-view.js`**

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { highlightInto, languageFor } from "./highlight.js";
import { diffBlock } from "./changes.js";
import { statBadge } from "./md.js";

// openFileView: the modal with the file as it is now, the lines changed by the task marked in the margin,
// and a switch to Diff. It closes with Esc, with x or with a click outside.
export async function openFileView({ taskId, subTaskId, path }) {
  const q = new URLSearchParams({ path });
  if (subTaskId && subTaskId !== taskId) q.set("task", String(subTaskId));
  let v;
  try {
    v = await api(`/api/tasks/${taskId}/file?${q}`);
  } catch (err) {
    toast(err.message);
    return;
  }
  const lang = languageFor(path);
  let added = 0, removed = 0;
  for (const run of v.runs || []) for (const f of run.files || []) { added += f.added; removed += f.removed; }

  const fileBody = el("div", { class: "fv-file" });
  const diffBody = el("div", { class: "fv-diff", hidden: true });
  let mode = "file";
  const toggle = el("button", { type: "button", class: "btn small" }, "Diff");
  toggle.addEventListener("click", () => {
    mode = mode === "file" ? "diff" : "file";
    fileBody.hidden = mode !== "file";
    diffBody.hidden = mode !== "diff";
    toggle.textContent = mode === "file" ? "Diff" : "File";
  });
  const copy = el("button", { type: "button", class: "btn small", onclick: async () => {
    try { await navigator.clipboard.writeText(path); toast("Path copied"); } catch { toast(path); }
  } }, "Copy path");

  // the Diff view: the task's diffs on the file, by run
  for (const run of v.runs || []) {
    diffBody.append(el("h4", { class: "change-run" }, `${run.agent || "?"} · ${new Date(run.at).toLocaleString()}`));
    for (const f of run.files || []) diffBody.append(diffBlock(f.path, f.hunks));
  }

  // the File view
  const note = (t) => el("p", { class: "hint" }, t);
  if (!v.exists) {
    fileBody.append(note("The file no longer exists."));
    toggle.click();
  } else if (v.binary) {
    fileBody.append(note("Binary file: no preview. See Diff."));
  } else if (v.tooLarge) {
    fileBody.append(note("The file is larger than 1 MB: no preview. See Diff."));
  } else {
    fileBody.append(note(v.exact
      ? "Markers show this task's changes; the file may have changed since."
      : "This task's changes can't be placed on lines (a change was too large or had no line numbers); see Diff."));
    fileBody.append(codeWithMarkers(v.content, lang, v.exact ? v.markers : null));
  }

  const cut = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1;
  const close = () => { overlay.remove(); document.removeEventListener("keydown", onKey, true); };
  const onKey = (e) => { if (e.key === "Escape") { e.stopPropagation(); close(); } };
  const box = el("div", { class: "modal fv", role: "dialog", "aria-modal": "true", "aria-label": path },
    el("div", { class: "fv-head" },
      el("span", { class: "change-path" }, cut ? el("span", { class: "change-dir" }, path.slice(0, cut)) : null,
        el("span", { class: "change-name" }, path.slice(cut))),
      statBadge({ added, removed }),
      el("span", { class: "fv-actions" }, toggle, copy,
        el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: close }, "×"))),
    fileBody, diffBody);
  const overlay = el("div", { class: "modal-overlay fv-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  document.addEventListener("keydown", onKey, true); // capture: Esc closes only the file modal, not the task one too
  document.body.append(overlay);
  fileBody.querySelector(".fv-mark")?.scrollIntoView({ block: "center" });
}

// codeWithMarkers: the highlighted code with line numbers and markers in the margin. We highlight all the text once
// (multi-line context stays correct), then we cut the HTML into lines.
function codeWithMarkers(text, lang, markers) {
  const tmp = el("code", {});
  highlightInto(tmp, text, lang);
  const lines = splitHighlighted(tmp);
  const kind = new Map();
  for (const n of markers?.added || []) kind.set(n, "added");
  for (const n of markers?.modified || []) kind.set(n, "modified");
  const deleted = new Set(markers?.deleted || []);
  const rows = el("div", { class: "fv-code" });
  const frag = document.createDocumentFragment();
  lines.forEach((html, i) => {
    const n = i + 1;
    const k = kind.get(n);
    const row = el("div", { class: "fv-line" + (k ? ` fv-mark fv-${k}` : "") + (deleted.has(n) ? " fv-del-before" : "") },
      el("span", { class: "fv-num" }, String(n)),
      el("span", { class: "fv-gutter" }));
    const code = el("span", { class: "fv-text hljs" });
    code.innerHTML = html || " "; // html comes from highlight.js (already escaped), or the empty line
    row.append(code);
    frag.append(row);
  });
  if (deleted.has(lines.length + 1)) frag.append(el("div", { class: "fv-line fv-mark fv-del-before fv-end" }, el("span", { class: "fv-num" }, ""), el("span", { class: "fv-gutter" })));
  rows.append(frag);
  return rows;
}

// splitHighlighted: splits the highlighted HTML into lines, closing and reopening the <span>s
// open at the end of each line (a multi-line comment stays highlighted).
function splitHighlighted(code) {
  const out = [];
  let cur = "";
  const open = [];
  const walk = (node) => {
    for (const ch of node.childNodes) {
      if (ch.nodeType === Node.TEXT_NODE) {
        const parts = ch.textContent.split("\n");
        parts.forEach((p, i) => {
          if (i > 0) {
            out.push(cur + "</span>".repeat(open.length));
            cur = open.map((c) => `<span class="${c}">`).join("");
          }
          cur += p.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
        });
      } else if (ch.nodeType === Node.ELEMENT_NODE) {
        const cls = ch.getAttribute("class") || "";
        open.push(cls);
        cur += `<span class="${cls}">`;
        walk(ch);
        open.pop();
        cur += "</span>";
      }
    }
  };
  walk(code);
  out.push(cur);
  if (out.length > 1 && out[out.length - 1] === "") out.pop(); // the last "\n" of the file
  return out;
}
```

(Check the overlay's class name used by the task modal in `task-modal.js` — `grep -n "overlay" internal/web/static/js/task-modal.js` — and use the same base CSS classes, so the style is the same; `fv-overlay` only adds a higher `z-index`.)

- [ ] **Step 2: `modified.js` and the tab**

`internal/web/static/js/modified.js`:

```js
import { el, clock } from "./ui.js";
import { statBadge } from "./md.js";

// modifiedView: the "Modified" tab of a task: a row per file (and per sub-task); click = onOpen(file).
export function modifiedView({ onOpen }) {
  const root = el("div", { class: "modified" }, el("p", { class: "hint" }, "Loading..."));
  function row(f, ownTaskId) {
    const cut = Math.max(f.path.lastIndexOf("/"), f.path.lastIndexOf("\\")) + 1;
    return el("button", { type: "button", class: "change-file modified-row", onclick: () => onOpen(f) },
      el("span", { class: "change-path" },
        cut ? el("span", { class: "change-dir" }, f.path.slice(0, cut)) : null,
        el("span", { class: "change-name" }, f.path.slice(cut))),
      f.taskId !== ownTaskId ? el("span", { class: "modified-ref" }, f.ref) : null,
      statBadge({ added: f.added, removed: f.removed, kind: f.created ? "create" : "edit" }),
      el("span", { class: "modified-meta" }, `${f.agent || "?"} · ${clock(f.at)}`));
  }
  return {
    el: root,
    show(data, ownTaskId) {
      const files = data.files || [];
      if (!files.length) {
        root.replaceChildren(el("p", { class: "hint" }, "No file changes recorded for this task."),
          el("p", { class: "hint" }, "Changes made through shell commands are not captured as diffs."));
        return;
      }
      root.replaceChildren(...files.map((f) => row(f, ownTaskId)));
    },
    error(msg) { root.replaceChildren(el("p", { class: "hint" }, msg)); },
  };
}
```

`task-modal.js`:
- import `modifiedView` and `openFileView`;
- as for Changes: `const modified = modifiedView({ onOpen: (f) => openFileView({ taskId, subTaskId: f.taskId, path: f.path }) });`, `const modPane = el("div", { id: \`mod-${taskId}\`, role: "tabpanel", hidden: true }, modified.el);`, `const tabMod = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": modPane.id, onclick: () => setTab("modified") }, "Modified");`
- the tab goes into the tablist after `tabChg` and the pane after `chgPane`; `applyTab` gets `"modified"` in `names`, `tabMod` in `tabs`, `modPane` in `panes`, and calls `syncModified()`;
- `syncModified` (like `syncChanges`): when the tab is open and `data.changesCount` differs from the loaded one (`modCount`), it requests `/api/tasks/${taskId}/modified` with a `modSeq` counter (ignore old responses), then `modified.show(res, taskId)`; on error `modified.error(err.message)` and `modCount = null`;
- the tab's label: `tabMod.textContent = n ? \`Modified (${n})\` : "Modified"` after the response (n = the number of files);
- `changeStats(res)` in `syncChanges` becomes `changeStats(res, (path) => openFileView({ taskId, path }))`.
- `initialTab` / the type in the comment (`"conversation" | ... | "flow"`) also gets `"modified"`.

`changes.js`, in `fileNode`, next to the button (outside it, so that a click on the name still opens the whole diff):

```js
    const view = el("button", { type: "button", class: "btn small change-view", onclick: () => openFile?.(f.path) }, "View file");
    return el("div", { class: "change" }, el("div", { class: "change-row" }, btn, view), body);
```

with `changesView({ openFile } = {})` as a parameter, and in `task-modal.js` `changesView({ openFile: (path) => openFileView({ taskId, path }) })`.

`md.js`:
- `changeStats(data, onOpen)`: each value gets `path: f.path` and, if `onOpen` is given, `open: () => onOpen(f.path)`;
- in `inline`, the file label becomes clickable when `s.open` exists:

```js
      out.push(s ? el("span", { class: "md-file" + (s.open ? " md-file-link" : ""), role: s.open ? "button" : null, tabindex: s.open ? "0" : null,
        title: s.open ? "View file" : null, onclick: s.open ? () => s.open() : null,
        onkeydown: s.open ? (e) => { if (e.key === "Enter") s.open(); } : null }, el("code", {}, m[1]), statBadge(s)) : el("code", {}, m[1]));
```

(Check in `ui.js` that `el()` ignores `null` attributes; if not, build the attributes object conditionally.)

- [ ] **Step 3: CSS**

In `app.css`, next to the `.changes` / `.change-file` styles:

```css
/* file modal: code with line numbers and markers in the margin */
.fv-overlay { z-index: 60; }
.modal.fv { width: min(1100px, 96vw); max-height: 90vh; display: flex; flex-direction: column; }
.fv-head { display: flex; align-items: center; gap: 10px; padding: 12px 16px; border-bottom: 1px solid var(--line, #2a3240); }
.fv-actions { margin-left: auto; display: flex; gap: 6px; align-items: center; }
.fv-file, .fv-diff { overflow: auto; padding: 8px 0; }
.fv-code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12.5px; line-height: 1.55; }
.fv-line { display: flex; position: relative; }
.fv-num { width: 4em; text-align: right; padding-right: 10px; color: #6b7587; user-select: none; flex: none; }
.fv-gutter { width: 4px; flex: none; margin-right: 10px; }
.fv-added .fv-gutter { background: #4caf7a; }
.fv-modified .fv-gutter { background: #5b8def; }
.fv-added { background: rgba(76, 175, 122, .08); }
.fv-modified { background: rgba(91, 141, 239, .08); }
.fv-del-before::before { content: ""; position: absolute; left: calc(4em + 2px); top: -4px; border: 4px solid transparent; border-left-color: #e5534b; }
.fv-text { white-space: pre; padding-right: 16px; }
.change-row { display: flex; align-items: center; gap: 6px; }
.change-row .change-file { flex: 1; }
.modified-row { display: flex; gap: 10px; align-items: center; width: 100%; }
.modified-ref, .modified-meta { color: #8a94a6; font-size: 12px; }
.modified-meta { margin-left: auto; }
.md-file-link { cursor: pointer; text-decoration: underline dotted; }
```

(Replace the fixed colors with the theme's variables where they exist: look in `:root` in `app.css`.)

- [ ] **Step 4: Syntax check**

```bash
for f in file-view modified task-modal changes md; do cp internal/web/static/js/$f.js /tmp/$f.mjs && node --check /tmp/$f.mjs || echo FAIL $f; done
go build ./...
```

Expected: no output from node.

- [ ] **Step 5: Verification with headless Chrome (memory: verify the UI with screenshots)**

On a test copy (temporary HOME, port 7791, project on pause), with a task that has in `task_changes` a `create` and an `edit` on a real `.php` file from the project folder, a sub-task with a `.ts`, and a report with ` ```php ` and an `app/x.php` in backticks:
- the Modified tab: the rows, the T-N label on the sub-task, `Modified (N)`;
- click on a row: the modal with line numbers, green/blue markers, highlighted code, the note; Diff toggles; Esc closes only the file modal;
- Changes: the highlighted diff, the View file button;
- Conversation: the ```php block highlighted, the file name clickable;
- an ```html block with `<script>alert(1)</script>` in the report: it appears as highlighted text, it does not execute.
Measure with `getBoundingClientRect` that the modal fits at 1280x720 and 1000x700 and take screenshots.

- [ ] **Step 6: Commit**

```bash
git add internal/web/static
git commit -m "ui: Modified tab and file modal with markers in the margin"
```

---

### Task 5: Final verification and documentation

- [ ] **Step 1: The checks from the conventions**

```bash
go vet ./... && go build -race ./... && go test ./... \
 && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```

- [ ] **Step 2: Documentation**

`CLAUDE.md`, after the entry "chat doar de citire":

```
Done (syntax-highlighted code and modified files, spec in docs/superpowers/specs/2026-10-09-foreman-code-view-design.md):
highlight.js 11.9.0 (common build, static/vendor/highlight, BSD-3) through static/js/highlight.js (languageFor,
highlightInto, highlightLine; no highlighting above 5000 lines / 500 KB) in markdown, diffs and previews. The Modified
tab on a task (GET /api/tasks/{id}/modified, with the sub-tasks) and the file modal (file-view.js, GET
/api/tasks/{id}/file?path=&task=): the file as it is now on disk, only paths from task_changes, through os.OpenRoot, max 1 MB,
binary = NUL in the first 8 KB; the added/modified/deleted markers from store.FileMarkers (hunks applied in order;
exact=false without line numbers / truncated / Write without hunks). Opened from Modified, "View file" from Changes and
the +/- file names from reports.
```

Spec: `Status: implemented (2026-10-09).`

- [ ] **Step 3: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-09-foreman-code-view-design.md
git commit -m "docs: syntax highlighting, Modified tab and file modal"
```
