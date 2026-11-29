# Foreman: linked projects (agents talk across projects)

Date: 2026-10-06
Status: design approved in chat.

## Goal

The user links two projects (e.g. *Frontend* and *Backend*). Their agents can then:

- **ask questions** of the linked project ("what format does the /users response have?") and get the answer back;
- **request work** from the linked project ("add the /export endpoint"): it becomes a task on the other project's board, and
  the result goes back to the one who asked.

The other project is a black box: every request reaches its **root**, which decides on its own (answers, breaks it into
tasks for its team). The target project's hierarchy, stages, reviewers and rules stay unchanged.

Out of scope: automatic notifications between projects, directed links, direct conversations with agents other than the
root, viewing the other project's board.

## Links

- Undirected: if *Frontend* is linked with *Backend*, each can send the other questions and requests.
- Only the user creates and deletes them, from the UI. Agents cannot link projects.
- A project is not linked with itself; a pair exists only once (regardless of order).

## Who is allowed

| MCP tool | who gets it | what it does |
|---|---|---|
| `list_linked_projects` | any agent of a project with at least one link | the linked projects: name, goal, root |
| `ask_project(project, question)` | any agent of a project with links | a question to the linked project's root |
| `reply_to_project(request, answer)` | the roots | answers a received question (`Q-7`) |
| `request_project_work(project, title, description)` | the leads and the roots (`CanAddAgents`) | requests work from the linked project |
| `report_done` | additionally: the root, in a run on a task that came from another project | delivers the result back |

The rules are checked in the application, from the database (the link exists, the role, the limits), not from the run's flags;
the flags in `mcp.Caller` only decide which tools are listed.

"The target project's root" = the first root in `store.ListAgents` (the roots come first, in the order they were added).
Without a root (all agents unattached): `"Backend" has no root agent to receive it`.

The project name in tools: the exact name, case-insensitive. An unlinked or
nonexistent project: `"X" is not a linked project. Linked projects: A, B` (or `This project has no linked projects`).

## Questions (`kind = question`)

1. `ask_project` validates: the link exists; the question 1..2000 characters; the agent has fewer than **3 open questions**
   sent to other projects; the anti-loop rule (below).
2. The request is created (`status = open`) and an undelivered note to the target root:
   `Question from Frontend (Rook) [Q-7]: <the question>\nAnswer it with reply_to_project(request: "Q-7", answer).`
   The note has `messages.request_id = 7`.
3. Reply to the asker: `Question sent to Backend as Q-7. The answer arrives as a message; continue meanwhile.`
   If the target project is paused, additionally: ` Backend is paused: it answers when the user starts it.`
4. `reply_to_project(request, answer)`: `request` accepts `Q-7` or `7`. Only the target project's root, only on an
   `open` question addressed to its project; answer 1..3800 characters (it fits whole in the note). The request becomes `answered`, and the one who
   asked gets an undelivered note (it wakes them): `Answer from Backend to Q-7: <answer>`.
5. **Anti-loop:** a run in which at least one note with a question received from another project was delivered cannot call
   `ask_project`: `you are answering a question from another project; answer with what you know, or say you don't know`.
   It is kept in memory on the active run (like `request` from `activeRun`), from the `messages.request_id` of the delivered notes.
6. On pause, the note waits (on pause only the agents the user wrote to run), like any note.
7. **The end of the run that received the question:** the active run keeps the ids of the delivered questions
   (`activeRun.questions`). When it ends (however it ends), every question still `open` (the root did not
   call `reply_to_project`) gets the run's final text as its answer (trimmed, cut at 3800 characters), exactly
   as through `reply_to_project` (`answered`, note `Answer from Backend to Q-7: <text>`). Without a final text (e.g. a failed
   run), the question becomes `closed`, with the note `Q-7 to Backend was closed: its root did not answer.` Questions
   already answered through the tool are not touched. This way no question stays open forever.
8. The limit error lists the open questions:
   `you already have 3 open questions to other projects (Q-4, Q-7, Q-9); wait for the answers`.

## Work requests (`kind = work`)

1. `request_project_work` validates: the link exists; the agent is a lead or a root (from the DB); title 1..200,
   description up to 10000 characters.
2. **Direct** if the requester's run started from a real user message in the chat
   (`t.requestOf(c.AgentID, c.RunID)`; answers to `ask_user` do not count, see `messages.reply`). Full autonomy
   does NOT bypass approval. Otherwise the request is `pending` and appears in "Needs you" **at the target project**.
3. Reply to the requester:
   - direct: `Backend got your request as W-3 (task T-12). You will get its report as a message.`
   - with approval: `Request W-3 sent to Backend; the user approves it first. You will get a message either way.`
