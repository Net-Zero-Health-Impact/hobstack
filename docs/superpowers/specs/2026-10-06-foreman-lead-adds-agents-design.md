# Foreman: the lead adds agents to the team

Date: 2026-10-06
Status: design approved in chat.

## Purpose

A lead (an agent with a direct team) or a root (even without a team) can grow its team by itself:

- when it lacks a specialist for a part of the task (a permanent agent);
- when it wants more "hands" for independent sub-tasks, which it removes afterwards (temporary agents);
- when the user asks it in the chat ("add a QA agent").

Everything that is a rule (where the agent goes, what permissions it gets, how many, who approves) is enforced by the application, not the prompt.

Out of scope: the lead does not edit existing agents, does not create sub-leads (the new agent goes only under it), does not
set a reviewer, does not add agents to stages, does not permanently delete agents.

## MCP tools

For leads and for roots, even without a team. `mcp.Caller` gets `CanAddAgents bool`, computed in
`team/run.go` as `isLead || roles.IsRoot` (root = without a lead and not detached). `toolsFor` (`internal/mcp/tools.go`):

- `CanAddAgents` -> `add_agent`, `remove_agent`;
- `CanAddAgents && !IsLead` (a root without a team) -> additionally `create_task` and `list_tasks`, so it can give work to
  the new agent in the same run (the tool list is fixed when the run starts). `create_task` already checks at
  call time that the assignee is in the direct team, from the database, so the agent just created is accepted.

`IsLead` stays unchanged (decisions, `accept_task`, `send_back`); a lead that removed its whole team stays a root
or sub-lead: if it is a root it keeps `add_agent`, if it has a lead it loses it (it becomes an ordinary worker).

When "the lead" is said below, it means the agent that calls the tool.

### `add_agent`

| field             | required | rules                                                                  |
|-------------------|----------|------------------------------------------------------------------------|
| `name`            | yes      | trim, 1..40 characters, unique in the project (NOCASE)                 |
| `role`            | yes      | max 80                                                                 |
| `instructions`    | yes      | max 10000                                                              |
| `background`      | no       | max 10000                                                              |
| `done_definition` | no       | max 4000                                                               |
| `model`           | no       | `models.Valid`; default sonnet                                         |
| `tools`           | no       | from `prompt.ValidTools`, without duplicates, a subset of the lead's tools; default `["write"]` (if the lead does not have `write`, default `[]`) |
| `reason`          | yes      | max 300; one sentence: why the agent is needed (shown at approval)      |

The length limits are the ones from `web/api_agents.go` (`apply`); the validation moves into a common function (see Team),
so that there are not two copies.

The new agent:

- `ParentID` = the calling lead; `FolderID` = the lead's folder; no reviewer; `Detached = false`;
- `CreatedBy` = the lead;
- position on the canvas: `nil` (the canvas places it automatically, like the agents from the wizard).

**Direct creation or with approval.** Direct if:

- the project has Full autonomy on (`t.autonomyOf`), or
- the lead's run started from a user message (`t.requestOf(c.AgentID, c.RunID)` finds the message).

The answers to `ask_user` questions (Answer or Dismiss) do NOT count as a chat request: they are user messages (they look the same in the chat and are delivered the same way), but marked `messages.reply = 1` (migration 016), and
`notesRun` skips them when it picks the message that started the run. So they do not give the "requested" step in Flow either.

Otherwise a request is created in "Needs you" (see Store).

Responses to the lead:

- direct: `Agent "X" added to your team. Give it work with create_task.`
- request: `Request sent to the user. You will get a message when it is approved or dismissed; continue with your current work meanwhile.`

**Limit:** the agents created by the lead that are still directly under it (`created_by` = lead, `parent_id` = lead and
`detached = 0`) + its open requests <= 6.
Above: `you already have 6 agents you added (or requested); remove one with remove_agent first`.

Other refusals (messages in English, returned as a tool error):

- name taken by an existing agent: `an agent named "X" already exists`;
- name taken by an open request (of anyone in the project): `an agent named "X" is already waiting for approval`;
- a tool beyond the lead's: `you can only give tools you have yourself: shell` (the list of the extra ones);
- unknown model: `unknown model: X`.

### `remove_agent`

Field: `name`. Conditions:

- the agent exists in the project and has `created_by` = the calling lead; otherwise `you can only remove agents you added`;
- it is still directly under the lead (not detached and the user did not move it under another agent); otherwise `"X" is not on your team`;
- it has no assigned tasks that are not Done; otherwise `"X" still has open tasks: T-12, T-15`;
- it has no team of its own and is not a reviewer for anyone (the user could have linked it that way from the canvas); otherwise
  `"X" has its own team or reviews someone; ask the user to change it`.

Effect, without approval (nothing is lost): `ParentID = nil`, `Detached = true`; it stays on the canvas, unlinked, with its
history. Response: `"X" removed from your team (kept on the canvas, detached).`

## Store

Migration 015:

```sql
-- agents added by a lead and the approval requests for them
ALTER TABLE agents ADD COLUMN created_by INTEGER REFERENCES agents(id) ON DELETE SET NULL;

CREATE TABLE agent_requests (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  lead_id     INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  run_id      TEXT NOT NULL DEFAULT '',
  spec        TEXT NOT NULL,   -- JSON: name, role, instructions, background, doneDef, model, tools
  reason      TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'approved', 'dismissed')),
  agent_id    INTEGER REFERENCES agents(id) ON DELETE SET NULL, -- the agent created at approval
  created_at  TEXT NOT NULL,
  closed_at   TEXT
);
CREATE INDEX agent_requests_project ON agent_requests(project_id, status);
```

