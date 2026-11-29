package team

import (
	"strings"
	"testing"
	"time"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// autonomous starts full autonomy mode on the fixture's project.
func autonomous(t *testing.T, f *fixture) {
	t.Helper()
	f.p.Autonomy = true
	if err := f.st.UpdateProject(f.p); err != nil {
		t.Fatal(err)
	}
}

// hasEvent looks in the task's history for an event with the given kind, actor and text.
func hasEvent(t *testing.T, f *fixture, taskID int64, kind, actor, text string) bool {
	t.Helper()
	evs, err := f.st.ListTaskEvents(taskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == kind && e.Actor == actor && e.Text == text {
			return true
		}
	}
	return false
}

// userTaskInReview: task created from the board for who, reported (in Review at the lead).
func userTaskInReview(t *testing.T, f *fixture, who store.Agent) store.Task {
	t.Helper()
	task, err := f.tm.UserCreateTask(f.p.ID, "A", "", who.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	task.Status = store.StatusInProgress
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.ReportDone(f.workerCaller(who, task.ID), "", "A is done"); err != nil {
		t.Fatal(err)
	}
	return f.wantStatus(t, task.Number, store.StatusReview)
}

const blockedRootNote = "T-1 is blocked after 3 rejections or send-backs. As the root lead in full autonomy, decide: " +
	"accept_task to take it as it is, or send_back with clear feedback for one more try. " +
	"If it is blocked again it will be accepted automatically."

func TestAutonomyAskUserAnswersWithoutQuestion(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	text, err := f.tm.AskUser(f.workerCaller(f.rook, task.ID), "Which database?", []string{"MySQL", "SQLite"})
	want := "Full autonomy is on: the user will not answer. Decide yourself, state your assumption, and continue."
	if err != nil || text != want {
		t.Fatalf("%q %v", text, err)
	}
	if qs, _ := f.st.ListOpenQuestions(f.p.ID); len(qs) != 0 {
		t.Fatalf("no questions in autonomous mode: %+v", qs)
	}
	if f.hasMessage(f.rook.ID, "Asked you") {
		t.Fatal("no note in autonomous mode")
	}
	if waiting, _ := f.st.HasOpenQuestionForTask(task.ID); waiting {
		t.Fatal("the task does not go to waiting")
	}
}

func TestAutonomyUserTaskDecidedByRoot(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	task := userTaskInReview(t, f, f.rook)
	if !f.hasMessage(f.lead.ID, "(review)") {
		t.Fatal("the root receives the review note")
	}
	if f.tm.UserDecides(task, mustAgents(t, f), f.p.Autonomy) {
		t.Fatal("in autonomous mode the root decides, not the user")
	}
	if text, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err != nil || text != "T-1 is Done." {
		t.Fatalf("the root accepts: %q %v", text, err)
	}
	f.wantStatus(t, 1, store.StatusDone)

	// send_back from the root
	userTaskInReview(t, f, f.rook)
	if _, err := f.tm.SendBack(f.workerCaller(f.vera, 0), "T-2", "x"); err == nil {
		t.Fatal("a worker does not decide")
	}
	if text, err := f.tm.SendBack(f.leadCaller(), "T-2", "better"); err != nil || !strings.Contains(text, "sent back to Rook (1/3)") {
		t.Fatalf("the root sends it back: %q %v", text, err)
	}
	f.wantStatus(t, 2, store.StatusQueued)

	// the user can still decide from the board
	t3 := userTaskInReview(t, f, f.rook)
	if err := f.tm.UserDecide(t3.ID, true, "", nil); err != nil {
		t.Fatalf("the user also decides in autonomous mode: %v", err)
	}
	f.wantStatus(t, 3, store.StatusDone)
}

func TestAutonomyReviewerApprovedUserTaskGoesToRoot(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	wes := f.agent(t, "Wes", &f.lead, &f.vera)
	userTaskInReview(t, f, wes)
	vc := f.workerCaller(f.vera, 0)
	vc.IsReviewer = true
	text, err := f.tm.ReviewApprove(vc, "T-1", "")
	if err != nil || text != "T-1 went to Lead for a decision." {
		t.Fatalf("%q %v", text, err)
	}
	got := f.wantStatus(t, 1, store.StatusReview)
	if f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) || !f.hasMessage(f.lead.ID, "Vera approved T-1") {
		t.Fatalf("after the reviewer the root decides: %+v", got)
	}
}

// task created from the board for the root: not accepted automatically even in
// autonomous mode (with or without report_done), the user decides
func TestAutonomyUserTaskOnRootStaysForUser(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	if _, err := f.tm.UserCreateTask(f.p.ID, "A", "", f.lead.ID, 0); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, Result: "Option 1 or 2? I need the domain."})
	got := f.wantStatus(t, 1, store.StatusReview)
	if !f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) {
		t.Fatalf("the user decides: %+v", got)
	}
	if hasEvent(t, f, got.ID, "accepted", actorHobStack, autoAcceptText) {
		t.Fatal("no automatic accept")
	}

	// root with a reviewer: after approval the user decides
	solo := f.agent(t, "Solo", nil, &f.vera)
	if _, err := f.tm.UserCreateTask(f.p.ID, "B", "", solo.ID, 0); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, solo).ID, runner.Outcome{Status: store.RunDone, Result: "done"})
	f.wantStatus(t, 2, store.StatusReview)
	vc := f.workerCaller(f.vera, 0)
	vc.IsReviewer = true
	if text, err := f.tm.ReviewApprove(vc, "T-2", ""); err != nil || text != "T-2 went to the user for a decision." {
		t.Fatalf("%q %v", text, err)
	}
	got = f.wantStatus(t, 2, store.StatusReview)
	if !f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) {
		t.Fatalf("after the reviewer the user decides: %+v", got)
	}
}

