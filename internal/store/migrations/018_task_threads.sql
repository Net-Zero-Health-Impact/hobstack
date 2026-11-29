-- work thread: the task that started the work (the follow-ups created by the leader with
-- continues). Only for display on the board; no decision reads it.
ALTER TABLE tasks ADD COLUMN thread_id INTEGER REFERENCES tasks(id) ON DELETE SET NULL;
