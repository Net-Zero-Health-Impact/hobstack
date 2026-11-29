package team

import (
	"errors"
	"strings"
	"testing"
	"time"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

func twoQuestions() []mcp.DecisionInput {
	return []mcp.DecisionInput{
		{Question: "Open a follow-up?", Options: []string{"Yes", "No"}},
		{Question: "Which?", Options: []string{"A", "B", "C"}, Multi: true},
	}
}

func TestAskDecisionsSavesWithAgentName(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "done"); err != nil {
		t.Fatal(err)
	}
	out, err := f.tm.AskDecisions(c, "", twoQuestions())
	if err != nil || !strings.Contains(out, "2 decisions waiting for the user.") {
		t.Fatalf("%q %v", out, err)
	}
	list, _ := f.st.ListDecisions(task.ID)
	if len(list) != 2 || list[0].AskedBy != f.rook.Name || list[1].Question != "Which?" || !list[1].Multi || len(list[1].Options) != 3 {
		t.Fatalf("%+v", list)
	}
	// a foreign agent cannot ask questions on the task
	if _, err := f.tm.AskDecisions(f.workerCaller(f.vera, 0), task.Ref(), twoQuestions()); err == nil {
		t.Fatal("a foreign agent asked questions")
	}
}

func TestAskDecisionsArchivedTask(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusInProgress)
	if _, err := f.tm.ArchiveTask(task.ID); err != nil {
		t.Fatal(err)
	}
	_, err := f.tm.AskDecisions(f.workerCaller(f.rook, task.ID), "", twoQuestions())
	if err == nil || !strings.Contains(err.Error(), "was deleted") {
		t.Fatalf("%v", err)
	}
}

func TestLeaveStepsSavesAsSteps(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	out, err := f.tm.LeaveSteps(c, "", []string{"Set .env", "Restart"})
	if err != nil || !strings.Contains(out, "2 steps") {
		t.Fatalf("%q %v", out, err)
	}
	l, _ := f.st.ListTodos(task.ID)
	if len(l) != 2 || l[0].Kind != "step" {
		t.Fatalf("%+v", l)
	}
}

// task decided by a lead: the questions reach it in the report note
func TestAskDecisionsReachesLeader(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	if _, err := f.tm.AskDecisions(c, "", twoQuestions()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Decisions for the user:", "Open a follow-up?", "Yes / No", "A / B / C"} {
		if !f.hasMessage(f.lead.ID, want) {
			t.Fatalf("the lead did not receive %q", want)
		}
	}
}

// task created from the board: the user decides, the lead receives nothing
func TestAskDecisionsUserDecidesNoNote(t *testing.T) {
	f := setup(t)
	task := store.Task{ProjectID: f.p.ID, Title: "Build page", AssigneeID: f.rook.ID, ByUser: true, Status: store.StatusInProgress}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	task.Status = store.StatusInProgress
	f.st.SaveTask(&task)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	if _, err := f.tm.AskDecisions(c, "", twoQuestions()); err != nil {
		t.Fatal(err)
	}
	if f.hasMessage(f.lead.ID, "Decisions for the user:") {
		t.Fatal("the lead received questions although the user decides")
	}
}

// userReviewTask: task created from the board, in Review at the end (the user decides it), with 2 questions asked by Rook.
func userReviewTask(t *testing.T, f *fixture) (store.Task, []store.Decision) {
	t.Helper()
	task := store.Task{ProjectID: f.p.ID, Title: "Build page", AssigneeID: f.rook.ID, ByUser: true}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	task.Status, task.ReviewStage, task.Result = store.StatusReview, store.StageLead, "done"
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetDecisions(task.ID, f.rook.Name, []store.Decision{
		{Question: "Open a follow-up?", Options: []string{"Yes", "No"}},
		{Question: "Which?", Options: []string{"A", "B", "C"}, Multi: true},
	}); err != nil {
		t.Fatal(err)
	}
	ds, _ := f.st.ListDecisions(task.ID)
	return task, ds
}

