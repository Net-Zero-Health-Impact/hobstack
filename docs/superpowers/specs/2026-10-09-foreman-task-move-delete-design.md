# Foreman: moving tasks between columns (drag & drop) and deleting them (archiving)

Date: 2026-10-09
Status: implemented (2026-10-09).

## Goal

On the board, the user wants to:
1. drag a card to another column, with the move meaning the column's real action (not just a changed status);
2. delete a task, with the ability to bring it back.

Decisions made with the user:
- Drag & drop = **real actions**: Done = Accept, Queued = back to the queue, own stage = move to the stage. Moves
  that make no sense are not allowed, and the UI says why.
- Delete = **archiving** with Restore (nothing disappears from the database or from disk).

Out of scope: permanent deletion (purge), reordering within a column (priority), drag & drop in lists other than
the board, revert of the code written by agents.

## 1. Moves (drag & drop)

### The basic rule

The server is the authority: `POST /api/tasks/{id}/move` with `{ "to": <target>, "reason": "..." }`. The target is one of:
`"queued"`, `"done"` or `"stage:<id>"`. The answer is 204 on success, 409 with the refusal message otherwise (e.g.
`An agent is working on T-12; wait for it or stop the team.`).

The UI computes the same rules locally (the function `moveAction(task, target)` in `board-move.js`) to color the
columns while dragging: allowed (highlighted), not allowed (dimmed, with the reason in `title` and in a short message on drop).

### Board without stages

| Task state | Dragged to Queued | Dragged to Done |
|---|---|---|
| Queued | – (already there) | **Close**: Done without work, report "Closed by the user" (+ the reason, optional) |
| In progress | refused (an agent is working) | refused |
| Review, the user decides | **Send back** (reason required) = `UserDecide(false, reason)` | **Accept** = `UserDecide(true)` |
| Review, a lead/reviewer decides | **Send back** on behalf of the user (reason required) | **Accept** on behalf of the user |
| Blocked | **Unblock** = existing `Unblock` (the reason, if given, goes as a note) | **Accept** = existing `AcceptBlocked` |
| Done | **Reopen** (reason required): Queued, to the same assignee, the reason as feedback | – |

