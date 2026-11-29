# Idea: agent context (new session per task, context counter, auto-clear)

Status: implemented (spec: docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md). Discussed on 2026-11-28.

## What the user wants
To see what context each agent has in its session and not to spend tokens on history that is no longer needed.
Possibly a per-project setting: auto clear (like "New chat") after X tokens.

## What we found (2026-11-28)
- An agent has a single Claude session (agents.session_id), used by the chat and by ALL tasks
  (team/run.go: sessionID, sessionHash := a.SessionID, a.PromptHash). Every new task is stacked on top of the whole history.
- Forge (opus, 1M window) worked tasks with 650-690K tokens of context; the run on T-2072: 20 turns, 135M
  tokens read from cache, $48.7 (list price). Atlas ~265K.
- The context is not saved anywhere. runs.tokens = the sum of all turns in the run, not the session size.
  The real size: usage on the LAST "assistant" message (input + cache_creation + cache_read);
  result.modelUsage.<model>.contextWindow gives the window (e.g. 1000000).
- Claude compacts on its own (compact_boundary in the logs), but only close to the window (1M), too late for cost.
- Average 1.28 runs per task; 1199 of 2076 tasks are in a thread (follow-up, thread_id != id).
- The project memory (project_memory) is new: 5 entries in total. It holds decisions / conventions, not "what we did on T-N".

## What would be lost with a new session per task
1. Follow-ups: today the agent remembers the previous task only because it is the same session; prompt.TaskTurn
   does not include the previous task's report (only the files of the thread / parent).
2. Code already read: it gets re-read (~20-50K per task), far below the ~680K re-read on every turn now.
3. What was said in chat and did not make it into the brief or the memory (start_task from chat: the brief is written by the agent that
   had the conversation, so it is mostly covered).

## Proposed shape
- New session per task: all runs of the same task (Send back, answers, Resume) stay in the task's session;
  the chat keeps its own session. Probably one session per (task, agent), like brainstorm_sessions.
- For a task that continues another (continues / thread_id / parent): the turn gets the previous task's report,
  the list of modified files and the decisions made.
- Visible context counter: in the chat (and on the agent / run), from the usage of the last assistant message and contextWindow;
  saved on the run (e.g. runs.context_tokens) and on the current session.
- Per-project auto-clear for the chat: threshold in tokens (e.g. 200K); above it, the next message starts a new session
  (like New chat, with a note in the chat). On tasks the threshold is hardly needed anymore.

## Estimated gain
Starting from ~30-60K instead of ~680K, a run like the $48.7 one would probably cost 5-10 times less; quality
probably better (without hundreds of thousands of tokens of unrelated history).

## To decide
- New session per task for all agents, or a per-project / per-agent switch?
- The default auto-clear threshold and whether it is per project or global (Settings).
- Where the counter is shown: chat, agent drawer, Stats.
