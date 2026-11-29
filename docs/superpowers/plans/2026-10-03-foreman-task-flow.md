# Flow (a task's path): implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The "Flow" tab in the task modal shows the whole delegation tree of the task (from the root), with each task's steps in order and the sub-tasks interleaved where they were created, plus the new step "requested" (the user's chat message that started the task).

**Architecture:** Store: `TaskFlow(taskID)` builds the tree from `tasks.parent_task_id` + `task_events` (no new schema). Web: `GET /api/tasks/{id}/flow`. Team: chat runs keep in memory the last delivered user message, and `create_task` from that run adds the `requested` event. UI: new file `flow.js` + a fourth tab in `task-modal.js`.

**Tech Stack:** Go (stdlib), SQLite (modernc.org/sqlite), vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-03-foreman-task-flow-design.md`

## Global Constraints

- `go vet ./...`, `go build -race ./cmd/foreman`, `go test ./...` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- JS checked as a module: `cp f.js $TMP/f.mjs && node --check $TMP/f.mjs`. `cond ? x : null` for children given to `el()`; native `replaceChildren`/`append` do not flatten arrays and write `null` as text (filter it).
- SQLite with a single connection: no other query while a `*sql.Rows` is open (`TaskFlow` calls `ListTaskEvents` / `Subtasks`, which close their own rows before returning).
- Team: everything that changes state runs under `t.work`; the fields of `t.active` are read/written under `t.mu`.
- Visible texts in English, exactly as in the spec ("Asked in chat", "No delegation: this task was done by one agent.", "Show", "Hide"); comments in Romanian without diacritics; new dependencies: none.
- No schema changes (no new migration).
- Text coming from agents / the user is placed only through `el()` or `renderMarkdown` (never HTML).

## Review Focus

1. **Opened from a deep sub-task:** the whole tree from the root is seen, with the current node marked. Test in Task 1 (`TestTaskFlowFromSubtask`).
2. **Order of steps:** `requested` (the message's time) appears before `created` although it is saved after it. Test in Task 1 (`TestTaskFlowSortsByTime`) and Task 2 (the assertion on `At`).
3. **Corrupt data (cycle in `parent_task_id`)** does not block the server. Test in Task 1 (`TestTaskFlowCycle`).
4. **A chat run without the user's message** (only notes from agents) does not invent a `requested`. Test in Task 2 (`TestRequestedOnlyWithUserMessage`).
5. **Live refresh while the tab is open** does not close the expanded steps and does not jump the scroll. Verified in the browser in Task 3 (an expanded step, then an SSE event).

---

### Task 1: Store `TaskFlow` + the web route

**Files:**
- Create: `internal/store/flow.go`, `internal/store/flow_test.go`
- Modify: `internal/web/server.go` (the route), `internal/web/api_tasks.go` (handler)
- Test: `internal/web/flow_test.go`

**Interfaces:**
- Produces:
  - `store.FlowStep{At time.Time; Kind, Actor, To, Text, Body string}` (JSON `at, kind, actor, to, text, body`)
    - `store.FlowNode{ID int64; Number int; Title, Status, Assignee string; CreatedAt time.Time; DoneAt *time.Time; Steps []FlowStep; Children []FlowNode}` (JSON `id, number, title, status, assignee, createdAt, doneAt, steps, children`; `steps` and `children` always non-nil)
  - `store.Flow{FocusID int64; Root FlowNode}` (JSON `focusId, root`)
    - `func (s *Store) TaskFlow(taskID int64) (Flow, error)` (`ErrNotFound` for a nonexistent task)
    - `GET /api/tasks/{id}/flow` -> 200 `Flow`, 404 for a nonexistent task.

- [ ] **Step 1: The store tests** (`flow_test.go`, `package store`):

```go
package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func flowFixture(t *testing.T) (*Store, Project, Agent, Agent) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p := Project{Name: "P", Workdir: t.TempDir(), MaxParallel: 1}
	lead, err := s.CreateProject(&p)
	if err != nil {
		t.Fatal(err)
	}
	dev := Agent{ProjectID: p.ID, Name: "Dev", ParentID: &lead.ID, Model: "haiku"}
	if err := s.CreateAgent(&dev); err != nil {
		t.Fatal(err)
	}
	return s, p, lead, dev
}

