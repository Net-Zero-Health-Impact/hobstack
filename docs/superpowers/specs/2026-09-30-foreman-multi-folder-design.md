# Foreman: projects with several folders

Date: 2026-09-30
Status: design approved in chat.

## Goal

A Foreman project can have several working folders that belong to the same product. Example: Probe has
the client (`~/code/probe-client`) and the landing page (`~/code/probe-landing`). The folders can be git repos
or plain folders.

- Each folder has its own name, path and context (stack, build/test commands, conventions).
- Each agent has a home folder: it runs there and writes only there. It can read the other folders.
- Separate teams come out of the existing hierarchy: a project lead, and under it one sub-lead per folder with
  its workers. Communication between teams goes through the hierarchy (tasks and report_done), with no new mechanism.
- Projects with a single folder work and look exactly like today.

## Decisions (from brainstorming)

- **Chosen variant:** one project with several folders (not separate projects linked to each other, not a parent folder).
- **Writing:** only in the agent's own folder. Reading: all the project's folders.
- **The wizard** supports several folders from this version.
- **Folder, not repo:** nothing assumes git.

## Data model

New table:

```sql
CREATE TABLE project_folders (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,     -- "Client", unique in the project (case-insensitive)
  path       TEXT NOT NULL,     -- absolute path, unique in the project
  context    TEXT NOT NULL DEFAULT '',
  position   INTEGER NOT NULL   -- the order; the first folder is the default one
);
```

- `agents.folder_id INTEGER NULL REFERENCES project_folders(id) ON DELETE SET NULL`.
  `NULL` = the project's first folder.
- Migration: for each project, `projects.workdir` becomes the folder with `position = 0`, named
  `filepath.Base(workdir)` and with empty context. The `projects.workdir` column stays (compatibility) and is kept
  equal to the first folder's path; the new code reads the folders.
- Every project has at least one folder.
- Tasks have no folder of their own: a task's folder is the assigned agent's folder.

`store.Folder { ID, ProjectID, Name, Path, Context, Position }`. The project is loaded with `Folders []Folder`.
Helper function: `HomeFolder(agent, folders) Folder` (the agent's folder or the first one).

## An agent's run (`internal/team/run.go`, `internal/prompt`)

- `cwd` = the home folder's path. The "folder exists" check is done on it, and the message names the folder.
- `--add-dir <path>` for every other folder of the project (besides the project's files folder).
- Permissions: `prompt.Settings(tools, home)`. With the `write` tool, instead of `Edit`, `Write`, `NotebookEdit`
  without restriction, the rules become `Edit(//<home>/**)`, `Write(//<home>/**)`, `NotebookEdit(//<home>/**)`.
  The known limit stays: with `shell`, an agent can bypass the rule (the UI text already says so).
- System prompt, the `Project` section, after `Goal`:
  - if the project has several folders, the list:
    `Folders:\n- Client: /Users/.../probe-client (your folder)\n- Landing: /Users/.../probe-landing (read only)`;
  - `Shared context:` as today;
  - the context of each non-empty folder: `Context for Client:\n...`.
  With a single folder, the section looks like today, plus the folder's context if it exists.
- The turn message for leads: each member of "Your direct team" gets `folder: <name>` when the
  project has several folders.
- The session hash uses the home folder's path instead of `p.Workdir`: changing an
  agent's folder starts a new session.

**First step of the implementation (spike):** we verify on the real claude that, in `-p` mode with
`--setting-sources user`, `--add-dir` and the rule `Edit(//<home>/**)`, a `Write` in the other folder is refused
and one in its own folder passes. If it does not work, we stop and go back to the user before the rest.

## API (`internal/web`)

- `GET /api/projects/{id}` returns `folders`. Agents have `folderId`.
- `POST /api/projects` and `PUT /api/projects/{id}` take `folders: [{id?, name, path, context}]` in place of
  `workdir` (still accepted: a `workdir` without `folders` means a single folder).
  - the path is resolved as today (`resolveWorkdir`: empty = `~/Foreman/<slug>`, nonexistent = created);
  - an empty name becomes `filepath.Base(path)`;
  - duplicate names or paths: 400;
  - a folder missing from the list is deleted; its agents move to `NULL` (the first folder), in a transaction;
  - the order in the list is `position`.
- `PUT /api/agents/{id}` takes `folderId` (null = the first folder); it must be a folder of the project.
- `POST /api/projects/{id}/open` optionally takes `folderId` (default the first folder).

## UI

- **The project form:** the "Working folder" section becomes "Folders": one row per folder with Name,
  Path (+ Browse...), Context; "+ Add folder"; deletion as long as at least one remains. If the deleted folder has
  agents, a `confirm()` says they move to the first folder. "Shared context" stays for what is common.
- **The agent editor:** a "Folder" select when the project has more than one folder.
- **Canvas:** the node's sub-label includes the folder ("Lead · Client") when there are several folders.
- **Board:** chips "All / Client / Landing" above the columns, by the assigned agent's folder; tasks
  without an agent always appear. The choice is kept in the workspace state (not in the URL).
- **"Open in:":** with several folders, a select with the folder to open next to the buttons.

## "New project with AI" wizard (`internal/setup`, `setup.js`)

- **Step 1:** the folder list (row with path + Browse..., "+ Add folder"). Today's rules stay: with no
  folder a description is needed; an empty folder without a description is refused if it is the only folder.
- **The session:** `Workdir string` becomes `Workdirs []string`. The analyst runs in the first folder, with
  `--add-dir` for the rest. The card title: `filepath.Base` of the first folder until the proposal arrives.
- **Turn prompt:** lists the folders with their path.
- **System prompt:** with several folders, it proposes one team per folder (sub-lead + workers) under a
  common lead, a common context for the product and one context per folder; each agent has a folder.
- **`propose_setup`:** new fields `folders: [{path, name, context}]` and `agents[].folder` (the folder's
  name). Validation: with chosen folders, `folders` must contain exactly those paths; each
  `agents[].folder` must exist (empty = the first). Without chosen folders, `folders` is missing or has a
  single element without a path.
- **Step 3:** one Context field per folder (editable), a "Folder" select per agent, the tree shows the folder.
- **Creation:** `POST /api/projects/setup` creates the project, the folders and the agents in a transaction.

## Edge cases

- Nonexistent folder at run time: the run fails with `the folder Client (/path) does not exist`.
- Two folders with the same name or the same path: 400 on save.
- Deleting a folder: its agents move to the first folder (`folder_id = NULL`); new sessions are started
  (the hash changes).
- Deleting the first folder: the next one becomes first; agents with `NULL` end up there.
- The project's files (the Files tab) do not change.

## Tests

- store: the migration (an old project gets a folder from workdir), folder CRUD, deletion moves the agents.
- prompt: the folder list and the contexts in the system prompt; a single folder = today's output;
  `Settings` with rules restricted to the folder; "Your direct team" with the folder.
- team: `cwd` = the agent's folder, `--add-dir` for the others.
- web: the folder API (create, edit, delete, duplicates), `folderId` on the agent, open with `folderId`.
- setup: validation of `folders` and `agents[].folder`, creation with several folders.
- CDP screenshots: the project form, the board with filter, the agent editor, the wizard.

## Out of scope

- Writing in several folders for the same agent.
- Tasks explicitly tied to a folder (without an agent).
- Separate projects linked to each other.
