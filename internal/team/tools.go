package team

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// MaxSendBacks: after this many send-backs, the task is blocked and the user decides.
const MaxSendBacks = 3

var _ mcp.Backend = (*Team)(nil) // the compiler checks that Team implements the interface

// recordRequest: a task created from a chat run gets the "requested" step
// with the message of the user who started the run. Called with t.work held.
func (t *Team) recordRequest(c mcp.Caller, task store.Task, leadName string) {
	if c.TaskID != 0 {
		return // task run: the task comes from delegation, not from chat
	}
	if m, ok := t.requestOf(c.AgentID, c.RunID); ok {
		t.taskMsgAt(task, m.CreatedAt, "requested", actorUser, leadName, "Asked in chat", m.Text)
	}
}

func (t *Team) CreateTask(c mcp.Caller, title, description, assignee, continues, stage string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	// the flags in Caller may be stale (the graph was edited during the run), so we check the DB
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	stages, err := t.st.ListStages(c.ProjectID)
	if err != nil {
		return "", err
	}
	// stages are optional: only an explicitly requested stage puts the task in a stage
	if name := strings.TrimSpace(stage); name != "" {
		st, ok := stageByName(stages, name)
		if !ok {
			if len(stages) == 0 {
				return "", fmt.Errorf("this project has no stages; leave stage empty")
			}
			return "", fmt.Errorf("%q is not a stage of this board. Stages: %s", name, stageNames(stages))
		}
		return t.createStageTask(c, agents, st, title, description, assignee, continues)
	}
	children := store.Children(c.AgentID, agents)
	if len(children) == 0 {
		return "", errors.New("only a lead (an agent with a direct team) can create tasks")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("title is required")
	}
	w, err := t.st.FindAgentByName(c.ProjectID, strings.TrimSpace(assignee))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if err != nil || !isChild(children, w.ID) {
		names := make([]string, 0, len(children))
		for _, ch := range children {
			names = append(names, ch.Name)
		}
		return "", fmt.Errorf("%q is not on your direct team. Your direct team: %s", assignee, strings.Join(names, ", "))
	}
	lead, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", errors.New("your agent no longer exists")
	}

	threadID, err := t.threadFor(c.ProjectID, continues)
	if err != nil {
		return "", err
	}
	parentID, ambiguous, err := t.parentTaskFor(c)
	if err != nil {
		return "", err
	}
	task := store.Task{ProjectID: c.ProjectID, Title: title, Description: strings.TrimSpace(description),
		AssigneeID: w.ID, CreatorID: &lead.ID, ParentTaskID: parentID, ThreadID: threadID}
	if err := t.st.CreateTask(&task); err != nil {
		return "", err
	}
	t.recordRequest(c, task, lead.Name)
	t.taskMsg(task, "created", lead.Name, w.Name, "Created by "+lead.Name, briefBody(task.Title, task.Description))
	t.taskEvent(task, "assigned", lead.Name, "Assigned to "+w.Name)
	t.note(c.ProjectID, lead.ID, fmt.Sprintf("Created %s for %s: %s", task.Ref(), w.Name, title), true)
	t.note(c.ProjectID, w.ID, fmt.Sprintf("%s assigned by %s: %s", task.Ref(), lead.Name, title), true)
	t.emit(c.ProjectID, "task", task)
	t.Kick(c.ProjectID)
	reply := fmt.Sprintf("Created %s for %s. They will receive it automatically.", task.Ref(), w.Name)
	if ambiguous {
		reply += " Created without a parent task: you have several tasks in progress."
	}
	return reply, nil
}

// createStageTask: the task enters stage first (chosen by the lead with stage);
// assignee is optional and must be from that stage. Any lead
// or root can create it (the stages decide who works). Called with t.work held.
func (t *Team) createStageTask(c mcp.Caller, agents []store.Agent, first store.Stage, title, description, assignee, continues string) (string, error) {
	lead, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", errors.New("your agent no longer exists")
	}
	roles := store.RolesOf(lead, agents)
	if !roles.IsLead && !roles.IsRoot {
		return "", errors.New("only a lead or an agent that reports to the user can create tasks")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return "", errors.New("title is required")
	}
	who := placeholder(first, lead.ID)
	assigned := "Queued for stage " + first.Name // no assignee: the first free agent in the stage takes it
	to := ""                                     // in the stage queue: no specific recipient
	if name := strings.TrimSpace(assignee); name != "" {
		w, err := t.st.FindAgentByName(c.ProjectID, name)
		if err != nil || !slices.Contains(first.AgentIDs, w.ID) {
			return "", fmt.Errorf("%q is not in stage %s; leave assignee empty so the first free agent takes it", name, first.Name)
		}
		who = w.ID
		assigned = "Assigned to " + w.Name
		to = w.Name
	}
	threadID, err := t.threadFor(c.ProjectID, continues)
	if err != nil {
		return "", err
	}
	// a stage with no agents only holds the task until the user assigns it (e.g. tasks imported
	// from a tracker): it is standalone, so the lead's own task does not wait for it
	var parentID *int64
	empty := len(first.AgentIDs) == 0
	if !empty {
		if parentID, _, err = t.parentTaskFor(c); err != nil {
			return "", err
		}
	}
	task := store.Task{ProjectID: c.ProjectID, Title: title, Description: strings.TrimSpace(description),
		AssigneeID: who, CreatorID: &lead.ID, ParentTaskID: parentID, StageID: &first.ID, ThreadID: threadID}
	if err := t.st.CreateTask(&task); err != nil {
		return "", err
	}
	t.recordRequest(c, task, lead.Name)
	t.taskMsg(task, "created", lead.Name, to, "Created by "+lead.Name, briefBody(task.Title, task.Description))
	t.taskEvent(task, "assigned", lead.Name, assigned)
	t.note(c.ProjectID, lead.ID, fmt.Sprintf("Created %s in stage %s: %s", task.Ref(), first.Name, title), true)
	t.emit(c.ProjectID, "task", task)
	t.Kick(c.ProjectID)
	if empty {
		return fmt.Sprintf("Created %s in stage %s. The stage has no agents, so the task waits there until the user assigns it; "+
			"it is not your subtask and your task does not wait for it.", task.Ref(), first.Name), nil
	}
	return fmt.Sprintf("Created %s in stage %s. The first free agent in the stage will take it.", task.Ref(), first.Name), nil
}

