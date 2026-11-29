# Idea: Turbo mode (parallel tasks, with git worktrees)

Status: idea, nothing implemented. Discussed on 2026-11-18.

## What the user wants
Tasks started in parallel, with several agents working at the same time. The team can grow in Turbo; the agents
in Turbo "sleep" while they are not needed. When some agents' work overlaps with others': git workspaces, and at the end
everything brought onto a single branch.

Why now: an agent has a single active run, so a lead who gives 4 tasks to the same agent (e.g. Atlas ->
Nova, T-100..T-103) sees them done one after another.

## Proposed shape
- Clones, not new agents: an agent gets "Turbo: up to N". When it has several tasks in the queue, copies
  of it start (same role, instructions, tools), each on a different task. On the canvas a single node remains ("Nova x3").
  "Sleep" is free: an agent without a run costs nothing (claude -p runs only on demand). The clones disappear when the queue
  empties.
- Worktree always in Turbo, not only on overlap: you don't know beforehand which files a task touches, and afterwards it is too
  late (gitsnap / Changes already get mixed up today when two agents write in the same folder). Each parallel run has its own
  worktree and branch (hobstack/T-101), from HEAD.
- Merge at each accepted task (Done), not at the end: HobStack brings the branch onto the folder's branch. Conflict =
  the task goes back to the clone ("rebase on main and resolve"); if that doesn't work, Needs you.

## What is hard
- Everything that assumes "one agent = one folder": Changes, the file modal, explorer, @, gitsnap, Files. Right now each
  run has its own folder (most of the work).
- What is not in git is not in the worktree: .env, node_modules, vendor. A preparation step is needed (copy / symlink /
  install); dev servers fight over ports.
- Uncommitted changes in the main folder are not visible in the worktree: in Turbo HobStack makes a commit at the end of
  each run.
- Dependencies between tasks (T-101 after T-100): create_task would need after: "T-100".
- Account limits: the 5-hour window is consumed N times faster; a cap on N and a warning on Stats.
- Only for git folders; without a repo, Turbo is not available.

## Open question
"Several agents on the same thing" can mean:
(a) different tasks in parallel (the shape above), or
(b) N agents on the same task, with concurrent variants from which you pick one (like Brainstorm, for code).
Recommendation: (a) first, (b) possibly later.
