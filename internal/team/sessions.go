package team

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// sessionFor picks the Claude session a run resumes. onTask = the session belongs to the task,
// so the run's result is saved in task_sessions, not on the agent.
//
// Rules:
//  1. run without a task or project without "new session per task": the agent's session (as before);
//  2. the agent already has a session on the task: resumes it;
//  3. task started before the setting (has finished runs) and nobody has a session on it yet:
//     the agent's session, once (the context so far is not lost), with --fork-session
//     in startRunOpts, so the task gets another id and does not continue in the chat conversation;
//  4. otherwise a new session. An agent never resumes another agent's session (handover between stages).
func (t *Team) sessionFor(p store.Project, a store.Agent, taskID int64, hash string) (sessionID, sessionHash string, onTask bool, err error) {
	if taskID == 0 || !p.TaskSessions {
		return a.SessionID, a.PromptHash, false, nil
	}
	sessionID, sessionHash, err = t.st.TaskSession(taskID, a.ID)
	if err != nil || sessionID != "" {
		return sessionID, sessionHash, true, err
	}
	started, err := t.taskStarted(taskID)
	if err != nil {
		return "", "", true, err
	}
	if started {
		taken, err := t.st.TaskHasSessions(taskID)
		if err != nil {
			return "", "", true, err
		}
		if !taken {
			return a.SessionID, a.PromptHash, true, nil
		}
	}
	return "", "", true, nil
}

// taskStarted: the task already has finished runs (it was worked on at least once).
func (t *Team) taskStarted(taskID int64) (bool, error) {
	return t.st.TaskHasFinishedRuns(taskID)
}

// waitsForTask: a note tied to a task the agent still has to work on (Queued / In progress with it).
// With a new session per task, such a note stays undelivered until the run of that task.
func waitsForTask(m store.Message, tasks []store.Task, agentID int64) bool {
	if m.TaskID == nil {
		return false
	}
	i := slices.IndexFunc(tasks, func(x store.Task) bool { return x.ID == *m.TaskID })
	return i >= 0 && tasks[i].AssigneeID == agentID &&
		(tasks[i].Status == store.StatusQueued || tasks[i].Status == store.StatusInProgress)
}

// chatNotes: the notes for a run without a task (on the agent's session) when the project has a session per task:
// the ones without a task and the ones whose task no longer waits for the agent (finished, deleted, given to someone else),
// so they do not stay undelivered forever.
func chatNotes(msgs []store.Message, tasks []store.Task, agentID int64) []store.Message {
	return slices.DeleteFunc(slices.Clone(msgs), func(m store.Message) bool { return waitsForTask(m, tasks, agentID) })
}

// notesOf: the notes tied to the given task (they go into the turn of the run on it).
func notesOf(msgs []store.Message, taskID int64) []store.Message {
	return slices.DeleteFunc(slices.Clone(msgs), func(m store.Message) bool { return m.TaskID == nil || *m.TaskID != taskID })
}

// Context limits in a new session.
const (
	priorMax   = 3 // tasks in the "Earlier work in this thread" block
	parentsMax = 3 // parents in a lead's turn
)

