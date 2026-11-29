# Full autonomy and access requests: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A per-project "Full autonomy" switch (no questions, the root decides in the user's place) and access requests from `permission_denials`, shown in "Needs you" in all modes.

**Architecture:** Store: migration 010 (`projects.autonomy`, `tasks.escalated`, `access_requests`). Runner: the tracker reads the denials. Team: prompt/ask_user, decisions at the root, recording the denials. Web: new fields in the API, two routes. UI: checkbox, pill, rows in the strip.

**Tech Stack:** Go, SQLite, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-01-foreman-autonomy-design.md`

## Global Constraints

- vet / race build / test pass; cross-compile darwin/arm64 + windows.
- JS checked as a module (`cp f /tmp/x.mjs && node --check /tmp/x.mjs`); `cond ? x : null` for values used with `?.`; native `replaceChildren`/`append` don't flatten arrays; the `[hidden]` rule for containers with `display`.
- Visible texts and prompts in English, exactly as in the spec; comments in Romanian without diacritics.
- SQLite with a single connection: inside a transaction only `tx`; no query while a `*sql.Rows` is open.
- Team: functions called with `t.work` held take no locks; `Kick` after unlock (as in the existing code).
- Mode off (`Autonomy = false`) behaves exactly as today: the existing tests pass unchanged.

## Review Focus

1. **Mode off unchanged:** no path in team changes behavior without `Autonomy`. Existing tests + an explicit test (Task 3).
2. **No loop:** an autonomous task can't oscillate forever between blocked and send_back (escalated -> automatic Done). Test (Task 3).
3. **Merging denials:** the same (agent, tool) repeated in successive runs = one row with a higher `count`; after Dismiss, a new row. Test (Task 1, Task 2).
4. **The strip doesn't lose what the user is typing** in a question when an `access` event arrives (the rebuild key). Verified in the browser (Task 5).
5. **Enable Shell** really adds "shell" to the agent's tools without losing the agent's other fields. Web test (Task 4).

---

### Task 1: Store

**Files:** Create `internal/store/migrations/010_autonomy.sql`, `internal/store/access.go`, `internal/store/access_test.go`; Modify `internal/store/projects.go`, `internal/store/tasks.go`, the `user_version` test.

**Produces:**
- `store.Project.Autonomy bool` (JSON `autonomy`), read/written on create/update (like `MaxParallel`).
- `store.Task.Escalated bool` (JSON `escalated`), saved by `SaveTask`.
- `store.AccessRequest{ID, ProjectID, AgentID int64; TaskID *int64; Tool, Detail string; Count int; CreatedAt, UpdatedAt time.Time}` (JSON `id, projectId, agentId, taskId, tool, detail, count, createdAt, updatedAt`).
- `RecordAccessDenial(projectID, agentID int64, taskID *int64, tool, detail string) error`
- `ListOpenAccessRequests(projectID int64) ([]AccessRequest, error)` (non-nil, ordered by id)
- `GetAccessRequest(id int64) (AccessRequest, error)` (`sql.ErrNoRows` if missing)
- `DismissAccessRequest(id int64) error`
- `CountOpenAccessRequests(projectID int64) (int, error)`

- [ ] The migration: `ALTER TABLE projects ADD COLUMN autonomy INTEGER NOT NULL DEFAULT 0;`, `ALTER TABLE tasks ADD COLUMN escalated INTEGER NOT NULL DEFAULT 0;` and the table + index `access_requests` exactly as in the spec; comment at the top.
- [ ] `user_version` 9 -> 10 in the existing test.
- [ ] Project/Task: the new fields in Scan/Insert/Update (every place that lists the columns).
- [ ] `RecordAccessDenial`: in a transaction, look up the open row (agent, tool); if it exists: `count = count + 1, detail = ?, updated_at = ?` and `task_id = ?` only if taskID != nil; otherwise INSERT with `created_at = updated_at = now` (RFC3339Nano).
- [ ] Tests: autonomy saved/read; escalated saved; insert; merging (count 2, detail the latest); new row after dismiss; list/count only open ones; cascade when the agent is deleted; `task_id` becomes NULL when the task is deleted.
- [ ] Commit: `store: autonomy, escalated and access requests`

### Task 2: Denials (runner + team)

**Files:** Modify `internal/runner/tracker.go`, `internal/runner/runner.go`, `internal/team/run.go` (in `recordOutcome`), possibly `internal/team/events.go`; Tests `internal/runner/tracker_test.go` (or existing), `internal/team/access_test.go`.

**Consumes:** `RecordAccessDenial` (Task 1), `t.taskEvent`.

**Produces:** `runner.Denial{Tool, Detail string}`; `runner.Outcome.Denials []Denial`; the SSE event `access` (payload `{agentId}`).

- [ ] Tracker: the field `PermissionDenials []struct{ ToolName string `json:"tool_name"`; ToolInput map[string]any `json:"tool_input"` } `json:"permission_denials"`` in the `result` event; `Detail` = `command` (Bash), `file_path` (Edit/Write/MultiEdit/Read/NotebookEdit), `url` (WebFetch), `query` (WebSearch), otherwise the compact JSON of `tool_input`; cut to 120 runes with "...". `outcome()` copies the denials into `Outcome.Denials` regardless of status.
- [ ] The fake claude in the team tests (if there is a `finish` helper) can receive denials: add the minimum needed for the test to send an `Outcome` with `Denials`.
- [ ] `recordOutcome`: for each distinct tool in `o.Denials` (the first detail), skipping `TaskCreate`, `TodoWrite`, `Agent`, `Task`: `RecordAccessDenial(project, agent, the run's taskID or nil, tool, detail)`; if the run was on a task: `t.taskEvent(task, "denied", agent.Name, fmt.Sprintf("%s was denied %s: %s", agent.Name, tool, detail))` (without ": detail" if empty). Errors are logged. If anything was recorded: `t.emit(projectID, "access", map[string]any{"agentId": agentID})`. Runs before the rest of the outcome logic and for any status (done/failed/stopped).
- [ ] Tests: tracker (Bash -> command, Edit -> file_path, another tool -> JSON, missing field -> nil); team (Bash denial on a task run -> request + `denied` event; two Bash denials in the same run -> count 1; TodoWrite ignored; next run with the same denial -> count 2).
- [ ] Full verification; commit: `team: access requests from permission_denials`

### Task 3: Autonomous mode (prompt, ask_user, decisions)

**Files:** Modify `internal/prompt/prompt.go` (+ test), `internal/team/tools.go`, `internal/team/run.go`, `internal/team/reconcile.go`, `internal/team/stages.go`, `internal/team/stuck.go` (if it uses `decider`/`decisionOwner`); Test `internal/team/autonomy_test.go`.

**Consumes:** `Project.Autonomy`, `Task.Escalated` (Task 1).

**Produces:** `rootOf(agentID int64, agents []store.Agent) (store.Agent, bool)`; `Team.UserDecides(task, agents)` returns false for the tasks the root decides in autonomous mode (the signature may receive the project; update the caller in `internal/web/api_projects.go`).

- [ ] **Prompt:** with `p.Autonomy`, `howAsk`/`howAskWait` and the line with "use mcp__team__ask_user" are replaced with the phrase from the spec; the autonomous prompt doesn't contain "ask_user". Tests: autonomous vs normal (normal unchanged).
- [ ] **ask_user:** in `AskUser`, if the caller's project has `Autonomy`, it returns the text from the spec, with no saved question and no other change.
- [ ] **Decider:** `decider`, `canDecide`, `decisionOwner` receive an `autonomous bool` flag (read once per call from the project). With the flag: a `ByUser` task (or one with no decider) -> the assignee's root (`rootOf`), if the root != the assignee. All existing calls pass the project's flag; with `false` the behavior is identical.
- [ ] **Automatic Done:** in `toReview` (and the path in `recordOutcome` that blocks for lack of a decider), with autonomy, if there is no decider even after the root rule (the assignee is the root): `Status = Done`, `ReviewStage = None`, `StageID = nil`, event `accepted`/`Foreman`/`Accepted automatically (full autonomy)`, then `afterDone` and `Kick` after unlock (as in `AcceptTask`).
- [ ] **Blocked:** in `rejectTask` (and `sendToStage` if it blocks separately), with autonomy: if `task.Escalated` -> automatic Done with the text `Accepted automatically after repeated send-backs (full autonomy)` and the note delivered to the root; otherwise it stays Blocked, and the note to the root is the one from the spec (instead of "The user decides"). The other places that set Blocked for lack of a decider (`run.go`, `reconcile.go`): with autonomy apply automatic Done.
- [ ] **send_back on Blocked:** in `SendBack`, allowed on `StatusBlocked` only with autonomy and only if the caller is the assignee's root: `SendBacks = MaxSendBacks - 1`, `Escalated = true`, then the normal path (`rejectTask` / `sendToStage`) with the feedback. Without autonomy, today's error.
- [ ] **Tests** (`autonomy_test.go`): autonomous ask_user -> answer, no question; ByUser task reported -> the root gets a note and can accept_task / send_back, and `UserDecides` is false; the user can still accept from the board; root assignee -> automatic Done with an event; blocked after 3 send-backs -> note to the root; root send_back on Blocked -> Queued, escalated; second block -> automatic Done; the same scenario without autonomy -> today's behavior; a non-root (intermediate lead) can't send_back on Blocked.
- [ ] Full verification (+ `go test -race ./internal/team/`); commit: `team: full autonomy mode`

### Task 4: Web: API + UI

**Files:** Modify `internal/web/api_projects.go`, `internal/web/server.go` (routes), new file `internal/web/api_access.go` (+ test), `internal/web/static/js/projects.js`, `internal/web/static/js/workspace.js`, new file `internal/web/static/js/access.js`, `internal/web/static/app.css`.

**Consumes:** the store functions from Task 1; `Team.UserDecides` updated (Task 3).

- [ ] **Project API:** `autonomy` accepted on create/update (`updateProject`) and returned (comes from `store.Project`). `projectDetail.Access []accessView` (`id, agentId, agentName, taskId, ref, tool, detail, count, updatedAt, canEnableShell`); `projectCard.AccessRequests int` (`accessRequests`).
- [ ] **Routes:** `POST /api/access/{id}/dismiss` -> 204 (404 missing); `POST /api/access/{id}/enable-shell` -> 409 if `tool != "Bash"`, otherwise adds "shell" to `agent.Tools` (if missing) and saves the agent on the same path as `updateAgent` (keeping the other fields), then dismiss, emit `agent` + `access`, 204.
- [ ] **Web tests:** `access`/`accessRequests` in the responses; dismiss; enable-shell (the agent's tools contain "shell" and the old ones; the row is no longer open); 409 on another tool; 404.
- [ ] **Project instructions** (`projects.js`): the "Full autonomy" checkbox with the text from the spec, sent as `autonomy`.
- [ ] The **"Autonomous" pill** next to the project name (workspace) and on the card in Projects; the "N need(s) you" badge adds up `accessRequests`.
- [ ] **The "Needs you" strip:** `access.js` exports `accessBox(r, { agent, projectId, onDone })` with the text and buttons from the spec (Enable Shell for <Name> only with `canEnableShell`, Open <Name>, Dismiss). The workspace adds the rows to the strip; the title counts questions + blocked + access; the rebuild key includes `id:count` for access. The SSE event `access` triggers the reload (like `task`).
- [ ] Verification: the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`.
- [ ] Commit: `ui: full autonomy and access requests in Needs you`

### Task 5: Browser verification and CLAUDE.md

- [ ] Test instance (7789, temporary HOME, a fake claude that for a specific prompt returns in `result` a `permission_denials` with Bash).
- [ ] CDP: the Full autonomy checkbox saved and the pill visible; run with a denial -> row in Needs you "X was denied Bash" + the command; second run -> (2×), a single row; Enable Shell -> the row disappears, the agent has Shell in the editor; Dismiss; badge on the card; text typed in a question stays on an `access` event; the `denied` event in the task modal. Screenshots.
- [ ] CLAUDE.md, "Status": `Done (full autonomy, spec in docs/superpowers/specs/2026-10-01-foreman-autonomy-design.md): per-project switch (agents don't ask, the root decides in the user's place, no loop on block); access requests from permission_denials appear in "Needs you" in all modes, with Enable Shell / Dismiss.` + commit.