func mkTask(t *testing.T, s *Store, p Project, who Agent, title string, parent *Task) Task {
	t.Helper()
	task := Task{ProjectID: p.ID, Title: title, AssigneeID: who.ID}
	if parent != nil {
		task.ParentTaskID = &parent.ID
	}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	return task
}

func event(t *testing.T, s *Store, task Task, at time.Time, kind, actor, to, text, body string) {
	t.Helper()
	if err := s.AddTaskEvent(&TaskEvent{TaskID: task.ID, At: at, Kind: kind, Actor: actor, To: to, Text: text, Body: body}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskFlowFromSubtask(t *testing.T) {
	s, p, lead, dev := flowFixture(t)
	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	root := mkTask(t, s, p, lead, "Root", nil)
	mid := mkTask(t, s, p, dev, "Mid", &root)
	leaf := mkTask(t, s, p, dev, "Leaf", &mid)
	other := mkTask(t, s, p, dev, "Other", &root)
	event(t, s, root, t0, "created", "Foreman", lead.Name, "Created by Foreman", "brief")
	event(t, s, mid, t0.Add(time.Minute), "created", lead.Name, "Dev", "Created by "+lead.Name, "")
	event(t, s, leaf, t0.Add(2*time.Minute), "created", "Dev", "Dev", "Created by Dev", "")
	event(t, s, root, t0.Add(10*time.Minute), "accepted", "Foreman", "", "Foreman accepted", "")
	root.Status = StatusDone
	if err := s.SaveTask(&root); err != nil {
		t.Fatal(err)
	}

	f, err := s.TaskFlow(leaf.ID)
	if err != nil {
		t.Fatal(err)
	}
	if f.FocusID != leaf.ID || f.Root.ID != root.ID || f.Root.Assignee != lead.Name {
		t.Fatalf("radacina / focus: %+v", f)
	}
	if len(f.Root.Children) != 2 || f.Root.Children[0].ID != mid.ID || f.Root.Children[1].ID != other.ID {
		t.Fatalf("copiii radacinii in ordinea numarului: %+v", f.Root.Children)
	}
	if kids := f.Root.Children[0].Children; len(kids) != 1 || kids[0].ID != leaf.ID || kids[0].Children == nil {
		t.Fatalf("nepotul: %+v", kids)
	}
	st := f.Root.Steps
	if len(st) != 2 || st[0].Kind != "created" || st[0].To != lead.Name || st[0].Body != "brief" {
		t.Fatalf("pasii radacinii: %+v", st)
	}
	if f.Root.DoneAt == nil || !f.Root.DoneAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("doneAt: %v", f.Root.DoneAt)
	}
	if f.Root.Children[0].DoneAt != nil {
		t.Fatalf("task nefinalizat fara doneAt: %v", f.Root.Children[0].DoneAt)
	}
}

func TestTaskFlowSortsByTime(t *testing.T) {
	s, p, lead, _ := flowFixture(t)
	t0 := time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)
	task := mkTask(t, s, p, lead, "T", nil)
	event(t, s, task, t0.Add(time.Minute), "created", lead.Name, "", "Created", "")
	event(t, s, task, t0, "requested", "You", lead.Name, "Asked in chat", "please do it") // saved later, but earlier in time
	f, err := s.TaskFlow(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Root.Steps) != 2 || f.Root.Steps[0].Kind != "requested" || f.Root.Steps[1].Kind != "created" {
		t.Fatalf("ordinea dupa ora: %+v", f.Root.Steps)
	}
}

func TestTaskFlowWithoutEvents(t *testing.T) {
	s, p, lead, _ := flowFixture(t)
	task := mkTask(t, s, p, lead, "Old", nil)
	f, err := s.TaskFlow(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Root.Steps) != 1 || f.Root.Steps[0].Kind != "created" || f.Root.Steps[0].Text != "Created" || !f.Root.Steps[0].At.Equal(task.CreatedAt) {
		t.Fatalf("pas sintetic: %+v", f.Root.Steps)
	}
	if f.Root.Children == nil {
		t.Fatal("children trebuie sa fie non-nil")
	}
	if _, err := s.TaskFlow(99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inexistent: %v", err)
	}
}

