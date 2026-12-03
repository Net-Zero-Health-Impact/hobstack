package team

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// stagesFixture: Lead; Dev = Rook + Wes (work), QA = Vera (verification).
func stagesFixture(t *testing.T) (*fixture, store.Agent, []store.Stage) {
	f := setup(t)
	wes := f.agent(t, "Wes", &f.lead, nil)
	stages, err := f.st.SaveStages(f.p.ID, []store.Stage{
		{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID, wes.ID}},
		{Name: "QA", Kind: store.KindCheck, AgentIDs: []int64{f.vera.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, wes, stages
}

func TestStageCreateAndFirstFree(t *testing.T) {
	f, wes, stages := stagesFixture(t)
	lc := f.leadCaller()
	for _, title := range []string{"A", "B"} {
		if _, err := f.tm.CreateTask(lc, title, "", "", "", "Dev"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tm.CreateTask(lc, "C", "", "Vera", "", "Dev"); err == nil || !strings.Contains(err.Error(), "is not in stage Dev") {
		t.Fatalf("assignee from another stage: %v", err)
	}
	mustReconcile(t, f)
	rook1, wes1 := f.fs.last(t, f.rook), f.fs.last(t, wes)
	if !strings.Contains(turn(rook1), "Task T-1: A") || !strings.Contains(turn(wes1), "Task T-2: B") {
		t.Fatalf("first free: %q / %q", turn(rook1), turn(wes1))
	}
	if !strings.Contains(turn(rook1), "Stage: Dev (work)") || !strings.Contains(turn(rook1), "goes to QA") {
		t.Fatalf("stage line: %q", turn(rook1))
	}
	if c := f.caller(t, rook1); c.StageKind != store.KindWork {
		t.Fatalf("StageKind = %q", c.StageKind)
	}
	task := f.wantStatus(t, 2, store.StatusInProgress)
	if task.AssigneeID != wes.ID || task.StageID == nil || *task.StageID != stages[0].ID {
		t.Fatalf("T-2: %+v", task)
	}
	_ = runner.Outcome{}
}

func TestUserCreateTaskInStages(t *testing.T) {
	f, _, stages := stagesFixture(t)
	task, err := f.tm.UserCreateTask(f.p.ID, "Login", "with a password", 0, 0)
	if err != nil || !task.ByUser || task.CreatorID != nil || task.StageID == nil || *task.StageID != stages[0].ID {
		t.Fatalf("%+v %v", task, err)
	}
	var ae AssignError
	if _, err := f.tm.UserCreateTask(f.p.ID, "X", "", f.vera.ID, stages[0].ID); !errors.As(err, &ae) {
		t.Fatalf("Vera is not in the first stage: %v", err)
	}
	// without a chosen stage, the task goes the standard way, to the chosen agent
	std, err := f.tm.UserCreateTask(f.p.ID, "Y", "", f.vera.ID, 0)
	if err != nil || std.StageID != nil || std.ViaStages || std.AssigneeID != f.vera.ID {
		t.Fatalf("standard path: %+v %v", std, err)
	}
	// a specific stage (not just the first)
	in2, err := f.tm.UserCreateTask(f.p.ID, "Z", "", 0, stages[1].ID)
	if err != nil || in2.StageID == nil || *in2.StageID != stages[1].ID || !in2.ViaStages {
		t.Fatalf("second stage: %+v %v", in2, err)
	}
	if _, err := f.tm.UserCreateTask(f.p.ID, "W", "", 0, 99999); !errors.As(err, &ae) {
		t.Fatalf("nonexistent stage: %v", err)
	}
}

func TestStageWithoutAgentsWaits(t *testing.T) {
	f := setup(t)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Empty", Kind: store.KindWork}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "A", "", "", "", "Empty"); err != nil {
		t.Fatal(err)
	}
	n := f.fs.count()
	mustReconcile(t, f)
	f.wantStatus(t, 1, store.StatusQueued)
	if f.fs.count() != n {
		t.Fatal("no run should have been started")
	}
}

// in a project with stages, the root lead without children can still create tasks
func TestRootWithoutChildrenCreatesInStages(t *testing.T) {
	f := setup(t)
	solo := f.agent(t, "Solo", nil, nil)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	f.tm.UserMessage(solo.ID, "do something", nil)
	mustReconcile(t, f)
	c := f.caller(t, f.fs.last(t, solo))
	if !c.IsLead {
		t.Fatal("a root in a project with stages should have received create_task")
	}
	if _, err := f.tm.CreateTask(c, "A", "", "", "", "Dev"); err != nil {
		t.Fatal(err)
	}
}

func TestStageFullFlow(t *testing.T) {
	f, _, stages := stagesFixture(t)
	if _, err := f.tm.CreateTask(f.leadCaller(), "Login", "", "Rook", "", "Dev"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.caller(t, rook1), "", "login done"); err != nil {
		t.Fatal(err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	if task.StageID == nil || *task.StageID != stages[1].ID || task.Result != "login done" {
		t.Fatalf("after Dev: %+v", task)
	}
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	vera1 := f.fs.last(t, f.vera)
	vc := f.caller(t, vera1)
	if vc.StageKind != store.KindCheck || !strings.Contains(turn(vera1), "Stage: QA (check)") {
		t.Fatalf("QA: %+v %q", vc, turn(vera1))
	}
	// reject -> back to Dev, with feedback
	if _, err := f.tm.ReviewReject(vc, "T-1", "validation is missing"); err != nil {
		t.Fatal(err)
	}
	task = f.wantStatus(t, 1, store.StatusQueued)
	if *task.StageID != stages[0].ID || task.Feedback != "validation is missing" || task.SendBacks != 1 {
		t.Fatalf("after rejection: %+v", task)
	}
	f.fs.finish(vera1.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	rook2 := f.fs.last(t, f.rook)
	if !strings.Contains(turn(rook2), "validation is missing") {
		t.Fatalf("feedback in the turn: %q", turn(rook2))
	}
	f.tm.ReportDone(f.caller(t, rook2), "", "validation added")
	f.fs.finish(rook2.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	vera2 := f.fs.last(t, f.vera)
	if _, err := f.tm.ReviewApprove(f.caller(t, vera2), "T-1", "ok"); err != nil {
		t.Fatal(err)
	}
	task = f.wantStatus(t, 1, store.StatusReview)
	if task.StageID != nil || task.ReviewStage != store.StageLead {
		t.Fatalf("at the lead: %+v", task)
	}
	f.fs.finish(vera2.ID, runner.Outcome{Status: "done"})
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	if _, err := f.tm.AcceptTask(f.caller(t, lead), "T-1", ""); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusDone)
}

func TestStageRejectLimitBlocks(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "", "", "Dev")
	for i := 0; i < MaxSendBacks; i++ {
		// we bring it straight to QA, in progress at Vera
		task, _ := f.st.GetTaskByNumber(f.p.ID, 1)
		task.StageID, task.AssigneeID, task.Status = &stages[1].ID, f.vera.ID, store.StatusInProgress
		f.st.SaveTask(&task)
		c := f.workerCaller(f.vera, task.ID)
		c.StageKind = store.KindCheck
		if _, err := f.tm.ReviewReject(c, "T-1", "no"); err != nil {
			t.Fatal(err)
		}
	}
	task := f.wantStatus(t, 1, store.StatusBlocked)
	if task.StageID == nil || *task.StageID != stages[1].ID {
		t.Fatalf("blocked in QA: %+v", task)
	}
}

func TestUserTaskDecidedByUser(t *testing.T) {
	f, _, stages := stagesFixture(t)
	task, _ := f.tm.UserCreateTask(f.p.ID, "A", "", 0, 0)
	// we jump straight to the end of the stages
	task.StageID, task.Status, task.ReviewStage = nil, store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	if id := decisionOwner(task, mustAgents(t, f)); id != 0 {
		t.Fatalf("a user's task is not decided by agent %d", id)
	}
	if err := f.tm.UserDecide(task.ID, false, "", nil); err == nil {
		t.Fatal("send back without feedback should have been refused")
	}
	if err := f.tm.UserDecide(task.ID, false, "try again", nil); err != nil {
		t.Fatal(err)
	}
	back := f.wantStatus(t, 1, store.StatusQueued)
	if back.StageID == nil || *back.StageID != stages[0].ID || back.Feedback != "try again" {
		t.Fatalf("%+v", back)
	}
	back.StageID, back.Status, back.ReviewStage = nil, store.StatusReview, store.StageLead
	f.st.SaveTask(&back)
	if err := f.tm.UserDecide(back.ID, true, "", nil); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 1, store.StatusDone)
}

func TestStageRunWithoutReportGoesToLead(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "Rook", "", "Dev")
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done", Result: "I forgot the report"})
	task := f.wantStatus(t, 1, store.StatusReview)
	if task.StageID == nil || *task.StageID != stages[0].ID || task.ReviewStage != store.StageLead {
		t.Fatalf("%+v", task)
	}
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	if _, err := f.tm.SendBack(f.caller(t, lead), "T-1", "report"); err != nil {
		t.Fatal(err)
	}
	if back := f.wantStatus(t, 1, store.StatusQueued); *back.StageID != stages[0].ID {
		t.Fatalf("%+v", back)
	}
}

func mustAgents(t *testing.T, f *fixture) []store.Agent {
	agents, err := f.st.ListAgents(f.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return agents
}

// The race from e2e: Dev reports, the task moves to QA and Vera picks it up before
// Rook's process ends. The end of Rook's run must not
// take the task from Vera.
func TestStageOldRunEndDoesNotStealTask(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "Rook", "", "Dev")
	mustReconcile(t, f)
	rook1 := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.caller(t, rook1), "", "done"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f) // Vera picks up T-1 in QA
	vera1 := f.fs.last(t, f.vera)
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done", Result: "Rook's final message"})
	task := f.wantStatus(t, 1, store.StatusInProgress)
	if task.AssigneeID != f.vera.ID || *task.StageID != stages[1].ID {
		t.Fatalf("the task should have stayed with Vera in QA: %+v", task)
	}
	if _, err := f.tm.ReviewApprove(f.caller(t, vera1), "T-1", ""); err != nil {
		t.Fatalf("Vera's approval: %v", err)
	}
}

// the lead of a project with stages sees the stages and who works in them
func TestLeadTurnListsStages(t *testing.T) {
	f, _, _ := stagesFixture(t)
	f.tm.UserMessage(f.lead.ID, "do something", nil)
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	if !strings.Contains(turn(lead), "Board stages") || !strings.Contains(turn(lead), "QA (check): Vera") {
		t.Fatalf("lead's turn: %q", turn(lead))
	}
	if c := f.caller(t, lead); !c.HasStages {
		t.Fatal("HasStages is missing")
	}
}

// Critical from review: a task blocked after the final decision stays in a stage
// (otherwise it disappears from the board and cannot be unblocked anymore)
func TestBlockedAfterFinalSendBackKeepsStage(t *testing.T) {
	f, _, stages := stagesFixture(t)
	f.tm.CreateTask(f.leadCaller(), "A", "", "", "", "Dev")
	task, _ := f.st.GetTaskByNumber(f.p.ID, 1)
	task.StageID, task.Status, task.ReviewStage, task.SendBacks = nil, store.StatusReview, store.StageLead, MaxSendBacks-1
	f.st.SaveTask(&task)
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "still no"); err != nil {
		t.Fatal(err)
	}
	back := f.wantStatus(t, 1, store.StatusBlocked)
	if back.StageID == nil || *back.StageID != stages[0].ID {
		t.Fatalf("blocked without a stage: %+v", back)
	}
}

// Important from review: the assignee's boss does not decide a task created by the user
func TestLeadCannotDecideUserTask(t *testing.T) {
	f, _, _ := stagesFixture(t)
	task, _ := f.tm.UserCreateTask(f.p.ID, "A", "", 0, 0)
	task.StageID, task.Status, task.ReviewStage, task.AssigneeID = nil, store.StatusReview, store.StageLead, f.vera.ID
	f.st.SaveTask(&task)
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err == nil {
		t.Fatal("the lead accepted a user's task")
	}
	f.wantStatus(t, 1, store.StatusReview)
}

// an unattached agent does not work, even if it is checked in a stage
func TestDetachedStageAgentDoesNotWork(t *testing.T) {
	f := setup(t)
	solo := store.Agent{ProjectID: f.p.ID, Name: "Banca", Model: "haiku", Detached: true}
	if err := f.st.CreateAgent(&solo); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Dev", Kind: store.KindWork, AgentIDs: []int64{solo.ID}}}); err != nil {
		t.Fatal(err)
	}
	f.tm.CreateTask(f.leadCaller(), "A", "", "", "", "Dev")
	n := f.fs.count()
	mustReconcile(t, f)
	f.wantStatus(t, 1, store.StatusQueued)
	if f.fs.count() != n {
		t.Fatal("the detached agent got a run")
	}
}

// Important from review: a stage task without a decider is decided by the user
func TestUserDecidesWhenNoDecider(t *testing.T) {
	f, _, _ := stagesFixture(t)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: f.lead.ID, Status: store.StatusReview, ReviewStage: store.StageLead}
	f.st.CreateTask(&task)
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	if !f.tm.UserDecides(task, mustAgents(t, f), f.p.Autonomy) {
		t.Fatal("without a creator and assigned to the root, the user decides")
	}
}

