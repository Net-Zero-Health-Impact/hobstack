# Task modal and task history: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Structured history per task (`task_events`), recorded on all paths in `internal/team`; `GET /api/tasks/{id}`; on the board, a compact card and a modal with description, history, hidden report and actions.

**Architecture:** Store: a table + 2 functions. Team: a `taskEvent` helper called from every place that changes a task. Web: one route. UI: a `task-modal.js` component, a compact card in `workspace.js`, the route `#/p/<id>/tasks/<taskId>`.

**Tech Stack:** Go, SQLite, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-01-foreman-task-modal-design.md`

## Global Constraints

- vet / race build / test pass; cross-compile darwin/arm64 + windows.
- JS checked as a module (`cp f /tmp/x.mjs && node --check /tmp/x.mjs`); `cond ? x : null` for values used with `?.`; native `replaceChildren`/`append` do not flatten arrays; `[hidden]` rule for containers with `display`.
- History and UI texts in English; comments in Romanian without diacritics.
- Team: the helper is called with `t.work` held (where applicable), it takes no locks; an error writing the event is logged and does not stop the flow.
- An event's text: at most 200 characters (cut with "...").

## Review Focus

1. **No forgotten path:** every place in `internal/team` that changes a task's state, assignee or stage writes the matching event. Tests per path (Task 2).
2. **The modal does not lose what the user types** (feedback on Send back) on SSE reloads. Verified in the browser (Task 4).
3. **Old task without history:** the API returns a synthetic, unsaved `created`. Test (Task 1).
4. **The modal route** (`#/p/<id>/tasks/<taskId>`) does not break the existing routes (`#/p/<id>/tasks`, `#/p/<id>/team/<agent>`, the old addresses in Romanian). Verified in Task 3/4.

---

### Task 1: Store + helper + route

**Files:** Create `internal/store/migrations/009_task_events.sql`, `internal/store/task_events.go`; Modify `internal/team/` (helper in a new file `internal/team/events.go`), `internal/web/` (new route, e.g. `api_tasks.go`), `internal/web/server.go`; Tests in store and web.

**Produces:** `store.TaskEvent{ID, TaskID int64; At time.Time; Kind, Actor, Text string}` (JSON `id, taskId, at, kind, actor, text`); `AddTaskEvent(e *TaskEvent) error`; `ListTaskEvents(taskID int64) ([]TaskEvent, error)` (always non-nil); `func (t *Team) taskEvent(task store.Task, kind, actor, text string)`; `GET /api/tasks/{id}` -> `{task, events, assignee, stage}`.

- [ ] The migration (as in the spec), with a comment; `user_version` 8 -> 9 in the existing test.
- [ ] `AddTaskEvent` (sets `At` = now if zero, writes RFC3339Nano), `ListTaskEvents` ordered by id.
- [ ] Team helper `taskEvent`: cuts the text to 200 runes ("..."), `AddTaskEvent`, on error `log.Printf("task %d: event: %v", ...)`.
- [ ] The route: loads the task (404), the events; if the list is empty, returns `[{kind:"created", text:"Created", at: task.CreatedAt}]` (unsaved); `assignee` = the assignee's name (or ""), `stage` = the current stage's name (or "").
- [ ] Tests: store (add, list, cascade on deleting the project/task); web (real events, synthetic for a task without events, 404).
- [ ] Commit: `store+api: task history (task_events) and GET /api/tasks/{id}`

### Task 2: Recording on all paths

**Files:** Modify `internal/team/tools.go`, `reconcile.go`, `run.go`, `stages.go`, `stuck.go`; Test `internal/team/events_test.go` (new).

**Consumes:** `taskEvent` (Task 1).

For each path below, call `t.taskEvent(task, kind, actor, text)` after the change was saved successfully, with the texts from the spec (section "Where it is recorded"):

