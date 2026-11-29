-- The questions with options asked by the agent at report_done (decisions) and the user's answers
CREATE TABLE task_decisions (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  position    INTEGER NOT NULL,
  question    TEXT NOT NULL,
  options     TEXT NOT NULL,               -- JSON []string
  multi       INTEGER NOT NULL DEFAULT 0,
  asked_by    TEXT NOT NULL DEFAULT '',
  asked_at    TEXT NOT NULL,
  answer      TEXT NOT NULL DEFAULT '[]',  -- JSON []string, the choices
  other       TEXT NOT NULL DEFAULT '',
  answered_at TEXT
);
CREATE INDEX task_decisions_task ON task_decisions(task_id, position);
-- the user's steps (user_steps) sit next to the values to fill in (left_for_user)
ALTER TABLE task_todos ADD COLUMN kind TEXT NOT NULL DEFAULT 'value';
