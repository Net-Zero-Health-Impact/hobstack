-- the file changes and commands made by agents on a task (from the runs' tool_use entries)
CREATE TABLE task_changes (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  run_id     TEXT NOT NULL,
  agent_id   INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  agent_name TEXT NOT NULL DEFAULT '',   -- the name at the time of the run (stays even if the agent is deleted)
  created_at TEXT NOT NULL,
  kind       TEXT NOT NULL,              -- create, update, edit, command
  tool       TEXT NOT NULL,
  path       TEXT NOT NULL DEFAULT '',   -- relative to the agent's folder when it is inside it, otherwise absolute
  patch      TEXT NOT NULL DEFAULT '',   -- JSON []Hunk; '' for command
  command    TEXT NOT NULL DEFAULT '',
  truncated  INTEGER NOT NULL DEFAULT 0,
  ok         INTEGER NOT NULL DEFAULT 1   -- only for command: the command succeeded (no is_error)
);
CREATE INDEX task_changes_task ON task_changes(task_id, id);
-- the task's file list (aggregates by kind and path)
CREATE INDEX task_changes_files ON task_changes(task_id, kind, path);
