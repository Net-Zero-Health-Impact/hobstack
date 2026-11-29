# HobStack: local catalog of the MCP registry

Date: 2026-10-10
Status: implemented (2026-10-10).

## Goal

The search in Library -> MCP -> + Add server goes today straight to the official registry
(registry.modelcontextprotocol.io). The registry answers slowly for searches it does not have in its cache: measured on
2026-10-09, between 5 and 39 seconds ("filesys" 29 s, "fileserver" 39 s); HobStack gives up after 10 s and shows "The MCP
registry is not reachable right now". The user wants: "let us take the data and search on our side afterwards; daily let us
fetch the new MCPs posted or the ones we do not have".

Decisions made with the user:
- A local catalog with the latest version of each server from the registry, in a separate SQLite file.
- The first full sync in the background, then daily only what changed (`updated_since`).
- The search is done only locally; until the catalog is ready, the search goes to the registry as today, with a longer timeout.
- On the Add MCP server page: the catalog's state and "Update now".

Out of scope: full-text search with FTS5 / scores, old versions of the servers, other registries, sync
scheduled at a time chosen by the user.

## 1. What we know about the registry (measured on 2026-10-09)

- `GET /v0/servers?version=latest&limit=100&cursor=<c>`: 100 servers per page, `metadata.nextCursor` for the next one.
  The first 200 pages (20,000 servers, ~18 MB JSON) in ~224 s; the total is larger (a few tens of thousands).
- `GET /v0/servers?updated_since=<RFC3339>&limit=100`: all the versions changed since then (not only the latest), in ~3 s.
  Each entry has `_meta["io.modelcontextprotocol.registry/official"]` with `status` (`active` / `deprecated` /
  `deleted`), `isLatest`, `updatedAt`.
- Requests for pages already requested by someone else come from their cache (under 1 s); new ones can take tens of seconds.

## 2. The catalog

File: `~/.hobstack/mcp-registry.db` (next to the main database, not in it: it does not bloat the backups and can be deleted anytime —
it rebuilds itself). Opened with the same driver (modernc.org/sqlite), WAL, one connection. Its own schema, versioned with
`PRAGMA user_version` (unknown version => the file is deleted and rebuilt).

```
servers
  name        TEXT PRIMARY KEY      -- io.github.user/foo
  version     TEXT NOT NULL
  title       TEXT NOT NULL DEFAULT ''
  description TEXT NOT NULL DEFAULT ''
  search      TEXT NOT NULL         -- lower(name + ' ' + title + ' ' + description), for search
  entry       TEXT NOT NULL         -- the entry from the registry (server + _meta), compact JSON
  updated_at  TEXT NOT NULL         -- _meta.updatedAt
meta
  key TEXT PRIMARY KEY, value TEXT NOT NULL
  -- full_done ("1"), full_cursor (the cursor of the next page while the first sync is not done),
  -- last_sync_at (the start of the last successful sync, RFC3339), last_error, last_error_at
```

The raw entry is kept, not a normalized `Server`: when the rules for building the command change (new package
`registryType`, other arguments), the search applies them on the spot, without a new download. Only the entries that
`normalize` accepts today go into the catalog (stdio npm/pypi/oci or remote streamable-http/sse) — including those shown with a reason
(`Installable=false`); the rest (another transport) are not shown anyway.

## 3. The sync

Package: `internal/mcpregistry` (new file `catalog.go`), type `Catalog` with `Open(path)`, `Sync(ctx)`, `Search(...)`,
`Status()`. It uses `BaseURL` from `NewClient()` (so `HOBSTACK_MCP_REGISTRY_URL` in tests). The requests to the registry:
GET only, no credentials, 60 s timeout per request, an 8 MiB limit on the response (as today), 250 ms pause between pages.

**The first sync** (`full_done` missing): `version=latest&limit=100`, page by page, from `full_cursor`. Each
page is written in a transaction together with the new `full_cursor`, so a restart or an error continues from where it stopped.
Before the first page `sync_started` is noted (in memory); at the last page: `full_done = 1`,
`last_sync_at = sync_started`, `full_cursor` deleted.

