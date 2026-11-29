# Foreman: Flow, a task's path from start to finish

Date: 2026-10-03
Status: design approved in chat.

## Goal

For any task, the user sees its whole path: who asked, who created the task and to whom they gave it, how a
sub-lead split it into sub-tasks, who checked it and who accepted it, with the times. The view is a tree with a timeline: each
task is a node with its steps in order, and the sub-tasks appear indented where they were created. From any node of the
tree (and from a sub-task) the whole tree is visible, from the root.

Out of scope: an overview page with all the flows of the project, the sequence diagram, the text
said by agents in runs (it stays in the Conversation tab), the retroactive filling of the "requested" step for old
tasks.

## Data

The steps are the events from `task_events` (the same as in History, with `to_actor` and `body`). The existing types:
`created, assigned, started, stage, waiting_subtasks, requeued, reported, approved, rejected, accepted, user_accepted,
sent_back, blocked, unblocked, failed, asked, answered, denied, nudged`. No tables or columns are added.

### The new `requested` step (where it started)

Today, a task created by an agent from a user message in chat does not keep the link to the message. The solution, with no
schema change:

- `activeRun` (internal/team/team.go) gets `request string`: the text of the last user message
  (`Author == store.AuthorUser`) delivered when the run started. It is filled in where the notification/chat run takes the
  undelivered messages (`Undelivered` + `delivered` in internal/team/reconcile.go). Task runs do not have it.
- `CreateTask` (the MCP tool `create_task`, internal/team/tools.go): if the caller's run (`c.RunID`) is active, has no
  task (`c.TaskID == 0`) and has `request != ""`, after the "created" event a `requested` event is added
  with `Actor = "You"`, `To` = the calling agent's name, `Text = "Asked in chat"`, `Body` = the message (cut like
  any body, `maxEventBody`). The event's time is the message's time (`Message.CreatedAt`), so in the timeline it appears
  before "created".
- Tasks created from the board already have "Created by you"; old tasks stay without `requested`.

## API

`GET /api/tasks/{id}/flow` -> 200:

```json
{
  "focusId": 8,
  "root": {
    "id": 7, "number": 7, "title": "Share button on cards", "status": "done",
    "assignee": "Beacon", "createdAt": "...", "doneAt": "..." ,
    "steps": [ { "at": "...", "kind": "created", "actor": "Foreman", "to": "Beacon", "text": "Created by Foreman", "body": "" } ],
    "children": [ { "...": "same format, recursive" } ]
  }
}
```

- Root: go up through `parent_task_id` from the requested task to a task without a parent; guard against cycles (a
  task already seen stops the climb, and the last valid task becomes the root). A deleted parent stops the climb the same way.
- Children: `store.Subtasks(parentID)` (by number), recursive, with the same guard.
- `steps`: `ListTaskEvents` in `at` order (and by id on a tie). A task without any events gets a synthetic
  step `{kind: "created", text: "Created", at: createdAt}`, as in `getTask`.
- `assignee`: the name of the assigned agent ("" if it no longer exists).
- `doneAt`: the moment of the last `accepted` or `user_accepted` step, only if the task is Done; otherwise `null`.
- Nonexistent task -> 404 (like `getTask`).
- The tree construction is a separately testable function in internal/web (or store), without HTTP.

## UI

- **The "Flow" tab** in the task modal, the fourth (Conversation / History / Changes / Flow), the same tab pattern
  (`role="tab"`, `aria-selected`, `aria-controls`). The data is requested only while the tab is open and requested again on every
  `refresh` of the modal (the project's SSE events), with the same stale-response guard (`seq`) as in Changes.
- New file `internal/web/static/js/flow.js`: `flowView({ projectId })` -> `{ el, show(data), error(msg) }`
  (`focusId` comes from the response), in the style of `changes.js`.
- **A task's node**:
  - header: `T-7 · title`, the status pill (the same labels as in the modal), the assignee, and at the end the duration
    `Done · 42m` (from `createdAt` to `doneAt`; under an hour in minutes, then `2h 05m`, over a day `3d 4h`);
  - another task's header is a link `#/p/<project>/tasks/<id>` (the modal moves to it); the node of the current
    task (`focusId`) is not clickable and has the `--amber` border;
  - the steps, in order: time (`HH:MM`; another day: `Sep 30 14:02`), `Actor → Recipient` (or just the actor when `to` is empty),
    the text;
  - a step with `body` has a `Show` / `Hide` button; the text is rendered with `renderMarkdown` from `md.js`; the
    open/closed state (key: task id + at + kind) is kept across refreshes;
  - the sub-tasks are indented nodes, with a vertical line on the left, interleaved in the parent's steps by the time
    of their "created" event (order: step or child, ascending by time).
- **Colors** (only existing tokens): `accepted`, `user_accepted`, `approved` with `--green`; `sent_back`, `rejected`,
  `blocked`, `failed` with `--red`; `asked` with `--amber`; `requested` with the text in `--soft` and the label "asked in chat".
- The `requested` step also appears in the Conversation tab, as a "You → <lead>" bubble, because it has `body`.
- **No delegation** (root without children): the steps, plus the hint "No delegation: this task was done by one agent."
- **Narrow width**: the indentation drops to 12px per level, the text wraps onto lines; the page does not scroll horizontally.
- All the text coming from agents goes through `el()` / `renderMarkdown` (never HTML).

## Errors and edge cases

- Deleted task in the tree: it does not appear (the tree is built from what exists).
- Cycle in `parent_task_id`: the guard stops the climb / descent; no loop is entered.
- Error on the request: the message appears in the tab (as in Changes); on refresh it tries again.
- The run ended before `create_task` (does not happen: the tool runs during the run): no `requested`.
- Several user messages delivered in the same run: the last one is kept.

## Tests

- Web/store: a 3 level tree requested from a sub-task (correct root, `focusId`, children in order, steps with
  actor/to/text/body, `doneAt` only on Done), old task without events (synthetic step), cycle in `parent_task_id`
  (no loop), 404.
- Team: chat run of the root with a user message that does `create_task` -> `requested` event with
  the message's text and time; task run (sub-lead) that does `create_task` -> no `requested`; chat run without a
  user message (only notes) -> no `requested`.
- UI: screenshots in headless Chrome on a copy of the database (the real tree T-7/T-8 from Luxury Motors), opened
  from the root and from a sub-task, one step expanded, width 390px with no horizontal scroll.
