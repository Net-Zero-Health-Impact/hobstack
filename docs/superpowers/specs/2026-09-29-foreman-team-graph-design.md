# Foreman: teams as a graph (hierarchy + review) and canvas editor

Date: 2026-09-29
Status: design approved in chat.

## Problem

- Today every project has exactly one lead and several workers.
- The lead splits the work by guessing from the role titles.
- There are no rules about who takes what, who checks whom, or how several leads work.

## Decisions (from brainstorming)

- **Structure:** a hierarchy (forest of trees) plus review links.
- **Several leads:** a coordinator can be combined with sub-leads and independent leads. The user chooses the structure.
- **Review:** the work goes first through the reviewer, then the lead who created the task decides.
- **Editor:** a canvas with movable nodes and links drawn with the mouse, built in SVG and vanilla JS, without libraries.

## Data model (migration 003)

`agents` gets new columns:
- `parent_id INTEGER NULL REFERENCES agents(id)`: the lead. NULL means the agent reports to the **user** and appears on the canvas linked to the "You" node;
- `reviewer_id INTEGER NULL REFERENCES agents(id)`: who checks its work;
- `responsibilities TEXT NOT NULL DEFAULT ''`: "What it takes", i.e. the types of tasks it receives;
- `pos_x REAL`, `pos_y REAL`: the position on the canvas (NULL means automatic placement).

Other changes in the migration:
- the `agents_one_lead` index is dropped;
- the `position` column stays in the table, but is no longer used; the role follows from the links;
- existing data is converted: each project's workers get `parent_id` = the id of the former lead. The lead stays with `parent_id` NULL.

`tasks` gets new columns:
- `creator_id INTEGER NULL REFERENCES agents(id)`: the lead who created the task and who accepts it or sends it back. NULL for old tasks; the migration sets the project's lead;
- `parent_task_id INTEGER NULL REFERENCES tasks(id)`: the task it was split from;
- `review_stage TEXT NOT NULL DEFAULT ''`, with the values `''`, `'reviewer'` and `'lead'`. It shows who has the task when the status is `review`.

**Derived roles** (computed, not stored):
- **lead:** has at least one agent with `parent_id` = it;
- **root:** has `parent_id` NULL. Receives goals directly from the user;
- **reviewer:** appears as `reviewer_id` for at least one agent.

**Invariants** (checked by the server on edit):
- `parent_id` and `reviewer_id` belong to the same project;
- an agent cannot be its own lead or its own reviewer;
- the chain of leads must not form a cycle. An attempt returns 400 `legatura ar crea un ciclu`.

**Deleting an agent:**
- its children move to its lead (or become roots);
- a `reviewer_id` pointing at it becomes NULL;
- tasks stay refused as now (409 if it has tasks).

**New project:** a root "Lead" agent is created as now. A new agent added from the UI gets `parent_id` = the first root by default.

## Workflow

**Creating tasks:**
- `create_task` is allowed to a lead only for the agents **directly under it**;
- `creator_id` is the lead who creates it;
- if the lead is in the middle of a run on a task T (received from its lead), the new task has `parent_task_id` = T.

**A sub-lead's task:**
- the sub-lead runs on the task, splits it into sub-tasks and stops without `report_done`;
- its task stays `in_progress` (does not go automatically to review) as long as there are open sub-tasks, i.e. not yet in `done`;
- when all sub-tasks are `done`, the sub-lead receives the notification "all sub-tasks for T-x are done" and reports with `report_done(task: "T-x", summary)`.

**Reporting:**
- `report_done(summary, task?)`:
  - in a run on a task, the `task` parameter defaults to the current task;
  - otherwise `task` is required and must be an `in_progress` task assigned to the caller;
- if the assignee has a reviewer: `status=review`, `review_stage=reviewer`, and the reviewer receives an undelivered notification;
- otherwise: `review_stage=lead`, and the creator receives the notification.

**Review:**
- `review_approve(task, note?)`, only for the assignee's reviewer, only when `review_stage=reviewer`: the task moves to `review_stage=lead`, and the creator is notified;
- `review_reject(task, feedback)`: the task returns to `queued` with feedback and `send_backs++`. At 3 rejections it goes to `blocked`, with the same rule as `send_back`.

**The lead's decision:**
- `accept_task` and `send_back` are allowed only to the creator (or any ancestor of it) and only when `review_stage=lead` (or `blocked`, for accept);
- on `accept` of a sub-task: if all the sub-tasks of the parent task are `done`, the parent task's assignee receives the notification above.

