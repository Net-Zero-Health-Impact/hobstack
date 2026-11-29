package team

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// stageIndex returns the position of stage id in the list (-1 if it does not exist).
func stageIndex(stages []store.Stage, id *int64) int {
	if id == nil {
		return -1
	}
	for i, s := range stages {
		if s.ID == *id {
			return i
		}
	}
	return -1
}

// nextStage returns the stage after the current one; false if it was the last.
func nextStage(stages []store.Stage, cur *int64) (store.Stage, bool) {
	i := stageIndex(stages, cur)
	if i < 0 || i+1 >= len(stages) {
		return store.Stage{}, false
	}
	return stages[i+1], true
}

// backStage: where a rejection from stage cur goes back to: the nearest
// work stage before it, otherwise the first stage.
func backStage(stages []store.Stage, cur *int64) store.Stage {
	for i := stageIndex(stages, cur) - 1; i >= 0; i-- {
		if stages[i].Kind == store.KindWork {
			return stages[i]
		}
	}
	return stages[0]
}

// stageByName finds a stage by name (case-insensitive).
func stageByName(stages []store.Stage, name string) (store.Stage, bool) {
	for _, s := range stages {
		if strings.EqualFold(s.Name, strings.TrimSpace(name)) {
			return s, true
		}
	}
	return store.Stage{}, false
}

// stageNames: the stage names, in order, for error messages.
func stageNames(stages []store.Stage) string {
	names := make([]string, 0, len(stages))
	for _, s := range stages {
		names = append(names, s.Name)
	}
	return strings.Join(names, ", ")
}

// placeholder picks the "placeholder" assignee when the task enters a stage:
// the first agent of the stage, otherwise a fallback. The scheduler replaces it with
// the first free agent before the run starts.
func placeholder(st store.Stage, fallback int64) int64 {
	if len(st.AgentIDs) > 0 {
		return st.AgentIDs[0]
	}
	return fallback
}

// stageLine is the line in the turn of the agent working in a stage.
func stageLine(stages []store.Stage, task store.Task) string {
	i := stageIndex(stages, task.StageID)
	if i < 0 {
		return ""
	}
	st := stages[i]
	next := "the lead, who decides"
	if n, ok := nextStage(stages, task.StageID); ok {
		next = n.Name
	}
	if st.Kind == store.KindCheck {
		return fmt.Sprintf("Stage: %s (check). Check the work (read the files, not just the summary) and call "+
			"mcp__team__review_approve if it is good (it goes to %s) or mcp__team__review_reject with concrete feedback.", st.Name, next)
	}
	return fmt.Sprintf("Stage: %s (work). When you finish, call mcp__team__report_done with the summary; the task goes to %s.", st.Name, next)
}

// AssignError: the chosen agent cannot take the task (the message reaches the UI, 400).
type AssignError string

func (e AssignError) Error() string { return string(e) }

// ErrTaskBusy: the task is being worked on; we do not move it from under the working agent.
var ErrTaskBusy = errors.New("the task is in progress: wait for it to finish or stop the team")

// checkAssignee checks an agent chosen by the user for a task: from the
// project, linked, and (with stages) from the given stage.
func checkAssignee(agents []store.Agent, agentID int64, stage *store.Stage) (store.Agent, error) {
	a, ok := store.FindAgent(agents, agentID)
	if !ok {
		return a, AssignError("the chosen agent is not in this project")
	}
	if a.Detached {
		return a, AssignError(a.Name + " is detached: link it on the canvas so it can work")
	}
	if stage != nil && !slices.Contains(stage.AgentIDs, a.ID) {
		return a, AssignError(fmt.Sprintf("%s is not in stage %s", a.Name, stage.Name))
	}
	return a, nil
}

// UserCreateTask: task created by the user from the board; the user also decides
// at the end (ByUser). stageID != 0 puts it in that stage (agentID optional, from the stage);
// otherwise it takes the standard path, to agentID (required), even if the project has stages.
func (t *Team) UserCreateTask(projectID int64, title, description string, agentID, stageID int64) (store.Task, error) {
	t.work.Lock()
	defer t.work.Unlock()
	return t.userCreateTask(projectID, title, description, agentID, taskOrigin{stageID: stageID})
}