func TestUserDecideAcceptWithAnswers(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	if err := f.tm.UserDecide(task.ID, true, "", []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusDone {
		t.Fatalf("%+v", got)
	}
	msgs, _ := f.st.ListMessages(f.rook.ID)
	var note *store.Message
	for i := range msgs {
		if strings.Contains(msgs[i].Text, "The user accepted "+task.Ref()+".") {
			note = &msgs[i]
		}
	}
	if note == nil || note.Delivered || !strings.Contains(note.Text, "Q1 Open a follow-up?: Yes") || !strings.Contains(note.Text, "Q2 Which?: no answer") {
		t.Fatalf("note to Rook: %+v", note)
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	found := false
	for _, e := range evs {
		if e.Kind == "decided" && e.Actor == "You" && strings.Contains(e.Body, "Q1 Open a follow-up?: Yes") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the decided event is missing: %+v", evs)
	}
	list, _ := f.st.ListDecisions(task.ID)
	if list[0].AnsweredAt == nil || list[1].AnsweredAt != nil {
		t.Fatalf("%+v", list)
	}
}

func TestUserDecideAcceptWithoutAnswersNoNote(t *testing.T) {
	f := setup(t)
	task, _ := userReviewTask(t, f)
	before := countMessages(t, f, f.rook, "")
	if err := f.tm.UserDecide(task.ID, true, "", nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusDone {
		t.Fatalf("%+v", got)
	}
	if n := countMessages(t, f, f.rook, ""); n != before {
		t.Fatalf("new note without answers: %d -> %d", before, n)
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	for _, e := range evs {
		if e.Kind == "decided" {
			t.Fatalf("decided with nothing to say: %+v", e)
		}
	}
}

func TestUserDecideAcceptWithNoteOnly(t *testing.T) {
	f := setup(t)
	task, _ := userReviewTask(t, f)
	if err := f.tm.UserDecide(task.ID, true, "  good job ", nil); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(f.rook.ID, "Note: good job") {
		t.Fatal("the user's note did not reach Rook")
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	if last := evs[len(evs)-1]; last.Kind != "decided" || last.Body != "Note: good job" {
		t.Fatalf("%+v", last)
	}
}

func TestUserDecideSendBackAnswersOnly(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	if err := f.tm.UserDecide(task.ID, false, "", []store.DecisionAnswer{{ID: ds[1].ID, Choices: []string{"A", "C"}, Other: "and D"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status != store.StatusQueued || !strings.Contains(got.Feedback, "Q2 Which?: A, C; other: and D") || !strings.Contains(got.Feedback, "Q1 Open a follow-up?: no answer") {
		t.Fatalf("%+v", got)
	}
}

func TestUserDecideSendBackNoteAndAnswers(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	if err := f.tm.UserDecide(task.ID, false, "fix the header", []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"No"}}}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	if !strings.HasPrefix(got.Feedback, "fix the header\n\nQ1 Open a follow-up?: No") {
		t.Fatalf("%q", got.Feedback)
	}
}

func TestUserDecideSendBackEmptyFails(t *testing.T) {
	f := setup(t)
	task, _ := userReviewTask(t, f)
	err := f.tm.UserDecide(task.ID, false, " ", nil)
	if err == nil || err.Error() != "write what needs to change" {
		t.Fatalf("%v", err)
	}
	// an empty answer (no choices and no other) does not count
	if err := f.tm.UserDecide(task.ID, false, "", []store.DecisionAnswer{{ID: 1}}); err == nil {
		t.Fatal("empty answer accepted as feedback")
	}
}

func TestUserDecideBadAnswerSavesNothing(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	err := f.tm.UserDecide(task.ID, true, "", []store.DecisionAnswer{
		{ID: ds[0].ID, Choices: []string{"Yes"}},
		{ID: ds[1].ID, Choices: []string{"Z"}},
	})
	if !errors.Is(err, store.ErrBadAnswer) {
		t.Fatalf("%v", err)
	}
	got, _ := f.st.GetTask(task.ID)
	list, _ := f.st.ListDecisions(task.ID)
	if got.Status != store.StatusReview || list[0].AnsweredAt != nil {
		t.Fatalf("%+v %+v", got, list)
	}
	// other too long -> still ErrBadAnswer
	long := strings.Repeat("x", 301)
	if err := f.tm.UserDecide(task.ID, true, "", []store.DecisionAnswer{{ID: ds[0].ID, Other: long}}); !errors.Is(err, store.ErrBadAnswer) {
		t.Fatalf("%v", err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusReview {
		t.Fatalf("%+v", got)
	}
}

func TestAnswersText(t *testing.T) {
	ds := []store.Decision{
		{Position: 1, Question: "Q?", Answer: []string{"A", "B"}, Other: "c"},
		{Position: 2, Question: "R?", Answer: []string{}},
		{Position: 3, Question: "S?", Answer: []string{}, Other: "only"},
	}
	want := "Q1 Q?: A, B; other: c\nQ2 R?: no answer\nQ3 S?: other: only"
	if got := answersText(ds); got != want {
		t.Fatalf("%q", got)
	}
}

// notesFor returns the texts of the "The user accepted" notes received by the agent.
func acceptNotes(f *fixture, agentID int64) []string {
	msgs, _ := f.st.ListMessages(agentID)
	var out []string
	for _, m := range msgs {
		if strings.Contains(m.Text, "The user accepted") {
			out = append(out, m.Text)
		}
	}
	return out
}

// Vera has a question answered in an old round: she no longer receives anything.
func TestUserDecideNoNoteToOldAsker(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	f.st.SetDecisions(task.ID, f.vera.Name, []store.Decision{{Question: "Old?", Options: []string{"Yes", "No"}}})
	all, _ := f.st.ListDecisions(task.ID)
	if err := f.st.AnswerDecisions(task.ID, []store.DecisionAnswer{{ID: all[2].ID, Choices: []string{"No"}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.UserDecide(task.ID, true, "", []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}}}); err != nil {
		t.Fatal(err)
	}
	if n := acceptNotes(f, f.vera.ID); len(n) != 0 {
		t.Fatalf("Vera: %q", n)
	}
	if n := acceptNotes(f, f.rook.ID); len(n) != 1 || strings.Contains(n[0], "Old?") {
		t.Fatalf("Rook: %q", n)
	}
}

// two agents with open questions: each receives only their own questions
func TestUserDecideEachAskerOwnQuestions(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	f.st.SetDecisions(task.ID, f.vera.Name, []store.Decision{{Question: "Vera asks?", Options: []string{"Yes", "No"}}})
	all, _ := f.st.ListDecisions(task.ID)
	if err := f.tm.UserDecide(task.ID, true, "thanks", []store.DecisionAnswer{
		{ID: ds[0].ID, Choices: []string{"Yes"}}, {ID: all[2].ID, Choices: []string{"No"}},
	}); err != nil {
		t.Fatal(err)
	}
	r, v := acceptNotes(f, f.rook.ID), acceptNotes(f, f.vera.ID)
	if len(r) != 1 || !strings.Contains(r[0], "Q1 Open a follow-up?: Yes") || !strings.Contains(r[0], "Q2 Which?: no answer") ||
		strings.Contains(r[0], "Vera asks?") || !strings.Contains(r[0], "Note: thanks") {
		t.Fatalf("Rook: %q", r)
	}
	if len(v) != 1 || !strings.Contains(v[0], "Q3 Vera asks?: No") || strings.Contains(v[0], "Open a follow-up?") || !strings.Contains(v[0], "Note: thanks") {
		t.Fatalf("Vera: %q", v)
	}
}

// only the note: to those with open questions; if there are none, only to the last one who asked
func TestUserDecideNoteOnlyRecipients(t *testing.T) {
	f := setup(t)
	task, _ := userReviewTask(t, f)
	f.st.SetDecisions(task.ID, f.vera.Name, []store.Decision{{Question: "Vera asks?", Options: []string{"Yes"}}})
	all, _ := f.st.ListDecisions(task.ID)
	f.st.AnswerDecisions(task.ID, []store.DecisionAnswer{{ID: all[2].ID, Choices: []string{"Yes"}}})
	if err := f.tm.UserDecide(task.ID, true, "ok", nil); err != nil {
		t.Fatal(err)
	}
	if len(acceptNotes(f, f.vera.ID)) != 0 || len(acceptNotes(f, f.rook.ID)) != 1 {
		t.Fatal("the note should go only to Rook (has open questions)")
	}

	// all answered: only the last one who asked (Vera)
	task2, ds2 := userReviewTask(t, f)
	f.st.AnswerDecisions(task2.ID, []store.DecisionAnswer{{ID: ds2[0].ID, Choices: []string{"No"}}, {ID: ds2[1].ID, Choices: []string{"A"}}})
	time.Sleep(5 * time.Millisecond)
	f.st.SetDecisions(task2.ID, f.vera.Name, []store.Decision{{Question: "Late?", Options: []string{"Yes"}}})
	all2, _ := f.st.ListDecisions(task2.ID)
	f.st.AnswerDecisions(task2.ID, []store.DecisionAnswer{{ID: all2[2].ID, Choices: []string{"Yes"}}})
	if err := f.tm.UserDecide(task2.ID, true, "ok2", nil); err != nil {
		t.Fatal(err)
	}
	if v := acceptNotes(f, f.vera.ID); len(v) != 1 || !strings.Contains(v[0], "Note: ok2") {
		t.Fatalf("Vera: %q", v)
	}
	if len(acceptNotes(f, f.rook.ID)) != 1 {
		t.Fatal("Rook should not have received another note")
	}
}

// decided comes after the decision (user_accepted / sent_back), on all paths
func TestUserDecideDecidedAfterDecision(t *testing.T) {
	cases := []struct {
		accept   bool
		feedback string
		answer   bool
		after    string
	}{
		{true, "", true, "user_accepted"},
		{true, "note", false, "user_accepted"},
		{false, "", true, "sent_back"},
	}
	for _, c := range cases {
		f := setup(t)
		task, ds := userReviewTask(t, f)
		var ans []store.DecisionAnswer
		if c.answer {
			ans = []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}}}
		}
		if err := f.tm.UserDecide(task.ID, c.accept, c.feedback, ans); err != nil {
			t.Fatal(err)
		}
		evs, _ := f.st.ListTaskEvents(task.ID)
		di, ai := -1, -1
		for i, e := range evs {
			switch e.Kind {
			case "decided":
				di = i
			case c.after:
				ai = i
			}
		}
		if di < 0 || ai < 0 || di < ai {
			t.Fatalf("%+v: decided %d, %s %d", c, di, c.after, ai)
		}
	}
}

// retry: answers already saved (identical) give no error; others do
func TestUserDecideRetrySameAnswers(t *testing.T) {
	f := setup(t)
	task, ds := userReviewTask(t, f)
	ans := []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}, Other: "soon"}}
	if err := f.tm.UserDecide(task.ID, true, "", ans); err != nil {
		t.Fatal(err)
	}
	// the second time, the task already Done: only ErrNotUserDecision
	if err := f.tm.UserDecide(task.ID, true, "", ans); !errors.Is(err, ErrNotUserDecision) {
		t.Fatalf("%v", err)
	}
	// as after a decision that failed: the answers saved, the task still in Review
	got, _ := f.st.GetTask(task.ID)
	got.Status, got.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&got)
	if err := f.tm.UserDecide(task.ID, false, "", []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"No"}}}); !errors.Is(err, store.ErrBadAnswer) {
		t.Fatalf("different answer: %v", err)
	}
	if err := f.tm.UserDecide(task.ID, true, "", []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}, Other: " soon "}}); err != nil {
		t.Fatalf("identical answer: %v", err)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusDone {
		t.Fatalf("%+v", got)
	}
}

