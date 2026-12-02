package web

import (
	"context"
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

// oauthView is the sign-in state of a remote MCP item, as itemView shows it. A sign-in belongs to one
// project or to one Claude account (shared by the projects on it); a project uses its own when connected,
// otherwise its account's.
type oauthView struct {
	Needed bool `json:"needed"` // the server asks for an OAuth sign-in (item.auth = "oauth")
	// Connections: the Claude accounts used by the projects where the item is on, then those projects
	// with their effective state and "via" (no secrets; see store.MCPOAuthStatus)
	Connections []store.MCPOAuthStatus `json:"connections"`
}

// projectOAuthView is one project's effective sign-in state for an item (GET /api/projects/{id}/library,
// Disconnect).
type projectOAuthView struct {
	Needed      bool       `json:"needed"`    // the server asks for an OAuth sign-in (item.auth = "oauth")
	Connected   bool       `json:"connected"` // the project has a token for it, its own or its account's
	Via         string     `json:"via"`       // "project" (its own), "account" (its Claude account's) or ""
	AccountID   int64      `json:"accountId"` // the project's Claude account (0 = Default)
	AccountName string     `json:"accountName"`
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

// projectOAuthOf builds one project's effective sign-in state for the item; nil for every item that is not a
// remote MCP server. The status comes from the store's status view, never from a row with secrets.
func (s *Server) projectOAuthOf(projectID int64, it store.LibraryItem) (*projectOAuthView, error) {
	if !isRemoteMCP(it) {
		return nil, nil
	}
	st, err := s.st.MCPOAuthProjectStatus(it.ID, projectID)
	if err != nil {
		return nil, err
	}
	return &projectOAuthView{Needed: it.Auth == store.AuthOAuth, Connected: st.Connected, Via: st.Via,
		AccountID: st.AccountID, AccountName: st.AccountName, ConnectedAt: st.ConnectedAt, LastError: st.LastError}, nil
}

// oauthConn turns the scope a request names ("project", "account"; "" = "project") into the connection key
// for the item in the project: the project's own, or the one of the project's Claude account.
func (s *Server) oauthConn(scope string, p store.Project, it store.LibraryItem) (store.MCPOAuthKey, error) {
	switch scope {
	case "", store.ScopeProject:
		return store.ProjectConn(it.ID, p.ID), nil
	case store.ScopeAccount:
		accountID, err := s.st.ProjectAccountID(p.ID)
		if err != nil {
			return store.MCPOAuthKey{}, err
		}
		return store.AccountConn(it.ID, accountID), nil
	}
	return store.MCPOAuthKey{}, badRequest(`scope must be "project" or "account"`)
}

// accountName is the name of a Claude account (0 = Default), for the pages and the callback page.
func (s *Server) accountName(id int64) string {
	if id == 0 {
		return store.DefaultAccountName
	}
	if a, err := s.st.Account(id); err == nil {
		return a.Name
	}
	return "an account"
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

// startOAuth: POST /api/projects/{id}/library/{item}/oauth/start {scope} -> {url}, the address the UI opens
// for the sign-in. scope "project" (the default): the connection belongs to that project only; "account":
// it belongs to the project's Claude account, so every project on that account without its own uses it.
func (s *Server) startOAuth(w http.ResponseWriter, r *http.Request) {
	p, it, ok := s.oauthItem(w, r)
	if !ok {
		return
	}
	var body struct {
		Scope string `json:"scope"`
	}
	if err := decodeOptional(r, &body); err != nil {
		fail(w, err)
		return
	}
	k, err := s.oauthConn(body.Scope, p, it)
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), oauthStartTimeout)
	defer cancel()
	u, err := s.oauth.Start(ctx, k)
	if err != nil {
		// mcpauth's errors are written for the user and carry no secret
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u})
}

// disconnectOAuth: DELETE /api/projects/{id}/library/{item}/oauth?scope=project|account -> the project's
// sign-in state. The connection's tokens go (the project's own, or its Claude account's), its client
// registration stays; the other connections stay. When it was connected, the manager's OnDisconnected
// callback tells the team and the pages (once); otherwise only this project's page is told (last_error changed).
func (s *Server) disconnectOAuth(w http.ResponseWriter, r *http.Request) {
	p, it, ok := s.oauthItem(w, r)
	if !ok {
		return
	}
	k, err := s.oauthConn(r.URL.Query().Get("scope"), p, it)
	if err != nil {
		fail(w, err)
		return
	}
	was, err := s.st.MCPOAuthConnected(k)
	if err != nil {
		fail(w, err)
		return
	}
	s.oauth.Invalidate(k, "Disconnected by you.")
	if !was {
		s.hub.Publish(p.ID, "mcp_auth", map[string]int64{"itemId": it.ID})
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
	k, err := s.oauth.Finish(ctx, r.URL.Query())

	name := "the MCP server"
	if k.ItemID != 0 {
		if it, gerr := s.st.GetLibraryItem(k.ItemID); gerr == nil {
			name = it.Name
		}
		// the page names whose connection it is ("atlassian for ApiUnit", "atlassian for all projects on Work")
		switch k.Scope {
		case store.ScopeProject:
			if p, gerr := s.st.GetProject(k.ScopeID); gerr == nil {
				name += " for " + p.Name
			}
		case store.ScopeAccount:
			name += " for all projects on " + s.accountName(k.ScopeID)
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
// the team closes the sign-in cards and wakes the agents in the projects that use the connection, the pages
// refresh. A team error is only logged: the sign-in itself worked.
func (s *Server) mcpConnected(k store.MCPOAuthKey) {
	it, err := s.st.GetLibraryItem(k.ItemID)
	if err != nil {
		log.Printf("mcp connected: item %d: %v", k.ItemID, err)
		return
	}
	if it.Auth != store.AuthOAuth {
		if err := s.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
			log.Printf("mcp connected %s: marking oauth: %v", it.Name, err)
		}
	}
	if s.team != nil {
		if err := s.team.MCPConnected(k, it.Name); err != nil {
			log.Printf("mcp connected %s (%s %d): %v", it.Name, k.Scope, k.ScopeID, err)
		}
	}
	s.publishMCPAuth(k)
}

// mcpDisconnected is the manager's OnDisconnected (Disconnect, a refused refresh, a final 401 in the proxy),
// for one connection (a project's or an account's).
func (s *Server) mcpDisconnected(k store.MCPOAuthKey) {
	if it, err := s.st.GetLibraryItem(k.ItemID); err == nil && s.team != nil {
		s.team.MCPDisconnected(k, it.Name)
	}
	s.publishMCPAuth(k)
}

// publishMCPAuth sends "mcp_auth" {itemId} to the pages of the projects that use the connection (their
// Instructions > MCP servers and Needs you refresh from it); for a project's connection, that project only.
// The Library item page has no stream: it re-reads on focus.
func (s *Server) publishMCPAuth(k store.MCPOAuthKey) {
	pids, err := s.st.MCPOAuthUsers(k)
	if err != nil {
		log.Printf("mcp sign-in event: %v", err)
		return
	}
	for _, pid := range pids {
		s.hub.Publish(pid, "mcp_auth", map[string]int64{"itemId": k.ItemID})
	}
}

// serveMCPProxy: /mcp-proxy/<secret>/<projectID>/<name>[/...], the manager's proxy (404 while sign-in is not wired).
func (s *Server) serveMCPProxy(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		http.NotFound(w, r)
		return
	}
	s.oauth.ProxyHandler().ServeHTTP(w, r)
}