- The In progress and Review columns do not accept drops (tasks get there only through the agents' work).
- A subtask moves the same way. Reopen on a subtask whose parent is Done does not reopen the parent; the note goes to
  the lead that created the subtask.
- "On behalf of the user" (Review decided by a lead): the user can override the lead. The event is
  `You accepted T-12 (instead of Atlas)`, and the lead gets the note as with the user's decisions today.

### Board with stages (own columns)

- A Queued or Blocked task in a stage can be dragged to **another stage**: `MoveToStage(task, stage)` puts it in
  the target stage, Queued, with no chosen assignee (the first free agent in the stage takes it, as with `create_task` in stages),
  `SendBacks`/`Escalated` reset. An In progress or Review task does not move between stages.
- "No stage" and "With lead" do not accept drops. On "Done" the rules from the table apply (Accept / Close).
- The Queued column does not exist on the board with stages; "back to the queue" = dragged to its stage (or to the first stage).

### What happens after a move

- The task history: an event with actor `You` (`moved`, `reopened`, `closed` or the existing events of the
  reused actions: `accepted`, `sent_back`, `unblocked`).
- The affected agent (the assignee) and the decider (lead / reviewer) get a note (`t.note`), as with `AssignTask`.
- `t.emit(..., "task")` and `t.Kick(projectID)`, so the agents resume work.

## 2. Delete (archiving)

### Data

Migration 026 (025 is taken by the Claude accounts, which came in parallel):

```
ALTER TABLE tasks ADD COLUMN archived_from TEXT NOT NULL DEFAULT '';  -- the status before ('' = not archived)
ALTER TABLE tasks ADD COLUMN archived_at   TEXT;                      -- NULL = not archived
ALTER TABLE tasks ADD COLUMN archived_root INTEGER;                   -- the task the user deleted (the group)
```

`store.StatusArchived = "archived"`. An archived task has `status = 'archived'`.

### Delete

`DELETE /api/tasks/{id}` (204) -> `team.ArchiveTask(id)`:

1. The group = the task + all descendants (`parent_task_id`, recursive) that are not already archived.
2. If an agent works on a task in the group (active run on the task), the run is stopped (`t.runs.Stop(runID)`) and the
   assignee gets the note `The user deleted T-12; stop working on it.`.
3. Each task in the group: `archived_from = status`, `status = 'archived'`, `archived_at = now`,
   `archived_root = id`. A `deleted` event (actor You) on the deleted task.
4. The decider gets the note `The user deleted T-12: <title>.` (it no longer waits for the report).
5. `t.emit` + `t.Kick`.

The end of the stopped run (`finish`) must not take the task out of `archived` (it does not put it back in Queued and does not
record a report as Review): an archived task is skipped in `finish`, in reconciliation, in the stuck-task detector
and in `report_done` / `accept_task` / `send_back` / `ask_user` (error for the agent:
`T-12 was deleted by the user.`).

### Where an archived task no longer appears

- Board: the columns go by status, so an `archived` task has no column (explicitly filtered in JS too).
- Scheduler, reconciliation, Recover at startup, the stuck-task detector: they work on active statuses.
- "Needs you": the questions (`questions`), access requests (`access_requests`), agent requests and "Left for you"
  (`task_todos`) tied to an archived task are not displayed and do not count in "N need you".
- Recurring tasks: the previous archived occurrence counts as closed (it does not block the next one).
- Stats: archived tasks do not count in "created / done / median"; the cost of their runs stays in the totals
  (the money was spent).
- `list_tasks` (MCP): they do not return archived tasks.
- The project total ("N of M done", the project list): without archived ones.

The implementation audits all queries on `tasks` (`grep -n "FROM tasks\|JOIN tasks"`) and the `ListTasks` calls;
each place is listed in the plan with its decision (filters / doesn't matter).

### Restore

`POST /api/tasks/{id}/restore` (204) -> `team.RestoreTask(id)`: the whole group with `archived_root = id` goes back to
`archived_from`; `in_progress` becomes `queued` (the run was stopped). A `restored` event (You). `t.Kick`.
A group whose root has an archived parent (a subtask deleted separately, then the parent deleted) does not restore on its own:
409 `Restore T-3 first.` (otherwise an active subtask would appear under a deleted parent).

`GET /api/projects/{id}/archived` -> the tasks with `archived_root = id` (the roots of the deleted groups), most
recent first, with the number of subtasks in the group.

## 3. UI

### Drag & drop (desktop)

- The cards on the board are `draggable` (HTML5 drag & drop, no library). While dragging, the columns get
  the class `drop-ok` or `drop-no` (with the reason from `moveAction` in `title`).
- On drop on an allowed target:
  - Accept / Unblock / Close / stage move: immediately, without Undo (the actions stay in the history; a wrong Done is
    fixed with Reopen).
  - Send back / Reopen: a small window asks for the reason (required), with Cancel.
- On drop on a not-allowed target: a toast with the reason.
- Accessibility and phone: the card menu (`⋯` button) has "Move to…" with the allowed targets and "Delete". On narrow
  screens (no drag) only the menu is used.

### Delete and Restore

- Task modal: a "Delete" button (actions area, discreet style, red on hover). The confirmation:
  `Delete T-12 and its 3 subtasks? You can restore them from Deleted.` (without subtasks: without the second part;
  with an agent at work: `Atlas is working on it; the run will be stopped.`).
- After Delete: the modal closes, toast `Deleted T-12 · Undo` (Undo = Restore).
- Board: in the toolbar, "Deleted (N)" (only when N > 0) opens a panel (like Recurring / Columns) with the list:
  `T-12 · title · 3 subtasks · deleted 5 min ago · Restore`.

## 4. Tests

- team: each cell of the moves table (allowed -> the effect; refused -> the error), move between stages, move
  refused for In progress; archiving a task with an active run (run stopped, `finish` does not bring it back) and with
  subtasks; the MCP tools on an archived task; Restore (including in_progress -> queued).
- store: the migration; the audit queries do not return archived ones; the group on archiving/restoring.
- web: `move` (204 / 409 / 400 without reason), `DELETE`, `restore`, `archived`; "Needs you" without the elements
  of archived tasks.
- UI: `node --check`; screenshots (headless Chrome) at 1440 and 390: simulated drag (HTML5 events through CDP),
  the highlighted columns, the reason window, the "Move to…" menu, the "Deleted" panel.

## Stages

1. Migration 026 + store (archived status, group, restore, listing) + the query audit.
2. team: `ArchiveTask`, `RestoreTask`, the guards in finish / reconciliation / MCP tools.
3. team: `MoveTask` (the moves table, `MoveToStage`, Reopen, Close).
4. web: endpoints + the filters in "Needs you" and in the project view.
5. UI: drag & drop, the card menu, Delete / Undo / the Deleted panel.
6. CLAUDE.md.
