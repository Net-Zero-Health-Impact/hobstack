# Agent context (session per task, threshold on the agent's session, memory with TTL)

Date: 2026-11-28. Status: design, not approved. The idea: docs/ideas/2026-11-28-agent-context.md.

## Why

An agent has a single Claude session (agents.session_id), resumed with --resume by chat, by notifications and by ALL
tasks. Each task is stacked on top of the whole history. Measured over 2338 runs (14-28.11.2026, list price):

- runs on a task: ~$43K, 82% of the cost is inherited context (median ~300K at start; a new session starts at ~36K);
- runs without a task (chat + notifications): ~$66K; Atlas (root) alone: 804 runs, $52K, on sessions of hundreds of thousands of tokens;
- estimate: session per task + a 200K threshold on the agent's session = ~69% less (about 3 times).

On a subscription no money is paid directly, but this is exactly what eats the 5-hour / weekly limits.

The risk, also from the data: tasks started with context under 100K were sent back / rejected / failed in 17% of cases,
those over 400K in 4.5% (on the same agent too, and only over the last 14 days). A long session holds unwritten lessons (what the
reviewer wants, conventions, preferences). The figure is probably inflated (small sessions come after a new agent / new project /
changed instructions / New chat), but we cannot separate the causes. So: the lessons must be written to memory, and
the change starts on one project and is measured.

## Goal

1. A new session for each task: all the runs of a task (first start, Send back, answers, Resume, unblock)
   resume that task's session; runs without a task (chat, notifications) stay on the agent's session.
2. For a task that continues other work, the turn receives the reports of the previous tasks in the thread.
3. The context counter: how much of the window the session takes up (e.g. "182K / 1M"), saved per run and displayed.
4. A threshold on the agent's session: above it, the agent writes its lessons and plan to memory (handover), then the session
   is cleared.
5. Lessons from feedback: after a Send back / a rejection, the agent is prompted to write the rule to memory.
6. Memory with TTL: an entry can expire; once expired it disappears completely for agents (index, recall, search).
7. Measurement: the send-back rate and the average context on Stats, so we can compare before / after.

## Non-goals / anti-goals

- No /compact: we do not know whether it works in `claude -p --resume`; it may come separately.
- No --fork-session or other session tricks.
- Brainstorming stays as it is (sessions per topic, already separate).
- We do not change New chat (it stays manual, it hides the chat history).
- Anti-goal: agents do the work worse. Hence the per-project switch (off by default) and the measurement.
- Anti-goal: memory fills with noise. Lessons are only rules that apply to other tasks too, and temporary
  state gets a TTL.
- Anti-goal: a clear that cuts an agent off in the middle of a decision. The handover runs between runs, not during them.

## Approaches

- **A. Session per task + threshold on the agent's session + lessons in memory** (chosen): cuts the cost at its cause (tasks no
  longer inherit the history) and at the leads' notifications (threshold). The loss of lessons is covered by memory.
- **B. A single session, only an auto-clear threshold**: small, but the clear can fall between a Send back and the rework, and
  tasks still pile up until the threshold. Rejected.
- **C. Like B, with /compact instead of clear**: keeps a summary, but it is not verified in -p, costs a run and the session
  grows again. Left for later (it could replace the handover).

## Per-project settings (migration 044)

- `projects.task_sessions INTEGER NOT NULL DEFAULT 0`: "Fresh session per task". Off by default.
- `projects.context_limit INTEGER NOT NULL DEFAULT 0`: the threshold in tokens for the agent's session; 0 = no threshold.
  UI: options Off / 100K / 200K / 300K / 500K (default Off).
- In Instructions > General, the "Agent sessions" section, with a line of explanation each. Changing it does not reset
  anything: it applies from the next run.

## 1. Session per task

A new table `task_sessions (task_id, agent_id, session_id, prompt_hash, PRIMARY KEY (task_id, agent_id))`, like
brainstorm_sessions. In startRunOpts (internal/team/run.go):

- a run on a task (TaskID != 0) and `p.TaskSessions`: the session comes from task_sessions(task, agent); missing = new session.
  At the end (recordOutcome) it is saved there, not on the agent.
- otherwise: as today, agents.session_id.
- The hash is computed as today (folder + system prompt), so changed instructions restart the task's session too.
- The agent (agent_id) is part of the key: in stages another agent can take the task after a Send back and cannot resume
  someone else's session.
