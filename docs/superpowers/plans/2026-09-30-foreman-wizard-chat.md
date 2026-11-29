# Chat with Foreman in the wizard: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** At step 3 of the wizard (both modes), a "Foreman" chat panel in which the user asks for changes; Foreman (the analyst, resumed with `--resume`) updates the proposal directly, with Undo.

**Architecture:** `internal/setup` keeps the analyst's Claude session, the conversation, the proposal history and the "busy" state; `Chat` starts a new run of the analyst with `--resume` and the current proposal in the turn; `propose_setup` is also accepted during the chat; `finish` tells the chat run apart. Web: the chat/undo routes. UI: a panel on the right of the review page, with live activity and rebuilding of the form.

**Tech Stack:** Go, vanilla JS (embed), Claude Code CLI headless.

**Spec:** `docs/superpowers/specs/2026-09-30-foreman-wizard-chat-design.md`

## Global Constraints

- `go vet ./...`, `go build -race ./...`, `go test ./...` pass after every task; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- JS: every file in `internal/web/static/js/` is checked as a module: `cp f /tmp/x.mjs && node --check /tmp/x.mjs` (`node --check` on `.js` does not catch syntax errors).
- JS: an optional value later used with `?.` is `cond ? x : null`, not `cond && x`; native `replaceChildren`/`append` do NOT flatten arrays (use spread or `el()`).
- app.css: a class that sets `display` beats the `hidden` attribute; add a `[hidden]` rule for hidden containers.
- Everything the user sees and the prompts are in English; comments in Romanian, without diacritics.
- The analyst stays read-only: the same safety arguments (`--permission-mode dontAsk`, `--setting-sources user`, deny on writing, MCP only `propose_setup`).
- Limits: chat message at most 4000 characters; Undo history at most 20 versions.
- The `m.mu` lock in `setup.Manager`: no call to `m.starter` with the lock held; the session's fields are read/written under the lock.

## Review Focus

1. **A session without a folder:** `--resume` must be run in the same cwd as the analysis (Claude keeps sessions per cwd). The temporary folder is no longer deleted at the end of the analysis, but at Dismiss / the 24h cleanup. Test in Task 1.
2. **Foreman adds shell/web on its own** in the chat: refused; keeps shell already checked by the user: accepted. Test in Task 2.
3. **A chat run with no change** (only a question): Undo must not skip over the last real change (the version put in the history at the start is removed). Test in Task 2.
4. **The end of a chat run does not change the session's status** (it stays `ready`, even if the run fails); the end of the analysis stays as today. Test in Task 2.
5. **The form does not lose edits:** the fields are locked while Foreman works; at the end it is rebuilt only if `version` has grown. Checked in Task 4 (browser).

---

### Task 1: Refactor: the analyst's arguments and the temporary folder

**Files:**
- Modify: `internal/setup/manager.go` (Session.addDirs/cwd, args(s, model, turn), finish, Dismiss, cleanupOld, Start, StartFolder)
- Test: `internal/setup/manager_test.go`

**Interfaces:**
- Produces:
  - `func (m *Manager) args(s *Session, model, turn string) []string`: `-p turn`; `--add-dir` for each path in `s.addDirs`
  - `Session.cwd string`, `Session.addDirs []string` (private): computed at Start / StartFolder
  - the temporary folder of a session without a folder lives until Dismiss or the 24h cleanup

- [ ] **Step 1: The tests**
  - In `TestManagerNoProposalFails`, the assertion "the temporary folder had to be deleted" becomes: the temporary folder **still exists** after finish.
  - After `m.Dismiss(s.ID)`, the folder no longer exists.
  - Add a test that `Start` with 2 folders and `StartFolder` produce the same `--add-dir` as today. The existing tests `TestManagerSeveralFolders` and `TestStartFolder` already check this; run them.

- [ ] **Step 2: RED** — `go test ./internal/setup/`

