-- the task went through stages (own columns): send back returns it to a stage;
-- 0 = the standard path, even in a project with stages
ALTER TABLE tasks ADD COLUMN via_stages INTEGER NOT NULL DEFAULT 0;
UPDATE tasks SET via_stages = 1
  WHERE stage_id IS NOT NULL OR project_id IN (SELECT project_id FROM stages);
