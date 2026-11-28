package team

import (
	"strings"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// taskSessions porneste / opreste setarea "sesiune noua pe task" a proiectului.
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

// chatSession da agentului o sesiune de chat cu hash-ul corect: un run de chat terminat cu sessionID.
func (f *fixture) chatSession(t *testing.T, a store.Agent, sessionID string) {
	t.Helper()
	if _, err := f.tm.UserMessage(a.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, a).ID, runner.Outcome{Status: store.RunDone, SessionID: sessionID, Result: "hi"})
}

// requeue pune task-ul inapoi in Queued la agentul dat (fara run activ pe el).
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
		t.Fatalf("--resume = %q, vreau s-agent", got)
	}
	if hasFlag(run.Args, "--fork-session") {
		t.Fatal("sesiunea agentului se reia fara --fork-session")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s2"})
	if got := agentSession(t, f, f.rook); got != "s2" {
		t.Fatalf("sesiunea agentului = %q, vreau s2", got)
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
		t.Fatalf("task nou: fara --resume, am %v", argAfter(run.Args, "--resume"))
	}
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, t1.ID), "", "done"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t1"})
	if got := taskSession(t, f, t1.ID, f.rook); got != "s-t1" {
		t.Fatalf("sesiunea task-ului = %q, vreau s-t1", got)
	}
	if got := agentSession(t, f, f.rook); got != "s-agent" {
		t.Fatalf("sesiunea agentului = %q, vreau s-agent", got)
	}

	if _, err := f.tm.SendBack(f.leadCaller(), t1.Ref(), "more"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	again := f.fs.last(t, f.rook)
	if again.ID == run.ID {
		t.Fatal("niciun run nou dupa Send back")
	}
	if got := argAfter(again.Args, "--resume"); got != "s-t1" {
		t.Fatalf("dupa Send back --resume = %q, vreau s-t1", got)
	}
	if hasFlag(again.Args, "--fork-session") {
		t.Fatal("sesiunea task-ului se reia fara --fork-session")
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
		t.Fatalf("task inceput inainte de setare: --resume = %q, vreau s-agent", got)
	}
	if !hasFlag(run.Args, "--fork-session") {
		t.Fatal("sesiunea agentului reluata pe task trebuie bifurcata (--fork-session)")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-x"})
	if got := taskSession(t, f, t1.ID, f.rook); got != "s-x" {
		t.Fatalf("sesiunea task-ului = %q, vreau s-x", got)
	}
	if got := agentSession(t, f, f.rook); got != "s-agent" {
		t.Fatalf("sesiunea agentului = %q, vreau s-agent", got)
	}
}

func TestStageHandoffNoForeignSession(t *testing.T) {
	f := setup(t)
	f.chatSession(t, f.rook, "s-agent")
	f.taskSessions(t, true)
	// Vera lucreaza intai pe task, cu sesiunea ei pe task
	t1 := f.task(t, "A", f.vera, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.vera).ID, runner.Outcome{Status: store.RunDone, SessionID: "s-a"})
	if got := taskSession(t, f, t1.ID, f.vera); got != "s-a" {
		t.Fatalf("sesiunea Verei pe task = %q", got)
	}
	// task-ul trece la Rook: nu ia nici sesiunea Verei, nici pe a lui de chat
	f.requeue(t, t1.ID, f.rook)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if hasFlag(run.Args, "--resume") {
		t.Fatalf("Rook nu reia nicio sesiune, am --resume %q", argAfter(run.Args, "--resume"))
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
		t.Fatalf("setarea oprita: --resume = %q, vreau s-agent", got)
	}
	if hasFlag(run.Args, "--fork-session") {
		t.Fatal("setarea oprita: fara --fork-session")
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

	// run fara task: pe run si pe agent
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

	// run pe task cu setarea pornita: doar pe run
	f.taskSessions(t, true)
	t1 := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	onTask := f.fs.last(t, f.rook)
	f.fs.finish(onTask.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-t", ContextTokens: 50000, ContextWindow: 200000})
	if got := ctx(onTask.ID); got != 50000 {
		t.Fatalf("run pe task context_tokens = %d", got)
	}
	if a := agentCtx(); a.ContextTokens != 182000 {
		t.Fatalf("agentul nu se schimba pe sesiunea task-ului: %d", a.ContextTokens)
	}

	// setarea oprita: si pe agent
	f.taskSessions(t, false)
	f.requeue(t, t1.ID, f.rook)
	mustReconcile(t, f)
	off := f.fs.last(t, f.rook)
	f.fs.finish(off.ID, runner.Outcome{Status: store.RunDone, SessionID: "s3", ContextTokens: 60000, ContextWindow: 200000})
	if got := ctx(off.ID); got != 60000 {
		t.Fatalf("run cu setarea oprita context_tokens = %d", got)
	}
	if a := agentCtx(); a.ContextTokens != 60000 || a.ContextWindow != 200000 {
		t.Fatalf("setarea oprita: agent context = %d / %d", a.ContextTokens, a.ContextWindow)
	}
}

// taskStatus citeste statusul de acum al task-ului.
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
		t.Fatalf("run-ul de chat nu are mesajul: %s", chat.Prompt)
	}
	if strings.Contains(chat.Prompt, "First job") {
		t.Fatalf("primul run trebuie sa fie fara task: %s", chat.Prompt)
	}
	if s1, s2 := taskStatus(t, f, t1.ID), taskStatus(t, f, t2.ID); s1 != store.StatusQueued || s2 != store.StatusQueued {
		t.Fatalf("task-urile raman Queued cat merge chat-ul: %s / %s", s1, s2)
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
		t.Fatalf("un singur run per agent, am %d", n)
	}

	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", Result: "fine"})
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == chat.ID {
		t.Fatal("niciun run pe task dupa chat")
	}
	if got := taskStatus(t, f, t1.ID); got != store.StatusInProgress {
		t.Fatalf("T1 = %s, vreau In progress", got)
	}
	if strings.Contains(run.Prompt, "how is it going?") {
		t.Fatalf("mesajul de chat a intrat in run-ul pe task: %s", run.Prompt)
	}
}