`created_by` NULL = created by the user or by the wizard. `Agent` gets `CreatedBy *int64` (also in the columns read).

`store.AgentRequest{ID, ProjectID, LeadID int64; TaskID *int64; RunID string; Spec NewAgentSpec; Reason, Status string;
AgentID *int64; CreatedAt time.Time; ClosedAt *time.Time}`.

Functions: `CreateAgentRequest(*AgentRequest) error`, `GetAgentRequest(id)`, `ListOpenAgentRequests(projectID)`
(by id, non-nil), `CountOpenAgentRequests(projectID)`, `CloseAgentRequest(id, status string, agentID *int64) error`
(only from `open`; otherwise `ErrConflict`), `CountAddedBy(leadID) (int, error)` (agents still directly under the lead + open requests).

## Team

New file `internal/team/agents.go`:

- `ValidateNewAgent(spec, lead store.Agent) (NewAgentSpec, error)`: trim, lengths, model, tools (and the subset).
  `web/api_agents.go` uses the same length/model/tools checks (without the subset rule).
- `AddAgent(c mcp.Caller, in mcp.AddAgentInput) (string, error)`: validation, limit, name; then direct creation or request.
- `RemoveAgent(c mcp.Caller, name string) (string, error)`.
- `ApproveAgentRequest(id)`, `DismissAgentRequest(id)`: from the UI.

All under `t.work`, like `AskUser`. After any change:

- `t.LinksChanged(projectID)` (recomputes the roles, Kick);
- SSE events `agent` (agent created or detached) and `agent_request` (new or closed request).

**Approval:** re-validates everything (in the meantime the name may have been taken, the limit may have filled up, the lead may have lost
a tool or the role); on error (`team.AgentRequestError`) the request stays open and the UI shows the error (409). On success: `CreateAgent` +
`CloseAgentRequest(approved, &id)` in the same transaction.

**The message to the lead**: a note in its thread (`t.note(..., delivered=false)`, then Kick), NOT through
`addUserMessage`: a message authored by the user would make the next run look like it started from the chat, and the lead could
add directly, without approval.

- `The user approved your request. ` + the same text as for direct creation (`addedText`: `Agent "X" added to your team.
  Give it work with create_task.`, or, in a project with stages, the hint that the user must add it to
  a stage).
- `The user dismissed your request to add "X". Continue with your current team.`

**The task's history:** if `c.TaskID != 0`, in `task_events`: `Requested agent "X"`, `Added agent "X"`,
`Removed agent "X"` (actor = the lead); on approval/dismissal `Approved agent "X"` / `Dismissed agent "X"` (actor "You").

## Prompt

`internal/prompt`: for the agents with `add_agent` (leads and roots), a new paragraph in the system prompt:

> You can grow your team with add_agent: only when no current member fits part of the work, or when you have
> independent sub-tasks to run in parallel. Check your team first. A new agent starts working when you give it a task
> with create_task. When an agent you added has no more work, remove it with remove_agent.

The prompt of leads and roots changes, so their hash does: at the next run each starts a new Claude session
(the existing behavior on any prompt change).

## Web

- `GET /api/projects/{id}`: `agentRequests []AgentRequestView` (request + the lead's name); the project card gets
  `agentRequests int` (counted in "Needs you", like `accessRequests`).
- `POST /api/agent-requests/{id}/approve`, `POST /api/agent-requests/{id}/dismiss`: 204; 404 if it does not exist; 409 if
  it is no longer open or the re-validation fails (the error message in the body).
- `agentView` gets `createdBy *int64`.

## UI

- **"Needs you"** (the project's strip, next to the access requests): a card `<Lead> wants to add <Name>` with the role, the model,
  the tools, the reason, the collapsed instructions (Show more) and **Approve** / **Dismiss**. The error from approve shows up
  as a toast, the card stays.
- **The agent's panel:** the line `Added by <Lead>` at the top, on agents with `createdBy`. **Canvas:** the same text as a
  tooltip (`<title>`) on the node; the node's lines stay as they are.
- No other changes: the added agents are edited, moved, linked and deleted like any others.

## Tests

- store: migration 015 (user_version 15), `created_by`, `agent_requests` CRUD, `CloseAgentRequest` only from open,
  `CountAddedBy`.
- team:
  - direct creation with autonomy; direct creation from a chat run; a request with neither;
  - approve (agent created under the lead, in its folder, `created_by`, message to the lead) and a re-validation that fails;
  - dismiss (message to the lead);
  - refusals: a tool beyond the lead's, the limit of 6 (including open requests), duplicate name (agent and request);
  - remove_agent: only its own agents, refusal with open tasks, refusal with team/reviewer, detaching;
  - the events in `task_events`.
- mcp: `add_agent` / `remove_agent` for leads and roots, not for workers with a lead; a root without a team also gets
  `create_task` / `list_tasks`, but not `accept_task` / `send_back`.
- team: a root without a team adds an agent (directly) and creates a task for it in the same run (the same `Caller`).
- web: approve / dismiss (204, 404, 409).
- UI: `node --check` on `.mjs` copies; headless Chrome screenshots through CDP for the card in "Needs you" and
  the label on the canvas.
- `go vet ./...`, `go build -race ./cmd/foreman`, `go test ./...`, cross-compile darwin/arm64 and windows.

## CLAUDE.md

In the Status section: `Done (lead adds agents, spec in docs/superpowers/specs/2026-10-06-foreman-lead-adds-agents-design.md):
MCP tools add_agent / remove_agent for leads and roots (including without a team); the agent goes under the lead, with tools from the lead's own, max 6
added; directly with Full autonomy or at the user's request from the chat, otherwise approval in "Needs you"; remove = detach.`
