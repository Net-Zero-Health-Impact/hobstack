# Foreman: teams as a graph (hierarchy + review) and canvas editor — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:**
- A project's team becomes a forest of trees (`parent_id`) plus review links (`reviewer_id`), instead of the "one lead + workers" model.
- Several leads (coordinator, sub-leads, independent leads), subtasks, a review stage before the lead's decision.
- A canvas editor in SVG, without libraries, in which the user moves the nodes and drags the links.

**Architecture:**
- `store` keeps the links and positions in new columns (migration 003), checks the invariants (same project, no self-links, no cycles) and offers pure functions for the graph (`RolesOf`, `Children`, `IsAncestor`).
- The roles (lead, root, reviewer) are not stored: they are computed from the links at each read.
- `prompt` composes "How you work" from roles and puts in the turn the direct team, whom you review and the open tasks.
- `mcp` gives each run the union of the tools for its roles; `team` revalidates from the DB at each call.
- `team` generalizes the scheduler: any agent with a task in Queued gets a run on the task, otherwise a notifications run; `max_parallel` applies only to agents with a boss.
- `web` exposes the new fields, the derived roles and a cheap endpoint for position. The UI has a new module `canvas.js`.

**Tech Stack:** Go (net/http, database/sql), modernc.org/sqlite, vanilla JS + SVG. UI verification: headless Chrome through CDP, with a Node 22 script (no npm packages).

**Spec:** `docs/superpowers/specs/2026-09-29-foreman-team-graph-design.md`

## Global Constraints

- Texts for the user and agents in Romanian, **without diacritics**. Code comments, the same.
- No new dependency.
- After each task `go vet ./...`, `go build -race ./...`, `go test -race ./...` and `gofmt -l .` pass (it must print nothing). The cross-compile (`GOOS=windows` and `GOOS=darwin GOARCH=arm64`, `-o /dev/null`) must pass.
- Non-GET requests under `/api/` accept `Content-Type: application/json`, or `multipart/form-data` accompanied by the header `X-Foreman: 1`. Anything else gets 415.
- The code must be simple and idiomatic, because the author is a Go beginner.
- Only the touched files go into the stage, never binaries.

**Standard verification** (run it at the end of each task, from the repo root):

```bash
go vet ./...
go build -race ./...
go test -race ./...
test -z "$(gofmt -l .)" || gofmt -l .
GOOS=windows go build -o /dev/null ./cmd/foreman
GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman
```

The verification scripts (CDP, e2e) and the test binaries live in a temporary folder outside the repo (`UI=$(mktemp -d)`), never in the repo.

## Review Focus

- **The existing database at upgrade.** A task that was in `review` before the migration must stay decidable by the former lead (`creator_id` = lead, `review_stage = 'lead'`), otherwise `accept_task` refuses it and the task stays stuck. Test: Task 1, `TestMigration003ConvertsOldProject`.
- **A link dragged on the canvas that closes a circle** (for example delegation from a worker to its coordinator). The server must return 400 `legatura ar crea un ciclu`, without saving anything, and the UI shows the message and redraws the old state. Tests: Task 1, `TestLinksInvariants`; Task 5, `TestAgentLinksValidation`; Task 6, the CDP step "cycle".
- **Deleting a lead in the middle.** The children go to its boss, the review links to it disappear, and the tasks created by it stay decidable by the assignee's ancestors (`creator_id` becomes NULL). Tests: Task 1, `TestDeleteAgentReparents`; Task 3, `TestAcceptWithoutCreatorByAncestor`.
- **Stop or restart while a sub-lead waits for the subtasks.** The parent task must stay `in_progress` (not `queued`), otherwise the sub-lead is started again on it and creates duplicate subtasks. Tests: Task 1, `TestRequeueKeepsWaitingParent`; Task 4, `TestStopKeepsWaitingParentTask`.
- **Links changed during a run.** `Caller` is computed at start; if the user moves the agent in the meantime, the tool must be refused based on the DB state, not the old flags. Test: Task 3, `TestCreateTaskDirectReportsOnly` (the case "old lead without children").

## Files

```
internal/store/migrations/003_team_graph.sql   new columns, drop agents_one_lead, conversion
internal/store/agents.go        Agent: ParentID, ReviewerID, Responsibilities, PosX, PosY; checkLinks;
                                DeleteAgent with re-parenting; SetAgentPosition; ListAgents roots first
internal/store/tasks.go         Task: CreatorID, ParentTaskID, ReviewStage; Subtasks; Requeue* skip the waiting parents
internal/store/graph.go         Roles, RolesOf, Children, IsAncestor, FindAgent, LinkError (new)
internal/store/projects.go      CreateProject: root "Lead" without Position
internal/store/store_test.go, tasks_test.go, graph_test.go (new)
internal/prompt/prompt.go       Links, LinksFor, Member, OpenTask, TurnContext, Context, TaskTurn, NotifyTurn, new System
internal/prompt/prompt_test.go
internal/mcp/server.go          Caller{IsLead, HasParent, IsReviewer}; Backend with ReportDone(task), ReviewApprove, ReviewReject
internal/mcp/server.go          Caller{IsLead, HasParent, IsReviewer}; Backend with ReportDone(task), ReviewApprove, ReviewReject
internal/mcp/tools.go           leadTools, reportTool, reviewTools, toolsFor = the union
internal/team/tools.go          create_task only for the direct team, report_done -> reviewer/decider,
                                review_*, accept/send_back by creator or ancestor, afterDone
internal/team/run.go            startRun(p, a, agents, ...), Caller from roles, recordOutcome with subtasks
internal/team/reconcile.go      generalized Reconcile, turnContext, subtaskLines, texts, UserMessage to the boss,
                                resolveBlocked, wakeForDecisions
internal/team/fake_test.go, tools_test.go, reconcile_test.go, graph_test.go (new)
internal/web/api_agents.go      agentInput with links, setAgentPosition, promptPreview with links
internal/web/api_projects.go    agentView with isLead/isRoot/isReviewer, memberBrief without position
internal/web/server.go          route PUT /api/agents/{id}/position, LinkError -> 400
internal/web/server_test.go, graph_test.go (new)
internal/web/static/js/ui.js        svg(), kindOf(), agentBody()
internal/web/static/js/canvas.js    teamCanvas (new)
internal/web/static/js/workspace.js canvas in the Team section, review label on the board, console
internal/web/static/js/agent.js     What it takes, Reports to, Verified by; without "Position in the team"
internal/web/static/js/projects.js  avatar by kindOf, max_parallel hint
internal/web/static/app.css         canvas styles, links menu, overlay, review label
README.md
```

## Names used throughout the plan

So that they stay consistent between tasks:

| Name | Where | What it is |
|---|---|---|
| `store.Roles{IsLead, IsRoot, IsReviewer bool}` | store/graph.go | the derived roles |
| `store.RolesOf(a Agent, team []Agent) Roles` | store/graph.go | the roles computation |
| `store.Children(id int64, team []Agent) []Agent` | store/graph.go | the direct team, in the order from `team` |
| `store.IsAncestor(anc, id int64, team []Agent) bool` | store/graph.go | `anc` is boss (direct or indirect) of `id` |
| `store.FindAgent(team []Agent, id int64) (Agent, bool)` | store/graph.go | search in the list |
| `store.LinkError` | store/graph.go | invariant error, becomes 400 in web |
| `store.StageNone/StageReviewer/StageLead` | store/tasks.go | `""`, `"reviewer"`, `"lead"` |
| `prompt.Links{BossName string; IsLead, IsReviewer bool}` | prompt | what goes into the system prompt |
| `prompt.LinksFor(a store.Agent, team []store.Agent) Links` | prompt | used by team and web |
| `prompt.TurnContext{Direct []Member; Reviewees []string; OpenTasks []OpenTask}` | prompt | the common dynamic part |
| `mcp.Caller{..., IsLead, HasParent, IsReviewer bool}` | mcp | the run's identity |
| `team.decider(task, agents) (store.Agent, bool)` | team/tools.go | who decides: the creator, otherwise the assignee's boss |
| `team.canDecide(callerID, task, agents) bool` | team/tools.go | creator or ancestor of the creator |
| `(*Team).toReview`, `(*Team).afterDone` | team/tools.go | the move to Review, the "all done" notification |
| `kindOf(a)`, `agentBody(a)`, `svg(...)` | static/js/ui.js | UI utilities |

---

### Task 1: store (migration 003, new fields, invariants, re-parenting)

**Files:** `internal/store/migrations/003_team_graph.sql`, `internal/store/agents.go`, `internal/store/tasks.go`, `internal/store/runs.go` (`nullPtr`), `internal/store/graph.go` (new), `internal/store/projects.go`, `internal/store/store_test.go`, `internal/store/tasks_test.go`, `internal/store/graph_test.go` (new), `internal/team/fake_test.go` (only `setup` and a new helper), `internal/team/reconcile_test.go` (only `quill` from `TestUnlimitedParallel`), `internal/web/server_test.go` (only `addWorker` and `TestDeleteAgentConflicts`)

**Interfaces:**

Consumes: the schema from 001/002, `migrate()` (applies the files in name order).

Produces:
- `store.Agent` gets:
  ```go
  ParentID         *int64   `json:"parentId"`         // nil = reports to the user (root)
  ReviewerID       *int64   `json:"reviewerId"`       // nil = nobody verifies it
  Responsibilities string   `json:"responsibilities"` // "What it takes"
  PosX             *float64 `json:"posX"`             // nil = automatic placement on the canvas
  PosY             *float64 `json:"posY"`
  ```
  `Position` and the constants `PositionLead`/`PositionWorker` **stay temporarily** (comment `// Deprecated: the role comes from the links. Deleted in Task 5.`), so that the team/prompt/web packages compile until they move to the links.
- `store.Task` gets:
  ```go
  CreatorID    *int64 `json:"creatorId"`    // the lead that decides; nil for tasks whose creator was deleted
  ParentTaskID *int64 `json:"parentTaskId"` // the task it was split from
  ReviewStage  string `json:"reviewStage"`  // "", "reviewer", "lead"
  ```
  and the constants `StageNone = ""`, `StageReviewer = "reviewer"`, `StageLead = "lead"`.
- `type LinkError string` with `func (e LinkError) Error() string`. The exact messages:
  `un agent nu poate fi propriul sef`, `seful ales nu e in acest proiect`, `legatura ar crea un ciclu`, `un agent nu poate fi propriul reviewer`, `reviewer-ul ales nu e in acest proiect`.
- `CreateAgent(a *Agent) error` and `UpdateAgent(a Agent) error` check the links (`checkLinks`) and write `parent_id`, `reviewer_id`, `responsibilities`, in the same transaction. `UpdateAgent` does not touch `pos_x`/`pos_y`. Duplicate name: still `ErrConflict`.
- `SetAgentPosition(id int64, x, y float64) error` (`ErrNotFound` if it does not exist).
- `DeleteAgent(id int64) error`: `ErrConflict` if the agent has assigned tasks **or** is the last agent in the project. Otherwise the children go to its boss, the `reviewer_id` pointing to it becomes NULL, then the row is deleted. The root can be deleted (its children become roots).
- `ListAgents(projectID)`: the roots first, then the rest, each group by `id` (`ORDER BY parent_id IS NOT NULL, id`).
- `Lead(projectID) (Agent, error)` stays temporarily and returns the **first root**. Deleted in Task 5.
- `CreateTask(t *Task)` writes `creator_id`, `parent_task_id`; `review_stage` starts `''`. `SaveTask` also writes `review_stage`.
- `Subtasks(parentTaskID int64) ([]Task, error)`: ordered by `number`, always non-nil.
- `RequeueInProgress` and `RequeueAllInProgress` **skip** the tasks that have unfinished subtasks (they stay `in_progress`).
- In `graph.go`, pure functions (no DB): `Roles`, `RolesOf`, `Children`, `IsAncestor`, `FindAgent` (see the names table).

- [ ] **Step 1: Tests**

In `store_test.go`:
- `TestOpenAppliesMigrationsOnce`: the expected `user_version` becomes **3**.
- new helpers (replace the old `newWorker`):
  ```go
  func ptr(v int64) *int64 { return &v }

  // newAgent adds an agent with the given boss (nil = root).
  func newAgent(t *testing.T, s *Store, projectID int64, name string, parent *int64) Agent {
  	t.Helper()
  	a := Agent{ProjectID: projectID, Name: name, Role: "Dev", Model: "sonnet", Tools: []string{"write"}, ParentID: parent}
  	if err := s.CreateAgent(&a); err != nil {
  		t.Fatal(err)
  	}
  	return a
  }

  // newWorker adds an agent under the project's first root.
  func newWorker(t *testing.T, s *Store, projectID int64, name string) Agent {
  	t.Helper()
  	agents, err := s.ListAgents(projectID)
  	if err != nil || len(agents) == 0 {
  		t.Fatalf("proiect fara agenti: %v", err)
  	}
  	return newAgent(t, s, projectID, name, &agents[0].ID)
  }
  ```
- `TestOnlyOneLead` is **deleted** (the index no longer exists). In its place: `TestSeveralRootsAllowed` creates a second agent with `ParentID: nil` and expects `err == nil`; `ListAgents` returns both roots before any worker.
- `TestDeleteLeadRejected` is replaced with `TestDeleteLastAgentRejected`: a project with only the lead, `DeleteAgent(lead.ID)` gives `ErrConflict`.
- `TestCreateProjectAddsLeadAndDefaults`: instead of `lead.Position`, it checks `lead.ParentID == nil`; the rest stays.
- In the `Agent` literals of the existing tests delete `Position: ...` (the insert puts `worker` by itself).

New tests:

