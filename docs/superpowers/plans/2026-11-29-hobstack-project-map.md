# Project Map Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Map tab on each project with named Mermaid diagrams drawn on request by a separate read-only AI run (the cartographer), with a per-diagram staleness mark.

**Architecture:** Diagrams live in SQLite (migration 045, store/diagrams.go). A new package internal/cartograph, modeled on internal/draft, starts a read-only `claude -p` run whose only MCP tools are save_diagram / delete_diagram; its token resolves before the draft's. The web layer exposes /api/projects/{id}/map and publishes the SSE event "map"; static/js/map.js renders with a vendored mermaid.min.js loaded lazily.

**Tech Stack:** Go (stdlib, modernc sqlite), vanilla JS modules, Mermaid 11.x (vendored, MIT).

**Spec:** docs/superpowers/specs/2026-11-29-hobstack-project-map-design.md

## Global Constraints

- Everything in English: UI text, errors, prompts, code comments, docs, commit messages.
- No new Go dependency. Mermaid is one vendored file: `internal/web/static/vendor/mermaid/mermaid.min.js` (+ its LICENSE).
- `go vet ./...`, `go build -race ./...`, `go test ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack` pass.
- Every changed static JS file passes `node --check` when copied as `.mjs`.
- Limits (exact): key `^[a-z0-9][a-z0-9-]{0,39}$`; title 1-80 runes; mermaid 1-20000 runes; notes ≤ 4000 runes; ≤ 40 nodes; ≤ 12 diagrams per project; run timeout 10 min; one map run per project; staleness amber from 5.
- Allowed first lines of mermaid (after trimming leading blank lines and `%%` comment lines): starts with `flowchart`, `graph`, `sequenceDiagram`, `classDiagram`, `stateDiagram`, `stateDiagram-v2`, `erDiagram`.
- Do not restart the user's HobStack while `pgrep -f "claude -p"` finds runs. UI verification happens on a dev instance (`HOME=<scratch>/home <bin> start --port 7791 --no-open`) with headless Chrome screenshots.
- Commit only after the user approved committing for this work; never push to `origin` (only `git push hobstack`, and only when asked).

## Review Focus

1. A full Refresh that is stopped or times out halfway: diagrams it already saved stay saved and fresh, the rest keep their old date; drawn_at does not move.
2. A node path that escapes its folder (`../x`, absolute path, folder id of an unlinked project): dropped, and the tool answer says which were dropped.
3. The 13th new diagram: refused with a clear error, while replacing an existing key still works at 12.
4. A project deleted while its map run is running: the run's save_diagram answers an error, nothing panics, the map rows go with the project (CASCADE).
5. Mermaid that the browser cannot parse: the tab shows the error and the source with "Fix with AI", and other diagrams still render.

---

### Task 1: Storage (migration 045, store/diagrams.go)

**Files:**
- Create: `internal/store/migrations/045_project_map.sql`
- Create: `internal/store/diagrams.go`
- Test: `internal/store/diagrams_test.go`

**Interfaces:**
- Produces:
  ```go
  type DiagramNode struct { ID string `json:"id"`; Folder int64 `json:"folder"`; Path string `json:"path"`; Line int `json:"line,omitempty"` }
  type Diagram struct { ID, ProjectID int64; Key, Title, Mermaid, Notes string; Nodes []DiagramNode; Position int; CreatedAt, UpdatedAt time.Time } // json camelCase
  type ProjectMap struct { ProjectID int64; DrawnAt *time.Time; Model string; CostUSD float64; LastError string } // json camelCase
  const MaxDiagrams = 12
  var ErrTooManyDiagrams = errors.New("a project can have at most 12 diagrams; replace or delete one")
  func (s *Store) SaveDiagram(d Diagram) (Diagram, error)          // upsert by (project_id, key); new key at the end of position order
  func (s *Store) DeleteDiagram(projectID int64, key string) error // ErrNotFound if missing
  func (s *Store) ListDiagrams(projectID int64) ([]Diagram, error) // by position; always non-nil
  func (s *Store) GetProjectMap(projectID int64) (ProjectMap, error) // zero value (no error) when there is no row
  func (s *Store) RecordMapRun(projectID int64, model string, cost float64, full bool, errMsg string) error // full && errMsg=="" sets drawn_at = now
  func (s *Store) DiagramStaleness(projectID int64) (map[string]int, error) // key -> tasks finished since the diagram's updated_at
  ```

