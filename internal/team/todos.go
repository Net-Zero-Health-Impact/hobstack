package team

import (
	"errors"
	"fmt"
	"strings"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// todoTask: the task from the argument or the current one; only its assignee or the one who reported
// on it can touch it (report_done may move the task to another assignee, e.g. into the next stage).
func (t *Team) todoTask(c mcp.Caller, ref string) (store.Task, store.Agent, error) {
	var task store.Task
	var err error
	if strings.TrimSpace(ref) == "" {
		if c.TaskID == 0 {
			return task, store.Agent{}, errors.New(`say which task: task: "T-3"`)
		}
		task, err = t.st.GetTask(c.TaskID)
	} else {
		task, err = t.findTask(c.ProjectID, ref)
	}
	if err != nil {
		return task, store.Agent{}, err
	}
	if task.Status == store.StatusArchived {
		return task, store.Agent{}, fmt.Errorf("%s was deleted by the user", task.Ref())
	}
	a, err := t.st.GetAgent(c.AgentID)
	if err != nil {
		return task, a, err
	}
	if task.AssigneeID != c.AgentID && !t.reportedBy(task, a) {
		return task, a, fmt.Errorf("%s is not assigned to you", task.Ref())
	}
	return task, a, nil
}

// reportedBy: the agent reported on the task (the "reported" event carries its name)
func (t *Team) reportedBy(task store.Task, a store.Agent) bool {
	events, err := t.st.ListTaskEvents(task.ID)
	if err != nil {
		return false
	}
	for _, e := range events {
		if e.Kind == "reported" && e.Actor == a.Name {
			return true
		}
	}
	return false
}

// TodosBy: the agent who left the items (actor of the last left_for_user event), if it still exists in the project;
// otherwise the assignee. In projects with stages the assignee moves to the next stage, but the items stay with whoever left them.
func (t *Team) TodosBy(task store.Task) (store.Agent, error) {
	events, err := t.st.ListTaskEvents(task.ID)
	if err == nil {
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Kind != "left_for_user" {
				continue
			}
			if a, err := t.st.FindAgentByName(task.ProjectID, events[i].Actor); err == nil {
				return a, nil
			}
			break
		}
	}
	return t.st.GetAgent(task.AssigneeID)
}

// openItems: "Open items on T-5: 1. Company name; 3. VAT" (empty if nothing is open anymore)
func (t *Team) openItems(task store.Task) string {
	list, err := t.st.ListTodos(task.ID)
	if err != nil {
		return ""
	}
	var parts []string
	for _, x := range list {
		if x.DoneAt == nil {
			parts = append(parts, fmt.Sprintf("%d. %s", x.Position, x.Text))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("Open items on %s: %s", task.Ref(), strings.Join(parts, "; "))
}

func (t *Team) LeaveForUser(c mcp.Caller, ref string, items []string) (string, error) {
	return t.leave(c, ref, items, "value")
}

// LeaveSteps: the steps only the user can do (user_steps); same list as the values, with kind "step".
func (t *Team) LeaveSteps(c mcp.Caller, ref string, steps []string) (string, error) {
	return t.leave(c, ref, steps, "step")
}

func (t *Team) leave(c mcp.Caller, ref string, items []string, kind string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, a, err := t.todoTask(c, ref)
	if err != nil {
		return "", err
	}
	n, err := t.st.AddTodos(task.ID, items, kind)
	if err != nil {
		return "", err
	}
	if n > 0 {
		noun, nouns := "item", "items"
		if kind == "step" {
			noun, nouns = "step", "steps"
		}
		t.taskMsg(task, "left_for_user", a.Name, actorUser, fmt.Sprintf("%s left %d %s for you", a.Name, n, plural(n, noun, nouns)),
			"- "+strings.Join(items, "\n- "))
		t.emit(c.ProjectID, "task", task)
	}
	head := fmt.Sprintf("%d %s left for the user; they answer in the task's comments.", n, plural(n, "item", "items"))
	if kind == "step" {
		head = fmt.Sprintf("%d %s left for the user.", n, plural(n, "step", "steps"))
	}
	if n == 0 {
		head = "No new items; they were already listed."
	}
	out := head + " When you fill one in, call tick_left_for_user with its number."
	if kind == "step" {
		// the user does the steps and also ticks them
		out = head + " Only the user can do them; the user does them and ticks them off."
	}
	if open := t.openItems(task); open != "" {
		out += " " + open + "."
	}
	return out, nil
}

func (t *Team) TickLeftForUser(c mcp.Caller, ref string, items []int) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, a, err := t.todoTask(c, ref)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", errors.New("items: the numbers to tick, e.g. [1, 3]")
	}
	list, err := t.st.ListTodos(task.ID)
	if err != nil {
		return "", err
	}
	for _, n := range items { // first we check everything, then we tick: an error does not leave it half ticked
		if n < 1 || n > len(list) {
			return "", fmt.Errorf("%s has items 1-%d; there is no item %d", task.Ref(), len(list), n)
		}
	}
	var texts []string
	for _, n := range items {
		if err := t.st.SetTodo(task.ID, n, true, a.Name); err != nil {
			return "", err
		}
		texts = append(texts, list[n-1].Text)
	}
	t.taskMsg(task, "todo_done", a.Name, actorUser, fmt.Sprintf("%s ticked %d %s", a.Name, len(texts), plural(len(texts), "item", "items")),
		"- "+strings.Join(texts, "\n- "))
	t.emit(c.ProjectID, "task", task)
	open := 0
	if list, err = t.st.ListTodos(task.ID); err == nil {
		for _, x := range list {
			if x.DoneAt == nil {
				open++
			}
		}
	}
	out := fmt.Sprintf("Ticked. %d still open on %s.", open, task.Ref())
	if o := t.openItems(task); o != "" {
		out += " " + o + "."
	}
	return out, nil
}

