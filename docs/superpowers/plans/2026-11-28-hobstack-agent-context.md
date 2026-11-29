# Agent Context Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Claude session per task (project switch), a context counter, a threshold with handover on the agent's session, lessons from feedback into memory and memory with TTL, with measurement on Stats.

**Architecture:** Task sessions live in `task_sessions` (like `brainstorm_sessions`), chosen in `startRunOpts`. The runner measures the context from the usage of the last assistant message; `recordOutcome` saves it on the run and on the agent and marks `handover_due` past the threshold; `Reconcile` starts the handover run before the agent's work. The memory TTL is two new columns plus a filter in all reads and an expiry on the 1-minute ticker.

**Tech Stack:** Go (stdlib, modernc.org/sqlite), vanilla JS in `internal/web/static/js`.

**Spec:** `docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md`

## Global Constraints

- A single new migration: `internal/store/migrations/044_agent_context.sql`.
- `task_sessions` and `context_limit` off by default (`DEFAULT 0`).
- The threshold options in the UI: Off / 100K / 200K / 300K / 500K.
- `expires_in_days`: 1-90; 0 = permanent. Locked entries do not expire.
- Expiry = forget with the author `HobStack` and the reason `expired`.
- The lessons key: `lessons.<agent>.` with the normalized name (store.NormalizeMemoryKey) and cut at 20 characters.
- The block "Earlier work in this thread": max 3 tasks, report cut at 1500 characters, max 10 files per task, the block max 6000 characters.
- The block "Parent task T-N" in NotifyTurn: max 3 parents, description max 1500 characters.
- Everything the user sees and the prompts: English. Comments in the code: Romanian.
- `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack` pass; every changed JS passes `node --check` copied as `.mjs`.

## Review Focus

1. An agent with an undelivered chat message and a queue full of tasks (task_sessions on): the message must be answered before the next task, not after the queue empties. Test in Task 5.
2. A stopped or failed handover run: the session is cleared anyway and handover_due does not stay set (otherwise a loop of handovers). Test in Task 7.
3. An entry expired between two tickers: it does not appear in the index / search even if the forget has not run yet. Test in Task 2.
4. The switch turned off after being on: tasks go back to the agent's session without errors (the rows in task_sessions are ignored). Test in Task 4.
5. Two runs on the same task by different agents (stages): the second does not resume the first's session. Test in Task 4.

---

### Task 1: Migration 044 and the store for sessions and context

**Files:**
- Create: `internal/store/migrations/044_agent_context.sql`
- Create: `internal/store/task_sessions.go`, `internal/store/task_sessions_test.go`
- Modify: `internal/store/projects.go` (Project, projectCols, scanProject, UpdateProject), `internal/store/agents.go` (Agent, agentCols, scanAgent), `internal/store/runs.go`, `internal/store/accounts.go:177` (SetProjectAccount), `internal/store/chat.go:11` (StartNewChat)

**Interfaces:**
- Produces:
  - `Project.TaskSessions bool` (json `taskSessions`), `Project.ContextLimit int64` (json `contextLimit`), saved by `UpdateProject`.
  - `Agent.ContextTokens, Agent.ContextWindow int64` (json `contextTokens`, `contextWindow`), `Agent.HandoverDue bool` (json `-`).
  - `func (s *Store) TaskSession(taskID, agentID int64) (sessionID, hash string, err error)` (empty without a row, without an error)
  - `func (s *Store) SetTaskSession(taskID, agentID int64, sessionID, hash string) error` (upsert)
  - `func (s *Store) SetRunContext(runID string, tokens, window int64) error`
  - `func (s *Store) SetAgentContext(agentID, tokens, window int64) error`
  - `func (s *Store) SetHandoverDue(agentID int64, due bool) error`
  - `func (s *Store) ClearAgentSession(agentID int64) error`: session_id = '', prompt_hash = '', context 0, handover_due 0; does NOT change chat_from.
  - `func (s *Store) LastTaskRunContext(taskID int64) (tokens, window int64, err error)`: the last finished run on the task with context_tokens > 0.

- [ ] **Step 1: Write the migration**

