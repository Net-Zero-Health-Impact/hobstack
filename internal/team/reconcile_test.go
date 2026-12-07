package team

import (
	"errors"
	"os"
	"strings"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

func mustReconcile(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.tm.Reconcile(f.p.ID); err != nil {
		t.Fatal(err)
	}
}

func turn(spec runner.Spec) string { return argValue(spec.Args, "-p") }

func TestLeadWakesOnUserMessage(t *testing.T) {
	f := setup(t)
	if _, err := f.tm.UserMessage(f.lead.ID, "Do the import", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if f.fs.count() != 1 {
		t.Fatalf("runs started: %d", f.fs.count())
	}
	spec := f.fs.last(t, f.lead)
	if !strings.Contains(turn(spec), "User: Do the import") || !strings.HasPrefix(turn(spec), "Your direct team:") {
		t.Fatalf("turn message: %q", turn(spec))
	}
	if spec.Dir != f.p.Workdir || argValue(spec.Args, "--model") != "sonnet" || hasFlag(spec.Args, "--resume") {
		t.Fatalf("spec = %+v", spec)
	}
	mustReconcile(t, f) // the message is delivered: nothing starts any more
	if f.fs.count() != 1 {
		t.Fatalf("the second reconcile started something: %d", f.fs.count())
	}
}

func TestRunArguments(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	args := f.fs.last(t, f.rook).Args
	for _, flag := range []string{"--strict-mcp-config", "--verbose"} {
		if !hasFlag(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	checks := map[string]string{
		"--output-format":   "stream-json",
		"--setting-sources": "user",
		"--model":           "sonnet",
	}
	for flag, want := range checks {
		if got := argValue(args, flag); got != want {
			t.Errorf("%s = %q, want %q", flag, got, want)
		}
	}
	if hasFlag(args, "--max-budget-usd") {
		t.Error("without a budget set, --max-budget-usd must not be sent")
	}
	if hasFlag(args, "--effort") {
		t.Error("without an effort set, --effort must not be sent")
	}
	// writing is restricted to the agent's folder, so the rule has the path in parentheses
	if !strings.Contains(argValue(args, "--settings"), `"Edit(`) {
		t.Error("Rook has the write tool: --settings should allow Edit in its folder")
	}
	if !strings.Contains(argValue(args, "--mcp-config"), `"url":"http://127.0.0.1:7777/mcp/`) {
		t.Errorf("--mcp-config = %s", argValue(args, "--mcp-config"))
	}
	if !strings.Contains(argValue(args, "--append-system-prompt"), "You are Rook, Backend Dev, in the project ApiUnit. You report to Lead.") {
		t.Error("wrong system prompt")
	}
}

func TestFullFlow(t *testing.T) {
	f := setup(t)
	f.tm.UserMessage(f.lead.ID, "Do the import", nil)
	mustReconcile(t, f)
	lead1 := f.fs.last(t, f.lead)
	lc := f.caller(t, lead1)
	for _, x := range [][2]string{{"A", "Rook"}, {"B", "Vera"}, {"C", "rook"}} {
		if _, err := f.tm.CreateTask(lc, x[0], "", x[1], "", ""); err != nil {
			t.Fatal(err)
		}
	}
	f.fs.finish(lead1.ID, runner.Outcome{Status: "done", SessionID: "s-lead", Result: "Delegated."})
	if !f.hasMessage(f.lead.ID, "Delegated.") {
		t.Fatal("the lead's final answer is missing from the thread")
	}

	// two workers in parallel; T-3 waits behind Rook
	mustReconcile(t, f)
	rook1, vera1 := f.fs.last(t, f.rook), f.fs.last(t, f.vera)
	if !strings.Contains(turn(rook1), "Task T-1: A") || !strings.Contains(turn(vera1), "Task T-2: B") {
		t.Fatalf("turns: %q / %q", turn(rook1), turn(vera1))
	}
	f.wantStatus(t, 1, store.StatusInProgress)
	f.wantStatus(t, 3, store.StatusQueued)

	// Rook reports T-1: the lead is woken with --resume and the notification
	if _, err := f.tm.ReportDone(f.caller(t, rook1), "", "A is done"); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	lead2 := f.fs.last(t, f.lead)
	if lead2.ID == lead1.ID || !strings.Contains(turn(lead2), "Rook finished T-1 (review): A is done") {
		t.Fatalf("the lead was not woken correctly: %q", turn(lead2))
	}
	if argValue(lead2.Args, "--resume") != "s-lead" {
		t.Fatalf("--resume = %q", argValue(lead2.Args, "--resume"))
	}

	// Rook's process ends: it takes T-3, continuing the session
	f.fs.finish(rook1.ID, runner.Outcome{Status: "done", SessionID: "s-rook", Result: "done"})
	mustReconcile(t, f)
	rook2 := f.fs.last(t, f.rook)
	if !strings.Contains(turn(rook2), "Task T-3: C") || argValue(rook2.Args, "--resume") != "s-rook" {
		t.Fatalf("rook2: %q resume=%q", turn(rook2), argValue(rook2.Args, "--resume"))
	}

	// the lead sends T-1 back; Rook finishes T-3 without report_done
	if _, err := f.tm.SendBack(f.caller(t, lead2), "T-1", "Tests are missing"); err != nil {
		t.Fatal(err)
	}
	f.fs.finish(lead2.ID, runner.Outcome{Status: "done", SessionID: "s-lead"})
	f.fs.finish(rook2.ID, runner.Outcome{Status: "done", SessionID: "s-rook", Result: "C is done"})
	if got := f.wantStatus(t, 3, store.StatusReview); got.Result != "C is done" {
		t.Fatalf("T-3 result = %q", got.Result)
	}

	mustReconcile(t, f)
	rook3 := f.fs.last(t, f.rook)
	if !strings.Contains(turn(rook3), "Task T-1: A") || !strings.Contains(turn(rook3), "Feedback on the previous attempt:\nTests are missing") {
		t.Fatalf("rook3: %q", turn(rook3))
	}
	lead3 := f.fs.last(t, f.lead)
	if !strings.Contains(turn(lead3), "Rook finished T-3 without report_done (review): C is done") {
		t.Fatalf("lead3: %q", turn(lead3))
	}
	if _, err := f.tm.AcceptTask(f.caller(t, lead3), "T-3", ""); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 3, store.StatusDone)
}

func TestMaxParallel(t *testing.T) {
	f := setup(t)
	f.p.MaxParallel = 1
	f.st.UpdateProject(f.p)
	f.task(t, "A", f.rook, store.StatusQueued)
	f.task(t, "B", f.vera, store.StatusQueued)
	mustReconcile(t, f)
	if f.fs.count() != 1 {
		t.Fatalf("runs started: %d, want 1", f.fs.count())
	}
	f.wantStatus(t, 2, store.StatusQueued)
}

func TestFailedWorkerRunGoesToReview(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: "failed", Error: "Reached maximum budget ($1)"})
	if got := f.wantStatus(t, 1, store.StatusReview); got.Result != "run failed: Reached maximum budget ($1)" {
		t.Fatalf("result = %q", got.Result)
	}
	pending, _ := f.st.Undelivered(f.lead.ID)
	if len(pending) != 1 || !strings.Contains(pending[0].Text, "Rook's run on T-1 failed") {
		t.Fatalf("lead notifications: %+v", pending)
	}
	if !f.hasMessage(f.rook.ID, "Run failed: Reached maximum budget") {
		t.Error("the event is missing from the worker's thread")
	}
}

func TestStopAndResume(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)

	if err := f.tm.Stop(f.p.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.fs.stopped) != 1 || f.fs.stopped[0] != run.ID {
		t.Fatalf("stopped: %v", f.fs.stopped)
	}
	f.wantStatus(t, 1, store.StatusQueued)
	if p, _ := f.st.GetProject(f.p.ID); !p.Paused {
		t.Fatal("the project is not paused")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "stopped", Error: "stopped"})
	mustReconcile(t, f)
	if f.fs.count() != 1 {
		t.Fatal("nothing should start while paused")
	}

	if err := f.tm.Resume(f.p.ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if f.fs.count() != 2 {
		t.Fatalf("after Resume: %d runs", f.fs.count())
	}
}

