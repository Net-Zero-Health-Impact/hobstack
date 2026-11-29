# Moving tasks (drag & drop) and deleting them (archiving): implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The user drags a card to another column (the column's real action) and can delete a task (archiving with Restore).

**Architecture:** New status `archived` (+ `archived_from`, `archived_at`, `archived_root`, migration 025); `ListTasks` / `Subtasks` no longer return archived ones, so the scheduler, the board and the MCP tools ignore them without changes; on archiving, the related questions / requests are closed. `team.MoveTask` picks the action by (status, target) and reuses the existing decisions (refactor into lock-free variants). UI: HTML5 drag & drop on the board, the "⋯" menu on the card (Move to… / Delete), the "Deleted" panel.

**Tech Stack:** Go, SQLite (modernc), vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md`

## Global Constraints

- UI, messages, errors and the texts for agents in English; code comments in Romanian.
- `go vet ./...`, `go build -race ./...`, `go test ./...` pass; JS checked with `node --check` on a `.mjs` copy.
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- No new dependencies (drag & drop with the HTML5 API).
- Nothing is permanently deleted from the database or from disk.
- Move targets: `"queued"`, `"done"`, `"stage:<id>"`. A reason is mandatory for Send back and Reopen.

## Review Focus

1. **Active run on a deleted task**: the run is stopped, and `finish` (the task is no longer In progress) doesn't bring it back to the board. Test in Task 2.
2. **A parent waiting for sub-tasks, and a sub-task is deleted**: the parent doesn't stay blocked ("open subtasks", `notWaitingParent`). Test in Task 1 and Task 2.
3. **A recurring task whose previous occurrence is deleted**: the next occurrence is created. Test in Task 2.
4. **A stage deleted while an archived task references it**: deleting the stage is not blocked by archived ones, and Restore puts the task in "No stage". Test in Task 1.
5. **Drop on In progress / Review, or of an In progress card**: refused with a reason, no change. Test in Task 3 (server) and Task 5 (UI).

---

### Task 1: Store: migration 025, archiving, filters

**Files:**
- Create: `internal/store/migrations/025_archived_tasks.sql`
- Create: `internal/store/archive.go`
- Create: `internal/store/archive_test.go`
- Modify: `internal/store/tasks.go` (Task, taskCols, scanTask, ListTasks, Subtasks, notWaitingParent, StatusArchived)
- Modify: `internal/store/todos.go:101` (ListFillIns), `internal/store/stats.go:244` (statsTasks), `internal/store/stages.go:74-110` (CountStageTasks, SaveStages), `internal/store/task_files.go` (ListDescendantFiles, CountTaskFilesTree), `internal/store/store_test.go` (user_version 25)

**Interfaces:**
- Produces:
  - `const StatusArchived = "archived"`
  - new fields in `Task`: `ArchivedFrom string \`json:"archivedFrom"\``, `ArchivedAt *time.Time \`json:"archivedAt"\``, `ArchivedRoot *int64 \`json:"archivedRoot"\``
  - `func (s *Store) TaskTree(id int64) ([]Task, error)` — the task + its non-archived descendants (the task first)
  - `func (s *Store) ArchiveTasks(ids []int64, root int64) error` — transaction: status archived + closes the tasks' open `questions`, `access_requests`, `agent_requests`
  - `func (s *Store) RestoreGroup(root int64) ([]Task, error)` — brings the group back; returns the restored tasks
  - `func (s *Store) ListArchivedRoots(projectID int64) ([]ArchivedGroup, error)`; `type ArchivedGroup struct { Task; Subtasks int \`json:"subtasks"\` }`
  - `func (s *Store) CountArchivedRoots(projectID int64) (int, error)`

- [ ] **Step 1: The migration**

`internal/store/migrations/025_archived_tasks.sql`:
```sql
-- Tasks deleted by the user (archiving with Restore): status 'archived', the previous status and the deleted group
ALTER TABLE tasks ADD COLUMN archived_from TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN archived_at TEXT;
ALTER TABLE tasks ADD COLUMN archived_root INTEGER;
CREATE INDEX tasks_archived ON tasks(project_id, archived_root);
```
In `store_test.go` (`TestOpenAppliesMigrationsOnce`) change `24` to `25` (both occurrences).

- [ ] **Step 2: The failing test**

`internal/store/archive_test.go`:
```go
package store

import "testing"

func TestArchiveAndRestore(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	mk := func(title, status string, parent *int64) Task {
		x := Task{ProjectID: p.ID, Title: title, AssigneeID: lead.ID, ParentTaskID: parent}
		if err := s.CreateTask(&x); err != nil {
			t.Fatal(err)
		}
		x.Status = status
		if err := s.SaveTask(&x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	parent := mk("Parent", StatusInProgress, nil)
	child := mk("Child", StatusInProgress, &parent.ID)
	grand := mk("Grand", StatusQueued, &child.ID)
	other := mk("Other", StatusQueued, nil)

	// an open question on the child: it is closed on archiving
	q := Question{ProjectID: p.ID, AgentID: lead.ID, TaskID: &child.ID, Text: "Which DB?"}
	if err := s.AddQuestion(&q); err != nil {
		t.Fatal(err)
	}
	// the parent and the child wait for open sub-tasks: neither is put back in the queue
	if ids, _ := s.RequeueInProgress(p.ID); len(ids) != 0 {
		t.Fatalf("parinte/copil cu sub-task-uri deschise re-pusi: %v", ids)
	}

	tree, err := s.TaskTree(child.ID)
	if err != nil || len(tree) != 2 || tree[0].ID != child.ID || tree[1].ID != grand.ID {
		t.Fatalf("arbore: %+v %v", tree, err)
	}
	if err := s.ArchiveTasks([]int64{child.ID, grand.ID}, child.ID); err != nil {
		t.Fatal(err)
	}
	// the parent no longer waits for a deleted sub-task
	if ids, _ := s.RequeueInProgress(p.ID); len(ids) != 1 || ids[0] != parent.ID {
		t.Fatalf("parintele inca asteapta un sub-task sters: %v", ids)
	}
	list, _ := s.ListTasks(p.ID)
	if len(list) != 2 {
		t.Fatalf("ListTasks fara arhivate: %d", len(list))
	}
	if subs, _ := s.Subtasks(parent.ID); len(subs) != 0 {
		t.Fatalf("Subtasks fara arhivate: %+v", subs)
	}
	if open, _ := s.ListOpenQuestions(p.ID); len(open) != 0 {
		t.Fatalf("intrebarea ramasa deschisa: %+v", open)
	}
	got, _ := s.GetTask(child.ID)
	if got.Status != StatusArchived || got.ArchivedFrom != StatusInProgress || got.ArchivedAt == nil || *got.ArchivedRoot != child.ID {
		t.Fatalf("%+v", got)
	}
	roots, _ := s.ListArchivedRoots(p.ID)
	if len(roots) != 1 || roots[0].ID != child.ID || roots[0].Subtasks != 1 {
		t.Fatalf("radacini: %+v", roots)
	}
	if n, _ := s.CountArchivedRoots(p.ID); n != 1 {
		t.Fatalf("numar: %d", n)
	}

	restored, err := s.RestoreGroup(child.ID)
	if err != nil || len(restored) != 2 {
		t.Fatalf("%+v %v", restored, err)
	}
	got, _ = s.GetTask(child.ID)
	// it was In progress: it comes back Queued (the run had been stopped)
	if got.Status != StatusQueued || got.ArchivedFrom != "" || got.ArchivedAt != nil || got.ArchivedRoot != nil {
		t.Fatalf("dupa restore: %+v", got)
	}
	if o, _ := s.GetTask(other.ID); o.Status != StatusQueued {
		t.Fatalf("un task din afara grupului atins: %s", o.Status)
	}
}

// an archived task in progress: on Restore it comes back Queued (the run was stopped)
func TestRestoreInProgressBecomesQueued(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	x := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
	if err := s.CreateTask(&x); err != nil {
		t.Fatal(err)
	}
	x.Status = StatusInProgress
	if err := s.SaveTask(&x); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveTasks([]int64{x.ID}, x.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreGroup(x.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(x.ID); got.Status != StatusQueued {
		t.Fatalf("%s", got.Status)
	}
}

// a stage can be deleted even if an archived task references it; on Restore the task stays without a stage
func TestArchivedTaskDoesNotBlockStageDelete(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	stages, err := s.SaveStages(p.ID, []Stage{{Name: "Build", Kind: KindWork, AgentIDs: []int64{lead.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	x := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID, StageID: &stages[0].ID}
	if err := s.CreateTask(&x); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveTasks([]int64{x.ID}, x.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountStageTasks(stages[0].ID); n != 0 {
		t.Fatalf("arhivatul numarat in etapa: %d", n)
	}
	if _, err := s.SaveStages(p.ID, nil); err != nil {
		t.Fatalf("stergerea etapei blocata: %v", err)
	}
	if _, err := s.RestoreGroup(x.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(x.ID); got.StageID != nil {
		t.Fatalf("etapa stearsa ramasa: %v", *got.StageID)
	}
}
```
Before running: check the real names `AddQuestion` / `Question` / `KindWork` (`grep -n "func (s \*Store) AddQuestion\|func (s \*Store) CreateQuestion\|KindWork" internal/store/*.go`) and adapt only the calls (not the expectations). Note: `child` is In progress with `grand` open under it, so on archiving `ArchivedFrom` is `in_progress`.

