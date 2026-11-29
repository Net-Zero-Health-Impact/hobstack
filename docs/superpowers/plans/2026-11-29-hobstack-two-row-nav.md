# Two-row navigation with a shared search / ask field: Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the three header rows on a project (main bar, project tabs, board team row) with two rows: project tabs + team on row 1, sections + a shared search/ask field + actions on row 2, on every page.

**Architecture:** Pure logic (task matching, project ranking, dropdown rows, what Enter does) in `static/js/omnibox-logic.js`, tested with `node --test`. The DOM field in `static/js/omnibox.js` (one per top bar, context set by the project page). `ui.topbar` builds both rows for every page; the project page calls `ui.projectTopbar`. No server changes.

**Tech Stack:** vanilla JS modules (embedded with `embed`), CSS in `static/app.css`, Node 22 `node --test` for the pure module, headless Chrome for screenshots.

**Spec:** `docs/superpowers/specs/2026-11-29-hobstack-two-row-nav-design.md`

## Global Constraints

- Everything in the project in English (UI text, comments, commit messages).
- JS checked as a module: copy each changed file to `.mjs` and run `node --check` (on `.js` it does not catch syntax errors).
- `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack` pass (the static files are embedded).
- Test files stay outside `internal/web/static` (everything there is embedded and served): `scripts/jstest/`.
- UI changes verified with headless Chrome / CDP screenshots before saying they work; the dev instance runs with its own HOME on a free port (not 7777, not 7791).
- No restart of the real HobStack (7777) while `pgrep -f "claude -p"` finds agents.
- Limits: tasks in the dropdown max 6, projects max 5; the empty field lists the recent projects (max 8).
- Placeholder on a project: `Search, or tell <root> what the team should do`; elsewhere `Search projects`. Send row: `Send to <root>: <text>`. No-match row without a root: `No matches`.

## Review Focus

- Text that matches nothing while a root exists, but the project has no tasks loaded yet (state.project null) -> the send row still appears; Enter sends exactly once (no double POST on fast Enter). Test: `enterAction` on the send row + a `sending` guard in omnibox.js.
- Cmd/Ctrl+K while the code explorer or the task modal is open -> focus goes to the field and the dropdown shows above the modal (z-index), Esc closes only the dropdown.
- A project with several roots -> the send target is `firstRootId()` (the same root as the old "Chat with" button); a project with no agents -> no send row.
- Project tabs turned off in Settings -> row 1 still shows the current project's tab; on Projects / Library pages row 1 has no tabs and nothing breaks (`--topbar-h` stays right; the fixed chat drawer starts under row 2).
- Narrow windows (< 1100 px) -> row 2 scrolls horizontally instead of wrapping into a third row; the field shrinks to min 200 px.

---

### Task 1: Pure omnibox logic

**Files:**
- Create: `internal/web/static/js/omnibox-logic.js`
- Create: `scripts/jstest/omnibox.test.mjs`
- Modify: `internal/web/static/js/project-switcher.js` (move `rankProjects` out, re-export it)
- Modify: `internal/web/static/js/workspace.js:53-54,891-893` (use `fold` / `taskMatcher` from the new module)

**Interfaces:**
- Produces (all pure, no DOM, no imports of ui.js / api.js):
  - `fold(s: string): string` — lowercase, no diacritics (moved from workspace.js).
  - `taskMatcher(q: string): (t: {title, number}) => boolean` — the board's rule: empty q matches all; folded title contains q; or q is `T-215` / `t215` / `215` and equals the number.
  - `rankProjects(projects, q, recent, currentId)` — moved unchanged from project-switcher.js.
  - `omniRows({ q, tasks, projects, recent, currentId, root }): Row[]` where `root` is `{id, name}` or null and `Row` is one of
    `{kind:"task", task}`, `{kind:"project", project}`, `{kind:"send", text, root}`, `{kind:"none"}`.
    - q blank -> the first 8 of `rankProjects(projects, "", recent, currentId)` as project rows (no tasks, no send).
    - q not blank -> task rows: `tasks` without `archived`, matching `taskMatcher(q)`, the not-done ones first (in their given order), then done by `updatedAt` desc, max 6; then project rows: `rankProjects(projects, q, recent, currentId)` max 5.
    - no task and no project row -> `[{kind:"send", text: q.trim(), root}]` when root, else `[{kind:"none"}]`.
  - `enterAction(rows, active, { newTab }): {type:"task", id} | {type:"project", id, newTab} | {type:"send", text, agentId} | null` — `null` for the `none` row or an empty list; `active` out of range -> row 0.

