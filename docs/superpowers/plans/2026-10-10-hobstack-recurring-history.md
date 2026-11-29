# Run history for recurring tasks: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A "Run history" modal per recurring task: the files of all the runs (the latest version per path) and the list of runs with each one's report.

**Architecture:** Everything is read from the existing data (`tasks.recurring_id`, `tasks.result`, `task_files`), without a migration. The store gets three queries (paginated history, totals, recursive files), the web gets two new endpoints and the `runs` field on the recurring task. The UI is a new module `recurring-history.js` (the same classes as the task modal) that reuses `taskFilesView` for files, opened through the route `#/p/<pid>/tasks/recurring/<rid>`.

**Tech Stack:** Go 1.x (net/http, database/sql with modernc.org/sqlite), vanilla JS (ES modules), CSS in `internal/web/static/app.css`.

**Spec:** `docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md`

## Global Constraints

- No migration, no AI, no new dependencies.
- Everything the user sees is in English; the code comments stay in Romanian (without diacritics, as in the rest of the code).
- `go vet ./...` and `go build -race ./...` must pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` and `GOOS=windows go build ./cmd/hobstack` (delete the `hobstack.exe` binary left in the folder).
- The JS is checked by copying the file as `.mjs` and running `node --check` (on `.js` it does not catch the syntax errors).
- Pagination: `limit` 1..50, default 20; `before` = the id of the last run received.
- The report's excerpt: the first paragraph (up to the first empty line), max 300 characters.
- Files: the first 10 entries, then "Show all N". Runs: the first 20, then "Load more".
- Downloading / previewing the files go only through the existing `GET /api/task-files/{id}`.
- The repo may have uncommitted changes from other sessions (e.g. `workspace.js`): at commit add only your hunks; if a file also has foreign changes, ask before the commit.
- Do not restart the server if `pgrep -f "claude -p"` finds active agents.

## Review Focus

1. Archived run (Delete on the board): it stays in the history (dimmed, "Deleted") and its files stay in Files - tested in Task 1 (`RecurringHistory` / `RecurringFiles` include the archived ones) and Task 2.
2. Pagination when a new run appears between two "Load more": `before` on id does not duplicate and does not skip runs - tested in Task 1 (`before`).
3. Task deleted while the modal is open or an old link `#/p/<pid>/tasks/recurring/<rid>`: 404 -> the message "This recurring task no longer exists", not an empty error - tested in Task 2 (404) and checked manually in Task 4.
4. File with the same path delivered by different runs: a single entry with the versions below, each with its own T-N - tested in Task 2 (`/files`).
5. Invalid `before` / `limit` (text, negative, 0, 51): 400 with a message, not 500 - tested in Task 2.

---

### Task 1: Store - history, totals, files

**Files:**
- Modify: `internal/store/recurring.go` (add at the end)
- Test: `internal/store/recurring_test.go` (add at the end)