```sql
ALTER TABLE projects ADD COLUMN task_sessions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN context_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN handover_due INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
CREATE TABLE task_sessions (
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  agent_id    INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  session_id  TEXT NOT NULL,
  prompt_hash TEXT NOT NULL,
  PRIMARY KEY (task_id, agent_id)
);
ALTER TABLE project_memory ADD COLUMN ttl_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE project_memory ADD COLUMN expires_at TEXT;
```

(The memory columns are used in Task 2; a single migration.)

- [ ] **Step 2: Write the failing tests** in `task_sessions_test.go`:
  - `TestTaskSessionRoundTrip`: without a row -> `"", "", nil`; after `SetTaskSession(t, a, "s1", "h1")` -> `"s1","h1"`; a second Set overwrites; another agent on the same task -> empty.
  - `TestTaskSessionsGoneWithAccountChange`: after `SetProjectAccount` with another account, `TaskSession` -> empty.
  - `TestClearAgentSessionKeepsChat`: an agent with a session, context 182000/1000000, handover_due; `ClearAgentSession` -> empty session, context 0, HandoverDue false, and `ListChat` shows the same messages (chat_from unchanged).
  - `TestStartNewChatResetsContext`: `StartNewChat` sets ContextTokens 0.
  - `TestProjectSessionSettingsSaved`: UpdateProject with TaskSessions true, ContextLimit 200000 -> GetProject returns them.
  - `TestLastTaskRunContext`: two runs on the task (64000, then 0) -> 64000.

- [ ] **Step 3: Run** `go test ./internal/store -run 'TaskSession|ClearAgentSession|StartNewChatResetsContext|ProjectSessionSettings|LastTaskRunContext'` — Expected: FAIL (undefined functions).

- [ ] **Step 4: Implement** the functions from Interfaces; `SetProjectAccount` also deletes the `task_sessions` of the project's tasks and sets context 0 on the agents (next to the deletion of brainstorm_sessions); `StartNewChat` sets context_tokens/window 0 and handover_due 0.

- [ ] **Step 5: Run** `go test ./internal/store` — Expected: PASS (and the old tests).

- [ ] **Step 6: Commit** `git commit -m "store: task sessions, agent context and session settings (migration 044)"`

---

### Task 2: Memory with TTL in the store

**Files:**
- Modify: `internal/store/memory.go`, `internal/store/memory_test.go`

**Interfaces:**
- Consumes: the columns `ttl_days`, `expires_at` from Task 1.
- Produces:
  - `Memory.TTLDays int` (json `ttlDays`), `Memory.ExpiresAt *time.Time` (json `expiresAt`).
  - `MemoryWrite.TTLDays *int`: nil = keep the existing ttl (0 on a new entry); a value = set it (0 = permanent).
  - `func (s *Store) TouchMemory(id int64, now time.Time) error`: expires_at = now + ttl_days (no-op at ttl 0).
  - `func (s *Store) ExpireMemory(projectID int64, now time.Time) ([]Memory, error)`: forget on the active, unlocked entries with expires_at <= now; returns what expired. `projectID 0` = all projects.
  - `const MemoryExpiredBy = "HobStack"`, `const MemoryExpiredReason = "expired"`.
  - `const MaxMemoryTTLDays = 90`.

- [ ] **Step 1: Failing tests** in `memory_test.go`:
  - `TestMemoryTTLSetAndKept`: SetMemory with TTLDays 7 -> ExpiresAt ~ now+7d; a SetMemory on the same key with TTLDays nil -> ttl 7 kept, ExpiresAt renewed; with TTLDays &0 -> ExpiresAt nil.
  - `TestMemoryTTLRange`: TTLDays 91 -> MemoryInputError.
  - `TestExpiredHiddenBeforeSweep` (Review Focus 3): an entry with expires_at in the past, without ExpireMemory -> missing from `ListMemory(pid,false)` and from `SearchMemory`.
  - `TestExpireMemory`: an expired entry, a locked expired one, a permanent one -> ExpireMemory returns only the first; it appears in ListMemory(pid,true) and the last version has Action "forget", AuthorName "HobStack", Reason "expired"; the locked one stays active.
  - `TestRestoreRenewsTTL`: RestoreMemory on an expired entry with ttl 7 -> ExpiresAt ~ now+7d.
  - `TestWriteRevivesExpired`: SetMemory on the expired key without TTLDays -> active, permanent.

