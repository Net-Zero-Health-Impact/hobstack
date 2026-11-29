# Own columns (work stages) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Projects can define their board's columns as work stages, with agents per stage. Tasks move by themselves from one stage to another (the first free agent takes them), and at the end the lead decides.

**Architecture:**
- The stage is added on top of the existing statuses, through `tasks.stage_id`.
- `store` gets the tables `stages` and `stage_agents`.
- `team` picks the agent from the stage when the run starts and moves the task between stages in `ReportDone`, `ReviewApprove`, `ReviewReject`, `SendBack` and at the end of the run.
- `mcp.Caller.StageKind` adds the tools suited to the stage.
- `web` gets `PUT /stages`, `POST /tasks` and `POST /decide`.
- The UI gets a column editor and the dynamic board.

**Tech Stack:** Go (stdlib, modernc.org/sqlite), JS vanilla.

**Spec:** `docs/superpowers/specs/2026-09-30-foreman-stages-design.md`

## Global Constraints

- `go vet ./...` and `go test -race ./...` pass; `gofmt -l internal cmd` lists nothing.
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- The messages for the user are in Romanian, without diacritics. The code is simple and commented where it is not obvious.
- The UI is built only with `el()` (without `innerHTML`).
- Projects without stages behave exactly as before: all the existing tests in `team` pass unchanged.
- **Ruling relative to the spec:** new column `tasks.by_user`. A task created from the UI has `creator_id` NULL, and `decider` would fall on the assignee's lead; `by_user=1` says the user decides.
- **Ruling relative to the spec:** deleting an agent that is a "placeholder" (`assignee_id`) on a task stays refused (409, today's rule). The spec assumed it works. The user first removes it from the stage, and the scheduler moves the task to someone else.

## Review Focus

- **Check stage without any `work` stage before it:** the rejection takes the task to the first stage (which may be itself). No panic or index -1 should appear.
- **Reordering or deleting stages with `queued` tasks in the deleted stage:** the deletion is refused (409). Reordering does not break `stage_id`.
- **Two agents in the same stage and two `queued` tasks:** each agent takes one in the same reconciliation, not the same agent on both.
- **Project with stages, lead without children (the agents are only in stages):** the root lead gets `create_task` and can call it.
- **Task created by the user that reaches the end:** it appears in "With the lead" with buttons for the user. The assignee's lead does not decide it.

---

### Task 1: store (stages and stage_id)

**Files:**
- Create: `internal/store/migrations/005_stages.sql`, `internal/store/stages.go`, `internal/store/stages_test.go`
- Modify: `internal/store/tasks.go`, `internal/store/store_test.go` (user_version 4 → 5)

**Interfaces (Produces):**

```go
const (KindWork = "work"; KindCheck = "check")
type Stage struct {
    ID        int64   `json:"id"`
    ProjectID int64   `json:"projectId"`
    Position  int     `json:"position"`
    Name      string  `json:"name"`
    Kind      string  `json:"kind"`
    AgentIDs  []int64 `json:"agentIds"`
}
type StageInUseError string // the message contains the stage's name
func (s *Store) ListStages(projectID int64) ([]Stage, error)
func (s *Store) SaveStages(projectID int64, stages []Stage) ([]Stage, error)
func (s *Store) CountStageTasks(stageID int64) (int, error)
// Task gets: StageID *int64 `json:"stageId"`, ByUser bool `json:"byUser"`
// CreateTask inserts stage_id and by_user; SaveTask also saves assignee_id and stage_id.
```

- [ ] **Step 1: Test** (`internal/store/stages_test.go`)

```go
package store

import (
	"errors"
	"testing"
)

func TestSaveStagesLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	bob := newAgent(t, s, p.ID, "Bob", &lead.ID)
	vera := newAgent(t, s, p.ID, "Vera", &lead.ID)

	got, err := s.SaveStages(p.ID, []Stage{
		{Name: "Dev", Kind: KindWork, AgentIDs: []int64{bob.ID}},
		{Name: "QA", Kind: KindCheck, AgentIDs: []int64{vera.ID, bob.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Position != 0 || got[1].Position != 1 || got[1].AgentIDs[0] != vera.ID {
		t.Fatalf("salvare: %+v", got)
	}
	// reordering + renaming keep the ids
	dev, qa := got[0], got[1]
	qa.Name = "Test"
	got, err = s.SaveStages(p.ID, []Stage{qa, dev})
	if err != nil || got[0].ID != qa.ID || got[0].Name != "Test" || got[1].ID != dev.ID {
		t.Fatalf("reordonare: %+v %v", got, err)
	}
	// a stage with tasks is not deleted
	task := Task{ProjectID: p.ID, Title: "x", AssigneeID: bob.ID, StageID: &dev.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	var inUse StageInUseError
	if _, err := s.SaveStages(p.ID, []Stage{qa}); !errors.As(err, &inUse) {
		t.Fatalf("vreau StageInUseError, am %v", err)
	}
	list, _ := s.ListStages(p.ID)
	if len(list) != 2 {
		t.Fatalf("nimic sters dupa eroare: %d", len(list))
	}
	// stage_id and by_user are read; SaveTask saves assignee and stage
	task.ByUser = true
	task.AssigneeID = vera.ID
	task.StageID = &qa.ID
	if err := s.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	back, _ := s.GetTask(task.ID)
	if back.AssigneeID != vera.ID || back.StageID == nil || *back.StageID != qa.ID {
		t.Fatalf("SaveTask: %+v", back)
	}
	// deleting the agent removes it from the stages (cascade)
	if err := s.DeleteAgent(bob.ID); err != nil && !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestCreateTaskByUser(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	task := Task{ProjectID: p.ID, Title: "x", AssigneeID: lead.ID, ByUser: true}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if back, _ := s.GetTask(task.ID); !back.ByUser || back.StageID != nil {
		t.Fatalf("%+v", back)
	}
}
```

Before Step 2, check the signatures `newProject`/`newAgent` from `store_test.go`. The plan assumes `newProject(t, s) (Project, Agent)` and `newAgent(t, s, projectID, name, parent *int64) Agent`, already existing.

- [ ] **Step 2: Run to fail**

Run: `go test ./internal/store/`
Expected: FAIL (`undefined: SaveStages`).

- [ ] **Step 3: Implement**

`005_stages.sql`:

```sql
-- own columns on the board: work stages with their agents
CREATE TABLE stages (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,
  name       TEXT NOT NULL,
  kind       TEXT NOT NULL DEFAULT 'work' CHECK (kind IN ('work', 'check'))
);
CREATE INDEX stages_project ON stages(project_id, position);

CREATE TABLE stage_agents (
  stage_id INTEGER NOT NULL REFERENCES stages(id) ON DELETE CASCADE,
  agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  PRIMARY KEY (stage_id, agent_id)
);

-- the task's current stage (NULL = project without stages, or it passed the last one)
ALTER TABLE tasks ADD COLUMN stage_id INTEGER REFERENCES stages(id);
-- task created by the user from the board: at the end the user decides too
ALTER TABLE tasks ADD COLUMN by_user INTEGER NOT NULL DEFAULT 0;
```

`stages.go`:

```go
package store

import "database/sql"

// Stage kinds: work (report_done) or check (review_approve/reject).
const (
	KindWork  = "work"
	KindCheck = "check"
)

// Stage is a column of the board: a stage a task goes through.
type Stage struct {
	ID        int64   `json:"id"`
	ProjectID int64   `json:"projectId"`
	Position  int     `json:"position"`
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	AgentIDs  []int64 `json:"agentIds"` // in the order in which they take tasks
}

// StageInUseError: a stage removed from the list still has tasks.
type StageInUseError string

func (e StageInUseError) Error() string {
	return "etapa " + string(e) + " are task-uri: termina-le sau muta-le intai"
}

// ListStages returns the project's stages in the order on the board.
func (s *Store) ListStages(projectID int64) ([]Stage, error) {
	return listStages(s.db, projectID)
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func listStages(q querier, projectID int64) ([]Stage, error) {
	rows, err := q.Query(`SELECT id, project_id, position, name, kind FROM stages WHERE project_id = ? ORDER BY position, id`, projectID)
	if err != nil {
		return nil, err
	}
	out := []Stage{}
	for rows.Next() {
		var st Stage
		if err := rows.Scan(&st.ID, &st.ProjectID, &st.Position, &st.Name, &st.Kind); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, st)
	}
	rows.Close()
	for i := range out {
		ar, err := q.Query(`SELECT agent_id FROM stage_agents WHERE stage_id = ? ORDER BY rowid`, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].AgentIDs = []int64{}
		for ar.Next() {
			var id int64
			if err := ar.Scan(&id); err != nil {
				ar.Close()
				return nil, err
			}
			out[i].AgentIDs = append(out[i].AgentIDs, id)
		}
		ar.Close()
	}
	return out, nil
}

// CountStageTasks: how many tasks are in the stage now.
func (s *Store) CountStageTasks(stageID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE stage_id = ?`, stageID).Scan(&n)
	return n, err
}

