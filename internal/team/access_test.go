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