```go
func TestMigration003ConvertsOldProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vechi.db")
	// an "old" database: only migrations 001 and 002, with a lead + worker project
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_init.sql", "002_attachments.sql"} {
		body, _ := migrations.ReadFile("migrations/" + name)
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 2`,
		`INSERT INTO projects (id, name, workdir, created_at) VALUES (1, 'Vechi', '/tmp', '2026-01-01T00:00:00Z')`,
		`INSERT INTO agents (id, project_id, name, position, created_at) VALUES (1, 1, 'Lead', 'lead', '2026-01-01T00:00:00Z'), (2, 1, 'Rook', 'worker', '2026-01-01T00:00:00Z')`,
		`INSERT INTO tasks (id, project_id, number, title, assignee_id, status, created_at, updated_at) VALUES
			(1, 1, 1, 'A', 2, 'review', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
			(2, 1, 2, 'B', 2, 'queued', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	lead, _ := s.GetAgent(1)
	rook, _ := s.GetAgent(2)
	if lead.ParentID != nil || rook.ParentID == nil || *rook.ParentID != 1 {
		t.Fatalf("parent_id: lead=%v rook=%v", lead.ParentID, rook.ParentID)
	}
	a, _ := s.GetTask(1)
	b, _ := s.GetTask(2)
	if a.CreatorID == nil || *a.CreatorID != 1 || a.ReviewStage != StageLead {
		t.Fatalf("task in review dupa migrare: %+v", a)
	}
	if b.CreatorID == nil || *b.CreatorID != 1 || b.ReviewStage != StageNone {
		t.Fatalf("task in queued dupa migrare: %+v", b)
	}
	// agents_one_lead no longer exists: a second root is allowed
	second := Agent{ProjectID: 1, Name: "Al doilea", Model: "sonnet"}
	if err := s.CreateAgent(&second); err != nil {
		t.Fatalf("a doua radacina: %v", err)
	}
}

func TestLinksInvariants(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	a := newAgent(t, s, p.ID, "A", &lead.ID)
	b := newAgent(t, s, p.ID, "B", &a.ID)
	_, otherLead := newProject(t, s)

	cases := []struct {
		name string
		edit func() Agent
		want string
	}{
		{"propriul sef", func() Agent { x := a; x.ParentID = &a.ID; return x }, "un agent nu poate fi propriul sef"},
		{"ciclu", func() Agent { x := lead; x.ParentID = &b.ID; return x }, "legatura ar crea un ciclu"},
		{"sef din alt proiect", func() Agent { x := a; x.ParentID = &otherLead.ID; return x }, "seful ales nu e in acest proiect"},
		{"sef inexistent", func() Agent { x := a; x.ParentID = ptr(9999); return x }, "seful ales nu e in acest proiect"},
		{"propriul reviewer", func() Agent { x := a; x.ReviewerID = &a.ID; return x }, "un agent nu poate fi propriul reviewer"},
		{"reviewer din alt proiect", func() Agent { x := a; x.ReviewerID = &otherLead.ID; return x }, "reviewer-ul ales nu e in acest proiect"},
	}
	for _, c := range cases {
		err := s.UpdateAgent(c.edit())
		var le LinkError
		if !errors.As(err, &le) || le.Error() != c.want {
			t.Errorf("%s: %v, vreau %q", c.name, err, c.want)
		}
	}
	// nothing was saved
	if got, _ := s.GetAgent(lead.ID); got.ParentID != nil {
		t.Fatal("legatura invalida a fost salvata")
	}
	// review against the hierarchy is allowed: A verifies B and B verifies A
	a.ReviewerID = &b.ID
	b.ReviewerID = &a.ID
	if err := s.UpdateAgent(a); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAgent(b); err != nil {
		t.Fatal(err)
	}
	// new agent with a reviewer from another project
	bad := Agent{ProjectID: p.ID, Name: "X", Model: "sonnet", ReviewerID: &otherLead.ID}
	var le LinkError
	if err := s.CreateAgent(&bad); !errors.As(err, &le) {
		t.Fatalf("creare cu reviewer strain: %v", err)
	}
	a.Responsibilities = "API si baze de date"
	s.UpdateAgent(a)
	if got, _ := s.GetAgent(a.ID); got.Responsibilities != "API si baze de date" || *got.ReviewerID != b.ID {
		t.Fatalf("dupa update: %+v", got)
	}
}

func TestDeleteAgentReparents(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	mid := newAgent(t, s, p.ID, "Mid", &lead.ID)
	w1 := newAgent(t, s, p.ID, "W1", &mid.ID)
	w2 := newAgent(t, s, p.ID, "W2", &mid.ID)
	rev := newAgent(t, s, p.ID, "Rev", &lead.ID)
	w1.ReviewerID = &rev.ID
	s.UpdateAgent(w1)
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w1.ID, CreatorID: &mid.ID}
	s.CreateTask(&task)

	if err := s.DeleteAgent(mid.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{w1.ID, w2.ID} {
		if got, _ := s.GetAgent(id); got.ParentID == nil || *got.ParentID != lead.ID {
			t.Fatalf("agentul %d nu a trecut la lead: %+v", id, got.ParentID)
		}
	}
	if got, _ := s.GetTask(task.ID); got.CreatorID != nil {
		t.Fatalf("creator_id trebuia NULL dupa stergerea creatorului: %v", *got.CreatorID)
	}
	if err := s.DeleteAgent(rev.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAgent(w1.ID); got.ReviewerID != nil {
		t.Fatal("reviewer_id trebuia NULL dupa stergerea reviewer-ului")
	}
	// the root can be deleted: its children become roots
	if err := s.DeleteAgent(lead.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAgent(w2.ID); got.ParentID != nil {
		t.Fatal("w2 trebuia sa devina radacina")
	}
}

func TestSetAgentPosition(t *testing.T) {
	s := newStore(t)
	_, lead := newProject(t, s)
	if lead.PosX != nil || lead.PosY != nil {
		t.Fatal("un agent nou nu are pozitie")
	}
	if err := s.SetAgentPosition(lead.ID, 120.5, 80); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetAgent(lead.ID)
	if got.PosX == nil || *got.PosX != 120.5 || *got.PosY != 80 {
		t.Fatalf("pozitie: %v %v", got.PosX, got.PosY)
	}
	if err := s.SetAgentPosition(9999, 1, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("agent inexistent: %v", err)
	}
}
```

In `tasks_test.go`:

```go
func TestRequeueKeepsWaitingParent(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	sub := newAgent(t, s, p.ID, "Sub", &lead.ID)
	w := newAgent(t, s, p.ID, "W", &sub.ID)
	parent := Task{ProjectID: p.ID, Title: "Import", AssigneeID: sub.ID, CreatorID: &lead.ID}
	s.CreateTask(&parent)
	parent.Status = StatusInProgress
	s.SaveTask(&parent)
	child := Task{ProjectID: p.ID, Title: "Parser", AssigneeID: w.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	s.CreateTask(&child)
	child.Status, child.ReviewStage = StatusInProgress, StageNone
	s.SaveTask(&child)

	subs, err := s.Subtasks(parent.ID)
	if err != nil || len(subs) != 1 || subs[0].ID != child.ID || *subs[0].CreatorID != sub.ID {
		t.Fatalf("Subtasks = %+v, %v", subs, err)
	}
	if err := s.RequeueInProgress(p.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(parent.ID); got.Status != StatusInProgress {
		t.Fatalf("parintele care asteapta a fost mutat in %s", got.Status)
	}
	if got, _ := s.GetTask(child.ID); got.Status != StatusQueued {
		t.Fatalf("sub-task-ul trebuia in queued: %s", got.Status)
	}
	child.Status = StatusDone
	s.SaveTask(&child)
	if err := s.RequeueAllInProgress(); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(parent.ID); got.Status != StatusQueued {
		t.Fatalf("fara sub-task-uri deschise, parintele revine in queued: %s", got.Status)
	}
	if subs, _ := s.Subtasks(child.ID); subs == nil || len(subs) != 0 {
		t.Fatal("Subtasks trebuie sa intoarca [] nu nil")
	}
}

func TestReviewStageSaved(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&task)
	if task.ReviewStage != StageNone || task.CreatorID != nil || task.ParentTaskID != nil {
		t.Fatalf("task nou: %+v", task)
	}
	task.Status, task.ReviewStage = StatusReview, StageReviewer
	s.SaveTask(&task)
	if got, _ := s.GetTask(task.ID); got.ReviewStage != StageReviewer {
		t.Fatalf("review_stage = %q", got.ReviewStage)
	}
}
```

`graph_test.go`:

```go
package store

import "testing"

func TestGraphHelpers(t *testing.T) {
	one, two := int64(1), int64(2)
	team := []Agent{
		{ID: 1, Name: "Coord"},
		{ID: 2, Name: "Sub", ParentID: &one},
		{ID: 3, Name: "Wes", ParentID: &two, ReviewerID: &one},
		{ID: 4, Name: "Solo"},
	}
	want := []Roles{
		{IsLead: true, IsRoot: true, IsReviewer: true},
		{IsLead: true},
		{},
		{IsRoot: true},
	}
	for i, a := range team {
		if got := RolesOf(a, team); got != want[i] {
			t.Errorf("RolesOf(%s) = %+v, vreau %+v", a.Name, got, want[i])
		}
	}
	if c := Children(1, team); len(c) != 1 || c[0].Name != "Sub" {
		t.Fatalf("Children(1) = %+v", c)
	}
	checks := []struct {
		anc, id int64
		want    bool
	}{{1, 3, true}, {2, 3, true}, {3, 1, false}, {4, 3, false}, {3, 3, false}, {1, 1, false}}
	for _, c := range checks {
		if got := IsAncestor(c.anc, c.id, team); got != c.want {
			t.Errorf("IsAncestor(%d, %d) = %v", c.anc, c.id, got)
		}
	}
	if _, ok := FindAgent(team, 9); ok {
		t.Fatal("FindAgent(9) a gasit ceva")
	}
}
```

Run `go test ./internal/store/`. It must fail at compilation.

- [ ] **Step 2: The migration `internal/store/migrations/003_team_graph.sql`**

```sql
-- hierarchy and review: the agents' links
ALTER TABLE agents ADD COLUMN parent_id INTEGER REFERENCES agents(id) ON DELETE SET NULL;
ALTER TABLE agents ADD COLUMN reviewer_id INTEGER REFERENCES agents(id) ON DELETE SET NULL;
ALTER TABLE agents ADD COLUMN responsibilities TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN pos_x REAL;
ALTER TABLE agents ADD COLUMN pos_y REAL;

-- several leads per project; the position column stays, but is no longer used
DROP INDEX IF EXISTS agents_one_lead;

-- old projects: the workers report to the former lead
UPDATE agents
   SET parent_id = (SELECT l.id FROM agents l WHERE l.project_id = agents.project_id AND l.position = 'lead')
 WHERE position = 'worker';

ALTER TABLE tasks ADD COLUMN creator_id INTEGER REFERENCES agents(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN parent_task_id INTEGER REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN review_stage TEXT NOT NULL DEFAULT '' CHECK (review_stage IN ('', 'reviewer', 'lead'));

-- old tasks were created by the lead, and those in review wait for its decision
UPDATE tasks
   SET creator_id = (SELECT l.id FROM agents l WHERE l.project_id = tasks.project_id AND l.position = 'lead');
UPDATE tasks SET review_stage = 'lead' WHERE status = 'review';

CREATE INDEX agents_parent ON agents(parent_id);
CREATE INDEX tasks_parent ON tasks(parent_task_id);
```

Notes for the implementation:
- SQLite accepts `ADD COLUMN ... REFERENCES` with FK enabled only if the default value is NULL. That is the case here.
- `ON DELETE SET NULL` is the safety net: the code re-parents explicitly before deleting, but `tasks.creator_id` relies on it.

- [ ] **Step 3: Implementation**

`agents.go`:
- `agentCols` gets at the end `, parent_id, reviewer_id, responsibilities, pos_x, pos_y`; `scanAgent` scans directly into `&a.ParentID`, `&a.ReviewerID`, `&a.Responsibilities`, `&a.PosX`, `&a.PosY`. `database/sql` knows how to scan NULL into a pointer-to-pointer (sets nil) and a value (allocates).
- When writing, do not rely on the driver for pointers. Add in `runs.go`, next to `nullID`:
  ```go
  // nullPtr turns a nil pointer into NULL for the optional columns.
  func nullPtr(p *int64) any {
  	if p == nil {
  		return nil
  	}
  	return *p
  }
  ```
- `insertAgent`: also writes `parent_id, reviewer_id, responsibilities`; `position` gets `a.Position` or `PositionWorker` if empty (the column has CHECK and NOT NULL).
- The interface used by `checkLinks`, implemented by both `*sql.DB` and `*sql.Tx`:
  ```go
  type queryer interface {
  	QueryRow(query string, args ...any) *sql.Row
  }
  ```
