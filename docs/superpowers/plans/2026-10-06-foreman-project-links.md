# Linked projects: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** the user links projects to each other; agents ask questions to the linked projects and ask them for work, which
comes back as a report to the one who asked.

**Architecture:** the store gets `project_links`, `project_requests` and the `request_id` columns on `tasks` and
`messages` (migration 017). The `mcp` package exposes four new tools, listed according to the flags `Caller.HasLinks`,
`IsRoot`, `FromRequest`. The rules are in `internal/team/links.go`, under `t.work`: questions go as notes to the target
root, work requests become tasks on the `userCreateTask` path, and any task coming from another project delivers its
result from `afterDone` (any path to Done). The web layer and the UI add the links and the card in "Needs you".

**Tech Stack:** Go 1.22+ (net/http ServeMux with patterns), SQLite through modernc.org/sqlite, vanilla JS (ES modules).

**Spec:** `docs/superpowers/specs/2026-10-06-foreman-project-links-design.md`

## Global Constraints

- Everything the user or the agent sees (UI, errors, tool responses, prompt) is in English; code comments in Romanian (without diacritics).
- `go vet ./...` and `go build -race ./cmd/foreman` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build -o <tmp> ./cmd/foreman` and `GOOS=windows go build -o <tmp> ./cmd/foreman`.
- No new dependencies.
- JS is checked by copying the file as `.mjs` and running `node --check`.
- Limits: question 1..2000, answer 1..10000, title 1..200, description 0..10000 characters; `MaxOpenQuestions = 3` open questions per agent.
- References: `Q-<id>` (questions), `W-<id>` (work requests), the same sequence of ids.
- Work requests: direct ONLY in a run started by a real user message from the chat (`t.requestOf`); Full autonomy does NOT make them direct.
- Messages to agents of another project are notes (`t.note(..., false)` or `store.Message{Kind: KindEvent}`), never `addUserMessage`.
- Commands are run from `agentdash/`. Do not touch the app running on port 7777 nor `~/.foreman`.

## Review Focus

1. A question delivered to the root in a run on a task (not only in a notes run) must also activate the anti-loop:
   both places that deliver notes (`t.delivered(` in `reconcile.go`, ~138 and ~261) mark the run (Task 3, Step 4 + test).
2. The target root ends the run on the task without `report_done`: the task reaches Review at the user; when the user
   accepts it, the result must still get back (the delivery is in `afterDone`; test in Task 4 with the user's accept).
3. Approve after the link was deleted or the request was already approved (double-click): 409, not two tasks (test in Task 4).
4. The target project has stages: the task enters the first stage (with no assignee), and the delivery still happens at Done (test in Task 4).
5. A deleted project that had open or approved requests to it: those who were waiting get a note (test in Task 4).

---

### Task 1: Store: links, requests, `request_id`

**Files:**
- Create: `internal/store/migrations/017_project_links.sql`
- Create: `internal/store/project_links.go`
- Create: `internal/store/project_links_test.go`
- Modify: `internal/store/tasks.go` (`Task`, `taskCols`, `scanTask`, `CreateTask`)
- Modify: `internal/store/messages.go` (`Message`, `messageCols`, `scanMessage`, `AddMessage`)
- Modify: `internal/store/store_test.go` (user_version 16 -> 17, both places)

**Interfaces:**
- Produces:
  - `var ErrSameProject = errors.New("a project cannot be linked with itself")`
  - `type LinkedProject struct { ID int64; Name, Goal string }` (json `id, name, goal`)
  - `(*Store) LinkProjects(a, b int64) error` (ErrSameProject; ErrConflict if it exists)
  - `(*Store) UnlinkProjects(a, b int64) error` (ErrNotFound if it does not exist)
  - `(*Store) LinkedProjects(projectID int64) ([]LinkedProject, error)` (non-nil, by name NOCASE)
  - `(*Store) AreLinked(a, b int64) (bool, error)`
  - constants `RequestQuestion = "question"`, `RequestWork = "work"`, `ReqOpen = "open"`, `ReqAnswered = "answered"`, `ReqClosed = "closed"`, `ReqPending = "pending"`, `ReqApproved = "approved"`, `ReqDone = "done"`, `ReqDismissed = "dismissed"`
  - `type ProjectRequest struct { ID int64; Kind string; FromProject int64; FromAgent, FromTask *int64; ToProject int64; Title, Text, Status, Answer string; ToTask *int64; CreatedAt time.Time; ClosedAt *time.Time }` with `func (r ProjectRequest) Ref() string`
  - `(*Store) AddProjectRequest(r *ProjectRequest) error` (the status is given by the caller)
  - `(*Store) GetProjectRequest(id int64) (ProjectRequest, error)` (ErrNotFound)
  - `(*Store) TransitionProjectRequest(id int64, from, to, answer string, toTask *int64) error` (only from `from`; otherwise ErrConflict / ErrNotFound; an empty `answer` keeps the answer; a nil `toTask` keeps the task; sets `closed_at` for answered/closed/done/dismissed)
  - `(*Store) ListPendingWork(toProject int64) ([]ProjectRequest, error)` (non-nil, by id)
  - `(*Store) CountPendingWork(toProject int64) (int, error)`
  - `(*Store) CountOpenQuestionsFrom(agentID int64) (int, error)`
  - `(*Store) OpenRequestsBetween(a, b int64) ([]ProjectRequest, error)` (open/pending, both directions)
  - `(*Store) OpenRequestsTo(projectID int64) ([]ProjectRequest, error)` (open/pending/approved to the project)
  - `Task.RequestID *int64` (json `requestId`), written by `CreateTask`
  - `Message.RequestID *int64` (json `requestId`), written by `AddMessage`

- [ ] **Step 1: The migration** `017_project_links.sql`:

```sql
-- links between projects and the requests between them (questions and work requests)
CREATE TABLE project_links (
  id         INTEGER PRIMARY KEY,
  project_a  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE, -- always the smaller id
  project_b  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  UNIQUE (project_a, project_b),
  CHECK (project_a < project_b)
);

CREATE TABLE project_requests (
  id           INTEGER PRIMARY KEY,
  kind         TEXT NOT NULL CHECK (kind IN ('question', 'work')),
  from_project INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  from_agent   INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  from_task    INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  to_project   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title        TEXT NOT NULL DEFAULT '',
  text         TEXT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('open', 'answered', 'closed', 'pending', 'approved', 'done', 'dismissed')),
  answer       TEXT NOT NULL DEFAULT '',
  to_task      INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  created_at   TEXT NOT NULL,
  closed_at    TEXT
);
CREATE INDEX project_requests_to ON project_requests(to_project, status);
CREATE INDEX project_requests_from ON project_requests(from_agent, kind, status);

-- the task created from a work request; the note with a received question (anti-loop)
ALTER TABLE tasks ADD COLUMN request_id INTEGER REFERENCES project_requests(id) ON DELETE SET NULL;
ALTER TABLE messages ADD COLUMN request_id INTEGER REFERENCES project_requests(id) ON DELETE SET NULL;
```

- [ ] **Step 2: The tests** (`project_links_test.go`, `package store`, with `newStore`, `newProject`, `newAgent`, `ptr` from `store_test.go`):

```go
package store

import (
	"errors"
	"testing"
)

// twoProjects: the fixture's project and another one, each with its lead.
func twoProjects(t *testing.T, s *Store) (Project, Agent, Project, Agent) {
	t.Helper()
	p1, l1 := newProject(t, s)
	p2 := Project{Name: "Backend", Goal: "Serve the API", Workdir: t.TempDir()}
	l2, err := s.CreateProject(&p2)
	if err != nil {
		t.Fatal(err)
	}
	return p1, l1, p2, l2
}

