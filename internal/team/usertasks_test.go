package team

import (
	"errors"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// project without stages: the user gives a task to Rook, Rook does it, the user decides
func TestUserTaskWithoutStages(t *testing.T) {
	f := setup(t)
	var ae AssignError
	if _, err := f.tm.UserCreateTask(f.p.ID, "A", "", 0, 0); !errors.As(err, &ae) {
		t.Fatalf("without stages the agent is required: %v", err)
	}
	task, err := f.tm.UserCreateTask(f.p.ID, "A", "fa A", f.rook.ID, 0)
	if err != nil || !task.ByUser || task.AssigneeID != f.rook.ID || task.StageID != nil {
		t.Fatalf("%+v %v", task, err)
	}
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.caller(t, rook1), "", "A is done"); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 1, store.StatusReview)
	if !f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) {
		t.Fatalf("the user should have decided: %+v", got)
	}
	if err := f.tm.UserDecide(got.ID, false, "add more tests", nil); err != nil {
		t.Fatal(err)
	}
	if back := f.wantStatus(t, 1, store.StatusQueued); back.AssigneeID != f.rook.ID || back.Feedback != "add more tests" {
		t.Fatalf("%+v", back)
	}
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done"})
}

// a user's task goes through the agent's reviewer, then still reaches the user
func TestUserTaskThroughReviewer(t *testing.T) {
	f := setup(t)
	wes := f.agent(t, "Wes", &f.lead, &f.vera) // Vera checks Wes's work
	task, _ := f.tm.UserCreateTask(f.p.ID, "A", "", wes.ID, 0)
	task.Status = store.StatusInProgress
	f.st.SaveTask(&task)
	if _, err := f.tm.ReportDone(f.workerCaller(wes, task.ID), "", "done"); err != nil {
		t.Fatal(err)
	}
	vc := f.workerCaller(f.vera, 0)
	vc.IsReviewer = true
	if _, err := f.tm.ReviewApprove(vc, "T-1", ""); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 1, store.StatusReview)
	if !f.tm.UserDecides(got, mustAgents(t, f), f.p.Autonomy) {
		t.Fatalf("after the reviewer the user decides: %+v", got)
	}
}

func TestAssignTask(t *testing.T) {
	f := setup(t)
	queued := f.task(t, "A", f.rook, store.StatusQueued)
	if err := f.tm.AssignTask(queued.ID, f.vera.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, 1, store.StatusQueued); got.AssigneeID != f.vera.ID {
		t.Fatalf("%+v", got)
	}
	blocked := f.task(t, "B", f.rook, store.StatusBlocked)
	blocked.SendBacks = MaxSendBacks
	f.st.SaveTask(&blocked)
	if err := f.tm.AssignTask(blocked.ID, f.vera.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, 2, store.StatusQueued); got.AssigneeID != f.vera.ID || got.SendBacks != 0 {
		t.Fatalf("unblocked and moved: %+v", got)
	}
	running := f.task(t, "C", f.rook, store.StatusInProgress)
	if err := f.tm.AssignTask(running.ID, f.vera.ID); !errors.Is(err, ErrTaskBusy) {
		t.Fatalf("in progress: %v", err)
	}
	solo := store.Agent{ProjectID: f.p.ID, Name: "Banca", Model: "haiku", Detached: true}
	f.st.CreateAgent(&solo)
	var ae AssignError
	if err := f.tm.AssignTask(queued.ID, solo.ID); !errors.As(err, &ae) {
		t.Fatalf("detached: %v", err)
	}
}

func TestAssignTaskInStageNeedsStageAgent(t *testing.T) {
	f, wes, _ := stagesFixture(t)
	task, _ := f.tm.UserCreateTask(f.p.ID, "A", "", 0, 0)
	var ae AssignError
	if err := f.tm.AssignTask(task.ID, f.vera.ID); !errors.As(err, &ae) {
		t.Fatalf("Vera is not in Dev: %v", err)
	}
	if err := f.tm.AssignTask(task.ID, wes.ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.last(t, wes) // Wes takes it first, because he was chosen
}
