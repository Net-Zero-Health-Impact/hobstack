package team

import (
	"fmt"
	"strings"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// AskDecisions saves the questions with options given at report_done. The limits are validated in MCP.
// When the task is decided not by the user but by an agent (the reviewer or the lead), the questions reach
// them in a separate note, "Decisions for the user: ...", sent right after the report note.
func (t *Team) AskDecisions(c mcp.Caller, ref string, qs []mcp.DecisionInput) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, a, err := t.todoTask(c, ref)
	if err != nil {
		return "", err
	}
	rows := make([]store.Decision, len(qs))
	for i, q := range qs {
		rows[i] = store.Decision{Question: strings.TrimSpace(q.Question), Options: q.Options, Multi: q.Multi}
	}
	if err := t.st.SetDecisions(task.ID, a.Name, rows); err != nil {
		return "", err
	}
	t.emit(c.ProjectID, "task", task)
	t.noteDecisions(task, a, rows)
	return fmt.Sprintf("%d %s waiting for the user.", len(qs), plural(len(qs), "decision", "decisions")), nil
}

// noteDecisions: if the task is waiting for an agent (not the user), it notifies them with the questions.
func (t *Team) noteDecisions(task store.Task, from store.Agent, qs []store.Decision) {
	agents, err := t.st.ListAgents(task.ProjectID)
	if err != nil {
		return
	}
	// the fresh task from the database: report_done changed its status
	if fresh, err := t.st.GetTask(task.ID); err == nil {
		task = fresh
	}
	id := decisionOwnerIn(task, agents, t.autonomyOf(task.ProjectID))
	boss, ok := store.FindAgent(agents, id)
	if id == 0 || !ok || boss.ID == from.ID {
		return
	}
	t.note(boss.ProjectID, boss.ID, clip(task.Ref()+": "+decisionsList(qs)), false)
	t.Kick(boss.ProjectID)
}

// decisionsList: "Decisions for the user:" + one line "<n>. <question> (<options>)" each.
func decisionsList(qs []store.Decision) string {
	var b strings.Builder
	b.WriteString("Decisions for the user:")
	for i, q := range qs {
		fmt.Fprintf(&b, "\n%d. %s (%s)", i+1, q.Question, strings.Join(q.Options, " / "))
	}
	return b.String()
}

// openDecisionsText: the task's unanswered questions, for the note of the lead who decides
// after the reviewer or after the last stage (they did not decide at report time). Empty if there are none.
func (t *Team) openDecisionsText(taskID int64) string {
	ds, err := t.st.ListDecisions(taskID)
	if err != nil {
		return ""
	}
	var open []store.Decision
	for _, d := range ds {
		if d.AnsweredAt == nil {
			open = append(open, d)
		}
	}
	if len(open) == 0 {
		return ""
	}
	return decisionsList(open)
}

// withOpenDecisions: the lead's note (cut with clip) plus the open questions on a new line.
// The questions are added after clip, so a long report does not cut them (they are limited in MCP).
func (t *Team) withOpenDecisions(text string, taskID int64) string {
	text = clip(text)
	if d := t.openDecisionsText(taskID); d != "" {
		return text + "\n" + d
	}
	return text
}

// maxOtherLen: the maximum length (in characters) of the free "other" text in an answer.
const maxOtherLen = 300

// decideWithAnswers saves the user's answers to the task's questions, then
// applies the decision (decideAsUser). Accept: each agent that asked questions learns, in a
// note in the queue, the answers to its questions (and the note). Send back: the answers go
// into the feedback, after the note. The "decided" event is written only after a successful decision, after
// user_accepted / sent_back. Called with t.work held, after checking that the decision is the user's.
func (t *Team) decideWithAnswers(task store.Task, agents []store.Agent, accept bool, feedback string, answers []store.DecisionAnswer) error {
	note := strings.TrimSpace(feedback)
	// empty answers (no choices and no other) do not count: the question stays open
	var given []store.DecisionAnswer
	for _, a := range answers {
		a.Other = strings.TrimSpace(a.Other)
		if len([]rune(a.Other)) > maxOtherLen {
			return fmt.Errorf("%w: the other text of question %d is longer than %d characters", store.ErrBadAnswer, a.ID, maxOtherLen)
		}
		if len(a.Choices) > 0 || a.Other != "" {
			given = append(given, a)
		}
	}
	to := agentName(agents, task.AssigneeID)
	if len(given) == 0 {
		// without answers: exactly the earlier path, plus the note to those who asked, at accept
		if err := t.decideAsUser(task, agents, accept, feedback, 0, nil); err != nil {
			return err
		}
		if !accept || note == "" {
			return nil
		}
		ds, err := t.st.ListDecisions(task.ID)
		if err != nil {
			return err
		}
		// the history keeps the note only when it reached someone
		if who, ok := t.noteOnlyAccept(task, agents, ds, note); ok {
			t.taskMsg(task, "decided", actorUser, who, "You left a note", noteLine(note))
		}
		return nil
	}
	if err := t.st.AnswerDecisions(task.ID, given); err != nil {
		return err
	}
	ds, err := t.st.ListDecisions(task.ID)
	if err != nil {
		return err
	}
	// the questions to tell: those answered now + those left unanswered (not those answered before)
	answeredNow := map[int64]bool{}
	for _, a := range given {
		answeredNow[a.ID] = true
	}
	var relevant []store.Decision
	for _, d := range ds {
		if answeredNow[d.ID] || d.AnsweredAt == nil {
			relevant = append(relevant, d)
		}
	}
	text := answersText(relevant)
	if !accept {
		if err := t.decideAsUser(task, agents, false, joinNonEmpty(note, text), 0, nil); err != nil {
			return err
		}
	} else {
		if err := t.decideAsUser(task, agents, true, feedback, 0, nil); err != nil {
			return err
		}
	}
	t.taskMsg(task, "decided", actorUser, to, "You answered the decisions", joinNonEmpty(text, noteLine(note)))
	if accept {
		t.noteAskers(task, agents, relevant, note)
	}
	return nil
}

