# Library: default items for all projects

## Why
The user wants a skill / MCP server / tool from Library to be switchable on once for all projects, with the
effect immediate, in existing projects too (not just a set copied when a project is created). A project that doesn't
want the item turns it off only for itself.

## Goals
- A "Default" flag on a published item in Library (tool, skill, MCP). While it is on, the item goes into all
  projects at the next run, on the latest version.
- A project can turn off a default item (and turn it back on).
- The keys (secrets) of a default MCP / tool are filled in once, globally; a project can set its own value.

## Non-goals
- Defaults per project category or per agent.
- Starter sets copied when the project is created.
- Agents cannot mark items as default (only the user, from the UI).

## Anti-goals
- A default item must not reach a project that turned it off, neither after a version update nor after the
  flag is removed and put back.
- Global secrets do not leave the API and do not appear in paths visible to agents (like per-project secrets today).

## Approaches
1. **Computed at run time (chosen).** `library_items.is_default` + a table of global secrets; a function
   `store.EffectiveInstalls(pid)` combines the project's installs with the default items. The explicit install wins.
   A single source of truth: the update, new projects and removing the flag work without other paths.
2. **Copied into every project.** Rows in `library_installs` on marking, on project creation, on every update.
   Rejected: "installed by me" can no longer be told apart from "came from default", removing the flag doesn't know what to delete,
   and every project creation path (form, wizard) has to remember to copy.

The user chose 1 and variant A for keys (global with a per-project override, not only per project / forbidden).

## Design

### Data (migration 041)
- `library_items.is_default INTEGER NOT NULL DEFAULT 0`.
- `library_default_secrets (item_id, name, value, PRIMARY KEY (item_id, name))`, item_id with ON DELETE CASCADE.
- A project's opt-out: the existing row in `library_installs` with `enabled = 0` (no new column). `version_id` is
  NOT NULL, so the off row gets the latest version at the moment it is turned off (it doesn't matter while it is off).

### Resolution rule (`store.EffectiveInstalls(pid) []LibraryInstall`)
- All rows of the project in `library_installs`, as today (the pinned version, their own `enabled`).
- Plus, for each item with `is_default = 1` and `status = published` that has no row in the project: a virtual
  install, `Enabled = true`, `VersionID` = the newest version (same order as `ListLibraryVersions`, `vs[0]`),
  marked `FromDefault = true` (new field, `json:"fromDefault"`). A default item with no version at all is skipped.
- Unpublished / declined items do not apply as default (removing them from Library removes them everywhere).

All the places that today read `ListInstalls` for "what the project has" move to `EffectiveInstalls`:
`library.Build` and `inputsHash`, `team.recordLibraryUses`, `team` mcp_requests (the server "is already installed"),
`web.listProjectLibrary`, `web.putProjectLibrary` (see below). `ListInstalls` stays for what is strictly the project's.

### Turning on the flag on an already installed item (user's decision: A)
- When the flag is turned on, the item's `enabled = 1` rows in all projects are deleted: those projects move to
  default (latest version, automatic updates). The `enabled = 0` rows stay and become opt-outs.
- While the item is default, Publish (`publishLocked`, which today calls `store.Install` on the source project) no longer writes the
  pinned row for the source project and never turns an `enabled = 0` row back on (anti-goal). For
  non-default items, Publish stays as it is, but still without turning a turned-off row back on.
- Removing the flag creates no rows: projects that only got it from default lose it (the behavior chosen at 1).

### The other turn-on paths (builder's decision, approved)
- All the paths that today call `installInProject` (the toggle in the project, approval / direct install of an MCP
  request, "Add "x" to this project" on the refused skill card, Add skill with activation, Library > MCP > Add
  server) go through a shared helper: on a default item, it deletes the off row (it follows default) and saves the
  per-project secrets if they came; on a non-default item, it installs as today.
- `install_mcp` from an agent on a default item turned off in the project: the off row does NOT count as "already
  installed"; the request goes to Needs you as for a Library item that is not installed (approval = the helper above).

### Secrets
- Global keys are a general fallback per item: they can be set at any time (even without the flag), they are used by any project
  that has the item (default or explicitly installed) with no own value, and they stay when the flag is removed.
- `store.Secrets(pid, item)` stays per project. New function `store.EffectiveSecrets(pid, item)`: the item's global secrets,
  overridden by the project's non-empty values. `library.Build` and `inputsHash` (the HMAC) use
  `EffectiveSecrets`, so changing a global key rebuilds.
- The probe at Publish / install stays as it is; when global keys are set the probe does not run.
- A default item missing a key both globally and in the project stays off in that project, with the
  existing "missing secret" line.

### Project: turn off / on (PUT /api/projects/{id}/library/{item})
- `installed: false` on a default item: instead of `Uninstall`, it writes the row with `enabled = 0` (new function
  `store.DisableInstall(pid, item, versionID)`, upsert).
- `installed: true` on a default item that has an off row: deletes the row (goes back to default, latest version),
  then `skillInstalled` as for a new install. If the user explicitly picks a version / upgrade, it stays an
  explicit row as today.
- Setting per-project secrets on a default item with no row: allowed (no longer asks "install the item first").
- After any change: `hub.Publish(pid, "project", ...)` as today.

### Library: flag and global keys
- `PUT /api/library/{id}/default` with `{default?: bool, secrets?: {name: value}, clear?: [name]}` (every field
  optional; keys can be changed without the flag). Turning on the flag only on published items (409 otherwise). Values are never returned; GET on the item returns `isDefault` and
  `defaultSecretsSet: [name]`.
- When the flag is turned on: for each project where the item becomes active (no off row), the same effect as
  an install: `team.SkillAvailable` (the "wanted the skill" cards close, the agent gets a note) and
  `hub.Publish` on the project. On removal: only `hub.Publish`.
- Unpublish on a default item: the flag stays in the DB but does not apply (rule above); Publish again
  reactivates it. (The compute call ignores non-published anyway.)

### UI
- The item's page in Library: a "Default for all projects" toggle with the text "On in every project unless a project
  turns it off". For items with keys: the global key fields ("Used by every project that has no own value").
  Under the toggle: "Off in N projects" (from the `enabled = 0` rows).
- The Library list: a "Default" label on the marked items.
- Instructions > Library per project: default items appear with the "Default" label; the existing toggle turns them off /
  back on; keys show "Using the global value" when the project has no own value, with the option to
  override it.
- Texts in English, like the rest of the UI.

### Tests
- store: EffectiveInstalls (default with no row, explicit row wins, off row, unpublished ignored, no
  versions skipped), EffectiveSecrets (global, override, empty value does not override), the migration.
- library: Build includes a default, does not include a turned-off default, the hash changes with a new global key.
- web: PUT default (published only, secrets don't leave, turning on deletes the enabled 1 rows and keeps the opt-outs),
  PUT on the project (turn off = enabled 0 row, turn on = row deleted), Publish does not turn a turned-off row back on.
- team: install_mcp on a turned-off default item makes a request in Needs you.

## Left to the builder
- The exact form of the UI (placement of the toggle and fields) following the existing style of the Library pages.
- The names of the new functions, if something suitable already exists.
- Updating CLAUDE.md (the Status section) at the end.
