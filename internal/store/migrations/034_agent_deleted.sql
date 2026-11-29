-- An agent with finished tasks can be deleted: it stays in the database (the tasks keep assignee_id), marked deleted,
-- without a team, without links and with the name freed; ListAgents no longer returns it, and its tasks appear unassigned.
ALTER TABLE agents ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0;
