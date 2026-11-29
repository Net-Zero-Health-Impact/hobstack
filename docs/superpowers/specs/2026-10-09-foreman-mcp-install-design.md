# Foreman: search and Install for MCP servers in the Library

Date: 2026-10-09
Status: implemented (2026-10-09).

## Goal

Today an MCP server gets into the Library only when proposed by an agent (`propose_library_item`) or made by hand (the start command
written by the user). The user wants: "when I want to add an MCP, to be able to just search for one and Install".

Decisions made with the user:
- Main source: the **official MCP registry** (registry.modelcontextprotocol.io) — search, then Install.
- Secondary source: **the servers from the user's Claude configurations** (`~/.claude.json` and Claude Desktop),
  on the same screen, under "From your Claude".

Out of scope: pasting an `mcpServers` JSON, automatic update to new versions from the registry, remote servers
that require headers (Authorization etc.), local servers that require positional arguments with no default value.

## 1. The screen

Library -> MCP -> "Add MCP server" button (page `#/library/mcp/add`):

- Search field at the top (300 ms debounce, minimum 2 characters; with no text: the registry's first results). Results:
  title (or name), description (one line), the type (`local · npx` / `local · uvx` / `local · docker` / `remote`), the version,
  and the **Install** button. Only the latest version of each server. "Load more" when the registry has `nextCursor`.
- If the registry does not respond (timeout, rate exceeded): message "The MCP registry is not reachable right now. Try again in a
  minute." + Retry button; the "From your Claude" section stays usable.
- The **From your Claude** section: the servers from `~/.claude.json` (the top-level `mcpServers` key and those in `projects.*`)
  and from Claude Desktop (`~/Library/Application Support/Claude/claude_desktop_config.json` on macOS; `%APPDATA%\Claude\`
  on Windows), with the source ("Claude Code" / "Claude Desktop") and Install. Missing files are ignored.
- A server that already exists in the Library (same name, or same command+arguments / same URL) shows as "In library".

## 2. Install

The install window shows:
- **Name in Library**: suggested from the server's name (`io.github.user/foo-mcp` -> `foo-mcp`), form `[a-z0-9-]`, unique;
  editable.
- **What will run**: for local, the exact command built (see below); for remote, the URL.
- **Environment variables**: the list of names (with the description from the registry and "required" / "secret"). From the registry only the
  required variables become `Secrets` (the optional ones are shown, not saved, because a secret with no value stops
  the server for agents); from the Claude configurations all of them. The values are given per project in Instructions > Library, as today. From the Claude configurations only
  the variable names are taken, NEVER the values.
- A checkbox "Enable in <the current project>" if the user came from a project (the "Add MCP server" link from
  Instructions > Library), otherwise absent.
- The **Install** button: confirms the exact command (like Publish today), then:
  1. creates the element `kind = mcp`, `status = published`, `made_by` = You, with `transport`, `command` + `args` or `url`,
     `secrets`, `description` (from the registry / "From Claude Code config");
  2. tests: for local `library.ProbeMCP(command, args, env, 30s)`, with env = the values of the secrets already given in the
     current project (if any), otherwise empty; for remote, the same probe that Publish does today for remote
     (or no probe, if none exists today);
  3. probe succeeded -> `tool_names` saved; probe failed -> the element is NOT created, and the window shows the error and
     "Install without test" (after a confirmation), which creates it with empty `tool_names` — like "Publish without test" today.
  4. "Enable in project" checked -> installed and enabled in the project (the same path as today's install button).

Building the command from the registry (only `packages` with `transport.type = "stdio"`):
- `registryType = npm`  -> `npx -y <identifier>@<version>`
- `registryType = pypi` -> `uvx <identifier>==<version>`
- `registryType = oci`  -> `docker run -i --rm <identifier>:<version>` (+ `-e NAME` for each environment variable)
- `packageArguments` with `isRequired` and no default value -> the server is shown but Install is disabled with the reason
  "Needs arguments Foreman can't fill in yet". Arguments with a default value are added.
- Remote: the first `remotes[]` with `type` `streamable-http` or `sse`; if it has required `headers` -> Install disabled
  ("Needs headers; not supported yet").
- Another `registryType` / transport -> not shown.

## 3. Safety

- Installing runs code on the machine (npx / uvx / docker): the exact command is shown and confirmed before the probe.
- The requests to the registry are made by the foreman server (GET, no credentials), with a 10 s timeout and an in-memory cache of 10 min
  on (search, cursor); the browser does not leave localhost.
- The values of the variables from the Claude configurations are not read in the UI and are not saved (only the names).
- Credentials in the command, the arguments and the URLs from the Claude configurations (password / token in the URL, parameters and
  options with a credential name, NAME=value, headers, JSON with credential keys, and in arguments with spaces) become
  `<hidden>` before they leave the server, and the server cannot be installed ("Has a credential in its arguments or URL; move it
  to env in your Claude config, then install"). Accepted limit: a secret found only in a URL's path or a value with no
  name by which to be recognized (e.g. a Slack webhook's path) cannot be found; the user confirms the exact
  command before Install.
- The registry's name, description and command are external data: displayed through `el()`, the command goes through the
  existing validation (`library.ValidateInput`).

## 4. Server

- `GET /api/library/registry?search=&cursor=` -> `{ servers: [ { id, name, title, description, version, kind:
  "local"|"remote", runtime: "npx"|"uvx"|"docker"|"", command, args[], url, env: [{name, description, required,
  secret}], suggestedName, installable, reason, inLibrary } ], nextCursor }` (normalized from `/v0/servers?search=&cursor=
  &version=latest`, only what can be built; new package `internal/mcpregistry`).
- `GET /api/library/local-mcp` -> `{ servers: [ { source: "Claude Code"|"Claude Desktop", name, kind, command, args,
  url, env: [{name}], suggestedName, inLibrary } ] }` (no values).
- `POST /api/library/install-mcp` `{ name, description, kind, command, args, url, secrets[], skipTest, projectId? }` ->
  201 element | 409 name taken | 422 `{ error, testFailed: true }` when the probe fails (without skipTest).

## 5. Tests

- mcpregistry: normalization on real responses saved as test files (npm, pypi, oci, remote, remote with headers,
  required argument), cache, timeout -> clear error (httptest test server).
- local configs: reading both files (top-level + projects), missing file / invalid JSON ignored, env values do not leave.
- install: published creation, name taken 409, failed probe 422 and nothing created, skipTest creates with empty tool_names, enable in
  project; probe with a test MCP server (it already exists in the library tests).
- web/UI: screenshots (empty instance, fake claude, the registry replaced by a local test server through the environment
  variable `FOREMAN_MCP_REGISTRY_URL` only for tests) at 1440 and 390: search, results, the install window, registry
  error.

## Stages

1. `internal/mcpregistry` (client + normalization + cache) and reading the Claude configurations.
2. Install (store/library + web) with the probe.
3. UI (the Add MCP server page, the install window, the link from Instructions > Library).
4. CLAUDE.md.
