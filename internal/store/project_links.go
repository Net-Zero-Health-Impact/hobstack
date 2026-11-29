package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrSameProject: a project is not linked to itself.
var ErrSameProject = errors.New("a project cannot be linked with itself")

// LinkedProject is a linked project, as the agents and the UI see it.
type LinkedProject struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Goal string `json:"goal"`
}

// linkPair orders the pair: in the table project_a is always the smaller id.
func linkPair(a, b int64) (int64, int64) {
	if a > b {
		return b, a
	}
	return a, b
}

// LinkProjects links two projects (undirected). ErrConflict if they are already linked.
func (s *Store) LinkProjects(a, b int64) error {
	if a == b {
		return ErrSameProject
	}
	x, y := linkPair(a, b)
	_, err := s.db.Exec(`INSERT INTO project_links (project_a, project_b, created_at) VALUES (?, ?, ?)`, x, y, now())
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

// UnlinkProjects deletes the link. ErrNotFound if it does not exist.
func (s *Store) UnlinkProjects(a, b int64) error {
	x, y := linkPair(a, b)
	return mustAffect(s.db.Exec(`DELETE FROM project_links WHERE project_a = ? AND project_b = ?`, x, y))
}

// AreLinked: the two projects are linked.
func (s *Store) AreLinked(a, b int64) (bool, error) {
	x, y := linkPair(a, b)
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM project_links WHERE project_a = ? AND project_b = ?`, x, y).Scan(&n)
	return n > 0, err
}

// LinkedProjects returns the projects linked to projectID, by name.
func (s *Store) LinkedProjects(projectID int64) ([]LinkedProject, error) {
	rows, err := s.db.Query(`SELECT p.id, p.name, p.goal FROM projects p JOIN project_links l
		ON (l.project_a = ? AND p.id = l.project_b) OR (l.project_b = ? AND p.id = l.project_a)
		ORDER BY p.name COLLATE NOCASE, p.id`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedProject{}
	for rows.Next() {
		var l LinkedProject
		if err := rows.Scan(&l.ID, &l.Name, &l.Goal); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// The types and states of a request between projects.
const (
	RequestQuestion = "question"
	RequestWork     = "work"

	ReqOpen      = "open"     // question without an answer
	ReqAnswered  = "answered" // question with an answer
	ReqClosed    = "closed"   // closed without an answer (the link or the project is gone)
	ReqPending   = "pending"  // work request waiting for approval
	ReqApproved  = "approved" // work request with a task in the target project
	ReqDone      = "done"     // work request delivered
	ReqDismissed = "dismissed"
)

// ProjectRequest is a question or a work request from an agent to a linked project.
type ProjectRequest struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	FromProject int64      `json:"fromProject"`
	FromAgent   *int64     `json:"fromAgent"` // nil = the agent was deleted
	FromTask    *int64     `json:"fromTask"`  // the task of the run that asked; nil = no task
	ToProject   int64      `json:"toProject"`
	Title       string     `json:"title"` // work only
	Text        string     `json:"text"`  // the question or the description
	Status      string     `json:"status"`
	Answer      string     `json:"answer"` // the answer or the report
	ToTask      *int64     `json:"toTask"` // the task created in the target project
	CreatedAt   time.Time  `json:"createdAt"`
	ClosedAt    *time.Time `json:"closedAt"`
}

// Ref: Q-7 for questions, W-7 for work requests.
func (r ProjectRequest) Ref() string {
	if r.Kind == RequestWork {
		return fmt.Sprintf("W-%d", r.ID)
	}
	return fmt.Sprintf("Q-%d", r.ID)
}

const projectRequestCols = `id, kind, from_project, from_agent, from_task, to_project, title, text, status, answer, to_task, created_at, closed_at`

func scanProjectRequest(sc scanner) (ProjectRequest, error) {
	var r ProjectRequest
	var created string
	var closed sql.NullString
	err := sc.Scan(&r.ID, &r.Kind, &r.FromProject, &r.FromAgent, &r.FromTask, &r.ToProject, &r.Title, &r.Text,
		&r.Status, &r.Answer, &r.ToTask, &created, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectRequest{}, ErrNotFound
	}
	if err != nil {
		return ProjectRequest{}, err
	}
	r.CreatedAt = parseTime(created)
	if closed.Valid {
		t := parseTime(closed.String)
		r.ClosedAt = &t
	}
	return r, nil
}

func (s *Store) queryProjectRequests(where string, args ...any) ([]ProjectRequest, error) {
	rows, err := s.db.Query(`SELECT `+projectRequestCols+` FROM project_requests WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectRequest{}
	for rows.Next() {
		r, err := scanProjectRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddProjectRequest saves a request; the status (open or pending) is given by the caller.
func (s *Store) AddProjectRequest(r *ProjectRequest) error {
	created := now()
	res, err := s.db.Exec(`INSERT INTO project_requests (kind, from_project, from_agent, from_task, to_project, title, text, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Kind, r.FromProject, nullPtr(r.FromAgent), nullPtr(r.FromTask), r.ToProject,
		r.Title, r.Text, r.Status, created)
	if err != nil {
		return err
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	r.CreatedAt = parseTime(created)
	return nil
}

func (s *Store) GetProjectRequest(id int64) (ProjectRequest, error) {
	return scanProjectRequest(s.db.QueryRow(`SELECT `+projectRequestCols+` FROM project_requests WHERE id = ?`, id))
}

// TransitionProjectRequest moves the request from state from to to. An empty answer
// keeps the answer, a nil toTask keeps the task. The final states get
// closed_at. From another state: ErrConflict; nonexistent request: ErrNotFound.
func (s *Store) TransitionProjectRequest(id int64, from, to, answer string, toTask *int64) error {
	var closed any
	switch to {
	case ReqAnswered, ReqClosed, ReqDone, ReqDismissed:
		closed = now()
	}
	res, err := s.db.Exec(`UPDATE project_requests SET status = ?,
		answer = CASE WHEN ? = '' THEN answer ELSE ? END,
		to_task = COALESCE(?, to_task),
		closed_at = COALESCE(?, closed_at)
		WHERE id = ? AND status = ?`, to, answer, answer, nullPtr(toTask), closed, id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := s.GetProjectRequest(id); err != nil {
		return err
	}
	return ErrConflict
}

// ListPendingWork: the work requests waiting for approval, to the project.
func (s *Store) ListPendingWork(toProject int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`to_project = ? AND kind = 'work' AND status = 'pending'`, toProject)
}

func (s *Store) CountPendingWork(toProject int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM project_requests WHERE to_project = ? AND kind = 'work' AND status = 'pending'`, toProject).Scan(&n)
	return n, err
}

// OpenQuestionsFrom: the unanswered questions sent by the agent to other projects, in id order.
func (s *Store) OpenQuestionsFrom(agentID int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`from_agent = ? AND kind = 'question' AND status = 'open'`, agentID)
}

// OpenRequestsBetween: the open questions and unapproved requests between two projects, in both directions.
func (s *Store) OpenRequestsBetween(a, b int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`status IN ('open', 'pending') AND
		((from_project = ? AND to_project = ?) OR (from_project = ? AND to_project = ?))`, a, b, b, a)
}

// OpenRequestsTo: the requests to the project that still wait for something (an answer, approval or delivery).
func (s *Store) OpenRequestsTo(projectID int64) ([]ProjectRequest, error) {
	return s.queryProjectRequests(`to_project = ? AND status IN ('open', 'pending', 'approved')`, projectID)
}

// LinkTrafficRow: the requests from one project to another (for the project map).
type LinkTrafficRow struct {
	FromProject, ToProject int64
	FromName, ToName       string
	Questions, Work        int
	Recent                 []string // the 3 newest: the title of a work request or the question, max 80 characters
}

// LinkTraffic returns, for each direction (from, to) that touches projectID, how many questions and work
// requests went that way and the newest ones; ordered by the other project's name, from projectID first.
func (s *Store) LinkTraffic(projectID int64) ([]LinkTrafficRow, error) {
	rows, err := s.db.Query(`SELECT r.from_project, r.to_project, pf.name, pt.name, r.kind, r.title, r.text
		FROM project_requests r JOIN projects pf ON pf.id = r.from_project JOIN projects pt ON pt.id = r.to_project
		WHERE r.from_project = ? OR r.to_project = ? ORDER BY r.id DESC`, projectID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type pair struct{ from, to int64 }
	byPair := map[pair]*LinkTrafficRow{}
	for rows.Next() {
		var p pair
		var fromName, toName, kind, title, text string
		if err := rows.Scan(&p.from, &p.to, &fromName, &toName, &kind, &title, &text); err != nil {
			return nil, err
		}
		row := byPair[p]
		if row == nil {
			row = &LinkTrafficRow{FromProject: p.from, ToProject: p.to, FromName: fromName, ToName: toName}
			byPair[p] = row
		}
		if kind == RequestWork {
			row.Work++
		} else {
			row.Questions++
		}
		if len(row.Recent) < 3 {
			line := strings.TrimSpace(title)
			if line == "" {
				line = strings.TrimSpace(text)
			}
			line, _, _ = strings.Cut(line, "\n")
			if r := []rune(line); len(r) > 80 {
				line = string(r[:79]) + "…"
			}
			row.Recent = append(row.Recent, line)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]LinkTrafficRow, 0, len(byPair))
	for _, r := range byPair {
		out = append(out, *r)
	}
	other := func(r LinkTrafficRow) string {
		if r.FromProject == projectID {
			return strings.ToLower(r.ToName)
		}
		return strings.ToLower(r.FromName)
	}
	sort.Slice(out, func(i, j int) bool {
		if oi, oj := other(out[i]), other(out[j]); oi != oj {
			return oi < oj
		}
		return out[i].FromProject == projectID
	})
	return out, nil
}
