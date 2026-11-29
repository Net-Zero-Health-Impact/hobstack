# Foreman: "Needs you" — the agents' questions to the user

Date: 2026-09-30
Status: design approved in chat.

## Problem

An agent with a lead (e.g. the sub-lead Beacon) that needs a decision from the user ("give me permission for Bash or
send me the test output") stops with the question in its message. The message stays in that agent's thread,
which the user does not watch: the tasks stay in review and nothing else happens.

## Goal

- Any agent can explicitly ask the user a question (MCP tool `ask_user`).
- Open questions are clearly visible: the "Needs you" strip on the project page, a badge on the card in Projects, a box in
  the agent's chat and a "?" mark on the agent (team strip and canvas).
- The answer reaches the agent as a message and wakes it up; a waiting task continues with the answer.

## Decisions (from brainstorming)

- **Detection:** explicit `ask_user` tool, not heuristics on text and not escalation through leads.
- **Where it appears:** strip on the project page + badge on the card in Projects + the agent's chat (and a mark on the agent).
- No browser notifications (out of scope).

## Backend

### Data

New table:

```sql
CREATE TABLE questions (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id    INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL, -- the task of the run that asked (NULL = no task)
  run_id      TEXT NOT NULL DEFAULT '',
  text        TEXT NOT NULL,
  options     TEXT NOT NULL DEFAULT '[]',                       -- JSON: proposed short answers
  answer      TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','answered','dismissed')),
  created_at  TEXT NOT NULL,
  closed_at   TEXT
);
CREATE INDEX questions_project ON questions(project_id, status);
```

`store.Question { ID, ProjectID, AgentID int64; TaskID *int64; RunID, Text string; Options []string; Answer, Status
string; CreatedAt time.Time; ClosedAt *time.Time }`. Functions: `AddQuestion`, `ListOpenQuestions(projectID)`,
`CountOpenQuestions(projectID)`, `GetQuestion(id)`, `CloseQuestion(id, status, answer)` (only from `open`, otherwise
`ErrConflict`), `HasOpenQuestionForRun(runID)`.

### The MCP tool `ask_user`

- Available to any agent of a team (not to the wizard's analyst).
- Arguments: `question` (required, at most 2000 characters), `options` (optional, 0-4 strings, each at most 60).
- Saves the question (agent, the run's task, run id), publishes the `question` event, writes in the agent's thread
  an event "Asked you: <question>".
- Returns: `Question sent to the user. Stop now; the answer will arrive as a message.`

### Prompt

In the "How you work" section of every agent this is added:
"If you need a decision, a permission or information that only the user can give, call mcp__team__ask_user with a
clear question (and short options if it is a choice), then stop. Do not guess, and do not just end your message with
a question." For agents with a lead this is added: "Do not call report_done while you wait for the answer."

This changes the system prompt, so existing sessions start from scratch once (accepted).

### The task while waiting

In `recordOutcome` (internal/team/run.go): if the run ended without report_done, on a task still In progress
of the agent, and the run asked a question (`HasOpenQuestionForRun`), the task stays In progress (does not go to review),
and the note "T-3 is waiting for your answer" appears in the thread.

### The answer

`POST /api/questions/{id}/answer {text}` (text required) and `POST /api/questions/{id}/dismiss`:
- closes the question (409 if it is no longer open);
- sends the agent a message from the user (the same path as `UserMessage`, so it wakes it up and informs its
  lead as before):
  - answer: `Answer to your question "<shortened question>": <text>`
  - dismiss: `The user dismissed your question "<shortened question>" without answering. Decide yourself or ask differently.`
- if the question had a task and the task is still In progress with that agent, with no active run: the task goes to Queued
  (same agent), so the next run is on the task, with the answer in the notifications;
- publishes the `question` and `task` events.

### API

- `GET /api/projects/{id}` adds `questions` (open ones, oldest first).
- `GET /api/projects` adds `openQuestions` (count) on every card.

## UI

- **The "Needs you" strip** (workspace.js), above the tabs, only when open questions exist: for each one,
  avatar + "Agent · T-3", the text, the options as buttons (click = answer sent), an answer field + **Send** +
  **Dismiss**. It updates on the `question` SSE events (reload as with the other events).
- **The card in Projects:** amber badge "1 needs you" / "N need you" and an amber outline.
- **Chat:** if the selected agent has an open question, an amber box above the input field, with the same
  controls.
- **Mark on the agent:** amber "?" on the button in the team strip and on the node in the canvas.
- The question component is a single one (used in the strip and in the chat).

## Edge cases

- Deleted agent: its questions disappear (CASCADE).
- Task deleted or moved in the meantime: the answer arrives only as a message (task_id NULL or task in another state).
- Two simultaneous answers: the second gets 409.
- Project paused: the answer is saved as a message; the agent gets it when you start the team.
- An agent asks several questions: all appear; each answer is a separate message.

## Tests

- store: question CRUD, CloseQuestion only once, HasOpenQuestionForRun.
- mcp/team: `ask_user` in the tool list for agents, not for the analyst; length validation; the question saved
  with task and run.
- team: run without report_done after ask_user -> task stays In progress; answer -> task Queued + message; dismiss.
- prompt: the new text in "How you work".
- web: answer/dismiss (200, 409, 404), `questions` in the project, `openQuestions` on the card.
- Browser (CDP + a fake claude that calls ask_user): the strip, option buttons, answer, badge on the card, box in chat.

## Out of scope

- Browser notifications.
- Questions with attachments or structured answers (forms).
- A history of closed questions in the UI (they stay in the DB and in the agent's thread).