- [ ] **Step 3: The implementation**
  - In `Session` add the private fields `cwd string` and `addDirs []string`.
  - **`Start`:** `s.cwd` = `dirs[0]` or the temporary folder; `s.addDirs` = `dirs[1:]`. The run's spec uses `Dir: s.cwd`, `Args: m.args(s, model, turnPrompt(s))`.
  - **`StartFolder`:** `s.cwd` = the analyzed folder; `s.addDirs` = the project's other folders (today's loop). The spec uses `m.args(s, model, turnPrompt(s))` without `--add-dir` added separately.
  - **`args(s, model, turn)`:** `-p` receives `turn`, and at the end, for each `dir` in `s.addDirs`, add `--add-dir dir`. Remove the old loop over `s.Workdirs[min(1,…):]`.
  - **`finish`:** no longer deletes `s.tempDir`.
  - **`Dismiss`:** after hiding the session (and, if it is running, stopping it), delete `s.tempDir` if it is not empty and the session is not running. For a running session, the folder is deleted at the cleanup.
  - **`cleanupOld`:** when it deletes a session, it also deletes `s.tempDir`.

- [ ] **Step 4: GREEN** — `go test ./internal/setup/ ./internal/web/ && go vet ./...`

- [ ] **Step 5: Commit** — `git commit -m "setup: the analyst's arguments with the turn given; the temporary folder lives as long as the session"`

---

### Task 2: Setup: Chat, propose in chat, the end of the chat, Undo

**Files:**
- Modify: `internal/setup/manager.go`, `internal/setup/prompt.go`
- Test: `internal/setup/chat_test.go` (nou)

**Interfaces:**
- Consumes: `args(s, model, turn)`, `s.cwd` (Task 1)
- Produces:
  - `type ChatMessage struct { Role, Text string; At time.Time }` (JSON `role, text, at`; Role: `"user"`, `"foreman"` or `"event"`)
  - `Session.Chat []ChatMessage` (JSON `chat`, always non-nil), `Session.Busy bool` (`busy`), `Session.ChatRunID string` (`chatRunId`), `Session.Version int` (`version`)
  - `var ErrBusy = errors.New("Foreman is still working; wait for the answer")`
  - `var ErrNotReady = errors.New("the proposal is not ready yet")`
  - `func (m *Manager) Chat(id, message string, current Proposal) (Session, error)`
  - `func (m *Manager) Undo(id string) (Session, error)`

- [ ] **Step 1: The tests** — `internal/setup/chat_test.go`:

```go
package setup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/runner"
)

// readySession: a finished analysis with a proposal (Ana + Bob) and the Claude session "sid-1".
func readySession(t *testing.T) (*Manager, *fakeStarter, Session) {
	t.Helper()
	m, f := newTest(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x"), 0o644)
	s, err := m.Start([]string{dir}, "a shop", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	b := m.Wrap(innerBackend{})
	c, _ := b.Resolve(tokenOf(t, f.specs[0]))
	prop := `{"name":"Shop","goal":"g","context":"c","agents":[{"name":"Ana","role":"Lead","reportsTo":""},{"name":"Bob","role":"Dev","reportsTo":"Ana","tools":["write"]}]}`
	if _, err := b.ProposeSetup(c, json.RawMessage(prop)); err != nil {
		t.Fatal(err)
	}
	f.done[s.RunID](runner.Outcome{RunID: s.RunID, Status: "done", SessionID: "sid-1"})
	got, _ := m.Get(s.ID)
	if got.Status != StatusReady {
		t.Fatalf("%+v", got)
	}
	return m, f, got
}

func TestChatResumesWithCurrentProposal(t *testing.T) {
	m, f, s := readySession(t)
	cur := *s.Proposal
	cur.Agents[1].Tools = []string{"write", "shell"} // the user checked shell for Bob
	cur.Context = "edited by the user"
	got, err := m.Chat(s.ID, "add a QA agent", cur)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Busy || got.ChatRunID == "" || len(got.Chat) != 1 || got.Chat[0].Role != "user" {
		t.Fatalf("%+v", got)
	}
	spec := f.specs[len(f.specs)-1]
	if argAfter(spec.Args, "--resume") != "sid-1" || spec.Dir != s.Workdirs[0] {
		t.Fatalf("resume=%q dir=%q", argAfter(spec.Args, "--resume"), spec.Dir)
	}
	if !strings.Contains(spec.Prompt, "edited by the user") || !strings.Contains(spec.Prompt, "User: add a QA agent") {
		t.Fatalf("tura:\n%s", spec.Prompt)
	}
	if _, err := m.Chat(s.ID, "again", cur); !errors.Is(err, ErrBusy) {
		t.Fatalf("busy: %v", err)
	}

	// Foreman proposes: keeps shell for Bob (ok); adds shell to Vera (refused)
	b := m.Wrap(innerBackend{})
	c, _ := b.Resolve(tokenOf(t, spec))
	bad := `{"name":"Shop","goal":"g","context":"edited by the user","agents":[{"name":"Ana","role":"Lead","reportsTo":""},{"name":"Bob","role":"Dev","reportsTo":"Ana","tools":["write","shell"]},{"name":"Vera","role":"QA","reportsTo":"Ana","tools":["shell"]}]}`
	if _, err := b.ProposeSetup(c, json.RawMessage(bad)); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("shell nou: %v", err)
	}
	good := strings.Replace(bad, `"tools":["shell"]}`, `"tools":["write"]}`, 1)
	if _, err := b.ProposeSetup(c, json.RawMessage(good)); err != nil {
		t.Fatal(err)
	}
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "done", SessionID: "sid-2", Result: "Added Vera (QA)."})
	got, _ = m.Get(s.ID)
	if got.Busy || got.Status != StatusReady || len(got.Proposal.Agents) != 3 || got.Version != s.Version+1 {
		t.Fatalf("dupa chat: %+v", got)
	}
	if last := got.Chat[len(got.Chat)-1]; last.Role != "foreman" || last.Text != "Added Vera (QA)." {
		t.Fatalf("%+v", last)
	}
	// Undo brings back the proposal sent by the user (with his edits)
	u, err := m.Undo(s.ID)
	if err != nil || len(u.Proposal.Agents) != 2 || u.Proposal.Context != "edited by the user" {
		t.Fatalf("undo: %v %+v", err, u.Proposal)
	}
	// the second chat resumes the new session
	m.Chat(s.ID, "rename Bob", *u.Proposal)
	if argAfter(f.specs[len(f.specs)-1].Args, "--resume") != "sid-2" {
		t.Fatal("trebuia reluata sesiunea sid-2")
	}
}

// a chat run with no change (only a question) does not leave a false entry for Undo
func TestChatQuestionOnlyKeepsUndo(t *testing.T) {
	m, f, s := readySession(t)
	m.Chat(s.ID, "why Bob?", *s.Proposal)
	spec := f.specs[len(f.specs)-1]
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "done", Result: "Because."})
	if _, err := m.Undo(s.ID); err == nil {
		t.Fatal("nu exista nicio schimbare de anulat")
	}
	// a failed chat run: the status stays ready, the error appears in the chat
	m.Chat(s.ID, "x", *s.Proposal)
	spec = f.specs[len(f.specs)-1]
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "failed", Error: "boom"})
	got, _ := m.Get(s.ID)
	if got.Status != StatusReady || got.Busy || !strings.Contains(got.Chat[len(got.Chat)-1].Text, "boom") {
		t.Fatalf("%+v", got)
	}
}

func TestChatValidation(t *testing.T) {
	m, _, s := readySession(t)
	if _, err := m.Chat(s.ID, "  ", *s.Proposal); err == nil {
		t.Fatal("mesaj gol")
	}
	if _, err := m.Chat(s.ID, strings.Repeat("x", 4001), *s.Proposal); err == nil {
		t.Fatal("mesaj prea lung")
	}
	bad := *s.Proposal
	bad.Agents = nil
	if _, err := m.Chat(s.ID, "hi", bad); err == nil {
		t.Fatal("propunere invalida")
	}
	if _, err := m.Chat("nu-exista", "hi", *s.Proposal); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
	// an analysis that is still running has no chat
	m2, _ := newTest(t)
	running, _ := m2.Start(nil, "notes app", "sonnet")
	if _, err := m2.Chat(running.ID, "hi", *s.Proposal); !errors.Is(err, ErrNotReady) {
		t.Fatalf("%v", err)
	}
}
```

Also add a test for folder mode: `StartFolder`, proposal, finish with `SessionID`, then `Chat`. The run has `--resume`, the cwd is the analyzed folder and it has `--add-dir` for the other folders. A proposal in the chat with an existing agent name is refused.