**Interfaces:**
- Consumes: `Task`, `taskCols`, `scanTask`, `TaskFile`, `taskFileCols`, `queryTaskFiles`, `CountTaskFilesTree`, `ArchiveTasks` (existing).
- Produces:
  - `type RecurringCounts struct { Total, Done, Open, Archived int }` (json `total`, `done`, `open`, `archived`)
  - `type RecurringRun struct { Task; Files int }` (json: the task's fields + `files`)
  - `func (s *Store) RecurringCounts(id int64) (RecurringCounts, error)`
  - `func (s *Store) RecurringHistory(id, before int64, limit int) ([]RecurringRun, bool, error)` (bool = there are more runs)
  - `func (s *Store) RecurringFiles(id int64) ([]TaskFile, error)` (newest first; includes the archived ones and the sub-tasks)

- [ ] **Step 1: Write the failing test**

Add at the end of `internal/store/recurring_test.go`:

```go
func TestRecurringHistory(t *testing.T) {
	s, p, lead := recurringFixture(t)
	mk := func(title string) RecurringTask {
		r := RecurringTask{ProjectID: p.ID, Title: title, AssigneeID: &lead.ID,
			Schedule: schedule.Spec{Kind: schedule.KindDaily, At: "09:00"}, Enabled: true, NextRunAt: time.Now()}
		if err := s.CreateRecurring(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	scout, other := mk("Scout"), mk("Other")
	run := func(r RecurringTask, parent *int64) Task {
		task := Task{ProjectID: p.ID, Title: r.Title, AssigneeID: lead.ID, ByUser: true, ParentTaskID: parent}
		if parent == nil {
			task.RecurringID = &r.ID
		}
		if err := s.CreateTask(&task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	file := func(task Task, path string) TaskFile {
		f := TaskFile{TaskID: task.ID, ProjectID: p.ID, AgentID: &lead.ID, AgentName: lead.Name,
			Path: path, Name: path, Stored: "x-" + path, Size: 3, Mime: "text/plain"}
		if err := s.AddTaskFile(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	r1, r2, r3 := run(scout, nil), run(scout, nil), run(scout, nil)
	sub := run(scout, &r3.ID) // sub-task of run 3 (without recurring_id)
	o1 := run(other, nil)
	if _, err := s.db.Exec(`UPDATE tasks SET status = 'done', result = 'found 2' WHERE id IN (?, ?)`, r1.ID, r3.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveTasks([]int64{r2.ID}, r2.ID); err != nil {
		t.Fatal(err)
	}
	f1 := file(r1, "leads.csv")
	f2 := file(r2, "leads.csv") // the archived run: the file stays
	f3 := file(sub, "notes.md")
	f4 := file(r3, "leads.csv")
	file(o1, "other.csv")

	// totals: 3 runs (the sub-task is not a run), 2 done, 0 open, 1 archived
	c, err := s.RecurringCounts(scout.ID)
	if err != nil || c != (RecurringCounts{Total: 3, Done: 2, Open: 0, Archived: 1}) {
		t.Fatalf("counts: %+v %v", c, err)
	}

	// history: newest first, archived included, another task excluded
	runs, more, err := s.RecurringHistory(scout.ID, 0, 20)
	if err != nil || more || len(runs) != 3 || runs[0].ID != r3.ID || runs[1].ID != r2.ID || runs[2].ID != r1.ID {
		t.Fatalf("history: %+v %v %v", runs, more, err)
	}
	if runs[0].Files != 2 || runs[1].Files != 1 || runs[0].Result != "found 2" || runs[1].Status != "archived" {
		t.Fatalf("campuri: %+v", runs)
	}

	// pagination: limit 2 -> more; before = the last received -> the rest
	page, more, err := s.RecurringHistory(scout.ID, 0, 2)
	if err != nil || !more || len(page) != 2 {
		t.Fatalf("pagina 1: %+v %v %v", page, more, err)
	}
	r4 := run(scout, nil) // a new run between pages does not break page 2
	page, more, err = s.RecurringHistory(scout.ID, page[1].ID, 2)
	if err != nil || more || len(page) != 1 || page[0].ID != r1.ID {
		t.Fatalf("pagina 2: %+v %v %v", page, more, err)
	}
	if runs, _, _ := s.RecurringHistory(scout.ID, 0, 20); runs[0].ID != r4.ID {
		t.Fatalf("rularea noua nu e prima: %+v", runs)
	}

	// files: of the runs (and archived) and of the sub-tasks, newest first
	files, err := s.RecurringFiles(scout.ID)
	if err != nil || len(files) != 4 {
		t.Fatalf("files: %+v %v", files, err)
	}
	if files[0].ID != f4.ID || files[1].ID != f3.ID || files[2].ID != f2.ID || files[3].ID != f1.ID {
		t.Fatalf("ordine: %+v", files)
	}

	// task without runs
	empty := mk("Empty")
	if runs, more, err := s.RecurringHistory(empty.ID, 0, 20); err != nil || more || len(runs) != 0 || runs == nil {
		t.Fatalf("goala: %+v %v %v", runs, more, err)
	}
	if files, err := s.RecurringFiles(empty.ID); err != nil || len(files) != 0 {
		t.Fatalf("goala files: %+v %v", files, err)
	}
}
```

- [ ] **Step 2: Run the test and check that it fails**

Run: `go test ./internal/store/ -run TestRecurringHistory`
Expected: FAIL at compilation (`s.RecurringCounts undefined`, `RecurringCounts`, `RecurringHistory`, `RecurringFiles`).

- [ ] **Step 3: Implement**

Add at the end of `internal/store/recurring.go`:

```go
// RecurringCounts: the runs of a recurring task, by state (open = not Done yet, without the archived ones).
type RecurringCounts struct {
	Total    int `json:"total"`
	Done     int `json:"done"`
	Open     int `json:"open"`
	Archived int `json:"archived"`
}

func (s *Store) RecurringCounts(id int64) (RecurringCounts, error) {
	var c RecurringCounts
	err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(status = 'done'), 0),
		COALESCE(SUM(status NOT IN ('done', 'archived')), 0), COALESCE(SUM(status = 'archived'), 0)
		FROM tasks WHERE recurring_id = ?`, id).Scan(&c.Total, &c.Done, &c.Open, &c.Archived)
	return c, err
}

// RecurringRun: a task created by the recurring task, with the number of its files and its sub-tasks' files (with versions).
type RecurringRun struct {
	Task
	Files int `json:"files"`
}

