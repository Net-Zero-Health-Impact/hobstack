# Foreman: Library (tools, skills and MCP servers reused between projects)

Date: 2026-10-08
Status: implemented (2026-10-08). Mockups 09-13 from ../screenshots.

## Goal

An agent makes something useful in one project that is also useful in others (a script that generates PDFs, a set of rules
for Romanian texts, a read-only MCP server over a database). Today it stays buried in the project's repo.
Library gives it a common place:

- **Tools**: scripts that agents run from the shell (`pdf-offer --data offer.json`).
- **Skills**: instructions and checklists (`SKILL.md` + files) that Claude loads on its own when the task
  matches (`when: task edits user-facing text`).
- **MCP**: servers that give agents live access to a system (local, started by claude; or remote, through a URL).

Agents **propose**, the user **publishes**. Nothing reaches another project without a click from the user.

Out of scope (for now): a store / sync between machines, versions with branches, running the tools
in a separate sandbox (they run like any Bash command of the agent, with the same permissions), the "Agents" page
in the top bar (it is the sub-project "library of agents" from CLAUDE.md, separate).

## How they reach agents

The mechanism is `claude --plugin-dir <dir>` (one session, no global install), verified in `claude --help` 2.1.x:
a plugin can have `skills/`, `.mcp.json` and arbitrary files (we use `skills/` and `bin/`).

On every run, Foreman builds (or reuses, by a hash) a plugin per project:

```
~/.foreman/library/build/<project-id>-<hash>/
  .claude-plugin/plugin.json      {"name": "foreman-library"}
  skills/<skill>/SKILL.md (+ files)
  bin/<tool>/<entry>              the published scripts (copied, executable)
  bin/<tool>/run                  wrapper with the project's secrets, when the tool has secrets
```
(without `.mcp.json`: MCP servers go through `--mcp-config`, see below)

and adds `--plugin-dir` + a line in the prompt: `Library tools are in <dir>/bin: pdf-offer, vat-calc. Run them with Bash.`

**Spike results** (claude 2.1.x, in our mode `--setting-sources user --strict-mcp-config`):
1. skills from `--plugin-dir` load also with `--setting-sources user`: it works as planned.
2. `.mcp.json` from the plugin is ignored under `--strict-mcp-config`. So MCP servers reach it through our `--mcp-config`
   (the one with the `team` server); when a server has secrets, the config is written to a 0600 file (deleted at the
   end of the run) and `--mcp-config` receives the path, so the secrets do not appear on the command line.
3. MCP tools (`mcp__<server>__*`) must be explicitly allowed in `--settings`; Foreman adds the server to allow.

Decisions changed relative to the initial proposal:
- The plugin directory is per project and per hash of the entries (`build/<project>-<hash>/`), not just per project;
  it is reused as long as the entries do not change.
- The local MCP server probe (`tools/list`) runs at Publish, not at proposal: it starts a process outside
  claude's permission system, so we do not let it depend on what an agent writes. A local MCP proposal
  needs the Shell tool on the agent, and until Publish it shows as "Not tested".
- "Keep in project" never publishes; items created by the user are published directly.
- "Recent use": a tool counts when a Bash command contains `<build>/<project>-<hash>/bin/<name>/` (this project's build;
  copies in the repo and other projects do not count), an MCP server when the run calls `mcp__<name>__*`; one row per
  item and task, only for runs on a task (chat is not recorded). Skills are not tracked.
