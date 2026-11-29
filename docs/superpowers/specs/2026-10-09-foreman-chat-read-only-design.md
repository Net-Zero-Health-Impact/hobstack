# Foreman: changes are made only on a task (read-only chat)

Date: 2026-10-09
Status: implemented (2026-10-09).

## The problem

In the "Mobile-API" project, the user asked the root (Atlas, with `write` + `shell`) in the chat for a change. Atlas
wrote the code directly in the chat run and only then created T-1 (tests) and T-2 (review). His work has no task: it does not show up on the
board, has no history, Changes or Flow, and Done does not pass by anyone.

Causes:
- `howSolo` says "Reply to their messages and do the requested work."; nothing asks for a task for changes.
- An agent cannot create a task for itself: `create_task` accepts only the direct team (`internal/team/tools.go`),
  and an agent without a team cannot create one at all.
- Runs without a task have the same permissions as the ones on a task.

## Decisions made with the user

- Any change in the project is made on a task. Analysis or anything else: on a task only on request, otherwise an answer in the chat.
- The rule is **enforced by the application**, not just requested in the prompt: a run without a task is read-only. Accepted cost: in the chat
  the agent cannot even run tests (for that it starts a task or the user asks for one).

Out of scope: the wizard and the draft (they already have read-only runs), the MCP servers from Library (they stay as they are),
changes in how leads decide on tasks.

## 1. Runs without a task are read-only

A run without a task = `startRun(..., taskID 0, ...)`: chat, notifications (Accept / Send back decisions, reports), comments
on tasks, answers. They all go through `notesRun` in `internal/team/reconcile.go`.

Their permissions (`prompt.Settings` receives the tools filtered by `prompt.ReadOnlyTools(tools)`):
- `write`, `shell`, `packages` disappear;
- `git` becomes `git-read`: `Bash(git status:*)`, `Bash(git diff:*)`, `Bash(git log:*)`, `Bash(git show:*)`,
  `Bash(git blame:*)` (without add / commit / checkout -b); `git-read` is an internal name, it does not show up in the UI;
- `web` stays;
- the read commands that claude allows by itself (`ls`, `cat`, `grep`, `find`... see
  `prompt.readOnlyCommands`) keep working.

Runs on a task do not change. Chat grants (`command_grants.task_id IS NULL`) no longer apply (a run without a task
gets no grants) and are no longer created.

## 2. Denials in a run without a task

In `recordDenials`, for a run without a task (`ar.taskID == 0`):
- denials on `Edit`, `Write`, `NotebookEdit` and `Bash` are intentional: they make no access requests (no cards in
  "Needs you" either). The agent learns from the turn what to do (section 4).
- the rest (e.g. `WebFetch` without the `web` tool) make requests as before.

UI: the "Allow … in this chat" button no longer appears in practice (there are no more command requests without a task); the code in
`access.js` stays for old open requests.

## 3. The MCP tool `start_task`

`mcp__team__start_task(title, description, continues?)`:
- available to any agent (with or without a team, with or without a lead) **only in runs without a task** (`Caller.TaskID == 0`);
  in a run on a task it does not appear in the tool list, and a direct call is refused ("You are already working on T-N").
- creates a task assigned to the calling agent, in Queued, without stages (even if the project has stages: it is the
  agent's own work, not the column flow); `continues` as in `create_task` (work thread);
- who decides Done:
  - the run delivered a user message from the chat (`activeRun.request != nil`; answers to questions and comments
    on tasks have `Reply` and do not count) -> `ByUser = true`: the user decides;
  - otherwise (a comment, a notification from the lead or from the team) -> the usual rule (`decider`: the lead; root ->
    the user). `CreatorID` stays empty: otherwise the agent would decide its own task.
- the "requested" step in Flow (`recordRequest`) links it to the chat message, as in `create_task`;
- in the agent's chat the note `Started T-5: <title>` appears, and in the task's history `Started by <agent>`;
- the task starts after the current run ends (reconciliation picks it up like any Queued task); the Claude session continues
  (`--resume`), so the agent has the context of the conversation.

The tool's response: `Started T-5. Stop now; the work continues in the task.`

Leads keep using `create_task` for the team and `start_task` for their own part. Limit: max 3 tasks
in progress (Queued / In progress) started with `start_task` by the same agent (anti-loop; the ones waiting for a decision do not
count); the fourth is refused with a clear message. With the team stopped, the response says the task starts at Start team.

## 4. Prompt

In the turn of every run without a task (`prompt.NotifyTurn`), a fixed line:

> This conversation is read-only: you can read and analyze, but not change files or run commands that change anything.
> When the user asks for a change, start a task (mcp__team__start_task for yourself, mcp__team__create_task for your
> team) and stop: the work continues in the task. For analysis or questions, answer here; create a task only if the user
> asks for one. If a comment on a finished task needs changes, start a follow-up task with continues set to that task.

`howSolo` becomes: "You talk directly with the user and have no team. Answer their messages; any change to the project
is done in a task you start with mcp__team__start_task."

The line is in the turn (not in the system prompt), because the system prompt is the same for runs with and without a task.

## Tests

- prompt: `ReadOnlyTools` (write/shell/packages disappear, git -> git-read, web stays); `Settings` for `git-read` has
  no `git add` / `git commit`; the notification turn contains the read-only line.
- team:
  - a chat run of an agent with `write` + `shell` has settings without `Edit`, `Write`, all of `Bash`; a run on a task has them;
  - chat grants do not enter a run without a task;
  - an `Edit` / `Bash` denial in a run without a task makes no request; `WebFetch` does;
  - `start_task` from a chat run: Queued task for the agent, `ByUser`, the "requested" step, the note in the chat;
    from a run on a task: refused; the fourth open task: refused; in a project with stages: without a stage.
- mcp: `start_task` in the list only for `TaskID == 0`.