// Stages are optional: without stage, create_task goes the standard way, even in a project with stages.
func TestCreateTaskWithoutStageInStagedProject(t *testing.T) {
	f, _, stages := stagesFixture(t)
	if _, err := f.tm.CreateTask(f.leadCaller(), "Std", "", "Vera", "", ""); err != nil {
		t.Fatal(err)
	}
	std := f.wantStatus(t, 1, store.StatusQueued)
	if std.StageID != nil || std.ViaStages || std.AssigneeID != f.vera.ID {
		t.Fatalf("standard path: %+v", std)
	}
	// without an assignee and without a stage: the direct team rule
	if _, err := f.tm.CreateTask(f.leadCaller(), "X", "", "", "", ""); err == nil {
		t.Fatal("without an assignee and without a stage should have been refused")
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "X", "", "", "", "Nope"); err == nil || !strings.Contains(err.Error(), "Dev, QA") {
		t.Fatalf("unknown stage: %v", err)
	}
	// second stage, the name without letter-case differences
	if _, err := f.tm.CreateTask(f.leadCaller(), "Check", "", "", "", "qa"); err != nil {
		t.Fatal(err)
	}
	qa := f.wantStatus(t, 2, store.StatusQueued)
	if qa.StageID == nil || *qa.StageID != stages[1].ID || !qa.ViaStages {
		t.Fatalf("in QA: %+v", qa)
	}
}

