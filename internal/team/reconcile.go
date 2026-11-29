package team

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hobstack/internal/prompt"
	"hobstack/internal/store"
)

var ErrNotBlocked = errors.New("the task is not blocked")

// Run processes Kick requests until ctx is cancelled. Started from main.
// Once a minute it also looks for stuck tasks (CheckStuck) and runs the recurring tasks (RunDue).
func (t *Team) Run(ctx context.Context) {
	// runs missed while HobStack was closed show up immediately
	if err := t.RunDue(t.now()); err != nil {
		log.Printf("recurring: %v", err)
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// CheckStuck does a Kick if it pushed something; the loop picks it up on the next turn
			if err := t.CheckStuck(t.now()); err != nil {
				log.Printf("stuck tasks: %v", err)
			}
			if err := t.RunDue(t.now()); err != nil {
				log.Printf("recurring: %v", err)
			}
			t.expireMemory(t.now())
			continue
		case <-t.wake:
		}
		t.mu.Lock()
		ids := make([]int64, 0, len(t.pending))
		for id := range t.pending {
			ids = append(ids, id)
		}
		t.pending = map[int64]bool{}
		t.mu.Unlock()

		for _, id := range ids {
			if err := t.Reconcile(id); err != nil {
				log.Printf("project %d: %v", id, err)
			}
		}
	}
}