- Rows are deleted with the task (FK ON DELETE CASCADE) and when the project's account changes (where today the agents'
  sessions are reset; the brainstorming ones are deleted there too). New chat does not touch them.
- A run on a task does NOT update agents.session_id, so the chat does not see what was done on the task. Notifications that reach
  the chat (KindEvent) stay, as today.
- A task already started (it has runs, but no row in task_sessions: the setting was turned on while it was running): its first run resumes
  the agent's session once, as today; the resulting session is saved in task_sessions, then the task resumes that one.
- A new session on an already started task (changed hash, changed account): the turn receives the report (tasks.result) and the
  task's previous feedback, cut as in the block below ("Earlier attempt on this task").
- Undelivered notes (decided with the user): with task_sessions on, a run on a task receives only the notes tied to that
  task (messages with its task; see the plan for how they are recognized). The user's chat messages and the other
  notifications stay undelivered and start a run on the agent's session as soon as the agent is free (notifyRun), as today.
  Without the setting, step 1 of Reconcile stays unchanged.
- Implemented (final review): the column `messages.task_id` (migration 044) ties the note to a task (ask_user answers, approvals /
  wakeAgent, Reopen without a stage); NULL = chat. Notes without a task go first into a chat run, and on pause only they wake the agent.

### The lead's decisions (decided with the user)

Decisions and reports on sub-tasks (accept / send back, intermediate reports, review, comments) stay runs
without a task, on the agent's session. With task_sessions on, their turn (NotifyTurn) receives, for each parent task
mentioned in the notes, a "Parent task T-N" block: the title, the description (max 1500 characters) and its sub-tasks with their status
(like subtaskLines). Max 3 parents per turn. Without moving the decisions onto the task's session (it would require notes grouped by task
and several sessions on one wake-up).

## 2. Previous work in the turn (only with task_sessions on)

Implemented (final review): a task started from chat (the "requested" step) receives first the "Requested in chat:" section with
the user's message (max 1500); "Earlier attempt on this task" (without feedback, it is already in TaskTurn) also comes with the setting off.

prompt.TaskTurn gets a new block "Earlier work in this thread", only at the task's first run on a new session
(no session to resume). The source, in order, without duplicates, max 3 tasks:

1. the Done tasks of the same thread (thread_id), the most recent first, without the current task;
2. the parent task (parent_task_id), if it is not already in the list: only the title and the description (it has no report yet).

For each: `T-N: title`, the report (tasks.result) cut to 1500 characters ("... (read more with
mcp__team__get_task)" if there is a tool for reading the task; otherwise just "..."), and the first 10 changed files
(store.FileMarkers / task_changes), with "N more". The whole block max ~6000 characters.

## 3. The context counter

- runner/tracker.go: on each "assistant" message, `contextTokens = input + cache_creation + cache_read` from usage
  (the last one wins); from "result", `modelUsage.<model>.contextWindow` (the model with the most output tokens: the map's
  order is random; 0 if missing).
  Outcome.ContextTokens / ContextWindow.
- runs.context_tokens, runs.context_window (migration 044), written in recordOutcome. Old runs stay 0
  (no backfill from logs).
- The agent session's context = that of the last finished run without a task since the last clear. It is kept on the agent:
  `agents.context_tokens`, `agents.context_window`, set to 0 by New chat, by the handover and by an account change.
  Without task_sessions, runs on a task also update the agent's counter (they are on the same session), without
  triggering the handover.
  For a task session: the value of the last run on the task (from runs).
- UI:
  - In the agent's chat, in the header, next to New chat: "Context 182K / 1M" (gray; amber above 80% of the threshold or of the
    window when there is no threshold). Tooltip: "Tokens the agent's chat session carries into every turn."
  - In the task modal, in the details: "Context 64K" (the last run on the task).
  - No counter when the value is 0.

## 4. The threshold and the handover

After a run without a task (chat / notifications), in recordOutcome: if `p.ContextLimit > 0` and
`ContextTokens >= p.ContextLimit`, the agent gets `agents.handover_due = 1`.

In Reconcile, for a free agent with handover_due, before its notes and tasks:

- a handover run on the agent's session, without a task, with the turn prompt.HandoverTurn: "Your session is being cleared to
  save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory:
  lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary.
  Do not start other work. Reply with one line when done." Tools: like a run without a task (ReadOnlyTools + memory).
  Without the undelivered notes (they stay for the next run). The handover run does not set handover_due again (my decision).
