# Easy-to-give decisions on a task: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** On a task waiting for the user's decision: questions with options (radio/checkbox + Other), their steps as a checklist, and Accept / Send back with quick reasons and a note field; the answers reach the agent.

**Architecture:** `report_done` receives `decisions` and `user_steps`. The questions live in the new table `task_decisions`; the steps reuse `task_todos` with a `kind` column. `POST /api/tasks/{id}/decide` receives `answers`; team saves the answers, builds their text and puts it in the note to the agent (Accept) or in the feedback (Send back). UI: the "Decide" section and the new action area in the modal.

**Tech Stack:** Go, SQLite (modernc), vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-easy-decisions-design.md`

## Global Constraints

- UI, messages, errors and the texts for agents in English; code comments in Romanian.
- `go vet ./...`, `go build -race ./...`, `go test ./...` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`; JS with `node --check` on a `.mjs` copy.
- Limits: `decisions` max 5, question 1-300 characters, options 2-5 of 1-120 each, `multi` defaults to false; `user_steps` max 10, each 1-300.
- The new migration = the last one on main + 1 (today 030); check again at merge (other sessions add migrations in parallel).
- All text in the UI through `el()` (no innerHTML).
- Visual verification only on an empty HOME with a fake `claude` in PATH (`/private/tmp/claude-501/fakebin`), never on `~/.foreman` or a copy.

## Review Focus

