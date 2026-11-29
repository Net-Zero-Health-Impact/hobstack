# Library defaults Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A published Library item (tool, skill, MCP) can be marked "Default": it goes immediately into all projects
on the latest version; a project can turn it off; the keys are set once globally, with a per-project override.

**Architecture:** Flag `library_items.is_default` + table `library_default_secrets`. The resolution is done at read time:
`store.EffectiveInstalls(pid)` = the project's rows + virtual installs for the defaults without a row;
`store.EffectiveSecrets` = global overridden by the project. All the "what the project has" readers go through them. Turning off = row
`enabled = 0`. Turning on a default in a project = deleting the row.

**Tech Stack:** Go (stdlib, modernc.org/sqlite), JS vanilla in internal/web/static/js.

**Spec:** `docs/superpowers/specs/2026-11-25-hobstack-library-defaults-design.md`

## Global Constraints

- `go vet ./...` and `go build -race ./...` pass; `go test ./...` passes.
- JS: copy the file as .mjs and `node --check` (on .js it does not catch the errors).
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` and `GOOS=windows go build ./cmd/hobstack`.
- UI / error texts in English; code comments in Romanian.
- The secrets' values (global or per project) never leave the API; only the names and `set`.
- Only the items with `status = published` apply as default.
- A row `enabled = 0` is never turned back on by Publish or by update.

## Review Focus

1. A project that turned off a default, then a new version is published (also from the source project) -> it stays off (test in Task 2).
2. Flag removed and put back -> the projects that had turned it off stay off (test in Task 2).
3. Global key changed -> the build is redone (different hash) and the key does not appear in the build's path (test in Task 3).
4. Default without any version / unpublished item with the flag -> it does not appear in Build and gives no error (test in Task 2).
5. GET on the item / the project's list does not contain the global key's value (test in Task 5).

---

### Task 1: Migration 041, the flag and the global keys in store

**Files:**
- Create: `internal/store/migrations/041_library_defaults.sql`
- Modify: `internal/store/library.go` (LibraryItem, libraryItemCols, scanLibraryItem, new functions)
- Test: `internal/store/library_defaults_test.go`

**Interfaces:**
- Produces:
  - `LibraryItem.IsDefault bool` (`json:"isDefault"`)
  - `func (s *Store) SetLibraryDefault(itemID int64, on bool) error` — at `on = true`, in the same transaction, deletes
    the item's `library_installs` rows with `enabled = 1` (the projects move to default); those with `enabled = 0` stay.
  - `func (s *Store) SetDefaultSecret(itemID int64, name, value string) error` — empty value = deletes the row.
  - `func (s *Store) DefaultSecrets(itemID int64) (map[string]string, error)` — empty map if it has none.
  - `func (s *Store) DefaultOffCount(itemID int64) (int, error)` — the item's rows with `enabled = 0`.

- [ ] **Step 1: Write the migration**

```sql
-- Library items turned on in all projects and their global keys.
ALTER TABLE library_items ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0;
CREATE TABLE library_default_secrets (
  item_id INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
  name    TEXT NOT NULL,
  value   TEXT NOT NULL,
  PRIMARY KEY (item_id, name)
);
```

- [ ] **Step 2: Write the failing tests**

`TestSetLibraryDefault`: published item with one version; project A with `Install` (enabled 1), B with a turned-off row
(`Install` then `DisableInstall` does not exist yet — use `s.db.Exec("UPDATE library_installs SET enabled = 0 ...")`).
After `SetLibraryDefault(id, true)`: `GetLibraryItem(id).IsDefault == true`; `ListInstalls(A)` no longer has the item;
`ListInstalls(B)` has it with `Enabled == false`; `DefaultOffCount(id) == 1`. After `SetLibraryDefault(id, false)`:
`IsDefault == false`, B's row stays.

`TestDefaultSecrets`: `SetDefaultSecret(id, "TOKEN", "x")` -> `DefaultSecrets(id)["TOKEN"] == "x"`;
`SetDefaultSecret(id, "TOKEN", "")` -> empty map.

- [ ] **Step 3: Run** `go test ./internal/store -run 'TestSetLibraryDefault|TestDefaultSecrets'` — FAIL (undefined).

- [ ] **Step 4: Implement** — add `is_default` to `libraryItemCols` and to the scan; the functions above.

- [ ] **Step 5: Run** `go test ./internal/store` — PASS (and the old library tests).

- [ ] **Step 6: Commit** `feat(library): default flag and global secrets in store`

---

### Task 2: The effective resolution and the install semantics

**Files:**
- Modify: `internal/store/library.go` (`LibraryInstall`, `Install`, `InstallWithSecrets`, new functions)
- Test: `internal/store/library_defaults_test.go`

**Interfaces:**
- Consumes: Task 1.
- Produces:
  - `LibraryInstall.FromDefault bool` (`json:"fromDefault"`)
  - `func (s *Store) EffectiveInstalls(projectID int64) ([]LibraryInstall, error)` — the project's rows (like
    `ListInstalls`) + for each item `is_default = 1 AND status = 'published'` without a row in the project and with
    at least one version: `{ProjectID, ItemID, VersionID: the newest (the order from ListLibraryVersions, the first), Enabled: true, FromDefault: true}`. Ordered by item_id.
  - `func (s *Store) EffectiveSecrets(projectID, itemID int64) (map[string]string, error)` — `DefaultSecrets`
    overridden by the non-empty values from `Secrets(projectID, itemID)`.
  - `func (s *Store) DisableInstall(projectID, itemID, versionID int64) error` — upsert with `enabled = 0`.
  - `func (s *Store) IsActiveDefault(itemID int64) (bool, error)` — `is_default = 1 AND status = 'published'`.
  - `Install` changed: if `IsActiveDefault` -> it does nothing; otherwise upsert that on conflict changes only
    `version_id` (it no longer sets `enabled = 1`; a new row is still `enabled = 1`).
  - `InstallWithSecrets` changed: if `IsActiveDefault` -> in the transaction it deletes the project's row (if it exists) and
    saves the non-empty secrets; otherwise as today (upsert with `enabled = 1`). This way all 5 paths in web (through
    `installWithSecrets`) turn a turned-off default back on with no other changes.

- [ ] **Step 1: Write the failing tests**

`TestEffectiveInstalls`: published default item with versions 1.0 and 1.1; project without a row -> a row with
`VersionID` = 1.1, `Enabled`, `FromDefault`. Project with `DisableInstall` -> its own row, `Enabled == false`,
`FromDefault == false`. A second default item without versions and a third default but `unpublished` -> missing.
Non-default item installed explicitly -> appears as today.

`TestInstallKeepsDisabled` (Review Focus 1): non-default item, row turned off with `DisableInstall`; `Install(p, it, v2)`
-> `Enabled == false`, `VersionID == v2`. Default item turned off in the project; `Install` -> the row stays unchanged.

`TestDefaultToggleKeepsOptOut` (Review Focus 2): default on, project turned off, `SetLibraryDefault(false)`, then `true`
-> the project's `EffectiveInstalls` has the item with `Enabled == false`.

`TestInstallWithSecretsOnDefault`: default turned off in the project; `InstallWithSecrets(p, it, v, {"TOKEN":"p"})` ->
`ListInstalls(p)` without the item, `EffectiveInstalls(p)` has it `FromDefault`, `Secrets(p, it)["TOKEN"] == "p"`.

`TestEffectiveSecrets`: global `TOKEN=g`, `OTHER=o`; project `TOKEN=p`, `OTHER=""` -> `{TOKEN: p, OTHER: o}`.

- [ ] **Step 2: Run** `go test ./internal/store -run 'Effective|InstallKeeps|DefaultToggle|InstallWithSecretsOnDefault'` — FAIL.

- [ ] **Step 3: Implement** the functions above.

- [ ] **Step 4: Run** `go test ./internal/store` — PASS (check that `TestLibraryLifecycle` / `TestInstallWithSecretsAtomic` pass; if an old test relies on `Install` turning a turned-off row back on, change the assertion: this is the new behavior required by the spec).

- [ ] **Step 5: Commit** `feat(library): effective installs and secrets for defaults`

---

### Task 3: The build uses the effective installs and keys

**Files:**
- Modify: `internal/library/library.go` (`Build` ~l.637, `inputsHash` ~l.770, the keys at ~l.692)
- Test: `internal/library/library_test.go`

**Interfaces:**
- Consumes: `EffectiveInstalls`, `EffectiveSecrets`, `SetLibraryDefault`, `SetDefaultSecret`, `DisableInstall`.

- [ ] **Step 1: Write the failing tests**

`TestBuildIncludesDefault`: published skill (as in `TestBuildSkillsToolsAndMCP`), without `Install`, `SetLibraryDefault(on)`
-> `Build(p)` has `skills/<name>/SKILL.md`. After `DisableInstall(p, ...)` -> a new `Build(p)` no longer has it.

`TestBuildGlobalSecret` (Review Focus 3): MCP with `Secrets: ["DATABASE_URL"]`, default,
`SetDefaultSecret(id, "DATABASE_URL", "secret-value-one")` -> `b1 := Build(p)`; the env from `b1.MCPServers["stock-db"]`
has `DATABASE_URL == "secret-value-one"`. `SetDefaultSecret(..., "secret-value-two")` -> `b2 := Build(p)`:
`b2.PluginDir != b1.PluginDir`, the env has `"secret-value-two"`, `!strings.Contains(b2.PluginDir, "secret-value")`.
Then `SetSecret(p, id, "DATABASE_URL", "project-own")` -> the env has `"project-own"`.

- [ ] **Step 2: Run** `go test ./internal/library -run 'TestBuildIncludesDefault|TestBuildGlobalSecret'` — FAIL.

- [ ] **Step 3: Implement** — `Build` and `inputsHash` call `EffectiveInstalls` instead of `ListInstalls` and `EffectiveSecrets` instead of `Secrets`.

- [ ] **Step 4: Run** `go test ./internal/library` — PASS.

- [ ] **Step 5: Commit** `feat(library): build includes default items`

---

### Task 4: team — the uses and the MCP requests

**Files:**
- Modify: `internal/team/library.go:138` (`recordLibraryUses`), `internal/team/mcp_requests.go:132`
- Test: the existing tests in `internal/team` for mcp_requests (look for `install_mcp` / `prepareMCPRequest` in `*_test.go`)

**Interfaces:**
- Consumes: `EffectiveInstalls`.

- [ ] **Step 1: Write the failing test**

`TestInstallMCPDefaultTurnedOff`: default MCP item, turned off in the project (`DisableInstall`); the agent asks `install_mcp`
with the same name -> a request is created (`mcp_requests` open, `ItemID` = the item), the response does NOT contain
"already installed". On a default that is on (no row) -> the response contains "already installed".

- [ ] **Step 2: Run** the test — FAIL (today the default without a row is not seen as installed).

- [ ] **Step 3: Implement** — in `mcp_requests.go` use `EffectiveInstalls` and consider installed only a row
with `Enabled`; in `recordLibraryUses` `EffectiveInstalls`.

- [ ] **Step 4: Run** `go test ./internal/team` — PASS.

- [ ] **Step 5: Commit** `feat(team): defaults count as installed for uses and MCP requests`

---

### Task 5: API — the flag and the global keys on the item

**Files:**
- Modify: `internal/web/api_library.go` (`itemView`, `itemViewOf`, `getLibraryItem` / `libraryDetail`), `internal/web/server.go` (the route)
- Create: `internal/web/api_library_default.go`
- Test: `internal/web/library_defaults_test.go`

**Interfaces:**
- Consumes: Task 1, `s.skillInstalled(pid, it)` (api_access.go:192), `s.hub.Publish`.
- Produces:
  - `itemView` gets `DefaultSecretsSet []string` (`json:"defaultSecretsSet"`, the names with a value) and
    `OffIn int` (`json:"offIn"`); `IsDefault` comes from `LibraryItem`.
  - `PUT /api/library/{id}/default` -> `func (s *Server) putLibraryDefault(w, r)`; body
    `{"default": bool?, "secrets": {name: value}?, "clear": [name]?}`. Name validation like `checkSecretValues(it.Secrets, ...)`.
    `default: true` on a non-published item -> 409 `"only published items can be default"`. The empty values in
    `secrets` change nothing; `clear` deletes. Response 200 with `itemView`.
  - On turning on (was off, becomes on): for each project (`ListProjects`) where `EffectiveInstalls` has the item
    `Enabled`, `s.skillInstalled(pid, it)` and `s.hub.Publish(pid, "project", map[string]int64{"id": pid})`. On turning off:
    only `hub.Publish` on all the projects.

- [ ] **Step 1: Write the failing tests** (using `setupLib`, `e.propose`, `e.do`, `e.get`)

`TestLibraryDefaultAPI`: published item; `PUT .../default {"default": true, "secrets": {"TOKEN": "global-secret-123"}}`
-> 200, `isDefault == true`, `defaultSecretsSet == ["TOKEN"]`. GET `/api/library/{id}`, `/api/library`,
`/api/projects/{pid}/library` -> the body does not contain `global-secret-123` (Review Focus 5). Proposed (unpublished) item
-> 409. `{"clear": ["TOKEN"]}` -> `defaultSecretsSet` empty. Unknown name in secrets -> 400.

`TestLibraryDefaultClosesSkillCards`: skill with a "wanted the skill" card open in the project (as in
`access_skill_test.go`); `PUT default true` -> the card is closed.

- [ ] **Step 2: Run** `go test ./internal/web -run 'TestLibraryDefault'` — FAIL.

- [ ] **Step 3: Implement** the handler and the view's fields; register the route next to `PUT /api/projects/{id}/library/{item}`.

- [ ] **Step 4: Run** `go test ./internal/web` — PASS.

- [ ] **Step 5: Commit** `feat(web): mark library items as default with global keys`

---

### Task 6: API — the list and the toggle per project

**Files:**
- Modify: `internal/web/api_library.go` (`projectLibraryView`, `secretView`, `secretViews`, `listProjectLibrary` ~l.565, `putProjectLibrary` ~l.700)
- Test: `internal/web/library_defaults_test.go`

**Interfaces:**
- Consumes: Task 2 (`EffectiveInstalls`, `DisableInstall`, `InstallWithSecrets` default-aware), Task 5.
- Produces:
  - `projectLibraryView.FromDefault bool` (`json:"fromDefault"`), `Installed`/`Enabled`/`Version` computed from
    `EffectiveInstalls` (default without a row: `installed: true, enabled: true, version` = the latest, `updateAvailable: false`).
  - `secretView.Global bool` (`json:"global"`): the key is not set in the project but has a global value.
    `Set` stays "the project has its own value".
  - `putProjectLibrary`: `cur` comes from `EffectiveInstalls`. On an active default item:
    `installed: false` -> `DisableInstall(pid, item, latest version)`; `installed: true` -> `installInProject` (which
    now deletes the turn-off row); the per-project secrets can be saved without a row (it no longer returns "install the item
    before setting its secrets" when the item is an active default). On non-default items the behavior stays.

- [ ] **Step 1: Write the failing tests**

`TestProjectLibraryDefaultToggle`: default item; GET `/api/projects/{pid}/library` -> the row has
`installed && enabled && fromDefault`. `PUT {"installed": false}` -> 204; GET -> `enabled == false`, `fromDefault == false`;
`EffectiveInstalls` has `Enabled == false`. `PUT {"installed": true}` -> GET -> `fromDefault == true`, `ListInstalls` without a row.

`TestProjectLibraryGlobalSecretView`: default with global key `TOKEN`; GET on the project -> the secret `TOKEN` has
`global == true, set == false`. `PUT {"secrets": {"TOKEN": "own"}}` on a project without a row -> 204, then `set == true`.

- [ ] **Step 2: Run** `go test ./internal/web -run 'TestProjectLibrary(DefaultToggle|GlobalSecretView)'` — FAIL.

- [ ] **Step 3: Implement**.

- [ ] **Step 4: Run** `go test ./internal/web` — PASS (the old tests in `library_test.go` stay green).

- [ ] **Step 5: Commit** `feat(web): project library shows and toggles defaults`

---

### Task 7: UI

**Files:**
- Modify: `internal/web/static/js/library.js` (the item's page, ~l.380-410 and ~l.496; the Library list), `internal/web/static/js/library-cards.js` (`libraryInstalls`, `row` ~l.99), the existing Library CSS if needed

**Interfaces:**
- Consumes: `PUT /api/library/{id}/default`, the fields `isDefault`, `defaultSecretsSet`, `offIn` (Task 5); `fromDefault`, `secrets[].global` (Task 6).

- [ ] **Step 1: The item's page** — for published items: toggle "Default for all projects", hint
"On in every project unless a project turns it off." Under it, when `offIn > 0`: "Off in N project(s)". For items with
`secrets`: one password field per name, hint "Used by every project that has no own value.", placeholder "Saved" when
the name is in `defaultSecretsSet`, Clear button; save through PUT, then redraw with the response.

- [ ] **Step 2: The Library list** — the "Default" label next to the name for `isDefault`.

- [ ] **Step 3: Instructions > Library on a project** — the "Default" label on the rows with `fromDefault` or
`item.isDefault`; the existing toggle sends `installed` as today; on the keys with `global && !set` the hint "Using the global value".

- [ ] **Step 4: Check the syntax**

Run: `for f in library library-cards; do cp internal/web/static/js/$f.js /tmp/$f.mjs && node --check /tmp/$f.mjs; done`
Expected: no output.

- [ ] **Step 5: Check in the app** — start a local build on another port / another data folder (do NOT restart the instance that is
running if `pgrep -f "claude -p"` finds anything), mark a skill default, check with a headless Chrome screenshot the item's
page and Instructions > Library from a project (the Default label, toggle, "Using the global value").

- [ ] **Step 6: Commit** `feat(ui): library defaults`

---

### Task 8: Final checks and CLAUDE.md

**Files:**
- Modify: `CLAUDE.md` (the Status section, a paragraph "Done (Library defaults, spec in docs/superpowers/specs/2026-11-25-hobstack-library-defaults-design.md): ...")

- [ ] **Step 1: Run** `go vet ./... && go build -race ./... && go test ./...` — everything passes.
- [ ] **Step 2: Run** `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack && GOOS=windows go build ./cmd/hobstack` — they pass (delete the resulting binaries).
- [ ] **Step 3: Add the paragraph in CLAUDE.md** (migration 041, EffectiveInstalls / EffectiveSecrets, turning off = row enabled 0, turning the flag on moves the turned-on rows to default, Install no longer turns back on, PUT /api/library/{id}/default).
- [ ] **Step 4: Commit** `docs: library defaults in CLAUDE.md`
