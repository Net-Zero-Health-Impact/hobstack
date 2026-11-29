# Foreman: approving a command from "Needs you" holds for the whole task

Date: 2026-10-09
Status: implemented (2026-10-09).

## The problem

Agents run with `--permission-mode dontAsk`; the permissions are fixed when the run starts (inline `--settings`).
A "yes" in chat changes nothing, and the approval from "Needs you" does not always arrive:

1. **Agent with Shell, command on Ask** (`git push`, `rm -rf`...): "Allow once" puts a grant consumed at the *agent's next
   run, of any kind* (`TakeCommandGrants`). If that run is on another task or in chat, the grant is lost and
   the agent is refused again on the task you approved for.
2. **Agent without Shell** (e.g. the `git` tool, which only allows status/diff/log/add/commit/checkout -b): a refused
   `git stash` gives a card with "Enable Shell for X" (any Bash command, permanent) and Dismiss. There is no approval for only the
   command in question. Besides, `enableTool` (Enable Shell / Allow package installs) **does not wake the agent** and does not put
   the task back in the queue: you approve and nothing happens.
3. The agent does not know the permissions come from Foreman: it asks for approval in chat or through `ask_user` (the `howAsk` prompt
   even says "a permission ... call ask_user") and suggests `.claude/settings.local.json` or leaving "don't ask".

## Decisions made with the user

- An approval from "Needs you" must be enough: the agent is woken and retries on its own.
- The approval is on the **command prefix** (e.g. `git stash`), not on the whole Shell.
- It holds for the **whole task**: all the agent's runs on that task. A denial from chat (run without a task) is approved for
  chat, until "New chat".
- "Allow in this project" stays the permanent path (only for agents with Shell, as now). Block and the fixed denials
  (the deny from `denyFor`, e.g. package installs without the `packages` tool) cannot be bypassed through an approval.

Out of scope: approvals during the run (`--permission-prompt-tool`, sub-project 3), the approval card in chat,
Allow rules per project for agents without Shell.

## 1. Data: `command_grants` per task

Migration 029 (028 was already taken by account_usage):

```sql
DROP INDEX command_grants_open;
DELETE FROM command_grants WHERE used_at IS NOT NULL;   -- consumed grants no longer make sense
ALTER TABLE command_grants DROP COLUMN used_at;
ALTER TABLE access_requests ADD COLUMN kind TEXT NOT NULL DEFAULT '';  -- 'ask' / 'command' / '' (tool request)
UPDATE access_requests SET kind = 'ask' WHERE prefix <> '';
-- NULL = chat grant (runs without a task), until New chat
ALTER TABLE command_grants ADD COLUMN task_id INTEGER REFERENCES tasks(id) ON DELETE CASCADE;
CREATE INDEX command_grants_agent ON command_grants(agent_id, task_id);
```

The grants unused from before become chat grants (task_id NULL).

Store (`internal/store/commands.go`):
- `AddCommandGrant(projectID, agentID int64, taskID *int64, prefix string) error`: it does not insert a duplicate
  (same agent, task, prefix).
- `CommandGrants(agentID int64, taskID int64) ([]string, error)` replaces `TakeCommandGrants`: it returns the prefixes of the
  agent's grants for the run's task (`task_id = ?`), or the chat ones (`task_id IS NULL`) when
  `taskID == 0`. It marks nothing: the grant stays valid.
- `ClearChatGrants(agentID int64) error`: deletes the chat grants; called from `StartNewChat` (same transaction).

Expiry: a grant on a task applies only to runs on that task, so after Done/archiving it has no effect (there are no more
runs); on Reopen it is valid again, which is intended. A status filter is not needed. Deleting the task (cascade)
also deletes the grants.

In `startRun` (`internal/team/run.go`): `granted := CommandGrants(a.ID, taskID)`; the "put back on a failed
start" logic disappears (nothing is consumed anymore).

## 2. What a grant does in the run's permissions

`prompt.Settings` gets a new parameter `granted []string` (prefixes):
- each prefix becomes `Bash(<prefix>:*)` in **allow** (new: this way it works for agents without Shell too; for those with Shell it is
  redundant and harmless);
- `DenyPrefixes(rules, granted)` stays: the grant removes from deny only an Ask prefix, never a Block.

Deny wins in Claude Code, so Block and `denyFor` stay stronger. The check is also done at approval (section 4).

## 3. The prefix of a denial for an agent without Shell

