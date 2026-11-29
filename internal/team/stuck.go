package team

// The stuck-task detector: a task that has not changed for
// stuckAfter and that nobody is moving gets an automatic nudge (once);
// if it still sits, it shows up in "Needs you" (StuckTasks) with Nudge again.

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"hobstack/internal/store"
)

// stuckAfter: how long a task stays unchanged until we consider it stuck; we wait
// the same amount after the nudge until we show it to the user.
const stuckAfter = 5 * time.Minute

// The kinds of blockage.
const (
	stuckDecision = "decision" // in review (or blocked, in autonomous mode), the decider (an agent) is idle
	stuckOrphan   = "orphan"   // in progress, with no run and nothing to wait for
)

var ErrNotStuck = errors.New("the task is not stuck: nothing to nudge")

// StuckTask is a row in "Needs you": a task already nudged and still stuck.
type StuckTask struct {
	TaskID    int64     `json:"taskId"`
	Ref       string    `json:"ref"`
	Title     string    `json:"title"`
	Kind      string    `json:"kind"` // "decision" or "orphan"
	AgentID   int64     `json:"agentId"`
	AgentName string    `json:"agentName"`
	Since     time.Time `json:"since"` // updated_at: since it last moved
}

// Now returns the team's current time (time.Now; can be different in tests).
func (t *Team) Now() time.Time { return t.now() }

// stuckKind says whether the task is stuck (no time threshold): "decision" with the agent
// who has to decide, or "orphan" with the assignee. In autonomous mode (autonomous)
// the decider can be the root. Called with t.work held.
func (t *Team) stuckKind(task store.Task, agents []store.Agent, tasks []store.Task, open []store.Question, autonomous bool) (string, store.Agent, bool) {
	switch task.Status {
	case store.StatusReview, store.StatusBlocked:
		// a blocked task is a decision only in autonomous mode (the root takes it);
		// without autonomy, or blocked again after a failed run (Escalated), the user decides
		if task.Status == store.StatusBlocked && (!autonomous || task.Escalated) {
			return "", store.Agent{}, false
		}
		id := decisionOwnerIn(task, agents, autonomous)
		if id == 0 {
			return "", store.Agent{}, false // the user decides: they have buttons on the board
		}
		a, ok := store.FindAgent(agents, id)
		if !ok || t.isActive(a.ID) {
			return "", store.Agent{}, false
		}
		// an open question = the agent is waiting for the user (it is already in "Needs you")
		for _, q := range open {
			if q.AgentID == a.ID {
				return "", store.Agent{}, false
			}
		}
		// the messages in the queue will wake it anyway
		if waiting, err := t.st.HasUndelivered(a.ID); err != nil || waiting {
			return "", store.Agent{}, false
		}
		return stuckDecision, a, true
	case store.StatusInProgress:
		a, ok := store.FindAgent(agents, task.AssigneeID)
		// a sub-lead with unfinished sub-tasks legitimately waits
		if !ok || t.isActive(a.ID) || hasUnfinishedSubtasks(task.ID, tasks) {
			return "", store.Agent{}, false
		}
		for _, q := range open {
			if q.TaskID != nil && *q.TaskID == task.ID {
				return "", store.Agent{}, false // waiting for the user's answer
			}
		}
		// an open access request on the task = waiting for the user's approval (it is already in "Needs you")
		if waiting, err := t.st.HasOpenAccessRequest(a.ID, task.ID); err != nil || waiting {
			return "", store.Agent{}, false
		}
		return stuckOrphan, a, true
	}
	return "", store.Agent{}, false
}

// stuckInputs loads what stuckKind needs. Called with t.work held.
func (t *Team) stuckInputs(projectID int64) ([]store.Agent, []store.Task, []store.Question, error) {
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	open, err := t.st.ListOpenQuestions(projectID)
	if err != nil {
		return nil, nil, nil, err
	}
	return agents, tasks, open, nil
}

// CheckStuck checks all projects that are not paused and nudges once
// the tasks stuck for at least stuckAfter. Runs every minute from Run.
func (t *Team) CheckStuck(now time.Time) error {
	t.work.Lock()
	touched, err := t.checkStuckLocked(now)
	t.work.Unlock()
	// Kick after releasing t.work: reconciliation starts the runs
	for _, id := range touched {
		t.Kick(id)
	}
	return err
}

