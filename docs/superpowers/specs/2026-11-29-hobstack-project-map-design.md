# Project map: AI-drawn diagrams of a project (design)

## Intent

The user comes back to a project they have not touched in weeks, or to one where the agents just finished a lot
of work, and wants to understand quickly how it works now: the main parts, the important flows, and how it talks
to other projects. Today the only way is to read the code or ask an agent in chat.

The project map is a Map tab on the project with a few named diagrams (Mermaid) and a short text under each,
drawn by a separate read-only AI run (the "cartographer") on request.

The diagrams are for the user to read. They are not documentation for publishing and not (yet) input for the agents.

## Goals

- A fixed place per project (the Map tab) where the user looks first when coming back to a project.
- Several named diagrams per project: an overview, a few important flows, and how the project talks to its linked
  projects (when it has any).
- Generated on request (Generate / Refresh) and for a specific question ("Draw how checkout works").
- A clear staleness mark: "N tasks finished since this map was drawn", so the user knows when to trust it.
- Diagram nodes that point to code open the file in the code explorer.

## Non-goals

- Automatic refresh after tasks (the user chose on-request: it costs nothing while nobody looks).
- Agents reading or using the diagrams in their turns (maybe later, through memory).
- Editing diagrams by hand in a visual editor. (Copying the Mermaid source is enough.)
- A diagram of the HobStack team itself (the canvas already shows it).
- Map status anywhere outside the Map tab (project tabs, notifications, Stats).

## Anti-goals

- Invented architecture: a diagram that looks plausible but is not what the code does. The cartographer only draws
  what it read; the note under each diagram names the files it is based on.
- A map that silently goes out of date. The staleness mark must always be visible.
- Something that touches the project: the run is read-only and never writes in the project's folders.

## Approaches considered

1. **Mermaid + a separate cartographer run (chosen).** A short read-only run, like the AI draft / the wizard,
   with one MCP tool to save diagrams. Mermaid is text: models write it well, it is cheap to redo, and
   mermaid.min.js draws it in the browser. Independent of the team: works with the team stopped, does not use
   the board.
2. Mermaid + the team's agents (Refresh = a task for the root). The agents know the project, but the work fills
   the board, waits for the team / Start team and depends on how the team is set up.
3. An own graph format + an own renderer (like the canvas). Full control over the look and interaction, but needs
   a graph layout algorithm: several times the work for what Mermaid already does.

The user picked 1.

## What the user sees

The Map tab (`#/p/<pid>/map`, `#/p/<pid>/map/<key>` for one diagram), between Memory and Brainstorm:

```
Map                                   Drawn 3 days ago · 12 tasks finished since   [Refresh]  [+ Draw…]
┌───────────────┐ ┌──────────────────────────────────────────────────────────────────────────────┐
│ Overview      │ │  (Mermaid diagram, zoom / pan)                                               │
│ Checkout flow │ │                                                                              │
│ Payments ↔ X  │ │                                                                              │
│               │ ├──────────────────────────────────────────────────────────────────────────────┤
│               │ │  Notes (markdown): what the diagram shows, the main files.                   │
└───────────────┘ └──────────────────────────────────────────────────────────────────────────────┘
                                                        Copy Mermaid · Download SVG · Refresh this
```

- **Empty project map:** an explanation and "Generate map" with a model choice (the models.Valid list; default sonnet,
  then the last model used on this project for every later run).
- **Refresh:** redraws the whole map. The cartographer gets the current diagrams and updates, adds or removes them.
- **+ Draw…:** a text field ("What should I draw?"). It adds or replaces one diagram on that subject.
- **Refresh this:** redraws only the open diagram.
- **While it runs:** a status row ("Drawing the map… reading the code", Stop); the old diagrams stay visible.
  It is one run per project at a time; the buttons are disabled while it runs.
- **Failed run:** the error in the status row, with Retry. The old diagrams stay.
- **Staleness is per diagram:** "Drawn <time> ago · N tasks finished since" for the open diagram. N = tasks of the
  project that reached Done after the diagram's updated_at and have task_changes (they changed files). Amber from 5
  tasks; the list shows an amber dot on stale diagrams. Per diagram also covers the mixed cases: a diagram drawn alone
  with "+ Draw…" on an empty map, and a full Refresh stopped or timed out halfway (what it saved is fresh, the rest
  keeps its old date). With diagrams but no full map yet, the header also offers "Generate full map".
- **Mermaid that does not parse:** the error and the source are shown instead of the drawing, with
  "Fix with AI" (a "Refresh this" run that gets the parse error). Parse errors are not stored; the browser sends the
  error only when the user clicks Fix.
- **Clickable nodes:** a node with a file opens the code explorer on that file (and line, if given). A file in a linked
  project opens that project's explorer, as path links in chat already do.
- **Cost:** the last run's cost appears in small text next to the date ("$0.42").

## How it works

### The cartographer run (package internal/cartograph)

Modeled on internal/draft:
- A Manager with Start / Get / Stop, one running map per project (ErrBusy), and an MCP token that resolves to the run.
- Status in memory while it runs; the diagrams are saved to the database as they come.
- Read-only permissions: allow Read, Glob, Grep, LS and the map tools; deny Write, Edit, MultiEdit, NotebookEdit,
  Bash, WebFetch, WebSearch, Agent, TaskCreate/Update/List/Get, TodoWrite. `--permission-mode dontAsk`,
  `--setting-sources user`, `--strict-mcp-config`.
