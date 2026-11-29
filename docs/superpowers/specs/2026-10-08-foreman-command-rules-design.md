# Foreman: command rules (Settings + per-project override + right of appeal)

Date: 2026-10-08
Status: implemented (2026-10-08).

## Goal

Today the list of blocked commands is fixed in code (`denyAlways` in `internal/prompt/settings.go`: `git push`, `rm -rf`,
`sudo`, `brew install`) and there is no way to change it or approve an exception. The user wants:

- a **Settings** page at the app level, where they decide which commands are allowed and which are not;
- a **per-project override** (here `git push` is allowed, here `docker` is forbidden);
- a **right of appeal**: when an agent is refused on an "ask" command, the user can approve it from Needs you.

Out of scope: a per-agent level (the checked tools remain), live approvals that stop the run
(`--permission-prompt-tool`), a real sandbox. The rules remain a safety net, not isolation.

## Model

A **rule** = a command prefix (`git push`, `rm -rf`, `docker`) + a state:

| State | What happens when an agent with Shell tries the command |
|---|---|
| **Allow** | It goes through. |
| **Ask** | Refused on the spot (the run continues); it appears in Needs you, where the user decides. |
| **Block** | Refused, with no question. |

- **Levels:** global (Settings) and per project. A project rule replaces the global rule with the same
  prefix and can add new prefixes. With no matching rule, the command is allowed (as today, for
  agents with Shell).
- **Matching:** the command is cut on `&&`, `||`, `;`, `|` (as in `bashMatches`); for each piece, the
  rule with the **longest prefix** that matches wins (whole words: `git push` catches `git push origin`, not
  `git pushx`). If any piece is Block -> Block; otherwise if any piece is Ask -> Ask; otherwise allowed.
- **For claude:** Ask and Block both go into `permissions.deny` in `--settings` as `Bash(<prefix>:*)`.
  Allow adds nothing (Shell already allows all of `Bash`); an Allow only removes the prefix from deny.
- **Claude's limit:** `deny` always wins over `allow`. A longer Allow under a shorter Ask/Block
  (`git` = Block, `git status` = Allow) cannot be expressed. The UI warns when such a combination is saved;
  in `--settings` the short prefix stays in deny (the strict one wins).
- **The agent's tools stay unchanged:** Write, Shell, Install packages, Git, Web. The rules apply only to
  terminal commands of agents with Shell. An agent without Shell stays with what the tools give it (Git = the list of
  git commands, Install packages = the installs).
- **Package installs** stay tied to the Install packages tool (they do not become rules).
- **They stay fixed and do not appear in Settings:** `TaskCreate`, `TaskUpdate`, `TaskList`, `TaskGet`, `TodoWrite`, `Agent`
  (coordination goes through Foreman) and writing only in the agent's folder.
- **The default rules** (set by the migration, and by "Reset to defaults"): `git push` = Ask, `rm -rf` = Ask,
  `brew install` = Ask, `sudo` = Block. Behavior compared to today: the same commands are refused, but three of
  them can be approved.

Valid prefix: 1..80 characters after whitespace normalization, only words separated by spaces, without the characters
`& | ; $ \` ( ) < > *` and without quotes. Stored normalized (single spaces, no spaces at the ends), case-sensitive.

## The right of appeal (Ask)

1. An agent with Shell tries an Ask command; claude refuses it (`permission_denials`, already read by
   `recordDenials` in `internal/team/run.go`).