// SaveStages replaces the project's stages with the given list, in its order.
// The stages with an ID are updated, those without an ID are created, and those missing
// are deleted only if they have no tasks (otherwise StageInUseError and nothing changes).
// The validation of the names and of the agents is done by the caller.
func (s *Store) SaveStages(projectID int64, stages []Stage) ([]Stage, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	old, err := listStages(tx, projectID)
	if err != nil {
		return nil, err
	}
	keep := map[int64]bool{}
	for _, st := range stages {
		if st.ID != 0 {
			keep[st.ID] = true
		}
	}
	for _, o := range old {
		if keep[o.ID] {
			continue
		}
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE stage_id = ?`, o.ID).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, StageInUseError(o.Name)
		}
		if _, err := tx.Exec(`DELETE FROM stages WHERE id = ?`, o.ID); err != nil {
			return nil, err
		}
	}
	for i := range stages {
		st := &stages[i]
		st.ProjectID, st.Position = projectID, i
		if st.ID != 0 {
			if err := mustAffect(tx.Exec(`UPDATE stages SET position = ?, name = ?, kind = ? WHERE id = ? AND project_id = ?`,
				st.Position, st.Name, st.Kind, st.ID, projectID)); err != nil {
				return nil, err
			}
		} else {
			res, err := tx.Exec(`INSERT INTO stages (project_id, position, name, kind) VALUES (?, ?, ?, ?)`,
				projectID, st.Position, st.Name, st.Kind)
			if err != nil {
				return nil, err
			}
			if st.ID, err = res.LastInsertId(); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(`DELETE FROM stage_agents WHERE stage_id = ?`, st.ID); err != nil {
			return nil, err
		}
		for _, aid := range st.AgentIDs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO stage_agents (stage_id, agent_id) VALUES (?, ?)`, st.ID, aid); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListStages(projectID)
}
```

`tasks.go`:
- add the fields `StageID *int64 \`json:"stageId"\`` and `ByUser bool \`json:"byUser"\`` in `Task`;
- add `, stage_id, by_user` to `taskCols` and `&t.StageID, &t.ByUser` to the scan;
- `CreateTask` inserts `stage_id, by_user` (`nullPtr(t.StageID), t.ByUser`);
- `SaveTask` also saves `assignee_id = ?, stage_id = ?`.

`store_test.go`: the expected `user_version` becomes 5.

- [ ] **Step 4: Run to pass**

Run: `go test -race ./internal/store/ ./internal/team/ ./internal/web/`
Expected: PASS (projects without stages do not change).

- [ ] **Step 5: Commit**

`git commit -m "store: stages (stages, stage_agents) and stage_id/by_user on the task"`

---

### Task 2: MCP (StageKind)

**Files:** `internal/mcp/server.go`, `internal/mcp/tools.go`, `internal/mcp/server_test.go`

**Interfaces (Produces):** `Caller.StageKind string`, with the values `""`, `"work"` or `"check"`.

- [ ] **Step 1: Test** (in `server_test.go`)
  - add the callers `"stagework": {ProjectID: 1, AgentID: 6, TaskID: 9, StageKind: "work"}` and `"stagecheck": {ProjectID: 1, AgentID: 7, TaskID: 9, StageKind: "check"}`;
  - add the test below.

```go
func TestStageTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("stagework"); got != "report_done" {
		t.Fatalf("work: %s", got)
	}
	if got := names("stagecheck"); got != "report_done,review_approve,review_reject" {
		t.Fatalf("check: %s", got)
	}
}
```

- [ ] **Step 2: Run to fail.** Run: `go test ./internal/mcp/`. Expected: FAIL (`unknown field StageKind`).

- [ ] **Step 3: Implement**
  - add `StageKind string // the current task's stage: "work", "check" or "" (without stages)` in `Caller`;
  - in `toolsFor`, after the role blocks:

```go
	// a run on a task in a stage gets the stage's tools, without duplicates
	has := func(name string) bool {
		for _, t := range out {
			if t.Name == name {
				return true
			}
		}
		return false
	}
	if c.StageKind != "" && !has(reportTool.Name) {
		out = append(out, reportTool)
	}
	if c.StageKind == "check" && !has("review_approve") {
		out = append(out, reviewTools...)
	}
```

- [ ] **Step 4: Run to pass.** Run: `go test -race ./internal/mcp/`
- [ ] **Step 5: Commit.** `git commit -m "mcp: the stage's tools (StageKind)"`

---

### Task 3: team (creating and taking over in stages)

**Files:**
- Create: `internal/team/stages.go`, `internal/team/stages_test.go`
- Modify: `internal/team/tools.go` (`CreateTask`), `internal/team/reconcile.go` (the queued loop + `turnContext`), `internal/team/run.go` (`Caller.StageKind`, `IsLead` for roots), `internal/prompt/prompt.go` (`TurnContext.Stage`)

**Interfaces:**
- Consumes: `store.Stage`, `ListStages`, `Task.StageID/ByUser`, `Caller.StageKind`.
- Produces:
  - `func (t *Team) UserCreateTask(projectID int64, title, description string) (store.Task, error)`;
  - `var ErrNoStages = errors.New("task-uri din board se pot crea doar in proiectele cu etape")`;
  - in `stages.go`, the helpers `stageIndex`, `nextStage`, `backStage`, `placeholder`, `stageLine`.

- [ ] **Step 1: Test** (`internal/team/stages_test.go`)

