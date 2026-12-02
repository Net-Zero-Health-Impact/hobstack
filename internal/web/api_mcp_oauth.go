package web

import (
	"context"
	"errors"
	"html/template"
	"log"
	"net/http"
	"slices"
	"time"

	"hobstack/internal/mcpauth"
	"hobstack/internal/store"
)

// Sign-in (OAuth) for remote MCP servers from Library (spec 2026-12-02-hobstack-mcp-oauth).
// The tokens stay in the store and in mcpauth: no route here ever writes one into a response.

const (
	oauthStartTimeout = 30 * time.Second // discovery + registration when Connect is pressed
	oauthProbeTimeout = 10 * time.Second // the "does it need a sign-in?" request at install
)

// oauthView is the sign-in state of a remote MCP item, as itemView shows it: each project where the item
// is on has its own connection.
type oauthView struct {
	Needed      bool                   `json:"needed"`      // the server asks for an OAuth sign-in (item.auth = "oauth")
	Connections []store.MCPOAuthStatus `json:"connections"` // one per project where the item is on (no secrets)
}

// projectOAuthView is one project's sign-in state for an item (GET /api/projects/{id}/library, Disconnect).
type projectOAuthView struct {
	Needed      bool       `json:"needed"`    // the server asks for an OAuth sign-in (item.auth = "oauth")
	Connected   bool       `json:"connected"` // the project has a token for it
	ConnectedAt *time.Time `json:"connectedAt"`
	LastError   string     `json:"lastError"` // why it was disconnected / the last refresh failed
}

// SetMCPAuth enables Connect / Disconnect for remote MCP servers, the /oauth/callback page and the
// /mcp-proxy/ routes. It also hooks the manager's callbacks: on connect / disconnect the team is told
// (sign-in cards, wake-ups) and the pages get the SSE event "mcp_auth".
func (s *Server) SetMCPAuth(m *mcpauth.Manager) {
	s.oauth = m
	s.oauthProbe = mcpauth.NeedsOAuth
	m.OnConnected(s.mcpConnected)
	m.OnDisconnected(s.mcpDisconnected)
}

// isRemoteMCP: only these items can sign in.
func isRemoteMCP(it store.LibraryItem) bool {
	return it.Kind == store.KindMCP && it.Transport == "remote" && it.URL != ""
}

// oauthViewOf builds the item's sign-in state (all its projects); nil for every item that is not a remote MCP server.
func (s *Server) oauthViewOf(it store.LibraryItem) (*oauthView, error) {
	if !isRemoteMCP(it) {
		return nil, nil
	}
	conns, err := s.st.MCPOAuthConnections(it.ID)
	if err != nil {
		return nil, err
	}
	return &oauthView{Needed: it.Auth == store.AuthOAuth, Connections: conns}, nil
}

// projectOAuthOf builds one project's sign-in state for the item; nil for every item that is not a remote MCP server.
func (s *Server) projectOAuthOf(projectID int64, it store.LibraryItem) (*projectOAuthView, error) {
	if !isRemoteMCP(it) {
		return nil, nil
	}
	v := &projectOAuthView{Needed: it.Auth == store.AuthOAuth}
	row, err := s.st.GetMCPOAuth(it.ID, projectID)
	if errors.Is(err, store.ErrNotFound) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	// only the status fields are copied: the row itself holds the secrets
	v.Connected = row.AccessToken != ""
	v.ConnectedAt, v.LastError = row.ConnectedAt, row.LastError
	return v, nil
}

// markOAuth: at install of a remote item without AUTH_TOKEN, asks the server whether it needs a sign-in
// (an unauthenticated initialize answered 401 Bearer) and marks the item "oauth". A network error or
// any other answer leaves it as it is. No probe while SetMCPAuth was not called (most tests).
func (s *Server) markOAuth(it *store.LibraryItem) {
	if s.oauthProbe == nil || !isRemoteMCP(*it) || it.Auth == store.AuthOAuth || slices.Contains(it.Secrets, "AUTH_TOKEN") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), oauthProbeTimeout)
	defer cancel()
	if !s.oauthProbe(ctx, it.URL) {
		return
	}
	if err := s.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
		log.Printf("library item %s: marking oauth: %v", it.Name, err)
		return
	}
	it.Auth = store.AuthOAuth
}

// oauthItem reads the {id} project and the {item} item of the OAuth routes; it writes the error response
// and returns false when they can't be used.
func (s *Server) oauthItem(w http.ResponseWriter, r *http.Request) (store.Project, store.LibraryItem, bool) {
	if s.oauth == nil {
		writeErr(w, http.StatusServiceUnavailable, "MCP sign-in is not available")
		return store.Project{}, store.LibraryItem{}, false
	}
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return store.Project{}, store.LibraryItem{}, false
	}
	p, err := s.st.GetProject(pid)
	if err != nil {
		fail(w, err)
		return store.Project{}, store.LibraryItem{}, false
	}
	id, err := idValue(r.PathValue("item"))
	if err != nil {
		fail(w, err)
		return store.Project{}, store.LibraryItem{}, false
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return store.Project{}, store.LibraryItem{}, false
	}
	if !isRemoteMCP(it) {
		fail(w, badRequest("Only remote MCP servers can sign in."))
		return store.Project{}, store.LibraryItem{}, false
	}
	return p, it, true
}

