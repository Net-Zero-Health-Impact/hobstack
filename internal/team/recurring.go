package team

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"hobstack/internal/schedule"
	"hobstack/internal/store"
)

// RecurringError is an error the user sees (web: 400).
type RecurringError string

func (e RecurringError) Error() string { return string(e) }

// RecurringInput is what can be set from the UI; AssigneeID 0 = the first free agent of the first stage.
type RecurringInput struct {
	Title, Description string
	AssigneeID         int64
	Schedule           schedule.Spec
	AutoAccept         bool
	Enabled            bool
	CreatedBy          *int64 // only on create: the agent that created it at the user's request (nil = the user)
}

// clean trims the title and description and checks the limits (the same for the UI and the MCP tools)
func (in *RecurringInput) clean() error {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	switch {
	case in.Title == "":
		return RecurringError("title is required")
	case utf8.RuneCountInString(in.Title) > 200:
		return RecurringError("title: at most 200 characters")
	case utf8.RuneCountInString(in.Description) > 10000:
		return RecurringError("description: at most 10000 characters")
	}
	return nil
}

// checkRecurring validates the schedule and the assignee (as for a new task from the board).
// Returns the assignee as a pointer (nil = the first stage). Called with t.work held.
// checkWho=false (stopped task): the schedule is always validated, but the assignee
// only has to be from this project, so a broken task can be stopped.
func (t *Team) checkRecurring(projectID int64, in RecurringInput, checkWho bool) (*int64, error) {
	if err := in.Schedule.Validate(); err != nil {
		return nil, RecurringError(err.Error())
	}
	stages, err := t.st.ListStages(projectID)
	if err != nil {
		return nil, err
	}
	if in.AssigneeID == 0 {
		if len(stages) == 0 && checkWho {
			return nil, RecurringError("choose the agent who does the task")
		}
		return nil, nil
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return nil, err
	}
	if !checkWho {
		if _, ok := store.FindAgent(agents, in.AssigneeID); !ok {
			return nil, RecurringError("the chosen agent is not in this project")
		}
		id := in.AssigneeID
		return &id, nil
	}
	// with an assignee, the occurrences go the standard way (also in a project with stages)
	if _, err := checkAssignee(agents, in.AssigneeID, nil); err != nil {
		return nil, RecurringError(err.Error())
	}
	id := in.AssigneeID
	return &id, nil
}

func (t *Team) CreateRecurring(projectID int64, in RecurringInput) (store.RecurringTask, error) {
	t.work.Lock()
	defer t.work.Unlock()
	return t.createRecurring(projectID, in)
}

// createRecurring: like CreateRecurring, with t.work held
func (t *Team) createRecurring(projectID int64, in RecurringInput) (store.RecurringTask, error) {
	if err := in.clean(); err != nil {
		return store.RecurringTask{}, err
	}
	who, err := t.checkRecurring(projectID, in, in.Enabled)
	if err != nil {
		return store.RecurringTask{}, err
	}
	r := store.RecurringTask{ProjectID: projectID, Title: in.Title, Description: in.Description, AssigneeID: who,
		Schedule: in.Schedule, AutoAccept: in.AutoAccept, Enabled: in.Enabled, NextRunAt: in.Schedule.Next(t.now()),
		CreatedBy: in.CreatedBy}
	if err := t.st.CreateRecurring(&r); err != nil {
		return store.RecurringTask{}, err
	}
	t.emit(projectID, "recurring", r)
	return r, nil
}

func (t *Team) UpdateRecurring(id int64, in RecurringInput) (store.RecurringTask, error) {
	t.work.Lock()
	defer t.work.Unlock()
	return t.updateRecurring(id, in)
}

// updateRecurring: like UpdateRecurring, with t.work held (CreatedBy from in is ignored)
func (t *Team) updateRecurring(id int64, in RecurringInput) (store.RecurringTask, error) {
	if err := in.clean(); err != nil {
		return store.RecurringTask{}, err
	}
	r, err := t.st.GetRecurring(id)
	if err != nil {
		return store.RecurringTask{}, err
	}
	who, err := t.checkRecurring(r.ProjectID, in, in.Enabled)
	if err != nil {
		return store.RecurringTask{}, err
	}
	// the schedule is recomputed only when it changed or the task is restarted
	if in.Schedule != r.Schedule || (in.Enabled && !r.Enabled) {
		r.NextRunAt = in.Schedule.Next(t.now())
		r.LastNote = "" // the old note is no longer valid after rescheduling
	}
	r.Title, r.Description, r.AssigneeID, r.Schedule, r.AutoAccept, r.Enabled = in.Title, in.Description, who, in.Schedule, in.AutoAccept, in.Enabled
	if err := t.st.SaveRecurring(&r); err != nil {
		return store.RecurringTask{}, err
	}
	t.emit(r.ProjectID, "recurring", r)
	return r, nil
}

