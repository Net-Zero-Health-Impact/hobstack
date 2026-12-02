package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hobstack/internal/mcpauth"
	"hobstack/internal/store"
)

// fakeOAuthServer is a remote MCP server and its authorization server in one: POST /mcp answers 401 with
// a Bearer challenge, then the metadata, the registration and the token endpoints of the MCP auth spec.
func fakeOAuthServer(t *testing.T) *httptest.Server {
	t.Helper()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+ts.URL+`/prm"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "/prm":
			json.NewEncoder(w).Encode(map[string]any{"resource": ts.URL + "/mcp", "authorization_servers": []string{ts.URL}})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(map[string]any{"issuer": ts.URL, "authorization_endpoint": ts.URL + "/authorize",
				"token_endpoint": ts.URL + "/token", "registration_endpoint": ts.URL + "/register",
				"code_challenge_methods_supported": []string{"S256"}})
		case "/register":
			json.NewEncoder(w).Encode(map[string]any{"client_id": "cid-1"})
		case "/token":
			json.NewEncoder(w).Encode(map[string]any{"access_token": "at-SECRET-1", "refresh_token": "rt-SECRET-1", "expires_in": 3600})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

// setupOAuth: Library + the OAuth manager on the test server's address.
func setupOAuth(t *testing.T) *libEnv {
	t.Helper()
	e := setupLib(t)
	e.srv.SetMCPAuth(mcpauth.New(e.st, e.ts.URL))
	return e
}

// addMCPItem adds a published MCP item straight to the store (remote when url is set).
func addMCPItem(t *testing.T, st *store.Store, name, url string) store.LibraryItem {
	t.Helper()
	it := store.LibraryItem{Kind: store.KindMCP, Name: name, Description: "d", MadeBy: "You", Status: store.ItemPublished,
		Transport: "local", Command: "env"}
	if url != "" {
		it.Transport, it.Command, it.URL = "remote", "", url
	}
	if err := st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	return it
}

// installIn installs the item in the project (a version is added the first time).
func installIn(t *testing.T, st *store.Store, itemID, projectID int64) {
	t.Helper()
	vs, err := st.ListLibraryVersions(itemID)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) == 0 {
		v := store.LibraryVersion{ItemID: itemID, Version: "v1", Dir: t.TempDir()}
		if err := st.AddLibraryVersion(&v); err != nil {
			t.Fatal(err)
		}
		vs = []store.LibraryVersion{v}
	}
	if err := st.Install(projectID, itemID, vs[0].ID); err != nil {
		t.Fatal(err)
	}
}

// oauthPath is the project's sign-in route for the item.
func oauthPath(projectID, itemID int64) string {
	return "/api/projects/" + itoa(projectID) + "/library/" + itoa(itemID) + "/oauth"
}

func TestOAuthStartRefusesLocalItem(t *testing.T) {
	e := setupOAuth(t)
	p := e.project(t)
	it := addMCPItem(t, e.st, "vehicles", "")
	code, raw := e.do(t, "POST", oauthPath(p.ID, it.ID)+"/start", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("local item: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", oauthPath(p.ID, 999)+"/start", nil); code != http.StatusNotFound {
		t.Fatalf("missing item: %d", code)
	}
	remote := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	if code, _ := e.do(t, "POST", oauthPath(999, remote.ID)+"/start", nil); code != http.StatusNotFound {
		t.Fatalf("missing project: %d", code)
	}
	if code, _ := e.do(t, "DELETE", oauthPath(999, remote.ID), nil); code != http.StatusNotFound {
		t.Fatalf("missing project (disconnect): %d", code)
	}
}

func TestOAuthCallbackBadState(t *testing.T) {
	e := setupOAuth(t)
	code, _, raw := e.get(t, "/oauth/callback?code=code-SECRET&state=state-SECRET")
	if code != http.StatusBadRequest {
		t.Fatalf("bad state: %d %s", code, raw)
	}
	body := string(raw)
	if !strings.Contains(body, "Couldn&#39;t connect") && !strings.Contains(body, "Couldn't connect") {
		t.Fatalf("no error text: %s", body)
	}
	if strings.Contains(body, "code-SECRET") || strings.Contains(body, "state-SECRET") {
		t.Fatalf("the page repeats the code or the state: %s", body)
	}
}

func TestOAuthCallbackEscapesServerError(t *testing.T) {
	e := setupOAuth(t)
	code, _, raw := e.get(t, "/oauth/callback?error=access_denied&error_description="+url.QueryEscape("<script>alert(1)</script>"))
	if code != http.StatusBadRequest {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "<script>alert") {
		t.Fatalf("not escaped: %s", raw)
	}
}

func TestOAuthItemViewHasNoTokens(t *testing.T) {
	e := setupOAuth(t)
	p := e.project(t)
	it := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	installIn(t, e.st, it.ID, p.ID)
	if err := e.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := e.st.SaveMCPOAuth(store.MCPOAuth{ItemID: it.ID, Scope: store.ScopeProject, ScopeID: p.ID, ClientID: "cid-SECRET", ClientSecret: "cs-SECRET",
		AccessToken: "at-SECRET", RefreshToken: "rt-SECRET", ConnectedAt: &now}); err != nil {
		t.Fatal(err)
	}
	cur, err := e.st.GetLibraryItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	view, err := e.srv.itemViewOf(cur, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	_, _, detail := e.get(t, "/api/library/"+itoa(it.ID))
	_, _, list := e.get(t, "/api/library?kind=mcp")
	for _, body := range []string{string(raw), string(detail), string(list)} {
		for _, secret := range []string{"at-SECRET", "rt-SECRET", "cs-SECRET", "access_token", "refresh_token"} {
			if strings.Contains(body, secret) {
				t.Fatalf("%q in %s", secret, body)
			}
		}
	}
	var got struct {
		OAuth *oauthView `json:"oauth"`
	}
	json.Unmarshal(detail, &got)
	// the project's account (Default) first, then the project with its own connection
	if got.OAuth == nil || !got.OAuth.Needed || len(got.OAuth.Connections) != 2 {
		t.Fatalf("oauth view: %s", detail)
	}
	if c := got.OAuth.Connections[0]; c.Scope != store.ScopeAccount || c.AccountID != 0 || c.Name != "Default" || c.Connected {
		t.Fatalf("account: %+v", c)
	}
	if c := got.OAuth.Connections[1]; c.Scope != store.ScopeProject || c.ProjectID != p.ID || c.ProjectName != p.Name ||
		!c.Connected || c.ConnectedAt == nil || c.Via != store.ScopeProject {
		t.Fatalf("connection: %+v", c)
	}

	// a local item has no oauth block
	local := addMCPItem(t, e.st, "vehicles", "")
	_, _, lraw := e.get(t, "/api/library/"+itoa(local.ID))
	if strings.Contains(string(lraw), `"oauth"`) {
		t.Fatalf("local item with oauth: %s", lraw)
	}
}

func TestOAuthInstallMarksItem(t *testing.T) {
	e := setupOAuth(t)
	as := fakeOAuthServer(t)
	code, raw := e.do(t, "POST", "/api/library/install-mcp", map[string]any{"name": "atl", "description": "Atlassian",
		"kind": "remote", "url": as.URL + "/mcp"})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	if it, _ := e.st.FindLibraryItem(store.KindMCP, "atl"); it.Auth != store.AuthOAuth {
		t.Fatalf("auth = %q", it.Auth)
	}
	var view struct {
		Auth  string     `json:"auth"`
		OAuth *oauthView `json:"oauth"`
	}
	json.Unmarshal(raw, &view)
	if view.Auth != store.AuthOAuth || view.OAuth == nil || !view.OAuth.Needed || len(view.OAuth.Connections) != 0 {
		t.Fatalf("response: %s", raw)
	}

	// with AUTH_TOKEN the server keeps its static header: no probe, no oauth
	code, raw = e.do(t, "POST", "/api/library/install-mcp", map[string]any{"name": "atl2", "description": "A",
		"kind": "remote", "url": as.URL + "/mcp", "secrets": []string{"AUTH_TOKEN"}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	if it, _ := e.st.FindLibraryItem(store.KindMCP, "atl2"); it.Auth != "" {
		t.Fatalf("AUTH_TOKEN item auth = %q", it.Auth)
	}

	// POST /api/library (user-made item) marks it too
	code, raw = e.do(t, "POST", "/api/library", map[string]any{"kind": "mcp", "name": "atl3", "description": "A",
		"url": as.URL + "/mcp"})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	if it, _ := e.st.FindLibraryItem(store.KindMCP, "atl3"); it.Auth != store.AuthOAuth {
		t.Fatalf("POST /api/library auth = %q", it.Auth)
	}
}

// Connect / Disconnect go through the project's routes: the sign-in belongs to that project only. The item
// page lists both projects with their own status, and no token ever shows in the JSON.
func TestOAuthStartPerProject(t *testing.T) {
	e := setupOAuth(t)
	as := fakeOAuthServer(t)
	pa, pb := e.project(t), e.project(t)
	it := addMCPItem(t, e.st, "atl", as.URL+"/mcp")
	installIn(t, e.st, it.ID, pa.ID)
	installIn(t, e.st, it.ID, pb.ID)
	for _, p := range []store.Project{pa, pb} {
		agents, _ := e.st.ListAgents(p.ID)
		if err := e.st.RecordMCPAuthRequest(p.ID, agents[0].ID, nil, "atl"); err != nil {
			t.Fatal(err)
		}
	}
	events, cancel := e.srv.hub.Subscribe(pa.ID)
	defer cancel()

	state := startState(t, e, as, pa.ID, it.ID, "project")

	code, _, page := e.get(t, "/oauth/callback?code=code-1&state="+url.QueryEscape(state))
	if code != http.StatusOK || !strings.Contains(string(page), "Connected to atl") || !strings.Contains(string(page), pa.Name) {
		t.Fatalf("callback: %d %s", code, page)
	}
	for _, s := range []string{"at-SECRET-1", "rt-SECRET-1", "code-1", state} {
		if strings.Contains(string(page), s) {
			t.Fatalf("%q on the page", s)
		}
	}
	cur, _ := e.st.GetLibraryItem(it.ID)
	if cur.Auth != store.AuthOAuth {
		t.Fatalf("auth after connect = %q", cur.Auth)
	}
	if ok, _ := e.st.MCPOAuthConnected(store.ProjectConn(it.ID, pa.ID)); !ok {
		t.Fatal("A not connected")
	}
	if ok, _ := e.st.MCPOAuthConnected(store.ProjectConn(it.ID, pb.ID)); ok {
		t.Fatal("B connected by A's sign-in")
	}
	if open, _ := e.st.ListOpenMCPAuthRequests(pa.ID, "atl"); len(open) != 0 {
		t.Fatalf("A's sign-in cards still open: %+v", open)
	}
	if open, _ := e.st.ListOpenMCPAuthRequests(pb.ID, "atl"); len(open) != 1 {
		t.Fatalf("B's sign-in card was closed: %+v", open)
	}
	waitEvent(t, events, "mcp_auth")

	// the item page lists both projects with their status; the project library rows carry their own
	_, _, detail := e.get(t, "/api/library/"+itoa(it.ID))
	_, _, rowsA := e.get(t, "/api/projects/"+itoa(pa.ID)+"/library")
	_, _, rowsB := e.get(t, "/api/projects/"+itoa(pb.ID)+"/library")
	for _, body := range [][]byte{detail, rowsA, rowsB} {
		for _, secret := range []string{"at-SECRET-1", "rt-SECRET-1", "cid-1", "access_token", "refresh_token"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("%q in %s", secret, body)
			}
		}
	}
	var d struct {
		OAuth *oauthView `json:"oauth"`
	}
	json.Unmarshal(detail, &d)
	if d.OAuth == nil || len(d.OAuth.Connections) != 3 { // Default, then the two projects
		t.Fatalf("item view: %s", detail)
	}
	byProject := map[int64]store.MCPOAuthStatus{}
	for _, c := range d.OAuth.Connections {
		if c.Scope == store.ScopeProject {
			byProject[c.ProjectID] = c
		}
	}
	if a := byProject[pa.ID]; !a.Connected || a.ProjectName != pa.Name || a.ConnectedAt == nil {
		t.Fatalf("A: %+v", a)
	}
	if b := byProject[pb.ID]; b.Connected || b.ProjectName != pb.Name {
		t.Fatalf("B: %+v", b)
	}
	if r := projectOAuthRow(t, rowsA, it.ID); r == nil || !r.Needed || !r.Connected {
		t.Fatalf("A's row: %+v", r)
	}
	if r := projectOAuthRow(t, rowsB, it.ID); r == nil || !r.Needed || r.Connected {
		t.Fatalf("B's row: %+v", r)
	}

	// Disconnect A: tokens gone, the reason saved, the event sent; the answer is A's status
	code, raw := e.do(t, "DELETE", oauthPath(pa.ID, it.ID)+"?scope=project", nil)
	if code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", code, raw)
	}
	var off projectOAuthView
	json.Unmarshal(raw, &off)
	if off.Connected || off.LastError != "Disconnected by you." {
		t.Fatalf("disconnect answer: %s", raw)
	}
	if ok, _ := e.st.MCPOAuthConnected(store.ProjectConn(it.ID, pa.ID)); ok {
		t.Fatal("still connected")
	}
	row, _ := e.st.GetMCPOAuth(store.ProjectConn(it.ID, pa.ID))
	if row.LastError != "Disconnected by you." || row.ClientID != "cid-1" {
		t.Fatalf("row after disconnect: lastError %q, client %q", row.LastError, row.ClientID)
	}
	waitEvent(t, events, "mcp_auth")
}

// projectOAuthRow finds the item's row in GET /api/projects/{id}/library and returns its oauth block.
func projectOAuthRow(t *testing.T, raw []byte, itemID int64) *projectOAuthView {
	t.Helper()
	var rows []struct {
		Item struct {
			ID int64 `json:"id"`
		} `json:"item"`
		OAuth *projectOAuthView `json:"oauth"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Item.ID == itemID {
			return r.OAuth
		}
	}
	t.Fatalf("item %d missing: %s", itemID, raw)
	return nil
}

