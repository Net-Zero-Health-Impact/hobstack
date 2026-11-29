# Foreman: files attached to a task (deliverables)

Date: 2026-10-08
Status: implemented (2026-10-08).

## Goal

When a task asks for a file (a document, an image, an export, a report), the result must be on the task: to see it
in the modal and download it, without searching in the agent's folder. Today the Changes tab shows only the Edit/Write diffs
(`task_changes`), not the whole file, and does not say which files are "the result".

Decisions made with the user:
- Only **explicit deliverables**: the agent says which files it hands over. Not everything it wrote is attached automatically.
- Foreman copies the file as a **snapshot** at the moment of handover (it stays visible even if the file is modified or deleted).
- **Preview + Download** in the modal.

Out of scope: file upload on a task by the user, a separate `attach_file` tool callable at any time,
deleting attachments from the UI, diff between versions, files outside the project folders.

## Concept

- `report_done(..., files?: string[])`: the paths of the files handed over, relative to the agent's folder (or absolute, but
  only in the project folders). Max 20 paths per report.
- Foreman (not the agent) reads the files and copies them to `~/.foreman/projects/<pid>/task-files/<taskID>/`.
- The report goes through even if some files cannot be attached; the tool's response says which and why (like
  `left_for_user`): `Attached 2 files. Not attached: /tmp/x.mjs (outside the project folders; put deliverables in your folder).`
- A rejected task reported again may hand over the same file: it becomes a new version. The UI shows the latest version
  per path; the old ones stay, collapsed ("2 earlier versions").
- On the parent task the sub-tasks' files also appear (from the delegation tree), so the result reaches the top.

## Data

Migration 024:

```
task_files
  id          INTEGER PRIMARY KEY
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE
  agent_id    INTEGER REFERENCES agents(id) ON DELETE SET NULL
  agent_name  TEXT NOT NULL DEFAULT ''   -- the name at the moment of handover
  path        TEXT NOT NULL              -- the path handed over: relative to the agent's folder when inside it, otherwise absolute
  name        TEXT NOT NULL              -- the name to display (the path's base)
  stored      TEXT NOT NULL              -- the file's name on disk, in task-files/<taskID>/
  size        INTEGER NOT NULL
  mime        TEXT NOT NULL
  created_at  TEXT NOT NULL
INDEX task_files_task ON task_files(task_id, path, id)
```

A table separate from `attachments`: there `kind` has CHECK ('project','message') and extending it would require rebuilding the
table; besides, here we have agent, path and versions.

The "current" version of a path = the row with the highest id for (task_id, path). When the project is deleted, the
`task-files/` directory disappears along with `projects/<pid>/` (like `files/`). Tasks are not deleted individually from the
app; CASCADE on `task_id` is only for consistency.

## Copying (safety)

The agent must not be able to "attach" any file on the machine (e.g. `~/.ssh/id_rsa`), because the UI would serve it.
That is why:

1. The allowed roots = the project's folders (`project_folders`): the agent's folder and those received through `--add-dir`, plus the project's files (`projects/<pid>/files`, the Files page; agents often write deliverables there, e.g. recurring tasks), displayed relative to that folder.
2. A relative path is resolved against the agent's folder. An absolute path must be under one of the roots;
   otherwise: `outside the project folders; put deliverables in your folder`.
3. The file is opened through `os.OpenRoot(root)` with the relative path, as in `internal/library`: `..` and
   symlinks that leave the root are refused by Go.
4. Only regular files (not folders, not devices): `not a regular file`.
5. Max 50 MB per file (`maxFileSize` from web): `larger than 50 MB`. Missing: `not found`.
6. Copying to `task-files/<taskID>/<random>-<clean name>` (clean name with `store.CleanFileName`), then the row in the DB.
   If the insert fails, the copied file is deleted.
7. Mime: `mime.TypeByExtension`, then `http.DetectContentType` on the first 512 bytes; duplicate paths in the same call are
   attached only once.

The copy code lives in a small package, `internal/taskfiles` (Copy(roots, agentRoot, path, destDir) -> result),
testable without a server; `team` calls it from `ReportDone` after the report has gone through.

