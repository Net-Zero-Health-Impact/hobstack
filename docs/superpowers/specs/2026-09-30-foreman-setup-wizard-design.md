# Foreman: "New project with AI" wizard

Date: 2026-09-30
Status: design approved in chat.

## Goal

A new project can be made with the help of an AI:
- you choose a local folder (optional) and write what you want to do (optional, but required without a folder or with an empty folder);
- a Claude analyst reads the folder and proposes the project's name, goal and shared context, plus the team: the agents, the links between them and their prompts;
- you see the proposal, edit it and only then create the project.

## Decisions (from brainstorming)

- **After the analysis:** an editable preview, not direct creation and not a conversation.
- **Empty or missing folder:** the wizard also works from the description alone. The folder is resolved as now; empty means `~/Foreman/<slug>`.
- **The agents' details:** the AI fills in everything (name, role, model, "What it takes", lead, reviewer, background, instructions, definition of done). The proposed tools can only be `write` and `git`; `shell` and `web` are ticked by the user in the preview.
- **The structured result:** comes through an MCP tool `propose_setup` on the existing MCP server, validated at the call. We do not parse JSON from text.

## The UI flow

The Projects page gets the "New project with AI" card (route `#/setup`). The "New project" card stays the classic form.

**Step 1, the choice:**
- `Folder` (optional), with the "Choose..." button (the same native dialog as in the project form);
- `What do you want to do?` (textarea, at most 4000 characters);
- `Analyst model`: a select with the models from `/api/info`, default `sonnet`;
- the **Analyze** button.

**Step 2, the analysis:**
- the run's live output, shown with `liveRenderer` from `live.js`: texts and tools, as in chat;
- the **Stop** button.

**Step 3, the proposal:**
- editable fields: Name, Goal, Shared context;
- the text "Why this team", written by the AI, read-only;
- one card per proposed agent:
  - an "Include" checkbox (ticked by default);
  - Name, Role, Model, "What it takes", "Reports to" (You + the included agents), "Checked by" (nobody + the included agents);
  - the tools as ticks;
  - background, instructions and definition of done in a `<details>` "Prompt";
- a preview of the graph, read-only: the indented tree "You → Lead → ...", redrawn on every change;
- the buttons **Back** (to step 1, keeping the fields) and **Create project**.

An unticked agent disappears from the others' selects. Those that had it as lead move to its lead (or to You), and its reviewer becomes "nobody", the same rule as for deletion.

After creation, navigation goes to `#/p/<id>/echipa`.

## Backend

### The `internal/setup` package

`Manager` keeps the setup sessions in memory (`map[id]*Session`, with a mutex). There is no table in the DB: a session is lost on restart, which is acceptable.

```go
type Session struct {
    ID          string    // random, 16 hex
    RunID       string
    Workdir     string    // as given (may be empty)
    Description string
    Status      string    // "running", "ready", "failed", "stopped"
    Proposal    *Proposal // set by propose_setup
    Error       string
    CreatedAt   time.Time
}

type Proposal struct {
    Name      string          `json:"name"`
    Goal      string          `json:"goal"`
    Context   string          `json:"context"`
    Rationale string          `json:"rationale"`
    Agents    []ProposedAgent `json:"agents"`
}

type ProposedAgent struct {
    Name             string   `json:"name"`
    Role             string   `json:"role"`
    Model            string   `json:"model"`
    Responsibilities string   `json:"responsibilities"`
    ReportsTo        string   `json:"reportsTo"`  // the lead's name; "" = the user
    ReviewedBy       string   `json:"reviewedBy"` // the reviewer's name; "" = nobody
    Background       string   `json:"background"`
    Instructions     string   `json:"instructions"`
    DoneDef          string   `json:"doneDef"`
    Tools            []string `json:"tools"`
}
```