// Reconcile starts the runs that must be started in the project:
//  0. agents that have something to decide (review, accept, send_back) and
//     undelivered messages first get a notification run: a decision unblocks
//     other agents, so it does not wait for the whole queue;
//  1. any idle agent with a task in Queued gets a run on the task,
//     in order of the number;
//  2. otherwise, an idle agent with undelivered messages gets a notification run.
//
// Brainstorming (waiting cards) comes after everything: a free agent, with no queued task
// and no undelivered notes, takes its next card. Exception: a "Run now" card starts
// right after step 0, ahead of the queued tasks.
//
// max_parallel applies only to agents that have a boss; roots talk to the
// user and always start. On pause only the chat runs of the agents the user
// wrote to start, plus brainstorming (the user asks for it too).
// Safe to call at any time and any number of times.
func (t *Team) Reconcile(projectID int64) error {
	t.work.Lock()
	defer t.work.Unlock()

	// Hold: the project stays to be reconciled after resume
	t.mu.Lock()
	if t.held > 0 {
		t.pending[projectID] = true
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()

	p, err := t.st.GetProject(projectID)
	if errors.Is(err, store.ErrNotFound) {
		return nil // the project was deleted in the meantime
	}
	if err != nil {
		return err
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil || len(agents) == 0 {
		return err
	}
	// cards of agents removed from participants or deleted no longer start (Skipped)
	if n, err := t.st.SkipOrphanCards(projectID); err != nil {
		return err
	} else if n > 0 {
		t.emit(projectID, "brainstorm", map[string]int64{"topicId": 0}) // 0 = several topics
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return err
	}
	stages, err := t.st.ListStages(projectID)
	if err != nil {
		return err
	}
	byID := map[int64]store.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	running := 0
	for _, a := range agents {
		if a.ParentID != nil && t.isActive(a.ID) {
			running++
		}
	}
	full := func(a store.Agent) bool {
		return a.ParentID != nil && p.MaxParallel > 0 && running >= p.MaxParallel
	}
	started := func(a store.Agent) {
		if a.ParentID != nil {
			running++
		}
	}
	notify := agents[0] // first root: start errors show up here
	// ctxFor: the turn context; leads and roots of a project with stages also see the stages
	ctxFor := func(a store.Agent, currentTaskID int64) prompt.TurnContext {
		c := t.turnContext(a, agents, tasks, currentTaskID, p.Folders)
		if r := store.RolesOf(a, agents); r.IsLead || r.IsRoot {
			c.Stages = stagesOverview(stages, agents)
		}
		return c
	}

	// failed becomes true if a run did not start: the project is paused and we stop
	failed := false
	// notesRun starts a notification run that delivers notes
	notesRun := func(a store.Agent, notes []store.Message) error {
		// with a new session per task, the lead no longer has in its session the task the sub-tasks were split from
		parents := ""
		if p.TaskSessions {
			var err error
			if parents, err = t.parentBlocks(p.ID, a.ID, notes); err != nil {
				log.Printf("parent tasks for %s: %v", a.Name, err) // the turn works without it too
			}
		}
		turn := prompt.NotifyTurn(ctxFor(a, 0), t.texts(p.ID, notes), parents)
		if err := t.startRunOpts(p, a, agents, runOpts{Turn: turn, Asks: userAsks(notes)}); err != nil {
			failed = true
			return t.startFailed(p, notify, a, err)
		}
		// the user's last message: tasks can start from it (the "requested" step in Flow)
		// and agents without approval; answers to questions (Reply) are not chat requests
		for i := len(notes) - 1; i >= 0; i-- {
			if notes[i].Author == store.AuthorUser && !notes[i].Reply {
				t.setRequest(a.ID, notes[i])
				break
			}
		}
		t.markAnswering(a.ID, notes)
		if err := t.delivered(p.ID, notes); err != nil {
			return err
		}
		started(a)
		return nil
	}
	// pendingNotes: the notes a run without a task can deliver; with a new session per task, those
	// tied to a task the agent still has to work on wait for that task's run
	pendingNotes := func(a store.Agent) ([]store.Message, error) {
		notes, err := t.st.Undelivered(a.ID)
		if err != nil || !p.TaskSessions {
			return notes, err
		}
		return chatNotes(notes, tasks, a.ID), nil
	}
	notifyRun := func(a store.Agent) error {
		if t.isActive(a.ID) || full(a) {
			return nil
		}
		notes, err := pendingNotes(a)
		if err != nil || len(notes) == 0 {
			return err
		}
		return notesRun(a, notes)
	}
	// cardRun starts the agent's next brainstorming card, if it has one
	// (priorityOnly: only "Run now" cards). A run that does not start leaves the card
	// Failed (brainstormRun), without pausing the project: it is not the team's work.
	t.mu.Lock()
	held := t.cardHold[p.ID] // zero = no account error
	t.mu.Unlock()
	cardRun := func(a store.Agent, priorityOnly bool) error {
		card, ok, err := t.st.NextCardAfter(a.ID, priorityOnly, held)
		if err != nil || !ok {
			return err
		}
		if err := t.brainstormRun(p, a, agents, card); err != nil {
			log.Printf("brainstorm card %d: %v", card.ID, err)
			return nil
		}
		started(a)
		return nil
	}

	// handover starts the handover for a free agent with handover_due (the session went past the project's
	// threshold), ahead of its notes and tasks; ran = the run started (without a session it is only cleared)
	handover := func(a store.Agent) (ran bool, err error) {
		// the threshold was turned off in the meantime: the handover no longer makes sense, only the marker is cleared
		if p.ContextLimit <= 0 {
			if err := t.st.SetHandoverDue(a.ID, false); err != nil {
				return false, err
			}
			t.emit(p.ID, "agent", map[string]int64{"id": a.ID})
			return false, nil
		}
		if err := t.handoverRun(p, a, agents); err != nil {
			failed = true
			return false, t.startFailed(p, notify, a, err)
		}
		if !t.isActive(a.ID) {
			return false, nil
		}
		started(a)
		return true, nil
	}

	// on pause only the agents the user wrote to (chat) answer: no board tasks,
	// no decisions and no runs started only by other agents' notes.
	// max_parallel does not apply: the user asked for the conversation.
	if p.Paused {
		for _, a := range agents {
			if t.isActive(a.ID) {
				continue
			}
			notes, err := pendingNotes(a)
			if err != nil {
				return err
			}
			// any user note, and Reply: on pause the answer wakes the agent. With a new session
			// per task, only the notes without a task (those on a task wait for Start team, in the task's turn)
			if !slices.ContainsFunc(notes, func(m store.Message) bool {
				return m.Author == store.AuthorUser && (!p.TaskSessions || m.TaskID == nil)
			}) {
				continue
			}
			// the handover first; the notes start on the next turn, on the new session
			if a.HandoverDue {
				ran, err := handover(a)
				if err != nil || failed {
					return err
				}
				if ran {
					continue
				}
			}
			if err := notesRun(a, notes); err != nil || failed {
				return err
			}
		}
		// brainstorming for the agents that stayed free (queued tasks do not run on pause).
		// Other agents' notes are not delivered on pause: they do not block the cards; those with notes
		// from the user have already started in the loop above
		for _, a := range agents {
			if t.isActive(a.ID) {
				continue
			}
			if err := cardRun(a, false); err != nil {
				return err
			}
		}
		return nil
	}

	// the handover comes before steps 0 and 1 for its agent
	for _, a := range agents {
		if !a.HandoverDue || a.Detached || t.isActive(a.ID) || full(a) {
			continue
		}
		if _, err := handover(a); err != nil || failed {
			return err
		}
	}

	// 0. whoever has to decide starts first
	decides := map[int64]bool{}
	for _, task := range tasks {
		if id := decisionOwnerIn(task, agents, p.Autonomy); id != 0 {
			decides[id] = true
		}
	}
	for _, a := range agents {
		if !decides[a.ID] {
			continue
		}
		if err := notifyRun(a); err != nil || failed {
			return err
		}
	}

	// "Run now": the priority card goes ahead of the queued tasks; undelivered notes
	// (short, they unblock other agents) still come first, the card starts on the next turn
	for _, a := range agents {
		if t.isActive(a.ID) || full(a) {
			continue
		}
		_, ok, err := t.st.NextCard(a.ID, true)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		notes, err := pendingNotes(a)
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			err = notifyRun(a)
		} else {
			err = cardRun(a, true)
		}
		if err != nil || failed {
			return err
		}
	}

	// 1. the tasks in Queued
	hasQueued := map[int64]bool{}
	for i := range tasks {
		task := &tasks[i]
		// stopped by the user: waits for Resume (it does not hold back the agent's notifications either)
		if task.Status != store.StatusQueued || task.Stopped {
			continue
		}
		var a store.Agent
		assignee := task.AssigneeID // to be put back if the task waits (chat goes first)
		if task.StageID != nil {
			i := stageIndex(stages, task.StageID)
			if i < 0 {
				continue // the stage is gone (cannot happen: deletion is refused)
			}
			// first free agent in the stage; the current assignee has priority
			// (it was chosen at create_task or it continues after a rejection)
			ids := append([]int64{task.AssigneeID}, stages[i].AgentIDs...)
			found := false
			for _, id := range ids {
				cand, ok := byID[id]
				// an unlinked agent does not work, even if it is ticked in the stage
				if ok && !cand.Detached && slices.Contains(stages[i].AgentIDs, id) && !t.isActive(id) && !full(cand) {
					a, found = cand, true
					break
				}
			}
			if !found {
				continue
			}
			task.AssigneeID = a.ID
		} else {
			hasQueued[task.AssigneeID] = true
			var ok bool
			a, ok = byID[task.AssigneeID]
			if !ok || t.isActive(a.ID) || full(a) {
				continue
			}
		}
		hasQueued[a.ID] = true
		msgs, err := t.st.Undelivered(a.ID)
		if err != nil {
			return err
		}
		// with a new session per task, the notes without a task (chat, comments, notifications) stay in the
		// agent's session: first a run without a task delivers them, the task waits for the next turn (it stays Queued).
		// Only the notes tied to the task (answers, approvals) go into the task's turn; those for other
		// tasks wait for their own run.
		if p.TaskSessions {
			if chat := chatNotes(msgs, tasks, a.ID); len(chat) > 0 {
				task.AssigneeID = assignee
				if err := notesRun(a, chat); err != nil || failed {
					return err
				}
				continue
			}
			msgs = notesOf(msgs, task.ID)
		}
		// SaveTask clears nudged_at; we keep it: a task put back in the queue by the
		// detector (orphan) and orphaned again is not requeued automatically, but
		// shows up for the user in "Needs you". The normal end of the run
		// (review, done etc.) clears it through SaveTask.
		nudgedAt := task.NudgedAt
		task.Status = store.StatusInProgress
		if err := t.st.SaveTask(task); err != nil {
			return err
		}
		if nudgedAt != nil {
			if err := t.st.SetTaskNudged(task.ID, *nudgedAt); err != nil {
				return err
			}
			task.NudgedAt = nudgedAt
		}
		ctx := ctxFor(a, task.ID)
		ctx.Stage = stageLine(stages, *task)
		turn := prompt.TaskTurn(ctx, *task, subtaskLines(task.ID, tasks, byID), t.texts(p.ID, msgs), t.userFileRefs(*task))
		if err := t.startRunOpts(p, a, agents, runOpts{TaskID: task.ID, Turn: turn, Asks: userAsks(msgs)}); err != nil {
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(task); err != nil {
				return err
			}
			return t.startFailed(p, notify, a, err)
		}
		t.taskEvent(*task, "started", a.Name, a.Name+" started working")
		t.markAnswering(a.ID, msgs)
		if err := t.delivered(p.ID, msgs); err != nil {
			return err
		}
		t.emit(p.ID, "task", *task)
		started(a)
	}

	// 2. notification runs
	for _, a := range agents {
		if hasQueued[a.ID] {
			continue
		}
		if err := notifyRun(a); err != nil || failed {
			return err
		}
	}

	// 3. brainstorming: only free agents, with no queued task (stopped ones do not count) and no notes
	for _, a := range agents {
		if t.isActive(a.ID) || full(a) || hasQueued[a.ID] {
			continue
		}
		notes, err := pendingNotes(a)
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			continue
		}
		if err := cardRun(a, false); err != nil {
			return err
		}
	}
	return nil
}