// priorWork: the previous work for a run on a task that starts without a session to resume.
// A task already worked on gets its own attempt (report and files; the feedback is written by TaskTurn),
// whatever the setting is (the agent's session can also be emptied at the context threshold). Only with a new
// session per task (fresh): the chat request that started the task, and for a task not yet worked on
// the Done tasks of its thread, most recent first, then the parent. Empty = nothing to show.
func (t *Team) priorWork(task store.Task, fresh bool) (string, error) {
	var blocks []string
	if fresh {
		req, err := t.chatRequest(task.ID)
		if err != nil {
			return "", err
		}
		if req = prompt.ClipText(req, prompt.PriorTextMax); req != "" {
			blocks = append(blocks, "Requested in chat:\n"+req)
		}
	}
	work, err := t.priorTasks(task, fresh)
	if err != nil {
		return "", err
	}
	if work != "" {
		blocks = append(blocks, work)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// chatRequest: the user's chat message that started the task (the "requested" step); "" = otherwise.
func (t *Team) chatRequest(taskID int64) (string, error) {
	events, err := t.st.ListTaskEvents(taskID)
	if err != nil {
		return "", err
	}
	for _, e := range events {
		if e.Kind == "requested" {
			return e.Body, nil
		}
	}
	return "", nil
}

// priorTasks: its own attempt on a task already worked on; otherwise (only with fresh) the thread and the parent.
func (t *Team) priorTasks(task store.Task, fresh bool) (string, error) {
	started, err := t.taskStarted(task.ID)
	if err != nil {
		return "", err
	}
	if started {
		own := prompt.PriorTask{Ref: task.Ref(), Title: task.Title, Result: task.Result}
		if own.Files, err = t.changedPaths(task.ID); err != nil {
			return "", err
		}
		if strings.TrimSpace(own.Result) == "" && len(own.Files) == 0 {
			return "", nil
		}
		return prompt.PriorBlock("Earlier attempt on this task:", []prompt.PriorTask{own}), nil
	}
	if !fresh {
		return "", nil
	}
	if task.ThreadID == nil && task.ParentTaskID == nil {
		return "", nil
	}
	tasks, err := t.st.ListTasks(task.ProjectID)
	if err != nil {
		return "", err
	}
	var parent *store.Task
	if task.ParentTaskID != nil {
		if i := slices.IndexFunc(tasks, func(x store.Task) bool { return x.ID == *task.ParentTaskID }); i >= 0 {
			parent = &tasks[i]
		}
	}
	limit := priorMax
	if parent != nil {
		limit-- // the parent has its own slot
	}
	var done []store.Task
	if th := task.ThreadID; th != nil {
		for _, x := range tasks {
			if x.ID != task.ID && x.Status == store.StatusDone && (x.ID == *th || x.ThreadID != nil && *x.ThreadID == *th) &&
				(parent == nil || x.ID != parent.ID) {
				done = append(done, x)
			}
		}
	}
	// most recent first (UpdatedAt = the moment it moved to Done)
	slices.SortStableFunc(done, func(a, b store.Task) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return int(b.ID - a.ID)
	})
	var items []prompt.PriorTask
	for _, x := range done[:min(len(done), limit)] {
		files, err := t.changedPaths(x.ID)
		if err != nil {
			return "", err
		}
		items = append(items, prompt.PriorTask{Ref: x.Ref(), Title: x.Title, Result: x.Result, Files: files})
	}
	if parent != nil {
		items = append(items, prompt.PriorTask{Ref: parent.Ref(), Title: parent.Title, Description: parent.Description})
	}
	return prompt.PriorBlock("Earlier work in this thread:", items), nil
}

// changedPaths: the distinct paths changed on the task, in order of first change (without commands).
func (t *Team) changedPaths(taskID int64) ([]string, error) {
	changes, err := t.st.ListTaskChanges(taskID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range changes {
		if c.Kind != "command" && c.Path != "" && !slices.Contains(out, c.Path) {
			out = append(out, c.Path)
		}
	}
	return out, nil
}

var taskRefRe = regexp.MustCompile(`\bT-(\d+)\b`)

// parentBlocks: for a lead's turn without a task, the parent tasks of the sub-tasks mentioned
// in the notes (T-N), only those created by the agent or assigned to it (max parentsMax): the title, description and sub-tasks.
func (t *Team) parentBlocks(projectID, agentID int64, notes []store.Message) (string, error) {
	var nums []int
	for _, m := range notes {
		for _, g := range taskRefRe.FindAllStringSubmatch(m.Text, -1) {
			if n, err := strconv.Atoi(g[1]); err == nil && !slices.Contains(nums, n) {
				nums = append(nums, n)
			}
		}
	}
	if len(nums) == 0 {
		return "", nil
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return "", err
	}
	byNumber := map[int]store.Task{}
	byTaskID := map[int64]store.Task{}
	for _, x := range tasks {
		byNumber[x.Number] = x
		byTaskID[x.ID] = x
	}
	var parents []store.Task
	for _, n := range nums {
		sub, ok := byNumber[n]
		if !ok || sub.ParentTaskID == nil {
			continue
		}
		par, ok := byTaskID[*sub.ParentTaskID]
		mine := par.AssigneeID == agentID || par.CreatorID != nil && *par.CreatorID == agentID
		if !ok || !mine || slices.ContainsFunc(parents, func(x store.Task) bool { return x.ID == par.ID }) {
			continue
		}
		parents = append(parents, par)
		if len(parents) == parentsMax {
			break
		}
	}
	if len(parents) == 0 {
		return "", nil
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return "", err
	}
	byID := map[int64]store.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	var blocks []string
	for _, par := range parents {
		b := "Parent task " + par.Ref() + ": " + par.Title
		if d := prompt.ClipText(par.Description, prompt.PriorTextMax); d != "" {
			b += "\n" + d
		}
		if subs := subtaskLines(par.ID, tasks, byID); len(subs) > 0 {
			b += "\nSubtasks:\n- " + strings.Join(subs, "\n- ")
		}
		blocks = append(blocks, b)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// handoverRun starts the handover: a run without a task on the agent's session, with the turn prompt.HandoverTurn.
// Undelivered notes stay for the next run (the new session). Without a session there is nothing to hand over: it is emptied
// directly and nothing starts (the caller checks isActive). Called with t.work held.
func (t *Team) handoverRun(p store.Project, a store.Agent, agents []store.Agent) error {
	if a.SessionID == "" {
		if err := t.st.ClearAgentSession(a.ID); err != nil {
			return err
		}
		t.emit(p.ID, "agent", map[string]int64{"id": a.ID})
		return nil
	}
	tasks, err := t.st.ListTasks(p.ID)
	if err != nil {
		return err
	}
	turn := prompt.HandoverTurn(t.turnContext(a, agents, tasks, 0, p.Folders), "")
	return t.startRunOpts(p, a, agents, runOpts{Turn: turn, Handover: true})
}

// handoverDone ends the handover run, however it finished (done, failed, stopped): the agent's
// session is emptied (the chat history stays) and the chat gets the note with the context at the threshold.
// The handover run's context is not saved and does not mark the handover again.
func (t *Team) handoverDone(ar activeRun, agentID int64, o runner.Outcome) error {
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		return err
	}
	tokens := a.ContextTokens // the context that passed the threshold
	if tokens == 0 {
		tokens = o.ContextTokens
	}
	if err := t.agentReply(ar, a, o); err != nil {
		return err
	}
	if err := t.st.ClearAgentSession(agentID); err != nil {
		return err
	}
	if o.Status == store.RunFailed && !runner.IsAuthError(o.Error) {
		t.note(ar.projectID, a.ID, "Run failed: "+o.Error, true)
	}
	if ar.userStop && o.Status == store.RunStopped {
		t.note(ar.projectID, a.ID, stoppedText(nil), true)
	}
	cleared := fmt.Sprintf("Session cleared at %s tokens to save tokens; lessons saved to memory.", short(tokens))
	if o.Status != store.RunDone {
		cleared = fmt.Sprintf("Session cleared at %s tokens to save tokens.", short(tokens)) // the handover did not complete
	}
	if err := t.note(ar.projectID, a.ID, cleared, true); err != nil {
		return err
	}
	if o.Status == store.RunFailed && runner.IsAuthError(o.Error) {
		return t.authFailed(ar, a, o.Error)
	}
	return nil // finish does Kick: the remaining notes start on the new session
}

// short writes the tokens briefly in the chat note: 214K, 1M.
func short(tokens int64) string { return prompt.ShortTokens(tokens) }
