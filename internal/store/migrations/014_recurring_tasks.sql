-- tasks that create tasks by themselves on a schedule
CREATE TABLE recurring_tasks (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  assignee_id INTEGER REFERENCES agents(id) ON DELETE SET NULL, -- NULL = first stage (only with stages)
  kind        TEXT NOT NULL,              -- every_hours, daily, weekly
  every_hours INTEGER NOT NULL DEFAULT 0,
  at          TEXT NOT NULL DEFAULT '',   -- HH:MM, local time
  weekdays    INTEGER NOT NULL DEFAULT 0, -- mask, bit 1<<time.Weekday
  auto_accept INTEGER NOT NULL DEFAULT 0,
  enabled     INTEGER NOT NULL DEFAULT 1,
  next_run_at TEXT NOT NULL,              -- RFC3339, UTC
  last_run_at TEXT,                       -- last attempt (created, skipped or error)
  last_task_id INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  last_note   TEXT NOT NULL DEFAULT '',   -- "Skipped at 09:00: T-12 still open", the error, or ''
  created_at  TEXT NOT NULL
);
CREATE INDEX recurring_tasks_project ON recurring_tasks(project_id, id);

ALTER TABLE tasks ADD COLUMN recurring_id INTEGER REFERENCES recurring_tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN auto_accept INTEGER NOT NULL DEFAULT 0;