- [ ] **Step 3: Run it, it must fail**

Run: `go test ./internal/store -run 'Archive|Restore|ArchivedTask'`
Expected: FAIL (`undefined: TaskTree` / missing fields)

- [ ] **Step 4: Task, columns, filters**

In `internal/store/tasks.go`:
- next to the other statuses: `StatusArchived = "archived" // deleted by the user (Restore brings it back)`
- in `Task`, after `ThreadID`:
```go
	// Archiving (Delete from the board): the previous status, when, and the deleted group (the task the user clicked).
	ArchivedFrom string     `json:"archivedFrom"`
	ArchivedAt   *time.Time `json:"archivedAt"`
	ArchivedRoot *int64     `json:"archivedRoot"`
```
- `taskCols` gets at the end `, archived_from, archived_at, archived_root`; `scanTask` reads the three (like `nudged_at` for time: `sql.NullString` -> `parseTime`; `archived_root` as `sql.NullInt64`). Follow exactly the existing pattern in `scanTask` for `NudgedAt` and `ThreadID`.
- `SaveTask` does NOT write the archiving columns (only `ArchiveTasks` / `RestoreGroup` write them), so that an ordinary save doesn't break them.
- `ListTasks`: `... WHERE project_id = ? AND status != 'archived' ...`
- `Subtasks`: `... WHERE parent_task_id = ? AND status != 'archived' ...`
- `notWaitingParent`: `sub.status NOT IN ('done', 'archived')`

`ListFillIns` (todos.go): `WHERE t.project_id = ? AND t.status != 'archived'`.
`statsTasks` (stats.go): `WHERE t.project_id = ? AND t.status != 'archived'`.
`CountStageTasks` and the query in `SaveStages`: `WHERE stage_id = ? AND status != 'archived'`; in `SaveStages`, before `DELETE FROM stages WHERE id = ?`:
```go
		// the stage's archived tasks stay without a stage (on Restore they appear in "No stage")
		if _, err := tx.Exec(`UPDATE tasks SET stage_id = NULL WHERE stage_id = ? AND status = 'archived'`, o.ID); err != nil {
			return nil, err
		}
```
`task_files.go`: in the CTEs in `ListDescendantFiles` and `CountTaskFilesTree`, the recursive step gets `AND t.status != 'archived'` (and the first step in `ListDescendantFiles`: `WHERE parent_task_id = ? AND status != 'archived'`).

- [ ] **Step 5: archive.go**

`internal/store/archive.go`:
```go
package store

import "strings"

// ArchivedGroup: a task deleted by the user (the group's root) and how many sub-tasks left with it.
type ArchivedGroup struct {
	Task
	Subtasks int `json:"subtasks"`
}

// TaskTree: the task and its non-archived descendants, the task first, then in number order.
func (s *Store) TaskTree(id int64) ([]Task, error) {
	rows, err := s.db.Query(`WITH RECURSIVE sub(id) AS (
			SELECT ? UNION ALL SELECT t.id FROM tasks t JOIN sub ON t.parent_task_id = sub.id WHERE t.status != 'archived')
		SELECT `+taskCols+` FROM tasks WHERE id IN (SELECT id FROM sub) ORDER BY id = ? DESC, number`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ArchiveTasks archives the tasks (the previous status is kept) and closes what was waiting on them
// in "Needs you": questions, access requests, agent requests. All in one transaction.
func (s *Store) ArchiveTasks(ids []int64, root int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	in, args := idList(ids)
	q := `UPDATE tasks SET archived_from = status, status = 'archived', archived_at = ?, archived_root = ?, updated_at = ?
		WHERE status != 'archived' AND id IN (` + in + `)`
	if _, err := tx.Exec(q, append([]any{ts, root, ts}, args...)...); err != nil {
		return err
	}
	for _, c := range []string{
		`UPDATE questions SET status = 'dismissed', closed_at = ? WHERE status = 'open' AND task_id IN (` + in + `)`,
		`UPDATE agent_requests SET status = 'dismissed', closed_at = ? WHERE status = 'open' AND task_id IN (` + in + `)`,
	} {
		if _, err := tx.Exec(c, append([]any{ts}, args...)...); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE access_requests SET dismissed = 1 WHERE dismissed = 0 AND task_id IN (`+in+`)`, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// RestoreGroup brings back the tasks deleted together with root to the previous status; in progress -> queued
