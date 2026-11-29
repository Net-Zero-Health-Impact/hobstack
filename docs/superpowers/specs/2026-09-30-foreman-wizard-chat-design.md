# Foreman: chat with Foreman in the wizard, after the analysis

Date: 2026-09-30
Status: design approved in chat.

## Goal

At step 3 of the wizard (the proposal), the user talks to the AI, named like the app ("Foreman"), to
change the proposal: new or removed agents, renames, instructions, context. It works in both wizards: "New project
with AI" and "Set up agents with AI" (folder mode).

## Decisions (from brainstorming)

- **Applying:** Foreman updates the whole proposal directly; the form is rebuilt, the changed parts are highlighted
  for a few seconds; an **Undo** button brings back the previous version.
- **Manual edits** from the form are sent with every message; Foreman builds on them.
- **Both wizards.** In folder mode its own rules stay (only new agents, existing leads allowed).
- **Layout:** a "Foreman" panel on the right (sticky), the proposal on the left; on a narrow screen, below the proposal.
- **Tools:** Foreman may keep the tools the user already checked in the current proposal, but cannot add
  `shell` or `web` on its own (as in the analysis).
- **The name** "Foreman" comes from `config.AppName` (through `/api/info`), capitalized.

## Backend (`internal/setup`, `internal/web`)

### The session

`Session` gets:
- `claudeSession string` (private): the analyst's Claude session id (`runner.Outcome.SessionID` at the end of the analysis,
  updated after each chat run);
- `Chat []ChatMessage` (JSON `chat`): `{role: "user"|"foreman"|"event", text, at}`;
- `Busy bool` (JSON `busy`) and `ChatRunID string` (JSON `chatRunId`): a chat run in progress;
- `Version int` (JSON `version`): grows with each new proposal or Undo;
- `history []*Proposal` (private, maximum 20): the previous versions, for Undo;
- `chatTools map[string][]string` (private): the tools allowed per agent in the current chat run.

### `Chat(id, message string, current Proposal) (Session, error)`

- The session must be `ready` (a proposal exists), with a non-empty `claudeSession`, and not `Busy`
  (otherwise `ErrBusy` -> 409 "Foreman is still working").
- `message`: required, maximum 4000 characters.
- `current` is validated as at creation (`ValidateProposal(&current, false, existing)`; in folder mode with the existing
  names) and becomes `s.Proposal`; the previous version goes into `history`.
- `chatTools` = for each agent in `current`, its tools (lowercase name -> list).
- It starts a run of the analyst: the same arguments as the analysis (read-only, `--permission-mode dontAsk`,
  `--setting-sources user`, deny on write, MCP only with `propose_setup`, the same system prompt, in folder mode with its
  paragraph too; the same `--add-dir`), plus `--resume <claudeSession>`, a new MCP token, the analysis cwd (the first
  folder, the analyzed folder, or the SAME temporary folder of the analysis: Claude keeps sessions per cwd, so `--resume`
  from another folder does not find the session). The temporary folder is no longer deleted at the end of the analysis, but at Dismiss and at
  the 24h cleanup.
- The turn message (`chatTurn`):
  ```
  The user is reviewing your proposal and asks for a change.
  Current proposal (with the user's own edits; build on it, do not revert them):
  <JSON-ul propunerii curente>
  User: <mesaj>
  If this changes the proposal, call propose_setup once with the WHOLE updated proposal, then reply in one or two
  sentences with what you changed. If it is only a question, answer it without calling propose_setup.
  Do not add the shell or web tools yourself; keep the tools the user already chose.
  ```
- `Chat` adds `{role:"user", text}` to `Chat`, sets `Busy`, `ChatRunID` and returns the session.

### `propose_setup` during the chat

- It accepts the proposal when the session is `running` (analysis) OR `Busy` (chat).
- In chat: `ValidateProposal(&p, false, existing)` (without strictTools), then for each agent: any tool other than
  `write`/`git` must be in `chatTools` for that agent (otherwise an error to the analyst:
  "you may not add the shell or web tools (X: shell); the user adds them"). Then `CheckFolderPaths` /
  `CheckFolderProposal` as in the analysis (in folder mode, the empty name is filled in as now).
