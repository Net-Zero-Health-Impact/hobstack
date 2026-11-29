# Foreman, slice 1: projects, teams and lead -> workers orchestration

Date: 2026-09-29
Status: approved in discussion, waiting for spec review

## 1. Context and goal

agentdash is a local and personal tool: a Go binary and a UI in the browser on 127.0.0.1:7777, which controls Claude Code agents run headless (`claude -p`). In its current form, an agent is a folder with CLAUDE.md and settings, run standalone.

The target, based on the design in `../dashboard-images/`, is **Foreman**:
- several projects;
- each project has a team of agents with a lead;
- the lead receives a goal, breaks it into tasks, delegates them to the workers and reviews the results;
- the user talks to the lead or directly to any agent.

The whole goal was split into sub-projects. This spec covers only **slice 1**, a vertical slice that shows a team working end to end:

1. **Slice 1 (this spec):** SQLite, projects, agents per project, orchestration through MCP, task board, chat with each agent.
2. A library of agents reused between projects, team templates, separate reviewer.
3. Approvals for risky actions (through `--permission-prompt-tool`), global "Live activity" feed.
4. The collab and pipeline work modes, Runs & logs, Settings.

### Decisions made in brainstorming

- **The engine stays Claude Code CLI.** Ollama and the local models from the design are NOT included. The model per agent is one of `opus`, `sonnet`, `haiku`.
- **Orchestration is done through MCP.** Foreman exposes a local MCP server with team tools. The agents call them, and Go updates the state and starts the runs. No JSON parsed from text and no native subagents are used.
- **Agents live in SQLite, not in folders.** The old model `~/.agentdash/agents/<name>/` goes away. All agents of a project run with the project folder as cwd.
- **The name is "foreman"**, defined in a single constant and easy to change (see section 11).

## 2. Scope

### Included
- Project CRUD: name, goal, shared context, work folder, parallel workers, budget per run.
- Agent CRUD per project: exactly one lead, 0..n workers. Fields: name, role, model, background, instructions, definition of done, tools.
- Live preview of the compiled prompt.
- Orchestration: lead -> `create_task` -> worker runs -> `report_done` -> lead woken -> `accept_task` / `send_back`.
- Live board: Queued / In progress / Review / Done. Blocked tasks appear with a badge.
- Chat per agent. Messages sent to a worker also reach the lead in copy.
- Stop team / Resume. Start paused after a restart.
- Full persistence in SQLite. The raw run logs stay `.jsonl` on disk.

### Not included
Agent library, templates, separate reviewer, the collab and pipeline modes, interactive approvals, global feed, models page, Runs & logs, Settings, editing tasks from the UI (except Accept / Unblock on blocked tasks).

## 3. Data model

File: `~/.foreman/foreman.db`, opened with `modernc.org/sqlite` (pure Go, no CGO). WAL on, `foreign_keys=ON`. The migrations are a series of embedded SQL files, applied in order, and the version is kept in `PRAGMA user_version`.