// turnContext gathers what depends on the agent's place in the team: its
// direct team, who checks its work and the open tasks (leads only).
func (t *Team) turnContext(a store.Agent, agents []store.Agent, tasks []store.Task, currentTaskID int64, folders []store.Folder) prompt.TurnContext {
	c := prompt.TurnContext{AgentName: a.Name}
	for _, child := range store.Children(a.ID, agents) {
		m := prompt.Member{
			Name: child.Name, Role: child.Role, Responsibilities: child.Responsibilities,
			Status: t.statusOf(child, tasks, false),
		}
		if len(folders) > 1 { // with a single folder it adds nothing
			m.Folder = store.HomeFolder(child, folders).Name
		}
		c.Direct = append(c.Direct, m)
	}
	for _, o := range agents {
		if o.ReviewerID != nil && *o.ReviewerID == a.ID {
			c.Reviewees = append(c.Reviewees, o.Name)
		}
	}
	if len(c.Direct) == 0 {
		return c
	}
	for _, task := range tasks {
		if task.AssigneeID != a.ID || task.Status != store.StatusInProgress || task.ID == currentTaskID {
			continue
		}
		open := prompt.OpenTask{Ref: task.Ref(), Title: task.Title}
		for _, sub := range tasks {
			if sub.ParentTaskID != nil && *sub.ParentTaskID == task.ID {
				open.Total++
				if sub.Status == store.StatusDone {
					open.Done++
				}
			}
		}
		c.OpenTasks = append(c.OpenTasks, open)
	}
	return c
}