- `checkLinks`, exactly:
  ```go
  // checkLinks verifies the link invariants before saving: the boss and the
  // reviewer are from the same project, nobody is their own boss or
  // reviewer, and the chain of bosses does not form a cycle.
  func checkLinks(q queryer, a Agent) error {
  	if a.ParentID != nil {
  		if *a.ParentID == a.ID {
  			return LinkError("un agent nu poate fi propriul sef")
  		}
  		if !inProject(q, *a.ParentID, a.ProjectID) {
  			return LinkError("seful ales nu e in acest proiect")
  		}
  		// We climb the chain of bosses starting from the new boss. If we reach the
  		// edited agent, the link would close a circle. A new agent (ID 0) is not yet
  		// anybody's boss, so it cannot create a cycle.
  		if a.ID != 0 {
  			cur := *a.ParentID
  			for steps := 0; steps < 10000; steps++ { // limit: protection against already corrupted data
  				if cur == a.ID {
  					return LinkError("legatura ar crea un ciclu")
  				}
  				var next sql.NullInt64
  				if err := q.QueryRow(`SELECT parent_id FROM agents WHERE id = ?`, cur).Scan(&next); err != nil {
  					return err
  				}
  				if !next.Valid {
  					break
  				}
  				cur = next.Int64
  			}
  		}
  	}
  	if a.ReviewerID != nil {
  		if *a.ReviewerID == a.ID {
  			return LinkError("un agent nu poate fi propriul reviewer")
  		}
  		if !inProject(q, *a.ReviewerID, a.ProjectID) {
  			return LinkError("reviewer-ul ales nu e in acest proiect")
  		}
  	}
  	return nil
  }

  func inProject(q queryer, agentID, projectID int64) bool {
  	var n int
  	q.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = ? AND project_id = ?`, agentID, projectID).Scan(&n)
  	return n == 1
  }
  ```
- `CreateAgent`: transaction → `checkLinks(tx, *a)` → `insertAgent(tx, a)` → commit. `UpdateAgent`: transaction → `checkLinks(tx, a)` → `UPDATE agents SET name, role, model, background, instructions, done_def, tools, responsibilities, parent_id, reviewer_id WHERE id = ?` → commit. Respect the comment in `Open`: in a transaction only `tx`, never `s.db`.
- `DeleteAgent`, exactly:
  ```go
  // DeleteAgent deletes an agent. Its children go to its boss (or become
  // roots), and the ones it verifies are left without a reviewer. Agents with
  // tasks and the last agent in the project cannot be deleted (ErrConflict).
  func (s *Store) DeleteAgent(id int64) error {
  	tx, err := s.db.Begin()
  	if err != nil {
  		return err
  	}
  	defer tx.Rollback()
  	a, err := scanAgent(tx.QueryRow(`SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
  	if err != nil {
  		return err
  	}
  	var tasks, others int
  	if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE assignee_id = ?`, id).Scan(&tasks); err != nil {
  		return err
  	}
  	if err := tx.QueryRow(`SELECT COUNT(*) FROM agents WHERE project_id = ? AND id != ?`, a.ProjectID, id).Scan(&others); err != nil {
  		return err
  	}
  	if tasks > 0 || others == 0 {
  		return ErrConflict
  	}
  	if _, err := tx.Exec(`UPDATE agents SET parent_id = ? WHERE parent_id = ?`, nullPtr(a.ParentID), id); err != nil {
  		return err
  	}
  	if _, err := tx.Exec(`UPDATE agents SET reviewer_id = NULL WHERE reviewer_id = ?`, id); err != nil {
  		return err
  	}
  	if err := mustAffect(tx.Exec(`DELETE FROM agents WHERE id = ?`, id)); err != nil {
  		return err
  	}
  	return tx.Commit()
  }
  ```
- `ListAgents`: `ORDER BY parent_id IS NOT NULL, id`. The comment becomes "the roots first, then the rest, in the order they were added".
- `Lead`: `WHERE project_id = ? AND parent_id IS NULL ORDER BY id LIMIT 1`, with the deprecation comment.
- `SetAgentPosition`: `mustAffect(s.db.Exec("UPDATE agents SET pos_x = ?, pos_y = ? WHERE id = ?", x, y, id))`.

`projects.go`: the default lead stays `Agent{ProjectID, Name: "Lead", Role: "Lead", Position: PositionLead, Model: "sonnet"}` until Task 5; `ParentID` is nil, so it is a root.

`tasks.go`:
- `taskCols` gets `, creator_id, parent_task_id, review_stage`; the scan into `&t.CreatorID, &t.ParentTaskID, &t.ReviewStage`.
- `CreateTask` inserts `nullPtr(t.CreatorID), nullPtr(t.ParentTaskID)` and sets `t.ReviewStage = StageNone`.
- `SaveTask`: `SET status, result, feedback, send_backs, review_stage, updated_at`.
- Requeue, exactly:
  ```go
  // waitingParent: a task with unfinished subtasks does not need a new run;
  // the sub-lead keeps it in progress until all the subtasks are Done.
  const notWaitingParent = ` AND NOT EXISTS (SELECT 1 FROM tasks sub WHERE sub.parent_task_id = tasks.id AND sub.status != 'done')`

  func (s *Store) RequeueInProgress(projectID int64) error {
  	_, err := s.db.Exec(`UPDATE tasks SET status = 'queued', updated_at = ?
  		WHERE project_id = ? AND status = 'in_progress'`+notWaitingParent, now(), projectID)
  	return err
  }
  ```
  Likewise `RequeueAllInProgress`, without the project filter.

`graph.go`:
```go
// An agent's roles are not stored: they come from the links.
type Roles struct {
	IsLead     bool `json:"isLead"`     // has at least one agent directly under it
	IsRoot     bool `json:"isRoot"`     // reports to the user
	IsReviewer bool `json:"isReviewer"` // verifies the work of at least one agent
}

func RolesOf(a Agent, team []Agent) Roles {
	r := Roles{IsRoot: a.ParentID == nil}
	for _, o := range team {
		if o.ParentID != nil && *o.ParentID == a.ID {
			r.IsLead = true
		}
		if o.ReviewerID != nil && *o.ReviewerID == a.ID {
			r.IsReviewer = true
		}
	}
	return r
}
```
Plus `Children` (filters `team` keeping the order), `FindAgent` and `IsAncestor`. `IsAncestor` climbs from `id`'s boss, with at most `len(team)` steps (protection against cycles in corrupted data). `IsAncestor(x, x)` is false.

Updates outside the package (only so that the existing tests stay green and realistic):
- `internal/team/fake_test.go`, `setup`: `rook` and `vera` get `ParentID: &lead.ID` and lose `Position`. Add the helper:
  ```go
  // agent adds an agent to the fixture's project; parent/reviewer may be nil.
  func (f *fixture) agent(t *testing.T, name string, parent, reviewer *store.Agent) store.Agent {
  	t.Helper()
  	a := store.Agent{ProjectID: f.p.ID, Name: name, Role: "Dev", Model: "haiku"}
  	if parent != nil {
  		a.ParentID = &parent.ID
  	}
  	if reviewer != nil {
  		a.ReviewerID = &reviewer.ID
  	}
  	if err := f.st.CreateAgent(&a); err != nil {
  		t.Fatal(err)
  	}
  	return a
  }
  ```
- `internal/team/reconcile_test.go`, `TestUnlimitedParallel`: `quill` gets `ParentID: &f.lead.ID` and loses `Position`.
- `internal/web/server_test.go`, `addWorker`: sets `ParentID` = the id of the first root (`e.st.ListAgents(projectID)`, the first element) and removes `Position`.
- `TestDeleteAgentConflicts`: the "lead" case becomes "last agent": a second project without workers, `DELETE` on its lead gives 409. The "worker with tasks" case stays.

- [ ] **Step 4: Verification and commit**

`go test -race ./internal/store/ ./internal/team/ ./internal/web/`, then the Standard verification.

```bash
git add internal/store/migrations/003_team_graph.sql internal/store/agents.go internal/store/tasks.go internal/store/graph.go internal/store/projects.go internal/store/runs.go internal/store/store_test.go internal/store/tasks_test.go internal/store/graph_test.go internal/team/fake_test.go internal/team/reconcile_test.go internal/web/server_test.go
git commit -m "store: hierarchy and review in the schema (migration 003)"
```

---

### Task 2: prompt (composite roles, direct team, open tasks) + wiring in team

**Files:** `internal/prompt/prompt.go`, `internal/prompt/prompt_test.go`, `internal/team/run.go` (only `startRun`), `internal/team/reconcile.go` (only the turn building), `internal/team/reconcile_test.go` (the text expectations), `internal/team/graph_test.go` (new)

**Interfaces:**

Consumes: `store.RolesOf`, `store.Children`, `store.FindAgent`, the new fields of `store.Agent`/`store.Task` (Task 1).

Produces (in `prompt`):
```go
// Links describes the agent's place in the team; it goes into the system prompt.
type Links struct {
	BossName   string // "" = reports to the user
	IsLead     bool
	IsReviewer bool
}

// LinksFor computes Links from the team list. It also works for a new agent
// (ID 0): then only BossName can be set.
func LinksFor(a store.Agent, team []store.Agent) Links

// Member is a row in "Echipa ta directa".
type Member struct {
	Name, Role, Responsibilities, Status string
}

// OpenTask is a task received by a lead and still in progress.
type OpenTask struct {
	Ref, Title  string
	Done, Total int // subtasks done / total
}

type TurnContext struct {
	Direct    []Member   // only for leads: the agents directly under it
	Reviewees []string   // the names of the agents it verifies
	OpenTasks []OpenTask // the tasks received by the lead, in progress (without the current one)
}

func System(p store.Project, a store.Agent, l Links) string
func Team(members []Member) string
func Context(c TurnContext) string
func TaskTurn(c TurnContext, t store.Task, subtasks, notes []string) string
func NotifyTurn(c TurnContext, notes []string) string
```
Deleted: `Member.Position`, `WorkerTurn`, `DirectTurn`, `LeadTurn`.

Produces (in `team`):
- `startRun(p store.Project, a store.Agent, agents []store.Agent, taskID int64, turn string) error`. The system prompt uses `prompt.System(p, a, prompt.LinksFor(a, agents))`. `Caller` stays `Lead: a.Position == store.PositionLead` until Task 3.
- `(*Team) turnContext(a store.Agent, agents []store.Agent, tasks []store.Task, currentTaskID int64) prompt.TurnContext`
- `subtaskLines(taskID int64, tasks []store.Task, byID map[int64]store.Agent) []string` (simple function), rows `T-5 [done] Lexer -> Wes`.
- `(*Team) texts(projectID int64, msgs []store.Message) []string`: the `labelUser` parameter disappears; the user's messages are always prefixed with `Utilizatorul: `.

**Exact formats:**
- the role line: `Esti <Name>, <Role sau "agent">, in proiectul <Proiect>. Raportezi lui <Boss>.` or `... Raportezi utilizatorului.`;
- "When you finish" (root): `# Cand termini\nCand obiectivul e atins, scrie utilizatorului un rezumat.` plus ` Rezumatul contine: <done>` if it exists; with a boss: `# Cand termini un task\nApeleaza mcp__team__report_done cu un rezumat al muncii.` or `... cu: <done>`;
- "How you work" is composed, the blocks being separated by `\n\n`:
  - lead: `howLead`; if it also has a boss, `howSubLead`; if it is a root, `howRootLead`;
  - has a boss and is not a lead: `howWorker` (today's text);
  - reviewer: `howReviewer`;
  - root without children and without review: `howSolo`.

  ```go
  const howLead = `Esti lider: ai o echipa directa, listata in mesajul turei. Sparge munca in task-uri mici, clare si verificabile ` +
  	`si creeaza-le cu mcp__team__create_task, doar pentru agentii din echipa ta directa, alegand dupa campul "Ce ia" al fiecaruia. ` +
  	`Nu face tu munca lor. Cand primesti rezultate, verifica-le (poti citi fisierele modificate) si apeleaza ` +
  	`mcp__team__accept_task sau mcp__team__send_back cu feedback concret. Foloseste mcp__team__list_tasks ca sa vezi starea. ` +
  	`Nu folosi alte liste de task-uri in afara de tool-urile mcp__team__.`
  const howSubLead = `Cand primesti un task de la seful tau, sparge-l in sub-task-uri pentru echipa ta si opreste-te fara report_done. ` +
  	`Cand primesti notificarea ca toate sub-task-urile sunt gata, verifica rezultatul si apeleaza mcp__team__report_done ` +
  	`cu task-ul (ex. task: "T-3") si rezumatul.`
  const howRootLead = `Cand obiectivul e atins, scrie utilizatorului un rezumat.`
  const howReviewer = `Verifici munca agentilor din "Revizuiesti munca lui" (din mesajul turei). Cand primesti un task de verificat, ` +
  	`citeste rezultatul si fisierele schimbate, apoi apeleaza mcp__team__review_approve daca e bun, sau ` +
  	`mcp__team__review_reject cu feedback concret: ce e gresit si ce trebuie schimbat.`
  const howSolo = `Vorbesti direct cu utilizatorul si nu ai echipa. Raspunde la mesajele lui si fa munca ceruta.`
  ```
- `Team`: `Echipa ta directa:` then, for each member, `\n- <Name>`, plus `: <Role>, <Status>` (only the non-empty parts, joined with `, `), plus `\n  Ce ia: <Responsibilities>` if it exists. An empty list gives `""`.
- `Context`: the non-empty blocks, joined with `\n\n`: `Team(Direct)`; `Revizuiesti munca lui: A, B`; `Task-urile tale deschise:` with rows `- T-1: Import (sub-task-uri gata: 1 din 2)`, or `- T-4: Export (fara sub-task-uri inca)` when `Total == 0`.
- `TaskTurn`: the non-empty parts, joined with `\n\n`:
  - `Context(c)`;
  - `Task T-3: Titlu` and, on the next line, the description;
  - `bullets("Sub-task-uri deja create pentru acest task (nu le crea din nou):", subtasks)`;
  - `Feedback la incercarea anterioara:\n<feedback>`;
  - `bullets("Notificari:", notes)`.
- `NotifyTurn`: `Context(c)`, then `bullets("Notificari:", notes)`, joined with `\n\n` (or only the bullets, if the context is empty).
- In `team.turnContext`:
  - `Direct` = `store.Children(a.ID, agents)`, with `Status: t.statusOf(child, tasks, false)`;
  - `Reviewees` = the names of the agents with `ReviewerID == a.ID`, in the order from `agents`;
  - `OpenTasks` (only if `a` is a lead) = the tasks assigned to `a` with status `in_progress`, without `currentTaskID`, with `Done`/`Total` counted from `tasks` by `ParentTaskID`.

- [ ] **Step 1: Tests `prompt_test.go`**

Replace `TestSystemWorker`, `TestSystemLead`, `TestTeam`, `TestWorkerTurn`, `TestDirectAndLeadTurn` and delete the package-level variable `team` (it uses `Member.Position`). The new tests:

```go
func TestSystemRoles(t *testing.T) {
	a := store.Agent{Name: "Sub", Role: "Tech Lead", Background: "Stie Laravel.", DoneDef: "rezumat si fisiere schimbate"}
	cases := []struct {
		name      string
		links     Links
		want, not []string
	}{
		{"worker", Links{BossName: "Atlas"},
			[]string{"# Rol\nEsti Sub, Tech Lead, in proiectul ApiUnit. Raportezi lui Atlas.",
				"# Cand termini un task\nApeleaza mcp__team__report_done cu: rezumat si fisiere schimbate",
				"# Cum lucrezi\nLucreaza doar pe task-ul primit", "# Background\nStie Laravel."},
			[]string{"create_task", "review_approve"}},
		{"sub-lider", Links{BossName: "Atlas", IsLead: true},
			[]string{"mcp__team__create_task", "opreste-te fara report_done", `"Ce ia"`},
			[]string{"Lucreaza doar pe task-ul primit", "review_approve"}},
		{"radacina lider", Links{IsLead: true},
			[]string{"Raportezi utilizatorului.", "mcp__team__create_task",
				"# Cand termini\nCand obiectivul e atins, scrie utilizatorului un rezumat. Rezumatul contine: rezumat si fisiere schimbate"},
			[]string{"report_done"}},
		{"reviewer", Links{BossName: "Atlas", IsReviewer: true},
			[]string{"mcp__team__review_approve", "mcp__team__review_reject", "Lucreaza doar pe task-ul primit"},
			[]string{"create_task"}},
		{"singur", Links{},
			[]string{"Raportezi utilizatorului.", "Vorbesti direct cu utilizatorul"},
			[]string{"mcp__team__"}},
	}
	for _, c := range cases {
		got := System(proj, a, c.links)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: lipseste %q din:\n%s", c.name, w, got)
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: nu trebuia %q in:\n%s", c.name, n, got)
			}
		}
	}
	if got := System(store.Project{Name: "X"}, store.Agent{Name: "A"}, Links{}); !strings.Contains(got, "Esti A, agent, in proiectul X.") {
		t.Errorf("rol gol: %s", got)
	}
}

func TestLinksFor(t *testing.T) {
	one, two := int64(1), int64(2)
	lead := store.Agent{ID: 1, Name: "Atlas"}
	sub := store.Agent{ID: 2, Name: "Sub", ParentID: &one}
	wes := store.Agent{ID: 3, Name: "Wes", ParentID: &two, ReviewerID: &one}
	team := []store.Agent{lead, sub, wes}
	cases := map[string]struct {
		a    store.Agent
		want Links
	}{
		"coordonator": {lead, Links{IsLead: true, IsReviewer: true}},
		"sub-lider":   {sub, Links{BossName: "Atlas", IsLead: true}},
		"worker":      {wes, Links{BossName: "Sub"}},
		"agent nou":   {store.Agent{ParentID: &two}, Links{BossName: "Sub"}},
	}
	for name, c := range cases {
		if got := LinksFor(c.a, team); got != c.want {
			t.Errorf("%s: %+v, vreau %+v", name, got, c.want)
		}
	}
}

func TestTeamBlock(t *testing.T) {
	got := Team([]Member{{Name: "Rook", Role: "Backend Dev", Responsibilities: "API si baze de date", Status: "Idle"}, {Name: "Vera"}})
	if got != "Echipa ta directa:\n- Rook: Backend Dev, Idle\n  Ce ia: API si baze de date\n- Vera" {
		t.Fatalf("Team = %q", got)
	}
	if Team(nil) != "" {
		t.Fatal("echipa goala trebuie sa dea text gol")
	}
}

func TestContextAndTurns(t *testing.T) {
	c := TurnContext{
		Direct:    []Member{{Name: "Wes", Role: "Dev", Status: "Idle"}},
		Reviewees: []string{"Ana", "Ion"},
		OpenTasks: []OpenTask{{Ref: "T-1", Title: "Import", Done: 1, Total: 2}, {Ref: "T-4", Title: "Export"}},
	}
	ctx := "Echipa ta directa:\n- Wes: Dev, Idle" +
		"\n\nRevizuiesti munca lui: Ana, Ion" +
		"\n\nTask-urile tale deschise:\n- T-1: Import (sub-task-uri gata: 1 din 2)\n- T-4: Export (fara sub-task-uri inca)"
	if got := Context(c); got != ctx {
		t.Fatalf("Context =\n%s", got)
	}
	if Context(TurnContext{}) != "" {
		t.Fatal("context gol")
	}
	task := store.Task{Number: 3, Title: "Parser", Description: "Doar local.", Feedback: "Lipsesc testele."}
	got := TaskTurn(c, task, []string{"T-5 [done] Lexer -> Wes"}, []string{"Utilizatorul: grabeste-te"})
	want := ctx + "\n\nTask T-3: Parser\nDoar local." +
		"\n\nSub-task-uri deja create pentru acest task (nu le crea din nou):\n- T-5 [done] Lexer -> Wes" +
		"\n\nFeedback la incercarea anterioara:\nLipsesc testele." +
		"\n\nNotificari:\n- Utilizatorul: grabeste-te"
	if got != want {
		t.Fatalf("TaskTurn =\n%s\nvreau\n%s", got, want)
	}
	if got := TaskTurn(TurnContext{}, store.Task{Number: 1, Title: "A"}, nil, nil); got != "Task T-1: A" {
		t.Fatalf("simplu: %q", got)
	}
	if got := NotifyTurn(TurnContext{}, []string{"salut"}); got != "Notificari:\n- salut" {
		t.Fatalf("NotifyTurn gol: %q", got)
	}
	if got := NotifyTurn(c, []string{"x"}); got != ctx+"\n\nNotificari:\n- x" {
		t.Fatalf("NotifyTurn: %q", got)
	}
	// the turn messages must not start with "-": claude would take them as a flag
	for _, s := range []string{NotifyTurn(TurnContext{}, []string{"-x"}), TaskTurn(TurnContext{}, store.Task{Title: "-x"}, nil, nil)} {
		if strings.HasPrefix(s, "-") {
			t.Fatalf("mesaj care incepe cu '-': %q", s)
		}
	}
}
```

- [ ] **Step 2: `team` tests**

In `reconcile_test.go`, update the text expectations:
- `TestLeadWakesOnUserMessage`: the turn starts with `Echipa ta directa:` and contains `Utilizatorul: Fa importul`;
- `TestRunArguments`: the system prompt contains `Esti Rook, Backend Dev, in proiectul ApiUnit. Raportezi lui Lead.`;
- `TestFullFlow`: `Feedback la incercarea anterioara:\nLipsesc testele`;
- `TestDirectMessageToWorker`: Rook's turn contains `Notificari:\n- Utilizatorul: ce faci?`.

`internal/team/graph_test.go` (new):

```go
package team

import (
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestSubLeadTurnShowsDirectTeamAndSubtasks(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusQueued)
	child := store.Task{ProjectID: f.p.ID, Title: "Lexer", AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	f.st.CreateTask(&child)
	child.Status = store.StatusDone
	f.st.SaveTask(&child)

	mustReconcile(t, f)
	spec := f.fs.last(t, sub)
	got := turn(spec)
	if !strings.HasPrefix(got, "Echipa ta directa:\n- Wes") || strings.Contains(got, "Rook") {
		t.Fatalf("echipa directa gresita:\n%s", got)
	}
	if !strings.Contains(got, "Sub-task-uri deja create pentru acest task (nu le crea din nou):\n- T-2 [done] Lexer -> Wes") {
		t.Fatalf("lipsesc sub-task-urile:\n%s", got)
	}
	if !strings.Contains(argValue(spec.Args, "--append-system-prompt"), "Raportezi lui Lead.") {
		t.Fatal("sub-liderul trebuie sa raporteze lui Lead")
	}
}
```

- [ ] **Step 3: Implementation** according to Interfaces. In `reconcile.go` keep for now the old structure (steps 1-3 with `lead, workers`); change only:
  - the calls to `prompt.*Turn`: step 1 uses `TaskTurn(t.turnContext(w, agents, tasks, task.ID), *task, subtaskLines(task.ID, tasks, byID), t.texts(p.ID, msgs))`; steps 2 and 3 use `NotifyTurn(t.turnContext(x, agents, tasks, 0), t.texts(p.ID, msgs))`;
  - the `startRun(p, x, agents, taskID, turn)` calls;
  - the deletion of `members`.
- [ ] **Step 4: Verification and commit**

`go test -race ./internal/prompt/ ./internal/team/`, then the Standard verification.

```bash
git add internal/prompt/prompt.go internal/prompt/prompt_test.go internal/team/run.go internal/team/reconcile.go internal/team/reconcile_test.go internal/team/graph_test.go
git commit -m "prompt: composite roles, direct team and open tasks"
```

---

### Task 3: mcp + team tools (tools by roles, review, subtasks)

MCP and the backend change together: the `mcp.Backend` interface gets new methods, and `team.Team` must implement them in order to compile.

**Files:** `internal/mcp/server.go`, `internal/mcp/tools.go`, `internal/mcp/server_test.go`, `internal/team/tools.go`, `internal/team/run.go` (Caller and `recordOutcome`), `internal/team/fake_test.go`, `internal/team/tools_test.go`, `internal/team/reconcile_test.go` (the `ReportDone` signature)

**Interfaces:**

Consumes: `store.RolesOf`, `store.Children`, `store.IsAncestor`, `store.FindAgent`, `store.Subtasks`, `StageReviewer`/`StageLead` (Task 1).

Produces (in `mcp`):
```go
type Caller struct {
	ProjectID  int64
	AgentID    int64
	RunID      string
	TaskID     int64 // 0 = run without a task
	IsLead     bool  // has agents directly under it
	HasParent  bool  // has a boss, so it reports with report_done
	IsReviewer bool  // verifies someone's work
}

type Backend interface {
	Resolve(token string) (Caller, bool)
	CreateTask(c Caller, title, description, assignee string) (string, error)
	ListTasks(c Caller, status string) (string, error)
	AcceptTask(c Caller, task, note string) (string, error)
	SendBack(c Caller, task, feedback string) (string, error)
	ReportDone(c Caller, task, summary string) (string, error)
	ReviewApprove(c Caller, task, note string) (string, error)
	ReviewReject(c Caller, task, feedback string) (string, error)
}
```
The tools per role, exactly:
```go
// toolsFor returns the union of the tools for the agent's roles.
// A root agent without children gets no tool.
func toolsFor(c Caller) []Tool {
	out := []Tool{}
	if c.IsLead {
		out = append(out, leadTools...) // create_task, list_tasks, accept_task, send_back
	}
	if c.HasParent {
		out = append(out, reportTool) // report_done
	}
	if c.IsReviewer {
		out = append(out, reviewTools...) // review_approve, review_reject
	}
	return out
}
```
The new schemas (exact JSON, through the existing `schema`/`str` helpers):
- `report_done`: required `["summary"]`; `summary` stays; `task`: `str("Task-ul raportat, ex. T-3. Intr-un run pe task e implicit task-ul curent; altfel e obligatoriu.")`. Description: `Raporteaza sefului ca ai terminat un task (sau ca esti blocat). Task-ul trece in Review, la reviewer-ul tau daca ai unul.`
- `review_approve`: required `["task"]`; `task`: `str("Task-ul verificat, ex. T-3")`; `note`: `str("Optional: o nota pentru lider")`. Description: `Aproba munca unui agent pe care il verifici. Task-ul trece la liderul care l-a creat, pentru decizia finala.`
- `review_reject`: required `["task", "feedback"]`; `feedback`: `str("Ce e gresit si ce trebuie schimbat, concret")`. Description: `Respinge munca unui agent pe care il verifici, cu feedback concret. Task-ul revine agentului. Dupa 3 respingeri sau trimiteri inapoi, task-ul se blocheaza si decide utilizatorul.`
- In `call`: `report_done` → `ReportDone(c, arg("task"), arg("summary"))`; `review_approve` → `ReviewApprove(c, arg("task"), arg("note"))`; `review_reject` → `ReviewReject(c, arg("task"), arg("feedback"))`.

Produces (in `team`):
- `startRun` builds `Caller` from `roles := store.RolesOf(a, agents)`: `IsLead: roles.IsLead, HasParent: !roles.IsRoot, IsReviewer: roles.IsReviewer`.
- Helpers in `tools.go`:
  ```go
  // decider returns the lead that decides a task in Review: the creator, and
  // if it was deleted, the assignee's boss.
  func decider(task store.Task, agents []store.Agent) (store.Agent, bool) {
  	if task.CreatorID != nil {
  		if a, ok := store.FindAgent(agents, *task.CreatorID); ok {
  			return a, true
  		}
  	}
  	if w, ok := store.FindAgent(agents, task.AssigneeID); ok && w.ParentID != nil {
  		return store.FindAgent(agents, *w.ParentID)
  	}
  	return store.Agent{}, false
  }

  // canDecide: accept_task and send_back are allowed to the creator and to any
  // boss of its. Without a creator (deleted), to any boss of the assignee.
  func canDecide(callerID int64, task store.Task, agents []store.Agent) bool {
  	if task.CreatorID != nil {
  		return *task.CreatorID == callerID || store.IsAncestor(callerID, *task.CreatorID, agents)
  	}
  	return store.IsAncestor(callerID, task.AssigneeID, agents)
  }
  ```
- `(*Team) toReview(task *store.Task, assignee store.Agent, agents []store.Agent, headline string) (store.Agent, error)`:
  - the caller has already set `task.Result`; the function sets `Status = review`;
  - if the assignee has a reviewer: `ReviewStage = reviewer`, and the reviewer gets the undelivered note `<headline>. Verifica-l cu review_approve sau review_reject: <result>` (with `clip`);
  - otherwise `ReviewStage = lead`, and the decider gets the undelivered note `<headline> (review): <result>` (with `clip`);
  - without a decider: the assignee gets in its thread the delivered note `Nu are cine sa verifice <T-x>: agentul nu are sef. Leaga-l de un lider pe canvas.`;
  - saves, emits `task` and returns the notified agent (zero if none).
- `(*Team) afterDone(task store.Task) error`, called after any move to Done (accept by a lead and, in Task 4, accept by the user):
  ```go
  // afterDone: when the last subtask of a task reaches Done, the assignee of
  // the parent task (the sub-lead) is woken to report upward.
  func (t *Team) afterDone(task store.Task) error {
  	if task.ParentTaskID == nil {
  		return nil
  	}
  	parent, err := t.st.GetTask(*task.ParentTaskID)
  	if err != nil || parent.Status != store.StatusInProgress {
  		return err
  	}
  	subs, err := t.st.Subtasks(parent.ID)
  	if err != nil {
  		return err
  	}
  	for _, s := range subs {
  		if s.Status != store.StatusDone {
  			return nil
  		}
  	}
  	// if the sub-lead is working on the parent right now, the end of its run
  	// moves the task to Review; an extra notification would get in the way
  	t.mu.Lock()
  	ar, busy := t.active[parent.AssigneeID]
  	t.mu.Unlock()
  	if busy && ar.taskID == parent.ID {
  		return nil
  	}
  	text := fmt.Sprintf("Toate sub-task-urile pentru %s sunt gata. Verifica rezultatul si raporteaza cu report_done(task: %q, summary).", parent.Ref(), parent.Ref())
  	return t.note(parent.ProjectID, parent.AssigneeID, text, false)
  }
  ```

**The tools' rules** (each revalidates from the DB: `agents, _ := t.st.ListAgents(c.ProjectID)`; the flags in `Caller` serve only for the tool list):
- **`CreateTask`**:
  - `children := store.Children(c.AgentID, agents)`; empty list → error `doar un lider (un agent cu echipa directa) poate crea task-uri`;
  - the assignee, looked up with `FindAgentByName`, must be in `children`. Otherwise error `"<nume>" nu e in echipa ta directa. Echipa ta directa: A, B` (`%q`, the names in the order from `children`);
  - `CreatorID = &c.AgentID`;
  - `ParentTaskID`:
    - `c.TaskID` if non-zero;
    - otherwise, if the caller has exactly one assigned `in_progress` task, that one (see "Ambiguities");
    - otherwise nil.
  - The notes and the answer stay as now.
- **`ReportDone(c, ref, summary)`**:
  - caller without a boss in the DB → error `raportezi direct utilizatorului: scrie rezumatul in raspuns, fara report_done`;
  - empty `summary` → `summary e obligatoriu`;
  - the task: empty `ref` and `c.TaskID == 0` → error `spune pentru ce task raportezi: report_done(task: "T-3", summary)`. Empty `ref` → `GetTask(c.TaskID)`. Otherwise `findTask(ref)`;
  - the task must be assigned to the caller (`<T-x> nu e asignat tie`) and `in_progress` (`<T-x> nu mai e in lucru (status <s>)`);
  - unfinished subtasks → error `<T-x> mai are sub-task-uri deschise: T-5, T-6. Raporteaza dupa ce sunt gata.`;
  - `task.Result = summary`, then `who := t.toReview(&task, worker, agents, "<Worker> a terminat <T-x>")`. The note in the worker's thread: `A raportat <T-x>` (delivered). `Kick`;
  - answer: `<T-x> e in Review. <who.Name> va verifica.`, or `<T-x> e in Review.` if `who` does not exist.
- **`ReviewApprove(c, ref, note)`**:
  - the assignee must have `ReviewerID == c.AgentID`, otherwise `nu verifici munca lui <Asignat>`;
  - the task must be in `review` with `stage=reviewer`, otherwise `<T-x> nu asteapta review (status <s>)`;
  - `ReviewStage = lead`, save;
  - the decider gets the undelivered note `<Rev> a aprobat <T-x> lucrat de <Asignat> (review): <result>`, plus ` Nota: <note>` if it exists (with `clip`);
  - the reviewer gets in its thread the delivered note `A aprobat <T-x>`. `Kick`;
  - answer: `<T-x> a trecut la <Decident> pentru decizie.`
- **`ReviewReject(c, ref, feedback)`**:
  - the same checks as for approve; empty feedback → `feedback e obligatoriu: spune concret ce trebuie schimbat`;
  - `SendBacks++`, `Feedback = feedback`, `ReviewStage = ""`;
  - at `SendBacks >= MaxSendBacks`:
    - `blocked`;
    - delivered notes in the thread of the reviewer and of the decider: `<T-x> e blocat dupa 3 respingeri sau trimiteri inapoi. Decide utilizatorul.`;
    - the answer is the same text as for `send_back`.
  - otherwise:
    - `queued`;
    - delivered note to the assignee: `<T-x> respins la review de <Rev>: <feedback>`;
    - delivered note to the reviewer: `A respins <T-x>: <feedback>`;
    - `Kick`;
    - answer: `<T-x> trimis inapoi lui <Asignat> (n/3).`
- **`AcceptTask`**:
  - `canDecide` false → error `doar liderul care a creat <T-x> (sau un sef de-al lui) decide`;
  - `review` with `stage=reviewer` → error `<T-x> e inca la review la <Reviewer>`;
  - only `review` with `stage=lead`, or `blocked` is accepted (the existing message for other statuses);
  - after `Done`, `ReviewStage = ""`, the note as now, then `t.afterDone(task)` and `t.Kick(c.ProjectID)`.
- **`SendBack`**:
  - the same `canDecide` check;
  - only `review` with `stage=lead`. With `stage=reviewer` → the same error as for accept;
  - `ReviewStage = ""`; the rest stays as now.
- `ListTasks` does not change. `workerNames` is deleted.
- `recordOutcome` (in `run.go`), for the tasks still `in_progress` at the end:
  - `RunStopped` → `queued`, as now;
  - `RunFailed` → `review` with `stage=lead`, `Result = "run esuat: ..."`; undelivered note to `decider` (the existing text `Run-ul lui ... a esuat: ...`);
  - otherwise → `task.Result = strings.TrimSpace(o.Result)` and `t.toReview(&task, a, agents, "<Nume> a terminat <T-x> fara report_done")`.

  `st.Lead` is no longer used in `tools.go` nor in `recordOutcome`.

- [ ] **Step 1: mcp tests (`server_test.go`)**

- `fakeBackend`: `ReportDone(c, task, summary)` records `"report_done|"+task+"|"+summary`; `ReviewApprove` → `"review_approve|"+task+"|"+note`; `ReviewReject` → `"review_reject|"+task+"|"+feedback`.
- `setup`, callers:
  ```go
  "lead":     {ProjectID: 1, AgentID: 1, IsLead: true},
  "worker":   {ProjectID: 1, AgentID: 2, TaskID: 5, HasParent: true},
  "sublead":  {ProjectID: 1, AgentID: 3, IsLead: true, HasParent: true},
  "reviewer": {ProjectID: 1, AgentID: 4, HasParent: true, IsReviewer: true},
  "solo":     {ProjectID: 1, AgentID: 5},
  ```
- `TestToolsListByRole` expects exactly:
  - `lead`: `create_task,list_tasks,accept_task,send_back`
  - `worker`: `report_done`
  - `sublead`: `create_task,list_tasks,accept_task,send_back,report_done`
  - `reviewer`: `report_done,review_approve,review_reject`
  - `solo`: empty string, and `result.tools` is an empty JSON array (`[]`), not `null`.
- `TestCallReportDoneWithTask`: `{"name":"report_done","arguments":{"task":"T-4","summary":"gata"}}` on `sublead` → the call `report_done|T-4|gata`.
- `TestCallReviewTools`: on `reviewer`, `review_approve` with `{"task":3,"note":"ok"}` → `review_approve|3|ok`; `review_reject` with `{"task":"T-3","feedback":"lipsesc teste"}` → `review_reject|T-3|lipsesc teste`.
- `TestWorkerCannotReview`: `worker` calls `review_approve` → `isError` and `nu e disponibil`, and the backend is not called.

- [ ] **Step 2: team tests**

`fake_test.go`:
- `leadCaller()` → `mcp.Caller{ProjectID, AgentID: lead, IsLead: true}`;
- `workerCaller(a, taskID)` → `{..., TaskID: taskID, HasParent: true}`;
- `f.task` sets `CreatorID: &f.lead.ID` at creation and, if `status == store.StatusReview`, `ReviewStage = store.StageLead` before `SaveTask`.

Existing tests updated in `tools_test.go`: all the calls become `ReportDone(c, "", summary)`. In `TestReportDoneErrors`, the "lead" case expects the error `raportezi direct utilizatorului`. In `reconcile_test.go`, `TestFullFlow` uses `ReportDone(f.caller(t, rook1), "", "A e gata")`. The expected texts stay the same (`T-1 e in Review. Lead va verifica.`, `Rook a terminat T-1 (review): A e gata`, `Rook a terminat T-3 fara report_done (review): C e gata`).

New tests in `tools_test.go`:

```go
func TestCreateTaskDirectReportsOnly(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	_, err := f.tm.CreateTask(f.leadCaller(), "A", "", "Wes")
	if err == nil || !strings.Contains(err.Error(), `"Wes" nu e in echipa ta directa. Echipa ta directa: Rook, Vera, Sub`) {
		t.Fatalf("worker indirect: %v", err)
	}
	// old flag: Rook was a lead when the run started, but now has no children
	stale := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.CreateTask(stale, "A", "", "Vera"); err == nil || !strings.Contains(err.Error(), "doar un lider") {
		t.Fatalf("lider fara copii: %v", err)
	}
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true, TaskID: parent.ID}
	if _, err := f.tm.CreateTask(sc, "Parser", "", "wes"); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 2, store.StatusQueued)
	if got.AssigneeID != wes.ID || *got.CreatorID != sub.ID || got.ParentTaskID == nil || *got.ParentTaskID != parent.ID {
		t.Fatalf("sub-task: %+v", got)
	}
	// notifications run (without a task), but with a single task in progress: still its subtask
	sc.TaskID = 0
	f.tm.CreateTask(sc, "Lexer", "", "Wes")
	if got := f.wantStatus(t, 3, store.StatusQueued); got.ParentTaskID == nil || *got.ParentTaskID != parent.ID {
		t.Fatalf("T-3 parinte: %+v", got.ParentTaskID)
	}
}

func TestReportDoneTaskParam(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	child := store.Task{ProjectID: f.p.ID, Title: "Parser", AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	f.st.CreateTask(&child)
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true} // notifications run
	errs := map[string]string{"": "spune pentru ce task", "T-1": "mai are sub-task-uri deschise: T-2", "T-2": "nu e asignat tie"}
	for ref, want := range errs {
		if _, err := f.tm.ReportDone(sc, ref, "x"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ref %q: %v, vreau %q", ref, err, want)
		}
	}
	child.Status = store.StatusDone
	f.st.SaveTask(&child)
	text, err := f.tm.ReportDone(sc, "t-1", "Import gata")
	if err != nil || text != "T-1 e in Review. Lead va verifica." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageLead || got.Result != "Import gata" {
		t.Fatalf("T-1: %+v", got)
	}
}

func TestReviewApproveAndReject(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	text, err := f.tm.ReportDone(f.workerCaller(f.rook, task.ID), "", "A e gata")
	if err != nil || text != "T-1 e in Review. Vera va verifica." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageReviewer {
		t.Fatalf("stage = %q", got.ReviewStage)
	}
	pending, _ := f.st.Undelivered(f.vera.ID)
	if len(pending) != 1 || pending[0].Text != "Rook a terminat T-1. Verifica-l cu review_approve sau review_reject: A e gata" {
		t.Fatalf("notificari Vera: %+v", pending)
	}
	if p, _ := f.st.Undelivered(f.lead.ID); len(p) != 0 {
		t.Fatal("lead-ul nu trebuie notificat inainte de review")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err == nil || !strings.Contains(err.Error(), "inca la review la Vera") {
		t.Fatalf("accept inainte de review: %v", err)
	}
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	other := mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, IsLead: true, IsReviewer: true}
	if _, err := f.tm.ReviewApprove(other, "T-1", ""); err == nil || !strings.Contains(err.Error(), "nu verifici munca lui Rook") {
		t.Fatalf("alt reviewer: %v", err)
	}
	if _, err := f.tm.ReviewReject(vc, "T-1", "  "); err == nil {
		t.Fatal("feedback gol trebuia refuzat")
	}

	text, err = f.tm.ReviewReject(vc, "T-1", "Lipsesc testele")
	if err != nil || text != "T-1 trimis inapoi lui Rook (1/3)." {
		t.Fatalf("reject: %q %v", text, err)
	}
	got := f.wantStatus(t, 1, store.StatusQueued)
	if got.Feedback != "Lipsesc testele" || got.SendBacks != 1 || got.ReviewStage != store.StageNone {
		t.Fatalf("dupa reject: %+v", got)
	}
	if !f.hasMessage(f.rook.ID, "T-1 respins la review de Vera: Lipsesc testele") {
		t.Fatal("Rook trebuie sa vada respingerea")
	}

	got.Status, got.ReviewStage = store.StatusReview, store.StageReviewer
	f.st.SaveTask(&got)
	text, err = f.tm.ReviewApprove(vc, "T-1", "arata bine")
	if err != nil || text != "T-1 a trecut la Lead pentru decizie." {
		t.Fatalf("approve: %q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageLead {
		t.Fatalf("stage dupa approve = %q", got.ReviewStage)
	}
	pending, _ = f.st.Undelivered(f.lead.ID)
	last := pending[len(pending)-1].Text
	if !strings.HasPrefix(last, "Vera a aprobat T-1 lucrat de Rook (review): A e gata") || !strings.HasSuffix(last, "Nota: arata bine") {
		t.Fatalf("notificare lead: %q", last)
	}
	if _, err := f.tm.ReviewApprove(vc, "T-1", ""); err == nil {
		t.Fatal("a doua aprobare trebuia refuzata")
	}
}

func TestReviewRejectBlocksAtThree(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "A", f.rook, store.StatusReview)
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	for i := 1; i <= 3; i++ {
		task, _ = f.st.GetTask(task.ID)
		task.Status, task.ReviewStage = store.StatusReview, store.StageReviewer
		f.st.SaveTask(&task)
		if _, err := f.tm.ReviewReject(vc, "T-1", "tot nu"); err != nil {
			t.Fatal(err)
		}
	}
	f.wantStatus(t, 1, store.StatusBlocked)
	if !f.hasMessage(f.lead.ID, "T-1 e blocat dupa 3 respingeri sau trimiteri inapoi") {
		t.Fatal("decidentul trebuie anuntat de blocare")
	}
}

func TestAcceptOnlyByCreatorOrAncestor(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: wes.ID, CreatorID: &sub.ID}
	f.st.CreateTask(&task)
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	stranger := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.AcceptTask(stranger, "T-1", ""); err == nil || !strings.Contains(err.Error(), "doar liderul care a creat T-1") {
		t.Fatalf("accept strain: %v", err)
	}
	if _, err := f.tm.SendBack(stranger, "T-1", "x"); err == nil {
		t.Fatal("send_back strain trebuia refuzat")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err != nil {
		t.Fatalf("stramosul creatorului: %v", err)
	}
}

func TestAcceptWithoutCreatorByAncestor(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: wes.ID, CreatorID: &sub.ID}
	f.st.CreateTask(&task)
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	if err := f.st.DeleteAgent(sub.ID); err != nil { // Wes goes to Lead, creator_id becomes NULL
		t.Fatal(err)
	}
	stranger := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.AcceptTask(stranger, "T-1", ""); err == nil {
		t.Fatal("Rook nu e sef al lui Wes")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err != nil {
		t.Fatalf("seful asignatului: %v", err)
	}
}

func TestSubtaskAcceptNotifiesParentAssignee(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	for _, title := range []string{"A", "B"} {
		c := store.Task{ProjectID: f.p.ID, Title: title, AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
		f.st.CreateTask(&c)
		c.Status, c.ReviewStage = store.StatusReview, store.StageLead
		f.st.SaveTask(&c)
	}
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true}
	f.tm.AcceptTask(sc, "T-2", "")
	if f.hasMessage(sub.ID, "Toate sub-task-urile") {
		t.Fatal("T-3 e inca deschis: prea devreme")
	}
	f.tm.AcceptTask(sc, "T-3", "")
	pending, _ := f.st.Undelivered(sub.ID)
	if len(pending) != 1 || !strings.HasPrefix(pending[0].Text, "Toate sub-task-urile pentru T-1 sunt gata.") {
		t.Fatalf("notificare sub-lider: %+v", pending)
	}
}
```
(`tools_test.go` now also imports `foreman/internal/mcp`.)

- [ ] **Step 3: Implementation** according to Interfaces and rules.
- [ ] **Step 4: Verification and commit**

`go test -race ./internal/mcp/ ./internal/team/`, then the Standard verification.

```bash
git add internal/mcp/server.go internal/mcp/tools.go internal/mcp/server_test.go internal/team/tools.go internal/team/run.go internal/team/fake_test.go internal/team/tools_test.go internal/team/reconcile_test.go
git commit -m "mcp + team: tools by roles, review and subtasks"
```

---

### Task 4: team scheduler (generalized Reconcile, subtasks at the end of a run, roots without limit)

**Files:** `internal/team/reconcile.go`, `internal/team/run.go` (`recordOutcome`), `internal/team/graph_test.go`, `internal/team/reconcile_test.go`

**Interfaces:**

Consumes: `turnContext`, `subtaskLines`, `texts` (Task 2); `decider`, `toReview`, `afterDone` (Task 3); `store.Subtasks`, `Requeue*` (Task 1).

Produces:
- generalized `Reconcile(projectID int64) error` (the code below).
- `recordOutcome` keeps in progress the tasks with open subtasks.
- `UserMessage` sends the copy to the agent's **boss** (not to the lead); a root produces no copy.
- `resolveBlocked` notifies `decider(task)` (not the lead) and, at accept, calls `t.afterDone(task)`.
- `wakeLeadForDecisions` becomes `wakeForDecisions(projectID int64) error`: it notifies each agent that has something to decide.
- `startFailed(p store.Project, notify, a store.Agent, cause error) error` keeps its signature; `notify` = the first root (`agents[0]`).
- After this task, `st.Lead` and `store.PositionLead`/`PositionWorker` are no longer used in `internal/team`.

- [ ] **Step 1: Tests (`graph_test.go`)**

```go
func TestGraphFullFlow(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	rev := f.agent(t, "Rev", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, &rev)
	ok := func(sid string) runner.Outcome { return runner.Outcome{Status: "done", SessionID: sid, Result: "ok"} }

	// 1. user -> coordinator -> T-1 for the sub-lead
	f.tm.UserMessage(f.lead.ID, "Fa importul", nil)
	mustReconcile(t, f)
	lead1 := f.fs.last(t, f.lead)
	if _, err := f.tm.CreateTask(f.caller(t, lead1), "Import", "", "Sub"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(lead1.ID, ok("s-lead"))

	// 2. the sub-lead splits T-1 into T-2 for Wes and stops without report_done
	mustReconcile(t, f)
	sub1 := f.fs.last(t, sub)
	sc := f.caller(t, sub1)
	if !sc.IsLead || !sc.HasParent || sc.IsReviewer || !strings.Contains(turn(sub1), "Task T-1: Import") {
		t.Fatalf("sub1: %+v\n%s", sc, turn(sub1))
	}
	if _, err := f.tm.CreateTask(sc, "Parser", "", "Wes"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(sub1.ID, runner.Outcome{Status: "done", SessionID: "s-sub", Result: "Am delegat."})
	f.wantStatus(t, 1, store.StatusInProgress) // waits for T-2, does not go to review
	if !f.hasMessage(sub.ID, "T-1 asteapta sub-task-urile: T-2.") {
		t.Fatal("lipseste nota de asteptare")
	}

	// 3. Wes reports: T-2 goes to Rev
	mustReconcile(t, f)
	wes1 := f.fs.last(t, wes)
	if _, err := f.tm.ReportDone(f.caller(t, wes1), "", "Parser gata"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(wes1.ID, ok("s-wes"))

	// 4. Rev is woken with a notifications run and approves
	mustReconcile(t, f)
	rev1 := f.fs.last(t, rev)
	rc := f.caller(t, rev1)
	if !rc.IsReviewer || rc.IsLead || !strings.Contains(turn(rev1), "Revizuiesti munca lui: Wes") ||
		!strings.Contains(turn(rev1), "Wes a terminat T-2. Verifica-l") {
		t.Fatalf("rev1: %+v\n%s", rc, turn(rev1))
	}
	if _, err := f.tm.ReviewApprove(rc, "T-2", ""); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(rev1.ID, ok("s-rev"))

	// 5. Sub accepts T-2 and receives "all done"
	mustReconcile(t, f)
	sub2 := f.fs.last(t, sub)
	if sub2.ID == sub1.ID || !strings.Contains(turn(sub2), "Rev a aprobat T-2 lucrat de Wes") {
		t.Fatalf("sub2:\n%s", turn(sub2))
	}
	if _, err := f.tm.AcceptTask(f.caller(t, sub2), "T-2", ""); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(sub2.ID, ok("s-sub"))
	mustReconcile(t, f)
	sub3 := f.fs.last(t, sub)
	got := turn(sub3)
	if !strings.Contains(got, "Toate sub-task-urile pentru T-1 sunt gata.") ||
		!strings.Contains(got, "Task-urile tale deschise:\n- T-1: Import (sub-task-uri gata: 1 din 1)") {
		t.Fatalf("sub3:\n%s", got)
	}
	if _, err := f.tm.ReportDone(f.caller(t, sub3), "", "x"); err == nil {
		t.Fatal("in run de notificari, task-ul e obligatoriu")
	}
	if _, err := f.tm.ReportDone(f.caller(t, sub3), "T-1", "Import gata"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(sub3.ID, ok("s-sub"))

	// 6. the coordinator accepts T-1
	mustReconcile(t, f)
	lead2 := f.fs.last(t, f.lead)
	if !strings.Contains(turn(lead2), "Sub a terminat T-1 (review): Import gata") {
		t.Fatalf("lead2:\n%s", turn(lead2))
	}
	if _, err := f.tm.AcceptTask(f.caller(t, lead2), "T-1", ""); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusDone)
	f.wantStatus(t, 2, store.StatusDone)
}

func TestCreateTaskRefusedOutsideDirectTeamInRun(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	f.agent(t, "Wes", &sub, nil)
	f.tm.UserMessage(f.lead.ID, "Fa importul", nil)
	mustReconcile(t, f)
	if _, err := f.tm.CreateTask(f.caller(t, f.fs.last(t, f.lead)), "A", "", "Wes"); err == nil {
		t.Fatal("coordonatorul nu poate da task direct lui Wes")
	}
}

func TestStopKeepsWaitingParentTask(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	child := store.Task{ProjectID: f.p.ID, Title: "Parser", AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	f.st.CreateTask(&child)
	mustReconcile(t, f) // Wes starts on T-2
	if err := f.tm.Stop(f.p.ID); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusInProgress)
	f.wantStatus(t, 2, store.StatusQueued)
	f.fs.finish(f.fs.last(t, wes).ID, runner.Outcome{Status: "stopped"})
	f.tm.Resume(f.p.ID)
	mustReconcile(t, f)
	for _, s := range f.fs.specs {
		if s.Key == fmt.Sprintf("agent-%d", sub.ID) {
			t.Fatal("sub-liderul nu trebuie repornit pe T-1 cat timp T-2 e deschis")
		}
	}
	if err := f.tm.Recover(); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusInProgress)
}

func TestRootsIgnoreMaxParallel(t *testing.T) {
	f := setup(t)
	f.p.MaxParallel = 1
	f.st.UpdateProject(f.p)
	solo := f.agent(t, "Solo", nil, nil)
	f.tm.UserMessage(f.lead.ID, "salut", nil)
	f.tm.UserMessage(solo.ID, "salut", nil)
	f.task(t, "A", f.rook, store.StatusQueued)
	f.task(t, "B", f.vera, store.StatusQueued)
	mustReconcile(t, f)
	if f.fs.count() != 3 {
		t.Fatalf("run-uri: %d, vreau 3 (doua radacini + un worker)", f.fs.count())
	}
	f.wantStatus(t, 2, store.StatusQueued)
	c := f.caller(t, f.fs.last(t, solo))
	if c.IsLead || c.HasParent || c.IsReviewer {
		t.Fatalf("radacina singura: %+v", c)
	}
	if got := turn(f.fs.last(t, solo)); got != "Notificari:\n- Utilizatorul: salut" {
		t.Fatalf("tura Solo: %q", got)
	}
}

func TestUserMessageCopyGoesToParent(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	f.tm.UserMessage(wes.ID, "ce faci?", nil)
	if !f.hasMessage(sub.ID, "Utilizatorul -> Wes: ce faci?") || f.hasMessage(f.lead.ID, "Utilizatorul -> Wes") {
		t.Fatal("copia trebuie sa ajunga doar la seful direct")
	}
	f.tm.UserMessage(f.lead.ID, "salut", nil)
	if msgs, _ := f.st.ListMessages(f.lead.ID); len(msgs) != 1 {
		t.Fatalf("o radacina nu primeste copie: %+v", msgs)
	}
}

func TestAcceptBlockedSubtaskNotifiesParent(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	child := store.Task{ProjectID: f.p.ID, Title: "Parser", AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	f.st.CreateTask(&child)
	child.Status = store.StatusBlocked
	f.st.SaveTask(&child)
	if err := f.tm.AcceptBlocked(child.ID); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(sub.ID, "Utilizatorul a acceptat T-2.") || !f.hasMessage(sub.ID, "Toate sub-task-urile pentru T-1 sunt gata.") {
		t.Fatal("sub-liderul (creator si asignatul parintelui) trebuie anuntat")
	}
}

func TestResumeWakesReviewer(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "A", f.rook, store.StatusReview)
	task.ReviewStage = store.StageReviewer
	f.st.SaveTask(&task)
	f.tm.Stop(f.p.ID)
	f.tm.Resume(f.p.ID)
	pending, _ := f.st.Undelivered(f.vera.ID)
	if len(pending) != 1 || pending[0].Text != "Echipa a fost repornita. Asteapta decizia ta: T-1." {
		t.Fatalf("Vera: %+v", pending)
	}
	if p, _ := f.st.Undelivered(f.lead.ID); len(p) != 0 {
		t.Fatalf("lead-ul nu are nimic de decis: %+v", p)
	}
}
```
(`graph_test.go` imports `fmt`, `strings`, `testing`, `runner`, `store`.)

The existing tests stay valid (`TestMaxParallel`, `TestUnlimitedParallel`, `TestResumeWakesLeadForReview`, `TestMissingWorkdirPausesProject`, `TestDirectMessageToWorker`, `TestPostMessageToWorker` from web). If one fails, fix the code, not the test.

- [ ] **Step 2: Implementation**

`Reconcile`, exactly:
```go
// Reconcile starts the runs that must be started in the project:
//  1. any idle agent with a task in Queued gets a run on the task,
//     in the order of the number;
//  2. otherwise, an idle agent with undelivered messages gets a notifications run.
// max_parallel applies only to agents that have a boss; the roots talk to the
// user and always start. It is safe to call at any time and any number of times.
func (t *Team) Reconcile(projectID int64) error {
	t.work.Lock()
	defer t.work.Unlock()

	p, err := t.st.GetProject(projectID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // the project was deleted in the meantime
	}
	if err != nil {
		return err
	}
	if p.Paused {
		return nil
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil || len(agents) == 0 {
		return err
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return err
	}
	byID := map[int64]store.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	running := 0
	for _, a := range agents {
		if a.ParentID != nil && t.isActive(a.ID) {
			running++
		}
	}
	full := func(a store.Agent) bool {
		return a.ParentID != nil && p.MaxParallel > 0 && running >= p.MaxParallel
	}
	started := func(a store.Agent) {
		if a.ParentID != nil {
			running++
		}
	}
	notify := agents[0] // the first root: the start errors appear here

	// 1. the tasks in Queued
	hasQueued := map[int64]bool{}
	for i := range tasks {
		task := &tasks[i]
		if task.Status != store.StatusQueued {
			continue
		}
		hasQueued[task.AssigneeID] = true
		a, ok := byID[task.AssigneeID]
		if !ok || t.isActive(a.ID) || full(a) {
			continue
		}
		msgs, err := t.st.Undelivered(a.ID)
		if err != nil {
			return err
		}
		task.Status = store.StatusInProgress
		if err := t.st.SaveTask(task); err != nil {
			return err
		}
		turn := prompt.TaskTurn(t.turnContext(a, agents, tasks, task.ID), *task,
			subtaskLines(task.ID, tasks, byID), t.texts(p.ID, msgs))
		if err := t.startRun(p, a, agents, task.ID, turn); err != nil {
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(task); err != nil {
				return err
			}
			return t.startFailed(p, notify, a, err)
		}
		if err := t.delivered(p.ID, msgs); err != nil {
			return err
		}
		t.emit(p.ID, "task", *task)
		started(a)
	}

	// 2. notifications runs
	for _, a := range agents {
		if t.isActive(a.ID) || hasQueued[a.ID] || full(a) {
			continue
		}
		notes, err := t.st.Undelivered(a.ID)
		if err != nil {
			return err
		}
		if len(notes) == 0 {
			continue
		}
		turn := prompt.NotifyTurn(t.turnContext(a, agents, tasks, 0), t.texts(p.ID, notes))
		if err := t.startRun(p, a, agents, 0, turn); err != nil {
			return t.startFailed(p, notify, a, err)
		}
		if err := t.delivered(p.ID, notes); err != nil {
			return err
		}
		started(a)
	}
	return nil
}
```

`recordOutcome`: after checking that the task is still `in_progress`, before the `switch`:
```go
	subs, err := t.st.Subtasks(task.ID)
	if err != nil {
		return err
	}
	var open []string
	for _, s := range subs {
		if s.Status != store.StatusDone {
			open = append(open, s.Ref())
		}
	}
	// A sub-lead that split the task stops without report_done. The task
	// stays in progress (the run would have ended anyway) until all the
	// subtasks reach Done; then afterDone wakes it.
	if len(open) > 0 {
		if o.Status == store.RunStopped {
			return nil
		}
		return t.note(ar.projectID, a.ID, fmt.Sprintf("%s asteapta sub-task-urile: %s.", task.Ref(), strings.Join(open, ", ")), true)
	}
```

`wakeForDecisions`, exactly:
```go
// wakeForDecisions: at Resume, the notifications delivered to a stopped run
// were lost. Each agent that has something to decide gets a new note:
// the reviewer for the tasks in review, the decider for those at the lead
// or blocked, the sub-lead for a task whose subtasks are done.
func (t *Team) wakeForDecisions(projectID int64) error {
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return err
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return err
	}
	waiting := map[int64][]string{}
	for _, task := range tasks {
		var who int64
		switch {
		case task.Status == store.StatusReview && task.ReviewStage == store.StageReviewer:
			if w, ok := store.FindAgent(agents, task.AssigneeID); ok && w.ReviewerID != nil {
				who = *w.ReviewerID
			}
		case task.Status == store.StatusReview || task.Status == store.StatusBlocked:
			if d, ok := decider(task, agents); ok {
				who = d.ID
			}
		case task.Status == store.StatusInProgress && allSubtasksDone(task.ID, tasks):
			who = task.AssigneeID
		}
		if who != 0 {
			waiting[who] = append(waiting[who], task.Ref())
		}
	}
	for _, a := range agents {
		refs := waiting[a.ID]
		if len(refs) == 0 || t.isActive(a.ID) {
			continue
		}
		pending, err := t.st.Undelivered(a.ID)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			t.note(projectID, a.ID, "Echipa a fost repornita. Asteapta decizia ta: "+strings.Join(refs, ", ")+".", false)
		}
	}
	return nil
}
```
`allSubtasksDone(taskID, tasks) bool` returns true only if there is at least one subtask and all are `done`.

`UserMessage`: if `a.ParentID != nil`, the note `Utilizatorul -> <Nume>: <text>` (with attachments) goes to `*a.ParentID`. `resolveBlocked`: the note goes to `decider(task, agents)`, if it exists; at accept, `ReviewStage = ""`, then `t.afterDone(task)` and `Kick`.

- [ ] **Step 3: Verification and commit**

`go test -race -count=3 ./internal/team/` (three times, to catch races), then the Standard verification. `grep -nE "st\.Lead\(|Position(Lead|Worker)|\.Position\b" internal/team/*.go | grep -v _test.go` must print nothing.

```bash
git add internal/team/reconcile.go internal/team/run.go internal/team/graph_test.go internal/team/reconcile_test.go
git commit -m "team: scheduler generalized for the hierarchy"
```

---

### Task 5: web API (fields, validation, position, prompt-preview) + cleanup of `position`

**Files:** `internal/web/api_agents.go`, `internal/web/api_projects.go`, `internal/web/server.go`, `internal/web/server_test.go`, `internal/web/graph_test.go` (new), `internal/store/agents.go`, `internal/store/projects.go`, `internal/store/store_test.go` (deleting the references to `Position`/`Lead`)

**Interfaces:**

Consumes: `store.LinkError`, `store.RolesOf`, `SetAgentPosition`, `prompt.LinksFor`.

Produces (the API shape, exactly as in the spec):
- `agentInput` gets:
  ```go
  Responsibilities string `json:"responsibilities"`
  ParentID         *int64 `json:"parentId"`   // null or missing = root
  ReviewerID       *int64 `json:"reviewerId"` // null or missing = no reviewer
  ```
  `apply` copies them into the agent and validates `maxLen("responsabilitatile", ..., 2000)`. `PUT /api/agents/{id}` replaces all the editable fields, so the links too. The UI always sends the full body (`agentBody`).
- `fail`: `errors.As(err, &le)` for `store.LinkError` → 400 with `le.Error()`.
- `GET /api/projects/{id}`:
  - each agent: the fields from `store.Agent` (`parentId`, `reviewerId`, `responsibilities`, `posX`, `posY`), plus `isLead`, `isRoot`, `isReviewer` (through `store.Roles` embedded in `agentView`), `status`, `activeRunId`, `currentTask`;
  - each task: `creatorId`, `parentTaskId`, `reviewStage`;
  - `position` no longer appears anywhere.
- `memberBrief` from `GET /api/projects` becomes `{id, name, isLead, isRoot}`.
- `PUT /api/agents/{id}/position` with body `{"x": number, "y": number}`:
  - values outside `[-100000, 100000]` → 400 `pozitie invalida`;
  - nonexistent agent → 404;
  - success → 204, without an SSE event.
- `POST /api/prompt-preview` with body `{projectId, agentId, name, role, background, instructions, doneDef, parentId}`:
  - `agentId` 0 means a new agent;
  - the `position` field is ignored (it no longer exists);
  - a `parentId` from another project → 400 `seful ales nu e in acest proiect`;
  - `a := store.Agent{ID: agentId, ProjectID, Name, Role, ..., ParentID: parentId}` is built and `prompt.System(p, a, prompt.LinksFor(a, agents))` is called. This way, "Reports to" in the editor shows immediately, while lead/reviewer come from the saved links.
- `createAgent` no longer sets `Position`. `deleteAgent`: the 409 message becomes `agentii care au task-uri si ultimul agent din proiect nu pot fi stersi`.
- In `store`:
  - the field `Agent.Position`, the constants `PositionLead`/`PositionWorker` and `Lead()` are deleted;
  - `agentCols` no longer contains `position`;
  - `insertAgent` writes the literal `'worker'` in the `position` column (with the comment `// coloana veche, pastrata doar pentru ca e NOT NULL`);
  - `CreateProject` creates `Agent{ProjectID, Name: "Lead", Role: "Lead", Model: "sonnet"}`.

- [ ] **Step 1: Tests**

`server_test.go`:
- `detail`:
  - `Team` becomes `[]struct{ Name string; IsLead bool \`json:"isLead"\`; IsRoot bool \`json:"isRoot"\` }`;
  - `Agents` loses `Position` and gets `ParentID *int64 \`json:"parentId"\``, `ReviewerID *int64 \`json:"reviewerId"\``, `Responsibilities string`, `IsLead`, `IsRoot`, `IsReviewer`.
- New helper `func (e *env) root(t *testing.T, projectID int64) store.Agent` (the first from `ListAgents`), used instead of `e.st.Lead(...)` in `TestPostMessageToWorker` and `TestDeleteActiveProject409`.
- `TestCreateProjectCreatesLead`: `d.Agents[0].IsRoot && !d.Agents[0].IsLead && d.Agents[0].ParentID == nil`.
- `TestAgentCRUD`: instead of `a.Position != "worker"`, it creates with `"parentId": root.ID` and checks `a.ParentID != nil && *a.ParentID == root.ID`.
- `TestPromptPreview`: body with `"parentId": root.ID` (without `position`); expects `Esti Nova, Frontend Developer, in proiectul ApiUnit. Raportezi lui Lead.`.

`graph_test.go` (new):

```go
package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestAgentLinksValidation(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	path := "/api/projects/" + itoa(p.ID) + "/agents"

	code, raw := e.do(t, "POST", path, map[string]any{"name": "Sub", "model": "haiku", "parentId": root.ID, "responsibilities": "API"})
	var sub store.Agent
	json.Unmarshal(raw, &sub)
	if code != http.StatusCreated || sub.ParentID == nil || *sub.ParentID != root.ID || sub.Responsibilities != "API" {
		t.Fatalf("creare Sub: %d %s", code, raw)
	}
	cycle := map[string]any{"name": "Lead", "model": "sonnet", "parentId": sub.ID}
	if code, raw := e.do(t, "PUT", "/api/agents/"+itoa(root.ID), cycle); code != 400 || !strings.Contains(string(raw), "legatura ar crea un ciclu") {
		t.Fatalf("ciclu: %d %s", code, raw)
	}
	other := e.createProject(t, t.TempDir())
	foreign := map[string]any{"name": "X", "model": "haiku", "parentId": e.root(t, other.ID).ID}
	if code, raw := e.do(t, "POST", path, foreign); code != 400 || !strings.Contains(string(raw), "seful ales nu e in acest proiect") {
		t.Fatalf("sef strain: %d %s", code, raw)
	}
	self := map[string]any{"name": "Sub", "model": "haiku", "parentId": root.ID, "reviewerId": sub.ID}
	if code, raw := e.do(t, "PUT", "/api/agents/"+itoa(sub.ID), self); code != 400 || !strings.Contains(string(raw), "propriul reviewer") {
		t.Fatalf("propriul reviewer: %d %s", code, raw)
	}
	long := map[string]any{"name": "Y", "model": "haiku", "responsibilities": strings.Repeat("x", 2001)}
	if code, _ := e.do(t, "POST", path, long); code != 400 {
		t.Fatalf("responsabilitati prea lungi: %d", code)
	}
	if code, _ := e.do(t, "POST", path, map[string]any{"name": "Solo", "model": "haiku"}); code != 201 {
		t.Fatalf("radacina noua: %d", code)
	}
	d := e.detail(t, p.ID)
	roles := map[string][3]bool{}
	for _, a := range d.Agents {
		roles[a.Name] = [3]bool{a.IsRoot, a.IsLead, a.IsReviewer}
	}
	if roles["Lead"] != [3]bool{true, true, false} || roles["Sub"] != [3]bool{false, false, false} || roles["Solo"] != [3]bool{true, false, false} {
		t.Fatalf("roluri: %+v", roles)
	}
}

func TestProjectDetailShape(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	w := e.addWorker(t, p.ID, "Rook")
	e.st.CreateTask(&store.Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID, CreatorID: &root.ID})
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	body := string(raw)
	for _, want := range []string{`"parentId":null`, `"reviewerId":null`, `"responsibilities":""`, `"posX":null`,
		`"isRoot":true`, `"isLead":true`, `"isReviewer":false`, `"creatorId":` + itoa(root.ID), `"parentTaskId":null`, `"reviewStage":""`} {
		if !strings.Contains(body, want) {
			t.Errorf("lipseste %s", want)
		}
	}
	if strings.Contains(body, `"position"`) {
		t.Error("position nu mai trebuie sa apara")
	}
	_, raw = e.do(t, "GET", "/api/projects", nil)
	if strings.Contains(string(raw), `"position"`) || !strings.Contains(string(raw), `"isRoot":true`) {
		t.Errorf("lista proiecte: %s", raw)
	}
}

func TestAgentPositionEndpoint(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	path := "/api/agents/" + itoa(root.ID) + "/position"
	if code, raw := e.do(t, "PUT", path, map[string]any{"x": 120.5, "y": 80}); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	if a, _ := e.st.GetAgent(root.ID); a.PosX == nil || *a.PosX != 120.5 || *a.PosY != 80 {
		t.Fatalf("pozitie: %+v", a)
	}
	if code, raw := e.do(t, "PUT", path, map[string]any{"x": 1e7, "y": 0}); code != 400 || !strings.Contains(string(raw), "pozitie invalida") {
		t.Fatalf("pozitie mare: %d %s", code, raw)
	}
	if code, _ := e.do(t, "PUT", "/api/agents/9999/position", map[string]any{"x": 1, "y": 1}); code != 404 {
		t.Fatalf("agent inexistent: %d", code)
	}
}

func TestPromptPreviewUsesLinks(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	e.addWorker(t, p.ID, "Rook") // Lead becomes a lead
	preview := func(body map[string]any) string {
		body["projectId"], body["name"] = p.ID, "Nova"
		code, raw := e.do(t, "POST", "/api/prompt-preview", body)
		if code != 200 {
			t.Fatalf("%d %s", code, raw)
		}
		return string(raw)
	}
	if got := preview(map[string]any{"parentId": root.ID}); !strings.Contains(got, "Raportezi lui Lead.") {
		t.Errorf("agent nou sub Lead: %s", got)
	}
	if got := preview(map[string]any{"parentId": nil}); !strings.Contains(got, "Raportezi utilizatorului.") {
		t.Errorf("agent nou radacina: %s", got)
	}
	if got := preview(map[string]any{"agentId": root.ID, "parentId": nil}); !strings.Contains(got, "mcp__team__create_task") {
		t.Errorf("Lead are echipa: %s", got)
	}
}

func TestDeleteAgentReparentsViaAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	mid := e.addWorker(t, p.ID, "Mid")
	leaf := store.Agent{ProjectID: p.ID, Name: "Leaf", Model: "haiku", ParentID: &mid.ID}
	e.st.CreateAgent(&leaf)
	if code, _ := e.do(t, "DELETE", "/api/agents/"+itoa(mid.ID), nil); code != http.StatusNoContent {
		t.Fatalf("stergere: %d", code)
	}
	if a, _ := e.st.GetAgent(leaf.ID); a.ParentID == nil || *a.ParentID != root.ID {
		t.Fatalf("Leaf nu a trecut la Lead: %+v", a.ParentID)
	}
}
```

- [ ] **Step 2: Implementation** according to Interfaces. `agentView`:
  ```go
  type agentView struct {
  	store.Agent
  	store.Roles
  	Status      string      `json:"status"`
  	ActiveRunID string      `json:"activeRunId"`
  	CurrentTask *store.Task `json:"currentTask"`
  }
  ```
  The position handler uses `decode` and `math.Abs(in.X) > 100000 || math.Abs(in.Y) > 100000` → `badRequest("pozitie invalida")`. The route is registered as `mux.HandleFunc("PUT /api/agents/{id}/position", s.setAgentPosition)`.
- [ ] **Step 3: Verification and commit**

`go test -race ./internal/web/ ./internal/store/`, then the Standard verification. `grep -rnE "\.Position\b|Position(Lead|Worker)|\.Lead\(" --include='*.go' internal cmd` must print nothing (`SetAgentPosition` does not match the pattern).

Manual verification, on a binary built in `$UI` (temporary HOME, port 7788, stopped at the end by PID):
```bash
UI=$(mktemp -d); go build -o "$UI/foreman" ./cmd/foreman
HOME="$UI/home" "$UI/foreman" start --port 7788 --no-open & echo $! > "$UI/pid"
curl -s -X POST localhost:7788/api/projects -H 'Content-Type: application/json' -d '{"name":"Test"}'
curl -s -X PUT localhost:7788/api/agents/1/position -H 'Content-Type: application/json' -d '{"x":10,"y":20}' -o /dev/null -w '%{http_code}\n'   # 204
curl -s localhost:7788/api/projects/1 | grep -o '"posX":10'
kill "$(cat "$UI/pid")"
```

```bash
git add internal/web/api_agents.go internal/web/api_projects.go internal/web/server.go internal/web/server_test.go internal/web/graph_test.go internal/store/agents.go internal/store/projects.go internal/store/store_test.go
git commit -m "web: links, canvas position and roles in the API"
```

---

### Task 6: UI — the team canvas in the workspace

**Files:** `internal/web/static/js/canvas.js` (new), `internal/web/static/js/ui.js`, `internal/web/static/js/workspace.js`, `internal/web/static/app.css`

**Interfaces:**

Consumes: `GET /api/projects/{id}` (Task 5), `PUT /api/agents/{id}`, `PUT /api/agents/{id}/position`.

Produces:
- In `ui.js`:
  ```js
  const NS = "http://www.w3.org/2000/svg";
  // svg("g", { class: "node" }, children...) creates an SVG element. Text is
  // set as text, never as HTML.
  export function svg(tag, attrs = {}, ...children) { /* like el(), with createElementNS(NS, tag) and setAttribute for all the attributes */ }

  // kindOf: the avatar color; amber for leads and roots, teal for the rest.
  export const kindOf = (a) => (a && (a.isLead || a.isRoot) ? "lead" : "worker");

  // agentBody: the full body for PUT /api/agents/{id}; patch overrides fields.
  export function agentBody(a, patch = {}) {
    return {
      name: a.name, role: a.role, model: a.model, background: a.background,
      instructions: a.instructions, doneDef: a.doneDef, tools: a.tools,
      responsibilities: a.responsibilities, parentId: a.parentId, reviewerId: a.reviewerId,
      ...patch,
    };
  }
  ```
- `canvas.js`:
  ```js
  // teamCanvas draws the team as a graph: the "Tu" node on top, the agents as nodes,
  // delegations (solid line with an arrow) and reviews (dotted amber line).
  // onSelect(id): click on a node; onEdit(id): double-click; onChanged(): after a
  // change of links (the workspace reloads the project).
  export function teamCanvas({ onSelect, onEdit, onChanged }) {
    return { el, render(project, selectedId), destroy() };
  }
  ```
- The DOM hooks the verification relies on (do not rename them):
  - `.canvas-wrap` (with `tabindex="0"`) contains `.canvas-bar` and `svg.team-canvas`;
  - an agent node is `g.node[data-agent="<id>"]`; the "Tu" node is `g.node-you`; each has `circle.handle`;
  - the visible lines: `path.edge.delegate[data-link="p:<childId>"]` and `path.edge.review[data-link="r:<revieweeId>"]`; over them, the click zones: `path.edge-hit[data-link=...]`. The Tu → root delegations have `data-link="p:<rootId>"`, but **do not** have `edge-hit` (they cannot be deleted);
  - the link menu: `.link-menu` with `button[data-kind="delegate"]`, `button[data-kind="review"]` (missing when the source is "Tu") and `button[data-kind="cancel"]`;
  - the bar: `button.canvas-delete` (disabled without a selected link) and `button.canvas-full-toggle` (the text `Ecran mare` or `Inchide`).

**Requirements and the code for the non-obvious parts:**
- **Dimensions:** node 184×64, "Tu" 64×30, `svg` with a height of 420px (`.canvas-wrap.full`: `position: fixed; inset: 16px`, and `svg` takes the height remaining under the bar).
- **The node's content**, built only with `svg()`:
  - a `rect.card` with `rx=10`;
  - avatar (circle with the initial, class `lead`/`worker` by `kindOf`);
  - the name (`text`);
  - the role and "Ce ia: ..." shortened (`text.sub`). The shortening: over 26 characters, cut and add `...`;
  - the status dot (`circle.status-dot.<status lowercase>`);
  - `circle.handle` with r=6, at the bottom, centered.

  The selected node has the class `selected`.
- **Automatic layout** (only for the agents without `posX`/`posY`):
  ```js
  const NODE_W = 184, NODE_H = 64, YOU_W = 64, YOU_H = 30, TOP = 16, LEVEL = 110;
  function autoLayout(agents, width) {
    const byId = new Map(agents.map((a) => [a.id, a]));
    const depth = (a) => {
      let d = 0, cur = a;
      while (cur.parentId && byId.has(cur.parentId) && d < agents.length) { cur = byId.get(cur.parentId); d++; }
      return d;
    };
    const pos = new Map(), levels = [];
    for (const a of agents) {
      if (a.posX != null && a.posY != null) pos.set(a.id, { x: a.posX, y: a.posY });
      else (levels[depth(a)] ||= []).push(a);
    }
    levels.forEach((list, d) => list.forEach((a, i) => {
      const step = Math.max(NODE_W + 16, width / (list.length + 1));
      pos.set(a.id, { x: step * (i + 1) - NODE_W / 2, y: TOP + YOU_H + 50 + d * LEVEL });
    }));
    return pos;
  }
  ```
  "Tu" sits at `x = width/2 - YOU_W/2`, `y = TOP`. The `viewBox` = the union of the rectangle `[0, 0, width, height]` with the edges of all the nodes plus 24px, with `preserveAspectRatio="xMidYMin meet"`. This way, everything on the canvas stays visible, possibly scaled down. `width`/`height` come from `wrap.clientWidth` and from the height of `svg`; a `ResizeObserver` on `.canvas-wrap` redraws.
- **Coordinates:** the events are converted to SVG coordinates:
  ```js
  function toSvg(e) {
    const pt = svgEl.createSVGPoint();
    pt.x = e.clientX; pt.y = e.clientY;
    return pt.matrixTransform(svgEl.getScreenCTM().inverse());
  }
  ```
- **Lines:** the delegation goes from the bottom middle of the boss (or of "Tu") to the top middle of the child: `M x1 y1 C x1 ym, x2 ym, x2 y2`, with `ym = (y1 + y2) / 2` and `marker-end="url(#arrow)"`. The review anchors on the sides facing each other (top/bottom if `|dy| > |dx|`, otherwise left/right), with the same curve. The marker, in `<defs>`: `marker#arrow` with `viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"` and `path.arrow` `M0 0 L10 5 L0 10 z`.
- **Moving:** `pointerdown` on a node (not on the handle) → `setPointerCapture`, the start position is kept. At `pointermove`, over 4px it becomes a drag: the node moves through `transform` and the lines are redrawn. At `pointerup`:
  - if it was a drag: `PUT /api/agents/{id}/position` with `{x, y}` rounded to integers; on error, `toast` and redraw with the old position;
  - otherwise: `onSelect(id)`.

  `dblclick` on a node → `onEdit(id)`. While a drag is active, `render()` only keeps the new project (`pendingProject`) and draws it at `pointerup`, so that the SSE does not snatch the node out of the hand.
- **Linking:** `pointerdown` on `circle.handle` (`stopPropagation`) starts a temporary line (`pointer-events: none`) that follows the cursor. At `pointerup`, the target is found like this:
  ```js
  const hit = document.elementFromPoint(e.clientX, e.clientY)?.closest("[data-agent]");
  const targetId = hit ? Number(hit.dataset.agent) : null;
  if (targetId && targetId !== sourceId) showMenu(sourceId, targetId, e);
  ```
  `sourceId` is `"you"` for "Tu". The `.link-menu` menu is an HTML `div` positioned absolutely in `.canvas-wrap`, at the cursor. The buttons: `Delegheaza catre <Tinta>` and `Verifica munca lui <Tinta>` (only if the source is not "Tu"), plus `Renunta`. Escape or a click outside closes it.
- **Saving the links** (the same path for the menu and for deletion):
  ```js
  async function saveLinks(target, patch) {
    try {
      await api(`/api/agents/${target.id}`, { method: "PUT", body: agentBody(target, patch) });
    } catch (err) {
      toast(err.message); // e.g. "legatura ar crea un ciclu"
    }
    await onChanged(); // also on error: we redraw the real state
  }
  // Delegate: patch = { parentId: sourceId === "you" ? null : sourceId }
  // Verify:   patch = { reviewerId: sourceId }
  ```
- **Selecting and deleting a link:** click on `path.edge-hit` → `selectedLink = data-link`. The line gets the class `selected`, and `button.canvas-delete` becomes active. Delete or Backspace (on `.canvas-wrap`, which has focus), or the button, deletes the link:
  - `p:<id>` → `saveLinks(agent, { parentId: null })` (the target becomes a root);
  - `r:<id>` → `saveLinks(agent, { reviewerId: null })`.

  Click on the background deselects.
- **Full screen:** `button.canvas-full-toggle` toggles the class `full` on `.canvas-wrap`; Escape closes. The redraw comes from `ResizeObserver`.
- **Integration in `workspace.js`:**
  - `team` (the card grid) is replaced with `canvas.el`. `renderTeam()` becomes `canvas.render(state.project, state.selected)`;
  - `onSelect` = `select`; `onEdit` = `location.hash = \`#/p/${projectId}/agent/${id}\``; `onChanged` = `reload`;
  - the section's hint: `Trage de ● ca sa legi agentii. Dublu-click deschide editorul.` The legend in `.canvas-bar`: `Delegare` (solid line) and `Review` (dotted line);
  - `memberCard` is deleted; `avatar(a.name, a.position, ...)` becomes `avatar(a.name, kindOf(a), ...)` throughout the file;
  - `canvas.destroy()` goes into the cleanup function.
- **CSS:**
  - `.canvas-wrap` (relative, border `--line`, background `--panel`), `.canvas-wrap svg` (`display:block; width:100%; height:420px; touch-action:none; user-select:none`);
  - `.canvas-wrap.full` (fixed, `inset:16px`, `z-index:20`, background `--bg`);
  - `.node .card` (fill `--card-2`, stroke `--line-2`), `.node.selected .card` (stroke `--amber`, fill `--amber-bg`), `.node text` (fill `--text`), `.node text.sub` (fill `--muted`, 11px);
  - `.handle` (fill `--muted`, `cursor: crosshair`, amber on hover);
  - `.edge` (`fill:none; stroke-width:1.6`), `.edge.delegate` (stroke `--muted`), `.edge.review` (stroke `--amber`, `stroke-dasharray: 5 4`), `.edge.selected` (`stroke-width:3`), `.edge-hit` (`stroke: transparent; stroke-width:12; pointer-events: stroke; cursor:pointer`), `.arrow` (fill `--muted`);
  - `.status-dot` on `working`/`queued`/`idle`, with the colors from `.dot`;
  - `.link-menu` (small card, buttons in a column).

  Delete the classes that are no longer used: `.team`, `.team-workers`, `.member-cell`, `.member`, `.member-body`, `.edit-link`. Keep `.member-name`, `.status`, `.dot`, `.tag`.

- [ ] **Step 1: Syntax**

```bash
for f in internal/web/static/js/*.js; do cp "$f" "$UI/check.mjs"; node --check "$UI/check.mjs" || echo "EROARE $f"; done
```
No `EROARE` line must appear.

- [ ] **Step 2: Measurements and screenshots through headless Chrome (CDP)**

Start the server and Chrome (both stopped at the end by PID):
```bash
UI=$(mktemp -d); go build -o "$UI/foreman" ./cmd/foreman
HOME="$UI/home" "$UI/foreman" start --port 7788 --no-open > "$UI/server.log" 2>&1 & echo $! > "$UI/server.pid"
CHROME="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
"$CHROME" --headless=new --remote-debugging-port=9333 --user-data-dir="$UI/chrome" --no-first-run --hide-scrollbars about:blank > /dev/null 2>&1 & echo $! > "$UI/chrome.pid"
until curl -s 127.0.0.1:9333/json/version > /dev/null; do sleep 0.2; done
```
**Do not** use `--screenshot` with `--virtual-time-budget`: the SSE keeps the page busy and the command hangs.

`$UI/cdp.mjs` (Node 22: global `fetch` and `WebSocket`, no packages):
```js
import fs from "node:fs";

export async function connect(port) {
  const pages = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
  const ws = new WebSocket(pages.find((p) => p.type === "page").webSocketDebuggerUrl);
  await new Promise((r) => ws.addEventListener("open", r, { once: true }));
  let seq = 0;
  const waiting = new Map();
  ws.addEventListener("message", (e) => {
    const m = JSON.parse(e.data);
    if (m.id && waiting.has(m.id)) { waiting.get(m.id)(m); waiting.delete(m.id); }
  });
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq;
    waiting.set(id, (m) => (m.error ? reject(new Error(method + ": " + JSON.stringify(m.error))) : resolve(m.result)));
    ws.send(JSON.stringify({ id, method, params }));
  });
  const evaluate = async (expr) => {
    const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(expr + ": " + JSON.stringify(r.exceptionDetails));
    return r.result.value;
  };
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const waitFor = async (expr, ms = 10000) => {
    const end = Date.now() + ms;
    while (Date.now() < end) { if (await evaluate(expr)) return; await sleep(150); }
    throw new Error("timeout: " + expr);
  };
  const viewport = (width, height) => send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  const shot = async (file) => fs.writeFileSync(file, Buffer.from((await send("Page.captureScreenshot", { format: "png" })).data, "base64"));
  const mouse = (type, x, y) => send("Input.dispatchMouseEvent", {
    type, x, y, button: "left", buttons: type === "mouseReleased" ? 0 : 1, clickCount: type === "mouseMoved" ? 0 : 1,
  });
  const drag = async (from, to) => {
    await mouse("mouseMoved", from.x, from.y);
    await mouse("mousePressed", from.x, from.y);
    for (let i = 1; i <= 8; i++) await mouse("mouseMoved", from.x + ((to.x - from.x) * i) / 8, from.y + ((to.y - from.y) * i) / 8);
    await mouse("mouseReleased", to.x, to.y);
  };
  const click = async (p) => { await mouse("mousePressed", p.x, p.y); await mouse("mouseReleased", p.x, p.y); };
  // the center of an element, in screen coordinates
  const center = (sel) => evaluate(`(() => { const b = document.querySelector(${JSON.stringify(sel)}).getBoundingClientRect(); return { x: b.x + b.width / 2, y: b.y + b.height / 2 }; })()`);
  return { send, evaluate, waitFor, viewport, shot, drag, click, center, sleep, close: () => ws.close() };
}

// api: JSON calls to the test server
export async function call(method, path, body) {
  const res = await fetch("http://127.0.0.1:7788" + path, {
    method, headers: { "Content-Type": "application/json" }, body: body && JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`);
  return text ? JSON.parse(text) : null;
}
```

`$UI/canvas-check.mjs` does, in order, and stops at the first deviation (`throw`):
1. **Data:**
   - `POST /api/projects {name:"Canvas"}`; `coord` = the first agent (the default root, named `Lead`);
   - the new agents, all `model:"haiku"`, `role:"Dev"`, `responsibilities:"fisiere <nume>"`: `Sub` (parent `coord`), `Rev` (parent `coord`), `Wes` (parent `Sub`);
   - `PUT` on `Wes` with `agentBody` + `reviewerId: Rev`;
   - `agentBody` is copied into the script.
2. **For each viewport** `[1440, 900]` and `[1280, 720]`:
   - `viewport(w, h)`, then `Page.navigate` to `http://127.0.0.1:7788/#/p/<id>`;
   - `waitFor` until 4 `.canvas-wrap [data-agent]` exist;
   - measure with `evaluate` and check:
     - `svg` has a height between 380 and 460, a width ≥ 300 and `top < innerHeight`;
     - the 4 node rectangles are inside the `svg` rectangle and do not overlap two by two;
     - `.edge.delegate` = 4 (Tu→Coord, Coord→Sub, Coord→Rev, Sub→Wes) and `.edge.review` = 1;
     - `.composer textarea` has `top ≥ 0` and `bottom ≤ innerHeight` (the chat stays visible);
     - `document.documentElement.scrollWidth ≤ innerWidth`;
   - `shot("$UI/ws-<w>x<h>.png")`.
