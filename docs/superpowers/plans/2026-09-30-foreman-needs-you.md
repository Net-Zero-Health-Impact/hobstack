# "Needs you": implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Agents ask the user explicit questions (MCP tool `ask_user`); open questions appear on the project page, on the card in Projects and in chat; the answer reaches the agent and wakes it up, and a waiting task continues.

**Architecture:** `questions` table in store; `ask_user` tool in `internal/mcp` served by `internal/team`; the waiting task stays In progress (and is not re-queued on Stop/restart); the answer closes the question, adds a message from the user and puts the task back in the queue. UI: one question component (`questions.js`) used in the "Needs you" strip and in chat.

**Tech Stack:** Go, SQLite (modernc.org/sqlite), vanilla JS (embed), Claude Code CLI headless.

**Spec:** `docs/superpowers/specs/2026-09-30-foreman-needs-you-design.md`

## Global Constraints

- `go vet ./...`, `go build -race ./...`, `go test ./...` pass after every task; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- JS: every file in `internal/web/static/js/` is checked as a module: `cp f /tmp/x.mjs && node --check /tmp/x.mjs` (`node --check` on `.js` does not catch syntax errors).
- In JS, an optional value later used with `?.` is `cond ? x : null`, not `cond && x`.
- In app.css, a class that sets `display` beats the `hidden` attribute: if you hide with `hidden`, add the matching `[hidden]` rule.
- Everything the user sees and the agents' prompts are in English; comments in Romanian, without diacritics.
- Store: a single SQLite connection; inside a transaction only `tx`; no query while a `*sql.Rows` is open.
- The wizard's analyst does not get `ask_user`.
- Limits: question at most 2000 characters; at most 4 options, each at most 60; answer at most 4000.

## Review Focus

1. **Stop team / server restart with an open question on a task:** the task must NOT be re-queued (otherwise the agent restarts without an answer and asks again). Test in Task 1 (`TestRequeueSkipsWaitingForAnswer`).
2. **Run ended normally after `ask_user` on a task:** the task stays In progress, does not go to review ("finished without report_done"). Test in Task 2.
3. **Answer to an already closed question** (two tabs, double click): 409, a single message sent. Test in Task 3.
4. **The answer typed in the strip is not lost** on the project's frequent reloads (every SSE event does a reload): the strip is rebuilt only when the set of questions changes. Verified in Task 5 (browser).
5. **Order on answer:** the message and the re-queueing of the task are done under the same lock, before `Kick`, so the next run is on the task and has the answer in the notifications. Test in Task 3.

---

### Task 1: Store: the questions

**Files:**
- Create: `internal/store/migrations/007_questions.sql`
- Create: `internal/store/questions.go`
- Modify: `internal/store/tasks.go` (RequeueInProgress, RequeueAllInProgress)
- Test: `internal/store/questions_test.go`

**Interfaces:**
- Produces:
  - `const QuestionOpen = "open"; QuestionAnswered = "answered"; QuestionDismissed = "dismissed"`
  - `type Question struct { ID, ProjectID, AgentID int64; TaskID *int64; RunID, Text string; Options []string; Answer, Status string; CreatedAt time.Time; ClosedAt *time.Time }` (JSON: `id, projectId, agentId, taskId, runId, text, options, answer, status, createdAt, closedAt`)
  - `func (s *Store) AddQuestion(q *Question) error`
  - `func (s *Store) GetQuestion(id int64) (Question, error)` (ErrNotFound)
  - `func (s *Store) ListOpenQuestions(projectID int64) ([]Question, error)` (oldest first; always non-nil)
  - `func (s *Store) CountOpenQuestions(projectID int64) (int, error)`
  - `func (s *Store) CloseQuestion(id int64, status, answer string) error` (only from open; otherwise ErrConflict; nonexistent -> ErrNotFound)
  - `func (s *Store) HasOpenQuestionForRun(runID string) (bool, error)`

- [ ] **Step 1: The tests** — `internal/store/questions_test.go`:

