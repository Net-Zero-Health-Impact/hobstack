package store

const (
	CmdAllow = "allow"
	CmdAsk   = "ask"
	CmdBlock = "block"
)

// CommandRule: a command prefix (e.g. "git push") and what happens to it.
type CommandRule struct {
	Prefix string `json:"prefix"`
	Mode   string `json:"mode"`
}

// DefaultCommandRules: what used to be blocked outright; three can be approved from Needs you.
var DefaultCommandRules = []CommandRule{
	{Prefix: "git push", Mode: CmdAsk},
	{Prefix: "rm -rf", Mode: CmdAsk},
	{Prefix: "brew install", Mode: CmdAsk},
	{Prefix: "sudo", Mode: CmdBlock},
}

// CommandRules returns the rules of a level (0 = global), by prefix; the list is always non-nil.
func (s *Store) CommandRules(projectID int64) ([]CommandRule, error) {
	rows, err := s.db.Query(`SELECT prefix, mode FROM command_rules WHERE project_id = ? ORDER BY prefix`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommandRule{}
	for rows.Next() {
		var r CommandRule
		if err := rows.Scan(&r.Prefix, &r.Mode); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetCommandRules replaces all the rules of the level in one transaction.
func (s *Store) SetCommandRules(projectID int64, rules []CommandRule) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM command_rules WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	ts := now()
	for _, r := range rules {
		if _, err := tx.Exec(`INSERT INTO command_rules (project_id, prefix, mode, updated_at) VALUES (?, ?, ?, ?)`,
			projectID, r.Prefix, r.Mode, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ResetGlobalCommandRules() error { return s.SetCommandRules(0, DefaultCommandRules) }

// AddCommandGrant allows the agent's prefix on a task (taskID nil = in chat, until New chat).
// The same grant twice does not make a new row.
func (s *Store) AddCommandGrant(projectID, agentID int64, taskID *int64, prefix string) error {
	_, err := s.db.Exec(`INSERT INTO command_grants (project_id, agent_id, task_id, prefix, created_at)
		SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS
		(SELECT 1 FROM command_grants WHERE agent_id = ? AND task_id IS ? AND prefix = ?)`,
		projectID, agentID, nullPtr(taskID), prefix, now(), agentID, nullPtr(taskID), prefix)
	return err
}

// CommandGrants returns the prefixes allowed to the agent for a run on the given task
// (taskID 0 = a run without a task, i.e. the chat grants). Not consumed: they last as long as the task.
func (s *Store) CommandGrants(agentID, taskID int64) ([]string, error) {
	var tid any // NULL for chat
	if taskID != 0 {
		tid = taskID
	}
	rows, err := s.db.Query(`SELECT DISTINCT prefix FROM command_grants WHERE agent_id = ? AND task_id IS ? ORDER BY prefix`,
		agentID, tid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
