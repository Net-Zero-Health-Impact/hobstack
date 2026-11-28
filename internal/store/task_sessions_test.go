package store

import "testing"

func TestTaskSessionRoundTrip(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	a := newWorker(t, s, p.ID, "Rook")
	b := newWorker(t, s, p.ID, "Pawn")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: a.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if sid, h, err := s.TaskSession(task.ID, a.ID); sid != "" || h != "" || err != nil {
		t.Fatalf("fara rand: %q %q %v", sid, h, err)
	}
	if err := s.SetTaskSession(task.ID, a.ID, "s1", "h1"); err != nil {
		t.Fatal(err)
	}
	if sid, h, _ := s.TaskSession(task.ID, a.ID); sid != "s1" || h != "h1" {
		t.Fatalf("dupa Set: %q %q", sid, h)
	}
	if err := s.SetTaskSession(task.ID, a.ID, "s2", "h2"); err != nil {
		t.Fatal(err)
	}
	if sid, h, _ := s.TaskSession(task.ID, a.ID); sid != "s2" || h != "h2" {
		t.Fatalf("suprascris: %q %q", sid, h)
	}
	if sid, h, err := s.TaskSession(task.ID, b.ID); sid != "" || h != "" || err != nil {
		t.Fatalf("alt agent: %q %q %v", sid, h, err)
	}
}

func TestTaskSessionsGoneWithAccountChange(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	a := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: a.ID}
	s.CreateTask(&task)
	s.SetTaskSession(task.ID, a.ID, "s1", "h1")
	acc, _ := s.AddAccount("Work", "tok-1234567890")
	if _, err := s.SetProjectAccount(p.ID, &acc.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	if sid, h, _ := s.TaskSession(task.ID, a.ID); sid != "" || h != "" {
		t.Fatalf("sesiunea pe task trebuia stearsa: %q %q", sid, h)
	}
}

func TestClearAgentSessionKeepsChat(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	s.SetSession(w.ID, "sess", "hash")
	if err := s.SetAgentContext(w.ID, 182000, 1000000); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHandoverDue(w.ID, true); err != nil {
		t.Fatal(err)
	}
	m := Message{ProjectID: p.ID, AgentID: w.ID, Kind: KindMsg, Author: AuthorUser, Text: "salut", Delivered: true}
	if err := s.AddMessage(&m); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetAgent(w.ID)
	if got.ContextTokens != 182000 || got.ContextWindow != 1000000 || !got.HandoverDue {
		t.Fatalf("inainte: %+v", got)
	}
	before, _, _ := s.ListChat(w.ID)
	if err := s.ClearAgentSession(w.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgent(w.ID)
	if got.SessionID != "" || got.PromptHash != "" || got.ContextTokens != 0 || got.ContextWindow != 0 || got.HandoverDue {
		t.Fatalf("dupa: %+v", got)
	}
	after, _, _ := s.ListChat(w.ID)
	if len(after) != len(before) || len(after) == 0 {
		t.Fatalf("chat-ul s-a schimbat: %d -> %d", len(before), len(after))
	}
}

func TestStartNewChatResetsContext(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	s.SetAgentContext(w.ID, 5000, 200000)
	s.SetHandoverDue(w.ID, true)
	if _, err := s.StartNewChat(w.ID, "New chat."); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetAgent(w.ID)
	if got.ContextTokens != 0 || got.ContextWindow != 0 || got.HandoverDue {
		t.Fatalf("context ramas: %+v", got)
	}
}

func TestProjectSessionSettingsSaved(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	p.TaskSessions = true
	p.ContextLimit = 200000
	if err := s.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProject(p.ID)
	if err != nil || !got.TaskSessions || got.ContextLimit != 200000 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestLastTaskRunContext(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&task)
	if tk, win, err := s.LastTaskRunContext(task.ID); tk != 0 || win != 0 || err != nil {
		t.Fatalf("fara run-uri: %d %d %v", tk, win, err)
	}
	for i, ctx := range []int64{64000, 0} {
		r := Run{ID: []string{"r1", "r2"}[i], AgentID: w.ID, TaskID: task.ID}
		if err := s.CreateRun(&r); err != nil {
			t.Fatal(err)
		}
		if err := s.SetRunContext(r.ID, ctx, 200000); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, RunDone, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	if tk, win, err := s.LastTaskRunContext(task.ID); err != nil || tk != 64000 || win != 200000 {
		t.Fatalf("%d %d %v", tk, win, err)
	}
}

func TestMessageTaskID(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	a := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: a.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	onTask := Message{ProjectID: p.ID, AgentID: a.ID, Kind: KindMsg, Author: AuthorUser, Text: "answer", TaskID: &task.ID}
	chat := Message{ProjectID: p.ID, AgentID: a.ID, Kind: KindMsg, Author: AuthorUser, Text: "hi"}
	for _, m := range []*Message{&onTask, &chat} {
		if err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Undelivered(a.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].TaskID == nil || *got[0].TaskID != task.ID || got[1].TaskID != nil {
		t.Fatalf("task_id: %v / %v", got[0].TaskID, got[1].TaskID)
	}
}
