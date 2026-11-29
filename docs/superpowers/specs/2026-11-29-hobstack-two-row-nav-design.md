# Two-row navigation with a shared search / ask field

Status: approved in chat on 2026-11-29 (mockup "Bara 5. Combinatie 2 + 4": variant 2 + variant 4).

## Intent

On a project the top of the page now takes three rows: the main bar (breadcrumbs, status chips, Code,
the section tabs, Instructions, Stop team, Chat with Atlas, + Task), the project tabs row, and the board's own
row (filters, team avatars, search). The owner wants two rows: the open projects as browser tabs with their
state, and under them the project's sections with one field in the middle for searching and for telling the
team lead what to do.

## Goals

- Row 1, on every page: the logo (click = Projects), the project tabs (initial, name, teal dot when working,
  amber "need you" number, x), the + button (opens the field focused, empty = recent projects), and on the
  right, only on a project: the team with its state (the first 4 avatars and "+N", "idle" / "working" chip
  per agent as in the mockup), then Start / Stop team. Then the update badge (setTopbarExtra).
- Row 2 on a project: the sections as one segmented group (Code, Tasks, Team, Files, Memory, Map,
  Brainstorm, Stats; Code opens the code explorer as today), the shared field in the middle, then
  Instructions, Open (folder menu), + Task.
- Row 2 elsewhere: Projects / Library / Settings (the main nav, as today) or the breadcrumbs of a sub-page
  (New agent, Instructions, wizard), the shared field, and the page's own right-side buttons.
- The shared field (placeholder on a project: "Search, or tell <root> what the team should do"; elsewhere
  "Search projects"; the ⌘K / Ctrl+K hint inside):
  - Cmd/Ctrl+K focuses it from anywhere (replaces the project switcher overlay; it still works over the
    code explorer and the task modal, which close first only if the field lives under them: the field gets
    focus, the dropdown opens above everything, z over the modals).
  - Typing shows a dropdown with two groups: "Tasks" from the current project (title without diacritics /
    case, or number T-215 / 215; at most 6; not archived; open ones first, then Done by most recent) and
    "Projects" (rankProjects from the switcher; at most 5). Empty field: the recent projects (the
    switcher's order, current one last).
  - Arrows move, Enter opens the selected row: a task opens its modal (#/p/<pid>/tasks/<tid>), a project
    opens like a tab (the same section as now, like the switcher). Mouse click does the same. Cmd/Ctrl+Enter
    on a project opens a new browser tab (not in the app window), as in the switcher.
  - With no match at all on a project page with a root lead: the dropdown has one row "Send to <root>: <text>";
    Enter posts the text as a chat message to the root (POST /api/agents/{id}/messages), clears the field and
    opens the drawer on that agent's chat. Without a root (or off a project) the row says "No matches".
  - Esc closes the dropdown (a second Esc blurs the field); the text stays until sent or cleared.
- The board keeps its own filter row (Filter, search, Recurring, Columns) but loses the team avatars (they
  moved to row 1).

## Non-goals

- No search over files, memory or other projects' tasks (only current-project tasks and projects).
- No server changes: everything comes from data the page already has (the project with its light tasks,
  the cached project list).
- The progress estimate idea stays parked.

## Decisions taken by the builder (my calls, open to change)

- Removed: the breadcrumbs on the project page, the "Chat with <root>" button, the status chips in the bar
  (Paused, Autonomous, account, category). They move into the active tab's title (tooltip); Paused also
  shows as the Start team button, and "N need you" is already on the tab.
- The ⌘K button next to the logo and the switcher overlay go away; project-switcher.js keeps readRecent /
  touchRecent / rankProjects (used by the field, the rail and app.js).
- With "Project tabs" off (Settings > App), row 1 shows only the current project's tab.
- The bar is always two rows, so --topbar-h is one constant (no has-ptabs switch).
- The field's logic (matching, ranking, what Enter does) lives in a pure module tested with node --test;
  the DOM part is verified with headless Chrome screenshots.

## Approaches

1. One shared `ui.topbar` that builds both rows, with the project page passing its sections / team / actions
   (chosen: every page gets the same row 1 and the field; one place for the layout and --topbar-h).
2. A separate project header in workspace.js and the old bar elsewhere: less churn, but two bars to keep in
   sync and the field only on projects.
3. A floating command palette (keep the overlay, add tasks and "send"): smallest change, but not what the
   mockup shows (the field visible in the bar).
