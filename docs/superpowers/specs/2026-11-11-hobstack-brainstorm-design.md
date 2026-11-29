# Brainstorm: exchanging ideas with the team's agents

Date: 2026-11-11. Status: design approved in discussion, to be planned.

## Why

The user works on projects (the starting example: a game) where, before any task, they want to think through the
direction together with the agents: what gameplay, what upgrade tree, how we do multiplayer. Today the only place is the chat with
an agent, so they get a single perspective, mixed with work, and nothing stays organized.

Brainstorm is a place separate from the board: the user asks a question on a topic, each chosen agent answers from
their own perspective (an idea, a "wild" idea or a question), the user picks what they like, and what was picked stays as
information, lands in Files on the project or goes to the lead to make tasks.

It is not planning and it does not start work on its own.

## Goals

- Brainstorming topics per project, like channels; each with a description, participants, attachments and a thread.
- On each user message, each participant answers with a card from their own perspective.
- The agent can answer with an idea, a wild idea (marked visually different) or a question for the user.
- The user picks the ideas (Pick); the picked ones stay pinned at the top of the topic.
- Outputs: information only, a file in Files on the project, or sent to the lead to make tasks.
- The answers start from the real project: the code, the documents, the topic's description and the attachments.

## What it is not (non-goals)

- Agents do not discuss among themselves and do not read each other in the same round.
- It does not create tasks and does not modify files on its own; tasks appear only when the user sends to the lead.
- It is not a planner with steps defined by the user: the steps appear naturally, when agents ask before they propose.
- It has no special brainstorming personas ("wild card", "the critical player"): the team's agents take part.

## Anti-goal (a failure even if it works technically)

Generic, textbook answers, cut off from the project. The whole design of the prompt and the context is made to avoid this:
the agent starts from what it finds in the project and in the attachments, says what it is based on, and when it lacks something
important it asks instead of guessing.

## What the user decided

- Layout F from the sketches: topics on the left like channels, the thread in the middle; on each user message
  comes a row of cards, one from each participant; the picked ideas pinned at the top.
- The agents from the project's teams take part, with their role and context.
- Participants are chosen per topic (not per message); they can be changed later.
- A busy agent does not answer right away: the question waits until the agent has nothing left to work on (no active
  run, no task in the queue for it). Brainstorming does not interrupt or delay the work.
- Agents can ask the user questions instead of coming straight with an idea.
- The user can attach files and pictures to the topic.
- What was picked can: stay as information only, go into Files on the project, or be sent to the lead to turn into tasks.
- A waiting card has "Run now": the agent answers the brainstorm before the next task in the queue
  (it finishes what it is doing now, then runs the card). Without "Run now", the rule stays "when it has nothing left to work on".
- The agents' questions do NOT appear in "Needs you"; they stay in the Brainstorm tab.

## Behavior

### Topic

A topic has: a name (short, unique in the project), a free description written by the user (what they want, constraints:
"co-op, small server budget, Godot"), a list of participants (the project's agents, at least one), attachments
(files and pictures) and the thread of rounds. Topics can be archived (they disappear from the list, stay in the database).

### Round

1. The user writes a message in the topic (they can also attach files in the same step, as with tasks: button, drag & drop,
   Cmd+V with images, through paste.js).
2. A round is created with a "waiting" card for each participant. On the card: "Waiting, busy on T-42" when the agent
   is working, "Thinking…" when the brainstorming run is running.
3. When a participant has nothing left to work on, it receives a brainstorming run for its card (see Execution).
4. The agent answers with exactly one card: an idea, a wild idea or a question.
5. Question: the card shows the question with 2-5 options on buttons plus "Other" (free text), like Decide on tasks.
   The user's answer puts the card back to waiting for the same agent; on the next run the agent receives the
   answer and comes with the idea (or, rarely, with one more question; limit: max 2 questions per agent per round, after which
   the prompt asks it to propose with what it knows).
6. On an idea card: Pick / Unpick. "Pick" pins it in the "Picked" area at the head of the topic.
7. On a card one can ask for "Another idea" (the agent gives one more idea on the same message, without repeating what it gave).
8. On a waiting card: "Run now" (see Execution).
9. Stop on a brainstorming run (Stop on the agent or on the card) leaves the card "Stopped" with "Retry"; Reconcile does not
   restart it on its own (otherwise the agent, being free, would resume it immediately).

The user can write a new message before everyone has answered; the old round stays as it is, its cards still
waiting continue on their way.

### What the agent sees (the context)

- It runs in its own folder, with the project's other folders through --add-dir (like any run), read-only.
- It receives: the topic's name and description, the list of attachments (paths on disk, so it can read them, including the pictures),
  the ideas picked so far (in full), the titles of the unpicked ideas from earlier rounds (so it does not repeat them; F has
  no "Drop", so unpicked = all those without Pick), the user's answers to its own questions in the current
  round, all the questions and answers from earlier rounds, and the current message.
- It does not see the other agents' cards from the current round. It sees what it gave itself in the topic (so it does not repeat itself).
- The prompt asks it to: start from the project (read the relevant code and documents), say briefly what it is
  based on (files, attachments), speak from its role, ask when it lacks something that changes the idea, and
  mark as "wild" only the bold ideas, not all of them.

### Outputs

- "Just keep it": the default, nothing to do; the picked ideas stay in the topic.
- "Save to Files": writes a markdown with the topic's description and the picked ideas (title, author, text, what it is based on,
  plus the answers to relevant questions) in Files on the project (the project's files folder,
  `config.ProjectFilesDir`), under `brainstorm/<topic-name>.md`. Saving again overwrites it (it is a summary of the
  current state).