```sql
CREATE TABLE projects (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL,
  goal         TEXT NOT NULL DEFAULT '',
  context      TEXT NOT NULL DEFAULT '',
  workdir      TEXT NOT NULL,              -- absolute path, must exist
  paused       INTEGER NOT NULL DEFAULT 0,
  max_parallel INTEGER NOT NULL DEFAULT 2, -- workers running simultaneously
  budget_usd   REAL    NOT NULL DEFAULT 1, -- --max-budget-usd per run
  created_at   TEXT NOT NULL
);

CREATE TABLE agents (
  id           INTEGER PRIMARY KEY,
  project_id   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,              -- unique in the project (case-insensitive)
  role         TEXT NOT NULL DEFAULT '',
  position     TEXT NOT NULL CHECK (position IN ('lead','worker')),
  model        TEXT NOT NULL DEFAULT 'sonnet',
  background   TEXT NOT NULL DEFAULT '',
  instructions TEXT NOT NULL DEFAULT '',
  done_def     TEXT NOT NULL DEFAULT '',
  tools        TEXT NOT NULL DEFAULT '[]', -- JSON: ["write","shell","git","web"]
  session_id   TEXT NOT NULL DEFAULT '',   -- for --resume
  prompt_hash  TEXT NOT NULL DEFAULT '',   -- hash of the system prompt the session was created with
  created_at   TEXT NOT NULL
);
-- exactly one lead per project: partial unique index
CREATE UNIQUE INDEX one_lead ON agents(project_id) WHERE position = 'lead';

CREATE TABLE tasks (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  number      INTEGER NOT NULL,            -- shown as T-<number>, incremented per project
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  assignee_id INTEGER NOT NULL REFERENCES agents(id),
  status      TEXT NOT NULL CHECK (status IN ('queued','in_progress','review','done','blocked')),
  result      TEXT NOT NULL DEFAULT '',    -- the last report_done / the worker's final text
  feedback    TEXT NOT NULL DEFAULT '',    -- the last send_back
  send_backs  INTEGER NOT NULL DEFAULT 0,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL,
  UNIQUE (project_id, number)
);

CREATE TABLE runs (
  id         TEXT PRIMARY KEY,             -- same format as now: 20260929-130056-af8b6e
  agent_id   INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id    INTEGER REFERENCES tasks(id), -- NULL for the lead's runs or direct messages
  status     TEXT NOT NULL CHECK (status IN ('running','done','failed','stopped','interrupted')),
  started_at TEXT NOT NULL,
  ended_at   TEXT,
  cost_usd   REAL,                         -- from the `result` event
  error      TEXT NOT NULL DEFAULT ''
);
-- log: ~/.foreman/logs/runs/<id>.jsonl

CREATE TABLE messages (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id   INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE, -- the thread
  kind       TEXT NOT NULL CHECK (kind IN ('msg','event')),
  author     TEXT NOT NULL,                -- 'user' or the agent's name; '' for event
  text       TEXT NOT NULL,
  run_id     TEXT,                         -- the run that produced the message (link to the log)
  delivered  INTEGER NOT NULL DEFAULT 1,   -- 0 = message from the user that has not reached the agent yet
  created_at TEXT NOT NULL
);
```

The displayed status of the project is **computed, not stored**:
- `Paused` if `paused = 1`;
- otherwise `Running` if there are active runs or `queued` tasks;
- otherwise `Idle`.

The status of an agent:
- `Working` if it has an active run;
- `Queued` if it has `queued` tasks or undelivered messages;
- otherwise `Idle`.

Deletions:
- deleting an agent with tasks is refused (409);
- deleting a project deletes everything in cascade, but does not touch the work folder.

## 4. The MCP server (`internal/mcp`)

- **Endpoint:** `POST /mcp/{token}` on the existing HTTP server. It is the MCP "streamable HTTP" transport, but only the simple variant: JSON request and JSON response, no SSE stream on this endpoint.
- **Supported JSON-RPC 2.0 methods:**
  - `initialize`: answers with `protocolVersion`, `capabilities: {tools: {}}` and `serverInfo`;
  - `notifications/initialized`: answers with 202, no body;
  - `tools/list`;
  - `tools/call`;
  - any other method returns the error `-32601`. Claude first sends `server/discover`, and `-32601` is the correct answer;
  - `GET` on the endpoint returns 405, because we offer no server -> client stream. Verified on 2026-09-29 with Claude Code 2.1.284: the connection works.
- **Token:** 32 random bytes, in hex. It is generated at the start of each run and kept in memory as `token -> {projectID, agentID, runID, taskID}`. It is deleted when the run ends. An unknown token gets 404.
- **The tool list** depends on the agent's position, so that a worker does not see the lead's tools.
- **The server name** in config is `team`, so in Claude the tools appear as `mcp__team__<name>`.

### Tools for the lead

| Tool | Input | Effect |
|---|---|---|
| `create_task` | `title` (string), `description` (string), `assignee` (worker name) | New task in `queued`. Error if the worker does not exist or is the lead itself. Returns `T-<n>`. |
| `list_tasks` | optional `status` | Text list: `T-n [status] title -> worker` plus the result for the tasks in `review` or `blocked`. |
| `accept_task` | `task` ("T-3" or 3), `note` (optional) | `review` or `blocked` -> `done`. |
| `send_back` | `task`, `feedback` (required) | `review` -> `queued`, with `feedback` saved and `send_backs++`. If `send_backs` reaches 3, the task goes to `blocked`, and the lead gets the message "task blocked, the user decides". |

