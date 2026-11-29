# Add skill from Claude and from skills.sh / Anthropic: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Library -> Skills -> "+ Add skill" searches skills.sh (Anthropic "Official" first) and shows the skills from Claude (Claude Code, claude.ai, plugins); Install in two steps (preparation with the file list, then a published creation); version pinned on the source, "Update available" and Update with differences.

**Architecture:** A limit of 200 files / 10 MB for `kind = skill` in `internal/library`; the `library_sources` table (migration 031) + store. A new package `internal/skillsrc`: skills.sh / GitHub clients (commit, tar.gz archive read as a stream, finding the folder), local sources, fingerprint. `internal/web`: search, local, prepare (working folder with a token, 30 min), install, source + update endpoints. UI: `static/js/skill-add.js` + Update on the item page. The daily check of the sources in a goroutine in `cmd/hobstack`.

**Tech Stack:** Go (net/http, archive/tar, compress/gzip, crypto/sha256, os.OpenRoot), JS vanilla.

**Spec:** `docs/superpowers/specs/2026-10-10-hobstack-skill-install-design.md`

## Global Constraints

- UI, messages, errors in English; code comments in Romanian; all UI text through `el()`.
- `go vet ./...`, `go build -race ./...`, `go test ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`; JS with `node --check` on an `.mjs` copy.
- No new dependencies. Towards skills.sh and GitHub: only GET, no credentials, 30 s timeout, `User-Agent: HobStack`, from the server (never from the browser).
- Base URLs configurable only for tests: `HOBSTACK_SKILLS_URL` (default https://skills.sh), `HOBSTACK_GITHUB_API_URL` (https://api.github.com), `HOBSTACK_GITHUB_CODELOAD_URL` (https://codeload.github.com), `HOBSTACK_GITHUB_RAW_URL` (https://raw.githubusercontent.com); only http/https with a host, otherwise the default.
- The tests do NOT go out on the internet (httptest.Server, tar.gz archives built in the test) and do not touch ~/.hobstack or ~/.claude (test HOME).
- Files: only regular files, no symlinks and no `.git`, paths through `checkRel`; skill max 200 files / 10 MB; archive max 50 MB compressed; local through `os.OpenRoot` on the skill's folder.
- `owner/repo` and `skillId`: only `[A-Za-z0-9._-]` on each part, no `..`, non-empty.
- The migration: the number is checked at merge (the last one on main + 1; now 031).
- Visual verification only on an empty HOME with a fake `claude` (`/private/tmp/claude-501/fakebin`) and local test servers.

## Review Focus

1. **Hostile GitHub archive** (`../`, absolute path, symlink, hardlink, huge file, 201 files, gzip bomb over 50 MB): nothing written outside the working folder, a clear error. Test in Task 2.
2. **Skill without a clear folder in the repo** (no SKILL.md with the name, several candidates): message "Couldn't find the skill ...", deterministic choice. Test in Task 2.
3. **Local path forged by the browser** (`/etc`, `~/.ssh`, `..`): 400, nothing read. Test in Task 3.
4. **Expired preparation / reused token / two Installs on the same token**: 410 / a single item created. Test in Task 3.
5. **GitHub limit (403/429) at the daily check or at Install**: the check is postponed without an error in the UI; at Install a clear message "GitHub is rate limiting requests; try again in a few minutes." Test in Task 2 and Task 5.

---

### Task 1: Limits per kind + `library_sources`

**Files:** Modify `internal/library/library.go`, `internal/library/files.go` (the limits by kind), callers (`internal/web/api_library.go`, `internal/web/api_mcp_install.go`, `internal/team/library.go` if it uses CopyStaged/WriteStaged); Create `internal/store/migrations/031_library_sources.sql`, `internal/store/library_sources.go` + teste.

**Interfaces (Produces):**
```go
// library
func Limits(kind string) (files int, bytes int64)  // skill: 200, 10<<20; otherwise 20, 1<<20
// WriteStaged and CopyStaged receive kind as the first argument:
func (l *Lib) WriteStaged(kind string, files []TextFile) (staging string, nfiles, lines int, err error)
func (l *Lib) CopyStaged(kind, srcDir string, files []string) (staging string, nfiles, lines int, err error)

// store
type LibrarySource struct {
    ItemID int64; Kind, Repo, Path, Ref, Label, Latest string; CheckedAt *time.Time
}
const (SourceGitHub = "github"; SourceClaudeCode = "claude-code"; SourceClaudeAI = "claude-ai"; SourcePlugin = "plugin")
func (s *Store) SetLibrarySource(src LibrarySource) error                 // upsert on item_id
func (s *Store) GetLibrarySource(itemID int64) (LibrarySource, error)     // ErrNotFound
func (s *Store) ListLibrarySources() ([]LibrarySource, error)
func (s *Store) MarkSourceChecked(itemID int64, latest string, at time.Time) error
func (s *Store) FindLibrarySource(kind, repo, path string) (LibrarySource, error) // for inLibrary; ErrNotFound
```
The migration (schema from spec §5; `checked_at TEXT` NULL; FK with ON DELETE CASCADE on `library_items(id)`).

- [ ] Failing tests: a skill with 150 files (and 5 MB) through WriteStaged accepted; a tool with 21 files rejected; a skill with 201 rejected; 11 MB rejected; store: set/get/upsert/list/mark/find, cascade on deleting the item.
- [ ] RED, implementation, GREEN; `go vet`; the existing tests in library/web/team pass after the signature change.
- [ ] Commit: `library: limits per kind (skill 200 files / 10 MB) and library_sources`.

### Task 2: `internal/skillsrc`

**Files:** Create `internal/skillsrc/remote.go` (skills.sh + GitHub), `internal/skillsrc/archive.go` (extraction + finding the folder), `internal/skillsrc/local.go` (local sources), `internal/skillsrc/fingerprint.go`, tests for each.

**Interfaces (Produces):**
```go
var ErrUnavailable = errors.New("skills source unavailable")   // network, status != 200, invalid JSON
var ErrRateLimited = errors.New("github rate limited")         // 403 with X-RateLimit-Remaining: 0, or 429
var ErrNotFound    = errors.New("skill not found")             // the folder does not exist in the repo
type Remote struct { SkillsURL, APIURL, CodeloadURL, RawURL string; HTTP *http.Client }
func NewRemote() *Remote                                        // from the HOBSTACK_* variables (Global Constraints)
type Hit struct { ID, Name, Source, SkillID string; Installs int; Official bool }
func (r *Remote) Search(ctx context.Context, q string) ([]Hit, error)          // q < 2 characters -> nil, nil without a request; Official first; cache 10 min
type Official struct { Name, Description, Path string }
func (r *Remote) Official(ctx context.Context) ([]Official, error)             // anthropics/skills/skills, descriptions from SKILL.md (raw); cache 1 h
func (r *Remote) HeadCommit(ctx context.Context, repo string) (string, error)  // commits/HEAD -> sha
func (r *Remote) PathCommit(ctx context.Context, repo, path string) (string, error) // commits?path=&per_page=1
func (r *Remote) Fetch(ctx context.Context, repo, sha, skillID, destDir string) (path string, err error)
    // downloads tar.gz/<sha>, finds the skill's folder (spec §3), writes ONLY its files into destDir; returns the folder's path in the repo
func ValidRepo(repo string) bool; func ValidSkillID(id string) bool

type LocalSkill struct { Source, Kind, Label, Name, Description, Path string } // Kind: claude-code | claude-ai | plugin
func LocalSkills(home string) []LocalSkill    // ~/.claude/skills/* (without "synced"), synced/<account>/* + manifest, plugins from installed_plugins.json
func CopyLocal(src, destDir string) error     // OpenRoot on src; only regular files; limits
func Fingerprint(dir string) (string, error)  // sha256 over (relative path + "\x00" + content), sorted paths
type FileInfo struct { Path string; Size int64; Script bool }
func ListFiles(dir string) ([]FileInfo, error)
func Frontmatter(skillMD []byte) (name, description string)
```
Rules: script extensions `.py .sh .js .mjs .ts .rb .pl .ps1 .bat .cmd` or the executable bit; archive: the first level is `<repo>-<sha>/` and it is stripped; symlink, hardlink, device, `.git/` are ignored; a path with `..` or absolute -> error for the whole archive; 200 files / 10 MB for the chosen folder (not for the whole repo); reading the archive stops at 50 MB compressed (`io.LimitReader` + a clear error). Finding the folder: `skills/<id>` > a folder named `<id>` > frontmatter `name: <id>`; on a tie the shortest path, then alphabetical.

- [ ] Failing tests (httptest for skills.sh / api / codeload / raw; archives built with archive/tar + gzip in the test):
  - Search: Official first, a 1-character q without a request, 500 -> ErrUnavailable, cache (the second identical request without network);
  - Official: the list + descriptions; HeadCommit / PathCommit; 403 with `X-RateLimit-Remaining: 0` and 429 -> ErrRateLimited;
  - Fetch: the three finding rules, none -> ErrNotFound, two equal candidates -> the shortest; `../evil`, absolute path, symlink, hardlink ignored/rejected as written above; 201 files; 11 MB; archive over 50 MB;
  - LocalSkills: a test HOME with the three sources, a folder without SKILL.md ignored, a symlink as a skill folder ignored, missing manifest -> the description from the frontmatter, invalid `installed_plugins.json` ignored;
  - CopyLocal (symlink in the folder ignored), Fingerprint stable and changed when a file changes, Frontmatter with and without quotes, ListFiles with Script.
- [ ] RED, implementation, GREEN; `go vet`.
- [ ] Commit: `skillsrc: skills.sh, GitHub, the skills from Claude and the fingerprint`.

### Task 3: Web

**Files:** Create `internal/web/api_skill_install.go` + `internal/web/skill_install_test.go`; Modify `internal/web/server.go` (routes, `skills *skillsrc.Remote`, `home func() (string, error)` already existing, the preparations in memory).

**Interfaces:** (spec §6)
- `GET /api/library/skills/search?q=` -> `{skills: [Hit + inLibrary]}`; empty q -> `{official: [Official + inLibrary]}`; ErrUnavailable -> 502 `"Skills search is not reachable right now. Try again in a minute."`.
- `GET /api/library/skills/local` -> `{skills: [LocalSkill + inLibrary]}`.
- `POST /api/library/skills/prepare` `{kind: "github", repo, skillId}` | `{kind: "local", path}` -> `{token, name, description, files: [FileInfo], source: {kind, repo, path, ref, label}}`. Local: `path` accepted only if it is in `LocalSkills(home)` (otherwise 400). GitHub: `HeadCommit` + `Fetch` into a working folder (`lib.NewStaging()`), `ref = sha`, `label = repo`; local: `CopyLocal`, `ref = Fingerprint`. ErrRateLimited -> 503 `"GitHub is rate limiting requests; try again in a few minutes."`; ErrNotFound -> 404 `"Couldn't find the skill <id> in <repo>."`; without SKILL.md -> 422.
- The preparations: an in-memory map token (random 32 hex) -> {dir, source, created}; expires after 30 min (the folder deleted); `DELETE /api/library/skills/prepare/{token}` when the window is closed.
- `GET /api/library/skills/prepare/{token}/file?path=` -> content (MaxViewBytes, through OpenRoot).
- `POST /api/library/skills/install` `{token, name, projectId?}` -> 201 item; validation `library.ValidateInput` (kind skill, files from the folder); 409 name taken; 410 unknown/expired token; the token is consumed only once (under lock); creation as in `createLibraryItem` (declined -> `CopyStaged("skill", dir, files)` -> AdoptStaged -> PublishSkipTest), then `SetLibrarySource`; `projectId` -> installed + enabled (as with MCP install). On an error after creation: the item and the folders are deleted.
- `POST /api/library/items/{id}/source/check` -> `{source, updateAvailable}` (github: PathCommit; local: Fingerprint; ErrRateLimited -> a 200 response without change).
- `POST /api/library/items/{id}/source/prepare` -> like prepare (from the saved source, new ref) + `diff: [{path, change: "added"|"removed"|"modified", before, after}]` (text, max MaxViewBytes per file; binary -> without before/after).
- `POST /api/library/items/{id}/source/update` `{token}` -> a new version: `CopyStaged` -> AdoptStaged on the item -> PublishSkipTest(note "Updated from <label>"), `ref = latest`.
- The item's GET (`itemView`) gets `source` (or null) and `updateAvailable`.

- [ ] Failing tests (test servers + test HOME): search with inLibrary (by name and by source); 502; local; prepare github -> files + Script; prepare local with a path from the list OK, with `/etc`, `../`, `~/.ssh` -> 400; 503 at the limit; 404 missing skill; file preview; install 201 with version 1 + source; 409; 410 after expiry (injectable clock) and on the second Install on the same token; two concurrent Installs on the same token -> a single item; projectId -> installed and enabled; check -> updateAvailable after a new commit; source/prepare + update -> new version, changed ref, correct diff.
- [ ] RED, implementation, GREEN; `go vet`, `go build -race ./...`.
- [ ] Commit: `web: Add skill from skills.sh, Anthropic and Claude, with source and Update`.

### Task 4: UI

**Files:** Create `internal/web/static/js/skill-add.js`; Modify `internal/web/static/js/library.js` ("+ Add skill" for skills -> `#/library/skill/add`, the manual form through "Add manually"), `app.js` (the route `#/library/skill/add[?project=]`), `library-cards.js` ("Add skill" link in Instructions > Library with `?project=`), the item page (Update available + a window with diff, reuses `diffBlock` from changes.js and the preview with `highlight.js`), `app.css`.

- The page (spec §2): search (300 ms debounce, AbortController as in mcp-add), results with Official / source with a GitHub link / "208k installs" / Install or "In library"; without text: the Official list with description; the "From your Claude" section with the source; 502 error + Retry.
- The install window (spec §3): name (validated `/^[a-z][a-z0-9-]{1,39}$/`), description, the file list with size and a "script" label, click = preview, source, "Enable in <project>", Install (confirmation for scripts: `This skill has N scripts that agents can run. Install it?`); 409/410/503 with the server's message; on close `DELETE` on the token; 201 -> the item page.
- The item page: if `source`: the line "From anthropics/skills @ 1ed29a0" / "From claude.ai" / "From Plugin: superpowers"; `updateAvailable` -> "Update available" + an Update button -> a window with diff and "Update to <short ref>"; on opening `source/check` if `checkedAt` is older than 1 h. A dot on the card in the Library list when `updateAvailable`.
- [ ] `node --check` on `.mjs` copies; visual verification (empty HOME + fake claude + test servers for skills.sh/GitHub + a test ~/.claude with the three sources) at 1440 and 390: search, Official, From your Claude, the window with scripts, Update available + diff; no horizontal overflow.
- [ ] Commit: `ui: Add skill with search, Official, From your Claude and Update`.

### Task 5: The daily check + CLAUDE.md

**Files:** Modify `cmd/hobstack/main.go` (a goroutine: at startup and every hour, for the sources with `checked_at` older than 24 h: check as in Task 3; ErrRateLimited -> stops until the next hour), possibly a common helper in `internal/web` or `internal/skillsrc` (`CheckSources(ctx, st, remote, home, now)`) with a test; `CLAUDE.md`; spec `Status: implemented (2026-10-10).`

- [ ] Failing test: CheckSources marks `latest` for a github source with a new commit and for a changed local one, skips the ones checked in the last 24 h, stops at ErrRateLimited without marking the rest.
- [ ] vet, build -race, test, cross-compile.
- [ ] CLAUDE.md: paragraph "Done (Add skill from Claude and skills.sh, spec in docs/superpowers/specs/2026-10-10-hobstack-skill-install-design.md): ..." before "Next".
- [ ] Commit: `skills: daily check of the sources; docs`.