- cwd = the project's first folder; `--add-dir` for the project's other folders and for the folders of the
  linked projects (read-only, to see how they talk).
- Uses the project's Claude account (projectEnv). An authentication error = a failed run; it does not pause the project.
- Timeout 10 minutes (reading a codebase takes longer than a draft). On timeout, the diagrams saved so far stay.
- Works with the team stopped and does not count as a team run (no board, no Needs you; a failed account shows only
  in the Map status row). The only limit is one map run per project.
- The turn lists every folder it may read with an id: the project's folders (project_folders.id) and the linked
  projects' folders (with the project's id), so save_diagram can name them.

The turn has:
- The project's name, goal and folders.
- The linked projects (name, goal, folders), plus what HobStack knows of the traffic between them: open and past
  ask_project questions and request_project_work tasks, counted per direction, with the last few titles.
- The current diagrams (key, title, Mermaid source, notes) on Refresh.
- On "+ Draw…": the user's question. On "Refresh this": the key. On "Fix with AI": the key and the parse error.

The system prompt tells it to:
- Read the code before drawing, and draw only what the code shows.
- Keep each diagram readable: at most about 25 nodes; split into several diagrams rather than one huge one.
- On a full map: one "overview" diagram (the main parts and data stores), 2-5 important flows, and one "links"
  diagram when the project has linked projects.
- Use flowchart for structure and sequenceDiagram for flows between parts.
- Write the notes in markdown: what the diagram shows and the main files, as paths relative to the folder.
- Fill `nodes` for the nodes that stand for a file.

### MCP tools (only for cartograph runs)

- `save_diagram {key, title, mermaid, notes, nodes: [{id, folder, path, line?}]}` (`folder` = the folder id the turn lists,
  which also covers the linked projects' folders) creates or replaces a diagram by key
  (key: lowercase `a-z0-9-`, max 40).
  - Limits: title 1-80 characters, mermaid 1-20000 characters, notes max 4000, at most 40 nodes, at most 12 diagrams per project.
  - Node paths must be relative, inside one of the folders the run was given; otherwise the node is dropped and the
    answer says so.
  - The first line of mermaid must be a known diagram type (flowchart / graph / sequenceDiagram / classDiagram /
    stateDiagram(-v2) / erDiagram); otherwise an error the model can fix.
- `delete_diagram {key}`: only on a full Refresh.
- `list_diagrams`: optional. The turn already has them, but the tool helps after a long read.

### Storage (migration 045)

- `project_diagrams`: id, project_id, key, title, mermaid, notes, nodes (JSON), position, created_at, updated_at.
  Unique on (project_id, key).
- `project_maps` (one row per project): project_id, drawn_at (end of the last successful full run; NULL = never),
  model (the last one used), cost_usd (last run), last_error.
- Staleness is computed on read, per diagram: tasks of the project whose status is done now (archived ones are left
  out), whose latest move to Done (the last task_events row that put it in Done) is after the diagram's updated_at,
  and that have task_changes rows. A task reopened and finished again counts once, by its latest Done.
- Deleting a project deletes its map (ON DELETE CASCADE, like the other project tables).

### API

- `GET /api/projects/{id}/map`: diagrams, drawn_at, model, cost, last_error, staleCount, and the run status if one is running.
- `POST /api/projects/{id}/map` `{mode: "full"|"one"|"ask"|"fix", key?, ask?, error?, model?}`: starts a run.
  409 if one is running; 400 on bad input.
- `POST /api/projects/{id}/map/stop`.
- `DELETE /api/projects/{id}/map/diagrams/{key}`: the user removes a diagram.
- SSE event `{"type":"map"}` on the project's stream when a diagram is saved or the run ends.

### UI (static/js/map.js)

- A new tab in workspace.js PROJECT_TABS (`{ id: "map", label: "Map" }`), between Memory and Brainstorm.
- mermaid.min.js vendored in static/vendor/mermaid (MIT; the latest 11.x), loaded lazily only on the Map tab.
  - `securityLevel: "strict"`, theme from the app's colors (dark and light).
  - The SVG is drawn with mermaid.render and inserted. With strict, Mermaid's own `click` directives are off,
    so node clicks are attached by HobStack after rendering, from `nodes`.
- Zoom / pan on the diagram (wheel + drag, a Fit button).
- Copy Mermaid (clipboard), Download SVG (the rendered SVG; in the app window through /api/app/download, like the other downloads).
- The tab title follows updateTitle: "<Project> · Map — HobStack".

## Constraints

- Minimal dependencies: Mermaid is one vendored JS file, nothing new in Go. The binary grows by about 3 MB.
- Everything in English (UI, prompts, comments, docs).
- `go vet`, `go build -race`, cross-compiles, and `node --check` on the JS as .mjs must pass.
- Verify the UI with screenshots (headless Chrome / CDP) on a dev instance before saying it works.

## Left to the builder

- The exact Mermaid theme variables and the zoom / pan implementation.
- How to find a node's SVG element after rendering (Mermaid's node ids) to attach clicks.
- The wording of the system prompt beyond the rules above.
- Whether `list_diagrams` is needed after trying real runs.