// subtaskLines describes a task's sub-tasks, one per line: "T-5 [done] Lexer -> Wes".
func subtaskLines(taskID int64, tasks []store.Task, byID map[int64]store.Agent) []string {
	var out []string
	for _, sub := range tasks {
		if sub.ParentTaskID != nil && *sub.ParentTaskID == taskID {
			out = append(out, fmt.Sprintf("%s [%s] %s -> %s", sub.Ref(), sub.Status, sub.Title, byID[sub.AssigneeID].Name))
		}
	}
	return out
}

// attachedLine is the single format of the attachment line in an agent's turn.
func (t *Team) attachedLine(dir string, a store.Attachment) string {
	return fmt.Sprintf("\nAttached: %s (%s)", filepath.Join(dir, a.Stored), a.Name)
}

// texts extracts the message texts; what the user wrote is always marked.
// Each attachment appears as a separate line with the file path.
func (t *Team) texts(projectID int64, msgs []store.Message) []string {
	dir := t.filesDir(projectID)
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		text := m.Text
		if m.Author == store.AuthorUser {
			text = "User: " + text
		}
		for _, a := range m.Attachments {
			text += t.attachedLine(dir, a)
		}
		out = append(out, text)
	}
	return out
}

// delivered marks the messages as delivered and notifies the UI (the "pending" label disappears).
func (t *Team) delivered(projectID int64, msgs []store.Message) error {
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	if err := t.st.MarkDelivered(ids); err != nil {
		return err
	}
	for _, m := range msgs {
		m.Delivered = true
		t.emit(projectID, "message", m)
	}
	return nil
}

