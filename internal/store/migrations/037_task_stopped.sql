-- task stopped by the user: it stays in Queued, but nobody takes it until Resume
ALTER TABLE tasks ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;
