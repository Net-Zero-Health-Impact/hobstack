# Foreman: the conversation on a task (how the agents coordinated)

Date: 2026-10-01
Status: design approved in chat (the direction); the storage detail was chosen when writing the spec.

## Goal

In a task's modal, the user sees how the agents coordinated on that task: the lead's brief, what the
agent said in each run, the report, the reviewer's / lead's feedback, the questions to the user and the answers,
Foreman's nudges. Like a chat between agents, with the full text, live.

## Why not from the thread notes

The notes (`messages`, kind `event`) are written per recipient (the same communication appears twice, with different texts)
and are short ("Reported T-1"). The full text exists at the points where the task's history is already written
(`task_events`, the task modal). So we extend `task_events`.

## Backend

### Storage

Migration 012:

```sql
ALTER TABLE task_events ADD COLUMN to_actor TEXT NOT NULL DEFAULT ''; -- the recipient: agent, "You", "" = nobody in particular
ALTER TABLE task_events ADD COLUMN body     TEXT NOT NULL DEFAULT ''; -- the full text of the communication ('' = history only)
```

`store.TaskEvent` gets `To string` (JSON `to`) and `Body string` (JSON `body`). `AddTaskEvent` writes them. `body` is
limited to 20000 runes (cut with " [...]").

New team helper: `t.taskMsg(task, kind, from, to, text, body string)`: like `taskEvent` (short text for History,
cut at 200), plus `to` and the full `body`. `taskEvent` stays for events without content.

### What becomes communication (body filled in)

| Moment | kind | from -> to | body |
|---|---|---|---|
| create_task (lead) | created | lead -> assignee (or "" if it is in a stage's queue) | the title + "\n\n" + the description |
| task created from the board | created | You -> assignee | the title + the description |
| report_done / finished without a report | reported | assignee -> reviewer or decider (or "You") | the report (`task.Result` at that moment) |
| review_approve | approved | reviewer -> decider | the reviewer's note if there is one, otherwise "Approved" |
| review_reject | rejected | reviewer -> assignee | the feedback |
| accept_task | accepted | lead -> assignee | the lead's note if there is one, otherwise "Accepted" |
| send_back (lead, including on Blocked in autonomy) | sent_back | lead -> assignee | the feedback |
| the user's decision from the board | user_accepted / sent_back | You -> assignee | "Accepted" / the feedback |
| ask_user with a task | asked | assignee -> You | the question (+ the options on lines "- ...") |
| answer to a question | answered | You -> assignee | the answer (or "Dismissed") |
| nudge on a task (decision) | nudged | Foreman -> the nudged agent | the text of the nudge note |

The other events (assigned, started, stage, blocked, requeued, waiting_subtasks, failed, denied) stay only in
History (empty body).

### The agents' replies from runs

The agents' messages (`messages` with `kind = msg`, `author` = the agent's name, `run_id` set) from a run with
`runs.task_id = task` are also part of the conversation: "what the agent said" at the end of the run.
`store.ListTaskRunMessages(taskID) ([]Message, error)`: join `messages` x `runs` on `run_id`, filtered on `task_id`,
only `kind = 'msg'` and `author != 'user'`, ordered by id. It also works for old tasks (the data already exists).

### API

`GET /api/tasks/{id}` additionally gets `conversation`: the merged list sorted by time (then by type, events
before messages on a tie) with elements:

```json
{ "type": "event", "at": "...", "kind": "reported", "from": "Rook", "to": "Lead", "text": "<body>" }
{ "type": "run",   "at": "...", "from": "Rook", "text": "<the agent's message>", "runId": "..." }
```

Only events with a non-empty `body` go in. The list is always non-nil. Plus `working: "<Agent>"` if the assignee currently has an
active run on this task (otherwise "").

## UI (task modal)

- Two tabs under the description: **Conversation** and **History**. Conversation by default when it has elements, otherwise History.
  The chosen tab is kept across live reloads (SSE) while the modal is open.
- **Conversation**: bubbles like in the chat; header "Lead → Rook · 12:04" (the sender's avatar; "You" and "Foreman" with
  their avatars); the full text, with `white-space: pre-wrap`. Messages from runs: header "Rook · 12:05" with no arrow
  (it is what the agent said). The user's ("You") bubbles aligned to the right, the rest to the left. Long texts (> 600
  characters) are shown shortened with "Show more".
- If `working` is set: a row at the end "Rook is working on it…" with a "Watch live" link to
  `#/p/<id>/team/<agentId>` (the agent's chat, where the live output is visible).
- Old task with no stored conversation: Conversation shows only the replies from runs (if any) or
  "No conversation recorded for this task."
- Live: on the project's SSE events, the modal reloads the data (as today); the conversation is redrawn only if the number of
  elements or `working` changed, so that an open scroll position and "Show more" are not lost.

## Tests

- store: the migration (user_version 12), `AddTaskEvent` with `To`/`Body` (and the cut at 20000), `ListTaskRunMessages`
  (only the agent's messages from the task's runs, not from other tasks, not the user's).
- team: one test per row of the table (create from MCP and from the board, report, approve, reject, accept, send_back,
  the user's decision, ask/answer, nudge) that checks `kind`, `from`, `to`, `body`.
- web: `conversation` (events with body + messages from runs, ordered; events without body are absent), `working`,
  old task.
- Browser: the tabs, the bubbles with arrows, You on the right, Show more, Working + Watch live, live update without losing
  the tab.

## Out of scope

- Direct messages between agents while working (a new MCP tool); it can be added later, and the messages would go into
  the same conversation.
- The run's full output (tool calls) in the modal; "Watch live" leads to the agent's chat.
- Retroactive conversation for old events (only the replies from runs appear).
