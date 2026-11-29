-- Tasks deleted by the user (archiving with Restore): status 'archived', the previous status and the deleted group
ALTER TABLE tasks ADD COLUMN archived_from TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN archived_at TEXT;
ALTER TABLE tasks ADD COLUMN archived_root INTEGER;

-- The CHECK on tasks.status must accept 'archived'. We do not rebuild the table (DROP/RENAME would run
-- ON DELETE CASCADE / SET NULL on the tables that reference tasks, with foreign_keys on); we modify the schema's
-- text, as the SQLite documentation allows for relaxing a CHECK. RESET reloads the schema.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'done'',''blocked'')', 'done'',''blocked'',''archived'')')
  WHERE type = 'table' AND name = 'tasks';
PRAGMA writable_schema = RESET;

CREATE INDEX tasks_archived ON tasks(project_id, archived_root);
