# Lead adds agents: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** leads and roots can grow their team through the MCP tools `add_agent` / `remove_agent`, directly (Full
autonomy or a request from the chat) or with the user's approval in "Needs you".

**Architecture:** the store gets `agents.created_by` and the `agent_requests` table (migration 015). The `mcp` package
exposes two new tools for `Caller.CanAddAgents`. The rules (the tool subset, the limit of 6, who approves)
are in `internal/team/agents.go`, under `t.work`. The web exposes approve/dismiss, the UI shows the requests in "Needs you".

**Tech Stack:** Go 1.22+ (net/http ServeMux with patterns), SQLite through modernc.org/sqlite, vanilla JS (ES modules).

**Spec:** `docs/superpowers/specs/2026-10-06-foreman-lead-adds-agents-design.md`

## Global Constraints

- Everything the user or the agent sees (UI, errors, tool responses, prompt) is in English; code comments in Romanian.
- `go vet ./...` and `go build -race ./cmd/foreman` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- No new dependencies.
- JS is checked by copying the file as `.mjs` and running `node --check` (on `.js` it does not catch syntax errors).
- Limit: `MaxAddedAgents = 6` (active agents added by the lead + its open requests).
- Lengths: name 40, role 80, background 10000, instructions 10000, doneDef 4000, responsibilities 2000, reason 300.
- Default model `sonnet`; default tools `["write"]` if the lead has `write`, otherwise `[]`.
- The new agent: `ParentID` = the lead, `FolderID` = the lead's folder, no reviewer, `CreatedBy` = the lead, position `nil`.
- Messages to the lead after the decision go through `t.note(..., false)`, never through `addUserMessage`.
- Commands are run from `agentdash/`.

## Review Focus

1. A run started by the answer to a question (`AnswerQuestion` uses `addUserMessage`) counts as "from the chat":
   the lead can add directly. This is accepted (the user talked to it); the approval note must NOT do the same
   (test in Task 3: after approve, the note is `KindEvent`, not `AuthorUser`).
2. Approve after the user created an agent with the same name from the canvas: it must be 409 with a clear message, the request
   stays open (test in Task 3 and Task 5).
3. `remove_agent` on an agent the user moved under another lead: refusal `not on your team`, not detaching
   (test in Task 3).
4. Double-click on Approve (two requests): the second gets 409, two agents are not created (test in Task 3:
   approve twice).
5. Project with stages: the new agent is in no stage; the response to the lead says the user must put it
   in a stage (test in Task 3).

---

### Task 1: Store: `created_by` and `agent_requests`

**Files:**
- Create: `internal/store/migrations/015_agent_requests.sql`
- Create: `internal/store/agent_requests.go`
- Create: `internal/store/agent_requests_test.go`
- Modify: `internal/store/agents.go` (struct `Agent`, `agentCols`, `scanAgent`, `insertAgent`)
- Modify: `internal/store/store_test.go:63-64` (user_version 14 -> 15)

