package team

import (
	"fmt"

	"hobstack/internal/store"
)

// authFailed: the run failed on authentication (expired or revoked token, CLI logged out).
// Fail closed: the project goes on pause (anti-loop, as with startFailed), the error stays on
// the account (the card in "Needs you"), and the task goes back to the queue: it is not the agent's fault.
// The user restarts it (Start team), after fixing the account in Settings.
func (t *Team) authFailed(ar activeRun, a store.Agent, msg string) error {
	label := "The logged-in Claude CLI"
	if ar.accountID != 0 {
		if err := t.st.SetAccountCheck(ar.accountID, msg); err != nil {
			return err
		}
		if acct, err := t.st.Account(ar.accountID); err == nil {
			label = "Claude account " + acct.Name
		}
	}
	if err := t.st.SetPaused(ar.projectID, true); err != nil {
		return err
	}
	t.mu.Lock()
	t.cardHold[ar.projectID] = t.now()
	t.mu.Unlock()
	if ar.taskID != 0 {
		task, err := t.st.GetTask(ar.taskID)
		if err != nil {
			return err
		}
		if task.Status == store.StatusInProgress && task.AssigneeID == a.ID {
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(&task); err != nil {
				return err
			}
			t.taskEvent(task, "requeued", actorHobStack, fmt.Sprintf("%s failed to sign in; back in the queue until you fix it", label))
			t.emit(ar.projectID, "task", task)
		}
	}
	t.emit(ar.projectID, "project", map[string]int64{"id": ar.projectID})
	return t.note(ar.projectID, a.ID, fmt.Sprintf("%s failed to sign in: %s. The project is paused; fix the account in Settings, then Start team.",
		label, clip(msg)), true)
}