// A task on the standard path sent back stays with the assignee, does not enter the first stage.
func TestSendBackStandardTaskInStagedProject(t *testing.T) {
	f, _, _ := stagesFixture(t)
	task := f.task(t, "Std", f.vera, store.StatusReview)
	if _, err := f.tm.SendBack(f.leadCaller(), task.Ref(), "more"); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, task.Number, store.StatusQueued)
	if got.StageID != nil || got.AssigneeID != f.vera.ID || got.Feedback != "more" {
		t.Fatalf("lead: %+v", got)
	}
	// the same when the user decides (drag to Queued)
	user, _ := f.tm.UserCreateTask(f.p.ID, "U", "", f.vera.ID, 0)
	user.Status, user.ReviewStage = store.StatusReview, store.StageLead
	if err := f.st.SaveTask(&user); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(user.ID, "queued", "redo"); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, user.Number, store.StatusQueued); got.StageID != nil || got.AssigneeID != f.vera.ID {
		t.Fatalf("user: %+v", got)
	}
}

// A task from a stage dragged to Queued leaves the stages and stays with the assignee.
func TestMoveStageTaskToQueued(t *testing.T) {
	f, _, stages := stagesFixture(t)
	task, err := f.tm.UserCreateTask(f.p.ID, "A", "", f.rook.ID, stages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tm.MoveTask(task.ID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, task.Number, store.StatusQueued)
	if got.StageID != nil || got.ViaStages || got.AssigneeID != f.rook.ID {
		t.Fatalf("left the stages: %+v", got)
	}
	if err := f.tm.MoveTask(task.ID, "queued", ""); err == nil {
		t.Fatal("already in Queued")
	}
	// and back into a stage
	if err := f.tm.MoveTask(task.ID, "stage:"+strconv.FormatInt(stages[1].ID, 10), ""); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, task.Number, store.StatusQueued); got.StageID == nil || *got.StageID != stages[1].ID || !got.ViaStages {
		t.Fatalf("in QA: %+v", got)
	}
}