- [ ] **Step 2: RED** — `go test ./internal/setup/`

- [ ] **Step 3: Fields and errors**

In `Session`:

```go
	Chat      []ChatMessage `json:"chat"`      // the conversation with Foreman after the analysis; always non-nil
	Busy      bool          `json:"busy"`      // a chat run is in progress
	ChatRunID string        `json:"chatRunId"` // the chat run in progress
	Version   int           `json:"version"`   // grows with every new proposal or Undo

	claudeSession string              // the analyst's Claude session, for --resume
	history       []*Proposal         // the previous versions (Undo), at most 20
	chatTools     map[string][]string // the tools allowed per agent (lowercase) in the current chat
	chatChanged   bool                // the current chat run proposed something
```

`ChatMessage` and the errors, as in Interfaces. `Chat` is initialized to `[]ChatMessage{}` in Start / StartFolder. `Version` grows in `propose` with every accepted proposal (and in the analysis).

- [ ] **Step 4: `Chat`**

```go
// Chat sends a message to Foreman (the analyst, resumed with --resume) about
// the proposal. current is the proposal from the page, with the user's edits.
func (m *Manager) Chat(id, message string, current Proposal) (Session, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Session{}, ValidationError("the message is empty")
	}
	if err := tooLong("message", message, 4000); err != nil {
		return Session{}, err
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return Session{}, ErrNotFound
	}
	if s.Busy {
		m.mu.Unlock()
		return Session{}, ErrBusy
	}
	if s.Status != StatusReady || s.claudeSession == "" {
		m.mu.Unlock()
		return Session{}, ErrNotReady
	}
	existing := s.existing
	m.mu.Unlock()

	if err := ValidateProposal(&current, false, existing); err != nil {
		return Session{}, err
	}
	tools := map[string][]string{}
	for _, a := range current.Agents {
		tools[strings.ToLower(a.Name)] = a.Tools
	}
	turn, err := chatTurn(current, message)
	if err != nil {
		return Session{}, err
	}

	m.mu.Lock()
	if s.Busy { // another message won in the meantime
		m.mu.Unlock()
		return Session{}, ErrBusy
	}
	// the version sent (with the user's edits) becomes the current proposal and
	// goes into the history: Undo after Foreman's change brings it back exactly like this
	p := current
	s.Proposal = &p
	s.history = append(s.history, &p)
	if len(s.history) > 20 {
		s.history = s.history[len(s.history)-20:]
	}
	s.Chat = append(s.Chat, ChatMessage{Role: "user", Text: message, At: time.Now()})
	s.Busy, s.ChatRunID, s.chatTools, s.chatChanged = true, runner.NewID(), tools, false
	delete(m.tokens, s.token)
	s.token = randomHex(16)
	m.tokens[s.token] = s.ID
	args := append(m.args(s, s.Model, turn), "--resume", s.claudeSession)
	spec := runner.Spec{ID: s.ChatRunID, Key: "setup-" + s.ID, Dir: s.cwd, Args: args, Prompt: turn}
	m.mu.Unlock()

	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(s.ID, o) }); err != nil {
		m.finish(s.ID, runner.Outcome{RunID: spec.ID, Status: "failed", Error: err.Error()})
		return Session{}, err
	}
	return m.snapshot(s), nil
}
```

(If `m.args` reads `s.token`, the call under the lock is correct: it only builds a string, with no call to the starter.)

`chatTurn` in `prompt.go`:

```go
// chatTurn: the message for a chat run (the current proposal + the user's request).
func chatTurn(current Proposal, message string) (string, error) {
	raw, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return "", err
	}
	return "The user is reviewing your proposal and asks for a change.\n" +
		"Current proposal (with the user's own edits; build on it, do not revert them):\n" + string(raw) + "\n\n" +
		"User: " + message + "\n\n" +
		"If this changes the proposal, call propose_setup once with the WHOLE updated proposal, then reply in one or two sentences with what you changed. " +
		"If it is only a question, answer it without calling propose_setup. " +
		"Do not add the shell or web tools yourself; keep the tools the user already chose.", nil
}
```

(Import `encoding/json` in `prompt.go`.)

- [ ] **Step 5: `propose` in the chat**

