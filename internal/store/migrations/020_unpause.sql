-- the pause is no longer set on every server start (only the user sets it, with Stop team).
-- The current projects are paused only because of past restarts: we start them once.
UPDATE projects SET paused = 0;