```go
package team

import (
	"strings"
	"testing"

	"foreman/internal/runner"
	"foreman/internal/store"
)

// stagesFixture: Lead; Dev = Rook + Wes (work), QA = Vera (check).
func stagesFixture(t *testing.T) (*fixture, store.Agent, []store.Stage) {
	f := setup(t)
	wes := f.agent(t, "Wes", &f.lead, nil)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{
		{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID, wes.ID}},
		{Name: "QA", Kind: store.KindCheck, AgentIDs: []int64{f.vera.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, wes, stages
}

func TestStageCreateAndFirstFree(t *testing.T) {
	f, wes, stages := stagesFixture(t)
	lc := f.leadCaller()
	for _, title := range []string{"A", "B"} {
		if _, err := f.tm.CreateTask(lc, title, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tm.CreateTask(lc, "C", "", "Vera"); err == nil || !strings.Contains(err.Error(), "nu e in etapa Dev") {
		t.Fatalf("assignee din alta etapa: %v", err)
	}
	mustReconcile(t, f)
	rook1, wes1 := f.fs.last(t, f.rook), f.fs.last(t, wes)
	if !strings.Contains(turn(rook1), "Task T-1: A") || !strings.Contains(turn(wes1), "Task T-2: B") {
		t.Fatalf("primul liber: %q / %q", turn(rook1), turn(wes1))
	}
	if !strings.Contains(turn(rook1), "Etapa: Dev (lucru)") || !strings.Contains(turn(rook1), "merge la QA") {
		t.Fatalf("linia etapei: %q", turn(rook1))
	}
	if c := f.caller(t, rook1); c.StageKind != store.KindWork {
		t.Fatalf("StageKind = %q", c.StageKind)
	}
	task := f.wantStatus(t, 2, store.StatusInProgress)
	if task.AssigneeID != wes.ID || task.StageID == nil || *task.StageID != stages[0].ID {
		t.Fatalf("T-2: %+v", task)
	}
	_ = runner.Outcome{}
}

func TestUserCreateTaskNeedsStages(t *testing.T) {
	f := setup(t)
	if _, err := f.tm.UserCreateTask(f.p.ID, "x", ""); err != ErrNoStages {
		t.Fatalf("fara etape: %v", err)
	}
	f2, _, stages := stagesFixture(t)
	task, err := f2.tm.UserCreateTask(f2.p.ID, "Login", "cu parola")
	if err != nil || !task.ByUser || task.CreatorID != nil || task.StageID == nil || *task.StageID != stages[0].ID {
		t.Fatalf("%+v %v", task, err)
	}
}

func TestStageWithoutAgentsWaits(t *testing.T) {
	f := setup(t)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Gol", Kind: store.KindWork}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "A", "", ""); err != nil {
		t.Fatal(err)
	}
	n := f.fs.count()
	mustReconcile(t, f)
	f.wantStatus(t, 1, store.StatusQueued)
	if f.fs.count() != n {
		t.Fatal("nu trebuia pornit niciun run")
	}
}

	// in a project with stages, the root lead without children can still create tasks
func TestRootWithoutChildrenCreatesInStages(t *testing.T) {
	f := setup(t)
	solo := f.agent(t, "Solo", nil, nil)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	f.tm.UserMessage(solo.ID, "fa ceva", nil)
	mustReconcile(t, f)
	c := f.caller(t, f.fs.last(t, solo))
	if !c.IsLead {
		t.Fatal("radacina dintr-un proiect cu etape trebuia sa primeasca create_task")
	}
	if _, err := f.tm.CreateTask(c, "A", "", ""); err != nil {
		t.Fatal(err)
	}
}
```

Check that `mustReconcile`, `turn`, `f.fs.last`, `f.fs.count`, `f.wantStatus` and `f.agent` exist in the test files of the `team` package (`reconcile_test.go` already uses them). Do not duplicate them.

- [ ] **Step 2: Run to fail.** Run: `go test ./internal/team/ -run Stage`. Expected: FAIL (`UserCreateTask undefined`).

- [ ] **Step 3: Implement**

`internal/prompt/prompt.go`:
- in `TurnContext`, add `Stage string // the stage's line for a run on a task in a stage`;
- in `Context`, put `c.Stage` first in `parts` when it is not empty.

`internal/team/stages.go`:

```go
package team

import (
	"errors"
	"fmt"

	"foreman/internal/store"
)

var ErrNoStages = errors.New("task-uri din board se pot crea doar in proiectele cu etape")

// stageIndex returns the position of the stage id in the list (-1 if it does not exist).
func stageIndex(stages []store.Stage, id *int64) int {
	if id == nil {
		return -1
	}
	for i, s := range stages {
		if s.ID == *id {
			return i
		}
	}
	return -1
}

// nextStage returns the stage after the current one; false if it was the last.
func nextStage(stages []store.Stage, cur *int64) (store.Stage, bool) {
	i := stageIndex(stages, cur)
	if i < 0 || i+1 >= len(stages) {
		return store.Stage{}, false
	}
	return stages[i+1], true
}

// backStage: where a rejection from the current stage goes back to: the nearest
// work stage before it, otherwise the first stage.
func backStage(stages []store.Stage, cur *int64) store.Stage {
	for i := stageIndex(stages, cur) - 1; i >= 0; i-- {
		if stages[i].Kind == store.KindWork {
			return stages[i]
		}
	}
	return stages[0]
}

// placeholder picks the "placeholder" assignee when the task enters a stage:
// the stage's first agent, otherwise a fallback. The scheduler replaces it with
// the first free agent before the run starts.
func placeholder(st store.Stage, fallback int64) int64 {
	if len(st.AgentIDs) > 0 {
		return st.AgentIDs[0]
	}
	return fallback
}

// stageLine is the line in the turn of the agent who works in a stage.
func stageLine(stages []store.Stage, task store.Task) string {
	i := stageIndex(stages, task.StageID)
	if i < 0 {
		return ""
	}
	st := stages[i]
	next := "liderul, care decide"
	if n, ok := nextStage(stages, task.StageID); ok {
		next = n.Name
	}
	if st.Kind == store.KindCheck {
		return fmt.Sprintf("Etapa: %s (verificare). Verifica munca (citeste fisierele, nu doar rezumatul) si apeleaza "+
			"mcp__team__review_approve daca e buna (merge la %s) sau mcp__team__review_reject cu feedback concret.", st.Name, next)
	}
	return fmt.Sprintf("Etapa: %s (lucru). Cand termini, apeleaza mcp__team__report_done cu rezumatul; task-ul merge la %s.", st.Name, next)
}

// UserCreateTask: a task created by the user from the board, in the first stage. At the
// end the user decides too (ByUser).
func (t *Team) UserCreateTask(projectID int64, title, description string) (store.Task, error) {
	t.work.Lock()
	defer t.work.Unlock()
	stages, err := t.st.ListStages(projectID)
	if err != nil {
		return store.Task{}, err
	}
	if len(stages) == 0 {
		return store.Task{}, ErrNoStages
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil || len(agents) == 0 {
		return store.Task{}, fmt.Errorf("proiectul nu are agenti: %v", err)
	}
	first := stages[0]
	task := store.Task{ProjectID: projectID, Title: title, Description: description, ByUser: true,
		StageID: &first.ID, AssigneeID: placeholder(first, agents[0].ID)}
	if err := t.st.CreateTask(&task); err != nil {
		return store.Task{}, err
	}
	t.emit(projectID, "task", task)
	t.Kick(projectID)
	return task, nil
}
```