// waitEvent waits for an SSE event of the given type (other types are skipped).
func waitEvent(t *testing.T, ch <-chan []byte, typ string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case b := <-ch:
			var ev struct {
				Type string `json:"type"`
			}
			json.Unmarshal(b, &ev)
			if ev.Type == typ {
				return
			}
		case <-deadline:
			t.Fatalf("no %q event", typ)
		}
	}
}

func TestOAuthSignInCardHasServerAndItem(t *testing.T) {
	e := setupOAuth(t)
	p := e.project(t)
	agents, _ := e.st.ListAgents(p.ID)
	it := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	if err := e.st.RecordMCPAuthRequest(p.ID, agents[0].ID, nil, "atl"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RecordMCPAuthRequest(p.ID, agents[0].ID, nil, "gone"); err != nil { // not in Library
		t.Fatal(err)
	}
	_, _, raw := e.get(t, "/api/projects/"+itoa(p.ID))
	var got struct {
		Access []accessView `json:"access"`
	}
	json.Unmarshal(raw, &got)
	byServer := map[string]int64{}
	for _, a := range got.Access {
		if a.Kind == store.AccessMCPAuth {
			byServer[a.Server] = a.ItemID
		}
	}
	if len(byServer) != 2 || byServer["atl"] != it.ID || byServer["gone"] != 0 {
		t.Fatalf("cards: %+v (%s)", byServer, raw)
	}
}

func TestOAuthProxyRouteMounted(t *testing.T) {
	e := setupOAuth(t)
	// a wrong secret is a 404 from the proxy itself (and "GET /" does not serve a static file instead)
	for _, m := range []string{"GET", "POST", "DELETE"} {
		code, _ := e.do(t, m, "/mcp-proxy/wrong/1/atl", nil)
		if code != http.StatusNotFound {
			t.Fatalf("%s: %d", m, code)
		}
	}
}

// Instructions > MCP servers reads GET /api/projects/{id}/library: each row carries that project's sign-in
// state (for the "Sign in needed" label), and never a token.
func TestOAuthProjectLibraryHasStateNoTokens(t *testing.T) {
	e := setupOAuth(t)
	p := e.project(t)
	it := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	installIn(t, e.st, it.ID, p.ID)
	if err := e.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveMCPOAuth(store.MCPOAuth{ItemID: it.ID, Scope: store.ScopeProject, ScopeID: p.ID, ClientID: "cid-SECRET", ClientSecret: "cs-SECRET",
		AccessToken: "at-SECRET", RefreshToken: "rt-SECRET"}); err != nil {
		t.Fatal(err)
	}
	local := addMCPItem(t, e.st, "vehicles", "")
	_, _, raw := e.get(t, "/api/projects/"+itoa(p.ID)+"/library")
	for _, secret := range []string{"at-SECRET", "rt-SECRET", "cs-SECRET", "cid-SECRET", "access_token", "refresh_token"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("%q in %s", secret, raw)
		}
	}
	if r := projectOAuthRow(t, raw, it.ID); r == nil || !r.Needed || !r.Connected {
		t.Fatalf("remote item oauth: %+v (%s)", r, raw)
	}
	if r := projectOAuthRow(t, raw, local.ID); r != nil {
		t.Fatalf("local item with oauth: %s", raw)
	}
}

