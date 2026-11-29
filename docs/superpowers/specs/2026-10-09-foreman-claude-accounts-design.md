# Foreman: Claude account per project

Date: 2026-10-09
Status: implemented (2026-10-09).

## Goal

The user wants to separate work from personal: the company's projects run on the company's Claude Team subscription,
the rest on the personal account (the one logged in the CLI). Today all `claude` runs use the login from `~/.claude`.

Decisions made with the user:
- The work account is a **Claude Team subscription**: authentication through `CLAUDE_CODE_OAUTH_TOKEN` (generated with
  `claude setup-token`), not `CLAUDE_CONFIG_DIR` and not an API key.
- A project sits on **a single account**, chosen by the user; no automatic switching.
- **Fail closed**: a project with an account never falls back to the default account.
- Changing the account on a project **resets the agents' sessions** (like "New chat"), so that a conversation does not pass
  from one account to another through `--resume`.

Out of scope: API keys / Bedrock / Vertex / `ANTHROPIC_BASE_URL`, automatic switching at rate limit, account per agent,
separate cost per account in Stats, multiple config directories.

## Why `CLAUDE_CODE_OAUTH_TOKEN`

Verified with claude 2.1.295:
- the variable has priority over the keychain login (`claude auth status` shows `authMethod: "oauth_token"`);
- `configDirectory` and `projectsDirectory` stay `~/.claude`: the user settings (`--setting-sources user`), the plugins and
  the sessions stay the same, so `--resume` keeps working;
- `auth status` does **not** validate the token and does not show the account; validation requires a real run (see Check).

`CLAUDE_CONFIG_DIR` would have changed both the user settings and the place of the sessions; rejected.

## Data

Migration 025 (`025_claude_accounts.sql`). Migrations are applied by position, not by name: if `task-move-delete` (which
also has a planned 025) lands first on main, this one becomes 026 before the merge.

```
claude_accounts
  id               INTEGER PRIMARY KEY
  name             TEXT NOT NULL UNIQUE      -- e.g. "Work"
  token            TEXT NOT NULL             -- CLAUDE_CODE_OAUTH_TOKEN
  created_at       DATETIME NOT NULL
  checked_at       DATETIME                  -- the last successful check
  last_error       TEXT NOT NULL DEFAULT ''  -- the last error (Check or a run with an authentication error)

projects.account_id  INTEGER REFERENCES claude_accounts(id)   -- NULL = Default (the logged-in CLI)
```

- The token never leaves the API: the answers have `hasToken` and `tokenHint` (the last 4 characters).
- `DeleteAccount` refuses if a project uses it (`ErrAccountInUse`, "Used by N projects").
- Store: `Accounts()`, `Account(id)`, `AddAccount`, `UpdateAccount(id, name, token)` (empty = unchanged), `DeleteAccount`,
  `SetAccountCheck(id, err string)` (empty = success: sets `checked_at`, clears `last_error`), `ProjectAccount(pid)`
  (nil = Default; `Account.Env()` gives the environment), `AccountProjects(id)`, `SetProjectAccount(pid, id, note)`.

## Running