func TestResumeWakesLeadForReview(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusReview)
	if err := f.tm.Stop(f.p.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.Resume(f.p.ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if f.fs.count() != 1 {
		t.Fatalf("runs started: %d", f.fs.count())
	}
	got := turn(f.fs.last(t, f.lead))
	if !strings.Contains(got, "The team was restarted") || !strings.Contains(got, "T-1") {
		t.Fatalf("lead's turn: %q", got)
	}
}

func TestWorkdirChangeStartsNewSession(t *testing.T) {
	f := setup(t)
	f.tm.UserMessage(f.rook.ID, "hello", nil)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: "done", SessionID: "s-rook", Result: "ok"})

	f.p.Workdir = t.TempDir()
	f.p.Folders[0].Path = f.p.Workdir // workdir follows the first folder
	if err := f.st.UpdateProject(f.p); err != nil {
		t.Fatal(err)
	}
	f.tm.UserMessage(f.rook.ID, "again", nil)
	mustReconcile(t, f)
	if hasFlag(f.fs.last(t, f.rook).Args, "--resume") {
		t.Fatal("folder changed: --resume must not be used")
	}
}

func TestRecover(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	f.st.CreateRun(&store.Run{ID: "r-old", AgentID: f.rook.ID, TaskID: task.ID})
	if err := f.tm.Recover(); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.st.GetRun("r-old"); r.Status != store.RunInterrupted {
		t.Fatalf("old run: %q", r.Status)
	}
	f.wantStatus(t, 1, store.StatusQueued)
	if p, _ := f.st.GetProject(f.p.ID); p.Paused {
		t.Fatal("the restart does not pause the project")
	}
}

