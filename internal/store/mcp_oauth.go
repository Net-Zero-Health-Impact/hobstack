package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

// AuthOAuth is the value of LibraryItem.Auth for a remote MCP server that needs an OAuth sign-in.
const AuthOAuth = "oauth"

// SetLibraryItemAuth sets how the item signs in ("" = none / static headers, AuthOAuth).
func (s *Store) SetLibraryItemAuth(id int64, auth string) error {
	return mustAffect(s.db.Exec(`UPDATE library_items SET auth = ? WHERE id = ?`, auth, id))
}

// MCPOAuth is the OAuth registration and tokens of one library item in one project: each project signs
// in on its own (different projects can use different accounts).
// Everything but the status fields stays out of the JSON: the secrets never leave the API.
type MCPOAuth struct {
	ItemID        int64      `json:"-"`
	ProjectID     int64      `json:"-"`
	ClientID      string     `json:"-"`
	ClientSecret  string     `json:"-"`
	RedirectURI   string     `json:"-"`
	TokenEndpoint string     `json:"-"`
	Resource      string     `json:"-"`
	Scope         string     `json:"-"`
	AccessToken   string     `json:"-"`
	RefreshToken  string     `json:"-"`
	ExpiresAt     *time.Time `json:"-"`
	ConnectedAt   *time.Time `json:"connectedAt"`
	LastError     string     `json:"lastError"`
}

// MCPOAuthKey names one connection: a Library item in a project.
type MCPOAuthKey struct {
	ItemID    int64
	ProjectID int64
}

const mcpOAuthCols = `item_id, project_id, client_id, client_secret, redirect_uri, token_endpoint, resource, scope,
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

// GetMCPOAuth returns the item's connection row in the project. ErrNotFound if there is none.
func (s *Store) GetMCPOAuth(itemID, projectID int64) (MCPOAuth, error) {
	var o MCPOAuth
	var exp, conn sql.NullString
	err := s.db.QueryRow(`SELECT `+mcpOAuthCols+` FROM mcp_oauth WHERE item_id = ? AND project_id = ?`, itemID, projectID).Scan(
		&o.ItemID, &o.ProjectID, &o.ClientID, &o.ClientSecret, &o.RedirectURI, &o.TokenEndpoint, &o.Resource, &o.Scope,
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

// SaveMCPOAuth writes the whole row (insert or replace), keyed by (item, project).
func (s *Store) SaveMCPOAuth(o MCPOAuth) error {
	_, err := s.db.Exec(`INSERT INTO mcp_oauth (`+mcpOAuthCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id, project_id) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret,
		redirect_uri = excluded.redirect_uri, token_endpoint = excluded.token_endpoint, resource = excluded.resource,
		scope = excluded.scope, access_token = excluded.access_token, refresh_token = excluded.refresh_token,
		expires_at = excluded.expires_at, connected_at = excluded.connected_at, last_error = excluded.last_error`,
		o.ItemID, o.ProjectID, o.ClientID, o.ClientSecret, o.RedirectURI, o.TokenEndpoint, o.Resource, o.Scope,
		o.AccessToken, o.RefreshToken, timeArg(o.ExpiresAt), timeArg(o.ConnectedAt), o.LastError)
	return err
}

// ClearMCPOAuthTokens signs the project out of the item (tokens gone) but keeps the client registration.
func (s *Store) ClearMCPOAuthTokens(itemID, projectID int64, lastError string) error {
	_, err := s.db.Exec(`UPDATE mcp_oauth SET access_token = '', refresh_token = '', expires_at = NULL,
		connected_at = NULL, last_error = ? WHERE item_id = ? AND project_id = ?`, lastError, itemID, projectID)
	return err
}

// MCPOAuthConnected says whether the project has an access token for the item.
func (s *Store) MCPOAuthConnected(itemID, projectID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_oauth WHERE item_id = ? AND project_id = ? AND access_token <> '')`,
		itemID, projectID).Scan(&ok)
	return ok, err
}

// ListMCPOAuthExpiring returns the connections that can refresh and whose token expires before the given time.
// The times are stored as UTC RFC 3339 text, so the string comparison orders them correctly.
func (s *Store) ListMCPOAuthExpiring(before time.Time) ([]MCPOAuthKey, error) {
	rows, err := s.db.Query(`SELECT item_id, project_id FROM mcp_oauth WHERE access_token <> '' AND refresh_token <> ''
		AND expires_at IS NOT NULL AND expires_at < ? ORDER BY item_id, project_id`, before.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPOAuthKey
	for rows.Next() {
		var k MCPOAuthKey
		if err := rows.Scan(&k.ItemID, &k.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// MCPOAuthStatus is a project's sign-in state for an item, as the Library item page shows it (no secrets).
type MCPOAuthStatus struct {
	ProjectID   int64      `json:"projectId"`
	ProjectName string     `json:"projectName"`
	Connected   bool       `json:"connected"`
	ConnectedAt *time.Time `json:"connectedAt"`
	LastError   string     `json:"lastError"`
}

// MCPOAuthConnections returns the sign-in state of the item in every project where it is on: an enabled
// install row, or (for a published "Default for all projects" item with a version) no row at all, like
// EffectiveInstalls. Ordered by project id.
func (s *Store) MCPOAuthConnections(itemID int64) ([]MCPOAuthStatus, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.name, COALESCE(o.access_token <> '', 0), o.connected_at, COALESCE(o.last_error, '')
		FROM projects p
		LEFT JOIN mcp_oauth o ON o.item_id = ? AND o.project_id = p.id
		WHERE EXISTS (SELECT 1 FROM library_installs l WHERE l.project_id = p.id AND l.item_id = ? AND l.enabled = 1)
		   OR (NOT EXISTS (SELECT 1 FROM library_installs l WHERE l.project_id = p.id AND l.item_id = ?)
		       AND EXISTS (SELECT 1 FROM library_items i WHERE i.id = ? AND i.is_default = 1 AND i.status = ?)
		       AND EXISTS (SELECT 1 FROM library_versions v WHERE v.item_id = ?))
		ORDER BY p.id`, itemID, itemID, itemID, itemID, ItemPublished, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPOAuthStatus{}
	for rows.Next() {
		var st MCPOAuthStatus
		var conn sql.NullString
		if err := rows.Scan(&st.ProjectID, &st.ProjectName, &st.Connected, &conn, &st.LastError); err != nil {
			return nil, err
		}
		if st.Connected {
			st.ConnectedAt = timePtr(conn)
		}
		out = append(out, st)
	}
	return out, rows.Err()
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