`tools.go`, in `CreateTask`:
- after `ListAgents`, read `stages, err := t.st.ListStages(c.ProjectID)`;
- if `len(stages) > 0`, call `t.createStageTask(c, agents, stages, title, description, assignee)` before the `children` check, and return the result.

```go
// createStageTask: in a project with stages the task enters the first stage;
// assignee is optional and must be from that stage. Any lead or root can create
// (the stages decide who works). It is called with t.work locked.
func (t *Team) createStageTask(c mcp.Caller, agents []store.Agent, stages []store.Stage, title, description, assignee string) (string, error) {
	lead, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", errors.New("agentul tau nu mai exista")
	}
	roles := store.RolesOf(lead, agents)
	if !roles.IsLead && !roles.IsRoot {
		return "", errors.New("doar un lider sau un agent care raporteaza utilizatorului poate crea task-uri")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("title e obligatoriu")
	}
	first := stages[0]
	who := placeholder(first, lead.ID)
	if name := strings.TrimSpace(assignee); name != "" {
		w, err := t.st.FindAgentByName(c.ProjectID, name)
		if err != nil || !slices.Contains(first.AgentIDs, w.ID) {
			return "", fmt.Errorf("%q nu e in etapa %s (prima etapa); lasa assignee gol ca sa-l ia primul liber", name, first.Name)
		}
		who = w.ID
	}
	parentID, _, err := t.parentTaskFor(c)
	if err != nil {
		return "", err
	}
	task := store.Task{ProjectID: c.ProjectID, Title: title, Description: strings.TrimSpace(description),
		AssigneeID: who, CreatorID: &lead.ID, ParentTaskID: parentID, StageID: &first.ID}
	if err := t.st.CreateTask(&task); err != nil {
		return "", err
	}
	t.note(c.ProjectID, lead.ID, fmt.Sprintf("A creat %s in etapa %s: %s", task.Ref(), first.Name, title), true)
	t.emit(c.ProjectID, "task", task)
	t.Kick(c.ProjectID)
	return fmt.Sprintf("Creat %s in etapa %s. Il ia primul agent liber din etapa.", task.Ref(), first.Name), nil
}
```

Import `slices` in `tools.go`.

`reconcile.go`, the loop "1. the tasks from Queued":
- at the beginning of `Reconcile`, read `stages, err := t.st.ListStages(projectID)`;
- in the loop, for a task with `StageID != nil`, replace the block `a, ok := byID[task.AssigneeID] ...` with the choice of the agent:

```go
		var a store.Agent
		if task.StageID != nil {
			i := stageIndex(stages, task.StageID)
			if i < 0 {
				continue // the stage disappeared (cannot happen: the deletion is refused)
			}
			// the first free agent in the stage; the current assignee has priority
			// (it was chosen at create_task or it continues after a rejection)
			ids := append([]int64{task.AssigneeID}, stages[i].AgentIDs...)
			found := false
			for _, id := range ids {
				cand, ok := byID[id]
				if ok && slices.Contains(stages[i].AgentIDs, id) && !t.isActive(id) && !full(cand) {
					a, found = cand, true
					break
				}
			}
			if !found {
				continue
			}
			task.AssigneeID = a.ID
		} else {
			hasQueued[task.AssigneeID] = true
			var ok bool
			a, ok = byID[task.AssigneeID]
			if !ok || t.isActive(a.ID) || full(a) {
				continue
			}
		}
		hasQueued[a.ID] = true
```

The rest of the loop stays as it is. `SaveTask` now also saves `assignee_id`. Put the stage's line in the context:

```go
		ctx := t.turnContext(a, agents, tasks, task.ID)
		ctx.Stage = stageLine(stages, *task)
		turn := prompt.TaskTurn(ctx, *task, subtaskLines(task.ID, tasks, byID), t.texts(p.ID, msgs))
```

Note: the existing line `hasQueued[task.AssigneeID] = true` moves into the `else` branch, as in the code above. For the tasks in stages only the chosen agent is marked.

`run.go`, in `startRun`, before building `mcp.Caller`:

```go
	stageKind := ""
	stages, err := t.st.ListStages(p.ID)
	if err != nil {
		return err
	}
	if taskID != 0 {
		if task, err := t.st.GetTask(taskID); err == nil {
			if i := stageIndex(stages, task.StageID); i >= 0 {
				stageKind = stages[i].Kind
			}
		}
	}
	// in a project with stages, the roots create tasks even without children
	isLead := roles.IsLead || (len(stages) > 0 && roles.IsRoot)
```

In `Caller`, use `IsLead: isLead` and add `StageKind: stageKind`.

- [ ] **Step 4: Run to pass**

Run: `go test -race ./internal/team/ ./internal/prompt/`
Expected: PASS, including the old tests.

- [ ] **Step 5: Commit.** `git commit -m "team: tasks in stages (creation, the first free agent, the stage's line)"`

---

### Task 4: team (moving between stages and the final decision)

**Files:**
- Modify: `internal/team/tools.go` (`ReportDone`, `reviewTarget`/`ReviewApprove`/`ReviewReject`, `toReview`, `AcceptTask`, `SendBack`, `decider`), `internal/team/run.go` (`recordOutcome`, the failed case), `internal/team/reconcile.go` (`resolveBlocked` accept: `StageID` nil), `internal/team/stages.go` (`advance`, `UserDecide`)
- Test: `internal/team/stages_test.go`

**Interfaces (Produces):**
- `func (t *Team) UserDecide(taskID int64, accept bool, feedback string) error`;
- `var ErrNotUserDecision = errors.New("task-ul nu asteapta decizia ta")`.

- [ ] **Step 1: Test**