- "Send to lead": sends the chosen lead (by default the project's first root) a chat message from the
  user with the picked ideas and the request to turn them into tasks. Being a user message, the lead
  can start tasks just as from an ordinary chat (requestOf / start_task / create_task). The message has a link
  back to the topic. There is no other path to tasks.

## Execution (how it runs)

- A brainstorming run is a new type of run: without a task, read-only (the same tools as a chat run,
  prompt.ReadOnlyTools, without start_task), with a single specific MCP tool for answering with the card (for example
  `brainstorm_reply`: kind idea | wild | question, title, text, basis, options for question). If the run ends
  without calling the tool, the agent's final text becomes the idea-type card; a failed run leaves the card "Failed"
  with "Retry".
- The Claude session: separate from the agent's chat, one per (topic, agent), so brainstorming does not fill the agent's
  chat and the chat does not leak into brainstorming. "New chat" on the agent does not touch it.
- A single active run per agent stays the rule: a brainstorming run occupies the agent like any other run; Stop on the agent
  stops it (the card goes back to waiting).
- Priority in Reconcile: after all the others (decisions, tasks, undelivered notes). An agent receives a brainstorming run
  only if it is not active, has no Queued task assigned to it and has no undelivered notes.
- "Run now" marks the card as priority: when the agent becomes idle, its priority card starts before the
  next task in the queue (but after the decisions from step 0 of Reconcile and after the undelivered notes, which are
  short and unblock other agents). It does not stop the run in progress.
- Several waiting cards for the same agent: in order of creation (the priority ones first).
- A waiting card for an agent that was deleted or removed from the participants is closed as "Skipped".
- The cost of the runs goes into Stats like that of any run of the agent.

## Constraints

- Go + SQLite (new migration), embedded vanilla JS UI, live through SSE (the existing hub), like the rest of the app.
- Texts seen by the user and the prompts in English; code comments in Romanian.
- Attachments: the same limits as for task files (50 MB / file, 200 MB / request, max 50 per topic),
  written through staging + rename, read by the agent through --add-dir on their folder.

## Decisions I made (verifiable by the user)

- A new "Brainstorm" tab on the project, next to Board and Stats; route `#/p/<pid>/brainstorm[/<topic>]`.
- Brainstorming runs are read-only, like chat runs.
- The agent's questions have buttons + "Other", like Decide.
- A separate Claude session per (topic, agent).
- On pause (Stop team) brainstorming still works, like chat: it is requested directly by the user. An agent on pause
  with tasks in the queue is considered free (it is not working).
- Max 2 questions per agent per round.
- Stop on a brainstorming run = a "Stopped" card with Retry (it does not resume on its own).
- Detached agents can take part: brainstorming is not work. An agent that is deleted or removed from the participants
  closes its waiting cards as "Skipped".
- Full autonomy changes nothing here: agents can ask (brainstorming is started directly by the user).
- The Brainstorm tab has a badge with the number of unanswered agent questions (only on the tab, not in Needs you).
- "Save to Files" overwrites the same file; "Send to lead" is an ordinary chat message, not a new mechanism.
- Attachments live in the project's data folder (next to task-files), not in the code folders.

## Left to the builder

- The exact schema of the tables (topics, participants, rounds, cards, attachments, sessions) and their names.
- The name and exact shape of the reply MCP tool and of the endpoints.
- How the new type of run integrates into Reconcile / startRun / finish without duplicating the chat logic.
- The exact visual style, in the existing theme (cool slate, Figtree); wild ideas with a dotted purple border as in the sketches.
- The length limits for name, description, messages and cards.