// taskOrigin: where a task created on the user's path comes from.
// Empty = from the board; recurring = a recurring task; request = a work request
// from a linked project (from = the source project, by = the agent that asked).
type taskOrigin struct {
	recurring *store.RecurringTask
	request   *store.ProjectRequest
	from, by  string
	files     []StagedFile // the user's files (from staging), put in place before Kick
	stageID   int64        // the stage the task enters; 0 = standard path (or first stage with no assignee)
}

// userCreateTask is the body of UserCreateTask; it is called with t.work held.
func (t *Team) userCreateTask(projectID int64, title, description string, agentID int64, origin taskOrigin) (store.Task, error) {
	stages, err := t.st.ListStages(projectID)
	if err != nil {
		return store.Task{}, err
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return store.Task{}, err
	}
	if len(agents) == 0 {
		return store.Task{}, AssignError("the project has no agents")
	}
	task := store.Task{ProjectID: projectID, Title: title, Description: description, ByUser: true}
	created, actor := "Created by you", actorUser
	if origin.recurring != nil {
		task.RecurringID, task.AutoAccept = &origin.recurring.ID, origin.recurring.AutoAccept
		created = fmt.Sprintf("Created by recurring task %q", origin.recurring.Title)
	}
	if origin.request != nil {
		task.RequestID = &origin.request.ID
		created = fmt.Sprintf("Requested by %s (%s)", origin.from, origin.by)
		actor = origin.from
	}
	var assigned string // text of the "assigned" event in the history
	var to string       // recipient of the brief ("" = the stage queue)
	// stage: chosen explicitly, or the first stage when no agent is chosen (recurring tasks
	// with no assignee, possible only with stages); otherwise the standard path, to the chosen agent
	var stage *store.Stage
	switch {
	case origin.stageID != 0:
		i := stageIndex(stages, &origin.stageID)
		if i < 0 {
			return store.Task{}, AssignError("that column no longer exists")
		}
		stage = &stages[i]
	case agentID == 0 && len(stages) > 0:
		stage = &stages[0]
	}
	if stage != nil {
		task.StageID = &stage.ID
		task.AssigneeID = placeholder(*stage, agents[0].ID)
		assigned = "Queued for stage " + stage.Name
		if agentID != 0 {
			a, err := checkAssignee(agents, agentID, stage)
			if err != nil {
				return store.Task{}, err
			}
			task.AssigneeID = agentID
			assigned = "Assigned to " + a.Name
			to = a.Name
		}
	} else {
		if agentID == 0 {
			return store.Task{}, AssignError("choose the agent who does the task")
		}
		a, err := checkAssignee(agents, agentID, nil)
		if err != nil {
			return store.Task{}, err
		}
		task.AssigneeID = agentID
		assigned = "Assigned to " + a.Name
		to = a.Name
	}
	if err := checkUserFilesCap(task, 0, len(origin.files)); err != nil {
		return store.Task{}, err
	}
	if err := t.st.CreateTask(&task); err != nil {
		return store.Task{}, err
	}
	// the user's files go in before any event: if they cannot be placed,
	// the just-created task is deleted and nothing is left half done
	var userFiles []store.TaskFile
	if len(origin.files) > 0 {
		var err error
		if userFiles, err = t.placeUserFiles(task, origin.files); err != nil {
			if derr := t.st.DeleteNewTask(task.ID); derr != nil {
				log.Printf("task %d: cannot remove after failed files: %v", task.ID, derr)
			}
			return store.Task{}, err
		}
	}
	t.taskMsg(task, "created", actor, to, created, briefBody(task.Title, task.Description))
	if len(userFiles) > 0 {
		t.userFilesEvent(task, to, t.fileLines(task, userFiles))
	}
	t.taskEvent(task, "assigned", actor, assigned)
	if a, ok := store.FindAgent(agents, task.AssigneeID); ok && task.StageID == nil {
		text := fmt.Sprintf("%s assigned by the user: %s", task.Ref(), title)
		if origin.request != nil {
			text = fmt.Sprintf("%s requested by %s (%s): %s. When it is done, call report_done on it.", task.Ref(), origin.from, origin.by, title)
		}
		t.note(projectID, a.ID, text, true)
	}
	t.emit(projectID, "task", task)
	t.Kick(projectID)
	return task, nil
}