func TestTaskFlowCycle(t *testing.T) {
	s, p, lead, dev := flowFixture(t)
	a := mkTask(t, s, p, lead, "A", nil)
	b := mkTask(t, s, p, dev, "B", &a)
	// corrupt data: A becomes B's child
	if _, err := s.db.Exec(`UPDATE tasks SET parent_task_id = ? WHERE id = ?`, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan Flow, 1)
	go func() {
		f, err := s.TaskFlow(a.ID)
		if err != nil {
			t.Error(err)
		}
		done <- f
	}()
	select {
	case f := <-done:
		if f.FocusID != a.ID {
			t.Fatalf("%+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TaskFlow a intrat in bucla pe un ciclu")
	}
}
```

- [ ] **Step 2:** `go test ./internal/store/ -run TaskFlow` -> FAIL (`TaskFlow` does not exist).

- [ ] **Step 3: `flow.go`**:

```go
package store

import (
	"errors"
	"sort"
	"time"
)

// FlowStep is a step in a task's path (an event from the history).
type FlowStep struct {
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Actor string    `json:"actor"`
	To    string    `json:"to"`
	Text  string    `json:"text"`
	Body  string    `json:"body"`
}

// FlowNode is a task in the delegation tree, with its steps and sub-tasks.
type FlowNode struct {
	ID        int64      `json:"id"`
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Status    string     `json:"status"`
	Assignee  string     `json:"assignee"`
	CreatedAt time.Time  `json:"createdAt"`
	DoneAt    *time.Time `json:"doneAt"` // the last "accepted"/"user_accepted", only for Done
	Steps     []FlowStep `json:"steps"`
	Children  []FlowNode `json:"children"`
}

// Flow is the tree of the requested task, starting from its root.
type Flow struct {
	FocusID int64    `json:"focusId"`
	Root    FlowNode `json:"root"`
}

// TaskFlow builds the tree the task belongs to: it climbs through
// parent_task_id to the root, then descends through sub-tasks. A cycle
// (corrupt data) or a deleted parent stops the climb.
func (s *Store) TaskFlow(taskID int64) (Flow, error) {
	task, err := s.GetTask(taskID)
	if err != nil {
		return Flow{}, err
	}
	root := task
	seen := map[int64]bool{task.ID: true}
	for root.ParentTaskID != nil {
		p, err := s.GetTask(*root.ParentTaskID)
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			return Flow{}, err
		}
		if seen[p.ID] {
			break
		}
		seen[p.ID] = true
		root = p
	}
	agents, err := s.ListAgents(task.ProjectID)
	if err != nil {
		return Flow{}, err
	}
	names := make(map[int64]string, len(agents))
	for _, a := range agents {
		names[a.ID] = a.Name
	}
	node, err := s.flowNode(root, names, map[int64]bool{})
	if err != nil {
		return Flow{}, err
	}
	return Flow{FocusID: taskID, Root: node}, nil
}