// startOAuth: POST /api/projects/{id}/library/{item}/oauth/start -> {url}, the address the UI opens for
// the sign-in. The connection it makes belongs to that project only.
func (s *Server) startOAuth(w http.ResponseWriter, r *http.Request) {
	p, it, ok := s.oauthItem(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), oauthStartTimeout)
	defer cancel()
	u, err := s.oauth.Start(ctx, it.ID, p.ID)
	if err != nil {
		// mcpauth's errors are written for the user and carry no secret
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
}

// disconnectOAuth: DELETE /api/projects/{id}/library/{item}/oauth -> the project's sign-in state.
// The project's tokens go, its client registration stays; other projects keep their connections.
// When it was connected, the manager's OnDisconnected callback tells the team and the page (once);
// otherwise only the page is told (last_error changed).
func (s *Server) disconnectOAuth(w http.ResponseWriter, r *http.Request) {
	p, it, ok := s.oauthItem(w, r)
	if !ok {
		return
	}
	was, err := s.st.MCPOAuthConnected(it.ID, p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	s.oauth.Invalidate(it.ID, p.ID, "Disconnected by you.")
	if !was {
		s.publishMCPAuth(it.ID, p.ID)
	}
	v, err := s.projectOAuthOf(p.ID, it)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// callbackPage is the small page the browser lands on after the sign-in. html/template escapes every
// value (the error text may come from the authorization server).
var callbackPage = template.Must(template.New("cb").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} — HobStack</title>
<style>
body{font-family:-apple-system,system-ui,sans-serif;background:#f4f6f9;color:#1e293b;display:flex;min-height:100vh;margin:0;align-items:center;justify-content:center}
@media (prefers-color-scheme:dark){body{background:#0f172a;color:#e2e8f0}}
main{max-width:520px;padding:24px;text-align:center}
h1{font-size:20px;margin:0 0 8px}
p{margin:0;opacity:.8;line-height:1.5}
</style></head>
<body><main><h1>{{.Title}}</h1>{{if .Detail}}<p>{{.Detail}}</p>{{end}}</main></body></html>`))

// oauthCallback: GET /oauth/callback?code&state (or ?error&error_description), where the authorization
// server sends the browser back. The page never shows the code, the state or a token.
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), oauthStartTimeout)
	defer cancel()
	// Finish calls OnConnected (mcpConnected) on success, before it returns
	itemID, projectID, err := s.oauth.Finish(ctx, r.URL.Query())

	name := "the MCP server"
	if itemID != 0 {
		if it, gerr := s.st.GetLibraryItem(itemID); gerr == nil {
			name = it.Name
		}
	}
	// the connection belongs to one project: the page names it ("atlassian for ApiUnit")
	if projectID != 0 {
		if p, gerr := s.st.GetProject(projectID); gerr == nil {
			name += " for " + p.Name
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // the address has the code
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	data := struct{ Title, Detail string }{}
	status := http.StatusOK
	if err != nil {
		status = http.StatusBadRequest
		data.Title = "Couldn't connect to " + name + ": " + err.Error()
		data.Detail = "You can close this tab and try Connect again in HobStack."
	} else {
		data.Title = "Connected to " + name + ". You can close this tab."
	}
	w.WriteHeader(status)
	if err := callbackPage.Execute(w, data); err != nil {
		log.Printf("oauth callback page: %v", err)
	}
}

// mcpConnected is the manager's OnConnected: the item becomes "oauth" (so runs go through the proxy),
// the team closes the project's sign-in cards and wakes its agents, the pages refresh. A team error is
// only logged: the sign-in itself worked.
func (s *Server) mcpConnected(itemID, projectID int64) {
	it, err := s.st.GetLibraryItem(itemID)
	if err != nil {
		log.Printf("mcp connected: item %d: %v", itemID, err)
		return
	}
	if it.Auth != store.AuthOAuth {
		if err := s.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
			log.Printf("mcp connected %s: marking oauth: %v", it.Name, err)
		}
	}
	if s.team != nil {
		if err := s.team.MCPConnected(projectID, it.Name); err != nil {
			log.Printf("mcp connected %s (project %d): %v", it.Name, projectID, err)
		}
	}
	s.publishMCPAuth(itemID, projectID)
}

// mcpDisconnected is the manager's OnDisconnected (Disconnect, a refused refresh, a final 401 in the proxy),
// for one project's connection.
func (s *Server) mcpDisconnected(itemID, projectID int64) {
	if it, err := s.st.GetLibraryItem(itemID); err == nil && s.team != nil {
		s.team.MCPDisconnected(projectID, it.Name)
	}
	s.publishMCPAuth(itemID, projectID)
}

// publishMCPAuth sends "mcp_auth" {itemId} to the project's page (its Instructions > MCP servers and
// Needs you refresh from it). The Library item page has no stream: it re-reads on focus.
func (s *Server) publishMCPAuth(itemID, projectID int64) {
	s.hub.Publish(projectID, "mcp_auth", map[string]int64{"itemId": itemID})
}

// serveMCPProxy: /mcp-proxy/<secret>/<projectID>/<name>[/...], the manager's proxy (404 while sign-in is not wired).
func (s *Server) serveMCPProxy(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		http.NotFound(w, r)
		return
	}
	s.oauth.ProxyHandler().ServeHTTP(w, r)
}