### Tools for the worker

| Tool | Input | Effect |
|---|---|---|
| `report_done` | `summary` (string) | The run's current task goes to `review`, with `result = summary`. Error if the run has no task (direct message from the user). |

Each successful tool:
- writes an `event` message in the right thread, for example "created T-4 for Rook" in the lead's thread;
- publishes an event on the project's SSE stream;
- sends a signal to the scheduler.

Validation errors return `isError: true` with a message in Romanian, without diacritics, clear for the agent.

## 5. The scheduler (`internal/team`)

There is a single goroutine per process. It reads a signal channel (`kick(projectID)`) and, at each signal, reconciles the project. It keeps no state of its own: the source of truth is the DB, plus the list of active runs from the runner.

**Reconciling a project** (skipped if the project is `paused`):
1. **Workers.** The `queued` tasks are taken in `number` order. For each task whose worker has no active run, as long as the number of active workers is below `max_parallel`, the task goes to `in_progress` and a worker run is started.
2. **Direct messages to workers.** For each worker without an active run, with undelivered messages and without `queued` tasks, a direct-message run (without task) is started.
3. **Lead.** If the lead has no active run and there are undelivered notifications (messages from the user or worker events marked for the lead), a lead run is started that delivers them all at once.

**The notifications for the lead** are `messages` rows in the lead's thread, with `delivered = 0`:
- the user's messages;
- the copies of messages to workers ("You -> Rook: ...");
- the events "Rook finished T-3 (review): <summary>" and "Rook's run on T-3 failed: <reason>".

A normal `event` is `delivered = 1`. Only those that must be read by the lead have `delivered = 0`.

**When a run ends** (callback from the runner):
- `runs` gets status, `ended_at`, `cost_usd` and `error`;
- the agent's final text (the `result` field of the `result` event) becomes a `msg` message in its thread;
- if it is a worker run and the task is still `in_progress` (the worker did not call `report_done`), the task goes to `review` with `result` = the final text, or "run failed: <reason>" if the run failed;
- if the task reached `review` by any path, the notification for the lead is added;
- at the end, `kick(projectID)`.

**Stop team:** `paused = 1`, all the project's active runs are stopped (kill on process group) and the `in_progress` tasks go back to `queued`. **Resume:** `paused = 0`, then `kick`.

**At server start:** the `running` runs become `interrupted`, the `in_progress` tasks become `queued`, and all projects get `paused = 1`. Nothing starts on its own.

**User actions on `blocked` tasks** (buttons on the card):
- `Accept` -> `done`;
- `Unblock` -> `queued`, with `send_backs = 0`.

## 6. Starting a run

The existing runner (`internal/runner`) stays: it starts the process, parses stream-json, writes the log, does the SSE broadcast and stops the whole process group. Only the command building changes, which now comes from `internal/prompt`:

```
claude -p <the turn message>
  --output-format stream-json --verbose
  --model <agent.model>
  --append-system-prompt <compiled system prompt>
  --setting-sources user
  --settings <inline JSON: permissions.allow + permissions.deny>
  --mcp-config <inline JSON: {"mcpServers":{"team":{"type":"http","url":"http://127.0.0.1:<port>/mcp/<token>"}}}>
  --strict-mcp-config
  --max-budget-usd <project.budget_usd>
  [--resume <agent.session_id>]
cwd = project.workdir
```

**Sessions and system prompt.** Claude Code records the system prompt at the first request of a session and resends it unchanged on every `--resume`. Therefore:
- **the system prompt contains only stable data:** the agent's role, its fields, the project's goal and context, the "How you work" block;
- **the dynamic state goes in the turn message:** the current team, the task and the feedback, the notifications;
- at each run `sha256` is computed on the system prompt. If it differs from `agent.prompt_hash`, a new session is started (without `--resume`) and an event is written in the thread: "instructions changed, new session";
- `session_id` is saved from the `system/init` event, as now.