// AssignTask: the user moves a task (waiting or blocked) to another agent.
// A blocked task is also unblocked. A task being worked on is not moved (ErrTaskBusy).
func (t *Team) AssignTask(taskID, agentID int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status == store.StatusInProgress {
		return ErrTaskBusy
	}
	if task.Status != store.StatusQueued && task.Status != store.StatusBlocked {
		return AssignError(fmt.Sprintf("%s is %s; only queued or blocked tasks can be moved", task.Ref(), task.Status))
	}
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return err
	}
	var stage *store.Stage
	if task.StageID != nil {
		stages, err := t.st.ListStages(task.ProjectID)
		if err != nil {
			return err
		}
		if i := stageIndex(stages, task.StageID); i >= 0 {
			stage = &stages[i]
		}
	}
	a, err := checkAssignee(agents, agentID, stage)
	if err != nil {
		return err
	}
	task.AssigneeID = a.ID
	if task.Status == store.StatusBlocked {
		// unblocked by the user: fresh attempts, as with Unblock
		task.Status, task.SendBacks, task.Escalated = store.StatusQueued, 0, false
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.taskEvent(task, "assigned", actorUser, "Assigned to "+a.Name)
	if boss, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok {
		t.note(task.ProjectID, boss.ID, fmt.Sprintf("The user moved %s to %s.", task.Ref(), a.Name), true)
	}
	t.note(task.ProjectID, a.ID, fmt.Sprintf("%s assigned by the user: %s", task.Ref(), task.Title), true)
	t.emit(task.ProjectID, "task", task)
	t.Kick(task.ProjectID)
	return nil
}

var ErrNotUserDecision = errors.New("the task is not waiting for your decision")

// advance moves a task (with Result set) to the next stage, or to the lead after
// the last stage. ev (the report or approval) goes into the history after saving,
// followed by the move to the stage. Called with t.work held. Returns the text for the caller.
// In autonomous mode, after the last stage the root decides; if there is none (the assignee
// is the root), the task goes straight to Done.
func (t *Team) advance(task *store.Task, stages []store.Stage, agents []store.Agent, byName string, ev taskNote, autonomous bool) (string, error) {
	task.Feedback, task.ReviewStage = "", store.StageNone
	if next, ok := nextStage(stages, task.StageID); ok {
		task.StageID = &next.ID
		task.Status = store.StatusQueued
		task.AssigneeID = placeholder(next, task.AssigneeID)
		if err := t.st.SaveTask(task); err != nil {
			return "", err
		}
		ev.to = "" // in the next stage's queue: no specific recipient
		t.record(*task, ev)
		t.taskEvent(*task, "stage", byName, "Moved to stage "+next.Name)
		t.emit(task.ProjectID, "task", *task)
		t.Kick(task.ProjectID)
		return fmt.Sprintf("%s moved to stage %s.", task.Ref(), next.Name), nil
	}
	boss, ok := decider(*task, agents, autonomous)
	ev.to = whoName(boss, ok) // after the last stage: the decider, otherwise the user
	if !ok && autoDone(*task, autonomous) {
		markDone(task)
		if err := t.st.SaveTask(task); err != nil {
			return "", err
		}
		t.record(*task, ev)
		t.autoAccepted(*task, acceptText(*task))
		if task.AutoAccept {
			return fmt.Sprintf("%s went through all stages and was accepted automatically (recurring task).", task.Ref()), nil
		}
		return fmt.Sprintf("%s went through all stages and was accepted automatically (full autonomy).", task.Ref()), nil
	}
	task.StageID = nil
	task.Status, task.ReviewStage = store.StatusReview, store.StageLead
	if err := t.st.SaveTask(task); err != nil {
		return "", err
	}
	t.record(*task, ev)
	t.emit(task.ProjectID, "task", *task)
	if ok {
		text := fmt.Sprintf("%s went through all stages (last: %s). Decide with accept_task or send_back: %s", task.Ref(), byName, task.Result)
		// questions asked in stages: at report time nobody decided, now the lead decides
		t.note(task.ProjectID, boss.ID, t.withOpenDecisions(text, task.ID), false)
	}
	t.Kick(task.ProjectID)
	return fmt.Sprintf("%s went through all stages and is waiting for the lead's decision.", task.Ref()), nil
}