// RecurringHistory: the task's runs (and the archived ones), newest first. before > 0 returns
// only the runs older than it (stable pagination when new runs appear); bool = there are more.
func (s *Store) RecurringHistory(id, before int64, limit int) ([]RecurringRun, bool, error) {
	tasks, err := s.recurringTasks(id, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	more := len(tasks) > limit
	if more {
		tasks = tasks[:limit]
	}
	out := make([]RecurringRun, 0, len(tasks))
	for _, t := range tasks {
		n, err := s.CountTaskFilesTree(t.ID)
		if err != nil {
			return nil, false, err
		}
		out = append(out, RecurringRun{Task: t, Files: n})
	}
	return out, more, nil
}

// recurringTasks reads everything before other queries (rows closed on exit).
func (s *Store) recurringTasks(id, before int64, n int) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks WHERE recurring_id = ? AND (? = 0 OR id < ?)
		ORDER BY id DESC LIMIT ?`, id, before, before, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RecurringFiles: the files of the runs (and of the archived ones) and of their sub-tasks, newest first.
func (s *Store) RecurringFiles(id int64) ([]TaskFile, error) {
	return s.queryTaskFiles(`WITH RECURSIVE sub(id) AS (
			SELECT id FROM tasks WHERE recurring_id = ?
			UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_task_id = sub.id WHERE t.status != 'archived')
		SELECT `+taskFileCols+` FROM task_files WHERE task_id IN (SELECT id FROM sub) ORDER BY id DESC`, id)
}
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/store/`
Expected: PASS (and the old tests).

- [ ] **Step 5: Commit**

```bash
git add internal/store/recurring.go internal/store/recurring_test.go
git commit -m "store: the history, totals and files of a recurring task"
```

---

### Task 2: API - runs, history, files

**Files:**
- Modify: `internal/web/api_recurring.go` (recurringView + two new handlers)
- Modify: `internal/web/api_task_files.go:19-47` (fileVersion / fileGroup / groupFiles + withRefs)
- Modify: `internal/web/server.go:140` (the new routes, next to `POST /api/recurring/{id}/run`)
- Test: `internal/web/recurring_test.go` (add at the end)

**Interfaces:**
- Consumes: `store.RecurringCounts`, `store.RecurringHistory`, `store.RecurringFiles`, `store.RecurringRun` (Task 1); `addTaskFile` (test helper from `task_files_test.go`).
- Produces:
  - `recurringView.Runs int` (json `runs`) on all the responses with recurring tasks (the project's detail, POST, PUT).
  - `GET /api/recurring/{id}/history?before=&limit=` -> `{recurring: recurringView, counts: RecurringCounts, runs: [runView], more: bool}`; `runView` = the task's fields + `files`, `ref` ("T-70"), `assignee` (the agent's name).
  - `GET /api/recurring/{id}/files` -> `{user: [fileGroup], files: [fileGroup], subtasks: []}`, with `ref` on the group and `taskId` + `ref` on each version.
  - `fileGroup.Ref string` (json `ref,omitempty`), `fileVersion.TaskID int64` (json `taskId`), `fileVersion.Ref string` (json `ref,omitempty`).

- [ ] **Step 1: Write the failing test**

Add at the end of `internal/web/recurring_test.go` (add `"hobstack/internal/schedule"`, `"hobstack/internal/store"` and `"time"` to the imports):

```go
func TestRecurringHistoryAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	rec := store.RecurringTask{ProjectID: p.ID, Title: "Scout", AssigneeID: &root.ID,
		Schedule: schedule.Spec{Kind: schedule.KindDaily, At: "09:00"}, Enabled: true, NextRunAt: time.Now()}
	if err := e.st.CreateRecurring(&rec); err != nil {
		t.Fatal(err)
	}
	run := func() store.Task {
		task := store.Task{ProjectID: p.ID, Title: "Scout", AssigneeID: root.ID, ByUser: true, RecurringID: &rec.ID}
		if err := e.st.CreateTask(&task); err != nil {
			t.Fatal(err)
		}
		return task
	}
	r1, r2 := run(), run()
	e.addTaskFile(t, r1, "leads.csv", "text/csv", "a")
	e.addTaskFile(t, r2, "leads.csv", "text/csv", "ab")
	e.addTaskFile(t, r2, "round2.md", "text/markdown", "# r2")
	base := "/api/recurring/" + itoa(rec.ID)

	// runs in the project's detail
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	if !strings.Contains(string(raw), `"runs":2`) {
		t.Fatalf("detaliu fara runs: %s", raw)
	}

	var h struct {
		Recurring struct {
			ID   int64 `json:"id"`
			Runs int   `json:"runs"`
		} `json:"recurring"`
		Counts struct {
			Total int `json:"total"`
			Open  int `json:"open"`
		} `json:"counts"`
		Runs []struct {
			ID       int64  `json:"id"`
			Ref      string `json:"ref"`
			Assignee string `json:"assignee"`
			Files    int    `json:"files"`
			Status   string `json:"status"`
		} `json:"runs"`
		More bool `json:"more"`
	}
	code, raw := e.do(t, "GET", base+"/history", nil)
	json.Unmarshal(raw, &h)
	if code != 200 || h.Recurring.ID != rec.ID || h.Recurring.Runs != 2 || h.Counts.Total != 2 || h.Counts.Open != 2 || h.More {
		t.Fatalf("history: %d %s", code, raw)
	}
	if len(h.Runs) != 2 || h.Runs[0].ID != r2.ID || h.Runs[0].Ref != r2.Ref() || h.Runs[0].Assignee != root.Name || h.Runs[0].Files != 2 {
		t.Fatalf("runs: %s", raw)
	}

	// pagination
	h.Runs = nil
	_, raw = e.do(t, "GET", base+"/history?limit=1", nil)
	json.Unmarshal(raw, &h)
	if len(h.Runs) != 1 || !h.More || h.Runs[0].ID != r2.ID {
		t.Fatalf("limit=1: %s", raw)
	}
	h.Runs = nil
	_, raw = e.do(t, "GET", base+"/history?limit=1&before="+itoa(r2.ID), nil)
	json.Unmarshal(raw, &h)
	if len(h.Runs) != 1 || h.More || h.Runs[0].ID != r1.ID {
		t.Fatalf("before: %s", raw)
	}

	// invalid parameters -> 400; nonexistent task -> 404
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=x", "?before=-1", "?before=x"} {
		if code, raw := e.do(t, "GET", base+"/history"+q, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, code, raw)
		}
	}
	for _, path := range []string{"/api/recurring/9999/history", "/api/recurring/9999/files"} {
		if code, _ := e.do(t, "GET", path, nil); code != http.StatusNotFound {
			t.Errorf("%s: %d", path, code)
		}
	}

	// files: grouped by path, latest version on top, the versions with ref
	var f struct {
		Files []struct {
			Path     string `json:"path"`
			Ref      string `json:"ref"`
			Size     int64  `json:"size"`
			Versions []struct {
				TaskID int64  `json:"taskId"`
				Ref    string `json:"ref"`
			} `json:"versions"`
		} `json:"files"`
		Subtasks []any `json:"subtasks"`
	}
	code, raw = e.do(t, "GET", base+"/files", nil)
	json.Unmarshal(raw, &f)
	if code != 200 || len(f.Files) != 2 || f.Subtasks == nil {
		t.Fatalf("files: %d %s", code, raw)
	}
	var leads = f.Files[0]
	if leads.Path != "leads.csv" {
		leads = f.Files[1]
	}
	if leads.Ref != r2.Ref() || leads.Size != 2 || len(leads.Versions) != 1 || leads.Versions[0].TaskID != r1.ID || leads.Versions[0].Ref != r1.Ref() {
		t.Fatalf("leads.csv: %s", raw)
	}
}
```

- [ ] **Step 2: Run the test and check that it fails**

Run: `go test ./internal/web/ -run TestRecurringHistoryAPI`
Expected: FAIL (`"runs":2` is missing from the detail, and `/history` gives 404/405).

- [ ] **Step 3: Implement the versions with ref in `api_task_files.go`**

Replace `fileVersion`, `fileGroup` and `groupFiles` (lines 19-47) with:

```go
// fileVersion: an older handover of the same path.
type fileVersion struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"taskId"`
	Ref       string    `json:"ref,omitempty"` // T-N, only where files come from several tasks (Run history)
	Size      int64     `json:"size"`
	AgentName string    `json:"agentName"`
	CreatedAt time.Time `json:"createdAt"`
}