2. `recordDenials` computes the rule that caught the command (the matching function above, on the project's effective
   rules). If it is **Ask**: a request in Needs you with `prefix` filled in (we reuse `access_requests`; repeated
   attempts by the same agent on the same prefix are aggregated, with a counter, as today). If it is **Block**: no request (only
   the event in the task's history, as today for the fixed list). Refusals of the fixed tools stay ignored.
3. The card in Needs you: "**Rook** wants to run `git push origin main`" (the last exact command), the task, the counter,
   and the buttons:
   - **Allow once:** a grant for (project, agent, prefix). On this agent's next run, the prefix is removed from
     deny; the grant is marked used when the run starts (a single run).
   - **Allow in this project:** the project rule `prefix = Allow` (for all agents with Shell in the project).
   - **Block:** the project rule `prefix = Block`.
   - **Dismiss:** closes the request; next time it asks again.
4. After **Allow once** / **Allow in this project**: the agent receives an undelivered message (it wakes it, as on the
   answer to `ask_user`): `You may now run "<command>" (<allowed once | allowed in this project> by the user).
   Run it again if you still need it.` If the request has a task and the task is not Done, the task goes back to the queue (as on
   `ask_user`). The request closes.
5. **Full autonomy** changes nothing here: Ask requests stay with the user (the root cannot widen permissions).
6. The existing "Enable Shell" / "Allow package installs" requests stay unchanged.

## The prompt

Agents with Shell receive in the system prompt a line with the commands on **Block** from the effective rules:
`These commands are blocked in this project; do not try them: sudo, ...`. Commands on Ask do not appear (the agent can
try them, and the user decides). The list goes into the prompt's hash, so a change to Block starts a new
session (accepted, as with any prompt change).

## Data (migration 023)

```
command_rules
  project_id INTEGER NOT NULL   -- 0 = global
  prefix     TEXT NOT NULL
  mode       TEXT NOT NULL CHECK (mode IN ('allow','ask','block'))
  updated_at TEXT NOT NULL
  PRIMARY KEY (project_id, prefix)
command_grants                   -- Allow once
  id, project_id, agent_id (FK ON DELETE CASCADE), prefix, created_at, used_at (NULL = unused)
access_requests + column prefix TEXT NOT NULL DEFAULT ''   -- '' = a tool request, as today
```

The project's rules are deleted with the project (explicit deletion in `DeleteProject`, `project_id` has no FK because
of 0). The migration inserts the 4 default global rules.

## API

```
GET  /api/settings/commands                    -> [{prefix, mode}]  (global)
PUT  /api/settings/commands  [{prefix, mode}]  -> 204  (replaces the global list; validation; 400 with a message)
POST /api/settings/commands/reset              -> 204
GET  /api/projects/{id}/commands               -> {global: [...], project: [...], effective: [...], warnings: [...]}
PUT  /api/projects/{id}/commands [{prefix, mode}] -> 204 (only the project's overrides)
POST /api/access/{id}/allow-once               -> 204
POST /api/access/{id}/allow-project            -> 204
POST /api/access/{id}/block-project            -> 204
(The existing Dismiss stays)
```

`warnings`: the Allow-under-Ask/Block combinations described above, as text.

## Running an agent

`prompt.Settings` receives the project's effective rules and the agent's unused grants:
`deny = fixed + packageRules (without Install packages) + Ask/Block (minus the prefixes with a grant)`. The used grants
are marked when the run starts (`startRun`). `AlwaysDeniedBash` / `NeedsPackages` (used by the access requests)
take the effective rules into account, not the fixed list.

## UI

- **Settings** (`#/settings`, a new link in the top bar, next to Projects | Library): the "Commands" section — a table
  Prefix (mono) / Allow · Ask · Block (toggle) / delete, "+ Add command", "Reset to defaults", the note about the limit
  (prefixes match by the start of the command; an agent with Shell can get around them, e.g. with `bash -c`). Immediate
  save. The page is designed to receive other settings later (sub-project 4).
- **Project settings** (the existing form): the "Commands" section — the inherited global rules, each with a
  select Inherit / Allow / Ask / Block, plus the project-only commands (+ Add); the warnings from `warnings`.
- **Needs you:** the "COMMAND · ASK" card with the exact command (mono), the agent, T-<nr>, the counter and the 4 buttons.
- **The guide** `docs/guide/safety.md` and `needs-you.md`: the rules table becomes "default", with Settings and override.

## Tests

- Matching: longest prefix, whole words, commands chained with `&&`/`;`/`|`, the project's override over the
  global, a new prefix only in the project.
- `Settings()`: Ask and Block in deny as `Bash(prefix:*)`, Allow removes the prefix, the grant removes the prefix, the fixed ones stay.
- `recordDenials`: refusal on Ask -> request with prefix; on Block -> no request; aggregation on the same prefix.
- Allow once: the grant consumed on the next run (the second run has the prefix in deny again); the agent woken; the task
  goes back to the queue. Allow in this project: the rule written, the request closed.
- Prefix validation (forbidden characters, length) and the migration (the 4 default rules; `user_version` 23).
- API: each route; the warnings.

## Stages

1. Store + migration: `command_rules`, `command_grants`, `access_requests.prefix`.
2. Matching and `prompt.Settings` with effective rules and grants; the line in the prompt.
3. `recordDenials` + the actions on the request (allow once / project / block) + waking the agent.
4. Settings + project API.
5. UI: Settings, the section in the project, the card in Needs you; the guide.