- [ ] **Step 1: Write the failing tests** in `scripts/jstest/omnibox.test.mjs` (import from `../../internal/web/static/js/omnibox-logic.js`, `node:test`, `node:assert/strict`):
  - `fold("Șterge Ăla")` === `"sterge ala"`.
  - `taskMatcher("t-215")({title:"x", number:215})` true; `taskMatcher("sterge")({title:"Șterge cache", number:1})` true; `taskMatcher("zzz")({title:"a", number:1})` false.
  - `omniRows` with q `""` and 10 projects, recent `[3,1]`, currentId 1 -> 8 project rows, first id 3, current (1) not before the others.
  - q `"login"`, tasks: 8 matching (2 done with updatedAt `2026-11-01` and `2026-11-20`, 1 archived, 5 queued) -> 6 task rows, the 5 queued first, then the done of 2026-11-20; the archived never appears.
  - q `"refactor auth"`, nothing matches, root `{id:7, name:"Atlas"}` -> exactly `[{kind:"send", text:"refactor auth", root:{id:7,name:"Atlas"}}]`; same with root null -> `[{kind:"none"}]`.
  - `enterAction` on that send row -> `{type:"send", text:"refactor auth", agentId:7}`; on a project row with `{newTab:true}` -> `{type:"project", id, newTab:true}`; on `[{kind:"none"}]` -> null; active 99 -> the first row.

- [ ] **Step 2: Run and watch them fail**

Run: `node --test scripts/jstest/`
Expected: FAIL (module not found).

- [ ] **Step 3: Implement `omnibox-logic.js`**; move `rankProjects` there and have project-switcher.js `export { rankProjects } from "./omnibox-logic.js"`; workspace.js imports `fold`, `taskMatcher` and its board filter uses `taskMatcher(state.query.trim())` instead of the inline `q` / `num` / `matches`.

- [ ] **Step 4: Run the tests and the module checks**

Run: `node --test scripts/jstest/ && for f in omnibox-logic project-switcher workspace; do cp internal/web/static/js/$f.js /tmp/$f.mjs; node --check /tmp/$f.mjs; done`
Expected: `# pass 6` (or more), `# fail 0`, no syntax errors.

- [ ] **Step 5: Commit**

```bash
git add scripts/jstest/omnibox.test.mjs internal/web/static/js/omnibox-logic.js internal/web/static/js/project-switcher.js internal/web/static/js/workspace.js
git commit -m "Move task matching and project ranking into a pure omnibox module"
```

### Task 2: The field (omnibox.js) and Cmd/Ctrl+K

**Files:**
- Create: `internal/web/static/js/omnibox.js`
- Modify: `internal/web/static/js/app.js:12,165-177` (Cmd/Ctrl+K focuses the field; drop the overlay and `hobstack:switch`)
- Modify: `internal/web/static/js/project-switcher.js` (delete `toggleSwitcher` / `openSwitcher`; keep `readRecent`, `touchRecent`, the `rankProjects` re-export)
- Modify: `internal/web/static/app.css` (`.omni*` styles; delete `.ps-overlay`, `.ps-box`, `.ps-top`, `.ps-list`, `.ps-row`, `.ps-foot`, `.ps-hint` and the rest of `.ps-*` once nothing uses them)

