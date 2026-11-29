package team

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// markDelivered empties the agent's queue, so it is idle for the detector.
func markDelivered(t *testing.T, f *fixture, a store.Agent) {
	t.Helper()
	msgs, err := f.st.Undelivered(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	if err := f.st.MarkDelivered(ids); err != nil {
		t.Fatal(err)
	}
}

// undelivered returns the messages in the agent's queue.
func undelivered(t *testing.T, f *fixture, a store.Agent) []store.Message {
	t.Helper()
	msgs, err := f.st.Undelivered(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// decision: Rook reported T-1 (review, stage lead), Lead is idle -> one nudge, then visible
func TestStuckDecisionNudgedOnceThenVisible(t *testing.T) {
	f := setup(t)
	f.st.SetPaused(f.p.ID, false)
	task := f.task(t, "A", f.rook, store.StatusReview)
	if task.ReviewStage != store.StageLead {
		t.Fatalf("stage: %q", task.ReviewStage)
	}
	markDelivered(t, f, f.lead)
	t0 := task.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(t0); err != nil {
		t.Fatal(err)
	}
	notes := undelivered(t, f, f.lead)
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "T-1 is waiting for your decision: call accept_task or send_back") {
		t.Fatalf("Lead should have been woken with a note: %+v", notes)
	}
	if !f.hasMessage(f.lead.ID, "HobStack nudged "+f.lead.Name+": T-1 is waiting for a decision.") {
		t.Fatal("the delivered note is missing from the thread")
	}
	got, _ := f.st.GetTask(task.ID)
	if got.NudgedAt == nil || !got.NudgedAt.Equal(t0) {
		t.Fatalf("nudged_at: %v", got.NudgedAt)
	}
	if got.Status != store.StatusReview || !got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatalf("the nudge does not change the state: %+v", got)
	}

	// right after: not visible and nothing is sent anymore
	markDelivered(t, f, f.lead)
	if err := f.tm.CheckStuck(t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.st.HasUndelivered(f.lead.ID); ok {
		t.Fatal("second automatic nudge")
	}
	if st, _ := f.tm.StuckTasks(f.p.ID, t0.Add(time.Minute)); len(st) != 0 {
		t.Fatalf("too early: %+v", st)
	}

	// after another 5 min: visible, still no nudge
	f.tm.CheckStuck(t0.Add(6 * time.Minute))
	if ok, _ := f.st.HasUndelivered(f.lead.ID); ok {
		t.Fatal("automatic nudge once it is visible")
	}
	st, err := f.tm.StuckTasks(f.p.ID, t0.Add(6*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 1 || st[0].Kind != "decision" || st[0].AgentID != f.lead.ID || st[0].AgentName != f.lead.Name ||
		st[0].TaskID != task.ID || st[0].Ref != "T-1" || st[0].Title != "A" || !st[0].Since.Equal(task.UpdatedAt) {
		t.Fatalf("%+v", st)
	}

	// a state change (SaveTask) clears the nudge: no longer visible
	got.Status = store.StatusDone
	f.st.SaveTask(&got)
	if st, _ := f.tm.StuckTasks(f.p.ID, t0.Add(20*time.Minute)); st == nil || len(st) != 0 {
		t.Fatalf("want an empty non-nil list: %#v", st)
	}
}

// TestStuckSkips: in each case the detector does nothing.
func TestStuckSkips(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, f *fixture) (store.Task, time.Duration)
	}{
		{"paused project", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			task := f.task(t, "A", f.rook, store.StatusReview)
			f.st.SetPaused(f.p.ID, true)
			return task, 6 * time.Minute
		}},
		{"undelivered messages", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			task := f.task(t, "A", f.rook, store.StatusReview)
			f.tm.note(f.p.ID, f.lead.ID, "Rook finished T-1", false)
			return task, 6 * time.Minute
		}},
		{"open question", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			task := f.task(t, "A", f.rook, store.StatusReview)
			c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, IsLead: true}
			if _, err := f.tm.AskUser(c, "Accept T-1?", nil); err != nil {
				t.Fatal(err)
			}
			return task, 6 * time.Minute
		}},
		{"the user decides", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			task, err := f.tm.UserCreateTask(f.p.ID, "A", "", f.rook.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			task.Status, task.ReviewStage = store.StatusReview, store.StageLead
			f.st.SaveTask(&task)
			return task, 6 * time.Minute
		}},
		{"blocked", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			return f.task(t, "A", f.rook, store.StatusBlocked), 6 * time.Minute
		}},
		{"too recent", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			return f.task(t, "A", f.rook, store.StatusReview), 4 * time.Minute
		}},
		{"active run", func(t *testing.T, f *fixture) (store.Task, time.Duration) {
			task := f.task(t, "A", f.rook, store.StatusReview)
			if _, err := f.tm.UserMessage(f.lead.ID, "Hello", nil); err != nil {
				t.Fatal(err)
			}
			mustReconcile(t, f) // starts Lead's run; we do not finish it
			if f.tm.ActiveRunID(f.lead.ID) == "" {
				t.Fatal("Lead should have run")
			}
			return task, 6 * time.Minute
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			markDelivered(t, f, f.lead)
			task, after := c.prepare(t, f)
			before := len(undelivered(t, f, f.lead))
			now := task.UpdatedAt.Add(after)
			if err := f.tm.CheckStuck(now); err != nil {
				t.Fatal(err)
			}
			if n := len(undelivered(t, f, f.lead)); n != before {
				t.Fatalf("new notes for Lead: %d -> %d", before, n)
			}
			got, _ := f.st.GetTask(task.ID)
			if got.NudgedAt != nil || got.Status != task.Status {
				t.Fatalf("task touched: %+v", got)
			}
			if st, err := f.tm.StuckTasks(f.p.ID, now.Add(time.Hour)); err != nil || len(st) != 0 {
				t.Fatalf("%+v %v", st, err)
			}
			if err := f.tm.Nudge(task.ID, now); !errors.Is(err, ErrNotStuck) && c.name != "too recent" {
				t.Fatalf("Nudge: %v", err)
			}
		})
	}
}