**Interfaces:**
- Produces:
  - `Agent.CreatedBy *int64` (`json:"createdBy"`), written by `insertAgent`.
  - `type AgentSpec struct { Name, Role, Model, Background, Instructions, DoneDef string; Tools []string }` (json tags `name, role, model, background, instructions, doneDef, tools`).
  - `type AgentRequest struct { ID, ProjectID, LeadID int64; TaskID *int64; RunID string; Spec AgentSpec; Reason, Status string; AgentID *int64; CreatedAt time.Time; ClosedAt *time.Time }`.
  - Constants `AgentRequestOpen = "open"`, `AgentRequestApproved = "approved"`, `AgentRequestDismissed = "dismissed"`.
  - `(*Store) AddAgentRequest(r *AgentRequest) error`
  - `(*Store) GetAgentRequest(id int64) (AgentRequest, error)` (ErrNotFound)
  - `(*Store) ListOpenAgentRequests(projectID int64) ([]AgentRequest, error)` (non-nil, by id)
  - `(*Store) CountOpenAgentRequests(projectID int64) (int, error)`
  - `(*Store) OpenAgentRequestNamed(projectID int64, name string) (bool, error)` (NOCASE)
  - `(*Store) CountAddedBy(leadID int64) (int, error)` (agents `created_by = lead AND detached = 0` + the lead's open requests)
  - `(*Store) ApproveAgentRequest(id int64, a *Agent) error` (one transaction: the request must be open, otherwise ErrConflict; checkLinks + insertAgent, ErrConflict on a taken name; closes the request with `agent_id`)
  - `(*Store) DismissAgentRequest(id int64) error` (only from open; ErrConflict / ErrNotFound)

- [ ] **Step 1: The migration** `015_agent_requests.sql`:

```sql
-- agents added by a lead and the approval requests for them
ALTER TABLE agents ADD COLUMN created_by INTEGER REFERENCES agents(id) ON DELETE SET NULL;

CREATE TABLE agent_requests (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  lead_id     INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  run_id      TEXT NOT NULL DEFAULT '',
  spec        TEXT NOT NULL,   -- JSON: name, role, model, background, instructions, doneDef, tools
  reason      TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'approved', 'dismissed')),
  agent_id    INTEGER REFERENCES agents(id) ON DELETE SET NULL, -- the agent created at approval
  created_at  TEXT NOT NULL,
  closed_at   TEXT
);
CREATE INDEX agent_requests_project ON agent_requests(project_id, status);
CREATE INDEX agent_requests_lead ON agent_requests(lead_id, status);
```

- [ ] **Step 2: The tests** (`agent_requests_test.go`, `package store`, with `newStore`, `newProject`, `newAgent`, `ptr` from `store_test.go`):

```go
package store

import (
	"errors"
	"testing"
)

func newRequest(t *testing.T, s *Store, projectID, leadID int64, name string) AgentRequest {
	t.Helper()
	r := AgentRequest{ProjectID: projectID, LeadID: leadID, RunID: "run-1", Reason: "need QA",
		Spec: AgentSpec{Name: name, Role: "QA", Model: "sonnet", Instructions: "test it", Tools: []string{"write"}}}
	if err := s.AddAgentRequest(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCreatedByRoundTrip(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
	if err := s.CreateAgent(&a); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAgent(a.ID)
	if err != nil || got.CreatedBy == nil || *got.CreatedBy != lead.ID {
		t.Fatalf("created_by: %v %v", got.CreatedBy, err)
	}
	if lead2, _ := s.GetAgent(lead.ID); lead2.CreatedBy != nil {
		t.Fatal("liderul creat cu proiectul nu are created_by")
	}
}

func TestAgentRequestLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	got, err := s.GetAgentRequest(r.ID)
	if err != nil || got.Status != AgentRequestOpen || got.Spec.Name != "Quinn" || got.Spec.Tools[0] != "write" || got.Reason != "need QA" {
		t.Fatalf("%+v %v", got, err)
	}
	if n, _ := s.CountOpenAgentRequests(p.ID); n != 1 {
		t.Fatalf("open = %d", n)
	}
	if open, _ := s.OpenAgentRequestNamed(p.ID, "quinn"); !open {
		t.Fatal("numele trebuie gasit fara diferenta de litere")
	}
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &a); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentRequest(r.ID)
	if got.Status != AgentRequestApproved || got.AgentID == nil || *got.AgentID != a.ID || got.ClosedAt == nil {
		t.Fatalf("dupa approve: %+v", got)
	}
	// the second approval (double-click) does not create another agent
	b := Agent{ProjectID: p.ID, Name: "Quinn2", Model: "sonnet", ParentID: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &b); !errors.Is(err, ErrConflict) {
		t.Fatalf("a doua aprobare: %v", err)
	}
	if _, err := s.FindAgentByName(p.ID, "Quinn2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("agentul celei de-a doua aprobari nu trebuie sa existe")
	}
	if list, _ := s.ListOpenAgentRequests(p.ID); len(list) != 0 {
		t.Fatalf("open: %+v", list)
	}
}

func TestApproveAgentRequestNameTaken(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	newAgent(t, s, p.ID, "Quinn", &lead.ID)
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &a); !errors.Is(err, ErrConflict) {
		t.Fatalf("nume luat: %v", err)
	}
	if got, _ := s.GetAgentRequest(r.ID); got.Status != AgentRequestOpen {
		t.Fatal("cererea ramane deschisa")
	}
}

func TestDismissAgentRequest(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	if err := s.DismissAgentRequest(r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAgentRequest(r.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("a doua oara: %v", err)
	}
	if err := s.DismissAgentRequest(9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inexistenta: %v", err)
	}
	if open, _ := s.OpenAgentRequestNamed(p.ID, "Quinn"); open {
		t.Fatal("o cerere inchisa nu mai ocupa numele")
	}
}

func TestCountAddedBy(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	for _, name := range []string{"A1", "A2"} {
		a := Agent{ProjectID: p.ID, Name: name, Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
		if err := s.CreateAgent(&a); err != nil {
			t.Fatal(err)
		}
	}
	newAgent(t, s, p.ID, "Manual", &lead.ID) // created by the user: not counted
	newRequest(t, s, p.ID, lead.ID, "R1")
	closed := newRequest(t, s, p.ID, lead.ID, "R2")
	s.DismissAgentRequest(closed.ID)
	if n, err := s.CountAddedBy(lead.ID); err != nil || n != 3 {
		t.Fatalf("CountAddedBy = %d %v, vreau 3", n, err)
	}
	// a detached agent no longer counts
	a1, _ := s.FindAgentByName(p.ID, "A1")
	a1.ParentID, a1.Detached = nil, true
	if err := s.UpdateAgent(a1); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountAddedBy(lead.ID); n != 2 {
		t.Fatalf("dupa detasare = %d, vreau 2", n)
	}
}
```

- [ ] **Step 3:** `go test ./internal/store/` -> FAIL (`AgentRequest`, `CreatedBy` are missing).

- [ ] **Step 4: `agents.go`.** In `Agent`, after `FolderID`:

```go
	CreatedBy        *int64   `json:"createdBy"` // the lead that added it (add_agent); nil = the user or the wizard
```

`agentCols` gets `, created_by` at the end; `scanAgent` scans `&a.CreatedBy` at the end. In `insertAgent`, the INSERT
gets the column `created_by` (after `folder_id`) and the value `nullPtr(a.CreatedBy)`:

```go
	res, err := ex.Exec(`INSERT INTO agents (project_id, name, role, position, model, background, instructions, done_def, tools, parent_id, reviewer_id, responsibilities, detached, folder_id, created_by, created_at)
		VALUES (?, ?, ?, 'worker', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, // 'worker': an old column, kept only because it is NOT NULL
		a.ProjectID, a.Name, a.Role, a.Model, a.Background, a.Instructions, a.DoneDef, toolsJSON(a.Tools),
		nullPtr(a.ParentID), nullPtr(a.ReviewerID), a.Responsibilities, a.Detached, nullPtr(a.FolderID), nullPtr(a.CreatedBy), created)
```

`UpdateAgent` does not touch `created_by` (it stays whoever created it).

- [ ] **Step 5: `agent_requests.go`:**

```go
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The states of a new-agent request (add_agent when the lead cannot add directly).
const (
	AgentRequestOpen      = "open"
	AgentRequestApproved  = "approved"
	AgentRequestDismissed = "dismissed"
)

// AgentSpec is the agent proposed by a lead; it is saved as JSON in agent_requests.spec.
type AgentSpec struct {
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	Model        string   `json:"model"`
	Background   string   `json:"background"`
	Instructions string   `json:"instructions"`
	DoneDef      string   `json:"doneDef"`
	Tools        []string `json:"tools"` // always non-nil
}

// An AgentRequest is a lead's request to add an agent, waiting for the user.
type AgentRequest struct {
	ID        int64      `json:"id"`
	ProjectID int64      `json:"projectId"`
	LeadID    int64      `json:"leadId"`
	TaskID    *int64     `json:"taskId"` // the task of the run that asked; nil = no task
	RunID     string     `json:"runId"`
	Spec      AgentSpec  `json:"spec"`
	Reason    string     `json:"reason"`
	Status    string     `json:"status"`
	AgentID   *int64     `json:"agentId"` // the agent created at approval
	CreatedAt time.Time  `json:"createdAt"`
	ClosedAt  *time.Time `json:"closedAt"`
}

const agentRequestCols = `id, project_id, lead_id, task_id, run_id, spec, reason, status, agent_id, created_at, closed_at`

func scanAgentRequest(sc scanner) (AgentRequest, error) {
	var r AgentRequest
	var spec, created string
	var closed sql.NullString
	err := sc.Scan(&r.ID, &r.ProjectID, &r.LeadID, &r.TaskID, &r.RunID, &spec, &r.Reason, &r.Status, &r.AgentID, &created, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentRequest{}, ErrNotFound
	}
	if err != nil {
		return AgentRequest{}, err
	}
	if err := json.Unmarshal([]byte(spec), &r.Spec); err != nil {
		return AgentRequest{}, err
	}
	if r.Spec.Tools == nil {
		r.Spec.Tools = []string{}
	}
	r.CreatedAt = parseTime(created)
	if closed.Valid {
		t := parseTime(closed.String)
		r.ClosedAt = &t
	}
	return r, nil
}

// AddAgentRequest saves an open request.
func (s *Store) AddAgentRequest(r *AgentRequest) error {
	if r.Spec.Tools == nil {
		r.Spec.Tools = []string{}
	}
	spec, err := json.Marshal(r.Spec)
	if err != nil {
		return err
	}
	created := now()
	res, err := s.db.Exec(`INSERT INTO agent_requests (project_id, lead_id, task_id, run_id, spec, reason, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'open', ?)`, r.ProjectID, r.LeadID, nullPtr(r.TaskID), r.RunID, string(spec), r.Reason, created)
	if err != nil {
		return err
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	r.Status, r.CreatedAt = AgentRequestOpen, parseTime(created)
	return nil
}

func (s *Store) GetAgentRequest(id int64) (AgentRequest, error) {
	return scanAgentRequest(s.db.QueryRow(`SELECT `+agentRequestCols+` FROM agent_requests WHERE id = ?`, id))
}

// ListOpenAgentRequests returns the project's open requests, the oldest first.
func (s *Store) ListOpenAgentRequests(projectID int64) ([]AgentRequest, error) {
	rows, err := s.db.Query(`SELECT `+agentRequestCols+` FROM agent_requests WHERE project_id = ? AND status = 'open' ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentRequest{}
	for rows.Next() {
		r, err := scanAgentRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CountOpenAgentRequests(projectID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_requests WHERE project_id = ? AND status = 'open'`, projectID).Scan(&n)
	return n, err
}

// OpenAgentRequestNamed: there is an open request in the project for an agent with the given name
// (case-insensitive). A requested name is taken until the decision.
func (s *Store) OpenAgentRequestNamed(projectID int64, name string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_requests WHERE project_id = ? AND status = 'open'
		AND json_extract(spec, '$.name') = ? COLLATE NOCASE`, projectID, name).Scan(&n)
	return n > 0, err
}

// CountAddedBy counts what takes up from a lead's limit: the agents added by it
// that are still in the team (not detached) plus its open requests.
func (s *Store) CountAddedBy(leadID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM agents WHERE created_by = ? AND detached = 0) +
		(SELECT COUNT(*) FROM agent_requests WHERE lead_id = ? AND status = 'open')`, leadID, leadID).Scan(&n)
	return n, err
}

// ApproveAgentRequest creates the agent a and closes the request, in one transaction.
// An already closed request or a taken name returns ErrConflict (nothing changes).
func (s *Store) ApproveAgentRequest(id int64, a *Agent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	err = tx.QueryRow(`SELECT status FROM agent_requests WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != AgentRequestOpen {
		return ErrConflict
	}
	if err := checkLinks(tx, *a); err != nil {
		return err
	}
	if err := insertAgent(tx, a); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agent_requests SET status = 'approved', agent_id = ?, closed_at = ? WHERE id = ?`, a.ID, now(), id); err != nil {
		return err
	}
	return tx.Commit()
}

// DismissAgentRequest closes an open request without an agent. An already closed one
// returns ErrConflict, a nonexistent one ErrNotFound.
func (s *Store) DismissAgentRequest(id int64) error {
	res, err := s.db.Exec(`UPDATE agent_requests SET status = 'dismissed', closed_at = ? WHERE id = ? AND status = 'open'`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := s.GetAgentRequest(id); err != nil {
		return err
	}
	return ErrConflict
}
```

- [ ] **Step 6:** `store_test.go` lines 63-64: `14` -> `15` (both places). `go test ./internal/store/` -> PASS. If `json_extract` is missing (it should not be, modernc includes JSON1), stop and report.
- [ ] **Step 7:** `gofmt -l internal/store` empty; commit: `store: agents added by a lead and their requests (migration 015)`

---

### Task 2: MCP: the `add_agent` / `remove_agent` tools

**Files:**
- Modify: `internal/mcp/server.go` (`Caller`, `Backend`, `call`)
- Modify: `internal/mcp/tools.go` (new tools, `toolsFor`)
- Modify: `internal/mcp/server_test.go` (fake + tests)
- Create: `internal/team/agents.go` (only the stubs, so that `Team` still implements `mcp.Backend`; Task 3 replaces them)
- Modify: `internal/team/run.go:86-89` (`CanAddAgents`)

**Interfaces:**
- Consumes: nothing from Task 1.
- Produces:
  - `Caller.CanAddAgents bool` (lead or root; computed in `team/run.go`).
  - `type AddAgentInput struct { Name, Role, Model, Background, Instructions, DoneDef, Reason string; Tools []string; ToolsSet bool }` in `mcp`.
  - `Backend.AddAgent(c Caller, in AddAgentInput) (string, error)` and `Backend.RemoveAgent(c Caller, name string) (string, error)`.

- [ ] **Step 1: The tests** (`server_test.go`). In `fakeBackend` add:

```go
func (f *fakeBackend) AddAgent(c Caller, in AddAgentInput) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("add_agent|%s|%s|%s|%v|%v|%s", in.Name, in.Role, in.Model, in.Tools, in.ToolsSet, in.Reason))
	return "ok", f.err
}
func (f *fakeBackend) RemoveAgent(c Caller, name string) (string, error) {
	f.calls = append(f.calls, "remove_agent|"+name)
	return "ok", f.err
}
```

(import `fmt`). In `setup`, at `callers` add:

```go
		"leadadd":  {ProjectID: 1, AgentID: 10, IsLead: true, CanAddAgents: true},
		"rootsolo": {ProjectID: 1, AgentID: 11, CanAddAgents: true},