```go
package store

import (
	"errors"
	"testing"
)

func TestQuestionsLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	q := Question{ProjectID: p.ID, AgentID: lead.ID, TaskID: &task.ID, RunID: "run-1", Text: "Allow Bash?", Options: []string{"Yes", "No"}}
	if err := s.AddQuestion(&q); err != nil || q.ID == 0 || q.Status != QuestionOpen {
		t.Fatalf("add: %v %+v", err, q)
	}
	open, _ := s.ListOpenQuestions(p.ID)
	if len(open) != 1 || open[0].Options[1] != "No" || *open[0].TaskID != task.ID {
		t.Fatalf("open: %+v", open)
	}
	if ok, _ := s.HasOpenQuestionForRun("run-1"); !ok {
		t.Fatal("run-1 are o intrebare deschisa")
	}
	if ok, _ := s.HasOpenQuestionForRun("run-2"); ok {
		t.Fatal("run-2 nu are")
	}
	if err := s.CloseQuestion(q.ID, QuestionAnswered, "Yes"); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseQuestion(q.ID, QuestionDismissed, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("a doua inchidere: %v", err)
	}
	got, _ := s.GetQuestion(q.ID)
	if got.Status != QuestionAnswered || got.Answer != "Yes" || got.ClosedAt == nil {
		t.Fatalf("%+v", got)
	}
	if n, _ := s.CountOpenQuestions(p.ID); n != 0 {
		t.Fatalf("count: %d", n)
	}
	if _, err := s.GetQuestion(9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inexistenta: %v", err)
	}
	if err := s.CloseQuestion(9999, QuestionAnswered, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inchidere inexistenta: %v", err)
	}
	// without a task and without options
	q2 := Question{ProjectID: p.ID, AgentID: lead.ID, Text: "Which DB?"}
	s.AddQuestion(&q2)
	if list, _ := s.ListOpenQuestions(p.ID); len(list) != 1 || list[0].TaskID != nil || list[0].Options == nil {
		t.Fatalf("%+v", list)
	}
}

// a task waiting for the answer is not re-queued on Stop team / restart
func TestRequeueSkipsWaitingForAnswer(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	waiting := Task{ProjectID: p.ID, Title: "W", AssigneeID: lead.ID}
	other := Task{ProjectID: p.ID, Title: "O", AssigneeID: lead.ID}
	for _, tk := range []*Task{&waiting, &other} {
		s.CreateTask(tk)
		tk.Status = StatusInProgress
		s.SaveTask(tk)
	}
	s.AddQuestion(&Question{ProjectID: p.ID, AgentID: lead.ID, TaskID: &waiting.ID, Text: "?"})
	if err := s.RequeueInProgress(p.ID); err != nil {
		t.Fatal(err)
	}
	w, _ := s.GetTask(waiting.ID)
	o, _ := s.GetTask(other.ID)
	if w.Status != StatusInProgress || o.Status != StatusQueued {
		t.Fatalf("waiting=%s other=%s", w.Status, o.Status)
	}
	if err := s.RequeueAllInProgress(); err != nil {
		t.Fatal(err)
	}
	if w, _ := s.GetTask(waiting.ID); w.Status != StatusInProgress {
		t.Fatalf("RequeueAll: %s", w.Status)
	}
}
```

(If `CreateTask`/`SaveTask` have other names or need other fields, use the existing functions from `internal/store/tasks.go` and adjust the test minimally.)

- [ ] **Step 2: RED** — `go test ./internal/store/` → compile error.

- [ ] **Step 3: The migration** — `internal/store/migrations/007_questions.sql`:

```sql
-- the agents' questions to the user ("Needs you")
CREATE TABLE questions (
  id          INTEGER PRIMARY KEY,
  project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id    INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  task_id     INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  run_id      TEXT NOT NULL DEFAULT '',
  text        TEXT NOT NULL,
  options     TEXT NOT NULL DEFAULT '[]',
  answer      TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'answered', 'dismissed')),
  created_at  TEXT NOT NULL,
  closed_at   TEXT
);
CREATE INDEX questions_project ON questions(project_id, status);
CREATE INDEX questions_run ON questions(run_id);
```

Update the existing test that checks `user_version` (6 -> 7) if it exists.

- [ ] **Step 4: `internal/store/questions.go`**