**The turn message, by run type:**
- **Worker with task:**
  ```
  Team: <list>
  Task T-3: <title>
  <description>
  [Feedback from <lead> on the previous attempt: <feedback>]
  [New messages from the user: ...]
  ```
- **Worker, direct message:** `Message from the user: <text>` (all undelivered messages are delivered). The lead is already in copy through the notification.
- **Lead:**
  ```
  Team: <list with status>
  Notifications:
  - The user: <text>
  - Rook finished T-3: <summary>
  ...
  ```

### The compiled prompt (`internal/prompt`)

```
# Role
You are <name>, <role>, <lead|worker> in the project <project>. <You report to the user | You report to <lead> (lead).>
# Background
<background>
# Instructions
<instructions>
# When you finish a task
<worker: Call report_done with: <done_def> | lead: When the goal is reached, write the user a summary: <done_def>>
# Project
Goal: <goal>
Shared context:
<context>
# How you work
<fixed text for lead or worker, see below>
```

Sections with empty content are omitted. `internal/prompt` also exposes a `Preview(agent, project)`, used by the editor for the live preview.

**"How you work", lead:** You are the team's coordinator. Analyze the goal and read the code if you need context. Break the work into small, clear and verifiable tasks and create them with `create_task`, each assigned to a worker that fits the role. Do not do the workers' work yourself. When you receive results, verify them (you may read the modified files) and call `accept_task` or `send_back` with concrete feedback. Use `list_tasks` to see the state. When the goal is reached, write the user a summary.

**"How you work", worker:** Work only on the task you received. Do not modify things outside the task. When you finish, call `report_done` with the requested summary. If something is unclear or blocked, call `report_done` explaining the problem, instead of guessing.

### Permissions (inline `--settings`)

| Tool checked in the UI | `permissions.allow` |
|---|---|
| always | `Read`, `Glob`, `Grep`, `mcp__team__*` |
| `write` | `Edit`, `Write`, `NotebookEdit` |
| `shell` | `Bash` |
| `git` (without full shell) | `Bash(git status:*)`, `Bash(git diff:*)`, `Bash(git log:*)`, `Bash(git add:*)`, `Bash(git commit:*)`, `Bash(git checkout -b:*)` |
| `web` | `WebSearch`, `WebFetch` |

`permissions.deny` is fixed for all agents:
- risky actions: `Bash(git push:*)`, `Bash(rm -rf:*)`, `Bash(sudo:*)`, `Bash(npm install:*)`, `Bash(composer require:*)`, `Bash(go get:*)`, `Bash(pip install:*)`, `Bash(brew install:*)`;
- internal Claude Code tools that overlap with the team: `TaskCreate`, `TaskUpdate`, `TaskList`, `TaskGet`, `TodoWrite`, `Agent`.

The probe of 2026-09-29 showed that, without this deny, the lead uses `TaskCreate` (the internal task list) instead of `mcp__team__create_task`. With deny, it calls our tool. These internal tools do not ask for permission in `-p`, so they must be blocked explicitly.

In `-p` everything missing from `allow` or appearing in `deny` is refused automatically. This was verified on 2026-09-29 for `allow`. `--setting-sources user` keeps the user's global settings and ignores `.claude/settings.json` from the repo. `CLAUDE.md` from the project folder is still loaded.

## 7. HTTP API (`internal/web`)

All answers are JSON. Errors have the form `{"error": "..."}` (in Romanian, without diacritics), with 400 / 404 / 409.