```

New tests:

```go
func TestAddAgentTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("leadadd"); got != "create_task,list_tasks,accept_task,send_back,add_agent,remove_agent,ask_user" {
		t.Fatalf("leadadd: %s", got)
	}
	// root without a team: create_task + list_tasks so it can give work to the new agent, without accept/send_back
	if got := names("rootsolo"); got != "create_task,list_tasks,add_agent,remove_agent,ask_user" {
		t.Fatalf("rootsolo: %s", got)
	}
	for _, token := range []string{"worker", "sublead", "setup"} {
		if got := names(token); strings.Contains(got, "add_agent") {
			t.Fatalf("%s nu are voie la add_agent: %s", token, got)
		}
	}
}

func TestCallAddAgent(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "leadadd", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"Quinn","role":"QA","model":"haiku","tools":["write","git"],"reason":"tests"}}}`)
	if _, isErr := toolText(t, resp); isErr || fb.calls[0] != "add_agent|Quinn|QA|haiku|[write git]|true|tests" {
		t.Fatalf("%v %v", resp, fb.calls)
	}
	// without tools: ToolsSet false (the backend picks the default)
	rpc(t, ts, "rootsolo", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"Ivo","role":"Dev","reason":"x"}}}`)
	if fb.calls[1] != "add_agent|Ivo|Dev||[]|false|x" {
		t.Fatalf("%v", fb.calls)
	}
	rpc(t, ts, "leadadd", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"remove_agent","arguments":{"name":"Quinn"}}}`)
	if fb.calls[2] != "remove_agent|Quinn" {
		t.Fatalf("%v", fb.calls)
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"X"}}}`)
	if _, isErr := toolText(t, resp); !isErr || len(fb.calls) != 3 {
		t.Fatal("un worker nu poate chema add_agent")
	}
}
```

- [ ] **Step 2:** `go test ./internal/mcp/` -> FAIL (does not compile).

- [ ] **Step 3: `server.go`.** In `Caller`, after `HasStages`:

```go
	CanAddAgents bool // lead or root: add_agent / remove_agent
```

Next to `Backend`:

```go
// AddAgentInput are the arguments of add_agent. ToolsSet says whether the agent
// sent "tools" (even empty); without it, the backend picks the default tools.
type AddAgentInput struct {
	Name, Role, Model, Background, Instructions, DoneDef, Reason string
	Tools                                                       []string
	ToolsSet                                                    bool
}
```

(let `gofmt` align it). In `Backend`, after `AskUser`:

```go
	AddAgent(c Caller, in AddAgentInput) (string, error)
	RemoveAgent(c Caller, name string) (string, error)
```

In `call`, after `case "ask_user"`:

```go
	case "add_agent":
		_, toolsSet := p.Arguments["tools"]
		text, err = s.backend.AddAgent(c, AddAgentInput{
			Name: arg("name"), Role: arg("role"), Model: arg("model"), Background: arg("background"),
			Instructions: arg("instructions"), DoneDef: arg("done_definition"), Reason: arg("reason"),
			Tools: argList(p.Arguments, "tools"), ToolsSet: toolsSet,
		})
	case "remove_agent":
		text, err = s.backend.RemoveAgent(c, arg("name"))
```

- [ ] **Step 4: `tools.go`.** After `askUserTool`:

```go
var addAgentTools = []Tool{
	{
		Name: "add_agent",
		Description: "Adds a new agent to your direct team. Use it only when no current member fits part of the work, or to run " +
			"independent sub-tasks in parallel. Depending on the project, the agent is added at once or the user approves it first; " +
			"the result tells you which. A new agent starts working when you give it a task with create_task.",
		InputSchema: schema([]string{"name", "role", "instructions", "reason"}, map[string]any{
			"name":            str("Short, unique name, e.g. Quinn"),
			"role":            str("The role, e.g. QA Engineer"),
			"instructions":    str("How it works and what it never does"),
			"background":      str("Optional: what it knows about this project"),
			"done_definition": str("Optional: what it hands over when it finishes"),
			"model":           map[string]any{"type": "string", "enum": []string{"opus", "sonnet", "haiku"}, "description": "Optional: the Claude model (default sonnet)"},
			"tools": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string", "enum": []string{"write", "shell", "git", "web"}},
				"description": "Optional: only tools you have yourself (default write)",
			},
			"reason": str("One sentence: why the team needs this agent (the user sees it)"),
		}),
	},
	{
		Name:        "remove_agent",
		Description: "Removes from your team an agent you added, once it has no open tasks. It stays on the canvas, detached, with its history.",
		InputSchema: schema([]string{"name"}, map[string]any{
			"name": str("The agent's name"),
		}),
	},
}
```

In `toolsFor`, after the `if c.IsLead { ... }` block:

```go
	if c.CanAddAgents {
		// a root without a team gets create_task / list_tasks so it can give work to the new agent in the same run
		if !c.IsLead {
			out = append(out, leadTools[0], leadTools[1])
		}
		out = append(out, addAgentTools...)
	}
```

(`leadTools[0]` is `create_task`, `leadTools[1]` is `list_tasks`; a root without a team in a project with stages already has `IsLead`, so `createTaskInStages` is not needed here.)

- [ ] **Step 5: The stubs in team** (`internal/team/agents.go`), so that the package compiles:

```go
package team

import (
	"errors"

	"foreman/internal/mcp"
)

// AddAgent: the add_agent tool (the full implementation comes in the next step of the plan).
func (t *Team) AddAgent(c mcp.Caller, in mcp.AddAgentInput) (string, error) {
	return "", errors.New("add_agent is not available yet")
}

// RemoveAgent: the remove_agent tool.
func (t *Team) RemoveAgent(c mcp.Caller, name string) (string, error) {
	return "", errors.New("remove_agent is not available yet")
}
```

- [ ] **Step 6: `run.go`.** In `startRun`, when building `mcp.Caller` add `CanAddAgents: isLead || roles.IsRoot` (comment: `// leads and roots (even without a team) can grow their team`).

- [ ] **Step 7:** `go test ./internal/mcp/ ./internal/team/ ./internal/setup/` -> PASS; `go vet ./...`. (`setup.backend` embeds `mcp.Backend`, so it gets the new methods automatically.)
- [ ] **Step 8:** commit: `mcp: the add_agent and remove_agent tools`

---

### Task 3: Team: the rules for added agents

**Files:**
- Modify: `internal/team/agents.go` (replaces the stubs)
- Create: `internal/team/agents_test.go`

**Interfaces:**
- Consumes: Task 1 (`AgentSpec`, `AgentRequest`, `CreatedBy`, the store functions); Task 2 (`mcp.AddAgentInput`, `Caller.CanAddAgents`).
- Produces:
  - `const MaxAddedAgents = 6`
  - `func CheckAgentFields(a *store.Agent) error` (also used by web in Task 5)
  - `type AgentRequestError string` (with `Error()`), returned by `ApproveAgentRequest` when the re-validation fails
  - `(*Team) AddAgent(c mcp.Caller, in mcp.AddAgentInput) (string, error)`
  - `(*Team) RemoveAgent(c mcp.Caller, name string) (string, error)`
  - `(*Team) ApproveAgentRequest(id int64) error` (`store.ErrNotFound`, `store.ErrConflict` if it is not open, `AgentRequestError`)
  - `(*Team) DismissAgentRequest(id int64) error`
  - SSE events: `agent` (`{"id": ...}`) and `agent_request` (the request).
  - Kinds in `task_events`: `agent_requested`, `agent_added`, `agent_removed`, `agent_approved`, `agent_dismissed`.