- [ ] **Step 2: Run** `go test ./internal/store -run 'Memory|Expire|Revives'` — Expected: FAIL.

- [ ] **Step 3: Implement.** The active filter becomes `m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.locked = 1 OR m.expires_at > ?)` (now as RFC3339Nano text, like the other columns) in ListMemory, SearchMemory and GetMemoryByKey (an expired entry reads as deleted). setMemory: a write on a deleted OR expired key revives it; without TTLDays on revival = permanent.

- [ ] **Step 4: Run** `go test ./internal/store` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "store: memory TTL (expires_at, renew, expire)"`

---

### Task 3: The context from stream-json

**Files:**
- Modify: `internal/runner/tracker.go`, `internal/runner/runner.go:45` (Outcome), `internal/runner/tracker_test.go`

**Interfaces:**
- Produces: `Outcome.ContextTokens int64`, `Outcome.ContextWindow int64`.

- [ ] **Step 1: Failing tests** in `tracker_test.go`:
  - `TestTrackerContextFromLastAssistant`: two assistant lines with usage (input 2, cache_creation 2468, cache_read 683630) then (input 5, cache_creation 100, cache_read 700000) -> ContextTokens 700105.
  - `TestTrackerContextWindow`: a result with `modelUsage` having two models (`claude-haiku-5-5` outputTokens 10, contextWindow 200000; `claude-opus-5-5` outputTokens 5000, contextWindow 1000000) -> ContextWindow 1000000.
  - `TestTrackerNoContext`: without assistant -> 0, 0.

- [ ] **Step 2: Run** `go test ./internal/runner -run TrackerContext` — Expected: FAIL.

- [ ] **Step 3: Implement.** In `observeAssistant` (or `observe` on the assistant type) read `message.usage` and keep the last sum input + cache_creation + cache_read. In the result branch read `modelUsage` as `map[string]struct{OutputTokens int64 "json:\"outputTokens\""; ContextWindow int64 "json:\"contextWindow\""}` and choose the model with the most outputTokens. Copy into Outcome where `tokens` is copied.

- [ ] **Step 4: Run** `go test ./internal/runner` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "runner: context size and window per run"`

---

### Task 4: The session per task and recording the context

**Files:**
- Create: `internal/team/sessions.go`, `internal/team/sessions_test.go`
- Modify: `internal/team/run.go:150-170` (choosing the session), `internal/team/run.go:288-310` (args: `--resume` with the chosen session), `internal/team/run.go:404-425` (recordOutcome), `activeRun` (the new field)

**Interfaces:**
- Consumes: Task 1 (TaskSession, SetTaskSession, SetRunContext, SetAgentContext), Task 3 (Outcome.Context*).
- Produces:
  - `func (t *Team) sessionFor(p store.Project, a store.Agent, taskID int64, hash string) (sessionID, sessionHash string, onTask bool, err error)` in sessions.go. `onTask` = the session belongs to the task (saved in task_sessions).
  - `activeRun.taskSession bool`: set at start from `onTask`; recordOutcome uses it.
  - `func (t *Team) taskStarted(taskID int64) (bool, error)`: the task already has finished runs (also used in Task 6).

`sessionFor` rules:
1. `taskID == 0` or `!p.TaskSessions` -> the agent's session, `onTask=false`.
2. a row in task_sessions -> it, `onTask=true`.
3. without a row, the task has previous runs (`taskStarted`) and there is NO row at all for this task (another agent) -> the agent's session once (a task started before the setting), `onTask=true` (the result is saved on the task).
4. otherwise -> an empty session, `onTask=true`.

