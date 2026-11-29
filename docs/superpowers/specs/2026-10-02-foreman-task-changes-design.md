# Foreman: file changes per task

Date: 2026-10-02
Status: design approved in chat.

## Goal

For each task, the user sees which files were changed and how (diff), by whom and when, plus the shell
commands that were run. On the task card: "N files"; in the modal: the "Changes" tab.

## Source: the run's stream-json (verified with the real claude)

- The call: an `assistant` event with `message.content[]` of type `tool_use`: `{id, name, input}`.
  - `Write`: `input = {file_path, content}`; `Edit`: `{file_path, old_string, new_string, replace_all}`;
    `MultiEdit`: `{file_path, edits: [{old_string, new_string}]}`; `NotebookEdit`: `{notebook_path, new_source, ...}`
    (the path comes from `notebook_path`; without `structuredPatch` it is handled as a fallback with `new_source` as `+` lines);
    `Bash`: `{command, description}`.
- The result: a `user` event with `message.content[]` of type `tool_result`: `{tool_use_id, is_error}` and, at the
  event level, `tool_use_result`:
  - new Write: `{type: "create", filePath, content, structuredPatch: [], originalFile: null}`;
  - Write over an existing file: `{type: "update", ..., structuredPatch: [...]}`;
  - Edit / MultiEdit: `{filePath, structuredPatch: [...], originalFile, ...}`.
  - `structuredPatch` = `[{oldStart, oldLines, newStart, newLines, lines: ["-vechi", "+nou", " context", "\\ No newline at end of file"]}]`.

Rule: a change is kept only if `tool_result.is_error` is not `true`. If `tool_use_result` is missing (another
CLI version), the patch is built from `input`: a single hunk without line numbers, with `-` for the lines of
`old_string` and `+` for those of `new_string` (MultiEdit: one hunk per edit; Write: all lines `+`).

## Runner

`tracker` keeps the `tool_use` calls (Write, Edit, MultiEdit, NotebookEdit, Bash) by `id` until the result.
`runner.Outcome` gets:

```go
type FileChange struct {
    Tool  string  // "Write", "Edit", "MultiEdit", "NotebookEdit"
    Path  string  // absolute, as in input
    Kind  string  // "create", "update" (Write over an existing file), "edit"
    Patch []Hunk  // the hunks; for "create" one hunk with all lines "+"
    Truncated bool
}
type Hunk struct { OldStart, OldLines, NewStart, NewLines int; Lines []string }
Changes  []FileChange // in the order of the results
Commands []string     // the Bash commands (input.command), in order, including failed ones
```

Limits: a patch over 200000 characters (sum of the lines) is cut (the hunks at the end are dropped, the last kept
hunk is shortened) and `Truncated = true` on `FileChange`. Commands over 2000 characters are cut with "...".

## Store

Migration 013:

```sql
CREATE TABLE task_changes (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  run_id     TEXT NOT NULL,
  agent_id   INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  agent_name TEXT NOT NULL DEFAULT '',   -- the name at the time of the run (stays even if the agent is deleted)
  created_at TEXT NOT NULL,
  kind       TEXT NOT NULL,              -- create, update, edit, command
  tool       TEXT NOT NULL,
  path       TEXT NOT NULL DEFAULT '',   -- relative to the agent's folder when inside it, otherwise absolute
  patch      TEXT NOT NULL DEFAULT '',   -- JSON []Hunk; '' for command
  command    TEXT NOT NULL DEFAULT '',
  truncated  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX task_changes_task ON task_changes(task_id, id);
```

`store.TaskChange{ID, TaskID int64; RunID string; AgentID *int64; AgentName string; At time.Time; Kind, Tool, Path string; Patch []Hunk; Command string; Truncated bool}`
(store has its own `Hunk` type, with the same fields and JSON tags `oldStart, oldLines, newStart, newLines, lines`).
`AddTaskChanges(changes []TaskChange) error` (one transaction), `ListTaskChanges(taskID) ([]TaskChange, error)` (ordered
by id, non-nil), `CountChangedFiles(projectID int64) (map[int64]int, error)` (task -> number of distinct paths with
kind != 'command').

## Team

In `recordOutcome`, for any status (done, failed, stopped), if the run was on a task and `o.Changes` or
`o.Commands` are not empty: save them as `TaskChange` (the run's agent, `run_id`, `created_at` = now; paths
relative to the agent's folder, `filepath.Rel`, if they do not start with ".."). Errors are logged and do not stop the flow.
If something was saved: `emit(project, "task", task)` (the UI reloads). Before the existing status logic, as with
access denials.

## API

- `GET /api/tasks/{id}/changes` -> `{runs: [...]}`, grouped by `run_id` in order of first appearance:
  ```json
  { "runId": "...", "agent": "Rook", "agentId": 3, "at": "...",
    "files": [{ "path": "internal/auth/login.go", "kind": "edit", "added": 12, "removed": 3, "truncated": false,
                "hunks": [{ "oldStart": 1, "oldLines": 1, "newStart": 1, "newLines": 2, "lines": ["-a", "+b"] }] }],
    "commands": ["go test ./..."] }
  ```
  Within a run, the changes to the same file are merged into a single `files[]` element (hunks in order;
  `kind` = "create" if the first was create, otherwise "edit"); `added` / `removed` = the number of `+` / `-` lines.
  404 if the task is missing; `runs` always non-nil.
- `GET /api/projects/{id}`: each task gets `filesChanged int` (from `CountChangedFiles`, 0 by default).

## UI

- **Task card** (board): if `filesChanged > 0`, a discreet "N file(s)" label (e.g. "3 files", "1 file").
- **Modal**: a third tab "Changes" (after Conversation and History). The data loads when the tab is opened and
  reloads on the modal's refresh only if the tab is open and `filesChanged` changed.
  - Per run: header "Rook · 13:05 · 3 files"; then one row per file: the path (monospace), "new" if `create`,
    `+12` green, `−3` red; a click opens / closes the diff (state kept on refresh, key run + path).
  - Diff: the hunks with header `@@ -oldStart,oldLines +newStart,newLines @@` (no header when the numbers are missing), the lines
    colored (`+` green, `-` red, context gray), monospace, horizontal scroll inside the diff (the page does not
    get horizontal scroll); "\\ No newline at end of file" in gray.
  - "Truncated: the change was too large to keep in full." when `truncated`.
  - "Commands run" under the run's files: a monospace list.
  - No data: "No file changes recorded for this task." plus the hint "Changes made through shell commands are not
    captured as diffs."

## Tests

- runner: the tracker with Write create, Write update, Edit, MultiEdit, a failed Edit (`is_error: true`) ignored, fallback
  without `tool_use_result`, Bash (and failed), cutting of the large patch.
- store: the migration (user_version 13), add/list, `CountChangedFiles` (distinct paths, without commands), cascade on task
  deletion, deleted agent -> agent_id NULL and agent_name kept.
- team: a run on a task with changes and commands -> rows saved with relative paths; run without a task -> nothing; failed run with
  changes -> saved.
- web: grouping by run, merging the same file, added/removed, `filesChanged` in the project, 404.
- Browser: the label on the card, the Changes tab, colored diff, open/closed state kept on SSE, commands, mobile without overflow.

## Out of scope

- Files changed through shell (sed, generators, git) as a diff.
- Live changes during the run (they appear at the end of the run).
- Retroactive history for old tasks.
- Revert / applying a patch from the UI.