3. **Moving** (at 1440×900):
   - `drag` from the center of `Wes` by (+60, +30);
   - `waitFor` through `call("GET", ...)` until `Wes.posX != null`;
   - after `reload`, the node is still at the new position (±2px compared to the measurement before the reload).
4. **New review:**
   - `drag` from `[data-agent="<Rev>"] .handle` to the center of `Sub`;
   - `waitFor(".link-menu")` and click on `button[data-kind="review"]`;
   - API: `Sub.reviewerId === Rev.id`; `.edge.review` = 2.
5. **Cycle:**
   - `drag` from the handle of `Wes` to `Coord`, click on `button[data-kind="delegate"]`;
   - `waitFor` `#toast` to be visible and to contain `legatura ar crea un ciclu`;
   - API: `Coord.parentId === null`.
6. **Deleting a link:**
   - compute the middle of `path.edge-hit[data-link="r:<Wes>"]` in screen coordinates:
     ```js
     (() => { const p = document.querySelector('path.edge-hit[data-link="r:WES"]'); const m = p.getPointAtLength(p.getTotalLength() / 2);
       const s = new DOMPoint(m.x, m.y).matrixTransform(p.getScreenCTM()); return { x: s.x, y: s.y }; })()
     ```
     (with `WES` replaced by the id);
   - `click` there, then `Input.dispatchKeyEvent` `keyDown`/`keyUp` with `key:"Delete", code:"Delete", windowsVirtualKeyCode:46`;
   - API: `Wes.reviewerId === null`.