```go
func TestStageFullFlow(t *testing.T) {
	f, _, stages := stagesFixture(t)
	if _, err := f.tm.CreateTask(f.leadCaller(), "Login", "", "Rook"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.caller(t, rook1), "", "login facut"); err != nil {
		t.Fatal(err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	if task.StageID == nil || *task.StageID != stages[1].ID || task.Result != "login facut" {
		t.Fatalf("dupa Dev: %+v", task)
	}
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	vera1 := f.fs.last(t, f.vera)
	vc := f.caller(t, vera1)
	if vc.StageKind != store.KindCheck || !strings.Contains(turn(vera1), "Etapa: QA (verificare)") {
		t.Fatalf("QA: %+v %q", vc, turn(vera1))
	}
	// reject -> back to Dev, with feedback
	if _, err := f.tm.ReviewReject(vc, "T-1", "lipseste validarea"); err != nil {
		t.Fatal(err)
	}
	task = f.wantStatus(t, 1, store.StatusQueued)
	if *task.StageID != stages[0].ID || task.Feedback != "lipseste validarea" || task.SendBacks != 1 {
		t.Fatalf("dupa respingere: %+v", task)
	}
	f.fs.finish(vera1.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	rook2 := f.fs.last(t, f.rook)
	if !strings.Contains(turn(rook2), "lipseste validarea") {
		t.Fatalf("feedback in tura: %q", turn(rook2))
	}
	f.tm.ReportDone(f.caller(t, rook2), "", "validare adaugata")
	f.fs.finish(rook2.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	vera2 := f.fs.last(t, f.vera)
	if _, err := f.tm.ReviewApprove(f.caller(t, vera2), "T-1", "ok"); err != nil {
		t.Fatal(err)
	}
	task = f.wantStatus(t, 1, store.StatusReview)
	if task.StageID != nil || task.ReviewStage != store.StageLead {
		t.Fatalf("la lider: %+v", task)
	}
	f.fs.finish(vera2.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	if _, err := f.tm.AcceptTask(f.caller(t, lead), "T-1", ""); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusDone)
}

func TestStageRejectLimitBlocks(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "")
	for i := 0; i < MaxSendBacks; i++ {
		// we bring it directly to QA, in work at Vera
		task, _ := f.st.GetTaskByNumber(f.p.ID, 1)
		task.StageID, task.AssigneeID, task.Status = &stages[1].ID, f.vera.ID, store.StatusInProgress
		f.st.SaveTask(&task)
		c := f.workerCaller(f.vera, task.ID)
		c.StageKind = store.KindCheck
		if _, err := f.tm.ReviewReject(c, "T-1", "nu"); err != nil {
			t.Fatal(err)
		}
	}
	task := f.wantStatus(t, 1, store.StatusBlocked)
	if task.StageID == nil || *task.StageID != stages[1].ID {
		t.Fatalf("blocat in QA: %+v", task)
	}
}

func TestUserTaskDecidedByUser(t *testing.T) {
	f, _, stages := stagesFixture(t)
	task, _ := f.tm.UserCreateTask(f.p.ID, "A", "")
	// we jump directly to the end of the stages
	task.StageID, task.Status, task.ReviewStage = nil, store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	if id := decisionOwner(task, mustAgents(t, f)); id != 0 {
		t.Fatalf("un task al utilizatorului nu il decide agentul %d", id)
	}
	if err := f.tm.UserDecide(task.ID, false, ""); err == nil {
		t.Fatal("trimis inapoi fara feedback trebuia refuzat")
	}
	if err := f.tm.UserDecide(task.ID, false, "mai incearca"); err != nil {
		t.Fatal(err)
	}
	back := f.wantStatus(t, 1, store.StatusQueued)
	if back.StageID == nil || *back.StageID != stages[0].ID || back.Feedback != "mai incearca" {
		t.Fatalf("%+v", back)
	}
	back.StageID, back.Status, back.ReviewStage = nil, store.StatusReview, store.StageLead
	f.st.SaveTask(&back)
	if err := f.tm.UserDecide(back.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusDone)
}

func TestStageRunWithoutReportGoesToLead(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "Rook")
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done", Result: "am uitat de raport"})
	task := f.wantStatus(t, 1, store.StatusReview)
	if task.StageID == nil || *task.StageID != stages[0].ID || task.ReviewStage != store.StageLead {
		t.Fatalf("%+v", task)
	}
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	if _, err := f.tm.SendBack(f.caller(t, lead), "T-1", "raporteaza"); err != nil {
		t.Fatal(err)
	}
	if back := f.wantStatus(t, 1, store.StatusQueued); *back.StageID != stages[0].ID {
		t.Fatalf("%+v", back)
	}
}
```

Add the helper `mustAgents` in `stages_test.go`:

```go
func mustAgents(t *testing.T, f *fixture) []store.Agent {
	agents, err := f.st.ListAgents(f.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return agents
}
```

- [ ] **Step 2: Run to fail.** Run: `go test ./internal/team/ -run 'Stage|UserTask'`. Expected: FAIL.

- [ ] **Step 3: Implement**

In `stages.go`, add:

```go
var ErrNotUserDecision = errors.New("task-ul nu asteapta decizia ta")

// advance moves a task (with Result set) to the next stage, or to the lead after the
// last stage. It is called with t.work locked. It returns the text for the caller.
func (t *Team) advance(task *store.Task, stages []store.Stage, agents []store.Agent, byName string) (string, error) {
	task.Feedback, task.ReviewStage = "", store.StageNone
	if next, ok := nextStage(stages, task.StageID); ok {
		task.StageID = &next.ID
		task.Status = store.StatusQueued
		task.AssigneeID = placeholder(next, task.AssigneeID)
		if err := t.st.SaveTask(task); err != nil {
			return "", err
		}
		t.emit(task.ProjectID, "task", *task)
		t.Kick(task.ProjectID)
		return fmt.Sprintf("%s a trecut in etapa %s.", task.Ref(), next.Name), nil
	}
	task.StageID = nil
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	if err := t.st.SaveTask(task); err != nil {
		return "", err
	}
	t.emit(task.ProjectID, "task", *task)
	if boss, ok := decider(*task, agents); ok {
		t.note(task.ProjectID, boss.ID, clip(fmt.Sprintf("%s a trecut prin toate etapele (ultimul: %s). Decide cu accept_task sau send_back: %s", task.Ref(), byName, task.Result)), false)
	}
	t.Kick(task.ProjectID)
	return fmt.Sprintf("%s a trecut prin toate etapele si asteapta decizia liderului.", task.Ref()), nil
}

// sendToStage puts a task back, Queued, in stage st, with feedback (it counts the
// sending; at MaxSendBacks it is blocked in the current stage). It is called with t.work locked.
func (t *Team) sendToStage(task *store.Task, st store.Stage, feedback string, agents []store.Agent, by int64) (bool, error) {
	if task.SendBacks+1 < MaxSendBacks {
		task.StageID = &st.ID
		task.AssigneeID = placeholder(st, task.AssigneeID)
	}
	return t.rejectTask(task, feedback, agents, by)
}

// UserDecide: the user decides a task of theirs (created from the board) that reached the end.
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
	if accept {
		task.Status, task.ReviewStage, task.StageID = store.StatusDone, store.StageNone, nil
		if err := t.st.SaveTask(&task); err != nil {
			return err
		}
		t.emit(task.ProjectID, "task", task)
		t.Kick(task.ProjectID)
		return nil
	}
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return errors.New("scrie ce trebuie schimbat")
	}
	stages, err := t.st.ListStages(task.ProjectID)
	if err != nil || len(stages) == 0 {
		return ErrNoStages
	}
	target := stages[0]
	if i := stageIndex(stages, task.StageID); i >= 0 {
		target = stages[i]
	}
	if _, err := t.sendToStage(&task, target, feedback, agents, 0); err != nil {
		return err
	}
	t.Kick(task.ProjectID)
	return nil
}
```

Import `strings` in `stages.go`. Then, in `tools.go`:

1. **`decider`:** at the beginning, `if task.ByUser { return store.Agent{}, false } // the user decides`.

2. **`ReportDone`:**
   - move the check `worker.ParentID == nil` after finding the task and keep it only for `task.StageID == nil`;
   - after the assignee and status checks (and before the sub-tasks), add:

