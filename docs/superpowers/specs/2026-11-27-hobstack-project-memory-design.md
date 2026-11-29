# Project memory

Date: 2026-11-27. Status: design, not approved.

## Why

What a team learns (why a task came back 3 times, what the user decided when unblocking, an architecture choice)
lives today only in an agent's Claude session. A new session (changed instructions, New chat, changed account) or
a second agent with the same role no longer knows anything. The only shared place is "Shared context", which only the user writes
and which is in the system prompt: any change there resets all the agents' sessions.

We want a project memory: short facts and decisions, with a key, author and date, that any agent of the project
sees from the first run and can write, without resetting sessions.

## Scope

- Only HobStack agents, only in their own project. No outside access (Claude Code from the terminal, Desktop) and no
  sharing between linked projects (ask_project stays there).
- Chosen variant: B, an index in every turn + MCP tools (see Approaches).

## Non-goals / anti-goals

- It does not replace Shared context (stable instructions, written by the user) nor the CLAUDE.md files in folders.
- It is not a task's history. Repeated send-backs on the same task are a separate change (the feedback history
  in TaskTurn), outside this spec.
- No automatic capture from events (send_back, unblock, decide): it would fill the memory with one-off complaints.
- No semantic search / embeddings. Simple text search.
- Anti-goal: a memory that grows out of control and ends up costing more in tokens than it brings, or that contains
  old "facts" that nobody sees anymore. Hence the limits, the UI page and locking.
- Anti-goal: resetting sessions. Nothing from the memory goes into the system prompt.

## Approaches

- **A. On request only** (remember / recall / search tools, nothing in the turn): the simplest, but the agent does not look for what it does not
  know exists (the default skills were not called at all in 6396 runs). Rejected.
- **B. Index in every turn + tools** (chosen by the user): every agent sees the keys and summaries at every run,
  the full text on request. Cost: the index in every turn, limited.
- **C. Written by HobStack from events**, without a tool for agents: noisy, without good keys. Rejected.

## Data model (migration 043)

`project_memory`:
- `id`, `project_id` (FK, ON DELETE CASCADE)
- `key` TEXT: unique per project, `^[a-z0-9][a-z0-9._-]{0,59}$` (max 60). The agent gives it; the server normalizes it
  (lowercase, spaces -> `-`) before validation.
- `summary` TEXT: one line, max 140 characters, required (goes into the index).
- `body` TEXT: max 4000 characters, optional (only through recall and in the UI).
- `locked` INTEGER 0/1: locked by the user; agents cannot change or delete it.
- `author_agent_id` (NULL = the user), `author_name` (copied on write: stays after the agent is deleted; "You"
  for the user), `task_id` (NULL or the task on which it was written).
