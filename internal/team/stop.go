package team

import (
	"fmt"

	"hobstack/internal/store"
)

// StopError: Stop / Resume refused, with the reason for the user.
type StopError string

func (e StopError) Error() string { return string(e) }

// StopAgent stops the agent's active run (chat, notifications or task), without stopping the team.
// On a task, the task stays in Queued, stopped, until the user resumes it (ResumeTask).
// The process stops asynchronously; finish comes after.
func (t *Team) StopAgent(agentID int64) error {
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		return err
	}
	if !t.stopRun(func(id int64, _ activeRun) bool { return id == agentID }) {
		return StopError(a.Name + " is not working right now.")
	}
	return nil
}

// StopTask stops the work on a task: the active run on it (anyone's) stops and the task waits
// in Queued until Resume. A queued task that has not started yet is just stopped.
func (t *Team) StopTask(taskID int64) error {
	if t.stopRun(func(_ int64, ar activeRun) bool { return ar.taskID == taskID }) {
		return nil
	}
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status != store.StatusQueued {
		return StopError(task.Ref() + " is not being worked on right now.")
	}
	if task.Stopped {
		return nil
	}
	task.Stopped = true
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.taskEvent(task, "stopped", actorUser, "You stopped it; it waits in Queued until you resume it")
	t.emit(task.ProjectID, "task", task)
	return nil
}

// StopCard stops brainstorming on the card: its run stops (finishCard leaves it Stopped),
// and a waiting card goes straight to Stopped. It does not resume on its own, only with Retry.
func (t *Team) StopCard(cardID int64) error {
	// non-brainstorming runs have cardID 0: an invalid id would stop someone else's work
	if cardID <= 0 {
		return CardStateError("This card is not waiting or running.")
	}
	if t.stopRun(func(_ int64, ar activeRun) bool { return ar.cardID == cardID }) {
		return nil
	}
	return t.cardAction(cardID, false, func(card store.BrainstormCard) error {
		if card.Status != store.CardWaiting {
			return CardStateError("This card is not waiting or running.")
		}
		return t.st.SetCardState(card.ID, store.CardStopped, "", "")
	})
}

// stopRun stops the first active run chosen by match and marks it as stopped by the user.
func (t *Team) stopRun(match func(agentID int64, ar activeRun) bool) bool {
	t.mu.Lock()
	runID := ""
	for id, ar := range t.active {
		if match(id, ar) {
			ar.userStop = true
			t.active[id] = ar
			runID = ar.runID
			break
		}
	}
	t.mu.Unlock()
	if runID == "" {
		return false
	}
	// the run may have ended in the meantime: finish already removed it, not an error for the user
	_ = t.runs.Stop(runID)
	return true
}

// ResumeTask: a task stopped by the user goes back to work (the first free agent takes it from the queue).
func (t *Team) ResumeTask(taskID int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status != store.StatusQueued || !task.Stopped {
		return StopError(task.Ref() + " is not stopped.")
	}
	return t.resumeLocked(task, "")
}

// resumeLocked is the body of ResumeTask (and of moving to Queued); called with t.work locked.
// note: the user's optional note, becomes the task's feedback.
func (t *Team) resumeLocked(task store.Task, note string) error {
	task.Stopped = false
	if note != "" {
		task.Feedback = note
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	if note != "" {
		t.taskEvent(task, "resumed", actorUser, "You resumed it: "+note)
	} else {
		t.taskEvent(task, "resumed", actorUser, "You resumed it")
	}
	t.emit(task.ProjectID, "task", task)
	t.Kick(task.ProjectID)
	return nil
}

// stoppedText: the note for the agent when the user stopped its run (informational only, no new run).
func stoppedText(task *store.Task) string {
	if task == nil {
		return "Stopped by the user."
	}
	return fmt.Sprintf("The user stopped your work on %s; it waits until the user resumes it.", task.Ref())
}
