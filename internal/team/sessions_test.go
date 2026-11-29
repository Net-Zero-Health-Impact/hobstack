package team

import (
	"strings"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// taskSessions turns the project's "new session per task" setting on / off.
func (f *fixture) taskSessions(t *testing.T, on bool) {
	t.Helper()
	p, err := f.st.GetProject(f.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.TaskSessions = on
	if err := f.st.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	f.p = p
}

// chatSession gives the agent a chat session with the correct hash: a finished chat run with sessionID.
func (f *fixture) chatSession(t *testing.T, a store.Agent, sessionID string) {
	t.Helper()
	if _, err := f.tm.UserMessage(a.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, a).ID, runner.Outcome{Status: store.RunDone, SessionID: sessionID, Result: "hi"})
}

// requeue puts the task back in Queued for the given agent (with no active run on it).
func (f *fixture) requeue(t *testing.T, taskID int64, who store.Agent) {
	t.Helper()
	task, err := f.st.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	task.Status, task.AssigneeID = store.StatusQueued, who.ID
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
}

func agentSession(t *testing.T, f *fixture, a store.Agent) string {
	t.Helper()
	got, err := f.st.GetAgent(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.SessionID
}

func taskSession(t *testing.T, f *fixture, taskID int64, a store.Agent) string {
	t.Helper()
	sid, _, err := f.st.TaskSession(taskID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestTaskSessionsOffResumesAgentSession(t *testing.T) {
	f := setup(t)
	f.chatSession(t, f.rook, "s-agent")
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if got := argAfter(run.Args, "--resume"); got != "s-agent" {
		t.Fatalf("--resume = %q, want s-agent", got)
	}
	if hasFlag(run.Args, "--fork-session") {
		t.Fatal("the agent session is resumed without --fork-session")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s2"})
	if got := agentSession(t, f, f.rook); got != "s2" {
		t.Fatalf("the agent's session = %q, want s2", got)
	}
}

func TestFreshSessionPerTask(t *testing.T) {
	f := setup(t)
	f.chatSession(t, f.rook, "s-agent")
	f.taskSessions(t, true)
	t1 := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if hasFlag(run.Args, "--resume") {
		t.Fatalf("new task: no --resume, got %v", argAfter(run.Args, "--resume"))
	}
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, t1.ID), "", "done"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t1"})
	if got := taskSession(t, f, t1.ID, f.rook); got != "s-t1" {
		t.Fatalf("the task's session = %q, want s-t1", got)
	}
	if got := agentSession(t, f, f.rook); got != "s-agent" {
		t.Fatalf("the agent's session = %q, want s-agent", got)
	}

	if _, err := f.tm.SendBack(f.leadCaller(), t1.Ref(), "more"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	again := f.fs.last(t, f.rook)
	if again.ID == run.ID {
		t.Fatal("no new run after Send back")
	}
	if got := argAfter(again.Args, "--resume"); got != "s-t1" {
		t.Fatalf("after Send back --resume = %q, want s-t1", got)
	}
	if hasFlag(again.Args, "--fork-session") {
		t.Fatal("the task session is resumed without --fork-session")
	}
}

func TestTaskStartedBeforeSettingResumesAgentOnce(t *testing.T) {
	f := setup(t)
	t1 := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent"})
	f.requeue(t, t1.ID, f.rook)

	f.taskSessions(t, true)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if got := argAfter(run.Args, "--resume"); got != "s-agent" {
		t.Fatalf("task started before the setting: --resume = %q, want s-agent", got)
	}
	if !hasFlag(run.Args, "--fork-session") {
		t.Fatal("the agent session resumed on a task must be forked (--fork-session)")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-x"})
	if got := taskSession(t, f, t1.ID, f.rook); got != "s-x" {
		t.Fatalf("the task's session = %q, want s-x", got)
	}
	if got := agentSession(t, f, f.rook); got != "s-agent" {
		t.Fatalf("the agent's session = %q, want s-agent", got)
	}
}

func TestStageHandoffNoForeignSession(t *testing.T) {
	f := setup(t)
	f.chatSession(t, f.rook, "s-agent")
	f.taskSessions(t, true)
	// Vera works on the task first, with her session on the task
	t1 := f.task(t, "A", f.vera, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.vera).ID, runner.Outcome{Status: store.RunDone, SessionID: "s-a"})
	if got := taskSession(t, f, t1.ID, f.vera); got != "s-a" {
		t.Fatalf("Vera's session on the task = %q", got)
	}
	// the task goes to Rook: it takes neither Vera's session nor his own chat session
	f.requeue(t, t1.ID, f.rook)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if hasFlag(run.Args, "--resume") {
		t.Fatalf("Rook does not resume any session, got --resume %q", argAfter(run.Args, "--resume"))
	}
}

func TestSettingOffIgnoresTaskSessions(t *testing.T) {
	f := setup(t)
	f.chatSession(t, f.rook, "s-agent")
	a, _ := f.st.GetAgent(f.rook.ID)
	t1 := f.task(t, "A", f.rook, store.StatusQueued)
	if err := f.st.SetTaskSession(t1.ID, f.rook.ID, "s-task", a.PromptHash); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if got := argAfter(run.Args, "--resume"); got != "s-agent" {
		t.Fatalf("setting off: --resume = %q, want s-agent", got)
	}
	if hasFlag(run.Args, "--fork-session") {
		t.Fatal("setting off: no --fork-session")
	}
}

func TestContextRecorded(t *testing.T) {
	f := setup(t)
	ctx := func(runID string) int64 {
		t.Helper()
		tokens, _, err := f.st.RunContext(runID)
		if err != nil {
			t.Fatal(err)
		}
		return tokens
	}
	agentCtx := func() store.Agent {
		t.Helper()
		a, err := f.st.GetAgent(f.rook.ID)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	// run without a task: on the run and on the agent
	if _, err := f.tm.UserMessage(f.rook.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s1", ContextTokens: 182000, ContextWindow: 1000000})
	if got := ctx(chat.ID); got != 182000 {
		t.Fatalf("run.context_tokens = %d", got)
	}
	if a := agentCtx(); a.ContextTokens != 182000 || a.ContextWindow != 1000000 {
		t.Fatalf("agent context = %d / %d", a.ContextTokens, a.ContextWindow)
	}

	// run on a task with the setting on: only on the run
	f.taskSessions(t, true)
	t1 := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	onTask := f.fs.last(t, f.rook)
	f.fs.finish(onTask.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t", ContextTokens: 50000, ContextWindow: 200000})
	if got := ctx(onTask.ID); got != 50000 {
		t.Fatalf("task run context_tokens = %d", got)
	}
	if a := agentCtx(); a.ContextTokens != 182000 {
		t.Fatalf("the agent does not change on the task session: %d", a.ContextTokens)
	}

	// setting off: on the agent too
	f.taskSessions(t, false)
	f.requeue(t, t1.ID, f.rook)
	mustReconcile(t, f)
	off := f.fs.last(t, f.rook)
	f.fs.finish(off.ID, runner.Outcome{Status: store.RunDone, SessionID: "s3", ContextTokens: 60000, ContextWindow: 200000})
	if got := ctx(off.ID); got != 60000 {
		t.Fatalf("run with the setting off context_tokens = %d", got)
	}
	if a := agentCtx(); a.ContextTokens != 60000 || a.ContextWindow != 200000 {
		t.Fatalf("setting off: agent context = %d / %d", a.ContextTokens, a.ContextWindow)
	}
}

// taskStatus reads the task's current status.
func taskStatus(t *testing.T, f *fixture, taskID int64) string {
	t.Helper()
	task, err := f.st.GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	return task.Status
}

func TestChatNoteBeforeNextTask(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "First job", f.rook, store.StatusQueued)
	t2 := f.task(t, "Second job", f.rook, store.StatusQueued)
	if _, err := f.tm.UserMessage(f.rook.ID, "how is it going?", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	if !strings.Contains(chat.Prompt, "how is it going?") {
		t.Fatalf("the chat run does not have the message: %s", chat.Prompt)
	}
	if strings.Contains(chat.Prompt, "First job") {
		t.Fatalf("the first run must be without a task: %s", chat.Prompt)
	}
	if s1, s2 := taskStatus(t, f, t1.ID), taskStatus(t, f, t2.ID); s1 != store.StatusQueued || s2 != store.StatusQueued {
		t.Fatalf("the tasks stay Queued while chat runs: %s / %s", s1, s2)
	}
	f.fs.mu.Lock()
	n := 0
	for _, s := range f.fs.specs {
		if s.Key == chat.Key {
			n++
		}
	}
	f.fs.mu.Unlock()
	if n != 1 {
		t.Fatalf("a single run per agent, got %d", n)
	}

	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", Result: "fine"})
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == chat.ID {
		t.Fatal("no task run after chat")
	}
	if got := taskStatus(t, f, t1.ID); got != store.StatusInProgress {
		t.Fatalf("T1 = %s, want In progress", got)
	}
	if strings.Contains(run.Prompt, "how is it going?") {
		t.Fatalf("the chat message got into the task run: %s", run.Prompt)
	}
}

func TestChatNoteInTaskWhenOff(t *testing.T) {
	f := setup(t)
	t1 := f.task(t, "First job", f.rook, store.StatusQueued)
	if _, err := f.tm.UserMessage(f.rook.ID, "how is it going?", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if got := taskStatus(t, f, t1.ID); got != store.StatusInProgress {
		t.Fatalf("T1 = %s, want In progress", got)
	}
	if !strings.Contains(run.Prompt, "how is it going?") {
		t.Fatalf("setting off: the message goes into the task run: %s", run.Prompt)
	}
}

// doneWithResult puts the task in Done with the given report.
func (f *fixture) doneWithResult(t *testing.T, task store.Task, result string) {
	t.Helper()
	task.Status, task.Result = store.StatusDone, result
	if err := f.st.SaveTask(&task); err != nil {
		t.Fatal(err)
	}
}

func TestFollowUpGetsThreadReports(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "Login", f.rook, store.StatusQueued)
	f.doneWithResult(t, t1, "added login")
	if err := f.st.AddTaskChanges([]store.TaskChange{{TaskID: t1.ID, Kind: "create", Tool: "Write", Path: "src/login.go"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.CreateTask(f.leadCaller(), "Fix login", "Handle empty passwords.", "Rook", "T-1", ""); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "Task T-2: Fix login") {
		t.Fatalf("the run is not on T-2: %s", run.Prompt)
	}
	i := strings.Index(run.Prompt, "Earlier work in this thread:")
	if i < 0 || !strings.Contains(run.Prompt[i:], "T-1: Login") || !strings.Contains(run.Prompt[i:], "added login") || !strings.Contains(run.Prompt[i:], "src/login.go") {
		t.Fatalf("the work from the thread is missing:\n%s", run.Prompt)
	}
	if d := strings.Index(run.Prompt, "Handle empty passwords."); d < 0 || d > i {
		t.Fatalf("the task description comes before the block:\n%s", run.Prompt)
	}
}

func TestFollowUpWithoutSettingNoPriorBlock(t *testing.T) {
	f := setup(t)
	t1 := f.task(t, "Login", f.rook, store.StatusQueued)
	f.doneWithResult(t, t1, "added login")
	if _, err := f.tm.CreateTask(f.leadCaller(), "Fix login", "", "Rook", "T-1", ""); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if run := f.fs.last(t, f.rook); strings.Contains(run.Prompt, "Earlier work in this thread") {
		t.Fatalf("setting off: no block:\n%s", run.Prompt)
	}
}

func TestResumedTaskNoPriorBlock(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "Login", f.rook, store.StatusQueued)
	f.doneWithResult(t, t1, "added login")
	if _, err := f.tm.CreateTask(f.leadCaller(), "Fix login", "", "Rook", "T-1", ""); err != nil {
		t.Fatal(err)
	}
	t2, err := f.st.GetTaskByNumber(f.p.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	first := f.fs.last(t, f.rook)
	f.fs.finish(first.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t2"})
	f.requeue(t, t2.ID, f.rook)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == first.ID || argAfter(run.Args, "--resume") != "s-t2" {
		t.Fatalf("the second run must resume s-t2, got %q", argAfter(run.Args, "--resume"))
	}
	if strings.Contains(run.Prompt, "Earlier work in this thread") || strings.Contains(run.Prompt, "Earlier attempt on this task") {
		t.Fatalf("session resumed: no block:\n%s", run.Prompt)
	}
}

func TestFreshSessionOnStartedTaskGetsOwnAttempt(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "Login", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, t1.ID), "", "added login form"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t1"})
	if _, err := f.tm.SendBack(f.leadCaller(), t1.Ref(), "add tests for empty passwords"); err != nil {
		t.Fatal(err)
	}
	// the instructions changed: the task's session can no longer be resumed
	if err := f.st.SetTaskSession(t1.ID, f.rook.ID, "s-t1", "old-hash"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	again := f.fs.last(t, f.rook)
	if again.ID == run.ID {
		t.Fatal("no new run after Send back")
	}
	if hasFlag(again.Args, "--resume") {
		t.Fatalf("hash changed: no --resume, got %q", argAfter(again.Args, "--resume"))
	}
	i := strings.Index(again.Prompt, "Earlier attempt on this task:")
	if i < 0 || !strings.Contains(again.Prompt[i:], "added login form") {
		t.Fatalf("the previous attempt with the report is missing:\n%s", again.Prompt)
	}
	// the feedback is already written by TaskTurn (Feedback on the previous attempt), not also the block
	if strings.Contains(again.Prompt[i:], "Feedback:") || !strings.Contains(again.Prompt, "Feedback on the previous attempt:\nadd tests for empty passwords") {
		t.Fatalf("the feedback once, in the turn:\n%s", again.Prompt)
	}
	if strings.Contains(again.Prompt, "Earlier work in this thread") {
		t.Fatalf("task already worked on: only its own attempt:\n%s", again.Prompt)
	}
}

func TestLeadDecisionGetsParent(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	parent := store.Task{ProjectID: f.p.ID, Title: "Checkout", Description: "Pay with card.", AssigneeID: f.lead.ID}
	if err := f.st.CreateTask(&parent); err != nil { // T-1
		t.Fatal(err)
	}
	parent.Status = store.StatusInProgress
	if err := f.st.SaveTask(&parent); err != nil {
		t.Fatal(err)
	}
	sub := store.Task{ProjectID: f.p.ID, Title: "Card form", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID, ParentTaskID: &parent.ID}
	if err := f.st.CreateTask(&sub); err != nil { // T-2
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, sub.ID), "", "form ready"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-sub"})
	mustReconcile(t, f)
	lead := f.fs.last(t, f.lead)
	i := strings.Index(lead.Prompt, "Parent task T-1: Checkout")
	if i < 0 || !strings.Contains(lead.Prompt[i:], "Pay with card.") || !strings.Contains(lead.Prompt[i:], "T-2 [review] Card form -> Rook") {
		t.Fatalf("the lead must see the parent:\n%s", lead.Prompt)
	}
	if n := strings.Index(lead.Prompt, "Notifications:"); n < i {
		t.Fatalf("the parent comes before the notifications:\n%s", lead.Prompt)
	}
}

// contextLimit sets the project's context threshold.
func (f *fixture) contextLimit(t *testing.T, limit int64) {
	t.Helper()
	p, err := f.st.GetProject(f.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.ContextLimit = limit
	if err := f.st.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	f.p = p
}

func getAgent(t *testing.T, f *fixture, a store.Agent) store.Agent {
	t.Helper()
	got, err := f.st.GetAgent(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// chatAt: a finished chat run with the given session and context.
func (f *fixture) chatAt(t *testing.T, a store.Agent, sessionID string, tokens int64) {
	t.Helper()
	if _, err := f.tm.UserMessage(a.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, a).ID, runner.Outcome{Status: store.RunDone, SessionID: sessionID, Result: "hi", ContextTokens: tokens, ContextWindow: 1000000})
}

func TestHandoverAfterLimit(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.chatAt(t, f.rook, "s-old", 214000)
	if !getAgent(t, f, f.rook).HandoverDue {
		t.Fatal("over the threshold: HandoverDue")
	}
	if _, err := f.tm.UserMessage(f.rook.ID, "next question", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "being cleared") {
		t.Fatalf("the next run is the handover:\n%s", run.Prompt)
	}
	if got := argAfter(run.Args, "--resume"); got != "s-old" {
		t.Fatalf("the handover resumes the agent's session: --resume = %q", got)
	}
	if strings.Contains(run.Prompt, "next question") {
		t.Fatalf("the handover does not deliver the notes:\n%s", run.Prompt)
	}
	if n, err := f.st.Undelivered(f.rook.ID); err != nil || len(n) != 1 {
		t.Fatalf("the note stays undelivered: %d %v", len(n), err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-old", Result: "Saved.", ContextTokens: 220000})
	a := getAgent(t, f, f.rook)
	if a.SessionID != "" || a.HandoverDue || a.ContextTokens != 0 {
		t.Fatalf("after the handover: session %q, due %v, context %d", a.SessionID, a.HandoverDue, a.ContextTokens)
	}
	if !f.hasMessage(f.rook.ID, "Session cleared at 214K tokens to save tokens; lessons saved to memory.") {
		t.Fatal("the chat note is missing")
	}
	mustReconcile(t, f)
	next := f.fs.last(t, f.rook)
	if next.ID == run.ID {
		t.Fatal("no run after the handover")
	}
	if hasFlag(next.Args, "--resume") {
		t.Fatalf("after the handover: no --resume, got %q", argAfter(next.Args, "--resume"))
	}
	if !strings.Contains(next.Prompt, "next question") {
		t.Fatalf("the note is delivered after the handover:\n%s", next.Prompt)
	}
}

func TestHandoverStoppedStillClears(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.chatAt(t, f.rook, "s-old", 214000)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "being cleared") {
		t.Fatalf("the handover starts for a free agent:\n%s", run.Prompt)
	}
	if err := f.tm.StopAgent(f.rook.ID); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunStopped})
	if a := getAgent(t, f, f.rook); a.SessionID != "" || a.HandoverDue {
		t.Fatalf("handover off: session %q, due %v", a.SessionID, a.HandoverDue)
	}
}

func TestHandoverDoesNotRetrigger(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.chatAt(t, f.rook, "s-old", 214000)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-old", ContextTokens: 300000})
	if getAgent(t, f, f.rook).HandoverDue {
		t.Fatal("the handover run does not set HandoverDue again")
	}
	mustReconcile(t, f)
	if again := f.fs.last(t, f.rook); again.ID != run.ID {
		t.Fatalf("no other handover:\n%s", again.Prompt)
	}
}

func TestTaskRunNoHandover(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", ContextTokens: 300000})
	if getAgent(t, f, f.rook).HandoverDue {
		t.Fatal("task runs do not mark the handover")
	}
}

func TestNoLimitNoHandover(t *testing.T) {
	f := setup(t)
	f.chatAt(t, f.rook, "s-old", 900000)
	if getAgent(t, f, f.rook).HandoverDue {
		t.Fatal("no threshold: no handover")
	}
}

func TestHandoverOnPauseOnlyWithChatNote(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.chatAt(t, f.rook, "s-old", 214000)
	if err := f.st.SetPaused(f.p.ID, true); err != nil {
		t.Fatal(err)
	}
	n := f.fs.count()
	mustReconcile(t, f)
	if f.fs.count() != n {
		t.Fatal("on pause, without a user message: no handover")
	}
	if _, err := f.tm.UserMessage(f.rook.ID, "next question", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "being cleared") || strings.Contains(run.Prompt, "next question") {
		t.Fatalf("on pause, with a message: handover first:\n%s", run.Prompt)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone})
	mustReconcile(t, f)
	if next := f.fs.last(t, f.rook); !strings.Contains(next.Prompt, "next question") || hasFlag(next.Args, "--resume") {
		t.Fatalf("after the handover, the message on a new session:\n%s", next.Prompt)
	}
}

// question puts an open question from the agent on the task (like ask_user from a run on a task).
func (f *fixture) question(t *testing.T, a store.Agent, taskID int64, text string) store.Question {
	t.Helper()
	q := store.Question{ProjectID: f.p.ID, AgentID: a.ID, TaskID: &taskID, RunID: "r", Text: text}
	if err := f.st.AddQuestion(&q); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestAnswerWaitsForItsTask(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "First job", f.rook, store.StatusQueued)
	t2 := f.task(t, "Second job", f.rook, store.StatusInProgress)
	q := f.question(t, f.rook, t2.ID, "Which color?")
	if err := f.tm.AnswerQuestion(q.ID, "use blue"); err != nil {
		t.Fatal(err)
	}
	if got := taskStatus(t, f, t2.ID); got != store.StatusQueued {
		t.Fatalf("T-2 = %s, want Queued after the answer", got)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "Task T-1: First job") {
		t.Fatalf("the first run is on T-1:\n%s", run.Prompt)
	}
	if strings.Contains(run.Prompt, "use blue") {
		t.Fatalf("the answer for T-2 does not go into the turn of T-1:\n%s", run.Prompt)
	}
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, t1.ID), "", "done"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t1"})
	mustReconcile(t, f)
	next := f.fs.last(t, f.rook)
	if next.ID == run.ID || !strings.Contains(next.Prompt, "Task T-2: Second job") {
		t.Fatalf("the second run is on T-2:\n%s", next.Prompt)
	}
	if !strings.Contains(next.Prompt, "use blue") {
		t.Fatalf("the answer goes into the turn of T-2:\n%s", next.Prompt)
	}
}

func TestAnswerOnPauseWaitsForTask(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "First job", f.rook, store.StatusInProgress)
	q := f.question(t, f.rook, t1.ID, "Which color?")
	if err := f.st.SetPaused(f.p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.AnswerQuestion(q.ID, "use blue"); err != nil {
		t.Fatal(err)
	}
	n := f.fs.count()
	mustReconcile(t, f)
	if f.fs.count() != n {
		t.Fatalf("on pause, the answer on a task does not start a chat run:\n%s", f.fs.last(t, f.rook).Prompt)
	}
	if err := f.st.SetPaused(f.p.ID, false); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "Task T-1: First job") || !strings.Contains(run.Prompt, "use blue") {
		t.Fatalf("after Start team the answer goes into the turn of the task:\n%s", run.Prompt)
	}
}

func TestCommentGoesToChatRun(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "Old job", f.rook, store.StatusDone)
	t2 := f.task(t, "Next job", f.rook, store.StatusQueued)
	if err := f.tm.UserComment(t1.ID, "why red?"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	if !strings.Contains(chat.Prompt, "why red?") || strings.Contains(chat.Prompt, "Task T-2") {
		t.Fatalf("the comment goes into a chat run:\n%s", chat.Prompt)
	}
	if got := taskStatus(t, f, t2.ID); got != store.StatusQueued {
		t.Fatalf("T-2 = %s, want Queued while chat runs", got)
	}
}

func TestAnswerWithoutTaskSessionsInTaskTurn(t *testing.T) {
	f := setup(t)
	f.task(t, "First job", f.rook, store.StatusQueued)
	t2 := f.task(t, "Second job", f.rook, store.StatusInProgress)
	q := f.question(t, f.rook, t2.ID, "Which color?")
	if err := f.tm.AnswerQuestion(q.ID, "use blue"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if !strings.Contains(run.Prompt, "Task T-1: First job") || !strings.Contains(run.Prompt, "use blue") {
		t.Fatalf("setting off: all notes in the turn of the first task:\n%s", run.Prompt)
	}
}

func TestStartedFromChatGetsRequest(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	if _, err := f.tm.UserMessage(f.rook.ID, "please add a dark mode toggle in Settings", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	if _, err := f.tm.StartTask(f.caller(t, chat), "Dark mode toggle", "Add the toggle.", ""); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", Result: "started"})
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == chat.ID || !strings.Contains(run.Prompt, "Dark mode toggle") {
		t.Fatalf("no task run:\n%s", run.Prompt)
	}
	i := strings.Index(run.Prompt, "Requested in chat:")
	if i < 0 || !strings.Contains(run.Prompt[i:], "please add a dark mode toggle in Settings") {
		t.Fatalf("the chat request is missing:\n%s", run.Prompt)
	}
}

func TestEarlierAttemptWithoutTaskSessions(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	t1 := f.task(t, "Login", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, t1.ID), "", "added login form"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent"})
	if err := f.st.SetHandoverDue(f.rook.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.SendBack(f.leadCaller(), t1.Ref(), "add tests"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	hand := f.fs.last(t, f.rook)
	if !strings.Contains(hand.Prompt, "being cleared") {
		t.Fatalf("handover first:\n%s", hand.Prompt)
	}
	f.fs.finish(hand.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent"})
	mustReconcile(t, f)
	again := f.fs.last(t, f.rook)
	if again.ID == hand.ID || hasFlag(again.Args, "--resume") {
		t.Fatalf("the task starts on a new session:\n%s", again.Prompt)
	}
	i := strings.Index(again.Prompt, "Earlier attempt on this task:")
	if i < 0 || !strings.Contains(again.Prompt[i:], "added login form") {
		t.Fatalf("the previous attempt is missing:\n%s", again.Prompt)
	}
}

func TestHandoverSkippedWhenLimitOff(t *testing.T) {
	for _, paused := range []bool{false, true} {
		f := setup(t)
		f.contextLimit(t, 200000)
		f.chatAt(t, f.rook, "s-old", 214000)
		f.contextLimit(t, 0)
		if err := f.st.SetPaused(f.p.ID, paused); err != nil {
			t.Fatal(err)
		}
		if _, err := f.tm.UserMessage(f.rook.ID, "next question", nil); err != nil {
			t.Fatal(err)
		}
		mustReconcile(t, f)
		run := f.fs.last(t, f.rook)
		if strings.Contains(run.Prompt, "being cleared") || !strings.Contains(run.Prompt, "next question") {
			t.Fatalf("paused=%v: no threshold, no handover:\n%s", paused, run.Prompt)
		}
		if argAfter(run.Args, "--resume") != "s-old" {
			t.Fatalf("paused=%v: the session stays", paused)
		}
		if getAgent(t, f, f.rook).HandoverDue {
			t.Fatalf("paused=%v: HandoverDue is cleared", paused)
		}
	}
}

func TestHandoverFailedNote(t *testing.T) {
	f := setup(t)
	f.contextLimit(t, 200000)
	f.chatAt(t, f.rook, "s-old", 214000)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunFailed, Error: "boom"})
	if !f.hasMessage(f.rook.ID, "Session cleared at 214K tokens to save tokens.") {
		t.Fatal("handover failed: note without lessons")
	}
	if f.hasMessage(f.rook.ID, "Session cleared at 214K tokens to save tokens; lessons saved to memory.") {
		t.Fatal("handover failed: no \"lessons saved\"")
	}
}
