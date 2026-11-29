# Project memory Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A memory per project (key, summary, text, author, date, lock, history) that agents write through MCP and see as an index in every turn, plus the Memory tab in the UI.

**Architecture:** The tables `project_memory` + `project_memory_versions` (migration 043) in internal/store; the MCP tools `remember` / `recall` / `search_memory` / `forget` declared in internal/mcp and implemented in internal/team/memory.go; the index built by `prompt.MemoryIndex` and added to the turn in `team.startRunOpts` (next to the Library lines, not in the system prompt); the `howMemory` rule in the system prompt; the REST API in internal/web/api_memory.go and the Memory tab (static/js/memory.js).

**Tech Stack:** Go (stdlib, modernc sqlite), vanilla JS.

**Spec:** docs/superpowers/specs/2026-11-27-hobstack-project-memory-design.md

## Global Constraints

- The key: `^[a-z0-9][a-z0-9._-]{0,59}$` after normalization (TrimSpace, lowercase, spaces -> `-`).
- summary required, one line, max 140 characters (runes); body max 4000; max 200 active entries per project.
- The index: max 40 lines and max 3000 characters; locked first, then updated_at descending; empty = no block.
- Nothing from memory goes into the system prompt (only the static rule howMemory).
- The tools are missing in draft, wizard and brainstorming runs; the index also goes into brainstorming (with no mention of recall).
- UI, errors and prompts in English; comments in Romanian.
- `go vet ./...`, `go build -race ./...`, `GOOS=windows go build ./cmd/hobstack`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`; JS checked as .mjs with `node --check`.
- No commit / push without the user's agreement; push only `git push hobstack`.

## Review Focus

1. An agent writes to a locked key (including through remember on a deleted key that had been locked) — it must be refused only while it is active and locked; deletion removes the lock.
2. Two agents write the same key almost simultaneously — a single row (UPSERT on UNIQUE), two versions, no constraint error.
3. Index with long summaries / multi-byte characters — the 3000 limit is measured in runes and "N more" is correct.
4. Agent deleted after writing — author_name remains, the UI does not crash on a nonexistent author_agent_id.
5. Brainstorming: the index appears, but the tools do not (allowed() refuses remember on BrainstormCardID).

---

### Task 1: Store — tables and operations

**Files:**
- Create: `internal/store/migrations/043_project_memory.sql`, `internal/store/memory.go`, `internal/store/memory_test.go`
- Modify: `internal/store/store_test.go` (user_version 43)

**Interfaces:**
- Produces:
  ```go
  type Memory struct {
      ID, ProjectID int64; Key, Summary, Body string; Locked bool
      AuthorAgentID int64 /*0 = user*/; AuthorName string; TaskID int64
      TaskRef string // "T-212" from the JOIN on tasks (empty without a task)
      CreatedAt, UpdatedAt time.Time; DeletedAt *time.Time
  }   // json: id, projectId, key, summary, body, locked, authorAgentId, authorName, taskId, taskRef, createdAt, updatedAt, deletedAt
  type MemoryVersion struct {
      ID, MemoryID int64; Action, Summary, Body, AuthorName, Reason string
      AuthorAgentID, TaskID int64; At time.Time
  }
  type MemoryWrite struct { Key, Summary, Body string; AuthorAgentID int64; AuthorName string; TaskID int64 }
  const MaxMemoryEntries = 200
  var ErrMemoryLocked, ErrMemoryFull, ErrMemoryExists error
  func NormalizeMemoryKey(s string) (string, error)
  func FoldText(s string) string // lowercase + without diacritics (manual table, no new dependencies)
  func (s *Store) SetMemory(pid int64, w MemoryWrite, allowLocked bool) (m Memory, prev *Memory, changed bool, err error)
  func (s *Store) CreateMemory(pid int64, w MemoryWrite, locked bool) (Memory, error) // the user: ErrMemoryExists on an active key
  func (s *Store) GetMemoryByKey(pid int64, key string) (Memory, error)               // also deleted; ErrNotFound
  func (s *Store) GetMemory(id int64) (Memory, error)
  func (s *Store) ListMemory(pid int64, deleted bool) ([]Memory, error)               // locked, then updated_at desc
  func (s *Store) SearchMemory(pid int64, query string, limit int) ([]Memory, error)  // only active
  func (s *Store) ForgetMemory(id int64, by MemoryWrite, reason string, allowLocked bool) error
  func (s *Store) RestoreMemory(id int64, by MemoryWrite) error
  func (s *Store) LockMemory(id int64, locked bool) error
  func (s *Store) MemoryHistory(id int64) ([]MemoryVersion, error)                    // newest first
  ```

- [ ] **Step 1: Write the failing tests** in `memory_test.go`:
  - `TestNormalizeMemoryKey`: `" API Auth "` -> `"api-auth"`; `""`, `"-x"`, 61 characters, `"a/b"` -> error.
  - `TestSetMemoryUpsertAndVersions`: SetMemory twice on `ui.dates` -> the same ID, `prev.Summary` = the first, 2 `set` versions; the third time identical -> `changed == false`, still 2 versions.
  - `TestSetMemoryLocked`: after LockMemory, SetMemory(allowLocked=false) -> `ErrMemoryLocked`; ForgetMemory(allowLocked=false) -> `ErrMemoryLocked`; with allowLocked=true it goes through.
  - `TestForgetClearsLockAndRevive`: locked, ForgetMemory(allowLocked=true, reason "old") -> DeletedAt != nil, Locked false; SetMemory by an agent -> the same ID, DeletedAt nil, unlocked; history: set, lock, forget (reason "old"), set.
  - `TestMemoryLimit`: 200 keys, the 201st -> `ErrMemoryFull`; updating an existing one goes through.
  - `TestCreateMemoryExists`: CreateMemory on an active key -> `ErrMemoryExists`; on a deleted key -> revival.
  - `TestListMemoryTaskRef`: an entry with TaskID has TaskRef "T-<number>".
  - `TestSearchMemory`: searches in key/summary/body without diacritics and capital letters ("Daté" finds "date"), excludes deleted, the order as in List, respects limit.
- [ ] **Step 2: Run** `go test ./internal/store -run Memory` — Expected: FAIL (undefined types).
- [ ] **Step 3: Implement** the migration (the columns from the spec; UNIQUE(project_id, key); index on project_memory_versions(memory_id)) and `memory.go`. SetMemory in a transaction: reads the row (and the deleted one), checks the lock (only on an active row), the limit (only on insert / revival), UPSERT, the `set` version. SearchMemory filters in Go the project's active rows (max 200) with FoldText. FoldText: lowercase + a manual table for Romanian and common Latin diacritics (ă â î ș ş ț ţ é è ê ë á à ä ö ü ó ñ ç), no new dependencies. Update `store_test.go` to 43.
- [ ] **Step 4: Run** `go test ./internal/store` — Expected: PASS.
- [ ] **Step 5: Commit** `git add internal/store && git commit -m "Project memory: store and migration 043"`

### Task 2: Prompt — the index and the rule

**Files:**
- Create: `internal/prompt/memory.go`, `internal/prompt/memory_test.go`
- Modify: `internal/prompt/prompt.go` (howMemory in `how`, before howVisuals)

**Interfaces:**
- Consumes: `store.Memory`
- Produces: `func MemoryIndex(entries []store.Memory, withTools bool) string`; `const howMemory` (the exact text from the spec, the Prompt section).

- [ ] **Step 1: Write the failing tests**:
  - `TestMemoryIndexEmpty`: nil -> `""`.
  - `TestMemoryIndexLines`: the line `- ui.dates: show dates as DD.MM.YYYY (Backend Bob, T-212)` (T-N from `TaskRef`); locked `(locked, You)`; the header with tools: `Project memory (decisions and facts saved by the team; read the full text with mcp__team__recall):`; without tools: `Project memory (decisions and facts saved by the team):`.
  - `TestMemoryIndexLimits`: 50 entries -> 40 lines + `- ... 10 more: search with mcp__team__search_memory`; 140-rune multi-byte summaries -> the total <= 3000 runes and "N more" counts correctly; without tools the final line is `- ... N more`.
  - `TestSystemHasMemoryRule`: System(...) for a worker, a lead and a root contains "Project memory holds decisions".
- [ ] **Step 2: Run** `go test ./internal/prompt -run Memory` — Expected: FAIL.
- [ ] **Step 3: Implement** (the order is the one received; the caller gives the list from ListMemory).
- [ ] **Step 4: Run** `go test ./internal/prompt` — Expected: PASS (the existing tests that compare the system prompt exactly are updated if needed).
- [ ] **Step 5: Commit**.

### Task 3: Team — the tools and the index in the turn

**Files:**
- Create: `internal/team/memory.go`, `internal/team/memory_test.go`
- Modify: `internal/team/run.go` (after the Library block), `internal/mcp/server.go` (Backend + dispatch), `internal/mcp/tools.go` (memoryTools in toolsFor), the fakes in `internal/mcp/server_test.go`

**Interfaces:**
- Consumes: Task 1, `prompt.MemoryIndex`
- Produces (Backend):
  ```go
  Remember(c Caller, key, summary, text, task string) (string, error)
  Recall(c Caller, key string) (string, error)
  SearchMemory(c Caller, query string) (string, error)
  Forget(c Caller, key, reason string) (string, error)
  ```
  Tools: `remember` (required key, summary; optional text, task), `recall` (key), `search_memory` (query), `forget` (key, reason). Added in toolsFor for any caller that reaches `out = append(out, askUserTool, ...)` (so not brainstorm / draft / setup).

- [ ] **Step 1: Write the failing tests** (`memory_test.go`, with the existing fake from team):
  - `TestRememberDefaultsToRunTask`: Caller with TaskID -> Memory.TaskID = the task; task_event `memory` with the text `<agent> saved memory ui.dates: ...`; SSE event `memory`.
  - `TestRememberExplicitTask`: task "T-2" -> T-2's TaskID; "T-99" -> findTask's error.
  - `TestRememberLockedRefused`: the message `ui.dates is locked by the user. If it is wrong, tell the user (ask_user or your report).`
  - `TestRememberRevivesUserDeleted`: deleted by the user with a reason -> the response contains `was deleted by You on` and the reason.
  - `TestRememberUpdateReply`: the second write -> `Updated ui.dates (was: <old>)`; identical -> `ui.dates is already saved with this text.`
  - `TestRecall`: active -> summary, text, author, date, T-N; deleted -> `was forgotten by <author> on <date>: <reason>`; unknown -> `No memory ui.date. Closest keys: ui.dates`.
  - `TestSearchMemoryTool`, `TestForgetTool` (and the refusal on a locked one).
  - `TestRunTurnHasMemoryIndex`: a run on a task and a chat one have the "Project memory" block in the turn; a brainstorming run has it without "recall"; a project without memory -> no block.
  - in `internal/mcp`: `TestToolsForMemory`: worker / lead / chat have the 4; BrainstormCardID / DraftID / SetupID do not.
- [ ] **Step 2: Run** `go test ./internal/team ./internal/mcp -run Memory` — Expected: FAIL.
- [ ] **Step 3: Implement**. The writes under `t.work.Lock()` (like CommentTask). The agent = `t.st.GetAgent(c.AgentID)` for AuthorName. Store errors (Full, invalid keys) -> messages for the agent. In run.go: `ListMemory(p.ID, false)` -> `prompt.MemoryIndex(list, card == nil)`; an error is logged, the run goes on.
- [ ] **Step 4: Run** `go test ./internal/team ./internal/mcp` — Expected: PASS.
- [ ] **Step 5: Commit**.

### Task 4: Web API

**Files:**
- Create: `internal/web/api_memory.go`, `internal/web/memory_test.go`
- Modify: `internal/web/server.go` (routes)

**Interfaces:**
- Consumes: Task 1.
- Produces: the routes from the spec (GET/POST `/api/projects/{id}/memory[?deleted=1]`, PUT/DELETE `/api/memory/{id}`, PUT `/api/memory/{id}/lock`, POST `/api/memory/{id}/restore`, GET `/api/memory/{id}/history`). The user's author: AuthorAgentID 0, AuthorName `store.UserFileAuthor` ("You"). Every change: `s.hub.Publish(pid, "memory", map[string]int64{"id": id})`.

- [ ] **Step 1: Write the failing test** `TestMemoryAPI`: POST creates (201 + JSON), POST on the same key -> 409, PUT edits a locked one (the user can), lock, DELETE, GET ?deleted=1 shows it, restore, history has the actions in reverse order; invalid key -> 400; empty summary -> 400.
- [ ] **Step 2: Run** `go test ./internal/web -run Memory` — Expected: FAIL.
- [ ] **Step 3: Implement** (pathID / decode / fail / writeErr as in api_library_always.go; ErrMemoryExists -> 409, validation errors -> 400).
- [ ] **Step 4: Run** `go test ./internal/web` — Expected: PASS.
- [ ] **Step 5: Commit**.

### Task 5: UI — the Memory tab

**Files:**
- Create: `internal/web/static/js/memory.js`
- Modify: `internal/web/static/js/workspace.js` (TABS: `{ id: "memory", label: "Memory" }` between files and brainstorm; the route `#/p/<pid>/memory/<id>`; the SSE event `memory` -> `memory.refresh()`), `internal/web/static/app.css`

