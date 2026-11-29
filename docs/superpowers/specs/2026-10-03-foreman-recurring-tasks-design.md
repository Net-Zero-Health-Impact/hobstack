# Foreman: recurring tasks

Date: 2026-10-03
Status: design approved in chat.

## Goal

The user defines, per project, tasks that are created on their own on a schedule (e.g. "Weekdays at 09:00: run the
tests and report what is broken"). Each occurrence is an ordinary task on the board, created the same way as the new
task button (`team.UserCreateTask`): the same agent or the first stage, the same conversation, history and Changes tab.
The mechanism is generic (checks, maintenance with code, reports), not optimized for a particular case.

Out of scope: cron expressions, running without Foreman started (cron/launchd, "service install" is another sub-project),
multiple tasks for missed runs, a separate run history (the last task and the last message are enough).

## Schedule

Three types, the machine's local time (`time.Local`):

| kind          | fields                  | displayed text            |
|---------------|-------------------------|---------------------------|
| `every_hours` | `every_hours` 1..24     | "Every 3 hours"           |
| `daily`       | `at` "HH:MM"            | "Daily at 09:00"          |
| `weekly`      | `at`, `weekdays` (mask) | "Weekdays at 09:00", "Mon, Wed, Fri at 09:00" |

`weekdays`: the bit `1<<time.Weekday` (Sunday = bit 0). Mask 0 is invalid. The text: Mon-Fri = "Weekdays", Sat+Sun =
"Weekends", all 7 = "Every day", otherwise the days in the order Mon..Sun.

A pure function, in the new package `internal/schedule`:

```go
type Spec struct {
    Kind       string // "every_hours", "daily", "weekly"
    EveryHours int
    At         string // "HH:MM", 24h
    Weekdays   int    // mask
}
func (s Spec) Validate() error
func (s Spec) Next(after time.Time) time.Time // the first moment strictly after `after`
func (s Spec) String() string                 // the displayed text
```

- `every_hours`: `after` + N hours, aligned to the whole hour (minute 0). E.g. N=3, after=10:20 -> 13:00.
- `daily` / `weekly`: the next allowed day (including today, if the time has not passed), at `At`, built with `time.Date`
  in `time.Local`. At the switch to summer time, a nonexistent hour (02:30) becomes whatever `time.Date` normalizes (03:30);
  at the switch back, a doubled hour runs only once (the first).
- `Validate`: known kind; `EveryHours` 1..24 for `every_hours`; a valid `At` "HH:MM" for `daily`/`weekly`;
  `Weekdays` 1..127 for `weekly`. Errors in English ("time must be HH:MM").

## Store

Migration 014:

```sql
-- tasks that create tasks on their own on a schedule
CREATE TABLE recurring_tasks (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  assignee_id INTEGER REFERENCES agents(id) ON DELETE SET NULL, -- NULL = the first stage (only with stages)
  kind        TEXT NOT NULL,              -- every_hours, daily, weekly
  every_hours INTEGER NOT NULL DEFAULT 0,
  at          TEXT NOT NULL DEFAULT '',   -- HH:MM, local time
  weekdays    INTEGER NOT NULL DEFAULT 0, -- mask, the bit 1<<time.Weekday
  auto_accept INTEGER NOT NULL DEFAULT 0,
  enabled     INTEGER NOT NULL DEFAULT 1,
  next_run_at TEXT NOT NULL,              -- RFC3339, UTC
  last_run_at TEXT,                       -- the last attempt (created, skipped or error)
  last_task_id INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  last_note   TEXT NOT NULL DEFAULT '',   -- "Skipped at 09:00: T-12 still open", the error, or ''
  created_at  TEXT NOT NULL
);
CREATE INDEX recurring_tasks_project ON recurring_tasks(project_id, id);

ALTER TABLE tasks ADD COLUMN recurring_id INTEGER REFERENCES recurring_tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN auto_accept INTEGER NOT NULL DEFAULT 0;
```

`assignee_id` with `ON DELETE SET NULL`: a deleted agent leaves the task without an assignee; the scheduler turns it off (see
Errors). Without stages, `NULL` always means "deleted assignee".

`store.RecurringTask{ID, ProjectID int64; Title, Description string; AssigneeID *int64; Schedule schedule.Spec;
AutoAccept, Enabled bool; NextRunAt time.Time; LastRunAt *time.Time; LastTaskID *int64; LastNote string;
CreatedAt time.Time}`; `Task` gets `RecurringID *int64` and `AutoAccept bool` (and in `taskCols`).

Functions: `CreateRecurring(*RecurringTask) error`, `GetRecurring(id)`, `SaveRecurring(*RecurringTask) error`,
`DeleteRecurring(id) error`, `ListRecurring(projectID) ([]RecurringTask, error)` (by id, non-nil),
`DueRecurring(now time.Time) ([]RecurringTask, error)` (enabled and `next_run_at <= now`, all projects, by
`next_run_at`).

## Team

`UserCreateTask` gets options for recurring tasks without changing its existing callers:
`userCreateTask(projectID, title, description, agentID, recurringID *int64, autoAccept bool)`, and
`UserCreateTask` calls it with `nil, false`. The "created" event stays "Created by you" for tasks from the board;
for a recurring task the text is `Created by recurring task "<title>"` (actor still "You").

### Scheduler

`Run` (internal/team/reconcile.go) already has a 1-minute ticker for `CheckStuck`; on the same tick `RunDue(t.now())` is also called.
In addition, `RunDue` is called once when `Run` starts, before the loop (the runs missed while Foreman was
closed appear immediately, not after a minute).

`RunDue(now)`, under `t.work` only while it creates a task (like `UserCreateTask`): for each task from `DueRecurring(now)`:

1. **Overlap**: if `last_task_id` exists and the task is not Done, nothing is created;
   `last_note = "Skipped at HH:MM: T-12 still open"`.
2. **No assignee** (`assignee_id` NULL and the project has no stages): `enabled = false`,
   `last_note = "Turned off: choose an agent (no assignee and the project has no stages)"`.
3. Otherwise `userCreateTask(..., &r.ID, r.AutoAccept)`; on success `last_task_id` = the new task, `last_note = ""`;
   on error `last_note` = the error message (no retry until the next hour).
4. Always: `last_run_at = now`, `next_run_at = Spec.Next(now)`, `SaveRecurring`, SSE event `recurring`.

Because `next_run_at` is computed from `now`, however many runs were missed while Foreman was closed, only a single
task is created at startup. If the team is paused (as it is at startup), the task stays in Queued until Start team, like any
task from the board.

`RunNow(id)`: the same steps 1-3 for a single task, but without moving `next_run_at`; on overlap it returns
the error `"T-12 is still open"` (400) instead of writing the note.

On create and on edit (schedule changed, or re-enabled) `next_run_at = Spec.Next(now)`.

### Auto-accept

A task with `AutoAccept` goes through the normal flow (the assignee's reviewer, if it has one, checks first). Only
the places where today a `ByUser` task would reach the user's decision change; there, with `AutoAccept`, the task goes straight to
Done with `markDone` + `autoAccepted(task, "Accepted automatically (recurring task)")`, as in autonomous mode:

- `toReview`, the case `!hasWho && task.ByUser` (an agent without a reviewer reports);
- `review_approve`, the case `task.ByUser && !autonomous` (the reviewer approved);
- after the last stage, when there is no decider (`!ok`);
- `toReview`, the branch with stages (a task from a stage finished without a report), when there is no decider.

The questions (`ask_user`), the access requests, the blocked tasks and the blocked-task detector go as today.
The sub-tasks created by a lead from a recurring task do not inherit `auto_accept`: the lead decides them.

## API

- The list comes in the project's detail (`GET /api/projects/{id}`), the key `recurring: [view]`, like the stages; the
  existing SSE reloads it.
- `POST /api/projects/{id}/recurring` (body: title, description, assigneeId (0 = first stage),
  schedule: {kind, everyHours, at, weekdays}, autoAccept, enabled) -> 201 view
- `PUT /api/recurring/{id}` (the same body) -> view
- `DELETE /api/recurring/{id}` -> 204
- `POST /api/recurring/{id}/run` -> 201 task created

`view` = the task's fields (the schedule in `schedule: {kind, everyHours, at, weekdays}`) plus `scheduleText` (from `Spec.String()`), `lastTask` (`{id, number, status}` or null)
and `assignee` (the name, or "" for the first stage).

Validation like `createUserTask`: title required, `maxLen` title 200 / description 10000, `Spec.Validate()`,
the assignee must be an agent of the project (without stages: required). Errors are 400 with a message in English.

`GET /api/tasks/{id}` and the project's tasks already have `recurringId` and `autoAccept` through `Task`; `getTask` adds
`recurring: {id, title}` when the task still exists.

## UI

- **The Tasks tab**: a `Recurring` button next to `+ Task` and `Columns`; it opens a panel above the board, like them.
- **The list**: per task the title, the schedule ("Weekdays at 09:00"), the next run ("Today 14:00", "Tomorrow 09:00",
  "Oct 6 09:00"; "Off" when it is stopped), the assignee, a link to the last task (`T-12 · Done`) and `last_note` (dimmed; red
  for errors). Actions: on/off toggle, `Run now`, `Edit`, `Delete` (with confirm). Empty list: a hint and the button
  `New recurring task`.
- **Form** (in the same panel): Title, Description, Agent (select as on new task; with stages, the first option
  "First free agent in <stage>"), Schedule (radio: "Every N hours" with a number 1-24, "Daily at" with `<input type=time>`,
  "Weekly on" with 7 toggle buttons Mon..Sun and the time), a checkbox "Accept automatically when done" with the hint
  "Skips your Accept / Send back. Questions and blocked tasks still reach you."
- **Board**: the card of a task with `recurringId` has a small `↻` next to the number (`title="From a recurring task"`).
- **Task modal**: under the meta, "From recurring: <title>" (closes the modal and opens the Recurring panel), when `recurring` exists.
- The SSE event `recurring` reloads the project (like any event); the list in the panel is redrawn, the open form is not.

## Errors and edge cases

- Deleted assignee: the task stops at the next run, with a note; on edit another agent can be chosen and it can be restarted.
- Deleted project: the tasks disappear (`ON DELETE CASCADE`).
- Deleted task: the tasks created remain; `recurring_id` becomes NULL (the `↻` disappears), `auto_accept` remains.
- The system clock moved back: `next_run_at` stays in the future and it waits; moved forward: a single run.
- An error on one task does not stop the others in the same round; it is logged and ends up in `last_note`.

Known edge cases:

- A deleted assignee in a project WITH stages sends the task to the first stage (`ON DELETE SET NULL`; `DeleteAgent` refuses agents with tasks, so only before the first run).
- With stages, a worker that finishes a non-final stage without `report_done` gets auto-accept (as with full autonomy), skipping the following stages.
- System clock moved back after it had been far ahead: `next_run_at` stays in the future until then (stop/start recomputes it).
- Changing the system's time zone requires restarting Foreman (Go reads `time.Local` at startup).

## Tests

- `internal/schedule`: a table for `Next` (every_hours across midnight and alignment, daily before/after the time,
  weekly with different masks and the weekend, summer time in Europe/Bucharest with `time.LoadLocation`) and
  `String`, `Validate`.
- Store: CRUD, `DueRecurring` (enabled, the order), `ON DELETE` on agent / task / project, the new columns in `tasks`.
- Team (clock injected through `t.now`, the existing fake from `fake_test.go`): creation on time, missed run -> a single
  task, overlap -> note, deleted assignee -> stopped, error -> note and `next_run_at` moved, `RunNow` with overlap,
  auto-accept on the three paths (without reviewer, with reviewer, with stages) and without auto-accept -> waits for the user.
- Web: validation (title, schedule, assignee), CRUD, `run`, `getTask` with `recurring`.
- UI: check with screenshots in headless Chrome (list, form, `↻` on the card).
