# Foreman: custom columns on the board (work stages)

Date: 2026-09-30
Status: design approved in chat.

## Purpose

Each project can define its board columns as **work stages**, for example Analysis → Dev → QA. Each stage has its own agents. A task moves on by itself from one stage to the next when the agent in the current stage finishes. At the end the lead who created the task decides.

## Decisions (from brainstorming)

- The columns are work stages, not just a visual grouping.
- The lead (or the user) creates the tasks, and the stages carry them forward. A **check** stage can send the task back. After the last stage the lead decides.
- In a stage with several agents, the task is taken by the **first free agent**.
- Stages are **optional per project**. A project with no stages works exactly as today: fixed board, reviewer per agent.
- Implementation: the stage is added on top of the existing statuses (`stage_id` on the task). The scheduler, MCP and the board are extended, not rewritten.

## The data model (migration 005)

```sql
CREATE TABLE stages (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,           -- the order on the board, from 0
  name       TEXT NOT NULL,
  kind       TEXT NOT NULL DEFAULT 'work' CHECK (kind IN ('work', 'check'))
);
CREATE INDEX stages_project ON stages(project_id, position);

CREATE TABLE stage_agents (
  stage_id INTEGER NOT NULL REFERENCES stages(id) ON DELETE CASCADE,
  agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  PRIMARY KEY (stage_id, agent_id)
);

ALTER TABLE tasks ADD COLUMN stage_id INTEGER REFERENCES stages(id);
```

