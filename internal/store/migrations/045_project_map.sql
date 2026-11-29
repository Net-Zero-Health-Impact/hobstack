-- Project map: named Mermaid diagrams drawn by the cartographer run, and the state of the last run.
CREATE TABLE project_diagrams (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  key        TEXT NOT NULL,
  title      TEXT NOT NULL,
  mermaid    TEXT NOT NULL,
  notes      TEXT NOT NULL DEFAULT '',
  nodes      TEXT NOT NULL DEFAULT '[]', -- JSON: [{id, folder, path, line}]
  position   INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  UNIQUE (project_id, key)
);
-- One row per project: the last run (drawn_at only after a successful full map).
CREATE TABLE project_maps (
  project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  drawn_at   TEXT,              -- NULL = never drawn as a full map
  model      TEXT NOT NULL DEFAULT '',
  cost_usd   REAL NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
