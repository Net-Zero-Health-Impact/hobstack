package store

import (
	"database/sql"
	"errors"
	"time"
)

// Account is a Claude account (subscription) on which the projects that choose it run, through
// CLAUDE_CODE_OAUTH_TOKEN. The token is a private field: it never reaches JSON.
type Account struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	TokenHint string     `json:"tokenHint"` // the last 4 characters, so the user recognizes it
	CreatedAt time.Time  `json:"createdAt"`
	CheckedAt *time.Time `json:"checkedAt"` // the last successful check; nil = never
	LastError string     `json:"lastError"` // the last authentication error; empty = works
	Projects  int        `json:"projects"`  // how many projects use it
	token     string
}

// ErrAccountInUse: the account is chosen by projects; it is deleted only after you move them to another account.
var ErrAccountInUse = errors.New("the account is used by projects; move them to another account first")

// Env: the environment for the runs that use the account.
func (a Account) Env() []string { return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + a.token} }

const accountCols = `id, name, token, created_at, checked_at, last_error,
	(SELECT COUNT(*) FROM projects WHERE projects.account_id = claude_accounts.id)`

func scanAccount(sc scanner) (Account, error) {
	var a Account
	var created, checked string
	err := sc.Scan(&a.ID, &a.Name, &a.token, &created, &checked, &a.LastError, &a.Projects)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	a.CreatedAt = parseTime(created)
	if checked != "" {
		t := parseTime(checked)
		a.CheckedAt = &t
	}
	a.TokenHint = tokenHint(a.token)
	return a, nil
}

// tokenHint: the last 4 characters; a short token gets no hint (it would be almost all of it).
func tokenHint(token string) string {
	r := []rune(token)
	if len(r) < 12 {
		return ""
	}
	return string(r[len(r)-4:])
}

func (s *Store) Accounts() ([]Account, error) {
	rows, err := s.db.Query(`SELECT ` + accountCols + ` FROM claude_accounts ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Account(id int64) (Account, error) {
	return scanAccount(s.db.QueryRow(`SELECT `+accountCols+` FROM claude_accounts WHERE id = ?`, id))
}

// AddAccount saves a new account. The name is unique (case-insensitive).
// Validation (name, token format) is in web.
func (s *Store) AddAccount(name, token string) (Account, error) {
	res, err := s.db.Exec(`INSERT INTO claude_accounts (name, token, created_at) VALUES (?, ?, ?)`, name, token, now())
	if isUnique(err) {
		return Account{}, ErrConflict
	}
	if err != nil {
		return Account{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Account{}, err
	}
	return s.Account(id)
}

// UpdateAccount changes the name and/or the token (empty = unchanged). A new token deletes
// the old check result: it no longer says anything about it.
func (s *Store) UpdateAccount(id int64, name, token string) error {
	if _, err := s.Account(id); err != nil {
		return err
	}
	if name != "" {
		_, err := s.db.Exec(`UPDATE claude_accounts SET name = ? WHERE id = ?`, name, id)
		if isUnique(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
	}
	if token != "" {
		if _, err := s.db.Exec(`UPDATE claude_accounts SET token = ?, checked_at = '', last_error = '' WHERE id = ?`, token, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteAccount(id int64) error {
	a, err := s.Account(id)
	if err != nil {
		return err
	}
	if a.Projects > 0 {
		return ErrAccountInUse
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := mustAffect(tx.Exec(`DELETE FROM claude_accounts WHERE id = ?`, id)); err != nil {
		return err
	}
	// the account's MCP sign-ins (mcp_oauth.scope_id has no FK: it points at a project or at an account)
	if _, err := tx.Exec(`DELETE FROM mcp_oauth WHERE scope = ? AND scope_id = ?`, ScopeAccount, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAccountCheck saves the result of a check (Check or a run that failed on authentication).
// Empty errText = success: checked_at becomes now and the error is cleared.
func (s *Store) SetAccountCheck(id int64, errText string) error {
	if errText == "" {
		return mustAffect(s.db.Exec(`UPDATE claude_accounts SET checked_at = ?, last_error = '' WHERE id = ?`, now(), id))
	}
	return mustAffect(s.db.Exec(`UPDATE claude_accounts SET last_error = ? WHERE id = ?`, errText, id))
}

// ProjectAccount: the account the project runs on; nil = Default (the logged-in CLI).
func (s *Store) ProjectAccount(projectID int64) (*Account, error) {
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT account_id FROM projects WHERE id = ?`, projectID).Scan(&id); err != nil {
		return nil, notFound(err)
	}
	if !id.Valid {
		return nil, nil
	}
	a, err := s.Account(id.Int64)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AccountProjects: the ids of the projects that use the account.
func (s *Store) AccountProjects(id int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT id FROM projects WHERE account_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var pid int64
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// SetProjectAccount moves the project to another account (nil = Default). Each agent starts a new chat
// (like "New chat", with the note given in the thread), so a conversation does not pass from one account to another
// through --resume. Same account: nothing changes (changed = false).
func (s *Store) SetProjectAccount(projectID int64, accountID *int64, note string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur sql.NullInt64
	if err := tx.QueryRow(`SELECT account_id FROM projects WHERE id = ?`, projectID).Scan(&cur); err != nil {
		return false, notFound(err)
	}
	if (accountID == nil && !cur.Valid) || (accountID != nil && cur.Valid && cur.Int64 == *accountID) {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE projects SET account_id = ? WHERE id = ?`, nullPtr(accountID), projectID); err != nil {
		return false, err
	}
	// the project's brainstorming sessions also go away (another account, another conversation)
	if _, err := tx.Exec(`DELETE FROM brainstorm_sessions WHERE topic_id IN (SELECT id FROM brainstorm_topics WHERE project_id = ?)`, projectID); err != nil {
		return false, err
	}
	// likewise the task sessions (newChatTx sets the agents' context to 0)
	if _, err := tx.Exec(`DELETE FROM task_sessions WHERE task_id IN (SELECT id FROM tasks WHERE project_id = ?)`, projectID); err != nil {
		return false, err
	}
	rows, err := tx.Query(`SELECT id FROM agents WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return false, err
	}
	var agents []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		agents = append(agents, id)
	}
	rows.Close() // one connection: we close the cursor before other commands
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range agents {
		if _, _, err := newChatTx(tx, projectID, id, note); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