// startFailed: a run could not start (e.g. the working folder is gone).
// We pause the project so we do not retry in a loop, and explain in the thread.
func (t *Team) startFailed(p store.Project, notify, a store.Agent, cause error) error {
	if err := t.st.SetPaused(p.ID, true); err != nil {
		return err
	}
	t.note(p.ID, notify.ID, fmt.Sprintf("Cannot start %s: %v. The project is paused.", a.Name, cause), true)
	t.emit(p.ID, "project", map[string]int64{"id": p.ID})
	return nil
}

// Stop stops the team: pause, active processes are stopped (except the conversations
// started by a user message and brainstorming), tasks in progress go back to Queued.
// Processes stop asynchronously; finish comes after.
func (t *Team) Stop(projectID int64) error {
	t.work.Lock()
	defer t.work.Unlock()

	if err := t.st.SetPaused(projectID, true); err != nil {
		return err
	}
	t.mu.Lock()
	var ids []string
	for _, ar := range t.active {
		// a user-started conversation (request) ends, and brainstorming (cardID)
		// also runs on pause; Stop stops the board work
		if ar.projectID == projectID && ar.request == nil && ar.cardID == 0 {
			ids = append(ids, ar.runID)
		}
	}
	t.mu.Unlock()
	for _, id := range ids {
		if err := t.runs.Stop(id); err != nil {
			log.Printf("stopping run %s: %v", id, err)
		}
	}
	moved, err := t.st.RequeueInProgress(projectID)
	if err != nil {
		return err
	}
	t.recordRequeued(moved)
	t.emit(projectID, "project", map[string]int64{"id": projectID})
	return nil
}

func (t *Team) Resume(projectID int64) error {
	t.work.Lock()
	err := t.st.SetPaused(projectID, false)
	if err == nil {
		err = t.wakeForDecisions(projectID)
	}
	// Start team: the account is (probably) fixed, the cards held after an error may start
	t.mu.Lock()
	delete(t.cardHold, projectID)
	t.mu.Unlock()
	t.work.Unlock()
	if err != nil {
		return err
	}
	t.emit(projectID, "project", map[string]int64{"id": projectID})
	t.Kick(projectID)
	return nil
}

// wakeForDecisions: on Resume and on server start, the notifications delivered to a stopped run were
// lost. Each agent that has something to decide gets a new note:
// the reviewer for the tasks in review, the decider for those at the lead
// or blocked, the sub-lead for a task whose sub-tasks are done.
func (t *Team) wakeForDecisions(projectID int64) error {
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return err
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return err
	}
	waiting := map[int64][]string{}
	autonomous := t.autonomyOf(projectID)
	for _, task := range tasks {
		// the reviewer, or the decider if the reviewer is gone
		who := decisionOwnerIn(task, agents, autonomous)
		if task.Status == store.StatusInProgress && allSubtasksDone(task.ID, tasks) {
			who = task.AssigneeID
		}
		if who != 0 {
			waiting[who] = append(waiting[who], task.Ref())
		}
	}
	for _, a := range agents {
		refs := waiting[a.ID]
		if len(refs) == 0 || t.isActive(a.ID) {
			continue
		}
		pending, err := t.st.Undelivered(a.ID)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			t.note(projectID, a.ID, "The team was restarted. Waiting for your decision: "+strings.Join(refs, ", ")+".", false)
		}
	}
	return nil
}

