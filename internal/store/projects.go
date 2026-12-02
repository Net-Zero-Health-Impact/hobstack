package store

import (
	"database/sql"
	"errors"
	"time"
)

// Project: MaxParallel = 0 means unlimited parallel workers,
// BudgetUSD = 0 means no budget per run.
type Project struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Goal         string    `json:"goal"`
	Context      string    `json:"context"`
	Workdir      string    `json:"workdir"`
	Paused       bool      `json:"paused"`
	MaxParallel  int       `json:"maxParallel"`
	Autonomy     bool      `json:"autonomy"` // full autonomy: agents do not ask questions; the root decides
	BudgetUSD    float64   `json:"budgetUsd"`
	Favorite     bool      `json:"favorite"`     // the star in the project list; changed only through SetFavorite
	Notify       bool      `json:"notify"`       // system notifications for the project; changed only through SetNotify
	Category     string    `json:"category"`     // the category in the project list; '' = none
	AccountID    *int64    `json:"accountId"`    // the Claude account; nil = Default (the logged-in CLI). Changed only through SetProjectAccount
	TaskSessions bool      `json:"taskSessions"` // separate Claude session per task
	ContextLimit int64     `json:"contextLimit"` // above this many tokens, the chat hands over and resets; 0 = off
	CreatedAt    time.Time `json:"createdAt"`
	Folders      []Folder  `json:"folders"` // at least one; the first is the default
}

const projectCols = `id, name, goal, context, workdir, paused, max_parallel, budget_usd, autonomy, favorite, created_at, account_id, category, notify, task_sessions, context_limit`

func scanProject(sc scanner) (Project, error) {
	var p Project
	var created string
	var account sql.NullInt64
	err := sc.Scan(&p.ID, &p.Name, &p.Goal, &p.Context, &p.Workdir, &p.Paused, &p.MaxParallel, &p.BudgetUSD, &p.Autonomy, &p.Favorite, &created, &account, &p.Category, &p.Notify, &p.TaskSessions, &p.ContextLimit)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	p.CreatedAt = parseTime(created)
	if account.Valid {
		p.AccountID = &account.Int64
	}
	return p, nil
}

// CreateProject saves the project and creates its default lead in the same
// transaction, so a project never exists without a lead.
func (s *Store) CreateProject(p *Project) (Agent, error) {
	defaultFolders(p)
	created := now()

	tx, err := s.db.Begin()
	if err != nil {
		return Agent{}, err
	}
	defer tx.Rollback() // does nothing after Commit

	if p.Category, err = canonicalCategory(tx, p.Category, 0); err != nil {
		return Agent{}, err
	}
	res, err := tx.Exec(`INSERT INTO projects (name, goal, context, workdir, paused, max_parallel, budget_usd, autonomy, created_at, account_id, category, task_sessions, context_limit)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Goal, p.Context, p.Workdir, p.Paused, p.MaxParallel, p.BudgetUSD, p.Autonomy, created, nullPtr(p.AccountID), p.Category, p.TaskSessions, p.ContextLimit)
	if err != nil {
		return Agent{}, err
	}
	p.Notify = true // the column's default value
	if p.ID, err = res.LastInsertId(); err != nil {
		return Agent{}, err
	}
	p.CreatedAt = parseTime(created)
	if err := saveFolders(tx, p.ID, p.Folders); err != nil {
		return Agent{}, err
	}

	lead := Agent{ProjectID: p.ID, Name: "Lead", Role: "Lead", Model: "sonnet"}
	if err := insertAgent(tx, &lead); err != nil {
		return Agent{}, err
	}
	return lead, tx.Commit()
}

// NewMember is an agent of a new project's team. Parent and Reviewer are
// indexes in the same list (-1 = none); the ids do not exist yet.
type NewMember struct {
	Agent                Agent
	Parent, Reviewer     int    // index in the same list; -1 = none (or an existing agent, see below)
	Folder               int    // index in p.Folders; 0 = the first folder (saved as NULL)
	ParentID, ReviewerID *int64 // existing agent in the project, when Parent/Reviewer = -1 (AddAgents only)
}

// CreateProjectWithTeam creates the project and the given team (without the default
// Lead) in a single transaction: on any error nothing remains.
// The validation of the links (cycles, root) is done beforehand, by the caller.
func (s *Store) CreateProjectWithTeam(p *Project, team []NewMember) ([]Agent, error) {
	defaultFolders(p)
	created := now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if p.Category, err = canonicalCategory(tx, p.Category, 0); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO projects (name, goal, context, workdir, paused, max_parallel, budget_usd, autonomy, created_at, account_id, category, task_sessions, context_limit)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Goal, p.Context, p.Workdir, p.Paused, p.MaxParallel, p.BudgetUSD, p.Autonomy, created, nullPtr(p.AccountID), p.Category, p.TaskSessions, p.ContextLimit)
	if err != nil {
		return nil, err
	}
	p.Notify = true // the column's default value
	if p.ID, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	p.CreatedAt = parseTime(created)
	if err := saveFolders(tx, p.ID, p.Folders); err != nil {
		return nil, err
	}

	// first all the agents, without links; then the links, once we have the ids
	agents := make([]Agent, len(team))
	for i, m := range team {
		a := m.Agent
		a.ProjectID, a.ParentID, a.ReviewerID, a.Detached = p.ID, nil, nil, false
		a.FolderID = nil // index 0 (or invalid) = the first folder
		if m.Folder > 0 && m.Folder < len(p.Folders) {
			id := p.Folders[m.Folder].ID
			a.FolderID = &id
		}
		if err := insertAgent(tx, &a); err != nil {
			return nil, err
		}
		agents[i] = a
	}
	idAt := func(i int) *int64 {
		if i < 0 || i >= len(agents) {
			return nil
		}
		id := agents[i].ID
		return &id
	}
	for i, m := range team {
		agents[i].ParentID, agents[i].ReviewerID = idAt(m.Parent), idAt(m.Reviewer)
		if _, err := tx.Exec(`UPDATE agents SET parent_id = ?, reviewer_id = ? WHERE id = ?`,
			nullPtr(agents[i].ParentID), nullPtr(agents[i].ReviewerID), agents[i].ID); err != nil {
			return nil, err
		}
	}
	return agents, tx.Commit()
}

func (s *Store) GetProject(id int64) (Project, error) {
	p, err := scanProject(s.db.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id = ?`, id))
	if err != nil {
		return p, err
	}
	p.Folders, err = s.ListFolders(p.ID)
	return p, err
}