- [ ] **Step 1: Failing tests** in `sessions_test.go` (fixture `setup`, `f.fs.last`, `f.fs.finish`, `hasFlag`, `argAfter`):
  - `TestTaskSessionsOffResumesAgentSession`: a project without the setting, a worker with session "s-agent" -> a run on a task with `--resume s-agent`; finish with SessionID "s2" -> the agent has "s2".
  - `TestFreshSessionPerTask`: setting on, a worker with session "s-agent", a new task -> without `--resume`; finish SessionID "s-t1" -> TaskSession(t1, worker) == "s-t1", the agent stays on "s-agent"; Send back on the task -> the next run has `--resume s-t1`.
  - `TestTaskStartedBeforeSettingResumesAgentOnce`: a task with a finished run without the setting; you turn on the setting; the next run on the task -> `--resume s-agent`; finish "s-x" -> saved on the task, the agent unchanged.
  - `TestStageHandoffNoForeignSession` (Review Focus 5): task_sessions(task, A) = "s-a"; agent B takes the task -> without `--resume`.
  - `TestSettingOffIgnoresTaskSessions` (Review Focus 4): a row in task_sessions, the setting off -> a run with the agent's session.
  - `TestContextRecorded`: finish with ContextTokens 182000, ContextWindow 1000000 on a run without a task -> runs.context_tokens 182000 and Agent.ContextTokens 182000; on a run on a task with the setting on -> only on the run; with the setting off -> on the agent too.

- [ ] **Step 2: Run** `go test ./internal/team -run 'TaskSession|FreshSession|TaskStartedBefore|StageHandoff|SettingOff|ContextRecorded'` — Expected: FAIL.

- [ ] **Step 3: Implement.** In startRunOpts replace `sessionID, sessionHash := a.SessionID, a.PromptHash` (for card == nil) with `sessionFor`; the note "The instructions or the working folder changed..." stays only for the agent's session (`!onTask`). In recordOutcome: `SetRunContext` always; if `ar.taskSession` -> `SetTaskSession` instead of `SetSession`; `SetAgentContext` only when the run is on the agent's session (`!ar.taskSession`, card == 0).

- [ ] **Step 4: Run** `go test ./internal/team` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "team: fresh Claude session per task (project setting)"`

---

### Task 5: Chat messages do not enter the task's session

**Files:**
- Modify: `internal/team/reconcile.go` (step 1, ~270-335), `internal/team/sessions_test.go`

**Interfaces:**
- Consumes: Task 4.
- Produces: `func isChatNote(m store.Message) bool` (Author == store.AuthorUser && !m.Reply) in sessions.go.

The rule (only with `p.TaskSessions`): before starting a task for the agent `a`, if `Undelivered(a.ID)` contains a chat note -> `notifyRun(a)` (delivers all the notes on the agent's session) and the task waits for the next turn; otherwise the task gets the notes as today (without chat, so all of them). Without the setting, step 1 does not change.

- [ ] **Step 1: Failing tests:**
  - `TestChatNoteBeforeNextTask` (Review Focus 1): setting on, a worker with two Queued tasks and an undelivered user message -> the first run is without a task (the agent's session, the turn contains the message); after finish, the next run is on a task and its turn does not contain the message.
  - `TestAnswerGoesToTask`: a Reply note (an answer to ask_user) -> goes into the run on the task.
  - `TestChatNoteInTaskWhenOff`: setting off -> the message goes into the task's turn (as today).

- [ ] **Step 2: Run** `go test ./internal/team -run 'ChatNote|AnswerGoesToTask'` — Expected: FAIL.

- [ ] **Step 3: Implement** in step 1 of Reconcile, after choosing the agent and before `task.Status = store.StatusInProgress`.

- [ ] **Step 4: Run** `go test ./internal/team` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "team: chat messages stay on the agent session with per-task sessions"`

---

### Task 6: Earlier work in the turn and the parent in the lead's decisions

**Files:**
- Modify: `internal/prompt/prompt.go` (TaskTurn :348, NotifyTurn :383), `internal/prompt/prompt_test.go`
- Modify: `internal/team/reconcile.go` (building the turn at step 1 and in notesRun), `internal/team/sessions.go`, `internal/team/sessions_test.go`

