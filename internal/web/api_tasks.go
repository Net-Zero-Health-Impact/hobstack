package web

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"hobstack/internal/store"
	"hobstack/internal/team"
)

// Buttons on blocked tasks: the user decides.
func (s *Server) acceptTask(w http.ResponseWriter, r *http.Request) {
	s.taskAction(w, r, s.team.AcceptBlocked)
}

func (s *Server) unblockTask(w http.ResponseWriter, r *http.Request) {
	s.taskAction(w, r, s.team.Unblock)
}

// nudgeTask manually pushes the agent a blocked task is waiting on.
func (s *Server) nudgeTask(w http.ResponseWriter, r *http.Request) {
	s.taskAction(w, r, func(id int64) error { return s.team.Nudge(id, s.team.Now()) })
}

func (s *Server) taskAction(w http.ResponseWriter, r *http.Request, action func(int64) error) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := action(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getTask returns the task with its history, the assignee's name and the current stage's.
func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	task, err := s.st.GetTask(id)
	if err != nil {
		fail(w, err)
		return
	}
	events, err := s.st.ListTaskEvents(id)
	if err != nil {
		fail(w, err)
		return
	}
	if len(events) == 0 { // old task, no history: a synthetic event (not saved)
		events = []store.TaskEvent{{TaskID: id, At: task.CreatedAt, Kind: "created", Text: "Created"}}
	}
	assignee := ""
	if a, err := s.st.GetAgent(task.AssigneeID); err == nil && !a.Deleted { // deleted agent: unassigned
		assignee = a.Name
	}
	stage := ""
	if task.StageID != nil {
		stages, err := s.st.ListStages(task.ProjectID)
		if err != nil {
			fail(w, err)
			return
		}
		for _, st := range stages {
			if st.ID == *task.StageID {
				stage = st.Name
			}
		}
	}
	changesCount, err := s.st.CountTaskChanges(id)
	if err != nil {
		fail(w, err)
		return
	}
	filesCount, err := s.st.CountTaskFilesTree(id)
	if err != nil {
		fail(w, err)
		return
	}
	runMsgs, err := s.st.ListTaskRunMessages(id)
	if err != nil {
		fail(w, err)
		return
	}
	usage, err := s.st.TaskUsage(id)
	if err != nil {
		fail(w, err)
		return
	}
	working, workingID := "", int64(0)
	if s.team.WorkingOn(id, task.AssigneeID) {
		working, workingID = assignee, task.AssigneeID
	}
	conv := buildConversation(events, runMsgs)
	// the full text is only in conversation; the copies in events (history) no longer carry it
	slim := make([]store.TaskEvent, len(events))
	for i, e := range events {
		e.Body, e.To = "", ""
		slim[i] = e
	}
	// the recurring task that created it, while it still exists (for the link in the modal)
	var recurring any
	if task.RecurringID != nil {
		if rec, err := s.st.GetRecurring(*task.RecurringID); err == nil {
			recurring = map[string]any{"id": rec.ID, "title": rec.Title}
		}
	}
	todos, err := s.st.ListTodos(id)
	if err != nil {
		fail(w, err)
		return
	}
	if todos == nil {
		todos = []store.Todo{}
	}
	// the questions with options asked by agents (empty list when there are none)
	decisions, err := s.st.ListDecisions(id)
	if err != nil {
		fail(w, err)
		return
	}
	// who left the items (not necessarily the current assignee): comments go to them
	todosBy, todosByID := "", int64(0)
	if len(todos) > 0 {
		if a, err := s.team.TodosBy(task); err == nil {
			todosBy, todosByID = a.Name, a.ID
		}
	}
	// the context of the last finished run on the task (label "Context 64K"; 0 = unknown)
	ctxTokens, ctxWindow, err := s.st.LastTaskRunContext(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"context":   map[string]int64{"tokens": ctxTokens, "window": ctxWindow},
		"todos":     todos, // items left for the user
		"decisions": decisions,
		"todosBy":   todosBy, "todosById": todosByID,
		"recurring": recurring,
		"task":      task, "events": slim, "assignee": assignee, "stage": stage,
		"conversation": conv, "working": working, "workingAgentId": workingID,
		"changesCount": changesCount, // cheap fingerprint for the Changes tab
		"filesCount":   filesCount,   // cheap fingerprint for the Files tab (task + sub-tasks)
		"usage":        usage,        // runs, cost, tokens and working time (the right column of the modal)
	})
}

// convItem is an element of a task's conversation: a communication (an event with a body)
// or an agent's message from a run.
type convItem struct {
	Type  string    `json:"type"` // "event" | "run"
	At    time.Time `json:"at"`
	Kind  string    `json:"kind,omitempty"`
	From  string    `json:"from"`
	To    string    `json:"to,omitempty"`
	Text  string    `json:"text"`
	RunID string    `json:"runId,omitempty"`
}

