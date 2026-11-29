# Conversation on a task: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In the task modal, the "Conversation" tab shows the full communication between agents on that task (brief, report, feedback, questions, answers, nudges) plus what each agent said in the runs on the task, live.

**Architecture:** `task_events` gets `to_actor` and `body` (migration 012); team writes the body at the points where it already records the history; store reads the agents' messages from the task's runs; `GET /api/tasks/{id}` merges everything into `conversation`; `task-modal.js` has the Conversation / History tabs.

**Tech Stack:** Go, SQLite, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-01-foreman-task-conversation-design.md`

## Global Constraints

- vet / race build / test pass; cross-compile darwin/arm64 + windows.
- JS checked as a module (`cp f /tmp/x.mjs && node --check /tmp/x.mjs`); `cond ? x : null` for values given to `el()` or used with `?.`; native `replaceChildren`/`append` do not flatten arrays and write `null` as text.
- SQLite with a single connection: inside a transaction only `tx`; no query while a `*sql.Rows` is open.
- Team: helpers called with `t.work` held do not take locks.
- Visible texts in English; comments in Romanian without diacritics.
- `body` at most 20000 runes (cut with " [...]"); `text` (History) stays cut at 200 with "...".

## Review Focus

1. **The correct recipient on a report:** the reviewer if the assignee has a reviewer, otherwise the decider (including the root in autonomous mode), otherwise "You". A test per case (Task 2).
2. **No duplicates:** one communication = a single row in the conversation (not one per recipient). Test (Task 2).
3. **Messages from runs of other tasks or from the user do not enter the conversation.** Test (Task 1).
4. **The modal does not lose the chosen tab, the scroll or "Show more"** on SSE events. Verified in the browser (Task 4).
5. **Old task** (without bodies): Conversation shows the messages from runs or "No conversation recorded for this task.", without errors. Web test (Task 3) + browser.

---

### Task 1: Store + helper

**Files:** Create `internal/store/migrations/012_task_conversation.sql`; Modify `internal/store/task_events.go` (+ test), `internal/store/messages.go` (or a new file `internal/store/task_conversation.go`) (+ test), `internal/store/store_test.go` (user_version 11 -> 12), `internal/team/events.go`.

**Produces:**
- `store.TaskEvent` with `To string` (JSON `to`) and `Body string` (JSON `body`), written by `AddTaskEvent` and read by `ListTaskEvents`.
- `store.ListTaskRunMessages(taskID int64) ([]Message, error)`: the messages with `kind = 'msg'`, `author != 'user'`, from the runs with `runs.task_id = taskID` (join on `messages.run_id = runs.id`), ordered by id, always non-nil, with non-nil `Attachments` (you can reuse `queryMessages` with a `where` on `run_id IN (SELECT id FROM runs WHERE task_id = ?)`).
- team: `func (t *Team) taskMsg(task store.Task, kind, from, to, text, body string)` (text cut at 200 like `taskEvent`, body at 20000); `taskNote` takes the fields `to, body string` (the existing constructors are updated; `record` uses `taskMsg` when body is non-empty).

- [ ] The migration (as in the spec), with a comment.
- [ ] Store tests: To/Body saved and read; body > 20000 runes cut (the cutting may live in team, then the test is in Task 2; decide and note it); `ListTaskRunMessages`: two tasks, runs on each, a user message with run_id, an `event` message -> only the agent's messages from the requested task's runs.
- [ ] Commit: `store: conversatia pe task (to/body, mesajele din run-uri)`

### Task 2: Team: body on all communications

**Files:** Modify `internal/team/tools.go`, `stages.go`, `reconcile.go`, `run.go`, `stuck.go`, `events.go`; Test `internal/team/conversation_test.go`.

For each row of the table in the spec ("What becomes a communication"), the existing event gets `to` and `body` (using `taskMsg` or `taskNote` with to/body). Do not change the existing `kind`, `actor` or `text` (History stays identical). Where a shared helper (`toReview`, `rejectTask`, `advance`, `sendToStage`) records the event, the recipient is computed there (reviewer / decider / "You").

- [ ] Read each path before editing; if a row of the spec has no event yet (e.g. accept_task with a note), add body to the closest existing event and note it in the report.
- [ ] `nudged`: only the nudge on a decision (one note per agent for several tasks): each nudged task gets body = the note's text, to = the nudged agent.
- [ ] Tests: create (MCP: to = the assignee, body = title + description; board: from You), report (to = reviewer; to = lead; to = "You" for a board task without a decider; to = root in autonomous mode), approve, reject (body = feedback), accept, send_back (lead and user), ask (body with the options) / answer / dismiss, nudge; a single event with body per communication.
- [ ] Full verification (+ `go test -race ./internal/team/`); commit: `team: conversatia pe task`

### Task 3: API + UI

**Files:** Modify `internal/web/api_tasks.go` (+ test), `internal/team/team.go` ("who is working on the task now" helper), `internal/web/static/js/task-modal.js`, `internal/web/static/app.css`.

**Produces:** `GET /api/tasks/{id}` -> additionally `conversation: [...]` (the shape from the spec, always non-nil) and `working: string`; `func (t *Team) WorkingOn(taskID int64) (agentID int64, ok bool)` (reads `t.active` under `t.mu`).

- [ ] API: merge the events with non-empty body (`type: "event"`, `at`, `kind`, `from` = actor, `to`, `text` = body) with `ListTaskRunMessages` (`type: "run"`, `at`, `from` = author, `text`, `runId`); sort by `at`, on ties events first. `working` = the agent's name if `WorkingOn` is ok, otherwise "". Also include `workingAgentId` (0 if none) for the link.
- [ ] Web tests: conversation with events + run (order), events without body are missing, old task (only runs or an empty non-nil list), `working` empty when nothing is running.
- [ ] Modal: "Conversation" / "History" tabs (buttons with `aria-selected`); Conversation by default if it has items; the chosen tab kept in the modal's state (not reset on `refresh`).
- [ ] Bubbles: header `from → to · time` (no arrow for `run` or empty `to`), avatar (the agents from `project.agents` with `avatar(name, kindOf(a), 20)`; "You"/"Foreman" with the simple avatar already used in the UI for them or an initial), text with `white-space: pre-wrap`; "You" on the right (`.conv-msg.me`); text > 600 characters shortened with a "Show more" / "Show less" button (state kept per element across refreshes, key = type + at + from).
- [ ] `working`: a final row "<Agent> is working on it…" with a "Watch live" link to `#/p/<id>/team/<agentId>`.
- [ ] Empty: "No conversation recorded for this task."
- [ ] Live: the conversation is redrawn only when it changes (the number of items, `working`); the scroll does not jump.
- [ ] CSS: `.conv`, `.conv-msg`, `.conv-msg.me`, `.conv-head`, `.conv-text`, `.conv-working`; a `[hidden]` rule if a container with `display` is hidden; mobile without horizontal overflow.
- [ ] Verification: the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`; commit: `ui: tab-ul Conversation in modala task-ului`

### Task 4: Browser verification and CLAUDE.md

- [ ] Test instance (7789, temporary HOME, fake claude): a lead that creates a task with a description for a worker with a reviewer, the worker reports, the reviewer rejects with feedback, the worker reports again, the reviewer approves, the lead accepts; plus an ask_user question and the answer.
- [ ] CDP: the Conversation tab by default, the bubbles in order with the right arrows, You on the right, Show more on a long report, Working + Watch live during a run, the tab stays on SSE, old task; desktop + mobile screenshots.
- [ ] CLAUDE.md, "Status": `Done (task conversation, spec in docs/superpowers/specs/2026-10-01-foreman-task-conversation-design.md): task_events with recipient and full text; the Conversation tab in the modal shows the brief, the reports, the feedback, the questions and what each agent said in the runs on the task.` + commit.