// startState starts a sign-in through the project's route with the given scope and returns the state
// from the authorization URL.
func startState(t *testing.T, e *libEnv, as *httptest.Server, projectID, itemID int64, scope string) string {
	t.Helper()
	code, raw := e.do(t, "POST", oauthPath(projectID, itemID)+"/start", map[string]string{"scope": scope})
	if code != http.StatusOK {
		t.Fatalf("start: %d %s", code, raw)
	}
	var start struct {
		URL string `json:"url"`
	}
	json.Unmarshal(raw, &start)
	authURL, err := url.Parse(start.URL)
	if err != nil || !strings.HasPrefix(start.URL, as.URL+"/authorize") {
		t.Fatalf("url: %q", start.URL)
	}
	return authURL.Query().Get("state")
}

// Connect for the project's Claude account: every project on that account without its own sign-in uses it
// (cards closed there), a project on another account does not. The item view lists the accounts and the
// projects with "via"; Disconnect takes ?scope=.
func TestOAuthStartAccount(t *testing.T) {
	e := setupOAuth(t)
	as := fakeOAuthServer(t)
	pa, pb, pc := e.project(t), e.project(t), e.project(t)
	it := addMCPItem(t, e.st, "atl", as.URL+"/mcp")
	work, err := e.st.AddAccount("Work", "tok-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SetProjectAccount(pc.ID, &work.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.Project{pa, pb, pc} {
		installIn(t, e.st, it.ID, p.ID)
		agents, _ := e.st.ListAgents(p.ID)
		if err := e.st.RecordMCPAuthRequest(p.ID, agents[0].ID, nil, "atl"); err != nil {
			t.Fatal(err)
		}
	}
	// the card names the project's account, for "For all projects on <account>"
	_, _, proj := e.get(t, "/api/projects/"+itoa(pc.ID))
	var pv struct {
		Access []accessView `json:"access"`
	}
	json.Unmarshal(proj, &pv)
	if len(pv.Access) != 1 || pv.Access[0].AccountName != "Work" {
		t.Fatalf("card: %s", proj)
	}

	if code, raw := e.do(t, "POST", oauthPath(pa.ID, it.ID)+"/start", map[string]string{"scope": "global"}); code != http.StatusBadRequest {
		t.Fatalf("unknown scope: %d %s", code, raw)
	}
	state := startState(t, e, as, pa.ID, it.ID, "account")
	code, _, page := e.get(t, "/oauth/callback?code=code-1&state="+url.QueryEscape(state))
	if code != http.StatusOK || !strings.Contains(string(page), "all projects on Default") {
		t.Fatalf("callback: %d %s", code, page)
	}
	if ok, _ := e.st.MCPOAuthConnected(store.AccountConn(it.ID, 0)); !ok {
		t.Fatal("Default not connected")
	}
	if ok, _ := e.st.MCPOAuthConnected(store.ProjectConn(it.ID, pa.ID)); ok {
		t.Fatal("an account sign-in made a project connection")
	}
	for _, p := range []store.Project{pa, pb} {
		if open, _ := e.st.ListOpenMCPAuthRequests(p.ID, "atl"); len(open) != 0 {
			t.Fatalf("%s's card still open", p.Name)
		}
	}
	if open, _ := e.st.ListOpenMCPAuthRequests(pc.ID, "atl"); len(open) != 1 {
		t.Fatal("the Work project's card was closed")
	}

	_, _, detail := e.get(t, "/api/library/"+itoa(it.ID))
	_, _, rowsB := e.get(t, "/api/projects/"+itoa(pb.ID)+"/library")
	for _, body := range [][]byte{detail, rowsB} {
		for _, secret := range []string{"at-SECRET-1", "rt-SECRET-1", "cid-1", "tok-1234567890"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("%q in %s", secret, body)
			}
		}
	}
	var d struct {
		OAuth *oauthView `json:"oauth"`
	}
	json.Unmarshal(detail, &d)
	cs := d.OAuth.Connections
	if len(cs) != 5 {
		t.Fatalf("connections: %s", detail)
	}
	if cs[0].Scope != store.ScopeAccount || cs[0].Name != "Default" || !cs[0].Connected || cs[0].Projects != 2 ||
		cs[1].Scope != store.ScopeAccount || cs[1].Name != "Work" || cs[1].Connected || cs[1].ProjectID != pc.ID {
		t.Fatalf("accounts: %+v %+v", cs[0], cs[1])
	}
	if cs[2].ProjectID != pa.ID || cs[2].Via != store.ScopeAccount || !cs[2].Connected || cs[2].AccountName != "Default" ||
		cs[4].ProjectID != pc.ID || cs[4].Via != "" || cs[4].Connected || cs[4].AccountName != "Work" {
		t.Fatalf("projects: %+v %+v", cs[2], cs[4])
	}
	if r := projectOAuthRow(t, rowsB, it.ID); r == nil || !r.Connected || r.Via != store.ScopeAccount || r.AccountName != "Default" {
		t.Fatalf("B's row: %+v", r)
	}

	if code, _ := e.do(t, "DELETE", oauthPath(pb.ID, it.ID)+"?scope=bogus", nil); code != http.StatusBadRequest {
		t.Fatalf("bad scope: %d", code)
	}
	code, raw := e.do(t, "DELETE", oauthPath(pb.ID, it.ID)+"?scope=account", nil)
	var off projectOAuthView
	json.Unmarshal(raw, &off)
	if code != http.StatusOK || off.Connected || off.Via != "" || off.LastError != "Disconnected by you." {
		t.Fatalf("disconnect: %d %s", code, raw)
	}
	if ok, _ := e.st.MCPOAuthConnected(store.AccountConn(it.ID, 0)); ok {
		t.Fatal("Default still connected")
	}
}
