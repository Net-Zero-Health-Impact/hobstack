# Brainstorm Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The "Brainstorm" tab on a project: topics like channels, for each user message every participant answers with a card (idea, wild idea or question), the user picks, and what was picked stays, goes into Files or goes to the lead.

**Architecture:** New data in SQLite (migration 038, `internal/store/brainstorm.go`). A new kind of run in `internal/team`: a run with no task, read-only, with a separate Claude session per (topic, agent) and a single MCP tool, `brainstorm_reply`. Reconcile starts the cards only when the agent is free (or ahead of the queue, with "Run now"). API in `internal/web/api_brainstorm.go`, UI in `static/js/brainstorm.js`, live through the SSE event "brainstorm".

**Tech Stack:** Go, SQLite (modernc.org/sqlite), embedded vanilla JS, SSE (internal/events).

**Spec:** `docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md`

## Global Constraints

- Everything the user sees (UI, errors) and the prompts in English; code comments in Romanian.
- `go vet ./...` and `go build -race ./...` pass; cross-compile: `GOOS=windows go build ./cmd/hobstack`.
- JS: every modified file from static/ copied as .mjs and checked with `node --check`.
- Attachments: 50 MB / file, 200 MB / request (`readUploads`), max 50 per topic.
- A single active run per agent; brainstorming runs are read-only (`prompt.ReadOnlyTools`).
- The agents' questions do NOT appear in "Needs you"; only a badge on the Brainstorm tab.
- Max 2 questions per agent per round. Question: 2-5 options + "Other" in the UI.
- Full autonomy changes nothing in brainstorming.

## Review Focus

- An always-busy agent (a lead with a full queue): the card waits, but "Run now" starts it after the current run, ahead of the next task — test in Task 5.
- An agent removed from participants or deleted with a card waiting: the card becomes "skipped", it does not stay hanging — test in Task 5.
- A restart with a "running" card: it becomes "waiting" and starts again — test in Task 5.
- The agent ends the run without `brainstorm_reply` or calls it twice: the final text becomes an idea; the second call is refused — tests in Task 4.
- Stop on a brainstorming run: the card stays "stopped" and Reconcile does not restart it — test in Task 5.

---

### Task 1: Store — the tables and operations