func isChild(children []store.Agent, id int64) bool {
	for _, ch := range children {
		if ch.ID == id {
			return true
		}
	}
	return false
}

// threadFor finds the work thread for continues ("T-85", "t-85" or "85"):
// climbs ParentTaskID up to the root of the task's tree, then takes the root's
// thread (if it is already a follow-up) or the root itself. Empty continues = no thread.
// Display only: no decision reads thread_id.
func (t *Team) threadFor(projectID int64, continues string) (*int64, error) {
	ref := strings.TrimSpace(continues)
	if ref == "" {
		return nil, nil
	}
	notOurs := fmt.Errorf("%q is not a task of this project", ref)
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(ref, "T-"), "t-"))
	if err != nil {
		return nil, notOurs
	}
	// the lookup is within the caller's project: a task from another project is not found
	task, err := t.st.GetTaskByNumber(projectID, n)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notOurs
	}
	if err != nil {
		return nil, err
	}
	root := task
	seen := map[int64]bool{root.ID: true}
	for root.ParentTaskID != nil {
		p, err := t.st.GetTask(*root.ParentTaskID)
		if errors.Is(err, store.ErrNotFound) {
			break // parent deleted: the root is the last one found
		}
		if err != nil {
			return nil, err
		}
		if seen[p.ID] {
			break // cycle (corrupt data): we stop
		}
		seen[p.ID] = true
		root = p
	}
	if root.ThreadID != nil {
		return root.ThreadID, nil
	}
	return &root.ID, nil
}

// parentTaskFor picks the task a new sub-task is split from: the current
// run's task, or the caller's only task in progress (notification run).
// ambiguous is true when the caller has several tasks in progress: then
// the sub-task is created without a parent, so we do not link it to the wrong one.
func (t *Team) parentTaskFor(c mcp.Caller) (parent *int64, ambiguous bool, err error) {
	if c.TaskID != 0 {
		// a run stopped by deletion can still call tools until the process dies
		if cur, err := t.st.GetTask(c.TaskID); err == nil && cur.Status == store.StatusArchived {
			return nil, false, fmt.Errorf("%s was deleted by the user", cur.Ref())
		}
		return &c.TaskID, false, nil
	}
	tasks, err := t.st.ListTasks(c.ProjectID)
	if err != nil {
		return nil, false, err
	}
	for _, task := range tasks {
		if task.AssigneeID == c.AgentID && task.Status == store.StatusInProgress {
			if parent != nil {
				return nil, true, nil
			}
			id := task.ID
			parent = &id
		}
	}
	return parent, false, nil
}

func (t *Team) ListTasks(c mcp.Caller, status string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	status = strings.TrimSpace(status)
	switch status {
	case "", store.StatusQueued, store.StatusInProgress, store.StatusReview, store.StatusDone, store.StatusBlocked:
	default:
		return "", fmt.Errorf("unknown status %q", status)
	}
	tasks, err := t.st.ListTasks(c.ProjectID)
	if err != nil {
		return "", err
	}
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	names := map[int64]string{}
	for _, a := range agents {
		names[a.ID] = a.Name
	}

	var b strings.Builder
	for _, task := range tasks {
		if status != "" && task.Status != status {
			continue
		}
		fmt.Fprintf(&b, "%s [%s] %s -> %s\n", task.Ref(), task.Status, task.Title, names[task.AssigneeID])
		if (task.Status == store.StatusReview || task.Status == store.StatusBlocked) && task.Result != "" {
			fmt.Fprintf(&b, "  Result: %s\n", clip(task.Result))
		}
	}
	if b.Len() == 0 {
		return "No tasks.", nil
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// rootOf returns the agent's root: the ancestor without a boss (climbing parent_id).
// An agent without a boss (or whose boss was deleted) is the root itself. false if the agent does not exist.
func rootOf(agentID int64, agents []store.Agent) (store.Agent, bool) {
	a, ok := store.FindAgent(agents, agentID)
	if !ok {
		return a, false
	}
	seen := map[int64]bool{a.ID: true} // guard against a cycle in the data
	for a.ParentID != nil {
		p, ok := store.FindAgent(agents, *a.ParentID)
		if !ok || seen[p.ID] {
			break
		}
		seen[p.ID] = true
		a = p
	}
	return a, true
}

// decider returns the lead who decides a task in Review: the creator, or,
// if deleted, the assignee's boss. In autonomous mode, where the user would
// decide (task from the board or without a decider), the assignee's root
// decides, unless it is the assignee itself.
func decider(task store.Task, agents []store.Agent, autonomous bool) (store.Agent, bool) {
	if d, ok := baseDecider(task, agents); ok || !autonomous {
		return d, ok
	}
	return autoRoot(task, agents)
}

// autoRoot returns the assignee's root if it is a different agent than the assignee
// (the decider rule in autonomous mode).
func autoRoot(task store.Task, agents []store.Agent) (store.Agent, bool) {
	if r, ok := rootOf(task.AssigneeID, agents); ok && r.ID != task.AssigneeID {
		return r, true
	}
	return store.Agent{}, false
}

// baseDecider is today's rule (without autonomy).
func baseDecider(task store.Task, agents []store.Agent) (store.Agent, bool) {
	if task.ByUser {
		return store.Agent{}, false // created from the board: the user decides
	}
	if task.CreatorID != nil {
		if a, ok := store.FindAgent(agents, *task.CreatorID); ok {
			return a, true
		}
	}
	if w, ok := store.FindAgent(agents, task.AssigneeID); ok && w.ParentID != nil {
		return store.FindAgent(agents, *w.ParentID)
	}
	return store.Agent{}, false
}

// activityReporter: the runner that knows how many changes a run has made so far (runner.Manager).
type activityReporter interface {
	Activity(runID string) (int, bool)
}

// skipReview: the reviewer no longer receives a report when the current run changed no file and
// ran no command, and the reviewer's last decision on the task was an approval (the same state it
// already checked). After a rejection, at the first report or when the run's activity is unknown: reviewer.
func (t *Team) skipReview(task store.Task, worker store.Agent, agents []store.Agent, runID string) (store.Agent, bool) {
	if worker.ReviewerID == nil || runID == "" {
		return store.Agent{}, false
	}
	rev, ok := store.FindAgent(agents, *worker.ReviewerID)
	if !ok {
		return store.Agent{}, false
	}
	ar, ok := t.runs.(activityReporter)
	if !ok {
		return store.Agent{}, false
	}
	if n, known := ar.Activity(runID); !known || n > 0 {
		return store.Agent{}, false
	}
	evs, err := t.st.ListTaskEvents(task.ID)
	if err != nil {
		return store.Agent{}, false
	}
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.Actor != rev.Name || (e.Kind != "approved" && e.Kind != "rejected") {
			continue
		}
		return rev, e.Kind == "approved"
	}
	return store.Agent{}, false
}

// reviewerOf returns the task assignee's reviewer, if it has one that exists.
func reviewerOf(task store.Task, agents []store.Agent) (store.Agent, bool) {
	w, ok := store.FindAgent(agents, task.AssigneeID)
	if !ok || w.ReviewerID == nil {
		return store.Agent{}, false
	}
	return store.FindAgent(agents, *w.ReviewerID)
}

// decisionOwner is decisionOwnerIn without autonomy: who decides under
// today's rules. UserDecide uses it so the user can decide from the board
// even in autonomous mode.
func decisionOwner(task store.Task, agents []store.Agent) int64 {
	return decisionOwnerIn(task, agents, false)
}

// decisionOwnerIn returns the agent that must now decide a task in
// Review or Blocked: the reviewer in the reviewer stage (if it still exists),
// otherwise the decider (in autonomous mode, the root in place of the user).
// Returns 0 if nobody decides.
func decisionOwnerIn(task store.Task, agents []store.Agent, autonomous bool) int64 {
	if task.Status != store.StatusReview && task.Status != store.StatusBlocked {
		return 0
	}
	if task.Status == store.StatusReview && task.ReviewStage == store.StageReviewer {
		if r, ok := reviewerOf(task, agents); ok {
			return r.ID
		}
	}
	// autonomous mode: a blocked task is decided by the root (only it can send_back on Blocked).
	// Blocked again after the root gave it one more attempt (Escalated) means a
	// failed run (otherwise it would have been accepted automatically): the user decides, as without autonomy.
	if autonomous && task.Status == store.StatusBlocked {
		if task.Escalated {
			autonomous = false
		} else if r, ok := autoRoot(task, agents); ok {
			return r.ID
		}
	}
	if d, ok := decider(task, agents, autonomous); ok {
		return d.ID
	}
	return 0
}

// autonomyOf reads the project's full autonomy switch (once per
// tool call or run end). On error, the mode is considered off.
func (t *Team) autonomyOf(projectID int64) bool {
	p, err := t.st.GetProject(projectID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("project %d: autonomy: %v", projectID, err)
		}
		return false
	}
	return p.Autonomy
}