| Method and route | What it does |
|---|---|
| `GET /api/info` | `{name}`, i.e. AppName, for the title in the UI |
| `GET /api/projects` | the list, with computed status, the team (name, position) and progress (done/total) |
| `POST /api/projects` | creates the project and the default lead (name "Lead", model `sonnet`, without write tools). Validates: non-empty name, absolute and existing `workdir`. |
| `GET /api/projects/{id}` | the project, the agents with status and current task, the tasks |
| `PUT /api/projects/{id}` | edits the project's fields |
| `DELETE /api/projects/{id}` | 409 if it has active runs |
| `POST /api/projects/{id}/stop` · `/resume` | Stop team / Resume |
| `POST /api/projects/{id}/agents` | new agent (worker; the lead already exists) |
| `PUT /api/agents/{id}` · `DELETE /api/agents/{id}` | edit / delete (409 if it has tasks or an active run) |
| `POST /api/prompt-preview` | body = the agent's fields + `project_id`, returns the compiled prompt |
| `GET /api/agents/{id}/messages` | the thread, chronological |
| `POST /api/agents/{id}/messages` | message from the user: `delivered = 0`, and if it is a worker, also a copy in the lead's thread; then `kick` |
| `POST /api/tasks/{id}/accept` · `/unblock` | only for `blocked` tasks |
| `GET /api/projects/{id}/events` | SSE: `task`, `message`, `agent`, `project` (payload = the updated object) |
| `GET /api/runs/{id}/events` | existing SSE, live output of a run |
| `POST /mcp/{token}` | the MCP server |

The old routes `/api/agents` (the list from folders), `/api/agents/{name}/runs` and `/reset` go away.

## 8. UI (`internal/web/static`)

- **Technology:** vanilla HTML and JS, no build step, embedded with `embed`. Files: `index.html`, `app.js`, `app.css`, `fonts/`. The routes are in the hash: `#/`, `#/new`, `#/p/{id}`, `#/p/{id}/edit`, `#/p/{id}/agent/new`, `#/p/{id}/agent/{aid}`.
- **Style:** follows the Foreman mockups. Dark theme, the lead in amber `#e5a54b`, the workers in teal `#6cc3b4`. The fonts Space Grotesk (titles), IBM Plex Sans (text) and JetBrains Mono (models, IDs) are embedded as woff2, so it works offline. The UI texts are in Romanian, without diacritics.
- **Sidebar:** logo, AppName, "Projects" link.

**Screens:**
1. **Projects (`#/`):** grid of cards with name, status pill, goal, team avatars (initials; lead amber, workers teal), "X of Y tasks" with a progress bar. The last card is "New project".
2. **New project / edit (`#/new`, `#/p/{id}/edit`):** brief (name, goal, shared context, work folder), then "Parallel workers" and "Budget per run (USD)". After creation the workspace opens, where the team is built with "Add agent".
3. **Workspace (`#/p/{id}`):**
   - header: breadcrumb, name, status pill, goal, the buttons "Project instructions" (edit) and "Stop team" / "Resume";
   - Team: the lead's card, then the workers' cards, each with a status dot (Working / Idle / Queued), the current task, model and edit button. Clicking a card selects the thread in the console;
   - Board: 4 columns (Queued / In progress / Review / Done). The card shows `T-n`, the title and the assignee's avatar. `blocked` tasks appear in the Review column with a "Blocked" badge and the buttons Accept / Unblock. Clicking a card opens a panel with description, feedback and result;
   - Console (right): the thread of the selected agent. The user's messages are aligned right, the agent's left, the events are gray rows. If the agent has an active run, a "live" block appears with the run's output, the tool calls collapsed on one line. Below is the input, and for a worker the note "The lead is in copy" appears.
4. **Agent editor:** Identity (name, role, lead/worker read-only), Model (select opus / sonnet / haiku), Background / Instructions / Definition of done, tool checkboxes (Write files, Shell commands, Git, Web) and the live preview of the prompt (debounce 300 ms, through `POST /api/prompt-preview`).

**Live:** the workspace opens the project's SSE stream and updates the board, the cards and the thread in place. For the selected agent that has an active run, the run's stream is also opened. Reconnection is automatic (EventSource). On reconnect the full state is reloaded with `GET /api/projects/{id}`.

## 9. Code structure