```go
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The states of a question asked by an agent to the user.
const (
	QuestionOpen      = "open"
	QuestionAnswered  = "answered"
	QuestionDismissed = "dismissed"
)

// Question is a question from an agent to the user (the ask_user tool).
type Question struct {
	ID        int64      `json:"id"`
	ProjectID int64      `json:"projectId"`
	AgentID   int64      `json:"agentId"`
	TaskID    *int64     `json:"taskId"` // the task of the run that asked; nil = no task
	RunID     string     `json:"runId"`
	Text      string     `json:"text"`
	Options   []string   `json:"options"` // proposed short answers; always non-nil
	Answer    string     `json:"answer"`
	Status    string     `json:"status"`
	CreatedAt time.Time  `json:"createdAt"`
	ClosedAt  *time.Time `json:"closedAt"`
}

const questionCols = `id, project_id, agent_id, task_id, run_id, text, options, answer, status, created_at, closed_at`

func scanQuestion(sc scanner) (Question, error) {
	var q Question
	var opts, created string
	var closed sql.NullString
	err := sc.Scan(&q.ID, &q.ProjectID, &q.AgentID, &q.TaskID, &q.RunID, &q.Text, &opts, &q.Answer, &q.Status, &created, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, ErrNotFound
	}
	if err != nil {
		return Question{}, err
	}
	if err := json.Unmarshal([]byte(opts), &q.Options); err != nil || q.Options == nil {
		q.Options = []string{}
	}
	q.CreatedAt = parseTime(created)
	if closed.Valid {
		t := parseTime(closed.String)
		q.ClosedAt = &t
	}
	return q, nil
}

// AddQuestion saves an open question.
func (s *Store) AddQuestion(q *Question) error {
	if q.Options == nil {
		q.Options = []string{}
	}
	opts, _ := json.Marshal(q.Options)
	created := now()
	res, err := s.db.Exec(`INSERT INTO questions (project_id, agent_id, task_id, run_id, text, options, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'open', ?)`, q.ProjectID, q.AgentID, nullPtr(q.TaskID), q.RunID, q.Text, string(opts), created)
	if err != nil {
		return err
	}
	if q.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	q.Status, q.CreatedAt = QuestionOpen, parseTime(created)
	return nil
}

func (s *Store) GetQuestion(id int64) (Question, error) {
	return scanQuestion(s.db.QueryRow(`SELECT `+questionCols+` FROM questions WHERE id = ?`, id))
}

// ListOpenQuestions returns the project's open questions, oldest first.
func (s *Store) ListOpenQuestions(projectID int64) ([]Question, error) {
	rows, err := s.db.Query(`SELECT `+questionCols+` FROM questions WHERE project_id = ? AND status = 'open' ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Question{}
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) CountOpenQuestions(projectID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM questions WHERE project_id = ? AND status = 'open'`, projectID).Scan(&n)
	return n, err
}

// CloseQuestion closes an open question (answer or dismiss). A question
// already closed returns ErrConflict, a nonexistent one ErrNotFound.
func (s *Store) CloseQuestion(id int64, status, answer string) error {
	res, err := s.db.Exec(`UPDATE questions SET status = ?, answer = ?, closed_at = ? WHERE id = ? AND status = 'open'`,
		status, answer, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := s.GetQuestion(id); err != nil {
		return err
	}
	return ErrConflict
}

// HasOpenQuestionForRun: the run asked a question that is still waiting for an answer.
func (s *Store) HasOpenQuestionForRun(runID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM questions WHERE run_id = ? AND run_id != '' AND status = 'open'`, runID).Scan(&n)
	return n > 0, err
}
```

- [ ] **Step 5: Re-queueing** — in `internal/store/tasks.go`, next to `notWaitingParent`, add a fragment and use it in both functions:

```go
// notWaitingAnswer: a task whose agent is waiting for the user's answer
// stays In progress; the answer puts it back in the queue.
const notWaitingAnswer = ` AND id NOT IN (SELECT task_id FROM questions WHERE status = 'open' AND task_id IS NOT NULL)`
```

`WHERE project_id = ? AND status = 'in_progress'`+notWaitingParent+notWaitingAnswer (the same in `RequeueAllInProgress`). Update the functions' comments.

- [ ] **Step 6: GREEN** — `go test ./internal/store/ && go vet ./... && go test ./...`

- [ ] **Step 7: Commit** — `git commit -m "store: agent questions and tasks waiting for an answer"`

---

### Task 2: The `ask_user` tool, the prompt and the waiting task

**Files:**
- Modify: `internal/mcp/server.go` (Backend.AskUser, case "ask_user", argument `options` as a list)
- Modify: `internal/mcp/tools.go` (askUserTool, toolsFor)
- Modify: `internal/team/tools.go` (AskUser)
- Modify: `internal/team/run.go` (recordOutcome)
- Modify: `internal/prompt/prompt.go` (howAsk)
- Modify: `internal/setup/manager.go` only if `backend` does not compile (the `mcp.Backend` embed should cover the new method)
- Test: `internal/mcp/server_test.go`, `internal/team/questions_test.go` (new), `internal/prompt/prompt_test.go`

**Interfaces:**
- Consumes: store from Task 1.
- Produces: `mcp.Backend.AskUser(c Caller, question string, options []string) (string, error)`; the SSE event `question` (data: `store.Question`).

- [ ] **Step 1: The tests**

In `internal/team/questions_test.go` (uses `setup`, `f.task`, `mustReconcile`, `f.fs`):

```go
package team

