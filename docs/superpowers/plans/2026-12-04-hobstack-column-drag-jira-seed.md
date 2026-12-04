# Column Drag and Atlassian Seed Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Reorder own columns by dragging their headers on the board, and ship the Atlassian MCP server in Library on a new install.

**Architecture:** The column order is computed by a pure JS function (tested with node --test) and saved through the existing PUT /api/projects/{id}/stages. The seed is a web.Server method called from main after SetLibrary; it reuses createMCP and records itself in a new `seeds` table.

**Tech Stack:** Go, SQLite (modernc), vanilla JS.

**Spec:** docs/superpowers/specs/2026-12-04-hobstack-column-drag-jira-seed-design.md

## Global Constraints

- Seed values: name `atlassian-mcp-server`, URL `https://mcp.atlassian.com/v2/mcp`, transport remote, auth `store.AuthOAuth`, description "Connect to Atlassian Jira, Confluence, Loom, and more to search, create, and manage your work.", made by "You", no project install, not default.
- Seed key in `seeds`: `atlassian-mcp`.
- Standard columns are never draggable; own columns stay between In progress and Review.
- Everything in English; `go vet ./...`; JS checked as .mjs with `node --check`; `node --test scripts/jstest/*.test.mjs`.

## Review Focus

- A user who deleted the seeded item: it must not come back at the next start.
- An existing Atlassian item under another name (or unpublished / declined) with the same host: no second item.
- Seed failure (library missing, disk error): HobStack starts anyway, the seed is retried next start.
- Dragging a task card over a column header must still move the task; dragging a header must not trigger the card move logic.
- A drop on the same column or on a standard column: nothing is saved.

---

### Task 1: The seeds table

**Files:**
- Create: `internal/store/migrations/048_seeds.sql`, `internal/store/seeds.go`
- Test: `internal/store/seeds_test.go`

**Interfaces:**
- Produces: `func (s *Store) SeedDone(name string) (bool, error)`; `func (s *Store) MarkSeed(name string) error` (idempotent).

- [ ] **Step 1: Failing test** `TestSeeds`: new store → `SeedDone("x") == false`; `MarkSeed("x")` twice → no error; `SeedDone("x") == true`, `SeedDone("y") == false`.
- [ ] **Step 2: Run** `go test ./internal/store -run TestSeeds` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement** migration `CREATE TABLE seeds (name TEXT PRIMARY KEY, done_at TEXT NOT NULL)` and the two functions (`INSERT OR IGNORE`).
- [ ] **Step 4: Run** `go test ./internal/store` — Expected: PASS.
- [ ] **Step 5: Commit** `store: seeds table for one-time startup data`.

### Task 2: Seed the Atlassian server

**Files:**
- Create: `internal/web/library_seed.go`
- Modify: `cmd/hobstack/main.go` (after `webSrv.SetLibrary(lib)`)
- Test: `internal/web/library_seed_test.go` (use `setupLib`)

**Interfaces:**
- Consumes: `SeedDone`, `MarkSeed` (Task 1); `createMCP`, `store.ListLibraryItemsAnyStatus`, `SetLibraryItemAuth`.
- Produces: `func (s *Server) SeedLibrary() error`.

- [ ] **Step 1: Failing tests**: `TestSeedAtlassian` — after `SeedLibrary()` the MCP item `atlassian-mcp-server` exists, published, URL and auth as in Global Constraints, installed in no project; a second `SeedLibrary()` adds nothing. `TestSeedAtlassianNotAfterDelete` — seed, delete the item (store.DeleteLibraryItem), seed again → no item. `TestSeedAtlassianExisting` — an existing MCP item named `jira` with URL `https://mcp.atlassian.com/v1/sse` → `SeedLibrary()` adds nothing and marks the seed.
- [ ] **Step 2: Run** `go test ./internal/web -run TestSeedAtlassian` — Expected: FAIL (undefined: SeedLibrary).
- [ ] **Step 3: Implement**: return nil when `s.lib == nil` or the seed is done; any MCP item whose URL host is `mcp.atlassian.com` → MarkSeed; otherwise createMCP (remote, SkipTest) then `SetLibraryItemAuth(id, store.AuthOAuth)` (no network probe), then MarkSeed. A 409 name conflict counts as done (MarkSeed); other errors return without marking.
- [ ] **Step 4: Wire** in main.go: `if err := webSrv.SeedLibrary(); err != nil { log.Printf("library seed: %v", err) }`.
- [ ] **Step 5: Run** `go test ./internal/web ./internal/store && go vet ./cmd/hobstack ./internal/web` — Expected: PASS.
- [ ] **Step 6: Commit** `library: the Atlassian MCP server comes in Library on a new install`.

### Task 3: Drag own columns on the board

**Files:**
- Create: `internal/web/static/js/stage-order.js`, `scripts/jstest/stage-order.test.mjs`
- Modify: `internal/web/static/js/workspace.js` (`column`, `renderBoard`), `internal/web/static/css/app.css`

**Interfaces:**
- Produces: `export function moveStage(stages, fromId, toId)` → a new array with `fromId` placed at `toId`'s index (the others keep their order); returns `null` when `fromId === toId` or either id is missing.

- [ ] **Step 1: Failing test** `stage-order.test.mjs`: stages a,b,c (ids 1,2,3): move(1→3) → [2,3,1]; move(3→1) → [3,1,2]; move(2→2) → null; move(9→1) → null; input array not mutated.
- [ ] **Step 2: Run** `node --test scripts/jstest/stage-order.test.mjs` — Expected: FAIL (module not found).
- [ ] **Step 3: Implement** `moveStage`.
- [ ] **Step 4: Board**: the `.col-head` of a stage column is `draggable`, dragstart sets dataTransfer type `application/x-hobstack-stage` with the id and does not set the card `dragging`; stage columns accept a drop of that type (dragover preventDefault only for it; the existing card handlers return early when a stage is being dragged); on drop `moveStage` → PUT /api/projects/{id}/stages with `{ id, name, kind, agentIds }` of each stage in the new order → reload; a `.col-drop-before` / `.col-drop-after` indicator on the target. Header cursor `grab`.
- [ ] **Step 5: Verify**: `node --check` on .mjs copies of workspace.js and stage-order.js; `node --test scripts/jstest/*.test.mjs` all pass; on the scratch instance (port 7793) a project with 3 stages: CDP dispatches dragstart/dragover/drop on the headers, the API returns the new order, screenshot of the board; a card dragged onto a stage still moves.
- [ ] **Step 6: Commit** `ui: drag own columns by their header to reorder them`.

### Task 4: Docs

- [ ] **Step 1:** CLAUDE.md: in the "own columns beside the standard ones" paragraph one sentence about dragging the header; a "Done (Atlassian in Library)" sentence: seeded once (seeds table, migration 048), not re-added after delete.
- [ ] **Step 2: Commit** `docs: column drag and the seeded Atlassian server`.