// (the run was stopped). Returns the restored tasks (root first).
func (s *Store) RestoreGroup(root int64) ([]Task, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tasks SET
			status = CASE archived_from WHEN 'in_progress' THEN 'queued' WHEN '' THEN 'queued' ELSE archived_from END,
			archived_from = '', archived_at = NULL, archived_root = NULL, updated_at = ?, nudged_at = NULL
		WHERE archived_root = ? AND status = 'archived'`, now(), root); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.TaskTree(root)
}

// ListArchivedRoots: the tasks the user deleted (the groups' roots), newest first.
func (s *Store) ListArchivedRoots(projectID int64) ([]ArchivedGroup, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+`,
			(SELECT COUNT(*) FROM tasks x WHERE x.archived_root = tasks.id AND x.id != tasks.id)
		FROM tasks WHERE project_id = ? AND status = 'archived' AND archived_root = id
		ORDER BY archived_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArchivedGroup{}
	for rows.Next() {
		var g ArchivedGroup
		t, err := scanTaskWith(rows, &g.Subtasks)
		if err != nil {
			return nil, err
		}
		g.Task = t
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) CountArchivedRoots(projectID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE project_id = ? AND status = 'archived' AND archived_root = id`, projectID).Scan(&n)
	return n, err
}

// idList: "?, ?, ?" and the arguments for an IN (...).
func idList(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", "), args
}
```
`scanTaskWith(sc, extra ...any)`: a variant of `scanTask` that scans the task's columns plus `extra`. Implement it in `tasks.go` by refactoring `scanTask` to be `func scanTask(sc scanner) (Task, error) { return scanTaskWith(sc) }`, and `scanTaskWith` to append `extra...` at the end of the destinations list in `Scan`.

Check in the schema that `access_requests` has no `closed_at` (it only has `dismissed`) — that's why it has a separate update.

- [ ] **Step 6: Run it, it must pass**

Run: `go test ./internal/store && go vet ./internal/store`
Expected: PASS

- [ ] **Step 7: The query audit**

Run: `grep -rn "FROM tasks\|JOIN tasks\|ListTasks(\|Subtasks(\|GetTaskByNumber(" internal --include='*.go' | grep -v _test`
For each result write in the ledger a line `Audit: <file:line> — filtered | doesn't matter (<reason>)`. The expectation (verified when writing the plan):
- filtered in this task: ListTasks, Subtasks, ListFillIns, statsTasks, CountStageTasks, SaveStages, ListDescendantFiles, CountTaskFilesTree, notWaitingParent;
- doesn't matter: GetTask (the guards in team decide), statsRuns / statsSendBacks / statsChanges (the work was done, the cost stays), CountChangedFiles (per task), ProjectFirstActivity, RecentLibraryUses, DeleteAgent;
- GetTaskByNumber: the guard in Task 2 (`findTask`).
Any other result: decide and note it.

- [ ] **Step 8: Commit**

```bash
git add internal/store
git commit -m "store: archived tasks (migration 025), group, restore, filters"
```

---

### Task 2: team: ArchiveTask, RestoreTask, guards

**Files:**
- Create: `internal/team/archive.go`
- Create: `internal/team/archive_test.go`
- Modify: `internal/team/tools.go:1098` (findTask), `internal/team/recurring.go:214` (openOccurrence)

**Interfaces:**
- Consumes: `store.TaskTree`, `store.ArchiveTasks`, `store.RestoreGroup`, `store.StatusArchived`.
- Produces:
  - `func (t *Team) ArchiveTask(taskID int64) (int, error)` — returns how many tasks were archived (with the sub-tasks)
  - `func (t *Team) RestoreTask(taskID int64) error`
  - `var ErrArchived = errors.New("the task was deleted")`; `type RestoreError string` (`Error()`), e.g. `Restore T-3 first.`

- [ ] **Step 1: The failing test**

`internal/team/archive_test.go`:
```go
package team

import (
	"strings"
	"testing"
	"time"

	"foreman/internal/runner"
	"foreman/internal/store"
)

func TestArchiveStopsRunAndRestores(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)

	n, err := f.tm.ArchiveTask(task.ID)
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if len(f.fs.stopped) != 1 || f.fs.stopped[0] != run.ID {
		t.Fatalf("run neoprit: %v", f.fs.stopped)
	}
	// the process ends after Stop: finish doesn't bring the task back
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunStopped})
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusArchived {
		t.Fatalf("finish a scos task-ul din arhiva: %s", got.Status)
	}
	if !f.hasMessage(f.rook.ID, "The user deleted "+task.Ref()) {
		t.Fatal("asignatul nu a fost anuntat")
	}
	// the MCP tools see the task as deleted
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, 0), task.Ref(), "done"); err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Fatalf("report_done pe sters: %v", err)
	}

	if err := f.tm.RestoreTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusQueued {
		t.Fatalf("restore: %s", got.Status)
	}
	events, _ := f.st.ListTaskEvents(task.ID)
	kinds := []string{}
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if s := strings.Join(kinds, ","); !strings.Contains(s, "deleted") || !strings.Contains(s, "restored") {
		t.Fatalf("istoric: %s", s)
	}
}

func TestArchiveSubtaskUnblocksParent(t *testing.T) {
	f := setup(t)
	parent := f.task(t, "Parent", f.lead, store.StatusInProgress)
	sub := store.Task{ProjectID: f.p.ID, Title: "Sub", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, ParentTaskID: &parent.ID}
	if err := f.st.CreateTask(&sub); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.ArchiveTask(sub.ID); err != nil {
		t.Fatal(err)
	}
	if subs, _ := f.st.Subtasks(parent.ID); len(subs) != 0 {
		t.Fatalf("sub-task-ul sters inca numarat: %+v", subs)
	}
	if !f.hasMessage(f.lead.ID, "The user deleted "+sub.Ref()) {
		t.Fatal("liderul nu a fost anuntat")
	}
	// the parent is archived separately; restoring the sub-task first requires the parent
	if _, err := f.tm.ArchiveTask(parent.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.RestoreTask(sub.ID); err == nil || !strings.Contains(err.Error(), "Restore "+parent.Ref()+" first") {
		t.Fatalf("%v", err)
	}
}

func TestRecurringNotBlockedByDeletedOccurrence(t *testing.T) {
	f := setup(t)
	r := store.RecurringTask{ProjectID: f.p.ID, Title: "Scout", AssigneeID: &f.rook.ID, Kind: "every_hours", EveryHours: 1}
	if err := f.st.CreateRecurring(&r, time.Now()); err != nil {
		t.Fatal(err)
	}
	first, err := f.tm.RunRecurringNow(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.ArchiveTask(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.RunRecurringNow(r.ID); err != nil {
		t.Fatalf("aparitia stearsa blocheaza: %v", err)
	}
}
```
Check the real names before running: `RunStopped` (`grep -n "RunStopped" internal/store/*.go`), `CreateRecurring` and the `RecurringTask` fields (`grep -n "func (s \*Store) CreateRecurring\|type RecurringTask" -A12 internal/store/recurring.go`). Adapt only the calls, not the expectations.

- [ ] **Step 2: Run it, it must fail**

Run: `go test ./internal/team -run 'Archive|Recurring.*Deleted'`
Expected: FAIL (`ArchiveTask undefined`)

- [ ] **Step 3: archive.go**

`internal/team/archive.go`:
```go
package team

import (
	"errors"
	"fmt"
	"log"

	"foreman/internal/store"
)

// ErrArchived: the task was deleted by the user (the MCP tools get its message).
var ErrArchived = errors.New("the task was deleted")

// RestoreError: Restore refused (e.g. the parent is still deleted).
type RestoreError string

func (e RestoreError) Error() string { return string(e) }

// ArchiveTask deletes (archives) the task and its sub-tasks: the active runs on them are stopped,
// the assignees and the decider find out, and the related questions / requests are closed. Returns how many left.
func (t *Team) ArchiveTask(taskID int64) (int, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return 0, err
	}
	if task.Status == store.StatusArchived {
		return 0, ErrArchived
	}
	tree, err := t.st.TaskTree(taskID)
	if err != nil {
		return 0, err
	}
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return 0, err
	}
	ids := make([]int64, len(tree))
	inTree := map[int64]bool{}
	for i, x := range tree {
		ids[i] = x.ID
		inTree[x.ID] = true
	}
	// the active runs on the group's tasks: we stop them (finish then sees an archived task and doesn't touch it)
	t.mu.Lock()
	var stop []string
	working := map[int64]bool{} // the agents who were working on the group
	for agentID, ar := range t.active {
		if inTree[ar.taskID] {
			stop = append(stop, ar.runID)
			working[agentID] = true
		}
	}
	t.mu.Unlock()
	for _, id := range stop {
		if err := t.runs.Stop(id); err != nil {
			log.Printf("stopping run %s: %v", id, err)
		}
	}
	if err := t.st.ArchiveTasks(ids, taskID); err != nil {
		return 0, err
	}
	t.taskEvent(task, "deleted", actorUser, fmt.Sprintf("You deleted it (%d %s)", len(ids), plural(len(ids), "task", "tasks")))
	text := fmt.Sprintf("The user deleted %s: %s. Stop working on it.", task.Ref(), task.Title)
	for agentID := range working {
		t.note(task.ProjectID, agentID, text, true)
	}
	if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok && !working[d.ID] {
		t.note(task.ProjectID, d.ID, fmt.Sprintf("The user deleted %s: %s. Do not wait for it.", task.Ref(), task.Title), true)
	}
	t.emit(task.ProjectID, "task", task)
	t.Kick(task.ProjectID)
	return len(ids), nil
}

// RestoreTask brings back the group deleted together with taskID (only the group's root is restored).
func (t *Team) RestoreTask(taskID int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status != store.StatusArchived || task.ArchivedRoot == nil || *task.ArchivedRoot != task.ID {
		return RestoreError(task.Ref() + " is not a deleted task")
	}
	if task.ParentTaskID != nil {
		if p, err := t.st.GetTask(*task.ParentTaskID); err == nil && p.Status == store.StatusArchived {
			return RestoreError("Restore " + p.Ref() + " first.")
		}
	}
	restored, err := t.st.RestoreGroup(taskID)
	if err != nil {
		return err
	}
	if len(restored) > 0 {
		t.taskEvent(restored[0], "restored", actorUser, "You restored it")
		t.emit(task.ProjectID, "task", restored[0])
	}
	t.Kick(task.ProjectID)
	return nil
}
```
The guards:
- `findTask` (tools.go): after `GetTaskByNumber`, before `return task, err`:
```go
	if err == nil && task.Status == store.StatusArchived {
		return store.Task{}, fmt.Errorf("%s was deleted by the user", task.Ref())
	}
```
- `ReportDone` uses `findTask` for a non-empty `ref` (so the test goes through the guard). For an empty `ref` (the current task) the existing check `task.Status != StatusInProgress` already refuses; replace its message, only for archived:
```go
	if task.Status == store.StatusArchived {
		return "", fmt.Errorf("%s was deleted by the user", task.Ref())
	}
```
  placed before `if task.Status != store.StatusInProgress` in `ReportDone` (tools.go ~line 853).
- `openOccurrence` (recurring.go): `return task, task.Status != store.StatusDone && task.Status != store.StatusArchived`.

- [ ] **Step 4: Run**

Run: `go test ./internal/team && go vet ./internal/team`
Expected: PASS (the whole team suite: the filters from Task 1 must not break anything)

- [ ] **Step 5: Commit**

```bash
git add internal/team/archive.go internal/team/archive_test.go internal/team/tools.go internal/team/recurring.go
git commit -m "team: delete (archive) with stopping the run, Restore, guards for deleted tasks"
```

---

### Task 3: team: MoveTask

**Files:**
- Create: `internal/team/move.go`
- Create: `internal/team/move_test.go`
- Modify: `internal/team/stages.go:313-370` (UserDecide -> wrapper over `decideAsUser`), `internal/team/reconcile.go:741-785` (resolveBlocked -> wrapper over `resolveBlockedLocked`)

**Interfaces:**
- Consumes: `rejectTask`, `sendToStage`, `afterDone`, `decider`, `decisionOwner`, `placeholder`, `stageIndex`, `agentName`, `t.note`, `t.taskMsg`.
- Produces:
  - `func (t *Team) MoveTask(taskID int64, to, reason string) error`
  - `type MoveError string` (`Error()`), the refusals with a message for the user
  - `var ErrReasonRequired = errors.New("write why (the agent reads it)")`

- [ ] **Step 1: The failing test**

`internal/team/move_test.go`:
```go
package team

import (
	"errors"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestMoveTable(t *testing.T) {
	f := setup(t)

	// Queued -> Done = Close
	q := f.task(t, "Close me", f.rook, store.StatusQueued)
	if err := f.tm.MoveTask(q.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(q.ID); got.Status != store.StatusDone || !strings.Contains(got.Result, "Closed by the user") {
		t.Fatalf("close: %+v", got)
	}

	// Done -> Queued = Reopen (reason mandatory)
	if err := f.tm.MoveTask(q.ID, "queued", " "); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("reopen fara motiv: %v", err)
	}
	if err := f.tm.MoveTask(q.ID, "queued", "Missing the footer"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(q.ID)
	if got.Status != store.StatusQueued || got.Feedback != "Missing the footer" || got.AssigneeID != f.rook.ID {
		t.Fatalf("reopen: %+v", got)
	}

	// In progress: refused in both directions
	ip := f.task(t, "Busy", f.rook, store.StatusInProgress)
	for _, to := range []string{"done", "queued"} {
		var me MoveError
		if err := f.tm.MoveTask(ip.ID, to, "x"); !errors.As(err, &me) {
			t.Fatalf("%s: %v", to, err)
		}
	}

	// Review decided by the lead: the user overrides it
	rv := f.task(t, "Review me", f.rook, store.StatusReview)
	if err := f.tm.MoveTask(rv.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(rv.ID); got.Status != store.StatusDone {
		t.Fatalf("accept peste lider: %s", got.Status)
	}
	events, _ := f.st.ListTaskEvents(rv.ID)
	if last := events[len(events)-1]; !strings.Contains(last.Text, "instead of "+f.lead.Name) {
		t.Fatalf("eveniment: %+v", last)
	}

	// Review -> Queued = Send back, reason mandatory
	rv2 := f.task(t, "Send me back", f.rook, store.StatusReview)
	if err := f.tm.MoveTask(rv2.ID, "queued", ""); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("send back fara motiv: %v", err)
	}
	if err := f.tm.MoveTask(rv2.ID, "queued", "Use the brand colors"); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(rv2.ID); got.Status != store.StatusQueued || got.Feedback != "Use the brand colors" {
		t.Fatalf("send back: %+v", got)
	}

	// Blocked -> Queued = Unblock; Blocked -> Done = Accept
	b1 := f.task(t, "Blocked 1", f.rook, store.StatusBlocked)
	if err := f.tm.MoveTask(b1.ID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(b1.ID); got.Status != store.StatusQueued {
		t.Fatalf("unblock: %s", got.Status)
	}
	b2 := f.task(t, "Blocked 2", f.rook, store.StatusBlocked)
	if err := f.tm.MoveTask(b2.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(b2.ID); got.Status != store.StatusDone {
		t.Fatalf("accept blocat: %s", got.Status)
	}

	// unknown target, deleted task
	var me MoveError
	if err := f.tm.MoveTask(b2.ID, "review", ""); !errors.As(err, &me) {
		t.Fatalf("tinta review: %v", err)
	}
	if _, err := f.tm.ArchiveTask(q.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(q.ID, "done", ""); !errors.As(err, &me) {
		t.Fatalf("mutare pe sters: %v", err)
	}
}

func TestMoveBetweenStages(t *testing.T) {
	f := setup(t)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{
		{Name: "Build", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}},
		{Name: "QA", Kind: store.KindCheck, AgentIDs: []int64{f.vera.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task := store.Task{ProjectID: f.p.ID, Title: "Page", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(task.ID, "stage:"+itoa(stages[1].ID), ""); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.StageID == nil || *got.StageID != stages[1].ID || got.Status != store.StatusQueued {
		t.Fatalf("%+v", got)
	}
	var me MoveError
	if err := f.tm.MoveTask(task.ID, "stage:"+itoa(stages[1].ID), ""); !errors.As(err, &me) {
		t.Fatalf("aceeasi etapa: %v", err)
	}
	if err := f.tm.MoveTask(task.ID, "stage:999999", ""); !errors.As(err, &me) {
		t.Fatalf("etapa inexistenta: %v", err)
	}
}
```
If `itoa` doesn't exist in the team tests (`grep -n "func itoa" internal/team/*_test.go`), add in `move_test.go`: `func itoa(n int64) string { return strconv.FormatInt(n, 10) }` (+ import `strconv`). Also check `store.KindWork` / `store.KindCheck`.

- [ ] **Step 2: Run it, it must fail**

Run: `go test ./internal/team -run 'TestMove'`
Expected: FAIL (`MoveTask undefined`)

- [ ] **Step 3: Lock-free refactor**

`stages.go`: `UserDecide` keeps its public signature, becomes:
```go
func (t *Team) UserDecide(taskID int64, accept bool, feedback string) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return err
	}
	if task.Status != store.StatusReview || task.ReviewStage != store.StageLead || decisionOwner(task, agents) != 0 {
		return ErrNotUserDecision
	}
	return t.decideAsUser(task, agents, accept, feedback, "")
}
```
and the body after the check (accept / send back) moves unchanged into `func (t *Team) decideAsUser(task store.Task, agents []store.Agent, accept bool, feedback, instead string) error` (called with `t.work` locked), with two changes:
- the accept also sets `task.ReviewStage = store.StageNone` (already) — it works for Review at the reviewer too;
- the event texts: if `instead != ""`, `"You accepted (instead of " + instead + ")"` and `"You sent it back (instead of " + instead + "): " + feedback`; otherwise today's texts.
After accept or send back, when `instead != ""`, a note to that decider: `t.note(task.ProjectID, ownerID, "The user decided "+task.Ref()+" for you: accepted."/"sent back: "+feedback, false)` — for this `decideAsUser` receives the name and looks up the agent with `store.FindAgent` by ID; simplify: the signature `decideAsUser(task, agents, accept, feedback string, owner int64)` and the name is taken from `agentName(agents, owner)` when `owner != 0`.

`reconcile.go`: `resolveBlocked(taskID, accept)` becomes a wrapper: lock + `GetTask` + `ListAgents` + `t.resolveBlockedLocked(task, agents, accept)`; today's body (from `if task.Status != store.StatusBlocked`) moves into `resolveBlockedLocked`.

Run: `go test ./internal/team` — Expected: PASS (the refactor doesn't change behavior; the new tests still fail on `MoveTask`).

- [ ] **Step 4: move.go**

`internal/team/move.go`:
```go
package team

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"foreman/internal/store"
)

// MoveError: a refused move, with the reason for the user.
type MoveError string

func (e MoveError) Error() string { return string(e) }

var ErrReasonRequired = errors.New("write why (the agent reads it)")

// MoveTask applies the action of the column the user dragged the task to: "queued", "done" or "stage:<id>".
func (t *Team) MoveTask(taskID int64, to, reason string) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status == store.StatusArchived {
		return MoveError(task.Ref() + " was deleted.")
	}
	if task.Status == store.StatusInProgress {
		return MoveError(fmt.Sprintf("An agent is working on %s; wait for it to finish.", task.Ref()))
	}
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return err
	}
	reason = strings.TrimSpace(reason)
	switch {
	case to == "done":
		return t.moveToDone(task, agents, reason)
	case to == "queued":
		return t.moveToQueue(task, agents, reason)
	case strings.HasPrefix(to, "stage:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(to, "stage:"), 10, 64)
		if err != nil {
			return MoveError("Unknown column.")
		}
		return t.moveToStage(task, agents, id, reason)
	}
	return MoveError("Tasks can't be moved there.")
}

func (t *Team) moveToDone(task store.Task, agents []store.Agent, reason string) error {
	switch task.Status {
	case store.StatusReview:
		return t.decideAsUser(task, agents, true, "", decisionOwner(task, agents))
	case store.StatusBlocked:
		return t.resolveBlockedLocked(task, agents, true)
	case store.StatusQueued:
		return t.closeTask(task, agents, reason)
	}
	return MoveError(task.Ref() + " is already done.")
}

func (t *Team) moveToQueue(task store.Task, agents []store.Agent, reason string) error {
	switch task.Status {
	case store.StatusReview:
		if reason == "" {
			return ErrReasonRequired
		}
		return t.decideAsUser(task, agents, false, reason, decisionOwner(task, agents))
	case store.StatusBlocked:
		return t.resolveBlockedLocked(task, agents, false)
	case store.StatusDone:
		if reason == "" {
			return ErrReasonRequired
		}
		return t.reopenTask(task, agents, nil, reason)
	}
	return MoveError(task.Ref() + " is already queued.")
}

// moveToStage: a waiting / blocked task moves to another stage (the first free agent there takes it);
// a Done one is reopened in that stage (with a reason).
func (t *Team) moveToStage(task store.Task, agents []store.Agent, stageID int64, reason string) error {
	stages, err := t.st.ListStages(task.ProjectID)
	if err != nil {
		return err
	}
	i := stageIndex(stages, &stageID)
	if i < 0 {
		return MoveError("That column no longer exists.")
	}
	st := stages[i]
	switch task.Status {
	case store.StatusDone:
		if reason == "" {
			return ErrReasonRequired
		}
		return t.reopenTask(task, agents, &st, reason)
	case store.StatusQueued, store.StatusBlocked:
	default:
		return MoveError(fmt.Sprintf("%s is waiting for a decision; accept it or send it back.", task.Ref()))
	}
	if task.StageID != nil && *task.StageID == st.ID {
		return MoveError(fmt.Sprintf("%s is already in %s.", task.Ref(), st.Name))
	}
	task.StageID = &st.ID
	task.AssigneeID = placeholder(st, task.AssigneeID)
	task.Status, task.SendBacks, task.Escalated = store.StatusQueued, 0, false
	if reason != "" {
		task.Feedback = reason
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.taskEvent(task, "stage", actorUser, "You moved it to "+st.Name)
	if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok {
		t.note(task.ProjectID, d.ID, fmt.Sprintf("The user moved %s to stage %s.", task.Ref(), st.Name), true)
	}
	t.emit(task.ProjectID, "task", task)
	t.Kick(task.ProjectID)
	return nil
}

// closeTask: the user closes a task from the queue without work.
func (t *Team) closeTask(task store.Task, agents []store.Agent, reason string) error {
	task.Status, task.ReviewStage, task.StageID = store.StatusDone, store.StageNone, nil
	task.Result = "Closed by the user."
	if reason != "" {
		task.Result += " " + reason
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.taskMsg(task, "closed", actorUser, agentName(agents, task.AssigneeID), "You closed it", task.Result)
	t.note(task.ProjectID, task.AssigneeID, fmt.Sprintf("The user closed %s; do not work on it.", task.Ref()), true)
	if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok && d.ID != task.AssigneeID {
		t.note(task.ProjectID, d.ID, fmt.Sprintf("The user closed %s without work.", task.Ref()), true)
	}
	t.emit(task.ProjectID, "task", task)
	if err := t.afterDone(task); err != nil {
		log.Printf("after close %s: %v", task.Ref(), err)
	}
	t.Kick(task.ProjectID)
	return nil
}

// reopenTask: a Done task goes back to the queue, to the same assignee (or in stage st), with the reason as feedback.
func (t *Team) reopenTask(task store.Task, agents []store.Agent, st *store.Stage, reason string) error {
	task.Status, task.ReviewStage, task.SendBacks, task.Escalated = store.StatusQueued, store.StageNone, 0, false
	task.Feedback = reason
	if st != nil {
		task.StageID = &st.ID
		task.AssigneeID = placeholder(*st, task.AssigneeID)
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.taskMsg(task, "reopened", actorUser, agentName(agents, task.AssigneeID), "You reopened it: "+reason, reason)
	t.note(task.ProjectID, task.AssigneeID, fmt.Sprintf("The user reopened %s: %s", task.Ref(), reason), true)
	if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok && d.ID != task.AssigneeID {
		t.note(task.ProjectID, d.ID, fmt.Sprintf("The user reopened %s: %s", task.Ref(), reason), true)
	}
	t.emit(task.ProjectID, "task", task)
	t.Kick(task.ProjectID)
	return nil
}
```
Check the signature of `placeholder` (`grep -n "func placeholder" internal/team/*.go`) and `t.note` (it returns an error: ignore it as in the rest of the code or log it, like the existing calls).

- [ ] **Step 5: Run**

Run: `go test ./internal/team && go vet ./internal/team`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add internal/team/move.go internal/team/move_test.go internal/team/stages.go internal/team/reconcile.go
git commit -m "team: MoveTask (Accept, Send back, Unblock, Reopen, Close, moving between stages)"
```

---

### Task 4: web: endpoints

**Files:**
- Create: `internal/web/api_task_move.go`
- Create: `internal/web/task_move_test.go`
- Modify: `internal/web/server.go` (routes), `internal/web/api_projects.go` (`projectDetail.Archived`)

**Interfaces:**
- Consumes: `team.MoveTask`, `team.ArchiveTask`, `team.RestoreTask`, `team.MoveError`, `team.ErrReasonRequired`, `team.ErrArchived`, `team.RestoreError`, `store.ListArchivedRoots`, `store.CountArchivedRoots`.
- Produces (for Task 5):
  - `POST /api/tasks/{id}/move` `{to, reason}` -> 204 | 409 `{error}` (MoveError) | 400 (ErrReasonRequired)
  - `DELETE /api/tasks/{id}` -> 200 `{"deleted": N}` | 409 (already deleted)
  - `POST /api/tasks/{id}/restore` -> 204 | 409 (RestoreError)
  - `GET /api/projects/{id}/archived` -> `{"tasks": [ArchivedGroup...]}`
  - the project view gets `"archived": N`

- [ ] **Step 1: The failing test**

`internal/web/task_move_test.go`:
```go
package web

import (
	"net/http"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestMoveDeleteRestoreAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	w := e.addWorker(t, p.ID, "Rook")
	task := store.Task{ProjectID: p.ID, Title: "Page", AssigneeID: w.ID}
	if err := e.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	id := itoa(task.ID)

	if code, raw := e.do(t, "POST", "/api/tasks/"+id+"/move", map[string]any{"to": "done"}); code != http.StatusNoContent {
		t.Fatalf("close: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/tasks/"+id+"/move", map[string]any{"to": "queued"}); code != http.StatusBadRequest {
		t.Fatalf("reopen fara motiv: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/tasks/"+id+"/move", map[string]any{"to": "review"}); code != http.StatusConflict {
		t.Fatalf("tinta nepermisa: %d", code)
	}

	code, raw := e.do(t, "DELETE", "/api/tasks/"+id, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"deleted":1`) {
		t.Fatalf("delete: %d %s", code, raw)
	}
	if code, _ := e.do(t, "DELETE", "/api/tasks/"+id, nil); code != http.StatusConflict {
		t.Fatalf("delete de doua ori: %d", code)
	}
	code, raw = e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	if code != 200 || !strings.Contains(string(raw), `"archived":1`) || strings.Contains(string(raw), `"title":"Page"`) {
		t.Fatalf("vederea proiectului: %s", raw)
	}
	code, raw = e.do(t, "GET", "/api/projects/"+itoa(p.ID)+"/archived", nil)
	if code != 200 || !strings.Contains(string(raw), `"title":"Page"`) {
		t.Fatalf("lista sterse: %d %s", code, raw)
	}
	if code, raw := e.do(t, "POST", "/api/tasks/"+id+"/restore", nil); code != http.StatusNoContent {
		t.Fatalf("restore: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/tasks/"+id+"/restore", nil); code != http.StatusConflict {
		t.Fatalf("restore de doua ori: %d", code)
	}
}
```

- [ ] **Step 2: Run it, it must fail**

Run: `go test ./internal/web -run TestMoveDeleteRestoreAPI`
Expected: FAIL (404 / 405 on `/move`)

- [ ] **Step 3: The implementation**

`internal/web/api_task_move.go`:
```go
package web

import (
	"errors"
	"net/http"

	"foreman/internal/team"
)

// moveTask: drag & drop on the board (or "Move to…"): the target column's action.
func (s *Server) moveTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		To     string `json:"to"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	err = s.team.MoveTask(id, in.To, in.Reason)
	var me team.MoveError
	switch {
	case errors.As(err, &me):
		writeErr(w, http.StatusConflict, me.Error())
	case errors.Is(err, team.ErrReasonRequired):
		fail(w, badRequest(err.Error()))
	case err != nil:
		fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// deleteTask: deleting from the board = archiving (Restore undoes it).
func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := s.team.ArchiveTask(id)
	switch {
	case errors.Is(err, team.ErrArchived):
		writeErr(w, http.StatusConflict, "the task is already deleted")
	case err != nil:
		fail(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
	}
}

func (s *Server) restoreTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	err = s.team.RestoreTask(id)
	var re team.RestoreError
	switch {
	case errors.As(err, &re):
		writeErr(w, http.StatusConflict, re.Error())
	case err != nil:
		fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// listArchived: the "Deleted" panel on the board.
func (s *Server) listArchived(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	list, err := s.st.ListArchivedRoots(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": list})
}
```
`server.go`, next to the task routes:
```go
	mux.HandleFunc("POST /api/tasks/{id}/move", s.moveTask)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.deleteTask)
	mux.HandleFunc("POST /api/tasks/{id}/restore", s.restoreTask)
	mux.HandleFunc("GET /api/projects/{id}/archived", s.listArchived)
```
Check that there isn't already a `DELETE /api/tasks/{id}` route (`grep -n '"DELETE /api/tasks' internal/web/server.go`) and that the CSRF / content-type middleware in `server.go` (~line 196: "and without a body (stop/resume/accept)") accepts `DELETE` without a body; if not, add it to the same list.

`api_projects.go`: in `projectDetail` the field `Archived int \`json:"archived"\` // deleted tasks (roots), for "Deleted (N)"`, filled with `s.st.CountArchivedRoots(p.ID)` next to the other counters (with the error check like the rest).

- [ ] **Step 4: Run**

Run: `go test ./internal/web && go vet ./internal/web`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/web/api_task_move.go internal/web/task_move_test.go internal/web/server.go internal/web/api_projects.go
git commit -m "web: move, delete, restore and the list of deleted tasks"
```

---

### Task 5: UI: drag & drop, the card menu, Delete, the Deleted panel

**Files:**
- Create: `internal/web/static/js/board-move.js`
- Create: `internal/web/static/js/deleted.js`
- Modify: `internal/web/static/js/workspace.js` (column ~764, taskCard ~1050, toolbar ~720, panels ~910-930, SUB_STATUS ~18)
- Modify: `internal/web/static/js/task-modal.js` (STATUS ~8, the actions area: Delete button)
- Modify: `internal/web/static/js/ui.js:133` (toast with an action)
- Modify: `internal/web/static/app.css`

**Interfaces:**
- Consumes: the APIs from Task 4; `t.status`, `t.stageId`, `project.stages`, `project.archived`.
- Produces:
  - `export function moveAction(task, target)` -> `{ ok: true, label, needsReason }` | `{ ok: false, why }`; `target` = `"queued" | "done" | "stage:<id>" | null`
  - `export async function moveTask(task, target, askReason)` -> true / false (asks for the reason when needed, calls the API, toast on error)
  - `export function deletedPanel({ projectId, onClose, onChanged })` -> `{ el }`
  - `toast(message, kind = "error", action = null)`; `action = { label, onClick }`

- [ ] **Step 1: moveAction (the logic, tested in node)**

`internal/web/static/js/board-move.js`:
```js
import { api } from "./api.js";
import { toast } from "./ui.js";

// moveAction: what it means to leave the task on the target column (the same rules as team.MoveTask).
// target: "queued" | "done" | "stage:<id>" | null (the column doesn't accept cards).
export function moveAction(t, target) {
  const ref = `T-${t.number}`;
  if (!target) return { ok: false, why: "Tasks get here only through the agents' work." };
  if (t.status === "in_progress") return { ok: false, why: `An agent is working on ${ref}; wait for it to finish.` };
  if (target === "done") {
    if (t.status === "review") return { ok: true, label: "Accept" };
    if (t.status === "blocked") return { ok: true, label: "Accept" };
    if (t.status === "queued") return { ok: true, label: "Close" };
    return { ok: false, why: `${ref} is already done.` };
  }
  if (target === "queued") {
    if (t.status === "review") return { ok: true, label: "Send back", needsReason: true };
    if (t.status === "blocked") return { ok: true, label: "Unblock" };
    if (t.status === "done") return { ok: true, label: "Reopen", needsReason: true };
    return { ok: false, why: `${ref} is already queued.` };
  }
  if (target.startsWith("stage:")) {
    const id = Number(target.slice(6));
    if (t.status === "done") return { ok: true, label: "Reopen", needsReason: true };
    if (t.status !== "queued" && t.status !== "blocked") return { ok: false, why: `${ref} is waiting for a decision; accept it or send it back.` };
    if (t.stageId === id) return { ok: false, why: `${ref} is already here.` };
    return { ok: true, label: "Move" };
  }
  return { ok: false, why: "Tasks can't be moved there." };
}

// moveTask: asks for the reason if needed (askReason(label) -> text or null on Cancel), then moves.
export async function moveTask(t, target, askReason) {
  const a = moveAction(t, target);
  if (!a.ok) { toast(a.why); return false; }
  let reason = "";
  if (a.needsReason) {
    reason = await askReason(a.label, t);
    if (reason == null) return false;
  }
  try {
    await api(`/api/tasks/${t.id}/move`, { method: "POST", body: { to: target, reason } });
    return true;
  } catch (err) {
    toast(err.message);
    return false;
  }
}
```
A quick test of the logic, without a browser (a temporary file, not in the repo):
```bash
mkdir -p /tmp/bm && cp internal/web/static/js/board-move.js /tmp/bm/board-move.mjs
printf 'export const api=()=>{};\n' > /tmp/bm/api.js
printf 'export const toast=()=>{};\n' > /tmp/bm/ui.js
sed -i '' 's#"./api.js"#"./api.js"#' /tmp/bm/board-move.mjs
cat > /tmp/bm/t.mjs <<'EOF'
import { moveAction as m } from "./board-move.mjs";
const eq = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) { console.error("FAIL", a, b); process.exit(1); } };
eq(m({ number: 1, status: "queued" }, "done").label, "Close");
eq(m({ number: 1, status: "done" }, "queued").needsReason, true);
eq(m({ number: 1, status: "in_progress" }, "done").ok, false);
eq(m({ number: 1, status: "review" }, "queued").label, "Send back");
eq(m({ number: 1, status: "blocked" }, "queued").label, "Unblock");
eq(m({ number: 1, status: "queued", stageId: 4 }, "stage:4").ok, false);
eq(m({ number: 1, status: "queued", stageId: 3 }, "stage:4").label, "Move");
eq(m({ number: 1, status: "queued" }, null).ok, false);
console.log("ok");
EOF
node /tmp/bm/t.mjs
```
Expected: `ok`. Write it first with `moveAction` missing (the file with only the imports) so you see it fail, then with the code above.

- [ ] **Step 2: toast with an action**

`ui.js`, `toast` becomes:
```js
export function toast(message, kind = "error", action = null) {
  const box = document.getElementById("toast");
  box.replaceChildren(document.createTextNode(message));
  if (action) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "toast-action";
    b.textContent = action.label;
    b.addEventListener("click", () => { box.hidden = true; action.onClick(); });
    box.append(" ", b);
  }
  box.classList.toggle("ok", kind === "ok");
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { box.hidden = true; }, action ? 8000 : 5000);
}
```

- [ ] **Step 3: Board: the columns' target, drag & drop, menu**

In `workspace.js`:
- import: `import { moveAction, moveTask } from "./board-move.js";` and `import { deletedPanel } from "./deleted.js";`
- `SUB_STATUS` gets `archived: "Deleted"`.
- `column(title, items, byId, stage, opts)` receives `opts.target` (string or null). On `div.col` add:
```js
      "data-target": opts.target || "",
      ondragover: (e) => { if (dragging && moveAction(dragging, opts.target || null).ok) e.preventDefault(); },
      ondrop: async (e) => {
        e.preventDefault();
        const t = dragging;
        endDrag();
        if (t && await moveTask(t, opts.target || null, askReason)) reload();
      },
```
- the `column(...)` calls:
  - without stages: `COLUMNS.map((c, i) => column(c.title, inCol("c" + i), byId, null, { add: i === 0, page: i === COLUMNS.length - 1, target: i === 0 ? "queued" : i === COLUMNS.length - 1 ? "done" : null }))`
  - with stages: "No stage" `{ target: null }`; the stages `{ add: i === 0, target: "stage:" + s.id }`; "With lead" `{ target: null }`; "Done" `{ page: true, target: "done" }`.
- the drag state, next to the board's other variables:
```js
  let dragging = null; // the task being dragged now (null = none)
  // startDrag: the columns show where the card can be dropped (drop-ok) and where not (drop-no, with the reason)
  function startDrag(t) {
    dragging = t;
    for (const col of board.querySelectorAll(".col")) {
      const a = moveAction(t, col.dataset.target || null);
      col.classList.add(a.ok ? "drop-ok" : "drop-no");
      col.title = a.ok ? a.label : a.why;
    }
  }
  function endDrag() {
    dragging = null;
    for (const col of board.querySelectorAll(".col")) { col.classList.remove("drop-ok", "drop-no"); col.removeAttribute("title"); }
  }
```
- `taskCard(t, ...)`: the card's button gets `draggable: "true"`, `ondragstart: (e) => { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", String(t.id)); startDrag(t); }`, `ondragend: endDrag`. The card is a `<button>`; a "⋯" button can't sit inside another button, so in `groupCard` (where the card is built, ~line 875) the card goes into a `div.card-wrap` with `position: relative`, and the `⋯` button (class `card-menu-btn`, `aria-label: "Task actions"`) sits absolutely in the top-right corner, next to the card. Clicking `⋯` opens a menu (`div.card-menu` with `role="menu"`) with:
  - "Move to…" -> a sub-list with the board's columns for which `moveAction(t, target).ok` (label: `${label} → ${column title}`); click = `moveTask(...)` then `reload()`;
  - "Delete" -> `deleteTask(t)` (below).
  The menu closes on Esc, on click outside and after a choice (only one menu open at a time).
- `askReason(label, t)`: a small window (a simple `dialog` with the existing `modal-overlay` class) with the title `${label} T-${t.number}`, a `textarea` (placeholder `What should change? The agent reads this.`), the buttons Cancel / `${label}`; returns a Promise with the text (sent only if non-empty) or `null`.
- `deleteTask(t)` (used by the menu and by the modal):
```js
  async function deleteTask(t) {
    const subs = (state.project.tasks || []).filter((x) => x.parentTaskId === t.id).length;
    const busy = (state.project.agents || []).some((a) => a.workingTaskId === t.id);
    let msg = `Delete T-${t.number}` + (subs ? ` and its ${subs} ${subs === 1 ? "subtask" : "subtasks"}` : "") + "? You can restore it from Deleted.";
    if (busy) msg += "\nAn agent is working on it; the run will be stopped.";
    if (!confirm(msg)) return false;
    try {
      await api(`/api/tasks/${t.id}`, { method: "DELETE" });
    } catch (err) { toast(err.message); return false; }
    toast(`Deleted T-${t.number}`, "ok", { label: "Undo", onClick: async () => {
      try { await api(`/api/tasks/${t.id}/restore`, { method: "POST" }); reload(); } catch (err) { toast(err.message); }
    } });
    reload();
    return true;
  }
```
  Check the real names of the fields (`state.project.agents`, `workingTaskId` — see `agentView` in api_projects.go) and of the reload function (`reload` / `renderBoard`) beforehand; use what exists. The sub-tasks are counted recursively if a helper already exists (`taskGroups` has `subs`); otherwise the number of direct children is enough for the message.
- Toolbar (`boardTools.replaceChildren(...)`): add first `p.archived > 0 ? toggle("deleted", `Deleted (${p.archived})`, toggleDeleted) : null` (filtered of null, as the existing comment says).
- `toggleDeleted` following the pattern of `toggleRecurring` (~line 926): `setPanel("deleted", deletedPanel({ projectId, onClose: closePanel, onChanged: reload }).el)`; use exactly the existing panel functions.
- Expose `deleteTask` to the modal through the `actions` object given to `taskModal` (see the comment at `taskModal`: `actions` contains the workspace's functions): `actions.deleteTask = deleteTask`.

`internal/web/static/js/deleted.js`:
```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString("en-US", { month: "short", day: "numeric" });
}

// deletedPanel: the project's deleted tasks, with Restore (a panel on the board, like Recurring).
export function deletedPanel({ projectId, onClose, onChanged }) {
  const list = el("ul", { class: "deleted-list" }, el("li", { class: "hint" }, "Loading..."));
  const root = el("section", { class: "board-panel deleted-panel", "aria-label": "Deleted tasks" },
    el("div", { class: "panel-head" }, el("h3", {}, "Deleted tasks"),
      el("button", { type: "button", class: "btn ghost small", onclick: onClose }, "Close")),
    el("p", { class: "hint" }, "Deleted tasks are kept. Restore brings a task back to where it was, with its subtasks."),
    list);
  load();
  async function load() {
    try {
      const res = await api(`/api/projects/${projectId}/archived`);
      if (!res.tasks.length) { list.replaceChildren(el("li", { class: "hint" }, "Nothing deleted.")); return; }
      list.replaceChildren(...res.tasks.map((t) => el("li", { class: "deleted-row" },
        el("span", { class: "task-id" }, `T-${t.number}`),
        el("span", { class: "deleted-title" }, t.title),
        el("span", { class: "hint" }, [t.subtasks ? `${t.subtasks} ${t.subtasks === 1 ? "subtask" : "subtasks"} · ` : "", `deleted ${ago(t.archivedAt)}`].join("")),
        el("button", { type: "button", class: "btn small", onclick: async () => {
          try {
            await api(`/api/tasks/${t.id}/restore`, { method: "POST" });
            toast(`Restored T-${t.number}`, "ok");
            onChanged();
            load();
          } catch (err) { toast(err.message); }
        } }, "Restore"))));
    } catch (err) {
      list.replaceChildren(el("li", { class: "hint" }, `Could not load: ${err.message}`));
    }
  }
  return { el: root };
}
```
The panel classes (`board-panel`, `panel-head`): use exactly what `recurring.js` uses (`grep -n "class:" internal/web/static/js/recurring.js | head`), don't invent others.

`task-modal.js`: `STATUS` gets `archived: "Deleted"`; in the actions area (`renderActions`), the last element: `el("button", { type: "button", class: "btn ghost small danger-hover", onclick: async () => { if (await actions.deleteTask(data.task)) onClose(); } }, "Delete")`, only when `data.task.status !== "archived"`.

`app.css`, at the end:
```css
/* Drag & drop on the board: where the card can be dropped */
.col.drop-ok { outline: 2px dashed var(--teal-line); outline-offset: -2px; background: var(--teal-bg); }
.col.drop-no { opacity: .55; }
.task[draggable="true"] { cursor: grab; }
.card-wrap { position: relative; }
.card-menu-btn { position: absolute; top: 6px; right: 6px; width: 26px; height: 26px; border-radius: 6px; border: 0; background: transparent; color: var(--muted); cursor: pointer; opacity: 0; }
.card-wrap:hover .card-menu-btn, .card-menu-btn:focus-visible, .card-menu-btn[aria-expanded="true"] { opacity: 1; }
.card-menu-btn:hover { background: var(--card-hi); color: var(--text); }
.card-menu { position: absolute; top: 34px; right: 6px; z-index: 20; min-width: 200px; padding: 4px; border-radius: 8px; background: var(--deep); border: 1px solid var(--line-2); display: grid; }
.card-menu button { text-align: left; background: none; border: 0; color: var(--soft); padding: 6px 10px; border-radius: 6px; font: inherit; cursor: pointer; }
.card-menu button:hover, .card-menu button:focus-visible { background: var(--card-hi); color: var(--text); }
.card-menu .danger { color: var(--red); }
.toast-action { margin-left: 8px; background: none; border: 1px solid currentColor; color: inherit; border-radius: 6px; padding: 2px 8px; font: inherit; cursor: pointer; }
.btn.danger-hover:hover { color: var(--red); }
.deleted-list { list-style: none; margin: 0; padding: 0; display: grid; gap: 6px; }
.deleted-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px 0; border-bottom: 1px solid var(--line); }
.deleted-title { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
@media (hover: none) { .card-menu-btn { opacity: 1; } }
```

- [ ] **Step 4: Syntax**

Run: copy `board-move.js`, `deleted.js`, `workspace.js`, `task-modal.js`, `ui.js` as `.mjs` into a temporary folder (file by file, literal paths) and `node --check` on each.
Expected: no errors.

- [ ] **Step 5: Visual verification**

An isolated test instance (another `HOME`, port 7790, the team stopped with `POST /api/projects/{id}/stop` before creating tasks), a project with a task in each state (Queued, Review created by the user, Blocked, Done) — the states are set with `sqlite3` after creation, as in the verification for the files on a task. Headless Chrome through CDP:
- simulated drag: `Input.dispatchDragEvent` is not needed; in `Runtime.evaluate` create a `DataTransfer` and send `dragstart` on the card, `dragover` on the Done column, screenshot (the `drop-ok` / `drop-no` columns), then `drop` and check through the API that the task reached Done;
- Send back by dropping on Queued: the reason window (screenshot), fill it in, check the status;
- the `⋯` menu open (screenshot) and "Move to…";
- Delete from the modal: the toast with Undo (screenshot), Undo brings the task back;
- the "Deleted (N)" panel (screenshot), Restore;
- phone width (390px): the `⋯` button visible, no horizontal scroll.

- [ ] **Step 6: Commit**

```bash
git add internal/web/static/js/board-move.js internal/web/static/js/deleted.js internal/web/static/js/workspace.js internal/web/static/js/task-modal.js internal/web/static/js/ui.js internal/web/static/app.css
git commit -m "ui: drag & drop between columns, the card menu, Delete with Undo and the Deleted panel"
```

---

### Task 6: Final verification + CLAUDE.md

**Files:**
- Modify: `CLAUDE.md` (the Status section), `docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md` (Status)

- [ ] **Step 1: The conventions**

Run:
```bash
go vet ./... && go build -race ./... && go test ./... && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```
Expected: all pass.

- [ ] **Step 2: Docs**

In `CLAUDE.md`, after the paragraph "Done (task files, ...)":
```
Done (move and delete, spec in docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md): drag & drop on the
board = the column's action (team.MoveTask: Accept, Send back, Unblock, Reopen, Close, moving between stages; In progress and
Review don't accept a drop), the "⋯" menu on the card (Move to… / Delete). Delete = archiving (status archived, migration 025,
archived_from/archived_root): the run is stopped, the related questions/requests are closed, ListTasks/Subtasks no longer
return them; a toast with Undo and the "Deleted (N)" panel with Restore.
```
In the spec: `Status: implemented (2026-10-09).`

- [ ] **Step 3: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md
git commit -m "docs: moving and deleting tasks done"
```
