# HobStack onboarding: intro and page tips

## Why
A new user opens HobStack on an empty Projects page and has no idea what a project, a team, a lead or
"Needs you" are. The intro explains the idea once; the tips explain each page the first time it is opened.

## Goals / non-goals
- Goal: a skippable intro on first start, ending in "Set up a project with AI".
- Goal: a short tip on every main page the first time it is opened, closed with "Got it".
- Goal: Settings > App "Show tips again" brings back the intro and all tips.
- Non-goal: a guided tour over real elements (coachmarks), a demo project, per-user server state.
- Anti-goal: anything that covers or blocks work: the tip never overlays the page, the intro never opens over
  the Claude install page or a modal the user opened.

## Approaches
- Intro: A) concept slides in a modal, then "Set up a project with AI" (picked: works on an empty install);
  B) guided tour on a demo project (rejected: needs a fake project, fragile).
- Tips: 1) a page card at the top, closed with "Got it" (picked: does not depend on which elements exist,
  works on empty pages); 2) coachmarks on elements (rejected: break when an element is missing, upkeep on
  every UI change); 3) card + a few coachmarks (rejected for now).

## Design
- State in localStorage: "hobstack-intro-done" and "hobstack-tips-seen" (a JSON list of page keys).
  Browser-local is enough (personal tool); the app window keeps its own storage, so it sees the intro once too.
- New module static/js/onboarding.js: `maybeShowIntro()` and `tipFor(pageKey)` (returns the card element or
  null). Pure part (pageKey from the hash, seen-list handling) in onboarding-logic.js, tested under
  scripts/jstest.
- Intro: a modal with 5 steps (Back / Next / Skip, dots), shown from app.js after the first route, only on
  #/ (not over #/setup, the Claude install page or a deep link). Skip, Esc or the last button set
  intro-done. Last step: "Set up a project with AI" (#/setup) and "I'll look around".
  Steps: what HobStack is; project = folders + team (the lead splits the work); the board columns;
  Needs you; the field ⌘K / the project tabs.
- Tip card: under the top bar, at the top of the page content, the page's title, 1-3 short lines and
  "Got it". Got it hides it and marks the key seen. One card per page key; on a project the key is the
  section (tasks, team, files, memory, map, brainstorm, stats), so switching sections shows each one once.
- Page keys: projects, new, setup, project-edit (Instructions), new-agent, tasks, team, files, memory, map,
  brainstorm, stats, library (tools/skills/mcp share one), library-item, settings. Pages with no key
  (add MCP / skill) show nothing.
- Tips are not shown while the intro is open; the projects tip waits until the intro is done.
- Settings > App: "Show tips again" (button) clears both keys and shows the intro on #/.
- All text in English; written in onboarding.js next to its key, so it is easy to edit.

## Left to the builder
The exact wording of the intro steps and tips, the card's look (follows the existing .hint / panel styles),
and where each view inserts the card (the first child of its page container).
