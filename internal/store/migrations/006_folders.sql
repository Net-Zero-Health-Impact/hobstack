-- working folders per project (e.g. Client + Landing); the first (position 0) is the default one
CREATE TABLE project_folders (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,
  name       TEXT NOT NULL,
  path       TEXT NOT NULL,
  context    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX project_folders_project ON project_folders(project_id, position);

-- each existing project gets its working folder. The name is the last
-- segment of the path: rtrim(w, <w without '/'>) cuts the name off the tail and leaves
-- "…/", and replace removes that prefix. "/" or empty becomes "Main".
INSERT INTO project_folders (project_id, position, name, path)
  SELECT id, 0,
    COALESCE(NULLIF(replace(rtrim(workdir, '/'), rtrim(rtrim(workdir, '/'), replace(rtrim(workdir, '/'), '/', '')), ''), ''), 'Main'),
    workdir
  FROM projects;

-- the agent's base folder; NULL = the project's first folder
ALTER TABLE agents ADD COLUMN folder_id INTEGER REFERENCES project_folders(id) ON DELETE SET NULL;
