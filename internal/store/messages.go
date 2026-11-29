package store

import (
	"database/sql"
	"time"
)

const (
	KindMsg    = "msg"   // message written by the user or by an agent
	KindEvent  = "event" // informational row: "created T-4 for Rook"
	AuthorUser = "user"
)

// Message is a row in an agent's thread. Delivered=false means that
// the agent has not received it yet; it receives it on its next run.
type Message struct {
	ID        int64     `json:"id"`
	ProjectID int64     `json:"projectId"`
	AgentID   int64     `json:"agentId"`
	Kind      string    `json:"kind"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	RunID     string    `json:"runId"`
	Delivered bool      `json:"delivered"`
	Reply     bool      `json:"reply"` // answer to an ask_user question, not a chat request
	CreatedAt time.Time `json:"createdAt"`

	RequestID   *int64       `json:"requestId"`   // note with a question received from another project (anti-loop); nil = otherwise
	TaskID      *int64       `json:"taskId"`      // note for the run on this task (answer, approval); nil = chat
	Attachments []Attachment `json:"attachments"` // always non-nil
}

const messageCols = `id, project_id, agent_id, kind, author, text, run_id, delivered, reply, created_at, request_id, task_id`

func scanMessage(sc scanner) (Message, error) {
	var m Message
	var run sql.NullString
	var created string
	if err := sc.Scan(&m.ID, &m.ProjectID, &m.AgentID, &m.Kind, &m.Author, &m.Text, &run, &m.Delivered, &m.Reply, &created, &m.RequestID, &m.TaskID); err != nil {
		return Message{}, err
	}
	m.RunID = run.String
	m.CreatedAt = parseTime(created)
	m.Attachments = []Attachment{}
	return m, nil
}

func (s *Store) AddMessage(m *Message) error {
	ts := now()
	var run any
	if m.RunID != "" {
		run = m.RunID
	}
	res, err := s.db.Exec(`INSERT INTO messages (project_id, agent_id, kind, author, text, run_id, delivered, reply, request_id, task_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.ProjectID, m.AgentID, m.Kind, m.Author, m.Text, run, m.Delivered, m.Reply, nullPtr(m.RequestID), nullPtr(m.TaskID), ts)
	if err != nil {
		return err
	}
	if m.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	m.CreatedAt = parseTime(ts)
	m.Attachments = []Attachment{}
	return nil
}

func (s *Store) queryMessages(where string, args ...any) ([]Message, error) {
	rows, err := s.db.Query(`SELECT `+messageCols+` FROM messages WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // one connection: we release the cursor before the next query

	// The attachments of all messages, through a single query.
	ids := make([]int64, len(out))
	for i, m := range out {
		ids[i] = m.ID
	}
	byMsg, err := s.attachmentsFor(ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if att, ok := byMsg[out[i].ID]; ok {
			out[i].Attachments = att
		}
	}
	return out, nil
}

// ListMessages returns the agent's thread, chronologically.
func (s *Store) ListMessages(agentID int64) ([]Message, error) {
	return s.queryMessages(`agent_id = ?`, agentID)
}

// Undelivered returns what must be sent to the agent on the next run.
func (s *Store) Undelivered(agentID int64) ([]Message, error) {
	return s.queryMessages(`agent_id = ? AND delivered = 0`, agentID)
}

func (s *Store) HasUndelivered(agentID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE agent_id = ? AND delivered = 0`, agentID).Scan(&n)
	return n > 0, err
}

func (s *Store) MarkDelivered(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE messages SET delivered = 1 WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