// fileGroup: the latest version of a path, with the older versions.
type fileGroup struct {
	store.TaskFile
	Ref      string        `json:"ref,omitempty"`
	Versions []fileVersion `json:"versions"`
}

// groupFiles: the list comes newest first; the first appearance of a path is the current version.
// The order of the groups = the order of the current versions (newest first).
func groupFiles(list []store.TaskFile) []fileGroup {
	out := []fileGroup{}
	at := map[string]int{} // path -> index in out
	for _, f := range list {
		if i, ok := at[f.Path]; ok {
			out[i].Versions = append(out[i].Versions, fileVersion{ID: f.ID, TaskID: f.TaskID, Size: f.Size, AgentName: f.AgentName, CreatedAt: f.CreatedAt})
			continue
		}
		at[f.Path] = len(out)
		out = append(out, fileGroup{TaskFile: f, Versions: []fileVersion{}})
	}
	return out
}

// withRefs puts the task's T-N on each group and version (refs: task id -> "T-N").
func withRefs(groups []fileGroup, refs map[int64]string) []fileGroup {
	for i := range groups {
		groups[i].Ref = refs[groups[i].TaskID]
		for j := range groups[i].Versions {
			groups[i].Versions[j].Ref = refs[groups[i].Versions[j].TaskID]
		}
	}
	return groups
}
```

- [ ] **Step 4: Implement `runs` and the handlers in `api_recurring.go`**

Add `"strconv"` to the imports. In `recurringView` add the field and the computation:

```go
type recurringView struct {
	store.RecurringTask
	ScheduleText string        `json:"scheduleText"`
	Assignee     string        `json:"assignee"` // "" = the first stage
	LastTask     *lastTaskView `json:"lastTask"`
	Runs         int           `json:"runs"` // the tasks created by the recurring task (and archived)
}
```

and in `func (s *Server) recurringView(...)`, before `return v`:

```go
	if c, err := s.st.RecurringCounts(r.ID); err == nil {
		v.Runs = c.Total
	}
```

At the end of the file add:

```go
// runView: a run from Run history.
type runView struct {
	store.RecurringRun
	Ref      string `json:"ref"`
	Assignee string `json:"assignee"`
}

// recurringHistory: the Run history modal (the runs, newest first, paginated with before).
func (s *Server) recurringHistory(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	rec, err := s.st.GetRecurring(id)
	if err != nil {
		fail(w, err)
		return
	}
	before, limit, err := historyPage(r)
	if err != nil {
		fail(w, err)
		return
	}
	runs, more, err := s.st.RecurringHistory(id, before, limit)
	if err != nil {
		fail(w, err)
		return
	}
	counts, err := s.st.RecurringCounts(id)
	if err != nil {
		fail(w, err)
		return
	}
	names := map[int64]string{} // agent -> name, a single read per agent
	out := make([]runView, len(runs))
	for i, run := range runs {
		name, ok := names[run.AssigneeID]
		if !ok {
			if a, err := s.st.GetAgent(run.AssigneeID); err == nil {
				name = a.Name
			}
			names[run.AssigneeID] = name
		}
		out[i] = runView{RecurringRun: run, Ref: run.Ref(), Assignee: name}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recurring": s.recurringView(rec), "counts": counts, "runs": out, "more": more})
}

// historyPage reads ?before= (id, >= 0) and ?limit= (1..50, default 20).
func historyPage(r *http.Request) (int64, int, error) {
	q := r.URL.Query()
	before, limit := int64(0), 20
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, 0, badRequest("invalid before")
		}
		before = n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 50 {
			return 0, 0, badRequest("limit must be between 1 and 50")
		}
		limit = n
	}
	return before, limit, nil
}