// Texts of the automatic accept in autonomous mode (the task's history).
const (
	autoAcceptText      = "Accepted automatically (full autonomy)"
	autoAcceptAfterText = "Accepted automatically after repeated send-backs (full autonomy)"
	recurringAcceptText = "Accepted automatically (recurring task)"
	ownRootAcceptText   = "Accepted automatically (the root lead's own task)"
)

// acceptText: the history text for a task that moved to Done on its own.
func acceptText(task store.Task) string {
	if task.AutoAccept {
		return recurringAcceptText
	}
	return autoAcceptText
}

// autoDone: does a task without a decider move to Done on its own? Yes for a recurring
// task with auto-accept and, in autonomous mode, for a task that is not the
// user's. A task created from the board stays with the user even in
// autonomous mode: they asked for it, so they are present to decide it.
func autoDone(task store.Task, autonomous bool) bool {
	return task.AutoAccept || (autonomous && !task.ByUser)
}

// ownRootTask: the task a root started on its own (start_task from a
// notification, not at the user's request): no creator, not from the board and not
// in a stage. Nobody decides above it, and its answer reaches the
// user anyway, so it moves to Done on its own even without autonomy (it does not stay blocked).
func ownRootTask(task store.Task, assignee store.Agent) bool {
	return assignee.ParentID == nil && task.CreatorID == nil && !task.ByUser && task.StageID == nil
}

// autoAcceptFor: the history text if a task without a decider moves to
// Done on its own; "" = no, the user decides.
func autoAcceptFor(task store.Task, assignee store.Agent, autonomous bool) string {
	if autoDone(task, autonomous) {
		return acceptText(task)
	}
	if ownRootTask(task, assignee) {
		return ownRootAcceptText
	}
	return ""
}

// markDone puts the task in Done (without saving it), as in accept_task.
func markDone(task *store.Task) {
	task.Status, task.ReviewStage, task.StageID = store.StatusDone, store.StageNone, nil
}

// autoAccepted finishes the automatic accept of a task already saved in Done:
// history, UI, waking the parent (afterDone) and the scheduler. Kick does not take
// t.work, so it can also be called with the lock held (as in AcceptTask).
// Called with t.work held.
func (t *Team) autoAccepted(task store.Task, text string) {
	t.taskEvent(task, "accepted", actorHobStack, text)
	t.emit(task.ProjectID, "task", task)
	// the task is already Done: an error waking the parent does not spoil it
	if err := t.afterDone(task); err != nil {
		log.Printf("after auto accept %s: %v", task.Ref(), err)
	}
	t.Kick(task.ProjectID)
}

// noDeciderText is the note for the assignee of a task that nobody can decide.
func noDeciderText(task store.Task, assignee store.Agent) string {
	if assignee.ParentID == nil {
		return fmt.Sprintf("No one can check %s. The user decides from the board (Accept / Unblock).", task.Ref())
	}
	return fmt.Sprintf("No one can check %s: the agent has no boss. Link it to a lead on the canvas.", task.Ref())
}

// canDecide: accept_task and send_back are allowed for the creator and any
// boss of theirs. Without a creator (deleted), any boss of the assignee. In
// autonomous mode, where the user would decide (task from the board or without a decider),
// the assignee's root decides too.
func canDecide(callerID int64, task store.Task, agents []store.Agent, autonomous bool) bool {
	if autonomous {
		if _, ok := baseDecider(task, agents); !ok {
			if r, ok := autoRoot(task, agents); ok && r.ID == callerID {
				return true
			}
		}
	}
	if task.ByUser {
		return false // created from the board: only the user decides
	}
	if task.CreatorID != nil {
		return *task.CreatorID == callerID || store.IsAncestor(callerID, *task.CreatorID, agents)
	}
	return store.IsAncestor(callerID, task.AssigneeID, agents)
}

