# Local MCP registry catalog: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The search in Library -> MCP -> + Add server runs on a local catalog (`~/.hobstack/mcp-registry.db`) synced with the official registry (fully the first time, then daily only the changes); until the catalog is ready, the search goes to the registry with a 60 s timeout.

**Architecture:** In `internal/mcpregistry` a new `Catalog` type (file `catalog.go`): its own SQLite database (schema versioned with `user_version`), `Sync` (full with a saved cursor / update with `updated_since`), `Search` (local, same shape as `Client.Search`), `Status`. `cmd/hobstack` opens the catalog and starts a goroutine (at startup + every hour). `internal/web`: `GET /api/library/registry` picks the catalog or the registry, plus `/status` and `/sync`. UI in `mcp-add.js`.

**Tech Stack:** Go (net/http, database/sql with modernc.org/sqlite), vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-10-hobstack-mcp-catalog-design.md`

## Global Constraints

- UI, messages, errors in English; code comments in Romanian; all UI text through `el()`.
- `go vet ./...`, `go build -race ./...`, `go test ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`; JS with `node --check` on a `.mjs` copy.
- No new dependencies. Towards the registry: only GET, no credentials, 60 s timeout per request, max 8 MiB per response (`maxBody`), 250 ms between pages, `limit=100`.
- Tests do NOT go out to the internet: the registry is an `httptest.Server`; the URL through `HOBSTACK_MCP_REGISTRY_URL` or `BaseURL`.
- The catalog is a separate file; if it cannot be opened, the app starts anyway (the search stays on the registry).
- Visual verification only on an empty HOME with a fake `claude` (`/private/tmp/claude-501/fakebin`) and a local test registry.

## Review Focus

1. **Restart / error in the middle of the first sync**: continues from `full_cursor`, with no duplicates and without losing pages. Test in Task 1.
2. **Update with mixed entries** (old version, `deleted` on a version other than the one in the catalog, an entry that normalize refuses): the catalog stays correct. Test in Task 1.
3. **Search with `%`, `_`, quotes, many spaces**: ordinary text, no SQL error, no "everything" results. Test in Task 1.
4. **Two syncs at the same time** (tick + Update now): the second gets "already running", nothing is corrupted. Test in Task 1 and Task 2.
5. **Catalog in progress**: the search goes to the registry, the response has `catalog.state = "building"`; when it becomes ready, it no longer goes out on the network. Test in Task 2.

---

### Task 1: `Catalog` (file, sync, search)

**Files:** Create `internal/mcpregistry/catalog.go`, `internal/mcpregistry/catalog_test.go`; Modify `internal/mcpregistry/registry.go` (only: `apiEntry.Meta.Official` gets `UpdatedAt string \`json:"updatedAt"\``; `fetch` can be reused or a common helper `getPage(ctx, q url.Values) (apiPage, error)` is added, with the timeout given by `http.Client`).

**Interfaces (Produces):**
```go
type CatalogStatus struct {
    State     string     `json:"state"`     // "building" | "ready"
    Count     int        `json:"count"`
    UpdatedAt *time.Time `json:"updatedAt"` // last_sync_at; nil while it is "building"
    Syncing   bool       `json:"syncing"`
    LastError *string    `json:"lastError"`
}
var ErrSyncRunning = errors.New("catalog sync already running")

func OpenCatalog(path, baseURL string) (*Catalog, error) // creates/opens; unknown schema => deletes the file and rebuilds
func (c *Catalog) Close() error
func (c *Catalog) Sync(ctx context.Context) error       // the first sync (or its continuation) if full_done is missing, otherwise the update; ErrSyncRunning if one is running
func (c *Catalog) Due(now time.Time) bool               // full_done missing OR last_sync_at older than 24 h
func (c *Catalog) Ready() bool                          // full_done = 1
func (c *Catalog) Search(query, cursor string) ([]Server, string, error) // ErrBadCursor for an invalid cursor
var ErrBadCursor = errors.New("invalid cursor")
func (c *Catalog) Status() CatalogStatus
```
Internal testable fields: `pause time.Duration` (250 ms by default, 0 in tests), `retryDelays []time.Duration` (2 s, 10 s, 30 s by default; 0 in tests), `http *http.Client` (Timeout 60 s), `now func() time.Time`.

Schema (`user_version = 1`):
```sql
CREATE TABLE servers (name TEXT PRIMARY KEY, version TEXT NOT NULL, title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '', search TEXT NOT NULL, entry TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX servers_updated ON servers(updated_at DESC, name);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
```
DSN as in store (`_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)`), `SetMaxOpenConns(1)`.

Rules (from spec §3, §4):
- First sync: `GET /v0/servers?version=latest&limit=100[&cursor=full_cursor]`; each page: upsert of the entries that `normalize` accepts + `full_cursor = nextCursor` in one transaction; the last page (empty nextCursor): `full_done=1`, `last_sync_at=<start of the sync>`, deletes `full_cursor`.
- Update: `GET /v0/servers?updated_since=<last_sync_at - 1h, RFC3339>&limit=100[&cursor=]`, all pages; per entry: `active` + `isLatest` + normalize ok -> upsert; `deleted`/`deprecated` with (name, version) equal to the row -> delete; normalize refuses and the row has the same version -> delete; otherwise nothing. At the end `last_sync_at`.
- `search` = lower(name + " " + title + " " + description). `entry` = compact JSON of the entry (server + _meta).
- Errors: 3 retries per request (retryDelays), then `last_error`/`last_error_at` saved and the error returned; a fully successful run deletes `last_error`.
- Search: words = `strings.Fields(lower(query))`, max 8; each `instr(search, ?) > 0`; ORDER BY (the name segment after the last `/` = whole query) DESC, (instr(lower(name), first word) > 0) DESC, updated_at DESC, name; LIMIT 31 OFFSET cursor (the 31st shows there is a next page -> nextCursor = offset+30). Rows that normalize refuses are skipped. Cursor: "" or a number >= 0, otherwise `ErrBadCursor`.

