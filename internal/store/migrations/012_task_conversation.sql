-- the conversation on a task: the recipient and the full text of the communication (task, report,
-- feedback). '' = plain history event, without a body.
ALTER TABLE task_events ADD COLUMN to_actor TEXT NOT NULL DEFAULT ''; -- agent, "You" or '' = no one in particular
ALTER TABLE task_events ADD COLUMN body     TEXT NOT NULL DEFAULT ''; -- the full text ('' = history only)

-- the task's conversation looks up messages by run and runs by task
CREATE INDEX messages_run ON messages(run_id);
CREATE INDEX runs_task ON runs(task_id);