7. **From "Tu":**
   - `drag` from `.node-you .handle` to `Sub`, then `delegate`;
   - API: `Sub.parentId === null`;
   - `.edge.delegate[data-link="p:<Sub>"]` exists.
8. **Click and double-click:**
   - a single click on `Rev` → `.console-head` contains `Rev`;
   - double-click on `Coord` (two press/release pairs, the second with `clickCount: 2`) → `location.hash` becomes `#/p/<id>/agent/<Coord>`;
   - `Page.navigate` back.
9. **Full screen:**
   - click on `.canvas-full-toggle` → `svg` has a width ≥ `innerWidth - 60` and a height ≥ `innerHeight - 120`;
   - `shot("$UI/full.png")`;
   - `keyDown Escape` → the height goes back to 420 ± 2.
10. Prints the measurements (JSON) and `OK`.

Run `node "$UI/canvas-check.mjs"`, then open each PNG with Read and describe in the report what is seen: nodes, lines, arrows, chat, overlaps. Do not state anything that does not appear in the measurements or in the images. At the end:
```bash
kill "$(cat "$UI/chrome.pid")" "$(cat "$UI/server.pid")"
```

- [ ] **Step 3: Verification and commit**

`go test ./internal/web/` and the Standard verification.

```bash
git add internal/web/static/js/canvas.js internal/web/static/js/ui.js internal/web/static/js/workspace.js internal/web/static/app.css
git commit -m "UI: canvas for the team, with links drawn with the mouse"
```