4. **Approve** (or direct creation): in the target project an ordinary task assigned to the root is created, with
   `tasks.request_id`, the request's title and description (the description gets at the end
   `\n\nRequested by Frontend (Lead) as W-3.`). The task's history: the `created` step with the text
   `Requested by Frontend (Lead)` (actor = the source project's name; the same for the `assigned` step). The target root gets
   the note `T-12 requested by Frontend (Lead): <title>. When it is done, call report_done on it.` The request becomes `approved`, `to_task` = the task.
   The requester gets a note: `Backend accepted W-3 (task T-12 there).` (only on approval; for a direct one the tool's
   reply is enough).
5. **Dismiss:** the request becomes `dismissed`; the note to the requester: `The user dismissed your request W-3 to Backend.`
6. **Delivery:** the target root, in a run on that task, calls `report_done(summary)` (it has the tool even without a lead,
   `Caller.FromRequest`). If the root has a reviewer, the task (with `result = summary`) goes through review like any
   report (`toReview`): the tool's reply is `T-12 is in Review. Rhea will check it; the report goes back to
   Frontend when it is accepted.`, and the delivery below happens when the task reaches Done, from `afterDone`
   (after the reviewer the user decides, or automatic Done in Full autonomy). Without a reviewer, the task goes straight to
   Done (there is no lead above), the request becomes `done` with
   `answer = summary`, and the requester gets an undelivered note:
   `Backend finished W-3: <summary>` (plus ` (your task T-4)` if the request came from a run on a task).
   The root's sub-tasks go as usual; the root reports when it has them done.
7. The target task follows the target project's rules (stages, pause, max parallel). On pause it stays in Queued.

## Lifecycle on deletions

- **You delete the link:** the `open` questions between the two projects become `closed` (note to the asker:
  `Q-7 to Backend was closed: the projects are no longer linked.`); the `pending` requests become `dismissed` (a similar
  note). The `approved` requests continue on their way: the result still gets back.
- **You delete a project:** before deletion, the same notes for the open requests in which the project is the target;
  its links and requests disappear (cascade).
- **The agent who asked was deleted:** `from_agent` becomes NULL; the result stays only in the request's history.

## Store

Migration 017:

```sql
-- links between projects and the requests between them
CREATE TABLE project_links (
  id         INTEGER PRIMARY KEY,
  project_a  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE, -- always the smaller id
  project_b  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  UNIQUE (project_a, project_b),
  CHECK (project_a < project_b)
);

CREATE TABLE project_requests (
  id           INTEGER PRIMARY KEY,
  kind         TEXT NOT NULL CHECK (kind IN ('question', 'work')),
  from_project INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  from_agent   INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  from_task    INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  to_project   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title        TEXT NOT NULL DEFAULT '',  -- work only
  text         TEXT NOT NULL,             -- the question or the description
  status       TEXT NOT NULL CHECK (status IN ('open', 'answered', 'closed', 'pending', 'approved', 'done', 'dismissed')),
  answer       TEXT NOT NULL DEFAULT '',  -- the answer or the report
  to_task      INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  created_at   TEXT NOT NULL,
  closed_at    TEXT
);
CREATE INDEX project_requests_to ON project_requests(to_project, status);
CREATE INDEX project_requests_from ON project_requests(from_agent, kind, status);

ALTER TABLE tasks ADD COLUMN request_id INTEGER REFERENCES project_requests(id) ON DELETE SET NULL;
ALTER TABLE messages ADD COLUMN request_id INTEGER REFERENCES project_requests(id) ON DELETE SET NULL;
```

The displayed reference: `Q-<id>` for questions, `W-<id>` for work requests (the same sequence of ids).

## MCP

`mcp.Caller` gets `HasLinks bool` (the project has links), `IsRoot bool` and `FromRequest bool` (a run on a task with
`request_id`). `toolsFor`: `HasLinks` -> `list_linked_projects`, `ask_project`; `HasLinks && IsRoot` ->
`reply_to_project`; `HasLinks && CanAddAgents` -> `request_project_work`; `FromRequest` -> `report_done` (without duplicates).

## Prompt

For the agents of a project with links, a paragraph in "How you work":

> This project is linked with other projects. Use mcp__team__list_linked_projects to see them. To ask one of them
> something, use mcp__team__ask_project; the answer arrives later as a message. Only ask what your own team cannot
> answer.

Additionally, for leads and roots: `To have a linked project do work for you, use mcp__team__request_project_work.`
For roots: `Questions from linked projects arrive as messages with a reference like Q-7: answer each with
mcp__team__reply_to_project. Work requested by a linked project arrives as a task: when it is done, call
mcp__team__report_done on it.`

## Web

- `GET /api/projects/{id}/links` -> `[{projectId, name}]`; `POST /api/projects/{id}/links` `{projectId}` -> 201
  (400 for the same project, 404 nonexistent project, 409 link exists); `DELETE /api/projects/{id}/links/{other}`
  -> 204 (applies the lifecycle above).
- `GET /api/projects/{id}`: `links` (the list above) and `workRequests` (the `pending` requests to the project:
  `{id, ref, fromProject, fromAgent, title, text, createdAt}`); the project card: `workRequests` (count, in "Needs you").
- `POST /api/project-requests/{id}/approve`, `/dismiss` -> 204; 404; 409 if it is no longer `pending` or the link no longer
  exists.
- Tasks get `requestId` and `fromProject` (the source project's name) in JSON.

## UI

- **Project -> "Linked projects"** (next to Project instructions): the list of links (name, link to the project, Remove with
  confirmation) and a "Link a project" select with the unlinked projects.
- **"Needs you"** (the target project): a card `<Frontend> (<Lead>) asks for work: <title>` with the description (collapsed) and
  **Approve** / **Dismiss**; the error as a toast, the card stays.
- **Board:** on the task card the label `From <Frontend>`; in the modal, the history shows the `created` step.
- Questions and answers appear as notes in the chat of the two agents (no separate screen).

## Tests

- store: links (order, uniqueness, cascade), requests and state transitions, `request_id` on the task and the message.
- team: question -> answer (note to the asker); the limit of 3; anti-loop; target project on pause (the text);
  work request with approval and with Dismiss; a direct request from a chat run; an answer to `ask_user` does not make
  the request direct; Full autonomy does not make it direct; the root's `report_done` on the target task (Done, note to the one
  who asked); deleting the link and the project (the notes); refusals (unlinked, without a root, worker at
  `request_project_work`, non-root at `reply_to_project`).
- mcp: who gets which tool.
- web: links (201/400/404/409/204), approve/dismiss (204/404/409), the new fields in the detail.
- UI: `node --check`; screenshots through headless Chrome (CDP) for "Linked projects", the card in "Needs you" and
  the label on the board.