// A lead's task put in a stage with no agents is standalone: nobody in the stage can take it,
// so the lead's own task (e.g. a recurring import) must not wait for it. In a stage with agents
// it stays a subtask, as before.
func TestStageTaskWithoutAgentsIsStandalone(t *testing.T) {
	f, _, stages := stagesFixture(t)
	stages = append(stages, store.Stage{Name: "Jira", Kind: store.KindWork})
	if _, err := f.st.SaveStages(f.p.ID, stages); err != nil {
		t.Fatal(err)
	}
	parent := f.task(t, "Import", f.lead, store.StatusInProgress)
	lc := f.leadCaller()
	lc.TaskID = parent.ID
	reply, err := f.tm.CreateTask(lc, "AE-1", "", "", "", "Jira")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply, "no agents") {
		t.Fatalf("reply should say the stage has no agents: %q", reply)
	}
	got := f.wantStatus(t, 2, store.StatusQueued)
	if got.ParentTaskID != nil || got.StageID == nil {
		t.Fatalf("standalone in Jira: %+v", got)
	}
	// a stage with agents: still a subtask of the lead's task
	if _, err := f.tm.CreateTask(lc, "Build", "", "", "", "Dev"); err != nil {
		t.Fatal(err)
	}
	if sub := f.wantStatus(t, 3, store.StatusQueued); sub.ParentTaskID == nil || *sub.ParentTaskID != parent.ID {
		t.Fatalf("subtask in Dev: %+v", sub)
	}
}
