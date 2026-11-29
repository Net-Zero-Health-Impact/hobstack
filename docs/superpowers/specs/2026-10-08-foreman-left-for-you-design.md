# Foreman: "Left for you" (what the user still has to fill in after a task)

Date: 2026-10-08
Status: implemented (2026-10-08).

## Goal

An agent finishes a task, but some values it has no way of knowing: the company name, the registration number, a contact
e-mail. Today it either asks (`ask_user`, one question at a time, the task waits), or puts `[TODO]` in the code and
mentions it in the report, where it gets lost. "Left for you" is a short list, tied to the task, that the user
fills in when they have the information, without blocking the work already done.

Out of scope: typed forms (number, date), attachments on each item, lists that fill themselves in
from other tasks.

## Concept

- At `report_done` the agent can send `left_for_user: ["Company name", "Registration number", ...]` (max 10
  items, each max 200 characters).
- The task moves on normally (review, decision), but gets a list of open items. As long as the list has
  open items, the task appears in "Needs you" as "TO FILL IN · N" (mockup 14) and the card says "Waiting on you".
- The user answers in the task's comments (mockup 15: "Answer in the comments below"). The answer reaches the
  agent that worked on the task (an undelivered note, it wakes it up); the agent updates the code and ticks the items with a new
  tool `tick_left_for_user(task, items)`. The user can also tick on their own (e.g. they filled it in in the code).
- When all items are ticked, the task leaves "Needs you". If the task was already Done, it stays Done.

## Data

```
task_todos
  id, task_id, position, text, done_at (NULL = open), done_by ("You" or the agent's name), created_at
```

Comments are `task_events` with `kind = comment` (decided at plan time: no separate table).
`task_events` gets `left_for_user`, `todo_done`, `todo_reopened`, `comment` (history and the Activity tab). `todo_done` is written
when the agent (tick_left_for_user) or the user ticks; `todo_reopened` when the user unticks. The user's comment
reaches the agent that left the items (the actor of the last `left_for_user`, if it still exists; otherwise the assignee),
not necessarily the current assignee (in stages the assignee moves). Its message and the tool answers list the open
items with numbers; the lead does not get a note for comments.

## MCP

- `report_done(..., left_for_user?: string[])`: the items are saved; the answer says
  `3 items left for the user; they answer in the task's comments.`
- `tick_left_for_user(task: "T-124", items: [1, 3])`: only the task's assignee (or the one who reported); ticks.
- `comment_task(task, text)`: the agent answers in the comments (as in mockup 15, "Canvas · 10:16").
- Prompt: agents use `left_for_user` only for values they cannot find out from the repo or the brief, not as a
  replacement for `ask_user` when the work cannot continue.

## UI

- Board, "Needs you" column: the "TO FILL IN · 3" card, the title, the first line of the report, T-<nr>, the agent, "Fill in".
- Task modal: the "Left for you" box at the top (checklist, "1 of 3"), "Report from <agent>", then "Comments" with
  the "Reply to <agent>..." field. In the right column: Status "Waiting on you · 1 of 3".
- Project list: the open items go into "N need you".

## Steps

1. Migration + store (`task_todos`, `task_comments`) + API (GET/POST comments, POST todo tick).
2. MCP: `left_for_user` on `report_done`, `tick_left_for_user`, `comment_task`; prompt texts.
3. UI: the modal box, the comments, the card in "Needs you".
