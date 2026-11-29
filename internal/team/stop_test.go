package team

import (
	"errors"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// Stop on a task in progress: the run stops, the task waits in Queued (stopped) and the agent moves on to
// the next task; Resume puts it back to work.
func TestStopTaskWaitsForResume(t *testing.T) {
	f := setup(t)
	first := f.task(t, "Build page", f.rook, store.StatusQueued)
	second := f.task(t, "Write docs", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)

	if err := f.tm.StopTask(first.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.fs.stopped) != 1 || f.fs.stopped[0] != run.ID {
		t.Fatalf("run not stopped: %v", f.fs.stopped)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunStopped})
	got, _ := f.st.GetTask(first.ID)
	if got.Status != store.StatusQueued || !got.Stopped {
		t.Fatalf("after stop: %s stopped=%v", got.Status, got.Stopped)
	}
	if !f.hasMessage(f.rook.ID, "The user stopped your work on "+first.Ref()) {
		t.Fatal("the agent was not told")
	}

	// the agent takes the next task, not the stopped one
	mustReconcile(t, f)
	if got, _ := f.st.GetTask(second.ID); got.Status != store.StatusInProgress {
		t.Fatalf("second task: %s", got.Status)
	}
	if got, _ := f.st.GetTask(first.ID); got.Status != store.StatusQueued {
		t.Fatalf("the stopped task started: %s", got.Status)
	}
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunStopped})
	if err := f.tm.StopTask(second.ID); err != nil { // in the queue, not started: only stopped
		t.Fatal(err)
	}
	n := f.fs.count()
	mustReconcile(t, f)
	if f.fs.count() != n {
		t.Fatal("a stopped task started a run")
	}

	if err := f.tm.ResumeTask(first.ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if got, _ := f.st.GetTask(first.ID); got.Status != store.StatusInProgress || got.Stopped {
		t.Fatalf("after resume: %s stopped=%v", got.Status, got.Stopped)
	}
	// dragged to Queued, a stopped task resumes
	if err := f.tm.MoveTask(second.ID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.st.GetTask(second.ID); got.Stopped {
		t.Fatal("moving to Queued did not resume it")
	}
	if err := f.tm.ResumeTask(second.ID); !errors.As(err, new(StopError)) {
		t.Fatalf("resume on a task that is not stopped: %v", err)
	}
}

// Stop on an agent: stops the chat run without putting the team on pause; on a free agent it is refused.
func TestStopAgentChat(t *testing.T) {
	f := setup(t)
	if err := f.tm.StopAgent(f.rook.ID); !errors.As(err, new(StopError)) {
		t.Fatalf("free agent: %v", err)
	}
	if _, err := f.tm.UserMessage(f.rook.ID, "how is it going?", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if err := f.tm.StopAgent(f.rook.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.fs.stopped) != 1 || f.fs.stopped[0] != run.ID {
		t.Fatalf("run not stopped: %v", f.fs.stopped)
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunStopped})
	if !f.hasMessage(f.rook.ID, "Stopped by the user.") {
		t.Fatal("the chat row is missing")
	}
	if p, _ := f.st.GetProject(f.p.ID); p.Paused {
		t.Fatal("the team was paused")
	}
}
