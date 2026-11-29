# Stuck tasks detector: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Tasks that haven't moved for 5 minutes (a decision not made by an idle agent, or In progress without a run) are nudged automatically once; if they still sit there, they appear in "Needs you" with Nudge again / Open <agent>, on the card and on the board.

**Architecture:** `tasks.nudged_at` in store (cleared on any SaveTask). In `internal/team`, `stuck.go`: the classification, `CheckStuck(now)` (nudges once), `StuckTasks(projectID, now)` (the visible ones), `Nudge(taskID, now)` (manual); `Team.Run` gets a 1-minute ticker. Web: `stuck` on the project, `stuckTasks` on the card, `POST /api/tasks/{id}/nudge`. UI: rows in the "Needs you" strip, badge, "stuck" label.

**Tech Stack:** Go, SQLite, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-10-01-foreman-stuck-tasks-design.md`

## Global Constraints

- `go vet ./...`, `go build -race ./...`, `go test ./...` pass after each task; cross-compile darwin/arm64 and windows.
- JS: checked as a module (`cp f /tmp/x.mjs && node --check /tmp/x.mjs`); `cond ? x : null` for values used with `?.`; native `replaceChildren`/`append` don't flatten arrays; the `[hidden]` rule for containers with `display`.
- English in the UI and in the messages to agents; comments in Romanian without diacritics.
- Locks in team: `t.work` serializes the state changes; `t.mu` only for `active`/`tokens`/`pending`; `Kick` after releasing `t.work`; no function that takes `t.work` called with it held.
- The threshold: 5 minutes (constant `stuckAfter = 5 * time.Minute`).
- Paused projects are not checked and nothing is nudged in them (not even manually: 409).

## Review Focus

1. **A single automatic nudge:** after the nudge, the next checks send nothing more (they only make it visible after another 5 min); `SaveTask` clears `nudged_at`, and for an orphan the requeue is done with SaveTask and only THEN is `nudged_at` set (otherwise a loop). Test in Task 2.
2. **An agent that is working or already has something to read is not nudged** (active run, undelivered messages, open question). Test in Task 2.
3. **Tasks the user decides** (by_user, blocked) and **sub-leads waiting for sub-tasks** are not stuck. Test in Task 2.
4. **A single note per agent** when it has several stuck tasks in the same check. Test in Task 2.
5. **The "Needs you" strip doesn't lose the typed answer** when stuck tasks appear/disappear: the rebuild key includes the ids of both kinds. Verified in Task 5.

---

### Task 1: Store: `nudged_at`

**Files:** Create `internal/store/migrations/008_nudged.sql`; Modify `internal/store/tasks.go`; Test `internal/store/tasks_test.go` (or a new `stuck_test.go`).

**Interfaces — Produces:** `Task.NudgedAt *time.Time` (JSON `nudgedAt`); `func (s *Store) SetTaskNudged(id int64, at time.Time) error`; `SaveTask` sets `nudged_at = NULL`.

- [ ] **Step 1: Test**

```go
func TestTaskNudgedAt(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
	s.CreateTask(&task)
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	if err := s.SetTaskNudged(task.ID, at); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(task.ID)
	if got.NudgedAt == nil || !got.NudgedAt.Equal(at) {
		t.Fatalf("%v", got.NudgedAt)
	}
	got.Status = StatusReview
	s.SaveTask(&got)
	if again, _ := s.GetTask(task.ID); again.NudgedAt != nil {
		t.Fatal("SaveTask trebuia sa curete nudged_at")
	}
}
```

- [ ] **Step 2: RED**, **Step 3:** the migration `ALTER TABLE tasks ADD COLUMN nudged_at TEXT;` (comment: the moment of the detector's last nudge; NULL = not nudged since the last change). Add `nudged_at` to `taskCols` and to the scan (NullString -> `*time.Time` with `parseTime`); in `SaveTask` add `nudged_at = NULL` in `SET`; `SetTaskNudged`: `UPDATE tasks SET nudged_at = ? WHERE id = ?` with `at.UTC().Format(time.RFC3339Nano)` + `mustAffect`. Update the `user_version` assertion (7 -> 8) if it exists.

- [ ] **Step 4: GREEN**, **Step 5: Commit** — `git commit -m "store: nudged_at on task"`

---

### Task 2: Team: detection and nudging

**Files:** Create `internal/team/stuck.go`, `internal/team/stuck_test.go`; Modify `internal/team/team.go` (field `now`), `internal/team/reconcile.go` (`Run` with a ticker).

**Interfaces:**
- Consumes: `Task.NudgedAt`, `SetTaskNudged`, `HasUndelivered`, `ListOpenQuestions`, `HasOpenQuestionForTask`, `decisionOwner`, `allSubtasksDone` (or the existing equivalent), `isActive`, `note`, `emit`, `Kick`.
- Produces:
  - `const stuckAfter = 5 * time.Minute`
  - `type StuckTask struct { TaskID int64 \`json:"taskId"\`; Ref, Title, Kind string (json ref,title,kind); AgentID int64 \`json:"agentId"\`; AgentName string \`json:"agentName"\`; Since time.Time \`json:"since"\` }`
  - `func (t *Team) CheckStuck(now time.Time) error` (all projects not paused)
  - `func (t *Team) StuckTasks(projectID int64, now time.Time) ([]StuckTask, error)` (only the visible ones; always non-nil)
  - `func (t *Team) Nudge(taskID int64, now time.Time) error` (ErrNotStuck = 409)
  - `var ErrNotStuck = errors.New("the task is not stuck: nothing to nudge")`
  - `Team.now func() time.Time` (default `time.Now`), used by the ticker and by web.

- [ ] **Step 1: Tests** (`internal/team/stuck_test.go`). They use the `setup(t)` fixture (lead, Rook, Vera) and make the tasks "old" — setting `updated_at` directly in the DB isn't possible through the API — instead, the tests pass a `now` in the future relative to `UpdatedAt` (`task.UpdatedAt.Add(6*time.Minute)`). For an active project, the tests call resume first (or set `SetPaused(p.ID, false)`). Cases:

```go
// decision: Rook reported T-1 (review, stage lead), Lead is idle -> one nudge, then visible
func TestStuckDecisionNudgedOnceThenVisible(t *testing.T) {
	f := setup(t)
	f.st.SetPaused(f.p.ID, false)
	task := f.task(t, "A", f.rook, store.StatusReview) // existing helper: sets the status; checks ReviewStage = lead
	// deliver what Lead has in the queue, so it is idle
	markDelivered(t, f, f.lead)
	t0 := task.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(t0); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.st.HasUndelivered(f.lead.ID); !ok {
		t.Fatal("Lead trebuia trezit cu o nota")
	}
	got, _ := f.st.GetTask(task.ID)
	if got.NudgedAt == nil {
		t.Fatal("nudged_at nesetat")
	}
	// right after: not visible and nothing more is sent
	markDelivered(t, f, f.lead)
	f.tm.CheckStuck(t0.Add(time.Minute))
	if ok, _ := f.st.HasUndelivered(f.lead.ID); ok {
		t.Fatal("a doua impingere automata")
	}
	if st, _ := f.tm.StuckTasks(f.p.ID, t0.Add(time.Minute)); len(st) != 0 {
		t.Fatalf("prea devreme: %+v", st)
	}
	// after another 5 min: visible, still no nudge
	st, _ := f.tm.StuckTasks(f.p.ID, t0.Add(6*time.Minute))
	if len(st) != 1 || st[0].Kind != "decision" || st[0].AgentID != f.lead.ID {
		t.Fatalf("%+v", st)
	}
}
```

Other tests (write them out in full, in the same style):
- `TestStuckSkips`: no effect when (a) the project is paused, (b) Lead has undelivered messages, (c) Lead has an open question (`AskUser` with Caller Lead), (d) the task is `ByUser` (created with `UserCreateTask`), (e) the task is `blocked`, (f) `now - UpdatedAt < 5 min`, (g) Lead has an active run (start a run with `mustReconcile` after a `UserMessage` and don't finish it).
- `TestStuckOrphanRequeued`: an In progress task at Rook with no active run (after `f.fs.finish` with `RunStopped` + setting `in_progress` manually, or create it and set the status) -> `CheckStuck` puts it `queued` and `NudgedAt != nil` (requeue with SaveTask BEFORE SetTaskNudged); note "Foreman requeued T-…".
- `TestStuckSubLeadWaitingForSubtasks`: an In progress task of a sub-lead with an unfinished sub-task -> it is not an orphan.
- `TestStuckOneNotePerAgent`: two tasks in review at Lead -> a single undelivered note that contains both references.
- `TestNudgeManual`: `Nudge` on a task in review at an idle Lead (even if < 5 min) -> note + `nudged_at`; `Nudge` on a `done` task -> `ErrNotStuck`; on a paused project -> `ErrNotStuck`.

(If the `f.task` helper can't put `review` with `ReviewStage = lead`, set the fields on the task and call `f.st.SaveTask`. `markDelivered(t, f, agent)`: lists `Undelivered(agent.ID)` and calls `MarkDelivered`.)

- [ ] **Step 2: RED**

- [ ] **Step 3: `stuck.go`**

```go
package team

// The stuck tasks detector: a task that hasn't changed for
// stuckAfter and that nobody moves gets an automatic nudge (once);
// if it still sits there, it appears in "Needs you" (StuckTasks) with Nudge again.

const stuckAfter = 5 * time.Minute

var ErrNotStuck = errors.New("the task is not stuck: nothing to nudge")

type StuckTask struct { ... } // as in Interfaces

// stuckKind says whether the task is stuck (no time threshold): "decision" with the agent
// that must decide, or "orphan" with the assignee. Called with t.work held.
func (t *Team) stuckKind(task store.Task, agents []store.Agent, tasks []store.Task, open []store.Question) (string, store.Agent, bool) {
	hasOpenQuestion := func(agentID int64) bool {
		for _, q := range open {
			if q.AgentID == agentID {
				return true
			}
		}
		return false
	}
	switch task.Status {
	case store.StatusReview:
		id := decisionOwner(task, agents)
		if id == 0 {
			return "", store.Agent{}, false // the user decides: has buttons on the board
		}
		a, ok := store.FindAgent(agents, id)
		if !ok || t.isActive(a.ID) || hasOpenQuestion(a.ID) {
			return "", store.Agent{}, false
		}
		if waiting, err := t.st.HasUndelivered(a.ID); err != nil || waiting {
			return "", store.Agent{}, false
		}
		return "decision", a, true
	case store.StatusInProgress:
		a, ok := store.FindAgent(agents, task.AssigneeID)
		if !ok || t.isActive(a.ID) || !allSubtasksDone(task.ID, tasks) {
			return "", store.Agent{}, false
		}
		for _, q := range open {
			if q.TaskID != nil && *q.TaskID == task.ID {
				return "", store.Agent{}, false
			}
		}
		return "orphan", a, true
	}
	return "", store.Agent{}, false
}
```

(If `allSubtasksDone` has a different signature, adapt; a task with no sub-tasks must count as "done".)

`CheckStuck(now)`: lock `t.work`; for each project from `ListProjects` that is not `Paused`: load the agents, the tasks, `ListOpenQuestions`; for each task with `now.Sub(task.UpdatedAt) >= stuckAfter` and `NudgedAt == nil` and `stuckKind` ok -> group: `decision` by agent (list of tasks), `orphan` directly. For each decision group: `t.note(..., agent.ID, nudgeText(...), false)` + `t.note(..., agent.ID, "Foreman nudged <Name>: <refs> waiting for a decision.", true)` + `SetTaskNudged` for each task. For orphan: `task.Status = queued; SaveTask; SetTaskNudged(task.ID, now); emit task; delivered note`. Remember the touched projects; after `t.work.Unlock()`, `Kick` for each.

`nudgeText(agent, tasks, agents)`: if all the tasks are at stage `reviewer` for this agent: `"<refs> <is|are> waiting for your review: call review_approve or review_reject. If you cannot decide without the user, call ask_user."`; otherwise `"<refs> <is|are> waiting for your decision: call accept_task or send_back. If you cannot decide without the user, call ask_user."` (refs = "T-2, T-3").

`StuckTasks(projectID, now)`: lock `t.work`; if the project is paused -> empty list; otherwise the tasks with `NudgedAt != nil && now.Sub(*NudgedAt) >= stuckAfter` and `stuckKind` ok -> `StuckTask{..., Since: task.UpdatedAt}`.

`Nudge(taskID, now)`: lock `t.work`; task, project (paused -> ErrNotStuck), `stuckKind` (no threshold) -> !ok -> ErrNotStuck; otherwise the same nudge as in CheckStuck for this single task (decision: undelivered note + delivered note; orphan: requeue) and `SetTaskNudged(now)`; unlock; Kick. Extract the nudge into a shared function `nudgeLocked(...)` used by both (no duplication).

- [ ] **Step 4: Ticker** — in `Team` add `now func() time.Time` (in `New`: `now: time.Now`). In `Run`:

```go
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := t.CheckStuck(t.now()); err != nil {
				log.Printf("stuck tasks: %v", err)
			}
			continue
		case <-t.wake:
		}
		// ... the rest as now
```

Also add the method `func (t *Team) Now() time.Time { return t.now() }` for web.

- [ ] **Step 5: GREEN** — `go test -race ./internal/team/ && go vet ./... && go test ./...` + cross-compile.

- [ ] **Step 6: Commit** — `git commit -m "team: stuck tasks detector (automatic nudge once, manual nudge)"`

---

### Task 3: Web: `stuck`, `stuckTasks`, the nudge route

**Files:** Modify `internal/web/api_projects.go`, `internal/web/server.go`; Create `internal/web/api_nudge.go` (or in `api_tasks.go`); Test `internal/web/stuck_test.go`.

**Interfaces — Produces:** `projectDetail.Stuck []team.StuckTask \`json:"stuck"\`` (always non-nil); `projectCard.StuckTasks int \`json:"stuckTasks"\``; `POST /api/tasks/{id}/nudge` -> 204; 409 (`ErrNotStuck`); 404.

- [ ] **Step 1: Test** — create a project + worker, a task in review at the lead (as in Task 2), active project; `GET /api/projects/{id}` has `stuck: []`; `POST /api/tasks/{id}/nudge` -> 204 and Lead has undelivered messages; on a `done` task -> 409; nonexistent -> 404. For a visible `stuck` use `e.tm.CheckStuck` / `StuckTasks` directly with a `now` in the future and only check that the JSON has the field (visibility is tested in team).

- [ ] **Step 2: RED**, **Step 3:** in `getProject`: `d.Stuck, err = s.team.StuckTasks(p.ID, s.team.Now())`; in `card()`: `c.StuckTasks = len(stuck)` (the same function). Nudge handler: `pathID`, `err := s.team.Nudge(id, s.team.Now())`; `errors.Is(err, team.ErrNotStuck)` -> 409 with the error's message; otherwise `fail`/204. The route `POST /api/tasks/{id}/nudge`.

- [ ] **Step 4: GREEN**, **Step 5: Commit** — `git commit -m "api: stuck tasks and nudge"`

---

### Task 4: UI

**Files:** Modify `internal/web/static/js/workspace.js`, `internal/web/static/js/projects.js`, `internal/web/static/js/questions.js` (or a new file `stuck.js`), `internal/web/static/app.css`.

- [ ] **Step 1: The strip** (`workspace.js`, `renderNeeds`): `const stuck = state.project.stuck || []`; the key becomes `questions.map(q=>"q"+q.id).concat(stuck.map(s=>"s"+s.taskId)).join(",")`; `needsBox.hidden = !(questions.length + stuck.length)`; the title `Needs you (${questions.length + stuck.length})`; the rows: first the questions, then `...stuck.map(stuckNode)`.

`stuckNode(s)` (a new component, `stuckBox(s, { agent, projectId, onDone })` exported from a new `stuck.js`):

```js
// stuckBox: a task that no longer moves, with the responsible agent.
export function stuckBox(s, { agent, projectId, onDone }) {
  const mins = Math.max(1, Math.round((Date.now() - new Date(s.since)) / 60000));
  const why = s.kind === "orphan"
    ? `in progress but nothing is running · ${mins} min`
    : `waiting for ${s.agentName} to decide · ${mins} min`;
  const nudge = el("button", { type: "button", class: "btn small primary", onclick: async () => {
    nudge.disabled = true;
    try { await api(`/api/tasks/${s.taskId}/nudge`, { method: "POST" }); await onDone?.(); }
    catch (err) { toast(err.message); nudge.disabled = false; }
  } }, "Nudge again");
  return el("div", { class: "question stuck" },
    el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
      el("strong", {}, `${s.ref} · ${s.title}`)),
    el("p", { class: "question-text" }, why),
    el("div", { class: "actions" }, nudge,
      el("a", { class: "btn small", href: `#/p/${projectId}/team/${s.agentId}` }, `Open ${s.agentName}`)));
}
```

(On click on "Open", the right panel must be Chat: if `update()` opens Details for `team/<id>`, set `state.panel = "chat"` when the route comes from this link — e.g. an `href` with a suffix `#/p/<id>/team/<agentId>` and an `onclick` handler that sets `state.panel = "chat"` before navigating; pick the minimal variant that works.)

- [ ] **Step 2: Card** (`projects.js`): the badge number = `(p.openQuestions || 0) + (p.stuckTasks || 0)`; the class `needs-you-card` according to the same total.

- [ ] **Step 3: Board** (`workspace.js`, `taskCard`): if `(state.project.stuck || []).some((s) => s.taskId === t.id)`, add `el("span", { class: "badge-stuck", title: "No one is moving this task" }, "stuck")` (`cond ? x : null`).

- [ ] **Step 4: CSS**: `.badge-stuck { font-size: 11px; font-weight: 600; color: var(--amber); margin-left: auto; }` (and any adjustment for `.question.stuck`).

- [ ] **Step 5: Verification** — the `.mjs` loop, `go test ./internal/web/`, `go vet ./...`. **Commit** — `git commit -m "ui: stuck tasks in Needs you, on the card and on the board"`

---

### Task 5: Browser verification and CLAUDE.md

- [ ] Test instance (7789, temporary HOME, fake claude). To avoid waiting 5 minutes: prepare in the test DB a task in review with an old `updated_at` and `nudged_at` (direct UPDATE in sqlite on the test copy), so that it is visible immediately; check the strip, Nudge again (the undelivered message to the decider / a run started), Open <agent> (the Chat panel), the badge on the card, the "stuck" label on the board; and that the answer typed in an open question stays across reloads.
- [ ] CLAUDE.md, "Status": `Done (stuck tasks, spec in docs/superpowers/specs/2026-10-01-foreman-stuck-tasks-design.md): check every 1 min; a task not moved for 5 min (decision at an idle agent or In progress without a run) is nudged automatically once, then appears in "Needs you" with Nudge again.` + commit.
