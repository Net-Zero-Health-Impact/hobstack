# Foreman: "Full autonomy" mode and the "Access needed" notifications

Date: 2026-10-01
Status: design approved in chat.

## Goal

1. A project can run without the user: agents don't ask questions, and the decisions that would have reached the user are made by
   the root lead.
2. In all modes, when an agent was denied a tool (missing permission), the user finds out from "Needs you" and
   can grant access with one click (Shell).

## 1. The switch

- New column `projects.autonomy INTEGER NOT NULL DEFAULT 0` (migration 010, together with `tasks.escalated INTEGER NOT NULL DEFAULT 0` and the table below). `store.Project.Autonomy bool`
  (JSON `autonomy`), read and written like the other fields (create/update project, `GET /api/projects/{id}`).
- UI, Project instructions: the "Full autonomy" checkbox with the explanation "Agents don't ask you questions; the root lead decides
  what you would decide. You still get access requests."
- Board: next to the project name, an "Autonomous" pill when on; the card in Projects likewise.
- The switch change is taken into account from each agent's next run (the prompt is rebuilt; the prompt's hash
  changes, as already happens when editing the instructions).

## 2. Agents in autonomous mode

- `prompt.System`: if `p.Autonomy`, instead of `howAsk` / `howAskWait` it includes:
  `Full autonomy is on: the user will not answer questions. Make reasonable decisions yourself and state your assumptions in your report.`
  Any other mention of `ask_user` in the prompt (e.g. the line "If something is unclear or blocked and only the user can
  resolve it, use mcp__team__ask_user") is removed or replaced with the same principle.
- The `ask_user` tool stays in the list (the tool list doesn't depend on the project), but in autonomous mode it creates no
  question and answers: `Full autonomy is on: the user will not answer. Decide yourself, state your assumption, and continue.`
  No other effect (the task doesn't go into waiting).
- Questions already open stay; the user can answer or close them as today.

## 3. Who decides what the user would have decided

Definition: the **root** of a task = the assignee's ancestor with no lead (going up through `parent_id`); if the assignee has no
lead, the root is the assignee itself. Helper `rootOf(agentID, agents) (store.Agent, bool)`.

In autonomous mode (the project has `Autonomy`), on top of today's rules:

- **Task created from the board (`ByUser`)**, reaching a decision (Review, lead stage): the assignee's root decides, with
  `accept_task` / `send_back`. `decider`, `canDecide`, `decisionOwner` receive the project (or the flag) and return the
  root instead of "the user". The root gets the usual "(review)" note. The buttons on the board stay
  active too (the user can decide at any time); `userDecides` from the API no longer includes these tasks.
- **The assignee is the root itself** (nobody above): when reporting, the task goes straight to Done; history
  kind `accepted`, actor `Foreman`, text `Accepted automatically (full autonomy)`; then `afterDone`.
  **Exception (2026-10-08, T-45 from Hobstack Landing):** a task created from the board (`ByUser`) doesn't go to Done by itself;
  it stays in Review and the user decides (they asked for it, so they are present). The root often answers with options
  or questions, not with finished work. Only tasks with no decider that are not from the board keep the automatic Done
  (e.g. the creator was deleted) and recurring tasks with auto-accept (helper `autoDone`).
- **Run finished without `report_done`** by an agent that could have called it (has a lead, or works in a stage): it is never
  accepted automatically, like a failed run; with no decider it stays with the user. For a root outside the stages
  the run's answer is the report (the root isn't allowed `report_done`), so the rule above applies normally.
- **Blocked task** (after `MaxSendBacks` or with no decider): instead of "The user decides", the root gets the note
  `T-N is blocked after 3 rejections or send-backs. As the root lead in full autonomy, decide: accept_task to take it as it is, or send_back with clear feedback for one more try.`
  and can call `accept_task` (already allowed on Blocked) or `send_back` on a Blocked task (new, only in autonomous mode
  and only the root). `send_back` on Blocked sets `SendBacks = MaxSendBacks - 1` (one more try) and sets the new column
  `tasks.escalated = 1`.
- **Second block** (a task with `escalated = 1` that gets blocked again, or the root is the assignee and nobody can decide):
  automatic Done, history `accepted` / `Foreman` / `Accepted automatically after repeated send-backs (full autonomy)`,
  note delivered to the root. No loop.
- The stuck-task detector works as today: `decisionOwner` returns the root, so an idle root with undone decisions
  is nudged.
- **Mode off**: everything as today. Tasks left Blocked/Review at shutdown stay with the user (buttons on the board).
- **Turning the mode on** with tasks already Blocked or in Review with the user: they are not moved retroactively; you decide them from the board
  (YAGNI). The detector catches them if the root becomes the decider.

## 4. The "Access needed" notifications (in all modes)

### Reading

`runner.tracker` reads from the `result` event the field `permission_denials`
(`[{tool_name, tool_use_id, tool_input}]`, verified with a real claude). `runner.Outcome.Denials []Denial`,
`Denial{Tool string; Detail string}`; `Detail` = a short summary of `tool_input`: `command` for Bash, `file_path`
for Edit/Write/Read, `url` for WebFetch, `query` for WebSearch, otherwise the compact JSON; cut to 120 runes.

### Saving

New table (migration 010):

```sql
CREATE TABLE access_requests (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id    INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  tool        TEXT NOT NULL,
  detail      TEXT NOT NULL DEFAULT '',
  count       INTEGER NOT NULL DEFAULT 1,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  dismissed   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX access_requests_open ON access_requests(project_id, dismissed);
```

`store.AccessRequest{ID, ProjectID, AgentID int64; TaskID *int64; Tool, Detail string; Count int; CreatedAt, UpdatedAt time.Time}`.
`RecordAccessDenial(projectID, agentID int64, taskID *int64, tool, detail string) error`: if an open row exists
(`dismissed = 0`) for (agent, tool), `count++`, `detail` = the latest, `task_id` = the latest (if not nil),
`updated_at = now`; otherwise it inserts. `ListOpenAccessRequests(projectID)`, `DismissAccessRequest(id)`,
`CountOpenAccessRequests(projectID)`.

In `recordOutcome` (team), for each denial of the run (whatever the run's status): tools denied on purpose and pointless
for the user are ignored: `TaskCreate`, `TodoWrite`, `Agent`, `Task`. The rest are
recorded; denials of the same tool in the same run are counted once. If the run was on a task:
a history event kind `denied`, actor the agent, text `<Agent> was denied <Tool>: <detail>` (once per tool per run).
Then `emit(project, "access", ...)` so the UI reloads.

### API

- `GET /api/projects/{id}` -> `access: [{id, agentId, agentName, taskId, ref, tool, detail, count, updatedAt, canEnableShell}]`
  (`canEnableShell` = the tool is `Bash` and the agent doesn't have "shell" in `tools`).
- `GET /api/projects` -> `accessRequests: int` on the card.
- `POST /api/access/{id}/dismiss` -> 204.
- `POST /api/access/{id}/enable-shell` -> adds "shell" to the agent's tools (saved as when editing the agent),
  closes the row, 204; 409 if the row's tool isn't Bash.

### UI

- The "Needs you" strip: one row per open request, with the agent's avatar, `Beacon was denied Bash` + `npm test` (in
  `code`), `(3×)` if `count > 1`, `T-2` if it has a task, relative time; buttons **Enable Shell for Beacon** (only with
  `canEnableShell`), **Open Beacon** (`#/p/<id>/team/<agentId>`), **Dismiss**. The title "Needs you (N)" counts questions +
  blocked tasks + access requests; the rebuild key includes the ids and `count`.
- The card in Projects: the "N need(s) you" badge counts these too.
- The task modal: the `denied` event appears in History like any other.

## Tests

- store: the migration (user_version 10), `Autonomy` saved/read, `RecordAccessDenial` (insert, merging, new row after
  dismiss), list/count/dismiss, cascade.
- runner: the tracker reads `permission_denials` and summarizes `Detail` for Bash/Edit/another tool.
- prompt: autonomous mode doesn't mention `ask_user`, contains the autonomy phrase; normal mode unchanged.
- team: `ask_user` in autonomous mode creates no question; ByUser task decided by the root (accept and send_back, and the
  user can still decide); root assignee -> automatic Done; blocked -> note to the root, send_back on Blocked,
  second block -> automatic Done; mode off unchanged; denials -> requests + `denied` events, ignored tools,
  a single count per tool per run.
- web: `access` / `accessRequests`, dismiss, enable-shell (and 409).
- Browser: the checkbox in Project instructions, the pill, an access row in Needs you with Enable Shell / Dismiss, the badge.

## Out of scope

- Interactive approvals during the run (`--permission-prompt-tool`), sub-project 3.
- "Enable" buttons for tools other than Shell (Write, Web): the row has only Open / Dismiss.
- Retroactive moving of decisions when the mode is turned on.
