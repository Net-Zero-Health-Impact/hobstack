-- own columns on the board: work stages with their agents
CREATE TABLE stages (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,
  name       TEXT NOT NULL,
  kind       TEXT NOT NULL DEFAULT 'work' CHECK (kind IN ('work', 'check'))
);
CREATE INDEX stages_project ON stages(project_id, position);

CREATE TABLE stage_agents (
  stage_id INTEGER NOT NULL REFERENCES stages(id) ON DELETE CASCADE,
  agent_id INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  PRIMARY KEY (stage_id, agent_id)
);

-- the task's current stage (NULL = project without stages, or past the last one)
ALTER TABLE tasks ADD COLUMN stage_id INTEGER REFERENCES stages(id);
-- task created by the user from the board: at the end the user decides
ALTER TABLE tasks ADD COLUMN by_user INTEGER NOT NULL DEFAULT 0;
