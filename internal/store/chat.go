package store

import (
	"database/sql"
	"errors"
)

// StartNewChat starts a new chat with the agent: deletes the Claude session (the next
// run starts a new session), writes the text note in the thread and moves the start of the
// chat to it. The old messages stay saved (ListMessages returns them all).
func (s *Store) StartNewChat(agentID int64, text string) (Message, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()

	var projectID int64
	if err := tx.QueryRow(`SELECT project_id FROM agents WHERE id = ?`, agentID).Scan(&projectID); err != nil {
		return Message{}, notFound(err)
	}
	id, ts, err := newChatTx(tx, projectID, agentID, text)
	if err != nil {
		return Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, err
	}
	return Message{ID: id, ProjectID: projectID, AgentID: agentID, Kind: KindEvent, Text: text,
		Delivered: true, CreatedAt: parseTime(ts), Attachments: []Attachment{}}, nil
}

// newChatTx writes the note in the agent's thread, deletes its Claude session and moves the start of the
// chat to the note (in the given transaction). Returns the note's id and its moment.
func newChatTx(tx *sql.Tx, projectID, agentID int64, text string) (int64, string, error) {
	ts := now()
	res, err := tx.Exec(`INSERT INTO messages (project_id, agent_id, kind, author, text, run_id, delivered, created_at)
		VALUES (?, ?, ?, '', ?, NULL, 1, ?)`, projectID, agentID, KindEvent, text, ts)
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", err
	}
	if _, err := tx.Exec(`UPDATE agents SET session_id = '', prompt_hash = '', context_tokens = 0, context_window = 0, handover_due = 0, chat_from = ? WHERE id = ?`, id, agentID); err != nil {
		return 0, "", err
	}
	// chat grants last until New chat (and until the account changes, which resets the sessions)
	if _, err := tx.Exec(`DELETE FROM command_grants WHERE agent_id = ? AND task_id IS NULL`, agentID); err != nil {
		return 0, "", err
	}
	return id, ts, nil
}

// ListChat returns the agent's current chat: the messages from the last "New chat"
// onward, plus those not yet delivered (the agent gets them anyway). earlier = how many
// older messages are hidden.
func (s *Store) ListChat(agentID int64) (msgs []Message, earlier int, err error) {
	var from int64
	if err := s.db.QueryRow(`SELECT chat_from FROM agents WHERE id = ?`, agentID).Scan(&from); err != nil {
		return nil, 0, notFound(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE agent_id = ? AND id < ? AND delivered = 1`,
		agentID, from).Scan(&earlier); err != nil {
		return nil, 0, err
	}
	msgs, err = s.queryMessages(`agent_id = ? AND (id >= ? OR delivered = 0)`, agentID, from)
	return msgs, earlier, err
}

// notFound turns "no rows" into ErrNotFound (the API answers 404).
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
