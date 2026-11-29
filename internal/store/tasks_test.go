package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTaskNumbersPerProject(t *testing.T) {
	s := newStore(t)
	p1, _ := newProject(t, s)
	p2, _ := newProject(t, s)
	w1 := newWorker(t, s, p1.ID, "Rook")
	w2 := newWorker(t, s, p2.ID, "Rook")

	var got []int
	for _, x := range []struct {
		pid, aid int64
	}{{p1.ID, w1.ID}, {p1.ID, w1.ID}, {p2.ID, w2.ID}} {
		task := Task{ProjectID: x.pid, Title: "t", AssigneeID: x.aid}
		if err := s.CreateTask(&task); err != nil {
			t.Fatal(err)
		}
		if task.Status != StatusQueued {
			t.Fatalf("initial status = %q", task.Status)
		}
		got = append(got, task.Number)
	}
	if got[0] != 1 || got[1] != 2 || got[2] != 1 {
		t.Fatalf("numbers = %v, want [1 2 1]", got)
	}
	task, err := s.GetTaskByNumber(p1.ID, 2)
	if err != nil || task.Ref() != "T-2" {
		t.Fatalf("GetTaskByNumber = %+v, %v", task, err)
	}
	if _, err := s.GetTaskByNumber(p1.ID, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nonexistent task: %v", err)
	}
}

func TestSaveTaskAndRequeue(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	a := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	b := Task{ProjectID: p.ID, Title: "B", AssigneeID: w.ID}
	s.CreateTask(&a)
	s.CreateTask(&b)

	a.Status, a.Result, a.Feedback, a.SendBacks = StatusInProgress, "r", "f", 2
	if err := s.SaveTask(&a); err != nil {
		t.Fatal(err)
	}
	b.Status = StatusReview
	s.SaveTask(&b)

	if _, err := s.RequeueInProgress(p.ID); err != nil {
		t.Fatal(err)
	}
	gotA, _ := s.GetTask(a.ID)
	gotB, _ := s.GetTask(b.ID)
	if gotA.Status != StatusQueued || gotA.Result != "r" || gotA.Feedback != "f" || gotA.SendBacks != 2 {
		t.Fatalf("A after requeue: %+v", gotA)
	}
	if gotB.Status != StatusReview {
		t.Fatalf("B should not have been touched: %+v", gotB)
	}
	tasks, _ := s.ListTasks(p.ID)
	if len(tasks) != 2 || tasks[0].Title != "A" {
		t.Fatalf("ListTasks = %+v", tasks)
	}
}

func TestDeleteAgentWithTasks(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	open := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&open)
	// unfinished task: not allowed
	var ot OpenTasksError
	if err := s.DeleteAgent(w.ID); !errors.As(err, &ot) || !strings.Contains(ot.Error(), "T-1") {
		t.Fatalf("worker with an open task: %v", err)
	}
	// finished task: the agent is marked deleted, the task stays (unassigned in the team)
	open.Status = StatusDone
	if err := s.SaveTask(&open); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(w.ID); err != nil {
		t.Fatalf("worker with done tasks: %v", err)
	}
	agents, _ := s.ListAgents(p.ID)
	for _, a := range agents {
		if a.ID == w.ID {
			t.Fatal("the deleted agent is still in the team")
		}
	}
	if got, err := s.GetTask(open.ID); err != nil || got.AssigneeID != w.ID {
		t.Fatalf("the done task changed: %+v %v", got, err)
	}
	// the name is free for a new agent
	again := newWorker(t, s, p.ID, "Rook")
	if again.ID == w.ID {
		t.Fatal("same id")
	}
	// without tasks: the row is deleted
	free := newWorker(t, s, p.ID, "Vera")
	if err := s.DeleteAgent(free.ID); err != nil {
		t.Fatalf("free worker: %v", err)
	}
	if _, err := s.GetAgent(free.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("free worker row: %v", err)
	}
}

func TestRunsLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&task)

	r1 := Run{ID: "r1", AgentID: w.ID, TaskID: task.ID}
	r2 := Run{ID: "r2", AgentID: lead.ID}
	if err := s.CreateRun(&r1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(&r2); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun("r1", RunFailed, 0.75, "budget exceeded"); err != nil {
		t.Fatal(err)
	}
	if err := s.InterruptRunning(); err != nil {
		t.Fatal(err)
	}
	got1, _ := s.GetRun("r1")
	got2, _ := s.GetRun("r2")
	if got1.Status != RunFailed || got1.CostUSD != 0.75 || got1.Error != "budget exceeded" || got1.EndedAt == nil || got1.TaskID != task.ID {
		t.Fatalf("r1 = %+v", got1)
	}
	if got2.Status != RunInterrupted || got2.TaskID != 0 {
		t.Fatalf("r2 = %+v", got2)
	}
	if err := s.FinishRun("does-not-exist", RunDone, 0, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nonexistent run: %v", err)
	}
}

func TestMessagesDelivery(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	m1 := Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindMsg, Author: AuthorUser, Text: "salut", Delivered: false}
	m2 := Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindEvent, Text: "info", Delivered: true}
	m3 := Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindEvent, Text: "Rook has finished", Delivered: false, RunID: "r1"}
	for _, m := range []*Message{&m1, &m2, &m3} {
		if err := s.AddMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := s.Undelivered(lead.ID)
	if err != nil || len(pending) != 2 || pending[0].ID != m1.ID || pending[1].RunID != "r1" {
		t.Fatalf("Undelivered = %+v, %v", pending, err)
	}
	if has, _ := s.HasUndelivered(lead.ID); !has {
		t.Fatal("HasUndelivered = false")
	}
	if err := s.MarkDelivered([]int64{m1.ID, m3.ID}); err != nil {
		t.Fatal(err)
	}
	if has, _ := s.HasUndelivered(lead.ID); has {
		t.Fatal("HasUndelivered = true after MarkDelivered")
	}
	all, _ := s.ListMessages(lead.ID)
	if len(all) != 3 || all[0].Text != "salut" || !all[0].Delivered {
		t.Fatalf("ListMessages = %+v", all)
	}
}

func TestDeleteProjectCascades(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&task)
	s.CreateRun(&Run{ID: "r1", AgentID: w.ID, TaskID: task.ID})
	s.AddMessage(&Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindMsg, Author: AuthorUser, Text: "x"})

	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatalf("cascade delete: %v", err)
	}
	for _, table := range []string{"agents", "tasks", "runs", "messages"} {
		var n int
		s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n)
		if n != 0 {
			t.Errorf("%s still has %d rows", table, n)
		}
	}
}

func TestRequeueKeepsWaitingParent(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	sub := newAgent(t, s, p.ID, "Sub", &lead.ID)
	w := newAgent(t, s, p.ID, "W", &sub.ID)
	parent := Task{ProjectID: p.ID, Title: "Import", AssigneeID: sub.ID, CreatorID: &lead.ID}
	s.CreateTask(&parent)
	parent.Status = StatusInProgress
	s.SaveTask(&parent)
	child := Task{ProjectID: p.ID, Title: "Parser", AssigneeID: w.ID, CreatorID: &sub.ID, ParentTaskID: &parent.ID}
	s.CreateTask(&child)
	child.Status, child.ReviewStage = StatusInProgress, StageNone
	s.SaveTask(&child)

	subs, err := s.Subtasks(parent.ID)
	if err != nil || len(subs) != 1 || subs[0].ID != child.ID || *subs[0].CreatorID != sub.ID {
		t.Fatalf("Subtasks = %+v, %v", subs, err)
	}
	if _, err := s.RequeueInProgress(p.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(parent.ID); got.Status != StatusInProgress {
		t.Fatalf("the waiting parent was moved to %s", got.Status)
	}
	if got, _ := s.GetTask(child.ID); got.Status != StatusQueued {
		t.Fatalf("the sub-task should be in queued: %s", got.Status)
	}
	child.Status = StatusDone
	s.SaveTask(&child)
	if _, err := s.RequeueAllInProgress(); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(parent.ID); got.Status != StatusQueued {
		t.Fatalf("without open sub-tasks the parent returns to queued: %s", got.Status)
	}
	if subs, _ := s.Subtasks(child.ID); subs == nil || len(subs) != 0 {
		t.Fatal("Subtasks must return [] not nil")
	}
}

func TestReviewStageSaved(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: w.ID}
	s.CreateTask(&task)
	if task.ReviewStage != StageNone || task.CreatorID != nil || task.ParentTaskID != nil {
		t.Fatalf("new task: %+v", task)
	}
	task.Status, task.ReviewStage = StatusReview, StageReviewer
	s.SaveTask(&task)
	if got, _ := s.GetTask(task.ID); got.ReviewStage != StageReviewer {
		t.Fatalf("review_stage = %q", got.ReviewStage)
	}
}