- [ ] **Step 1: The tests** (`agents_test.go`, `package team`, the fixture `setup(t)` from `fake_test.go`; `autonomous` from `autonomy_test.go`; `mustReconcile` from `reconcile_test.go`; `hasEvent` from `autonomy_test.go`):

```go
package team

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"foreman/internal/mcp"
	"foreman/internal/runner"
	"foreman/internal/store"
)

// withTools sets the tools of the fixture's lead.
func withTools(t *testing.T, f *fixture, tools ...string) {
	t.Helper()
	f.lead.Tools = tools
	if err := f.st.UpdateAgent(f.lead); err != nil {
		t.Fatal(err)
	}
}

func quinn() mcp.AddAgentInput {
	return mcp.AddAgentInput{Name: "Quinn", Role: "QA", Instructions: "Write tests", Reason: "no one writes tests"}
}

func TestAddAgentRequestWithoutAutonomy(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	text, err := f.tm.AddAgent(f.leadCaller(), quinn())
	if err != nil || !strings.Contains(text, "Request sent to the user") {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("fara aprobare agentul nu exista inca")
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].LeadID != f.lead.ID || reqs[0].Spec.Model != "sonnet" || strings.Join(reqs[0].Spec.Tools, ",") != "write" {
		t.Fatalf("%+v", reqs)
	}
}

func TestAddAgentDirectWithAutonomy(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write", "git")
	autonomous(t, f)
	in := quinn()
	in.Tools, in.ToolsSet, in.Model = []string{"git"}, true, "haiku"
	text, err := f.tm.AddAgent(f.leadCaller(), in)
	if err != nil || !strings.Contains(text, `"Quinn" added to your team`) {
		t.Fatalf("%q %v", text, err)
	}
	a, err := f.st.FindAgentByName(f.p.ID, "Quinn")
	if err != nil {
		t.Fatal(err)
	}
	if a.ParentID == nil || *a.ParentID != f.lead.ID || a.CreatedBy == nil || *a.CreatedBy != f.lead.ID ||
		a.Model != "haiku" || strings.Join(a.Tools, ",") != "git" || a.ReviewerID != nil || a.PosX != nil {
		t.Fatalf("%+v", a)
	}
}

func TestAddAgentDirectFromChat(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	if _, err := f.tm.UserMessage(f.lead.ID, "add a QA agent", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	c := f.caller(t, run)
	if !c.CanAddAgents {
		t.Fatal("liderul trebuie sa aiba CanAddAgents")
	}
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); err != nil {
		t.Fatal("din chat agentul se creeaza direct")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestAddAgentRefusals(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	cases := []struct {
		name string
		edit func(*mcp.AddAgentInput)
		want string
	}{
		{"tool peste ale liderului", func(in *mcp.AddAgentInput) { in.Tools, in.ToolsSet = []string{"write", "shell"}, true }, "only give tools you have yourself: shell"},
		{"nume luat", func(in *mcp.AddAgentInput) { in.Name = "rook" }, `an agent named "rook" already exists`},
		{"model necunoscut", func(in *mcp.AddAgentInput) { in.Model = "gpt" }, "unknown model: gpt"},
		{"fara motiv", func(in *mcp.AddAgentInput) { in.Reason = " " }, "reason is required"},
		{"fara rol", func(in *mcp.AddAgentInput) { in.Role = "" }, "role is required"},
		{"fara instructiuni", func(in *mcp.AddAgentInput) { in.Instructions = "" }, "instructions are required"},
		{"tool necunoscut", func(in *mcp.AddAgentInput) { in.Tools, in.ToolsSet = []string{"root"}, true }, "unknown tool: root"},
	}
	for _, tc := range cases {
		in := quinn()
		tc.edit(&in)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// a worker with a lead cannot add agents
	if _, err := f.tm.AddAgent(f.workerCaller(f.rook, 0), quinn()); err == nil {
		t.Error("un worker nu poate adauga agenti")
	}
}

func TestAddAgentLimit(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	// 4 direct agents (autonomy) + 2 requests = 6
	autonomous(t, f)
	for i := 0; i < 4; i++ {
		in := quinn()
		in.Name = fmt.Sprintf("A%d", i)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
			t.Fatal(err)
		}
	}
	f.p.Autonomy = false
	f.st.UpdateProject(f.p)
	for i := 0; i < 2; i++ {
		in := quinn()
		in.Name = fmt.Sprintf("R%d", i)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tm.AddAgent(f.leadCaller(), quinn()); err == nil || !strings.Contains(err.Error(), "already have 6 agents") {
		t.Fatalf("a 7-a: %v", err)
	}
	// the name of an open request is taken
	in := quinn()
	in.Name = "r0"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err == nil || !strings.Contains(err.Error(), "waiting for approval") {
		t.Fatalf("nume cerut: %v", err)
	}
}

func TestApproveAgentRequest(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	task := f.task(t, "Ship it", f.lead, store.StatusInProgress)
	c := f.leadCaller()
	c.TaskID = task.ID
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	a, err := f.st.FindAgentByName(f.p.ID, "Quinn")
	if err != nil || *a.ParentID != f.lead.ID || *a.CreatedBy != f.lead.ID {
		t.Fatalf("%+v %v", a, err)
	}
	// the note to the lead is an event, not a user message (otherwise the next run would look like it started from the chat)
	msgs, _ := f.st.ListMessages(f.lead.ID)
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Text, `approved your request: "Quinn"`) || last.Kind != store.KindEvent || last.Author == store.AuthorUser || last.Delivered {
		t.Fatalf("nota: %+v", last)
	}
	if !hasEvent(t, f, task.ID, "agent_requested", f.lead.Name, `Requested agent "Quinn"`) ||
		!hasEvent(t, f, task.ID, "agent_approved", "You", `Approved agent "Quinn"`) {
		t.Fatal("lipsesc evenimentele din istoric")
	}
	// the second approval (double-click)
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a doua aprobare: %v", err)
	}
}

func TestApproveRevalidates(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	if _, err := f.tm.AddAgent(f.leadCaller(), quinn()); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	// meanwhile the user creates an agent with the same name from the canvas
	f.agent(t, "Quinn", &f.lead, nil)
	err := f.tm.ApproveAgentRequest(reqs[0].ID)
	var are AgentRequestError
	if !errors.As(err, &are) || !strings.Contains(err.Error(), `"Quinn" already exists`) {
		t.Fatalf("nume luat: %v", err)
	}
	if r, _ := f.st.GetAgentRequest(reqs[0].ID); r.Status != store.AgentRequestOpen {
		t.Fatal("cererea ramane deschisa")
	}
	// the lead lost the requested tool (the Ivo request asks for "write", then the lead is left without tools)
	in := quinn()
	in.Name = "Ivo"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
		t.Fatal(err)
	}
	withTools(t, f)
	reqs, _ = f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.ApproveAgentRequest(reqs[len(reqs)-1].ID); !errors.As(err, &are) || !strings.Contains(err.Error(), "write") {
		t.Fatalf("tool pierdut: %v", err)
	}
}

func TestDismissAgentRequest(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	f.tm.AddAgent(f.leadCaller(), quinn())
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.DismissAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(f.lead.ID, `dismissed your request to add "Quinn"`) {
		t.Fatal("liderul afla de respingere")
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("respins = fara agent")
	}
}

func TestRemoveAgent(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	f.tm.AddAgent(f.leadCaller(), quinn())
	q, _ := f.st.FindAgentByName(f.p.ID, "Quinn")

	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Rook"); err == nil || !strings.Contains(err.Error(), "only remove agents you added") {
		t.Fatalf("Rook: %v", err)
	}
	open := f.task(t, "Test", q, store.StatusInProgress)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "quinn"); err == nil || !strings.Contains(err.Error(), "still has open tasks: "+open.Ref()) {
		t.Fatalf("cu task deschis: %v", err)
	}
	open.Status = store.StatusDone
	f.st.SaveTask(&open)
	text, err := f.tm.RemoveAgent(f.leadCaller(), "Quinn")
	if err != nil || !strings.Contains(text, "removed from your team") {
		t.Fatalf("%q %v", text, err)
	}
	q, _ = f.st.GetAgent(q.ID)
	if q.ParentID != nil || !q.Detached {
		t.Fatalf("trebuia detasat: %+v", q)
	}
	if n, _ := f.st.CountAddedBy(f.lead.ID); n != 0 {
		t.Fatalf("limita se elibereaza: %d", n)
	}
}

func TestRemoveAgentMovedOrLeading(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	for _, n := range []string{"Quinn", "Ivo"} {
		in := quinn()
		in.Name = n
		f.tm.AddAgent(f.leadCaller(), in)
	}
	// the user moves Quinn under Rook
	q, _ := f.st.FindAgentByName(f.p.ID, "Quinn")
	q.ParentID = &f.rook.ID
	f.st.UpdateAgent(q)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Quinn"); err == nil || !strings.Contains(err.Error(), "not on your team") {
		t.Fatalf("mutat: %v", err)
	}
	// the user puts an agent under Ivo: Ivo has a team of its own
	ivo, _ := f.st.FindAgentByName(f.p.ID, "Ivo")
	f.agent(t, "Kid", &ivo, nil)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Ivo"); err == nil || !strings.Contains(err.Error(), "has its own team") {
		t.Fatalf("cu echipa: %v", err)
	}
}

func TestSoloRootAddsAndDelegates(t *testing.T) {
	f := setup(t)
	solo := f.agent(t, "Solo", nil, nil) // a second root, without a team
	solo.Tools = []string{"write"}
	f.st.UpdateAgent(solo)
	autonomous(t, f)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: solo.ID, CanAddAgents: true}
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	// the same Caller (the flags from the start of the run): create_task reads the team from the DB
	if _, err := f.tm.CreateTask(c, "Write tests", "", "Quinn"); err != nil {
		t.Fatalf("create_task pentru agentul nou: %v", err)
	}
}

func TestAddAgentWithStagesSaysSo(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Build", Kind: "work", AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	text, err := f.tm.AddAgent(f.leadCaller(), quinn())
	if err != nil || !strings.Contains(text, "add it to a stage") {
		t.Fatalf("%q %v", text, err)
	}
}
```