import (
	"strings"
	"testing"

	"foreman/internal/mcp"
	"foreman/internal/runner"
	"foreman/internal/store"
)

func TestAskUserKeepsTaskWaiting(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, RunID: spec.ID, TaskID: task.ID, HasParent: true}

	if _, err := f.tm.AskUser(c, "  ", nil); err == nil {
		t.Fatal("intrebare goala")
	}
	if _, err := f.tm.AskUser(c, "Q", []string{"a", "b", "c", "d", "e"}); err == nil {
		t.Fatal("prea multe optiuni")
	}
	out, err := f.tm.AskUser(c, "Allow Bash for the tests?", []string{"Yes", "No"})
	if err != nil || !strings.Contains(out, "Stop now") {
		t.Fatalf("%q %v", out, err)
	}
	qs, _ := f.st.ListOpenQuestions(f.p.ID)
	if len(qs) != 1 || qs[0].TaskID == nil || *qs[0].TaskID != task.ID || qs[0].RunID != spec.ID {
		t.Fatalf("%+v", qs)
	}

	// the run ends without report_done: the task stays In progress
	f.fs.finish(spec.ID, runner.Outcome{Status: store.RunDone, Result: "I asked the user."})
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusInProgress {
		t.Fatalf("task: %s", got.Status)
	}
	msgs, _ := f.st.ListMessages(f.rook.ID)
	found := false
	for _, m := range msgs {
		if strings.Contains(m.Text, "waiting for your answer") {
			found = true
		}
	}
	if !found {
		t.Fatal("lipseste nota 'waiting for your answer'")
	}
}
```

(Use the existing constant for a normally finished run — `store.RunDone` or whatever it is called in `internal/store/runs.go`.)

In `internal/mcp/server_test.go`: `ask_user` appears in `tools/list` for a worker, a lead and a root agent without children; it does NOT appear for a Caller with `SetupID`. Adjust the existing tests that compare exact tool lists.

In `internal/prompt/prompt_test.go`: `System` contains `mcp__team__ask_user` for every agent, and for an agent with a lead it also contains "Do not call report_done while you wait for the answer".

- [ ] **Step 2: RED** — `go test ./internal/mcp/ ./internal/team/ ./internal/prompt/`

- [ ] **Step 3: MCP**

`tools.go`:

```go
var askUserTool = Tool{
	Name:        "ask_user",
	Description: "Ask the user a question when you need a decision, a permission or information only they can give. After calling it, stop: the answer arrives later as a message. Do not call report_done while you wait.",
	InputSchema: schema([]string{"question"}, map[string]any{
		"question": str("The question, clear and self-contained (what you need and why)"),
		"options": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Optional: 2-4 short answers the user can pick with one click",
		},
	}),
}
```

In `toolsFor`, for every team caller (not `SetupID`), at the end, before `return out`: `out = append(out, askUserTool)`. The function's comment no longer says "a root agent without children gets no tool" (it now gets `ask_user`).

`server.go`: `AskUser(c Caller, question string, options []string) (string, error)` in `Backend`; in `call`:

```go
	case "ask_user":
		text, err = s.backend.AskUser(c, arg("question"), argList(p.Arguments, "options"))
```

with:

```go
// argList reads a list-of-strings argument (ignores the elements that are not strings).
func argList(args map[string]any, key string) []string {
	raw, _ := args[key].([]any)
	out := []string{}
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
```

Every test implementation of `Backend` (fakes in `internal/mcp`) gets the `AskUser` method.

- [ ] **Step 4: `Team.AskUser`** (`internal/team/tools.go`):

```go
// AskUser saves a question to the user ("Needs you"). The agent stops
// after it; the answer comes as a message (AnswerQuestion).
func (t *Team) AskUser(c mcp.Caller, question string, options []string) (string, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("question is required")
	}
	if utf8.RuneCountInString(question) > 2000 {
		return "", errors.New("the question is too long: at most 2000 characters")
	}
	opts := []string{}
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			opts = append(opts, o)
		}
	}
	if len(opts) > 4 {
		return "", errors.New("at most 4 options")
	}
	for _, o := range opts {
		if utf8.RuneCountInString(o) > 60 {
			return "", errors.New("each option must be at most 60 characters")
		}
	}
	t.work.Lock()
	defer t.work.Unlock()
	q := store.Question{ProjectID: c.ProjectID, AgentID: c.AgentID, RunID: c.RunID, Text: question, Options: opts}
	if c.TaskID != 0 {
		id := c.TaskID
		q.TaskID = &id
	}
	if err := t.st.AddQuestion(&q); err != nil {
		return "", err
	}
	t.note(c.ProjectID, c.AgentID, clip("Asked you: "+question), true)
	t.emit(c.ProjectID, "question", q)
	return "Question sent to the user. Stop now; the answer will arrive as a message.", nil
}
```

(Import `unicode/utf8` if it is missing.)

- [ ] **Step 5: The waiting task** (`internal/team/run.go`, `recordOutcome`): in the `default:` branch (run ended normally, without report_done, task still In progress with the agent), before `toReview`:

```go
	default:
		// asked the user (ask_user): the task waits for the answer, does not go to review
		if waiting, err := t.st.HasOpenQuestionForRun(o.RunID); err != nil {
			return err
		} else if waiting {
			return t.note(ar.projectID, a.ID, task.Ref()+" is waiting for your answer.", true)
		}
		task.Result = strings.TrimSpace(o.Result)
		...