1. **New report after Send back**: the unanswered questions of the same agent are replaced; the answered ones stay. Test in Task 1.
2. **A choice that isn't in the options / two choices with `multi: false`**: 400, nothing saved, task unchanged. Test in Task 3.
3. **Accept with no answer and no note**: Done, no note to the agent (a run isn't paid for in vain). Test in Task 3.
4. **A lead deciding (not the user)**: the questions reach the report note as text; the answer UI doesn't appear. Test in Task 3 (server) and Task 4 (UI).
5. **Send back with no text and no answer**: refused as today ("write what needs to change"). Test in Task 3.

---

### Task 1: Migration + store

**Files:**
- Create: `internal/store/migrations/030_task_decisions.sql`, `internal/store/decisions.go`, `internal/store/decisions_test.go`
- Modify: `internal/store/todos.go` (Todo.Kind, AddTodos with kind, ListTodos), `internal/store/store_test.go` (user_version)

**Interfaces (Produces):**
- `type Decision struct { ID, TaskID int64; Position int; Question string; Options []string; Multi bool; AskedBy string; AskedAt time.Time; Answer []string; Other string; AnsweredAt *time.Time }` (JSON: `id, taskId, position, question, options, multi, askedBy, askedAt, answer, other, answeredAt`)
- `func (s *Store) SetDecisions(taskID int64, askedBy string, qs []Decision) error` — deletes askedBy's UNANSWERED questions on the task, then inserts the new ones (positions after the last existing one); transaction.
- `func (s *Store) ListDecisions(taskID int64) ([]Decision, error)` — all of them, in position order; non-nil.
- `func (s *Store) AnswerDecisions(taskID int64, answers []DecisionAnswer) error` — `type DecisionAnswer struct { ID int64; Choices []string; Other string }`; validates each one: it belongs to the task, doesn't already have an answer, the choices are from Options, `multi=false` => at most one choice; error `ErrBadAnswer` (wrapped with the detail) and nothing saved (transaction). An empty answer (no choices and no other) is saved as an empty answer with answered_at set.
- `Todo.Kind string json:"kind"` ("value" | "step"); `AddTodos(taskID int64, texts []string, kind string)` (update the existing callers with "value").

- [ ] **Step 1: The migration**

```sql
-- The questions with options asked by the agent at report_done (decisions) and the user's answers
CREATE TABLE task_decisions (
  id          INTEGER PRIMARY KEY,
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  position    INTEGER NOT NULL,
  question    TEXT NOT NULL,
  options     TEXT NOT NULL,               -- JSON []string
  multi       INTEGER NOT NULL DEFAULT 0,
  asked_by    TEXT NOT NULL DEFAULT '',
  asked_at    TEXT NOT NULL,
  answer      TEXT NOT NULL DEFAULT '[]',  -- JSON []string, the choices
  other       TEXT NOT NULL DEFAULT '',
  answered_at TEXT
);
CREATE INDEX task_decisions_task ON task_decisions(task_id, position);
-- the user's steps (user_steps) sit next to the values to fill in (left_for_user)
ALTER TABLE task_todos ADD COLUMN kind TEXT NOT NULL DEFAULT 'value';
```
`store_test.go`: expected user_version 29 -> 30.

- [ ] **Step 2: The failing test** (`decisions_test.go`): create a task; `SetDecisions` with 2 questions (one multi); `ListDecisions` returns them in order with Options decoded; `AnswerDecisions` with an invalid choice -> error `ErrBadAnswer` and nothing saved; with two choices at multi=false -> error; valid answer -> Answer/Other/AnsweredAt set; `SetDecisions` again from the same agent -> the answered question stays, the unanswered one is replaced by the new ones; `AddTodos(..., "step")` + `ListTodos` returns Kind "step", and the old ones "value".

- [ ] **Step 3: RED** — `go test ./internal/store -run 'Decision|Todo'` fails (missing symbols).

- [ ] **Step 4: Implementation** `decisions.go` + the changes in `todos.go` (Kind in SELECT and INSERT; the `AddTodos` callers in team pass "value").

- [ ] **Step 5: GREEN** — `go test ./internal/store ./internal/team && go vet ./...`.

- [ ] **Step 6: Commit** — `store: task_decisions (questions with options) and kind on task_todos`.

---

### Task 2: MCP + team at report + prompt

**Files:**
- Modify: `internal/mcp/tools.go` (reportTool: `decisions`, `user_steps`), `internal/mcp/server.go` (validation + call), `internal/mcp/server_test.go` (fakeBackend)
- Create/Modify: `internal/team/decisions.go` (+ test), `internal/team/todos.go` (LeaveForUser with kind)
- Modify: `internal/prompt/prompt.go` (+ test)

**Interfaces:**
- Consumes: `store.SetDecisions`, `store.AddTodos(…, kind)`.
- Produces: in `mcp.Backend`: `AskDecisions(c Caller, task string, qs []DecisionInput) (string, error)` with `type DecisionInput struct { Question string; Options []string; Multi bool }`; `LeaveSteps(c Caller, task string, steps []string) (string, error)` (or `LeaveForUser` with a kind parameter — pick one and use it consistently).

- [ ] **Step 1: Failing tests**
  - mcp: `report_done` with valid `decisions` -> backend called with the questions (in order, multi read) and the text contains `2 decisions waiting for the user.`; 6 questions -> error `at most 5`; a question with 1 option -> error; a 121-character option -> error; `user_steps` with 11 -> error; in all the errors the report does NOT run (as with `left_for_user`).
  - team: `AskDecisions` on the agent's current task saves the questions with `asked_by` = the agent's name; on someone else's task -> error (the same rule as `todoTask`); on an archived task -> error "was deleted". If the task is NOT decided by the user (`UserDecides` false), the report note to the decider contains `Decisions for the user:` with the questions and options.
  - prompt: the text for worker / sub-lead contains the hint about `decisions` and `user_steps`.
- [ ] **Step 2: RED**, then implementation:
  - validation `validDecisions` / `validSteps` in server.go (the limits from Global Constraints); the `decisions` argument comes as `[]any` of objects — read `question`, `options`, `multi` (bool or missing).
  - the order in `case "report_done"`: validations -> `ReportDone` -> `LeaveForUser` -> `LeaveSteps` -> `AskDecisions` -> `AttachFiles`; a failure in those after the report doesn't cancel the report (a note in the text, as with the others).
  - the field descriptions in `reportTool` (English): decisions = "Optional: up to 5 questions the user answers by picking an option (e.g. whether to open a follow-up task). Use these instead of asking in the summary."; user_steps = "Optional: up to 10 things only the user can do (set .env variables, restart a container, run a seeder, a manual check). They appear as a checklist for the user."
  - prompt: next to `howLeftForUser` a sentence: "If you have a question for the user at the end, or steps only the user can do, put them in decisions / user_steps when you call report_done, not in the summary text."
- [ ] **Step 3: GREEN** — `go test ./internal/mcp ./internal/team ./internal/prompt && go vet ./...`.
- [ ] **Step 4: Commit** — `mcp: report_done decisions and user_steps; prompt`.

---

### Task 3: team.Decide with answers + web

**Files:**
- Modify: `internal/team/stages.go` (UserDecide receives answers), `internal/web/api_stages.go` (decideTask), `internal/web/api_tasks.go` (GET task: `decisions`)
- Create: tests in `internal/team/decisions_test.go`, `internal/web/decisions_test.go`

**Interfaces:**
- `func (t *Team) UserDecide(taskID int64, accept bool, feedback string, answers []store.DecisionAnswer) error` — keeps today's behavior when `answers` is empty; update the existing callers (MoveTask uses `decideAsUser` directly — it doesn't change).
- `func answersText(ds []store.Decision) string` — `Q1 <question>: <choices joined with ", ">[; other: <text>]`, one line each; no choices and no other -> `no answer`.

