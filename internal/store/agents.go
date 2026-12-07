package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LinkError: the requested link between agents violates an invariant (boss, reviewer, cycle).
type LinkError string

func (e LinkError) Error() string { return string(e) }

type Agent struct {
	ID           int64     `json:"id"`
	ProjectID    int64     `json:"projectId"`
	Name         string    `json:"name"`
	Role         string    `json:"role"`
	Model        string    `json:"model"`
	Effort       string    `json:"effort"` // --effort for its runs (models.Efforts); "" = Claude Code's default
	Background   string    `json:"background"`
	Instructions string    `json:"instructions"`
	DoneDef      string    `json:"doneDef"`
	Tools        []string  `json:"tools"`
	SessionID    string    `json:"sessionId"`
	PromptHash   string    `json:"-"`
	CreatedAt    time.Time `json:"createdAt"`

	ParentID         *int64   `json:"parentId"`         // nil = reports to the user (root), if not Detached
	Detached         bool     `json:"detached"`         // without a boss and not linked to the user: does not work until you link it
	ReviewerID       *int64   `json:"reviewerId"`       // nil = nobody reviews it
	Responsibilities string   `json:"responsibilities"` // "What it takes"
	PosX             *float64 `json:"posX"`             // nil = automatic placement on the canvas
	PosY             *float64 `json:"posY"`
	FolderID         *int64   `json:"folderId"`          // nil = the project's first folder
	CreatedBy        *int64   `json:"createdBy"`         // the leader who added it (add_agent); nil = the user or the wizard
	Deleted          bool     `json:"deleted,omitempty"` // deleted, kept only for its finished tasks (DeleteAgent)
	ContextTokens    int64    `json:"contextTokens"`     // the chat session's context (tokens), from the last run
	ContextWindow    int64    `json:"contextWindow"`     // the model's window; 0 = unknown
	HandoverDue      bool     `json:"-"`                 // at the next chat run the handover is done and the session is reset
}

const agentCols = `id, project_id, name, role, model, background, instructions, done_def, tools, session_id, prompt_hash, created_at, parent_id, reviewer_id, responsibilities, pos_x, pos_y, detached, folder_id, created_by, deleted, context_tokens, context_window, handover_due, effort`

func scanAgent(sc scanner) (Agent, error) {
	var a Agent
	var tools, created string
	err := sc.Scan(&a.ID, &a.ProjectID, &a.Name, &a.Role, &a.Model, &a.Background,
		&a.Instructions, &a.DoneDef, &tools, &a.SessionID, &a.PromptHash, &created,
		&a.ParentID, &a.ReviewerID, &a.Responsibilities, &a.PosX, &a.PosY, &a.Detached, &a.FolderID, &a.CreatedBy, &a.Deleted, &a.ContextTokens, &a.ContextWindow, &a.HandoverDue, &a.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, err
	}
	if err := json.Unmarshal([]byte(tools), &a.Tools); err != nil {
		return Agent{}, err
	}
	if a.Tools == nil {
		a.Tools = []string{}
	}
	a.CreatedAt = parseTime(created)
	return a, nil
}

func toolsJSON(tools []string) string {
	if tools == nil {
		tools = []string{}
	}
	b, _ := json.Marshal(tools)
	return string(b)
}