// LinksChanged is called from web after an agent was edited or deleted.
// For each task waiting at the reviewer:
//   - if the assignee no longer has a reviewer, the task goes to the decider (or,
//     with no decider, to Blocked, and the user decides);
//   - otherwise the current reviewer (possibly a new one) is notified, if it does not already have
//     pending messages. We do not know who the initial note was sent to, so an extra note
//     is the accepted price for not leaving the task hanging.
func (t *Team) LinksChanged(projectID int64) error {
	t.work.Lock()
	err := t.relinkReviews(projectID)
	t.work.Unlock()
	if err != nil {
		return err
	}
	t.Kick(projectID)
	return nil
}

// relinkReviews does the work of LinksChanged. Called with t.work locked.
func (t *Team) relinkReviews(projectID int64) error {
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return err
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return err
	}
	autonomous := t.autonomyOf(projectID)
	// reviewers that already have pending messages no longer get the note
	hasPending := map[int64]bool{}
	for _, a := range agents {
		if hasPending[a.ID], err = t.st.HasUndelivered(a.ID); err != nil {
			return err
		}
	}
	for i := range tasks {
		task := &tasks[i]
		if task.Status != store.StatusReview || task.ReviewStage != store.StageReviewer {
			continue
		}
		assignee, _ := store.FindAgent(agents, task.AssigneeID)
		if r, ok := reviewerOf(*task, agents); ok {
			if !hasPending[r.ID] {
				text := fmt.Sprintf("%s finished %s and is waiting for your review. Check it with review_approve or review_reject: %s", assignee.Name, task.Ref(), task.Result)
				if err := t.note(projectID, r.ID, clip(text), false); err != nil {
					return err
				}
			}
			continue
		}
		// the reviewer is gone: the lead decides
		boss, hasBoss := decider(*task, agents, autonomous)
		task.ReviewStage = store.StageLead
		if accept := autoAcceptFor(*task, assignee, autonomous); !hasBoss && accept != "" {
			// autonomous mode (or recurring task with auto-accept) and the assignee is a root,
			// or the root's own task: automatically Done
			markDone(task)
			if err := t.st.SaveTask(task); err != nil {
				return err
			}
			t.autoAccepted(*task, accept)
			continue
		}
		if !hasBoss {
			task.Status, task.ReviewStage = store.StatusBlocked, store.StageNone
		}
		if err := t.st.SaveTask(task); err != nil {
			return err
		}
		if !hasBoss {
			t.taskEvent(*task, "blocked", actorHobStack, "Blocked: the reviewer is gone and no one can decide, you decide")
		}
		t.emit(projectID, "task", *task)
		if !hasBoss {
			if err := t.note(projectID, assignee.ID, noDeciderText(*task, assignee), true); err != nil {
				return err
			}
			continue
		}
		text := fmt.Sprintf("%s finished %s; there is no reviewer anymore, so you decide (review): %s", assignee.Name, task.Ref(), task.Result)
		if err := t.note(projectID, boss.ID, clip(text), false); err != nil {
			return err
		}
	}
	return nil
}

// allSubtasksDone: true only if the task has at least one sub-task and all are Done.
func allSubtasksDone(taskID int64, tasks []store.Task) bool {
	found := false
	for _, sub := range tasks {
		if sub.ParentTaskID != nil && *sub.ParentTaskID == taskID {
			if sub.Status != store.StatusDone {
				return false
			}
			found = true
		}
	}
	return found
}

// hasUnfinishedSubtasks: true only if the task has at least one sub-task
// that is not Done (a task without sub-tasks waits for nothing).
func hasUnfinishedSubtasks(taskID int64, tasks []store.Task) bool {
	for _, sub := range tasks {
		if sub.ParentTaskID != nil && *sub.ParentTaskID == taskID && sub.Status != store.StatusDone {
			return true
		}
	}
	return false
}

// Recover brings the database to a clean state on server start:
// runs left "running" (the processes died with the server) become
// "interrupted" and tasks in progress go back to Queued. Each project's pause
// stays as it was (only the user sets it, with Stop team); projects are
// woken, so the Run loop picks up the queued tasks by itself.
func (t *Team) Recover() error {
	t.work.Lock()
	defer t.work.Unlock()
	if err := t.st.InterruptRunning(); err != nil {
		return err
	}
	// brainstorming cards left running go back to waiting (Reconcile resumes them)
	if err := t.st.RequeueRunningCards(); err != nil {
		return err
	}
	ids, err := t.st.RequeueAllInProgress()
	if err != nil {
		return err
	}
	t.recordRequeued(ids)
	projects, err := t.st.ListProjects()
	if err != nil {
		return err
	}
	for _, p := range projects {
		// the notifications of stopped runs were lost: deciders get a new note
		// (on a project stopped by the user, only at Start team)
		if !p.Paused {
			if err := t.wakeForDecisions(p.ID); err != nil {
				return err
			}
		}
		t.Kick(p.ID)
	}
	return nil
}