---

### Task 7: UI — the agent editor, the board with the review stage, the console, the project list

**Files:** `internal/web/static/js/agent.js`, `internal/web/static/js/workspace.js`, `internal/web/static/js/projects.js`, `internal/web/static/app.css`

**Interfaces:**

Consumes: `agentBody`, `kindOf` (Task 6); the API from Task 5.

Requirements:
- **`agent.js`:**
  - new fields:
    - `Ce ia (responsabilitati)`: textarea with `rows=3`, `maxlength=2000` and the placeholder `ex. Endpoint-uri API si migrari`;
    - `Raporteaza lui`: select with `Tu` (value `""`), then the project's other agents (without the edited agent);
    - `Verificat de`: select with `nimeni` (`""`), then the other agents.
  - The fixed text "Pozitie in echipa" disappears.
  - For a new agent, `Raporteaza lui` starts on the **first root** (`project.agents.find((x) => x.isRoot)`), and `Verificat de` on `nimeni`.
  - `save`:
    - sends the fields' `agentBody`, with `parentId: select.value ? Number(select.value) : null` and `reviewerId` likewise;
    - a 400 error (e.g. cycle) appears in `toast`, and the form stays open.
  - `updatePreview`:
    - sends `{projectId, agentId: agentId || 0, name, role, background, instructions, doneDef, parentId}`;
    - it is called again on `change` of `Raporteaza lui`.
  - `isLead`:
    - becomes `const isRoot = !parentSelect.value`; recomputed on `change`;
    - changes the label and the placeholder of `doneDef`: root → `Rezumatul final: ce iti raporteaza`, otherwise `Definition of done: ce ii preda sefului`.
  - The `Sterge` button appears for any existing agent. The server refuses with 409 agents with tasks and the last agent.
  - The hint at Name becomes `Liderul asigneaza task-uri dupa acest nume.`