```

- [ ] **Step 6: The prompt** (`internal/prompt/prompt.go`):

```go
const howAsk = `If you need a decision, a permission or information that only the user can give, call mcp__team__ask_user with a clear question (and short options if it is a choice), then stop. Do not guess, and do not just end your message with a question.`

const howAskWait = `Do not call report_done while you wait for the answer.`
```

In `System`, after building the `how` list (before `section(&b, "How you work", ...)`): `how = append(how, howAsk)`; if the agent has a lead (`!isRoot`), also add `howAskWait`. Update the prompt tests that compare the exact text.

- [ ] **Step 7: GREEN** — `go test ./... && go vet ./... && go build -race ./...` + cross-compile.

- [ ] **Step 8: Commit** — `git commit -m "ask_user: agentii intreaba utilizatorul; task-ul asteapta raspunsul"`

---

### Task 3: The answer (team + web)

**Files:**
- Modify: `internal/team/reconcile.go` (UserMessage -> addUserMessage; AnswerQuestion, DismissQuestion)
- Modify: `internal/web/api_projects.go` (Questions on the project, OpenQuestions on the card)
- Create: `internal/web/api_questions.go`
- Modify: `internal/web/server.go` (routes)
- Test: `internal/team/questions_test.go`, `internal/web/questions_test.go` (new)

**Interfaces:**
- Produces:
  - `func (t *Team) AnswerQuestion(id int64, text string) error`, `func (t *Team) DismissQuestion(id int64) error` (ErrNotFound, ErrConflict from store)
  - `POST /api/questions/{id}/answer {text}` -> 204; `POST /api/questions/{id}/dismiss` -> 204; 404 / 409 / 400 (empty text or > 4000)
  - `GET /api/projects/{id}` -> `questions: []store.Question`; `GET /api/projects` -> `openQuestions: int` on every card

- [ ] **Step 1: The tests (team)** — in `internal/team/questions_test.go`:

```go
func TestAnswerRequeuesTaskWithMessage(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, RunID: spec.ID, TaskID: task.ID, HasParent: true}
	f.tm.AskUser(c, "Allow Bash?", []string{"Yes", "No"})
	f.fs.finish(spec.ID, runner.Outcome{Status: store.RunDone})
	qs, _ := f.st.ListOpenQuestions(f.p.ID)

	if err := f.tm.AnswerQuestion(qs[0].ID, "Yes, Shell is enabled now"); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.AnswerQuestion(qs[0].ID, "again"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a doua oara: %v", err)
	}
	mustReconcile(t, f)
	next := f.fs.last(t, f.rook)
	if next.ID == spec.ID || !strings.Contains(turn(next), "Task T-") || !strings.Contains(turn(next), `Answer to your question "Allow Bash?": Yes, Shell is enabled now`) {
		t.Fatalf("urmatorul run trebuia sa fie pe task, cu raspunsul:\n%s", turn(next))
	}
	msgs, _ := f.st.ListMessages(f.rook.ID)
	n := 0
	for _, m := range msgs {
		if strings.Contains(m.Text, "Answer to your question") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("mesaje de raspuns: %d", n)
	}
}

