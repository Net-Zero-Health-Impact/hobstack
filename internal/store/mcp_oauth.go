package store

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// AuthOAuth is the value of LibraryItem.Auth for a remote MCP server that needs an OAuth sign-in.
const AuthOAuth = "oauth"

// SetLibraryItemAuth sets how the item signs in ("" = none / static headers, AuthOAuth).
func (s *Store) SetLibraryItemAuth(id int64, auth string) error {
	return mustAffect(s.db.Exec(`UPDATE library_items SET auth = ? WHERE id = ?`, auth, id))
}

// The two owners of a sign-in: one project, or one Claude account (shared by all the projects on it).
const (
	ScopeProject = "project"
	ScopeAccount = "account"
)

// DefaultAccountName names account 0: the logged-in CLI, used by projects with no account (account_id NULL).
const DefaultAccountName = "Default"

// MCPOAuthKey names one connection: a Library item and its owner, a project (Scope = ScopeProject,
// ScopeID = the project) or a Claude account (Scope = ScopeAccount, ScopeID = the account, 0 = Default).
type MCPOAuthKey struct {
	ItemID  int64
	Scope   string
	ScopeID int64
}

// ProjectConn is the key of a project's own connection to the item.
func ProjectConn(itemID, projectID int64) MCPOAuthKey {
	return MCPOAuthKey{ItemID: itemID, Scope: ScopeProject, ScopeID: projectID}
}

// AccountConn is the key of a Claude account's connection to the item (accountID 0 = Default).
func AccountConn(itemID, accountID int64) MCPOAuthKey {
	return MCPOAuthKey{ItemID: itemID, Scope: ScopeAccount, ScopeID: accountID}
}

// MCPOAuth is the OAuth registration and tokens of one connection: a library item for one project or for
// one Claude account. Each connection has its own client registration and tokens.
// Everything but the status fields stays out of the JSON: the secrets never leave the API.
type MCPOAuth struct {
	ItemID        int64      `json:"-"`
	Scope         string     `json:"-"` // ScopeProject or ScopeAccount: whose connection it is
	ScopeID       int64      `json:"-"` // the project or the account (0 = Default)
	ClientID      string     `json:"-"`
	ClientSecret  string     `json:"-"`
	RedirectURI   string     `json:"-"`
	TokenEndpoint string     `json:"-"`
	Resource      string     `json:"-"`
	OAuthScope    string     `json:"-"` // the OAuth "scope" asked for at sign-in
	AccessToken   string     `json:"-"`
	RefreshToken  string     `json:"-"`
	ExpiresAt     *time.Time `json:"-"`
	ConnectedAt   *time.Time `json:"connectedAt"`
	LastError     string     `json:"lastError"`
}

// Key is the row's connection key.
func (o MCPOAuth) Key() MCPOAuthKey {
	return MCPOAuthKey{ItemID: o.ItemID, Scope: o.Scope, ScopeID: o.ScopeID}
}

const mcpOAuthCols = `item_id, scope, scope_id, client_id, client_secret, redirect_uri, token_endpoint, resource, oauth_scope,
	access_token, refresh_token, expires_at, connected_at, last_error`

// timeArg turns an optional time into a column value (NULL when nil).
func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// timePtr is the reverse of timeArg.
func timePtr(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTime(ns.String)
	return &t
}

// GetMCPOAuth returns the connection's row. ErrNotFound if there is none.
func (s *Store) GetMCPOAuth(k MCPOAuthKey) (MCPOAuth, error) {
	var o MCPOAuth
	var exp, conn sql.NullString
	err := s.db.QueryRow(`SELECT `+mcpOAuthCols+` FROM mcp_oauth WHERE item_id = ? AND scope = ? AND scope_id = ?`,
		k.ItemID, k.Scope, k.ScopeID).Scan(
		&o.ItemID, &o.Scope, &o.ScopeID, &o.ClientID, &o.ClientSecret, &o.RedirectURI, &o.TokenEndpoint, &o.Resource, &o.OAuthScope,
		&o.AccessToken, &o.RefreshToken, &exp, &conn, &o.LastError)
	if err == sql.ErrNoRows {
		return MCPOAuth{}, ErrNotFound
	}
	if err != nil {
		return MCPOAuth{}, err
	}
	o.ExpiresAt, o.ConnectedAt = timePtr(exp), timePtr(conn)
	return o, nil
}

