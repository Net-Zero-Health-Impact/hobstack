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

func TestOAuthStartRefusesLocalItem(t *testing.T) {
	e := setupOAuth(t)
	it := addMCPItem(t, e.st, "vehicles", "")
	code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/oauth/start", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("local item: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/library/999/oauth/start", nil); code != http.StatusNotFound {
		t.Fatalf("missing item: %d", code)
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
	it := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	if err := e.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := e.st.SaveMCPOAuth(store.MCPOAuth{ItemID: it.ID, ClientID: "cid-SECRET", ClientSecret: "cs-SECRET",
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
	if got.OAuth == nil || !got.OAuth.Needed || !got.OAuth.Connected || got.OAuth.ConnectedAt == nil {
		t.Fatalf("oauth view: %s", detail)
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
	if view.Auth != store.AuthOAuth || view.OAuth == nil || !view.OAuth.Needed || view.OAuth.Connected {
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

func TestOAuthConnectAndDisconnect(t *testing.T) {
	e := setupOAuth(t)
	as := fakeOAuthServer(t)
	p := e.project(t)
	agents, _ := e.st.ListAgents(p.ID)
	it := addMCPItem(t, e.st, "atl", as.URL+"/mcp")
	if err := e.st.RecordMCPAuthRequest(p.ID, agents[0].ID, nil, "atl"); err != nil {
		t.Fatal(err)
	}
	events, cancel := e.srv.hub.Subscribe(p.ID)
	defer cancel()

	code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/oauth/start", nil)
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
	state := authURL.Query().Get("state")

	code, _, page := e.get(t, "/oauth/callback?code=code-1&state="+url.QueryEscape(state))
	if code != http.StatusOK || !strings.Contains(string(page), "Connected to atl.") {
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
	if ok, _ := e.st.MCPOAuthConnected(it.ID); !ok {
		t.Fatal("not connected")
	}
	if open, _ := e.st.ListOpenMCPAuthRequests("atl"); len(open) != 0 {
		t.Fatalf("sign-in cards still open: %+v", open)
	}
	waitEvent(t, events, "mcp_auth")

	// Disconnect: tokens gone, the reason saved, the event sent
	code, raw = e.do(t, "DELETE", "/api/library/"+itoa(it.ID)+"/oauth", nil)
	if code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", code, raw)
	}
	if ok, _ := e.st.MCPOAuthConnected(it.ID); ok {
		t.Fatal("still connected")
	}
	row, _ := e.st.GetMCPOAuth(it.ID)
	if row.LastError != "Disconnected by you." || row.ClientID != "cid-1" {
		t.Fatalf("row after disconnect: lastError %q, client %q", row.LastError, row.ClientID)
	}
	waitEvent(t, events, "mcp_auth")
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
		code, _ := e.do(t, m, "/mcp-proxy/wrong/atl", nil)
		if code != http.StatusNotFound {
			t.Fatalf("%s: %d", m, code)
		}
	}
}

// Instructions > MCP servers reads GET /api/projects/{id}/library: its items carry the sign-in state
// (for the "Sign in needed" label), and never a token.
func TestOAuthProjectLibraryHasStateNoTokens(t *testing.T) {
	e := setupOAuth(t)
	p := e.project(t)
	it := addMCPItem(t, e.st, "atl", "https://mcp.example.com/mcp")
	if err := e.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveMCPOAuth(store.MCPOAuth{ItemID: it.ID, ClientID: "cid-SECRET", ClientSecret: "cs-SECRET",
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
	var rows []struct {
		Item struct {
			ID    int64      `json:"id"`
			OAuth *oauthView `json:"oauth"`
		} `json:"item"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, r := range rows {
		switch r.Item.ID {
		case it.ID:
			seen++
			if r.Item.OAuth == nil || !r.Item.OAuth.Needed || !r.Item.OAuth.Connected {
				t.Fatalf("remote item oauth: %+v (%s)", r.Item.OAuth, raw)
			}
		case local.ID:
			seen++
			if r.Item.OAuth != nil {
				t.Fatalf("local item with oauth: %s", raw)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("items missing: %s", raw)
	}
}
