# MCP OAuth sign-in Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Remote Library MCP servers that need OAuth (e.g. Atlassian) get a Connect button; HobStack runs the OAuth flow, keeps the tokens and gives runs a local proxy that adds a fresh token to every request.

**Architecture:** A new package `internal/mcpauth` does discovery (RFC 9728 / RFC 8414), dynamic client registration, PKCE, the token exchange / refresh and a reverse proxy mounted at `/mcp-proxy/<secret>/<item>`. `library.Build` points connected OAuth items at that proxy and leaves out the not-connected ones (reporting them in `Build.NeedsSignIn`); `team` turns those (and `needs-auth` from the run's `system/init`) into one Needs you card per (project, server); connecting closes the cards and wakes the agents.

**Tech Stack:** Go stdlib (`net/http`, `net/http/httputil`, `crypto/sha256`), SQLite (modernc), vanilla JS ES modules.

**Spec:** `docs/superpowers/specs/2026-12-02-hobstack-mcp-oauth-design.md`

## Global Constraints

- Work in a worktree: `.worktrees/mcp-oauth` on branch `mcp-oauth`, from `main`.
- `go vet ./...`, `go build -race ./...`, `go test ./...` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` and `GOOS=windows go build ./cmd/hobstack`.
- Changed JS: copy to `.mjs` and `node --check`; `node --test scripts/jstest/*.test.mjs` passes.
- Everything in English (UI, errors, comments, commits). Simple, commented Go (the author is a Go beginner).
- Tokens (access, refresh, client secret) never appear in JSON responses, logs, turn text or `--mcp-config` files.
- No new dependencies.
- UI changes verified with headless Chrome / CDP screenshots on a scratch instance (never restart the main HobStack while `pgrep -f "claude -p"` finds runs).
- Commit per task; no push.

## Review Focus

1. Callback with a reused / unknown / expired `state`, or an `error=access_denied` from the AS: a clear error page, nothing saved, no panic.
2. Two runs refreshing the same item at once with a rotating refresh token: only one refresh request reaches the AS; both get the new token.
3. SSE responses through the proxy are streamed (not buffered until the end) and `Mcp-Session-Id` round-trips.
4. A request to `/mcp-proxy/` with a wrong secret or an item that isn't OAuth/connected: 404/401, never forwarded.
5. A "Default for all projects" OAuth item that is not connected: exactly one card per project where a run happened, merged on later runs; none from the `/skills` chat list.

---

### Task 1: Store — migration, OAuth rows, sign-in cards

**Files:**
- Create: `internal/store/migrations/046_mcp_oauth.sql`, `internal/store/mcp_oauth.go`, `internal/store/mcp_oauth_test.go`
- Modify: `internal/store/library.go` (LibraryItem.Auth: column in select/insert/scan), `internal/store/access.go`, `internal/store/tasks.go:210-211`, `internal/store/access_test.go`

**Interfaces:**
- Produces:
  - `LibraryItem.Auth string` (`json:"auth"`): `""` or `store.AuthOAuth = "oauth"`.
  - `func (s *Store) SetLibraryItemAuth(id int64, auth string) error`
  - `type MCPOAuth struct { ItemID int64; ClientID, ClientSecret, RedirectURI, TokenEndpoint, Resource, Scope, AccessToken, RefreshToken string; ExpiresAt *time.Time; ConnectedAt *time.Time; LastError string }` — all fields `json:"-"` except `ConnectedAt` (`connectedAt`) and `LastError` (`lastError`).
  - `func (s *Store) GetMCPOAuth(itemID int64) (MCPOAuth, error)` (`ErrNotFound` when no row)
  - `func (s *Store) SaveMCPOAuth(o MCPOAuth) error` (upsert of the whole row)
  - `func (s *Store) ClearMCPOAuthTokens(itemID int64, lastError string) error` (tokens + connected_at to empty/NULL, keeps the registration)
  - `func (s *Store) MCPOAuthConnected(itemID int64) (bool, error)` (row with a non-empty access_token)
  - `func (s *Store) ListMCPOAuthExpiring(before time.Time) ([]int64, error)` (connected, refresh token set, expires_at < before)
  - `const AccessMCPAuth = "mcp_auth"`; `func MCPAuthDetail(server string) string` → `{"server":"<name>"}`
  - `func (s *Store) RecordMCPAuthRequest(projectID, agentID int64, taskID *int64, server string) error`: one open row per (project, kind, detail); merge = count+1 and agent_id / task_id / updated_at = the latest.
  - `func (s *Store) ListOpenMCPAuthRequests(server string) ([]AccessRequest, error)` (all projects)

- [ ] **Step 1: Write the failing tests** in `mcp_oauth_test.go`:
  - `TestMCPOAuthRoundTrip`: SaveMCPOAuth then GetMCPOAuth returns the same values; `MCPOAuthConnected` true; `ClearMCPOAuthTokens(id, "revoked")` → connected false, `ClientID` kept, `LastError == "revoked"`.
  - `TestMCPOAuthDeletedWithItem`: deleting the library item removes the row (`GetMCPOAuth` → ErrNotFound).
  - `TestListMCPOAuthExpiring`: rows expiring at now+1m and now+1h; `ListMCPOAuthExpiring(now+5m)` returns only the first.
  - `TestMCPAuthRequestOnePerProject`: two calls for the same project and server from different agents/tasks → one open row, `Count == 2`, `AgentID` = the second agent; another project → its own row; `ListOpenMCPAuthRequests("atlassian")` returns both.
  - `TestMCPAuthRequestDoesNotHoldTask`: with an open mcp_auth row on (agent, task), `HasOpenAccessRequest(agent, task)` is false and the task is re-queued by `RequeueInProgress`.
  - `TestLibraryItemAuth`: `SetLibraryItemAuth(id, "oauth")` → `GetLibraryItem(id).Auth == "oauth"`.
- [ ] **Step 2: Run** `go test ./internal/store -run 'MCPOAuth|MCPAuth|LibraryItemAuth'` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement.** Migration 046: `ALTER TABLE library_items ADD COLUMN auth TEXT NOT NULL DEFAULT ''`; `CREATE TABLE mcp_oauth (item_id INTEGER PRIMARY KEY REFERENCES library_items(id) ON DELETE CASCADE, client_id TEXT NOT NULL DEFAULT '', client_secret TEXT NOT NULL DEFAULT '', redirect_uri TEXT NOT NULL DEFAULT '', token_endpoint TEXT NOT NULL DEFAULT '', resource TEXT NOT NULL DEFAULT '', scope TEXT NOT NULL DEFAULT '', access_token TEXT NOT NULL DEFAULT '', refresh_token TEXT NOT NULL DEFAULT '', expires_at TEXT, connected_at TEXT, last_error TEXT NOT NULL DEFAULT '')`. If `DeleteLibraryItem` does not rely on FK cascade (check whether foreign keys are on), delete the row there explicitly. `HasOpenAccessRequest` and `notWaitingAnswer` exclude `kind = 'mcp_auth'`.
- [ ] **Step 4: Run** `go test ./internal/store` — Expected: PASS.
- [ ] **Step 5: Commit** `store: OAuth connections for MCP items and sign-in cards`

### Task 2: mcpauth — discovery, connect flow, tokens

**Files:**
- Create: `internal/mcpauth/mcpauth.go`, `internal/mcpauth/discover.go`, `internal/mcpauth/mcpauth_test.go`

**Interfaces:**
- Consumes: Task 1 store functions.
- Produces:
  - `type Manager struct` ; `func New(st *store.Store, redirectURI string) *Manager` (redirectURI = `<base url>/oauth/callback`)
  - `func NeedsOAuth(ctx context.Context, url string) bool` — unauthenticated `initialize` POST; true on 401 with `WWW-Authenticate` starting with `Bearer`.
  - `func (m *Manager) Start(ctx context.Context, itemID int64) (authURL string, err error)`
  - `func (m *Manager) Finish(ctx context.Context, q url.Values) (itemID int64, err error)` — handles `code`+`state` or `error`/`error_description`.
  - `func (m *Manager) Token(ctx context.Context, itemID int64) (string, error)`; `var ErrNotConnected = errors.New("not connected")`
  - `func (m *Manager) Invalidate(itemID int64, reason string)` (used by the proxy on a final 401)
  - `func (m *Manager) RefreshLoop(ctx context.Context)` (every minute: `ListMCPOAuthExpiring(now+5m)` → Token)
  - `func (m *Manager) OnConnected(fn func(itemID int64))`, `func (m *Manager) OnDisconnected(fn func(itemID int64))` — callbacks set once at wiring.

- [ ] **Step 1: Write the failing tests** with one `httptest.Server` playing resource + authorization server (handlers for `/mcp` → 401 + `WWW-Authenticate: Bearer resource_metadata="<srv>/.well-known/oauth-protected-resource/mcp"`, the PRM JSON, `/.well-known/oauth-authorization-server/tenant` (RFC 8414 path insertion; issuer `<srv>/tenant`), `/tenant/dcr/register`, `/authorize` (not called), `/oauth/token`):
  - `TestNeedsOAuth`: true for that `/mcp`; false for a 200 server; false for a connection error.
  - `TestStartBuildsAuthURL`: Start registers a client (DCR body has `redirect_uris: [redirectURI]`, `token_endpoint_auth_method: "none"`, `grant_types` with `authorization_code` and `refresh_token`); the URL has `response_type=code`, `client_id`, `redirect_uri`, `state`, `code_challenge_method=S256`, `code_challenge`, `resource=<srv>/mcp`, and `scope` from `scopes_supported` (space-joined); a second Start reuses the stored client (DCR called once).
  - `TestStartNoRegistrationEndpoint`: error contains `pre-registered client`.
  - `TestStartFallsBackToRootPRM`: no `resource_metadata` in the header → PRM fetched from `/.well-known/oauth-protected-resource`.
  - `TestFinishExchangesCode`: Finish with the `state` from Start and `code=abc` → token request has `grant_type=authorization_code`, `code_verifier` whose S256 matches the `code_challenge`, `resource`; row saved, connected, `OnConnected` called with the item id.
  - `TestFinishBadState`: unknown state → error, nothing saved; the same state used twice → second fails; a state older than 10 minutes (inject clock `m.now`) → fails.
  - `TestFinishASError`: `error=access_denied&error_description=No` → error mentions `No`.
  - `TestTokenRefreshes`: token with expires_at in 1 minute → `Token` posts `grant_type=refresh_token`, stores the rotated refresh token; 20 concurrent `Token` calls → exactly 1 refresh request.
  - `TestTokenInvalidGrant`: refresh answers 400 `invalid_grant` → `ErrNotConnected`, tokens cleared, `LastError` set, `OnDisconnected` called.
- [ ] **Step 2: Run** `go test ./internal/mcpauth` — Expected: FAIL (package empty).
- [ ] **Step 3: Implement.** Discovery order (spec "The flow" §1); scope = `scope` param of `WWW-Authenticate`, else PRM `scopes_supported`, else none; pending flows in a map guarded by a mutex, 10-minute expiry, deleted on use; one `sync.Mutex` per item for Token; HTTP client timeout 10 s; `expires_in` → `ExpiresAt` (absent = nil = never refreshed proactively). Error texts are user-facing, short.
- [ ] **Step 4: Run** `go test -race ./internal/mcpauth` — Expected: PASS.
- [ ] **Step 5: Commit** `mcpauth: OAuth discovery, registration, PKCE and token refresh for MCP servers`

### Task 3: mcpauth — the proxy

**Files:**
- Create: `internal/mcpauth/proxy.go`, `internal/mcpauth/proxy_test.go`

**Interfaces:**
- Produces:
  - `func (m *Manager) ProxyHandler() http.Handler` — serves `/mcp-proxy/{secret}/{name}/...`.
  - `func (m *Manager) ProxyURL(name string) string` — `<base>/mcp-proxy/<secret>/<name>`; `<secret>` = 32 random hex bytes made in `New`.

- [ ] **Step 1: Write the failing tests:**
  - `TestProxyAddsToken`: upstream records `Authorization`; request through the proxy → `Bearer <stored token>`; any incoming `Authorization` header is replaced.
  - `TestProxyStreamsSSE`: upstream writes one SSE event, flushes, waits on a channel; the client reads the first event before the channel is released.
  - `TestProxySessionHeader`: `Mcp-Session-Id` from upstream reaches the client and the client's goes upstream.
  - `TestProxyRejects`: wrong secret → 404; unknown name / non-OAuth item → 404; not connected → 401; none of them reach upstream.
  - `TestProxy401RefreshRetry`: upstream 401 once then 200 → refresh happened, client gets 200. Upstream 401 always → client gets 401, tokens cleared (`OnDisconnected` called).
- [ ] **Step 2: Run** `go test ./internal/mcpauth -run Proxy` — Expected: FAIL.
- [ ] **Step 3: Implement** with `httputil.ReverseProxy` (`Rewrite` to the item URL + remaining path, `FlushInterval: -1`). For the 401 retry buffer the request body (MCP JSON-RPC bodies are small; cap 10 MB) so it can be resent once. The item is found by name with `FindLibraryItem(KindMCP, name)`.
- [ ] **Step 4: Run** `go test -race ./internal/mcpauth` — Expected: PASS.
- [ ] **Step 5: Commit** `mcpauth: local proxy that adds a fresh token to every MCP request`

### Task 4: library.Build uses the proxy

**Files:**
- Modify: `internal/library/library.go` (Lib, Build, mcpServer), `internal/library/library_test.go`

**Interfaces:**
- Consumes: `store.MCPOAuthConnected`, `LibraryItem.Auth`.
- Produces:
  - `Lib.ProxyURL func(name string) string` (field; nil = OAuth items are treated as not connected).
  - `Build.NeedsSignIn []string` (item names left out because nobody signed in).
  - `func SignInLine(name string) string` — `Library server <name> is off: it needs the user to sign in to it. If you need it, tell the user to connect it (Needs you); otherwise continue without it.`

- [ ] **Step 1: Write the failing tests:** `TestBuildOAuthConnected` (item auth oauth + connected → `MCPServers[name] == {"type":"http","url": ProxyURL(name)}`, no `headers`, `Allow` has `mcp__name`); `TestBuildOAuthNotConnected` (left out of MCPServers and Allow, `NeedsSignIn == [name]`, TurnLines has `SignInLine(name)`); `TestBuildAuthTokenWins` (oauth item with an `AUTH_TOKEN` secret → direct URL + Bearer header as today).
- [ ] **Step 2: Run** `go test ./internal/library -run BuildOAuth\|BuildAuthToken` — Expected: FAIL.
- [ ] **Step 3: Implement** in the `case store.KindMCP` branch; no network calls in Build.
- [ ] **Step 4: Run** `go test ./internal/library` — Expected: PASS.
- [ ] **Step 5: Commit** `library: OAuth MCP servers go through the local proxy or are left out`

### Task 5: runner reports needs-auth

**Files:**
- Modify: `internal/runner/tracker.go` (observe), `internal/runner/runner.go` (Outcome), `internal/runner/tracker_test.go`

**Interfaces:**
- Produces: `Outcome.NeedsAuth []string` — server names with `status: "needs-auth"` in the `system`/`init` event.

- [ ] **Step 1: Write the failing test** `TestTrackerNeedsAuth`: feed `{"type":"system","subtype":"init","mcp_servers":[{"name":"hobstack","status":"connected"},{"name":"atlassian-mcp-server","status":"needs-auth"}]}` then a result → `outcome(...).NeedsAuth == ["atlassian-mcp-server"]`.
- [ ] **Step 2: Run** `go test ./internal/runner -run NeedsAuth` — Expected: FAIL.
- [ ] **Step 3: Implement** (decode `mcp_servers` only when `type == "system" && subtype == "init"`).
- [ ] **Step 4: Run** `go test ./internal/runner` — Expected: PASS.
- [ ] **Step 5: Commit** `runner: report MCP servers that need sign-in`

### Task 6: team — cards and wake-up

**Files:**
- Create: `internal/team/mcp_auth.go`, `internal/team/mcp_auth_test.go`
- Modify: `internal/team/run.go` (after Build at :104; in finish where Outcome is handled)

**Interfaces:**
- Consumes: `Build.NeedsSignIn`, `Outcome.NeedsAuth`, `store.RecordMCPAuthRequest`, `ListOpenMCPAuthRequests`, `SetLibraryItemAuth`.
- Produces:
  - `func (t *Team) MCPConnected(server string) error` — dismiss every open `mcp_auth` card for the server, `wakeAgent(r, "<server> is connected now; its tools (mcp__<server>__*) are available.")` once per (agent, task), emit `"access"` per project, Kick each project.
  - `func (t *Team) MCPDisconnected(server string)` — only emits `"access"` (cards come from the next runs).

- [ ] **Step 1: Write the failing tests** (use the team test helpers already used by `skills_test.go` / the fake runner):
  - `TestSignInCardFromBuild`: project with an OAuth item not connected; a task run starts → one open mcp_auth card (agent + task of the run); a second run → same card, count 2.
  - `TestSignInCardFromNeedsAuth`: an outcome with `NeedsAuth: ["srv"]` for a Library item `srv` of the project → item `Auth` becomes `oauth` and a card exists; a name that is not a Library item (e.g. the user's own) → nothing.
  - `TestMCPConnectedWakesAgents`: two cards in two projects → both dismissed, each agent got the note (task note on the task, chat note when task nil).
  - `TestSignInCardDoesNotHoldTask`: the run ends without report_done → the task follows the normal path (not held by the card).
- [ ] **Step 2: Run** `go test ./internal/team -run SignIn\|MCPConnected` — Expected: FAIL.
- [ ] **Step 3: Implement.** Cards only from real runs (run.go), never from `web` Build calls.
- [ ] **Step 4: Run** `go test ./internal/team` — Expected: PASS.
- [ ] **Step 5: Commit** `team: sign-in cards for MCP servers and wake-up on connect`

### Task 7: web + wiring

**Files:**
- Create: `internal/web/api_mcp_oauth.go`, `internal/web/api_mcp_oauth_test.go`
- Modify: `internal/web/server.go` (routes, `SetMCPAuth`), `internal/web/api_library.go` (itemView), `internal/web/api_access.go` (accessView `server` field for mcp_auth), `internal/web/api_mcp_install.go` + `api_library.go:518` + `api_mcp_requests.go:149` (mark oauth at install), `cmd/hobstack/main.go`

**Interfaces:**
- Consumes: Tasks 2, 3, 6.
- Produces (HTTP):
  - `POST /api/library/{id}/oauth/start` → `{url}`; 400 for non-remote items.
  - `DELETE /api/library/{id}/oauth` → disconnect (ClearMCPOAuthTokens with reason "Disconnected by you.").
  - `GET /oauth/callback` → HTML page "Connected to <name>. You can close this tab." or "Couldn't connect to <name>: <error>"; on success publishes SSE `mcp_auth` `{itemId}` to all projects (project id 0) and calls `team.MCPConnected(name)`.
  - `/mcp-proxy/` → `mcpauth.ProxyHandler()`.
  - itemView gains `oauth: {needed bool, connected bool, connectedAt, lastError}` (only for remote MCP items).
  - accessView for `kind == "mcp_auth"` gains `server` and `itemId`.
- [ ] **Step 1: Write the failing tests:** start on a local item → 400; callback with a bad state → 400 page without token text; itemView JSON for a connected item contains no `access_token`/`refresh_token` strings (marshal and search); creating a remote item whose URL answers 401 Bearer marks `auth == "oauth"`.
- [ ] **Step 2: Run** `go test ./internal/web -run OAuth` — Expected: FAIL.
- [ ] **Step 3: Implement**; in `main.go`: `ma := mcpauth.New(st, url+"/oauth/callback")`, `lib.ProxyURL = ma.ProxyURL`, callbacks to `tm.MCPConnected` / `tm.MCPDisconnected` (by item name), `go ma.RefreshLoop(ctx)`, `webSrv.SetMCPAuth(ma)`. `NeedsOAuth` at install runs with a 10 s timeout and only for remote items without `AUTH_TOKEN`; failure leaves `auth` empty.
- [ ] **Step 4: Run** `go vet ./... && go build -race ./... && go test ./...` — Expected: all PASS.
- [ ] **Step 5: Commit** `web: connect / disconnect MCP servers with OAuth, callback and proxy routes`

### Task 8: UI

**Files:**
- Modify: `internal/web/static/js/library.js` (usage(), the Connection box ~:392), `internal/web/static/js/access.js`, the Instructions > MCP servers list (the file that renders `libraryInstalls(pid, "mcp", …)`), `internal/web/static/js/workspace.js` or the SSE dispatcher (refresh on `mcp_auth`), `internal/web/static/app.css`

- [ ] **Step 1:** Library item page, remote MCP: under Connection a "Sign-in" row — connected: "Connected · since <relative time>" + Reconnect + Disconnect (confirm); not connected and `oauth.needed`: "Not connected" + **Connect** (primary); `lastError` as a hint. Remote without `oauth.needed` and without AUTH_TOKEN: a small "Connect with sign-in" link. Connect = `POST …/oauth/start` then open `url` with `window.open(url, "_blank")` (the app window shim sends it to the system browser).
- [ ] **Step 2:** access.js: for `kind === "mcp_auth"` the card "<server> needs you to sign in" with **Connect** (same start call) and Dismiss.
- [ ] **Step 3:** Instructions > MCP servers: label "Sign in needed" + Connect on oauth items that are not connected.
- [ ] **Step 4:** SSE `mcp_auth` re-reads the open item page / Needs you.
- [ ] **Step 5: Verify:** `node --check` on `.mjs` copies, `node --test scripts/jstest/*.test.mjs`; scratch instance + CDP screenshots of: item page not connected, item page connected (seed a row with a fake token via sqlite on the scratch DB), the Needs you card. Expected: layout matches the existing Library rows; no console exceptions.
- [ ] **Step 6: Commit** `ui: Connect / Disconnect for MCP servers that need sign-in`

### Task 9: Real check and docs

- [ ] **Step 1:** On the scratch instance with the real `com.atlassian/atlassian-mcp-server` item: Connect → sign in in the browser → "Connected"; a chat run with an agent that has the server lists `mcp__atlassian-mcp-server__*` tools in its `system/init` (check the run log). This step needs the user to sign in; ask them at this point.
- [ ] **Step 2:** CLAUDE.md "Done (MCP sign-in, spec in docs/superpowers/specs/2026-12-02-hobstack-mcp-oauth-design.md): …" paragraph (package, migration 046, proxy, cards, UI).
- [ ] **Step 3: Commit** `docs: MCP sign-in`

### Task 10: Connections per project

**Spec:** the section "Change: connections per project" of the spec (binding; it lists every signature and path).

**Files:** `internal/store/migrations/046_mcp_oauth.sql`, `internal/store/mcp_oauth.go` (+ tests), `internal/mcpauth/*` (+ tests),
`internal/library/library.go` (+ tests), `internal/team/mcp_auth.go`, `internal/team/run.go` (+ tests), `internal/web/api_mcp_oauth.go`,
`internal/web/server.go`, `internal/web/api_library.go`, `internal/web/api_access.go`, `cmd/hobstack/main.go` (+ tests),
`internal/web/static/js/mcp-signin.js`, `library.js`, `access.js`, `library-cards.js`.

- [ ] **Step 1: Tests first** — update the existing tests to the per-project signatures and add:
  `TestMCPOAuthPerProject` (store: two projects, same item, independent rows; deleting a project removes its row);
  `TestTokenPerProject` (mcpauth: refreshing project A never touches project B);
  `TestProxyPerProject` (proxy: `/mcp-proxy/<secret>/<pidA>/<name>` sends A's token, B's path sends B's, an unknown project → 404);
  `TestBuildOAuthPerProject` (library: connected in A only → A gets the proxy URL with A's id, B gets NeedsSignIn);
  `TestMCPConnectedOnlyThatProject` (team: cards in A close and A's agent is woken; B's card stays);
  `TestOAuthStartPerProject` (web: start/callback/disconnect through the project routes; the item view lists both projects with their status; no tokens in JSON).
- [ ] **Step 2: Run** `go test ./...` — Expected: FAIL (signatures).
- [ ] **Step 3: Implement** per the spec section; UI per the spec's UI bullet.
- [ ] **Step 4: Verify** `go vet ./... && go build -race ./... && go test ./...`, cross-compiles, `node --check` on changed JS, jstest; screenshots of the Library item page (two projects, one connected) and the Instructions row.
- [ ] **Step 5: Commit** `mcp sign-in: one connection per project`

### Task 11: A connection per project or per Claude account

**Spec:** the section "Change: a connection per project or per Claude account" (binding).

- [ ] **Step 1: Tests first:** store (migration 047 keeps existing project rows; effective resolution: own connected row wins,
  else the account row, NULL account = 0; deleting a project / account removes its rows); mcpauth (account-scope token shared
  by two projects on the account = one refresh; a project's own token never used for another project); proxy (project on an
  account connection gets that token; after switching its account it gets the new account's); library Build (connected via
  account → proxy URL); team (account connect closes cards in all that account's projects without own connection, not in a
  project with its own or on another account); web (start with scope account/project, the item view lists accounts and
  projects with via, no tokens in JSON).
- [ ] **Step 2: Run** `go test ./...` — Expected: FAIL.
- [ ] **Step 3: Implement** per the spec section; UI per its UI bullet.
- [ ] **Step 4: Verify** `go vet ./... && go build -race ./... && go test ./...`, cross-compiles, `node --check`, jstest; screenshots of the
  item page (one account connected, one project own, one not connected) and the Connect choice.
- [ ] **Step 5: Commit** `mcp sign-in: connection per project or per Claude account` and update the CLAUDE.md MCP sign-in paragraph.