// recurringFiles: the files of all the runs, grouped by path (like the Files tab), with T-N on versions.
func (s *Server) recurringFiles(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetRecurring(id); err != nil {
		fail(w, err)
		return
	}
	list, err := s.st.RecurringFiles(id)
	if err != nil {
		fail(w, err)
		return
	}
	refs := map[int64]string{}
	var mine, theirs []store.TaskFile
	for _, f := range list {
		if _, ok := refs[f.TaskID]; !ok {
			if t, err := s.st.GetTask(f.TaskID); err == nil {
				refs[f.TaskID] = t.Ref()
			} else {
				refs[f.TaskID] = ""
			}
		}
		if f.FromUser() {
			mine = append(mine, f)
		} else {
			theirs = append(theirs, f)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": withRefs(groupFiles(mine), refs), "files": withRefs(groupFiles(theirs), refs), "subtasks": []subtaskFiles{}})
}
```

- [ ] **Step 5: Register the routes in `server.go`**

After the line `mux.HandleFunc("POST /api/recurring/{id}/run", s.runRecurring)`:

```go
	mux.HandleFunc("GET /api/recurring/{id}/history", s.recurringHistory)
	mux.HandleFunc("GET /api/recurring/{id}/files", s.recurringFiles)
```

- [ ] **Step 6: Run the tests**

Run: `go test ./internal/web/ ./internal/store/ && go vet ./...`
Expected: PASS (including `TestTaskFilesAPI`: the extra `taskId` on versions breaks nothing).

- [ ] **Step 7: Commit**

```bash
git add internal/web/api_recurring.go internal/web/api_task_files.go internal/web/server.go internal/web/recurring_test.go
git commit -m "api: Run history for recurring tasks (history, files, runs)"
```

---

### Task 3: The Run history modal (JS + CSS)

**Files:**
- Modify: `internal/web/static/js/task-files.js` (the `limit` option, T-N on rows)
- Create: `internal/web/static/js/recurring-history.js`
- Modify: `internal/web/static/app.css` (after the `.rec-*` block, ~line 766)
- Modify: `docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md` (one sentence, see Step 4)

**Interfaces:**
- Consumes: `GET /api/recurring/{id}/history`, `GET /api/recurring/{id}/files`, `POST /api/recurring/{id}/run` (Task 2); `api` (api.js), `el`, `toast`, `clock` (ui.js), `renderMarkdown` (md.js), `taskFilesView` (task-files.js).
- Produces:
  - `taskFilesView({ onUpload, canUpload, limit })`: `limit` > 0 shows the first `limit` groups from `files` and the "Show all N" button; a group / a version with `ref` shows the T-N in the meta.
  - `export function recurringHistory({ projectId, recurringId, onClose, onEdit })` -> `{ recurringId, refresh(), destroy() }`. `onEdit(rec)` receives the task (recurringView) when the user presses Edit.

- [ ] **Step 1: `task-files.js` - limit and ref**

The signature and the state:

```js
export function taskFilesView({ onUpload = null, canUpload = () => true, limit = 0 } = {}) {
  const root = el("div", { class: "tfiles" });
  let last = null;       // the last response shown
  let previewId = null;  // the open file (stays open on refresh)
  const open = new Set(); // paths with "earlier versions" expanded
  let uploading = false;  // an upload in progress (the button is disabled)
  let showAll = false;    // with limit: all the groups, not only the first ones
```

In `renderList`, replace the block `if (last.files.length) { ... }` with:

```js
    if (last.files.length) {
      if (user.length) nodes.push(el("h4", { class: "tfiles-sub-head" }, "From agents"));
      const cut = limit > 0 && !showAll && last.files.length > limit;
      nodes.push(el("ul", { class: "tfiles-list" }, (cut ? last.files.slice(0, limit) : last.files).map(row)));
      if (cut) nodes.push(el("button", { type: "button", class: "link-btn tfiles-more", onclick: () => { showAll = true; renderList(); } },
        `Show all ${last.files.length}`));
    } else if (!user.length && !last.subtasks.length) {
```

In `row(g)`, the meta of the group and of the versions gets the T-N when it exists:

```js
      el("span", { class: "tfiles-meta" }, `${size(g.size)} · ${g.agentName} · ${ago(g.createdAt)}${g.ref ? " · " + g.ref : ""}`),
```

```js
        el("span", { class: "tfiles-meta" }, ` ${size(v.size)} · ${v.agentName}${v.ref ? " · " + v.ref : ""} · `),
```

- [ ] **Step 2: Create `recurring-history.js`**

```js
import { api } from "./api.js";
import { el, toast, clock } from "./ui.js";
import { renderMarkdown } from "./md.js";
import { taskFilesView } from "./task-files.js";

// The state labels (as on the board); an archived run appears as "Deleted".
const STATUS = {
  queued: "Queued", in_progress: "In progress", review: "Review", blocked: "Blocked", done: "Done",
};
const PAGE = 20;
const EXCERPT = 300;

// day: "Oct 9 14:00" (local time)
function day(iso) {
  return new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric" }) + " " + clock(iso);
}

// excerpt: the first paragraph of the report, max 300 characters
function excerpt(text) {
  const first = text.trim().split(/\n\s*\n/)[0].trim();
  return first.length > EXCERPT ? first.slice(0, EXCERPT).trimEnd() + "…" : first;
}

// recurringHistory: the Run history modal of a recurring task, over the board.
// - onClose(): closes (through the address); onEdit(rec): opens the task's form
// Returns { recurringId, refresh, destroy }; refresh reloads without losing what is expanded.
export function recurringHistory({ projectId, recurringId, onClose, onEdit }) {
  let destroyed = false;
  let rec = null;          // the task (recurringView)
  let counts = null;
  let runs = [];           // the loaded runs
  let more = false;
  let loadingMore = false;
  const expanded = new Set(); // the ids of the runs with the whole report

  const titleId = "rh-title-" + recurringId;
  const title = el("h2", { class: "modal-title", id: titleId }, "Run history");
  const closeBtn = el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: () => onClose() }, "×");
  const files = taskFilesView({ limit: 10 });
  const filesSection = el("section", { class: "modal-section rh-files", hidden: true },
    el("h3", { class: "rh-head" }, "Files"), files.el);
  const runsList = el("ul", { class: "rh-runs" });
  const moreBtn = el("button", { type: "button", class: "btn ghost small", hidden: true, onclick: loadMore }, "Load more");
  const runsSection = el("section", { class: "modal-section" }, el("h3", { class: "rh-head" }, "Runs"), runsList, moreBtn);
  const body = el("div", { class: "modal-body" }, el("p", { class: "hint" }, "Loading..."));
  const side = el("aside", { class: "modal-side", "aria-label": "Recurring task details" });
  const dialog = el("div", { class: "modal", role: "dialog", "aria-modal": "true", "aria-labelledby": titleId, tabindex: "-1" },
    el("div", { class: "modal-main" },
      // header as in the task modal: crumbs with X, then the title
      el("div", { class: "modal-head" }, el("div", { class: "modal-head-main" },
        el("div", { class: "modal-crumbs" }, el("span", {}, "Recurring task"), el("span", { class: "grow" }), closeBtn), title)),
      body),
    side);
  const overlay = el("div", { class: "modal-overlay" }, dialog);
  let downOnOverlay = false;
  overlay.addEventListener("mousedown", (e) => { downOnOverlay = e.target === overlay; });
  overlay.addEventListener("click", (e) => { if (downOnOverlay && e.target === overlay) onClose(); });
  const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); onClose(); } };
  document.addEventListener("keydown", onKey);
  const prevOverflow = document.body.style.overflow;
  document.body.style.overflow = "hidden";
  document.body.append(overlay);
  dialog.focus();
  load();

  // load: the first page (or as many runs as were loaded, max 50), the totals and the files
  async function load() {
    const limit = Math.min(Math.max(runs.length, PAGE), 50);
    try {
      const [h, f] = await Promise.all([
        api(`/api/recurring/${recurringId}/history?limit=${limit}`),
        api(`/api/recurring/${recurringId}/files`),
      ]);
      if (destroyed) return;
      rec = h.recurring; counts = h.counts; runs = h.runs; more = h.more;
      files.show(f);
      filesSection.hidden = !f.files.length && !f.user.length;
      render();
    } catch (err) {
      if (destroyed) return;
      const msg = err.status === 404 ? "This recurring task no longer exists." : `Could not load the history: ${err.message}`;
      body.replaceChildren(el("p", { class: "hint" }, msg));
      side.replaceChildren();
    }
  }

  async function loadMore() {
    if (loadingMore || !runs.length) return;
    loadingMore = true;
    moreBtn.disabled = true;
    try {
      const h = await api(`/api/recurring/${recurringId}/history?limit=${PAGE}&before=${runs[runs.length - 1].id}`);
      if (destroyed) return;
      runs = runs.concat(h.runs);
      more = h.more;
      renderRuns();
    } catch (err) {
      toast(err.message);
    } finally {
      loadingMore = false;
      moreBtn.disabled = false;
    }
  }

  async function runNow() {
    try {
      const task = await api(`/api/recurring/${recurringId}/run`, { method: "POST" });
      toast("Created T-" + task.number, "ok");
      await load();
    } catch (err) {
      toast(err.message);
    }
  }

  function render() {
    title.textContent = rec.title;
    body.replaceChildren(filesSection, runsSection);
    renderRuns();
    renderSide();
  }

  function renderSide() {
    const parts = [`${counts.total} ${counts.total === 1 ? "run" : "runs"}`, `${counts.done} done`];
    if (counts.open) parts.push(`${counts.open} open`);
    if (counts.archived) parts.push(`${counts.archived} deleted`);
    const row = (label, value) => el("div", { class: "rh-side-row" }, el("span", { class: "hint" }, label), el("span", {}, value));
    side.replaceChildren(
      row("Schedule", rec.scheduleText),
      row("Assignee", rec.assignee || "First stage"),
      row("Next run", rec.enabled ? day(rec.nextRunAt) : "Off"),
      rec.autoAccept ? row("Auto-accept", "On") : null,
      row("Runs", parts.join(" · ")),
      rec.lastNote ? el("p", { class: rec.lastNote.startsWith("Skipped") ? "hint" : "rec-error" }, rec.lastNote) : null,
      el("div", { class: "rh-side-actions" },
        el("button", { type: "button", class: "btn small", onclick: runNow }, "Run now"),
        el("button", { type: "button", class: "btn small", onclick: () => onEdit(rec) }, "Edit")));
  }

  function renderRuns() {
    if (!runs.length) {
      runsList.replaceChildren(el("li", { class: "hint" }, "No runs yet."));
    } else {
      runsList.replaceChildren(...runs.map(runRow));
    }
    moreBtn.hidden = !more;
  }

  function runRow(r) {
    const archived = r.status === "archived";
    const isOpen = expanded.has(r.id);
    const none = r.status === "done" || archived ? "No report." : "No report yet.";
    const report = !r.result ? el("p", { class: "hint rh-excerpt" }, none)
      : isOpen ? renderMarkdown(r.result) : el("p", { class: "rh-excerpt" }, excerpt(r.result));
    return el("li", { class: "rh-run" + (archived ? " archived" : "") },
      el("div", { class: "rh-run-head" },
        el("button", { type: "button", class: "rh-toggle", "aria-expanded": String(isOpen), disabled: !r.result,
          onclick: () => { if (isOpen) expanded.delete(r.id); else expanded.add(r.id); renderRuns(); } },
          el("span", { class: "rh-when" }, day(r.createdAt))),
        el("a", { class: "task-id", href: `#/p/${projectId}/tasks/${r.id}` }, r.ref),
        archived ? el("span", { class: "pill" }, "Deleted")
          : el("span", { class: `pill pill-task-${r.status}` }, STATUS[r.status] || r.status),
        el("span", { class: "hint" }, r.assignee),
        r.files ? el("span", { class: "task-meta", title: `${r.files} ${r.files === 1 ? "file" : "files"}` }, `📎 ${r.files}`) : null),
      report);
  }

  return {
    recurringId,
    refresh() { if (!destroyed && !loadingMore) load(); },
    destroy() {
      destroyed = true;
      document.removeEventListener("keydown", onKey);
      document.body.style.overflow = prevOverflow;
      overlay.remove();
    },
  };
}
```

- [ ] **Step 3: CSS**

Add in `internal/web/static/app.css`, after the line `.rec-opt input[type=number] { width: 76px; }`:

```css
.rec-info .rec-runs { color: var(--amber); }
.rh-head { margin: 0 0 10px; font-size: 15px; font-weight: 650; }
.rh-files .tfiles-more { margin-top: 8px; }
.rh-runs { list-style: none; margin: 0; padding: 0; display: grid; gap: 8px; }
.rh-run { background: var(--card); border-radius: 11px; padding: 10px 14px; display: grid; gap: 6px; min-width: 0; }
.rh-run.archived { opacity: .55; }
.rh-run-head { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 12px; font-size: 13px; }
.rh-toggle { background: none; border: 0; padding: 0; color: var(--text); font: inherit; font-weight: 600; cursor: pointer; }
.rh-toggle:disabled { cursor: default; }
.rh-toggle[aria-expanded="true"] .rh-when::after { content: " ▾"; color: var(--soft); }
.rh-toggle:not(:disabled)[aria-expanded="false"] .rh-when::after { content: " ▸"; color: var(--soft); }
.rh-excerpt { margin: 0; font-size: 13px; color: var(--soft); overflow-wrap: anywhere; }
.rh-run .md { font-size: 13px; overflow-wrap: anywhere; }
.rh-side-row { display: flex; justify-content: space-between; gap: 12px; font-size: 13px; padding: 4px 0; }
.rh-side-row > span:last-child { text-align: right; overflow-wrap: anywhere; }
.rh-side-actions { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 10px; }
```

- [ ] **Step 4: Align the spec**

In the spec, the Runs section, replace "a click on the row expands the whole report (Markdown, as in the task modal) and the names of the run's files (click = preview in the Files section)" with "a click on the date expands the whole report (Markdown, as in the task modal); the run's files are seen in Files (with the T-N on each version)", and at Store delete `RecurringRuns` (the number comes from `RecurringCounts`, called in `recurringView`) and at Live write "the modal reloads on every reload of the project (scheduleReload, already debounced)".

- [ ] **Step 5: Check the syntax**

Run:
```bash
cd internal/web/static/js && for f in recurring-history task-files; do cp $f.js /tmp/$f.mjs && node --check /tmp/$f.mjs || exit 1; done; echo OK
```
Expected: `OK`.

- [ ] **Step 6: Commit**

```bash
git add internal/web/static/js/recurring-history.js internal/web/static/js/task-files.js internal/web/static/app.css docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md
git commit -m "ui: Run history modal (the files and runs of a recurring task)"
```

---

### Task 4: Links - route, panel row, Edit, refresh; check in the browser

**Files:**
- Modify: `internal/web/static/js/workspace.js` (`parseWorkspaceRoute` ~line 59, `update` ~line 586, `toggleRecurring` ~line 997, `syncModal` ~line 1440, `reload` ~line 1873, `cleanup`, the initial call `syncModal(route.taskId)` ~line 1883)
- Modify: `internal/web/static/js/recurring.js` (the row in `renderList` ~line 84, `return` ~line 243)

**Interfaces:**
- Consumes: `recurringHistory({ projectId, recurringId, onClose, onEdit })` -> `{ recurringId, refresh, destroy }` (Task 3); `recurringView.runs` (Task 2).
- Produces: `parseWorkspaceRoute` also returns `recurringId` (number | null); `recurringPanel(...)` additionally returns `edit(rec)`.

- [ ] **Step 1: The route in `parseWorkspaceRoute`**

Replace the end of the function:

```js
  const tab = TABS.some((t) => t.id === parts[0]) ? parts[0] : TABS[0].id;
  const num = /^\d+$/.test(parts[1] || "") ? Number(parts[1]) : null;
  const agentId = tab === "team" ? num : null;
  const taskId = tab === "tasks" ? num : null;
  // #/p/3/tasks/recurring/5 opens the Run history of recurring task 5 over the board
  const recurringId = tab === "tasks" && parts[1] === "recurring" && /^\d+$/.test(parts[2] || "") ? Number(parts[2]) : null;
  return { tab, agentId, taskId, recurringId };