func insertAgent(ex execer, a *Agent) error {
	created := now()
	a.Detached = a.Detached && a.ParentID == nil // an agent with a boss is always linked
	res, err := ex.Exec(`INSERT INTO agents (project_id, name, role, position, model, background, instructions, done_def, tools, parent_id, reviewer_id, responsibilities, detached, folder_id, created_by, created_at, effort)
		VALUES (?, ?, ?, 'worker', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, // 'worker': old column, kept only because it is NOT NULL
		a.ProjectID, a.Name, a.Role, a.Model, a.Background, a.Instructions, a.DoneDef, toolsJSON(a.Tools),
		nullPtr(a.ParentID), nullPtr(a.ReviewerID), a.Responsibilities, a.Detached, nullPtr(a.FolderID), nullPtr(a.CreatedBy), created, a.Effort)
	if isUnique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if a.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	if a.Tools == nil {
		a.Tools = []string{}
	}
	a.CreatedAt = parseTime(created)
	return nil
}

// queryer is implemented by both *sql.DB and *sql.Tx.
type queryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

// checkLinks checks the link invariants before saving: the boss and the
// reviewer are from the same project, nobody is their own boss or
// reviewer, and the chain of bosses does not form a cycle.
func checkLinks(q queryer, a Agent) error {
	if a.ParentID != nil {
		if *a.ParentID == a.ID {
			return LinkError("an agent cannot be its own boss")
		}
		if !inProject(q, *a.ParentID, a.ProjectID) {
			return LinkError("the chosen boss is not in this project")
		}
		// We climb the chain of bosses starting from the new boss. If we reach the
		// edited agent, the link would close a cycle. A new agent (ID 0) is not
		// yet anyone's boss, so it cannot create a cycle.
		if a.ID != 0 {
			cur := *a.ParentID
			for steps := 0; steps < 10000; steps++ { // limit: protection against already corrupted data
				if cur == a.ID {
					return LinkError("the link would create a cycle")
				}
				var next sql.NullInt64
				if err := q.QueryRow(`SELECT parent_id FROM agents WHERE id = ?`, cur).Scan(&next); err != nil {
					return err
				}
				if !next.Valid {
					break
				}
				cur = next.Int64
			}
		}
	}
	if a.ReviewerID != nil {
		if *a.ReviewerID == a.ID {
			return LinkError("an agent cannot be its own reviewer")
		}
		if !inProject(q, *a.ReviewerID, a.ProjectID) {
			return LinkError("the chosen reviewer is not in this project")
		}
	}
	if a.FolderID != nil {
		var n int
		q.QueryRow(`SELECT COUNT(*) FROM project_folders WHERE id = ? AND project_id = ?`, *a.FolderID, a.ProjectID).Scan(&n)
		if n != 1 {
			return LinkError("the chosen folder is not in this project")
		}
	}
	return nil
}

func inProject(q queryer, agentID, projectID int64) bool {
	var n int
	q.QueryRow(`SELECT COUNT(*) FROM agents WHERE id = ? AND project_id = ?`, agentID, projectID).Scan(&n)
	return n == 1
}

// CreateAgent adds an agent after checking the links (LinkError). It returns
// ErrConflict if the name already exists in the project (no difference between
// upper and lower case).
func (s *Store) CreateAgent(a *Agent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkLinks(tx, *a); err != nil {
		return err
	}
	if err := insertAgent(tx, a); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetAgent(id int64) (Agent, error) {
	return scanAgent(s.db.QueryRow(`SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
}

// ListAgents returns the project's team: roots first, then the unlinked,
// then the rest, in the order they were added.
func (s *Store) ListAgents(projectID int64) ([]Agent, error) {
	rows, err := s.db.Query(`SELECT `+agentCols+` FROM agents WHERE project_id = ? AND deleted = 0
		ORDER BY parent_id IS NOT NULL, detached, id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// FindAgentByName searches by name, case-insensitively.
func (s *Store) FindAgentByName(projectID int64, name string) (Agent, error) {
	return scanAgent(s.db.QueryRow(`SELECT `+agentCols+` FROM agents
		WHERE project_id = ? AND deleted = 0 AND name = ? COLLATE NOCASE`, projectID, name))
}

// UpdateAgent saves the editable fields and the links (after checkLinks).
// The project and the canvas position do not change here.
func (s *Store) UpdateAgent(a Agent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkLinks(tx, a); err != nil {
		return err
	}
	a.Detached = a.Detached && a.ParentID == nil // an agent with a boss is always linked
	res, err := tx.Exec(`UPDATE agents SET name = ?, role = ?, model = ?, background = ?, instructions = ?, done_def = ?, tools = ?,
		responsibilities = ?, parent_id = ?, reviewer_id = ?, detached = ?, folder_id = ?, effort = ?
		WHERE id = ?`, a.Name, a.Role, a.Model, a.Background, a.Instructions, a.DoneDef, toolsJSON(a.Tools),
		a.Responsibilities, nullPtr(a.ParentID), nullPtr(a.ReviewerID), a.Detached, nullPtr(a.FolderID), a.Effort, a.ID)
	if isUnique(err) {
		return ErrConflict
	}
	if err := mustAffect(res, err); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAgentPosition stores the agent's position on the canvas.
func (s *Store) SetAgentPosition(id int64, x, y float64) error {
	return mustAffect(s.db.Exec(`UPDATE agents SET pos_x = ?, pos_y = ? WHERE id = ?`, x, y, id))
}

// OpenTasksError: the agent has unfinished tasks; the message names them.
type OpenTasksError string

func (e OpenTasksError) Error() string { return string(e) }

// DeleteAgent deletes an agent. Its children go to its boss; if it had no boss, they stay unlinked. Those it
// reviews are left without a reviewer. With no tasks at all, the row is deleted. With only finished tasks (done, deleted
// after they were done), the agent is marked deleted: the tasks keep it as assignee_id, but it no longer appears in the
// team (ListAgents), and its name is freed; recurring tasks are left without an assignee. Its
// unfinished tasks -> OpenTasksError; the last agent in the project -> ErrConflict.
func (s *Store) DeleteAgent(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := scanAgent(tx.QueryRow(`SELECT `+agentCols+` FROM agents WHERE id = ? AND deleted = 0`, id))
	if err != nil {
		return err
	}
	var others int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM agents WHERE project_id = ? AND id != ? AND deleted = 0`, a.ProjectID, id).Scan(&others); err != nil {
		return err
	}
	if others == 0 {
		return ErrConflict
	}
	// unfinished: any status other than done, and the deleted ones that were not done (Restore would bring them back)
	open, err := tx.Query(`SELECT number FROM tasks WHERE assignee_id = ?
		AND status != 'done' AND NOT (status = 'archived' AND archived_from = 'done') ORDER BY number LIMIT 6`, id)
	if err != nil {
		return err
	}
	var refs []string
	for open.Next() {
		var n int
		if err := open.Scan(&n); err != nil {
			open.Close()
			return err
		}
		refs = append(refs, fmt.Sprintf("T-%d", n))
	}
	open.Close()
	if len(refs) > 0 {
		return OpenTasksError(fmt.Sprintf("%s still has tasks that are not done: %s. Finish, move or delete them first.", a.Name, strings.Join(refs, ", ")))
	}
	var tasks int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM tasks WHERE assignee_id = ?`, id).Scan(&tasks); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET parent_id = ?, detached = ? WHERE parent_id = ? AND deleted = 0`, nullPtr(a.ParentID), a.ParentID == nil, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE agents SET reviewer_id = NULL WHERE reviewer_id = ?`, id); err != nil {
		return err
	}
	// brainstorming cards are history like tasks (ON DELETE CASCADE would delete them, with the chosen ideas)
	var cards int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM brainstorm_cards WHERE agent_id = ?`, id).Scan(&cards); err != nil {
		return err
	}
	if tasks == 0 && cards == 0 {
		if err := mustAffect(tx.Exec(`DELETE FROM agents WHERE id = ?`, id)); err != nil {
			return err
		}
		return tx.Commit()
	}
	// finished tasks or cards: the agent stays only for history, the name is freed (the unique index on the name);
	// recurring tasks are left without an assignee, as when deleting the row (ON DELETE SET NULL)
	if _, err := tx.Exec(`UPDATE recurring_tasks SET assignee_id = NULL WHERE assignee_id = ?`, id); err != nil {
		return err
	}
	if err := mustAffect(tx.Exec(`UPDATE agents SET deleted = 1, detached = 1, parent_id = NULL, reviewer_id = NULL,
		session_id = '', name = name || ' (deleted ' || id || ')' WHERE id = ?`, id)); err != nil {
		return err
	}
	return tx.Commit()
}