Before Step 2, check the exact store names for stages (`grep -n "func (s \*Store) .*Stage" internal/store/stages.go`) and the `store.Stage` fields; adapt only the `SaveStages` call in the last test to the real signature (the tested behavior stays the same).

- [ ] **Step 2:** `go test ./internal/team/ -run 'AddAgent|Approve|Dismiss|RemoveAgent|SoloRoot'` -> FAIL.

- [ ] **Step 3: The implementation** (`internal/team/agents.go`, replaces the whole file):

```go
package team

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"unicode/utf8"

	"foreman/internal/mcp"
	"foreman/internal/models"
	"foreman/internal/prompt"
	"foreman/internal/store"
)

// MaxAddedAgents: how many agents (in the team or requested) a lead can add.
const MaxAddedAgents = 6

// AgentRequestError: the request can no longer be approved as it is (name taken,
// limit full, the lead lost a tool or the role). The request stays open.
type AgentRequestError string

func (e AgentRequestError) Error() string { return string(e) }

// CheckAgentFields validates an agent's fields, the same for the UI and for
// add_agent: name required, known model and tools (without duplicates), lengths.
func CheckAgentFields(a *store.Agent) error {
	if a.Name == "" {
		return errors.New("agent name is required")
	}
	if !models.Valid(a.Model) {
		return errors.New("unknown model: " + a.Model)
	}
	tools := []string{}
	for _, tool := range a.Tools {
		if !slices.Contains(prompt.ValidTools, tool) {
			return errors.New("unknown tool: " + tool)
		}
		if !slices.Contains(tools, tool) {
			tools = append(tools, tool)
		}
	}
	a.Tools = tools
	for _, f := range []struct {
		label, value string
		max          int
	}{
		{"agent name", a.Name, 40},
		{"role", a.Role, 80},
		{"background", a.Background, 10000},
		{"instructions", a.Instructions, 10000},
		{"definition of done", a.DoneDef, 4000},
		{"responsibilities", a.Responsibilities, 2000},
	} {
		if utf8.RuneCountInString(f.value) > f.max {
			return fmt.Errorf("%s: at most %d characters", f.label, f.max)
		}
	}
	return nil
}

// canAddAgents: leads and roots can grow their team (from the DB, not from the run's flags).
func canAddAgents(a store.Agent, agents []store.Agent) bool {
	r := store.RolesOf(a, agents)
	return r.IsLead || r.IsRoot
}

// newAgentSpec cleans and validates the arguments of add_agent for the given lead.
func newAgentSpec(in mcp.AddAgentInput, lead store.Agent) (store.AgentSpec, string, error) {
	s := store.AgentSpec{
		Name: strings.TrimSpace(in.Name), Role: strings.TrimSpace(in.Role), Model: strings.TrimSpace(in.Model),
		Background: strings.TrimSpace(in.Background), Instructions: strings.TrimSpace(in.Instructions),
		DoneDef: strings.TrimSpace(in.DoneDef),
	}
	if s.Model == "" {
		s.Model = "sonnet"
	}
	switch {
	case in.ToolsSet:
		s.Tools = in.Tools
	case slices.Contains(lead.Tools, "write"):
		s.Tools = []string{"write"}
	default:
		s.Tools = []string{}
	}
	reason := strings.TrimSpace(in.Reason)
	switch {
	case s.Role == "":
		return s, "", errors.New("role is required")
	case s.Instructions == "":
		return s, "", errors.New("instructions are required")
	case reason == "":
		return s, "", errors.New("reason is required: say in one sentence why the team needs this agent")
	case utf8.RuneCountInString(reason) > 300:
		return s, "", errors.New("reason: at most 300 characters")
	}
	a := agentFrom(s, lead)
	if err := CheckAgentFields(&a); err != nil {
		return s, "", err
	}
	s.Tools = a.Tools
	var extra []string
	for _, tool := range s.Tools {
		if !slices.Contains(lead.Tools, tool) {
			extra = append(extra, tool)
		}
	}
	if len(extra) > 0 {
		return s, "", fmt.Errorf("you can only give tools you have yourself: %s", strings.Join(extra, ", "))
	}
	return s, reason, nil
}

// agentFrom builds the agent from the proposal: under the lead, in its folder, without a reviewer.
func agentFrom(s store.AgentSpec, lead store.Agent) store.Agent {
	leadID := lead.ID
	return store.Agent{
		ProjectID: lead.ProjectID, Name: s.Name, Role: s.Role, Model: s.Model, Background: s.Background,
		Instructions: s.Instructions, DoneDef: s.DoneDef, Tools: s.Tools,
		ParentID: &leadID, FolderID: lead.FolderID, CreatedBy: &leadID,
	}
}

// checkAvailable checks the name and the lead's limit. At approval, the request
// itself is still open: it takes up the name and a slot of the limit, so it is not counted.
func (t *Team) checkAvailable(projectID, leadID int64, name string, approving bool) error {
	if _, err := t.st.FindAgentByName(projectID, name); err == nil {
		return fmt.Errorf("an agent named %q already exists", name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if !approving {
		open, err := t.st.OpenAgentRequestNamed(projectID, name)
		if err != nil {
			return err
		}
		if open {
			return fmt.Errorf("an agent named %q is already waiting for approval", name)
		}
	}
	n, err := t.st.CountAddedBy(leadID)
	if err != nil {
		return err
	}
	if (!approving && n >= MaxAddedAgents) || (approving && n > MaxAddedAgents) {
		return fmt.Errorf("you already have %d agents you added (or requested); remove one with remove_agent first", MaxAddedAgents)
	}
	return nil
}

// callerTask returns the run's task (for the history), if there is one.
func (t *Team) callerTask(taskID int64) *store.Task {
	if taskID == 0 {
		return nil
	}
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return nil
	}
	return &task
}

// addedText: the response to the lead after the agent joined the team.
func (t *Team) addedText(projectID int64, name string) string {
	text := fmt.Sprintf("Agent %q added to your team. Give it work with create_task.", name)
	if stages, err := t.st.ListStages(projectID); err == nil && len(stages) > 0 {
		text = fmt.Sprintf("Agent %q added to your team. This project uses stages: it takes tasks only after the user adds it to a stage (Columns).", name)
	}
	return text
}

// AddAgent is the add_agent tool: directly with Full autonomy or in a run started
// from the user's chat, otherwise a request in "Needs you".
func (t *Team) AddAgent(c mcp.Caller, in mcp.AddAgentInput) (string, error) {
	text, added, err := t.addAgent(c, in)
	if err != nil {
		return "", err
	}
	if added {
		// the roles changed (the lead may have its first agent): recompute and start what needs starting
		if err := t.LinksChanged(c.ProjectID); err != nil {
			log.Printf("add_agent: %v", err)
		}
	}
	return text, nil
}

func (t *Team) addAgent(c mcp.Caller, in mcp.AddAgentInput) (string, bool, error) {
	t.work.Lock()
	defer t.work.Unlock()
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", false, err
	}
	lead, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", false, errors.New("your agent no longer exists")
	}
	if !canAddAgents(lead, agents) {
		return "", false, errors.New("only a lead or an agent that reports to the user can add agents")
	}
	spec, reason, err := newAgentSpec(in, lead)
	if err != nil {
		return "", false, err
	}
	if err := t.checkAvailable(c.ProjectID, lead.ID, spec.Name, false); err != nil {
		return "", false, err
	}
	task := t.callerTask(c.TaskID)
	_, fromChat := t.requestOf(c.AgentID, c.RunID)
	if t.autonomyOf(c.ProjectID) || fromChat {
		a := agentFrom(spec, lead)
		if err := t.st.CreateAgent(&a); errors.Is(err, store.ErrConflict) {
			return "", false, fmt.Errorf("an agent named %q already exists", a.Name)
		} else if err != nil {
			return "", false, err
		}
		if task != nil {
			t.taskEvent(*task, "agent_added", lead.Name, fmt.Sprintf("Added agent %q", a.Name))
		}
		t.emit(c.ProjectID, "agent", map[string]int64{"id": a.ID})
		return t.addedText(c.ProjectID, a.Name), true, nil
	}
	r := store.AgentRequest{ProjectID: c.ProjectID, LeadID: lead.ID, RunID: c.RunID, Spec: spec, Reason: reason}
	if task != nil {
		id := task.ID
		r.TaskID = &id
	}
	if err := t.st.AddAgentRequest(&r); err != nil {
		return "", false, err
	}
	if task != nil {
		t.taskEvent(*task, "agent_requested", lead.Name, fmt.Sprintf("Requested agent %q", spec.Name))
	}
	t.emit(c.ProjectID, "agent_request", r)
	return "Request sent to the user. You will get a message when it is approved or dismissed; continue with your current work meanwhile.", false, nil
}

// RemoveAgent is the remove_agent tool: detaches an agent added by the lead, without open tasks.
func (t *Team) RemoveAgent(c mcp.Caller, name string) (string, error) {
	text, err := t.removeAgent(c, name)
	if err != nil {
		return "", err
	}
	if err := t.LinksChanged(c.ProjectID); err != nil {
		log.Printf("remove_agent: %v", err)
	}
	return text, nil
}

func (t *Team) removeAgent(c mcp.Caller, name string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("name is required")
	}
	a, err := t.st.FindAgentByName(c.ProjectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("there is no agent named %q", name)
	}
	if err != nil {
		return "", err
	}
	if a.CreatedBy == nil || *a.CreatedBy != c.AgentID {
		return "", errors.New("you can only remove agents you added")
	}
	if a.ParentID == nil || *a.ParentID != c.AgentID {
		return "", fmt.Errorf("%q is not on your team", a.Name)
	}
	tasks, err := t.st.ListTasks(c.ProjectID)
	if err != nil {
		return "", err
	}
	var open []string
	for _, task := range tasks {
		if task.AssigneeID == a.ID && task.Status != store.StatusDone {
			open = append(open, task.Ref())
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("%q still has open tasks: %s", a.Name, strings.Join(open, ", "))
	}
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	if r := store.RolesOf(a, agents); r.IsLead || r.IsReviewer {
		return "", fmt.Errorf("%q has its own team or reviews someone; ask the user to change it", a.Name)
	}
	a.ParentID, a.Detached = nil, true
	if err := t.st.UpdateAgent(a); err != nil {
		return "", err
	}
	if task := t.callerTask(c.TaskID); task != nil {
		lead, _ := store.FindAgent(agents, c.AgentID)
		t.taskEvent(*task, "agent_removed", lead.Name, fmt.Sprintf("Removed agent %q", a.Name))
	}
	t.emit(c.ProjectID, "agent", map[string]int64{"id": a.ID})
	return fmt.Sprintf("%q removed from your team (kept on the canvas, detached).", a.Name), nil
}

// ApproveAgentRequest creates the requested agent, after a new validation, and tells the lead.
func (t *Team) ApproveAgentRequest(id int64) error {
	projectID, err := t.approveAgentRequest(id)
	if err != nil {
		return err
	}
	return t.LinksChanged(projectID)
}

func (t *Team) approveAgentRequest(id int64) (int64, error) {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetAgentRequest(id)
	if err != nil {
		return 0, err
	}
	if r.Status != store.AgentRequestOpen {
		return 0, store.ErrConflict
	}
	agents, err := t.st.ListAgents(r.ProjectID)
	if err != nil {
		return 0, err
	}
	lead, ok := store.FindAgent(agents, r.LeadID)
	if !ok {
		return 0, store.ErrNotFound
	}
	if !canAddAgents(lead, agents) {
		return 0, AgentRequestError(fmt.Sprintf("%s can no longer add agents (it is not a lead or a root anymore)", lead.Name))
	}
	in := mcp.AddAgentInput{Name: r.Spec.Name, Role: r.Spec.Role, Model: r.Spec.Model, Background: r.Spec.Background,
		Instructions: r.Spec.Instructions, DoneDef: r.Spec.DoneDef, Reason: r.Reason, Tools: r.Spec.Tools, ToolsSet: true}
	spec, _, err := newAgentSpec(in, lead)
	if err != nil {
		return 0, AgentRequestError(err.Error())
	}
	if err := t.checkAvailable(r.ProjectID, lead.ID, spec.Name, true); err != nil {
		return 0, AgentRequestError(err.Error())
	}
	a := agentFrom(spec, lead)
	if err := t.st.ApproveAgentRequest(r.ID, &a); errors.Is(err, store.ErrConflict) {
		// the request is still open (checked above), so the conflict is the name
		return 0, AgentRequestError(fmt.Sprintf("an agent named %q already exists", a.Name))
	} else if err != nil {
		return 0, err
	}
	// the note (event), not a user message: the next run must not look like it started from the chat
	t.note(r.ProjectID, lead.ID, fmt.Sprintf("The user approved your request: %q is now on your team. Give it work with create_task.", a.Name), false)
	if r.TaskID != nil {
		if task := t.callerTask(*r.TaskID); task != nil {
			t.taskEvent(*task, "agent_approved", actorUser, fmt.Sprintf("Approved agent %q", a.Name))
		}
	}
	r.Status, r.AgentID = store.AgentRequestApproved, &a.ID
	t.emit(r.ProjectID, "agent", map[string]int64{"id": a.ID})
	t.emit(r.ProjectID, "agent_request", r)
	return r.ProjectID, nil
}

// DismissAgentRequest closes the request without an agent and tells the lead.
func (t *Team) DismissAgentRequest(id int64) error {
	t.work.Lock()
	r, err := t.st.GetAgentRequest(id)
	if err == nil {
		err = t.st.DismissAgentRequest(id)
	}
	if err != nil {
		t.work.Unlock()
		return err
	}
	t.note(r.ProjectID, r.LeadID, fmt.Sprintf("The user dismissed your request to add %q. Continue with your current team.", r.Spec.Name), false)
	if r.TaskID != nil {
		if task := t.callerTask(*r.TaskID); task != nil {
			t.taskEvent(*task, "agent_dismissed", actorUser, fmt.Sprintf("Dismissed agent %q", r.Spec.Name))
		}
	}
	r.Status = store.AgentRequestDismissed
	t.emit(r.ProjectID, "agent_request", r)
	t.work.Unlock()
	t.Kick(r.ProjectID)
	return nil
}
```

