package team

import (
	"strings"
	"testing"

	"hobstack/internal/store"
)

func TestLeaveTickAndComment(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Terms page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	if _, err := f.tm.ReportDone(c, "", "page added"); err != nil {
		t.Fatal(err)
	}
	text, err := f.tm.LeaveForUser(c, "", []string{"Company name", "Registration number", "Contact e-mail"})
	if err != nil || !strings.Contains(text, "3 items") {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := f.tm.TickLeftForUser(c, task.Ref(), []int{1, 7}); err == nil {
		t.Fatal("punct inexistent bifat")
	}
	if l, _ := f.st.ListTodos(task.ID); l[0].DoneAt != nil {
		t.Fatal("o eroare nu bifeaza nimic")
	}
	if _, err := f.tm.TickLeftForUser(c, task.Ref(), []int{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.CommentTask(c, task.Ref(), "Company name is in."); err != nil {
		t.Fatal(err)
	}
	events, _ := f.st.ListTaskEvents(task.ID)
	last := events[len(events)-1]
	if last.Kind != "comment" || last.Body != "Company name is in." {
		t.Fatalf("%+v", last)
	}
	// Vera is not assigned: she cannot tick
	if _, err := f.tm.TickLeftForUser(f.workerCaller(f.vera, 0), task.Ref(), []int{2}); err == nil {
		t.Fatal("un agent strain a bifat")
	}
}

// after report_done in a stage, the task goes to another assignee; the one who reported can still leave items
func TestLeaveForUserAfterStageHandoff(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Terms page", f.rook, store.StatusInProgress)
	task.AssigneeID = f.vera.ID // simulates the move to the next stage
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	f.tm.taskMsg(task, "reported", f.rook.Name, "", "Rook reported it done", "x")
	if _, err := f.tm.LeaveForUser(f.workerCaller(f.rook, task.ID), "", []string{"VAT"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.LeaveForUser(f.workerCaller(f.lead, 0), task.Ref(), []string{"VAT2"}); err == nil {
		t.Fatal("un strain a lasat puncte")
	}
}

func TestUserCommentWakesAssignee(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Terms page", f.rook, store.StatusDone)
	if err := f.tm.UserComment(task.ID, "Company is Meridian Auto SRL."); err != nil {
		t.Fatal(err)
	}
	pending, _ := f.st.Undelivered(f.rook.ID)
	if len(pending) == 0 || !strings.Contains(pending[len(pending)-1].Text, task.Ref()) {
		t.Fatalf("mesajul nu a ajuns la Rook: %+v", pending)
	}
	// Done task with items: ticking does not change its status
	f.st.AddTodos(task.ID, []string{"VAT"}, "value")
	if err := f.tm.UserSetTodo(task.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, task.Number, store.StatusDone)
	if err := f.tm.UserComment(task.ID, "   "); err == nil {
		t.Fatal("comentariu gol acceptat")
	}
}

// in a stage the assignee moves, but the comment still reaches the one who left the items; the boss gets no note
func TestUserCommentGoesToWhoLeftItems(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Terms page", f.rook, store.StatusInProgress)
	if _, err := f.tm.LeaveForUser(f.workerCaller(f.rook, task.ID), "", []string{"Company name", "VAT"}); err != nil {
		t.Fatal(err)
	}
	task, _ = f.st.GetTask(task.ID)
	task.AssigneeID = f.vera.ID // simulates the next stage
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
	if by, err := f.tm.TodosBy(task); err != nil || by.ID != f.rook.ID {
		t.Fatalf("TodosBy = %+v %v", by, err)
	}
	veraBefore, _ := f.st.Undelivered(f.vera.ID)
	leadBefore, _ := f.st.Undelivered(f.lead.ID)
	if err := f.tm.UserComment(task.ID, "Company is Meridian."); err != nil {
		t.Fatal(err)
	}
	pending, _ := f.st.Undelivered(f.rook.ID)
	if len(pending) == 0 || !strings.Contains(pending[len(pending)-1].Text, "1. Company name; 2. VAT") {
		t.Fatalf("mesajul nu a ajuns la Rook cu numerele: %+v", pending)
	}
	if after, _ := f.st.Undelivered(f.vera.ID); len(after) != len(veraBefore) {
		t.Fatal("asignatul nou a primit comentariul")
	}
	if rook, _ := f.st.GetAgent(f.rook.ID); rook.ParentID == nil {
		t.Fatal("Rook trebuie sa aiba sef ca testul sa conteze")
	}
	if after, _ := f.st.Undelivered(f.lead.ID); len(after) != len(leadBefore) {
		t.Fatal("seful a primit nota pentru un comentariu")
	}
}

func TestLeaveForUserListsNumbersAndTicksRecordEvents(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Terms page", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.LeaveForUser(c, "", []string{"Company name", "VAT", "Address"})
	out, _ := f.tm.LeaveForUser(c, "", []string{"vat"})
	if !strings.HasPrefix(out, "No new items; they were already listed.") || !strings.Contains(out, "1. Company name; 2. VAT; 3. Address") {
		t.Fatalf("raspuns: %q", out)
	}
	out, err := f.tm.TickLeftForUser(c, "", []int{2})
	if err != nil || !strings.Contains(out, "1. Company name; 3. Address") {
		t.Fatalf("tick: %q %v", out, err)
	}
	if err := f.tm.UserSetTodo(task.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.UserSetTodo(task.ID, 1, false); err != nil {
		t.Fatal(err)
	}
	kinds := ""
	events, _ := f.st.ListTaskEvents(task.ID)
	for _, e := range events {
		kinds += e.Kind + ","
	}
	if !strings.Contains(kinds, "left_for_user,todo_done,todo_done,todo_reopened,") {
		t.Fatalf("evenimente: %s", kinds)
	}
}

// "Mark all done": ticks everything that appears in Needs you; with Full autonomy the steps stay open
func TestUserTickAll(t *testing.T) {
	f := setup(t)
	a := f.task(t, "Page A", f.rook, store.StatusDone)
	b := f.task(t, "Page B", f.rook, store.StatusDone)
	f.st.AddTodos(a.ID, []string{"Company name", "VAT"}, "value")
	f.st.AddTodos(b.ID, []string{"Logo"}, "value")
	f.st.AddTodos(b.ID, []string{"Check on phone"}, "step")
	f.st.SetTodo(a.ID, 1, true, "You")

	p, _ := f.st.GetProject(f.p.ID)
	p.Autonomy = true
	if err := f.st.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	n, err := f.tm.UserTickAll(f.p.ID)
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	if l, _ := f.st.ListFillIns(f.p.ID, false); len(l) != 0 {
		t.Fatalf("au ramas: %+v", l)
	}
	if l, _ := f.st.ListFillIns(f.p.ID, true); len(l) != 1 || l[0].First != "Check on phone" {
		t.Fatalf("pasul trebuia sa ramana: %+v", l)
	}

	p.Autonomy = false
	f.st.UpdateProject(p)
	if n, err := f.tm.UserTickAll(f.p.ID); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if l, _ := f.st.ListFillIns(f.p.ID, true); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
}