// task not from the board, assigned to a root without a decider: automatic Done;
// with reported = false (an agent that stopped without report_done) it stays with the user
func TestAutonomyRootAssigneeAutoDone(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	solo := f.agent(t, "Solo", nil, nil)
	t1 := f.task(t, "A", solo, store.StatusInProgress)
	t1.CreatorID = nil // created by a deleted lead
	t1.Result = "done"
	if _, err := f.tm.toReview(&t1, solo, mustAgents(t, f), "Solo finished", taskNote{}, true); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 1, store.StatusDone)
	if !hasEvent(t, f, got.ID, "accepted", actorHobStack, autoAcceptText) {
		t.Fatal("the automatic accept event is missing")
	}
	if f.hasMessage(solo.ID, "The user decides") {
		t.Fatal("no note for the user in autonomous mode")
	}

	t2 := f.task(t, "B", solo, store.StatusInProgress)
	t2.CreatorID = nil
	t2.Result = "question"
	if _, err := f.tm.toReview(&t2, solo, mustAgents(t, f), "Solo finished", taskNote{}, false); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 2, store.StatusBlocked)
}

// a failed run is never accepted automatically: without a decider it stays with the user
func TestAutonomyRootRunFailedStaysForUser(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	if _, err := f.tm.UserCreateTask(f.p.ID, "A", "", f.lead.ID, 0); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunFailed, Error: "boom"})
	got := f.wantStatus(t, 1, store.StatusReview)
	if !f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) {
		t.Fatalf("failed run with no decider: the user decides: %+v", got)
	}
}

// in autonomous mode a blocked task is decided by the root (not the intermediate creator)
func TestAutonomyBlockedOwnerIsRoot(t *testing.T) {
	f := setup(t)
	mid := f.agent(t, "Mid", &f.lead, nil)
	w := f.agent(t, "W", &mid, nil)
	task := f.task(t, "A", w, store.StatusBlocked)
	task.CreatorID = &mid.ID
	agents := mustAgents(t, f)
	if id := decisionOwnerIn(task, agents, true); id != f.lead.ID {
		t.Fatalf("autonomous: %d, want root %d", id, f.lead.ID)
	}
	if id := decisionOwnerIn(task, agents, false); id != mid.ID {
		t.Fatalf("without autonomy: %d, want the creator %d", id, mid.ID)
	}
}

// send back from the board does not trigger automatic accept, not even on an escalated task
func TestAutonomyUserSendBackNeverAutoDone(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	task := userTaskInReview(t, f, f.rook)
	task.SendBacks, task.Escalated = MaxSendBacks-1, true
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.UserDecide(task.ID, false, "once more", nil); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusBlocked)
	if hasEvent(t, f, task.ID, "accepted", actorHobStack, autoAcceptAfterText) {
		t.Fatal("the user's decision does not auto-accept")
	}
}

