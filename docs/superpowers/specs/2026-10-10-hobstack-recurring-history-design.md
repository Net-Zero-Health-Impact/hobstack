# HobStack: the history of a recurring task

Date: 2026-10-10
Status: design approved in chat.

## Purpose

On the "Recurring tasks" panel, each task now shows only the last task ("T-70 · Done"). After dozens of runs
(e.g. "Scount the internet": 25 hourly runs, each with a report and 3 files, `leads-emails.csv` in 24
versions) there is nowhere to see what was searched and what came out of each run, nor all the files in one place.

We add a "Run history" modal per recurring task: the files of all runs (the latest version of each) and
the list of runs with each one's report. Everything is built from existing data (`tasks.recurring_id`,
`tasks.result`, `task_files`): no migration, no AI, no cost.

Out of scope: an AI-written summary over the runs, a real parent task for the runs, search in reports,
bulk deletion of old runs.

## UI

### A row on the Recurring tasks panel (recurring.js)

The link "T-70 · Done" becomes `25 runs · last T-70 Done`:
- `25 runs` (and the task's title) opens the Run history modal;
- `T-70 Done` stays a link to the task's modal, as now.
With no runs: nothing (as now). The number comes from `RecurringTask.Runs` (see API).

### The Run history modal (new file static/js/recurring-history.js)

The route `#/p/<pid>/tasks/recurring/<rid>`: it opens over the board like the task modal (parseWorkspaceRoute returns
`recurringId`), Esc / X closes it and returns to `#/p/<pid>/tasks`. Same style as the task modal (two columns on a
wide screen, one on a phone).

The right column (details):
- the schedule ("Every hour"), the agent or stage, Next run, auto-accept;
- totals: `25 runs · 24 done · 1 open` (open = queued / in progress / review / blocked; archived ones are counted
  separately: `· 2 deleted`, only if there are any);
- `last_note` if not empty (e.g. "Skipped at 09:00: T-12 still open");
- the Run now and Edit buttons (the same actions as on the row; Edit closes the modal and opens the form).

The main column:

**Files** (top). All the files delivered by runs (and by their sub-tasks), grouped by path: one entry per path,
with the latest version, newest first. The row: name, `v24` (the number of versions, only above 1), the T-N that gave the
latest version (link), when, size, Preview / Download. Expand shows the old versions, each with its T-N.
Preview reuses what the Files tab of the task modal does (image / PDF / Markdown / text / CSV as text,
HTML/SVG only Download). The first 10 entries, then "Show all N". Files uploaded by the user on runs appear too,
with the author "You". With no files: the section is missing.

**Runs**. The runs, newest first. The row: the creation date and time, T-N (link to the task's modal), status
(label as on the board), the assigned agent, the `📎 N` label if it has files. Under it, the first paragraph of the report
(`tasks.result` up to the first empty line, max 300 characters); a click on the date expands the whole report (Markdown, as in
the task modal); the run's files are seen in Files (with the T-N on each version). With no report: "No report yet"
(in progress) or "No report" (done without a report). Archived runs appear faded with the label "Deleted".
The first 20, then "Load more" (the next 20).

Live: the modal reloads on every project reload (scheduleReload, already debounced, triggered by any
SSE event), so that a new run or a new file appears without a refresh.

## API

`GET /api/projects/{id}/recurring` (existing): each task additionally gets `runs` (the number of tasks with
`recurring_id`, including archived).

`GET /api/recurring/{id}/history?before=<taskId>&limit=20` (new):

```json
{
  "recurring": { ...RecurringTask },
  "counts": { "total": 25, "done": 24, "open": 1, "archived": 0 },
  "runs": [
    { "id": 812, "number": 70, "status": "done", "archived": false, "assignee": "Scout",
      "createdAt": "...", "updatedAt": "...", "result": "Round 26 found ...", "files": 3 }
  ],
  "more": true
}
```

`before` = the id of the last run received (stable pagination when new runs appear); `limit` 1..50, default 20.
`result` is whole (reports are ~1-2 KB); the excerpt is cut in the UI. `files` = the run's files plus those of
its sub-tasks.

`GET /api/recurring/{id}/files` (new): the same shape as the groups from `GET /api/tasks/{id}/files`
(`fileGroup`: latest version + `versions`), plus `taskId` / `ref` on each version. Download and preview
go through `GET /api/task-files/{id}` (existing), so the same rules (serveStored, HTML/SVG not inline).

404 for a nonexistent task.

## Store

- The number of runs in the list (`runs`) comes from `RecurringCounts`, called in `recurringView`.
- `RecurringHistory(id, before int64, limit int) ([]RecurringRun, bool, error)`: the tasks with `recurring_id = id`
  (and archived), `id < before` when `before > 0`, ordered `id DESC`, `limit+1` for `more`; the number of files
  per run from `CountTaskFilesTree` (or a single aggregate query, if simple).
- `RecurringCounts(id) (RecurringCounts, error)`: total / done / open / archived in one query.
- `RecurringFiles(id) ([]TaskFile, error)`: the files of the task's tasks and of their descendants (recursive CTE
  on `parent_task_id`, like `ListDescendantFiles`), newest first. Grouping by path is done by `groupFiles` from web
  (the same function as for the task), extended with `taskId` / `ref` on versions.

Grouping: by `path` (the relative path saved in `task_files`), the same as for the task. Two files with the same path from the
same run (different sub-tasks) are separate versions.

## Edge cases

- Deleted task: `recurring_id` becomes NULL (existing FK), its history disappears with the task; the tasks stay on the
  board. A modal open on a deleted task shows "This recurring task no longer exists" and closes on Esc.
- A task with no runs: the modal shows "No runs yet" and the Run now button.
- Archived run (Delete on the board): it stays in the history, faded; its files stay in Files (snapshots are not
  deleted on archiving).
- A run with sub-tasks: the run is a single row; the sub-tasks' files go into `files` and into Files.
- Many files with different names per run (`leads-round26.csv`): each is an entry; "Show all N" keeps the list short.

## Tests

- store: `RecurringHistory` (order, pagination with `before`, `more`, archived included, another task excluded),
  `RecurringCounts`, `RecurringFiles` (includes sub-tasks, excludes other tasks).
- web: `GET /api/recurring/{id}/history` (shape, 404, limit) and `/files` (grouping by path, versions with ref).
- JS: `node --check` on recurring-history.js / recurring.js / workspace.js copied as .mjs.
- UI: a screenshot with headless Chrome through CDP of the modal on "Scount the internet" (wide and ~400 px).
- `go vet ./...`, `go build -race`, cross-compile darwin/arm64 and windows.