**`Start(workdir, description, model)`:**
- validations:
  - the description and the folder cannot both be empty;
  - the model must be `models.Valid`;
  - if the folder is given, it must exist and be a directory (otherwise 400 "the folder does not exist"). The wizard does not create the folder at analysis time, only at creation;
- the run's cwd is the given folder, and without a folder it is `~/.foreman/setup/<id>` (created empty and deleted when the session ends);
- it starts the run through `runner.Manager` with the key `setup-<id>`.

**The arguments of `claude`:**
- `-p <prompt>`, with the text from the Prompt section;
- `--output-format stream-json --verbose --model <m>`;
- `--append-system-prompt <system>`;
- `--setting-sources user`;
- `--settings`:
  - allow `Read`, `Glob`, `Grep`, `LS` and `mcp__foreman__propose_setup`;
  - deny `Write`, `Edit`, `MultiEdit`, `NotebookEdit`, `Bash`, `WebFetch`, `WebSearch`, `Agent`, `TaskCreate`, `TaskUpdate`, `TaskList`, `TaskGet`, `TodoWrite`;
- `--mcp-config` towards `/mcp/<token>` and `--strict-mcp-config`.

At the end (`onDone`):
- the run ends with a proposal: `ready`;
- the run ends without a proposal: `failed`, with "The AI proposed nothing. Try again.";
- the run fails: `failed`, with the error from `Outcome` (e.g. you are not logged in);
- the run is stopped: `stopped`.

The token is deleted at the end. Finished sessions older than 24h are deleted at the next `Start`.

**`Stop(id)`** stops the run, and **`Get(id)`** returns a copy of the session.

**`Propose(id, raw json.RawMessage)`** is called from MCP. It parses and validates with `ValidateProposal`. On error it returns the message (it reaches Claude as `isError`, and it corrects itself). On success it keeps the proposal and returns "Proposal received. You are done."

### `ValidateProposal(p *Proposal, strictTools bool) error`

Used both at MCP (`strictTools=true`) and at creation (`false`).

- **Limits:**
  - `name` 1-80 characters, after `TrimSpace`;
  - `goal` at most 4000;
  - `context` at most 20000;
  - `rationale` at most 4000;
  - agents: between 1 and 12.
- **Each agent:**
  - name 1-40 characters, unique (case-insensitive);
  - role at most 80, `responsibilities` at most 2000, background and instructions at most 10000 each, definition of done at most 4000.
- **Model:** an unknown one becomes `sonnet` (not an error).
- **Tools:**
  - duplicates are removed;
  - with `strictTools`, only `write` and `git` are allowed, and anything else is an error: "you can only propose the tools write and git";
  - without `strictTools`, anything from `prompt.ValidTools` is accepted.
- **Links:**
  - `reportsTo` and `reviewedBy` are names from the proposal or empty;
  - nobody is their own lead or their own reviewer;
  - the chain of leads does not form a cycle ("the link would create a cycle");
  - there is at least one root (an agent with empty `reportsTo`).

### MCP

**`Caller`:**
- gets the field `SetupID string`;
- a caller with `SetupID` sees in `tools/list` only `propose_setup`, without the team tools.

**`Backend`:**
- gets the method `ProposeSetup(c Caller, args json.RawMessage) (string, error)`;
- in `web`, `mcpBackend` composes two sources:
  - `Resolve` looks first in the setup tokens, then in the team's;
  - `ProposeSetup` goes to `setup.Manager`;
  - the other methods go to `team`, as now;
- `team` implements `ProposeSetup` returning an error, to satisfy the interface.

**The `propose_setup` tool:**
- the description: "Submits the project and team proposal. Call it once, at the end.";
- `inputSchema` is the JSON schema of `Proposal`:
  - required fields: `name`, `goal`, `context`, `agents`;
  - required fields for agents: `name`, `role`, `responsibilities`, `reportsTo`;
  - `tools` is an array with `enum ["write","git"]`.

### The analyst's prompt

System prompt (fixed):

