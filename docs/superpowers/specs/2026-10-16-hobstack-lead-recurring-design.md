# HobStack: the lead manages recurring tasks

Date: 2026-10-16
Status: design approved in chat.

## Purpose

The user can ask a lead (or a root) in chat to create, change, pause or delete a
recurring task ("run the tests every weekday at 09:00", "move the morning check to 10", "stop the daily report").
The lead does it through MCP tools, in the user's place. The resulting task is an ordinary one (spec
docs/superpowers/specs/2026-10-03-foreman-recurring-tasks-design.md): same schedule, same scheduler, the occurrences
go through the path of tasks created by the user (the user decides, or auto-accept).

Base rule: **the lead changes recurring tasks only when asked**. The application enforces it, not the prompt.

Out of scope: the lead does not propose recurring tasks through "Needs you" (no approval; an idea is proposed in chat),
does not run a task now ("Run now" stays in the UI), the occurrences do not report to the lead, no separate limit on the count.

## Who gets the tools

Agents with `mcp.Caller.CanAddAgents` (leads and roots, computed in `team/run.go` as `isLead || roles.IsRoot`), in
`toolsFor` (`internal/mcp/tools.go`), the `recurringTools` list:

- `list_recurring`, `create_recurring`, `update_recurring`, `delete_recurring`.

The tools are always given to these agents (the list is fixed when the run starts); the "only on request" rule is checked at
the call. At the call, the role is checked again from the database (`canAddAgents(caller, agents)` from `team/agents.go`), as for
`add_agent`: an agent that is no longer a lead / root gets an error.

## The "only on request" rule

`list_recurring` works any time (it only reads).

`create_recurring`, `update_recurring`, `delete_recurring` work only if the caller's run started from a message of the
user in chat: `t.requestOf(c.AgentID, c.RunID)` finds the message (the same check as `add_agent`). Full
autonomy does **not** bypass the rule. Otherwise, an error for the agent:

> Only when the user asks for it in chat. Suggest it to the user in your reply instead.

This excludes runs on a task, notifications, comments, questions from linked projects and runs started by the
scheduler.

## What the lead can touch

The **assignee** of a task created or changed by the lead (the lead's "zone"):

- the lead itself;
- an agent in its direct team (`ParentID` = the lead);
- for a root, in a project with stages: also "first stage" (`assignee` = `"first stage"`, i.e. `AssigneeID` 0).

On top of that, the current rules from `team.checkRecurring` / `checkAssignee` apply (agent in the project, linked, not
reviewer-only etc.), with no copy of them.

**Which tasks it can change / delete**: only those whose current assignee is in the lead's zone (for a root, also those with no
assignee). Otherwise: `R-<id> belongs to another team; ask the user to change it in the Recurring panel.` It does not matter who
created the task (those created by the user can also be changed, if the user asks for it).

## Tools

Tasks are called `R-<id>` in the texts for the agent (the id from `recurring_tasks`); the arguments accept `"R-3"` or `"3"`.

### `list_recurring`

No arguments. Text, one line per task of the project, in the order of `ListRecurring`:

```
R-3 "Run the tests" — Weekdays at 09:00 — Ana — on — next Mon 09:00 — auto-accept — created by Lead
R-5 "Weekly report" — Mon at 10:00 — first stage — paused — Skipped at 10:00: T-12 still open
```

Fields: id, title, `schedule.Spec.String()`, the assignee (name / "first stage" / "nobody"), on / paused, next run
(only when on; local time, as in the UI), "auto-accept" if checked, `last_note` if not empty, "created by <agent>"
if `created_by` is set. With no tasks: `No recurring tasks in this project.`

### `create_recurring`

| field         | required | rules                                                                           |
|---------------|----------|---------------------------------------------------------------------------------|
| `title`       | yes      | trim, 1..200 characters (as in the UI)                                          |
| `description` | no       | trim, max 10000 characters (as in the UI)                                       |
| `assignee`    | no       | the agent's name (NOCASE) or `"first stage"`; default the lead itself            |
| `schedule`    | yes      | object: `kind` (`every_hours` / `daily` / `weekly`), `every_hours`, `at` "HH:MM", `weekdays` |
| `auto_accept` | no       | default false                                                                   |

