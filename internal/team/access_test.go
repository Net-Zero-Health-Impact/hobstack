package team

import (
	"path/filepath"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

func runTaskWithDenials(t *testing.T, f *fixture, d []runner.Denial) store.Task {
	t.Helper()
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, Denials: d})
	return task
}

func TestDenialsBecomeAccessRequest(t *testing.T) {
	f := setup(t)
	task := runTaskWithDenials(t, f, []runner.Denial{
		{Tool: "Bash", Detail: "ls /"}, {Tool: "Bash", Detail: "ls /etc"},
		{Tool: "TodoWrite", Detail: "x"}, {Tool: "Task"}, {Tool: "Agent"}, {Tool: "TaskCreate"},
	})
	rs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(rs) != 1 || rs[0].Tool != "Bash" || rs[0].Count != 1 || rs[0].Detail != "ls /" || rs[0].TaskID == nil || *rs[0].TaskID != task.ID {
		t.Fatalf("%+v", rs)
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	found := false
	for _, e := range evs {
		if e.Kind == "denied" && e.Text == "Rook was denied Bash: ls /" {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", evs)
	}
}

func TestDenialsCountAcrossRuns(t *testing.T) {
	f := setup(t)
	runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Detail: "ls /"}})
	f.task(t, "B", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunFailed, Error: "x", Denials: []runner.Denial{{Tool: "Bash", Detail: "ls /"}}})
	// another task = another request: the approval is given on its task
	rs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(rs) != 2 || rs[0].Count != 1 || rs[1].Count != 1 || *rs[0].TaskID == *rs[1].TaskID {
		t.Fatalf("%+v", rs)
	}
}

// all the tools in the fixed denial list (not just the old ones) are ignored
func TestDenialsIgnoreFixedDenyList(t *testing.T) {
	f := setup(t)
	runTaskWithDenials(t, f, []runner.Denial{{Tool: "TaskUpdate"}, {Tool: "TaskList"}, {Tool: "TaskGet"}})
	if rs, _ := f.st.ListOpenAccessRequests(f.p.ID); len(rs) != 0 {
		t.Fatalf("fixed denials are not access requests: %+v", rs)
	}
}

// a run stopped after a denial (without report_done) waits for the approval: the task stays In progress, it does not go to review
func TestDeniedRunWaitsForApproval(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Detail: "git stash"}})
	f.wantStatus(t, task.Number, store.StatusInProgress)
	if !f.hasMessage(f.rook.ID, "T-1 is waiting for your approval in Needs you.") {
		t.Fatal("the note is missing")
	}
}