- **`workspace.js`:**
  - **board:** in `taskCard`, for `t.status === "review"`, a `span.task-stage` with `la <Nume>`:
    - if `t.reviewStage === "reviewer"`, the name is the assignee's reviewer's (`byId.get(who?.reviewerId)`);
    - otherwise it is the creator's (`byId.get(t.creatorId)`), with a fallback to the assignee's boss;
    - if nobody exists, the span is missing.
  - **console:**
    - the default selected agent is `state.project.agents.find((a) => a.isRoot)?.id ?? state.project.agents[0]?.id`, at start and after the selected agent is deleted;
    - the hint for a root: `Thread direct. Ii dai obiective aici, iar el delegheaza echipei lui.`; for an agent with a boss: `Thread direct. <Sef> primeste in copie ce ii scrii.`
- **`projects.js`:**
  - `avatar(m.name, kindOf(m), 28)`;
  - the limits hint: `Lead-ul nu intra in limita de workeri.` becomes `Agentii care iti raporteaza direct nu intra in limita.`
- **CSS:** `.task-stage` (`font-size:11px`, `color: var(--amber)`, `margin-left:auto`).

- [ ] **Step 1: Syntax** — the `node --check` loop from Task 6, Step 1.
- [ ] **Step 2: CDP** (the same environment and `cdp.mjs` as in Task 6; start a new server and a new Chrome, with `HOME="$UI/home"` in a new `UI`, and run the script with `UI="$UI" node "$UI/editor-check.mjs"`)