**Interfaces:**
- Produces:
  - `type PriorTask struct { Ref, Title, Description, Result string; Files []string; MoreFiles int }` in prompt.
  - `func PriorBlock(title string, items []PriorTask) string`: the title, then for each `Ref: Title`, the report cut at 1500 characters + "...", the files (max 10, "- N more files"); the whole block max 6000 characters (cuts the last tasks). Empty without items.
  - `TaskTurn` gets a new parameter at the end `prior string` (a ready-made block, put after the task's description).
  - `NotifyTurn` gets a new parameter `parents string`, put before the notifications.
  - `func (t *Team) priorWork(task store.Task, freshOnStarted bool) (string, error)` in sessions.go:
    - the Done tasks from `task.ThreadID` (without the current task), most recent first, then the parent (title + description, without the report); max 3; the block's title `"Earlier work in this thread:"`.
    - if the task has run before (`taskStarted`) -> instead of the above, the block `"Your earlier attempt on this task:"` with its own Result and Feedback.
  - `func (t *Team) parentBlocks(projectID, agentID int64, notes []store.Message) (string, error)`: `T-N` refs from the notes' text -> their tasks with ParentTaskID -> the distinct parents created by or assigned to the agent (max 3); for each `"Parent task T-N: titlu"`, the description (1500) and `subtaskLines`.

When they are used (only with `p.TaskSessions`): `priorWork` only when the run starts without a session to resume (sessionFor returned an empty sessionID); `parentBlocks` in notesRun for any run without a task.

- [ ] **Step 1: Failing tests**, prompt: `TestPriorBlockLimits` (a 3000-character report -> cut at 1500 + "..."; 15 files -> 10 + "5 more files"; 5 long tasks -> the block <= 6000); `TestTaskTurnWithPrior` (the block appears after the description); `TestNotifyTurnWithParents`.
- [ ] **Step 2: Failing tests**, team: `TestFollowUpGetsThreadReports` (T-1 Done with Result "added login", T-2 continues T-1 -> T-2's turn contains "Earlier work in this thread" and "added login"); `TestResumedTaskNoPriorBlock` (a second run on a task with a session -> no block); `TestFreshSessionOnStartedTaskGetsOwnAttempt` (changed hash -> "Your earlier attempt on this task" with Feedback); `TestLeadDecisionGetsParent` (setting on, a worker reports T-10's sub-task -> the lead's turn contains "Parent task T-10").
- [ ] **Step 3: Run** `go test ./internal/prompt ./internal/team -run 'Prior|TaskTurnWithPrior|NotifyTurnWithParents|FollowUp|ResumedTask|OwnAttempt|LeadDecisionGetsParent'` — Expected: FAIL.
- [ ] **Step 4: Implement**; the existing calls of TaskTurn / NotifyTurn get `""` when the setting is off.
- [ ] **Step 5: Run** `go test ./internal/prompt ./internal/team` — Expected: PASS.
- [ ] **Step 6: Commit** `git commit -m "team: earlier work and parent task in turns with per-task sessions"`

---

### Task 7: The threshold and the handover

**Files:**
- Modify: `internal/prompt/prompt.go` (HandoverTurn), `internal/team/sessions.go`, `internal/team/run.go` (recordOutcome, activeRun), `internal/team/reconcile.go`, `internal/team/sessions_test.go`

**Interfaces:**
- Consumes: Task 1 (SetHandoverDue, ClearAgentSession), Task 4.
- Produces:
  - `func HandoverTurn(c TurnContext, memory string) string` with the exact text:
    "Your session is being cleared to save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory: lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary. Do not start other work. Reply with one line when done."
  - `activeRun.handover bool`.
  - `func (t *Team) handoverRun(p store.Project, a store.Agent, agents []store.Agent) error`: a run without a task on the agent's session, the turn HandoverTurn, without delivered notes.
  - the chat note (KindEvent), exact text: `fmt.Sprintf("Session cleared at %s tokens to save tokens; lessons saved to memory.", short(tokens))` with `short(214000) == "214K"`, `short(1000000) == "1M"`.

Rules:
- recordOutcome: a run without a task (TaskID 0, card 0), that is not a handover, `p.ContextLimit > 0` and `o.ContextTokens >= p.ContextLimit` -> `SetHandoverDue(true)`. Runs on a task never mark (not even with task_sessions off).
- recordOutcome on a handover run (any Status: done / failed / stopped) -> `ClearAgentSession`, the chat note, Kick.
- Reconcile: a free agent with HandoverDue starts `handoverRun` before steps 0 and 1 for it; on pause only if it has an undelivered chat note.

- [ ] **Step 1: Failing tests:** `TestHandoverAfterLimit` (ContextLimit 200000, a chat run with 214000 -> HandoverDue; the next run is the handover, its turn contains "being cleared", `--resume` with the old session, the chat note is not delivered in it; after finish the agent's session is empty, the message "Session cleared at 214K tokens" exists, the next run is without `--resume` and gets the note); `TestHandoverStoppedStillClears` (Review Focus 2: finish with Status "stopped" -> empty session, HandoverDue false); `TestHandoverDoesNotRetrigger` (a handover run with 300000 -> does not set HandoverDue again); `TestTaskRunNoHandover` (a run on a task with 300000 and the task_sessions setting off -> HandoverDue false); `TestNoLimitNoHandover` (ContextLimit 0).
- [ ] **Step 2: Run** `go test ./internal/team -run Handover` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/team ./internal/prompt` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "team: hand over and clear the agent session past the project's context limit"`

---

### Task 8: Lessons from feedback and the TTL in the memory tools

**Files:**
- Modify: `internal/prompt/prompt.go` (TaskTurn, the howMemory rule), `internal/prompt/memory.go` (MemoryIndex), `internal/team/memory.go` (Remember, Recall, memoryTurn), `internal/team/reconcile.go` (Run: ExpireMemory on the tick), `internal/mcp/tools.go:274` (remember), `internal/mcp/server.go` (the new parameter), the tests in `internal/prompt/memory_test.go`, `internal/team/memory_test.go`

**Interfaces:**
- Consumes: Task 2.
- Produces:
  - `func LessonsPrefix(agentName string) string` in prompt: `"lessons." + normalized(name)[:20] + "."` (also cuts a trailing "." / "-").
  - `MemoryIndex(entries []store.Memory, withTools bool, agentName string)`: the order locked, then the keys with LessonsPrefix(agentName), then the rest in the received order; `agentName ""` = today's order. `MemoryIndexShown` stays on the general order.
  - `(*Team).Remember(c mcp.Caller, key, summary, text, task string, expiresInDays *int)`.
  - The line in TaskTurn when `t.Feedback != ""`, after the feedback block (with the computed prefix):
    `"When you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), save it with mcp__team__remember under " + LessonsPrefix(name) + "<topic>."`
  - The new sentence in howMemory: `"Give temporary facts (the state of a branch, work in progress, a temporary workaround) expires_in_days; keep rules and decisions permanent."`
  - The remember parameter: `"expires_in_days": integer, "Optional: days until this entry expires if nobody reads it (1-90); reading it with recall renews it. Leave empty for rules and decisions; 0 makes it permanent."`; the remember description mentions `lessons.<your-name>.<topic>` for lessons from feedback.
  - Recall on an expired key: `"<key> expired on <YYYY-MM-DD>."` (the last version forget with the reason "expired"); a successful recall calls `TouchMemory`.

- [ ] **Step 1: Failing tests:** prompt `TestLessonsPrefix` (`"Forge"` -> `"lessons.forge."`; a 40-character name -> a 20-character segment); `TestMemoryIndexOwnLessonsFirst`; `TestTaskTurnLessonLine` (with feedback -> the line with the agent's prefix; without feedback -> no line). team `TestRememberWithTTL` (expires_in_days 7 -> ExpiresAt), `TestRecallRenews`, `TestRecallExpired` (the "expired on" reply), `TestTickExpiresMemory` (a direct call to the function the tick calls -> the SSE event "memory" emitted).
- [ ] **Step 2: Run** `go test ./internal/prompt ./internal/team ./internal/mcp -run 'Lesson|OwnLessons|TTL|Recall|Expire'` — Expected: FAIL.
- [ ] **Step 3: Implement.** On the tick: `t.expireMemory(now)` calls `store.ExpireMemory(0, now)` and emits "memory" on every project touched. The change to howMemory resets the sessions once (accepted in the spec).
- [ ] **Step 4: Run** `go test ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "memory: lessons from feedback, per-agent order and TTL in the MCP tools"`

---

### Task 9: API and UI (settings, counter, TTL)

**Files:**
- Modify: `internal/web/api_projects.go` (taskSessions, contextLimit in the body / view), `internal/web/api_memory.go` (ttlDays in POST and PUT), the agent's view (contextTokens, contextWindow) and the task's (`context` from LastTaskRunContext in GET /api/tasks/{id})
- Modify: `internal/web/static/js/projects.js` (~293, the "Agent sessions" section), `internal/web/static/js/workspace.js` (~1693, the counter next to New chat), `internal/web/static/js/task-modal.js` (details: "Context 64K"), `internal/web/static/js/memory.js` (the label and the TTL field)
- Tests: the existing `internal/web/*_test.go` for project / memory (add the cases)

**Interfaces:**
- Consumes: Task 1, 2, 4.
- Produces (exact texts):
  - Instructions > General, the "Agent sessions" section:
    - checkbox "Fresh session per task", the line: "Each task starts its own Claude session instead of continuing the agent's chat. Cheaper; agents rely on the project memory for what they learned."
    - select "Clear an agent's session after": Off / 100K / 200K / 300K / 500K tokens, the line: "When an agent's chat session grows past this, it saves its lessons to memory and starts a new session."
  - Chat: `Context 182K / 1M`, tooltip "Tokens the agent's chat session carries into every turn."; the amber class when tokens >= 0.8 * (contextLimit || contextWindow); hidden at 0.
  - The task modal: `Context 64K`; hidden at 0.
  - Memory: the label `expires in 5d` (`expires today` under a day); Edit, the field "Expires after": Never / 1 day / 7 days / 30 days / 90 days.
  - A common function `fmtTokens(n)` in `ui.js` ("214K", "1M", "1.5M").

- [ ] **Step 1: Failing tests** in web: PUT project with `taskSessions: true, contextLimit: 200000` -> GET returns them; `contextLimit` outside {0,100000,200000,300000,500000} -> 400; PUT /api/memory/{id} with `ttlDays: 7` -> the response has `expiresAt`; `ttlDays: 91` -> 400.
- [ ] **Step 2: Run** `go test ./internal/web` — Expected: FAIL.
- [ ] **Step 3: Implement** the API, then the UI; the SSE event "agent" or the existing reload after a run updates the counter (use the existing path through which the chat gets the agent's state).
- [ ] **Step 4: Run** `go test ./internal/web` and for every changed JS `cp f.js /tmp/x.mjs && node --check /tmp/x.mjs` — Expected: PASS, no errors.
- [ ] **Step 5: Visual verification** (the user's memory: measure and take a screenshot with headless Chrome through CDP): Instructions > General with the new section, the chat with the counter, the modal with "Context", Memory with the TTL label. The test server is started on a separate port and a separate data folder, not over the running instance (do not restart HobStack with active agents).
- [ ] **Step 6: Commit** `git commit -m "ui: agent session settings, context counter and memory TTL"`

---

### Task 10: Stats and the documentation

**Files:**
- Modify: `internal/store/stats.go` (StatsTotals), `internal/store/stats_test.go`, `internal/web/static/js/stats.js`, `CLAUDE.md` (the Status section), `docs/ideas/2026-11-28-agent-context.md` (Status: implemented, link to the spec)

**Interfaces:**
- Produces: `StatsTotals.SentBackPct float64` (json `sentBackPct`: the tasks Done in the period with at least one `sent_back` or `rejected` event, percent 0-100), `StatsTotals.AvgContextTask int64`, `StatsTotals.AvgContextChat int64` (the average of runs.context_tokens > 0 over the runs started in the period, with / without a task).

- [ ] **Step 1: Failing test** `TestStatsSentBackAndContext`: 4 tasks Done in the period, one with sent_back -> 25; runs on a task with 100000 and 0 -> AvgContextTask 100000; a run without a task with 300000 -> AvgContextChat 300000.
- [ ] **Step 2: Run** `go test ./internal/store -run TestStatsSentBackAndContext` — Expected: FAIL.
- [ ] **Step 3: Implement** in ProjectStatsTotals (so Prev has the values too); in stats.js two cards: "Sent back" (`25%`, the comparison with Prev like the others) and "Avg context" (`64K on tasks · 182K in chat`).
- [ ] **Step 4: Run** `go test ./...`, `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`, `node --check` on the copied stats.js — Expected: all pass.
- [ ] **Step 5: Update CLAUDE.md** with a paragraph "Done (agent context, spec in docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md): ..." in the style of the others (tables, functions, texts) and remove the idea from "Saved ideas".
- [ ] **Step 6: Commit** `git commit -m "stats: sent-back rate and average context; docs"`