| Path (function) | kind | actor | text |
|---|---|---|---|
| `CreateTask` (MCP, lead) | created + assigned | lead | "Created by <Lead>" ; "Assigned to <Agent>" (or "Queued for stage <S>" in a project with stages without an assignee) |
| `UserCreateTask` (board) | created + assigned | You | "Created by you" ; "Assigned to <Agent>" |
| `AssignTask` (board) | assigned | You | "Assigned to <Agent>" |
| scheduler: queued -> in_progress (`reconcile.go`) | started | agent | "<Agent> started working" |
| `ReportDone` | reported | agent | "<Agent> reported it done" |
| move to the next stage (stages.go) | stage | agent/Foreman | "Moved to stage <S>" |
| `ReviewApprove` / `ReviewReject` | approved / rejected | reviewer | "<R> approved" / "<R> rejected: <feedback>" |
| `AcceptTask` / `SendBack` | accepted / sent_back | lead | "<L> accepted" / "<L> sent it back: <feedback>" |
| move to blocked (after 3 send-backs or without a decider) | blocked | Foreman | the real reason (e.g. "Blocked after 3 send-backs") |
| `UserDecide` (accept / send_back) | user_accepted / sent_back | You | "You accepted" / "You sent it back: <feedback>" |
| `resolveBlocked` (AcceptBlocked / Unblock) | user_accepted / unblocked | You | "You accepted" / "You unblocked it" |
| `AskUser` (with a task) | asked | agent | "<Agent> asked you: <question>" |
| `closeQuestion` (with a task) | answered | You | "You answered" / "You dismissed the question" |
| sub-lead stopped with open sub-tasks (`recordOutcome`) | waiting_subtasks | agent | "Waiting for subtasks T-4, T-5" |
| failed run on a task (`recordOutcome`, RunFailed) | failed | agent | "<Agent>'s run failed: <error>" |
| detector: decision / orphan | nudged / requeued | Foreman | "Foreman nudged <Agent>" / "Foreman requeued it" |
| finished without report_done (`toReview` from recordOutcome) | reported | agent | "<Agent> finished without report_done" |

- [ ] Read each function before editing; if a path is missing or differs from the table, adapt minimally and note it in the report. Do not duplicate: if several paths go through a common helper (e.g. `toReview`, `afterDone`, the move to blocked), put the event in the helper.
- [ ] Tests in `events_test.go`: one test per row of the table (or grouped logically), using the existing fixture (`setup`, `f.task`, `f.tm.*`, `mustReconcile`, `f.fs.finish`), checking that `ListTaskEvents` contains the expected `kind` and text (substring).
- [ ] Full verification (vet, race, test, `go test -race ./internal/team/`, cross-compile).
- [ ] Commit: `team: task history on all paths`

### Task 3: UI: compact card, modal, route

**Files:** Create `internal/web/static/js/task-modal.js`; Modify `internal/web/static/js/workspace.js`, `internal/web/static/app.css`.

- [ ] **Route:** `parseWorkspaceRoute` also returns `taskId` for `tasks/<n>` (a number); existing routes unchanged (including the old addresses in Romanian). `update()` opens/closes the modal according to `taskId`.
- [ ] **Compact card:** `taskCard` is no longer a `<details>`: a focusable `button`/element with ref + title, agent, the existing labels, and `t.description` on at most 2 lines (`.task-desc` with line-clamp). Click/Enter -> `location.hash = #/p/<id>/tasks/<taskId>`. Remove `state.open` and the `.task-detail` area (moved into the modal).
- [ ] **Modal** (`taskModal({ projectId, taskId, project, info, onClose, actions })` -> `{ el, refresh(), destroy() }`): overlay + window; Esc / click on the overlay / × close it (navigate to `#/p/<id>/tasks`); loads `GET /api/tasks/{id}`; sections as in the spec (Description, Feedback, History with the time `clock()`, Show report). The actions use the existing functions from workspace (`taskAction`, `decide`, `assign`, nudge) received through `actions`, so the logic is not duplicated.
- [ ] **Live:** on the workspace's `reload()` (SSE), if the modal is open, `modal.refresh()` reloads the data and redraws only the header, the description, the feedback, the history and the report; the actions area is rebuilt only if the task's state changed (so a feedback textarea is not lost).
- [ ] **CSS:** `.modal-overlay` (fixed, semi-transparent background, z-index above everything), `.modal` (max-width ~720px, max-height 85vh, inner scroll, `--card`), `.task-desc` (line-clamp 2), `.history` (list with the time in `--muted`); the `[hidden]` rule if needed; mobile: the modal almost full-screen.
- [ ] Verification: the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`.
- [ ] Commit: `ui: compact card and task modal with history`

### Task 4: Verification in the browser and CLAUDE.md

- [ ] Test instance (7789, temporary HOME, fake claude); a project with a task that goes through a few states (created from the board -> started -> reported), plus an old task.
- [ ] CDP: compact card with the description; click -> modal with Description, History (the events), Show report; Esc closes; refresh on `#/p/<id>/tasks/<taskId>` reopens; Send back with typed feedback stays in the field on an SSE event; an old task shows "Created"; the routes `#/p/<id>/team/<agent>` and `#/p/<id>/task-uri` keep working. Screenshots.
- [ ] CLAUDE.md, "Status": `Done (task modal, spec in docs/superpowers/specs/2026-10-01-foreman-task-modal-design.md): history per task (task_events) recorded on all paths; compact card on the board and a modal with description, history, hidden report and actions.` + commit.