// toReview moves a task (with Result already set) to Review: to the assignee's
// reviewer if it has one, otherwise to the lead who decides. Returns the notified
// agent (zero if none). ev (the report) enters the history after saving,
// followed by blocking if nobody can decide. With reported = false (run
// finished without report_done) the task never moves to Done on its own, like a
// failed run: without a decider it stays with the user. Called with t.work held.
func (t *Team) toReview(task *store.Task, assignee store.Agent, agents []store.Agent, headline string, ev taskNote, reported bool) (store.Agent, error) {
	autonomous := t.autonomyOf(task.ProjectID)
	accept := ""
	if reported {
		accept = autoAcceptFor(*task, assignee, autonomous)
	}
	auto := accept != ""
	// task from a stage finished without a report: to the lead (or the user), in the same stage
	if task.StageID != nil {
		boss, ok := decider(*task, agents, autonomous)
		task.Status, task.ReviewStage = store.StatusReview, store.StageLead
		if !ok && auto {
			markDone(task) // autonomous mode (or auto-accept), nobody above: automatic Done
		}
		if err := t.st.SaveTask(task); err != nil {
			return store.Agent{}, err
		}
		ev.to = whoName(boss, ok) // the report goes to the decider (or the user)
		t.record(*task, ev)
		if task.Status == store.StatusDone {
			t.autoAccepted(*task, accept)
			return store.Agent{}, nil
		}
		t.emit(task.ProjectID, "task", *task)
		if ok {
			t.note(boss.ProjectID, boss.ID, clip(fmt.Sprintf("%s (review): %s", headline, task.Result)), false)
		}
		return boss, nil
	}
	var who store.Agent
	var hasWho bool
	task.Status = store.StatusReview
	if assignee.ReviewerID != nil {
		who, hasWho = store.FindAgent(agents, *assignee.ReviewerID)
	}
	if hasWho {
		task.ReviewStage = store.StageReviewer
	} else {
		task.ReviewStage = store.StageLead
		who, hasWho = decider(*task, agents, autonomous)
	}
	switch {
	case !hasWho && auto:
		// recurring task with auto-accept, autonomous mode and the assignee is the root
		// (nobody above), or the root's own task: it no longer waits for the user
		markDone(task)
	case !hasWho && !task.ByUser:
		// nobody can decide: we do not leave the task blocked in Review, the user decides
		task.Status = store.StatusBlocked
		task.ReviewStage = store.StageNone
	}
	if err := t.st.SaveTask(task); err != nil {
		return store.Agent{}, err
	}
	ev.to = whoName(who, hasWho) // the reviewer or the decider; without them, the user
	t.record(*task, ev)
	if task.Status == store.StatusDone {
		t.autoAccepted(*task, accept)
		return store.Agent{}, nil
	}
	if task.Status == store.StatusBlocked {
		t.taskEvent(*task, "blocked", actorHobStack, "Blocked: no one can check it, you decide")
	}
	switch {
	case !hasWho && task.ByUser:
		// the user's task: they decide from the board (Accept / Send back)
	case !hasWho:
		t.note(task.ProjectID, assignee.ID, noDeciderText(*task, assignee), true)
	case task.ReviewStage == store.StageReviewer:
		t.note(who.ProjectID, who.ID, clip(fmt.Sprintf("%s. Check it with review_approve or review_reject: %s", headline, task.Result)), false)
	default:
		t.note(who.ProjectID, who.ID, clip(fmt.Sprintf("%s (review): %s", headline, task.Result)), false)
	}
	t.emit(task.ProjectID, "task", *task)
	return who, nil
}

// afterDone: when a task's last sub-task reaches Done, the parent
// task returns to Queued with the same assignee (the sub-lead). This way it gets a
// run on the task, with the sub-task list, and reports it upward; the end of the
// run (recordOutcome) handles any outcome. Called with t.work held.
func (t *Team) afterDone(task store.Task) error {
	// a task requested by a linked project sends its report back, whichever way it reaches Done
	if task.RequestID != nil {
		if err := t.deliverRequest(task); err != nil {
			log.Printf("deliver %s: %v", task.Ref(), err)
		}
	}
	if task.ParentTaskID == nil {
		return nil
	}
	parent, err := t.st.GetTask(*task.ParentTaskID)
	if err != nil || parent.Status != store.StatusInProgress {
		return err
	}
	subs, err := t.st.Subtasks(parent.ID)
	if err != nil {
		return err
	}
	for _, s := range subs {
		if s.Status != store.StatusDone {
			return nil
		}
	}
	// if the sub-lead is working on the parent right now, the end of its run
	// moves the task to Review; we do not put it back in the queue
	t.mu.Lock()
	ar, busy := t.active[parent.AssigneeID]
	t.mu.Unlock()
	if busy && ar.taskID == parent.ID {
		return nil
	}
	parent.Status = store.StatusQueued
	if err := t.st.SaveTask(&parent); err != nil {
		return err
	}
	t.taskEvent(parent, "requeued", actorHobStack, "All subtasks are done; back in the queue")
	t.emit(parent.ProjectID, "task", parent)
	text := fmt.Sprintf("All subtasks for %s are done; %s is back in the queue so you can check it and report it.", parent.Ref(), parent.Ref())
	return t.note(parent.ProjectID, parent.AssigneeID, text, true)
}

