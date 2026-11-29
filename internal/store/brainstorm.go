package store

import (
	"database/sql"
	"time"
)

// States of a brainstorming card.
const (
	CardWaiting = "waiting"
	CardRunning = "running"
	CardDone    = "done"
	CardStopped = "stopped"
	CardFailed  = "failed"
	CardSkipped = "skipped"
)

// Kinds of a finished card.
const (
	CardIdea     = "idea"
	CardWild     = "wild"
	CardQuestion = "question"
)

type BrainstormTopic struct {
	ID           int64     `json:"id"`
	ProjectID    int64     `json:"projectId"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Archived     bool      `json:"archived"`
	Participants []int64   `json:"participants"` // always non-nil
	CreatedAt    time.Time `json:"createdAt"`
}

type BrainstormRound struct {
	ID        int64     `json:"id"`
	TopicID   int64     `json:"topicId"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
}

type BrainstormCard struct {
	ID        int64     `json:"id"`
	TopicID   int64     `json:"topicId"`
	RoundID   int64     `json:"roundId"`
	AgentID   int64     `json:"agentId"`
	Status    string    `json:"status"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Basis     string    `json:"basis"`
	Options   []string  `json:"options"` // always non-nil
	Answer    string    `json:"answer"`
	Picked    bool      `json:"picked"`
	Priority  bool      `json:"priority"`
	FollowsID *int64    `json:"followsId"`
	SourceA   *int64    `json:"sourceA"` // combined card: the two source ideas (nil for normal cards)
	SourceB   *int64    `json:"sourceB"`
	Edited    bool      `json:"edited"` // the text of a combined card was changed by the user
	RunID     string    `json:"runId"`
	Error     string    `json:"error"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type BrainstormFile struct {
	ID        int64     `json:"id"`
	TopicID   int64     `json:"topicId"`
	Name      string    `json:"name"`
	Stored    string    `json:"-"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"createdAt"`
}

const brainstormCardCols = `id, topic_id, round_id, agent_id, status, kind, title, text, basis, options, answer, picked, priority,
	follows_id, source_a, source_b, edited, run_id, error, created_at, updated_at`

// Combined says whether the card is a combination of two ideas.
func (c BrainstormCard) Combined() bool { return c.SourceA != nil }

func scanCard(sc scanner) (BrainstormCard, error) {
	var c BrainstormCard
	var opts, created, updated string
	err := sc.Scan(&c.ID, &c.TopicID, &c.RoundID, &c.AgentID, &c.Status, &c.Kind, &c.Title, &c.Text, &c.Basis, &opts, &c.Answer,
		&c.Picked, &c.Priority, &c.FollowsID, &c.SourceA, &c.SourceB, &c.Edited, &c.RunID, &c.Error, &created, &updated)
	if err != nil {
		return BrainstormCard{}, notFound(err)
	}
	c.Options = parseList(opts)
	c.CreatedAt, c.UpdatedAt = parseTime(created), parseTime(updated)
	return c, nil
}

func (s *Store) cardsWhere(where string, args ...any) ([]BrainstormCard, error) {
	rows, err := s.db.Query(`SELECT `+brainstormCardCols+` FROM brainstorm_cards `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrainstormCard{}
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// setParticipants replaces the topic's participants (in the given transaction).
func setParticipants(tx *sql.Tx, topicID int64, agents []int64) error {
	if _, err := tx.Exec(`DELETE FROM brainstorm_participants WHERE topic_id = ?`, topicID); err != nil {
		return err
	}
	for _, a := range agents {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO brainstorm_participants (topic_id, agent_id) VALUES (?, ?)`, topicID, a); err != nil {
			return err
		}
	}
	return nil
}

// CreateTopic saves the topic; a name already taken in the project gives ErrConflict.
func (s *Store) CreateTopic(t *BrainstormTopic) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	res, err := tx.Exec(`INSERT INTO brainstorm_topics (project_id, name, description, archived, created_at) VALUES (?, ?, ?, ?, ?)`,
		t.ProjectID, t.Name, t.Description, t.Archived, ts)
	if isUnique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if t.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	if err := setParticipants(tx, t.ID, t.Participants); err != nil {
		return err
	}
	if t.Participants == nil {
		t.Participants = []int64{}
	}
	t.CreatedAt = parseTime(ts)
	return tx.Commit()
}

// UpdateTopic changes the name, the description, the archiving and replaces the participants.
func (s *Store) UpdateTopic(t BrainstormTopic) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE brainstorm_topics SET name = ?, description = ?, archived = ? WHERE id = ?`, t.Name, t.Description, t.Archived, t.ID)
	if isUnique(err) {
		return ErrConflict
	}
	if err := mustAffect(res, err); err != nil {
		return err
	}
	if err := setParticipants(tx, t.ID, t.Participants); err != nil {
		return err
	}
	return tx.Commit()
}

func scanTopic(sc scanner) (BrainstormTopic, error) {
	var t BrainstormTopic
	var created string
	if err := sc.Scan(&t.ID, &t.ProjectID, &t.Name, &t.Description, &t.Archived, &created); err != nil {
		return BrainstormTopic{}, notFound(err)
	}
	t.CreatedAt = parseTime(created)
	t.Participants = []int64{}
	return t, nil
}

const topicCols = `id, project_id, name, description, archived, created_at`

// fillParticipants fills Participants for all the given topics.
func (s *Store) fillParticipants(topics []BrainstormTopic) error {
	for i := range topics {
		rows, err := s.db.Query(`SELECT agent_id FROM brainstorm_participants WHERE topic_id = ? ORDER BY agent_id`, topics[i].ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			topics[i].Participants = append(topics[i].Participants, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetTopic(id int64) (BrainstormTopic, error) {
	t, err := scanTopic(s.db.QueryRow(`SELECT `+topicCols+` FROM brainstorm_topics WHERE id = ?`, id))
	if err != nil {
		return BrainstormTopic{}, err
	}
	l := []BrainstormTopic{t}
	if err := s.fillParticipants(l); err != nil {
		return BrainstormTopic{}, err
	}
	return l[0], nil
}

// ListTopics returns the project's topics, in creation order.
func (s *Store) ListTopics(projectID int64) ([]BrainstormTopic, error) {
	rows, err := s.db.Query(`SELECT `+topicCols+` FROM brainstorm_topics WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	out := []BrainstormTopic{}
	for rows.Next() {
		t, err := scanTopic(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	rows.Close() // a single connection: we close the cursor before other queries
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.fillParticipants(out)
}

// AddRound saves the round and one waiting card per agent, in a transaction.
func (s *Store) AddRound(r *BrainstormRound, agentIDs []int64) ([]BrainstormCard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	ts := now()
	res, err := tx.Exec(`INSERT INTO brainstorm_rounds (topic_id, text, created_at) VALUES (?, ?, ?)`, r.TopicID, r.Text, ts)
	if err != nil {
		return nil, err
	}
	if r.ID, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	r.CreatedAt = parseTime(ts)
	cards := []BrainstormCard{}
	for _, a := range agentIDs {
		res, err := tx.Exec(`INSERT INTO brainstorm_cards (topic_id, round_id, agent_id, status, created_at, updated_at)
			VALUES (?, ?, ?, 'waiting', ?, ?)`, r.TopicID, r.ID, a, ts, ts)
		if err != nil {
			return nil, err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		cards = append(cards, BrainstormCard{ID: id, TopicID: r.TopicID, RoundID: r.ID, AgentID: a, Status: CardWaiting,
			Options: []string{}, CreatedAt: parseTime(ts), UpdatedAt: parseTime(ts)})
	}
	return cards, tx.Commit()
}

// AddCard saves a card with the given fields (used for answers to a question, FollowsID).
func (s *Store) AddCard(c *BrainstormCard) error {
	if c.Status == "" {
		c.Status = CardWaiting
	}
	ts := now()
	res, err := s.db.Exec(`INSERT INTO brainstorm_cards (topic_id, round_id, agent_id, status, kind, title, text, basis, options, answer,
		picked, priority, follows_id, source_a, source_b, edited, run_id, error, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.TopicID, c.RoundID, c.AgentID, c.Status, c.Kind, c.Title, c.Text, c.Basis, jsonList(c.Options), c.Answer,
		c.Picked, c.Priority, nullPtr(c.FollowsID), nullPtr(c.SourceA), nullPtr(c.SourceB), c.Edited, c.RunID, c.Error, ts, ts)
	if err != nil {
		return err
	}
	if c.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	if c.Options == nil {
		c.Options = []string{}
	}
	c.CreatedAt, c.UpdatedAt = parseTime(ts), parseTime(ts)
	return nil
}

func (s *Store) GetCard(id int64) (BrainstormCard, error) {
	return scanCard(s.db.QueryRow(`SELECT `+brainstormCardCols+` FROM brainstorm_cards WHERE id = ?`, id))
}

func (s *Store) TopicRounds(topicID int64) ([]BrainstormRound, error) {
	rows, err := s.db.Query(`SELECT id, topic_id, text, created_at FROM brainstorm_rounds WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrainstormRound{}
	for rows.Next() {
		var r BrainstormRound
		var created string
		if err := rows.Scan(&r.ID, &r.TopicID, &r.Text, &created); err != nil {
			return nil, err
		}
		r.CreatedAt = parseTime(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) TopicCards(topicID int64) ([]BrainstormCard, error) {
	return s.cardsWhere(`WHERE topic_id = ? ORDER BY id`, topicID)
}

// NextCard returns the agent's waiting card: first those with priority, then the oldest.
// With priorityOnly only those with priority. Archived topics are skipped.
func (s *Store) NextCard(agentID int64, priorityOnly bool) (BrainstormCard, bool, error) {
	return s.NextCardAfter(agentID, priorityOnly, time.Time{})
}

// NextCardAfter: like NextCard, but only the cards touched (created, resumed, Run now) after the given moment;
// zero = all. After an account error only the cards the user asked for again start.
// The filter is in Go: the data is RFC3339Nano text, which does not compare correctly as text.
func (s *Store) NextCardAfter(agentID int64, priorityOnly bool, after time.Time) (BrainstormCard, bool, error) {
	// the cards of archived topics stay waiting, they do not start
	q := `WHERE agent_id = ? AND status = 'waiting'
		AND topic_id NOT IN (SELECT id FROM brainstorm_topics WHERE archived = 1)`
	if priorityOnly {
		q += ` AND priority = 1`
	}
	cards, err := s.cardsWhere(q+` ORDER BY priority DESC, id`, agentID)
	if err != nil {
		return BrainstormCard{}, false, err
	}
	for _, c := range cards {
		if after.IsZero() || c.UpdatedAt.After(after) {
			return c, true, nil
		}
	}
	return BrainstormCard{}, false, nil
}

// SetCardState changes the card's state (with the run and the error that go with it).
func (s *Store) SetCardState(id int64, status, runID, errText string) error {
	return mustAffect(s.db.Exec(`UPDATE brainstorm_cards SET status = ?, run_id = ?, error = ?, updated_at = ? WHERE id = ?`,
		status, runID, errText, now(), id))
}

// FinishCard completes the card and sets it to done; one already done gives ErrConflict.
func (s *Store) FinishCard(id int64, kind, title, text, basis string, options []string) error {
	res, err := s.db.Exec(`UPDATE brainstorm_cards SET status = 'done', kind = ?, title = ?, text = ?, basis = ?, options = ?, error = '',
		updated_at = ? WHERE id = ? AND status <> 'done'`, kind, title, text, basis, jsonList(options), now(), id)
	if mustAffect(res, err) == ErrNotFound {
		if _, gerr := s.GetCard(id); gerr == nil {
			return ErrConflict
		}
		return ErrNotFound
	}
	return err
}

// EditCard changes the title and text of a finished (done) combined card; otherwise ErrConflict.
func (s *Store) EditCard(id int64, title, text string) error {
	res, err := s.db.Exec(`UPDATE brainstorm_cards SET title = ?, text = ?, edited = 1, updated_at = ?
		WHERE id = ? AND status = 'done' AND source_a IS NOT NULL`, title, text, now(), id)
	if mustAffect(res, err) == ErrNotFound {
		if _, gerr := s.GetCard(id); gerr == nil {
			return ErrConflict
		}
		return ErrNotFound
	}
	return err
}

// MergedSources: the source's id -> the id of the newest combined card (done / waiting / running) that uses it.
func MergedSources(cards []BrainstormCard) map[int64]int64 {
	m := map[int64]int64{}
	for _, c := range cards {
		if !c.Combined() || (c.Status != CardDone && c.Status != CardWaiting && c.Status != CardRunning) {
			continue
		}
		for _, src := range []*int64{c.SourceA, c.SourceB} {
			if src != nil && c.ID > m[*src] {
				m[*src] = c.ID
			}
		}
	}
	return m
}

// AnswerCard saves the answer to a question; only a done question card without an answer.
func (s *Store) AnswerCard(id int64, answer string) error {
	res, err := s.db.Exec(`UPDATE brainstorm_cards SET answer = ?, updated_at = ?
		WHERE id = ? AND kind = 'question' AND status = 'done' AND answer = ''`, answer, now(), id)
	if mustAffect(res, err) == ErrNotFound {
		if _, gerr := s.GetCard(id); gerr == nil {
			return ErrConflict
		}
		return ErrNotFound
	}
	return err
}

// AnswerCardWithFollowUp saves the answer to the question and, in the same transaction, adds a
// waiting card for the same agent and round (FollowsID = the question). ErrConflict as in AnswerCard.
func (s *Store) AnswerCardWithFollowUp(id int64, answer string) (BrainstormCard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return BrainstormCard{}, err
	}
	defer tx.Rollback()
	ts := now()
	res, err := tx.Exec(`UPDATE brainstorm_cards SET answer = ?, updated_at = ?
		WHERE id = ? AND kind = 'question' AND status = 'done' AND answer = ''`, answer, ts, id)
	if err := mustAffect(res, err); err != nil {
		if err == ErrNotFound {
			if _, gerr := scanCard(tx.QueryRow(`SELECT `+brainstormCardCols+` FROM brainstorm_cards WHERE id = ?`, id)); gerr == nil {
				return BrainstormCard{}, ErrConflict
			}
		}
		return BrainstormCard{}, err
	}
	q, err := scanCard(tx.QueryRow(`SELECT `+brainstormCardCols+` FROM brainstorm_cards WHERE id = ?`, id))
	if err != nil {
		return BrainstormCard{}, err
	}
	res, err = tx.Exec(`INSERT INTO brainstorm_cards (topic_id, round_id, agent_id, status, follows_id, created_at, updated_at)
		VALUES (?, ?, ?, 'waiting', ?, ?, ?)`, q.TopicID, q.RoundID, q.AgentID, q.ID, ts, ts)
	if err != nil {
		return BrainstormCard{}, err
	}
	next := BrainstormCard{TopicID: q.TopicID, RoundID: q.RoundID, AgentID: q.AgentID, Status: CardWaiting, FollowsID: &q.ID,
		Options: []string{}, CreatedAt: parseTime(ts), UpdatedAt: parseTime(ts)}
	if next.ID, err = res.LastInsertId(); err != nil {
		return BrainstormCard{}, err
	}
	return next, tx.Commit()
}

func (s *Store) SetCardPicked(id int64, picked bool) error {
	return mustAffect(s.db.Exec(`UPDATE brainstorm_cards SET picked = ? WHERE id = ?`, picked, id))
}

func (s *Store) SetCardPriority(id int64, on bool) error {
	// updated_at: Run now is a user request (see NextCardAfter)
	return mustAffect(s.db.Exec(`UPDATE brainstorm_cards SET priority = ?, updated_at = ? WHERE id = ?`, on, now(), id))
}

// QuestionsAsked counts the questions the agent asked in the round (including the unanswered ones).
func (s *Store) QuestionsAsked(roundID, agentID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM brainstorm_cards WHERE round_id = ? AND agent_id = ? AND kind = 'question' AND status = 'done'`,
		roundID, agentID).Scan(&n)
	return n, err
}

// OpenQuestions: for each topic of the project, the unanswered questions.
func (s *Store) OpenQuestions(projectID int64) (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT c.topic_id, COUNT(*) FROM brainstorm_cards c JOIN brainstorm_topics t ON t.id = c.topic_id
		WHERE t.project_id = ? AND c.kind = 'question' AND c.status = 'done' AND c.answer = '' GROUP BY c.topic_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var tid int64
		var n int
		if err := rows.Scan(&tid, &n); err != nil {
			return nil, err
		}
		out[tid] = n
	}
	return out, rows.Err()
}

// SkipOrphanCards sets to skipped the waiting / stopped / failed cards of agents that no longer
// participate in the topic or were deleted.
func (s *Store) SkipOrphanCards(projectID int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE brainstorm_cards SET status = 'skipped', updated_at = ?
		WHERE status IN ('waiting', 'stopped', 'failed')
		AND topic_id IN (SELECT id FROM brainstorm_topics WHERE project_id = ?)
		AND (NOT EXISTS (SELECT 1 FROM brainstorm_participants p WHERE p.topic_id = brainstorm_cards.topic_id AND p.agent_id = brainstorm_cards.agent_id)
		  OR agent_id IN (SELECT id FROM agents WHERE deleted = 1))`, now(), projectID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RequeueRunningCards: at restart, running cards go back to waiting.
func (s *Store) RequeueRunningCards() error {
	_, err := s.db.Exec(`UPDATE brainstorm_cards SET status = 'waiting', run_id = '', updated_at = ? WHERE status = 'running'`, now())
	return err
}

// BrainstormSession returns the agent's Claude session on the topic ("" if there is none).
func (s *Store) BrainstormSession(topicID, agentID int64) (sessionID, hash string, err error) {
	err = s.db.QueryRow(`SELECT session_id, prompt_hash FROM brainstorm_sessions WHERE topic_id = ? AND agent_id = ?`, topicID, agentID).
		Scan(&sessionID, &hash)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return sessionID, hash, err
}

func (s *Store) SetBrainstormSession(topicID, agentID int64, sessionID, hash string) error {
	_, err := s.db.Exec(`INSERT INTO brainstorm_sessions (topic_id, agent_id, session_id, prompt_hash) VALUES (?, ?, ?, ?)
		ON CONFLICT (topic_id, agent_id) DO UPDATE SET session_id = excluded.session_id, prompt_hash = excluded.prompt_hash`,
		topicID, agentID, sessionID, hash)
	return err
}

func (s *Store) AddTopicFile(f *BrainstormFile) error {
	ts := now()
	res, err := s.db.Exec(`INSERT INTO brainstorm_files (topic_id, name, stored, mime, size, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		f.TopicID, f.Name, f.Stored, f.Mime, f.Size, ts)
	if err != nil {
		return err
	}
	if f.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	f.CreatedAt = parseTime(ts)
	return nil
}

func scanTopicFile(sc scanner) (BrainstormFile, error) {
	var f BrainstormFile
	var created string
	if err := sc.Scan(&f.ID, &f.TopicID, &f.Name, &f.Stored, &f.Mime, &f.Size, &created); err != nil {
		return BrainstormFile{}, notFound(err)
	}
	f.CreatedAt = parseTime(created)
	return f, nil
}

const topicFileCols = `id, topic_id, name, stored, mime, size, created_at`

func (s *Store) ListTopicFiles(topicID int64) ([]BrainstormFile, error) {
	rows, err := s.db.Query(`SELECT `+topicFileCols+` FROM brainstorm_files WHERE topic_id = ? ORDER BY id`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrainstormFile{}
	for rows.Next() {
		f, err := scanTopicFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) GetTopicFile(id int64) (BrainstormFile, error) {
	return scanTopicFile(s.db.QueryRow(`SELECT `+topicFileCols+` FROM brainstorm_files WHERE id = ?`, id))
}

func (s *Store) DeleteTopicFile(id int64) error {
	return mustAffect(s.db.Exec(`DELETE FROM brainstorm_files WHERE id = ?`, id))
}

// FindProjectFile finds the project file with the given name (the newest); ErrNotFound if it does not exist.
func (s *Store) FindProjectFile(projectID int64, name string) (Attachment, error) {
	a, err := scanAttachment(s.db.QueryRow(`SELECT `+attachmentCols+` FROM attachments
		WHERE project_id = ? AND kind = ? AND name = ? ORDER BY id DESC LIMIT 1`, projectID, KindProjectFile, name))
	if err == sql.ErrNoRows {
		return Attachment{}, ErrNotFound
	}
	return a, err
}

// SetAttachmentSize updates the size after the file on disk was overwritten.
func (s *Store) SetAttachmentSize(id, size int64) error {
	return mustAffect(s.db.Exec(`UPDATE attachments SET size = ? WHERE id = ?`, size, id))
}