- at the end, whatever the result (including failed): agents.session_id = '', prompt_hash = '', context = 0,
  handover_due = 0. The chat history stays visible (unlike New chat); the chat shows the note
  "Session cleared at 214K tokens to save tokens; lessons saved to memory." (KindEvent).
- a handover run stopped by the user (Stop) clears the session the same way.
- on pause (Stop team): the handover runs only if the agent has a user message to deliver (like notesRun).
- The threshold does not apply to task sessions (they end with the task) nor when task_sessions is off (in that case
  tasks grow the agent's session, and the clear comes at the next run without a task above the threshold).

  My decision: without task_sessions, runs on a task do not trigger the handover, so the session is not cleared between a
  Send back and the rework. If task_sessions is off and the threshold is on, the effect is only on chat / notifications.

The lead after the clear: the turn already has the team and its open tasks (TurnContext.OpenTasks); list_tasks and memory
fill in the rest. No other new blocks in the lead's turn.

## 5. Lessons from feedback

- prompt.TaskTurn, when the task has Feedback: after the "Feedback on the previous attempt" block a line:
  "When you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), save it
  with mcp__team__remember under lessons.<your-name>.<topic>." (the name normalized as a key and cut to 20
  characters, so the key fits in the limit of 60; my decision; the prompt already receives the prefix ready-made).
- The description of the remember tool mentions the keys lessons.<agent>.*.
- The memory index for an agent (memoryTurn receives the agent): locked, then lessons.<the agent>.*, then the rest
  by updated_at. Other agents' lessons stay in the index (they may be useful), after its own. MemoryIndexShown (the Memory tab)
  stays on the general order.
- It is not automatic capture (an anti-goal of the memory spec): the agent decides whether it is a rule.

## 6. Memory with TTL

Migration 044: `project_memory.ttl_days INTEGER NOT NULL DEFAULT 0` (0 = permanent), `expires_at TEXT` (NULL = does not expire).

- remember takes `expires_in_days` (optional, 1-90): sets ttl_days and expires_at = now + ttl. An update of the
  entry without expires_in_days keeps the existing ttl and renews expires_at; `expires_in_days: 0` makes it
  permanent.
- Renewal on use: a successful recall => expires_at = now + ttl_days. Appearing in the index does NOT renew (otherwise
  nothing would expire).
- Expiry: the 1-minute ticker in team.Run calls store.ExpireMemory(now): for each active, unlocked entry
  with expires_at <= now -> forget with the author "HobStack", the reason "expired". In addition, ListMemory /
  SearchMemory / recall filter expires_at > now, so it disappears exactly on time. The SSE event "memory".
- Locked = does not expire (expires_at ignored while locked; once unlocked, it expires at the next check if it has passed).
- "Disappears completely": it is no longer in the index, search_memory does not find it. recall on its key answers as for a
  deleted entry ("expired on <date>"), so the agent does not recreate it identically by mistake. My decision; "not found" is possible too.
- A write on an expired key revives it (as today on a deleted one), with the new TTL if given, otherwise permanent.
- Restore from the Memory tab: expires_at = now + ttl_days (if it has a ttl).
- The howMemory rule in the system prompt (a single change, resets the sessions once): "Give temporary facts (the
  state of a branch, work in progress, a temporary workaround) expires_in_days; keep rules and decisions permanent."
- UI (memory.js): the label "expires in 5d" on the entry; in Edit the field "Expires after" (Never / 1 / 7 / 30 / 90 days);
  in the Deleted list, the reason "expired" shows as for any deletion. The API PUT /api/memory/{id} takes ttlDays.

## 7. Measurement (Stats)

On the Stats tab, in the chosen period:

- "Sent back": the percentage of tasks finished in the period that had at least one sent_back / rejected event.
- "Avg context per run": the average of runs.context_tokens (only runs with a value), separately for task / without task.

No other charts. The before / after comparison is done by the user by changing the period.

## Left to the builder

- The exact names of the functions and where the code lives (team/sessions.go seems right for 1 and 4).
- The exact format of the numbers in the UI ("182K", "1M").
- The tests: store (task_sessions, ExpireMemory, ttl), prompt (TaskTurn with previous work, HandoverTurn, the order of the
  index), team (session choice, handover_due and the clear), tracker (context from usage and contextWindow).