// flowNode: the node of a task and, recursively, of its sub-tasks; visited stops cycles.
func (s *Store) flowNode(t Task, names map[int64]string, visited map[int64]bool) (FlowNode, error) {
	visited[t.ID] = true
	n := FlowNode{ID: t.ID, Number: t.Number, Title: t.Title, Status: t.Status, Assignee: names[t.AssigneeID],
		CreatedAt: t.CreatedAt, Steps: []FlowStep{}, Children: []FlowNode{}}
	events, err := s.ListTaskEvents(t.ID)
	if err != nil {
		return FlowNode{}, err
	}
	for _, e := range events {
		n.Steps = append(n.Steps, FlowStep{At: e.At, Kind: e.Kind, Actor: e.Actor, To: e.To, Text: e.Text, Body: e.Body})
	}
	if len(n.Steps) == 0 { // old task, with no history: a synthetic step (as in getTask)
		n.Steps = append(n.Steps, FlowStep{At: t.CreatedAt, Kind: "created", Text: "Created"})
	}
	// by time; on a tie the order of recording stays ("requested" has the message's time)
	sort.SliceStable(n.Steps, func(i, j int) bool { return n.Steps[i].At.Before(n.Steps[j].At) })
	if t.Status == StatusDone {
		for i := len(n.Steps) - 1; i >= 0; i-- {
			if k := n.Steps[i].Kind; k == "accepted" || k == "user_accepted" {
				at := n.Steps[i].At
				n.DoneAt = &at
				break
			}
		}
	}
	subs, err := s.Subtasks(t.ID)
	if err != nil {
		return FlowNode{}, err
	}
	for _, sub := range subs {
		if visited[sub.ID] {
			continue
		}
		child, err := s.flowNode(sub, names, visited)
		if err != nil {
			return FlowNode{}, err
		}
		n.Children = append(n.Children, child)
	}
	return n, nil
}
```

`ListTaskEvents` and `Subtasks` close their `rows` before returning, so the recursion holds no `*sql.Rows` open.

- [ ] **Step 4:** `go test ./internal/store/ -run TaskFlow` -> PASS.

- [ ] **Step 5: The web route.** Test (`internal/web/flow_test.go`), with the helpers from `server_test.go` (`setup`, `e.do`, `e.createProject`, `e.root`, `itoa`, `e.st`):

```go
package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"foreman/internal/store"
)

func TestTaskFlowAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	parent := store.Task{ProjectID: p.ID, Title: "Parent", AssigneeID: root.ID}
	if err := e.st.CreateTask(&parent); err != nil {
		t.Fatal(err)
	}
	child := store.Task{ProjectID: p.ID, Title: "Child", AssigneeID: root.ID, ParentTaskID: &parent.ID}
	if err := e.st.CreateTask(&child); err != nil {
		t.Fatal(err)
	}
	code, raw := e.do(t, "GET", "/api/tasks/"+itoa(child.ID)+"/flow", nil)
	var f store.Flow
	if err := json.Unmarshal(raw, &f); err != nil || code != http.StatusOK {
		t.Fatalf("%d %s %v", code, raw, err)
	}
	if f.FocusID != child.ID || f.Root.ID != parent.ID || len(f.Root.Children) != 1 || f.Root.Children[0].ID != child.ID {
		t.Fatalf("%s", raw)
	}
	if code, _ := e.do(t, "GET", "/api/tasks/99999/flow", nil); code != http.StatusNotFound {
		t.Fatalf("inexistent: %d", code)
	}
}
```

Handler in `api_tasks.go` (next to `getTaskChanges`):

```go
// getTaskFlow returns the task's delegation tree (the Flow tab).
func (s *Server) getTaskFlow(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	f, err := s.st.TaskFlow(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}
```

The route in `server.go`, after `GET /api/tasks/{id}/changes`: `mux.HandleFunc("GET /api/tasks/{id}/flow", s.getTaskFlow)`.

- [ ] **Step 6:** `go test ./internal/store/ ./internal/web/` and `go vet ./...` -> PASS. Commit: `store+web: a task's delegation tree (flow)`

---

### Task 2: Team: the `requested` step

**Files:**
- Modify: `internal/team/team.go` (`activeRun`), `internal/team/reconcile.go` (`notifyRun`, ~124-142), `internal/team/events.go` (`taskMsg` -> `taskMsgAt`), `internal/team/tools.go` (`CreateTask` ~65-70, `createStageTask` ~105-110)
- Test: `internal/team/flow_test.go`

**Interfaces:**
- Consumes: nothing from Task 1 (independent).
- Produces: the `task_events` event with `Kind = "requested"`, `Actor = "You"`, `To` = the name of the lead who created the task, `Text = "Asked in chat"`, `Body` = the user's message, `At` = `Message.CreatedAt`.

- [ ] **Step 1: The tests** (`flow_test.go`, `package team`), with the `setup(t)` fixture from `fake_test.go` (root lead + Rook, Vera under him), `mustReconcile`, `f.fs.last`, `f.caller`:

```go
package team

import (
	"testing"

	"foreman/internal/runner"
	"foreman/internal/store"
)

func eventsOfKind(t *testing.T, f *fixture, taskID int64, kind string) []store.TaskEvent {
	t.Helper()
	evs, err := f.st.ListTaskEvents(taskID)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.TaskEvent
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func TestRequestedFromChat(t *testing.T) {
	f := setup(t)
	m, err := f.tm.UserMessage(f.lead.ID, "add a share button", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	if _, err := f.tm.CreateTask(f.caller(t, run), "Share", "do it", "Rook"); err != nil {
		t.Fatal(err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	req := eventsOfKind(t, f, task.ID, "requested")
	if len(req) != 1 {
		t.Fatalf("vreau un requested, am %+v", req)
	}
	r := req[0]
	if r.Actor != "You" || r.To != f.lead.Name || r.Text != "Asked in chat" || r.Body != "add a share button" || !r.At.Equal(m.CreatedAt) {
		t.Fatalf("%+v", r)
	}
	created := eventsOfKind(t, f, task.ID, "created")
	if len(created) != 1 || r.At.After(created[0].At) {
		t.Fatalf("requested trebuie sa fie la ora mesajului, inainte de created: %+v %+v", r, created)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestNoRequestedFromTaskRun(t *testing.T) {
	f := setup(t)
	wes := f.agent(t, "Wes", &f.rook, nil) // Rook becomes a sub-lead
	parent, err := f.tm.UserCreateTask(f.p.ID, "Big", "", f.rook.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook) // run on a task
	if _, err := f.tm.CreateTask(f.caller(t, run), "Part", "", wes.Name); err != nil {
		t.Fatal(err)
	}
	sub := f.wantStatus(t, 2, store.StatusQueued)
	if sub.ParentTaskID == nil || *sub.ParentTaskID != parent.ID {
		t.Fatalf("sub-task: %+v", sub)
	}
	if req := eventsOfKind(t, f, sub.ID, "requested"); len(req) != 0 {
		t.Fatalf("un run pe task nu are requested: %+v", req)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestRequestedOnlyWithUserMessage(t *testing.T) {
	f := setup(t)
	// only a note (not a user message) in the lead's queue
	if err := f.tm.note(f.p.ID, f.lead.ID, "Rook finished T-9", false); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	if _, err := f.tm.CreateTask(f.caller(t, run), "Follow-up", "", "Rook"); err != nil {
		t.Fatal(err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	if req := eventsOfKind(t, f, task.ID, "requested"); len(req) != 0 {
		t.Fatalf("fara mesaj al utilizatorului nu exista requested: %+v", req)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}
```

Check in `internal/team/` that `f.tm.note` has the signature `(projectID, agentID int64, text string, delivered bool) error` (team.go:197) and that `UserMessage` returns `(store.Message, error)` with `CreatedAt` filled in (reconcile.go:~568). If the `CreatedAt` returned by `UserMessage` is not the one from the database (rounding), compare with the message re-read through `f.st.ListMessages(f.lead.ID)`.

- [ ] **Step 2:** `go test ./internal/team/ -run Requested` -> FAIL (the event does not exist).

- [ ] **Step 3: The implementation.**
  - `team.go`, `activeRun`:
    ```go
    type activeRun struct {
    	runID     string
    	projectID int64
    	taskID    int64
    	token     string
    	request   *store.Message // the last user message delivered at start (chat runs only)
    }
    ```
        plus two helpers (under `t.mu`):
    ```go
    // setRequest keeps the user message that started the agent's active run.
    func (t *Team) setRequest(agentID int64, m store.Message) {
    	t.mu.Lock()
    	defer t.mu.Unlock()
    	if ar, ok := t.active[agentID]; ok {
    		ar.request = &m
    		t.active[agentID] = ar
    	}
    }

    // requestOf returns the message kept for the agent's run runID, if it is still active.
    func (t *Team) requestOf(agentID int64, runID string) (store.Message, bool) {
    	t.mu.Lock()
    	defer t.mu.Unlock()
    	ar, ok := t.active[agentID]
    	if !ok || ar.runID != runID || ar.request == nil {
    		return store.Message{}, false
    	}
    	return *ar.request, true
    }
    ```
    - `reconcile.go`, `notifyRun`, after a successful `startRun` and before `t.delivered`:
    ```go
    		// the user's last message: tasks can start from it (the "requested" step in Flow)
    		for i := len(notes) - 1; i >= 0; i-- {
    			if notes[i].Author == store.AuthorUser {
    				t.setRequest(a.ID, notes[i])
    				break
    			}
    		}
    ```
    - `events.go`: `taskMsg` becomes a call to
    ```go
    // taskMsgAt is taskMsg with the given time (the "requested" step has the user message's time).
    func (t *Team) taskMsgAt(task store.Task, at time.Time, kind, from, to, text, body string) {
    ```
    with today's body of `taskMsg`, but `At: at`; and `taskMsg(...)` = `t.taskMsgAt(task, t.now(), kind, from, to, text, body)`. Add the `time` import if missing.
    - `tools.go`: a helper called in `CreateTask` and `createStageTask`, right after `t.taskMsg(task, "created", ...)`:
    ```go
    // recordRequest: a task created from a chat run gets the "requested" step
    // with the user message that started the run. Called with t.work held.
    func (t *Team) recordRequest(c mcp.Caller, task store.Task, leadName string) {
    	if c.TaskID != 0 {
    		return // run on a task: the task comes from delegation, not from chat
    	}
    	if m, ok := t.requestOf(c.AgentID, c.RunID); ok {
    		t.taskMsgAt(task, m.CreatedAt, "requested", actorUser, leadName, "Asked in chat", m.Text)
    	}
    }
    ```
        called with `t.recordRequest(c, task, lead.Name)` in both functions.
- [ ] **Step 4:** `go test ./internal/team/`, `go test -race ./internal/team/`, `go vet ./...` -> PASS. Commit: `team: the requested step (the chat message that started the task)`

---

### Task 3: UI: the Flow tab

**Files:**
- Create: `internal/web/static/js/flow.js`
- Modify: `internal/web/static/js/task-modal.js` (tabs, `applyTab`, `refresh`), `internal/web/static/app.css`, `CLAUDE.md` (Status)

**Interfaces:**
- Consumes: `GET /api/tasks/{id}/flow` (Task 1): `{focusId, root: {id, number, title, status, assignee, createdAt, doneAt, steps: [{at, kind, actor, to, text, body}], children: [...]}}`; the `requested` step (Task 2); from `ui.js`: `el`, `clock`; from `md.js`: `renderMarkdown`; from `api.js`: `api`.
- Produces: `export function flowView({ projectId })` -> `{ el, show(data), error(msg) }`.

- [ ] **Step 1: `flow.js`** (in the style of `changes.js`):

```js
import { el, clock } from "./ui.js";
import { renderMarkdown } from "./md.js";

// The state labels (as in task-modal.js).
const STATUS = {
  queued: "Queued", in_progress: "In progress", review: "Review", blocked: "Blocked", done: "Done",
};

// The color of a step by kind.
const TONE = {
  accepted: "ok", user_accepted: "ok", approved: "ok",
  sent_back: "bad", rejected: "bad", blocked: "bad", failed: "bad",
  asked: "warn", requested: "user",
};

// when: "HH:MM" today, otherwise "Sep 30 14:02"
function when(iso) {
  const d = new Date(iso);
  if (d.toDateString() === new Date().toDateString()) return clock(iso);
  return `${d.toLocaleDateString("en-US", { month: "short", day: "numeric" })} ${clock(iso)}`;
}

// span: "42m", "2h 05m", "3d 4h"
function span(from, to) {
  const min = Math.max(0, Math.round((new Date(to) - new Date(from)) / 60000));
  if (min < 60) return `${min}m`;
  const h = Math.floor(min / 60);
  if (h < 24) return `${h}h ${String(min % 60).padStart(2, "0")}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

// flowView: the "Flow" tab of a task. Expanded steps (key: task + time + kind)
// stay between reloads. show(data) with the response of GET /api/tasks/{id}/flow.
export function flowView({ projectId }) {
  const root = el("div", { class: "flow" }, el("p", { class: "hint" }, "Loading..."));
  const open = new Set();
  let focusId = null;

  function stepNode(task, s) {
    const key = `${task.id}|${s.at}|${s.kind}`;
    const body = s.body ? el("div", { class: "flow-body", hidden: !open.has(key) }) : null;
    let built = false;
    const build = () => { if (!built && body) { built = true; body.append(renderMarkdown(s.body)); } };
    if (body && open.has(key)) build();
    const btn = body ? el("button", { type: "button", class: "btn small flow-more", "aria-expanded": String(open.has(key)) },
      open.has(key) ? "Hide" : "Show") : null;
    btn?.addEventListener("click", () => {
      if (open.has(key)) open.delete(key); else open.add(key);
      build();
      body.hidden = !open.has(key);
      btn.textContent = open.has(key) ? "Hide" : "Show";
      btn.setAttribute("aria-expanded", String(open.has(key)));
    });
    return el("li", { class: `flow-step${TONE[s.kind] ? " tone-" + TONE[s.kind] : ""}` },
      el("time", { datetime: s.at, title: new Date(s.at).toLocaleString() }, when(s.at)),
      el("span", { class: "flow-who" }, s.actor || "?", s.to ? el("span", { class: "flow-arrow", "aria-hidden": "true" }, " → ") : null, s.to || null),
      el("span", { class: "flow-text" }, s.kind === "requested" ? "asked in chat" : s.text),
      btn, body);
  }

  // childAt: the time the sub-task was created (the "created" step, otherwise createdAt)
  const childAt = (c) => (c.steps.find((s) => s.kind === "created") || { at: c.createdAt }).at;

  function taskNode(task) {
    const focus = task.id === focusId;
    const title = [el("span", { class: "task-id" }, `T-${task.number}`), task.title];
    const head = focus
      ? el("div", { class: "flow-head" }, el("span", { class: "flow-title" }, title))
      : el("a", { class: "flow-head", href: `#/p/${projectId}/tasks/${task.id}` }, el("span", { class: "flow-title" }, title));
    head.append(...[
      el("span", { class: `pill pill-task-${task.status}` }, STATUS[task.status] || task.status),
      task.assignee ? el("span", { class: "hint" }, task.assignee) : null,
      task.doneAt ? el("span", { class: "hint" }, span(task.createdAt, task.doneAt)) : null,
    ].filter(Boolean));
    // the steps and sub-tasks, interleaved by time
    const items = [
      ...task.steps.map((s) => ({ at: s.at, node: () => stepNode(task, s) })),
      ...task.children.map((c) => ({ at: childAt(c), node: () => el("li", { class: "flow-child" }, taskNode(c)) })),
    ].sort((a, b) => new Date(a.at) - new Date(b.at));
    const list = el("ol", { class: "flow-steps" });
    for (const it of items) list.append(it.node());
    return el("section", { class: `flow-task${focus ? " focus" : ""}` }, head, list);
  }

  return {
    el: root,
    show(data) {
      focusId = data.focusId;
      const nodes = [taskNode(data.root)];
      if (!data.root.children.length) nodes.push(el("p", { class: "hint" }, "No delegation: this task was done by one agent."));
      root.replaceChildren(...nodes);
    },
    error(msg) {
      root.replaceChildren(el("p", { class: "hint" }, msg));
    },
  };
}
```

Note: `Array.prototype.sort` is stable, so on equal times the steps stay before the children in the given order.

- [ ] **Step 2: `task-modal.js`.**
    - import: `import { flowView } from "./flow.js";`
    - state: `let flowSeq = 0;` and `const flow = flowView({ projectId });` next to `changes`.
    - pane and tab, after `chgPane`/`tabChg`:
    ```js
    const flowPane = el("div", { id: `flow-${taskId}`, role: "tabpanel", hidden: true }, flow.el);
    const tabFlow = el("button", { type: "button", class: "tab", role: "tab", "aria-controls": flowPane.id, onclick: () => setTab("flow") }, "Flow");
    ```
        added to `modal-tabs` (after `tabChg`) and to `tabsSection` (after `chgPane`).
    - the comment of `tab`: `"conversation" | "history" | "changes" | "flow"`.
    - `applyTab`: `names`, `tabs`, `panes` get `"flow"`, `tabFlow`, `flowPane`; at the end, after `syncChanges()`, `syncFlow();`.
    - new function:
    ```js
    // syncFlow: while the tab is open, the tree is requested on every draw of the modal
    // (a sub-task can change without the current task moving)
    async function syncFlow() {
      if (tab !== "flow" || !data) return;
      const my = ++flowSeq;
      try {
        const res = await api(`/api/tasks/${taskId}/flow`);
        if (destroyed || my !== flowSeq) return;
        flow.show(res);
      } catch (err) {
        if (destroyed || my !== flowSeq) return;
        flow.error(err.message);
      }
    }
    ```
        `applyTab()` is already called from `render()` on every refresh, so `syncFlow` runs on every reload while the tab is open.
- [ ] **Step 3: `app.css`** (at the end, comment `/* Flow tab */`), only existing tokens:
  ```css
  .flow { display: grid; gap: 10px; min-width: 0; }
  .flow-task { display: grid; gap: 6px; min-width: 0; border: 1px solid var(--line); border-radius: 9px; background: var(--card-2); padding: 8px 10px; }
  .flow-task.focus { border-color: var(--amber); }
  .flow-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; color: var(--text); text-decoration: none; font-weight: 600; min-width: 0; }
  a.flow-head:hover .flow-title { text-decoration: underline; }
  a.flow-head:focus-visible { outline: 2px solid var(--amber); outline-offset: 2px; border-radius: 4px; }
  .flow-title { min-width: 0; overflow-wrap: anywhere; }
  .flow-steps { list-style: none; margin: 0; padding: 0 0 0 10px; border-left: 2px solid var(--line); display: grid; gap: 4px; min-width: 0; }
  .flow-step { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; font-size: 12px; color: var(--soft); min-width: 0; }
  .flow-step time { color: var(--muted); font-family: var(--mono); font-variant-ligatures: none; }
  .flow-who { color: var(--text); font-weight: 600; }
  .flow-arrow { color: var(--muted); font-weight: 400; }
  .flow-text { min-width: 0; overflow-wrap: anywhere; }
  .flow-step.tone-ok .flow-text { color: var(--green); }
  .flow-step.tone-bad .flow-text { color: var(--red); }
  .flow-step.tone-warn .flow-text { color: var(--amber); }
  .flow-step.tone-user .flow-text { color: var(--soft); font-style: italic; }
  .flow-body { flex-basis: 100%; font-size: 13px; background: var(--bg); border: 1px solid var(--line); border-radius: 7px; padding: 8px 10px; min-width: 0; }
  .flow-body[hidden] { display: none; }
  .flow-child { list-style: none; min-width: 0; }
  @media (max-width: 560px) { .flow-steps { padding-left: 6px; } .flow-task { padding: 6px 8px; } }
  ```
- [ ] **Step 4:** `node --check` on the `.mjs` copies of `flow.js` and `task-modal.js`; `go build ./cmd/foreman`.
- [ ] **Step 5: Browser verification** (isolated copy: a separate HOME with `sqlite3 ~/.foreman/foreman.db ".backup …"`, port 7790, a new `--user-data-dir`, server stopped by PID; the user's Foreman on 7777 and `~/.foreman` are not touched):
    1. project 5 (Luxury Motors), the root task with a sub-task (e.g. T-7/T-8: find them with `sqlite3` on the copy): the Flow tab from the root and from the sub-task — the same tree, the current node with an amber border, the other node is a link that moves the modal;
    2. a step with text (report) expanded with Show, then a refresh of the modal (e.g. a `POST` on the copy that emits an event, or wait for an SSE): the step stays open;
    3. a task with no sub-tasks: the hint "No delegation: this task was done by one agent.";
    4. width 390px: `document.documentElement.scrollWidth <= innerWidth`.
- [ ] **Step 6: `CLAUDE.md`**, the Status section, after "recurring tasks": `Done (Flow, spec in docs/superpowers/specs/2026-10-03-foreman-task-flow-design.md): the Flow tab in the task modal shows the delegation tree from the root (store.TaskFlow, GET /api/tasks/{id}/flow), with the steps from task_events and the sub-tasks interleaved; the "requested" step links the task to the chat message that started it (activeRun.request, in memory only).`
- [ ] **Step 7:** the full verification (`go vet ./...`, `go build -race ./cmd/foreman`, `go test ./...`, the two cross-compiles). Commit: `ui: the Flow tab in the task modal`
