# Sign-in for remote MCP servers (OAuth) — design

## Why

Remote MCP servers such as the official Atlassian one (`com.atlassian/atlassian-mcp-server`,
`https://mcp.atlassian.com/v2/mcp`) only work after a browser sign-in (OAuth). HobStack's agents run
`claude -p`, which cannot start that sign-in: the server shows up with `status: "needs-auth"` in the
run's `system/init` event and no `mcp__<server>__*` tools (verified with claude 2.1.333). Today the user
only finds out when an agent says so in chat, and the only fix is leaving HobStack for an interactive
Claude Code session and relying on Claude Code sharing its token with headless runs (unverified, internal
to Claude Code).

Goal: the user connects such a server from HobStack with one click and a browser sign-in, and every agent
of every project that has the server gets working tools from then on.

## Goals

- A **Connect** button for remote Library MCP items that need OAuth: HobStack runs the whole OAuth flow
  itself and keeps the tokens.
- Runs get the token as `Authorization: Bearer …` (the path `AUTH_TOKEN` already uses in
  `library.mcpServer`), refreshed automatically before it expires.
- When a run reports `needs-auth`, a card in **Needs you**: "<server> needs you to sign in" with Connect.
  Connecting closes the cards and tells the agents that the tools are available.
- Generic: any remote server that follows the MCP authorization spec (2025-06-18: protected resource
  metadata, RFC 8414 authorization server metadata, dynamic client registration, PKCE S256, RFC 8707
  `resource`), not Atlassian-specific code.

## Non-goals

- OAuth for local (stdio) servers: they handle their own sign-in.
- Reading or writing Claude Code's own MCP token store.
- client_credentials / API-token flows (servers with API tokens keep using `AUTH_TOKEN`).
- Listing the server's tools after connecting (the Publish probe is stdio-only today); may come later.

## Anti-goals