// I1: accept with only a note on a task without questions, with values left for the user:
// the note reaches the one who left the points (not the current assignee) and the history has "decided"
func TestUserDecideNoteOnlyNoDecisionsGoesToTodosBy(t *testing.T) {
	f := setup(t)
	task := store.Task{ProjectID: f.p.ID, Title: "Invoice", AssigneeID: f.rook.ID, ByUser: true}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	task.Status = store.StatusInProgress
	f.st.SaveTask(&task)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.LeaveForUser(c, "", []string{"VAT number"}); err != nil {
		t.Fatal(err)
	}
	// the assignee changed (as in stages): the note still goes to Rook, who left the points
	got, _ := f.st.GetTask(task.ID)
	got.AssigneeID = f.vera.ID
	got.Status, got.ReviewStage = store.StatusReview, store.StageLead
	f.st.SaveTask(&got)
	if err := f.tm.UserDecide(task.ID, true, "VAT is RO123", nil); err != nil {
		t.Fatal(err)
	}
	notes := acceptNotes(f, f.rook.ID)
	if len(notes) != 1 || !strings.Contains(notes[0], "Note: VAT is RO123") {
		t.Fatalf("Rook: %q", notes)
	}
	msgs, _ := f.st.Undelivered(f.rook.ID)
	queued := false
	for _, m := range msgs {
		queued = queued || strings.Contains(m.Text, "VAT is RO123")
	}
	if !queued {
		t.Fatal("the note is not in Rook's queue")
	}
	if len(acceptNotes(f, f.vera.ID)) != 0 {
		t.Fatal("Vera did not leave the points")
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	di, ai := -1, -1
	for i, e := range evs {
		switch e.Kind {
		case "decided":
			di = i
			if e.Body != "Note: VAT is RO123" || e.To != f.rook.Name {
				t.Fatalf("decided: %+v", e)
			}
		case "user_accepted":
			ai = i
		}
	}
	if di < 0 || ai < 0 || di < ai {
		t.Fatalf("decided %d, user_accepted %d", di, ai)
	}
}

// I2: worker with reviewer: the questions reach the lead together with the reviewer's approval
func TestDecisionsReachLeadAfterReviewApprove(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AskDecisions(c, "", twoQuestions()); err != nil {
		t.Fatal(err)
	}
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	if _, err := f.tm.ReviewApprove(vc, task.Ref(), "ok"); err != nil {
		t.Fatal(err)
	}
	msgs, _ := f.st.ListMessages(f.lead.ID)
	for _, m := range msgs {
		if strings.Contains(m.Text, "Vera approved "+task.Ref()) {
			if !strings.Contains(m.Text, "Decisions for the user:") || !strings.Contains(m.Text, "Open a follow-up? (Yes / No)") ||
				!strings.Contains(m.Text, "Which? (A / B / C)") {
				t.Fatalf("lead note without questions: %q", m.Text)
			}
			return
		}
	}
	t.Fatalf("the lead did not receive the approval: %+v", msgs)
}

// I2: project with stages: after the last stage, the lead's note has the open questions
func TestDecisionsReachLeadAfterLastStage(t *testing.T) {
	f, _, stages := stagesFixture(t)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, StageID: &stages[0].ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	task.Status = store.StatusInProgress
	f.st.SaveTask(&task)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AskDecisions(c, "", twoQuestions()); err != nil {
		t.Fatal(err)
	}
	if f.hasMessage(f.lead.ID, "Decisions for the user:") {
		t.Fatal("the lead does not decide yet (the task is in QA)")
	}
	got, _ := f.st.GetTask(task.ID)
	got.Status = store.StatusInProgress // Vera takes it in QA
	f.st.SaveTask(&got)
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, TaskID: task.ID, HasParent: true, StageKind: store.KindCheck}
	if _, err := f.tm.ReviewApprove(vc, task.Ref(), ""); err != nil {
		t.Fatal(err)
	}
	msgs, _ := f.st.ListMessages(f.lead.ID)
	for _, m := range msgs {
		if strings.Contains(m.Text, "went through all stages") {
			if !strings.Contains(m.Text, "Decisions for the user:") || !strings.Contains(m.Text, "Open a follow-up? (Yes / No)") {
				t.Fatalf("lead note without questions: %q", m.Text)
			}
			return
		}
	}
	t.Fatalf("the lead did not receive the final note: %+v", msgs)
}

