# Foreman: task modal and task history

Date: 2026-10-01
Status: design approved in chat.

## Goal

On the board, a task shows what has to be done and what happened to it, not the AI's prose. The card becomes compact; a click
opens a modal with the description, the history (timeline), the AI report hidden by default and the actions.

## Backend: the history

New table:

```sql
CREATE TABLE task_events (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  kind       TEXT NOT NULL,   -- created, assigned, started, reported, approved, rejected, accepted, sent_back,
                              -- blocked, user_accepted, unblocked, stage, asked, answered, waiting_subtasks,
                              -- nudged, requeued, failed
  actor      TEXT NOT NULL DEFAULT '', -- the agent's name, "You" or "Foreman"
  text       TEXT NOT NULL             -- short sentence, at most ~200 characters
);
CREATE INDEX task_events_task ON task_events(task_id, id);
```

`store.TaskEvent{ID, TaskID int64; At time.Time; Kind, Actor, Text string}`; `AddTaskEvent`, `ListTaskEvents(taskID)`.

A helper in team, `t.taskEvent(task store.Task, kind, actor, text string)`: cuts the text to 200 characters (with "..."),
saves it, does not emit separately (the existing `task` event reloads the UI). Errors are logged, they do not stop the flow.

### Where they are recorded (the texts, in English)

- **created:** "Created by <Lead>" (create_task) / "Created by you" (from the board).
- **assigned:** "Assigned to <Agent>" (on creation and on reassignment from the board or through stages).
- **started:** "<Agent> started working" (the scheduler moves the task to In progress).
- **reported:** "<Agent> reported it done" (report_done; the report stays in `result`).
- **approved / rejected:** "<Reviewer> approved" / "<Reviewer> rejected: <feedback>".
- **accepted / sent_back:** "<Lead> accepted" / "<Lead> sent it back: <feedback>".
- **blocked:** "Blocked after 3 send-backs" (or the real reason from the code).
- **user_accepted / unblocked:** "You accepted" / "You unblocked it" / "You sent it back: <feedback>" (the decisions from the board).
- **stage:** "Moved to stage <Name>".
- **asked / answered:** "<Agent> asked you: <question>" / "You answered" / "You dismissed the question".
- **waiting_subtasks:** "Waiting for subtasks T-4, T-5" (the sub-lead stopped with open sub-tasks).
- **nudged / requeued:** "Foreman nudged <Agent>" / "Foreman requeued it" (the detector).
- **failed:** "<Agent>'s run failed: <short error>".

Old tasks (without events): the API returns a synthetic `created` event with the task's `created_at` and the
text "Created" (not saved).

### API

`GET /api/tasks/{id}` -> `{task, events, assignee, stage}`: the task (with `result`), the events (oldest first),
the assignee's and the stage's name. 404 if missing.

## UI

- **The card on the board:** compact (no `<details>`): ref + title, the agent, the existing labels (Blocked, stuck,
  "with <lead>"), plus a description line (at most 2 rows, CSS line-clamp) if there is one. Click/Enter -> modal.
- **The modal** (new component `task-modal.js`): dark overlay, centered window, internal scroll; it closes with Esc,
  a click on the overlay, ×. Content:
  - header: "T-2 · <title>", a pill with the status, the agent (avatar + name), the stage / "with <lead>";
  - **Description** (or "No description.");
  - **Feedback** only if there is any;
  - **History**: the list of events (time, text), newest at the bottom;
  - **Show report**: a button that expands `result` (hidden by default; missing if `result` is empty);
  - today's actions moved here: Accept / Send back (when the user decides; Send back asks for feedback in a
    textarea), Accept / Unblock (blocked), Assignee select (queued/blocked), Nudge (if the task is `stuck`).
- **The address:** `#/p/<id>/tasks/<taskId>` opens the modal; closing goes back to `#/p/<id>/tasks`; a refresh keeps the
  modal; Back closes it.
- **Live:** on the project's SSE events, the open modal reloads its data (GET task); a textarea the
  user is typing in (feedback) is not lost (only the data areas are updated, not the action form, when the
  state has not changed).

## Tests

- store: AddTaskEvent / ListTaskEvents, cascade on task deletion.
- team: one test per path (create, assign, start, report, approve, reject, accept, send_back, blocked, user decide,
  unblock, stage, ask/answer/dismiss, waiting_subtasks, nudge/requeue, failed) that checks the event.
- web: `GET /api/tasks/{id}` (events, synthetic for an old task, 404).
- Browser: compact card, modal, history, Show report, actions from the modal, Esc, refresh on the link, live update.

## Out of scope

- Editing the title/description from the modal.
- Retroactive history for old tasks (only the synthetic event).