func TestProjectLinks(t *testing.T) {
	s := newStore(t)
	p1, _, p2, _ := twoProjects(t, s)
	if err := s.LinkProjects(p1.ID, p1.ID); !errors.Is(err, ErrSameProject) {
		t.Fatalf("acelasi proiect: %v", err)
	}
	// the order does not matter: (p2, p1) is the same pair
	if err := s.LinkProjects(p2.ID, p1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.LinkProjects(p1.ID, p2.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("dublura: %v", err)
	}
	if ok, _ := s.AreLinked(p1.ID, p2.ID); !ok {
		t.Fatal("trebuie legate")
	}
	l, err := s.LinkedProjects(p1.ID)
	if err != nil || len(l) != 1 || l[0].ID != p2.ID || l[0].Name != "Backend" || l[0].Goal != "Serve the API" {
		t.Fatalf("%+v %v", l, err)
	}
	if l, _ := s.LinkedProjects(p2.ID); len(l) != 1 || l[0].ID != p1.ID {
		t.Fatalf("din celalalt capat: %+v", l)
	}
	if err := s.UnlinkProjects(p1.ID, p2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.UnlinkProjects(p1.ID, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a doua stergere: %v", err)
	}
	if l, _ := s.LinkedProjects(p1.ID); l == nil || len(l) != 0 {
		t.Fatalf("lista goala non-nil: %#v", l)
	}
}

func TestLinksCascadeOnProjectDelete(t *testing.T) {
	s := newStore(t)
	p1, l1, p2, _ := twoProjects(t, s)
	if err := s.LinkProjects(p1.ID, p2.ID); err != nil {
		t.Fatal(err)
	}
	r := ProjectRequest{Kind: RequestQuestion, FromProject: p1.ID, FromAgent: &l1.ID, ToProject: p2.ID, Text: "?", Status: ReqOpen}
	if err := s.AddProjectRequest(&r); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(p2.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.LinkedProjects(p1.ID); len(l) != 0 {
		t.Fatalf("legatura trebuia stearsa: %+v", l)
	}
	if _, err := s.GetProjectRequest(r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cererea trebuia stearsa: %v", err)
	}
}

func TestProjectRequestLifecycle(t *testing.T) {
	s := newStore(t)
	p1, l1, p2, _ := twoProjects(t, s)
	q := ProjectRequest{Kind: RequestQuestion, FromProject: p1.ID, FromAgent: &l1.ID, ToProject: p2.ID, Text: "Which format?", Status: ReqOpen}
	if err := s.AddProjectRequest(&q); err != nil {
		t.Fatal(err)
	}
	if q.Ref() != "Q-"+itoa(q.ID) {
		t.Fatalf("ref: %s", q.Ref())
	}
	if n, _ := s.CountOpenQuestionsFrom(l1.ID); n != 1 {
		t.Fatalf("open = %d", n)
	}
	if err := s.TransitionProjectRequest(q.ID, ReqOpen, ReqAnswered, "JSON", nil); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetProjectRequest(q.ID)
	if got.Status != ReqAnswered || got.Answer != "JSON" || got.ClosedAt == nil {
		t.Fatalf("%+v", got)
	}
	if err := s.TransitionProjectRequest(q.ID, ReqOpen, ReqClosed, "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("din alta stare: %v", err)
	}
	if err := s.TransitionProjectRequest(9999, ReqOpen, ReqClosed, "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inexistenta: %v", err)
	}
	if n, _ := s.CountOpenQuestionsFrom(l1.ID); n != 0 {
		t.Fatalf("dupa raspuns = %d", n)
	}

	w := ProjectRequest{Kind: RequestWork, FromProject: p1.ID, FromAgent: &l1.ID, ToProject: p2.ID, Title: "Add /export", Text: "CSV", Status: ReqPending}
	if err := s.AddProjectRequest(&w); err != nil {
		t.Fatal(err)
	}
	if w.Ref() != "W-"+itoa(w.ID) {
		t.Fatalf("ref: %s", w.Ref())
	}
	if list, _ := s.ListPendingWork(p2.ID); len(list) != 1 || list[0].Title != "Add /export" {
		t.Fatalf("%+v", list)
	}
	if n, _ := s.CountPendingWork(p2.ID); n != 1 {
		t.Fatalf("pending = %d", n)
	}
	task := Task{ProjectID: p2.ID, Title: "Add /export", AssigneeID: l1.ID, RequestID: &w.ID}
	// the assignee must be from project 2; we use its root
	l2s, _ := s.ListAgents(p2.ID)
	task.AssigneeID = l2s[0].ID
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(task.ID); got.RequestID == nil || *got.RequestID != w.ID {
		t.Fatalf("request_id pe task: %+v", got.RequestID)
	}
	if err := s.TransitionProjectRequest(w.ID, ReqPending, ReqApproved, "", &task.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetProjectRequest(w.ID)
	if got.ToTask == nil || *got.ToTask != task.ID || got.ClosedAt != nil {
		t.Fatalf("aprobata: %+v", got)
	}
	if err := s.TransitionProjectRequest(w.ID, ReqApproved, ReqDone, "Done: /export", nil); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetProjectRequest(w.ID)
	if got.Status != ReqDone || got.Answer != "Done: /export" || got.ToTask == nil || got.ClosedAt == nil {
		t.Fatalf("livrata: %+v", got)
	}
}

func TestOpenRequestsBetweenAndTo(t *testing.T) {
	s := newStore(t)
	p1, l1, p2, l2 := twoProjects(t, s)
	add := func(kind string, from, to int64, agent int64, status string) ProjectRequest {
		r := ProjectRequest{Kind: kind, FromProject: from, FromAgent: &agent, ToProject: to, Text: "x", Status: status}
		if err := s.AddProjectRequest(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	add(RequestQuestion, p1.ID, p2.ID, l1.ID, ReqOpen)
	add(RequestWork, p2.ID, p1.ID, l2.ID, ReqPending)
	add(RequestWork, p1.ID, p2.ID, l1.ID, ReqApproved)
	add(RequestQuestion, p1.ID, p2.ID, l1.ID, ReqAnswered)
	if list, _ := s.OpenRequestsBetween(p2.ID, p1.ID); len(list) != 2 {
		t.Fatalf("intre: %+v", list)
	}
	if list, _ := s.OpenRequestsTo(p2.ID); len(list) != 2 { // open + approved to p2
		t.Fatalf("catre p2: %+v", list)
	}
}

func TestMessageRequestID(t *testing.T) {
	s := newStore(t)
	p1, l1, p2, _ := twoProjects(t, s)
	r := ProjectRequest{Kind: RequestQuestion, FromProject: p2.ID, ToProject: p1.ID, Text: "?", Status: ReqOpen}
	if err := s.AddProjectRequest(&r); err != nil {
		t.Fatal(err)
	}
	m := Message{ProjectID: p1.ID, AgentID: l1.ID, Kind: KindEvent, Text: "Question", RequestID: &r.ID}
	if err := s.AddMessage(&m); err != nil {
		t.Fatal(err)
	}
	msgs, _ := s.Undelivered(l1.ID)
	if len(msgs) == 0 || msgs[len(msgs)-1].RequestID == nil || *msgs[len(msgs)-1].RequestID != r.ID {
		t.Fatalf("request_id pe mesaj: %+v", msgs)
	}
}
```

If `itoa` does not exist in the tests in `store`, add in `project_links_test.go`: `func itoa(n int64) string { return strconv.FormatInt(n, 10) }` (import `strconv`).

- [ ] **Step 3:** `go test ./internal/store/` -> FAIL (missing types).

- [ ] **Step 4: `tasks.go` and `messages.go`.**
  - `Task`: after `AutoAccept`, `RequestID *int64 \`json:"requestId"\` // the work request from another project that created it; nil = otherwise`. `taskCols` gets `, request_id` at the end; `scanTask` scans `&t.RequestID` at the end; the INSERT in `CreateTask` gets the column `request_id` after `auto_accept` and the value `nullPtr(t.RequestID)` (one more `?`). `SaveTask` does not touch it.
  - `Message`: after `Reply`, `RequestID *int64 \`json:"requestId"\` // the note with a question received from another project (anti-loop); nil = otherwise`. `messageCols` gets the column `request_id` after `reply`; `scanMessage` scans `&m.RequestID` in the same position; the INSERT in `AddMessage` gets `request_id` and `nullPtr(m.RequestID)`.
  - Check with `grep -n "INSERT INTO messages\|INSERT INTO tasks" internal/store/*.go` that there are no other INSERTs that must stay compatible (the ones without the column use the NULL default, so they are fine).

- [ ] **Step 5: `project_links.go`:**

```go
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrSameProject: a project is not linked with itself.
var ErrSameProject = errors.New("a project cannot be linked with itself")

// LinkedProject is a linked project, as the agents and the UI see it.
type LinkedProject struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Goal string `json:"goal"`
}

// linkPair orders the pair: in the table project_a is always the smaller id.
func linkPair(a, b int64) (int64, int64) {
	if a > b {
		return b, a
	}
	return a, b
}

// LinkProjects links two projects (with no direction). ErrConflict if they are already linked.
func (s *Store) LinkProjects(a, b int64) error {
	if a == b {
		return ErrSameProject
	}
	x, y := linkPair(a, b)
	_, err := s.db.Exec(`INSERT INTO project_links (project_a, project_b, created_at) VALUES (?, ?, ?)`, x, y, now())
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

// UnlinkProjects deletes the link. ErrNotFound if it does not exist.
func (s *Store) UnlinkProjects(a, b int64) error {
	x, y := linkPair(a, b)
	return mustAffect(s.db.Exec(`DELETE FROM project_links WHERE project_a = ? AND project_b = ?`, x, y))
}

// AreLinked: the two projects are linked.
func (s *Store) AreLinked(a, b int64) (bool, error) {
	x, y := linkPair(a, b)
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM project_links WHERE project_a = ? AND project_b = ?`, x, y).Scan(&n)
	return n > 0, err
}

// LinkedProjects returns the projects linked to projectID, by name.
func (s *Store) LinkedProjects(projectID int64) ([]LinkedProject, error) {
	rows, err := s.db.Query(`SELECT p.id, p.name, p.goal FROM projects p JOIN project_links l
		ON (l.project_a = ? AND p.id = l.project_b) OR (l.project_b = ? AND p.id = l.project_a)
		ORDER BY p.name COLLATE NOCASE, p.id`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedProject{}
	for rows.Next() {
		var l LinkedProject
		if err := rows.Scan(&l.ID, &l.Name, &l.Goal); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// The types and states of a request between projects.
const (
	RequestQuestion = "question"
	RequestWork     = "work"

	ReqOpen      = "open"     // question without an answer
	ReqAnswered  = "answered" // question with an answer
	ReqClosed    = "closed"   // closed without an answer (the link or the project disappeared)
	ReqPending   = "pending"  // work request waiting for approval
	ReqApproved  = "approved" // work request with a task in the target project
	ReqDone      = "done"     // work request delivered
	ReqDismissed = "dismissed"
)

// ProjectRequest is a question or a work request from an agent to a linked project.
type ProjectRequest struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	FromProject int64      `json:"fromProject"`
	FromAgent   *int64     `json:"fromAgent"` // nil = the agent was deleted
	FromTask    *int64     `json:"fromTask"`  // the task of the run that asked; nil = no task
	ToProject   int64      `json:"toProject"`
	Title       string     `json:"title"` // work only
	Text        string     `json:"text"`  // the question or the description
	Status      string     `json:"status"`
	Answer      string     `json:"answer"` // the answer or the report
	ToTask      *int64     `json:"toTask"` // the task created in the target project
	CreatedAt   time.Time  `json:"createdAt"`
	ClosedAt    *time.Time `json:"closedAt"`
}

// Ref: Q-7 for questions, W-7 for work requests.
func (r ProjectRequest) Ref() string {
	if r.Kind == RequestWork {
		return fmt.Sprintf("W-%d", r.ID)
	}
	return fmt.Sprintf("Q-%d", r.ID)
}

const projectRequestCols = `id, kind, from_project, from_agent, from_task, to_project, title, text, status, answer, to_task, created_at, closed_at`

func scanProjectRequest(sc scanner) (ProjectRequest, error) {
	var r ProjectRequest
	var created string
	var closed sql.NullString
	err := sc.Scan(&r.ID, &r.Kind, &r.FromProject, &r.FromAgent, &r.FromTask, &r.ToProject, &r.Title, &r.Text,
		&r.Status, &r.Answer, &r.ToTask, &created, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectRequest{}, ErrNotFound
	}
	if err != nil {
		return ProjectRequest{}, err
	}
	r.CreatedAt = parseTime(created)
	if closed.Valid {
		t := parseTime(closed.String)
		r.ClosedAt = &t
	}
	return r, nil
}

func (s *Store) queryProjectRequests(where string, args ...any) ([]ProjectRequest, error) {
	rows, err := s.db.Query(`SELECT `+projectRequestCols+` FROM project_requests WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectRequest{}
	for rows.Next() {
		r, err := scanProjectRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddProjectRequest saves a request; the status (open or pending) is given by the caller.
func (s *Store) AddProjectRequest(r *ProjectRequest) error {
	created := now()
	res, err := s.db.Exec(`INSERT INTO project_requests (kind, from_project, from_agent, from_task, to_project, title, text, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Kind, r.FromProject, nullPtr(r.FromAgent), nullPtr(r.FromTask), r.ToProject,
		r.Title, r.Text, r.Status, created)
	if err != nil {
		return err
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	r.CreatedAt = parseTime(created)
	return nil
}

func (s *Store) GetProjectRequest(id int64) (ProjectRequest, error) {
	return scanProjectRequest(s.db.QueryRow(`SELECT `+projectRequestCols+` FROM project_requests WHERE id = ?`, id))
}

// TransitionProjectRequest moves the request from state from to to. An empty answer
// keeps the answer, a nil toTask keeps the task. The final states get
// closed_at. From another state: ErrConflict; nonexistent request: ErrNotFound.
func (s *Store) TransitionProjectRequest(id int64, from, to, answer string, toTask *int64) error {
	var closed any
	switch to {
	case ReqAnswered, ReqClosed, ReqDone, ReqDismissed:
		closed = now()
	}
	res, err := s.db.Exec(`UPDATE project_requests SET status = ?,
		answer = CASE WHEN ? = '' THEN answer ELSE ? END,
		to_task = COALESCE(?, to_task),
		closed_at = COALESCE(?, closed_at)
		WHERE id = ? AND status = ?`, to, answer, answer, nullPtr(toTask), closed, id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := s.GetProjectRequest(id); err != nil {
		return err
	}
	return ErrConflict
}

// ListPendingWork: the work requests waiting for approval, to the project.
func (s *Store) ListPendingWork(toProject int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`to_project = ? AND kind = 'work' AND status = 'pending'`, toProject)
}

func (s *Store) CountPendingWork(toProject int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM project_requests WHERE to_project = ? AND kind = 'work' AND status = 'pending'`, toProject).Scan(&n)
	return n, err
}

// CountOpenQuestionsFrom: the questions without an answer sent by the agent to other projects.
func (s *Store) CountOpenQuestionsFrom(agentID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM project_requests WHERE from_agent = ? AND kind = 'question' AND status = 'open'`, agentID).Scan(&n)
	return n, err
}

// OpenRequestsBetween: the open questions and the unapproved requests between two projects, in both directions.
func (s *Store) OpenRequestsBetween(a, b int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`status IN ('open', 'pending') AND
		((from_project = ? AND to_project = ?) OR (from_project = ? AND to_project = ?))`, a, b, b, a)
}

// OpenRequestsTo: the requests to the project that are still waiting for something (an answer, an approval or a delivery).
func (s *Store) OpenRequestsTo(projectID int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`to_project = ? AND status IN ('open', 'pending', 'approved')`, projectID)
}
```

- [ ] **Step 6:** `store_test.go`: `16` -> `17` (both places). `go test ./internal/store/` -> PASS; `gofmt -l internal/store` empty; `go build ./...`.
- [ ] **Step 7:** commit: `store: links between projects and the requests between them (migration 017)`

---

### Task 2: MCP: the tools for linked projects

**Files:**
- Modify: `internal/mcp/server.go` (`Caller`, `Backend`, `call`)
- Modify: `internal/mcp/tools.go` (tools, `toolsFor`)
- Modify: `internal/mcp/server_test.go`
- Create: `internal/team/links.go` (only stubs; Task 3 replaces them)
- Modify: `internal/team/run.go` (the new flags)

**Interfaces:**
- Consumes: Task 1 (`store.LinkedProjects`, `Task.RequestID`).
- Produces:
  - `Caller.HasLinks`, `Caller.IsRoot`, `Caller.FromRequest` (bool).
  - `Backend.ListLinkedProjects(c Caller) (string, error)`
  - `Backend.AskProject(c Caller, project, question string) (string, error)`
  - `Backend.ReplyToProject(c Caller, request, answer string) (string, error)`
  - `Backend.RequestProjectWork(c Caller, project, title, description string) (string, error)`
  - In `team/run.go`: the local variable `hasLinks bool`, also used by Task 5 for the prompt.

- [ ] **Step 1: The tests** (`server_test.go`). In `fakeBackend`:

```go
func (f *fakeBackend) ListLinkedProjects(c Caller) (string, error) {
	f.calls = append(f.calls, "list_linked_projects")
	return "Linked projects: Backend", f.err
}
func (f *fakeBackend) AskProject(c Caller, project, question string) (string, error) {
	f.calls = append(f.calls, "ask_project|"+project+"|"+question)
	return "ok", f.err
}
func (f *fakeBackend) ReplyToProject(c Caller, request, answer string) (string, error) {
	f.calls = append(f.calls, "reply_to_project|"+request+"|"+answer)
	return "ok", f.err
}
func (f *fakeBackend) RequestProjectWork(c Caller, project, title, description string) (string, error) {
	f.calls = append(f.calls, "request_project_work|"+project+"|"+title+"|"+description)
	return "ok", f.err
}
```

In `setup`, at `callers`:

```go
		"linkedworker": {ProjectID: 1, AgentID: 20, HasParent: true, HasLinks: true},
		"linkedlead":   {ProjectID: 1, AgentID: 21, IsLead: true, CanAddAgents: true, IsRoot: true, HasLinks: true},
		"rootfromreq":  {ProjectID: 1, AgentID: 22, IsRoot: true, CanAddAgents: true, TaskID: 9, FromRequest: true},
```

New tests:

```go
func TestLinkedProjectTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("linkedworker"); got != "report_done,list_linked_projects,ask_project,ask_user" {
		t.Fatalf("linkedworker: %s", got)
	}
	if got := names("linkedlead"); got != "create_task,list_tasks,accept_task,send_back,add_agent,remove_agent,list_linked_projects,ask_project,reply_to_project,request_project_work,ask_user" {
		t.Fatalf("linkedlead: %s", got)
	}
	// the root in a run on a task coming from another project: report_done even with no lead
	if got := names("rootfromreq"); !strings.Contains(got, "report_done") || strings.Contains(got, "ask_project") {
		t.Fatalf("rootfromreq: %s", got)
	}
	for _, token := range []string{"lead", "worker", "setup"} {
		if got := names(token); strings.Contains(got, "ask_project") {
			t.Fatalf("%s fara legaturi nu are ask_project: %s", token, got)
		}
	}
}

func TestCallLinkedProjectTools(t *testing.T) {
	fb, ts := setup(t)
	calls := []string{
		`{"name":"list_linked_projects","arguments":{}}`,
		`{"name":"ask_project","arguments":{"project":"Backend","question":"Which format?"}}`,
		`{"name":"reply_to_project","arguments":{"request":"Q-7","answer":"JSON"}}`,
		`{"name":"request_project_work","arguments":{"project":"Backend","title":"Add /export","description":"CSV"}}`,
	}
	for i, c := range calls {
		_, resp := rpc(t, ts, "linkedlead", fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, i+3, c))
		if _, isErr := toolText(t, resp); isErr {
			t.Fatalf("%s: %v", c, resp)
		}
	}
	want := "list_linked_projects,ask_project|Backend|Which format?,reply_to_project|Q-7|JSON,request_project_work|Backend|Add /export|CSV"
	if got := strings.Join(fb.calls, ","); got != want {
		t.Fatalf("%s", got)
	}
	// a worker cannot ask for work and does not answer on behalf of the project
	for _, c := range calls[2:] {
		_, resp := rpc(t, ts, "linkedworker", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":`+c+`}`)
		if _, isErr := toolText(t, resp); !isErr {
			t.Fatalf("worker: %s", c)
		}
	}
}
```

(`fmt` is already imported by the tests from the project's previous Task; if not, add it.)

- [ ] **Step 2:** `go test ./internal/mcp/` -> FAIL (does not compile).

- [ ] **Step 3: `server.go`.** In `Caller`, after `CanAddAgents`:

```go
	HasLinks     bool // the project has links with other projects
	IsRoot       bool // reports to the user: receives the linked projects' questions
	FromRequest  bool // run on a task requested by a linked project: has report_done even with no lead
```

In `Backend`, after `RemoveAgent`:

```go
	ListLinkedProjects(c Caller) (string, error)
	AskProject(c Caller, project, question string) (string, error)
	ReplyToProject(c Caller, request, answer string) (string, error)
	RequestProjectWork(c Caller, project, title, description string) (string, error)
```

In `call`, after `case "remove_agent"`:

```go
	case "list_linked_projects":
		text, err = s.backend.ListLinkedProjects(c)
	case "ask_project":
		text, err = s.backend.AskProject(c, arg("project"), arg("question"))
	case "reply_to_project":
		text, err = s.backend.ReplyToProject(c, arg("request"), arg("answer"))
	case "request_project_work":
		text, err = s.backend.RequestProjectWork(c, arg("project"), arg("title"), arg("description"))
```

- [ ] **Step 4: `tools.go`.** After `addAgentTools`:

```go
var linkedProjectsTool = Tool{
	Name:        "list_linked_projects",
	Description: "Lists the projects linked with yours: name, goal and root agent. Questions and work requests go to their root agent.",
	InputSchema: schema([]string{}, map[string]any{}),
}

var askProjectTool = Tool{
	Name:        "ask_project",
	Description: "Asks a linked project a question; its root agent answers. The answer arrives later as a message, so continue meanwhile. Only ask what your own team cannot answer.",
	InputSchema: schema([]string{"project", "question"}, map[string]any{
		"project":  str("The linked project's name, exactly as in list_linked_projects"),
		"question": str("The question, clear and self-contained"),
	}),
}

var replyToProjectTool = Tool{
	Name:        "reply_to_project",
	Description: "Answers a question a linked project asked your project (it arrives as a message with a reference like Q-7).",
	InputSchema: schema([]string{"request", "answer"}, map[string]any{
		"request": str("The question's reference, e.g. Q-7"),
		"answer":  str("Your answer"),
	}),
}

var requestWorkTool = Tool{
	Name:        "request_project_work",
	Description: "Asks a linked project to do work for you. It becomes a task for its root agent (usually after the user approves it); its report comes back to you as a message.",
	InputSchema: schema([]string{"project", "title"}, map[string]any{
		"project":     str("The linked project's name, exactly as in list_linked_projects"),
		"title":       str("Short, clear title"),
		"description": str("What is needed, acceptance criteria, how you will use it"),
	}),
}
```

In `toolsFor`, right before `out = append(out, askUserTool)`:

```go
	// linked projects: questions for everyone, answers for roots, work requests for leads
	if c.HasLinks {
		out = append(out, linkedProjectsTool, askProjectTool)
		if c.IsRoot {
			out = append(out, replyToProjectTool)
		}
		if c.CanAddAgents {
			out = append(out, requestWorkTool)
		}
	}
	// the root delivers with report_done the work requested by a linked project
	if c.FromRequest && !has(reportTool.Name) {
		out = append(out, reportTool)
	}
```

- [ ] **Step 5: Stubs in `internal/team/links.go`:**

```go
package team

import (
	"errors"

	"foreman/internal/mcp"
)

// The tools for linked projects (the full implementation comes in the plan's next step).

func (t *Team) ListLinkedProjects(c mcp.Caller) (string, error) {
	return "", errors.New("not available yet")
}

func (t *Team) AskProject(c mcp.Caller, project, question string) (string, error) {
	return "", errors.New("not available yet")
}

func (t *Team) ReplyToProject(c mcp.Caller, request, answer string) (string, error) {
	return "", errors.New("not available yet")
}

func (t *Team) RequestProjectWork(c mcp.Caller, project, title, description string) (string, error) {
	return "", errors.New("not available yet")
}
```

- [ ] **Step 6: `run.go`.** In `startRun`:
  - Before `system := prompt.System(...)`: 
    ```go
    	linkedProjects, err := t.st.LinkedProjects(p.ID)
    	if err != nil {
    		return err
    	}
    	hasLinks := len(linkedProjects) > 0 // the project has links: the agents get the tools for linked projects
    ```
  - Where the task is read for `stageKind` (`if task, err := t.st.GetTask(taskID); err == nil {`), also keep `fromRequest = task.RequestID != nil` (declare `fromRequest := false` next to `stageKind`).
  - In the `mcp.Caller` literal: `HasLinks: hasLinks, IsRoot: roles.IsRoot, FromRequest: fromRequest`.
  - Until Task 5, `hasLinks` is used only here (do not leave unused variables).

- [ ] **Step 7:** `go test ./internal/mcp/ ./internal/team/ ./internal/setup/` -> PASS; `go vet ./...`; `gofmt -l internal/mcp internal/team` empty.
- [ ] **Step 8:** commit: `mcp: tools for linked projects`

---

### Task 3: Team: questions between projects

**Files:**
- Modify: `internal/team/links.go` (replaces the stubs `ListLinkedProjects`, `AskProject`, `ReplyToProject`; `RequestProjectWork` stays a stub until Task 4)
- Modify: `internal/team/team.go` (`activeRun.answering`, `setAnswering`, `answeringOf`)
- Modify: `internal/team/reconcile.go` (the anti-loop marking at both note deliveries)
- Create: `internal/team/links_test.go`

**Interfaces:**
- Consumes: Task 1 (store), Task 2 (`mcp.Caller` flags, the Backend methods).
- Produces (used in Task 4 and Task 6):
  - `const MaxOpenQuestions = 3`
  - `type ProjectRequestError string` (with `Error()`), for the errors that become 409 in web
  - `func (t *Team) linkedTarget(from int64, name string) (store.LinkedProject, error)`
  - `func (t *Team) rootOf(projectID int64) (store.Agent, bool, error)`
  - `func (t *Team) projectName(id int64) string`
  - `func (t *Team) agentNameOf(id *int64) string`
  - `func parseRequestRef(ref, prefix string) (int64, error)`
  - `func (t *Team) emitRequest(r store.ProjectRequest)` (SSE event `project_request` in both projects)

- [ ] **Step 1: The tests** (`links_test.go`, `package team`; the fixture `setup(t)` from `fake_test.go`: the project "ApiUnit" with the root `f.lead` ("Lead") and the workers Rook, Vera; `mustReconcile`, `autonomous` exist in the package's tests):

```go
package team

import (
	"errors"
	"strings"
	"testing"

	"foreman/internal/mcp"
	"foreman/internal/runner"
	"foreman/internal/store"
)

// linked creates the Backend project (with its root, "Lead") and links it to the fixture's project.
func linked(t *testing.T, f *fixture) (store.Project, store.Agent) {
	t.Helper()
	p := store.Project{Name: "Backend", Goal: "Serve the API", Workdir: t.TempDir(), MaxParallel: 2}
	root, err := f.st.CreateProject(&p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.LinkProjects(f.p.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	return p, root
}

func rootCaller(p store.Project, root store.Agent) mcp.Caller {
	return mcp.Caller{ProjectID: p.ID, AgentID: root.ID, IsRoot: true, CanAddAgents: true, HasLinks: true}
}

func lastMessage(t *testing.T, f *fixture, agentID int64) store.Message {
	t.Helper()
	msgs, err := f.st.ListMessages(agentID)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("niciun mesaj: %v", err)
	}
	return msgs[len(msgs)-1]
}

func TestListLinkedProjects(t *testing.T) {
	f := setup(t)
	if text, err := f.tm.ListLinkedProjects(f.leadCaller()); err != nil || text != "This project has no linked projects." {
		t.Fatalf("%q %v", text, err)
	}
	linked(t, f)
	text, err := f.tm.ListLinkedProjects(f.leadCaller())
	if err != nil || !strings.Contains(text, "Backend (root: Lead): Serve the API") {
		t.Fatalf("%q %v", text, err)
	}
}

func TestAskProjectAndReply(t *testing.T) {
	f := setup(t)
	bp, broot := linked(t, f)
	c := f.workerCaller(f.rook, 0)
	text, err := f.tm.AskProject(c, "backend", "Which format does /users return?")
	if err != nil || !strings.Contains(text, "Question sent to Backend as Q-") || strings.Contains(text, "paused") {
		t.Fatalf("%q %v", text, err)
	}
	note := lastMessage(t, f, broot.ID)
	if note.Kind != store.KindEvent || note.Author == store.AuthorUser || note.Delivered || note.RequestID == nil ||
		!strings.Contains(note.Text, "Question from ApiUnit (Rook) [Q-") || !strings.Contains(note.Text, "Which format does /users return?") {
		t.Fatalf("nota la radacina: %+v", note)
	}
	ref := "Q-" + itoa(*note.RequestID)
	reply, err := f.tm.ReplyToProject(rootCaller(bp, broot), strings.ToLower(ref), "JSON with id and name")
	if err != nil || !strings.Contains(reply, "Answer sent for "+ref) {
		t.Fatalf("%q %v", reply, err)
	}
	ans := lastMessage(t, f, f.rook.ID)
	if ans.Kind != store.KindEvent || ans.Delivered || ans.Text != "Answer from Backend to "+ref+": JSON with id and name" {
		t.Fatalf("raspunsul: %+v", ans)
	}
	r, _ := f.st.GetProjectRequest(*note.RequestID)
	if r.Status != store.ReqAnswered || r.Answer != "JSON with id and name" {
		t.Fatalf("%+v", r)
	}
	if _, err := f.tm.ReplyToProject(rootCaller(bp, broot), ref, "again"); err == nil || !strings.Contains(err.Error(), "already closed") {
		t.Fatalf("a doua oara: %v", err)
	}
}

func TestAskProjectRefusals(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	if _, err := f.tm.AskProject(c, "Backend", "?"); err == nil || !strings.Contains(err.Error(), "no linked projects") {
		t.Fatalf("fara legaturi: %v", err)
	}
	bp, broot := linked(t, f)
	if _, err := f.tm.AskProject(c, "Nope", "?"); err == nil || !strings.Contains(err.Error(), `"Nope" is not a linked project. Linked projects: Backend`) {
		t.Fatalf("nelegat: %v", err)
	}
	if _, err := f.tm.AskProject(c, "Backend", "  "); err == nil || !strings.Contains(err.Error(), "question is required") {
		t.Fatalf("goala: %v", err)
	}
	if _, err := f.tm.AskProject(c, "Backend", strings.Repeat("x", 2001)); err == nil || !strings.Contains(err.Error(), "at most 2000") {
		t.Fatalf("lunga: %v", err)
	}
	for i := 0; i < MaxOpenQuestions; i++ {
		if _, err := f.tm.AskProject(c, "Backend", "q"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tm.AskProject(c, "Backend", "q"); err == nil || !strings.Contains(err.Error(), "already have 3 open questions") {
		t.Fatalf("limita: %v", err)
	}
	// a worker from Backend does not answer on behalf of the project
	w := store.Agent{ProjectID: bp.ID, Name: "Ivo", Role: "Dev", Model: "haiku", ParentID: &broot.ID}
	if err := f.st.CreateAgent(&w); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.ReplyToProject(mcp.Caller{ProjectID: bp.ID, AgentID: w.ID, HasParent: true}, "Q-1", "x"); err == nil ||
		!strings.Contains(err.Error(), "only the root agent") {
		t.Fatalf("worker: %v", err)
	}
	// a question of another project
	if _, err := f.tm.ReplyToProject(f.leadCaller(), "Q-1", "x"); err == nil || !strings.Contains(err.Error(), "is not a question to this project") {
		t.Fatalf("alt proiect: %v", err)
	}
	if _, err := f.tm.ReplyToProject(rootCaller(bp, broot), "W-x", "x"); err == nil || !strings.Contains(err.Error(), "invalid reference") {
		t.Fatalf("referinta: %v", err)
	}
}

func TestAskProjectNoRoot(t *testing.T) {
	f := setup(t)
	_, broot := linked(t, f)
	broot.Detached = true
	if err := f.st.UpdateAgent(broot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "?"); err == nil || !strings.Contains(err.Error(), `"Backend" has no root agent to receive it`) {
		t.Fatalf("%v", err)
	}
}

func TestAskProjectPausedTarget(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	if err := f.st.SetPaused(bp.ID, true); err != nil {
		t.Fatal(err)
	}
	text, err := f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "?")
	if err != nil || !strings.Contains(text, "Backend is paused: it answers when the user starts it.") {
		t.Fatalf("%q %v", text, err)
	}
}

func TestAskProjectAntiLoop(t *testing.T) {
	f := setup(t)
	bp, broot := linked(t, f)
	if _, err := f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "Which format?"); err != nil {
		t.Fatal(err)
	}
	// the Backend root receives the question in a notes run
	if err := f.tm.Reconcile(bp.ID); err != nil {
		t.Fatal(err)
	}
	run := f.fs.last(t, broot)
	c := f.caller(t, run)
	if !c.HasLinks || !c.IsRoot {
		t.Fatalf("flag-uri: %+v", c)
	}
	if _, err := f.tm.AskProject(c, "ApiUnit", "and you?"); err == nil || !strings.Contains(err.Error(), "you are answering a question from another project") {
		t.Fatalf("anti-bucla: %v", err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
	// a new run, with no received questions, can ask
	if _, err := f.tm.AskProject(rootCaller(bp, broot), "ApiUnit", "ok now?"); err != nil {
		t.Fatalf("fara intrebare primita: %v", err)
	}
}

func TestAskProjectAntiLoopInTaskRun(t *testing.T) {
	f := setup(t)
	bp, broot := linked(t, f)
	// the Backend root has a task in the queue: the question reaches it in the run on the task
	task := store.Task{ProjectID: bp.ID, Title: "Something", AssigneeID: broot.ID, ByUser: true}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "Which format?"); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.Reconcile(bp.ID); err != nil {
		t.Fatal(err)
	}
	run := f.fs.last(t, broot)
	c := f.caller(t, run)
	if _, err := f.tm.AskProject(c, "ApiUnit", "and you?"); err == nil || !strings.Contains(err.Error(), "you are answering") {
		t.Fatalf("anti-bucla in run pe task: %v (task run %d)", err, c.TaskID)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

var _ = errors.Is // used in the tests from Task 4
```

If `itoa` does not exist in the `team` package, add in `links_test.go` `func itoa(n int64) string { return strconv.FormatInt(n, 10) }`. If `TestAskProjectAntiLoopInTaskRun` shows that, in this project, the run on a task does NOT deliver the undelivered notes, read `reconcile.go` around the delivery at ~261, and adapt only the test's setup (e.g. the delivery happens in the run on the task when there are notes) keeping the assertion: any run in which a note with `RequestID` was delivered cannot call `ask_project`.

- [ ] **Step 2:** `go test ./internal/team/ -run 'Linked|AskProject'` -> FAIL.

- [ ] **Step 3: `team.go`.** In `activeRun`, after `request`:

```go
	answering bool // the run received a question from another project: it cannot ask in turn (anti-loop)
```

Next to `setRequest` / `requestOf`:

```go
// setAnswering remembers that the agent's active run received a question from a linked project.
func (t *Team) setAnswering(agentID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ar, ok := t.active[agentID]; ok {
		ar.answering = true
		t.active[agentID] = ar
	}
}

// answeringOf: the agent's run runID (still active) received a question from a linked project.
func (t *Team) answeringOf(agentID int64, runID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	ar, ok := t.active[agentID]
	return ok && ar.runID == runID && ar.answering
}

// markAnswering: after the run started with the given notes, remembers whether among them there is a received question.
func (t *Team) markAnswering(agentID int64, notes []store.Message) {
	for _, n := range notes {
		if n.RequestID != nil {
			t.setAnswering(agentID)
			return
		}
	}
}
```

- [ ] **Step 4: `reconcile.go`.** At both note deliveries (`if err := t.delivered(p.ID, notes); err != nil {` in `notesRun`, ~138, and `if err := t.delivered(p.ID, msgs); err != nil {` ~261), right before `t.delivered(...)`, add `t.markAnswering(a.ID, notes)` and `t.markAnswering(<the run's agent>, msgs)` respectively (use the agent variable from that block; read the block at ~261 to see what it is called). Both happen after `startRun`, so `t.active` already has the run.

- [ ] **Step 5: `links.go`** (keep the `RequestProjectWork` stub; the rest of the file):

```go
package team

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"foreman/internal/mcp"
	"foreman/internal/store"
)

// MaxOpenQuestions: how many unanswered questions an agent can have to other projects.
const MaxOpenQuestions = 3

// ProjectRequestError: the request can no longer be approved (e.g. the link was deleted).
type ProjectRequestError string

func (e ProjectRequestError) Error() string { return string(e) }

// linkedTarget finds, by name (case-insensitive), a project linked to the project from.
func (t *Team) linkedTarget(from int64, name string) (store.LinkedProject, error) {
	links, err := t.st.LinkedProjects(from)
	if err != nil {
		return store.LinkedProject{}, err
	}
	if len(links) == 0 {
		return store.LinkedProject{}, errors.New("this project has no linked projects")
	}
	name = strings.TrimSpace(name)
	names := make([]string, 0, len(links))
	for _, l := range links {
		if strings.EqualFold(l.Name, name) {
			return l, nil
		}
		names = append(names, l.Name)
	}
	return store.LinkedProject{}, fmt.Errorf("%q is not a linked project. Linked projects: %s", name, strings.Join(names, ", "))
}

// rootOf returns the project's first root (ListAgents puts the roots first).
func (t *Team) rootOf(projectID int64) (store.Agent, bool, error) {
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return store.Agent{}, false, err
	}
	for _, a := range agents {
		if store.RolesOf(a, agents).IsRoot {
			return a, true, nil
		}
	}
	return store.Agent{}, false, nil
}

// projectName: the project's name, for texts; a deleted project becomes "a deleted project".
func (t *Team) projectName(id int64) string {
	p, err := t.st.GetProject(id)
	if err != nil {
		return "a deleted project"
	}
	return p.Name
}

// agentNameOf: the agent's name (nil or deleted = "a deleted agent").
func (t *Team) agentNameOf(id *int64) string {
	if id == nil {
		return "a deleted agent"
	}
	a, err := t.st.GetAgent(*id)
	if err != nil {
		return "a deleted agent"
	}
	return a.Name
}

// parseRequestRef reads "Q-7", "q-7" or "7".
func parseRequestRef(ref, prefix string) (int64, error) {
	s := strings.ToUpper(strings.TrimSpace(ref))
	s = strings.TrimPrefix(s, prefix+"-")
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid reference %q: use %s-<number>", ref, prefix)
	}
	return id, nil
}

// emitRequest tells the UI of both projects that a request has changed.
func (t *Team) emitRequest(r store.ProjectRequest) {
	t.emit(r.FromProject, "project_request", r)
	t.emit(r.ToProject, "project_request", r)
}

// ListLinkedProjects is the tool list_linked_projects.
func (t *Team) ListLinkedProjects(c mcp.Caller) (string, error) {
	links, err := t.st.LinkedProjects(c.ProjectID)
	if err != nil {
		return "", err
	}
	if len(links) == 0 {
		return "This project has no linked projects.", nil
	}
	var b strings.Builder
	b.WriteString("Linked projects:")
	for _, l := range links {
		root := "no root agent"
		if r, ok, err := t.rootOf(l.ID); err == nil && ok {
			root = "root: " + r.Name
		}
		fmt.Fprintf(&b, "\n- %s (%s): %s", l.Name, root, orDefault(strings.TrimSpace(l.Goal), "no goal set"))
	}
	return b.String(), nil
}

// AskProject is the tool ask_project: the question reaches the linked project's root as a note.
func (t *Team) AskProject(c mcp.Caller, project, question string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	if t.answeringOf(c.AgentID, c.RunID) {
		return "", errors.New("you are answering a question from another project; answer with what you know, or say you don't know")
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("question is required")
	}
	if utf8.RuneCountInString(question) > 2000 {
		return "", errors.New("the question is too long: at most 2000 characters")
	}
	target, err := t.linkedTarget(c.ProjectID, project)
	if err != nil {
		return "", err
	}
	asker, err := t.st.GetAgent(c.AgentID)
	if err != nil {
		return "", errors.New("your agent no longer exists")
	}
	n, err := t.st.CountOpenQuestionsFrom(asker.ID)
	if err != nil {
		return "", err
	}
	if n >= MaxOpenQuestions {
		return "", fmt.Errorf("you already have %d open questions to other projects; wait for the answers", MaxOpenQuestions)
	}
	root, ok, err := t.rootOf(target.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%q has no root agent to receive it", target.Name)
	}
	askerID := asker.ID
	r := store.ProjectRequest{Kind: store.RequestQuestion, FromProject: c.ProjectID, FromAgent: &askerID,
		ToProject: target.ID, Text: question, Status: store.ReqOpen}
	if c.TaskID != 0 {
		id := c.TaskID
		r.FromTask = &id
	}
	if err := t.st.AddProjectRequest(&r); err != nil {
		return "", err
	}
	text := fmt.Sprintf("Question from %s (%s) [%s]: %s\nAnswer it with reply_to_project(request: %q, answer).",
		t.projectName(c.ProjectID), asker.Name, r.Ref(), question, r.Ref())
	m := store.Message{ProjectID: target.ID, AgentID: root.ID, Kind: store.KindEvent, Text: clip(text), RequestID: &r.ID}
	if err := t.st.AddMessage(&m); err != nil {
		return "", err
	}
	t.emit(target.ID, "message", m)
	t.emitRequest(r)
	t.Kick(target.ID)
	out := fmt.Sprintf("Question sent to %s as %s. The answer arrives as a message; continue meanwhile.", target.Name, r.Ref())
	if p, err := t.st.GetProject(target.ID); err == nil && p.Paused {
		out += fmt.Sprintf(" %s is paused: it answers when the user starts it.", target.Name)
	}
	return out, nil
}

// ReplyToProject is the tool reply_to_project: the answer reaches the one who asked as a note.
func (t *Team) ReplyToProject(c mcp.Caller, request, answer string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	id, err := parseRequestRef(request, "Q")
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return "", errors.New("answer is required")
	}
	if utf8.RuneCountInString(answer) > 10000 {
		return "", errors.New("the answer is too long: at most 10000 characters")
	}
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	me, ok := store.FindAgent(agents, c.AgentID)
	if !ok || !store.RolesOf(me, agents).IsRoot {
		return "", errors.New("only the root agent of this project answers questions from linked projects")
	}
	r, err := t.st.GetProjectRequest(id)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("there is no question Q-%d", id)
	}
	if err != nil {
		return "", err
	}
	if r.Kind != store.RequestQuestion || r.ToProject != c.ProjectID {
		return "", fmt.Errorf("%s is not a question to this project", r.Ref())
	}
	if r.Status != store.ReqOpen {
		return "", fmt.Errorf("%s is already closed (%s)", r.Ref(), r.Status)
	}
	if err := t.st.TransitionProjectRequest(r.ID, store.ReqOpen, store.ReqAnswered, answer, nil); err != nil {
		return "", err
	}
	r.Status, r.Answer = store.ReqAnswered, answer
	if r.FromAgent != nil {
		t.note(r.FromProject, *r.FromAgent, clip(fmt.Sprintf("Answer from %s to %s: %s", t.projectName(c.ProjectID), r.Ref(), answer)), false)
		t.Kick(r.FromProject)
	}
	t.emitRequest(r)
	return fmt.Sprintf("Answer sent for %s.", r.Ref()), nil
}
```

Note: `orDefault` and `clip` already exist in the package. The order of the checks in `ReplyToProject` (the role before the request) is required by `TestAskProjectRefusals` (the worker gets "only the root agent" even for an arbitrary reference). `Kick` takes only `t.mu`, so it can be called under `t.work`.

- [ ] **Step 6:** `go test ./internal/team/` and `go test -race ./internal/team/` -> PASS (including the existing tests).
- [ ] **Step 7:** `gofmt -l internal/team` empty; commit: `team: questions between linked projects`

---

### Task 4: Team: work requests, delivery and the life cycle

**Files:**
- Modify: `internal/team/links.go` (replaces the `RequestProjectWork` stub; adds the rest)
- Modify: `internal/team/stages.go` (`userCreateTask` gets `taskOrigin`)
- Modify: `internal/team/recurring.go` (the two `userCreateTask` calls)
- Modify: `internal/team/tools.go` (`afterDone` delivers; `ReportDone` for the root on a requested task)
- Modify: `internal/team/links_test.go`

**Interfaces:**
- Consumes: Task 1, Task 3 (`linkedTarget`, `rootOf`, `projectName`, `agentNameOf`, `emitRequest`, `ProjectRequestError`).
- Produces:
  - `type taskOrigin struct { recurring *store.RecurringTask; request *store.ProjectRequest; from, by string }`
  - `func (t *Team) userCreateTask(projectID int64, title, description string, agentID int64, origin taskOrigin) (store.Task, error)`
  - `(*Team) RequestProjectWork(c mcp.Caller, project, title, description string) (string, error)`
  - `(*Team) ApproveProjectRequest(id int64) error` (`store.ErrNotFound`; `store.ErrConflict` if it is not a `pending` work request; `ProjectRequestError` if the link no longer exists or the target has no root)
  - `(*Team) DismissProjectRequest(id int64) error`
  - `(*Team) UnlinkProjects(a, b int64) error` (`store.ErrNotFound`)
  - `(*Team) BeforeDeleteProject(id int64) error`

- [ ] **Step 1: The tests** (add to `links_test.go`; remove the line `var _ = errors.Is` from Task 3):

```go
func TestRequestWorkNeedsApproval(t *testing.T) {
	f := setup(t)
	bp, broot := linked(t, f)
	autonomous(t, f) // Full autonomy does not make the request direct
	text, err := f.tm.RequestProjectWork(f.leadCaller(), "Backend", "Add /export", "CSV with id and name")
	if err != nil || !strings.Contains(text, "sent to Backend; the user approves it first") {
		t.Fatalf("%q %v", text, err)
	}
	reqs, _ := f.st.ListPendingWork(bp.ID)
	if len(reqs) != 1 || reqs[0].Title != "Add /export" || reqs[0].Status != store.ReqPending {
		t.Fatalf("%+v", reqs)
	}
	if tasks, _ := f.st.ListTasks(bp.ID); len(tasks) != 0 {
		t.Fatal("fara aprobare nu exista task")
	}
	if err := f.tm.ApproveProjectRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	tasks, _ := f.st.ListTasks(bp.ID)
	if len(tasks) != 1 {
		t.Fatalf("un task: %+v", tasks)
	}
	task := tasks[0]
	if task.AssigneeID != broot.ID || task.RequestID == nil || *task.RequestID != reqs[0].ID || task.Title != "Add /export" ||
		!strings.HasSuffix(task.Description, "Requested by ApiUnit (Lead) as "+reqs[0].Ref()+".") {
		t.Fatalf("task: %+v", task)
	}
	if !hasEvent(t, f, task.ID, "created", "ApiUnit", "Requested by ApiUnit (Lead)") {
		t.Fatal("pasul created")
	}
	r, _ := f.st.GetProjectRequest(reqs[0].ID)
	if r.Status != store.ReqApproved || r.ToTask == nil || *r.ToTask != task.ID {
		t.Fatalf("%+v", r)
	}
	if !f.hasMessage(f.lead.ID, "Backend accepted "+r.Ref()+" (task "+task.Ref()+" there).") {
		t.Fatal("nota la lider")
	}
	// double-click
	if err := f.tm.ApproveProjectRequest(reqs[0].ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a doua aprobare: %v", err)
	}
}

func TestRequestWorkDirectFromChat(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	if _, err := f.tm.UserMessage(f.lead.ID, "ask Backend to add /export", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	text, err := f.tm.RequestProjectWork(f.caller(t, run), "Backend", "Add /export", "")
	if err != nil || !strings.Contains(text, "Backend got your request as W-") || !strings.Contains(text, "(task T-1)") {
		t.Fatalf("%q %v", text, err)
	}
	if tasks, _ := f.st.ListTasks(bp.ID); len(tasks) != 1 {
		t.Fatalf("task direct: %+v", tasks)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestRequestWorkNotDirectAfterQuestionReply(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	if _, err := f.tm.AskUser(f.leadCaller(), "Which DB?", nil); err != nil {
		t.Fatal(err)
	}
	qs, _ := f.st.ListOpenQuestions(f.p.ID)
	if err := f.tm.DismissQuestion(qs[0].ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	text, err := f.tm.RequestProjectWork(f.caller(t, run), "Backend", "Add /export", "")
	if err != nil || !strings.Contains(text, "the user approves it first") {
		t.Fatalf("%q %v", text, err)
	}
	if tasks, _ := f.st.ListTasks(bp.ID); len(tasks) != 0 {
		t.Fatal("un raspuns la ask_user nu e cerere din chat")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestRequestWorkRefusals(t *testing.T) {
	f := setup(t)
	linked(t, f)
	if _, err := f.tm.RequestProjectWork(f.workerCaller(f.rook, 0), "Backend", "x", ""); err == nil || !strings.Contains(err.Error(), "only a lead") {
		t.Fatalf("worker: %v", err)
	}
	if _, err := f.tm.RequestProjectWork(f.leadCaller(), "Backend", " ", ""); err == nil || !strings.Contains(err.Error(), "title is required") {
		t.Fatalf("titlu: %v", err)
	}
	if _, err := f.tm.RequestProjectWork(f.leadCaller(), "Backend", strings.Repeat("x", 201), ""); err == nil || !strings.Contains(err.Error(), "at most 200") {
		t.Fatalf("titlu lung: %v", err)
	}
	if _, err := f.tm.RequestProjectWork(f.leadCaller(), "Nope", "x", ""); err == nil || !strings.Contains(err.Error(), "is not a linked project") {
		t.Fatalf("nelegat: %v", err)
	}
}

// approvedTask makes a request, approves it and returns the task from Backend (put In progress, as in a run on it).
func approvedTask(t *testing.T, f *fixture, c mcp.Caller) (store.Project, store.Agent, store.Task, store.ProjectRequest) {
	t.Helper()
	bp, broot := linked(t, f)
	if _, err := f.tm.RequestProjectWork(c, "Backend", "Add /export", "CSV"); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListPendingWork(bp.ID)
	if err := f.tm.ApproveProjectRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	tasks, _ := f.st.ListTasks(bp.ID)
	task := tasks[0]
	task.Status = store.StatusInProgress
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	r, _ := f.st.GetProjectRequest(reqs[0].ID)
	return bp, broot, task, r
}

func TestRootReportDoneDelivers(t *testing.T) {
	f := setup(t)
	lt := f.task(t, "Export page", f.lead, store.StatusInProgress)
	c := f.leadCaller()
	c.TaskID = lt.ID
	bp, broot, task, r := approvedTask(t, f, c)
	rc := mcp.Caller{ProjectID: bp.ID, AgentID: broot.ID, TaskID: task.ID, IsRoot: true, FromRequest: true}
	text, err := f.tm.ReportDone(rc, "", "Endpoint /export added")
	if err != nil || !strings.Contains(text, task.Ref()+" is Done; the report went back to ApiUnit.") {
		t.Fatalf("%q %v", text, err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusDone || got.Result != "Endpoint /export added" {
		t.Fatalf("%+v", got)
	}
	r, _ = f.st.GetProjectRequest(r.ID)
	if r.Status != store.ReqDone || r.Answer != "Endpoint /export added" {
		t.Fatalf("%+v", r)
	}
	want := "Backend finished " + r.Ref() + ": Endpoint /export added (your task " + lt.Ref() + ")"
	if !f.hasMessage(f.lead.ID, want) {
		t.Fatalf("nota la lider: %q", want)
	}
}

func TestRootReportDoneWaitsForSubtasks(t *testing.T) {
	f := setup(t)
	bp, broot, task, _ := approvedTask(t, f, f.leadCaller())
	sub := store.Task{ProjectID: bp.ID, Title: "part", AssigneeID: broot.ID, ParentTaskID: &task.ID}
	if err := f.st.CreateTask(&sub); err != nil {
		t.Fatal(err)
	}
	rc := mcp.Caller{ProjectID: bp.ID, AgentID: broot.ID, TaskID: task.ID, IsRoot: true, FromRequest: true}
	if _, err := f.tm.ReportDone(rc, "", "x"); err == nil || !strings.Contains(err.Error(), "still has open subtasks") {
		t.Fatalf("%v", err)
	}
}

func TestUserAcceptDeliversToo(t *testing.T) {
	f := setup(t)
	_, _, task, r := approvedTask(t, f, f.leadCaller())
	// the root finished without report_done: the task is in Review at the user, who accepts it
	task.Status, task.ReviewStage, task.Result = store.StatusReview, store.StageLead, "Done without report_done"
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.UserDecide(task.ID, "accept", ""); err != nil {
		t.Fatalf("accept: %v", err)
	}
	r, _ = f.st.GetProjectRequest(r.ID)
	if r.Status != store.ReqDone || !f.hasMessage(f.lead.ID, "Backend finished "+r.Ref()+": Done without report_done") {
		t.Fatalf("livrare la accept: %+v", r)
	}
}

func TestRequestWorkStagedTarget(t *testing.T) {
	f := setup(t)
	bp, broot := linked(t, f)
	if _, err := f.st.SaveStages(bp.ID, []store.Stage{{Name: "Build", Kind: "work", AgentIDs: []int64{broot.ID}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.RequestProjectWork(f.leadCaller(), "Backend", "Add /export", ""); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListPendingWork(bp.ID)
	if err := f.tm.ApproveProjectRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	tasks, _ := f.st.ListTasks(bp.ID)
	if len(tasks) != 1 || tasks[0].StageID == nil || tasks[0].RequestID == nil {
		t.Fatalf("task in prima etapa: %+v", tasks)
	}
}

func TestDismissProjectRequest(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	f.tm.RequestProjectWork(f.leadCaller(), "Backend", "Add /export", "")
	reqs, _ := f.st.ListPendingWork(bp.ID)
	if err := f.tm.DismissProjectRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(f.lead.ID, "The user dismissed your request "+reqs[0].Ref()+" to Backend.") {
		t.Fatal("nota la lider")
	}
	if err := f.tm.DismissProjectRequest(reqs[0].ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a doua oara: %v", err)
	}
}

func TestApproveAfterUnlink(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	f.tm.RequestProjectWork(f.leadCaller(), "Backend", "Add /export", "")
	reqs, _ := f.st.ListPendingWork(bp.ID)
	// the link deleted directly from the store (without the life cycle): the approval must be refused
	if err := f.st.UnlinkProjects(f.p.ID, bp.ID); err != nil {
		t.Fatal(err)
	}
	var pre ProjectRequestError
	if err := f.tm.ApproveProjectRequest(reqs[0].ID); !errors.As(err, &pre) {
		t.Fatalf("%v", err)
	}
}

func TestUnlinkClosesOpenRequests(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "Which format?")
	f.tm.RequestProjectWork(f.leadCaller(), "Backend", "Add /export", "")
	if err := f.tm.UnlinkProjects(bp.ID, f.p.ID); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.st.AreLinked(f.p.ID, bp.ID); ok {
		t.Fatal("legatura trebuia stearsa")
	}
	if !f.hasMessage(f.rook.ID, "to Backend was closed: the projects are no longer linked.") ||
		!f.hasMessage(f.lead.ID, "to Backend was closed: the projects are no longer linked.") {
		t.Fatal("notele")
	}
	if n, _ := f.st.CountPendingWork(bp.ID); n != 0 {
		t.Fatal("cererea neaprobata trebuia respinsa")
	}
	if err := f.tm.UnlinkProjects(bp.ID, f.p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a doua oara: %v", err)
	}
}

func TestBeforeDeleteProjectNotifies(t *testing.T) {
	f := setup(t)
	bp, _ := linked(t, f)
	f.tm.AskProject(f.workerCaller(f.rook, 0), "Backend", "Which format?")
	if err := f.tm.BeforeDeleteProject(bp.ID); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(f.rook.ID, "to Backend was closed: the project was deleted.") {
		t.Fatal("nota")
	}
}
```

Before Step 2 check the real names and adapt ONLY the calls (not the assertions): the user's accept action from the board (look in `internal/team` for the function called by `POST /api/tasks/{id}/decide`; the test calls it `UserDecide(taskID, "accept", "")`), `store.SaveStages` / the `store.Stage` fields, `f.tm.AskUser` and `f.tm.DismissQuestion`.

- [ ] **Step 2:** `go test ./internal/team/ -run 'RequestWork|RootReport|UserAccept|Dismiss|Unlink|BeforeDelete|ApproveAfter'` -> FAIL.

- [ ] **Step 3: `taskOrigin` in `stages.go`.** Replace the parameter `recurring *store.RecurringTask` of `userCreateTask` with `origin taskOrigin`:

```go
// taskOrigin: where a task created on the user's path comes from.
// Empty = from the board; recurring = a recurring task; request = a work request
// from a linked project (from = the source project, by = the agent that asked).
type taskOrigin struct {
	recurring *store.RecurringTask
	request   *store.ProjectRequest
	from, by  string
}
```

In the body: `created := "Created by you"` and `actor := actorUser`; the recurring block becomes `if origin.recurring != nil { task.RecurringID, task.AutoAccept = &origin.recurring.ID, origin.recurring.AutoAccept; created = ... origin.recurring.Title }`; add:

```go
	if origin.request != nil {
		task.RequestID = &origin.request.ID
		created = fmt.Sprintf("Requested by %s (%s)", origin.from, origin.by)
		actor = origin.from
	}
```

and `t.taskMsg(task, "created", actorUser, to, created, ...)` uses `actor`. `UserCreateTask` calls `t.userCreateTask(projectID, title, description, agentID, taskOrigin{})`; in `recurring.go` the two calls become `taskOrigin{recurring: &r}`.

- [ ] **Step 4: `links.go`** (replaces the stub and adds):

```go
// RequestProjectWork is the tool request_project_work: direct in a run started
// from the user's chat, otherwise a request in "Needs you" at the target project.
func (t *Team) RequestProjectWork(c mcp.Caller, project, title, description string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	lead, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", errors.New("your agent no longer exists")
	}
	if !canAddAgents(lead, agents) {
		return "", errors.New("only a lead or an agent that reports to the user can request work from another project")
	}
	title, description = strings.TrimSpace(title), strings.TrimSpace(description)
	switch {
	case title == "":
		return "", errors.New("title is required")
	case utf8.RuneCountInString(title) > 200:
		return "", errors.New("title: at most 200 characters")
	case utf8.RuneCountInString(description) > 10000:
		return "", errors.New("description: at most 10000 characters")
	}
	target, err := t.linkedTarget(c.ProjectID, project)
	if err != nil {
		return "", err
	}
	if _, ok, err := t.rootOf(target.ID); err != nil {
		return "", err
	} else if !ok {
		return "", fmt.Errorf("%q has no root agent to receive it", target.Name)
	}
	leadID := lead.ID
	r := store.ProjectRequest{Kind: store.RequestWork, FromProject: c.ProjectID, FromAgent: &leadID,
		ToProject: target.ID, Title: title, Text: description, Status: store.ReqPending}
	if c.TaskID != 0 {
		id := c.TaskID
		r.FromTask = &id
	}
	if err := t.st.AddProjectRequest(&r); err != nil {
		return "", err
	}
	// only a request written by the user in the chat goes direct (Full autonomy does not)
	if _, fromChat := t.requestOf(c.AgentID, c.RunID); fromChat {
		task, err := t.startRequestedWork(&r)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s got your request as %s (task %s). You will get its report as a message.", target.Name, r.Ref(), task.Ref()), nil
	}
	t.emitRequest(r)
	return fmt.Sprintf("Request %s sent to %s; the user approves it first. You will get a message either way.", r.Ref(), target.Name), nil
}

// startRequestedWork creates the request's task in the target project (for the root,
// or in the first stage) and marks the request approved. It is called with t.work held.
func (t *Team) startRequestedWork(r *store.ProjectRequest) (store.Task, error) {
	root, ok, err := t.rootOf(r.ToProject)
	if err != nil {
		return store.Task{}, err
	}
	if !ok {
		return store.Task{}, ProjectRequestError(fmt.Sprintf("%s has no root agent to receive it", t.projectName(r.ToProject)))
	}
	stages, err := t.st.ListStages(r.ToProject)
	if err != nil {
		return store.Task{}, err
	}
	agentID := root.ID
	if len(stages) > 0 {
		agentID = 0 // it enters the first stage, like a task from the board
	}
	from, by := t.projectName(r.FromProject), t.agentNameOf(r.FromAgent)
	desc := strings.TrimSpace(r.Text + fmt.Sprintf("\n\nRequested by %s (%s) as %s.", from, by, r.Ref()))
	task, err := t.userCreateTask(r.ToProject, r.Title, desc, agentID, taskOrigin{request: r, from: from, by: by})
	if err != nil {
		return store.Task{}, err
	}
	if err := t.st.TransitionProjectRequest(r.ID, store.ReqPending, store.ReqApproved, "", &task.ID); err != nil {
		return store.Task{}, err
	}
	r.Status, r.ToTask = store.ReqApproved, &task.ID
	t.emitRequest(*r)
	return task, nil
}

// ApproveProjectRequest: the user approves a work request from "Needs you".
func (t *Team) ApproveProjectRequest(id int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetProjectRequest(id)
	if err != nil {
		return err
	}
	if r.Kind != store.RequestWork || r.Status != store.ReqPending {
		return store.ErrConflict
	}
	linked, err := t.st.AreLinked(r.FromProject, r.ToProject)
	if err != nil {
		return err
	}
	if !linked {
		return ProjectRequestError("the projects are no longer linked")
	}
	task, err := t.startRequestedWork(&r)
	if err != nil {
		return err
	}
	if r.FromAgent != nil {
		t.note(r.FromProject, *r.FromAgent, fmt.Sprintf("%s accepted %s (task %s there).", t.projectName(r.ToProject), r.Ref(), task.Ref()), false)
		t.Kick(r.FromProject)
	}
	return nil
}

// DismissProjectRequest: the user rejects a work request.
func (t *Team) DismissProjectRequest(id int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetProjectRequest(id)
	if err != nil {
		return err
	}
	if r.Kind != store.RequestWork {
		return store.ErrConflict
	}
	if err := t.st.TransitionProjectRequest(r.ID, store.ReqPending, store.ReqDismissed, "", nil); err != nil {
		return err
	}
	r.Status = store.ReqDismissed
	if r.FromAgent != nil {
		t.note(r.FromProject, *r.FromAgent, fmt.Sprintf("The user dismissed your request %s to %s.", r.Ref(), t.projectName(r.ToProject)), false)
		t.Kick(r.FromProject)
	}
	t.emitRequest(r)
	return nil
}

// deliverRequest: a task requested by a linked project has reached Done; the report
// goes back to the one who asked. It is called from afterDone, with t.work held.
func (t *Team) deliverRequest(task store.Task) error {
	r, err := t.st.GetProjectRequest(*task.RequestID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Status != store.ReqApproved {
		return nil
	}
	report := orDefault(strings.TrimSpace(task.Result), "(no report)")
	if err := t.st.TransitionProjectRequest(r.ID, store.ReqApproved, store.ReqDone, report, nil); err != nil {
		return err
	}
	r.Status, r.Answer = store.ReqDone, report
	if r.FromAgent != nil {
		text := fmt.Sprintf("%s finished %s: %s", t.projectName(task.ProjectID), r.Ref(), report)
		if r.FromTask != nil {
			if ft, err := t.st.GetTask(*r.FromTask); err == nil {
				text += fmt.Sprintf(" (your task %s)", ft.Ref())
			}
		}
		t.note(r.FromProject, *r.FromAgent, clip(text), false)
		t.Kick(r.FromProject)
	}
	t.emitRequest(r)
	return nil
}

// finishRequestedTask: the root delivers with report_done a task requested by a
// linked project. It has no lead, so the task goes straight to Done. With t.work held.
func (t *Team) finishRequestedTask(task *store.Task, root store.Agent, summary string) (string, error) {
	subs, err := t.st.Subtasks(task.ID)
	if err != nil {
		return "", err
	}
	var open []string
	for _, s := range subs {
		if s.Status != store.StatusDone {
			open = append(open, s.Ref())
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("%s still has open subtasks: %s. Report after they are done.", task.Ref(), strings.Join(open, ", "))
	}
	r, err := t.st.GetProjectRequest(*task.RequestID)
	if err != nil {
		return "", err
	}
	from := t.projectName(r.FromProject)
	task.Result = summary
	markDone(task)
	if err := t.st.SaveTask(task); err != nil {
		return "", err
	}
	t.taskMsg(*task, "reported", root.Name, from, root.Name+" reported it done", summary)
	t.note(task.ProjectID, root.ID, "Reported "+task.Ref()+" to "+from, true)
	t.emit(task.ProjectID, "task", *task)
	if err := t.afterDone(*task); err != nil {
		log.Printf("after report %s: %v", task.Ref(), err)
	}
	t.Kick(task.ProjectID)
	return fmt.Sprintf("%s is Done; the report went back to %s.", task.Ref(), from), nil
}

// UnlinkProjects deletes the link; the open questions are closed, the unapproved
// requests are rejected, and those who asked are told. The approved requests continue.
func (t *Team) UnlinkProjects(a, b int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	reqs, err := t.st.OpenRequestsBetween(a, b)
	if err != nil {
		return err
	}
	if err := t.st.UnlinkProjects(a, b); err != nil {
		return err
	}
	for _, r := range reqs {
		t.closeOpenRequest(r, "the projects are no longer linked")
	}
	return nil
}

// BeforeDeleteProject tells those who were waiting for something from the project (questions,
// unapproved or in-progress requests); it is called before the project is deleted.
func (t *Team) BeforeDeleteProject(id int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	reqs, err := t.st.OpenRequestsTo(id)
	if err != nil {
		return err
	}
	for _, r := range reqs {
		t.closeOpenRequest(r, "the project was deleted")
	}
	return nil
}

// closeOpenRequest closes a request that was still waiting (open/approved -> closed,
// pending -> dismissed) and tells the one who asked why. With t.work held.
func (t *Team) closeOpenRequest(r store.ProjectRequest, why string) {
	to := store.ReqClosed
	if r.Status == store.ReqPending {
		to = store.ReqDismissed
	}
	if err := t.st.TransitionProjectRequest(r.ID, r.Status, to, "", nil); err != nil {
		log.Printf("close %s: %v", r.Ref(), err)
		return
	}
	r.Status = to
	if r.FromAgent != nil {
		t.note(r.FromProject, *r.FromAgent, fmt.Sprintf("%s to %s was closed: %s.", r.Ref(), t.projectName(r.ToProject), why), false)
		t.Kick(r.FromProject)
	}
	t.emitRequest(r)
}
```

(add `"log"` to the imports.)

- [ ] **Step 5: `tools.go`.**
  - In `afterDone`, the first lines (before `if task.ParentTaskID == nil`):
    ```go
    	// a task requested by a linked project sends its report back, whatever path it takes to Done
    	if task.RequestID != nil {
    		if err := t.deliverRequest(task); err != nil {
    			log.Printf("deliver %s: %v", task.Ref(), err)
    		}
    	}
    ```
  - In `ReportDone`, right before `if worker.ParentID == nil {` (the one after the stages block):
    ```go
    	// the root delivers the work requested by a linked project: it has no lead, the task goes straight to Done
    	if worker.ParentID == nil && task.RequestID != nil {
    		return t.finishRequestedTask(&task, worker, summary)
    	}
    ```
  - Check all the paths that put a task in Done without `afterDone` (look for `StatusDone` in `internal/team`, e.g. `stages.go` ~312): if any does not reach `afterDone`, report it as DONE_WITH_CONCERNS (do not change the stages' behavior in this task).

- [ ] **Step 6:** `go test ./internal/team/` and `go test -race ./internal/team/` -> PASS (including the recurring ones and the existing create task tests).
- [ ] **Step 7:** `gofmt -l internal/team` empty; commit: `team: work requests between projects, delivery and the life cycle`

---

### Task 5: Prompt: the paragraphs for linked projects

**Files:**
- Modify: `internal/prompt/prompt.go` (`Links.Linked`, `System`)
- Modify: `internal/prompt/prompt_test.go`
- Modify: `internal/team/run.go` (`Linked` from `hasLinks`)

**Interfaces:**
- Consumes: Task 2 (`hasLinks` in `run.go`).
- Produces: `Links.Linked bool`.

- [ ] **Step 1: The test** (in the style of `TestSystemAddAgents`, with `ptrID`):

```go
func TestSystemLinked(t *testing.T) {
	p := store.Project{Name: "P", Goal: "G"}
	lead := store.Agent{ID: 1, Name: "Lead"}
	worker := store.Agent{ID: 2, Name: "Rook", ParentID: ptrID(1)}
	team := []store.Agent{lead, worker}
	ll := LinksFor(lead, team)
	if s := System(p, lead, ll); strings.Contains(s, "list_linked_projects") {
		t.Fatal("fara legaturi nu apare nimic")
	}
	ll.Linked = true
	s := System(p, lead, ll)
	for _, want := range []string{"mcp__team__list_linked_projects", "mcp__team__ask_project", "mcp__team__request_project_work", "mcp__team__reply_to_project"} {
		if !strings.Contains(s, want) {
			t.Fatalf("radacina/liderul trebuie sa afle de %s:\n%s", want, s)
		}
	}
	wl := LinksFor(worker, team)
	wl.Linked = true
	s = System(p, worker, wl)
	if !strings.Contains(s, "mcp__team__ask_project") || strings.Contains(s, "request_project_work") || strings.Contains(s, "reply_to_project") {
		t.Fatalf("workerul doar intreaba:\n%s", s)
	}
}
```

- [ ] **Step 2:** `go test ./internal/prompt/` -> FAIL.
- [ ] **Step 3: The implementation.** In `Links`, after `CanAddAgents`: `Linked bool // the project has links with other projects (set in team/run.go)`. Next to `howAddAgents`:

```go
const howLinked = `This project is linked with other projects. Use mcp__team__list_linked_projects to see them. ` +
	`To ask one of them something, use mcp__team__ask_project; the answer arrives later as a message. ` +
	`Only ask what your own team cannot answer.`

const howLinkedLead = `To have a linked project do work for you, use mcp__team__request_project_work.`

const howLinkedRoot = `Questions from linked projects arrive as messages with a reference like Q-7: answer each with ` +
	`mcp__team__reply_to_project. Work requested by a linked project arrives as a task: when it is done, call ` +
	`mcp__team__report_done on it.`
```

In `System`, after the block `if l.CanAddAgents { how = append(how, howAddAgents) }`:

```go
	if l.Linked {
		how = append(how, howLinked)
		if l.CanAddAgents {
			how = append(how, howLinkedLead)
		}
		if isRoot {
			how = append(how, howLinkedRoot)
		}
	}
```

(`isRoot` is the variable already computed in `System`; check the exact name.) In `team/run.go` replace `system := prompt.System(p, a, prompt.LinksFor(a, agents))` with:

```go
	pl := prompt.LinksFor(a, agents)
	pl.Linked = hasLinks // hasLinks is computed above from linkedProjects
	system := prompt.System(p, a, pl)
```

- [ ] **Step 4:** `go test ./internal/prompt/ ./internal/team/` -> PASS; `go vet ./...`.
- [ ] **Step 5:** commit: `prompt: agents learn about linked projects`

---

### Task 6: Web: links, requests, new fields

**Files:**
- Create: `internal/web/api_links.go`
- Create: `internal/web/links_test.go`
- Modify: `internal/web/server.go` (routes, `fail`)
- Modify: `internal/web/api_projects.go` (card, detail, `taskView`, `deleteProject`)

**Interfaces:**
- Consumes: Task 1 (store), Task 4 (`team.UnlinkProjects`, `ApproveProjectRequest`, `DismissProjectRequest`, `BeforeDeleteProject`, `ProjectRequestError`).
- Produces:
  - `GET /api/projects/{id}/links` -> `[{projectId, name}]`
  - `POST /api/projects/{id}/links` `{projectId}` -> 201 `{projectId, name}`; 400 same project; 404 nonexistent; 409 already linked
  - `DELETE /api/projects/{id}/links/{other}` -> 204; 404 without a link
  - `POST /api/project-requests/{id}/approve` / `dismiss` -> 204; 404; 409
  - detail: `links`, `workRequests: [{id, ref, fromProject, fromAgent, title, text, createdAt}]`; card: `workRequests` (count); tasks: `requestId`, `fromProject`

- [ ] **Step 1: The tests** (`links_test.go`, with `setup`, `e.do`, `e.createProject`, `e.root`, `itoa` from `server_test.go`):

```go
package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"foreman/internal/mcp"
)

func TestProjectLinksAPI(t *testing.T) {
	e := setup(t)
	a := e.createProject(t, t.TempDir())
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Backend", "goal": "API", "workdir": t.TempDir()})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	var b struct{ ID int64 }
	json.Unmarshal(raw, &b)

	if code, _ := e.do(t, "POST", "/api/projects/"+itoa(a.ID)+"/links", map[string]any{"projectId": a.ID}); code != http.StatusBadRequest {
		t.Fatalf("acelasi proiect: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/projects/"+itoa(a.ID)+"/links", map[string]any{"projectId": 9999}); code != http.StatusNotFound {
		t.Fatalf("inexistent: %d", code)
	}
	code, raw = e.do(t, "POST", "/api/projects/"+itoa(a.ID)+"/links", map[string]any{"projectId": b.ID})
	if code != http.StatusCreated || !strings.Contains(string(raw), `"name":"Backend"`) {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/projects/"+itoa(b.ID)+"/links", map[string]any{"projectId": a.ID}); code != http.StatusConflict {
		t.Fatalf("dublura: %d", code)
	}
	_, raw = e.do(t, "GET", "/api/projects/"+itoa(b.ID)+"/links", nil)
	if !strings.Contains(string(raw), `"projectId":`+itoa(a.ID)) {
		t.Fatalf("din celalalt capat: %s", raw)
	}
	_, raw = e.do(t, "GET", "/api/projects/"+itoa(a.ID), nil)
	if !strings.Contains(string(raw), `"links":[{"projectId":`+itoa(b.ID)) {
		t.Fatalf("detaliu: %s", raw)
	}
	if code, _ := e.do(t, "DELETE", "/api/projects/"+itoa(a.ID)+"/links/"+itoa(b.ID), nil); code != http.StatusNoContent {
		t.Fatalf("stergere: %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/api/projects/"+itoa(a.ID)+"/links/"+itoa(b.ID), nil); code != http.StatusNotFound {
		t.Fatalf("a doua stergere: %d", code)
	}
}

func TestWorkRequestsAPI(t *testing.T) {
	e := setup(t)
	a := e.createProject(t, t.TempDir())
	_, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Backend", "goal": "API", "workdir": t.TempDir()})
	var b struct{ ID int64 }
	json.Unmarshal(raw, &b)
	e.do(t, "POST", "/api/projects/"+itoa(a.ID)+"/links", map[string]any{"projectId": b.ID})
	lead := e.root(t, a.ID)
	c := mcp.Caller{ProjectID: a.ID, AgentID: lead.ID, IsRoot: true, CanAddAgents: true, HasLinks: true}
	if _, err := e.tm.RequestProjectWork(c, "Backend", "Add /export", "CSV"); err != nil {
		t.Fatal(err)
	}
	var d struct {
		WorkRequests []struct {
			ID          int64  `json:"id"`
			Ref         string `json:"ref"`
			FromProject string `json:"fromProject"`
			FromAgent   string `json:"fromAgent"`
			Title       string `json:"title"`
		} `json:"workRequests"`
	}
	_, raw = e.do(t, "GET", "/api/projects/"+itoa(b.ID), nil)
	json.Unmarshal(raw, &d)
	if len(d.WorkRequests) != 1 || d.WorkRequests[0].FromProject != "ApiUnit" || d.WorkRequests[0].FromAgent != lead.Name ||
		d.WorkRequests[0].Title != "Add /export" || !strings.HasPrefix(d.WorkRequests[0].Ref, "W-") {
		t.Fatalf("%s", raw)
	}
	_, raw = e.do(t, "GET", "/api/projects", nil)
	if !strings.Contains(string(raw), `"workRequests":1`) {
		t.Fatalf("cardul: %s", raw)
	}
	id := itoa(d.WorkRequests[0].ID)
	if code, raw := e.do(t, "POST", "/api/project-requests/"+id+"/approve", nil); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/project-requests/"+id+"/approve", nil); code != http.StatusConflict {
		t.Fatalf("a doua: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/project-requests/9999/dismiss", nil); code != http.StatusNotFound {
		t.Fatalf("inexistenta: %d", code)
	}
	_, raw = e.do(t, "GET", "/api/projects/"+itoa(b.ID), nil)
	if !strings.Contains(string(raw), `"fromProject":"ApiUnit"`) || !strings.Contains(string(raw), `"requestId":`) {
		t.Fatalf("task-ul cu fromProject: %s", raw)
	}
}

func TestApproveAfterUnlinkAPI(t *testing.T) {
	e := setup(t)
	a := e.createProject(t, t.TempDir())
	_, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Backend", "goal": "API", "workdir": t.TempDir()})
	var b struct{ ID int64 }
	json.Unmarshal(raw, &b)
	e.do(t, "POST", "/api/projects/"+itoa(a.ID)+"/links", map[string]any{"projectId": b.ID})
	lead := e.root(t, a.ID)
	e.tm.RequestProjectWork(mcp.Caller{ProjectID: a.ID, AgentID: lead.ID, IsRoot: true, CanAddAgents: true, HasLinks: true}, "Backend", "x", "")
	reqs, _ := e.st.ListPendingWork(b.ID)
	e.st.UnlinkProjects(a.ID, b.ID)
	code, raw := e.do(t, "POST", "/api/project-requests/"+itoa(reqs[0].ID)+"/approve", nil)
	if code != http.StatusConflict || !strings.Contains(string(raw), "no longer linked") {
		t.Fatalf("%d %s", code, raw)
	}
}
```

The name of the project created by `e.createProject` is "ApiUnit" (see the helper). Check the shape of the `POST /api/projects` response (the field `id`).

- [ ] **Step 2:** `go test ./internal/web/ -run 'Links|WorkRequests|ApproveAfterUnlink'` -> FAIL.

- [ ] **Step 3: `api_links.go`:**

```go
package web

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"foreman/internal/store"
)

// linkView is a linked project, as the UI sees it.
type linkView struct {
	ProjectID int64  `json:"projectId"`
	Name      string `json:"name"`
}

// workRequestView is a work request waiting for approval, at the target project.
type workRequestView struct {
	ID          int64     `json:"id"`
	Ref         string    `json:"ref"`
	FromProject string    `json:"fromProject"`
	FromAgent   string    `json:"fromAgent"`
	Title       string    `json:"title"`
	Text        string    `json:"text"`
	CreatedAt   time.Time `json:"createdAt"`
}

// linkViews returns the project's links (the list is always non-nil).
func (s *Server) linkViews(projectID int64) ([]linkView, error) {
	links, err := s.st.LinkedProjects(projectID)
	if err != nil {
		return nil, err
	}
	out := make([]linkView, 0, len(links))
	for _, l := range links {
		out = append(out, linkView{ProjectID: l.ID, Name: l.Name})
	}
	return out, nil
}

// workRequestViews returns the pending work requests to the project (always non-nil).
func (s *Server) workRequestViews(projectID int64) ([]workRequestView, error) {
	reqs, err := s.st.ListPendingWork(projectID)
	if err != nil {
		return nil, err
	}
	out := make([]workRequestView, 0, len(reqs))
	for _, r := range reqs {
		v := workRequestView{ID: r.ID, Ref: r.Ref(), Title: r.Title, Text: r.Text, CreatedAt: r.CreatedAt,
			FromProject: "a deleted project", FromAgent: "a deleted agent"}
		if p, err := s.st.GetProject(r.FromProject); err == nil {
			v.FromProject = p.Name
		}
		if r.FromAgent != nil {
			if a, err := s.st.GetAgent(*r.FromAgent); err == nil {
				v.FromAgent = a.Name
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(id); err != nil {
		fail(w, err)
		return
	}
	views, err := s.linkViews(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		ProjectID int64 `json:"projectId"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.ProjectID == id {
		writeErr(w, http.StatusBadRequest, store.ErrSameProject.Error())
		return
	}
	if _, err := s.st.GetProject(id); err != nil {
		fail(w, err)
		return
	}
	other, err := s.st.GetProject(in.ProjectID)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.st.LinkProjects(id, other.ID); errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "the projects are already linked")
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(id, "project", map[string]int64{"id": id})
	s.hub.Publish(other.ID, "project", map[string]int64{"id": other.ID})
	writeJSON(w, http.StatusCreated, linkView{ProjectID: other.ID, Name: other.Name})
}

func (s *Server) deleteLink(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	other, err := strconv.ParseInt(r.PathValue("other"), 10, 64)
	if err != nil {
		fail(w, badRequest("invalid id"))
		return
	}
	if err := s.team.UnlinkProjects(id, other); err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(id, "project", map[string]int64{"id": id})
	s.hub.Publish(other, "project", map[string]int64{"id": other})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) approveProjectRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.ApproveProjectRequest(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dismissProjectRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.DismissProjectRequest(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

- [ ] **Step 4: The links.**
  - `server.go`, next to the project routes:
    ```go
    	mux.HandleFunc("GET /api/projects/{id}/links", s.listLinks)
    	mux.HandleFunc("POST /api/projects/{id}/links", s.createLink)
    	mux.HandleFunc("DELETE /api/projects/{id}/links/{other}", s.deleteLink)
    	mux.HandleFunc("POST /api/project-requests/{id}/approve", s.approveProjectRequest)
    	mux.HandleFunc("POST /api/project-requests/{id}/dismiss", s.dismissProjectRequest)
    ```
  - `fail`: `var pre team.ProjectRequestError`; a new case before `errors.Is(err, store.ErrNotFound)`: `case errors.As(err, &pre): writeErr(w, http.StatusConflict, pre.Error())`; and `case errors.Is(err, store.ErrSameProject): writeErr(w, http.StatusBadRequest, err.Error())`.
  - `api_projects.go`:
    - `projectCard`, after `AgentRequests`: `// WorkRequests: work requests from linked projects, waiting for approval` + `WorkRequests int \`json:"workRequests"\``; in `card`: `if c.WorkRequests, err = s.st.CountPendingWork(p.ID); err != nil { return projectCard{}, nil, nil, nil, err }`.
    - `projectDetail`, after `AgentRequests`: `Links []linkView \`json:"links"\`` and `WorkRequests []workRequestView \`json:"workRequests"\`` (with comments; the field in the detail is less deep than the count in the card, so it hides it in JSON, as for `agentRequests`). In `getProject` it computes them with `s.linkViews(p.ID)` / `s.workRequestViews(p.ID)` (with `fail` on error) and puts them in the literal.
    - `taskView`: `FromProject string \`json:"fromProject"\` // the project that requested the task ("" = nobody)`. In `getProject`, when building `views`: for tasks with `RequestID`, read the request (`s.st.GetProjectRequest`) and the source project's name, with a `map[int64]string` as a per-project cache; read errors leave the field empty.
    - `deleteProject`: before `s.st.DeleteProject(id)`: `if err := s.team.BeforeDeleteProject(id); err != nil { fail(w, err); return }`.

- [ ] **Step 5:** `go test ./internal/web/` -> PASS; `go vet ./...`.
- [ ] **Step 6:** commit: `web: API for linked projects and their requests`

---

### Task 7: UI: "Linked projects", the requests in "Needs you", "From" on the board; final verification

**Files:**
- Create: `internal/web/static/js/project-requests.js`
- Modify: `internal/web/static/js/projects.js` (the section in the Project instructions page; the count on the card)
- Modify: `internal/web/static/js/workspace.js` ("Needs you", the label on the card)
- Modify: `internal/web/static/css/app.css`
- Modify: `CLAUDE.md` (`agentdash/CLAUDE.md`, the Status section)

**Interfaces:**
- Consumes: Task 6 (JSON and routes).

- [ ] **Step 1: `project-requests.js`** (in the style of `agent-requests.js`):

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

// workRequestBox: a linked project asks for work ("Frontend (Lead) asks for work: Add /export"),
// with the description collapsed and Approve / Dismiss. onDone is called after a successful action;
// on error (e.g. the link was deleted) a toast appears and the card stays.
export function workRequestBox(r, { onDone }) {
  const buttons = [];
  const act = (label, cls, path) => {
    const b = el("button", { type: "button", class: cls, onclick: async () => {
      for (const x of buttons) x.disabled = true;
      try { await api(path, { method: "POST" }); await onDone?.(); }
      catch (err) { toast(err.message); for (const x of buttons) x.disabled = false; }
    } }, label);
    buttons.push(b);
    return b;
  };
  return el("div", { class: "question work-request" },
    el("div", { class: "question-head" },
      el("strong", {}, `${r.fromProject} (${r.fromAgent}) asks for work: ${r.title}`),
      ` · ${r.ref}`),
    r.text ? el("details", { class: "agent-request-more" },
      el("summary", {}, "Show description"),
      el("p", { class: "question-text" }, r.text)) : null,
    el("div", { class: "actions" },
      act("Approve", "btn small primary", `/api/project-requests/${r.id}/approve`),
      act("Dismiss", "btn small", `/api/project-requests/${r.id}/dismiss`)));
}
```

- [ ] **Step 2: `workspace.js`.**
  - Import `workRequestBox` from `./project-requests.js`.
  - Next to `agentReqList`: `const workReqList = el("div", { class: "needs-work-requests" });`, added to `needsBox` after `agentReqList`; next to `agentReqKey`: `let workReqKey = null; // the ids of the work requests drawn last time`.
  - In `renderNeeds`: `const workReqs = state.project.workRequests || [];`, added to `total`, and at the end:
    ```js
        const wKey = workReqs.map((r) => r.id).join(",");
        if (wKey !== workReqKey) {
          workReqKey = wKey;
          workReqList.replaceChildren(...workReqs.map((r) => workRequestBox(r, { onDone: reload })));
        }
    ```
  - In `taskCard`, next to the `task-recurring` span (`t.recurringId ? el("span", { class: "task-recurring", ...`): `t.fromProject ? el("span", { class: "task-from", title: \`Requested by ${t.fromProject}\` }, \`From ${t.fromProject}\`) : null`.
- [ ] **Step 3: `projects.js`.**
  - The project card (`const asks = ...`): add `+ (p.workRequests || 0)` and update the comment.
  - In `projectFormView`, only for `id` (a saved project), a new section after the "Folders" section: `id && linksSection(id, p.links || [])`. The function (in the same file, under `projectFormView`):

```js
// linksSection: the linked projects (their agents can ask each other questions and request work).
// The links are saved immediately, not together with the form.
function linksSection(projectId, initial) {
  let links = initial;
  const list = el("div", { class: "link-rows" });
  const select = el("select", {});
  const addBtn = el("button", { type: "button", class: "btn small", onclick: add }, "Link");

  async function refresh() {
    let all = [];
    try { all = await api("/api/projects"); } catch (err) { toast(err.message); }
    const linked = new Set(links.map((l) => l.projectId));
    const free = all.filter((p) => p.id !== projectId && !linked.has(p.id));
    select.replaceChildren(el("option", { value: "" }, free.length ? "Link a project..." : "No other projects"),
      ...free.map((p) => el("option", { value: p.id }, p.name)));
    select.disabled = addBtn.disabled = !free.length;
    list.replaceChildren(...(links.length ? links.map(row) : [el("p", { class: "hint" }, "No linked projects.")]));
  }

  function row(l) {
    return el("div", { class: "link-row" },
      el("a", { href: `#/p/${l.projectId}` }, l.name),
      el("button", { type: "button", class: "btn small danger", onclick: () => remove(l) }, "Remove"));
  }

  async function add() {
    if (!select.value) return;
    try {
      const l = await api(`/api/projects/${projectId}/links`, { method: "POST", body: { projectId: Number(select.value) } });
      links = [...links, l];
      await refresh();
    } catch (err) { toast(err.message); }
  }

  async function remove(l) {
    if (!confirm(`Unlink ${l.name}? Open questions and unapproved requests between the two projects are closed.`)) return;
    try {
      await api(`/api/projects/${projectId}/links/${l.projectId}`, { method: "DELETE" });
      links = links.filter((x) => x.projectId !== l.projectId);
      await refresh();
    } catch (err) { toast(err.message); }
  }

  refresh();
  return el("section", { class: "section" },
    el("h2", {}, "Linked projects"),
    el("p", { class: "hint" }, "Agents of linked projects can ask each other questions; leads can request work, which you approve in Needs you."),
    list,
    el("div", { class: "row" }, select, addBtn));
}
```

  Check the imports in `projects.js` (`api`, `el`, `toast`).
- [ ] **Step 4: `app.css`** (at the end, comment `/* linked projects */`): `.needs-work-requests` in the list with `display: contents` (the line with `.needs-questions, .needs-stuck, .needs-access, .needs-agent-requests`); `.task-from { color: var(--muted); font-size: 12px; margin-right: 6px; }`; `.link-rows { display: grid; gap: 6px; margin-bottom: 10px; }`; `.link-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; border: 1px solid var(--line); border-radius: 9px; padding: 8px 12px; background: var(--card-2); min-width: 0; }`. Use the existing color variables (check the names in `app.css`).
- [ ] **Step 5: JS check:** copy `project-requests.js`, `workspace.js`, `projects.js` as `.mjs` into a temporary folder and run `node --check` on each.
- [ ] **Step 6: Check in the browser** (the real app runs on 7777 with `~/.foreman`: do not stop it, do not write there, do not use 7777). Build the binary in a temporary folder (`go build -o <tmp>/foreman ./cmd/foreman`), copy `~/.foreman/foreman.db` into a separate HOME (`<tmp>/home/.foreman/`), start with `HOME=<tmp>/home ./foreman start --no-open` on port 7790 (see the port flag in `cmd/foreman`). On the copy: link two projects from the UI, insert with `sqlite3` a `pending` request (`kind='work'`) to one and a task with `request_id`. Screenshots with headless Chrome through CDP (`--headless=new --remote-debugging-port=9333 --user-data-dir=<new>`, a Node 22 script with the global WebSocket; `--screenshot` with `--virtual-time-budget` hangs because of SSE), at 1440x900 and 1000x700: the "Linked projects" section, the card in "Needs you" (and "Show description" open), the "From ..." label on the board. Press Approve through CDP and check that the task appears on the target project's board and the card disappears. Stop the test server and Chrome by PID.
- [ ] **Step 7: `CLAUDE.md`**, the Status section, after the "lead adds agents" paragraph:

```
Done (linked projects, spec in docs/superpowers/specs/2026-10-06-foreman-project-links-design.md): the user links
projects (undirected); agents ask questions to the linked project's root (ask_project / reply_to_project, max 3 open,
anti-loop) and leads request work (request_project_work: a task for the target root, approved in "Needs you" at the target,
direct only at the user's request from the chat); the report goes back at Done (afterDone).
```

- [ ] **Step 8: The full verification:** `go vet ./...`, `go build -race -o <tmp> ./cmd/foreman`, `go test ./...`, the two cross-compiles with `-o <tmp>`; `git status` shows only `foreman.prev` untracked.
- [ ] **Step 9:** commit: `ui: linked projects, work requests in Needs you, "From" on the board`