// I2: the user decides (board task, with reviewer): nobody receives the questions as a note
func TestDecisionsNotSentWhenUserDecidesAfterReview(t *testing.T) {
	f := setup(t)
	f.rook.ReviewerID = &f.vera.ID
	f.st.UpdateAgent(f.rook)
	task := store.Task{ProjectID: f.p.ID, Title: "A", AssigneeID: f.rook.ID, ByUser: true}
	f.st.CreateTask(&task)
	task.Status = store.StatusInProgress
	f.st.SaveTask(&task)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	f.tm.AskDecisions(c, "", twoQuestions())
	vc := mcp.Caller{ProjectID: f.p.ID, AgentID: f.vera.ID, HasParent: true, IsReviewer: true}
	if _, err := f.tm.ReviewApprove(vc, task.Ref(), ""); err != nil {
		t.Fatal(err)
	}
	if f.hasMessage(f.lead.ID, "Decisions for the user:") {
		t.Fatal("the lead received questions although the user decides")
	}
}

// M1: a new report_done without questions deletes the agent's old unanswered questions
func TestReportDoneClearsOldOpenDecisions(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	if _, err := f.tm.AskDecisions(c, "", twoQuestions()); err != nil {
		t.Fatal(err)
	}
	ds, _ := f.st.ListDecisions(task.ID)
	if err := f.st.AnswerDecisions(task.ID, []store.DecisionAnswer{{ID: ds[0].ID, Choices: []string{"Yes"}}}); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetTask(task.ID)
	got.Status, got.ReviewStage = store.StatusInProgress, store.StageNone
	f.st.SaveTask(&got)
	if _, err := f.tm.ReportDone(c, "", "done again"); err != nil {
		t.Fatal(err)
	}
	list, _ := f.st.ListDecisions(task.ID)
	if len(list) != 1 || list[0].ID != ds[0].ID {
		t.Fatalf("only the answered questions remain: %+v", list)
	}
}

// the steps are done by the user: the agent is not asked to tick them
func TestLeaveStepsNoTickInstruction(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Build page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.ReportDone(c, "", "done")
	out, err := f.tm.LeaveSteps(c, "", []string{"Set .env"})
	if err != nil || strings.Contains(out, "tick_left_for_user") || !strings.Contains(out, "the user does them") {
		t.Fatalf("%q %v", out, err)
	}
	out, _ = f.tm.LeaveForUser(c, "", []string{"VAT"})
	if !strings.Contains(out, "call tick_left_for_user with its number") {
		t.Fatalf("values: %q", out)
	}
}