In `recordDenials`, for `d.Tool == "Bash"`:
- **with Shell**: unchanged (Block = only an event; Ask = request on the rule's prefix).
- **without Shell** (new): for each piece of `splitCommand(cmd)` that is not already allowed to the agent (the allow from
  its tools + the current grants):
  - `MatchCommand` on the piece: Block = only an event; Ask = request on the rule's prefix (as with Shell);
  - otherwise, if the piece is in the fixed denials (`AlwaysDeniedBash`, e.g. `npm install` without `packages`): the old request,
    without a prefix (the card already has "Allow package installs");
  - otherwise: request on the prefix computed by `prompt.CommandPrefix(piece)`.

`prompt.CommandPrefix(cmd string) string`: the first word, plus the subcommand when the first word is a tool with
subcommands and the second word looks like a subcommand (`^[a-z][a-z0-9:-]*$`). Tools: `git npm npx pnpm yarn composer go
docker cargo make kubectl`, plus `php artisan` (two words, then the artisan command). Examples:
- `git stash push -u -m "x" -- app/` -> `git stash`
- `ls -la` -> `ls`
- `php artisan migrate --force` -> `php artisan migrate`
- `git -C dir status` -> no prefix (the second word is a flag; `git` would mean all of git): the tool request stays
  (Enable Shell). The same for interpreters and wrappers (bash, sh, env, sudo, xargs, python, node, php without artisan...).

The requests are merged as now (agent + tool + prefix, `count++`). A compound command that needs two prefixes gives
two cards (rare). To check at implementation with the real `claude`: whether `cd <folder> && ...` produces a denial on `cd`;
if so, `cd` goes into the fixed allow (`Bash(cd:*)`), since the agent can read everywhere anyway.

`accessView` gets `HasShell bool` (the card shows "Allow in this project" only with Shell).

## 4. The actions from "Needs you" and waking the agent

Team (`internal/team/commands.go`):
- `AllowCommandForTask(accessID)` replaces `AllowCommandOnce`: `AddCommandGrant` with `r.TaskID` (NULL = chat), then
  dismiss + `wakeForCommand` as now. The check at approval:
  - request on an Ask prefix: the rule is still Ask (as now, otherwise `ruleChangedError`);
  - request on a computed prefix: the prefix is not now Block and not in the fixed denials for the agent's tools
    (`AlwaysDeniedBash(prefix, a.Tools, rules)`), otherwise `ruleChangedError`.
  - Other open requests of the same agent with the same prefix and the same task are closed too.
- `AllowCommandInProject` / `BlockCommandInProject`: unchanged, only for requests on an Ask rule (an agent without
  Shell gets nothing from an Allow rule, and Block on a computed prefix is not requested); otherwise 409 with a clear message.
  The Ask requests and the computed ones are told apart by a new column `access_requests.kind` ('ask' / 'command', in
  migration 029; the old rows with a prefix are 'ask').
- `EnableTool(accessID, tool)` moves the logic from `web.enableTool` into team and calls `wakeForCommand` (with a message
  "You now have the Shell tool" / "...can install packages"): **fixes the bug** where the agent was not woken.

`wakeForCommand` stays: it puts the task back in the queue (the same conditions as now) and leaves an undelivered message. The text says
how long it holds: `You may now run commands starting with "git stash" on T-12 (allowed by the user). Run your command again.`
(in chat: `in this chat`).

API: `POST /api/access/{id}/allow-task` replaces `allow-once` (the only consumer is `access.js`).

UI (`static/js/access.js`), both kinds of card with a prefix look the same ("COMMAND · ASK" only for Ask rules,
"COMMAND" for computed prefixes):
- **Allow `git stash` on T-12** (or `in this chat` without a task), primary;
- Allow `git stash` in this project (only `hasShell`);
- Block (only for Ask rules, as now);
- Enable Shell for X (only without Shell, as a permanent option);
- Dismiss.

## 5. The agents' prompt

A new constant `howDenied`, added for all the agents (in all modes, including full autonomy):

> Command and tool permissions are set in Foreman, not in Claude Code settings. If something is denied, do not ask the
> user to allow it and do not suggest editing settings files or changing the
> permission mode: the denial already appears in the user's Needs you list, and approving it wakes you up. Say in one
> line what was denied and why you need it, then stop; do not report that work as finished while you wait. When you are told it is
> now allowed, run it again.

The text does not mention ask_user (in autonomous mode the prompt may not contain it, `TestSystemAutonomy`); the ask_user
tool's description says it is not for denied commands.

`howAsk` becomes "If you need a decision or information that only the user can give..." (without "a permission").

## 6. Stuck tasks

`stuckKind` (`internal/team/stuck.go`), the In progress case: a task with an open access request from the assignee on that
task is not "orphan" (it waits for the user, who already sees it in "Needs you"); otherwise the detector would nudge it and the agent
would be refused again. Store: `HasOpenAccessRequest(agentID, taskID int64) (bool, error)`.

## Tests

- store: migration 029 (the consumed grants disappear, the unused ones become chat grants); `AddCommandGrant` without duplicates;
  `CommandGrants` on task vs chat, without consumption; `StartNewChat` deletes the chat grants.
- prompt: `CommandPrefix` (the examples above, flag in position 2, `php artisan`); `Settings` with a grant puts
  `Bash(prefix:*)` in allow; a Block or a fixed deny stays in deny even with a grant.
- team: a `git stash` denial for an agent with only `git` gives a request on the `git stash` prefix with the task; `AllowCommandForTask`
  wakes the agent, puts the task back and the next two runs on the task get the grant, while a run on another task does not;
  approving a prefix that became Block is refused; `EnableTool` wakes the agent and puts the task back; a task with an open access
  request is not "stuck".
- web: `allow-task`, `allow-project` refused for an agent without Shell, `hasShell` in `accessView`.
- UI: checked with a screenshot (the card with a computed prefix and the Ask one).

## After review (2026-10-09)

- The requests are merged only on the same task (or all in chat); the agent is woken after the last approval on the task.
- Enable Shell closes all the agent's Bash tool/command requests; Allow in this project only for agents with Shell.
- Verified with claude 2.1.295 (`dontAsk`, agent with only `git`): `pwd`, `ls`, `cat`, `head`, `tail`, `wc`, `sort`, `uniq`,
  `grep`, `echo`, `find` (also in a pipe) and `cd` alone are allowed by claude without rules, so they make no cards.
  `cd sub && git ...` is refused even with `Bash(cd:*)` in allow (with Shell it passes): Enable Shell stays.
- A task with an open access request waits as for a question: it does not go to review on a run stopped without report_done and
  it is not put back in the queue on Stop team / restart.
- A computed prefix is refused at approval only on Block / fixed denial (an Ask rule lifts it with a grant); the prefixes go through
  NormalizePrefix; the package installs have several variants in the fixed denial.
