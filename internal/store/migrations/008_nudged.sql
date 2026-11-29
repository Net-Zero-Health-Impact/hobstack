-- the moment of the last nudge by the stuck-task detector;
-- NULL = not nudged since the last change (SaveTask clears it)
ALTER TABLE tasks ADD COLUMN nudged_at TEXT;