// SaveMCPOAuth writes the whole row (insert or replace), keyed by (item, scope, scope id).
func (s *Store) SaveMCPOAuth(o MCPOAuth) error {
	_, err := s.db.Exec(`INSERT INTO mcp_oauth (`+mcpOAuthCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id, scope, scope_id) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret,
		redirect_uri = excluded.redirect_uri, token_endpoint = excluded.token_endpoint, resource = excluded.resource,
		oauth_scope = excluded.oauth_scope, access_token = excluded.access_token, refresh_token = excluded.refresh_token,
		expires_at = excluded.expires_at, connected_at = excluded.connected_at, last_error = excluded.last_error`,
		o.ItemID, o.Scope, o.ScopeID, o.ClientID, o.ClientSecret, o.RedirectURI, o.TokenEndpoint, o.Resource, o.OAuthScope,
		o.AccessToken, o.RefreshToken, timeArg(o.ExpiresAt), timeArg(o.ConnectedAt), o.LastError)
	return err
}

// ClearMCPOAuthTokens signs the connection out (tokens gone) but keeps the client registration.
func (s *Store) ClearMCPOAuthTokens(k MCPOAuthKey, lastError string) error {
	_, err := s.db.Exec(`UPDATE mcp_oauth SET access_token = '', refresh_token = '', expires_at = NULL,
		connected_at = NULL, last_error = ? WHERE item_id = ? AND scope = ? AND scope_id = ?`, lastError, k.ItemID, k.Scope, k.ScopeID)
	return err
}

// MCPOAuthConnected says whether the connection has an access token.
func (s *Store) MCPOAuthConnected(k MCPOAuthKey) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_oauth WHERE item_id = ? AND scope = ? AND scope_id = ? AND access_token <> '')`,
		k.ItemID, k.Scope, k.ScopeID).Scan(&ok)
	return ok, err
}