func (t *Team) DeleteRecurring(id int64) error {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetRecurring(id)
	if err != nil {
		return err
	}
	return t.deleteRecurring(r)
}

// deleteRecurring: deletes the task (the created tasks remain), with t.work held
func (t *Team) deleteRecurring(r store.RecurringTask) error {
	if err := t.st.DeleteRecurring(r.ID); err != nil {
		return err
	}
	t.emit(r.ProjectID, "recurring", r)
	return nil
}

// RunDue creates the tasks of the recurring entries whose time has come. An error on one
// entry is logged and does not stop the others.
func (t *Team) RunDue(now time.Time) error {
	due, err := t.st.DueRecurring(now)
	if err != nil {
		return err
	}
	for _, r := range due {
		if err := t.runRecurring(r.ID, now, true); err != nil {
			log.Printf("recurring %d: %v", r.ID, err)
		}
	}
	return nil
}

// RunRecurringNow immediately creates a task (the Run now button), without moving the schedule.
func (t *Team) RunRecurringNow(id int64) (store.Task, error) {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetRecurring(id)
	if err != nil {
		return store.Task{}, err
	}
	if open, ok := t.openOccurrence(r); ok {
		return store.Task{}, RecurringError(open.Ref() + " is still open")
	}
	if r.AssigneeID == nil {
		stages, err := t.st.ListStages(r.ProjectID)
		if err != nil {
			return store.Task{}, err
		}
		if len(stages) == 0 {
			return store.Task{}, RecurringError("choose an agent first: the recurring task has no assignee")
		}
	}
	task, err := t.userCreateTask(r.ProjectID, r.Title, r.Description, derefID(r.AssigneeID), taskOrigin{recurring: &r})
	if err != nil {
		return store.Task{}, err
	}
	r.LastTaskID, r.LastNote = &task.ID, ""
	if err := t.st.SaveRecurring(&r); err != nil {
		return store.Task{}, err
	}
	t.emit(r.ProjectID, "recurring", r)
	return task, nil
}

// runRecurring does a scheduled run. It rereads the entry under t.work: an edit
// made between DueRecurring and here wins. Creation errors end up in the note.
func (t *Team) runRecurring(id int64, now time.Time, scheduled bool) error {
	t.work.Lock()
	defer t.work.Unlock()
	r, err := t.st.GetRecurring(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil // deleted in the meantime
	}
	if err != nil {
		return err
	}
	if scheduled && (!r.Enabled || r.NextRunAt.After(now)) {
		return nil // stopped or rescheduled in the meantime
	}
	hhmm := now.In(time.Local).Format("15:04")
	switch open, busy := t.openOccurrence(r); {
	case busy:
		r.LastNote = fmt.Sprintf("Skipped at %s: %s still open", hhmm, open.Ref())
	default:
		stages, err := t.st.ListStages(r.ProjectID)
		if err != nil {
			return err
		}
		if r.AssigneeID == nil && len(stages) == 0 {
			r.Enabled, r.LastNote = false, "Turned off: choose an agent (no assignee and the project has no stages)"
			break
		}
		task, err := t.userCreateTask(r.ProjectID, r.Title, r.Description, derefID(r.AssigneeID), taskOrigin{recurring: &r})
		if err != nil {
			r.LastNote = "Could not create the task: " + strings.TrimSuffix(err.Error(), ".")
		} else {
			r.LastTaskID, r.LastNote = &task.ID, ""
		}
	}
	r.LastRunAt = &now
	r.NextRunAt = r.Schedule.Next(now)
	if err := t.st.SaveRecurring(&r); err != nil {
		return err
	}
	t.emit(r.ProjectID, "recurring", r)
	return nil
}

// openOccurrence: the entry's last created task, if it exists and is not Done.
func (t *Team) openOccurrence(r store.RecurringTask) (store.Task, bool) {
	if r.LastTaskID == nil {
		return store.Task{}, false
	}
	task, err := t.st.GetTask(*r.LastTaskID)
	if err != nil {
		return store.Task{}, false // deleted: it does not block
	}
	return task, task.Status != store.StatusDone && task.Status != store.StatusArchived
}

func derefID(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
