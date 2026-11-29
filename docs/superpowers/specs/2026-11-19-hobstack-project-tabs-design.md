# Tabs for projects

## Why
The user works with several projects at once and wants to jump between them in one click, with the name and status of
each visible, without Cmd+K or the project list. The prototype (branch spike/project-tabs) was approved: "looks good".

## Behavior
- A row of tabs under the top bar, on all pages (including Settings / Library), only when at least one tab exists.
- An opened project (#/p/<id>...) joins the row on its own; max 8 (at the 9th, the oldest one that is not current leaves).
- Tab: colored initial (toneOf), the name, a teal dot while the project is working (status Running), an amber number with "need you"
  (needsCount). x (or middle click) closes; if it is the current tab, you move to its neighbor (or to Projects).
- Each tab remembers the last address inside the project (Stats, Team...), like a browser tab; click = go there.
- Cmd/Ctrl+1..9 jumps to tab N (in the browser the shortcut belongs to the browser; it works in the own window).
- Deleted projects disappear from the tabs. The state is re-read every 15 s while the page is visible and tabs exist.
- Settings > App: "Project tabs" on / off (localStorage, like the left bar). The left bar stays.

## Approaches
1. Separate row in the top bar (chosen): room for the name, like a browser; --topbar-h grows with the row.
2. Tabs in the top bar, on the same row: the bar is already full on a project (sections + buttons).
3. Only the enlarged left bar: it does not show the name without hover.

## Left to the builder
The list and the addresses in localStorage ("hobstack-tabs", "hobstack-tab-routes"); no server.
