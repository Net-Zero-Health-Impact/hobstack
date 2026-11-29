package team

import "testing"

func TestWorkingOn(t *testing.T) {
	f := setup(t)
	if f.tm.WorkingOn(5, f.rook.ID) {
		t.Fatal("nobody is working")
	}
	f.tm.mu.Lock()
	f.tm.active[f.rook.ID] = activeRun{runID: "r1", taskID: 5}
	f.tm.active[f.vera.ID] = activeRun{runID: "r2"} // run without a task
	f.tm.mu.Unlock()
	if !f.tm.WorkingOn(5, f.rook.ID) {
		t.Fatal("rook is working on 5")
	}
	if f.tm.WorkingOn(5, f.vera.ID) {
		t.Fatal("vera is not assigned / not working on 5")
	}
	if f.tm.WorkingOn(0, f.rook.ID) {
		t.Fatal("task 0 does not exist")
	}
	if f.tm.WorkingOn(6, f.rook.ID) {
		t.Fatal("another task")
	}
}