// rejectTask is the common part of send_back and review_reject: counts the rejection
// and, at MaxSendBacks, blocks the task and notifies the reviewer and the decider.
// Returns true if the task got blocked; otherwise it stayed Queued, and the caller
// writes the notes and wakes the assignee. ev (the rejection) enters the history after
// saving, followed by blocking if needed. Called with t.work held.
//
// In autonomous mode the block goes to the assignee's root (not to the user).
// If the task was already unblocked once by the root (Escalated) or has no
// root that can decide, it is no longer blocked: it moves straight to Done (without a
// blocked <-> send_back loop). Then it still returns true, with task.Status = Done.
func (t *Team) rejectTask(task *store.Task, feedback string, agents []store.Agent, extra int64, ev taskNote, autonomous bool) (bool, error) {
	task.SendBacks++
	task.Feedback = feedback
	task.ReviewStage = store.StageNone
	blocked := task.SendBacks >= MaxSendBacks
	root, hasRoot := autoRoot(*task, agents)
	auto := blocked && autonomous && (task.Escalated || !hasRoot)
	failedRun := auto && t.lastRunFailed(task.ID)
	if failedRun {
		// a failed run is never accepted automatically: blocked, the user decides
		// (as without autonomy). Escalated stays, so decisionOwnerIn leaves it to the user.
		auto, autonomous = false, false
	}
	switch {
	case auto:
		markDone(task)
	case blocked:
		task.Status = store.StatusBlocked
	default:
		task.Status = store.StatusQueued
	}
	if err := t.st.SaveTask(task); err != nil {
		return false, err
	}
	t.record(*task, ev)
	if auto {
		t.autoAccepted(*task, autoAcceptAfterText)
		if hasRoot {
			t.note(task.ProjectID, root.ID, fmt.Sprintf("%s was accepted automatically after repeated send-backs (full autonomy).", task.Ref()), true)
		}
		return true, nil
	}
	if blocked {
		reason := fmt.Sprintf("Blocked after %d send-backs", MaxSendBacks)
		if failedRun {
			reason += ": the last run failed, you decide"
		}
		t.taskEvent(*task, "blocked", actorHobStack, reason)
		ids := map[int64]bool{extra: true}
		if w, ok := store.FindAgent(agents, task.AssigneeID); ok && w.ReviewerID != nil {
			ids[*w.ReviewerID] = true
		}
		if d, ok := decider(*task, agents, autonomous); ok {
			ids[d.ID] = true
		}
		if autonomous {
			// the root decides: its note is undelivered, so that it wakes up
			delete(ids, root.ID)
			delete(ids, 0) // 0 = the user (send back from the board)
			text := fmt.Sprintf("%s is blocked after %d rejections or send-backs. As the root lead in full autonomy, decide: "+
				"accept_task to take it as it is, or send_back with clear feedback for one more try. "+
				"If it is blocked again it will be accepted automatically.", task.Ref(), MaxSendBacks)
			t.note(task.ProjectID, root.ID, text, false)
			others := fmt.Sprintf("%s is blocked after %d rejections or send-backs. %s decides.", task.Ref(), MaxSendBacks, root.Name)
			for id := range ids {
				t.note(task.ProjectID, id, others, true)
			}
		} else {
			text := fmt.Sprintf("%s is blocked after %d rejections or send-backs. The user decides.", task.Ref(), MaxSendBacks)
			for id := range ids {
				t.note(task.ProjectID, id, text, true)
			}
		}
	}
	t.emit(task.ProjectID, "task", *task)
	return blocked, nil
}

// lastRunFailed says whether the task's last result (among the history events
// "reported" and "failed") is a failed run. Called with t.work held.
func (t *Team) lastRunFailed(taskID int64) bool {
	evs, err := t.st.ListTaskEvents(taskID)
	if err != nil {
		log.Printf("task %d: events: %v", taskID, err)
		return false
	}
	for i := len(evs) - 1; i >= 0; i-- {
		switch evs[i].Kind {
		case "failed":
			return true
		case "reported":
			return false
		}
	}
	return false
}

// blockedReply is the reply for the caller when rejectTask returned true:
// task blocked, or (in autonomous mode) accepted automatically.
func blockedReply(task store.Task, agents []store.Agent, autonomous bool) string {
	if task.Status == store.StatusDone {
		return fmt.Sprintf("%s was sent back %d times and was accepted automatically (full autonomy).", task.Ref(), MaxSendBacks)
	}
	// blocked with Escalated (after a failed run): the user decides
	if autonomous && !task.Escalated {
		if r, ok := autoRoot(task, agents); ok {
			return fmt.Sprintf("%s was sent back %d times and is now blocked; %s decides.", task.Ref(), MaxSendBacks, r.Name)
		}
	}
	return fmt.Sprintf("%s was sent back %d times and is now blocked. The user decides what happens to it.", task.Ref(), MaxSendBacks)
}

func (t *Team) AcceptTask(c mcp.Caller, ref, note string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	task, err := t.findTask(c.ProjectID, ref)
	if err != nil {
		return "", err
	}
	if !canDecide(c.AgentID, task, agents, t.autonomyOf(c.ProjectID)) {
		return "", fmt.Errorf("only the lead who created %s (or one of their bosses) decides", task.Ref())
	}
	if err := t.checkNotAtReviewer(task, agents); err != nil {
		return "", err
	}
	// checkNotAtReviewer passed: the task is with the lead (or the reviewer disappeared)
	if task.Status != store.StatusReview && task.Status != store.StatusBlocked {
		return "", fmt.Errorf("%s is %s; only tasks in review or blocked can be accepted", task.Ref(), task.Status)
	}
	task.Status = store.StatusDone
	task.ReviewStage = store.StageNone
	task.StageID = nil
	if err := t.st.SaveTask(&task); err != nil {
		return "", err
	}
	if lead, ok := store.FindAgent(agents, c.AgentID); ok {
		t.taskMsg(task, "accepted", lead.Name, agentName(agents, task.AssigneeID), lead.Name+" accepted", orDefault(note, "Accepted"))
	}
	text := "Accepted " + task.Ref()
	if n := strings.TrimSpace(note); n != "" {
		text += ": " + n
	}
	t.note(c.ProjectID, c.AgentID, text, true)
	t.emit(c.ProjectID, "task", task)
	// the task is already Done: an error waking the parent does not make the accept fail
	if err := t.afterDone(task); err != nil {
		log.Printf("after accept %s: %v", task.Ref(), err)
	}
	t.Kick(c.ProjectID)
	return task.Ref() + " is Done.", nil
}

// checkNotAtReviewer refuses the lead's decision while the task is with a
// reviewer that exists. If the assignee no longer has a reviewer (link deleted
// or reviewer deleted), the lead decides, otherwise the task would stay stuck.
func (t *Team) checkNotAtReviewer(task store.Task, agents []store.Agent) error {
	if task.Status != store.StatusReview || task.ReviewStage != store.StageReviewer {
		return nil
	}
	r, ok := reviewerOf(task, agents)
	if !ok {
		return nil
	}
	return fmt.Errorf("%s is still in review with %s", task.Ref(), r.Name)
}

