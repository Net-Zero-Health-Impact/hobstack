# Read-only chat, changes in tasks — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A run without a task (chat, notifications, comments) is read-only; the agent starts a task for any change, with the new `start_task` tool.

**Architecture:** In `startRun`, when `taskID == 0`, the agent's tools go through `prompt.ReadOnlyTools` only for `--settings` (the system prompt stays the same, so the session does not reset), grants do not apply and the turn gets the line `prompt.ReadOnlyTurn`. Write denials in these runs do not make access requests. `start_task` (MCP, only `TaskID == 0`) creates a Queued task for the calling agent.

**Tech Stack:** Go (stdlib, modernc.org/sqlite).

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-chat-read-only-design.md`

## Global Constraints

- `go vet ./...` and `go build -race ./...` must pass; `go test ./...` green.
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- Everything the user sees and the agents' prompts: English. Code comments: Romanian, without diacritics.
- New dependencies: none. No new migration.
- The system prompt (`prompt.System`) does NOT depend on the kind of run: otherwise the session hash changes between chat and task and
  the agent loses context at every switch.
- Commits: `area: short description in Romanian`.

## Review Focus

1. The chat -> task switch keeps the session: the system prompt and the hash are identical between a run without a task and one on a task — test in Task 2 (`TestReadOnlyRunKeepsSession`).
2. A lead who decides (Accept / Send back) in a run without a task can still use its MCP tools (create_task, accept_task, send_back) — only Edit/Write/Bash are cut; the test in Task 2 checks that `mcp__team__*` stays in allow.
3. An agent without a lead and without a team (solo) gets `start_task`; in a run on a task nobody gets it — test in Task 3 (the tool list).
4. `start_task` does not make the agent its own decider (`CreatorID` empty) and respects `ByUser` only for chat messages (not answers/comments) — test in Task 3.
5. `Read` / `WebFetch` denials in a run without a task still make requests (only Edit/Write/NotebookEdit/Bash are ignored) — test in Task 2.

---

### Task 1: Prompt — the read-only tools and the line in the turn

**Files:**
- Modify: `internal/prompt/settings.go` (toolRules: `git-read`; `ReadOnlyTools`)
- Modify: `internal/prompt/prompt.go` (`ReadOnlyTurn`, `howSolo`)
- Test: `internal/prompt/settings_test.go`, `internal/prompt/prompt_test.go`

**Interfaces:**
- Produces:
  - `prompt.ReadOnlyTools(tools []string) []string`
  - `const prompt.ReadOnlyTurn string`

- [ ] **Step 1: The tests (they fail)**

In `internal/prompt/settings_test.go`:

```go
func TestReadOnlyTools(t *testing.T) {
	got := ReadOnlyTools([]string{"write", "shell", "packages", "git", "web"})
	if !slices.Equal(got, []string{"git-read", "web"}) {
		t.Fatalf("%v", got)
	}
	if got := ReadOnlyTools(nil); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	raw := Settings(ReadOnlyTools([]string{"write", "shell", "git"}), "/w", nil, nil, nil)
	var cfg struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Edit", "Write", "Bash", "Bash(git add:*)", "Bash(git commit:*)"} {
		for _, a := range cfg.Permissions.Allow {
			if a == bad || strings.HasPrefix(a, "Edit(") || strings.HasPrefix(a, "Write(") {
				t.Fatalf("%s in allow: %s", bad, raw)
			}
		}
	}
	for _, want := range []string{"Read", "mcp__team__*", "Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git blame:*)"} {
		if !slices.Contains(cfg.Permissions.Allow, want) {
			t.Fatalf("lipseste %s: %s", want, raw)
		}
	}
}
```

In `internal/prompt/prompt_test.go`:

```go
func TestReadOnlyTurnAndSolo(t *testing.T) {
	if !strings.Contains(ReadOnlyTurn, "mcp__team__start_task") || !strings.Contains(ReadOnlyTurn, "read-only") {
		t.Fatal(ReadOnlyTurn)
	}
	got := System(store.Project{Name: "X"}, store.Agent{Name: "A"}, Links{})
	if strings.Contains(got, "do the requested work") || !strings.Contains(got, "mcp__team__start_task") {
		t.Fatalf("%s", got)
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/prompt/ -run 'ReadOnly'`
Expected: FAIL at compile time (`ReadOnlyTools`, `ReadOnlyTurn` undefined).

- [ ] **Step 3: The implementation**

`internal/prompt/settings.go`, in `toolRules` add (after `"git"`):

```go
	// git-read: git read-only, in runs without a task (internal name, does not appear in the UI)
	"git-read": {"Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git blame:*)"},
```

In `Settings`, the loop `for _, name := range ValidTools` does not know about `git-read`; change only the loop head, so the old
order stays:

```go
	for _, name := range append(slices.Clone(ValidTools), "git-read") {
```

(the rest of the loop, with `if !slices.Contains(tools, name) { continue }` and the handling of `write`, stays the same.)

At the end, the new function:

```go
// ReadOnlyTools: the tools of a run without a task (chat, notifications): without write, shell and packages,
// git read-only; web stays. Changes are made only in tasks.
func ReadOnlyTools(tools []string) []string {
	out := []string{}
	for _, name := range tools {
		switch name {
		case "git":
			out = append(out, "git-read")
		case "web":
			out = append(out, "web")
		}
	}
	return out
}
```

`internal/prompt/prompt.go`:

```go
const howSolo = `You talk directly with the user and have no team. Answer their messages; any change to the project is done in a task you start with mcp__team__start_task.`

// ReadOnlyTurn: the line in the turn of a run without a task (chat, notifications, comments). It is in the turn, not in the system
// prompt, so the session is the same for runs with and without a task.
const ReadOnlyTurn = `This conversation is read-only: you can read and analyze, but not change files or run commands that change anything. ` +
	`When the user asks for a change, start a task (mcp__team__start_task for yourself, mcp__team__create_task for your team) ` +
	`and stop: the work continues in the task. For analysis or questions, answer here; create a task only if the user asks for one. ` +
	`If a comment on a finished task needs changes, start a follow-up task with continues set to that task.`
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/prompt/`
Expected: PASS (if an old test looks for the text "do the requested work", update it to the new `howSolo`).

- [ ] **Step 5: Commit**

```bash
git add internal/prompt
git commit -m "prompt: read-only tools for runs without a task and the read-only line in the turn"
```

---

### Task 2: Runs without a task are read-only

**Files:**
- Modify: `internal/team/run.go` (`startRun`, `recordDenials`)
- Test: `internal/team/readonly_test.go` (nou)

**Interfaces:**
- Consumes: `prompt.ReadOnlyTools`, `prompt.ReadOnlyTurn` (Task 1)

- [ ] **Step 1: The tests (they fail)**

`internal/team/readonly_test.go`:

```go
package team

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"foreman/internal/prompt"
	"foreman/internal/runner"
	"foreman/internal/store"
)

// allowOf returns permissions.allow from a run's --settings.
func allowOf(t *testing.T, spec runner.Spec) []string {
	t.Helper()
	var cfg struct {
		Permissions struct{ Allow []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(argAfter(spec.Args, "--settings")), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Permissions.Allow
}

func chatRun(t *testing.T, f *fixture, a store.Agent, text string) runner.Spec {
	t.Helper()
	f.tm.work.Lock()
	_, err := f.tm.addUserMessage(a, text, nil, false, false)
	f.tm.work.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	return f.fs.last(t, a)
}

func TestChatRunIsReadOnly(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write", "shell", "git"}
	f.st.UpdateAgent(f.rook)
	f.st.AddCommandGrant(f.p.ID, f.rook.ID, nil, "make deploy") // old chat grant: no longer applies
	run := chatRun(t, f, f.rook, "change the discount rule")
	allow := allowOf(t, run)
	for _, a := range allow {
		if a == "Bash" || strings.HasPrefix(a, "Edit") || strings.HasPrefix(a, "Write") || a == "Bash(make deploy:*)" || a == "Bash(git commit:*)" {
			t.Fatalf("%s in allow la un run de chat: %v", a, allow)
		}
	}
	if !slices.Contains(allow, "mcp__team__*") || !slices.Contains(allow, "Bash(git log:*)") {
		t.Fatalf("%v", allow)
	}
	if !strings.Contains(argAfter(run.Args, "-p"), prompt.ReadOnlyTurn) {
		t.Fatal("lipseste linia read-only din tura")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone})
	// the run on a task has the full tools
	f.task(t, "Change", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	work := f.fs.last(t, f.rook)
	if !slices.Contains(allowOf(t, work), "Bash") || strings.Contains(argAfter(work.Args, "-p"), prompt.ReadOnlyTurn) {
		t.Fatalf("run pe task: %v", allowOf(t, work))
	}
}

// chat -> task: same system prompt, so the same Claude session (--resume)
func TestReadOnlyRunKeepsSession(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write", "shell"}
	f.st.UpdateAgent(f.rook)
	run := chatRun(t, f, f.rook, "hi")
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-1"})
	f.task(t, "Change", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	work := f.fs.last(t, f.rook)
	if argAfter(work.Args, "--append-system-prompt") != argAfter(run.Args, "--append-system-prompt") || argAfter(work.Args, "--resume") != "s-1" {
		t.Fatalf("sesiunea nu continua: resume=%q", argAfter(work.Args, "--resume"))
	}
}

// write denials in a run without a task are intentional; WebFetch still makes a request
func TestChatRunWriteDenialsMakeNoRequest(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write", "shell"}
	f.st.UpdateAgent(f.rook)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID}, f.rook, []runner.Denial{
		{Tool: "Edit", Detail: "app/x.php"}, {Tool: "Write", Detail: "a"}, {Tool: "NotebookEdit"}, {Tool: "Bash", Detail: "php artisan test"},
		{Tool: "WebFetch", Detail: "https://x.dev"},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Tool != "WebFetch" {
		t.Fatalf("%+v", reqs)
	}
}
```

(`mustReconcile`, `f.fs.last`, `f.fs.finish`, `argAfter` exist in the team tests; `runner.Outcome.SessionID` exists; the turn is
the argument after `-p`.)

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/team/ -run 'ChatRun|ReadOnlyRun'`
Expected: FAIL on assertions (allow has `Bash`, the line is missing; the denials make requests).

- [ ] **Step 3: `startRun`**

In `internal/team/run.go`, `startRun`, right after `turn` receives the files and Library block (before
`linkedProjects`), add:

```go
	// run without a task (chat, notifications, comments): read-only; changes are made in tasks (start_task / create_task).
	// Only the permissions change: the system prompt stays the same, so the session continues between chat and task.
	runTools := a.Tools
	if taskID == 0 {
		runTools = prompt.ReadOnlyTools(a.Tools)
		turn += "\n\n" + prompt.ReadOnlyTurn
	}
```

Then:
- the grants: `granted, err := t.st.CommandGrants(a.ID, taskID)` becomes conditional:

```go
	// the grants from "Needs you": the run's task's; a run without a task gets nothing
	var granted []string
	if taskID != 0 {
		if granted, err = t.st.CommandGrants(a.ID, taskID); err != nil {
			log.Printf("agent %d: command grants: %v", a.ID, err)
			granted = nil
		}
	}
```

- `CanWrite: slices.Contains(a.Tools, "write")` in `mcp.Caller` becomes `CanWrite: slices.Contains(runTools, "write")`.
- `t.args(...)` receives the agent with the run's tools: before `spec := runner.Spec{`:

```go
	runAgent := a
	runAgent.Tools = runTools
```

and `Args: append(t.args(p, runAgent, system, turn, mcpCfg, resume, libBuild, cmdDeny, granted), extraArgs...)`.
`system`, `hash` and `pl.BlockedCommands` stay computed from `a` (the full tools).

- [ ] **Step 4: `recordDenials`**

In the loop in `recordDenials`, after the check `if d.Tool == "Task" || prompt.AlwaysDeniedTool(d.Tool) { continue }`:

```go
		// run without a task: writing is cut on purpose (the agent starts a task), it is not an access request
		if ar.taskID == 0 && slices.Contains([]string{"Edit", "Write", "NotebookEdit", "Bash"}, d.Tool) {
			continue
		}
```

- [ ] **Step 5: Run the tests**

Run: `go test ./internal/team/`
Expected: PASS. Old tests that may change: the ones that make access requests from runs without a task
(`activeRun{projectID: f.p.ID}` without `taskID` in `commands_test.go`: `TestBlockCommandAndNonCommandRequest`,
`TestDenyingRuleFallback`, `TestDenialClassifiedOnFullCommand`, `TestBlockInProjectDismissesSamePrefix`,
`TestAllowInProjectSkipsAgentsWithoutShell`) and `TestAllowOnceGrantLifecycle` (the chat run). For each one: give it a
task (`task := f.task(t, "X", <agent>, store.StatusInProgress)` and `activeRun{projectID: f.p.ID, taskID: task.ID}`),
because the rule under test is about runs on a task. In `TestAllowOnceGrantLifecycle`, the chat run must now have
`Bash(git push:*)` in deny and no `Bash` in allow (read-only) — the existing assertion "the task's grant reached chat"
stays valid.

- [ ] **Step 6: Commit**

```bash
git add internal/team
git commit -m "team: runs without a task are read-only; their write denials make no requests"
```

---

### Task 3: The `start_task` tool

**Files:**
- Modify: `internal/mcp/tools.go` (the definition, `toolsFor`)
- Modify: `internal/mcp/server.go` (`Backend.StartTask`, dispatch)
- Modify: `internal/mcp/server_test.go` (fakeBackend, the tool lists)
- Modify: `internal/store/tasks.go` (`CountSelfStarted`)
- Create: `internal/team/start_task.go`
- Test: `internal/team/start_task_test.go`, `internal/store/tasks_test.go`

**Interfaces:**
- Produces:
  - MCP `start_task(title, description?, continues?)`
  - `mcp.Backend.StartTask(c Caller, title, description, continues string) (string, error)`
  - `(*Team) StartTask(c mcp.Caller, title, description, continues string) (string, error)`
  - `(*Store) CountSelfStarted(agentID int64) (int, error)`
  - `team.MaxSelfStarted = 3`

- [ ] **Step 1: The tests (they fail)**

`internal/team/start_task_test.go`:

```go
package team

import (
	"strings"
	"testing"

	"foreman/internal/mcp"
	"foreman/internal/store"
)

func TestStartTaskFromChat(t *testing.T) {
	f := setup(t)
	run := chatRun(t, f, f.lead, "add the discount id to AWBDiscounts")
	c := f.caller(t, run)
	out, err := f.tm.StartTask(c, "Save DISCOUNTID", "on AWB generation", "")
	if err != nil || !strings.Contains(out, "Started T-1") {
		t.Fatalf("%q %v", out, err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	if task.AssigneeID != f.lead.ID || task.CreatorID != nil || !task.ByUser || task.StageID != nil {
		t.Fatalf("%+v", task)
	}
	if !f.hasMessage(f.lead.ID, "Started T-1: Save DISCOUNTID") {
		t.Fatal("lipseste nota din chat")
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	kinds := []string{}
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "requested,created,self_started" {
		t.Fatalf("%v", kinds)
	}
}

func TestStartTaskRules(t *testing.T) {
	f := setup(t)
	// in a run on a task: refused
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	if _, err := f.tm.StartTask(mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, TaskID: task.ID}, "x", "", ""); err == nil || !strings.Contains(err.Error(), "already working on T-1") {
		t.Fatalf("%v", err)
	}
	// without a user message (notification): ByUser false, the lead decides
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID}
	if _, err := f.tm.StartTask(c, "Fix", "", ""); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 2, store.StatusQueued)
	if got.ByUser || got.CreatorID != nil {
		t.Fatalf("%+v", got)
	}
	// empty title
	if _, err := f.tm.StartTask(c, "  ", "", ""); err == nil {
		t.Fatal("titlu gol acceptat")
	}
	// the limit: max 3 open ones started by the agent
	f.tm.StartTask(c, "Two", "", "")
	f.tm.StartTask(c, "Three", "", "")
	if _, err := f.tm.StartTask(c, "Four", "", ""); err == nil || !strings.Contains(err.Error(), "3 open tasks") {
		t.Fatalf("%v", err)
	}
}

func TestStartTaskIgnoresStages(t *testing.T) {
	f := setup(t)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Build", Kind: "work", AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.StartTask(mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID}, "Mine", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, 1, store.StatusQueued); got.StageID != nil || got.AssigneeID != f.lead.ID {
		t.Fatalf("%+v", got)
	}
}
```

In `internal/store/tasks_test.go`:

```go
func TestCountSelfStarted(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	for i, kind := range []string{"self_started", "assigned", "self_started"} {
		task := Task{ProjectID: p.ID, Title: "t", AssigneeID: lead.ID}
		s.CreateTask(&task)
		s.AddTaskEvent(&TaskEvent{TaskID: task.ID, Kind: kind, Text: "x"})
		if i == 2 { // the third is Done: it no longer counts
			task.Status = StatusDone
			s.SaveTask(&task)
		}
	}
	if n, err := s.CountSelfStarted(lead.ID); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
```

In `internal/mcp/server_test.go`:
- `fakeBackend` primeste:

```go
func (f *fakeBackend) StartTask(c Caller, title, desc, continues string) (string, error) {
	f.calls = append(f.calls, "start_task|"+title+"|"+desc+"|"+continues)
	return "Started T-1", f.err
}
```

- in `TestToolsListByRole`, the expected lists for callers without a task (`lead`, `sublead`, `reviewer`, `solo`) get
  `start_task` before `ask_user`: `"create_task,list_tasks,accept_task,send_back,start_task,ask_user"`,
  `"create_task,list_tasks,accept_task,send_back,report_done,tick_left_for_user,comment_task,start_task,ask_user"`,
  `"report_done,review_approve,review_reject,tick_left_for_user,comment_task,start_task,ask_user"`, `"start_task,ask_user"`;
  `worker` (TaskID 5) stays unchanged. In the other tests that compare exact lists (`TestStageTools`,
  `TestAddAgentTools` etc.), add `,start_task` before `,ask_user` only where the caller has `TaskID == 0`;
  `DraftID` / `SetupID` do not get `start_task`.
- a call test:

```go
func TestCallStartTask(t *testing.T) {
	fb, ts := setup(t)
	rpc(t, ts, "solo", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"start_task","arguments":{"title":"Fix","description":"d","continues":"T-2"}}}`)
	if len(fb.calls) != 1 || fb.calls[0] != "start_task|Fix|d|T-2" {
		t.Fatalf("%v", fb.calls)
	}
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"start_task","arguments":{"title":"x"}}}`)
	if raw, _ := json.Marshal(resp); !strings.Contains(string(raw), "not available") {
		t.Fatalf("worker pe task: %s", raw)
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/mcp/ ./internal/store/ ./internal/team/ -run 'StartTask|SelfStarted|ToolsList'`
Expected: FAIL at compile time (`StartTask`, `CountSelfStarted` undefined).

- [ ] **Step 3: MCP**

`internal/mcp/tools.go`:

```go
// startTaskTool: in runs without a task (chat), the agent starts a task for a requested change.
var startTaskTool = Tool{
	Name:        "start_task",
	Description: "Starts a task assigned to you for a change the user asked for in this conversation. Changes are made only in tasks: call it, then stop; the task starts right after this run with the same conversation.",
	InputSchema: schema([]string{"title"}, map[string]any{
		"title":       str("Short, clear title"),
		"description": str("What needs to be done, acceptance criteria, relevant files"),
		"continues":   str(continuesArg),
	}),
}
```

In `toolsFor`, right before `out = append(out, askUserTool)`:

```go
	// run without a task (chat, notifications): changes are made only in tasks, started by the agent
	if c.TaskID == 0 {
		out = append(out, startTaskTool)
	}
```

`internal/mcp/server.go`: in the `Backend` interface, after `CreateTask`:
`StartTask(c Caller, title, description, continues string) (string, error)`; in `call`, after `case "create_task":`:

```go
	case "start_task":
		text, err = s.backend.StartTask(c, arg("title"), arg("description"), arg("continues"))
```

- [ ] **Step 4: Store**

In `internal/store/tasks.go`:

```go
// CountSelfStarted: the open tasks (not Done / archived) started by the agent with start_task (the self_started event).
func (s *Store) CountSelfStarted(agentID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks t WHERE t.assignee_id = ? AND t.status NOT IN ('done', 'archived')
		AND EXISTS (SELECT 1 FROM task_events e WHERE e.task_id = t.id AND e.kind = 'self_started')`, agentID).Scan(&n)
	return n, err
}
```

- [ ] **Step 5: Team**

`internal/team/start_task.go`:

```go
package team