Notes:
- `LinksChanged` takes `t.work` itself, which is why `addAgent` / `removeAgent` / `approveAgentRequest` are separate and release the lock (through `defer`) before.
- Check in `internal/team/events.go` that `taskEvent` does not require `t.work` (it is already called under lock from other tools) and that `actorUser` is `"You"`.
- If `models` imports something from `team` (a cycle), stop and report; it should not (`internal/models` is a list of models).

- [ ] **Step 4:** `go test ./internal/team/` and `go test -race ./internal/team/` -> PASS (including the existing tests).
- [ ] **Step 5:** `gofmt -l internal/team` empty; commit: `team: add_agent / remove_agent, approval and dismissal`

---

### Task 4: Prompt: the paragraph about `add_agent`

**Files:**
- Modify: `internal/prompt/prompt.go` (`Links`, `LinksFor`, `System`)
- Modify: `internal/prompt/prompt_test.go`

**Interfaces:**
- Produces: `Links.CanAddAgents bool` (lead or root), computed in `LinksFor`.

- [ ] **Step 1: The test** (in `prompt_test.go`; follow how `TestSystemRoles` / `TestLinksFor` build the project and the agents and use the same helpers):

```go
func TestSystemAddAgents(t *testing.T) {
	p := store.Project{Name: "P", Goal: "G"}
	lead := store.Agent{ID: 1, Name: "Lead"}
	worker := store.Agent{ID: 2, Name: "Rook", ParentID: ptrID(1)}
	team := []store.Agent{lead, worker}
	if l := LinksFor(lead, team); !l.CanAddAgents {
		t.Fatal("radacina/liderul poate adauga agenti")
	}
	if l := LinksFor(worker, team); l.CanAddAgents {
		t.Fatal("un worker cu sef nu poate")
	}
	solo := store.Agent{ID: 3, Name: "Solo"}
	if l := LinksFor(solo, []store.Agent{solo}); !l.CanAddAgents {
		t.Fatal("radacina fara echipa poate")
	}
	if s := System(p, lead, LinksFor(lead, team)); !strings.Contains(s, "mcp__team__add_agent") || !strings.Contains(s, "mcp__team__remove_agent") {
		t.Fatalf("liderul trebuie sa afle de add_agent:\n%s", s)
	}
	if s := System(p, worker, LinksFor(worker, team)); strings.Contains(s, "add_agent") {
		t.Fatal("workerul nu afla de add_agent")
	}
}
```

