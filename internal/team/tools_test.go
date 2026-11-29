package team

import (
	"strings"
	"testing"
	"unicode/utf8"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

func TestCreateTaskAssignsWorker(t *testing.T) {
	f := setup(t)
	text, err := f.tm.CreateTask(f.leadCaller(), "Parser $ref", "Local only", "Rook", "", "")
	if err != nil || text != "Created T-1 for Rook. They will receive it automatically." {
		t.Fatalf("%q %v", text, err)
	}
	task := f.wantStatus(t, 1, store.StatusQueued)
	if task.AssigneeID != f.rook.ID || task.Description != "Local only" {
		t.Fatalf("task = %+v", task)
	}
	if !f.hasMessage(f.lead.ID, "Created T-1 for Rook: Parser $ref") {
		t.Error("the event is missing from the lead's thread")
	}
	if !f.hasMessage(f.rook.ID, "T-1 assigned by Lead: Parser $ref") {
		t.Error("the event is missing from Rook's thread")
	}
}

func TestCreateTaskAssigneeLoose(t *testing.T) {
	f := setup(t)
	if _, err := f.tm.CreateTask(f.leadCaller(), "A", "", "  rook ", "", ""); err != nil {
		t.Fatal(err)
	}
	if task := f.wantStatus(t, 1, store.StatusQueued); task.AssigneeID != f.rook.ID {
		t.Fatalf("assigned to %d", task.AssigneeID)
	}
}

func TestCreateTaskErrors(t *testing.T) {
	f := setup(t)
	if _, err := f.tm.CreateTask(f.leadCaller(), "A", "", "Nobody", "", ""); err == nil || !strings.Contains(err.Error(), "Rook, Vera") {
		t.Errorf("unknown worker: %v", err)
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "A", "", "Lead", "", ""); err == nil {
		t.Error("a task assigned to the lead should have been refused")
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "  ", "", "Rook", "", ""); err == nil {
		t.Error("empty title should have been refused")
	}
	if _, err := f.tm.CreateTask(f.workerCaller(f.rook, 0), "A", "", "Vera", "", ""); err == nil {
		t.Error("a worker cannot create tasks")
	}
	if tasks, _ := f.st.ListTasks(f.p.ID); len(tasks) != 0 {
		t.Fatalf("tasks were created: %+v", tasks)
	}
}

func TestListTasks(t *testing.T) {
	f := setup(t)
	if text, _ := f.tm.ListTasks(f.leadCaller(), ""); text != "No tasks." {
		t.Fatalf("empty: %q", text)
	}
	f.task(t, "A", f.rook, store.StatusQueued)
	b := f.task(t, "B", f.vera, store.StatusReview)
	b.Result = "done"
	f.st.SaveTask(&b)

	all, err := f.tm.ListTasks(f.leadCaller(), "")
	if err != nil || all != "T-1 [queued] A -> Rook\nT-2 [review] B -> Vera\n  Result: done" {
		t.Fatalf("all: %q %v", all, err)
	}
	review, _ := f.tm.ListTasks(f.leadCaller(), "review")
	if review != "T-2 [review] B -> Vera\n  Result: done" {
		t.Fatalf("review: %q", review)
	}
	if _, err := f.tm.ListTasks(f.leadCaller(), "wrong"); err == nil {
		t.Fatal("unknown status should have been refused")
	}
}

func TestReportDone(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	text, err := f.tm.ReportDone(f.workerCaller(f.rook, task.ID), "", "A is done")
	if err != nil || text != "T-1 is in Review. Lead will check it." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.Result != "A is done" {
		t.Fatalf("result = %q", got.Result)
	}
	pending, _ := f.st.Undelivered(f.lead.ID)
	if len(pending) != 1 || pending[0].Text != "Rook finished T-1 (review): A is done" {
		t.Fatalf("lead notifications: %+v", pending)
	}
}

func TestReportDoneErrors(t *testing.T) {
	f := setup(t)
	queued := f.task(t, "A", f.rook, store.StatusQueued)
	running := f.task(t, "B", f.rook, store.StatusInProgress)
	cases := map[string]error{}
	_, cases["no task"] = f.tm.ReportDone(f.workerCaller(f.rook, 0), "", "x")
	_, cases["lead"] = f.tm.ReportDone(f.leadCaller(), "", "x") // you report directly to the user
	_, cases["task not in progress"] = f.tm.ReportDone(f.workerCaller(f.rook, queued.ID), "", "x")
	_, cases["empty summary"] = f.tm.ReportDone(f.workerCaller(f.rook, running.ID), "", "  ")
	for name, err := range cases {
		if err == nil {
			t.Errorf("%s: an error was expected", name)
		}
	}
	if err := cases["lead"]; err == nil || !strings.Contains(err.Error(), "you report directly to the user") {
		t.Errorf("lead: %v", err)
	}
}

func TestLongSummaryIsClipped(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	long := strings.Repeat("x", 10000)
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, task.ID), "", long); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.Result != long {
		t.Fatal("the full result must be kept on the task")
	}
	pending, _ := f.st.Undelivered(f.lead.ID)
	if n := utf8.RuneCountInString(pending[0].Text); n > noteMax+100 {
		t.Fatalf("the notification has %d characters", n)
	}
}