- [ ] **Step 1: Failing tests**
  - team: a task in Review decided by the user with 2 questions asked by Rook; `UserDecide(accept, "", answers for Q1)` -> Done; Rook has an undelivered note that contains `The user accepted T-x.`, `Q1 ...: Yes` and `Q2 ...: no answer`; `decided` event with the answers body. Accept with no answers and no note -> Done and NO new note. Send back with only answers (no text) -> accepted, the task's feedback contains the answers. Send back with no text and no answers -> today's error. Invalid answer -> error, the task stays in Review, nothing saved.
  - web: `POST /decide` with `answers` -> 204 and GET task has `decisions[0].answer`; invalid choice -> 400; GET task returns `decisions` (empty list when there are none) and `todos[].kind`.
- [ ] **Step 2: RED**, then implementation: in `UserDecide`, under `t.work`: today's check (ErrNotUserDecision) -> `AnswerDecisions` (error -> return, mapped in web to 400 through `errors.Is(err, store.ErrBadAnswer)`) -> re-read the decisions -> the answers text (only for the questions in this call + the task's remaining unanswered ones) -> accept: `decideAsUser(accept)` then a note to `asked_by` (the agent with that name in the project, delivered=false) only if there are non-empty answers or feedback; send back: feedback = note + "\n\n" + answers (either may be missing; both empty -> today's error) and `decideAsUser(send back)`. The `decided` event (actor You, body = answers + note) is written in both cases when there is something to say.
- [ ] **Step 3: GREEN** — `go test ./internal/team ./internal/web && go vet ./...`.
- [ ] **Step 4: Commit** — `team/web: decide with answers to the questions, note to the agent`.

---

### Task 4: UI

**Files:**
- Create: `internal/web/static/js/decide.js` (the Decide section + the action area, testable separately)
- Modify: `internal/web/static/js/task-modal.js` (renderTodos: "step" label, the title "Your steps"; renderActions when the user decides), `internal/web/static/app.css`

**Interfaces:**
- `export function decideBox({ decisions, onSubmit })` -> `{ el, answers() }`; `answers()` returns `[{ id, choices, other }]` only for the unanswered questions.
- Quick reasons: `["Missing tests", "Doesn't match the mockup", "Needs more work", "Wrong approach"]`.

- [ ] **Step 1:** `decide.js` + a node test for `answers()` (build the state without a real DOM: separate the collecting logic into a pure function `collectAnswers(decisions, state)` and test it with node; see the `moveAction` test in board-move for style).
- [ ] **Step 2:** the modal: when the user decides (today's condition from `renderActions`), above the report: Decide (only the unanswered questions), then the todos box ("Your steps" if there is any `kind === "step"`, the steps with the "step" label); the action area: the textarea "Anything to add?", the quick-reason buttons (append the text at the end of the field, on a new line), big Accept and Send back. Accept / Send back send `{ action, feedback, answers }`. Errors (400/409) appear as a toast. Answers already given appear read-only (e.g. "You answered: Yes") in Conversation (from the event) and no longer appear in Decide.
- [ ] **Step 3:** `node --check` on the changed files; visual verification on an empty instance (a task in Review created from the board, questions and steps inserted with sqlite), 1440 and 390: Decide with radio + checkbox + Other, Your steps, quick reasons, Accept / Send back; after Accept, the agent's note in the DB contains the answers.
- [ ] **Step 4: Commit** — `ui: Decide with options, Your steps, Accept/Send back with quick reasons and a note`.

---

### Task 5: CLAUDE.md + final verification

- [ ] `go vet ./...`, `go build -race ./...`, `go test ./...`, both cross-compiles.
- [ ] CLAUDE.md: a paragraph "Done (easy decisions, spec in docs/superpowers/specs/2026-10-09-foreman-easy-decisions-design.md): ..." after the last "Done"; spec: `Status: implemented (2026-10-09).`
- [ ] Commit — `docs: easy decisions done`.