func (t *Team) CommentTask(c mcp.Caller, ref, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 4000 {
		return "", errors.New("text: 1-4000 characters")
	}
	t.work.Lock()
	defer t.work.Unlock()
	task, a, err := t.todoTask(c, ref)
	if err != nil {
		return "", err
	}
	t.taskMsg(task, "comment", a.Name, actorUser, a.Name+" commented", text)
	t.emit(c.ProjectID, "task", task)
	return "Comment added to " + task.Ref() + ".", nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ErrNoAssignee: the task's assignee no longer exists (defensive: the database usually does not let an agent with tasks disappear)
var ErrNoAssignee = errors.New("the task's agent no longer exists")

// ErrBadComment: empty or too long comment (400 in the API)
var ErrBadComment = errors.New("comment: 1-4000 characters")

// UserComment: the user's comment on the task; it reaches the assignee as a message and wakes them
func (t *Team) UserComment(taskID int64, text string) error {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > 4000 {
		return ErrBadComment
	}
	t.work.Lock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if task.Status == store.StatusArchived {
		t.work.Unlock()
		return archivedError(task.Ref())
	}
	// the one who left the items gets the comment (not necessarily the current assignee)
	a, err := t.TodosBy(task)
	if err != nil {
		t.work.Unlock()
		return ErrNoAssignee
	}
	t.taskMsg(task, "comment", actorUser, a.Name, "You commented", text)
	// the run that reads the comment is read-only: changes go into a follow-up task
	// the answer always goes on the task (comment_task), even to a simple question, so the user sees it in Conversation
	msg := fmt.Sprintf("Comment from the user on %s (%s): %s\nReply on the task with mcp__team__comment_task. "+
		"If it fills in something you left for them, also update the work in a follow-up task (mcp__team__start_task "+
		"with continues: %q) and tick the item with mcp__team__tick_left_for_user (item numbers below).",
		task.Ref(), task.Title, text, task.Ref())
	if o := t.openItems(task); o != "" {
		msg += "\n" + o + "."
	}
	// the boss gets no note: it cannot tick, and an extra run would be pointless
	if _, err := t.addUserMessage(a, clip(msg), nil, true, true); err != nil {
		t.work.Unlock()
		return err
	}
	t.work.Unlock()
	t.Kick(task.ProjectID)
	return nil
}

// UserSetTodo: the user ticks (or unticks) an item; the task's status does not change
func (t *Team) UserSetTodo(taskID int64, position int, done bool) error {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return err
	}
	if task.Status == store.StatusArchived {
		return archivedError(task.Ref())
	}
	list, err := t.st.ListTodos(taskID)
	if err != nil {
		return err
	}
	if err := t.st.SetTodo(taskID, position, done, actorUser); err != nil {
		return err
	}
	for _, x := range list {
		if x.Position == position {
			if done {
				t.taskMsg(task, "todo_done", actorUser, "", "You ticked: "+x.Text, "")
			} else {
				t.taskMsg(task, "todo_reopened", actorUser, "", "You reopened: "+x.Text, "")
			}
		}
	}
	t.emit(task.ProjectID, "task", task)
	return nil
}

// UserTickAll: the user ticks all the open items in the project's "To fill in" cards
// (same list as in Needs you: with Full autonomy the "step" items stay untouched). Returns how many items it ticked.
func (t *Team) UserTickAll(projectID int64) (int, error) {
	t.work.Lock()
	defer t.work.Unlock()
	p, err := t.st.GetProject(projectID)
	if err != nil {
		return 0, err
	}
	withSteps := !p.Autonomy
	fills, err := t.st.ListFillIns(projectID, withSteps)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, f := range fills {
		task, err := t.st.GetTask(f.TaskID)
		if err != nil {
			return total, err
		}
		list, err := t.st.ListTodos(task.ID)
		if err != nil {
			return total, err
		}
		n := 0
		for _, x := range list {
			if x.DoneAt != nil || (!withSteps && x.Kind == "step") {
				continue
			}
			if err := t.st.SetTodo(task.ID, x.Position, true, actorUser); err != nil {
				return total, err
			}
			n++
		}
		if n > 0 {
			t.taskMsg(task, "todo_done", actorUser, "", fmt.Sprintf("You marked %d %s as done", n, plural(n, "item", "items")), "")
			t.emit(task.ProjectID, "task", task)
		}
		total += n
	}
	return total, nil
}