// sendToStage puts a task back, Queued, in stage st, with feedback (counts the
// send-back; at MaxSendBacks it gets blocked in the current stage). ev is the rejection
// for the history; if the task changes stage, "Moved to stage" follows. Called with t.work held.
func (t *Team) sendToStage(task *store.Task, st store.Stage, feedback string, agents []store.Agent, by int64, ev taskNote, autonomous bool) (bool, error) {
	moved := task.StageID == nil || *task.StageID != st.ID
	// feedback recipient: the assignee if the task stays with them (blocked),
	// otherwise nobody in particular (back in the stage queue, the first free agent takes it)
	ev.to = agentName(agents, task.AssigneeID)
	if task.SendBacks+1 < MaxSendBacks {
		ev.to = ""
		task.StageID = &st.ID
		task.AssigneeID = placeholder(st, task.AssigneeID)
	} else if task.StageID == nil {
		// it gets blocked after the final decision: we keep it in the target stage, so it stays
		// on the board (with Accept / Unblock) and resumes its path through the stages
		task.StageID = &st.ID
	}
	blocked, err := t.rejectTask(task, feedback, agents, by, ev, autonomous)
	if err == nil && !blocked && moved {
		t.taskEvent(*task, "stage", ev.actor, "Moved to stage "+st.Name)
	}
	return blocked, err
}

// UserDecide: the user decides a task of their own (created from the board) that reached the end.
// answers are the answers to the task's questions with options (may be missing);
// without answers the behavior is the one from before the questions.
func (t *Team) UserDecide(taskID int64, accept bool, feedback string, answers []store.DecisionAnswer) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return err
	}
	// today's rule (without autonomy): the user can decide from the board also
	// the tasks that in autonomous mode the root decides
	if task.Status != store.StatusReview || task.ReviewStage != store.StageLead || decisionOwner(task, agents) != 0 {
		return ErrNotUserDecision
	}
	return t.decideWithAnswers(task, agents, accept, feedback, answers)
}

// decideAsUser applies the user's decision (accept / send back) on a task in Review.
// owner is the agent who would have decided in their place (0 = the decision was the user's):
// the history says "instead of <name>" and the decider gets a note in the queue.
// If owner is the reviewer, the lead who would have decided after them also learns in the queue.
// target (optional) is the stage a sent-back task returns to; nil = its own stage
// (or the first). Called with t.work held.
func (t *Team) decideAsUser(task store.Task, agents []store.Agent, accept bool, feedback string, owner int64, target *store.Stage) error {
	instead := ""
	var lead store.Agent // the decider after the reviewer, when the user skips the reviewer
	hasLead := false
	if owner != 0 {
		instead = " (instead of " + agentName(agents, owner) + ")"
		if task.ReviewStage == store.StageReviewer {
			if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok && d.ID != owner {
				lead, hasLead = d, true
			}
		}
	}
	if accept {
		task.Status, task.ReviewStage, task.StageID = store.StatusDone, store.StageNone, nil
		if err := t.st.SaveTask(&task); err != nil {
			return err
		}
		t.taskMsg(task, "user_accepted", actorUser, agentName(agents, task.AssigneeID), "You accepted"+instead, "Accepted")
		if owner != 0 {
			t.note(task.ProjectID, owner, "The user decided "+task.Ref()+" for you: accepted.", false)
		}
		if hasLead {
			t.note(task.ProjectID, lead.ID, "The user accepted "+task.Ref()+instead+".", false)
		}
		t.emit(task.ProjectID, "task", task)
		// the task is already Done: afterDone wakes the parent of an accepted sub-task and delivers
		// the report of a request from a linked project, as on the other accept paths
		if err := t.afterDone(task); err != nil {
			log.Printf("after accept %s: %v", task.Ref(), err)
		}
		t.Kick(task.ProjectID)
		return nil
	}
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return errors.New("write what needs to change")
	}
	stages, err := t.st.ListStages(task.ProjectID)
	if err != nil {
		return err
	}
	// recipient: the assignee (with stages sendToStage changes it)
	sent := taskNote{kind: "sent_back", actor: actorUser, text: "You sent it back" + instead + ": " + feedback,
		to: agentName(agents, task.AssigneeID), body: feedback}
	// the user's decision never triggers automatic acceptance: today's rules
	if len(stages) == 0 || (target == nil && !task.ViaStages) {
		// without stages (or a task on the standard path): back to the same agent, with feedback
		if _, err := t.rejectTask(&task, feedback, agents, 0, sent, false); err != nil {
			return err
		}
	} else {
		if target == nil {
			target = &stages[0]
			if i := stageIndex(stages, task.StageID); i >= 0 {
				target = &stages[i]
			}
		}
		if _, err := t.sendToStage(&task, *target, feedback, agents, 0, sent, false); err != nil {
			return err
		}
	}
	if owner != 0 {
		t.note(task.ProjectID, owner, "The user decided "+task.Ref()+" for you: sent back: "+feedback, false)
	}
	if hasLead {
		t.note(task.ProjectID, lead.ID, "The user sent "+task.Ref()+" back"+instead+": "+feedback, false)
	}
	t.Kick(task.ProjectID)
	return nil
}