If `prompt_test.go` has no helper for `*int64`, add `func ptrID(v int64) *int64 { return &v }` (or use the existing one, under another name).

- [ ] **Step 2:** `go test ./internal/prompt/` -> FAIL.

- [ ] **Step 3: The implementation.** In `Links`, after `IsReviewer`: `CanAddAgents bool // lead or root: has add_agent / remove_agent`. In `LinksFor`: `l := Links{IsLead: r.IsLead, IsReviewer: r.IsReviewer, CanAddAgents: r.IsLead || r.IsRoot}`. Next to `howLead`:

```go
const howAddAgents = `You can grow your team with mcp__team__add_agent: only when no current member fits part of the work, ` +
	`or when you have independent sub-tasks to run in parallel. Check your team first. A new agent starts working when you ` +
	`give it a task with mcp__team__create_task. When an agent you added has no more work, remove it with mcp__team__remove_agent.`
```

In `System`, before `if l.IsReviewer {`: `if l.CanAddAgents { how = append(how, howAddAgents) }`.

- [ ] **Step 4:** `go test ./internal/prompt/ ./internal/team/` -> PASS (the tests in team that compare whole prompts, if there are any, are updated only with the new paragraph).
- [ ] **Step 5:** commit: `prompt: leads and roots learn about add_agent`

---

### Task 5: Web: API for requests and the common validation

**Files:**
- Create: `internal/web/api_agent_requests.go`
- Create: `internal/web/agent_requests_test.go`
- Modify: `internal/web/server.go` (routes, `fail`)
- Modify: `internal/web/api_projects.go` (`projectCard.AgentRequests`, `projectDetail.AgentRequests`)
- Modify: `internal/web/api_agents.go` (`apply` uses `team.CheckAgentFields`)

**Interfaces:**
- Consumes: Task 1 (store), Task 3 (`team.ApproveAgentRequest`, `team.DismissAgentRequest`, `team.AgentRequestError`, `team.CheckAgentFields`).
- Produces:
  - `POST /api/agent-requests/{id}/approve` and `POST /api/agent-requests/{id}/dismiss`: 204; 404 nonexistent; 409 closed or failed re-validation (`{"error": "<message>"}`).
  - `GET /api/projects/{id}`: `agentRequests: [{id, leadId, leadName, taskId, ref, spec, reason, createdAt}]` (always non-nil); the card: `agentRequests` (count).
  - The agents' JSON gets `createdBy` (from `store.Agent`).

- [ ] **Step 1: The tests** (`agent_requests_test.go`, with `setup`, `e.do`, `e.createProject`, `e.root`, `itoa` from `server_test.go`):

```go
package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"foreman/internal/mcp"
	"foreman/internal/store"
)

// requestFromLead makes an add_agent request from the project's root (without autonomy, so an open request).
func requestFromLead(t *testing.T, e *env, p store.Project, name string) store.AgentRequest {
	t.Helper()
	lead := e.root(t, p.ID)
	lead.Tools = []string{"write"}
	if err := e.st.UpdateAgent(lead); err != nil {
		t.Fatal(err)
	}
	c := mcp.Caller{ProjectID: p.ID, AgentID: lead.ID, CanAddAgents: true}
	if _, err := e.tm.AddAgent(c, mcp.AddAgentInput{Name: name, Role: "QA", Instructions: "test", Reason: "tests"}); err != nil {
		t.Fatal(err)
	}
	reqs, _ := e.st.ListOpenAgentRequests(p.ID)
	return reqs[len(reqs)-1]
}

func TestAgentRequestsInProject(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	r := requestFromLead(t, e, p, "Quinn")
	code, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	var d struct {
		AgentRequests []struct {
			ID       int64           `json:"id"`
			LeadName string          `json:"leadName"`
			Spec     store.AgentSpec `json:"spec"`
			Reason   string          `json:"reason"`
		} `json:"agentRequests"`
	}
	json.Unmarshal(raw, &d)
	if code != 200 || len(d.AgentRequests) != 1 || d.AgentRequests[0].ID != r.ID || d.AgentRequests[0].LeadName == "" ||
		d.AgentRequests[0].Spec.Name != "Quinn" || d.AgentRequests[0].Reason != "tests" {
		t.Fatalf("%d %s", code, raw)
	}
	_, raw = e.do(t, "GET", "/api/projects", nil)
	if !strings.Contains(string(raw), `"agentRequests":1`) {
		t.Fatalf("cardul: %s", raw)
	}
}

func TestApproveAgentRequestAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	r := requestFromLead(t, e, p, "Quinn")
	if code, raw := e.do(t, "POST", "/api/agent-requests/"+itoa(r.ID)+"/approve", nil); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	a, err := e.st.FindAgentByName(p.ID, "Quinn")
	if err != nil || a.CreatedBy == nil {
		t.Fatalf("%+v %v", a, err)
	}
	if code, _ := e.do(t, "POST", "/api/agent-requests/"+itoa(r.ID)+"/approve", nil); code != http.StatusConflict {
		t.Fatalf("a doua aprobare: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/agent-requests/9999/approve", nil); code != http.StatusNotFound {
		t.Fatalf("inexistenta: %d", code)
	}
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	if !strings.Contains(string(raw), `"createdBy":`+itoa(*a.CreatedBy)) {
		t.Fatalf("createdBy lipseste din agenti: %s", raw)
	}
}

func TestApproveAgentRequestNameTakenAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	r := requestFromLead(t, e, p, "Quinn")
	e.addWorker(t, p.ID, "Quinn")
	code, raw := e.do(t, "POST", "/api/agent-requests/"+itoa(r.ID)+"/approve", nil)
	if code != http.StatusConflict || !strings.Contains(string(raw), `already exists`) {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestDismissAgentRequestAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	r := requestFromLead(t, e, p, "Quinn")
	if code, raw := e.do(t, "POST", "/api/agent-requests/"+itoa(r.ID)+"/dismiss", nil); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/agent-requests/"+itoa(r.ID)+"/dismiss", nil); code != http.StatusConflict {
		t.Fatalf("a doua oara: %d", code)
	}
}
```

- [ ] **Step 2:** `go test ./internal/web/ -run AgentRequest` -> FAIL.

- [ ] **Step 3: `api_agent_requests.go`:**