```go
	if task.StageID != nil {
		stages, err := t.st.ListStages(c.ProjectID)
		if err != nil {
			return "", err
		}
		task.Result = summary
		t.note(c.ProjectID, worker.ID, "A terminat "+task.Ref()+" in etapa lui", true)
		return t.advance(&task, stages, agents, worker.Name)
	}
```

   The order of the checks: empty summary → error; find the task; `AssigneeID == worker.ID`; `Status == in_progress`; the stage branch above; only then the rule `ParentID == nil` and the sub-tasks, as today.

3. **The check in stages:** a new function `stageCheckTarget(c, ref)` returns `(task, stages, agents, err)` and requires:
   - `task.StageID != nil`;
   - the stage to be `check`;
   - `task.AssigneeID == c.AgentID`;
   - `task.Status == in_progress`.

   In `ReviewApprove` and `ReviewReject`, before `reviewTarget`: find the task with `findTask`; if `task.StageID != nil`, go on the stage branch:
   - **approve:** `t.advance(&task, stages, agents, reviewer.Name)`;
   - **reject:** mandatory feedback, then `blocked, err := t.sendToStage(&task, backStage(stages, task.StageID), feedback, agents, c.AgentID)`. If `blocked`, return `blockedReply`; otherwise `fmt.Sprintf("%s trimis inapoi in etapa %s (%d/%d).", ...)`.

4. **`toReview`:** at the beginning, for the tasks in stages (run finished without a report):

```go
	if task.StageID != nil {
		task.Status, task.ReviewStage = store.StatusReview, store.StageLead
		if err := t.st.SaveTask(task); err != nil {
			return store.Agent{}, err
		}
		t.emit(task.ProjectID, "task", *task)
		boss, ok := decider(*task, agents)
		if ok {
			t.note(boss.ProjectID, boss.ID, clip(fmt.Sprintf("%s (review): %s", headline, task.Result)), false)
		}
		return boss, nil
	}
```

5. **`AcceptTask`:** at `done`, also set `task.StageID = nil`.

6. **`SendBack`:** after the checks, if the project has stages:
   - the target is the stage `task.StageID`, if it is set and exists; otherwise the first stage;
   - `blocked, err := t.sendToStage(&task, target, feedback, agents, lead.ID)`;
   - the notes: „A trimis inapoi %s in etapa %s: %s”;
   - the response: „%s trimis inapoi in etapa %s (%d/%d).”.

7. **`run.go`, `recordOutcome`:**
   - in the `RunFailed` branch, the `!hasBoss` blocking applies only for `task.StageID == nil && !task.ByUser`;
   - a task in stages without a decider stays `review`/`lead` and the user decides it.

8. **`reconcile.go`, `resolveBlocked`:** at accept, also set `task.StageID = nil`.

- [ ] **Step 4: Run to pass**

Run: `go vet ./... && go test -race ./internal/team/`
Expected: PASS, including all the old tests.

- [ ] **Step 5: Commit.** `git commit -m "team: moving between stages, rejection, the final decision (lead or user)"`

---

### Task 5: web

**Files:**
- Create: `internal/web/api_stages.go`, `internal/web/stages_test.go`
- Modify: `internal/web/api_projects.go` (`projectDetail.Stages`), `internal/web/server.go` (routes), `internal/web/api_tasks.go` (new errors → 400/409)

**Interfaces (Produces):**
- the routes `PUT /api/projects/{id}/stages`, `POST /api/projects/{id}/tasks` and `POST /api/tasks/{id}/decide`;
- the SSE event `stages`;
- `projectDetail.Stages []store.Stage \`json:"stages"\``.

- [ ] **Step 1: Test** (`internal/web/stages_test.go`)