// stageCheckTarget validates a review_approve/review_reject on a task in a
// verification stage: the caller is working on it right now. Called with t.work held.
func (t *Team) stageCheckTarget(c mcp.Caller, task store.Task) ([]store.Stage, []store.Agent, error) {
	stages, err := t.st.ListStages(c.ProjectID)
	if err != nil {
		return nil, nil, err
	}
	i := stageIndex(stages, task.StageID)
	if i < 0 || stages[i].Kind != store.KindCheck {
		return nil, nil, fmt.Errorf("%s is not in a check stage", task.Ref())
	}
	if task.AssigneeID != c.AgentID || task.Status != store.StatusInProgress {
		return nil, nil, fmt.Errorf("%s is not with you for checking right now", task.Ref())
	}
	agents, err := t.st.ListAgents(c.ProjectID)
	return stages, agents, err
}

// stagesOverview describes the stages for a lead's turn: the order, the type and
// the agents of each, plus the rule for creating tasks.
func stagesOverview(stages []store.Stage, agents []store.Agent) string {
	if len(stages) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Board stages (optional: a task goes through them only if you create it with stage):")
	for _, st := range stages {
		kind := "work"
		if st.Kind == store.KindCheck {
			kind = "check"
		}
		var names []string
		for _, id := range st.AgentIDs {
			if a, ok := store.FindAgent(agents, id); ok {
				names = append(names, a.Name)
			}
		}
		who := strings.Join(names, ", ")
		if who == "" {
			who = "no agents"
		}
		fmt.Fprintf(&b, "\n- %s (%s): %s", st.Name, kind, who)
	}
	b.WriteString("\nWithout stage, create_task gives the task to a worker on your direct team, as usual. " +
		"With stage (e.g. stage: \"" + stages[0].Name + "\") it enters that stage, the first free agent there takes it (assignee optional) " +
		"and it moves through the next stages; after the last stage you decide.")
	return b.String()
}

// UserDecides: the task waits for the user's decision (it is at "To lead" and has no
// agent to decide it: created from the board, or the creator is gone).
// In autonomous mode, tasks that the root decides do not come in here
// (the user can still decide them from the board, see UserDecide).
// autonomous is the project switch (the caller already has it); with false
// it answers exactly like the check in UserDecide (what they can decide from the board).
func (t *Team) UserDecides(task store.Task, agents []store.Agent, autonomous bool) bool {
	if task.Status != store.StatusReview || task.ReviewStage != store.StageLead {
		return false
	}
	return decisionOwnerIn(task, agents, autonomous) == 0
}