- The new proposal replaces `s.Proposal`, `Version++`, and `changed = true` for the current run.

### The end of a chat run

`finish` tells the chat run (`o.RunID == s.ChatRunID`) apart from the analysis:
- `Busy=false`, `ChatRunID=""`, the MCP token deleted;
- `claudeSession` = `o.SessionID` (if non-empty);
- in `Chat`: `{role:"foreman", text: o.Result}` (or, on failure, `{role:"event", text:"Foreman failed: <error>"}`;
  on stop, `{role:"event", text:"Stopped."}`);
- if the run did NOT change the proposal, the version put in `history` at the start is removed (Undo stays on the previous
  real change);
- the session status stays `ready`.

### Undo

`Undo(id) (Session, error)`: when not `Busy` and `history` is non-empty: `s.Proposal = pop(history)`, `Version++`,
`Chat += {role:"event", text:"Undid the last change."}`. Otherwise 409.

### Routes

- `POST /api/setup/{id}/chat {message, proposal}` -> 202 the session (400 validation, 404, 409 busy/not ready).
- `POST /api/setup/{id}/undo` -> 200 the session (404, 409).
- `POST /api/setup/{id}/stop` also stops the chat run, if `Busy`.
- `GET /api/setup/{id}` includes `chat`, `busy`, `chatRunId`, `version`.

## UI (`setup.js`, step 3)

- The review page becomes two columns: the proposal (left) and the **"<AppName>"** panel (right, sticky, the height of the
  screen); under ~1000px the panel goes below the proposal.
- The panel: a start message (in folder mode it mentions that the existing team does not change), the conversation (user on the right,
  Foreman on the left, events centered/discreet), the input field (Enter sends, Shift+Enter new line) and **Send**.
- On send: the current proposal is collected from the form (the same collection as at Create / Add agents),
  `POST chat`, then the live activity from `/api/runs/{chatRunId}/events` (liveRenderer) under "Foreman is working…";
  the field is blocked.
- At the end (`app_done`): `GET /api/setup/{id}`; if `version` grew, the form is rebuilt from the new proposal,
  the new or changed agents (by name and fields) get an amber outline for a few seconds and the page goes to the first one;
  in the chat the answer appears and, if the proposal changed, an **Undo** button on that message (only on the last one).
- **Undo:** `POST undo`, the form is rebuilt.
- The chat state (the conversation) comes from the session, so when `#/setup/<id>` is reopened it appears again; a chat
  run in progress resumes live.
- The name from `/api/info` (`name`), capitalized.

## Edge cases

- Server restarted: the session no longer exists (today's error on load).
- Failed chat run: error message in the chat; the proposal unchanged.
- Foreman proposes an invalid proposal: it gets the error through MCP and corrects it (as in the analysis).
- A message sent while Foreman works: the button is blocked; the API returns 409.
- The user edits the form while Foreman works: at the end, if Foreman changed the proposal, the form is
  rebuilt from its version (which starts from what was sent); edits made in the meantime are lost — the fields are
  blocked while Foreman works, so that this does not happen.

## Tests

- setup: Chat starts a run with `--resume <sid>`, with the current proposal in the turn; 409 when busy / without a session;
  propose in chat updates the version; a new shell tool refused, a kept shell accepted; a run without changes does not leave an
  empty Undo; Undo; a chat finish does not change the status; folder mode.
- web: the chat/undo routes (codes, JSON).
- Browser (CDP + fake claude): message "add a QA agent" -> new agent highlighted, answer in chat, Undo removes it;
  manual edit sent and kept.

## Out of scope

- Chat after the project is created (with the existing team).
- Keeping the conversation after a restart.
- Token-by-token streaming of the answer (the live activity and the final answer are shown).