```go
package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestStagesAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	root := e.root(t, p.ID)
	path := "/api/projects/" + itoa(p.ID)

	// without stages: POST tasks -> 400
	if code, _ := e.do(t, "POST", path+"/tasks", map[string]any{"title": "x"}); code != 400 {
		t.Fatalf("task fara etape: %d", code)
	}
	bad := []map[string]any{
		{"stages": []map[string]any{{"name": "", "kind": "work"}}},
		{"stages": []map[string]any{{"name": "Dev", "kind": "work"}, {"name": "dev", "kind": "work"}}},
		{"stages": []map[string]any{{"name": "Dev", "kind": "altceva"}}},
		{"stages": []map[string]any{{"name": "Dev", "kind": "work", "agentIds": []int64{99999}}}},
	}
	for _, b := range bad {
		if code, raw := e.do(t, "PUT", path+"/stages", b); code != 400 {
			t.Errorf("%v: %d %s", b, code, raw)
		}
	}
	code, raw := e.do(t, "PUT", path+"/stages", map[string]any{"stages": []map[string]any{
		{"name": "Dev", "kind": "work", "agentIds": []int64{root.ID}},
		{"name": "QA", "kind": "check"},
	}})
	var saved []store.Stage
	json.Unmarshal(raw, &saved)
	if code != 200 || len(saved) != 2 {
		t.Fatalf("salvare: %d %s", code, raw)
	}
	code, raw = e.do(t, "POST", path+"/tasks", map[string]any{"title": "Login", "description": "d"})
	if code != http.StatusCreated {
		t.Fatalf("task: %d %s", code, raw)
	}
	// the detail contains the stages and stageId
	_, raw = e.do(t, "GET", path, nil)
	if !strings.Contains(string(raw), `"stages":[{`) || !strings.Contains(string(raw), `"stageId":`) {
		t.Fatalf("detaliu: %s", raw)
	}
	// deleting a stage with a task -> 409
	if code, raw := e.do(t, "PUT", path+"/stages", map[string]any{"stages": []map[string]any{{"id": saved[1].ID, "name": "QA", "kind": "check"}}}); code != 409 || !strings.Contains(string(raw), "Dev") {
		t.Fatalf("409: %d %s", code, raw)
	}
	// decide on a task that does not wait for the user's decision -> 409
	var task store.Task
	tasks, _ := e.st.ListTasks(p.ID)
	task = tasks[0]
	if code, _ := e.do(t, "POST", "/api/tasks/"+itoa(task.ID)+"/decide", map[string]any{"action": "accept"}); code != 409 {
		t.Fatalf("decide: %d", code)
	}
}
```

- [ ] **Step 2: Run to fail.** Run: `go test ./internal/web/ -run Stages`. Expected: FAIL (404 on the routes).

- [ ] **Step 3: Implement** (`api_stages.go`)

```go
package web

import (
	"errors"
	"net/http"
	"strings"

	"foreman/internal/store"
	"foreman/internal/team"
)

func (s *Server) saveStages(w http.ResponseWriter, r *http.Request) {
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(pid); err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Stages []store.Stage `json:"stages"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	agents, err := s.st.ListAgents(pid)
	if err != nil {
		fail(w, err)
		return
	}
	inProject := map[int64]bool{}
	for _, a := range agents {
		inProject[a.ID] = true
	}
	if len(in.Stages) > 12 {
		fail(w, badRequest("maxim 12 etape"))
		return
	}
	seen := map[string]bool{}
	for i := range in.Stages {
		st := &in.Stages[i]
		st.Name = strings.TrimSpace(st.Name)
		if st.Name == "" {
			fail(w, badRequest("fiecare etapa are nevoie de nume"))
			return
		}
		if err := maxLen("numele etapei", st.Name, 40); err != nil {
			fail(w, err)
			return
		}
		key := strings.ToLower(st.Name)
		if seen[key] {
			fail(w, badRequest("doua etape cu numele "+st.Name))
			return
		}
		seen[key] = true
		if st.Kind != store.KindWork && st.Kind != store.KindCheck {
			fail(w, badRequest("tip de etapa necunoscut: "+st.Kind))
			return
		}
		for _, id := range st.AgentIDs {
			if !inProject[id] {
				fail(w, badRequest("un agent ales nu e in acest proiect"))
				return
			}
		}
	}
	saved, err := s.st.SaveStages(pid, in.Stages)
	var inUse store.StageInUseError
	if errors.As(err, &inUse) {
		writeErr(w, http.StatusConflict, inUse.Error())
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(pid, "stages", map[string]int64{"id": pid})
	s.team.Kick(pid)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) createUserTask(w http.ResponseWriter, r *http.Request) {
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		fail(w, badRequest("titlul e obligatoriu"))
		return
	}
	for _, err := range []error{maxLen("titlul", title, 200), maxLen("descrierea", in.Description, 10000)} {
		if err != nil {
			fail(w, err)
			return
		}
	}
	task, err := s.team.UserCreateTask(pid, title, strings.TrimSpace(in.Description))
	if errors.Is(err, team.ErrNoStages) {
		fail(w, badRequest(err.Error()))
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) decideTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Action   string `json:"action"`
		Feedback string `json:"feedback"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.Action != "accept" && in.Action != "send_back" {
		fail(w, badRequest("action trebuie sa fie accept sau send_back"))
		return
	}
	err = s.team.UserDecide(id, in.Action == "accept", in.Feedback)
	switch {
	case errors.Is(err, team.ErrNotUserDecision):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil && strings.Contains(err.Error(), "scrie ce trebuie"):
		fail(w, badRequest(err.Error()))
	case err != nil:
		fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
```

Routes in `server.go`:
- `PUT /api/projects/{id}/stages` → `s.saveStages`;
- `POST /api/projects/{id}/tasks` → `s.createUserTask`;
- `POST /api/tasks/{id}/decide` → `s.decideTask`.

In `getProject`, read `stages, err := s.st.ListStages(p.ID)` and put it in `projectDetail{..., Stages: stages}` (new field, tag `json:"stages"`).

Check the maximum title in the MCP `CreateTask` (or in the store) and use the same limit. If there is none, 200 is fine.

- [ ] **Step 4: Run to pass.** Run: `gofmt -l internal; go vet ./... && go test -race ./...`
- [ ] **Step 5: Commit.** `git commit -m "web: stages (PUT stages), tasks from the board, the user's decision"`

---

### Task 6: UI (column editor and the board with stages)

**Files:**
- Create: `internal/web/static/js/stages.js`
- Modify: `internal/web/static/js/workspace.js` (`renderBoard`, `taskCard`, the board's header, the `stages` event), `internal/web/static/app.css`

**Interfaces:** consumes `project.stages` (`[{id, name, kind, position, agentIds}]`), `task.stageId`, `task.byUser` and the routes from Task 5.

- [ ] **Step 1: `stages.js`**

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

// stagesEditor: the panel in which the user makes their columns (the stages).
// It works on a copy; Save sends the whole list (PUT /stages).
export function stagesEditor({ project, onSaved, onClose }) {
  const busy = new Set(project.tasks.filter((t) => t.stageId).map((t) => t.stageId)); // stages with tasks
  let list = project.stages.map((s) => ({ ...s, agentIds: [...s.agentIds] }));
  const rows = el("div", { class: "stage-rows" });
  const box = el("div", { class: "stages-editor section" },
    el("div", { class: "section-head" },
      el("h2", {}, "Coloane (etape de lucru)"),
      el("span", { class: "hint" }, "Task-ul trece prin etape in ordine; il ia primul agent liber din etapa. Dupa ultima, decide liderul.")),
    rows,
    el("div", { class: "actions" },
      el("button", { type: "button", class: "btn", onclick: () => { list.push({ name: "", kind: "work", agentIds: [] }); draw(); } }, "+ Etapa"),
      el("span", { class: "grow" }),
      el("button", { type: "button", class: "btn", onclick: onClose }, "Renunta"),
      el("button", { type: "button", class: "btn primary", onclick: save }, "Salveaza")));

  function draw() {
    rows.replaceChildren(...list.map((s, i) => {
      const name = el("input", { type: "text", value: s.name, maxlength: 40, placeholder: "ex. Dev", oninput: (e) => { s.name = e.target.value; } });
      const kind = el("select", { value: s.kind, onchange: (e) => { s.kind = e.target.value; } },
        el("option", { value: "work" }, "Lucru"), el("option", { value: "check" }, "Verificare"));
      const agents = project.agents.map((a) => el("label", { class: "check" },
        el("input", { type: "checkbox", checked: s.agentIds.includes(a.id), onchange: (e) => {
          s.agentIds = e.target.checked ? [...s.agentIds, a.id] : s.agentIds.filter((x) => x !== a.id);
        } }), a.name));
      const move = (d) => { const j = i + d; if (j < 0 || j >= list.length) return; [list[i], list[j]] = [list[j], list[i]]; draw(); };
      const locked = s.id && busy.has(s.id);
      return el("div", { class: "stage-row" },
        el("div", { class: "stage-row-head" },
          el("span", { class: "stage-num" }, String(i + 1)), name, kind,
          el("button", { type: "button", class: "btn small", "aria-label": "Mai sus", disabled: i === 0, onclick: () => move(-1) }, "↑"),
          el("button", { type: "button", class: "btn small", "aria-label": "Mai jos", disabled: i === list.length - 1, onclick: () => move(1) }, "↓"),
          el("button", { type: "button", class: "btn small danger", "aria-label": "Sterge etapa", disabled: locked,
            title: locked ? "are task-uri" : "Sterge etapa", onclick: () => { list.splice(i, 1); draw(); } }, "×")),
        el("div", { class: "stage-agents" }, agents.length ? agents : el("span", { class: "hint" }, "Proiectul nu are agenti.")));
    }));
    if (!list.length) rows.append(el("p", { class: "hint" }, "Nicio etapa: board-ul foloseste coloanele implicite (In asteptare, In lucru, Review, Gata)."));
  }

  async function save() {
    try {
      await api(`/api/projects/${project.id}/stages`, { method: "PUT", body: {
        stages: list.map((s) => ({ id: s.id, name: s.name.trim(), kind: s.kind, agentIds: s.agentIds })),
      } });
      toast("Coloane salvate.", "ok");
      onSaved();
    } catch (err) {
      toast(err.message);
    }
  }

  draw();
  return box;
}
```

- [ ] **Step 2: `workspace.js`, board-ul**
  - import `stagesEditor` from `./stages.js`;
  - in the Tasks section, the header becomes:

```js
  const boardTools = el("div", { class: "actions" });
  const editorSlot = el("div");
  // ... in bodies["task-uri"]:
  //   el("div", { class: "section-head" }, el("h2", {}, "Task-uri"), count, boardTools),
  //   editorSlot, board
```

In `renderBoard()`:

```js
  function renderBoard() {
    const p = state.project;
    const byId = new Map(p.agents.map((a) => [a.id, a]));
    const stages = p.stages || [];
    count.textContent = `${p.done} din ${p.total} gata`;
    boardTools.replaceChildren(
      stages.length > 0 && el("button", { type: "button", class: "btn small", onclick: newTask }, "+ Task"),
      el("button", { type: "button", class: "btn small", onclick: openStages }, "Coloane"));
    if (!stages.length) {
      board.className = "board";
      board.replaceChildren(...COLUMNS.map((c) => column(c.title, p.tasks.filter((t) => c.statuses.includes(t.status)), byId)));
      boardHint.hidden = false;
      return;
    }
    boardHint.hidden = true;
    board.className = "board stages-board";
    const inStage = (s) => p.tasks.filter((t) => t.stageId === s.id && t.status !== "review" && t.status !== "done");
    board.replaceChildren(
      ...stages.map((s) => column(s.name, inStage(s), byId, s)),
      column("La lider", p.tasks.filter((t) => t.status === "review"), byId),
      column("Gata", p.tasks.filter((t) => t.status === "done"), byId));
  }

  function column(title, items, byId, stage) {
    const agents = stage ? stage.agentIds.map((id) => byId.get(id)).filter(Boolean) : [];
    return el("div", { class: "col" },
      el("div", { class: "col-head" },
        el("span", {}, title, stage?.kind === "check" && el("span", { class: "tag col-kind" }, "verificare")),
        el("span", {}, items.length)),
      stage && el("div", { class: "col-agents" },
        agents.length ? agents.map((a) => avatar(a.name, kindOf(a), 18)) : el("span", { class: "badge-blocked" }, "fara agenti")),
      items.map((t) => taskCard(t, byId.get(t.assigneeId), byId)));
  }
```

`boardHint` is the discreet row under the board:

```js
  const boardHint = el("p", { class: "hint board-hint" }, "Fiecare proiect e diferit: fa-ti propriile coloane (etape de lucru) din butonul Coloane.");
```

In `taskCard`:
- for a `queued` task with `stageId`, show „in asteptare” instead of avatar and name;
- for a `review` task with `byUser`, show the buttons **Accept** and **Send back** (with a `prompt()` for feedback), through `POST /api/tasks/{id}/decide`.

```js
    const waiting = t.stageId && t.status === "queued";
    const mine = t.status === "review" && t.byUser;
    // in summary: waiting ? el("span", { class: "hint" }, "in asteptare") : [who && avatar(...), who ? who.name : "?"]
    // in task-detail, after the blocked buttons:
    mine && el("div", { class: "actions" },
      el("button", { type: "button", class: "btn small primary", onclick: () => decide(t, "accept") }, "Accepta"),
      el("button", { type: "button", class: "btn small", onclick: () => decide(t, "send_back") }, "Trimite inapoi"))
```

```js
  async function decide(t, action) {
    let feedback = "";
    if (action === "send_back") {
      feedback = prompt(`Ce trebuie schimbat la ${ref(t)}?`) || "";
      if (!feedback.trim()) return;
    }
    try {
      await api(`/api/tasks/${t.id}/decide`, { method: "POST", body: { action, feedback } });
      await reload();
    } catch (err) { toast(err.message); }
  }

  function openStages() {
    editorSlot.replaceChildren(stagesEditor({
      project: state.project,
      onSaved: async () => { editorSlot.replaceChildren(); await reload(); },
      onClose: () => editorSlot.replaceChildren(),
    }));
  }

  async function newTask() {
    const title = prompt("Titlul task-ului:");
    if (!title || !title.trim()) return;
    const description = prompt("Descriere (optional):") || "";
    try {
      await api(`/api/projects/${projectId}/tasks`, { method: "POST", body: { title: title.trim(), description } });
      await reload();
    } catch (err) { toast(err.message); }
  }
```

**The `stages` event:** the SSE handler already calls `scheduleReload()` on any event, so there is nothing left to do.

- [ ] **Step 3: CSS**

```css
/* ---------- stages (own columns) ---------- */
.board.stages-board { grid-template-columns: none; grid-auto-flow: column; grid-auto-columns: minmax(220px, 1fr); overflow-x: auto; padding-bottom: 6px; }
.col-agents { display: flex; gap: 4px; flex-wrap: wrap; padding: 0 4px; }
.col-kind { margin-left: 6px; text-transform: none; letter-spacing: 0; }
.board-hint { margin: 8px 0 0; }
.stages-editor { margin-bottom: 12px; }
.stage-rows { display: grid; gap: 10px; }
.stage-row { border: 1px solid var(--line); border-radius: 10px; padding: 10px; display: grid; gap: 8px; background: var(--card-2); }
.stage-row-head { display: flex; gap: 8px; align-items: center; }
.stage-row-head input { flex: 1; min-width: 0; }
.stage-row-head select { width: auto; }
.stage-num { font-family: var(--mono); color: var(--muted); width: 18px; text-align: center; }
.stage-agents { display: flex; flex-wrap: wrap; gap: 12px; }
```

Remove the media queries that put `.board` on 2 or 1 columns for `.stages-board`: the board with stages always stays on horizontal scroll. For example, add `.board.stages-board { grid-template-columns: none !important; }` after them. Avoid `!important` if a more specific selector gets there.

- [ ] **Step 4: Check**
  - run `node --check` on all the JS files and restart the server;
  - make a test project and run a CDP script (as in the memory "verify-ui-with-screenshots") at 1440×900 and 1280×720:
    - without stages: the default board and the row with the nudge;
    - "Columns": you add Dev (work, one agent) and QA (check), then Save; the board shows Dev, QA, With the lead, Done;
    - "+ Task" (the prompt is replaced in CDP with `window.prompt = () => "Login"`): the task appears in Dev;
    - deleting Dev in the editor is disabled (it has tasks);
  - read the screenshots and delete the test project.

- [ ] **Step 5: Commit.** `git commit -m "UI: own columns (stage editor, board with stages, tasks and decisions from the board)"`

---

### Task 7: real e2e and documentation

- [ ] **Step 1: e2e with haiku**
  - through the API, make a new project (temporary folder in the scratchpad) with Lead (root), Dev1 (under Lead, tool `write`) and QA1 (under Lead);
  - save the stages Dev = [Dev1] (work) and QA = [QA1] (check);
  - switch the models to haiku with `PUT /api/agents/{id}`;
  - send the lead the message „Create a file hello.txt with the text salut. One task only.”;
  - watch `GET /api/projects/{id}` until T-1 is `done` or 10 minutes pass.

  Expected: T-1 goes Dev → QA → With the lead → Done, and `hello.txt` exists. If it stops somewhere, read the runs' logs and fix.

- [ ] **Step 2:** Delete the test project and its folder.

- [ ] **Step 3: CLAUDE.md.** In "State", add:

```
Done (own columns, spec in docs/superpowers/specs/2026-09-30-foreman-stages-design.md): per-project work stages (work/check,
agents per stage, the first free agent takes the task); after the last stage the lead decides
(or the user for the tasks created from the board). Projects without stages work as before.
```

Under "Next" item 4, remove "The collab/pipeline modes", because the stages cover the pipeline.

- [ ] **Step 4: Commit.** `git commit -m "docs: own columns in CLAUDE.md"`