**The scheduler (generalized):**
- any idle agent with an assigned `queued` task gets a run on the task, in number order;
- otherwise, if it has undelivered messages (notifications, messages from the user), it gets a "notifications" run;
- the `max_parallel` limit applies to all agents that are not roots.

**Stop, resume and recovery on restart** stay as now.

## Prompts

The system prompt (the stable part) has:
- the role line: "You report to X" or "You report to the user";
- "How you work" blocks composed according to the agent's roles:
  - **lead:** split the work only among your direct team, according to each one's "What it takes" field; check the results; when you received a task yourself, split it and report it upward with `report_done` after all sub-tasks are done;
  - **worker:** today's block;
  - **reviewer:** check the work of the people you review and use `review_approve` or `review_reject` with concrete feedback.

The turn message (the dynamic part) has:
- **the direct team:** name, role, "What it takes", status. For a lead, only the agents directly under it;
- **"You review the work of: …"** for the reviewer;
- **"Your open tasks"** for a lead with received tasks in progress;
- the files block and the notifications, as now.

A change of links changes the roles, so the hash, so a new session starts. That is acceptable.

## MCP

`Caller` has the fields `IsLead`, `HasParent` and `IsReviewer`, computed when the run starts. The tool list is the union of the tools for the agent's roles. The backend revalidates from the DB on every call.

| Tool | Who gets it |
|---|---|
| `create_task`, `list_tasks`, `accept_task`, `send_back` | leads |
| `report_done` | agents with a lead |
| `review_approve`, `review_reject` | reviewers |

A root agent without children has no team tool and only talks to the user.

## API

- **`GET /api/projects/{id}`:**
  - each agent contains `parentId`, `reviewerId`, `responsibilities`, `posX`, `posY` and the derived roles `isLead`, `isRoot`, `isReviewer`;
  - each task contains `creatorId`, `parentTaskId` and `reviewStage`;
  - `position` disappears from the response.
- **`POST /api/projects/{id}/agents` and `PUT /api/agents/{id}`** accept `responsibilities`, `parentId` (null means root) and `reviewerId`, with invariant validation.
- **`PUT /api/agents/{id}/position`** with `{x, y}` is a separate, cheap endpoint, called when a node is moved.
- **`prompt-preview`** uses the agent's links, or the ones sent in the body for a new agent.

## UI

**The canvas in the workspace's "Team" section** (height ~420px, a "Full screen" button for a full-screen overlay):
- the **"You"** node on top, fixed; the agents are card-nodes with avatar, name, role, shortened "What it takes" and the live status dot;
- **moving:** drag on the node, and the position is saved on `mouseup`. Nodes without a position are placed automatically on levels, by depth in the tree;
- **links:** ● at the bottom of each node (and on "You"). You drag to another node, then choose from a small menu "Delegate to" or "Reviews their work":
  - "Delegate to" makes the target node the source's child. From "You", the target becomes a root;
  - "Reviews their work" makes the source the target's reviewer;
- **drawing:** delegation is a solid line with an arrow, review a dotted amber line;
- **editing:** clicking a line selects it and "Delete link" (or the Delete key) deletes it. Deleting a delegation makes the target a root;
- clicking a node selects the agent in the console, as now; double-click opens the agent's editor.

**The agent editor:**
- the new fields "What it takes (responsibilities)", "Reports to" (select: You + the project's agents) and "Checked by" (select: nobody + the agents);
- the fixed text "Position in the team" disappears.

**The board:** in the Review column, the card shows "at <reviewer>" or "at <lead>".

**The console:** the agent selected by default is the first root.

## Testing

- **store:** the migration (including the conversion of an old project), the invariants (cycle, other project), re-parenting on deletion.
- **team:** the complete flow with coordinator, sub-lead, worker and reviewer:
  - user → coordinator → task for the sub-lead → sub-task for the worker;
  - report → reviewer → approve → sub-lead accepts → "all done" notification → the sub-lead reports upward → the coordinator accepts;
  - plus rejection at review, the limit of 3 and `create_task` refused for an agent that is not directly under the lead.
- **mcp:** the tool lists by roles.
- **web:** the new endpoints and the validations.
- **UI:** `node --check`, plus screenshots and measurements through headless Chrome (CDP) at 1440×900 and 1280×720: canvas visible, links drawn, chat still visible.
- **e2e with real Claude (haiku):** a coordinator, two sub-leads, each with one worker, plus a reviewer; a small goal is followed through to Done.

## Out of this slice

- pipeline modes or lateral handoffs between workers;
- team templates;
- the library of agents reused between projects;
- undo on the canvas.
