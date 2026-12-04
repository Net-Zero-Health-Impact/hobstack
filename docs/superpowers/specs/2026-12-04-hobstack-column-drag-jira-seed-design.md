# Column drag on the board, Atlassian MCP in Library (short design)

## Why
- The user adds own columns (stages) and wants to put them in order where they work, on the board, not only with the
  ↑ ↓ arrows in the Columns panel.
- The Jira (Atlassian) MCP server is what the user's projects need first; a new install should find it already in
  Library instead of searching the registry.

## Goals
- Board: drag the header of an own column onto another own column; the order is saved at once (the same PUT
  /api/projects/{id}/stages the Columns panel uses, agents and names unchanged). Queued, In progress, Review and Done
  are fixed; own columns stay between In progress and Review. Dragging task cards works as before.
- Library: at startup, if no MCP item (any status) points at host mcp.atlassian.com, HobStack adds the published item
  `atlassian-mcp-server`, remote, URL `https://mcp.atlassian.com/v2/mcp`, auth OAuth, description "Connect to Atlassian
  Jira, Confluence, Loom, and more to search, create, and manage your work.", made by "You". Not installed in any
  project, not a default. Once per installation: deleted by the user = not added again.

## Non-goals
- Own columns before Queued / after Review; reordering the standard columns.
- Enabling the server in projects or signing in automatically.

## Approaches
- Drag on the header with HTML5 drag & drop and its own dataTransfer type (chosen: the board already uses HTML5 DnD for
  cards). Pointer-event dragging: more code, no gain.
- Seed in Go at startup through the same path as Library > MCP > Install (createMCP, no probe for remote) (chosen).
  A SQL migration inserting the rows: would skip the version folder and publish steps. Fetching from the registry: slow
  and needs the network.
- "Once per installation": a small `seeds` table (name, done_at) in the database (chosen; the database is the install's
  state). app.json: is preferences, not data.

## Left to the builder
The drop indicator's look; the exact error/log texts.