```

and the `agent` branch should also return `recurringId: null`. Update the comment above: `-> { tab, agentId, taskId, recurringId }`.

- [ ] **Step 2: Opening and closing the modal in `workspace.js`**

Next to `let modal` (the declaration of the task modal) add `let history = null; // the open Run history modal`. After the `syncModal` function add:

```js
  // syncHistory: opens / closes Run history according to recurringId from the address
  function syncHistory(recurringId) {
    if (history && history.recurringId === recurringId) return;
    history?.destroy();
    history = null;
    if (!recurringId || gone()) return;
    history = recurringHistory({
      projectId, recurringId,
      onClose: () => { location.hash = `#/p/${projectId}/tasks`; },
      // Edit: closes the modal (through the address), then opens the Recurring panel with the task's form
      onEdit: (rec) => {
        window.addEventListener("hashchange", () => {
          if (boardPanel !== "recurring") toggleRecurring();
          recurring?.edit(rec);
        }, { once: true });
        location.hash = `#/p/${projectId}/tasks`;
      },
    });
  }
```

Import: `import { recurringHistory } from "./recurring-history.js";` next to `import { recurringPanel } from "./recurring.js";`.

Call `syncHistory` everywhere `syncModal` is called with the route:
- in `update(r)`: after `syncModal(r.taskId);` add `syncHistory(r.recurringId);`
- at the end: after `syncModal(route.taskId);` add `syncHistory(route.recurringId);`

In `reload` (where `modal?.refresh(state.project);` is) add `history?.refresh(); // a new run or a new file appear without refresh`.