func TestDismissQuestionWithoutTask(t *testing.T) {
	f := setup(t)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, RunID: "r"}
	f.tm.AskUser(c, "Which DB?", nil)
	qs, _ := f.st.ListOpenQuestions(f.p.ID)
	if err := f.tm.DismissQuestion(qs[0].ID); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetQuestion(qs[0].ID)
	if got.Status != store.QuestionDismissed {
		t.Fatalf("%+v", got)
	}
	msgs, _ := f.st.ListMessages(f.lead.ID)
	if !strings.Contains(msgs[len(msgs)-1].Text, "dismissed your question") {
		t.Fatalf("%+v", msgs[len(msgs)-1])
	}
}
```

(Import `errors`. `turn(spec)` exists in reconcile_test.go. If the task reference in the turn has another format, adjust "Task T-".)

- [ ] **Step 2: The tests (web)** — `internal/web/questions_test.go`:

```go
package web

import (
	"encoding/json"
	"testing"

	"foreman/internal/mcp"
)

func TestQuestionsAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	lead := e.root(t, p.ID)
	e.tm.AskUser(mcp.Caller{ProjectID: p.ID, AgentID: lead.ID, RunID: "r"}, "Which DB?", []string{"Postgres", "MySQL"})

	_, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	var d struct {
		Questions []struct {
			ID      int64
			Text    string
			Options []string
		} `json:"questions"`
	}
	json.Unmarshal(raw, &d)
	if len(d.Questions) != 1 || d.Questions[0].Options[0] != "Postgres" {
		t.Fatalf("%s", raw)
	}
	_, raw = e.do(t, "GET", "/api/projects", nil)
	var cards []struct {
		OpenQuestions int `json:"openQuestions"`
	}
	json.Unmarshal(raw, &cards)
	if len(cards) != 1 || cards[0].OpenQuestions != 1 {
		t.Fatalf("%s", raw)
	}

	id := itoa(d.Questions[0].ID)
	if code, _ := e.do(t, "POST", "/api/questions/"+id+"/answer", map[string]any{"text": "  "}); code != 400 {
		t.Fatalf("raspuns gol: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/questions/"+id+"/answer", map[string]any{"text": "Postgres"}); code != 204 {
		t.Fatalf("answer: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/questions/"+id+"/answer", map[string]any{"text": "MySQL"}); code != 409 {
		t.Fatalf("a doua oara: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/questions/"+id+"/dismiss", nil); code != 409 {
		t.Fatalf("dismiss dupa raspuns: %d", code)
	}
	if code, _ := e.do(t, "POST", "/api/questions/99999/dismiss", nil); code != 404 {
		t.Fatalf("inexistenta: %d", code)
	}
}
```

(`e.tm` is the `*team.Team` in the test env.)

- [ ] **Step 3: RED** — `go test ./internal/team/ ./internal/web/`

- [ ] **Step 4: Team** (`internal/team/reconcile.go`):

`UserMessage` is split: the body (without the lock and without `Kick`) becomes `addUserMessage(a store.Agent, text string, attachmentIDs []int64) (store.Message, error)`; `UserMessage` = lock + `GetAgent` + `addUserMessage` + unlock + `Kick`. The behavior stays identical.

```go
// AnswerQuestion closes the question with the user's answer, sends it to
// the agent as a message and, if the question was on a waiting task, puts
// the task back in the queue (same agent): the next run is on the task, with the answer.
func (t *Team) AnswerQuestion(id int64, text string) error {
	return t.closeQuestion(id, store.QuestionAnswered, strings.TrimSpace(text))
}

// DismissQuestion closes the question without an answer; the agent learns this.
func (t *Team) DismissQuestion(id int64) error {
	return t.closeQuestion(id, store.QuestionDismissed, "")
}

func (t *Team) closeQuestion(id int64, status, answer string) error {
	t.work.Lock()
	q, err := t.st.GetQuestion(id)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if err := t.st.CloseQuestion(id, status, answer); err != nil {
		t.work.Unlock()
		return err
	}
	a, err := t.st.GetAgent(q.AgentID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	short := q.Text
	if r := []rune(short); len(r) > 200 {
		short = string(r[:200]) + "..."
	}
	msg := fmt.Sprintf("Answer to your question %q: %s", short, answer)
	if status == store.QuestionDismissed {
		msg = fmt.Sprintf("The user dismissed your question %q without answering. Decide yourself or ask differently.", short)
	}
	// first the task into the queue, then the message: both under the lock, before Kick
	if q.TaskID != nil && !t.isActive(a.ID) {
		if task, err := t.st.GetTask(*q.TaskID); err == nil && task.Status == store.StatusInProgress && task.AssigneeID == a.ID {
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(&task); err != nil {
				t.work.Unlock()
				return err
			}
			t.emit(q.ProjectID, "task", task)
		}
	}
	if _, err := t.addUserMessage(a, clip(msg), nil); err != nil {
		t.work.Unlock()
		return err
	}
	q.Status, q.Answer = status, answer
	t.emit(q.ProjectID, "question", q)
	t.work.Unlock()
	t.Kick(q.ProjectID)
	return nil
}
```

(If `isActive` or `SaveTask` have other names, use the existing ones.)

- [ ] **Step 5: Web**

`internal/web/api_questions.go`:

```go
package web

import (
	"errors"
	"net/http"
	"strings"

	"foreman/internal/store"
)

func (s *Server) answerQuestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		fail(w, badRequest("the answer is empty"))
		return
	}
	if err := maxLen("answer", text, 4000); err != nil {
		fail(w, err)
		return
	}
	questionDone(w, s.team.AnswerQuestion(id, text))
}

func (s *Server) dismissQuestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	questionDone(w, s.team.DismissQuestion(id))
}

