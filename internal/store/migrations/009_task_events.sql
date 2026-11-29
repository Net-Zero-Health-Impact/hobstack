-- a task's history: one row per step (created, assigned, reported, ...);
-- deleted together with the task
CREATE TABLE task_events (
  id         INTEGER PRIMARY KEY,
  task_id    INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  kind       TEXT NOT NULL,            -- created, assigned, started, reported, approved, rejected, ...
  actor      TEXT NOT NULL DEFAULT '', -- the agent's name, "You" or "Foreman"
  text       TEXT NOT NULL             -- short sentence, at most ~200 characters
);
CREATE INDEX task_events_task ON task_events(task_id, id);
