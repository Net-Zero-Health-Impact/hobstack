package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The review stages of a task that is in Review.
const (
	StageNone     = ""
	StageReviewer = "reviewer"
	StageLead     = "lead"
)

const (
	StatusQueued     = "queued"
	StatusInProgress = "in_progress"
	StatusReview     = "review"
	StatusDone       = "done"
	StatusBlocked    = "blocked"
	StatusArchived   = "archived" // deleted by the user (Restore brings it back)
)

type Task struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"projectId"`
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	AssigneeID  int64     `json:"assigneeId"`
	Status      string    `json:"status"`
	Result      string    `json:"result"`
	Feedback    string    `json:"feedback"`
	SendBacks   int       `json:"sendBacks"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`

	CreatorID    *int64 `json:"creatorId"`    // the lead who decides; nil for tasks whose creator was deleted
	ParentTaskID *int64 `json:"parentTaskId"` // the task it was split from
	ReviewStage  string `json:"reviewStage"`  // "", "reviewer", "lead"
	StageID      *int64 `json:"stageId"`      // the current stage (own column); nil = no stages or after the last
	ByUser       bool   `json:"byUser"`       // created by the user from the board: the user decides at the end
	Escalated    bool   `json:"escalated"`    // the root gave the blocked task one more attempt (autonomous mode)
	// ViaStages: the task went through stages; send back returns it to a stage. A set StageID makes it true on save.
	ViaStages bool `json:"viaStages"`

	// NudgedAt: when the stuck-task detector last pushed it;
	// nil = not pushed since the last state change.
	NudgedAt *time.Time `json:"nudgedAt"`

	RecurringID *int64 `json:"recurringId"` // the recurring task that created it; nil = created otherwise or the task was deleted
	AutoAccept  bool   `json:"autoAccept"`  // at the end it moves to Done by itself, instead of waiting for the user

	RequestID *int64 `json:"requestId"` // the work request from another project that created it; nil = otherwise

	// ThreadID: the task that started the line of work (the root of its tree), for
	// follow-ups created with continues. Display only: the board groups them; nil = no thread.
	ThreadID *int64 `json:"threadId"`

	// Archiving (Delete from the board): the previous status, when and the deleted group (the task the user pressed).
	ArchivedFrom string     `json:"archivedFrom"`
	ArchivedAt   *time.Time `json:"archivedAt"`
	ArchivedRoot *int64     `json:"archivedRoot"`

	// Stopped: the user stopped the task (Stop on the card / in the modal); it stays in Queued and
	// the scheduler no longer starts it until Resume. SaveTask clears it when the task leaves Queued.
	Stopped bool `json:"stopped"`
}

// Ref is the displayed form of the task: T-3.
func (t Task) Ref() string { return fmt.Sprintf("T-%d", t.Number) }

const taskCols = `id, project_id, number, title, description, assignee_id, status, result, feedback, send_backs, created_at, updated_at, creator_id, parent_task_id, review_stage, stage_id, by_user, nudged_at, escalated, recurring_id, auto_accept, request_id, thread_id, archived_from, archived_at, archived_root, via_stages, stopped`

func scanTask(sc scanner) (Task, error) { return scanTaskWith(sc) }

// scanTaskWith: like scanTask, plus extra columns (e.g. a COUNT) at the end of the query.
func scanTaskWith(sc scanner, extra ...any) (Task, error) {
	var t Task
	var created, updated string
	var nudged, archivedAt sql.NullString
	dest := []any{&t.ID, &t.ProjectID, &t.Number, &t.Title, &t.Description, &t.AssigneeID,
		&t.Status, &t.Result, &t.Feedback, &t.SendBacks, &created, &updated,
		&t.CreatorID, &t.ParentTaskID, &t.ReviewStage, &t.StageID, &t.ByUser, &nudged, &t.Escalated,
		&t.RecurringID, &t.AutoAccept, &t.RequestID, &t.ThreadID,
		&t.ArchivedFrom, &archivedAt, &t.ArchivedRoot, &t.ViaStages, &t.Stopped}
	err := sc.Scan(append(dest, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
	if nudged.Valid {
		at := parseTime(nudged.String)
		t.NudgedAt = &at
	}
	if archivedAt.Valid {
		at := parseTime(archivedAt.String)
		t.ArchivedAt = &at
	}
	return t, nil
}

// CreateTask adds a task in Queued, with the project's next number (T-1, T-2...).
func (s *Store) CreateTask(t *Task) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM tasks WHERE project_id = ?`, t.ProjectID).Scan(&t.Number); err != nil {
		return err
	}
	ts := now()
	t.Status = StatusQueued
	t.ReviewStage = StageNone
	t.ViaStages = t.ViaStages || t.StageID != nil
	res, err := tx.Exec(`INSERT INTO tasks (project_id, number, title, description, assignee_id, status, creator_id, parent_task_id, stage_id, by_user, recurring_id, auto_accept, request_id, thread_id, via_stages, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.ProjectID, t.Number, t.Title, t.Description, t.AssigneeID, t.Status,
		nullPtr(t.CreatorID), nullPtr(t.ParentTaskID), nullPtr(t.StageID), t.ByUser, nullPtr(t.RecurringID), t.AutoAccept, nullPtr(t.RequestID), nullPtr(t.ThreadID), t.ViaStages, ts, ts)
	if err != nil {
		return err
	}
	if t.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	t.CreatedAt, t.UpdatedAt = parseTime(ts), parseTime(ts)
	return tx.Commit()
}

func (s *Store) GetTask(id int64) (Task, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
}

func (s *Store) GetTaskByNumber(projectID int64, n int) (Task, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE project_id = ? AND number = ?`, projectID, n))
}