In `propose`, under the first lock also read `busy := s.Busy` and `chatTools := s.chatTools`. The acceptance condition becomes `running || busy`. In the chat, the validation is:

```go
	if busy {
		if err := ValidateProposal(&p, false, existing); err != nil {
			return "", err
		}
		for _, a := range p.Agents {
			for _, tool := range a.Tools {
				if tool == "write" || tool == "git" || slices.Contains(chatTools[strings.ToLower(a.Name)], tool) {
					continue
				}
				return "", ValidationError(fmt.Sprintf("you may not add the shell or web tools (%s: %s); the user adds them", a.Name, tool))
			}
		}
	} else if err := ValidateProposal(&p, true, existing); err != nil {
		return "", err
	}
```

In folder mode, filling in the empty name is done before the validation, as today. Then `CheckFolderPaths` / `CheckFolderProposal`, as today. On writing, under the lock, re-check `s.Status == StatusRunning || s.Busy`, then `s.Proposal = &p; s.Version++; if s.Busy { s.chatChanged = true }`. The title changes only outside folder mode and only in the analysis (`!s.Busy`), as today.

- [ ] **Step 6: `finish`**

At the start of `finish`, after finding the session:

```go
	if s.Busy && o.RunID == s.ChatRunID {
		m.finishChat(s, o)
		return
	}
	if s.Status != StatusRunning {
		return
	}
	// ... the rest as now (without deleting the temporary folder), plus:
	if o.SessionID != "" {
		s.claudeSession = o.SessionID
	}
```

```go
// finishChat closes a chat run; the session's status stays ready. It is called with m.mu held.
func (m *Manager) finishChat(s *Session, o runner.Outcome) {
	delete(m.tokens, s.token)
	s.Busy, s.ChatRunID = false, ""
	if o.SessionID != "" {
		s.claudeSession = o.SessionID
	}
	// a run that did not change the proposal does not leave an entry for Undo
	if !s.chatChanged && len(s.history) > 0 {
		s.history = s.history[:len(s.history)-1]
	}
	now := time.Now()
	switch {
	case o.Status == "stopped":
		s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "Stopped.", At: now})
	case o.Status == "failed":
		s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "Foreman failed: " + firstNonEmpty(o.Error, o.Result, "unknown error"), At: now})
	default:
		s.Chat = append(s.Chat, ChatMessage{Role: "foreman", Text: firstNonEmpty(o.Result, "Done."), At: now})
	}
}
```

Note: the history contains the version put in at the start of the chat, and the proposal from the start of the chat becomes `s.Proposal`. If the run changed nothing, `s.Proposal` stays the proposal sent, so the user's edits are kept. You only remove the entry from the history.

- [ ] **Step 7: `Undo` and `Stop`**

```go
// Undo brings back the proposal from before the last change.
func (m *Manager) Undo(id string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	if s.Busy {
		return Session{}, ErrBusy
	}
	if len(s.history) == 0 {
		return Session{}, ValidationError("there is nothing to undo")
	}
	s.Proposal = s.history[len(s.history)-1]
	s.history = s.history[:len(s.history)-1]
	s.Version++
	s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "Undid the last change.", At: time.Now()})
	return *s, nil
}
```

`Stop(id)`: when `s.Busy`, stops `s.ChatRunID`; otherwise `s.RunID`, as today.

- [ ] **Step 8: GREEN** — `go test -race ./internal/setup/ && go vet ./... && go test ./...` + cross-compile.

- [ ] **Step 9: Commit** — `git commit -m "setup: chat with Foreman after the analysis (resume, current proposal, Undo)"`

---

### Task 3: Web: the chat and undo routes

**Files:**
- Modify: `internal/web/api_setup.go`, `internal/web/server.go`
- Test: `internal/web/setup_test.go`

**Interfaces:**
- Produces:
  - `POST /api/setup/{id}/chat {message, proposal}` → 202 with the session. 400 on validation, 404, 409 when it is busy or not ready.
  - `POST /api/setup/{id}/undo` → 200 with the session. 404, 409 (busy), 400 when there is nothing to undo.