// questionDone translates the result of closing a question into an HTTP response.
func questionDone(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "the question was already answered or dismissed")
	default:
		fail(w, err)
	}
}
```

Routes in `server.go`: `POST /api/questions/{id}/answer`, `POST /api/questions/{id}/dismiss`.

In `api_projects.go`: `projectCard` gets `OpenQuestions int \`json:"openQuestions"\``, computed in `card()` with `s.st.CountOpenQuestions(p.ID)`; `projectDetail` gets `Questions []store.Question \`json:"questions"\``, filled in `getProject` with `s.st.ListOpenQuestions(p.ID)`.

- [ ] **Step 6: GREEN** — `go test ./... && go vet ./... && go build -race ./...` + cross-compile.

- [ ] **Step 7: Commit** — `git commit -m "raspuns la intrebari: mesaj catre agent, task inapoi in coada, API"`

---

### Task 4: UI: the "Needs you" strip, chat, marks, card

**Files:**
- Create: `internal/web/static/js/questions.js`
- Modify: `internal/web/static/js/workspace.js`, `internal/web/static/js/canvas.js`, `internal/web/static/js/projects.js`, `internal/web/static/app.css`

**Interfaces:**
- Consumes: `project.questions` (`{id, agentId, taskId, text, options}`), `card.openQuestions`, the answer/dismiss routes.
- Produces: `questionBox(q, { agentName, taskRef, onDone })` in `questions.js`.

- [ ] **Step 1: The component** — `internal/web/static/js/questions.js`:

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