// UserMessage saves a message from the user to an agent. The agent gets it on the
// next run; for an agent with a boss, the boss gets a copy.
func (t *Team) UserMessage(agentID int64, text string, attachmentIDs []int64) (store.Message, error) {
	t.work.Lock()
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		t.work.Unlock()
		return store.Message{}, err
	}
	m, err := t.addUserMessage(a, text, attachmentIDs, false, false)
	t.work.Unlock()
	if err != nil {
		return store.Message{}, err
	}
	t.Kick(a.ProjectID)
	return m, nil
}

// addUserMessage saves the user's message and notifies the agent's boss.
// The caller holds t.work and does Kick after releasing it. reply=true marks
// the answer to an ask_user question: it looks the same in chat, but it is not a chat request.
// skipParent=true does not leave the note with the agent's boss (task comments).
func (t *Team) addUserMessage(a store.Agent, text string, attachmentIDs []int64, reply, skipParent bool) (store.Message, error) {
	return t.addUserMessageOn(a, text, attachmentIDs, reply, skipParent, nil)
}

// addUserMessageOn is addUserMessage with the note's task (answer to ask_user, approval): with a new session
// per task, the note goes only into the turn of the run on that task. nil = chat.
func (t *Team) addUserMessageOn(a store.Agent, text string, attachmentIDs []int64, reply, skipParent bool, taskID *int64) (store.Message, error) {
	m := store.Message{ProjectID: a.ProjectID, AgentID: a.ID, Kind: store.KindMsg, Author: store.AuthorUser, Text: text, Reply: reply, TaskID: taskID}
	if err := t.st.AddMessage(&m); err != nil {
		return store.Message{}, err
	}
	// attachments are linked before emit/Kick, so the UI and the turn can see them
	if err := t.st.LinkAttachments(attachmentIDs, m.ID); err != nil {
		return store.Message{}, err
	}
	for _, id := range attachmentIDs {
		if att, err := t.st.GetAttachment(id); err == nil && att.MessageID == m.ID {
			m.Attachments = append(m.Attachments, att)
		}
	}
	t.emit(a.ProjectID, "message", m)
	if a.ParentID != nil && !skipParent {
		note := fmt.Sprintf("User -> %s: %s", a.Name, text)
		dir := t.filesDir(a.ProjectID)
		for _, att := range m.Attachments {
			note += t.attachedLine(dir, att)
		}
		t.note(a.ProjectID, *a.ParentID, clip(note), false)
	}
	return m, nil
}

// AnswerQuestion closes the question with the user's answer, sends it to
// the agent as a message and, if the question was on a waiting task, puts
// the task back in the queue (same agent): the next run is on the task, with the answer.
func (t *Team) AnswerQuestion(id int64, text string) error {
	return t.closeQuestion(id, store.QuestionAnswered, strings.TrimSpace(text))
}

// DismissQuestion closes the question without an answer; the agent learns of it.
func (t *Team) DismissQuestion(id int64) error {
	return t.closeQuestion(id, store.QuestionDismissed, "")
}