- [ ] **Step 1: Test** in `setup_test.go`, using the real manager with `nopStarter` and a session brought to `ready` through MCP and `finish`:
  - `nopStarter` does not call `onDone`, so build the ready session through `wizard.New` with a fake starter local to the web test, which keeps `onDone` (like `fakeStarter` in setup). If that is too complicated, test only the codes: 404 on a nonexistent session and 409 (`ErrNotReady`) on a session that is still running.
  - The codes checked: 202 on a ready session, 409 on a busy one, 400 on an empty message.
  - The error mapping goes in `setupFail`: `ErrBusy` and `ErrNotReady` give 409.

- [ ] **Step 2: RED**, **Step 3:** handlers:

```go
func (s *Server) chatSetup(w http.ResponseWriter, r *http.Request) {
	if s.wizard == nil {
		writeErr(w, http.StatusNotFound, wizard.ErrNotFound.Error())
		return
	}
	var in struct {
		Message  string          `json:"message"`
		Proposal wizard.Proposal `json:"proposal"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	sess, err := s.wizard.Chat(r.PathValue("id"), in.Message, in.Proposal)
	if err != nil {
		setupFail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, sess)
}

func (s *Server) undoSetup(w http.ResponseWriter, r *http.Request) {
	if s.wizard == nil {
		writeErr(w, http.StatusNotFound, wizard.ErrNotFound.Error())
		return
	}
	sess, err := s.wizard.Undo(r.PathValue("id"))
	if err != nil {
		setupFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}
```

In `setupFail`, before `fail(w, err)`:

```go
	if errors.Is(err, wizard.ErrBusy) || errors.Is(err, wizard.ErrNotReady) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
```

The routes: `POST /api/setup/{id}/chat` and `POST /api/setup/{id}/undo`.

- [ ] **Step 4: GREEN**, **Step 5: Commit** — `git commit -m "api: chat and undo in the wizard"`

---

### Task 4: UI: the Foreman panel at step 3

**Files:**
- Create: `internal/web/static/js/foreman-chat.js`
- Modify: `internal/web/static/js/setup.js`, `internal/web/static/app.css`

**Interfaces:**
- Consumes: the session (`chat`, `busy`, `chatRunId`, `version`, `proposal`), the routes from Task 3, `/api/info` (`name`), `liveRenderer` from `live.js`.
- Produces: `foremanChat({ session, appName, folderMode, collect, onChanged })` → `{ el, setDisabled(bool), destroy() }`:
  - `collect()` returns the current proposal from the form (the same object as for Create / Add agents);
  - `onChanged(session)` is called when `version` has grown or after Undo.

- [ ] **Step 1: Collecting the proposal** (`setup.js`):
  - Extract from `create()` and from `createInFolder()` the building of the proposal object into a function `collectProposal()`. In new-project mode, you use the name, the goal, the context, `folders` with `folderName` and the checked agents. In folder mode, you use the project's name, the folder with the context from the textarea and the agents.
  - `create()` and `createInFolder()` use it. The behavior does not change.

- [ ] **Step 2: The layout**
  - `stepReview(p)` puts today's content in a `.wizard-main` column and adds on the right `.wizard-side`, with the chat panel.
  - The container is `el("div", { class: "wizard-review-cols" }, main, side)`.
  - The final buttons (Back / Create project / Add agents) stay in the main column.

- [ ] **Step 3: The component** `foreman-chat.js`:
  - A header with the app's name, capitalized.
  - The start message:
    - new project: "I proposed this team. Tell me what to change: add or remove agents, rename them, rewrite instructions or context.";
    - folder mode: "…I only add new agents here; your existing team stays as it is."
  - The message list:
    - `user` aligned right;
    - `foreman` aligned left;
    - `event` centered and discreet.
  - The input field: Enter sends, and Shift+Enter makes a new line.
  - **On send:**
    1. `setDisabled(true)` and locking the form: `onBusy(true)` calls `setup.js`, which puts `inert` on `.wizard-main` or disables the inputs.
    2. `POST /api/setup/{id}/chat` with `{ message, proposal: collect() }`.
    3. Add your message and the live box `"<Name> is working…"`, with `liveRenderer` on `EventSource(/api/runs/{chatRunId}/events)`.
    4. On `app_done` or on the stream's error, `GET /api/setup/{id}`, a few times while `busy` is true, like `checkResult`.
    5. Redraw the conversation from `session.chat`. If `session.version` > the version from before, call `onChanged(session)` and put an **Undo** button on the last `foreman` message.
    6. Unlock.
  - **Undo:** `POST /api/setup/{id}/undo`, then `onChanged(session)`, then redraw the conversation.
  - **On reopening,** if `session.busy`, the stream on `chatRunId` is resumed.

- [ ] **Step 4: Rebuilding the form** (`setup.js`, `onChanged`):
  - Remember the old proposal (agents by name, with their serialized fields).
  - Call `stepReview(session.proposal)`, keeping the same chat instance: the panel moves into the new side column, it is not recreated, so the conversation and the stream are not lost.
  - Add the class `.changed` on the cards of new or changed agents and remove it after 4 seconds.
  - Scroll to the first changed card.

- [ ] **Step 5: CSS**

```css
/* chat with Foreman in the wizard */
.wizard-review-cols { display: grid; grid-template-columns: minmax(0, 1fr) clamp(300px, 30vw, 400px); gap: 18px; align-items: start; }
.wizard-side { position: sticky; top: 16px; }
.foreman-chat { background: var(--card); border: 1px solid var(--line); border-radius: var(--radius); display: flex; flex-direction: column; height: calc(100vh - 44px); min-height: 360px; }
.foreman-chat .fc-head { padding: 12px 14px; border-bottom: 1px solid var(--line); font-weight: 600; }
.foreman-chat .fc-thread { flex: 1; overflow: auto; padding: 12px 14px; display: grid; gap: 10px; align-content: start; }
.fc-msg { max-width: 90%; padding: 8px 10px; border-radius: 10px; white-space: pre-wrap; overflow-wrap: anywhere; font-size: 13px; }
.fc-msg.user { justify-self: end; background: var(--amber-bg); border: 1px solid var(--line-2); }
.fc-msg.foreman { justify-self: start; background: var(--card-2); }
.fc-msg.event { justify-self: center; color: var(--muted); font-size: 12px; }
.foreman-chat form { display: flex; gap: 8px; padding: 10px 14px; border-top: 1px solid var(--line); }
.foreman-chat textarea { flex: 1; min-width: 0; }
.wizard-agent.changed, .folder-row.changed { outline: 2px solid var(--amber); outline-offset: 2px; transition: outline-color .6s; }
@media (max-width: 1000px) { .wizard-review-cols { grid-template-columns: minmax(0, 1fr); } .wizard-side { position: static; } .foreman-chat { height: 480px; } }
```

- [ ] **Step 6: Verification** — the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`.

- [ ] **Step 7: Commit** — `git commit -m "ui: chat with Foreman at step 3 of the wizard"`

---

### Task 5: Verification in the browser and CLAUDE.md

- [ ] **Step 1:** The full verification: vet, race, test, cross-compile, `.mjs`.
- [ ] **Step 2:** The fake `claude`. When the turn contains "User: add a QA agent":
  1. it reads the current proposal from the turn (the JSON after "Current proposal");
  2. it adds the agent "Vera" (QA, `reportsTo`: the first agent);
  3. it calls `propose_setup`;
  4. it answers "Added Vera (QA).".
  
  When the turn contains "User: why", it answers only with text. At the end it writes a `session_id` in the `init` event, so the analysis has a session to resume.
- [ ] **Step 3:** Go through the flow via CDP:
  1. The analysis on a folder, step 3. The "Foreman" panel is on the right.
  2. Edit the context manually.
  3. Type "add a QA agent". Check: Vera appears highlighted, the edited context is kept, the answer is in the chat, the Undo button appears.
  4. Press Undo. Vera disappears.
  5. Type "why Bob?". The form stays unchanged.
  6. Redo the flow in folder mode.
  7. Test at 1000px too.
  
  Take screenshots and read them.
- [ ] **Step 4:** In CLAUDE.md, under "State", add a line:

  ```
  Done (wizard chat, spec in docs/superpowers/specs/2026-09-30-foreman-wizard-chat-design.md): at step 3, the "Foreman" panel resumes the analyst's session (--resume) and changes the proposal on request, with Undo.
  ```

  Then commit.