func TestAutonomyBlockedEscalatesToRoot(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	f.task(t, "A", f.rook, store.StatusReview)
	review := func() {
		got, _ := f.st.GetTaskByNumber(f.p.ID, 1)
		got.Status, got.ReviewStage = store.StatusReview, store.StageLead
		f.st.SaveTask(&got)
	}
	for i := 0; i < 2; i++ {
		if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "better"); err != nil {
			t.Fatal(err)
		}
		review()
	}
	text, err := f.tm.SendBack(f.leadCaller(), "T-1", "still no")
	if err != nil || text != "T-1 was sent back 3 times and is now blocked; Lead decides." {
		t.Fatalf("third send: %q %v", text, err)
	}
	f.wantStatus(t, 1, store.StatusBlocked)
	if !f.hasMessage(f.lead.ID, blockedRootNote) || f.hasMessage(f.lead.ID, "The user decides") {
		t.Fatal("the root receives the autonomy note")
	}

	// the root sends back a blocked task: one more attempt
	text, err = f.tm.SendBack(f.leadCaller(), "T-1", "last attempt")
	if err != nil || !strings.Contains(text, "sent back to Rook (2/3)") {
		t.Fatalf("send_back on Blocked: %q %v", text, err)
	}
	got := f.wantStatus(t, 1, store.StatusQueued)
	if !got.Escalated || got.SendBacks != MaxSendBacks-1 || got.Feedback != "last attempt" {
		t.Fatalf("%+v", got)
	}

	// the second block: automatic Done, no loop
	review()
	text, err = f.tm.SendBack(f.leadCaller(), "T-1", "still no")
	if err != nil || !strings.Contains(text, "accepted automatically") {
		t.Fatalf("second block: %q %v", text, err)
	}
	done := f.wantStatus(t, 1, store.StatusDone)
	if !hasEvent(t, f, done.ID, "accepted", actorHobStack, "Accepted automatically after repeated send-backs (full autonomy)") {
		t.Fatal("the automatic accept event is missing")
	}
	if !f.hasMessage(f.lead.ID, "accepted automatically after repeated send-backs") {
		t.Fatal("the root learns about the accept")
	}
}

func TestAutonomyOnlyRootSendsBackBlocked(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	mid := f.agent(t, "Mid", &f.lead, nil)
	w := f.agent(t, "W", &mid, nil)
	task := f.task(t, "A", w, store.StatusBlocked)
	task.CreatorID = &mid.ID
	task.SendBacks = MaxSendBacks
	f.st.SaveTask(&task)
	midCaller := f.workerCaller(mid, 0)
	if _, err := f.tm.SendBack(midCaller, "T-1", "x"); err == nil {
		t.Fatal("an intermediate boss does not send a blocked task back")
	}
	f.wantStatus(t, 1, store.StatusBlocked)
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "x"); err != nil {
		t.Fatalf("the root can: %v", err)
	}
	if got := f.wantStatus(t, 1, store.StatusQueued); !got.Escalated {
		t.Fatalf("%+v", got)
	}
}