// checkStuckLocked does CheckStuck's work and returns the projects touched.
// An error on one project does not skip the others: it is logged and collected.
func (t *Team) checkStuckLocked(now time.Time) ([]int64, error) {
	projects, err := t.st.ListProjects()
	if err != nil {
		return nil, err
	}
	var touched []int64
	var errs []error
	for _, p := range projects {
		if p.Paused {
			continue // pause is the user's choice
		}
		nudged, err := t.checkProjectStuck(p.ID, p.Autonomy, now)
		if err != nil {
			log.Printf("project %d: stuck check: %v", p.ID, err)
			errs = append(errs, err)
		}
		if nudged {
			touched = append(touched, p.ID)
		}
	}
	return touched, errors.Join(errs...)
}

// checkProjectStuck nudges a project's stuck tasks; says whether it nudged anything.
func (t *Team) checkProjectStuck(projectID int64, autonomous bool, now time.Time) (bool, error) {
	agents, tasks, open, err := t.stuckInputs(projectID)
	if err != nil {
		return false, err
	}
	// decisions are grouped by agent: a single note for all its tasks
	var order []store.Agent
	decisions := map[int64][]store.Task{}
	nudged := false
	for _, task := range tasks {
		if task.NudgedAt != nil {
			// already nudged: in the minute (one tick) in which it crosses the
			// visibility threshold we send an event, so the open page
			// reloads and shows it in "Needs you"
			since := now.Sub(*task.NudgedAt)
			if since >= stuckAfter && since < stuckAfter+time.Minute {
				if _, _, ok := t.stuckKind(task, agents, tasks, open, autonomous); ok {
					t.emit(projectID, "task", task)
				}
			}
			continue
		}
		if now.Sub(task.UpdatedAt) < stuckAfter {
			continue
		}
		kind, a, ok := t.stuckKind(task, agents, tasks, open, autonomous)
		if !ok {
			continue
		}
		if kind == stuckOrphan {
			if err := t.nudgeLocked(projectID, kind, a, []store.Task{task}, agents, now, autonomous); err != nil {
				return nudged, err
			}
			nudged = true
			continue
		}
		if _, seen := decisions[a.ID]; !seen {
			order = append(order, a)
		}
		decisions[a.ID] = append(decisions[a.ID], task)
	}
	for _, a := range order {
		if err := t.nudgeLocked(projectID, stuckDecision, a, decisions[a.ID], agents, now, autonomous); err != nil {
			return nudged, err
		}
		nudged = true
	}
	return nudged, nil
}