- **Project with stages:** a project that has at least one stage.
- **`tasks.stage_id`:**
  - is NULL for projects with no stages;
  - is also NULL when the task has passed the last stage (it awaits the lead's decision or is Done);
  - otherwise it is the current stage.
- **`assignee_id` stays NOT NULL.** While a task waits in a stage (`queued`), `assignee_id` is only a placeholder. The scheduler changes it to the first free agent in the stage right before the run starts. The board does not show this name for waiting tasks in stages.
- An agent can be in several stages.

## How a task flows

**The statuses stay the ones of today.** In a stage, they mean:

| `status` | `stage_id` | What it means |
|---|---|---|
| `queued` | stage E | waits for a free agent in E |
| `in_progress` | stage E | an agent in E is working on it |
| `blocked` | stage E | blocked after 3 rejections in E; the user decides |
| `review` (`review_stage='lead'`) | NULL | it passed all the stages; the creator decides |
| `review` (`review_stage='lead'`) | stage E | run ended with no report in E; the creator decides (`send_back` returns it to E) |
| `done` | NULL | Done |

**Creating the task:**
- `create_task` by a lead, in a project with stages:
  - the task enters the first stage (minimum `position`), `queued`;
  - `assignee` is optional. If given, it must be an agent in the first stage (otherwise error: "<name> is not in stage <first>") and becomes the one who takes it first. If missing, the placeholder is the stage's first agent (or the creator, if the stage has no agents);
  - the rule "only to your direct team" does not apply in projects with stages: any lead can create tasks, and the stages decide who works;
  - `creator_id` is the lead.
- `POST /api/projects/{id}/tasks` with `{title, description}` is a new endpoint, only for projects with stages. The task enters the first stage with `creator_id` NULL, so the user decides.

**Pickup (scheduler):**
- for each `queued` task with `stage_id` E, in the order of the number;
- it picks the first agent in E (in the order from `stage_agents`, i.e. the order of ticking) that is idle and does not exceed `max_parallel`;
- it sets `assignee_id` and starts the run on the task;
- if E has no agents, the task waits. The board shows on the column: "Stage with no agents".

**The work stage (`work`):**
- the agent finishes with `report_done(summary)`;
- `result` = the summary;
- the task moves to the next stage (`queued`, `feedback` emptied). If it was the last stage: `stage_id` NULL, `status=review`, `review_stage=lead`, and the creator gets the notification (or the user decides, if the creator is missing).

**The check stage (`check`):**
- the agent in the stage gets the task on the run and uses:
  - `review_approve(task, note?)`: the task moves to the next stage, as above;
  - `review_reject(task, feedback)`: the task returns to the nearest `work` stage before it, `queued`, with `feedback` and `send_backs++`. At 3, `status=blocked` in the current stage (today's rule);
- if there is no `work` stage before it, the rejection returns the task to the first stage;
- `report_done` in a check stage is treated as `review_approve`.

**The final decision:**
- the creator (or an ancestor) uses `accept_task`, which takes the task to `done` (`stage_id` NULL), or `send_back`, which returns it, `queued`, with feedback and `send_backs++`: to stage E if `stage_id` is set, otherwise to the first stage;
- the user has on the board the buttons **Accept** and **Send back** on the cards in "To lead" that have no creator.

**Blocked:** today's buttons, **Accept** (Done) and **Unblock**. Unblock puts the task back `queued` in the same stage, with `send_backs=0`.

**The reviewer per agent** (`reviewer_id`) is ignored for tasks with `stage_id`. The hierarchy and the canvas stay: who talks to whom and who creates tasks.

**A run with no `report_done`:**
- a run on a task in a stage that ends with no `report_done` or check decision puts the task in "To lead" (`review_stage=lead`, `stage_id` stays E), with `result` = "run ended with no report: <text>", as it does today;
- `accept_task` takes it to `done`, and `send_back` returns it to stage E.

**Stop / restart:** `in_progress` tasks become `queued` again in the same stage (`RequeueInProgress`, as today).

## Prompts and MCP

- **The turn message on a task in a stage** contains: "Stage: Dev (work). When you finish, call report_done; the task goes to QA." Or, for check: "Stage: QA (check). Verify the work and use review_approve or review_reject; approved goes to <the next one or "the lead">."
- **The previous stage's result:** `result` and `feedback` appear in the turn, as today.
- **The tools for a run on a task with `stage_id`:**
  - `work` stage: `report_done`;
  - `check` stage: `review_approve` and `review_reject`, plus `report_done`, treated as approval;
  - these are added on top of the role's tools, computed as today.
- **`create_task`**, in a project with stages, gets the description: "The task enters the first stage (<name>); assignee is optional, an agent in that stage." The team list in the lead's turn also contains the stages with their agents.
- **Revalidation in the backend:**
  - `review_approve` and `review_reject` on a task with `stage_id` require the caller to be the current assignee and the stage to be `check`;
  - `report_done` requires the current assignee.

## API

| Route | What it does |
|---|---|
| `GET /api/projects/{id}` | also contains `stages: [{id, name, kind, position, agentIds}]`; tasks have `stageId` |
| `PUT /api/projects/{id}/stages` | `{stages: [{id?, name, kind, agentIds}]}` in the desired order; replaces the list (see below) |
| `POST /api/projects/{id}/tasks` | `{title, description}`; only in projects with stages (otherwise 400) |
| `POST /api/tasks/{id}/decide` | `{action: "accept" \| "send_back", feedback?}`; only for `review` + `lead` tasks with no creator (the user decides) |

**`PUT /stages`:**
- in one transaction;
- stages with `id` are updated (name, kind, position, agents), those without `id` are created;
- stages missing from the list are deleted only if they have no tasks (`stage_id`). Otherwise 409: "Stage X has tasks: finish them or move them first";
- validations: 0-12 stages, name 1-40 characters and unique (case-insensitive), valid `kind`, agents from the project;
- an empty list is allowed only if no stage has tasks. The project becomes one with no stages again.

**Events:** the SSE event `stages` is published, and the UI reloads the project.

## UI (the Tasks tab)

**The board header:** the **Columns** button, plus **+ Task** only in projects with stages.

**The columns editor** is a panel that opens over the board:
- a list of stages, each with: name, kind (Work or Check), checkboxes with the project's agents, buttons ↑ ↓ and ×;
- the buttons "+ Stage", **Save** and **Cancel**;
- an × on a stage with tasks is disabled, with the tooltip "has tasks".

**The board of a project with stages:**
- one column per stage, then "To lead", then "Done";
- the column header has the name, the kind (a "check" label), the agents' avatars and the task count. A stage with no agents shows the warning "no agents";
- cards show "waiting" or the avatar and name of the one working, plus "Blocked", with today's buttons.

**The board of a project with no stages** stays today's, with a discreet line: "Every project is different: make your own columns (stages) from the Columns button."

**Scroll:** the board goes horizontal scroll when there are more than 4-5 columns (`grid-auto-flow: column`, columns of at least 220px).

**+ Task** opens a small form (title, description) and sends `POST /api/projects/{id}/tasks`.

## Errors and edge cases

- Deleting an agent removes it from `stage_agents` (cascade). `queued` tasks that had it as a placeholder stay in the stage and another agent takes them. If the stage is left empty, "no agents" applies.
- Reordering stages does not move tasks. A task continues its way following the new order.
- Changing the kind of a stage with an `in_progress` task applies from the next run.
- A project with no stages does not have the new rules.

## Testing

- **store:** the migration; saving stages (create, update, reorder, delete refused when the stage has tasks); `stage_agents` when an agent is deleted.
- **team (the fake runner):**
  - flow Dev(Bob, Rook) → QA(Vera): two tasks are taken by Bob and Rook (first free);
  - `report_done` takes it to QA and Vera picks it up;
  - `review_reject` returns it to Dev with feedback, `review_approve` takes it to To lead, and the lead accepts and the task reaches Done;
  - rejection 3 times → blocked;
  - stage with no agents: the task waits;
  - `create_task` with an assignee outside the first stage → error;
  - `send_back` at the end → the first stage.
- **mcp:** the tools for a run in a `check` stage.
- **web:** `PUT /stages` (validations, 409), `POST /tasks` (400 with no stages), `POST /decide`.
- **UI:** `node --check`, plus captures through CDP at 1440×900 and 1280×720: the columns editor and the board with stages.
- **real e2e (haiku):** a project with Lead → Dev(worker) → QA(check); a small goal up to Done.

## Outside this slice

- Manually moving tasks by dragging between columns.
- Stage templates; WIP limits per stage.
- Stages for the sub-leads' sub-tasks (a sub-lead in a project with stages works on stages like any agent).