```
cmd/foreman/          CLI: start [--port] [--no-open], clean shutdown
internal/config/      AppName, paths (~/.foreman, db, logs)
internal/store/       SQLite: open, migrations, typed queries
internal/prompt/      system prompt, turn message, settings JSON, mcp-config JSON (pure functions)
internal/runner/      claude process, stream-json, log, broadcast, stop (existing, adapted)
internal/mcp/         JSON-RPC HTTP handler, token -> run registry, tools
internal/team/        scheduler: kick, reconciliation, callback at run end, stop/resume, recovery at startup
internal/web/         API, project SSE, embedded UI
```

- `internal/agent` is deleted.
- Dependencies: only `team` knows `store`, `runner`, `mcp` and `prompt`. `mcp` does no business logic: it calls an interface implemented by `team` (`CreateTask`, `ReportDone`...), so that it stays testable.
- `runner` is used by `team` through the `Starter` interface, so that the tests can replace it with a fake.
- The only new dependency: `modernc.org/sqlite`.

## 10. Errors and edge cases

- **Invalid MCP tool** (nonexistent task, unknown worker, wrong status, `report_done` without task): `isError: true` is returned with a clear message, without changing the state.
- **`claude` exits with an error, exceeds its budget or is stopped:** the run becomes `failed` / `stopped`, with `error` filled in. A worker's task goes to `review` with "run failed: <reason>", and the lead is notified. The lead decides: `send_back` or `accept_task`.
- **The lead fails:** the event stays in its thread and is not retried automatically. The user's next message wakes it again.
- **The work folder disappears:** starting the run fails, the project goes on pause and a message appears in the lead's thread.
- **DB errors in the scheduler:** logged, and the project is skipped at that kick. The server does not stop.
- **The port:** the MCP URL uses the real port the server listens on.

## 11. The application name

- `internal/config`: `const AppName = "foreman"`. From it are derived: the folder `~/.<AppName>`, the file `<AppName>.db`, the CLI texts and `/api/info`.
- The binary is built from `cmd/foreman`. The Go module is renamed from `agentdash` to `foreman`.
- **Later renaming:** you change the constant, rename `cmd/<name>`, run `go mod edit -module <name>` and replace the imports.
- `~/.agentdash` is not migrated (it contained only the demo agent and test logs).
- README and CLAUDE.md are updated with the new model.

## 12. Testing

- **`store`:** tests on a temporary database (`t.TempDir()`), for migrations, CRUD, lead uniqueness, the per-project `T-n` numbering and cascade.
- **`prompt`:** tests on the system prompt (empty sections omitted, lead vs worker), on the turn message (with and without feedback/notifications), on the settings JSON (tool mapping and the `deny` list) and on the mcp-config.
- **`mcp`:** tests with `httptest` for `initialize`, `tools/list` (lead and worker see different sets), `tools/call` with success and with each validation, plus unknown token -> 404.
- **`team`:** fake runner and real store. Full flow: user message -> lead run -> `create_task` x2 -> 2 worker runs, respecting `max_parallel` -> `report_done` -> lead notified in a single run -> `send_back` -> worker with `--resume` and feedback -> `accept_task` -> done. Plus: the third `send_back` -> `blocked`, a worker that does not call `report_done`, Stop / Resume, recovery at startup.
- **Manual end to end with real Claude:** a temporary project (a folder with a README), a lead plus 2 workers, a small goal like "add 2 text files with X and Y". The live board, the costs and the direct chat with a worker are checked.
- **Conventions:** `go vet ./...`, `go build -race ./...`, cross-compile darwin/arm64 and windows.

## 13. Verified risks (probe of 2026-09-29, Claude Code 2.1.284)

1. **Inline MCP HTTP:** works. The server answers plain JSON, and the tools appear as `mcp__team__*`, are discovered through ToolSearch and are called without refusal when they are in `allow`. A deny on the internal task tools is needed (section 6).
2. **`--append-system-prompt` with `--resume`:** the help confirms that the prompt is recorded at the first request. The `prompt_hash` rule from section 6 covers the case.
3. **`--max-budget-usd`:** the run stops, and the `result` event comes with `subtype: "error_max_budget_usd"`, `is_error: true`, `errors: ["Reached maximum budget ($X)"]` and `result` null. The limit is checked between turns, so the real cost may slightly exceed the budget.