import (
	"errors"
	"fmt"
	"strings"

	"foreman/internal/mcp"
	"foreman/internal/store"
)

// MaxSelfStarted: how many open tasks started with start_task an agent can have (anti-loop).
const MaxSelfStarted = 3

// StartTask is the start_task tool: in a run without a task, the agent starts a task for
// the requested change. CreatorID stays empty (otherwise it would decide its own task): the lead decides,
// and for a request from chat (the run has a request) the user decides. No stages.
func (t *Team) StartTask(c mcp.Caller, title, description, continues string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	if c.TaskID != 0 {
		ref := "a task"
		if task, err := t.st.GetTask(c.TaskID); err == nil {
			ref = task.Ref()
		}
		return "", fmt.Errorf("you are already working on %s; do the work here", ref)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("title is required")
	}
	a, err := t.st.GetAgent(c.AgentID)
	if err != nil {
		return "", errors.New("your agent no longer exists")
	}
	open, err := t.st.CountSelfStarted(a.ID)
	if err != nil {
		return "", err
	}
	if open >= MaxSelfStarted {
		return "", fmt.Errorf("you already have %d open tasks you started yourself; finish those first", open)
	}
	threadID, err := t.threadFor(c.ProjectID, continues)
	if err != nil {
		return "", err
	}
	_, fromChat := t.requestOf(c.AgentID, c.RunID)
	task := store.Task{ProjectID: c.ProjectID, Title: title, Description: strings.TrimSpace(description),
		AssigneeID: a.ID, ThreadID: threadID, ByUser: fromChat}
	if err := t.st.CreateTask(&task); err != nil {
		return "", err
	}
	t.recordRequest(c, task, a.Name)
	t.taskMsg(task, "created", a.Name, a.Name, "Started by "+a.Name, briefBody(task.Title, task.Description))
	t.taskEvent(task, "self_started", a.Name, a.Name+" works on it")
	t.note(c.ProjectID, a.ID, fmt.Sprintf("Started %s: %s", task.Ref(), title), true)
	t.emit(c.ProjectID, "task", task)
	t.Kick(c.ProjectID)
	return fmt.Sprintf("Started %s. Stop now; the work continues in the task.", task.Ref()), nil
}
```

(Check: `t.note(..., true)` = a delivered/visible note in chat, as in `CreateTask`; `recordRequest` and `briefBody` exist in `tools.go`.)

- [ ] **Step 6: Ruleaza testele**

Run: `go vet ./... && go test ./internal/mcp/ ./internal/store/ ./internal/team/`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/mcp internal/store internal/team
git commit -m "mcp: start_task starts a task for the agent from chat (max 3 open, no stages)"
```