func TestSendBackThenBlock(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusReview)
	for i := 1; i <= 2; i++ {
		text, err := f.tm.SendBack(f.leadCaller(), "T-1", "better")
		want := "T-1 sent back to Rook (" + string(rune('0'+i)) + "/3)."
		if err != nil || text != want {
			t.Fatalf("send-back %d: %q %v", i, text, err)
		}
		got := f.wantStatus(t, 1, store.StatusQueued)
		if got.Feedback != "better" || got.SendBacks != i {
			t.Fatalf("after send-back %d: %+v", i, got)
		}
		got.Status, got.ReviewStage = store.StatusReview, store.StageLead // the worker reported again
		f.st.SaveTask(&got)
	}
	text, err := f.tm.SendBack(f.leadCaller(), "1", "still no")
	if err != nil || !strings.Contains(text, "blocked") {
		t.Fatalf("the third send-back: %q %v", text, err)
	}
	f.wantStatus(t, 1, store.StatusBlocked)
}

func TestSendBackErrors(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", "x"); err == nil {
		t.Error("a task in queued cannot be sent back")
	}
	if _, err := f.tm.SendBack(f.leadCaller(), "T-1", " "); err == nil {
		t.Error("empty feedback should have been refused")
	}
	if _, err := f.tm.SendBack(f.leadCaller(), "T-99", "x"); err == nil || !strings.Contains(err.Error(), "T-99") {
		t.Errorf("nonexistent task: %v", err)
	}
	if _, err := f.tm.SendBack(f.leadCaller(), "abc", "x"); err == nil {
		t.Error("an invalid reference should have been refused")
	}
}

func TestAcceptTask(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusReview)
	f.task(t, "B", f.rook, store.StatusQueued)
	if text, err := f.tm.AcceptTask(f.leadCaller(), "t-1", "good"); err != nil || text != "T-1 is Done." {
		t.Fatalf("%q %v", text, err)
	}
	f.wantStatus(t, 1, store.StatusDone)
	if !f.hasMessage(f.lead.ID, "Accepted T-1: good") {
		t.Error("the accept event is missing")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-2", ""); err == nil {
		t.Error("a task in queued cannot be accepted")
	}
}

func TestResolveUnknownToken(t *testing.T) {
	f := setup(t)
	if _, ok := f.tm.Resolve("nothing"); ok {
		t.Fatal("unknown token resolved")
	}
}

func TestCreateTaskDirectReportsOnly(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	_, err := f.tm.CreateTask(f.leadCaller(), "A", "", "Wes", "", "")
	if err == nil || !strings.Contains(err.Error(), `"Wes" is not on your direct team. Your direct team: Rook, Vera, Sub`) {
		t.Fatalf("indirect worker: %v", err)
	}
	// old flag: Rook was a leader when the run started, but now has no children
	stale := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.CreateTask(stale, "A", "", "Vera", "", ""); err == nil || !strings.Contains(err.Error(), "only a lead") {
		t.Fatalf("lead without children: %v", err)
	}
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true, TaskID: parent.ID}
	if _, err := f.tm.CreateTask(sc, "Parser", "", "wes", "", ""); err != nil {
		t.Fatal(err)
	}
	got := f.wantStatus(t, 2, store.StatusQueued)
	if got.AssigneeID != wes.ID || *got.CreatorID != sub.ID || got.ParentTaskID == nil || *got.ParentTaskID != parent.ID {
		t.Fatalf("sub-task: %+v", got)
	}
	// notification run (no task), but with a single task in progress: still its sub-task
	sc.TaskID = 0
	f.tm.CreateTask(sc, "Lexer", "", "Wes", "", "")
	if got := f.wantStatus(t, 3, store.StatusQueued); got.ParentTaskID == nil || *got.ParentTaskID != parent.ID {
		t.Fatalf("T-3 parent: %+v", got.ParentTaskID)
	}
}

