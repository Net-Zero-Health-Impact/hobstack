# Onboarding (intro + page tips) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A skippable 5-step intro on first start and a one-time tip card on each main page.

**Architecture:** Pure logic (page key from the hash, the seen list) in `onboarding-logic.js`, tested with node.
`onboarding.js` holds the texts, draws the intro modal and the tip card. app.js places the card after every route
(also on the in-project `update` path), into `.ws-main` on a project or `.page` elsewhere.

**Tech Stack:** vanilla JS ES modules, CSS in static/app.css, `node --test scripts/jstest/*.test.mjs`.

**Spec:** docs/superpowers/specs/2026-11-30-hobstack-onboarding-design.md

## Global Constraints
- localStorage keys exactly "hobstack-intro-done" ("1") and "hobstack-tips-seen" (JSON array of page keys).
- Page keys: projects, new, setup, project-edit, new-agent, tasks, team, files, memory, map, brainstorm, stats,
  library, library-item, settings; null for everything else (add MCP / add skill).
- All text in English. JS checked with `node --check` on a .mjs copy; `go vet ./...`, `go build ./...`.
- Intro never over the Claude setup overlay (.cs-overlay) or the update modal (.upd-overlay); only on #/.
- No tip while the intro is open; the projects tip after the intro closes.

## Review Focus
- A broken / non-array "hobstack-tips-seen" value: treated as empty, no exception.
- localStorage unavailable (throws): no intro, no tips, nothing breaks.
- Switching project sections (update path, no redraw): the old card goes, the new section's card comes.
- Fixed-height tabs (team, brainstorm, map): the card sits inside .ws-main, the page does not overflow badly.
- The route changes while a view is still loading: the card goes into the current route's box only.

---

### Task 1: onboarding-logic.js

**Files:** Create `internal/web/static/js/onboarding-logic.js`, test `scripts/jstest/onboarding.test.mjs`

**Interfaces — Produces:**
- `pageKey(hash: string): string|null`
- `parseSeen(raw: string|null): string[]` (bad JSON / not an array / non-strings dropped -> [])
- `withSeen(list: string[], key: string): string[]` (no duplicates)

- [ ] Tests: `pageKey("#/")`, `pageKey("")` -> "projects"; "#/new" -> "new"; "#/setup", "#/setup/abc1",
  "#/setup/folder/1/2" -> "setup"; "#/p/3/edit", "#/p/3/edit?tab=team" -> "project-edit"; "#/p/3/agents/new" -> "new-agent";
  "#/p/3" and "#/p/3/tasks/12" -> "tasks"; "#/p/3/team/7" -> "team"; "#/p/3/memory/5" -> "memory"; "#/p/3/map/x" -> "map";
  files/brainstorm/stats likewise; "#/library/tools|skills|mcp" -> "library"; "#/library/item/4" -> "library-item";
  "#/settings" -> "settings"; "#/library/mcp/add", "#/library/skill/add?project=1", "#/p/3/bogus" -> section rule:
  unknown project section -> "tasks" (matches parseWorkspaceRoute); add pages -> null.
  `parseSeen("x")`, `parseSeen("{}")`, `parseSeen(null)` -> []; `parseSeen('["a",1]')` -> ["a"].
  `withSeen(["a"], "a")` -> ["a"]; `withSeen(["a"], "b")` -> ["a","b"].
- [ ] Run `node --test scripts/jstest/*.test.mjs` -> FAIL (module missing). Implement. Run -> PASS. Commit.

### Task 2: onboarding.js + CSS

**Files:** Create `internal/web/static/js/onboarding.js`; modify `internal/web/static/app.css`

**Interfaces — Produces:**
- `placeTip(box: Element, hash: string): void` — removes any `.page-tip` in box; if the intro is not done or the
  key is seen / null / has no text, stops; else prepends the card to `box.querySelector(".ws-main") || box.querySelector(".page")`.
- `maybeShowIntro(): void` — only when hash is #/ (or empty), intro not done, no `.cs-overlay` / `.upd-overlay` / open intro.
  On close (Skip, Esc, backdrop, last buttons) sets intro-done, then `placeTip` on the current page box (`#view > :last-child`).
- `resetOnboarding(): void` — removes both keys.
- Storage access wrapped in try/catch: no storage = intro done, all seen.
- Card: `section.page-tip` with `strong` title, `p` lines, button "Got it" (marks seen, removes card).
- Intro: `.upd-overlay.intro-overlay > .intro-card` with step title, text, dots, Back / Next / Skip; last step
  buttons "Set up a project with AI" (#/setup) and "I'll look around". Esc = Skip, Left/Right arrows move.
- CSS: .page-tip (card bg, amber left border, max-width 880, gap), .intro-card (max-width 520), .intro-dots.

- [ ] Write it, `node --check` on .mjs copies, commit.

### Task 3: wiring + verification

**Files:** modify `app.js` (call `placeTip(box, hash)` after reveal and after `current.update(m)`, using
`root.lastElementChild` on the update path; call `maybeShowIntro()` after the route resolves), `claude-setup.js`
(after `close()` call `maybeShowIntro()`), `app-settings.js` (button "Show tips again" -> resetOnboarding, toast
"Tips will show again", go to #/ and maybeShowIntro), CLAUDE.md (a Done paragraph).

- [ ] Wire, `node --check`, `node --test`, `go vet ./...`, `go build ./...`.
- [ ] Scratch instance (port 7793) + CDP: intro on #/, Skip, the projects tip, a project's tasks tip then the team tip
  after switching section, Got it persists, Settings "Show tips again". Screenshots read. Commit.