// same scenario without autonomy: today's behavior
func TestAutonomyOffUnchanged(t *testing.T) {
	f := setup(t)
	task := userTaskInReview(t, f, f.rook)
	if !f.tm.UserDecides(task, mustAgents(t, f), f.p.Autonomy) {
		t.Fatal("without autonomy the user decides")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err == nil {
		t.Fatal("without autonomy the root does not decide the user's tasks")
	}
	if text, _ := f.tm.AskUser(f.workerCaller(f.rook, task.ID), "What?", nil); !strings.Contains(text, "Question sent to the user") {
		t.Fatalf("ask_user normal: %q", text)
	}

	f.task(t, "B", f.rook, store.StatusReview)
	for i := 0; i < 3; i++ {
		if _, err := f.tm.SendBack(f.leadCaller(), "T-2", "x"); err != nil {
			t.Fatal(err)
		}
		got, _ := f.st.GetTaskByNumber(f.p.ID, 2)
		if got.Status == store.StatusBlocked {
			break
		}
		got.Status, got.ReviewStage = store.StatusReview, store.StageLead
		f.st.SaveTask(&got)
	}
	f.wantStatus(t, 2, store.StatusBlocked)
	if !f.hasMessage(f.lead.ID, "T-2 is blocked after 3 rejections or send-backs. The user decides.") {
		t.Fatal("today's note")
	}
	if _, err := f.tm.SendBack(f.leadCaller(), "T-2", "x"); err == nil || !strings.Contains(err.Error(), "only tasks in review can be sent back") {
		t.Fatalf("without autonomy send_back on Blocked is refused: %v", err)
	}
}

func TestRootOf(t *testing.T) {
	f := setup(t)
	mid := f.agent(t, "Mid", &f.lead, nil)
	w := f.agent(t, "W", &mid, nil)
	agents := mustAgents(t, f)
	if r, ok := rootOf(w.ID, agents); !ok || r.ID != f.lead.ID {
		t.Fatalf("%+v %v", r, ok)
	}
	if r, ok := rootOf(f.lead.ID, agents); !ok || r.ID != f.lead.ID {
		t.Fatalf("the root itself: %+v %v", r, ok)
	}
	if _, ok := rootOf(9999, agents); ok {
		t.Fatal("nonexistent agent")
	}
}

// in autonomous mode a blocked task is a decision of the root: the detector nudges it;
// without autonomy the detector does nothing (the user decides)
func TestAutonomyBlockedTaskNudgesRoot(t *testing.T) {
	for _, auto := range []bool{true, false} {
		f := setup(t)
		if auto {
			autonomous(t, f)
		}
		f.st.SetPaused(f.p.ID, false)
		task := f.task(t, "A", f.rook, store.StatusBlocked)
		markDelivered(t, f, f.lead)
		if err := f.tm.CheckStuck(task.UpdatedAt.Add(10 * time.Minute)); err != nil {
			t.Fatal(err)
		}
		notes := undelivered(t, f, f.lead)
		got, _ := f.st.GetTask(task.ID)
		if auto {
			if len(notes) != 1 || !strings.Contains(notes[0].Text, "T-1 is waiting for your decision: call accept_task or send_back") || got.NudgedAt == nil {
				t.Fatalf("autonomous: root nudged: %+v %+v", notes, got)
			}
		} else if len(notes) != 0 || got.NudgedAt != nil {
			t.Fatalf("without autonomy nothing: %+v %+v", notes, got)
		}
	}
}

// a failed run is never accepted automatically: escalated task, the worker's
// run fails, the root sends it back -> Blocked at the user
func TestAutonomyEscalatedFailedRunNotAutoDone(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	task := f.task(t, "A", f.rook, store.StatusBlocked)
	task.SendBacks = MaxSendBacks
	f.st.SaveTask(&task)
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "once more"); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunFailed, Error: "boom"})
	f.wantStatus(t, 1, store.StatusReview)

	text, err := f.tm.SendBack(f.leadCaller(), "T-1", "still no")
	if err != nil || text != "T-1 was sent back 3 times and is now blocked. The user decides what happens to it." {
		t.Fatalf("%q %v", text, err)
	}
	got := f.wantStatus(t, 1, store.StatusBlocked)
	if hasEvent(t, f, got.ID, "accepted", actorHobStack, autoAcceptAfterText) {
		t.Fatal("a failed run is not auto-accepted")
	}
	if !hasEvent(t, f, got.ID, "blocked", actorHobStack, "Blocked after 3 send-backs: the last run failed, you decide") {
		t.Fatal("the blocking event with the reason is missing")
	}
	if !f.hasMessage(f.lead.ID, "T-1 is blocked after 3 rejections or send-backs. The user decides.") {
		t.Fatal("the note as without autonomy")
	}
	// the root can no longer give another attempt, and the detector does not nudge it
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "x"); err == nil || !strings.Contains(err.Error(), "the user decides") {
		t.Fatalf("send_back on Blocked after a failed run: %v", err)
	}
	f.st.SetPaused(f.p.ID, false)
	markDelivered(t, f, f.lead)
	if err := f.tm.CheckStuck(got.UpdatedAt.Add(10 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.st.HasUndelivered(f.lead.ID); ok {
		t.Fatal("the detector does not nudge the root for a task left to the user")
	}
}

// in a stage, an agent that stops without report_done is not accepted
// automatically in autonomous mode, even if there is nobody to decide: it stays with the user
func TestAutonomyStageRunWithoutReportNotAutoDone(t *testing.T) {
	f := setup(t)
	autonomous(t, f)
	solo := f.agent(t, "Solo", nil, nil)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{solo.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: solo.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, solo).ID, runner.Outcome{Status: store.RunDone, Result: "which option?"})
	got := f.wantStatus(t, 1, store.StatusReview)
	if hasEvent(t, f, got.ID, "accepted", actorHobStack, autoAcceptText) {
		t.Fatal("no automatic accept")
	}
}

// recurring task with auto-accept on the root: the root's answer is the report,
// so it is accepted automatically as before
func TestRecurringAutoAcceptOnRoot(t *testing.T) {
	f := setup(t)
	r := f.recurring(t, RecurringInput{Title: "Daily", AssigneeID: f.lead.ID, Schedule: daily9, Enabled: true, AutoAccept: true}, at("2026-10-05 08:00"))
	if _, err := f.tm.RunRecurringNow(r.ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.lead).ID, runner.Outcome{Status: store.RunDone, Result: "done"})
	got := f.wantStatus(t, 1, store.StatusDone)
	if !hasEvent(t, f, got.ID, "accepted", actorHobStack, recurringAcceptText) {
		t.Fatal("the automatic accept is missing")
	}
}