In `cleanup` add `history?.destroy();` after `modal?.destroy();`.

- [ ] **Step 3: The panel row and `edit` in `recurring.js`**

In `renderList`, replace the line with `r.lastTask ? el("a", ...) : null,` with:

```js
            r.runs ? el("a", { class: "rec-runs", href: `#/p/${projectId}/tasks/recurring/${r.id}`, title: "Run history" },
              `${r.runs} ${r.runs === 1 ? "run" : "runs"}`) : null,
            r.lastTask ? el("a", { href: `#/p/${projectId}/tasks/${r.lastTask.id}` },
              `last T-${r.lastTask.number} · ${STATUS[r.lastTask.status] || r.lastTask.status}`) : null,
```

and the title becomes a link when it has runs:

```js
          r.runs ? el("a", { class: "rec-title", href: `#/p/${projectId}/tasks/recurring/${r.id}` }, el("strong", {}, r.title))
            : el("strong", { class: "rec-title" }, r.title),
```

In the object returned at the end add:

```js
    // edit: the task's form (from Run history)
    edit(r) { openForm(r); },
```

- [ ] **Step 4: Check the syntax and the build**

Run:
```bash
cd internal/web/static/js && for f in workspace recurring recurring-history; do cp $f.js /tmp/$f.mjs && node --check /tmp/$f.mjs || exit 1; done; cd - && go vet ./... && go build -race ./... && GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack && GOOS=windows go build ./cmd/hobstack && rm -f hobstack.exe && go test ./... 2>&1 | tail -20
```
Expected: no errors, all the packages `ok`.

- [ ] **Step 5: Check in the browser (headless Chrome through CDP)**

1. `pgrep -f "claude -p"` - if agents are running, do NOT restart the main server; start a copy on another port with another data folder, if the binary has options for that, or ask the user for the moment of the restart.
2. On the server with the new code, open `#/p/<pid>/tasks` on a project with a recurring task that has runs (e.g. "Scount the internet"), open the Recurring panel and check: the row shows `N runs · last T-70 Done`; click on `N runs` opens the modal; Files has unique entries with `v`/versions and T-N; Runs shows the date, T-N, status, excerpt; click on the date expands the report; "Load more" appears at over 20 runs; Esc closes and returns to `#/p/<pid>/tasks`; Edit opens the form; a link `#/p/<pid>/tasks/recurring/9999` shows "This recurring task no longer exists."
3. Screenshot at 1440 px width and at ~400 px (no horizontal scroll on body). Measure with `document.documentElement.scrollWidth <= innerWidth`.

- [ ] **Step 6: Commit**

```bash
git status --short   # workspace.js may also have changes from other sessions: add only what is yours
git add internal/web/static/js/workspace.js internal/web/static/js/recurring.js
git commit -m "ui: Run history from the Recurring panel and the route #/p/<id>/tasks/recurring/<id>"
```

- [ ] **Step 7: CLAUDE.md**

Add in the Status section of `CLAUDE.md` (after the "recurring tasks" entry):

```
Done (Run history, spec in docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md): modal per recurring
task (#/p/<pid>/tasks/recurring/<rid>, from "N runs" on the Recurring panel): Files (the files of all the runs and of the
sub-tasks, grouped by path, T-N on versions) and Runs (paginated 20 at a time, excerpt from the report, the archived ones dimmed);
store.RecurringHistory / RecurringCounts / RecurringFiles, GET /api/recurring/{id}/history and /files, recurring-history.js.
```

```bash
git add CLAUDE.md
git commit -m "docs: Run history in CLAUDE.md"
```