**The update** (`full_done = 1`): `updated_since = last_sync_at - 1 h` (overlap, so we do not lose anything at the boundary),
without `version=latest`, all the pages. For each entry, by `_meta`:
- `status = active` and `isLatest = true` and `normalize` accepts it -> upsert (the new version replaces the row);
- `status = deleted` or `deprecated`, for the version in the catalog (`name` + `version` equal) -> the row is deleted;
- `isLatest = false` (old version) or `normalize` refuses it -> ignored (if it was in the catalog with the same version and
  normalize refuses it now: it is deleted).
At the end `last_sync_at = the start of this sync`.

**Errors**: a request that fails is retried 3 times (2 s, 10 s, 30 s); then the sync stops, `last_error` is
saved, and the next attempt is at the next tick. The data already written stays.

**When it runs**: a goroutine started from `cmd/hobstack` with the app's context (it stops on Ctrl+C):
- at startup: the first sync (or its continuation) if `full_done` is missing, otherwise the update if
  `last_sync_at` is older than 24 h;
- then a check every hour, with the same rule (an unfinished first sync is also resumed at the hour);
- "Update now" from the UI: starts the update (or continues the first sync) immediately.
Only one sync at a time (mutex; the second request gets "already running").

## 4. The search

`Catalog.Search(query, cursor string) ([]Server, string, error)`, the same shape as `Client.Search`:
- the text is cut into words (spaces), lowercase, max 8 words; each word must appear in `search`
  (`instr`, no LIKE, so `%` and `_` are not special);
- the order: the name (the segment after the last `/`) equal to the searched text, then names that contain the first word, then the rest;
  within each group by `updated_at` descending, then `name`;
- without text: all of them, by `updated_at` descending;
- 30 per page; the cursor is the offset (opaque text for the UI, validated: number >= 0, otherwise 400);
- each row: `normalize(entry)` -> `Server` (the rows that normalize refuses are skipped).

## 5. Web server

`GET /api/library/registry?search=&cursor=` (the same URL):
- catalog ready (`full_done`): it searches locally; the response additionally has `catalog` (see below). It is a 502 only if
  the catalog file cannot be read.
- catalog in progress: it searches at the registry as today (`Client.Search`, 10 min cache), but with a 60 s timeout; the error has the new
  message "The MCP registry is slow or not reachable right now. Try again in a minute." (502), plus `catalog`.

`catalog`: `{ state: "building" | "ready", count, updatedAt (last_sync_at or null), syncing: bool, lastError (text or
null) }`.

`GET /api/library/registry/status` -> only `catalog` (for refreshing in the UI).
`POST /api/library/registry/sync` -> 202 and starts the sync; 409 `{error: "The catalog is already updating."}` if
it is already running.

## 6. UI (the Add MCP server page)

- Under the search field, a small row:
  - ready: `Catalog: 31,204 servers · updated 3 h ago · Update now` (during the update: `Updating…` instead of the link);
  - in progress: `Building local catalog… 12,400 servers so far. Search uses the live registry until it's done.`;
  - error (`lastError`): `Last update failed: <short error>` + `Update now`.
  While `syncing` is true, the row refreshes every 3 s through `/status`; when the catalog becomes ready, the current
  search is redone (locally).
- The search: the previous request is canceled (AbortController) when typing again; while the registry waits (only in
  "building" mode) `Searching the registry… this can take up to a minute.` appears.
- The rest of the page (results, Install, From your Claude) stays the same.

## 7. Tests

Without internet: the registry is an `httptest.Server` with pages saved / built in the test.
- catalog: first sync over 3 pages; stopped after page 2 (error) and resumed from `full_cursor`; update with
  new server, new version (replaces), old version (ignored), `deleted` on the current version (deleted), `deleted` on
  another version (nothing), entry that normalize refuses; `updated_since` sent = `last_sync_at - 1 h`; retries
  and `last_error`; unknown schema => file rebuilt.
- search: several words, the order (exact name first), `%`/`_` as ordinary text, pagination with cursor, invalid cursor,
  no text.
- web: catalog ready => no request to the registry; in progress => proxy to the registry + `catalog.state = building`; `/status`;
  `/sync` 202 and 409 when running.
- UI: `node --check`; screenshots (empty instance, fake claude, local test registry) at 1440 and 390: catalog ready,
  in progress, error.

## Stages

1. `Catalog` (file, schema, full sync + update, search) with tests.
2. The sync goroutine in `cmd/hobstack` + the web endpoints.
3. UI (the status row, Update now, search cancellation, the waiting message).
4. CLAUDE.md.
