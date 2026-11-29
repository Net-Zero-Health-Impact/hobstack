package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"time"
)

// Hunk is a diff block (the same fields as runner.Hunk).
type Hunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// TaskChange is a file change or a command of an agent, on a task.
type TaskChange struct {
	ID        int64
	TaskID    int64
	RunID     string
	AgentID   *int64
	AgentName string
	At        time.Time
	Kind      string // create, update, edit, command
	Tool      string
	Path      string
	Patch     []Hunk
	Command   string
	Truncated bool
	OK        bool // only for command: the command succeeded
}

// AddTaskChanges saves all the changes in a single transaction.
func (s *Store) AddTaskChanges(changes []TaskChange) error {
	if len(changes) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range changes {
		patch := ""
		if len(c.Patch) > 0 {
			b, err := json.Marshal(c.Patch)
			if err != nil {
				return err
			}
			patch = string(b)
		}
		at := c.At
		if at.IsZero() {
			at = time.Now()
		}
		var agent sql.NullInt64
		if c.AgentID != nil {
			agent = sql.NullInt64{Int64: *c.AgentID, Valid: true}
		}
		if _, err := tx.Exec(`INSERT INTO task_changes (task_id, run_id, agent_id, agent_name, created_at, kind, tool, path, patch, command, truncated, ok)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.TaskID, c.RunID, agent, c.AgentName, at.UTC().Format(time.RFC3339Nano), c.Kind, c.Tool, c.Path, patch, c.Command, c.Truncated, c.OK || c.Kind != "command"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListTaskChanges returns the task's changes in recording order; always non-nil.
func (s *Store) ListTaskChanges(taskID int64) ([]TaskChange, error) {
	rows, err := s.db.Query(`SELECT id, task_id, run_id, agent_id, agent_name, created_at, kind, tool, path, patch, command, truncated, ok
		FROM task_changes WHERE task_id = ? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskChange{}
	for rows.Next() {
		var c TaskChange
		var agent sql.NullInt64
		var at, patch string
		if err := rows.Scan(&c.ID, &c.TaskID, &c.RunID, &agent, &c.AgentName, &at, &c.Kind, &c.Tool, &c.Path, &patch, &c.Command, &c.Truncated, &c.OK); err != nil {
			return nil, err
		}
		if agent.Valid {
			id := agent.Int64
			c.AgentID = &id
		}
		c.At = parseTime(at)
		if patch != "" {
			if err := json.Unmarshal([]byte(patch), &c.Patch); err != nil {
				return nil, err
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CountChangedFiles returns, per task of the project, the number of distinct paths
// changed (commands do not count). Tasks without changes are missing.
func (s *Store) CountChangedFiles(projectID int64) (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT c.task_id, COUNT(DISTINCT c.path) FROM task_changes c
		JOIN tasks t ON t.id = c.task_id
		WHERE t.project_id = ? AND c.kind != 'command' GROUP BY c.task_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// CountTaskChanges returns the number of the task's task_changes rows (cheap, without patches).
func (s *Store) CountTaskChanges(taskID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM task_changes WHERE task_id = ?`, taskID).Scan(&n)
	return n, err
}

// AgentCreatedPaths: the paths of the files created by the agent (Write on a new file or a new file through shell,
// kind create), across all its tasks, with "/" as separator. Relative to the agent's folder when inside it.
func (s *Store) AgentCreatedPaths(agentID int64) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT DISTINCT path FROM task_changes WHERE agent_id = ? AND kind = 'create' AND path != ''`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[filepath.ToSlash(p)] = true
	}
	return out, rows.Err()
}

// AgentMkdirCommands: the agent's commands that contain mkdir (an empty folder is its own only if it created it).
func (s *Store) AgentMkdirCommands(agentID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT command FROM task_changes WHERE agent_id = ? AND kind = 'command' AND command LIKE '%mkdir%'`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