func (t *Team) SendBack(c mcp.Caller, ref, feedback string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return "", errors.New("feedback is required: say concretely what needs to change")
	}
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	task, err := t.findTask(c.ProjectID, ref)
	if err != nil {
		return "", err
	}
	autonomous := t.autonomyOf(c.ProjectID)
	if !canDecide(c.AgentID, task, agents, autonomous) {
		return "", fmt.Errorf("only the lead who created %s (or one of their bosses) decides", task.Ref())
	}
	if err := t.checkNotAtReviewer(task, agents); err != nil {
		return "", err
	}
	switch {
	case task.Status == store.StatusBlocked && autonomous:
		// autonomous mode: the root can give the blocked task one more attempt
		if r, ok := autoRoot(task, agents); !ok || r.ID != c.AgentID {
			return "", fmt.Errorf("%s is blocked; in full autonomy only the root lead can send it back", task.Ref())
		}
		// it already got an extra attempt and was blocked again after a failed run
		if task.Escalated {
			return "", fmt.Errorf("%s is blocked again after a failed run; the user decides", task.Ref())
		}
		// rejectTask / sendToStage also count this send-back, so after it
		// SendBacks = MaxSendBacks - 1: one more rejection blocks it again,
		// and with Escalated the second block accepts it automatically
		task.SendBacks = MaxSendBacks - 2
		task.Escalated = true
	case task.Status != store.StatusReview:
		return "", fmt.Errorf("%s is %s; only tasks in review can be sent back", task.Ref(), task.Status)
	}
	worker, ok := store.FindAgent(agents, task.AssigneeID)
	lead, ok2 := store.FindAgent(agents, c.AgentID)
	if !ok || !ok2 {
		return "", errors.New("the agent no longer exists")
	}
	// task that went through stages: back to the stage it was in (or to the first stage);
	// one on the standard path goes to the assignee, even in a project with stages
	stages, err := t.st.ListStages(c.ProjectID)
	if err != nil {
		return "", err
	}
	if len(stages) > 0 && task.ViaStages {
		target := stages[0]
		if i := stageIndex(stages, task.StageID); i >= 0 {
			target = stages[i]
		}
		// sendToStage chooses the recipient (stage queue or the assignee)
		sent := taskNote{kind: "sent_back", actor: lead.Name, text: lead.Name + " sent it back: " + feedback, body: feedback}
		blocked, err := t.sendToStage(&task, target, feedback, agents, lead.ID, sent, autonomous)
		if err != nil {
			return "", err
		}
		if blocked {
			return blockedReply(task, agents, autonomous), nil
		}
		t.note(c.ProjectID, lead.ID, fmt.Sprintf("Sent %s back to stage %s: %s", task.Ref(), target.Name, feedback), true)
		t.Kick(c.ProjectID)
		return fmt.Sprintf("%s sent back to stage %s (%d/%d).", task.Ref(), target.Name, task.SendBacks, MaxSendBacks), nil
	}

	sent := taskNote{kind: "sent_back", actor: lead.Name, text: lead.Name + " sent it back: " + feedback, to: worker.Name, body: feedback}
	blocked, err := t.rejectTask(&task, feedback, agents, lead.ID, sent, autonomous)
	if err != nil {
		return "", err
	}
	if blocked {
		return blockedReply(task, agents, autonomous), nil
	}
	t.note(c.ProjectID, lead.ID, fmt.Sprintf("Sent %s back to %s: %s", task.Ref(), worker.Name, feedback), true)
	t.note(c.ProjectID, worker.ID, fmt.Sprintf("%s sent back by %s: %s", task.Ref(), lead.Name, feedback), true)
	t.Kick(c.ProjectID)
	return fmt.Sprintf("%s sent back to %s (%d/%d).", task.Ref(), worker.Name, task.SendBacks, MaxSendBacks), nil
}

func (t *Team) ReportDone(c mcp.Caller, ref, summary string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return "", err
	}
	worker, ok := store.FindAgent(agents, c.AgentID)
	if !ok {
		return "", errors.New("the agent no longer exists")
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", errors.New("summary is required")
	}
	var task store.Task
	switch {
	case strings.TrimSpace(ref) == "" && c.TaskID == 0 && worker.ParentID == nil:
		return "", errors.New("you report directly to the user: write the summary in your reply, without report_done")
	case strings.TrimSpace(ref) == "" && c.TaskID == 0:
		return "", errors.New(`say which task you are reporting on: report_done(task: "T-3", summary)`)
	case strings.TrimSpace(ref) == "":
		task, err = t.st.GetTask(c.TaskID)
	default:
		task, err = t.findTask(c.ProjectID, ref)
	}
	if err != nil {
		return "", err
	}
	if task.AssigneeID != worker.ID {
		return "", fmt.Errorf("%s is not assigned to you", task.Ref())
	}
	if task.Status == store.StatusArchived {
		return "", fmt.Errorf("%s was deleted by the user", task.Ref())
	}
	if task.Status != store.StatusInProgress {
		return "", fmt.Errorf("%s is no longer in progress (status %s)", task.Ref(), task.Status)
	}
	// a new report replaces the agent's old unanswered questions (the new ones come after, via AskDecisions)
	clearOld := func() {
		if err := t.st.SetDecisions(task.ID, worker.Name, nil); err != nil {
			log.Printf("%s: clear old decisions: %v", task.Ref(), err)
		}
	}
	// task from a stage: moves to the next stage (in a verification stage, like an approval)
	if task.StageID != nil {
		clearOld()
		stages, err := t.st.ListStages(c.ProjectID)
		if err != nil {
			return "", err
		}
		task.Result = summary
		t.note(c.ProjectID, worker.ID, "Finished "+task.Ref()+" in its stage", true)
		return t.advance(&task, stages, agents, worker.Name, reportedNote(worker, summary), t.autonomyOf(c.ProjectID))
	}
	// the root delivers work requested by a linked project: it has no boss, goes through the reviewer or straight to Done
	if worker.ParentID == nil && task.RequestID != nil {
		clearOld()
		return t.finishRequestedTask(&task, worker, agents, summary)
	}
	if worker.ParentID == nil {
		return "", errors.New("you report directly to the user: write the summary in your reply, without report_done")
	}
	subs, err := t.st.Subtasks(task.ID)
	if err != nil {
		return "", err
	}
	var open []string
	for _, s := range subs {
		if s.Status != store.StatusDone {
			open = append(open, s.Ref())
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("%s still has open subtasks: %s. Report after they are done.", task.Ref(), strings.Join(open, ", "))
	}

	task.Result = summary
	clearOld()
	// run without any change after the reviewer already approved: nothing left to check, the lead / user decides
	assignee := worker
	rev, skip := t.skipReview(task, worker, agents, c.RunID)
	if skip {
		assignee.ReviewerID = nil
	}
	who, err := t.toReview(&task, assignee, agents, worker.Name+" finished "+task.Ref(), reportedNote(worker, summary), true)
	if err != nil {
		return "", err
	}
	if skip {
		t.taskEvent(task, "review_skipped", actorHobStack, "Review skipped: no changes since "+rev.Name+" approved it")
	}
	t.note(c.ProjectID, worker.ID, "Reported "+task.Ref(), true)
	t.Kick(c.ProjectID)
	if task.Status == store.StatusBlocked {
		return fmt.Sprintf("%s is blocked: no one can check it.", task.Ref()), nil
	}
	if task.Status == store.StatusDone {
		return task.Ref() + " is Done: accepted automatically (full autonomy).", nil
	}
	if who.ID == 0 {
		return task.Ref() + " is in Review.", nil
	}
	return fmt.Sprintf("%s is in Review. %s will check it.", task.Ref(), who.Name), nil
}