func (t *Team) closeQuestion(id int64, status, answer string) error {
	t.work.Lock()
	q, err := t.st.GetQuestion(id)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if err := t.st.CloseQuestion(id, status, answer); err != nil {
		t.work.Unlock()
		return err
	}
	a, err := t.st.GetAgent(q.AgentID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	short := q.Text
	if r := []rune(short); len(r) > 200 {
		short = string(r[:200]) + "..."
	}
	msg := fmt.Sprintf("Answer to your question %q: %s", short, answer)
	if status == store.QuestionDismissed {
		msg = fmt.Sprintf("The user dismissed your question %q without answering. Decide yourself or ask differently.", short)
	}
	// first the task in the queue, then the message: both under lock, before Kick
	if err := t.requeueAnswered(q, a); err != nil {
		t.work.Unlock()
		return err
	}
	if _, err := t.addUserMessageOn(a, clip(msg), nil, true, false, q.TaskID); err != nil {
		t.work.Unlock()
		return err
	}
	if q.TaskID != nil {
		if task, err := t.st.GetTask(*q.TaskID); err == nil {
			text, body := "You answered", answer
			if status == store.QuestionDismissed {
				text, body = "You dismissed the question", "Dismissed"
			}
			t.taskMsg(task, "answered", actorUser, a.Name, text, orDefault(body, "(empty answer)"))
		}
	}
	q.Status, q.Answer = status, answer
	t.emit(q.ProjectID, "question", q)
	t.work.Unlock()
	t.Kick(q.ProjectID)
	return nil
}

// requeueAnswered puts the closed question's task back in the queue, if nothing
// is waiting any more: it is In progress at the same agent, has no other open questions and
// the agent is not working on it right now (then recordOutcome queues it
// at the end of the run). If the agent is working on another task, we still queue it:
// it starts after the current run ends. Called with t.work locked.
func (t *Team) requeueAnswered(q store.Question, a store.Agent) error {
	if q.TaskID == nil {
		return nil
	}
	return t.requeueTaskFor(*q.TaskID, a)
}

func (t *Team) AcceptBlocked(taskID int64) error { return t.resolveBlocked(taskID, true) }
func (t *Team) Unblock(taskID int64) error       { return t.resolveBlocked(taskID, false) }

// resolveBlocked applies the user's decision to a blocked task and notifies its decider.
func (t *Team) resolveBlocked(taskID int64, accept bool) error {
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
	return t.resolveBlockedLocked(task, agents, accept, "")
}

// resolveBlockedLocked is the body of resolveBlocked; called with t.work locked.
// note: the user's optional note at Unblock; if not empty it becomes the task's feedback.
func (t *Team) resolveBlockedLocked(task store.Task, agents []store.Agent, accept bool, note string) error {
	if task.Status != store.StatusBlocked {
		return ErrNotBlocked
	}
	note = strings.TrimSpace(note)
	text := "The user accepted " + task.Ref() + "."
	if accept {
		task.Status = store.StatusDone
		task.ReviewStage = store.StageNone
		task.StageID = nil
	} else {
		task.Status = store.StatusQueued
		task.SendBacks = 0
		task.Escalated = false // new attempts: a new block reaches the decider again
		text = "The user unblocked " + task.Ref() + "; the assignee resumes it with the latest feedback."
		if note != "" {
			task.Feedback = note
			text = "The user unblocked " + task.Ref() + ": " + note + "\nThe assignee resumes it with this as feedback."
		}
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	if accept {
		t.taskMsg(task, "user_accepted", actorUser, agentName(agents, task.AssigneeID), "You accepted", "Accepted")
	} else if note != "" {
		t.taskMsg(task, "unblocked", actorUser, agentName(agents, task.AssigneeID), "You unblocked it: "+note, note)
	} else {
		t.taskEvent(task, "unblocked", actorUser, "You unblocked it")
	}
	if d, ok := decider(task, agents, t.autonomyOf(task.ProjectID)); ok {
		t.note(task.ProjectID, d.ID, text, false)
	}
	t.emit(task.ProjectID, "task", task)
	if accept {
		if err := t.afterDone(task); err != nil {
			log.Printf("after accept %s: %v", task.Ref(), err)
		}
	}
	t.Kick(task.ProjectID)
	return nil
}

// recordRequeued notes in the history that tasks were put back in the queue
// (Stop / server restart). It takes only the ids actually moved by the store,
// so they do not appear duplicated against the RunStopped branch of recordOutcome.
func (t *Team) recordRequeued(ids []int64) {
	for _, id := range ids {
		task, err := t.st.GetTask(id)
		if err != nil {
			log.Printf("task %d: %v", id, err)
			continue
		}
		t.taskEvent(task, "requeued", actorHobStack, "Stopped; back in the queue")
	}
}
