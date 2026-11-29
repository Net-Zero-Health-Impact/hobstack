# Foreman: AI wizard for a folder of an existing project

Date: 2026-09-30
Status: design approved in chat.

## Goal

When you add a folder to an existing project (e.g. Probe gets Landing), an AI analyst reads the folder,
sees the existing project and team and proposes:
- the folder's context;
- a small team for that folder (usually a sub-lead + 1-3 workers), attached under an existing agent.

The user edits the proposal and adds the agents to the project. Existing agents are never modified.

## Decisions (from brainstorming)

- **What it proposes:** only new agents for the folder + the folder's context. No changes to existing agents.
- **Start:** a **"Set up agents with AI"** button on every already saved folder, in the "Project instructions" form.
- **Approach:** we extend the existing wizard (`internal/setup`) with a "folder" mode, not a separate wizard.
  The same background session, the same MCP tool `propose_setup`, the same review page.
- **Background run:** like today's wizard (card on Projects: Analyzing / Ready / Failed; Dismiss; Retry).

## Backend

### The session (`internal/setup`)

`Session` gets the fields:

```go
ProjectID int64 `json:"projectId"` // 0 = new project (today's wizard); otherwise folder mode
FolderID  int64 `json:"folderId"`
```

A new start name, separate from `Start` (which stays unchanged):

```go
// StartFolder starts the analyst for a folder of an existing project.
func (m *Manager) StartFolder(in FolderInput, description, model string) (Session, error)

type FolderInput struct {
    Project store.Project  // with Folders
    Folder  store.Folder   // the analyzed folder (from Project.Folders)
    Team    []store.Agent  // the existing team
}
```

- `cwd` = the folder's path; `--add-dir` for the project's other folders (read-only, as now).
- `Workdirs` = `[folder.Path]` (for the card and for CheckFolderPaths).
- The card title: `"<Project.Name> · <Folder.Name>"` (it stays that way after the proposal too).
- The session keeps the existing agents' names (lowercase) and a team summary, for validation.
- The same safety arguments: `--permission-mode dontAsk`, read-only, `--setting-sources user`.

### Prompts

- System prompt: the existing one + a paragraph for folder mode, active only in folder mode (added with
  `--append-system-prompt`, the text is a separate constant):
  "You are adding ONE folder to an EXISTING project. Propose only new agents that work in this folder (usually one
  sub-lead and 1-3 workers) and the folder's context. Do not change or repeat existing agents. The sub-lead reports
  to an existing agent (usually the root lead); use its exact name in reportsTo. New names must not collide with
  existing ones. If the folder has a CLAUDE.md, base the folder context on it. Put exactly this folder in folders;
  name/goal/context of the project are ignored (repeat the project name)."
- Turn prompt: the project (name, goal, shared context), the folder (name, path), the other folders (name, path),
  the existing team (one line each: `- Name: Role, folder: X, reports to: Y, takes: ...`), the user's wish
  (or "infer it from the folder").

### Validation in folder mode (at `propose_setup`)

After `ValidateProposal` (which stays for the common rules), `CheckFolderProposal(p, sess)`:
- `folders`: missing or containing exactly the analyzed folder (the same path); its name and context are kept.
- The new agents' names do not already exist in the project (case-insensitive).
- `reportsTo` / `reviewedBy`: a new agent from the proposal OR an existing agent of the project.
- At least one new agent has `reportsTo` = an existing agent or empty (the user), so the team does not stay unattached.
- `agents[].folder` is ignored: all new agents work in the analyzed folder.

For this, the link validation in `ValidateProposal` receives the allowed external names:
`ValidateProposal(p, strictTools, external []string)` — a `reportsTo`/`reviewedBy` that is not in the proposal is accepted
if it is in `external`. Today's wizard passes `nil`. Cycles are checked only among the new agents (the existing ones
cannot have a new agent as their lead). Today's rule "at least one agent reports to the user" becomes, when
`external` is non-empty, "at least one new agent reports to the user or to an agent from `external`".

### Adding the agents (store + web)

`store.AddAgents(projectID, folderID int64, team []NewMember, folderContext *string) ([]Agent, error)`, in a
transaction:
- `NewMember` gets `ParentID, ReviewerID *int64` for links to existing agents (used when
  `Parent`/`Reviewer` = -1);
- all new agents get `folder_id` = folderID (NULL if it is the first folder, as everywhere);
- it checks: the folder belongs to the project, the existing leads/reviewers belong to the project, unique names (ErrConflict);
- if `folderContext != nil`, it updates the folder's context.

New routes:
- `POST /api/projects/{id}/folders/{fid}/setup` `{description, model}` -> starts `StartFolder`, returns the session (201).
- `POST /api/projects/{id}/agents/setup` `{setupId, folderId, updateContext: bool, proposal}` -> validates again
  (as at creation), resolves names to ids (new agents = index, existing = id), calls `AddAgents`, then
  `Dismiss(setupId)`, publishes the `agent` event and returns the new agents (201).

## UI

- **Project instructions:** every folder row with an `id` (saved) gets the **"Set up agents with AI"** button ->
  `#/setup/folder/<projectId>/<folderId>`. Unsaved rows do not have it (hint: "Save first").
- **Step 1 (folder mode):** title "Set up agents for <Folder>", "What should these agents do?" (optional), the model,
  **Analyze**. No folder list.
- **Step 3 (folder mode):**
  - the project section (name/goal/shared context) does not appear;
  - editable "Folder context" + an **"Update folder context"** checkbox (checked if the folder has no context);
  - the new agents' cards as now, without the Folder select; "Reports to" contains: You, the new agents, then the existing
    agents (group "Existing team");
  - the tree shows the relevant existing agents (the lead) and the new team under it;
  - the final button **"Add agents"** -> `#/p/<id>/team`.
- **The card on Projects:** the title `"<Project> · <Folder>"`; the same behavior (Watch/Stop, Review, Retry, Dismiss).
  Retry in folder mode restarts `StartFolder` with the same data.
- The session exposes `projectId`/`folderId`, so `#/setup/<id>` knows the mode on reopening.

## Edge cases

- The folder or the project deleted in the meantime: "Add agents" -> 404/400 with a clear message.
- An existing agent renamed in the meantime: the name in reportsTo no longer exists -> 400 "the boss X does not exist";
  the user picks from the select.
- A name duplicated with an existing agent (added in the meantime): 409 with the existing message "an agent named X already exists".
- Project on pause: the agents are added normally; they do not start until you press Start team.

## Tests

- setup: `ValidateProposal` with external names; `CheckFolderProposal` (wrong folder, name taken, existing lead, unattached
  team); `StartFolder` (cwd, --add-dir, turn prompt with the team, title).
- store: `AddAgents` (folder_id, links to existing ones, context updated or not, duplicate name -> nothing created).
- web: the two routes (happy path, folder from another project, duplicate name).
- Browser (CDP + fake claude): button -> analysis -> review -> Add agents -> the agents appear on the canvas in the folder.

## Out of scope

- Changes to existing agents.
- Automatic start when saving a new folder.
- A wizard for several folders at once in an existing project.