**Interfaces:**
- Produces: `memoryView(projectId, opts) -> { el, load(), open(id), refresh(), destroy() }` (like statsView / brainstormView).

- [ ] **Step 1: Implement** the list (search without diacritics like taskSearch, row: key mono, summary, author with ui.toneOf / "You", relative time, T-N -> the task's modal, lock), "+ Add" (key, summary, text, Lock), the entry in a modal (markdown through md.js, Edit, Lock / Unlock, Delete with an Undo toast = restore, History), the "Deleted (N)" filter with Restore, the empty state: "Decisions and facts your agents must remember. Agents add them as they work; you can add, edit, lock or delete them here."
- [ ] **Step 2: Verify** `node --check` on the .mjs copies of memory.js and workspace.js — Expected: no errors.
- [ ] **Step 3: Verify in browser** on the test instance (port 7790, headless Chrome 9333): screenshots for the empty list, the list with 3 entries (one locked, one with T-N), the modal with History, Deleted (N); click through Add -> Edit -> Lock -> Delete -> Undo.
- [ ] **Step 4: Commit**.

### Task 6: End-to-end verification and documentation

**Files:**
- Modify: `CLAUDE.md` (the paragraph "Done (project memory, spec in docs/superpowers/specs/2026-11-27-hobstack-project-memory-design.md)")

- [ ] **Step 1: Run** `go test ./... && go vet ./... && go build -race ./... && GOOS=windows go build ./cmd/hobstack && GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` — Expected: everything passes.
- [ ] **Step 2: Run for real** on the test instance: a project with a lead and a worker; the lead does send_back with a general rule ("dates must be DD.MM.YYYY everywhere"); check in Memory that an agent saved it; New chat on the worker + a new task that displays a date -> the turn contains the index and the result respects the rule. Note the cost.
- [ ] **Step 3: Update** CLAUDE.md, then commit.