// nudgeLocked nudges the agent for the given tasks (all of the same kind) and
// records nudged_at = now. Used by CheckStuck and Nudge. Called with
// t.work held; the caller does Kick after releasing it.
func (t *Team) nudgeLocked(projectID int64, kind string, a store.Agent, tasks []store.Task, agents []store.Agent, now time.Time, autonomous bool) error {
	switch kind {
	case stuckDecision:
		nudge := nudgeText(a, tasks, agents, autonomous)
		if err := t.note(projectID, a.ID, nudge, false); err != nil {
			return err
		}
		refs, verb := refsOf(tasks)
		if err := t.note(projectID, a.ID, fmt.Sprintf("HobStack nudged %s: %s %s waiting for a decision.", a.Name, refs, verb), true); err != nil {
			return err
		}
		for _, task := range tasks {
			if err := t.st.SetTaskNudged(task.ID, now); err != nil {
				return err
			}
			task.NudgedAt = &now
			// the same note on each nudged task (one message per task, not per recipient)
			t.taskMsg(task, "nudged", actorHobStack, a.Name, "HobStack nudged "+a.Name, nudge)
			t.emit(projectID, "task", task)
		}
	case stuckOrphan:
		for _, task := range tasks {
			// first SaveTask (clears nudged_at), then SetTaskNudged: otherwise
			// the detector would see it as not nudged and nudge it again
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(&task); err != nil {
				return err
			}
			if err := t.st.SetTaskNudged(task.ID, now); err != nil {
				return err
			}
			task.NudgedAt = &now
			t.taskEvent(task, "requeued", actorHobStack, "HobStack requeued it")
			t.emit(projectID, "task", task)
			text := fmt.Sprintf("HobStack requeued %s: it was in progress with nothing running.", task.Ref())
			if err := t.note(projectID, a.ID, text, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// refsOf returns "T-2, T-3" and the matching verb ("is"/"are").
func refsOf(tasks []store.Task) (string, string) {
	refs := make([]string, len(tasks))
	for i, task := range tasks {
		refs[i] = task.Ref()
	}
	if len(refs) == 1 {
		return refs[0], "is"
	}
	return strings.Join(refs, ", "), "are"
}

// nudgeText is the note that wakes the agent. Tasks where it is reviewer ask for
// review_approve/review_reject; the others accept_task/send_back. In autonomous
// mode it no longer points to ask_user (the user does not answer).
func nudgeText(a store.Agent, tasks []store.Task, agents []store.Agent, autonomous bool) string {
	var review, decide []store.Task
	for _, task := range tasks {
		if r, ok := reviewerOf(task, agents); ok && task.ReviewStage == store.StageReviewer && r.ID == a.ID {
			review = append(review, task)
		} else {
			decide = append(decide, task)
		}
	}
	var parts []string
	if len(review) > 0 {
		refs, verb := refsOf(review)
		parts = append(parts, fmt.Sprintf("%s %s waiting for your review: call review_approve or review_reject.", refs, verb))
	}
	if len(decide) > 0 {
		refs, verb := refsOf(decide)
		parts = append(parts, fmt.Sprintf("%s %s waiting for your decision: call accept_task or send_back.", refs, verb))
	}
	if !autonomous {
		parts = append(parts, "If you cannot decide without the user, call ask_user.")
	}
	return strings.Join(parts, " ")
}

// StuckTasks returns the project's visibly stuck tasks: already nudged
// for at least stuckAfter and still stuck. Always non-nil.
func (t *Team) StuckTasks(projectID int64, now time.Time) ([]StuckTask, error) {
	t.work.Lock()
	defer t.work.Unlock()
	out := []StuckTask{}
	p, err := t.st.GetProject(projectID)
	if err != nil {
		return out, err
	}
	if p.Paused {
		return out, nil
	}
	agents, tasks, open, err := t.stuckInputs(projectID)
	if err != nil {
		return out, err
	}
	for _, task := range tasks {
		if task.NudgedAt == nil || now.Sub(*task.NudgedAt) < stuckAfter {
			continue
		}
		kind, a, ok := t.stuckKind(task, agents, tasks, open, p.Autonomy)
		if !ok {
			continue
		}
		out = append(out, StuckTask{
			TaskID: task.ID, Ref: task.Ref(), Title: task.Title, Kind: kind,
			AgentID: a.ID, AgentName: a.Name, Since: task.UpdatedAt,
		})
	}
	return out, nil
}

// Nudge is the manual nudge (Nudge again from "Needs you"): the same nudge
// as the automatic one, even if the task is not yet visibly stuck. ErrNotStuck
// if the task is not stuck by the rules (no time threshold) or the project is paused.
func (t *Team) Nudge(taskID int64, now time.Time) error {
	t.work.Lock()
	projectID, err := t.nudgeOne(taskID, now)
	t.work.Unlock()
	if err != nil {
		return err
	}
	t.Kick(projectID)
	return nil
}

// nudgeOne does Nudge's work and returns the task's project.
func (t *Team) nudgeOne(taskID int64, now time.Time) (int64, error) {
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return 0, err
	}
	p, err := t.st.GetProject(task.ProjectID)
	if err != nil {
		return 0, err
	}
	if p.Paused {
		return 0, ErrNotStuck
	}
	agents, tasks, open, err := t.stuckInputs(p.ID)
	if err != nil {
		return 0, err
	}
	kind, a, ok := t.stuckKind(task, agents, tasks, open, p.Autonomy)
	if !ok {
		return 0, ErrNotStuck
	}
	return p.ID, t.nudgeLocked(p.ID, kind, a, []store.Task{task}, agents, now, p.Autonomy)
}
