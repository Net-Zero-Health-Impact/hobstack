# File changes per task: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** For every task: which files were changed (the diff from `structuredPatch`), by whom, when, and the shell commands run; the "N files" label on the card and the "Changes" tab in the modal.

**Architecture:** Runner: the tracker links `tool_use` to `tool_result` / `tool_use_result` and produces `Outcome.Changes` / `Outcome.Commands`. Store: table `task_changes` (migration 013). Team: `recordOutcome` saves them for runs on a task. Web: `GET /api/tasks/{id}/changes` + `filesChanged` on tasks. UI: the label on the card, a tab in `task-modal.js`.

**Tech Stack:** Go, SQLite, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-02-foreman-task-changes-design.md`

## Global Constraints

- vet / race build / test pass; cross-compile darwin/arm64 + windows.
- JS checked as a module (`cp f /tmp/x.mjs && node --check /tmp/x.mjs`); `cond ? x : null` for values given to `el()` or used with `?.`; native `replaceChildren`/`append` do not flatten arrays and write `null` as text; the `[hidden]` rule for containers with `display`.
- SQLite with a single connection: inside a transaction only `tx`; no query while a `*sql.Rows` is open.
- Team: helpers called with `t.work` held do not take locks.
- Visible texts in English, exactly as in the spec; comments in Romanian without diacritics.
- Limits: patch at most 200000 characters per change (`Truncated`), command at most 2000 ("...").

## Review Focus

1. **Only successful changes:** a `tool_result` with `is_error: true` does not produce a `FileChange`; a `tool_use` without a result (run stopped midway) produces nothing. Test (Task 1).
2. **A failed or stopped run** keeps the changes already made. Test (Task 2).
3. **Long lines / large files** do not break the page: the diff has its own horizontal scroll, the page does not. Checked in the browser (Task 4).
4. **The open/closed state of the diffs and the chosen tab** persist across the modal's live refresh. Browser (Task 4).
5. **Paths outside the agent's folder** (e.g. `--add-dir`): stay absolute, not "../..". Test (Task 2).

---

### Task 1: Runner: capturing the changes

**Files:** Modify `internal/runner/tracker.go`, `internal/runner/runner.go`; Test `internal/runner/tracker_test.go` (or the tracker's existing test file).

**Produces:** `runner.Hunk{OldStart, OldLines, NewStart, NewLines int; Lines []string}`; `runner.FileChange{Tool, Path, Kind string; Patch []Hunk; Truncated bool}`; `runner.Outcome.Changes []FileChange`, `runner.Outcome.Commands []string`.

- [ ] Tracker: on `assistant` events, keep the `tool_use`s with a name in {Write, Edit, MultiEdit, NotebookEdit, Bash} by `id` (the decoded input). On `user` events: for each `tool_result` in `message.content` (when `content` is a list) with a known `tool_use_id`: if `is_error == true`, ignore it (but a failed Bash still goes into `Commands`); otherwise build a `FileChange` from the event's `tool_use_result` (`type` "create"/"update" for Write, otherwise "edit"; `structuredPatch`; for "create" a block `{0,0,1,N}` with all the lines of `content` prefixed with "+"), and if `tool_use_result` is missing or has no `structuredPatch`, the fallback from the spec. Bash -> `Commands` (input.command, cut at 2000 + "...").
- [ ] Note: a `user` event can have several `tool_result`s; `tool_use_result` is single per event (associate it only when the event has exactly one `tool_result`; otherwise use the fallback).
- [ ] Cutting at 200000 characters (the sum of the line lengths): remove the blocks from the end, shorten the last kept block, `Truncated = true`.
- [ ] `outcome()` copies `Changes` / `Commands` regardless of status.
- [ ] Tests (real JSON lines, as in the spec): Write create, Write update (with structuredPatch), Edit, MultiEdit, failed Edit ignored, tool_use without a result ignored, fallback without tool_use_result (Edit and Write), NotebookEdit fallback, successful and failed Bash, command cut, patch cut.
- [ ] Commit: `runner: file changes and commands from the stream`

### Task 2: Store + team

**Files:** Create `internal/store/migrations/013_task_changes.sql`, `internal/store/task_changes.go` (+ test); Modify `internal/store/store_test.go` (user_version 12 -> 13), `internal/team/run.go` (`recordOutcome`); Test `internal/team/changes_test.go`.

**Consumes:** `runner.Outcome.Changes/Commands` (Task 1).

**Produces:** `store.Hunk` (JSON `oldStart, oldLines, newStart, newLines, lines`); `store.TaskChange{ID, TaskID int64; RunID string; AgentID *int64; AgentName string; At time.Time; Kind, Tool, Path string; Patch []Hunk; Command string; Truncated bool}`; `AddTaskChanges([]TaskChange) error`; `ListTaskChanges(taskID) ([]TaskChange, error)`; `CountChangedFiles(projectID) (map[int64]int, error)`.

- [ ] The migration exactly as in the spec.
- [ ] Store: `patch` saved as JSON; `AddTaskChanges` in a transaction (only `tx`); `CountChangedFiles` with `COUNT(DISTINCT path)` over the project's tasks, `kind != 'command'`.
- [ ] Team (`recordOutcome`, for any status, before the status logic, like `recordDenials`): if the run has a task and there are changes/commands, build the `TaskChange`s (kind `command` for commands, with `tool` "Bash"); the path relative to the agent's folder (`filepath.Rel`) only if the result does not start with ".."; otherwise absolute. The agent's folder: as the run already finds it (the agent's folder or the project's first folder). Errors logged. If anything was saved: `emit(project, "task", task)`.
- [ ] Store tests: the migration, add/list (patch round-trip), count (distinct paths, without commands, only the requested project), cascade on task deletion, deleted agent -> `AgentID` nil and `AgentName` kept.
- [ ] Team tests: a run on a task with 2 changes (one file twice) + a command -> rows with relative paths; path outside the folder -> absolute; run without a task -> nothing; failed run with changes -> saved.
- [ ] Full verification (+ `go test -race ./internal/team/`); commit: `store+team: file changes per task`

### Task 3: API + UI

**Files:** Modify `internal/web/api_tasks.go` (+ test), `internal/web/server.go` (the route), `internal/web/api_projects.go` (`filesChanged`), `internal/web/static/js/task-modal.js`, `internal/web/static/js/workspace.js` (the label on the card), `internal/web/static/app.css`. Optional new file `internal/web/static/js/changes.js` for rendering the diffs (recommended, so `task-modal.js` does not grow much).

**Consumes:** `ListTaskChanges`, `CountChangedFiles` (Task 2).

- [ ] `GET /api/tasks/{id}/changes`: grouping by run and merging the same file exactly as in the spec; `added`/`removed` = the number of lines that start with "+" / "-"; `runs` non-nil; 404.
- [ ] `filesChanged` on every task from `GET /api/projects/{id}` (0 by default). If the tasks are `store.Task` serialized directly, add a field in the response type (not in `store.Task`), following the existing model in `api_projects.go`.
- [ ] Web tests: grouping, merging, counts, commands, `filesChanged`, 404, task without changes (`runs: []`).
- [ ] Card: the label "N files" / "1 file" (`class="task-files"`), discreet, next to the other labels.
- [ ] Modal: the "Changes" tab (the third); the data loads on the tab's first opening and reloads on refresh only when the tab is open and the task's `filesChanged` has changed; run header, file rows (monospace path, "new", green `+N`, red `−N`), click -> diff (state kept, key run + path); blocks with a `@@ ... @@` header (omitted when the numbers are 0), colored lines, gray "\\ No newline at end of file"; "Truncated: the change was too large to keep in full."; "Commands run"; the empty state with the hint from the spec.
- [ ] CSS: monospace diff, `overflow-x: auto` on the diff container, `white-space: pre`, colors from the existing variables (or new ones on `:root` with a dark/light variant like the rest of the app); mobile without horizontal overflow of the page.
- [ ] Verification: the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`; commit: `ui: Changes tab and file label on tasks`

### Task 4: Browser verification and CLAUDE.md

- [ ] A fake Claude that, for a task, emits real `assistant`/`user` events in the stream with Write create, Edit (structuredPatch), a failed Edit and a Bash, then `report_done`.
- [ ] CDP: the "2 files" label on the card; the Changes tab: the run header, the files with +/−, the open diff colored, the failed Edit absent, Commands run; open/closed and the tab kept on an SSE event; a very long line does not scroll the page; mobile; screenshots.
- [ ] CLAUDE.md, "State": `Done (task changes, spec in docs/superpowers/specs/2026-10-02-foreman-task-changes-design.md): from stream-json (tool_use + tool_use_result.structuredPatch) the Edit/Write diffs and the Bash commands are saved per task (task_changes); the "N files" label on the card and the Changes tab in the modal.` + commit.
