package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// The project map: named Mermaid diagrams drawn by the cartographer (internal/cartograph).

// MaxDiagrams: how many diagrams a project can have.
const MaxDiagrams = 12

var ErrTooManyDiagrams = errors.New("a project can have at most 12 diagrams; replace or delete one")

// DiagramNode links a node of the diagram to a file: Folder is a folder id (of the project or of a linked project).
type DiagramNode struct {
	ID     string `json:"id"`
	Folder int64  `json:"folder"`
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
}

type Diagram struct {
	ID        int64         `json:"id"`
	ProjectID int64         `json:"projectId"`
	Key       string        `json:"key"`
	Title     string        `json:"title"`
	Mermaid   string        `json:"mermaid"`
	Notes     string        `json:"notes"`
	Nodes     []DiagramNode `json:"nodes"`
	Position  int           `json:"position"`
	CreatedAt time.Time     `json:"createdAt"`
	UpdatedAt time.Time     `json:"updatedAt"`
}

// ProjectMap is the state of the project's last map run.
type ProjectMap struct {
	ProjectID int64      `json:"projectId"`
	DrawnAt   *time.Time `json:"drawnAt"` // nil = never drawn as a full map
	Model     string     `json:"model"`
	CostUSD   float64    `json:"costUsd"`
	LastError string     `json:"lastError"`
}

// SaveDiagram creates or replaces the diagram with the same key; a new key goes at the end.
func (s *Store) SaveDiagram(d Diagram) (Diagram, error) {
	if d.Nodes == nil {
		d.Nodes = []DiagramNode{}
	}
	nodes, err := json.Marshal(d.Nodes)
	if err != nil {
		return Diagram{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return Diagram{}, err
	}
	defer tx.Rollback()
	ts := now()
	res, err := tx.Exec(`UPDATE project_diagrams SET title = ?, mermaid = ?, notes = ?, nodes = ?, updated_at = ?
		WHERE project_id = ? AND key = ?`, d.Title, d.Mermaid, d.Notes, string(nodes), ts, d.ProjectID, d.Key)
	if err != nil {
		return Diagram{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var count, pos int
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(MAX(position), -1) + 1 FROM project_diagrams WHERE project_id = ?`,
			d.ProjectID).Scan(&count, &pos); err != nil {
			return Diagram{}, err
		}
		if count >= MaxDiagrams {
			return Diagram{}, ErrTooManyDiagrams
		}
		if _, err := tx.Exec(`INSERT INTO project_diagrams (project_id, key, title, mermaid, notes, nodes, position, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.ProjectID, d.Key, d.Title, d.Mermaid, d.Notes, string(nodes), pos, ts, ts); err != nil {
			return Diagram{}, err
		}
	}
	out, err := getDiagram(tx, d.ProjectID, d.Key)
	if err != nil {
		return Diagram{}, err
	}
	return out, tx.Commit()
}

const diagramCols = `id, project_id, key, title, mermaid, notes, nodes, position, created_at, updated_at`

func scanDiagram(sc interface{ Scan(...any) error }) (Diagram, error) {
	var d Diagram
	var nodes, created, updated string
	if err := sc.Scan(&d.ID, &d.ProjectID, &d.Key, &d.Title, &d.Mermaid, &d.Notes, &nodes, &d.Position, &created, &updated); err != nil {
		return Diagram{}, err
	}
	d.Nodes = []DiagramNode{}
	_ = json.Unmarshal([]byte(nodes), &d.Nodes) // a broken value = no clickable nodes
	d.CreatedAt, d.UpdatedAt = parseTime(created), parseTime(updated)
	return d, nil
}

func getDiagram(q queryer, projectID int64, key string) (Diagram, error) {
	d, err := scanDiagram(q.QueryRow(`SELECT `+diagramCols+` FROM project_diagrams WHERE project_id = ? AND key = ?`, projectID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return Diagram{}, ErrNotFound
	}
	return d, err
}

// DeleteDiagram deletes the diagram with the key; ErrNotFound if there is none.
func (s *Store) DeleteDiagram(projectID int64, key string) error {
	return mustAffect(s.db.Exec(`DELETE FROM project_diagrams WHERE project_id = ? AND key = ?`, projectID, key))
}

// ListDiagrams returns the project's diagrams in order; always non-nil.
func (s *Store) ListDiagrams(projectID int64) ([]Diagram, error) {
	rows, err := s.db.Query(`SELECT `+diagramCols+` FROM project_diagrams WHERE project_id = ? ORDER BY position, id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Diagram{}
	for rows.Next() {
		d, err := scanDiagram(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetProjectMap returns the state of the last map run (the zero value if there was none).
func (s *Store) GetProjectMap(projectID int64) (ProjectMap, error) {
	m := ProjectMap{ProjectID: projectID}
	var drawn sql.NullString
	err := s.db.QueryRow(`SELECT drawn_at, model, cost_usd, last_error FROM project_maps WHERE project_id = ?`, projectID).
		Scan(&drawn, &m.Model, &m.CostUSD, &m.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	if drawn.Valid {
		t := parseTime(drawn.String)
		m.DrawnAt = &t
	}
	return m, err
}

// RecordMapRun saves the end of a map run. A successful full run (full, errMsg empty) sets drawn_at.
func (s *Store) RecordMapRun(projectID int64, model string, cost float64, full bool, errMsg string) error {
	var drawn any
	if full && errMsg == "" {
		drawn = now()
	}
	_, err := s.db.Exec(`INSERT INTO project_maps (project_id, drawn_at, model, cost_usd, last_error) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (project_id) DO UPDATE SET drawn_at = COALESCE(excluded.drawn_at, drawn_at),
			model = excluded.model, cost_usd = excluded.cost_usd, last_error = excluded.last_error`,
		projectID, drawn, model, cost, errMsg)
	return err
}

// DiagramStaleness: for each diagram, how many tasks finished after it was drawn. A task counts if it is
// done now, changed files (task_changes) and its latest acceptance (accepted / user_accepted; old tasks
// without events: updated_at) is after the diagram's updated_at. The times are compared in Go: the
// RFC3339Nano strings do not sort correctly as text. A successful full map (drawn_at) confirms the diagrams
// it kept: when it is newer than a diagram's updated_at, the count starts from it.
func (s *Store) DiagramStaleness(projectID int64) (map[string]int, error) {
	diagrams, err := s.ListDiagrams(projectID)
	if err != nil {
		return nil, err
	}
	pm, err := s.GetProjectMap(projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT COALESCE((SELECT MAX(e.created_at) FROM task_events e
			WHERE e.task_id = t.id AND e.kind IN ('accepted', 'user_accepted')), t.updated_at)
		FROM tasks t WHERE t.project_id = ? AND t.status = ?
			AND EXISTS (SELECT 1 FROM task_changes c WHERE c.task_id = t.id)`, projectID, StatusDone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var done []time.Time
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		done = append(done, parseTime(at))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(diagrams))
	for _, d := range diagrams {
		since := d.UpdatedAt
		if pm.DrawnAt != nil && pm.DrawnAt.After(since) {
			since = *pm.DrawnAt
		}
		n := 0
		for _, at := range done {
			if at.After(since) {
				n++
			}
		}
		out[d.Key] = n
	}
	return out, nil
}
