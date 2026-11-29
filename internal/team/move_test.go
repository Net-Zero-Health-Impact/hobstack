package team

import (
	"errors"
	"strings"
	"testing"

	"hobstack/internal/store"
)

func TestMoveTable(t *testing.T) {
	f := setup(t)

	// Queued -> Done = Close
	q := f.task(t, "Close me", f.rook, store.StatusQueued)
	if err := f.tm.MoveTask(q.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(q.ID); got.Status != store.StatusDone || !strings.Contains(got.Result, "Closed by the user") {
		t.Fatalf("close: %+v", got)
	}

	// Done -> Queued = Reopen (reason required)
	if err := f.tm.MoveTask(q.ID, "queued", " "); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("reopen without a reason: %v", err)
	}
	if err := f.tm.MoveTask(q.ID, "queued", "Missing the footer"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(q.ID)
	if got.Status != store.StatusQueued || got.Feedback != "Missing the footer" || got.AssigneeID != f.rook.ID {
		t.Fatalf("reopen: %+v", got)
	}
	if !f.hasMessage(f.rook.ID, "The user reopened "+q.Ref()+": Missing the footer") {
		t.Fatal("the assignee did not get the reopen reason")
	}

	// In progress: refused in both directions
	ip := f.task(t, "Busy", f.rook, store.StatusInProgress)
	for _, to := range []string{"done", "queued"} {
		var me MoveError
		if err := f.tm.MoveTask(ip.ID, to, "x"); !errors.As(err, &me) {
			t.Fatalf("%s: %v", to, err)
		}
	}

	// Review decided by the lead: the user steps over it
	rv := f.task(t, "Review me", f.rook, store.StatusReview)
	if err := f.tm.MoveTask(rv.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(rv.ID); got.Status != store.StatusDone {
		t.Fatalf("accept over the lead: %s", got.Status)
	}
	events, _ := f.st.ListTaskEvents(rv.ID)
	if last := events[len(events)-1]; !strings.Contains(last.Text, "instead of "+f.lead.Name) {
		t.Fatalf("event: %+v", last)
	}
	// the lead learns that the user decided in their place
	if !f.hasMessage(f.lead.ID, "The user decided "+rv.Ref()+" for you: accepted.") {
		t.Fatal("the lead did not get the decision note")
	}

	// Review -> Queued = Send back, reason required
	rv2 := f.task(t, "Send me back", f.rook, store.StatusReview)
	if err := f.tm.MoveTask(rv2.ID, "queued", ""); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("send back without a reason: %v", err)
	}
	if err := f.tm.MoveTask(rv2.ID, "queued", "Use the brand colors"); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(rv2.ID); got.Status != store.StatusQueued || got.Feedback != "Use the brand colors" {
		t.Fatalf("send back: %+v", got)
	}

	// Blocked -> Queued = Unblock; Blocked -> Done = Accept
	b1 := f.task(t, "Blocked 1", f.rook, store.StatusBlocked)
	if err := f.tm.MoveTask(b1.ID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(b1.ID); got.Status != store.StatusQueued {
		t.Fatalf("unblock: %s", got.Status)
	}
	b2 := f.task(t, "Blocked 2", f.rook, store.StatusBlocked)
	if err := f.tm.MoveTask(b2.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(b2.ID); got.Status != store.StatusDone {
		t.Fatalf("accept blocked: %s", got.Status)
	}

	// unknown target, deleted task
	var me MoveError
	if err := f.tm.MoveTask(b2.ID, "review", ""); !errors.As(err, &me) {
		t.Fatalf("review target: %v", err)
	}
	if _, err := f.tm.ArchiveTask(q.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(q.ID, "done", ""); !errors.As(err, &me) {
		t.Fatalf("move to deleted: %v", err)
	}
}

func TestMoveBetweenStages(t *testing.T) {
	f := setup(t)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{
		{Name: "Build", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}},
		{Name: "QA", Kind: store.KindCheck, AgentIDs: []int64{f.vera.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task := store.Task{ProjectID: f.p.ID, Title: "Page", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(task.ID, "stage:"+itoa(stages[1].ID), ""); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.StageID == nil || *got.StageID != stages[1].ID || got.Status != store.StatusQueued {
		t.Fatalf("%+v", got)
	}
	var me MoveError
	if err := f.tm.MoveTask(task.ID, "stage:"+itoa(stages[1].ID), ""); !errors.As(err, &me) {
		t.Fatalf("same stage: %v", err)
	}
	if err := f.tm.MoveTask(task.ID, "stage:999999", ""); !errors.As(err, &me) {
		t.Fatalf("nonexistent stage: %v", err)
	}
}

// Accept over the reviewer: the reviewer gets the "for you" note, and the lead (who would have
// decided after the reviewer) learns of the decision in their queue.
func TestMoveOverReviewerTellsLead(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "Reviewed", f.rook, store.StatusReview)
	task.ReviewStage = store.StageReviewer
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(task.ID, "done", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusDone {
		t.Fatalf("accept over the reviewer: %s", got.Status)
	}
	if !f.hasMessage(f.vera.ID, "The user decided "+task.Ref()+" for you: accepted.") {
		t.Fatal("the reviewer did not get the note")
	}
	pending, _ := f.st.Undelivered(f.lead.ID)
	found := false
	for _, m := range pending {
		if m.Text == "The user accepted "+task.Ref()+" (instead of Vera)." {
			found = true
		}
	}
	if !found {
		t.Fatalf("the lead must be notified in the queue: %+v", pending)
	}
}

// On a board with stages there is no Queued: Blocked on its stage = Unblock,
// Review on any stage = Send back to that stage (with a reason).
func TestMoveOnStageBoard(t *testing.T) {
	f := setup(t)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{
		{Name: "Build", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}},
		{Name: "QA", Kind: store.KindCheck, AgentIDs: []int64{f.vera.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	newTask := func(title, status string) store.Task {
		task := store.Task{ProjectID: f.p.ID, Title: title, AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
		if err := f.st.CreateTask(&task); err != nil {
			t.Fatal(err)
		}
		task.Status = status
		if status == store.StatusReview {
			task.ReviewStage = store.StageLead
		}
		if err := f.st.SaveTask(&task); err != nil {
			t.Fatal(err)
		}
		return task
	}

	b := newTask("Blocked", store.StatusBlocked)
	if err := f.tm.MoveTask(b.ID, "stage:"+itoa(stages[0].ID), ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(b.ID); got.Status != store.StatusQueued || got.StageID == nil || *got.StageID != stages[0].ID {
		t.Fatalf("unblock to its stage: %+v", got)
	}

	rv := newTask("Review", store.StatusReview)
	if err := f.tm.MoveTask(rv.ID, "stage:"+itoa(stages[1].ID), " "); !errors.Is(err, ErrReasonRequired) {
		t.Fatalf("send back without a reason: %v", err)
	}
	if err := f.tm.MoveTask(rv.ID, "stage:"+itoa(stages[1].ID), "Check the forms"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(rv.ID)
	if got.Status != store.StatusQueued || got.StageID == nil || *got.StageID != stages[1].ID || got.Feedback != "Check the forms" {
		t.Fatalf("send back to the stage: %+v", got)
	}
	if !f.hasMessage(f.lead.ID, "The user decided "+rv.Ref()+" for you: sent back: Check the forms") {
		t.Fatal("the lead did not get the note")
	}
}

// unblocked on the spot with a note: the note becomes feedback, goes into the history and reaches the decider
func TestUnblockInPlaceWithReason(t *testing.T) {
	f := setup(t)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Build", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	task := store.Task{ProjectID: f.p.ID, Title: "Blocked", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	task.Status, task.Feedback = store.StatusBlocked, "old feedback"
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(task.ID, "stage:"+itoa(stages[0].ID), "  The key is in .env.local  "); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusQueued || got.Feedback != "The key is in .env.local" {
		t.Fatalf("unblock with a note: %+v", got)
	}
	if !f.hasMessage(f.lead.ID, "The user unblocked "+task.Ref()+": The key is in .env.local") {
		t.Fatal("the decider did not get the note")
	}
	events, _ := f.st.ListTaskEvents(task.ID)
	if last := events[len(events)-1]; last.Kind != "unblocked" || last.Text != "You unblocked it: The key is in .env.local" {
		t.Fatalf("event: %+v", last)
	}

	// without a note (the Unblock button): the old feedback stays
	task2 := store.Task{ProjectID: f.p.ID, Title: "Blocked 2", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task2); err != nil {
		t.Fatal(err)
	}
	task2.Status, task2.Feedback = store.StatusBlocked, "old feedback"
	if err := f.st.SaveTask(&task2); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.Unblock(task2.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task2.ID); got.Status != store.StatusQueued || got.Feedback != "old feedback" {
		t.Fatalf("unblock without a note: %+v", got)
	}
}