// questionBox: a question from an agent to the user, with the options as
// buttons and a free answer (Send / Dismiss). onDone is called after sending.
export function questionBox(q, { agentName, taskRef, onDone }) {
  const answer = el("textarea", { rows: 2, maxlength: 4000, placeholder: "Your answer" });
  const send = async (text) => {
    if (!text.trim()) { answer.focus(); return; }
    busy(true);
    try {
      await api(`/api/questions/${q.id}/answer`, { method: "POST", body: { text } });
      await onDone?.();
    } catch (err) {
      toast(err.message);
      busy(false);
    }
  };
  const dismiss = async () => {
    busy(true);
    try {
      await api(`/api/questions/${q.id}/dismiss`, { method: "POST" });
      await onDone?.();
    } catch (err) {
      toast(err.message);
      busy(false);
    }
  };
  const buttons = [];
  const button = (label, cls, onclick) => {
    const b = el("button", { type: "button", class: cls, onclick }, label);
    buttons.push(b);
    return b;
  };
  function busy(on) { for (const b of buttons) b.disabled = on; answer.disabled = on; }
  answer.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(answer.value); }
  });
  return el("div", { class: "question" },
    el("div", { class: "question-head" }, el("strong", {}, agentName), taskRef ? " · " + taskRef : null),
    el("p", { class: "question-text" }, q.text),
    q.options.length ? el("div", { class: "actions" }, q.options.map((o) => button(o, "btn small", () => send(o)))) : null,
    el("div", { class: "question-answer" }, answer,
      button("Send", "btn primary small", () => send(answer.value)),
      button("Dismiss", "btn small", dismiss)));
}
```

- [ ] **Step 2: The strip on the project page** (`workspace.js`)

- Import `questionBox`. Create once `const needsBox = el("section", { class: "needs-you", "aria-live": "polite" });` and put it in `header` between the page-head and `tabsNav` (in `renderHeader`: `header.replaceChildren(pageHead, needsBox, tabsNav)`).
- `renderNeeds()`, called from `renderAll()`: builds the key `const key = (p.questions || []).map((q) => q.id).join(",")`; if it equals the key from the last drawing, **it does nothing** (so the typed answer is not lost on reloads). Otherwise:
  - `needsBox.hidden = !questions.length`;
  - `needsBox.replaceChildren(el("h2", {}, \`Needs you (${questions.length})\`), questions.map((q) => questionBox(q, { agentName, taskRef, onDone: reload })))`;
  - `agentName` is the agent's name from `p.agents`;
  - `taskRef` is `T-<number>` from `p.tasks`, by `q.taskId`, or `null`.
- Helper `openQuestionOf(agentId)`, which returns the agent's first open question.

- [ ] **Step 3: Chat** — above `composer`, a `chatQuestion` container created once and put in `chatBox`, between `thread` and `composer`. In `renderConsoleHead()` or in `renderAll()`, with the same key technique (the `id` of the selected agent's question), you fill it with `questionBox(q, {...})` or empty it (`hidden`).

- [ ] **Step 4: Marks on the agent**
  - **The team strip:** in `renderStrip`, on the button of the agent with an open question, add `el("span", { class: "ask-mark", title: "Waiting for your answer" }, "?")`.
  - **Canvas:** in `agentNode` (`canvas.js`), if `(project.questions || []).some((q) => q.agentId === a.id)`, add to the node's group `svg("text", { class: "ask-mark", x: NODE_W - 40, y: 18 }, "?")`.

- [ ] **Step 5: The card in Projects** — in `projectCard(p)` (`projects.js`):
  - in `card-top`, after `pill`, add `p.openQuestions ? el("span", { class: "pill pill-ask" }, \`${p.openQuestions} ${p.openQuestions === 1 ? "needs" : "need"} you\`) : null`;
  - on `a.card` add the class `needs-you-card` when `p.openQuestions > 0`.

- [ ] **Step 6: CSS** (`app.css`):

```css
/* questions to the user ("Needs you") */
.needs-you { display: grid; gap: 10px; margin: 8px 0 12px; }
.needs-you[hidden] { display: none; }
.needs-you h2 { font-size: 14px; color: var(--amber); margin: 0; }
.question { border: 1px solid var(--amber); background: var(--amber-bg); border-radius: 10px; padding: 12px; display: grid; gap: 8px; }
.question-head { font-size: 13px; }
.question-text { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.question-answer { display: flex; gap: 8px; align-items: flex-start; }
.question-answer textarea { flex: 1; min-width: 0; }
.ask-mark { color: var(--amber); font-weight: 700; }
svg .ask-mark { fill: var(--amber); font-size: 14px; }
.pill-ask { background: rgba(229, 165, 75, .14); color: var(--amber); }
.card.needs-you-card { border-color: var(--amber); }
```

(`.chat-question` / the container in chat: `display: grid` only if you make it a grid; then also add `[hidden]`.)

- [ ] **Step 7: Verification** — the `node --check` loop on `.mjs`, `go test ./internal/web/`, `go vet ./...`.

- [ ] **Step 8: Commit** — `git commit -m "ui: Needs you on the project, in chat, on the agent and on the card"`

---

### Task 5: Verification in the browser and CLAUDE.md

- [ ] **Step 1:** Full verification: vet, race, test, cross-compile, `.mjs`.
- [ ] **Step 2:** Prepare a test instance (port 7789, temporary `HOME`) with a fake `claude`. When the turn prompt contains "Task T-", the fake:
  - calls `ask_user` through MCP, with `{question:"Allow Bash for the tests?", options:["Yes","No"]}`;
  - ends without `report_done`.
  
  In a run where the turn contains "Answer to your question", the fake calls `report_done`.
- [ ] **Step 3:** Go through the flow via CDP:
  1. A task for a worker. Start the team.
  2. Check:
     - the "Needs you (1)" strip with the Yes/No buttons;
     - "?" on the agent, in the team strip and on the canvas;
     - the task In progress;
     - the "1 needs you" badge on Projects.
  3. Type in the answer field, wait for a few SSE events and check that the text stayed.
  4. Click "Yes". The strip disappears, and the agent restarts on the task and reports. The task moves to Review.
  5. From the agent's chat, with a second question: answer from the box in chat.
  6. Dismiss on a third.
  
  Take screenshots and read them.
- [ ] **Step 4:** In CLAUDE.md, under "Status", add a line:

  ```
  Done ("Needs you", spec in docs/superpowers/specs/2026-09-30-foreman-needs-you-design.md): the MCP tool ask_user; open questions appear on the project, on the card, in chat and on the agent; the answer wakes the agent and puts the task back in the queue.
  ```

  Then commit.