`$UI/editor-check.mjs`:
1. **Data:** as in Task 6 (Coord, Sub, Rev, Wes, with Wes verified by Rev).
2. **Tasks in review:** two tasks directly in the database, with the server running (WAL + busy_timeout allow this):
   ```js
   import { execFileSync } from "node:child_process";
   const db = `${process.env.UI}/home/.foreman/foreman.db`;
   const ts = new Date().toISOString();
   execFileSync("sqlite3", [db, `INSERT INTO tasks (project_id, number, title, assignee_id, status, review_stage, creator_id, created_at, updated_at)
     VALUES (${p.id}, 1, 'Parser', ${wes.id}, 'review', 'reviewer', ${sub.id}, '${ts}', '${ts}'),
            (${p.id}, 2, 'Import', ${sub.id}, 'review', 'lead', ${coord.id}, '${ts}', '${ts}')`]);
   ```
3. **Board** (1440×900, `#/p/<id>`):
   - `waitFor` on 2 `.task-stage`;
   - the texts are exactly `la Rev` (on T-1) and `la Lead` (on T-2; Coord's name is `Lead`);
   - `shot("$UI/board.png")`.
4. **Console:** at load, `.console-head` contains `Lead` (the first root); after clicking `Wes` in the canvas, the hint contains `Sub primeste in copie`.
5. **Editor** (`#/p/<id>/agent/<Wes>`):
   - the labels `Ce ia (responsabilitati)`, `Raporteaza lui` and `Verificat de` exist; the text `Pozitie in echipa` appears nowhere (`document.body.innerText`);
   - the selects have the values `String(sub.id)` and `String(rev.id)`;
   - set `Raporteaza lui` to `Tu`, with `dispatchEvent(new Event("change"))`;
   - `waitFor` `.preview` to contain `Raportezi utilizatorului.`; `shot("$UI/editor.png")`.
6. **Cycle from the editor** (`#/p/<id>/agent/<Coord>`): choose `Raporteaza lui` = `Wes`, submit the form (`form.requestSubmit()`); `#toast` contains `legatura ar crea un ciclu`, and the hash stays on the editor.
7. **New agent** (`#/p/<id>/agent/new`): `Raporteaza lui` has the value `String(coord.id)`.
8. **Project list** (`#/`): the avatar of `Lead` has the class `avatar lead`.

Open the PNGs with Read and describe what is seen. Stop Chrome and the server by PID.

- [ ] **Step 3: Verification and commit**

`go test ./internal/web/` and the Standard verification.

```bash
git add internal/web/static/js/agent.js internal/web/static/js/workspace.js internal/web/static/js/projects.js internal/web/static/app.css
git commit -m "UI: links in the agent editor, review on the board, console on the first root"
```

---

### Task 8: documentation + end-to-end test with real Claude (haiku), through the API

**Files:** `README.md`

- [ ] **README.md:**
  - First paragraph: a project's team is a hierarchy: you give goals to the root agents, the leads split the work only among their direct team, and the work passes through the reviewer (if one exists), then to the lead that created the task.
  - In "Cum functioneaza", the bullet about tools becomes the list by roles:
    - the leads have `create_task`, `list_tasks`, `accept_task`, `send_back`;
    - the agents with a boss have `report_done`;
    - the reviewers have `review_approve` and `review_reject`;
    - a root agent without a team has no tools.
  - New bullet about subtasks: a sub-lead splits the task it received and reports it upward after all the subtasks are done.
  - New bullet about the canvas: the nodes are moved with the mouse, the links are dragged from ●, double-click opens the editor.
  - New bullet: `max_parallel` applies only to agents that have a boss.
- [ ] **End-to-end test** with the real HOME (the `claude` authentication lives there), port 7788, `--no-open`, binary in `$UI`, stopped by PID. The script `$UI/e2e.mjs` uses `call` and `agentBody` from Task 6:
  1. `POST /api/projects {name:"E2E graf", goal:"Doua fisiere mici, facute de doua echipe", maxParallel: 3}` (without workdir: `~/Foreman/e2e-graf`).
  2. The root lead is changed through `PUT`: `name "Coord"`, `role "Coordonator"`, `model "haiku"`, `tools []`, `responsibilities "Imparte obiectivul intre echipe"`.
  3. New agents, all on `haiku`:
     - `Front` (parent Coord, `Sub-lider frontend`, `Tot ce tine de HTML`, tools `[]`);
     - `Back` (parent Coord, `Sub-lider backend`, `Tot ce tine de JSON si date`, tools `[]`);
     - `Rev` (parent Coord, `Reviewer`, `Verifica munca workerilor`, tools `[]`);
     - `Ana` (parent Front, `Dev HTML`, `Scrie fisiere HTML`, tools `["write"]`);
     - `Ion` (parent Back, `Dev JSON`, `Scrie fisiere JSON`, tools `["write"]`).

     Then `PUT` on Ana and Ion with `reviewerId: Rev`.
  4. `POST /api/projects/{id}/resume`, then a message to Coord:
     `Obiectiv: fisierul index.html cu un titlu h1 "Salut" (echipa Front) si fisierul date.json cu {"ok": true} (echipa Back). Da fiecare parte sub-liderului potrivit. Nu scrie tu fisierele.`
  5. **Polling** every 3 seconds, at most 20 minutes:
     - at each change of `status/reviewStage`, print a row `HH:MM:SS T-n status/stage assignee=<name> creator=<name> parent=<T-m or ->`;
     - stop when there are at least 4 tasks, all `done`, and all the agents are `Idle`;
     - if the project goes on pause or the time expires, stop the team (`POST /stop`), print the last 15 messages from each agent's thread and report the failure. Fix nothing in this task; the problem goes back to the responsible task.
  6. **Final checks** (each with PASS/FAIL in the report):
     - at least one task created by Coord for Front and one for Back, both with `parentTaskId` null;
     - at least one subtask for Ana with `parentTaskId` = Front's task, and one for Ion with `parentTaskId` = Back's task;
     - for each task of Ana and of Ion, Rev's thread (`GET /api/agents/<Rev>/messages`) contains `a terminat T-n. Verifica-l` and `A aprobat T-n`;
     - Front's and Back's thread contains `Toate sub-task-urile pentru T-`;
     - `<workdir>/index.html` contains `Salut`, and `<workdir>/date.json` parses and has `ok === true`;
     - Coord's last message to the user is a summary (it is printed).
  7. At the end: `POST /stop`, then `DELETE /api/projects/{id}`. The folder `~/Foreman/e2e-graf` stays on disk, and that is correct.

  In the report: the table of transitions, the PASS/FAIL checks, the total duration and any unexpected behavior (for example, a sub-lead that reported without waiting or a reviewer that was not woken).
- [ ] Commit:
```bash
git add README.md
git commit -m "docs: teams as a graph, review and canvas editor"
```

---

## Spec coverage

| Spec section | Task |
|---|---|
| Data model: new columns, drop index, conversion | 1 |
| Derived roles | 1 (`RolesOf`), 5 (API) |
| Invariants (same project, self-links, cycle → 400) | 1, 5 |
| Deleting the agent (re-parenting, reviewer NULL, 409 with tasks) | 1, 5 |
| New project with root "Lead"; new agent under the first root | 1, 5, 7 |
| Creating tasks: only the direct team, `creator_id`, `parent_task_id` | 3 |
| The sub-lead's task stays `in_progress` while it has open subtasks | 4 (+ 1 for Requeue) |
| The notification "all the subtasks ... are done" | 3 (`afterDone`), 4 (accept by user) |
| `report_done(summary, task?)` and the routing reviewer/creator | 3 |
| `review_approve`, `review_reject`, the limit of 3 | 3 |
| `accept_task`/`send_back` only for creator or ancestor | 3 |
| Generalized scheduler, `max_parallel` without roots | 4 |
| Stop, resume and restart stay as now | 4 (`wakeForDecisions`, existing tests) |
| Prompts: the role line, composed "How you work", direct team, reviewer, open tasks | 2 |
| Changing the links starts a new session (hash) | 2 (the system prompt contains the links) |
| MCP: `Caller` with roles, tool list by roles, revalidation from the DB | 3 |
| API: fields, `position` removed, `PUT .../position`, prompt-preview with links | 5 |
| UI canvas (Tu, nodes, drag, links, menu, deletion, full screen, click/double-click) | 6 |
| The agent editor, the board (at reviewer/lead), console on the first root | 7 |
| UI testing (CDP at 1440×900 and 1280×720), e2e with haiku | 6, 7, 8 |

## Ambiguities resolved in the plan

- **`report_done` with open subtasks** is refused (`... mai are sub-task-uri deschise`), so that a sub-lead cannot report upward too early.
- **`create_task` in a notifications run:** if the lead has exactly one `in_progress` task, the new task becomes its subtask. The spec covers only the run on a task.
- **Stop and restart** no longer move to Queued a task that waits for subtasks (`Requeue*` skip it). It is a consequence of the rule in `finish`; otherwise the sub-lead would be restarted and would duplicate the work.
- **The result of a task without `report_done`**, without open subtasks, goes through the reviewer like an ordinary `report_done`. A failed run goes directly to the lead (`stage=lead`).
- **Deleted creator:** any boss of the assignee decides, and the notifications go to the assignee's direct boss.
- **The copy of the user's messages** goes to the direct boss, not to the "lead". A root gets no copy.
- **Workers** (agents without a team) do not get an "Echipa ta directa" block in the turn. The block appears only for leads, as the spec requires.
- **The absence of `parentId`** in `POST/PUT` means root (the same as `null`). The default "under the first root" for a new agent is applied by the editor.
- **Deleting agents:** any agent can be deleted, including a root (its children become roots), except those with tasks and the last agent in the project.
- **`prompt-preview`:** the boss comes from the body (so that the editor shows the change immediately), while the lead and reviewer roles come from the saved links of `agentId`.
- **The plan has 8 tasks:** `mcp` and the tools in `team` are committed together, because the `mcp.Backend` interface and its implementation must compile in the same step. The UI is split into two tasks: the canvas, then the editor and the board.