- `created_at`, `updated_at`, `deleted_at` (NULL = active).
- UNIQUE(project_id, key) — a deleted key written again revives the same row (deleted_at = NULL).
  (The builder's decision, to be checked:) a new write on a deleted key (revival) starts unlocked, with the author of the new write; Restore / Undo from the UI keep the lock. An agent can also revive a key deleted by the user; its remember response then says "was deleted
  by You on <date>: <reason>" so that the agent sees it is reviving something deleted on purpose, and the history shows the revival.
- `POST /api/projects/{id}/memory` on an active key = 409 ("key exists"); on a deleted key = revival.

`project_memory_versions`: every write / delete / restore / lock: `memory_id`, `action`
(`set` / `forget` / `restore` / `lock` / `unlock`), `summary`, `body`, `author_agent_id`, `author_name`, `task_id`,
`reason` (on forget), `at`. The history is not deleted (only with the project).

Limits: max 200 active entries per project (the 201st: an error telling it to delete or update one).

## MCP tools (internal/mcp/tools.go, implementation in internal/team/memory.go)

Available to all the project's agents, in runs on a task and without a task (chat, notifications): the memory is not a file,
so it does not fall under the "read-only chat" rule. They do not exist in draft, wizard and brainstorming runs (there the tools
are fixed).

- `remember(key, summary, text?, task?)`: creates or replaces the entry. `task` = optional "T-N"; if the run is on
  a task and it is missing, the run's task is used. Response: "Saved <key>" / "Updated <key> (was: <old summary>)". On a
  locked entry: error "<key> is locked by the user. If it is wrong, tell the user (ask_user or your report)."
  An identical write (same summary and body) = no-op, without a version.
- `recall(key)`: summary, text, author, date, the task; for a deleted key it says it was deleted, by whom and why.
  Unknown key: a list with the 5 closest keys (prefix / contains).
- `search_memory(query)`: searches in the key, summary and body (without diacritics, without capital letters), max 10 results
  (key + summary), the locked and the recent ones first.
- `forget(key, reason)`: deletes (deleted_at), with the reason in the history. On a locked entry: the same error as for remember.

Every write emits the SSE event `memory` on the project and, if it has a task, a `memory` task_event ("<agent> saved
memory <key>: <summary>") visible in Conversation.

## The index in the turn (internal/team/run.go)

Next to the Library lines (the same rule: in the turn, not in the system prompt), in all the runs of an agent of the project
(task, chat, notifications, comments, brainstorming; not draft and wizard):

```
Project memory (decisions and facts saved by the team; read the full text with mcp__team__recall):
- api.auth-tokens: tokens live in Redis, never in the DB (locked, You)
- ui.dates: show dates as DD.MM.YYYY everywhere (Backend Bob, T-212)
- ... 12 more: search with mcp__team__search_memory
```

- Order: locked, then by updated_at descending.
- Limit: max 40 lines and max 3000 characters; the rest as "N more".
- No block when the memory is empty. In brainstorming the index goes in, but without tools (the run has only brainstorm_reply);
  there the title line does not mention recall.

## Prompt (internal/prompt)

A new rule `howMemory` in "How you work", for all agents (including roots):

> Project memory holds decisions and facts that every agent of this project must follow; it is listed in your turn.
> Follow it. Save to it with mcp__team__remember only what outlives this task: a general rule behind a send-back or a
> rejection, a decision the user made (in chat, when unblocking, in Decide), an architecture or convention choice. Use a
> short stable key (area.topic) and update the existing key instead of adding a near duplicate. Do not save task
> progress, file lists or anything already in the project's shared context. If an entry is wrong or outdated, update or
> forget it and say why.

Changing the system prompt resets all the agents' sessions once at the first run after the update (as with
any prompt change). Accepted.

## API (internal/web/api_memory.go)

- `GET /api/projects/{id}/memory?deleted=1` — the list (active; with deleted=1 only the deleted ones).
- `POST /api/projects/{id}/memory` — {key, summary, body, locked} from the user (author "You").
- `PUT /api/memory/{id}` — {summary, body} (the user can also edit locked entries; the key does not change).
- `PUT /api/memory/{id}/lock` — {locked: bool}.
- `DELETE /api/memory/{id}` — deletion (also of the locked ones); `POST /api/memory/{id}/restore`.
- `GET /api/memory/{id}/history` — the versions, the new ones first.
All emit `memory` on the project.

## UI (static/js/memory.js)

A new "Memory" tab on the project, between Files and Brainstorm (`#/p/<pid>/memory`, `#/p/<pid>/memory/<id>` opens the entry).
- The list: search (like on the board: without diacritics), row = key (mono), summary, author (colored avatar / "You"), "2h ago",
  clickable T-N, lock. "+ Add" opens the form.
- The entry (panel or modal, like for a task): summary, text (markdown), Edit, Lock / Unlock, Delete (toast with Undo),
  History (the versions with author, date, task, the reason on forget).
- The "Deleted (N)" filter with Restore.
- Empty: a line explaining what it is for and that the agents fill it in themselves.
- Refresh on the SSE event `memory`.

## What is left to the builder

- The exact code structure (store/memory.go, team/memory.go, web/api_memory.go) and the function names.
- Side panel or modal for the entry; the list's style, in the existing theme.
- Normalization for search (what the board's search does can be reused).

## Tests

- store: key uniqueness, revival of a deleted key, the versions, the limit of 200.
- team: remember / recall / search / forget, locking, no-op on identical write, the run's default task,
  the task_event.
- prompt: the index (order, the limit of 40 lines / 3000 characters, "N more", empty = no block, the brainstorming variant).
- web: the API (including the user on locked entries, restore).
- A real run with claude: an agent saves a rule after a send_back, and a new agent sees it in the turn and follows it.