- [ ] Failing tests (`httptest.Server` serving pages built in the test from small JSON entries; `pause=0`, `retryDelays` zero):
  - first sync on 3 pages -> correct Count, Ready, `full_cursor` deleted, UpdatedAt set;
  - page 2 returns 500 four times -> Sync returns an error, `last_error` set, the rows of page 1 stay; the server recovers -> Sync continues with page 2's cursor (checked in the requests received), with no duplicates;
  - update: `updated_since` from the request = last_sync_at - 1 h; new server added; a new version replaces; `isLatest=false` ignored; `deleted` on the current version deletes; `deleted` on another version does not delete; an entry with no buildable package/remote ignored;
  - two concurrent `Sync`s: one returns `ErrSyncRunning`;
  - `Due`: false right after a sync, true after 25 h (through `now`), true if not ready;
  - Search: two words (both must appear), exact name first, `%` / `_` / `"` searched literally (zero results when absent), pagination 30 + nextCursor, cursor "abc" and "-1" -> ErrBadCursor, with no text -> by updated_at;
  - a different `user_version` in the file -> OpenCatalog rebuilds it empty.
- [ ] RED, implementation, GREEN; `go vet`.
- [ ] Commit: `mcpregistry: local catalog with registry sync and search`.

### Task 2: Startup + web

**Files:** Modify `cmd/hobstack/main.go` (opens `filepath.Join(paths.Root, "mcp-registry.db")` with `OpenCatalog(path, mcpregistry.NewClient().BaseURL)`; on error only a log; goroutine: `if cat.Due(now) { cat.Sync(ctx) }` at startup and on `time.NewTicker(time.Hour)`; errors only in the log), `internal/web/server.go` (`SetCatalog(*mcpregistry.Catalog)`, new routes), `internal/web/api_mcp_install.go`, `internal/mcpregistry/registry.go` (`NewClient`: `HTTP.Timeout` 60 s); tests in `internal/web/mcp_install_test.go` (or `catalog_test.go` in web).

**Interfaces:**
- `GET /api/library/registry?search=&cursor=`: catalog set and `Ready()` -> `Catalog.Search`; otherwise `Client.Search` (as today). Response: `{servers, nextCursor, catalog: CatalogStatus | null}` (`null` when there is no catalog). `ErrBadCursor` -> 400. Registry error -> 502 with the new message `"The MCP registry is slow or not reachable right now. Try again in a minute."` and `catalog`.
- `GET /api/library/registry/status` -> `{catalog}`.
- `POST /api/library/registry/sync` -> 202 `{catalog}` and starts `go cat.Sync(context.Background())` (the server's context, not the request's); if `Status().Syncing` -> 409 `{error: "The catalog is already updating."}`; with no catalog -> 404.
- `inLibrary` is computed the same way for both sources.

- [ ] Failing tests: catalog ready (populated through Sync on a test registry, then the test registry closed) -> the search answers 200 with no new requests to the registry, `catalog.state = "ready"`; catalog not synced -> proxy to the registry (the request reaches the test registry), `catalog.state = "building"`; invalid cursor on the catalog -> 400; `/status`; `/sync` 202, then 409 while it runs (a test registry that blocks until the test unblocks it); with no catalog (`SetCatalog` not called) -> today's behavior, `catalog: null`.
- [ ] RED, implementation, GREEN; `go vet`, `go build -race ./...`.
- [ ] Commit: `web: MCP search from the local catalog, status and Update now`.

### Task 3: UI

**Files:** Modify `internal/web/static/js/mcp-add.js`, `internal/web/static/app.css`.

- The status row under the search (from `catalog` of each response and from `/status`):
  - ready: `Catalog: 31,204 servers · updated 3 h ago · ` + a link-button `Update now` (`Updating…` while `syncing`);
  - building: `Building local catalog… 12,400 servers so far. Search uses the live registry until it's done.`;
  - `lastError`: `Last update failed: <text>` + `Update now`;
  - `catalog: null`: the row is missing.
  Numbers with `toLocaleString("en-US")`; "3 h ago" with the existing relative-time helper if there is one in `ui.js`, otherwise a small local one.
- While `syncing`: `/status` every 3 s (stopped when leaving the page — the view's cleanup function); when `state` goes from building to ready, the current search is redone.
- `Update now`: `POST /api/library/registry/sync`; 409 -> only the state; error -> toast.
- Search: `AbortController` — the previous request is cancelled on every new search (the abort shows no error); in building mode, while it waits: `Searching the registry… this can take up to a minute.`.
- [ ] `node --check` on a `.mjs` copy; visual verification (empty HOME + fake claude + a local test registry with `HOBSTACK_MCP_REGISTRY_URL`, a small Go/Node server in /private/tmp/claude-501 that serves a few pages and can delay / fail on request) at 1440 and 390: building with a number, ready with Update now, Updating…, error; no horizontal overflow.
- [ ] Commit: `ui: MCP catalog state, Update now and cancellable search`.

### Task 4: CLAUDE.md + final verification

- [ ] vet, build -race, test, cross-compile.
- [ ] CLAUDE.md: paragraph "Done (local MCP catalog, spec in docs/superpowers/specs/2026-10-10-hobstack-mcp-catalog-design.md): ..." before "Next"; spec: `Status: implemented (2026-10-10).`
- [ ] Commit: `docs: local MCP catalog done`.
