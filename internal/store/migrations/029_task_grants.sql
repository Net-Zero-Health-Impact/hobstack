-- The grants from "Needs you" hold for the whole task (task_id) or for chat (NULL, until New chat); they are no longer consumed.
DROP INDEX command_grants_open;
DELETE FROM command_grants WHERE used_at IS NOT NULL;
ALTER TABLE command_grants DROP COLUMN used_at;
ALTER TABLE command_grants ADD COLUMN task_id INTEGER REFERENCES tasks(id) ON DELETE CASCADE;
CREATE INDEX command_grants_agent ON command_grants(agent_id, task_id);

-- the kind of access request: '' = tool refused, 'ask' = command on an Ask rule,
-- 'command' = command outside the tools of an agent without Shell (computed prefix)
ALTER TABLE access_requests ADD COLUMN kind TEXT NOT NULL DEFAULT '';
UPDATE access_requests SET kind = 'ask' WHERE prefix <> '';