func TestReportDoneTaskParam(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	child := store.Task{ProjectID: f.p.ID, Title: "Parser", AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	f.st.CreateTask(&child)
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true} // notification run
	errs := map[string]string{"": "say which task you are reporting on", "T-1": "still has open subtasks: T-2", "T-2": "is not assigned to you"}
	for ref, want := range errs {
		if _, err := f.tm.ReportDone(sc, ref, "x"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ref %q: %v, want %q", ref, err, want)
		}
	}
	child.Status = store.StatusDone
	f.st.SaveTask(&child)
	text, err := f.tm.ReportDone(sc, "t-1", "Import done")
	if err != nil || text != "T-1 is in Review. Lead will check it." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageLead || got.Result != "Import done" {
		t.Fatalf("T-1: %+v", got)
	}
}

func TestReviewApproveAndReject(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	text, err := f.tm.ReportDone(f.workerCaller(f.rook, task.ID), "", "A is done")
	if err != nil || text != "T-1 is in Review. Vera will check it." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageReviewer {
		t.Fatalf("stage = %q", got.ReviewStage)
	}
	pending, _ := f.st.Undelivered(f.vera.ID)
	if len(pending) != 1 || pending[0].Text != "Rook finished T-1. Check it with review_approve or review_reject: A is done" {
		t.Fatalf("Vera notifications: %+v", pending)
	}
	if p, _ := f.st.Undelivered(f.lead.ID); len(p) != 0 {
		t.Fatal("the lead must not be notified before review")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err == nil || !strings.Contains(err.Error(), "still in review with Vera") {
		t.Fatalf("accept before review: %v", err)
	}
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	other := mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, IsLead: true, IsReviewer: true}
	if _, err := f.tm.ReviewApprove(other, "T-1", ""); err == nil || !strings.Contains(err.Error(), "you do not review the work of Rook") {
		t.Fatalf("another reviewer: %v", err)
	}
	if _, err := f.tm.ReviewReject(vc, "T-1", "  "); err == nil {
		t.Fatal("empty feedback should have been refused")
	}

	text, err = f.tm.ReviewReject(vc, "T-1", "Tests are missing")
	if err != nil || text != "T-1 sent back to Rook (1/3)." {
		t.Fatalf("reject: %q %v", text, err)
	}
	got := f.wantStatus(t, 1, store.StatusQueued)
	if got.Feedback != "Tests are missing" || got.SendBacks != 1 || got.ReviewStage != store.StageNone {
		t.Fatalf("after reject: %+v", got)
	}
	if !f.hasMessage(f.rook.ID, "T-1 rejected in review by Vera: Tests are missing") {
		t.Fatal("Rook must see the rejection")
	}

	got.Status, got.ReviewStage = store.StatusReview, store.StageReviewer
	f.st.SaveTask(&got)
	text, err = f.tm.ReviewApprove(vc, "T-1", "looks good")
	if err != nil || text != "T-1 went to Lead for a decision." {
		t.Fatalf("approve: %q %v", text, err)
	}
	if got := f.wantStatus(t, 1, store.StatusReview); got.ReviewStage != store.StageLead {
		t.Fatalf("stage after approve = %q", got.ReviewStage)
	}
	pending, _ = f.st.Undelivered(f.lead.ID)
	last := pending[len(pending)-1].Text
	if !strings.HasPrefix(last, "Vera approved T-1, done by Rook (review): A is done") || !strings.HasSuffix(last, "Note: looks good") {
		t.Fatalf("lead notification: %q", last)
	}
	if _, err := f.tm.ReviewApprove(vc, "T-1", ""); err == nil {
		t.Fatal("a second approval should have been refused")
	}
}

func TestReviewRejectBlocksAtThree(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "A", f.rook, store.StatusReview)
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	for i := 1; i <= 3; i++ {
		task, _ = f.st.GetTask(task.ID)
		task.Status, task.ReviewStage = store.StatusReview, store.StageReviewer
		f.st.SaveTask(&task)
		if _, err := f.tm.ReviewReject(vc, "T-1", "still no"); err != nil {
			t.Fatal(err)
		}
	}
	f.wantStatus(t, 1, store.StatusBlocked)
	if !f.hasMessage(f.lead.ID, "T-1 is blocked after 3 rejections or send-backs") {
		t.Fatal("the decider must be told about the block")
	}
}