// reportedNote is the "reported" event of a report_done; body is the report.
// The helper that moves the task (toReview / advance) chooses the recipient.
func reportedNote(worker store.Agent, summary string) taskNote {
	return taskNote{kind: "reported", actor: worker.Name, text: worker.Name + " reported it done", body: summary}
}

// reviewTarget validates a reviewer's call and returns the task, the assignee and the list of agents.
func (t *Team) reviewTarget(c mcp.Caller, ref string) (store.Task, store.Agent, []store.Agent, error) {
	agents, err := t.st.ListAgents(c.ProjectID)
	if err != nil {
		return store.Task{}, store.Agent{}, nil, err
	}
	task, err := t.findTask(c.ProjectID, ref)
	if err != nil {
		return task, store.Agent{}, nil, err
	}
	worker, ok := store.FindAgent(agents, task.AssigneeID)
	if !ok {
		return task, worker, nil, errors.New("the assignee no longer exists")
	}
	if worker.ReviewerID == nil || *worker.ReviewerID != c.AgentID {
		return task, worker, nil, fmt.Errorf("you do not review the work of %s", worker.Name)
	}
	if task.Status != store.StatusReview || task.ReviewStage != store.StageReviewer {
		return task, worker, nil, fmt.Errorf("%s is not waiting for review (status %s)", task.Ref(), task.Status)
	}
	return task, worker, agents, nil
}

func (t *Team) ReviewApprove(c mcp.Caller, ref, note string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	if task, err := t.findTask(c.ProjectID, ref); err == nil && task.StageID != nil {
		stages, agents, err := t.stageCheckTarget(c, task)
		if err != nil {
			return "", err
		}
		checker, _ := store.FindAgent(agents, c.AgentID)
		if n := strings.TrimSpace(note); n != "" {
			task.Result = strings.TrimSpace(task.Result + "\nReview note: " + n)
		}
		t.note(c.ProjectID, c.AgentID, "Approved "+task.Ref(), true)
		return t.advance(&task, stages, agents, checker.Name, approvedNote(checker, note), t.autonomyOf(c.ProjectID))
	}

	task, worker, agents, err := t.reviewTarget(c, ref)
	if err != nil {
		return "", err
	}
	reviewer, _ := store.FindAgent(agents, c.AgentID)
	autonomous := t.autonomyOf(c.ProjectID)
	approved := approvedNote(reviewer, note)
	approved.to = actorUser // no decider (board task, blocked, automatic Done): the user
	if task.ByUser && task.AutoAccept && !autonomous {
		// recurring task with auto-accept: after the reviewer it goes straight to Done
		markDone(&task)
		if err := t.st.SaveTask(&task); err != nil {
			return "", err
		}
		t.record(task, approved)
		t.note(c.ProjectID, reviewer.ID, "Approved "+task.Ref(), true)
		t.autoAccepted(task, recurringAcceptText)
		return fmt.Sprintf("%s was accepted automatically (recurring task).", task.Ref()), nil
	}
	boss, ok := decider(task, agents, autonomous)
	if task.ByUser && (!autonomous || (!ok && !task.AutoAccept)) {
		// created by the user: after verification they decide (also in autonomous mode,
		// when no root decides it, i.e. the assignee is the root itself)
		task.ReviewStage = store.StageLead
		if err := t.st.SaveTask(&task); err != nil {
			return "", err
		}
		t.record(task, approved)
		t.note(c.ProjectID, reviewer.ID, "Approved "+task.Ref(), true)
		t.emit(c.ProjectID, "task", task)
		return fmt.Sprintf("%s went to the user for a decision.", task.Ref()), nil
	}
	if accept := autoAcceptFor(task, worker, autonomous); !ok && accept != "" {
		// autonomous mode and the assignee is the root, or the root's own task:
		// nobody decides, automatic Done
		markDone(&task)
		if err := t.st.SaveTask(&task); err != nil {
			return "", err
		}
		t.record(task, approved)
		t.autoAccepted(task, accept)
		t.note(c.ProjectID, reviewer.ID, "Approved "+task.Ref(), true)
		if !autonomous {
			return task.Ref() + " is Done: accepted automatically (the root lead's own task).", nil
		}
		return task.Ref() + " is Done: accepted automatically (full autonomy).", nil
	}
	if !ok {
		task.Status, task.ReviewStage = store.StatusBlocked, store.StageNone
		if err := t.st.SaveTask(&task); err != nil {
			return "", err
		}
		t.record(task, approved)
		t.taskEvent(task, "blocked", actorHobStack, "Blocked: no one can decide, you decide")
		t.note(c.ProjectID, worker.ID, noDeciderText(task, worker), true)
		t.emit(c.ProjectID, "task", task)
		return fmt.Sprintf("%s is blocked: no one can decide. The user decides.", task.Ref()), nil
	}
	task.ReviewStage = store.StageLead
	if err := t.st.SaveTask(&task); err != nil {
		return "", err
	}
	approved.to = boss.Name
	t.record(task, approved)
	text := fmt.Sprintf("%s approved %s, done by %s (review): %s", reviewer.Name, task.Ref(), worker.Name, task.Result)
	if n := strings.TrimSpace(note); n != "" {
		text += " Note: " + n
	}
	// the worker's questions: the reviewer received them with the report, now the lead decides
	t.note(c.ProjectID, boss.ID, t.withOpenDecisions(text, task.ID), false)
	t.note(c.ProjectID, reviewer.ID, "Approved "+task.Ref(), true)
	t.emit(c.ProjectID, "task", task)
	t.Kick(c.ProjectID)
	return fmt.Sprintf("%s went to %s for a decision.", task.Ref(), boss.Name), nil
}

