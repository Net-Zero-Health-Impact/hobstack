# Foreman: the stuck task detector

Date: 2026-10-01
Status: design approved in chat.

## The problem

A task can sit forever without anyone moving it: a lead who received the result, read it and stopped
without accept_task/send_back (the real case T-2/T-3 with Beacon), or a task left In progress with no run (after a failure).
"Needs you" only catches the explicit questions (ask_user).

## Decisions (from brainstorming)

- **Reaction:** first Foreman nudges the responsible agent itself (only once); if it is still stuck, the task
  shows up in "Needs you" with the buttons Nudge again / Open <agent>.
- **Threshold:** 5 minutes without change.
- Projects that are paused are not checked (the pause is the user's choice).

## What "stuck" is

A task is stuck when `now - updated_at >= 5 min`, the project is not paused and:

1. **It waits for a decision** (`kind = "decision"`): status `review`, the decider `decisionOwner(task, agents)` is an agent
   (not the user: tasks created from the board and blocked ones already have buttons) and that agent is **idle**:
   - it has no active run;
   - it has no undelivered messages (`HasUndelivered`);
   - it has no open questions (an open question = waiting for the user, it already shows up in "Needs you").
2. **Orphan** (`kind = "orphan"`): status `in_progress`, the assignee has no active run, the task has no open
   questions (`HasOpenQuestionForTask`) and no unfinished sub-tasks.

Tasks with status `queued` are not stuck (the scheduler starts them when there is room).

## The nudge

New column `tasks.nudged_at` (TEXT, NULL). `SaveTask` sets it to NULL (any state change = activity).

The check runs every minute (the `Team.Run` goroutine gets a 1 minute ticker; the tests call `CheckStuck(now)`
directly):
- stuck task with `nudged_at` NULL -> **automatic nudge**, then `nudged_at = now`;
- stuck task with `nudged_at` set and `now - nudged_at >= 5 min` -> **visibly stuck** (shows up in `stuck`), with no other
  automatic nudge.

The nudge:
- **decision:** an undelivered note (a single note per agent, for all its stuck tasks in the same check)
  that wakes it:
  - lead: `T-2, T-3 are waiting for your decision: call accept_task or send_back. If you cannot decide without the user, call ask_user.`
  - reviewer (stage reviewer): `T-2 is waiting for your review: call review_approve or review_reject. If you cannot decide without the user, call ask_user.`
  + a delivered note in the agent's thread: `Foreman nudged <Name>: T-2, T-3 are waiting for a decision.`
- **orphan:** the task goes to `queued` (same assignee; the scheduler restarts it) + delivered note
  `Foreman requeued T-4: it was in progress with nothing running.`
- after the nudge: `Kick(project)` and the `task` event for the tasks touched.

The manual nudge `POST /api/tasks/{id}/nudge`: the same nudge for that task (even if it is not yet visibly
stuck), `nudged_at = now`; 409 if the task is not stuck by the rules above without the threshold (that is, it is not in review at an
idle agent and not an orphan).

## API

- `GET /api/projects/{id}` -> `stuck: [{taskId, ref, title, kind ("decision"|"orphan"), agentId, agentName, since}]`
  (`since` = updated_at; only the visible ones, that is, already nudged and still stuck after another 5 min).
- `GET /api/projects` -> `stuckTasks: int` on the card.

## UI

- **The "Needs you" band:** besides the questions, one row per stuck task: the agent's avatar, "T-2 · <title>" and
  "waiting for Beacon to decide · 12 min" / "in progress but nothing is running · 12 min"; buttons **Nudge again**
  (`POST nudge`, the row disappears after reload) and **Open <Name>** (`#/p/<id>/team/<agentId>`, the Chat panel). The title:
  "Needs you (N)" with N = questions + stuck tasks. The rebuild key also includes the ids of the stuck tasks.
- **The card in Projects:** the badge "N need(s) you" counts questions + stuck tasks.
- **Board:** the stuck task's card gets an amber "stuck" label (with `title` = the reason).

## Tests

- store: `nudged_at` set/cleared by SaveTask; `SetTaskNudged`.
- team (with `now` injected): decision -> one nudge (undelivered note to the decider, nudged_at set), then visible after
  another 5 min; active agent / undelivered messages / open question / paused project / the user decides -> nothing;
  orphan -> requeue; a single note per agent for several tasks; manual nudge; 409 on a task that is not stuck.
- web: `stuck` and `stuckTasks`; the nudge route.
- Browser: stuck task in the band, Nudge again, Open, badge, the label on the board.

## Out of scope

- Threshold configurable per project.
- Detecting agents that run forever (a long run).
- Tasks in `queued` that do not start (e.g. the parallelism limit).