// ListTasks returns the project's tasks in number order.
func (s *Store) ListTasks(projectID int64) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks WHERE project_id = ? AND status != 'archived' ORDER BY number`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTask saves a task's state: status, result, feedback, send-backs,
// the review stage, the assignee and the work stage (column). Any
// state change means activity, so it also clears nudged_at.
func (s *Store) SaveTask(t *Task) error {
	ts := now()
	t.ViaStages = t.ViaStages || t.StageID != nil
	t.Stopped = t.Stopped && t.Status == StatusQueued // stopped only makes sense in the queue
	err := mustAffect(s.db.Exec(`UPDATE tasks SET status = ?, result = ?, feedback = ?, send_backs = ?, review_stage = ?,
		assignee_id = ?, stage_id = ?, escalated = ?, via_stages = ?, stopped = ?, updated_at = ?, nudged_at = NULL
		WHERE id = ?`, t.Status, t.Result, t.Feedback, t.SendBacks, t.ReviewStage, t.AssigneeID, nullPtr(t.StageID), t.Escalated, t.ViaStages, t.Stopped, ts, t.ID))
	if err != nil {
		return err
	}
	t.UpdatedAt = parseTime(ts)
	t.NudgedAt = nil
	return nil
}

// SetTaskNudged records the moment the detector pushed the task.
// It does not touch updated_at: the push is not a state change.
func (s *Store) SetTaskNudged(id int64, at time.Time) error {
	return mustAffect(s.db.Exec(`UPDATE tasks SET nudged_at = ? WHERE id = ?`, at.UTC().Format(time.RFC3339Nano), id))
}

// Subtasks returns the tasks split from parentTaskID, in number order.
func (s *Store) Subtasks(parentTaskID int64) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks WHERE parent_task_id = ? AND status != 'archived' ORDER BY number`, parentTaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// notWaitingParent: a task with unfinished sub-tasks does not need a new
// run; the sub-lead keeps it in progress until all the sub-tasks are Done.
const notWaitingParent = ` AND NOT EXISTS (SELECT 1 FROM tasks sub WHERE sub.parent_task_id = tasks.id AND sub.status NOT IN ('done', 'archived'))`

// notWaitingAnswer: a task whose agent waits for the user's answer
// stays In progress; the answer puts it back in the queue.
const notWaitingAnswer = ` AND id NOT IN (SELECT task_id FROM questions WHERE status = 'open' AND task_id IS NOT NULL)` +
	` AND id NOT IN (SELECT task_id FROM access_requests WHERE dismissed = 0 AND kind <> 'mcp_auth' AND task_id IS NOT NULL)`

// RequeueInProgress moves the project's In progress tasks back to Queued
// (on Stop team: the processes were stopped, the work resumes later) and clears
// nudged_at, like any state change. Those that
// wait for sub-tasks, an answer or an approval from the user stay In progress.
// Returns the ids of the tasks actually moved (for the history).
func (s *Store) RequeueInProgress(projectID int64) ([]int64, error) {
	return s.queryIDs(`UPDATE tasks SET status = 'queued', updated_at = ?, nudged_at = NULL
		WHERE project_id = ? AND status = 'in_progress'`+notWaitingParent+notWaitingAnswer+` RETURNING id`, now(), projectID)
}

// RequeueAllInProgress does the same for all projects (at server start).
func (s *Store) RequeueAllInProgress() ([]int64, error) {
	return s.queryIDs(`UPDATE tasks SET status = 'queued', updated_at = ?, nudged_at = NULL
		WHERE status = 'in_progress'`+notWaitingParent+notWaitingAnswer+` RETURNING id`, now())
}

// queryIDs runs an UPDATE ... RETURNING id and collects the ids.
func (s *Store) queryIDs(q string, args ...any) ([]int64, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CountSelfStarted: tasks in progress (Queued / In progress) started by the agent with start_task (the
// self_started event). Those waiting for a decision (Review, Blocked) do not count: the agent cannot finish them.
func (s *Store) CountSelfStarted(agentID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM tasks t WHERE t.assignee_id = ? AND t.status IN ('queued', 'in_progress')
		AND EXISTS (SELECT 1 FROM task_events e WHERE e.task_id = t.id AND e.kind = 'self_started')`, agentID).Scan(&n)
	return n, err
}

// DeleteNewTask deletes a just-created task completely, when the next step (e.g. moving the user's
// files) failed. Only for tasks with no other links; its rows (task_files,
// task_events) are deleted in cascade.
func (s *Store) DeleteNewTask(id int64) error {
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	return err
}