// SetSession stores the agent's Claude session (for --resume) and the hash of the
// system prompt it was created with.
func (s *Store) SetSession(id int64, sessionID, promptHash string) error {
	return mustAffect(s.db.Exec(`UPDATE agents SET session_id = ?, prompt_hash = ? WHERE id = ?`, sessionID, promptHash, id))
}

// AddAgents adds a new team to an existing project, all in the folder
// folderID, in a single transaction (on any error nothing remains).
// Links: Parent/Reviewer = index in team; with -1, ParentID/ReviewerID may
// name an existing agent of the project. Existing agents are not modified.
// folderContext != nil replaces the folder's context.
// Validation (names, cycles) is done by the caller; here: ErrConflict for a taken
// name, LinkError for a folder or an agent from another project.
func (s *Store) AddAgents(projectID, folderID int64, team []NewMember, folderContext *string) ([]Agent, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var position int
	err = tx.QueryRow(`SELECT position FROM project_folders WHERE id = ? AND project_id = ?`, folderID, projectID).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, LinkError("the chosen folder is not in this project")
	}
	if err != nil {
		return nil, err
	}
	var folder *int64 // the first folder = NULL, as everywhere
	if position > 0 {
		folder = &folderID
	}

	agents := make([]Agent, len(team))
	for i, m := range team {
		a := m.Agent
		a.ID, a.ProjectID, a.ParentID, a.ReviewerID, a.Detached, a.FolderID = 0, projectID, nil, nil, false, folder
		if err := insertAgent(tx, &a); err != nil {
			return nil, err
		}
		agents[i] = a
	}
	// link: index in the new team, otherwise the given existing agent (checked to be from the project)
	link := func(i int, existing *int64) (*int64, error) {
		if i >= 0 && i < len(agents) {
			id := agents[i].ID
			return &id, nil
		}
		if existing == nil {
			return nil, nil
		}
		if !inProject(tx, *existing, projectID) {
			return nil, LinkError("the chosen boss or reviewer is not in this project")
		}
		return existing, nil
	}
	for i, m := range team {
		parent, err := link(m.Parent, m.ParentID)
		if err != nil {
			return nil, err
		}
		reviewer, err := link(m.Reviewer, m.ReviewerID)
		if err != nil {
			return nil, err
		}
		agents[i].ParentID, agents[i].ReviewerID = parent, reviewer
		if _, err := tx.Exec(`UPDATE agents SET parent_id = ?, reviewer_id = ? WHERE id = ?`,
			nullPtr(parent), nullPtr(reviewer), agents[i].ID); err != nil {
			return nil, err
		}
	}
	if folderContext != nil {
		if _, err := tx.Exec(`UPDATE project_folders SET context = ? WHERE id = ?`, *folderContext, folderID); err != nil {
			return nil, err
		}
	}
	return agents, tx.Commit()
}