- `runner.Spec` gets `Env []string` (`K=V` pairs added on top of the environment).
- `Manager.Start`: with non-empty `spec.Env`, `cmd.Env = cleanEnv(os.Environ())` + `spec.Env`; `cleanEnv` removes the inherited
  `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_BEDROCK`,
  `CLAUDE_CODE_USE_VERTEX` (otherwise they would win over the account's token). On Default (`spec.Env` empty) the environment
  stays untouched: Default = exactly what `claude` would do from the same shell.
- `store.ProjectAccount(pid)` returns the account (nil = Default); `Account.Env()` = `["CLAUDE_CODE_OAUTH_TOKEN=..."]`.
- Who uses it (the account of the project the agent runs in):
  - the team runs (`internal/team/run.go`), including the chat conversations;
  - the agent draft (`internal/draft`);
  - the folder wizard and the wizard chat (`internal/setup`, existing project);
  - linked projects: the work and the questions reach the root of the **target** project, which runs on the target's account.
- The "New project with AI" wizard: the session keeps the `accountID` chosen at step 1; the analysis and the chat run with it, and at
  creation it becomes `projects.account_id`.
- The Library probes do not run `claude`; unchanged.

## Known risks

- The token is in the environment of the `claude` process, so also in that of the Bash commands, of the stdio MCP servers and of the tools from
  Library: an agent with Shell can read it (`printenv`) and it would end up in the log / chat. On Default the credentials sit in the keychain.
  claude 2.1.295 has `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1` (removes credentials from subprocesses), but it also starts a
  "subprocess sandbox" with effects on permissions; it is not enabled until tested with a real token (the hint in Settings
  states the risk).
- The user's settings (`--setting-sources user`) may have an `env` / `apiKeyHelper` block that wins over the token;
  `cleanEnv` cleans only the process environment.

## Authentication errors (fail closed)

- The account cannot be missing (FK + `DeleteAccount` refuses) and cannot have an empty token (validation at Add/Update); any error when
  reading the account makes the run not start (`startFailed`: pause + note).
- A run that ends with an authentication error: `runner.IsAuthError(o.Error)` looks for (case-insensitive)
  `authentication_error`, `invalid api key`, `oauth token`, `not logged in`, `/login`, `api error: 401`. Then:
  `SetAccountCheck(id, message)`, the project goes on pause (anti-loop, as with `startFailed`), the task goes back to Queued.
  On Default only the pause + note (we have no account row).
- "Needs you": the **Claude account failed** card appears for the project whose account has a non-empty `last_error`:
  "Claude account ‹Work› failed: ‹message›" with **Open Settings**. It disappears when a Check succeeds; then the user
  starts the team (Start team), with no automatic resume.

## Changing the account on a project

- `PUT /api/projects/{id}` with a different `accountId`:
  - refused with 409 "Stop the team first." if the project has active runs;
  - otherwise, in a transaction: the new `account_id` + for each agent of the project what "New chat" does
    (`session_id = ''`, `prompt_hash = ''`, `chat_from` = the last message). The history stays, visible through "Earlier messages".
- The wizard sessions are not affected (they are only in memory and tied to the project's creation).

## Check

`POST /api/accounts/{id}/check` (and automatically after Add / Replace token), timeout 60 s:

```
claude -p "Reply with OK" --model haiku --output-format json \
  --setting-sources user --tools ""
```

running in an empty temporary directory (no tools, so a single turn), with `cleanEnv` + the account's token. A `result` without `is_error` is a success;
otherwise the message goes into `last_error`. It costs as much as a short message; it does not count in Total cost.
`GET /api/accounts/default` runs `claude auth status` and returns `email` + `subscriptionType` (informational only).

## API

- `GET /api/accounts` → the list (without token) + `projects` (how many projects use it); `GET /api/accounts/default` → email,
  subscription (separate: `claude auth status` takes ~0.5 s).
- `POST /api/accounts` `{name, token}`; `PUT /api/accounts/{id}` `{name?, token?}`; `DELETE /api/accounts/{id}`.
- `POST /api/accounts/{id}/check`.
- Project: `accountId` (0/absent = Default) in GET/POST/PUT; `accountName` in the project list.
- Setup: `accountId` in the analysis start request.

## UI

**Settings > Claude accounts** (new section in `settings.js`, above the command rules):
- A fixed row "Default · the logged-in CLI" with email and subscription.
- Per account: name, `••••abcd`, state ("Works · checked 2h ago" / the error in red), "Used by N projects",
  **Check**, **Replace token**, **Delete** (disabled when in use).
- **+ Add account**: name + token; hint: "Log in with the work account in a terminal and run `claude setup-token`;
  paste the token here." The account is saved even if the Check fails (it appears red).

**The project form** ("How the team works"): a **Claude account** select (Default + the accounts). On change on an
existing project, an inline confirmation: "Agents start new Claude sessions on the new account. Earlier messages stay saved."

**The "New project with AI" wizard**: the same select at step 1, next to "Model for the analysis".

**Visibility**: a badge with the account name in the Projects table and in the project header, only for projects
that are not on Default.

## Tests

- store: the migration, CRUD, `DeleteAccount` refused when in use, changing the account clears the agents' sessions.
- runner: `cleanEnv` + `Spec.Env` (with account, without account, inherited variables removed); `IsAuthError` on real messages.
- team: a project with an account without a token → `startFailed`; an outcome with an authentication error → pause + `last_error`.
- API: the token does not appear in any answer; 409 when changing the account with active runs.
- JS: `node --check` on the modified files (as .mjs); headless Chrome screenshot for Settings and the project form.
- `go vet ./...`, `go build -race`, cross-compile darwin/arm64 and windows.

## Order

1. Migration 025 + store (accounts, `account_id`, account change with session reset).
2. runner: `Spec.Env`, `cleanEnv`, `IsAuthError`; used in team, draft, setup.
3. Authentication errors: pause, `last_error`, the card in Needs you.
4. Accounts API + Check + default.
5. UI: Settings, the project form, wizard, badge.