**Interfaces:**
- Consumes: `omniRows`, `enterAction` (Task 1); `cachedProjects`, `projectsStale`, `loadProjects` (project-cache.js); `readRecent` (project-switcher.js).
- Produces:
  - `omnibox(): HTMLElement` — a `<div class="omni">` with `<input class="omni-input" role="combobox">`, a `<kbd>` hint (⌘K / Ctrl K) and a `<ul class="omni-list" role="listbox">` dropdown (hidden when closed). Placed by ui.topbar in row 2.
  - `setOmniContext(ctx | null)` — the project page sets `{ projectId, tasks: () => Task[], root: () => ({id, name}) | null, onSend: async (agentId, text) => void, onTask: (id) => void }`; null elsewhere (set by app.js `route` before each view). The placeholder comes from the context (`root()` name) and is refreshed on focus.
  - `focusOmnibox()` — focuses the field of the top bar on screen (the last connected `.omni-input`) and opens the dropdown with the current text.
- Behavior: input -> rows; ArrowUp/Down cycle; Enter -> `enterAction` -> task: `ctx.onTask(id)` (the project page navigates to `#/p/<pid>/tasks/<id>`); project: same section as now (the switcher's `hrefFor` rule: tasks / team / files / stats kept) or `window.open` in a new browser tab when `newTab` and not `window.hobstackApp`; send: a `sending` flag (ignored while true), `await ctx.onSend(agentId, text)`, then clear the field and close; an error -> `toast(err.message)`, the text stays. Esc: open dropdown -> close it; closed -> blur. Keys stop propagation (the modals underneath do not get Esc / Enter). Click outside closes. The dropdown is `position: absolute` under the field with z-index above the modals and the code explorer.

- [ ] **Step 1: Write `omnibox.js`** with the interface above (row rendering: task = `T-<n>` + title + status pill; project = the switcher's row: avatar, name, category, "N need you"; send = "↵ Send to <root>: <text>"; none = "No matches"; group headings "Tasks" / "Projects").
- [ ] **Step 2: app.js:** `import { focusOmnibox, setOmniContext } from "./omnibox.js"`; Cmd/Ctrl+K (capture, before the modals) calls `focusOmnibox()`; `route()` calls `setOmniContext(null)` before rendering a page; delete the `hobstack:switch` listener and the `toggleSwitcher` import.
- [ ] **Step 3: project-switcher.js + CSS** as listed in Files.
- [ ] **Step 4: Check**

Run: `node --test scripts/jstest/ && for f in omnibox app project-switcher; do cp internal/web/static/js/$f.js /tmp/$f.mjs; node --check /tmp/$f.mjs; done && grep -rn "toggleSwitcher\|hobstack:switch\|ps-overlay" internal/web/static`
Expected: tests pass, no syntax errors, the grep finds nothing.

- [ ] **Step 5: Commit** — `git commit -m "Add the shared search / ask field and move Cmd/Ctrl+K to it"` (the four files).

### Task 3: Two-row top bar on every page

**Files:**
- Modify: `internal/web/static/js/ui.js:91-127` (`topbar`, new `projectTopbar`; delete `switchButton`)
- Modify: `internal/web/static/js/project-tabs.js` (`tabStrip` stays; with tabs off show the current project's tab only; tab title = name + status + category + need-you; the `+` button; drop the `has-ptabs` body class)
- Modify: `internal/web/static/app.css` (`.topbar` becomes two rows: `.topbar-row1`, `.topbar-row2`; `--topbar-h` one constant measured from the screenshot, ~112px; delete `body.has-ptabs` and the `.ptabs` order / negative margins; `.sections` segmented group like the mockup; row 2 `overflow-x: auto` under 1100 px, the field `min-width: 200px`, `flex: 1 1 520px`, `max-width: 860px`)

**Interfaces:**
- Consumes: `omnibox()` (Task 2), `tabStrip()`.
- Produces:
  - `topbar(crumbs, ...right)` — same signature as today (all callers unchanged). Row 1: logo (`#/`), `tabStrip()`, the `+` button (`focusOmnibox()`), `topbarExtra()`. Row 2: the main nav (string crumbs) or the breadcrumbs (array), `omnibox()`, `right`.
  - `projectTopbar({ sections, team, teamActions, right }): HTMLElement` — Row 1: logo, `tabStrip()`, `+`, then `team` and `teamActions` pushed right, then `topbarExtra()`. Row 2: `sections`, `omnibox()`, `right`.

- [ ] **Step 1: Implement** the two functions and the CSS.
- [ ] **Step 2: Check**

Run: `cp internal/web/static/js/ui.js /tmp/ui.mjs && node --check /tmp/ui.mjs && cp internal/web/static/js/project-tabs.js /tmp/pt.mjs && node --check /tmp/pt.mjs && grep -rn "has-ptabs\|switchButton" internal/web/static`
Expected: no syntax errors, grep finds nothing.

- [ ] **Step 3: Commit** — `git commit -m "Build the top bar as two rows: project tabs, then navigation and the shared field"`.

### Task 4: The project page on the new bar

**Files:**
- Modify: `internal/web/static/js/workspace.js` (`renderHeader` ~:740-780, `renderTabs` :597-603, `renderTeamFaces` :781-818, the board toolbar that holds `teamBox`)

**Interfaces:**
- Consumes: `projectTopbar` (Task 3), `setOmniContext` (Task 2), `taskMatcher` (Task 1).
- Produces: nothing new for other files.

- [ ] **Step 1: `renderHeader`** calls `projectTopbar({ sections: tabsNav, team: teamBox, teamActions: Start/Stop team button, right: [openMenu, Instructions, + Task] })`. The Code button goes into `tabsNav` as the first segment (a button, `toggleExplorer()`). Removed: breadcrumbs, status chips (`topbar-status`, `needsChip`), "Chat with <root>". The project tab's title (project-tabs.js) carries the status info.
- [ ] **Step 2: Team on row 1:** `renderTeamFaces` keeps its rules (TEAM_SHOWN 5, "+N" list); the root's face becomes a chip `avatar + "idle" | "working" | "paused"` (paused when `p.paused`); `teamBox` leaves the board toolbar.
- [ ] **Step 3: Context:** at view start and after each reload, `setOmniContext({ projectId, tasks: () => state.project?.tasks || [], root: () => (r = agent firstRootId()) ? {id, name} : null, onSend: async (id, text) => { await api(`/api/agents/${id}/messages`, {method:"POST", body:{text}}); openAgent(id, "chat") }, onTask: (id) => { location.hash = `#/p/${projectId}/tasks/${id}` } })`; the view's destroy sets it to null. `openAgent` must not toggle the drawer closed if it is already on that chat: call `setDrawer(true); select(id, "chat")` directly.
- [ ] **Step 4: Check and screenshot**

Run: `node --test scripts/jstest/ && cp internal/web/static/js/workspace.js /tmp/ws.mjs && node --check /tmp/ws.mjs && go vet ./... && go build -race ./... && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/hobstack && GOOS=windows go build -o /dev/null ./cmd/hobstack`
Expected: all pass.
Then build to a scratch binary, start it with a scratch HOME on a free port, create a project with 2 agents and a few tasks through the API, and take CDP screenshots (1600x900 and 1000x900) of: the board, the field with "lo" typed (tasks + projects), the field with text that matches nothing (send row), Projects, Library, Settings, a sub-page (New agent). Compare against the mockup: two rows, field centered, team + Start/Stop on row 1. Fix what the screenshots show before committing.
- [ ] **Step 5: Commit** — `git commit -m "Put the project's sections, team and the shared field on the two-row bar"`.

### Task 5: Docs

**Files:**
- Modify: `CLAUDE.md` (a "Done (two-row navigation…)" paragraph before "Done (promo demo kit"; update the project switcher and project tabs paragraphs where they say Cmd/Ctrl+K opens the overlay or the tabs are "a row under the top bar")

- [ ] **Step 1: Write the paragraph** (spec path, the field's rules, the logic module and `node --test scripts/jstest/`).
- [ ] **Step 2: Commit** — `git commit -m "Document the two-row navigation"`.