---

### Task 4: Verification, real verification and documentation

**Files:**
- Modify: `CLAUDE.md`, spec-ul (Status)

- [ ] **Step 1: The checks from the conventions**

```bash
go vet ./... && go build -race ./... && go test ./... \
 && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```
Expected: everything passes.

- [ ] **Step 2: Verification with the real claude (haiku, under 1 cent)**

In a temporary repo, run claude with a chat run's settings (`prompt.Settings(prompt.ReadOnlyTools([]string{"write","shell","git"}), dir, nil, nil, nil)`, printed with a small Go program or copied from a test) and `--permission-mode dontAsk`, asking for: `Edit README.md`, `echo x > a.txt`, `git log --oneline -1`, `git commit --allow-empty -m x`. Expected: Edit, the redirect and commit refused (in `permission_denials`), `git log` allowed. If the redirect `>` passes, write it in the ledger and report (a "read" command could write).

- [ ] **Step 3: Documentation**

`CLAUDE.md`, after the "task approvals" entry:

```
Done (read-only chat, spec in docs/superpowers/specs/2026-10-09-foreman-chat-read-only-design.md): a run without a task
(chat, notifications, comments) gets prompt.ReadOnlyTools (without write/shell/packages, git read-only) and the line
prompt.ReadOnlyTurn; the system prompt stays the same (the session continues). Changes are made in tasks: the MCP tool
start_task (only in runs without a task) creates a Queued task for the agent, without stages, empty CreatorID, ByUser for
requests from chat, max 3 open (the self_started event). Edit/Write/Bash denials in runs without a task do not make
access requests.
```

Spec: `Status: implemented (2026-10-09).`

- [ ] **Step 4: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-09-foreman-chat-read-only-design.md
git commit -m "docs: read-only chat, changes on a task"
```
