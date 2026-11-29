# HobStack: custom columns next to the standard ones

Date: 2026-11-02
Status: requested by the user ("columns next to the standard ones"), no questions asked; the decisions below are the implementation's.

## Problem

Until now, when a project had at least one stage (Columns), the board lost its standard columns
(Queued / In progress / Review) and every new task went into the first stage. On Mobile-API the user
added a "Jira" column (no agents) and the standard columns disappeared; new tasks would have stayed in Jira forever.

## Decision

Stages are **optional stops**, not the mandatory path of every task.

- The board always has Queued | In progress | <the project's stages> | Review | Done.
  A task with `stage_id` (queued / in_progress / blocked inside a stage) sits in the stage's column; the others sit
  by status. "With lead" and "No stage" disappear: Review holds all the ones waiting for a decision.
- A task enters a stage only explicitly:
  - from the board: the New task form also has the options "<stage>: first free agent" under Assignee; "+ Add a task"
    in a stage's column preselects them; dragging onto the stage's column (already exists);
  - the lead: `create_task` takes `stage` (optional). Without `stage` the task goes the standard way (the direct
    team rule stays); with `stage` it enters that stage (any lead or root, the assignee
    is optional and may come from the stage too);
  - recurring tasks without an assignee (possible only with stages) enter the first stage, as before.
    The ones with an assignee go the standard way (the assignee no longer has to be in the first stage).
  - requests from linked projects go to the root, the standard way.
- From the stage, the task flows as before: the next stage, after the last one Review goes to the decider.
- `tasks.via_stages` (migration 033): the task went through stages. Send back (the lead, the user, drag onto Queued)
  returns to the stage only the tasks with via_stages; the others go to the assignee, as without stages. When dragged onto Queued,
  a task in a stage leaves the stages (via_stages = 0) and stays with the current assignee; a Done reopened
  onto Queued likewise.
- The lead's prompt (stagesOverview) says that stages are optional and how to put a task into one.

## Out of scope

No changes in the scheduler (it already picks by `stage_id`), in the stage types or in the column editor.