## MCP and prompt

- `report_done` gets `files`: an array of strings, the description: `Optional: up to 20 files you produced as the
  deliverable of this task (documents, images, exports), relative to your folder. They are copied and attached to the
  task. Do not list code you changed; it is already shown as changes.`
- Validation on input (like `validLeftForUser`): max 20, each non-empty, max 500 characters.
- The tool's response adds `Attached N files.` and, if needed, `Not attached: <path> (<reason>); ...`.
- The agents' prompt (the section about reporting): when the task asks for a file as a result, you put it in your folder and
  hand it over through `files` in `report_done`.

## History

`task_events`: after the report, a new event `files_attached` (actor = the agent, to "You"), text
`Rook attached 3 files`, body = the list of paths. Like `left_for_user`, it is written separately from the report (the report is already
saved by `ReportDone` when the files are copied), and the non-empty body brings it into Conversation.

## API

- `GET /api/tasks/{id}/files` ->
  ```
  { "files": [ { "id", "path", "name", "size", "mime", "agentName", "createdAt", "versions": [ {id,size,agentName,createdAt}, ... ] } ],
    "subtasks": [ { "taskId", "ref", "title", "files": [ ...same format... ] } ] }
  ```
  `files` = the latest version per path, newest first; `versions` = the older versions, newest first.
  `subtasks` = the task's descendants (the same tree as `store.TaskFlow`) that have files, in tree order.
- `GET /api/task-files/{id}` serves the file; `?download=1` forces `Content-Disposition: attachment`.
- Serving reuses the logic from `serveFile`, extracted into a common helper (`serveStored`): `nosniff`,
  `Cross-Origin-Resource-Policy: same-origin`, `Content-Security-Policy: sandbox` for everything except PDF,
  inline only for the types in `inlineTypes` (so HTML/SVG written by agents do not run on the app's origin).
- The task's view from the board gets `fileCount` (the number of distinct paths on the task, without sub-tasks).

## UI

- **Card on the board:** the label `📎 N` when `fileCount > 0`, next to "N files" (Changes).
- **Task modal:** a new **Files** tab (after Changes), hidden when there are no files either on the task or on the sub-tasks.
  - The list: icon by type, name, path (gray, small), size, agent, relative time, Download button; "N earlier versions" collapsed,
    with the same row for each version.
  - A click on a row opens the preview in the modal (under the list or in its place, with Back):
    - images (`image/png|jpeg|gif|webp`): `<img src="/api/task-files/{id}">`;
    - PDF: `<iframe>` on the same URL;
    - Markdown (`.md`): the text rendered with the same renderer as the reports;
    - text and code (`text/*`, json, yaml, csv, source; max 1 MB displayed, then "Download to see the rest"): `<pre>`;
    - the rest (including HTML and SVG): "No preview for this file type" + Download.
  - The **From sub-tasks** section: one group per sub-task (`T-12 · title`), with the same rows.
- SSE: after attaching, the task's event is emitted that refreshes the board (as for report).

## Tests

- `internal/taskfiles`: relative path ok; absolute in another project folder ok; `..` refused; symlink to the outside
  refused; absolute outside (`/tmp/x`) refused; folder refused; missing; over 50 MB; duplicate in the same call.
- store: insert + listing (latest version per path, old versions), aggregation on sub-tasks, `fileCount`.
- MCP: `report_done` with `files` -> the response contains Attached / Not attached; the report goes through even when all fail;
  validation (21 paths, empty path).
- web: the headers on HTML and SVG (sandbox, not inline), PDF inline without sandbox, `?download=1` -> attachment.
- UI: check with a screenshot (headless Chrome) on the modal with an image, Markdown, text and sub-tasks.

## Stages

1. Migration 024 + store (`task_files`: insert, list per task, list per tree, count).
2. `internal/taskfiles` (safe copying) + tests.
3. MCP: `files` in `report_done`, call from team, text in the event and in the prompt.
4. API + `serveStored` helper shared with `serveFile`.
5. UI: the label on the card, the Files tab with preview, the From sub-tasks section.
6. CLAUDE.md: the paragraph "Done (task files, ...)".
