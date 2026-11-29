-- a run's tokens (input + cache + output), from "usage" of the claude result.
-- 0 = not read yet (old runs are filled in from the log at startup), -1 = unknown.
ALTER TABLE runs ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0;
-- the star in the project list: favorites come first
ALTER TABLE projects ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0;
