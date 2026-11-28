package store

import "database/sql"

// TaskSession intoarce sesiunea Claude a agentului pe un task (gol = fara rand).
func (s *Store) TaskSession(taskID, agentID int64) (sessionID, hash string, err error) {
	err = s.db.QueryRow(`SELECT session_id, prompt_hash FROM task_sessions WHERE task_id = ? AND agent_id = ?`, taskID, agentID).
		Scan(&sessionID, &hash)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return sessionID, hash, err
}

func (s *Store) SetTaskSession(taskID, agentID int64, sessionID, hash string) error {
	_, err := s.db.Exec(`INSERT INTO task_sessions (task_id, agent_id, session_id, prompt_hash) VALUES (?, ?, ?, ?)
		ON CONFLICT (task_id, agent_id) DO UPDATE SET session_id = excluded.session_id, prompt_hash = excluded.prompt_hash`,
		taskID, agentID, sessionID, hash)
	return err
}

// SetRunContext retine cat context a folosit run-ul (tokeni) si cat are fereastra modelului.
func (s *Store) SetRunContext(runID string, tokens, window int64) error {
	return mustAffect(s.db.Exec(`UPDATE runs SET context_tokens = ?, context_window = ? WHERE id = ?`, tokens, window, runID))
}

// SetAgentContext retine contextul sesiunii de chat a agentului.
func (s *Store) SetAgentContext(agentID, tokens, window int64) error {
	return mustAffect(s.db.Exec(`UPDATE agents SET context_tokens = ?, context_window = ? WHERE id = ?`, tokens, window, agentID))
}

func (s *Store) SetHandoverDue(agentID int64, due bool) error {
	return mustAffect(s.db.Exec(`UPDATE agents SET handover_due = ? WHERE id = ?`, due, agentID))
}

// ClearAgentSession sterge sesiunea de chat a agentului si contextul ei, fara sa ascunda
// istoricul (chat_from ramane, spre deosebire de New chat).
func (s *Store) ClearAgentSession(agentID int64) error {
	return mustAffect(s.db.Exec(`UPDATE agents SET session_id = '', prompt_hash = '', context_tokens = 0, context_window = 0,
		handover_due = 0 WHERE id = ?`, agentID))
}

// LastTaskRunContext intoarce contextul ultimului run terminat pe task (0 = necunoscut).
func (s *Store) LastTaskRunContext(taskID int64) (tokens, window int64, err error) {
	err = s.db.QueryRow(`SELECT context_tokens, context_window FROM runs
		WHERE task_id = ? AND ended_at IS NOT NULL AND context_tokens > 0
		ORDER BY started_at DESC, rowid DESC LIMIT 1`, taskID).Scan(&tokens, &window)
	if err == sql.ErrNoRows {
		return 0, 0, nil
	}
	return tokens, window, err
}

// TaskHasFinishedRuns: task-ul are deja run-uri terminate (orice status in afara de running).
func (s *Store) TaskHasFinishedRuns(taskID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM runs WHERE task_id = ? AND status != 'running')`, taskID).Scan(&n)
	return n == 1, err
}

// TaskHasSessions: exista macar o sesiune salvata pe task (a oricarui agent).
func (s *Store) TaskHasSessions(taskID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM task_sessions WHERE task_id = ?)`, taskID).Scan(&n)
	return n == 1, err
}

// RunContext intoarce contextul salvat pe un run (0 = necunoscut).
func (s *Store) RunContext(runID string) (tokens, window int64, err error) {
	err = s.db.QueryRow(`SELECT context_tokens, context_window FROM runs WHERE id = ?`, runID).Scan(&tokens, &window)
	if err == sql.ErrNoRows {
		return 0, 0, ErrNotFound
	}
	return tokens, window, err
}
