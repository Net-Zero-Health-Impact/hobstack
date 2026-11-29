# Search and Install for MCP servers: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In Library -> MCP, "+ Add server" opens a search in the official MCP registry and the list of servers from the user's Claude configurations; Install creates the published item (with a probe) and optionally enables it in the project.

**Architecture:** New package `internal/mcpregistry`: a client for `/v0/servers` (10 min cache, 10 s timeout, base URL configurable through `FOREMAN_MCP_REGISTRY_URL` for tests), normalization into `Server` (command built from the package or remote URL, environment variables, installable + reason) and reading the Claude configurations (names only, no values). Web: three endpoints under `/api/library`. UI: the page `#/library/mcp/add` in `library.js` (or a new module `mcp-add.js`).

**Tech Stack:** Go (net/http client, encoding/json), vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-mcp-install-design.md`

## Global Constraints

- UI, messages, errors in English; code comments in Romanian; all text through `el()`.
- `go vet ./...`, `go build -race ./...`, `go test ./...`, cross-compile darwin/arm64 and windows; JS with `node --check` on a `.mjs` copy.
- No new dependencies. Requests to the registry: GET only, no credentials, 10 s timeout, 10 min cache per (search, cursor), from the server (never from the browser).
- The tests do NOT go out to the internet: the registry is replaced by an `httptest.Server` with saved responses (files in `internal/mcpregistry/testdata/`).
- The values of environment variables from the Claude configurations are not read into responses and are not saved; only the names.
- The exact command is confirmed before the probe (UI). Probe: `library.ProbeMCP(command, args, env, 30*time.Second)`.
- Visual verification only on an empty HOME with a fake `claude` (`/private/tmp/claude-501/fakebin`), the local test registry through `FOREMAN_MCP_REGISTRY_URL`.

## Review Focus

1. **The registry doesn't answer / answers with HTML or 429**: a clear error, UI with Retry, "From your Claude" works. Test in Task 1 and Task 3.
2. **A server with a required argument without a value / a remote with a required header**: shown, Install disabled with a reason. Test in Task 1.
3. **The value of a secret variable from ~/.claude.json reaches the response or the DB**: not allowed. Test in Task 1 and Task 2.
4. **Name already in Library**: 409 on install, "In library" in the list. Test in Task 2.
5. **The probe fails**: nothing created without skipTest; with skipTest created with empty tool_names. Test in Task 2.

---

### Task 1: `internal/mcpregistry` (registry + Claude configurations)

**Files:** Create `internal/mcpregistry/registry.go`, `internal/mcpregistry/local.go`, tests + `testdata/*.json` (real responses: an npm stdio, a pypi, an oci, a remote streamable-http, a remote with a required header, an npm with a required argument without a value, a non-latest version that must be ignored).

**Interfaces (Produces):**
```go
type EnvVar struct { Name, Description string; Required, Secret bool }
type Server struct {
    ID, Name, Title, Description, Version string // ID = name@version
    Kind    string   // "local" | "remote"
    Runtime string   // "npx" | "uvx" | "docker" | ""
    Command string; Args []string; URL string
    Env     []EnvVar
    SuggestedName string // [a-z0-9-], from the last segment of the name
    Installable bool; Reason string // the reason when it can't be installed
}
type Client struct { BaseURL string; HTTP *http.Client; TTL time.Duration } // NewClient() reads FOREMAN_MCP_REGISTRY_URL, otherwise https://registry.modelcontextprotocol.io
func (c *Client) Search(ctx context.Context, search, cursor string) ([]Server, string, error) // GET /v0/servers?search=&cursor=&version=latest&limit=30
var ErrUnavailable = errors.New("registry unavailable") // timeout, status != 200, body that isn't JSON

type LocalServer struct { Source, Name, Kind, Command string; Args []string; URL string; Env []EnvVar; SuggestedName string }
func LocalServers(home string) []LocalServer // ~/.claude.json (mcpServers + projects.*.mcpServers) and Claude Desktop (darwin: Library/Application Support/Claude/claude_desktop_config.json; windows: %APPDATA%\Claude\...); missing file / invalid JSON => ignored; Env names only
```
Building rules: npm -> `npx` `-y <id>@<ver>`; pypi -> `uvx` `<id>==<ver>`; oci -> `docker` `run -i --rm [-e NAME ...] <id>:<ver>`; arguments with a default value added; a required argument without a value -> `Installable=false, Reason="Needs arguments Foreman can't fill in yet"`; remote: the first `streamable-http`/`sse`; a required header -> `Reason="Needs headers; not supported yet"`; another type -> skipped. SuggestedName: the segment after the last `/`, lowercase, anything other than `[a-z0-9-]` -> `-`, no `-` at the ends, max 40.

- [ ] Failing tests (normalization on testdata; cache: the second identical search makes no request — count the requests in httptest; timeout -> ErrUnavailable; HTML response -> ErrUnavailable; local: temporary files with secret values -> the response doesn't contain the values, only the names; missing file ignored).
- [ ] RED, implementation, GREEN; `go vet`.
- [ ] Commit: `mcpregistry: search in the MCP registry and the servers from the Claude configurations`.

### Task 2: Install (web + probe)

**Files:** Create `internal/web/api_mcp_install.go` + tests; Modify `internal/web/server.go` (routes, a `*mcpregistry.Client` in Server).

**Interfaces:**
- `GET /api/library/registry?search=&cursor=` -> `{servers: [Server + inLibrary bool], nextCursor}`; registry unavailable -> 502 `{error: "The MCP registry is not reachable right now. Try again in a minute."}`.
- `GET /api/library/local-mcp` -> `{servers: [LocalServer + inLibrary]}`.
- `POST /api/library/install-mcp` `{name, description, kind, command, args, url, secrets, skipTest, projectId}` -> 201 item | 400 validation (`library.ValidateInput`) | 409 name taken | 422 `{error, testFailed: true}`.
- `inLibrary`: there is an item `kind=mcp` with the same name, or the same command+arguments, or the same URL.
- Install: validation -> name free -> probe (local; env = the secret values already given in `projectId`, if any) -> create `status=published`, `made_by` "You", `tool_names` from the probe -> if `projectId`, installed and enabled in the project (the same path as `PUT /api/projects/{id}/library/{item}`). Failed probe without skipTest -> 422, nothing created. Remote: no probe (as today at Publish; check and use the existing behavior).

- [ ] Failing tests (registry proxy with httptest + `FOREMAN_MCP_REGISTRY_URL`; 502 when the registry is unavailable; local-mcp without values; install: published creation with a successful probe — use the test MCP server from the `internal/library` tests; name taken 409; failed probe 422 and nothing in the DB; skipTest -> empty tool_names; projectId -> installed and enabled).
- [ ] RED, implementation, GREEN; `go vet`.
- [ ] Commit: `web: MCP registry search, local servers and install with a probe`.

### Task 3: UI

**Files:** Create `internal/web/static/js/mcp-add.js`; Modify `internal/web/static/js/library.js` ("+ Add server" for mcp opens `#/library/mcp/add`; the manual form stays through an "Add manually" link), the router (`app.js`) for `#/library/mcp/add`, `library-cards.js` ("Add MCP server" link in Instructions > Library with `?project=<id>`), `app.css`.

- The page: search (300 ms debounce, min 2 characters; with no text: the first results), results with title, one-line description, type/runtime, version, Install (disabled with `reason` in `title` + small text); "Load more" with `nextCursor`; 502 error -> message + Retry; the "From your Claude" section (source, command/URL, Install); "In library" instead of Install.
- The Install window: Name (suggested, editable, validated `[a-z0-9-]`), the exact command / URL (monospace), the variables (name, description, required/secret), the "Enable in <project>" checkbox when the page received `?project=`, an Install button with the confirmation "Run this command to test it?"; 422 -> the error + "Install without test" (confirmation) -> resend with `skipTest`; 201 -> go to the item's page.
- [ ] `node --check`; visual verification on an empty HOME + fake claude + local test registry (a small Go/Node server in /private/tmp/claude-501 that serves testdata through `FOREMAN_MCP_REGISTRY_URL`), 1440 and 390: search with results, Install disabled with a reason, the window, registry error + Retry, "From your Claude" (on an empty HOME: a test `.claude.json` with a server and a secret variable — the value must not appear).
- [ ] Commit: `ui: Add MCP server with registry search and install`.

### Task 4: CLAUDE.md + final verification

- [ ] vet, build -race, test, cross-compile.
- [ ] CLAUDE.md: a paragraph "Done (MCP install from the registry, spec in docs/superpowers/specs/2026-10-09-foreman-mcp-install-design.md): ..."; spec: `Status: implemented (2026-10-09).`
- [ ] Commit: `docs: MCP install from the registry done`.