// maxConvText: maximum length (in characters) of a run message in the conversation (like the events' body).
const maxConvText = 20000

// buildConversation merges the events with a body and the messages from runs, sorted by
// time (on a tie the events come before the messages); always non-nil.
func buildConversation(events []store.TaskEvent, msgs []store.Message) []convItem {
	out := []convItem{}
	// (author, text) of the reports: a run that finished without report_done saves the same text
	// both as a message and as a "reported" event; we keep only the one from the event
	reported := map[[2]string]bool{}
	for _, e := range events {
		if e.Body != "" {
			out = append(out, convItem{Type: "event", At: e.At, Kind: e.Kind, From: e.Actor, To: e.To, Text: e.Body})
			if e.Kind == "reported" {
				reported[[2]string{e.Actor, e.Body}] = true
			}
		}
	}
	for _, m := range msgs {
		text := m.Text
		if r := []rune(text); len(r) > maxConvText {
			text = string(r[:maxConvText]) + " [...]"
		}
		if reported[[2]string{m.Author, text}] {
			continue
		}
		out = append(out, convItem{Type: "run", At: m.CreatedAt, From: m.Author, Text: text, RunID: m.RunID})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].Type == "event" && out[j].Type == "run"
	})
	return out
}

// fileChangeView: a file modified by an agent in a run (the changes to the same file merged).
type fileChangeView struct {
	Path      string       `json:"path"`
	Kind      string       `json:"kind"` // "create" if the first change in the run created the file, otherwise "edit"
	Added     int          `json:"added"`
	Removed   int          `json:"removed"`
	Truncated bool         `json:"truncated"`
	Hunks     []store.Hunk `json:"hunks"`
}

// commandView: a Bash command of the run and whether it succeeded.
type commandView struct {
	Text string `json:"text"`
	OK   bool   `json:"ok"`
}

// runChangesView: what a run did on a task.
type runChangesView struct {
	RunID    string           `json:"runId"`
	Agent    string           `json:"agent"`
	AgentID  *int64           `json:"agentId"`
	At       time.Time        `json:"at"`
	Files    []fileChangeView `json:"files"`
	Commands []commandView    `json:"commands"`
}

// getTaskChanges returns the task's changes grouped by run (in order of first appearance).
func (s *Server) getTaskChanges(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetTask(id); err != nil {
		fail(w, err)
		return
	}
	changes, err := s.st.ListTaskChanges(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": groupChanges(changes)})
}

// getTaskFlow returns the task's delegation tree (the Flow tab).
func (s *Server) getTaskFlow(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	f, err := s.st.TaskFlow(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

// groupChanges groups by run_id and merges the changes to the same file; always non-nil.
func groupChanges(changes []store.TaskChange) []runChangesView {
	runs := []runChangesView{}
	runIdx := map[string]int{}
	fileIdx := map[string]int{} // key: run + path
	for _, c := range changes {
		i, ok := runIdx[c.RunID]
		if !ok {
			i = len(runs)
			runIdx[c.RunID] = i
			runs = append(runs, runChangesView{RunID: c.RunID, Agent: c.AgentName, AgentID: c.AgentID, At: c.At,
				Files: []fileChangeView{}, Commands: []commandView{}})
		}
		run := &runs[i]
		if c.Kind == "command" {
			run.Commands = append(run.Commands, commandView{Text: c.Command, OK: c.OK})
			continue
		}
		key := c.RunID + "\x00" + c.Path
		j, ok := fileIdx[key]
		if !ok {
			j = len(run.Files)
			fileIdx[key] = j
			kind := "edit"
			if c.Kind == "create" {
				kind = "create"
			}
			run.Files = append(run.Files, fileChangeView{Path: c.Path, Kind: kind, Hunks: []store.Hunk{}})
		}
		f := &run.Files[j]
		f.Truncated = f.Truncated || c.Truncated
		for _, h := range c.Patch {
			f.Hunks = append(f.Hunks, h)
			for _, l := range h.Lines {
				if strings.HasPrefix(l, "+") {
					f.Added++
				} else if strings.HasPrefix(l, "-") {
					f.Removed++
				}
			}
		}
	}
	return runs
}

func (s *Server) commentTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct{ Text string }
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if err := s.team.UserComment(id, in.Text); err != nil {
		if errors.Is(err, team.ErrNoAssignee) || errors.Is(err, team.ErrArchived) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, team.ErrBadComment) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setTodo(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	pos, err := strconv.Atoi(r.PathValue("pos"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad item number")
		return
	}
	var in struct{ Done bool }
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if err := s.team.UserSetTodo(id, pos, in.Done); err != nil {
		if errors.Is(err, team.ErrArchived) { // deleted task: Restore first
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, err) // fail translates store.ErrNotFound into 404
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// tickAllFillIns: "Mark all done" from Needs you: ticks all the open items of the "To fill in" cards
func (s *Server) tickAllFillIns(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	n, err := s.team.UserTickAll(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"ticked": n})
}