// ProjectAccountID is the id of the Claude account the project runs on; 0 = Default (account_id NULL).
func (s *Store) ProjectAccountID(projectID int64) (int64, error) {
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT account_id FROM projects WHERE id = ?`, projectID).Scan(&id); err != nil {
		return 0, notFound(err)
	}
	return id.Int64, nil // NULL reads as 0
}

// EffectiveMCPOAuth decides which connection the project uses for the item: its own row when that one is
// connected, otherwise the row of the project's Claude account (connected or not). connected says whether
// the chosen one has a token. Runs resolve it at every proxied request, so a project that moves to another
// account uses the new account's connection at once. ErrNotFound for an unknown project.
func (s *Store) EffectiveMCPOAuth(itemID, projectID int64) (k MCPOAuthKey, connected bool, err error) {
	own := ProjectConn(itemID, projectID)
	if ok, err := s.MCPOAuthConnected(own); err != nil || ok {
		return own, ok, err
	}
	accountID, err := s.ProjectAccountID(projectID)
	if err != nil {
		return MCPOAuthKey{}, false, err
	}
	acc := AccountConn(itemID, accountID)
	ok, err := s.MCPOAuthConnected(acc)
	return acc, ok, err
}

// itemOnSQL is the condition "the item is on in project p": an enabled install row, or (for a published
// "Default for all projects" item with a version) no row at all, like EffectiveInstalls. Its four
// placeholders all take the item id (itemOnArgs).
const itemOnSQL = `(EXISTS (SELECT 1 FROM library_installs l WHERE l.project_id = p.id AND l.item_id = ? AND l.enabled = 1)
	OR (NOT EXISTS (SELECT 1 FROM library_installs l WHERE l.project_id = p.id AND l.item_id = ?)
	    AND EXISTS (SELECT 1 FROM library_items i WHERE i.id = ? AND i.is_default = 1 AND i.status = '` + ItemPublished + `')
	    AND EXISTS (SELECT 1 FROM library_versions v WHERE v.item_id = ?)))`

func itemOnArgs(itemID int64) []any { return []any{itemID, itemID, itemID, itemID} }

// MCPOAuthUsers returns the projects that use the connection (for the cards and wake-ups after a connect or
// a disconnect): a project's connection serves only that project; an account's serves the projects on that
// account that have the item on and no connected row of their own. Ordered by id.
func (s *Store) MCPOAuthUsers(k MCPOAuthKey) ([]int64, error) {
	if k.Scope == ScopeProject {
		return []int64{k.ScopeID}, nil
	}
	args := append([]any{k.ScopeID, k.ItemID}, itemOnArgs(k.ItemID)...)
	rows, err := s.db.Query(`SELECT p.id FROM projects p
		WHERE COALESCE(p.account_id, 0) = ?
		  AND NOT EXISTS (SELECT 1 FROM mcp_oauth o WHERE o.item_id = ? AND o.scope = 'project' AND o.scope_id = p.id AND o.access_token <> '')
		  AND `+itemOnSQL+` ORDER BY p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListMCPOAuthExpiring returns the connections that can refresh and whose token expires before the given time.
// The times are stored as UTC RFC 3339 text, so the string comparison orders them correctly.
func (s *Store) ListMCPOAuthExpiring(before time.Time) ([]MCPOAuthKey, error) {
	rows, err := s.db.Query(`SELECT item_id, scope, scope_id FROM mcp_oauth WHERE access_token <> '' AND refresh_token <> ''
		AND expires_at IS NOT NULL AND expires_at < ? ORDER BY item_id, scope, scope_id`, before.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPOAuthKey
	for rows.Next() {
		var k MCPOAuthKey
		if err := rows.Scan(&k.ItemID, &k.Scope, &k.ScopeID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// MCPOAuthStatus is one row of the item's sign-in state, as the Library item page shows it (no secrets).
// Account rows (Scope "account"): the account's own connection; ProjectID is a project on that account,
// for the API calls (they go through a project). Project rows (Scope "project"): the project's effective
// state, with Via saying which connection it uses ("project" = its own, "account" = its account's, "" = none);
// LastError is that of the project's own connection.
type MCPOAuthStatus struct {
	Scope       string     `json:"scope"`
	AccountID   int64      `json:"accountId"`             // the account (on a project row, the project's); 0 = Default
	Name        string     `json:"name,omitempty"`        // account rows: the account's name
	ProjectID   int64      `json:"projectId"`             // the project (on an account row, the first project on it with the item)
	ProjectName string     `json:"projectName,omitempty"` // project rows
	AccountName string     `json:"accountName,omitempty"` // project rows: the name of the project's account
	Via         string     `json:"via"`                   // project rows: ScopeProject, ScopeAccount or ""
	Projects    int        `json:"projects,omitempty"`    // account rows: how many of the listed projects are on it
	Connected   bool       `json:"connected"`
	ConnectedAt *time.Time `json:"connectedAt"`
	LastError   string     `json:"lastError"`
}

// oauthState is a connection's status columns, read through a LEFT JOIN (all zero when there is no row).
type oauthState struct {
	connected bool
	at        sql.NullString
	lastError string
}

// projectOAuthRow is what oauthProjectRows reads for one project.
type projectOAuthRow struct {
	status  MCPOAuthStatus // the project row, Via / Connected / ConnectedAt filled in
	account oauthState     // the account's connection
}

// oauthProjectRows reads the item's sign-in state for the projects that match `where` (a condition on p),
// with their own connection and their account's.
func (s *Store) oauthProjectRows(itemID int64, where string, args ...any) ([]projectOAuthRow, error) {
	all := append([]any{itemID, itemID}, args...)
	rows, err := s.db.Query(`
		SELECT p.id, p.name, COALESCE(p.account_id, 0), COALESCE(a.name, ''),
		       COALESCE(o.access_token <> '', 0), o.connected_at, COALESCE(o.last_error, ''),
		       COALESCE(ao.access_token <> '', 0), ao.connected_at, COALESCE(ao.last_error, '')
		FROM projects p
		LEFT JOIN claude_accounts a ON a.id = p.account_id
		LEFT JOIN mcp_oauth o ON o.item_id = ? AND o.scope = 'project' AND o.scope_id = p.id
		LEFT JOIN mcp_oauth ao ON ao.item_id = ? AND ao.scope = 'account' AND ao.scope_id = COALESCE(p.account_id, 0)
		WHERE `+where+` ORDER BY p.id`, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []projectOAuthRow
	for rows.Next() {
		var r projectOAuthRow
		var own oauthState
		st := &r.status
		if err := rows.Scan(&st.ProjectID, &st.ProjectName, &st.AccountID, &st.AccountName,
			&own.connected, &own.at, &own.lastError, &r.account.connected, &r.account.at, &r.account.lastError); err != nil {
			return nil, err
		}
		if st.AccountName == "" {
			st.AccountName = DefaultAccountName
		}
		st.Scope, st.LastError = ScopeProject, own.lastError
		switch {
		case own.connected:
			st.Via, st.Connected, st.ConnectedAt = ScopeProject, true, timePtr(own.at)
		case r.account.connected:
			st.Via, st.Connected, st.ConnectedAt = ScopeAccount, true, timePtr(r.account.at)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MCPOAuthConnections returns the item's sign-in state for the Library item page: first the Claude accounts
// used by the projects where the item is on (Default first, then by name), then those projects. A project
// where the item is on: an enabled install row, or a published "Default for all projects" item with no row.
func (s *Store) MCPOAuthConnections(itemID int64) ([]MCPOAuthStatus, error) {
	prows, err := s.oauthProjectRows(itemID, itemOnSQL, itemOnArgs(itemID)...)
	if err != nil {
		return nil, err
	}
	var accounts []MCPOAuthStatus
	seen := map[int64]int{} // account id -> index in accounts
	for _, r := range prows {
		if i, ok := seen[r.status.AccountID]; ok {
			accounts[i].Projects++
			continue
		}
		a := MCPOAuthStatus{Scope: ScopeAccount, AccountID: r.status.AccountID, Name: r.status.AccountName,
			ProjectID: r.status.ProjectID, Projects: 1, Connected: r.account.connected, LastError: r.account.lastError}
		if a.Connected {
			a.ConnectedAt = timePtr(r.account.at)
		}
		seen[a.AccountID] = len(accounts)
		accounts = append(accounts, a)
	}
	slices.SortStableFunc(accounts, func(x, y MCPOAuthStatus) int {
		if (x.AccountID == 0) != (y.AccountID == 0) { // Default first
			if x.AccountID == 0 {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	out := append([]MCPOAuthStatus{}, accounts...)
	for _, r := range prows {
		out = append(out, r.status)
	}
	return out, nil
}

// MCPOAuthProjectStatus is one project's effective sign-in state for the item (a project row of
// MCPOAuthConnections, whether or not the item is on there). When the project is not connected and its own
// connection has no error, LastError is the account connection's (why the shared sign-in was lost).
func (s *Store) MCPOAuthProjectStatus(itemID, projectID int64) (MCPOAuthStatus, error) {
	rows, err := s.oauthProjectRows(itemID, "p.id = ?", projectID)
	if err != nil {
		return MCPOAuthStatus{}, err
	}
	if len(rows) == 0 {
		return MCPOAuthStatus{}, ErrNotFound
	}
	st := rows[0].status
	if !st.Connected && st.LastError == "" {
		st.LastError = rows[0].account.lastError
	}
	return st, nil
}

// AccessMCPAuth is the kind of a sign-in card: a remote MCP server needs the user to sign in.
const AccessMCPAuth = "mcp_auth"

// MCPAuthDetail is the detail of a sign-in card: {"server":"<name>"}.
func MCPAuthDetail(server string) string {
	b, _ := json.Marshal(map[string]string{"server": server})
	return string(b)
}

// RecordMCPAuthRequest records that the agent needs the server's sign-in. There is one open row per
// (project, server): a repeat adds to the count and points the row at the latest agent and task.
func (s *Store) RecordMCPAuthRequest(projectID, agentID int64, taskID *int64, server string) error {
	detail := MCPAuthDetail(server)
	ts := now()
	res, err := s.db.Exec(`UPDATE access_requests SET count = count + 1, agent_id = ?, task_id = ?, updated_at = ?
		WHERE project_id = ? AND kind = ? AND detail = ? AND dismissed = 0`,
		agentID, nullPtr(taskID), ts, projectID, AccessMCPAuth, detail)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = s.db.Exec(`INSERT INTO access_requests (project_id, agent_id, task_id, tool, detail, prefix, kind, created_at, updated_at)
		VALUES (?, ?, ?, 'MCP', ?, '', ?, ?, ?)`, projectID, agentID, nullPtr(taskID), detail, AccessMCPAuth, ts, ts)
	return err
}

// ListOpenMCPAuthRequests returns the project's open sign-in cards for the server.
func (s *Store) ListOpenMCPAuthRequests(projectID int64, server string) ([]AccessRequest, error) {
	rows, err := s.db.Query(`SELECT `+accessCols+` FROM access_requests
		WHERE project_id = ? AND kind = ? AND detail = ? AND dismissed = 0 ORDER BY id`,
		projectID, AccessMCPAuth, MCPAuthDetail(server))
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
