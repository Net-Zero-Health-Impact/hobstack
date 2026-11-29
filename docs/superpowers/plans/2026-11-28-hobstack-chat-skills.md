# Skills from chat with "/" — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In the chat with an agent, `/` at the start of the message opens the list of the project's skills; a message that starts with `/<skill>` makes the run load that skill.

**Architecture:** `library.Build` also returns the skills put in the project's plugin (`Build.Skills`). When the run starts (`team.startRunOpts`), the `- User: /<name>` lines of the turn are matched against `Build.Skills` and an explicit load line is added (like "Always load"). UI: `GET /api/projects/{id}/skills` (from the same `Build`) and a common picker in mentions.js, used by `@` and by `/`.

**Tech Stack:** Go (stdlib, regexp), vanilla JS (ES modules), SQLite through the existing store.

**Spec:** docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md

## Global Constraints

- The line in the turn, exactly: `The user asked for these skills in their message: <lista>. Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message.` — `<lista>` = `hobstack-library:<nume>` separated by `, `, in the order of first appearance, without duplicates.
- Recognized only at the start of a user message: a turn line that starts with `- User: /` (the format from `prompt.bullets` over `team.texts`: `"- " + "User: " + text`); the name = the text up to the first space / end of line; `hobstack-library:<nume>` is also accepted. Exact (case-sensitive) match with the names in the plugin.
- A `/x` that is not a skill in the plugin adds nothing. The user's message is saved and displayed unchanged.
- UI texts: "No skills in this project", "No matching skill", aria-label "Project skills".
- The list opens only when `/` is the first character of the text and the cursor is still in the first word.
- Code: comments in Romanian; everything the user sees and the prompts in English.
- Must pass: `go vet ./...`, `go test ./...`, `go build -race ./cmd/hobstack`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`, `node --check` on every changed JS copied as .mjs.

## Review Focus

1. A chat message passed through the lead ("User -> Atlas: /x ...") must not trigger the skill at the lead — only the `- User: /` lines (tested in Task 1).
2. A Build from cache (unchanged hash) must still return `Skills` (tested in Task 1).
3. A skill turned off in the project (row enabled 0, default off) appears neither in the list nor in the turn line (tested in Task 1).
4. Enter with the list open picks the skill, it does not send the message; `@` keeps working identically after the refactor (checked in Task 2 with a screenshot and a manual test in the page).
5. `/` in the middle of the text (e.g. a path `src/x`) does not open the list (`slashAt` tested in Task 2).

---

### Task 1: Backend — the skills from Build, the turn line, the endpoint

**Files:**
- Modify: `internal/library/library.go` (Build struct, the loop in Build, a new function next to `AlwaysLoadLine`)
- Create: `internal/team/skill_requests.go`, `internal/team/skill_requests_test.go`
- Modify: `internal/team/run.go` (after the `libBuild.TurnLines` block, ~line 117)
- Modify: `internal/web/api_library.go` (new handler), `internal/web/server.go` (the route)
- Test: `internal/library/always_test.go` (or a new file `skills_test.go` in the same package), `internal/web/` new test `chat_skills_test.go`

**Interfaces:**
- Produces:
  - `type SkillInfo struct { Name, Description string }` in library; `Build.Skills []SkillInfo` — the skills put in the plugin (the same `case store.KindSkill` that does `pluginItems++`), sorted by Name; filled in on a cache hit too.
  - `func RequestedLine(skills []string) string` in library (skills = full names `hobstack-library:x`) — the exact text from Global Constraints.
  - `func requestedSkills(turn string, skills []library.SkillInfo) []string` in team — returns the full names, in the order of first appearance, without duplicates.
  - `GET /api/projects/{id}/skills` -> `200 [{"name":"x","description":"..."}]` (empty list `[]`, not null); 503 through `libraryOK` without Library; 404 on a nonexistent project; the Build error -> `fail`.

- [ ] **Step 1: Failing tests**

`internal/team/skill_requests_test.go`, `TestRequestedSkills`, table (the turns as in `NotifyTurn` / `TaskTurn`):
- `"Notifications:\n- User: /review check this"` with skills `[review]` -> `["hobstack-library:review"]`
- `"Notifications:\n- User: /hobstack-library:review"` -> `["hobstack-library:review"]`
- `"Notifications:\n- User: /review a\n- User: /deploy\n- User: /review"` with `[deploy, review]` -> `["hobstack-library:review","hobstack-library:deploy"]`
- `"Notifications:\n- User -> Atlas: /review x"` -> `nil` (note sent to the lead)
- `"Notifications:\n- User: /unknown x"` -> `nil`; `"- User: please /review"` -> `nil`; `"- User: /Review"` with `[review]` -> `nil`
- a test that builds the turn with `prompt.NotifyTurn(prompt.TurnContext{}, t.texts(...)-equivalent: []string{"User: /review x"}, "")` and checks the match, so the format stays tied to `bullets`.

Library: `TestBuildSkills` — a project with two skills turned on and one turned off (row enabled 0): `Build.Skills` has the two, sorted, with the description; the second `Build` (cache hit) returns the same `Skills`. `TestRequestedLine`: `RequestedLine([]string{"hobstack-library:a","hobstack-library:b"})` == the exact text.

Web: `TestProjectSkills` — GET on a project with one skill turned on returns `[{"name":..., "description":...}]`; a project without skills -> `[]`.

- [ ] **Step 2:** `go test ./internal/team/ ./internal/library/ ./internal/web/ -run 'RequestedSkills|BuildSkills|RequestedLine|ProjectSkills'` — FAIL (undefined).

- [ ] **Step 3: Implementation**
- library: `SkillInfo`, `Build.Skills` (append in `case store.KindSkill`, after the check of the version's folder; sort by Name at the end), `RequestedLine`.
- team: `requestedSkills` with the multiline regex `(?m)^- User: /(\S+)`; in `run.go`, after the Library lines: `if names := requestedSkills(turn, libBuild.Skills); len(names) > 0 { turn += "\n\n" + library.RequestedLine(names) }`. The match is done on the turn from before the blocks added by HobStack (compute it on `o.Turn` / the turn from the start of the function, not after FilesBlock / the memory were glued on).
- web: `projectSkills` (`libraryOK`, `pathID`, `GetProject`, `s.lib.Build(pid)`, `writeJSON` with `[]` when empty), the route `GET /api/projects/{id}/skills` next to the other `/api/projects/{id}/library`.

- [ ] **Step 4:** the tests from Step 2 PASS; then `go vet ./... && go test ./...`.

- [ ] **Step 5: Commit** `feat: chat "/" skill requests (backend)`

---

### Task 2: UI — common picker, the `/` list in chat, documentation

**Files:**
- Modify: `internal/web/static/js/mentions.js` (common picker + `slashAt` + `attachSkills`)
- Modify: `internal/web/static/js/workspace.js` (~line 268, next to `attachMentions`)
- Modify: `internal/web/static/app.css` (only if the skill's description needs a style; reuse `.mention-*`)
- Modify: `CLAUDE.md` (paragraph "Done (chat skills ...)" before "Next"), the spec (Status: implemented)

**Interfaces:**
- Consumes: `GET /api/projects/{id}/skills` from Task 1.
- Produces (mentions.js):
  - `export function slashAt(text, caret)` -> `{ start: 0, query }` when `text` starts with `/` and `caret` is in the first word (`/^\/(\S*)$/` on `text.slice(0, caret)`), otherwise `null`.
  - `attachPicker(input, anchor, { find, search, insert, row, empty, label, idPrefix })` — the common logic (list, arrows, Enter/Tab with `stopImmediatePropagation`, Esc, 120 ms debounce, `seq`, blur). `attachMentions(input, anchor, search)` keeps the same signature and the same behavior, built on the picker.
  - `export function attachSkills(input, anchor, load)` — `load()` -> Promise<[{name, description}]>; local filtering (case-insensitive: starts with, then contains); insert `"/" + name + " "` in place of the token; row: the name + the description (`.mention-name` / `.mention-dir`); empty: "No skills in this project" without a query, "No matching skill" with a query. The rows' IDs distinct from those of `@` (two lists in the same composer).

- [ ] **Step 1: Test** for `slashAt` with node (a temporary file in the scratchpad that imports mentions.js copied as .mjs, or a test in the style of the existing ones if the project has JS tests — check first): `slashAt("/", 1)` -> `{start:0, query:""}`; `slashAt("/rev", 4)` -> query `"rev"`; `slashAt("/rev x", 6)` -> `null`; `slashAt("see src/x", 9)` -> `null`; `slashAt(" /a", 3)` -> `null`.

- [ ] **Step 2: Implementation** common picker + `attachSkills`; in workspace.js: `attachSkills(input, composerEl, () => cached())`, where the list is requested on opening and kept for 30 s (reloaded on the SSE event `library`, if there is one on the project; otherwise only the TTL).

- [ ] **Step 3: Verification**
- `node --check` on mentions.js and workspace.js copied as .mjs.
- In the app (local build on another port or a dev instance, NO restart of the user's instance while `claude -p` runs): a project with at least one skill turned on; `/` in chat shows the list; Enter picks and writes `/nume `; Enter again sends; `@` works as before; `src/x` in the middle of the text opens nothing. A screenshot with headless Chrome (CDP) of the open list.
- `go vet ./... && go test ./...`.

- [ ] **Step 4: Documentation** — a paragraph in CLAUDE.md: "Done (chat skills, spec in docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md): ..." (endpoint, Build.Skills, the turn line, common picker). Spec: "Status: implemented".

- [ ] **Step 5: Commit** `feat: "/" skill picker in agent chat`