func TestAnswerGoesToTask(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "First job", f.rook, store.StatusQueued)
	a, err := f.st.GetAgent(f.rook.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.addUserMessage(a, "use blue", nil, true, false); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if got := taskStatus(t, f, t1.ID); got != store.StatusInProgress {
		t.Fatalf("T1 = %s, vreau In progress", got)
	}
	if !strings.Contains(run.Prompt, "use blue") {
		t.Fatalf("raspunsul trebuie sa intre in run-ul pe task: %s", run.Prompt)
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
		t.Fatalf("T1 = %s, vreau In progress", got)
	}
	if !strings.Contains(run.Prompt, "how is it going?") {
		t.Fatalf("setarea oprita: mesajul intra in run-ul pe task: %s", run.Prompt)
	}
}

func TestAnswerWaitsForTaskAfterChat(t *testing.T) {
	f := setup(t)
	f.taskSessions(t, true)
	t1 := f.task(t, "First job", f.rook, store.StatusQueued)
	a, err := f.st.GetAgent(f.rook.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.addUserMessage(a, "use blue", nil, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.UserMessage(f.rook.ID, "how is it going?", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	chat := f.fs.last(t, f.rook)
	if !strings.Contains(chat.Prompt, "how is it going?") || strings.Contains(chat.Prompt, "use blue") {
		t.Fatalf("run-ul de chat: mesajul da, raspunsul nu: %s", chat.Prompt)
	}
	if got := taskStatus(t, f, t1.ID); got != store.StatusQueued {
		t.Fatalf("T1 = %s, vreau Queued", got)
	}

	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-agent", Result: "fine"})
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if run.ID == chat.ID || taskStatus(t, f, t1.ID) != store.StatusInProgress {
		t.Fatal("niciun run pe task dupa chat")
	}
	if !strings.Contains(run.Prompt, "use blue") {
		t.Fatalf("raspunsul trebuie sa intre in run-ul pe task: %s", run.Prompt)
	}
}