- The name `team` is reserved for MCP servers (it is the app's server).

## Data

```
library_items
  id, kind ('tool'|'skill'|'mcp'), name (unique per kind, [a-z0-9-]), description,
  status ('proposed'|'published'|'declined'|'unpublished'),
  source_project_id, source_task_id, made_by_agent_id (NULL if the user made it),
  needs TEXT  -- JSON: ["network", "write", "browser", "php"]
  secrets TEXT -- JSON: ["META_TOKEN"] (only the names; the values are per project)
  mcp_transport ('local'|'remote'), mcp_url (remote), created_at, published_at
library_versions
  id, item_id, version ('1.3'), files_path (~/.foreman/library/items/<id>/<version>/), lines, created_at, note
library_installs
  project_id, item_id, version_id, enabled, PRIMARY KEY (project_id, item_id)
library_secrets
  project_id, item_id, name, value  -- in the local database, like the rest of the data; not sent anywhere
library_uses
  item_id, task_id, agent_id, at  -- "Recent use" on a tool's or MCP server's page (not skill), only runs on a task (from Bash commands / MCP tool_use)
```

A version's files are copied from the project's repo into `~/.foreman/library/items/...` at publish time: a
later change in the repo does not change what the other projects run.

## How an agent proposes (new MCP tool)

`propose_library_item(kind, name, description, files, needs, secrets, when?)`, for any agent with the Write tool:

- `files`: paths from the agent's folder (max 20 files, max 1 MB total); for `skill`, `SKILL.md` is required;
  for local `mcp`, a start command (`command`, `args`) and the list of exposed tools (from `tools/list`, see below).
- The app copies the files into a proposals area and creates `library_items` with `status = proposed`.
- Response: `Proposed meta-post to the library. The user decides in Needs you; keep using it in this project meanwhile.`
- The card from mockup 13 ("Share to Tool library?") appears in chat, and a request in "Needs you" (like `agent_requests`).
- Limits: 3 open proposals per project; the same name open once.

For local `mcp`, the server is tested at **Publish** (not at proposal: the command is chosen by the agent): the app
starts it once (30 s timeout), asks for `tools/list` and saves the list. The command appears on the card and on the item's page, and
Publish asks for confirmation with the exact command. Items created by the user (POST /api/library) are not tested.
If the test fails (at Publish or Keep), the UI shows the error and "Publish without test" (after a confirmation with the command),
which sends `{skipTest: true}`; `tool_names` stays empty.

## What the user does

- **Publish**: `status = published`, version 1.0 (or +0.1 for a new version of the same name;
  *not implemented*: versioning through re-proposal, a published name cannot be proposed again). The source project has it
  installed automatically; the others see it in Library and install it with a click (from the item's page or from
  Instructions > Library). An item with `secrets` asks for the values at install ("Each project provides").
- **Review code**: the proposal's files. *Not implemented*: diff against the published version.
- **Decline** / **Keep in <project>**: stays installed only in the source project (`status = declined`, install kept).
- **Unpublish**: disappears from Library; projects that have it installed keep it at the current version, marked.

## UI (mockups)

- Top bar: `Projects | Library` (Agents comes with its own sub-project).
- `#/library/tools`, `#/library/skills`, `#/library/mcp`: big titles Tools / Skills / MCP, filters All / Mine /
  Recently added (for MCP: All / By agents / External), search, "+ New tool / skill / server".
- At the top, "Proposed · needs you": the proposal cards (Review code / Decline / Publish).
- Tools: table (Tool, What it does, Made by, Version). Skills: card grid + preview panel on the right.
  MCP: table (Server, Description, Runs, Tools, Made by) + the proposal card with "Exposes" and "Each project provides".
- An item's page (`#/library/tools/<name>`, mockup 12): Usage / Code / Versions, "Recent use", Type, Made by,
  Approved by (*not implemented*), Version, Needs, Unpublish.
- *Not implemented*: the "Library" list per agent in its editor (which installed items in the project it can use).

## Safety

- A published tool runs like any Bash command of the agent: it needs the Shell tool and the fixed deny
  (rm -rf, sudo, git push stay blocked). "Needs: network" is only informational until we have a sandbox.
- Secrets: only in `library_secrets`, put in `.mcp.json` / the environment of the run of the project that provided them; they do not enter the
  prompt, the UI log or the proposal copied into other projects.
- A proposal's code does not run in another project until it is published; publishing always shows the files (Review code).

## Implementation steps

1. Spike: the checks above with `--plugin-dir` (one day). If skills/MCP from the plugin do not work in our mode,
   the alternative: skills copied into `--add-dir` + text in the prompt, MCP through our `--mcp-config`.
2. Store + migration, without UI: items, versions, installs, the per-project plugin build.
3. Skills (the simplest: only text files).
4. Tools (scripts in `bin/`, "Recent use" from Bash commands).
5. Local and remote MCP, per-project secrets.
6. The agents' proposals (`propose_library_item`) and the card in chat.