**Files:**
- Create: `internal/store/migrations/038_brainstorm.sql`
- Create: `internal/store/brainstorm.go`
- Modify: `internal/store/accounts.go` (`SetProjectAccount`: also deletes the project's brainstorming sessions, in the same transaction)
- Modify: `internal/config/config.go` (`ProjectBrainstormDir`)
- Test: `internal/store/brainstorm_test.go`

**Interfaces:**
- Produces (store):
    - Constants: `CardWaiting="waiting"`, `CardRunning="running"`, `CardDone="done"`, `CardStopped="stopped"`, `CardFailed="failed"`, `CardSkipped="skipped"`; `CardIdea="idea"`, `CardWild="wild"`, `CardQuestion="question"`.
  - `type BrainstormTopic struct { ID, ProjectID int64; Name, Description string; Archived bool; Participants []int64; CreatedAt time.Time }` (json camelCase).
  - `type BrainstormRound struct { ID, TopicID int64; Text string; CreatedAt time.Time }`
  - `type BrainstormCard struct { ID, TopicID, RoundID, AgentID int64; Status, Kind, Title, Text, Basis string; Options []string; Answer string; Picked, Priority bool; FollowsID *int64; RunID, Error string; CreatedAt, UpdatedAt time.Time }`
  - `type BrainstormFile struct { ID, TopicID int64; Name, Stored, Mime string; Size int64; CreatedAt time.Time }`
    - `CreateTopic(t *BrainstormTopic) error` (ErrConflict on a duplicate name in the project), `UpdateTopic(t BrainstormTopic) error` (replaces the participants), `GetTopic(id int64) (BrainstormTopic, error)`, `ListTopics(projectID int64) ([]BrainstormTopic, error)`
    - `AddRound(r *BrainstormRound, agentIDs []int64) ([]BrainstormCard, error)` — the round + one waiting card per agent, in one transaction
    - `AddCard(c *BrainstormCard) error`, `GetCard(id int64) (BrainstormCard, error)`, `TopicRounds(topicID int64) ([]BrainstormRound, error)`, `TopicCards(topicID int64) ([]BrainstormCard, error)` (ordered by id)
  - `NextCard(agentID int64, priorityOnly bool) (BrainstormCard, bool, error)` — waiting, `priority DESC, id`
  - `SetCardState(id int64, status, runID, errText string) error`
    - `FinishCard(id int64, kind, title, text, basis string, options []string) error` — status done; ErrConflict if it is already done
    - `AnswerCard(id int64, answer string) error` — only a done question with no answer; otherwise ErrConflict
  - `SetCardPicked(id int64, picked bool) error`, `SetCardPriority(id int64, on bool) error`
  - `QuestionsAsked(roundID, agentID int64) (int, error)`
    - `OpenQuestions(projectID int64) (map[int64]int, error)` — topicID -> unanswered questions
    - `SkipOrphanCards(projectID int64) (int64, error)` — waiting/stopped/failed cards of agents that are no longer participants or are deleted -> skipped
  - `RequeueRunningCards() error` — running -> waiting (Recover)
  - `BrainstormSession(topicID, agentID int64) (sessionID, hash string, err error)`, `SetBrainstormSession(topicID, agentID int64, sessionID, hash string) error`
  - `AddTopicFile(f *BrainstormFile) error`, `ListTopicFiles(topicID int64) ([]BrainstormFile, error)`, `GetTopicFile(id int64) (BrainstormFile, error)`, `DeleteTopicFile(id int64) error`
    - `FindProjectFile(projectID int64, name string) (Attachment, error)` and `SetAttachmentSize(id, size int64) error` (for the "Save to Files" that overwrites)
- Produces (config): `ProjectBrainstormDir(root string, projectID int64) string` = `<root>/<pid>/brainstorm` (a topic's files in `<dir>/<topicID>/`).

- [ ] **Step 1: Write the failing tests** in `internal/store/brainstorm_test.go`:
    - `TestBrainstormTopicNameUnique`: two `CreateTopic` with the same name in the same project -> the second `errors.Is(err, ErrConflict)`; the same name in another project works.
    - `TestBrainstormRoundCards`: a topic with 2 participants, `AddRound` -> 2 `CardWaiting` cards; `NextCard(a, false)` returns `a`'s card; after `SetCardPriority` on a newer card, `NextCard(a, true)` returns the priority card.
    - `TestBrainstormAnswerOnce`: `FinishCard(q, CardQuestion, ...)`, `AnswerCard(q, "Yes")` works, the second `AnswerCard` -> ErrConflict; `OpenQuestions(pid)[topic] == 0` after the answer, `1` before.
    - `TestBrainstormSkipOrphans`: a waiting card of an agent removed from `Participants` -> after `SkipOrphanCards` status `CardSkipped`; a participant's card stays waiting.
    - `TestBrainstormSessionsResetOnAccount`: `SetBrainstormSession`, then `SetProjectAccount` with another account -> `BrainstormSession` returns an empty sessionID.
- [ ] **Step 2: Run** `go test ./internal/store -run Brainstorm` — Expected: FAIL (the types do not exist).
- [ ] **Step 3: Write `038_brainstorm.sql`**: the tables `brainstorm_topics` (UNIQUE(project_id, name), FK projects ON DELETE CASCADE), `brainstorm_participants` (PK topic_id, agent_id), `brainstorm_rounds`, `brainstorm_cards` (options as JSON text, follows_id NULL), `brainstorm_files`, `brainstorm_sessions` (PK topic_id, agent_id). Indexes on `brainstorm_cards(agent_id, status)` and `(topic_id)`.
- [ ] **Step 4: Implement** the functions from Interfaces in `internal/store/brainstorm.go` (the style of `library.go`: `jsonList`, `mustAffect`, `notFound`), plus the change in `SetProjectAccount` and `config.ProjectBrainstormDir`.
- [ ] **Step 5: Run** `go test ./internal/store` — Expected: PASS.
- [ ] **Step 6: Commit** `git commit -m "Brainstorm: store tables and queries"`

### Task 2: MCP — the brainstorm_reply tool

**Files:**
- Modify: `internal/mcp/server.go` (Caller, input, Backend, dispatch)
- Modify: `internal/mcp/tools.go` (tool + `toolsFor`)
- Test: `internal/mcp/server_test.go` (fakeBackend gets the method)

**Interfaces:**
- Produces:
    - `Caller.BrainstormCardID int64` — != 0 = a brainstorming run; `toolsFor` returns only `[]Tool{brainstormReplyTool}` (as for DraftID).
  - `type BrainstormReplyInput struct { Kind, Title, Text, Basis string; Options []string }`
  - `Backend.BrainstormReply(c Caller, in BrainstormReplyInput) (string, error)`
    - Tool `brainstorm_reply`, schema: `kind` (idea | wild | question, required), `title` (required, max 120), `text` (required: the idea or the question), `basis` (what it is based on: files, attachments, what it found in the project), `options` (array, only for question, 2-5). The description, in English, says: a single call per run, "wild" only for truly bold ideas, "question" only when the answer changes the idea.

- [ ] **Step 1: Write the failing test** `TestBrainstormToolsOnly`: `names(Caller{BrainstormCardID: 5, IsLead: true, CanAddAgents: true})` == `"brainstorm_reply"`; a `tools/call` with `{"kind":"question","title":"T","text":"Q?","options":["a","b"]}` reaches fakeBackend with `Options == []string{"a","b"}`.
- [ ] **Step 2: Run** `go test ./internal/mcp -run Brainstorm` — Expected: FAIL.
- [ ] **Step 3: Implement** the field, the type, the method in the interface, the tool, the branch in `toolsFor` and the `"brainstorm_reply"` case in dispatch (`argList` for options). `team.Team` does not compile yet: add the method in Task 4; until then `go build ./internal/mcp` is the check.
- [ ] **Step 4: Run** `go test ./internal/mcp` — Expected: PASS.
- [ ] **Step 5: Commit** together with Task 4 (the Backend interface requires the implementation from team for `go build ./...` to pass); if you run the tasks separately, add in this task a `BrainstormReply` stub in `internal/team/brainstorm.go` that returns `errors.New("not available")`.

### Task 3: Prompt — the brainstorming turn

**Files:**
- Create: `internal/prompt/brainstorm.go`
- Test: `internal/prompt/brainstorm_test.go`

**Interfaces:**
- Produces:
  - `type BrainstormIdea struct { Author, Kind, Title, Text, Basis string }`
  - `type BrainstormQA struct { Author, Question, Answer string }`
  - `type BrainstormContext struct { Topic, Description, Message string; Files []FileRef; Picked []BrainstormIdea; Unpicked []string; Own []BrainstormIdea; QA []BrainstormQA; QuestionsLeft int; Another bool }`
  - `func BrainstormTurn(c BrainstormContext) string`

The content of the turn (English), in order: that it is a brainstorming session on topic X, not work (do not modify files, do not start tasks, it may read the code and documents); the topic's description; the attachments (name + path, including pictures, "read them"); the picked ideas (in full); the titles not picked ("already proposed, not picked: do not repeat them"); what it proposed itself; the questions and answers; the current message. Then the rules: start from the project and attachments, answer from your role, say what you rely on in `basis`, ask only if the answer changes the idea, use `wild` only for bold ideas, answer with exactly one `brainstorm_reply` call. With `QuestionsLeft == 0`: "Do not ask more questions; propose with what you know." With `Another`: "Give a different idea from the ones you already gave."

- [ ] **Step 1: Write the failing test** `TestBrainstormTurn`: the turn contains the topic's name, the description, the message, the path of a file from `Files`, the title of an idea from `Picked`, `"brainstorm_reply"`; with `QuestionsLeft: 0` it contains `"Do not ask more questions"`, with `QuestionsLeft: 2` it does not; with `Another: true` it contains `"different idea"`.
- [ ] **Step 2: Run** `go test ./internal/prompt -run Brainstorm` — Expected: FAIL.
- [ ] **Step 3: Implement** `BrainstormTurn` (using `FilesBlock` if it fits the format).
- [ ] **Step 4: Run** `go test ./internal/prompt` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "Brainstorm: agent turn"`

### Task 4: Team — the brainstorming run (start, reply, end)

**Files:**
- Create: `internal/team/brainstorm.go`
- Modify: `internal/team/run.go` (`startRun` -> `startRunOpts`; `recordOutcome` branch for the card)
- Modify: `internal/team/team.go` (`activeRun.cardID`, `activeRun.topicID`)
- Test: `internal/team/brainstorm_test.go`

**Interfaces:**
- Consumes: Task 1 (store), Task 2 (`mcp.Caller.BrainstormCardID`, `mcp.BrainstormReplyInput`), Task 3 (`prompt.BrainstormTurn`).
- Produces:
    - `type runOpts struct { TaskID int64; Turn string; Card *store.BrainstormCard }`; `startRun(p, a, agents, taskID, turn)` stays and calls `startRunOpts(p, a, agents, runOpts{TaskID: taskID, Turn: turn})`.
    - `func (t *Team) brainstormRun(p store.Project, a store.Agent, agents []store.Agent, card store.BrainstormCard) error` — builds `prompt.BrainstormContext` from `TopicCards`/`TopicRounds`/`ListTopicFiles` (visibility: everyone's picked ideas; the titles not picked from earlier rounds; what the agent gave; the questions+answers from everyone's earlier rounds and, from the current round, only its own; `QuestionsLeft = 2 - QuestionsAsked`; `Another` = the card has an idea/wild sibling of the same agent in the same round), sets the card `running` and starts the run. Called with `t.work` held.
  - `func (t *Team) BrainstormReply(c mcp.Caller, in mcp.BrainstormReplyInput) (string, error)`
    - SSE event: `t.emit(projectID, "brainstorm", map[string]int64{"topicId": id})` on any card change.

Behavior in `startRunOpts` with `Card != nil`: tools `prompt.ReadOnlyTools(a.Tools)` (without the `prompt.ReadOnlyTurn` line); the agent's usual system prompt; hash = `prompt.Hash(home.Path + "\n" + system + "\nbrainstorm")`; resume from `BrainstormSession(topic, agent)` (not from `a.SessionID`); `--add-dir` also on `ProjectBrainstormDir`; Caller only with `ProjectID, AgentID, RunID, BrainstormCardID` (no lead flags); `activeRun{cardID, topicID}`.

`BrainstormReply`: refuses if the card is not `running` on this run ("You already answered this card."); kind in idea|wild|question; title 1-120 characters, text 1-4000, basis max 500; question requires 2-5 options of max 80 and `QuestionsAsked < 2` (otherwise "You already asked 2 questions in this round; propose an idea with what you know."); then `FinishCard` + emit.

`recordOutcome` with `ar.cardID != 0`: `FinishRun` + tokens as now; the session in `SetBrainstormSession` (not `SetSession`); no message in chat and no "Run failed" note in chat; the card: already done -> nothing; `RunStopped` -> `CardStopped`; `RunFailed` with `runner.IsAuthError` -> `CardWaiting` + the same pause path as `authFailed` (check that it works with taskID 0); other `RunFailed` -> `CardFailed` with the error; done with a non-empty `o.Result` -> `FinishCard(CardIdea, first line cut to 120, the whole text, "")`; done empty -> `CardFailed` "The agent gave no answer.".

- [ ] **Step 1: Write the failing tests** (the `setup` fixture from `fake_test.go`; a helper `topicWith(t, f, agents...) store.BrainstormTopic`):
    - `TestBrainstormRunIsReadOnlyAndSeparate`: after `AddRound` and `brainstormRun` for Rook: the last run's spec does not contain `--resume` even if `f.rook.SessionID` is set; `--settings` does not contain `Write`; the resolved token has `BrainstormCardID == card.ID`; the card is `running`.
    - `TestBrainstormReplyOnce`: `BrainstormReply` with idea -> card done, Kind idea; the second call -> error "already answered".
    - `TestBrainstormQuestionLimit`: two question cards already in the round for the agent -> `BrainstormReply` with question -> an error containing "2 questions".
    - `TestBrainstormFallbackToResult`: a run finished (`f.fs.finish`) with `Result: "Use rollback netcode\nbecause..."` with no reply -> card done, Kind idea, Title "Use rollback netcode"; the session from Outcome reaches `BrainstormSession`, not `agents.session_id`; no new message in the agent's chat.
    - `TestBrainstormStoppedRun`: finish with `Status: store.RunStopped` -> `CardStopped`.
- [ ] **Step 2: Run** `go test ./internal/team -run Brainstorm` — Expected: FAIL.
- [ ] **Step 3: Implement** `runOpts`/`startRunOpts`, the fields of `activeRun`, `brainstormRun`, `BrainstormReply`, the branch in `recordOutcome`.
- [ ] **Step 4: Run** `go test ./internal/team ./internal/mcp && go vet ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "Brainstorm: read-only runs with their own session and brainstorm_reply"`

### Task 5: Team — scheduling and the user's actions

**Files:**
- Modify: `internal/team/reconcile.go` (the brainstorming steps, `Recover`)
- Modify: `internal/team/brainstorm.go` (the actions)
- Modify: `internal/team/stop.go` (Stop on a card)
- Test: `internal/team/brainstorm_test.go`

**Interfaces:**
- Consumes: Task 4 (`brainstormRun`, `activeRun.cardID`).
- Produces (all take `t.work`, emit "brainstorm", then `Kick`):
    - `NewRound(topicID int64, text string) (store.BrainstormRound, []store.BrainstormCard, error)` — text 1-4000; non-archived topic; cards for the existing participants (not deleted)
    - `AnswerQuestion(cardID int64, answer string) error` — `AnswerCard` + a new waiting card, same agent and round, `FollowsID = cardID`
    - `AnotherIdea(cardID int64) error` — only on a done idea/wild; a new waiting card, same round and agent
    - `RunNow(cardID int64) error` — only waiting; `SetCardPriority(true)`
    - `StopCard(cardID int64) error` — running: `stopRun` on `ar.cardID == cardID` with userStop (the end makes it `CardStopped`); waiting: directly `CardStopped`
    - `RetryCard(cardID int64) error` — stopped/failed -> waiting
    - `PickCard(cardID int64, picked bool) error` — only a done idea/wild
    - `SendToLead(topicID, leadID int64) (store.Message, error)` — leadID must be a lead or root in the project; text: "From the brainstorm \"<topic>\": turn these picked ideas into tasks." + the list of picked ideas (title, author, text); through `UserMessage`, so it arrives as a request from chat. With no picked ideas: error "Pick at least one idea first.".
    - `BrainstormMarkdown(topicID int64) (name string, body []byte, err error)` — name `brainstorm-<slug>.md`; content: title, description, the picked ideas (title, author, wild marked, text, basis), questions + answers.

Reconcile (with "skip" = `t.isActive(a.ID) || full(a)`):
1. At the start (after reading the agents): `SkipOrphanCards(projectID)`.
2. After step 0 (decisions): for each non-skip agent with `NextCard(a, true)`: if it has undelivered notes -> `notifyRun`; otherwise `brainstormRun`.
3. After step 2 (notes): for each non-skip agent, with no unstopped Queued task assigned to it (`hasQueued`) and no undelivered notes: `NextCard(a, false)` -> `brainstormRun`.
4. The pause branch: after the user's notes, for each idle agent with no undelivered notes: `NextCard(a, false)` -> `brainstormRun` (without `full`).
Detached agents participate (no filtering by `Detached`). `Recover`: `RequeueRunningCards()`.

- [ ] **Step 1: Write the failing tests**:
    - `TestBrainstormWaitsForQueuedTask`: Rook has a Queued task and a waiting card -> after `Reconcile` the task runs (the spec has no `BrainstormCardID`), the card stays waiting; after the run's finish on the task (task moved to review) -> the next `Reconcile` starts the card.
    - `TestBrainstormRunNowBeforeQueue`: Rook runs a task and has another Queued; `RunNow(card)`; at finish -> the next run is the card's, not the queued task.
    - `TestBrainstormOnPausedTeam`: project paused, card waiting -> `Reconcile` starts the card.
    - `TestBrainstormStopStays`: card running, `StopCard`, finish with `RunStopped` -> `CardStopped`; `Reconcile` starts no new run for Rook; `RetryCard` -> the next `Reconcile` starts it.
    - `TestBrainstormRemovedParticipantSkipped`: Vera's waiting card, Vera removed from participants (`UpdateTopic`) -> after `Reconcile` the card is `CardSkipped`, no run for Vera.
    - `TestBrainstormRecoverRequeues`: card running, `Recover()` -> waiting.
    - `TestBrainstormAnswerFollowUp`: a done question card, `AnswerQuestion("Co-op")` -> a new waiting card with `FollowsID`, `OpenQuestions` drops to 0.
    - `TestBrainstormSendToLead`: two picked ideas -> `SendToLead(topic, lead)` adds a user message to the lead that contains both titles; `SendToLead` with a worker with no team -> error; with no picked ideas -> error "Pick at least one idea".
- [ ] **Step 2: Run** `go test ./internal/team -run Brainstorm` — Expected: FAIL.
- [ ] **Step 3: Implement** the steps in Reconcile, `Recover`, the actions and `BrainstormMarkdown`.
- [ ] **Step 4: Run** `go test -race ./internal/team` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "Brainstorm: scheduling when agents are free, Run now, stop, answers, send to lead"`

### Task 6: Web — the API

**Files:**
- Create: `internal/web/api_brainstorm.go`
- Modify: `internal/web/server.go` (the routes)
- Test: `internal/web/brainstorm_test.go`

**Interfaces:**
- Consumes: Task 1 (store), Task 5 (the actions in team).
- Produces (JSON camelCase):
  - `GET /api/projects/{id}/brainstorm` -> `{topics: [{id, name, description, archived, participants, openQuestions, waiting}], openQuestions: N}`
    - `POST /api/projects/{id}/brainstorm` `{name, description, participants: [ids]}` -> 201 topic (name 1-60, description max 4000, at least one participant from the project; 409 on a duplicate name)
    - `GET /api/brainstorm/{tid}` -> `{topic, files, rounds: [{id, text, createdAt, cards: [card + agentName + busy: "T-42" | "" ]}]}`; `busy` comes from `team.AgentStatus` when the card is waiting and the agent is working
  - `PATCH /api/brainstorm/{tid}` `{name?, description?, participants?, archived?}`
    - `POST /api/brainstorm/{tid}/rounds` multipart: `text` + `files` (the files are added first to the topic, then the round) -> 201 `{round, cards}`
    - `POST /api/brainstorm/{tid}/files` multipart (`readUploads`, max 50 per topic -> 400), `GET /api/brainstorm/{tid}/files/{fid}` (through `serveStored`), `DELETE /api/brainstorm/{tid}/files/{fid}`; on disk in `ProjectBrainstormDir/<tid>/`, staging + rename as in `taskfiles.Save`
    - `POST /api/brainstorm/cards/{id}/{pick|unpick|answer|another|run-now|stop|retry}` (`answer` with `{answer}`) -> 204; wrong state -> 409
    - `POST /api/brainstorm/{tid}/save` -> `{name}`: `BrainstormMarkdown`; if a project file with the same name exists (`FindProjectFile`) it overwrites it on disk and updates the size, otherwise it adds it as `KindProjectFile`; publishes the project event so that Files refreshes
  - `POST /api/brainstorm/{tid}/send` `{leadId}` -> `{messageId}`

- [ ] **Step 1: Write the failing tests** (`setup(t)` from `server_test.go`):
    - `TestBrainstormTopicAPI`: create -> 201; the same name -> 409; a participant from another project -> 400; `GET` the list has the topic with `openQuestions: 0`.
    - `TestBrainstormRoundWithFiles`: multipart with `text` and a picture -> 201 with one waiting card per participant; `GET /api/brainstorm/{tid}` has the file in `files` and the round with the cards; the file exists under `ProjectBrainstormDir(<root>, pid)/<tid>/`.
    - `TestBrainstormSaveOverwrites`: two consecutive `save`s -> a single project file `brainstorm-<slug>.md`, with the content of the last save (it contains the title of a picked idea).
    - `TestBrainstormCardConflicts`: `answer` on an idea card -> 409; `pick` on a waiting card -> 409.
- [ ] **Step 2: Run** `go test ./internal/web -run Brainstorm` — Expected: FAIL.
- [ ] **Step 3: Implement** the handlers and the routes.
- [ ] **Step 4: Run** `go test ./internal/web && go vet ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "Brainstorm: API"`

### Task 7: UI — the Brainstorm tab

**Files:**
- Create: `internal/web/static/js/brainstorm.js`
- Modify: `internal/web/static/js/workspace.js` (TABS: `{ id: "brainstorm", label: "Brainstorm" }` between Files and Stats; the route `#/p/<pid>/brainstorm/<tid>` in `parseWorkspaceRoute`; the badge; the SSE event)
- Modify: `internal/web/static/app.css` (the `.bs-*` classes)

**Interfaces:**
- Consumes: the API from Task 6.
- Produces: `export function brainstormView(projectId, { agents, onBadge }) -> { el, open(topicId), refresh() }`.

Layout F from the sketches: on the left the list of topics (`# name`, a badge with open questions, "+ New topic" opens a form: name, description, participants with `ui.toneOf` avatars); on the right: the topic's head (description, participants, Edit, attachments with Upload/drop/Cmd+V through `paste.js` `onPasteFiles`, the actions "Save to Files" and "Send to lead" with the choice of lead, by default the first root), the "Picked" area pinned at the top, then the rounds: the user's message aligned right (`md.userText`), under it a row of cards. Card: avatar + name; waiting: "Waiting, busy on T-42" / "Waiting" + "Run now" + "Stop"; running: "Thinking…" + "Stop"; idea: title, text (`md`), "Based on: …", Pick/Unpick, "Another idea"; wild: a purple dotted border + the label "wild"; question: the text, buttons for options + "Other" (text field), then the answer shown; stopped/failed: the reason + "Retry"; skipped: faded. The bottom field: a growing textarea (as in chat) + Attach + Send. The SSE event "brainstorm" with `topicId` equal to the open one -> `refresh()`; any "brainstorm" -> reloads the list (the badge).

- [ ] **Step 1: Implement** `brainstorm.js` and the links in `workspace.js`/`app.css`.
- [ ] **Step 2: Verify syntax**: for `brainstorm.js` and `workspace.js`, copy as `.mjs` in the scratchpad and `node --check` — Expected: no errors.
- [ ] **Step 3: Verify in browser** (the project memory: a screenshot with headless Chrome through CDP): run a separate test binary, with the data in a temporary folder and on another port: `go build -o <scratch>/hobstack-test ./cmd/hobstack && HOME=<scratch>/home <scratch>/hobstack-test start --port 7788 --no-open` (the user's instance on 7777 is not touched), create a project with two agents, a topic and a round; screenshot at 1440x900 and 390x844: the topic list, the waiting cards, the form. Expected: no overlaps, no horizontal scroll on the phone.
- [ ] **Step 4: Commit** `git commit -m "Brainstorm: tab with topics, rounds and cards"`

### Task 8: Documentation

**Files:**
- Modify: `CLAUDE.md` (paragraph "Done (Brainstorm, spec in docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md): ..." in the style of the others: the tables, migration 038, the brainstorm_reply tool, scheduling in Reconcile, Run now, API, brainstorm.js)

- [ ] **Step 1: Write** the paragraph.
- [ ] **Step 2: Run** toate verificarile: `go vet ./... && go build -race ./... && GOOS=windows go build -o /dev/null ./cmd/hobstack && go test ./...` — Expected: PASS.
- [ ] **Step 3: Commit** `git commit -m "Brainstorm: docs"`