```go
package web

import (
	"net/http"
	"time"

	"foreman/internal/store"
)

// agentRequestView is an open add_agent request, as the UI sees it.
type agentRequestView struct {
	ID        int64           `json:"id"`
	LeadID    int64           `json:"leadId"`
	LeadName  string          `json:"leadName"`
	TaskID    *int64          `json:"taskId"`
	Ref       string          `json:"ref"` // T-3, empty if the request did not come from a task
	Spec      store.AgentSpec `json:"spec"`
	Reason    string          `json:"reason"`
	CreatedAt time.Time       `json:"createdAt"`
}

// agentRequestViews returns the project's open requests (the list is always non-nil).
func (s *Server) agentRequestViews(projectID int64, agents []store.Agent, tasks []store.Task) ([]agentRequestView, error) {
	reqs, err := s.st.ListOpenAgentRequests(projectID)
	if err != nil {
		return nil, err
	}
	out := make([]agentRequestView, 0, len(reqs))
	for _, r := range reqs {
		v := agentRequestView{ID: r.ID, LeadID: r.LeadID, TaskID: r.TaskID, Spec: r.Spec, Reason: r.Reason, CreatedAt: r.CreatedAt}
		if lead, ok := store.FindAgent(agents, r.LeadID); ok {
			v.LeadName = lead.Name
		}
		if r.TaskID != nil {
			for _, t := range tasks {
				if t.ID == *r.TaskID {
					v.Ref = t.Ref()
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) approveAgentRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.ApproveAgentRequest(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dismissAgentRequest(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.DismissAgentRequest(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

(The SSE events are emitted by team; check in `server.go` that `s.team` is the field's name — `getProject` uses `s.team.StuckTasks`, so yes.)

- [ ] **Step 4: The wiring.**
  - `server.go`, next to the `/api/access/...` routes:
    ```go
    	mux.HandleFunc("POST /api/agent-requests/{id}/approve", s.approveAgentRequest)
    	mux.HandleFunc("POST /api/agent-requests/{id}/dismiss", s.dismissAgentRequest)
    ```
  - `fail`: `var are team.AgentRequestError` and a new case before `errors.Is(err, store.ErrNotFound)`:
    ```go
    	case errors.As(err, &are):
    		writeErr(w, http.StatusConflict, are.Error())
    ```
    (`store.ErrConflict` -> 409 already exists.)
  - `api_projects.go`: in `projectCard`, after `AccessRequests`:
    ```go
    // AgentRequests: open requests of leads to add agents
    	AgentRequests int `json:"agentRequests"`
    ```
    in `card`, after `CountOpenAccessRequests`: `if c.AgentRequests, err = s.st.CountOpenAgentRequests(p.ID); err != nil { return projectCard{}, nil, nil, nil, err }`.
    In `projectDetail`, after `Access`:
    ```go
    // AgentRequests: the open add_agent requests (always non-nil)
    	AgentRequests []agentRequestView `json:"agentRequests"`
    ```
    Note: `projectDetail` embeds `projectCard`, which already has the JSON field `agentRequests` (the count). The field in `projectDetail` is less deep, so `encoding/json` picks it and the count disappears from the detail (it stays in the project list). That is what we want: in the detail the UI counts the list. In `getProject`, after `accessViews`: `agentReqs, err := s.agentRequestViews(p.ID, agents, tasks)` (with `fail` on error) and `AgentRequests: agentReqs` in the `projectDetail` literal.
  - `api_agents.go`, in `apply`: replace the checks for name, model, tools and the `maxLen` block with a single check after the fields are copied:
    ```go
    	if err := team.CheckAgentFields(a); err != nil {
    		return badRequest(err.Error())
    	}
    ```
    Keep `strings.TrimSpace` on the name and the rest of the copying exactly as now. Remove the imports left unused (`models`, `prompt`, `slices` if they are no longer used in the file).

- [ ] **Step 5:** `go test ./internal/web/` -> PASS (including the existing agent tests: the error messages are the same); `go vet ./...`.
- [ ] **Step 6:** commit: `web: API for the add_agent requests`

---

### Task 6: UI: requests in "Needs you", "Added by", CLAUDE.md, the final verification

**Files:**
- Create: `internal/web/static/js/agent-requests.js`
- Modify: `internal/web/static/js/workspace.js` (~84-96 the "Needs you" strip, `renderNeeds` ~243-265)
- Modify: `internal/web/static/js/projects.js:89` (the "needs you" count)
- Modify: `internal/web/static/js/agent.js` ("Added by" line)
- Modify: `internal/web/static/js/canvas.js:216` (tooltip on the node)
- Modify: `internal/web/static/css/app.css` (only if needed, see Step 4)
- Modify: `CLAUDE.md` (the Status section)

**Interfaces:**
- Consumes: `project.agentRequests` (the list from Task 5), `agent.createdBy`, the approve/dismiss routes.

- [ ] **Step 1: `agent-requests.js`** (in the style of `access.js`):

```js
import { api } from "./api.js";
import { el, avatar, kindOf, toast } from "./ui.js";

// agentRequestBox: a lead asks for a new agent ("Lead wants to add Quinn"), with
// the role, model, tools, reason and instructions (collapsed). Buttons:
// Approve, Dismiss. onDone is called after a successful action; on error
// (e.g. the name was taken in the meantime) a toast appears and the card stays.
export function agentRequestBox(r, { lead, onDone }) {
  const s = r.spec || {};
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
  const tools = (s.tools || []).length ? s.tools.join(", ") : "read only";
  const more = el("details", { class: "agent-request-more" },
    el("summary", {}, "Show instructions"),
    el("p", { class: "question-text" }, s.instructions || ""));
  return el("div", { class: "question agent-request" },
    el("div", { class: "question-head" }, lead ? avatar(lead.name, kindOf(lead), 20) : null,
      el("strong", {}, `${r.leadName || "A lead"} wants to add ${s.name}`),
      r.ref ? ` · ${r.ref}` : null),
    el("p", { class: "question-text" }, `${s.role} · ${s.model} · tools: ${tools}`),
    el("p", { class: "question-text" }, r.reason),
    more,
    el("div", { class: "actions" },
      act("Approve", "btn small primary", `/api/agent-requests/${r.id}/approve`),
      act("Dismiss", "btn small", `/api/agent-requests/${r.id}/dismiss`)));
}
```

- [ ] **Step 2: `workspace.js`.**
  - Import: `import { agentRequestBox } from "./agent-requests.js";`
  - Next to `accessList`: `const agentReqList = el("div", { class: "needs-agent-requests" });` and add it to `needsBox` after `accessList`.
  - Next to `let accessKey = null;`: `let agentReqKey = null; // the ids of the agent requests drawn last time`.
  - Next to `accessNode`:
    ```js
      // agentReqNode: the box of an add_agent request (a lead wants a new agent)
      function agentReqNode(r) {
        return agentRequestBox(r, {
          lead: state.project.agents.find((a) => a.id === r.leadId),
          onDone: reload,
        });
      }
    ```
  - In `renderNeeds`: `const agentReqs = state.project.agentRequests || [];`, add `agentReqs.length` to `total`, and at the end:
    ```js
        const rKey = agentReqs.map((r) => r.id).join(",");
        if (rKey !== agentReqKey) {
          agentReqKey = rKey;
          agentReqList.replaceChildren(...agentReqs.map(agentReqNode));
        }
    ```
  - SSE: `scheduleReload()` is called on any event (including `agent_request`); check in the event handler (look for `scheduleReload` in `workspace.js`) that there is no list of allowed types. If there is, add `"agent_request"`.
- [ ] **Step 3: `projects.js:89`:** add `+ (p.agentRequests || 0)` to `asks` and update the comment (`..., requests for new agents`).
- [ ] **Step 4: "Added by".**
  - `agent.js`, in `agentEditor`: `const addedBy = a.createdBy ? project.agents.find((x) => x.id === a.createdBy) : null;` and, the first element of the form (look where the returned content is built), `addedBy ? el("p", { class: "hint" }, \`Added by ${addedBy.name}\`) : null`.
  - `canvas.js`, in `agentNode`, the first child of `g` (before `svg("g", { "clip-path": ... })`): `a.createdBy ? svg("title", {}, "Added by " + (project.agents.find((x) => x.id === a.createdBy)?.name || "a lead")) : null`. Check in `canvas.js` that the `svg` helper ignores `null` children (as `el` does); `(project.questions || []).some(...) ? ... : null` from the same node shows that it does.
  - `app.css`: `.needs-agent-requests` gets the same rule as `.needs-access` (`display: contents;`, line 355: add the selector to the list). For `details.agent-request-more summary` add `cursor: pointer; color: var(--soft);` with the comment `/* add_agent requests */` only if it looks misaligned in the screenshot.
- [ ] **Step 5: JS check:** copy `agent-requests.js`, `workspace.js`, `projects.js`, `agent.js`, `canvas.js` as `.mjs` into a temporary folder and run `node --check` on each.
- [ ] **Step 6: Verification in the browser** (memory: screenshots with headless Chrome through CDP, with a separate HOME and a copy of the database, port 7790, a new `--user-data-dir` so that it does not pick up old JS from the cache; stop the test server by PID, not by path). Create in the database copy an open request (for example with `sqlite3` an INSERT into `agent_requests` for a project's root) and an agent with `created_by`. Screenshots: the "Needs you" strip with the request card (and with "Show instructions" open), the canvas (the tooltip does not show in the screenshot: check through CDP `document.querySelector('[data-agent="<id>"] title').textContent`), the agent's panel with "Added by". Press Approve through CDP and check that the agent appears on the canvas and the card disappears.
- [ ] **Step 7: `CLAUDE.md`** (`agentdash/CLAUDE.md`), the Status section, after the Flow paragraph:

```
Done (lead adds agents, spec in docs/superpowers/specs/2026-10-06-foreman-lead-adds-agents-design.md):
MCP tools add_agent / remove_agent for leads and roots (including without a team); the agent goes under the lead, with
tools from the lead's own, max 6 added; directly with Full autonomy or at the user's request from the chat, otherwise
approval in "Needs you" (agent_requests); remove = detach.
```

- [ ] **Step 8: The full verification:** `go vet ./...`, `go build -race ./cmd/foreman`, `go test ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman`, `GOOS=windows go build ./cmd/foreman` (delete the binaries produced by the cross-compile if they were not there before: `foreman` and `foreman.exe` already exist in the repo and are ignored or not, check `git status`).
- [ ] **Step 9:** commit: `ui: the add_agent requests in Needs you, "Added by" on the agent`
