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

// MCPOAuth is the OAuth registration and tokens of one library item.
// Everything but the status fields stays out of the JSON: the secrets never leave the API.
type MCPOAuth struct {
	ItemID        int64      `json:"-"`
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

const mcpOAuthCols = `item_id, client_id, client_secret, redirect_uri, token_endpoint, resource, scope,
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

// GetMCPOAuth returns the item's connection row. ErrNotFound if there is none.
func (s *Store) GetMCPOAuth(itemID int64) (MCPOAuth, error) {
	var o MCPOAuth
	var exp, conn sql.NullString
	err := s.db.QueryRow(`SELECT `+mcpOAuthCols+` FROM mcp_oauth WHERE item_id = ?`, itemID).Scan(
		&o.ItemID, &o.ClientID, &o.ClientSecret, &o.RedirectURI, &o.TokenEndpoint, &o.Resource, &o.Scope,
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

// SaveMCPOAuth writes the whole row (insert or replace).
func (s *Store) SaveMCPOAuth(o MCPOAuth) error {
	_, err := s.db.Exec(`INSERT INTO mcp_oauth (`+mcpOAuthCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id) DO UPDATE SET client_id = excluded.client_id, client_secret = excluded.client_secret,
		redirect_uri = excluded.redirect_uri, token_endpoint = excluded.token_endpoint, resource = excluded.resource,
		scope = excluded.scope, access_token = excluded.access_token, refresh_token = excluded.refresh_token,
		expires_at = excluded.expires_at, connected_at = excluded.connected_at, last_error = excluded.last_error`,
		o.ItemID, o.ClientID, o.ClientSecret, o.RedirectURI, o.TokenEndpoint, o.Resource, o.Scope,
		o.AccessToken, o.RefreshToken, timeArg(o.ExpiresAt), timeArg(o.ConnectedAt), o.LastError)
	return err
}

// ClearMCPOAuthTokens signs the item out (tokens gone) but keeps the client registration.
func (s *Store) ClearMCPOAuthTokens(itemID int64, lastError string) error {
	_, err := s.db.Exec(`UPDATE mcp_oauth SET access_token = '', refresh_token = '', expires_at = NULL,
		connected_at = NULL, last_error = ? WHERE item_id = ?`, lastError, itemID)
	return err
}

// MCPOAuthConnected says whether the item has an access token.
func (s *Store) MCPOAuthConnected(itemID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM mcp_oauth WHERE item_id = ? AND access_token <> '')`, itemID).Scan(&ok)
	return ok, err
}

// ListMCPOAuthExpiring returns the connected items that can refresh and whose token expires before the given time.
// The times are stored as UTC RFC 3339 text, so the string comparison orders them correctly.
func (s *Store) ListMCPOAuthExpiring(before time.Time) ([]int64, error) {
	return s.queryIDs(`SELECT item_id FROM mcp_oauth WHERE access_token <> '' AND refresh_token <> ''
		AND expires_at IS NOT NULL AND expires_at < ? ORDER BY item_id`, before.UTC().Format(time.RFC3339Nano))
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

// ListOpenMCPAuthRequests returns the open sign-in cards for the server, in all projects.
func (s *Store) ListOpenMCPAuthRequests(server string) ([]AccessRequest, error) {
	rows, err := s.db.Query(`SELECT `+accessCols+` FROM access_requests WHERE kind = ? AND detail = ? AND dismissed = 0 ORDER BY id`,
		AccessMCPAuth, MCPAuthDetail(server))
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