func TestTaskNudgedAt(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	task := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if task.NudgedAt != nil {
		t.Fatal("a new task is not nudged")
	}
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	if err := s.SetTaskNudged(task.ID, at); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(task.ID)
	if got.NudgedAt == nil || !got.NudgedAt.Equal(at) {
		t.Fatalf("%v", got.NudgedAt)
	}
	got.Status = StatusReview
	if err := s.SaveTask(&got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.GetTask(task.ID); again.NudgedAt != nil {
		t.Fatal("SaveTask should clear nudged_at")
	}
	if err := s.SetTaskNudged(9999, at); err == nil {
		t.Fatal("nonexistent task: want an error")
	}
}

// requeueing (Stop team, server start) is a state change: it clears nudged_at
func TestRequeueClearsNudgedAt(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	for _, requeue := range []func() error{
		func() error { _, err := s.RequeueInProgress(p.ID); return err },
		func() error { _, err := s.RequeueAllInProgress(); return err },
	} {
		task := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
		if err := s.CreateTask(&task); err != nil {
			t.Fatal(err)
		}
		task.Status = StatusInProgress
		if err := s.SaveTask(&task); err != nil {
			t.Fatal(err)
		}
		if err := s.SetTaskNudged(task.ID, at); err != nil {
			t.Fatal(err)
		}
		if err := requeue(); err != nil {
			t.Fatal(err)
		}
		got, _ := s.GetTask(task.ID)
		if got.Status != StatusQueued || got.NudgedAt != nil {
			t.Fatalf("%s %v", got.Status, got.NudgedAt)
		}
	}
}

// thread_id: the work thread is saved at creation, read back and becomes
// NULL when the task that started the thread is deleted.
func TestTaskThreadID(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	start := Task{ProjectID: p.ID, Title: "Audit", AssigneeID: w.ID}
	if err := s.CreateTask(&start); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(start.ID); got.ThreadID != nil {
		t.Fatalf("task without a thread: %v", *got.ThreadID)
	}
	next := Task{ProjectID: p.ID, Title: "Fix", AssigneeID: w.ID, ThreadID: &start.ID}
	if err := s.CreateTask(&next); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(next.ID)
	if err != nil || got.ThreadID == nil || *got.ThreadID != start.ID {
		t.Fatalf("thread_id = %v, %v", got.ThreadID, err)
	}
	if list, _ := s.ListTasks(p.ID); len(list) != 2 || list[1].ThreadID == nil || *list[1].ThreadID != start.ID {
		t.Fatalf("ListTasks: %+v", list)
	}
	if _, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, start.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetTask(next.ID); got.ThreadID != nil {
		t.Fatalf("after delete thread_id = %v", *got.ThreadID)
	}
}

func TestCountSelfStarted(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	for i, kind := range []string{"self_started", "assigned", "self_started"} {
		task := Task{ProjectID: p.ID, Title: "t", AssigneeID: lead.ID}
		s.CreateTask(&task)
		s.AddTaskEvent(&TaskEvent{TaskID: task.ID, Kind: kind, Text: "x"})
		if i == 2 { // the third one is Done: it no longer matters
			task.Status = StatusDone
			s.SaveTask(&task)
		}
	}
	if n, err := s.CountSelfStarted(lead.ID); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
}
