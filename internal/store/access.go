package store

import (
	"database/sql"
	"time"
)

// The kinds of an access request (access_requests.kind).
const (
	AccessTool    = ""        // a denied tool (Bash without Shell, WebFetch...): Enable Shell / packages
	AccessAsk     = "ask"     // a command on an Ask rule: the rule's prefix
	AccessCommand = "command" // a command outside the tools of an agent without Shell: computed prefix
)

// AccessRequest: an agent was denied a tool; repeated denials for the
// same (agent, tool) are gathered into a single open row, with count.
type AccessRequest struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"projectId"`
	AgentID   int64     `json:"agentId"`
	TaskID    *int64    `json:"taskId"` // last task where it was denied; nil = no task
	Tool      string    `json:"tool"`
	Detail    string    `json:"detail"` // short summary of the last attempt
	Prefix    string    `json:"prefix"` // the Ask rule's prefix (or the computed one); "" = tool request
	Kind      string    `json:"kind"`   // AccessTool / AccessAsk / AccessCommand
	Count     int       `json:"count"`
	Dismissed bool      `json:"dismissed"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

const accessCols = `id, project_id, agent_id, task_id, tool, detail, prefix, kind, count, dismissed, created_at, updated_at`

func scanAccessRequest(sc scanner) (AccessRequest, error) {
	var r AccessRequest
	var created, updated string
	err := sc.Scan(&r.ID, &r.ProjectID, &r.AgentID, &r.TaskID, &r.Tool, &r.Detail, &r.Prefix, &r.Kind, &r.Count, &r.Dismissed, &created, &updated)
	if err != nil {
		return AccessRequest{}, err
	}
	r.CreatedAt, r.UpdatedAt = parseTime(created), parseTime(updated)
	return r, nil
}

// RecordAccessDenial records a tool denial (prefix "") or a command denial on an Ask rule (the rule's prefix).
func (s *Store) RecordAccessDenial(projectID, agentID int64, taskID *int64, tool, detail, prefix string) error {
	kind := AccessTool
	if prefix != "" {
		kind = AccessAsk
	}
	return s.recordAccess(projectID, agentID, taskID, tool, detail, prefix, kind)
}

// RecordCommandRequest records a command denied to an agent without Shell, on the computed prefix.
func (s *Store) RecordCommandRequest(projectID, agentID int64, taskID *int64, detail, prefix string) error {
	return s.recordAccess(projectID, agentID, taskID, "Bash", detail, prefix, AccessCommand)
}

// recordAccess records a request. If the agent already has an open row for the same
// tool, prefix, kind and task (or also in chat), we merge it (count++, detail = the last one); for Skill also the same detail.
// The task is part of the key: the approval is given on the request's task.
func (s *Store) recordAccess(projectID, agentID int64, taskID *int64, tool, detail, prefix, kind string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ts := now()
	var id int64
	// Skill: one row per skill (the detail is only {"skill":"<name>"}), so each has its own button
	err = tx.QueryRow(`SELECT id FROM access_requests WHERE agent_id = ? AND tool = ? AND prefix = ? AND kind = ? AND task_id IS ? AND dismissed = 0
		AND (tool <> 'Skill' OR detail = ?)`,
		agentID, tool, prefix, kind, nullPtr(taskID), detail).Scan(&id)
	switch {
	case err == nil:
		if _, err := tx.Exec(`UPDATE access_requests SET count = count + 1, detail = ?, updated_at = ? WHERE id = ?`,
			detail, ts, id); err != nil {
			return err
		}
	case err == sql.ErrNoRows:
		if _, err := tx.Exec(`INSERT INTO access_requests (project_id, agent_id, task_id, tool, detail, prefix, kind, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, projectID, agentID, nullPtr(taskID), tool, detail, prefix, kind, ts, ts); err != nil {
			return err
		}
	default:
		return err
	}
	return tx.Commit()
}

// ListOpenAccessRequests returns the project's unresolved requests, in id order.
func (s *Store) ListOpenAccessRequests(projectID int64) ([]AccessRequest, error) {
	rows, err := s.db.Query(`SELECT `+accessCols+` FROM access_requests WHERE project_id = ? AND dismissed = 0 ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AccessRequest{}
	for rows.Next() {
		r, err := scanAccessRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetAccessRequest returns sql.ErrNoRows if the request does not exist.
func (s *Store) GetAccessRequest(id int64) (AccessRequest, error) {
	return scanAccessRequest(s.db.QueryRow(`SELECT `+accessCols+` FROM access_requests WHERE id = ?`, id))
}

// DismissAccessRequest closes the request; a new denial will make a new row.
func (s *Store) DismissAccessRequest(id int64) error {
	_, err := s.db.Exec(`UPDATE access_requests SET dismissed = 1 WHERE id = ?`, id)
	return err
}

func (s *Store) CountOpenAccessRequests(projectID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM access_requests WHERE project_id = ? AND dismissed = 0`, projectID).Scan(&n)
	return n, err
}

// HasOpenAccessRequest says whether the agent is waiting for an approval on the task (taskID 0 = in chat).
// A sign-in card (mcp_auth) does not count: the task goes on without that server.
func (s *Store) HasOpenAccessRequest(agentID, taskID int64) (bool, error) {
	var tid any // NULL for chat
	if taskID != 0 {
		tid = taskID
	}
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM access_requests WHERE agent_id = ? AND task_id IS ? AND dismissed = 0 AND kind <> ?)`,
		agentID, tid, AccessMCPAuth).Scan(&ok)
	return ok, err
}

// DismissShellRequests closes the agent's Bash tool and command requests (after Enable Shell they no longer matter).
// DismissToolRequests closes the agent's open tool requests (kind AccessTool) for any of the tools.
func (s *Store) DismissToolRequests(agentID int64, tools []string) error {
	for _, tool := range tools {
		if _, err := s.db.Exec(`UPDATE access_requests SET dismissed = 1 WHERE agent_id = ? AND tool = ? AND kind = ? AND dismissed = 0`,
			agentID, tool, AccessTool); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DismissShellRequests(agentID int64) error {
	_, err := s.db.Exec(`UPDATE access_requests SET dismissed = 1 WHERE agent_id = ? AND tool = 'Bash' AND kind IN (?, ?) AND dismissed = 0`,
		agentID, AccessTool, AccessCommand)
	return err
}