- Tokens never leave the API (like `claude_accounts` tokens: private fields, never in JSON responses,
  never in logs, never in the agent's turn text).
- The localhost callback must not let another page complete or hijack a flow (state + PKCE, flows only
  in memory, expiring).
- A failed refresh must not leave agents silently without tools: it becomes a Needs you card again.

## Approaches

- **A. HobStack runs OAuth itself (chosen by the user).** Full control, in-app, generic, works with the
  per-project Claude accounts because the token goes in our own `--mcp-config`.
- B. Open a terminal with interactive `claude` and `/mcp`. Cheap, but depends on Claude Code's internal
  token storage being shared with `-p` runs under the same server name/URL (not verifiable), and the UX
  is a terminal. Rejected.
- C. Wrap the server with a third-party stdio proxy (`npx mcp-remote <url>`) that does OAuth and caches
  tokens. Adds an npm dependency and an external token cache we do not control. Rejected.

## Design

### Verified against Atlassian (2026-12-02)

- `POST https://mcp.atlassian.com/v2/mcp` without a token → `401`,
  `WWW-Authenticate: Bearer resource_metadata="https://mcp.atlassian.com/.well-known/oauth-protected-resource/v2/mcp"`.
- Protected resource metadata: `resource`, `authorization_servers: ["https://auth.atlassian.com/<tenant>"]`,
  `scopes_supported` (long list, includes `offline_access`).
- Authorization server metadata at `https://auth.atlassian.com/.well-known/oauth-authorization-server/<tenant>`
  (RFC 8414 path insertion; also served at `<issuer>/.well-known/oauth-authorization-server`):
  `authorization_endpoint`, `token_endpoint`, `registration_endpoint`, `code_challenge_methods_supported: [S256]`,
  `token_endpoint_auth_methods_supported` includes `none`, grants include `refresh_token`.

### Detecting that a server needs OAuth

1. **At install / publish of a remote item** (Library add, registry install, `install_mcp`): an
   unauthenticated `initialize` POST to the URL. A `401` with `WWW-Authenticate: Bearer` and no
   `AUTH_TOKEN` configured marks the item `auth = "oauth"`. Network errors leave it unknown (not a failure).
2. **At run time**: the runner parses `system/init` → `mcp_servers[]`; a server with `status: "needs-auth"`
   whose name is a Library item in the project marks the item `oauth` (if not already) and records the card
   (below). This catches servers that were installed before this feature or whose probe failed.

### The flow

- `POST /api/library/{id}/oauth/start` (remote items only) →
  1. discovery: `resource_metadata` from the `WWW-Authenticate` header of an unauthenticated request; fallback
     `<origin>/.well-known/oauth-protected-resource<path>` then `<origin>/.well-known/oauth-protected-resource`.
     First authorization server; its metadata via RFC 8414 (path-inserted, then `<issuer>/.well-known/oauth-authorization-server`,
     then OpenID `openid-configuration`). Require S256.
  2. client: reuse the stored registration for that item if its `redirect_uri` still matches; otherwise
     dynamic client registration (`client_name: "HobStack"`, `redirect_uris: [<redirect>]`,
     `grant_types: [authorization_code, refresh_token]`, `token_endpoint_auth_method: none`). No
     `registration_endpoint` → error "This server needs a pre-registered client; HobStack can't connect to it yet."
  3. scope: the `scope` from `WWW-Authenticate` if present, else `scopes_supported` from the resource
     metadata, else none.
  4. an in-memory pending flow keyed by a random `state` (verifier, item, AS metadata, client), expiring in
     10 minutes; returns `{url}` = the authorization URL with `response_type=code`, `client_id`,
     `redirect_uri`, `state`, `code_challenge`(S256), `scope`, `resource`.
- The UI opens `url` (app window: external link → system browser, via the existing shim; browser: new tab).
- `GET /oauth/callback?code&state` (outside `/api/`, so the redirect URI is short):
  unknown / expired state → an error page. Otherwise exchange the code at `token_endpoint`
  (`grant_type=authorization_code`, `code_verifier`, `redirect_uri`, `client_id`, `resource`), save the
  connection, close the item's Needs you cards, wake the affected agents, broadcast an SSE event, and show a
  small "Connected to <server>. You can close this tab." page. An `error` query parameter from the AS →
  the error page with its `error_description`.
- Redirect URI: `http://127.0.0.1:<the port HobStack listens on>/oauth/callback`.

### Storage (migration 046)

- `library_items.auth TEXT NOT NULL DEFAULT ''` — `''` (unknown / none) or `'oauth'`.
- `mcp_oauth` (one row per Library item, `item_id` PK, FK on delete cascade): `client_id`, `client_secret`
  (if the registration returned one), `redirect_uri`, `token_endpoint`, `resource`, `scope`,
  `access_token`, `refresh_token`, `expires_at` (NULL = unknown), `connected_at`, `last_error`.
  A row with no `access_token` = registered but not connected. Disconnect deletes the tokens and keeps the
  registration.

### Using the token in runs: a local proxy

The token is never written into `--mcp-config`. For a remote item with `auth = "oauth"` that is connected,
`library.Build` points claude at HobStack itself:
`{"type":"http","url":"http://127.0.0.1:<port>/mcp-proxy/<secret>/<item name>"}`, where `<secret>` is a
random value HobStack generates at startup (in memory, like the `/mcp/<token>` of the app's own MCP server),
so other local processes cannot use the proxy.

- The proxy (`internal/mcpauth`, mounted outside `/api/`) forwards every request to the item's URL
  (path, query, body, `Mcp-Session-Id` / `Mcp-Protocol-Version` and the other MCP headers), streaming the
  response (SSE included; `httputil.ReverseProxy` with `FlushInterval: -1`), and sets
  `Authorization: Bearer <fresh token>` on each request. This fixes tokens that expire in the middle of a
  long run.
- `Token(itemID)` returns the cached access token, refreshing it when `expires_at` is within 5 minutes
  (one mutex per item, because refresh tokens may rotate; the new refresh token replaces the old one).
  A background loop (every minute) refreshes tokens that are close to expiring, so a request rarely waits
  on the network. `Build` never calls the network: it only checks "connected or not" from the store
  (it runs under the team lock).
- Upstream `401`: refresh once and retry the request; still `401`, or refresh fails (`invalid_grant`, `4xx`)
  → clear the tokens, set `last_error`, return the 401 to claude, and raise the card (below). So a revoked
  consent or a rejected token also ends as "Not connected", never "Connected" with agents lacking tools.
- Not connected → the server is left out of `--mcp-config`, and the turn line says "Library server <name>
  is off: it needs the user to sign in to it. If you need it, tell the user to connect it (Needs you); otherwise
  continue without it."
- An explicit `AUTH_TOKEN` secret wins over OAuth (backwards compatible: the item stays a direct
  `type: http` entry with the header, as today).
- Token values stay out of `inputsHash` and the cached plugin folder.
- Changing an item's URL clears its connection and registration.

### Needs you card

- Reuse `access_requests` with a new kind `AccessMCPAuth` (tool = `"mcp"`, detail `{"server":"<name>"}`).
  **One open card per (project, server)** (decided by the user): created by the first run in that project
  whose Build leaves the server out (or whose proxy gets a final 401), merged afterwards (count++, the
  agent / task columns = the last run that hit it). Only real runs create it: the `/skills` chat list and
  other Build callers do not. For "Default for all projects" items it therefore appears only in projects
  where agents actually run.
- Card text: "<server> needs you to sign in" with **Connect** (starts the flow) and Dismiss.
- The card does **not** hold up the task: it is excluded from the "open access request" task rules (the task
  can be "stuck", is re-queued as usual, goes to review normally). The agent continues without the server,
  or asks the user with `ask_user` if it really needs it.
- After a successful connect: close every open `AccessMCPAuth` card for that server (all projects), and, like
  `team.SkillAvailable`, queue a note to the agent recorded on each card: "<server> is connected now; its
  tools (mcp__<server>__*) are available." (task note on its task, chat note otherwise), then Kick.

### UI

- Library item page (remote MCP): a "Sign-in" row — "Connected · since <date>" with Reconnect / Disconnect,
  or "Not connected" with Connect, plus `last_error` when set. Shown when `auth = "oauth"` or when the
  item has no `AUTH_TOKEN` (so the user can try Connect on any remote server).
- Instructions > MCP servers: a "Sign in needed" label with Connect on items that are `oauth` and not connected.
- Needs you card as above. All update live through an SSE event `mcp_auth` `{itemId}`.

## Decisions I made (please check)

- **One connection per (Library item, project)** (changed by the user on 2026-12-02): each project signs in on its own,
  so different projects can use different accounts; connecting in one project never affects another.
- A not-connected OAuth server is **left out** of the run instead of being passed to claude (which would
  only report `needs-auth`), so the agent gets a clear turn line.
- Runs reach the server through a local proxy that adds a fresh token to every request (mid-run expiry,
  revocation detection, the token never on disk in the run config).
- The card does not hold up the task.
- Dismissing a card doesn't disconnect anything; the next run that leaves the server out makes a new card.
- One card per project and server (the user's choice).

## Left to the builder

- HTTP client details (timeouts ~10 s per discovery request, total flow start ≤ 30 s), error texts.
- The exact look of the callback page and the Library row.
- Tests: discovery and the token exchange against an `httptest` authorization server + resource server
  (401 with `WWW-Authenticate`, RFC 8414 path insertion, DCR, PKCE check, refresh rotation, invalid_grant);
  `system/init` parsing; the proxy (header injection, SSE streaming, 401 → refresh → retry → disconnect);
  Build with connected / not connected / AUTH_TOKEN precedence.
- Manual check at the end with the real Atlassian server.

## Change: connections per project (2026-12-02, decided by the user)

The connection belongs to a (Library item, project) pair instead of the item:
- `mcp_oauth` is keyed by `(item_id, project_id)` (both FKs, cascade); each row has its own client registration and tokens.
  Migration 046 is changed in place (it was never released).
- `mcpauth`: `Start(ctx, itemID, projectID)`, `Finish` returns `(itemID, projectID)`, `Token(ctx, itemID, projectID)`,
  invalidation and the `OnConnected` / `OnDisconnected` callbacks carry the project; the pending flow remembers the project.
- Proxy path `/mcp-proxy/<secret>/<projectID>/<name>[/...]`; `ProxyURL(projectID, name)`; `Lib.ProxyURL func(projectID int64, name string) string`.
- `library.Build(projectID)` checks the connection of that project.
- `team.MCPConnected(projectID, server)` / `MCPDisconnected(projectID, server)` close and wake only in that project.
- API: `POST /api/projects/{pid}/library/{id}/oauth/start` and `DELETE /api/projects/{pid}/library/{id}/oauth`; the item view's
  `oauth` becomes `{needed, connections: [{projectId, projectName, connected, connectedAt, lastError}]}` for the projects where the item
  is effectively installed; the project library view's `oauth` is that project's status.
- UI: Connect / Disconnect live in the project (Needs you card, Instructions > MCP servers); the Library item page lists
  the projects with their status and a Connect / Disconnect per project.

## Change: a connection per project or per Claude account (2026-12-02, decided by the user)

A sign-in belongs either to one **project** or to one **Claude account** (`claude_accounts`, with 0 = Default, the
logged-in CLI); there is no global connection.
- Storage: `mcp_oauth` rows are keyed by `(item_id, scope, scope_id)` with `scope` = `'project'` (scope_id = project id) or
  `'account'` (scope_id = account id, 0 = Default). Migration 047 rebuilds the table and keeps the existing rows as
  `'project'` ones (046 is already on the user's DB). Deleting a project / an account / an item deletes its rows.
- Which connection a project uses (resolved at every proxied request and at Build): its own `'project'` row if that one is
  connected; otherwise the `'account'` row of the project's Claude account (`projects.account_id`, NULL = 0). A project that
  changes its Claude account uses the new account's connection from its next request.
- Each row keeps its own client registration, tokens and refresh lock (the lock key becomes (item, scope, scope_id)); all the
  security properties stay as they are. The proxy path stays `/mcp-proxy/<secret>/<projectID>/<name>`.
- API: `POST /api/projects/{pid}/library/{id}/oauth/start` takes `{"scope":"project"|"account"}` (account = the project's
  account); `DELETE /api/projects/{pid}/library/{id}/oauth?scope=project|account`. The item view's `oauth.connections` lists
  the Claude accounts used by the projects that have the item (`{scope:"account", accountId, name, connected, connectedAt,
  lastError}`) and the projects (`{scope:"project", projectId, projectName, connected (effective), via: "project"|"account"|"",
  accountName, ...}`); the project library view's `oauth` is that project's effective status plus `via`.
- Connecting an account closes the sign-in cards and wakes the agents in every project on that account that has the item
  and no own connection; a project connection does so only in that project. Disconnect likewise only touches the projects
  that used that connection.
- UI: Connect asks where: "For all projects on <account>" (default) or "Only this project". The Library item page lists the
  accounts, then the projects with "via <account>" / "own" / "not connected", each with Connect / Disconnect.