// orphan: In progress with Rook without an active run -> back to the queue, nudged
func TestStuckOrphanRequeued(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	now := task.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(now); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusQueued || got.AssigneeID != f.rook.ID {
		t.Fatalf("%+v", got)
	}
	if got.NudgedAt == nil || !got.NudgedAt.Equal(now) {
		t.Fatalf("nudged_at: %v (requeue should have happened before SetTaskNudged)", got.NudgedAt)
	}
	if !f.hasMessage(f.rook.ID, "HobStack requeued T-1: it was in progress with nothing running.") {
		t.Fatal("the requeue note is missing")
	}
	// queued is not blocked: nothing visible
	if st, _ := f.tm.StuckTasks(f.p.ID, now.Add(time.Hour)); len(st) != 0 {
		t.Fatalf("%+v", st)
	}
	// a second tick while it sits in the queue does not requeue it and writes no more notes
	if err := f.tm.CheckStuck(now.Add(6 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	again, _ := f.st.GetTask(task.ID)
	if again.Status != store.StatusQueued || again.NudgedAt == nil || !again.NudgedAt.Equal(now) || !again.UpdatedAt.Equal(got.UpdatedAt) {
		t.Fatalf("requeued again: %+v", again)
	}
	if n := countMessages(t, f, f.rook, "HobStack requeued T-1"); n != 1 {
		t.Fatalf("requeue notes: %d", n)
	}
	// Kick was requested: reconciliation starts Rook
	mustReconcile(t, f)
	if f.tm.ActiveRunID(f.rook.ID) == "" {
		t.Fatal("Rook should have been restarted")
	}
}

// an orphan with an open question on the task waits for the user: not blocked
func TestStuckOrphanWaitingForAnswer(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, TaskID: task.ID, HasParent: true}
	if _, err := f.tm.AskUser(c, "Which DB?", nil); err != nil {
		t.Fatal(err)
	}
	f.tm.CheckStuck(task.UpdatedAt.Add(6 * time.Minute))
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusInProgress || got.NudgedAt != nil {
		t.Fatalf("%+v", got)
	}
}

// the sub-lead waiting for sub-tasks is not an orphan
func TestStuckSubLeadWaitingForSubtasks(t *testing.T) {
	f := setup(t)
	sam := f.agent(t, "Sam", &f.lead, nil)
	wes := f.agent(t, "Wes", &sam, nil)
	parent := f.task(t, "A", sam, store.StatusInProgress)
	sub := store.Task{ProjectID: f.p.ID, Title: "A1", AssigneeID: wes.ID, CreatorID: &sam.ID, ParentTaskID: &parent.ID}
	if err := f.st.CreateTask(&sub); err != nil {
		t.Fatal(err)
	}
	now := parent.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(now); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(parent.ID); got.Status != store.StatusInProgress || got.NudgedAt != nil {
		t.Fatalf("%+v", got)
	}
	if err := f.tm.Nudge(parent.ID, now); !errors.Is(err, ErrNotStuck) {
		t.Fatalf("Nudge: %v", err)
	}
}

// two tasks in review at Lead -> a single note containing both
func TestStuckOneNotePerAgent(t *testing.T) {
	f := setup(t)
	a := f.task(t, "A", f.rook, store.StatusReview)
	b := f.task(t, "B", f.vera, store.StatusReview)
	markDelivered(t, f, f.lead)
	if err := f.tm.CheckStuck(b.UpdatedAt.Add(6 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	notes := undelivered(t, f, f.lead)
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "T-1, T-2 are waiting for your decision") {
		t.Fatalf("%+v", notes)
	}
	if !f.hasMessage(f.lead.ID, "HobStack nudged "+f.lead.Name+": T-1, T-2 are waiting for a decision.") {
		t.Fatal("the delivered note is missing")
	}
	for _, task := range []store.Task{a, b} {
		if got, _ := f.st.GetTask(task.ID); got.NudgedAt == nil {
			t.Fatalf("%s not nudged", got.Ref())
		}
	}
}

// the reviewer gets the review text, not the decision one
func TestStuckReviewerText(t *testing.T) {
	f := setup(t)
	wes := f.agent(t, "Wes", &f.lead, &f.vera)
	task := f.task(t, "A", wes, store.StatusReview)
	task.ReviewStage = store.StageReviewer
	f.st.SaveTask(&task)
	if err := f.tm.CheckStuck(task.UpdatedAt.Add(6 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	notes := undelivered(t, f, f.vera)
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "T-1 is waiting for your review: call review_approve or review_reject") {
		t.Fatalf("%+v", notes)
	}
}

func TestNudgeManual(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusReview)
	markDelivered(t, f, f.lead)
	now := task.UpdatedAt.Add(time.Minute) // below the threshold: manual merge anyway
	if err := f.tm.Nudge(task.ID, now); err != nil {
		t.Fatal(err)
	}
	if notes := undelivered(t, f, f.lead); len(notes) != 1 || !strings.Contains(notes[0].Text, "T-1 is waiting for your decision") {
		t.Fatalf("%+v", notes)
	}
	if got, _ := f.st.GetTask(task.ID); got.NudgedAt == nil || !got.NudgedAt.Equal(now) {
		t.Fatalf("nudged_at: %v", got.NudgedAt)
	}

	// Done task: not blocked
	done := f.task(t, "B", f.vera, store.StatusDone)
	if err := f.tm.Nudge(done.ID, now); !errors.Is(err, ErrNotStuck) {
		t.Fatalf("Nudge on done: %v", err)
	}

	// project on pause: not blocked
	markDelivered(t, f, f.lead)
	f.st.SetPaused(f.p.ID, true)
	if err := f.tm.Nudge(task.ID, now); !errors.Is(err, ErrNotStuck) {
		t.Fatalf("Nudge on pause: %v", err)
	}

	// nonexistent task
	if err := f.tm.Nudge(9999, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Nudge inexistent: %v", err)
	}
}

// countMessages counts the agent's messages that contain the text.
func countMessages(t *testing.T, f *fixture, a store.Agent, text string) int {
	t.Helper()
	msgs, err := f.st.ListMessages(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if strings.Contains(m.Text, text) {
			n++
		}
	}
	return n
}

// an orphan requeued, started by reconciliation, orphaned again: it is no longer requeued
// automatically, but shown to the user (kind "orphan") after another stuckAfter
func TestStuckOrphanTwiceBecomesVisible(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	t0 := task.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusQueued {
		t.Fatalf("should have been requeued: %+v", got)
	}

	// reconciliation starts it: In progress, but the nudge stays recorded
	mustReconcile(t, f)
	if f.tm.ActiveRunID(f.rook.ID) == "" {
		t.Fatal("Rook should have been restarted")
	}
	started, _ := f.st.GetTask(task.ID)
	if started.Status != store.StatusInProgress || started.NudgedAt == nil || !started.NudgedAt.Equal(t0) {
		t.Fatalf("nudged_at should have been kept at start: %+v", started)
	}

	// the run disappears without moving the task (e.g. the process died strangely):
	// the task stays In progress without a run
	f.tm.mu.Lock()
	ar := f.tm.active[f.rook.ID]
	delete(f.tm.active, f.rook.ID)
	delete(f.tm.tokens, ar.token)
	f.tm.mu.Unlock()

	t1 := started.UpdatedAt.Add(6 * time.Minute)
	if t1.Before(t0) {
		t1 = t0
	}
	if err := f.tm.CheckStuck(t1); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusInProgress {
		t.Fatalf("requeued a second time: %+v", got)
	}
	if n := countMessages(t, f, f.rook, "HobStack requeued T-1"); n != 1 {
		t.Fatalf("requeue notes: %d", n)
	}
	st, err := f.tm.StuckTasks(f.p.ID, t1.Add(stuckAfter))
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 1 || st[0].Kind != "orphan" || st[0].TaskID != task.ID || st[0].AgentID != f.rook.ID {
		t.Fatalf("%+v", st)
	}

	// the normal end of a run (SaveTask in review) clears the nudge
	got.Status, got.ReviewStage = store.StatusReview, store.StageLead
	if err := f.st.SaveTask(&got); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.st.GetTask(task.ID); again.NudgedAt != nil {
		t.Fatalf("nudged_at should have been cleared: %v", again.NudgedAt)
	}
}

// when crossing the visibility threshold, CheckStuck sends a "task" event,
// so the open page reloads; before and after that tick, no
func TestStuckEmitsWhenItBecomesVisible(t *testing.T) {
	f := setup(t)
	f.st.SetPaused(f.p.ID, false)
	task := f.task(t, "A", f.rook, store.StatusReview)
	markDelivered(t, f, f.lead)
	t0 := task.UpdatedAt.Add(6 * time.Minute)
	if err := f.tm.CheckStuck(t0); err != nil {
		t.Fatal(err)
	}
	markDelivered(t, f, f.lead)

	events, cancel := f.tm.hub.Subscribe(f.p.ID)
	defer cancel()
	taskEvents := func() int {
		n := 0
		for {
			select {
			case raw := <-events:
				var ev struct {
					Type string     `json:"type"`
					Data store.Task `json:"data"`
				}
				if err := json.Unmarshal(raw, &ev); err != nil {
					t.Fatal(err)
				}
				if ev.Type == "task" && ev.Data.ID == task.ID {
					n++
				}
			default:
				return n
			}
		}
	}

	// ticks before the threshold: nothing
	f.tm.CheckStuck(t0.Add(4 * time.Minute))
	if n := taskEvents(); n != 0 {
		t.Fatalf("event too early: %d", n)
	}
	// the tick that crosses the threshold: one event
	f.tm.CheckStuck(t0.Add(stuckAfter + 30*time.Second))
	if n := taskEvents(); n != 1 {
		t.Fatalf("events at the threshold: %d", n)
	}
	// the next tick: nothing (only once)
	f.tm.CheckStuck(t0.Add(stuckAfter + 90*time.Second))
	if n := taskEvents(); n != 0 {
		t.Fatalf("repeated event: %d", n)
	}
}

// an orphan waiting for a command approval is not blocked
func TestStuckOrphanWaitingForAccess(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	f.st.RecordCommandRequest(f.p.ID, f.rook.ID, &task.ID, "git stash", "git stash")
	f.tm.CheckStuck(task.UpdatedAt.Add(6 * time.Minute))
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusInProgress || got.NudgedAt != nil {
		t.Fatalf("%+v", got)
	}
}