func (s *Store) ListProjects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT ` + projectCols + ` FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// a single connection: we close the cursor before other queries
	rows.Close()
	for i := range out {
		if out[i].Folders, err = s.ListFolders(out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UpdateProject saves the fields editable from the UI (not paused). With a
// non-empty p.Folders, it also replaces the folders (see saveFolders).
func (s *Store) UpdateProject(p Project) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(p.Folders) > 0 {
		p.Workdir = p.Folders[0].Path
	}
	category, err := canonicalCategory(tx, p.Category, p.ID)
	if err != nil {
		return err
	}
	if err := mustAffect(tx.Exec(`UPDATE projects SET name = ?, goal = ?, context = ?, workdir = ?, max_parallel = ?, budget_usd = ?, autonomy = ?, category = ?, task_sessions = ?, context_limit = ?
		WHERE id = ?`, p.Name, p.Goal, p.Context, p.Workdir, p.MaxParallel, p.BudgetUSD, p.Autonomy, category, p.TaskSessions, p.ContextLimit, p.ID)); err != nil {
		return err
	}
	if len(p.Folders) > 0 {
		if err := saveFolders(tx, p.ID, p.Folders); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteProject deletes the project and, in cascade, its agents, tasks, runs
// and messages. The working folder on disk is not touched.
func (s *Store) DeleteProject(id int64) error {
	if id <= 0 { // 0 is the key of the global command rules
		return ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mustAffect(tx.Exec(`DELETE FROM projects WHERE id = ?`, id)); err != nil {
		return err
	}
	// command_rules has no FK to projects, so we delete them explicitly, only after the project exists
	if _, err := tx.Exec(`DELETE FROM command_rules WHERE project_id = ?`, id); err != nil {
		return err
	}
	// mcp_oauth.scope_id has no FK either (it points at a project or at an account): the project's own sign-ins go here
	if _, err := tx.Exec(`DELETE FROM mcp_oauth WHERE scope = ? AND scope_id = ?`, ScopeProject, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetPaused(id int64, paused bool) error {
	return mustAffect(s.db.Exec(`UPDATE projects SET paused = ? WHERE id = ?`, paused, id))
}

// SetFavorite sets or removes a project's star.
func (s *Store) SetFavorite(id int64, on bool) error {
	return mustAffect(s.db.Exec(`UPDATE projects SET favorite = ? WHERE id = ?`, on, id))
}

// SetNotify turns a project's system notifications on or off.
func (s *Store) SetNotify(id int64, on bool) error {
	return mustAffect(s.db.Exec(`UPDATE projects SET notify = ? WHERE id = ?`, on, id))
}

// canonicalCategory: "work" and "Work" are the same category; if another project (not exceptID) already
// has it, we use its spelling, so the filters in the list do not duplicate.
func canonicalCategory(tx *sql.Tx, category string, exceptID int64) (string, error) {
	if category == "" {
		return "", nil
	}
	var existing string
	err := tx.QueryRow(`SELECT category FROM projects WHERE category = ? COLLATE NOCASE AND id != ? ORDER BY id LIMIT 1`,
		category, exceptID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return category, nil
	}
	return existing, err
}