// writes outside the agent's folder do not reach Needs you (there is nothing to approve), only the history
func TestDenialsWriteOutsideFolderMakeNoRequest(t *testing.T) {
	f := setup(t)
	task := runTaskWithDenials(t, f, []runner.Denial{
		{Tool: "Write", Detail: "/tmp/vt-test/run.mjs"},
		{Tool: "Edit", Detail: filepath.Join(filepath.Dir(f.p.Workdir), "other", "a.go")},
		{Tool: "Write", Detail: filepath.Join(f.p.Workdir, "a.txt")},
	})
	rs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(rs) != 1 || rs[0].Detail != filepath.Join(f.p.Workdir, "a.txt") {
		t.Fatalf("only a write inside the folder is a request: %+v", rs)
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	n := 0
	for _, e := range evs {
		if e.Kind == "denied" {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("all denials stay in the history: %+v", evs)
	}
}

// unverifiedCmd: a command no HobStack rule refuses, that claude refuses on its own in dontAsk mode
// (verified with claude 2.1.332: `rm` in the same command as a `bash -c` with `$(...)`)
const unverifiedCmd = "rm -f out/a-*.png; bash -c 'm(){ echo $(for f in \"$@\"; do printf \"%s\" $f; done); }; m 1 2'"

func shellRook(t *testing.T, f *fixture) {
	t.Helper()
	f.rook.Tools = []string{"write", "shell"}
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
}

func eventsOf(f *fixture, taskID int64, kind string) int {
	evs, _ := f.st.ListTaskEvents(taskID)
	n := 0
	for _, e := range evs {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

// an agent with Shell refused a Bash command that no rule explains: there is nothing for the user to approve,
// so no card; the task goes back to the queue with a note telling the agent to split the command
func TestUnverifiedShellCommandRequeuesWithNote(t *testing.T) {
	f := setup(t)
	shellRook(t, f)
	task := runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Detail: unverifiedCmd[:40] + "...", Command: unverifiedCmd}})
	if rs, _ := f.st.ListOpenAccessRequests(f.p.ID); len(rs) != 0 {
		t.Fatalf("no card expected: %+v", rs)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status == store.StatusReview || got.Status == store.StatusBlocked {
		t.Fatalf("status %q: the task must go back to the queue", got.Status)
	}
	if eventsOf(f, task.ID, "requeued") != 1 || eventsOf(f, task.ID, "denied") != 1 {
		evs, _ := f.st.ListTaskEvents(task.ID)
		t.Fatalf("%+v", evs)
	}
	if !f.hasMessage(f.rook.ID, "Claude Code refused this command") {
		t.Fatal("the note to the agent is missing")
	}
}

// the same refusal over and over does not loop: after the second requeue the run ends as any run without report_done
func TestUnverifiedShellCommandStopsLooping(t *testing.T) {
	f := setup(t)
	shellRook(t, f)
	task := runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Command: unverifiedCmd, Detail: "x"}})
	for i := 0; i < 2; i++ {
		mustReconcile(t, f)
		f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, Denials: []runner.Denial{{Tool: "Bash", Command: unverifiedCmd, Detail: "x"}}})
	}
	if n := eventsOf(f, task.ID, "requeued"); n != 2 {
		t.Fatalf("requeued %d times, want 2", n)
	}
	got, _ := f.st.GetTask(task.ID)
	if got.Status == store.StatusQueued || got.Status == store.StatusInProgress {
		t.Fatalf("status %q: the third refusal must not requeue again", got.Status)
	}
}

// package installs stay a card (Allow package installs), even for an agent with Shell
func TestUnverifiedDoesNotSwallowPackageDenials(t *testing.T) {
	f := setup(t)
	shellRook(t, f)
	runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Detail: "npm install left-pad"}})
	if rs, _ := f.st.ListOpenAccessRequests(f.p.ID); len(rs) != 1 {
		t.Fatalf("%+v", rs)
	}
}

// in chat (no task) there is no card either; the agent gets the note in its thread
func TestUnverifiedShellCommandInChat(t *testing.T) {
	f := setup(t)
	shellRook(t, f)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID}, f.rook, []runner.Denial{{Tool: "Bash", Command: unverifiedCmd, Detail: "x"}})
	f.tm.work.Unlock()
	if rs, _ := f.st.ListOpenAccessRequests(f.p.ID); len(rs) != 0 {
		t.Fatalf("%+v", rs)
	}
	if !f.hasMessage(f.rook.ID, "Claude Code refused this command") {
		t.Fatal("the note is missing")
	}
}

// a long command whose package install sits past the 120-character detail: the card keeps the install
// command as its detail, so Needs you can offer "Allow package installs"
func TestPackageDenialKeepsInstallCommand(t *testing.T) {
	f := setup(t)
	shellRook(t, f)
	cmd := `cd "/work/repo scout" && mkdir -p tools/kokoro/models public/voice src out && cp /a/very/long/path/kokoro-v1.0.onnx tools/kokoro/models/ && npm i remotion @remotion/cli react`
	runTaskWithDenials(t, f, []runner.Denial{{Tool: "Bash", Detail: cmd[:120] + "...", Command: cmd}})
	rs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(rs) != 1 || rs[0].Detail != "npm i remotion @remotion/cli react" {
		t.Fatalf("%+v", rs)
	}
}