> You are the team architect in Foreman. You read a project and propose a small team of Claude Code agents that will work on it.
>
> Rules:
> - Read only as much as you need: the folder structure, README, dependency and build files (package.json, composer.json, go.mod, Makefile etc.) and a few representative files. Do not read the whole repo.
> - Do not modify anything; you are not allowed to.
> - The team: 2-6 agents, usually a single root lead (empty reportsTo) who splits the work; add a reviewer only if the project really needs one.
> - For each agent write: role, "What it takes" (the types of tasks), background (what it knows about this project), instructions (how it works, what it does not do), definition of done.
> - The shared context: the stack, the build/test/run commands, the conventions and the structure, briefly.
> - Write in the language of the user's description (default Romanian, without diacritics).
> - At the end call propose_setup once with the whole proposal.

The turn message:
- `Folder: <path>`, or `There is no folder yet: the project is new.`;
- `What the user wants: <description>`, or `The user described nothing; infer from the code.`

### API

| Route | What it does |
|---|---|
| `POST /api/setup` | `{workdir, description, model}` → 201 with `{id, runId}`; 400 on validations |
| `GET /api/setup/{id}` | the session (`status`, `runId`, `proposal`, `error`); 404 if it does not exist |
| `POST /api/setup/{id}/stop` | 202 |
| `POST /api/projects/setup` | `{workdir, proposal}` → 201 with the created project |

When the session changes (`ready`, `failed`, `stopped`), the UI learns from the run SSE's `app_done` event, then does `GET /api/setup/{id}`.

**`POST /api/projects/setup`:**
- `ValidateProposal(p, false)` only on the agents sent (the UI sends only the included agents);
- the folder is resolved with `resolveWorkdir`, as for `POST /api/projects`;
- `store.CreateProjectWithTeam(p *Project, agents []Agent, links)` does in a single transaction:
  - the project, without the default "Lead";
  - the agents in the order from the proposal;
  - then `parent_id` and `reviewer_id` by name;
- on any error nothing is created;
- the `project` event is published as for normal creation.

## Errors

- Analyst without `propose_setup`: `failed`, with "The AI proposed nothing. Try again."; the UI shows the **Try again** button, which restarts with the same fields.
- CLI missing or not logged in, or network down: the message from `Outcome.Error` or `Result`, as for agents.
- The given folder does not exist: 400 at `POST /api/setup`.
- A project name that already exists is not an error (project names are not unique).
- A duplicate agent name after editing: 400 "an agent named X already exists in the project".

## Security

- The analyst has no write, shell or web tools; permissions come only from `--settings` (as for agents).
- The code in the folder is sent to Claude, as for any agent; choosing the folder is the consent.
- The new routes go through the existing guard (Host and Content-Type).

## Testing

- **setup:**
  - `ValidateProposal`: cycle, no root, duplicate name, nonexistent lead, forbidden tools with `strictTools`, unknown model → `sonnet`, limits;
  - `Manager` with the fake runner from the tests: proposal → `ready`; no proposal → `failed`; `Stop` → `stopped`.
- **mcp:** for a caller with `SetupID`, `tools/list` contains only `propose_setup`, and `tools/call` reaches `ProposeSetup`.
- **store:** `CreateProjectWithTeam` creates the links correctly and, on a cycle, creates nothing.
- **web:**
  - `POST /api/setup` with validations (both empty, nonexistent folder, invalid model);
  - `POST /api/projects/setup` (201 and the project's details with links; 400 with nothing created).
- **UI:** `node --check`, plus screenshots and measurements through headless Chrome at 1440×900 and 1280×720 for the three steps. Step 3 is tested with a `ready` session injected through the fake runner, or with the real e2e.
- **real e2e (haiku):** the wizard on the `agentdash` folder itself, then "Create project" and checking the team on the canvas.

## Out of this slice

- "Propose new agents" for an existing project.
- Team templates and the library of agents.
- Setup sessions persistent after restart.