func TestReviewWithoutDeciderOwnRootTaskDone(t *testing.T) {
	f := setup(t)
	// the task reaches review through the run that ended without report_done, and
	// the assignee is the root, without a creator: its own task, automatically Done
	wes := f.agent(t, "Wes", nil, nil)
	task := f.task(t, "A", wes, store.StatusInProgress)
	task.CreatorID = nil
	task.Result = "done"
	f.st.SaveTask(&task)
	agents, _ := f.st.ListAgents(f.p.ID)
	who, err := f.tm.toReview(&task, wes, agents, "Wes finished T-1", taskNote{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if who.ID != 0 {
		t.Fatalf("nobody should have been notified: %+v", who)
	}
	got := f.wantStatus(t, 1, store.StatusDone)
	if got.ReviewStage != store.StageNone {
		t.Fatalf("stage = %q", got.ReviewStage)
	}
	if f.hasMessage(wes.ID, "No one can check T-1") {
		t.Fatal("the root's own task does not stay with the user")
	}
}

func TestAcceptOnlyByCreatorOrAncestor(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: wes.ID, CreatorID: &sub.ID}
	f.st.CreateTask(&task)
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	stranger := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.AcceptTask(stranger, "T-1", ""); err == nil || !strings.Contains(err.Error(), "only the lead who created T-1") {
		t.Fatalf("accept by a stranger: %v", err)
	}
	if _, err := f.tm.SendBack(stranger, "T-1", "x"); err == nil {
		t.Fatal("send_back by a stranger should have been refused")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err != nil {
		t.Fatalf("the creator's ancestor: %v", err)
	}
}

func TestAcceptWithoutCreatorByAncestor(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: wes.ID, CreatorID: &sub.ID}
	f.st.CreateTask(&task)
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&task)
	if err := f.st.DeleteAgent(sub.ID); err != nil { // Wes moves to Lead, creator_id becomes NULL
		t.Fatal(err)
	}
	stranger := mcp.Caller{ProjectID: f.p.ID, AgentID: f.rook.ID, IsLead: true, HasParent: true}
	if _, err := f.tm.AcceptTask(stranger, "T-1", ""); err == nil {
		t.Fatal("Rook is not Wes's boss")
	}
	if _, err := f.tm.AcceptTask(f.leadCaller(), "T-1", ""); err != nil {
		t.Fatalf("the assignee's boss: %v", err)
	}
}

func TestSubtaskAcceptRequeuesParent(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	wes := f.agent(t, "Wes", &sub, nil)
	parent := f.task(t, "Import", sub, store.StatusInProgress)
	for _, title := range []string{"A", "B"} {
		c := store.Task{ProjectID: f.p.ID, Title: title, AssigneeID: wes.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
		f.st.CreateTask(&c)
		c.Status, c.ReviewStage = store.StatusReview, store.StageLead
		f.st.SaveTask(&c)
	}
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true}
	f.tm.AcceptTask(sc, "T-2", "")
	f.wantStatus(t, 1, store.StatusInProgress) // T-3 is still open
	f.tm.AcceptTask(sc, "T-3", "")
	f.wantStatus(t, 1, store.StatusQueued)
	if !f.hasMessage(sub.ID, "All subtasks for T-1 are done") {
		t.Fatal("the note is missing from the thread")
	}
	if pending, _ := f.st.Undelivered(sub.ID); len(pending) != 0 {
		t.Fatalf("no separate notification is needed: %+v", pending)
	}
	// the sub-leader gets a run on the parent task, with the list of sub-tasks
	mustReconcile(t, f)
	spec := f.fs.last(t, sub)
	got := turn(spec)
	if f.caller(t, spec).TaskID != parent.ID || !strings.Contains(got, "Task T-1: Import") ||
		!strings.Contains(got, "- T-2 [done] A -> Wes\n- T-3 [done] B -> Wes") {
		t.Fatalf("the sub-lead's turn:\n%s", got)
	}
}

func TestCreateTaskAmbiguousParent(t *testing.T) {
	f := setup(t)
	sub := f.agent(t, "Sub", &f.lead, nil)
	f.agent(t, "Wes", &sub, nil)
	f.task(t, "One", sub, store.StatusInProgress)
	f.task(t, "Two", sub, store.StatusInProgress)
	sc := mcp.Caller{ProjectID: f.p.ID, AgentID: sub.ID, IsLead: true, HasParent: true} // notification run
	text, err := f.tm.CreateTask(sc, "Parser", "", "Wes", "", "")
	if err != nil || text != "Created T-3 for Wes. They will receive it automatically. Created without a parent task: you have several tasks in progress." {
		t.Fatalf("%q %v", text, err)
	}
	if got := f.wantStatus(t, 3, store.StatusQueued); got.ParentTaskID != nil {
		t.Fatalf("parent: %v", *got.ParentTaskID)
	}
}