// approvedNote is the event of an approval (reviewer or verification stage);
// body is the reviewer's note, or "Approved". The caller sets the recipient.
func approvedNote(r store.Agent, note string) taskNote {
	return taskNote{kind: "approved", actor: r.Name, text: r.Name + " approved", body: orDefault(note, "Approved")}
}

// rejectedNote is the event of a rejection (reviewer or verification stage);
// body is the feedback. The caller sets the recipient (or sendToStage).
func rejectedNote(r store.Agent, feedback string) taskNote {
	return taskNote{kind: "rejected", actor: r.Name, text: r.Name + " rejected: " + feedback, body: feedback}
}

func (t *Team) ReviewReject(c mcp.Caller, ref, feedback string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()

	if task, err := t.findTask(c.ProjectID, ref); err == nil && task.StageID != nil {
		stages, agents, err := t.stageCheckTarget(c, task)
		if err != nil {
			return "", err
		}
		feedback = strings.TrimSpace(feedback)
		if feedback == "" {
			return "", errors.New("feedback is required: say concretely what needs to change")
		}
		back := backStage(stages, task.StageID)
		checker, _ := store.FindAgent(agents, c.AgentID)
		autonomous := t.autonomyOf(c.ProjectID)
		blocked, err := t.sendToStage(&task, back, feedback, agents, c.AgentID, rejectedNote(checker, feedback), autonomous)
		if err != nil {
			return "", err
		}
		if blocked {
			return blockedReply(task, agents, autonomous), nil
		}
		t.note(c.ProjectID, c.AgentID, fmt.Sprintf("Rejected %s: %s", task.Ref(), feedback), true)
		t.Kick(c.ProjectID)
		return fmt.Sprintf("%s sent back to stage %s (%d/%d).", task.Ref(), back.Name, task.SendBacks, MaxSendBacks), nil
	}

	task, worker, agents, err := t.reviewTarget(c, ref)
	if err != nil {
		return "", err
	}
	feedback = strings.TrimSpace(feedback)
	if feedback == "" {
		return "", errors.New("feedback is required: say concretely what needs to change")
	}
	reviewer, _ := store.FindAgent(agents, c.AgentID)
	autonomous := t.autonomyOf(c.ProjectID)
	rejected := rejectedNote(reviewer, feedback)
	rejected.to = worker.Name
	blocked, err := t.rejectTask(&task, feedback, agents, reviewer.ID, rejected, autonomous)
	if err != nil {
		return "", err
	}
	if blocked {
		return blockedReply(task, agents, autonomous), nil
	}
	t.note(c.ProjectID, worker.ID, fmt.Sprintf("%s rejected in review by %s: %s", task.Ref(), reviewer.Name, feedback), true)
	t.note(c.ProjectID, reviewer.ID, fmt.Sprintf("Rejected %s: %s", task.Ref(), feedback), true)
	t.Kick(c.ProjectID)
	return fmt.Sprintf("%s sent back to %s (%d/%d).", task.Ref(), worker.Name, task.SendBacks, MaxSendBacks), nil
}

// findTask accepts "T-3", "t-3" or "3".
func (t *Team) findTask(projectID int64, ref string) (store.Task, error) {
	clean := strings.TrimSpace(ref)
	clean = strings.TrimPrefix(strings.TrimPrefix(clean, "T-"), "t-")
	n, err := strconv.Atoi(clean)
	if err != nil {
		return store.Task{}, fmt.Errorf("invalid task %q; use the format T-3", ref)
	}
	task, err := t.st.GetTaskByNumber(projectID, n)
	if errors.Is(err, store.ErrNotFound) {
		return store.Task{}, fmt.Errorf("task T-%d does not exist", n)
	}
	if err == nil && task.Status == store.StatusArchived {
		return store.Task{}, fmt.Errorf("%s was deleted by the user", task.Ref())
	}
	return task, err
}

// AskUser saves a question for the user ("Needs you"). The agent stops
// after it; the answer comes as a message (AnswerQuestion).
func (t *Team) AskUser(c mcp.Caller, question string, options []string) (string, error) {
	// autonomous mode: no questions, the agent decides on its own and continues
	if t.autonomyOf(c.ProjectID) {
		return "Full autonomy is on: the user will not answer. Decide yourself, state your assumption, and continue.", nil
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return "", errors.New("question is required")
	}
	if utf8.RuneCountInString(question) > 2000 {
		return "", errors.New("the question is too long: at most 2000 characters")
	}
	opts := []string{}
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			opts = append(opts, o)
		}
	}
	if len(opts) > 4 {
		return "", errors.New("at most 4 options")
	}
	for _, o := range opts {
		if utf8.RuneCountInString(o) > 60 {
			return "", errors.New("each option must be at most 60 characters")
		}
	}
	t.work.Lock()
	defer t.work.Unlock()
	q := store.Question{ProjectID: c.ProjectID, AgentID: c.AgentID, RunID: c.RunID, Text: question, Options: opts}
	if c.TaskID != 0 {
		if cur, err := t.st.GetTask(c.TaskID); err == nil && cur.Status == store.StatusArchived {
			return "", fmt.Errorf("%s was deleted by the user", cur.Ref())
		}
		id := c.TaskID
		q.TaskID = &id
	}
	if err := t.st.AddQuestion(&q); err != nil {
		return "", err
	}
	if q.TaskID != nil {
		if task, err := t.st.GetTask(*q.TaskID); err == nil {
			if a, err := t.st.GetAgent(c.AgentID); err == nil {
				body := question // the question, then the options on separate lines
				for _, o := range opts {
					body += "\n- " + o
				}
				t.taskMsg(task, "asked", a.Name, actorUser, a.Name+" asked you: "+question, body)
			}
		}
	}
	t.note(c.ProjectID, c.AgentID, clip("Asked you: "+question), true)
	t.emit(c.ProjectID, "question", q)
	return "Question sent to the user. Stop now; the answer will arrive as a message.", nil
}