- [ ] **Step 1: Write the failing tests** in `diagrams_test.go` (use the package's existing test helper that opens a temp store and creates a project):
  - `TestSaveDiagramUpsertsByKey`: save key "overview" twice with different titles → ListDiagrams has 1 row with the second title, same ID, UpdatedAt moved.
  - `TestSaveDiagramCap`: save 12 distinct keys, the 13th returns `ErrTooManyDiagrams`; saving key #5 again succeeds.
  - `TestDiagramNodesRoundTrip`: nodes `[{ID:"api",Folder:3,Path:"cmd/api.go",Line:12}]` come back equal.
  - `TestRecordMapRun`: `RecordMapRun(p,"sonnet",0.42,false,"")` → DrawnAt nil, Model "sonnet", CostUSD 0.42; then `(…,true,"")` → DrawnAt set; then `(…,true,"boom")` → DrawnAt unchanged, LastError "boom"; a later success clears LastError.
  - `TestDiagramStaleness`: diagram saved at T; task A reaches done after T with a task_changes row → counts; task B done after T without changes → not; task C done before T → not; task D archived → not; task E reopened and accepted twice after T → counts once. Expect `{"overview": 2}` for A + E. Done time = latest task_events row with kind IN ('accepted','user_accepted') (match Stats' kinds; fall back to tasks.updated_at when the task has no such event and status is done).
  - `TestDeleteProjectDropsMap`: deleting the project removes its diagrams and map row.
- [ ] **Step 2: Run** `go test ./internal/store -run 'Diagram|MapRun|DropsMap'` — Expected: FAIL (undefined: SaveDiagram …).
- [ ] **Step 3: Write the migration**: tables `project_diagrams` (id, project_id FK CASCADE, key, title, mermaid, notes, nodes TEXT JSON default '[]', position, created_at, updated_at, UNIQUE(project_id,key)) and `project_maps` (project_id PRIMARY KEY FK CASCADE, drawn_at NULL, model, cost_usd REAL, last_error). Implement `diagrams.go`; times as RFC3339Nano UTC like task_events.
- [ ] **Step 4: Run** the same tests, then `go test ./internal/store` — Expected: PASS.
- [ ] **Step 5: Commit** `store: project map diagrams and staleness (migration 045)`.

### Task 2: MCP tools save_diagram / delete_diagram

**Files:**
- Modify: `internal/mcp/server.go` (Caller, Backend, dispatch), `internal/mcp/tools.go` (tool defs, toolsFor)
- Modify: `internal/team/team.go`, `internal/setup/manager.go`, `internal/mcp/server_test.go` (stubs)
- Test: `internal/mcp/server_test.go`

**Interfaces:**
- Produces:
  ```go
  // Caller
  MapRunID string // != "" = the cartographer; sees only save_diagram / delete_diagram
  // Backend
  SaveDiagram(c Caller, args json.RawMessage) (string, error)
  DeleteDiagram(c Caller, key string) (string, error)
  ```
  Tool names: `save_diagram` (args key, title, mermaid, notes, nodes[{id, folder:int, path, line?}], required key/title/mermaid) and `delete_diagram` (key).

- [ ] **Step 1: Write the failing tests**: `TestToolsForMapRun` — a Caller with MapRunID lists exactly `save_diagram`, `delete_diagram`; a lead Caller does not list them. `TestSaveDiagramDispatch` — a tools/call for save_diagram reaches fakeBackend.SaveDiagram with the raw arguments.
- [ ] **Step 2: Run** `go test ./internal/mcp` — Expected: FAIL.
- [ ] **Step 3: Implement**: tool definitions (descriptions state the limits from Global Constraints and that `folder` is a folder id listed in the turn), `toolsFor` branch first (before BrainstormCardID), dispatch cases. Stubs in team.Team and setup's backend return `errors.New("save_diagram is only for the project map")` / same for delete.
- [ ] **Step 4: Run** `go test ./internal/mcp ./internal/team ./internal/setup` and `go vet ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `mcp: save_diagram and delete_diagram for the project map`.

### Task 3: The cartographer (internal/cartograph)

**Files:**
- Create: `internal/cartograph/cartograph.go`, `internal/cartograph/prompt.go`
- Test: `internal/cartograph/cartograph_test.go`

**Interfaces:**
- Consumes: Task 1 store API, Task 2 Caller.MapRunID / Backend methods, `runner.Spec`, `runner.Outcome`, `prompt.MCPConfig`, `models.Valid`.
- Produces:
  ```go
  const Timeout = 10 * time.Minute
  const ModeFull, ModeOne, ModeAsk, ModeFix = "full", "one", "ask", "fix"
  var ErrBusy = errors.New("the map is already being drawn for this project")
  type Starter interface { Start(runner.Spec, func(runner.Outcome)) (*runner.Run, error); Stop(runID string) error }
  type FolderRef struct { ID, ProjectID int64; Project, Name, Path string } // ProjectID != Input.ProjectID = a linked project's folder
  type Traffic struct { From, To string; Questions, Work int; Recent []string } // project_requests between this project and one linked project, per direction
  type Input struct { ProjectID int64; Name, Goal string; Mode, Key, Ask, ParseError, Model string; Folders []FolderRef; Linked []store.LinkedProject; Traffic []Traffic; Env []string }
  type Status struct { Running bool `json:"running"`; Mode string `json:"mode"`; Key string `json:"key,omitempty"`; StartedAt time.Time `json:"startedAt"` }
  func New(st Starter, db *store.Store, publish func(projectID int64), baseURL, tempRoot string) *Manager
  func (m *Manager) Start(in Input) (Status, error)
  func (m *Manager) Status(projectID int64) Status
  func (m *Manager) Stop(projectID int64) error
  func (m *Manager) Wrap(inner mcp.Backend) mcp.Backend // Resolve token -> Caller{ProjectID, MapRunID}; implements SaveDiagram / DeleteDiagram
  ```

- [ ] **Step 1: Write the failing tests** with a fake Starter (records Spec, lets the test call onDone) and a temp store:
  - `TestStartValidates`: unknown model → error; ModeOne/ModeFix without Key → error; ModeAsk with empty or >1000-rune Ask → error; second Start while running → ErrBusy; empty Model → "sonnet" unless the project's map has a Model, then that one.
  - `TestArgsReadOnly`: Spec args contain `--permission-mode dontAsk`, `--strict-mcp-config`, an allow list of exactly Read, Glob, Grep, LS, mcp__team__save_diagram, mcp__team__delete_diagram, a deny list including Write, Edit, Bash, WebFetch; one `--add-dir` per folder after the first (linked folders included); cwd = first folder.
  - `TestSaveDiagramValidation`: bad key, empty title, 20001-rune mermaid, first line "pie" → errors naming the field; valid input saves; nodes with folder not in Input.Folders, absolute path or a `..` segment are dropped and the answer lists them; >40 nodes → error.
  - `TestDeleteOnlyOnFull`: delete_diagram in ModeAsk → error; in ModeFull → deleted.
  - `TestFinishRecordsRun`: onDone with Status "done", CostUSD 0.3 in ModeFull → GetProjectMap has DrawnAt and cost; in ModeAsk → DrawnAt nil; Status "failed" with Error "x" → LastError "x"; timeout (fake clock fires) → Stop called and LastError "The map took too long…", saved diagrams remain.
  - `TestPublishOnSave`: each successful save and the finish call publish(projectID).
  - `TestTurnContents`: the turn names every folder as `[folder <id>] <project> / <name>: <path>`, lists current diagrams on ModeFull, the Ask text on ModeAsk, the key + ParseError on ModeFix, and Traffic lines when present.
- [ ] **Step 2: Run** `go test ./internal/cartograph` — Expected: FAIL (package missing).
- [ ] **Step 3: Implement** following draft.go's shape (mutex, tokens map, `after` clock for tests). The system prompt (prompt.go) carries the spec's rules: read before drawing, only what the code shows, ≤ ~25 nodes, full map = "overview" + 2-5 flows + "links" when linked projects exist, flowchart for structure / sequenceDiagram for flows, notes in markdown naming the main files, fill `nodes` for file nodes, call delete_diagram only for diagrams that no longer match the code (full mode). Tool answers after save: "Saved <key>." plus dropped nodes.
- [ ] **Step 4: Run** `go test -race ./internal/cartograph` — Expected: PASS.
- [ ] **Step 5: Commit** `cartograph: read-only run that draws the project map`.

### Task 4: API and wiring

**Files:**
- Create: `internal/web/api_map.go`
- Modify: `internal/web/server.go` (field `maps *cartograph.Manager`, `SetMap`, routes), `internal/store/project_links.go` (traffic query), `cmd/hobstack/main.go`
- Test: `internal/web/map_test.go`, `internal/store/project_links_test.go`

**Interfaces:**
- Consumes: Task 3 Manager, Task 1 store API, `s.projectEnv`, `s.linkedFolders`.
- Produces:
  ```go
  type LinkTrafficRow struct { FromProject, ToProject int64; FromName, ToName string; Questions, Work int; Recent []string }
  func (s *Store) LinkTraffic(projectID int64) ([]LinkTrafficRow, error) // per (from, to) pair touching projectID: counts by kind + the 3 newest titles/texts (≤ 80 runes)
  // api_map.go maps each row to cartograph.Traffic{From: FromName, To: ToName, ...}
  ```
  Routes: `GET /api/projects/{id}/map` → `{diagrams, map, stale: {key: n}, status, folders: [{id, projectId, project, name}]}`; `POST /api/projects/{id}/map` body `{mode, key?, ask?, error?, model?}` → 202 Status, 409 busy, 400 invalid, 501 when SetMap was not called; `POST /api/projects/{id}/map/stop` → 204; `DELETE /api/projects/{id}/map/diagrams/{key}` → 204 / 404. SSE: `s.hub.Publish(pid, "map", nil)` through the publish func.
  main.go: `cm := cartograph.New(mgr, st, func(pid int64){ hub.Publish(pid, "map", nil) }, url, filepath.Join(paths.Root, "setup"))`, MCP server built as `cm.Wrap(dm.Wrap(sm.Wrap(tm)))`, `webSrv.SetMap(cm)`.

- [ ] **Step 1: Write the failing tests**: `TestLinkTraffic` (two linked projects, 2 questions A→B and 1 work B→A → two rows with the right counts); `TestMapAPI` (GET on an empty project → empty diagrams, null drawnAt, status not running; POST with mode "one" without key → 400; POST valid with a fake starter → 202, second POST → 409; DELETE unknown key → 404; GET includes linked folders with their projectId).
- [ ] **Step 2: Run** `go test ./internal/web -run Map ./internal/store -run LinkTraffic` — Expected: FAIL.
- [ ] **Step 3: Implement** the handlers, the store query and the wiring.
- [ ] **Step 4: Run** `go test ./...`, `go vet ./...`, `go build -race ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `web: project map API and cartographer wiring`.

### Task 5: Map tab UI

**Files:**
- Create: `internal/web/static/vendor/mermaid/mermaid.min.js`, `internal/web/static/vendor/mermaid/LICENSE`
- Create: `internal/web/static/js/map.js`
- Modify: `internal/web/static/js/workspace.js` (TABS between memory and brainstorm, route `#/p/<pid>/map/<key>` with `mapKey` string, enter/destroy, SSE "map" → refresh, `onCode` → `toggleExplorer(start)`), `internal/web/static/js/app.js` (updateTitle section "Map" if it uses a table), `internal/web/static/app.css`

**Interfaces:**
- Consumes: Task 4 API; `toggleExplorer({ project?, folder, path, line })` in workspace.js; `api`, `el`, `toast`, `md` render helper used by memory.js.
- Produces: `export function mapView(projectId, { onCode }) → { el, enter(key), refresh(), destroy() }`.

- [ ] **Step 1: Vendor Mermaid**: download the latest 11.x `dist/mermaid.min.js` and LICENSE from the npm package (`npm pack mermaid@11` into the scratchpad, copy the two files); record the version in a comment line at the top of map.js.
- [ ] **Step 2: Implement map.js** per the spec's "What the user sees": empty state with model select + Generate map; list (amber dot when stale ≥ 5) + diagram + notes; header "Drawn <relative> ago · N tasks finished since" (amber ≥ 5), cost, Refresh / + Draw… / Refresh this / Copy Mermaid / Download SVG / delete (confirm); status row with Stop while running, last_error with Retry. Mermaid loaded once by injecting a `<script>` for `/static/vendor/mermaid/mermaid.min.js`; `mermaid.initialize({ startOnLoad: false, securityLevel: "strict", theme: "base", themeVariables })` from the app's CSS variables; `mermaid.render(uniqueId, source)`; on error show the message + `<pre>` source + "Fix with AI" (POST mode fix with the error). After rendering, for each node in `nodes` find its SVG group (Mermaid flowchart ids contain `-<nodeId>-`) and make it a button that calls `onCode({ project: folder.projectId !== projectId ? folder.projectId : undefined, folder: node.folder, path: node.path, line: node.line })`. Zoom with wheel, pan with drag, Fit button.
- [ ] **Step 3: Wire workspace.js** and CSS; `node --check` every changed JS file copied as .mjs — Expected: no output.
- [ ] **Step 4: Verify on a dev instance**: build with `scripts/build.sh` into the scratchpad, start on port 7791 with a scratch HOME, insert two diagrams for a project with sqlite3 (one valid flowchart with a node pointing to a real file, one with a syntax error) and a done task with changes after them; take CDP screenshots of: empty state, the valid diagram with header staleness, the broken diagram with Fix with AI, the node click opening the code explorer. Read each screenshot and fix what looks wrong.
- [ ] **Step 5: One real run**: with the user's OK (it costs money), click Generate map on a small test project on the dev instance and check that diagrams appear live and render.
- [ ] **Step 6: Commit** `ui: Map tab with Mermaid diagrams drawn by the cartographer`.

### Task 6: Docs

**Files:**
- Modify: `CLAUDE.md` (Status: a "Done (project map, spec in …)" paragraph in the existing style)

- [ ] **Step 1:** Write the paragraph: migration 045, internal/cartograph, the tools, the API, map.js, Mermaid vendored (version), staleness rule.
- [ ] **Step 2:** `go test ./...` once more — Expected: PASS.
- [ ] **Step 3: Commit** `docs: project map in CLAUDE.md`.