`weekdays`: a list of days `["mon","tue",...]` (case-insensitive, and the full names "monday"), converted to a mask
(`1<<time.Weekday`); duplicates ignored; an unknown day = error. Schedule validation: `schedule.Spec.Validate`.

The task is created on (`Enabled` true) through `team.CreateRecurring`, with `CreatedBy` = the lead. Response:
`Created R-7 "Run the tests": Weekdays at 09:00, next run Mon 09:00, done by Ana. Each run is a task on the board that the
user accepts (or auto-accepted).`

The trim and the length limits (title required, 200 / 10000) move from `web/api_recurring.go` (`recurringInput`) to
`team.checkRecurring`, so that there are not two copies; the errors stay `RecurringError` (400 in the API, clear text for the agent).

### `update_recurring`

`id` required; the rest optional, only what changes: `title`, `description`, `assignee`, `schedule` (the whole object,
replaces the schedule), `auto_accept`, `enabled` (false = pause, true = resume). It starts from the current task, applies
the given fields and calls `team.UpdateRecurring` (which recomputes the next run when the schedule changes
or on resume, as now). With no field to change: error `nothing to change`. Response: the new state, as a line
from `list_recurring`, preceded by `Updated`.

The zone is checked both for the old assignee (what it can change) and for the new one (where it can move it).

### `delete_recurring`

`id` required. `team.DeleteRecurring`; the tasks already created stay (as now, `recurring_id` becomes NULL). Response:
`Deleted R-7 "Run the tests". Tasks it already created stay on the board.`

## Store

Migration 032:

```sql
-- the agent that created the task at the user's request (NULL = the user)
ALTER TABLE recurring_tasks ADD COLUMN created_by INTEGER REFERENCES agents(id) ON DELETE SET NULL;
```

`store.RecurringTask.CreatedBy *int64` (`json:"createdBy"`), in `recurringCols` / `scanRecurring` / `CreateRecurring`.
`SaveRecurring` does not change it. `team.RecurringInput` gets `CreatedBy *int64`, used only by `CreateRecurring`.

## MCP

- `mcp.Backend` gets `ListRecurring(c)`, `CreateRecurring(c, in RecurringInput)`, `UpdateRecurring(c, in
  RecurringUpdate)`, `DeleteRecurring(c, id string)`; the input types are in the `mcp` package (like `AddAgentInput`),
  with the optional fields as pointers in `RecurringUpdate`. The wrappers in `draft` / `setup` embed `mcp.Backend`,
  so they do not change.
- `server.go`: the new cases in `callTool`, argument decoding.
- The implementation in `internal/team/recurring_tools.go` (new file), next to `recurring.go`.

## UI

The Recurring panel (the task row): "Created by <agent>" next to the schedule, when the task has a creator. `recurringView` from
`web/api_recurring.go` gets `createdByName` (the name from `GetAgent`; deleted agent = `created_by` NULL = nothing). Changes
made by the lead arrive live through the existing `recurring` event (`t.emit`).

## Tests

- `team`: create / update / delete refused without a message from the user (and with Full autonomy), accepted with a message;
  the zone (itself, direct team, another agent refused, "first stage" only for a root with stages); update / delete refused
  on another team's tasks; `weekdays` from names; partial update keeps the rest; `enabled` false / true; `CreatedBy`
  saved; an agent that is no longer a lead gets an error.
- `mcp`: the tools appear for lead and root, not for worker / reviewer / analyst; argument decoding.
- `store`: the migration, `CreatedBy` read and written.
- `web`: `createdByName` in `recurring` from `GET /api/projects/{id}`; the limits moved to `team` still answer 400;
  the label checked with headless Chrome.
