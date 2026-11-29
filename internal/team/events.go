package team

import (
	"log"
	"strings"
	"time"

	"hobstack/internal/store"
)

// maxEventText: the maximum length (in characters) of an event's text.
const maxEventText = 200

// taskEvent adds a step to the task's history. It emits nothing separately (the existing
// "task" event reloads the UI); an error is logged and does not stop the flow.
func (t *Team) taskEvent(task store.Task, kind, actor, text string) {
	if r := []rune(text); len(r) > maxEventText {
		text = string(r[:maxEventText]) + "..."
	}
	e := store.TaskEvent{TaskID: task.ID, At: t.now(), Kind: kind, Actor: actor, Text: text}
	if err := t.st.AddTaskEvent(&e); err != nil {
		log.Printf("task %d: event: %v", task.ID, err)
	}
}

// maxEventBody: the maximum length (in characters) of a communication's body; the cut is here, not in store.
const maxEventBody = 20000

// taskMsg adds a communication (task, report, feedback) to the history with recipient and full text.
func (t *Team) taskMsg(task store.Task, kind, from, to, text, body string) {
	t.taskMsgAt(task, t.now(), kind, from, to, text, body)
}

// taskMsgAt is taskMsg with the time given (the "requested" step has the time of the user's message).
func (t *Team) taskMsgAt(task store.Task, at time.Time, kind, from, to, text, body string) {
	if r := []rune(text); len(r) > maxEventText {
		text = string(r[:maxEventText]) + "..."
	}
	if r := []rune(body); len(r) > maxEventBody {
		body = string(r[:maxEventBody]) + " [...]"
	}
	e := store.TaskEvent{TaskID: task.ID, At: at, Kind: kind, Actor: from, To: to, Text: text, Body: body}
	if err := t.st.AddTaskEvent(&e); err != nil {
		log.Printf("task %d: event: %v", task.ID, err)
	}
}

// Actors of events that are not agents.
const (
	actorUser     = "You"      // action from the board
	actorHobStack = "HobStack" // automatic (detector, blocking, scheduler)
)

// taskNote is an event recorded by a shared helper (toReview,
// rejectTask, advance) right after saving, before its own events.
type taskNote struct{ kind, actor, text, to, body string }

// record records n; an empty taskNote records nothing.
func (t *Team) record(task store.Task, n taskNote) {
	if n.kind == "" {
		return
	}
	if n.body != "" {
		t.taskMsg(task, n.kind, n.actor, n.to, n.text, n.body)
		return
	}
	t.taskEvent(task, n.kind, n.actor, n.text)
}

// briefBody is the body of the "created" communication: the title, then the description (if any).
func briefBody(title, description string) string {
	if d := strings.TrimSpace(description); d != "" {
		return title + "\n\n" + d
	}
	return title
}

// orDefault returns s trimmed, or def if it is empty.
func orDefault(s, def string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return def
}

// agentName returns the name of the agent with the given id, or "" if it does not exist.
func agentName(agents []store.Agent, id int64) string {
	if a, ok := store.FindAgent(agents, id); ok {
		return a.Name
	}
	return ""
}

// whoName is the recipient of a communication that goes to an agent if one exists
// (ok), otherwise to the user.
func whoName(a store.Agent, ok bool) string {
	if ok {
		return a.Name
	}
	return actorUser
}