// After a restart, the queued tasks start by themselves (without Start team); a project
// stopped by the user stays stopped.
func TestRecoverWakesProjects(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	stopped := store.Project{Name: "Stopped", Workdir: t.TempDir()}
	if _, err := f.st.CreateProject(&stopped); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetPaused(stopped.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.tm.Recover(); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.st.GetProject(stopped.ID); !p.Paused {
		t.Fatal("a project stopped by the user must stay stopped")
	}
	// the Run loop reconciles the woken projects; here we do it by hand
	f.tm.mu.Lock()
	kicked := f.tm.pending[f.p.ID]
	f.tm.mu.Unlock()
	if !kicked {
		t.Fatal("Recover must wake the projects")
	}
	if err := f.tm.Reconcile(f.p.ID); err != nil {
		t.Fatal(err)
	}
	if f.fs.count() != 1 {
		t.Fatalf("the queued task should have been picked up: %d runs", f.fs.count())
	}
	f.fs.last(t, f.rook)
	f.wantStatus(t, 1, store.StatusInProgress)
}

func TestMissingWorkdirPausesProject(t *testing.T) {
	f := setup(t)
	f.tm.UserMessage(f.lead.ID, "hello", nil)
	os.RemoveAll(f.p.Workdir)
	mustReconcile(t, f)
	if f.fs.count() != 0 {
		t.Fatal("nothing should have been started")
	}
	if p, _ := f.st.GetProject(f.p.ID); !p.Paused {
		t.Fatal("the project should have been paused")
	}
	if !f.hasMessage(f.lead.ID, "Cannot start Lead") {
		t.Fatal("the explanation is missing from the lead's thread")
	}
}

func TestPromptChangeStartsNewSession(t *testing.T) {
	f := setup(t)
	f.st.SetSession(f.rook.ID, "s-old", "hash-old")
	f.tm.UserMessage(f.rook.ID, "hello", nil)
	mustReconcile(t, f)
	if hasFlag(f.fs.last(t, f.rook).Args, "--resume") {
		t.Fatal("prompt changed: --resume must not be used")
	}
	if !f.hasMessage(f.rook.ID, "new session") {
		t.Fatal("the new-session event is missing")
	}
}

func TestDirectMessageToWorker(t *testing.T) {
	f := setup(t)
	f.tm.UserMessage(f.rook.ID, "how are you?", nil)
	mustReconcile(t, f)
	if got := turn(f.fs.last(t, f.rook)); !strings.Contains(got, "Notifications:\n- User: how are you?") {
		t.Fatalf("worker: %q", got)
	}
	if got := turn(f.fs.last(t, f.lead)); !strings.Contains(got, "User -> Rook: how are you?") {
		t.Fatalf("lead: %q", got)
	}
	msgs, _ := f.st.ListMessages(f.rook.ID)
	if !msgs[0].Delivered {
		t.Fatal("the message should have been marked delivered")
	}
}

func TestBlockedTaskActions(t *testing.T) {
	f := setup(t)
	a := f.task(t, "A", f.rook, store.StatusBlocked)
	b := f.task(t, "B", f.rook, store.StatusBlocked)
	c := f.task(t, "C", f.rook, store.StatusQueued)
	if err := f.tm.Unblock(a.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.wantStatus(t, 1, store.StatusQueued); got.SendBacks != 0 {
		t.Fatalf("send_backs = %d", got.SendBacks)
	}
	if err := f.tm.AcceptBlocked(b.ID); err != nil {
		t.Fatal(err)
	}
	f.wantStatus(t, 2, store.StatusDone)
	if err := f.tm.AcceptBlocked(c.ID); !errors.Is(err, ErrNotBlocked) {
		t.Fatalf("task not blocked: %v", err)
	}
	if !f.hasMessage(f.lead.ID, "The user unblocked T-1") {
		t.Fatal("the lead must be notified")
	}
}

func TestBudgetFlagWhenSet(t *testing.T) {
	f := setup(t)
	f.p.BudgetUSD = 1.5
	f.st.UpdateProject(f.p)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if got := argValue(f.fs.last(t, f.rook).Args, "--max-budget-usd"); got != "1.50" {
		t.Fatalf("--max-budget-usd = %q, want 1.50", got)
	}
}

func TestUnlimitedParallel(t *testing.T) {
	f := setup(t)
	f.p.MaxParallel = 0 // no limit
	f.st.UpdateProject(f.p)
	quill := store.Agent{ProjectID: f.p.ID, Name: "Quill", ParentID: &f.lead.ID, Model: "haiku"}
	if err := f.st.CreateAgent(&quill); err != nil {
		t.Fatal(err)
	}
	f.task(t, "A", f.rook, store.StatusQueued)
	f.task(t, "B", f.vera, store.StatusQueued)
	f.task(t, "C", quill, store.StatusQueued)
	mustReconcile(t, f)
	if f.fs.count() != 3 {
		t.Fatalf("runs started: %d, want 3 (no limit)", f.fs.count())
	}
}

// With a small max_parallel, whoever has to decide (here the reviewer) starts ahead of the
// queued tasks; otherwise the review would wait behind the whole queue.
func TestDecisionsBeforeQueue(t *testing.T) {
	f := setup(t)
	f.p.MaxParallel = 1
	f.st.UpdateProject(f.p)
	f.rook.ReviewerID = &f.vera.ID
	f.st.UpdateAgent(f.rook)
	done := f.task(t, "A", f.rook, store.StatusInProgress)
	if _, err := f.tm.ReportDone(f.workerCaller(f.rook, done.ID), "", "A is done"); err != nil {
		t.Fatal(err)
	}
	f.task(t, "B", f.rook, store.StatusQueued)
	f.task(t, "C", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if f.fs.count() != 1 || f.fs.last(t, f.vera).ID == "" {
		t.Fatalf("runs: %d, want only Vera", f.fs.count())
	}
	f.wantStatus(t, 2, store.StatusQueued)
}

// Without Start team after a restart, deciders are woken by Recover itself; a project
// stopped by the user wakes them only at Start team (Resume).
func TestRecoverWakesDecisions(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusReview) // at the lead
	if err := f.tm.Recover(); err != nil {
		t.Fatal(err)
	}
	pending, _ := f.st.Undelivered(f.lead.ID)
	if len(pending) != 1 || pending[0].Text != "The team was restarted. Waiting for your decision: T-1." {
		t.Fatalf("lead: %+v", pending)
	}

	g := setup(t)
	g.task(t, "B", g.rook, store.StatusReview)
	if err := g.st.SetPaused(g.p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := g.tm.Recover(); err != nil {
		t.Fatal(err)
	}
	if p, _ := g.st.Undelivered(g.lead.ID); len(p) != 0 {
		t.Fatalf("project stopped: %+v", p)
	}
}

// An agent with an effort gets it at --effort on every run; the stored value is what is sent.
func TestRunArgumentsEffort(t *testing.T) {
	f := setup(t)
	f.rook.Effort = "xhigh"
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if got := argValue(f.fs.last(t, f.rook).Args, "--effort"); got != "xhigh" {
		t.Fatalf("--effort = %q, want xhigh", got)
	}
}