// noteOnlyAccept: on an accept with only a note, the note reaches the agents with questions left
// unanswered (with their "no answer" lines); if there are none, only the last agent that asked.
// Without questions (or the one that asked no longer exists), the note goes to the agent who left
// the points for the user (TodosBy, otherwise the assignee): there the user writes the requested values.
// Returns the recipient for the history and whether the note reached anyone.
func (t *Team) noteOnlyAccept(task store.Task, agents []store.Agent, ds []store.Decision, note string) (string, bool) {
	var open []store.Decision
	for _, d := range ds {
		if d.AnsweredAt == nil {
			open = append(open, d)
		}
	}
	to := agentName(agents, task.AssigneeID)
	if len(open) > 0 {
		if t.noteAskers(task, agents, open, note) {
			return to, true
		}
	} else if len(ds) > 0 {
		last := ds[0]
		for _, d := range ds[1:] {
			if !d.AskedAt.Before(last.AskedAt) {
				last = d
			}
		}
		// without question lines: they already learned the answers
		if t.noteAsker(task, agents, last.AskedBy, "", note) {
			t.Kick(task.ProjectID)
			return to, true
		}
	}
	a, err := t.TodosBy(task)
	if err != nil || !t.noteAsker(task, agents, a.Name, "", note) {
		return "", false
	}
	t.Kick(task.ProjectID)
	return a.Name, true
}

// noteAskers sends each agent in qs (asked_by) a note in the queue with the answers to
// its questions in qs and the user's note. Returns true if it sent anything.
func (t *Team) noteAskers(task store.Task, agents []store.Agent, qs []store.Decision, note string) bool {
	var order []string
	byAsker := map[string][]store.Decision{}
	for _, d := range qs {
		if _, ok := byAsker[d.AskedBy]; !ok {
			order = append(order, d.AskedBy)
		}
		byAsker[d.AskedBy] = append(byAsker[d.AskedBy], d)
	}
	sent := false
	for _, name := range order {
		if t.noteAsker(task, agents, name, answersText(byAsker[name]), note) {
			sent = true
		}
	}
	if sent {
		t.Kick(task.ProjectID)
	}
	return sent
}

// noteAsker puts in the queue of the agent with the given name: "The user accepted T-x." + text + "Note: <note>".
// It sends nothing if there is nothing to say or the agent does not (any longer) exist.
func (t *Team) noteAsker(task store.Task, agents []store.Agent, name, text, note string) bool {
	if text == "" && note == "" {
		return false
	}
	for _, a := range agents {
		if a.Name == name {
			t.note(task.ProjectID, a.ID, clip(strings.Join(nonEmpty("The user accepted "+task.Ref()+".", text, noteLine(note)), "\n")), false)
			return true
		}
	}
	return false
}

// answersText: one line per question, "Q<n> <question>: <choices>[; other: <text>]";
// without choices and without other -> "no answer".
func answersText(ds []store.Decision) string {
	lines := make([]string, 0, len(ds))
	for _, d := range ds {
		parts := nonEmpty(strings.Join(d.Answer, ", "))
		if d.Other != "" {
			parts = append(parts, "other: "+d.Other)
		}
		ans := strings.Join(parts, "; ")
		if ans == "" {
			ans = "no answer"
		}
		lines = append(lines, fmt.Sprintf("Q%d %s: %s", d.Position, d.Question, ans))
	}
	return strings.Join(lines, "\n")
}

func noteLine(note string) string {
	if note == "" {
		return ""
	}
	return "Note: " + note
}

// joinNonEmpty joins the non-empty parts with an empty line between them.
func joinNonEmpty(parts ...string) string {
	return strings.Join(nonEmpty(parts...), "\n\n")
}

func nonEmpty(parts ...string) []string {
	out := []string{}
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
