package mcpauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hobstack/internal/store"
)

const testBase = "http://127.0.0.1:7777"

// fakeServer plays both the MCP resource server and its authorization server.
type fakeServer struct {
	srv *httptest.Server

	headerMetadata bool   // WWW-Authenticate carries resource_metadata
	headerScope    string // scope param in WWW-Authenticate ("" = none)
	noRegistration bool   // AS metadata has no registration_endpoint

	mu          sync.Mutex
	dcrCalls    int
	dcrBody     map[string]any
	tokenForms  []url.Values
	refreshHits atomic.Int32
	tokenStatus int    // status for refresh requests (0 = 200)
	tokenError  string // error code for a failed refresh
	prmResource string // resource declared in the PRM ("" = <srv>/mcp)
	refreshGate func() // called inside a refresh request before it answers (nil = none)
}

func newFake(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{headerMetadata: true}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	base := f.srv.URL

	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		withMeta, scope := f.headerMetadata, f.headerScope
		f.mu.Unlock()
		h := `Bearer realm="x"`
		if withMeta {
			h += fmt.Sprintf(`, resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, base)
		}
		if scope != "" {
			h += fmt.Sprintf(`, scope="%s"`, scope)
		}
		w.Header().Set("WWW-Authenticate", h)
		w.WriteHeader(http.StatusUnauthorized)
	})
	prm := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		resource := f.prmResource
		f.mu.Unlock()
		if resource == "" {
			resource = base + "/mcp"
		}
		writeJSON(w, map[string]any{
			"resource":              resource,
			"authorization_servers": []string{base + "/tenant"},
			"scopes_supported":      []string{"read", "offline_access"},
		})
	}
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		withMeta := f.headerMetadata
		f.mu.Unlock()
		if !withMeta {
			// The root-fallback test must not find the path-inserted document.
			http.NotFound(w, r)
			return
		}
		prm(w, r)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", prm)
	mux.HandleFunc("/.well-known/oauth-authorization-server/tenant", func(w http.ResponseWriter, r *http.Request) {
		m := map[string]any{
			"issuer":                           base + "/tenant",
			"authorization_endpoint":           base + "/authorize",
			"token_endpoint":                   base + "/oauth/token",
			"code_challenge_methods_supported": []string{"S256"},
		}
		f.mu.Lock()
		noReg := f.noRegistration
		f.mu.Unlock()
		if !noReg {
			m["registration_endpoint"] = base + "/tenant/dcr/register"
		}
		writeJSON(w, m)
	})
	mux.HandleFunc("/tenant/dcr/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.dcrCalls++
		f.dcrBody = body
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"client_id": "client-1"})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		t.Error("authorize endpoint must not be called by the server side")
	})
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.tokenForms = append(f.tokenForms, r.PostForm)
		status, code := f.tokenStatus, f.tokenError
		f.mu.Unlock()
		if r.PostForm.Get("grant_type") == "refresh_token" {
			f.refreshHits.Add(1)
			time.Sleep(50 * time.Millisecond) // let the concurrent callers pile up
			f.mu.Lock()
			gate := f.refreshGate
			f.mu.Unlock()
			if gate != nil {
				gate()
			}
			if status != 0 {
				w.WriteHeader(status)
				writeJSON(w, map[string]any{"error": code, "error_description": "token revoked"})
				return
			}
			writeJSON(w, map[string]any{"access_token": "access-2", "refresh_token": "refresh-2",
				"token_type": "Bearer", "expires_in": 3600})
			return
		}
		writeJSON(w, map[string]any{"access_token": "access-1", "refresh_token": "refresh-1",
			"token_type": "Bearer", "expires_in": 3600})
	})
	return f
}

// set changes the fake's behavior under its lock (the handlers run on other goroutines).
func (f *fakeServer) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newItem(t *testing.T, s *store.Store, u string) int64 {
	t.Helper()
	it := store.LibraryItem{Kind: store.KindMCP, Name: "atlas", Status: store.ItemPublished, Transport: "remote", URL: u}
	if err := s.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	return it.ID
}

// newProjectID makes a project (the connections belong to a project).
func newProjectID(t *testing.T, s *store.Store, name string) int64 {
	t.Helper()
	p := store.Project{Name: name, Workdir: t.TempDir()}
	if _, err := s.CreateProject(&p); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// setup returns a manager, the fake server, a remote item pointing at it and a project.
func setup(t *testing.T) (*Manager, *fakeServer, int64, int64) {
	t.Helper()
	f := newFake(t)
	s := newTestStore(t)
	id := newItem(t, s, f.srv.URL+"/mcp")
	return New(s, testBase), f, id, newProjectID(t, s, "Alpha")
}

func TestNeedsOAuth(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	if !NeedsOAuth(ctx, f.srv.URL+"/mcp") {
		t.Error("401 + Bearer should need OAuth")
	}
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{}) }))
	defer ok.Close()
	if NeedsOAuth(ctx, ok.URL) {
		t.Error("200 should not need OAuth")
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	if NeedsOAuth(ctx, deadURL) {
		t.Error("connection error should not need OAuth")
	}
}

func TestStartBuildsAuthURL(t *testing.T) {
	m, f, id, pid := setup(t)
	raw, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/authorize" {
		t.Errorf("path = %q", u.Path)
	}
	q := u.Query()
	want := map[string]string{
		"response_type":         "code",
		"client_id":             "client-1",
		"redirect_uri":          testBase + "/oauth/callback",
		"code_challenge_method": "S256",
		"resource":              f.srv.URL + "/mcp",
		"scope":                 "read offline_access",
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
	if len(q.Get("state")) < 32 || len(q.Get("code_challenge")) < 43 {
		t.Errorf("state / code_challenge too short: %q %q", q.Get("state"), q.Get("code_challenge"))
	}
	f.mu.Lock()
	body := f.dcrBody
	f.mu.Unlock()
	if r, _ := body["redirect_uris"].([]any); len(r) != 1 || r[0] != testBase+"/oauth/callback" {
		t.Errorf("redirect_uris = %v", body["redirect_uris"])
	}
	if body["token_endpoint_auth_method"] != "none" {
		t.Errorf("auth method = %v", body["token_endpoint_auth_method"])
	}
	grants := fmt.Sprint(body["grant_types"])
	if !strings.Contains(grants, "authorization_code") || !strings.Contains(grants, "refresh_token") {
		t.Errorf("grant_types = %v", grants)
	}

	raw2, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	calls := f.dcrCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Errorf("DCR called %d times, want 1", calls)
	}
	u2, _ := url.Parse(raw2)
	if u2.Query().Get("state") == q.Get("state") {
		t.Error("state reused between flows")
	}
}

func TestStartScopeFromHeader(t *testing.T) {
	m, f, id, pid := setup(t)
	f.set(func() { f.headerScope = "mcp:read mcp:write" })
	raw, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	if got := u.Query().Get("scope"); got != "mcp:read mcp:write" {
		t.Errorf("scope = %q", got)
	}
}

func TestStartNoRegistrationEndpoint(t *testing.T) {
	m, f, id, pid := setup(t)
	f.set(func() { f.noRegistration = true })
	_, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err == nil || !strings.Contains(err.Error(), "pre-registered client") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartFallsBackToRootPRM(t *testing.T) {
	m, f, id, pid := setup(t)
	f.set(func() { f.headerMetadata = false })
	raw, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "client_id=client-1") {
		t.Errorf("url = %s", raw)
	}
}

func TestFinishExchangesCode(t *testing.T) {
	m, f, id, pid := setup(t)
	var connected atomic.Int64
	m.OnConnected(func(k store.MCPOAuthKey) { connected.Store(k.ItemID) })
	raw, err := m.Start(context.Background(), store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	state, challenge := u.Query().Get("state"), u.Query().Get("code_challenge")

	got, err := m.Finish(context.Background(), url.Values{"state": {state}, "code": {"abc"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != store.ProjectConn(id, pid) {
		t.Errorf("connection = %+v, want item %d / project %d", got, id, pid)
	}
	f.mu.Lock()
	form := f.tokenForms[len(f.tokenForms)-1]
	f.mu.Unlock()
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "abc" {
		t.Errorf("form = %v", form)
	}
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		t.Error("code_verifier does not match code_challenge")
	}
	if form.Get("resource") != f.srv.URL+"/mcp" || form.Get("redirect_uri") != testBase+"/oauth/callback" ||
		form.Get("client_id") != "client-1" {
		t.Errorf("form = %v", form)
	}
	row, err := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	if err != nil {
		t.Fatal(err)
	}
	if row.AccessToken != "access-1" || row.RefreshToken != "refresh-1" || row.ExpiresAt == nil || row.ConnectedAt == nil {
		t.Errorf("row = %+v", row)
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); !ok {
		t.Error("not connected")
	}
	if connected.Load() != id {
		t.Errorf("OnConnected got %d", connected.Load())
	}
	tok, err := m.Token(context.Background(), store.ProjectConn(id, pid))
	if err != nil || tok != "access-1" {
		t.Errorf("Token = %q, %v", tok, err)
	}
}

func TestFinishBadState(t *testing.T) {
	m, _, id, pid := setup(t)
	ctx := context.Background()
	if _, err := m.Finish(ctx, url.Values{"state": {"nope"}, "code": {"abc"}}); err == nil {
		t.Error("unknown state accepted")
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); ok {
		t.Error("connected after a bad state")
	}

	raw, _ := m.Start(ctx, store.ProjectConn(id, pid))
	u, _ := url.Parse(raw)
	state := u.Query().Get("state")
	if _, err := m.Finish(ctx, url.Values{"state": {state}, "code": {"abc"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Finish(ctx, url.Values{"state": {state}, "code": {"abc"}}); err == nil {
		t.Error("state used twice")
	}

	raw, _ = m.Start(ctx, store.ProjectConn(id, pid))
	u, _ = url.Parse(raw)
	state = u.Query().Get("state")
	later := time.Now().Add(11 * time.Minute)
	m.now = func() time.Time { return later }
	if _, err := m.Finish(ctx, url.Values{"state": {state}, "code": {"abc"}}); err == nil {
		t.Error("expired state accepted")
	}
}

func TestFinishASError(t *testing.T) {
	m, _, id, pid := setup(t)
	raw, _ := m.Start(context.Background(), store.ProjectConn(id, pid))
	u, _ := url.Parse(raw)
	_, err := m.Finish(context.Background(), url.Values{"state": {u.Query().Get("state")},
		"error": {"access_denied"}, "error_description": {"No"}})
	if err == nil || !strings.Contains(err.Error(), "No") {
		t.Fatalf("err = %v", err)
	}
}

// connectedRow stores a connection whose token expires in a minute.
func connectedRow(t *testing.T, m *Manager, f *fakeServer, id, pid int64) {
	t.Helper()
	exp := time.Now().Add(time.Minute)
	conn := time.Now()
	err := m.st.SaveMCPOAuth(store.MCPOAuth{ItemID: id, Scope: store.ScopeProject, ScopeID: pid, ClientID: "client-1", RedirectURI: testBase + "/oauth/callback",
		TokenEndpoint: f.srv.URL + "/oauth/token", Resource: f.srv.URL + "/mcp", AccessToken: "access-1",
		RefreshToken: "refresh-1", ExpiresAt: &exp, ConnectedAt: &conn})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTokenRefreshes(t *testing.T) {
	m, f, id, pid := setup(t)
	connectedRow(t, m, f, id, pid)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := m.Token(context.Background(), store.ProjectConn(id, pid))
			if err == nil && tok != "access-2" {
				err = fmt.Errorf("token = %q", tok)
			}
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := f.refreshHits.Load(); n != 1 {
		t.Errorf("refresh requests = %d, want 1", n)
	}
	f.mu.Lock()
	form := f.tokenForms[0]
	f.mu.Unlock()
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "refresh-1" || form.Get("client_id") != "client-1" {
		t.Errorf("form = %v", form)
	}
	row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	if row.RefreshToken != "refresh-2" || row.AccessToken != "access-2" {
		t.Errorf("row not rotated: %q %q", row.AccessToken, row.RefreshToken)
	}
}

// Refreshing project A's token never touches project B's connection (own row, own lock, own callback).
func TestTokenPerProject(t *testing.T) {
	m, f, id, pa := setup(t)
	pb := newProjectID(t, m.st, "Beta")
	connectedRow(t, m, f, id, pa) // expires in a minute: refreshed
	later := time.Now().Add(time.Hour)
	if err := m.st.SaveMCPOAuth(store.MCPOAuth{ItemID: id, Scope: store.ScopeProject, ScopeID: pb, ClientID: "client-b",
		TokenEndpoint: f.srv.URL + "/oauth/token", AccessToken: "b-access", RefreshToken: "b-refresh", ExpiresAt: &later}); err != nil {
		t.Fatal(err)
	}
	tok, err := m.Token(context.Background(), store.ProjectConn(id, pa))
	if err != nil || tok != "access-2" {
		t.Fatalf("A: %q %v", tok, err)
	}
	tok, err = m.Token(context.Background(), store.ProjectConn(id, pb))
	if err != nil || tok != "b-access" {
		t.Fatalf("B: %q %v", tok, err)
	}
	if n := f.refreshHits.Load(); n != 1 {
		t.Errorf("refreshes = %d, want 1 (only A)", n)
	}
	rb, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pb))
	if rb.AccessToken != "b-access" || rb.RefreshToken != "b-refresh" || rb.ClientID != "client-b" {
		t.Errorf("B changed: %+v", rb)
	}

	// A refused for good: only A is signed out, and the callback names A.
	f.set(func() { f.tokenStatus, f.tokenError = http.StatusBadRequest, "invalid_grant" })
	soon := time.Now().Add(time.Minute)
	ra, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pa))
	ra.ExpiresAt = &soon
	m.st.SaveMCPOAuth(ra)
	var gotItem, gotProject atomic.Int64
	m.OnDisconnected(func(k store.MCPOAuthKey) { gotItem.Store(k.ItemID); gotProject.Store(k.ScopeID) })
	if _, err := m.Token(context.Background(), store.ProjectConn(id, pa)); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("A: %v", err)
	}
	if gotItem.Load() != id || gotProject.Load() != pa {
		t.Errorf("OnDisconnected(%d, %d)", gotItem.Load(), gotProject.Load())
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pb)); !ok {
		t.Error("B signed out by A's refusal")
	}

	// a sign-in started in B finishes in B, with its own registration
	raw, err := m.Start(context.Background(), store.ProjectConn(id, pb))
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	f.set(func() { f.tokenStatus, f.tokenError = 0, "" })
	gk, err := m.Finish(context.Background(), url.Values{"state": {u.Query().Get("state")}, "code": {"abc"}})
	if err != nil || gk != store.ProjectConn(id, pb) {
		t.Fatalf("Finish = %+v %v", gk, err)
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pa)); ok {
		t.Error("B's sign-in connected A")
	}
}

func TestTokenInvalidGrant(t *testing.T) {
	m, f, id, pid := setup(t)
	f.set(func() { f.tokenStatus, f.tokenError = http.StatusBadRequest, "invalid_grant" })
	connectedRow(t, m, f, id, pid)
	var gone atomic.Int64
	m.OnDisconnected(func(k store.MCPOAuthKey) { gone.Store(k.ItemID) })

	_, err := m.Token(context.Background(), store.ProjectConn(id, pid))
	if !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v", err)
	}
	row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	if row.AccessToken != "" || row.RefreshToken != "" || row.LastError == "" {
		t.Errorf("row = %+v / lastError %q", row, row.LastError)
	}
	if strings.Contains(row.LastError, "refresh-1") || strings.Contains(err.Error(), "refresh-1") {
		t.Error("refresh token leaked into an error")
	}
	if gone.Load() != id {
		t.Errorf("OnDisconnected got %d", gone.Load())
	}
}

func TestTokenNotConnected(t *testing.T) {
	m, _, id, pid := setup(t)
	if _, err := m.Token(context.Background(), store.ProjectConn(id, pid)); !errors.Is(err, ErrNotConnected) {
		t.Errorf("err = %v", err)
	}
}

func TestInvalidate(t *testing.T) {
	m, f, id, pid := setup(t)
	connectedRow(t, m, f, id, pid)
	var calls atomic.Int32
	m.OnDisconnected(func(store.MCPOAuthKey) { calls.Add(1) })
	m.Invalidate(store.ProjectConn(id, pid), "The server rejected the token.")
	m.Invalidate(store.ProjectConn(id, pid), "again")
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); ok {
		t.Error("still connected")
	}
	if calls.Load() != 1 {
		t.Errorf("OnDisconnected called %d times, want 1", calls.Load())
	}
	row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	if row.ClientID != "client-1" {
		t.Error("registration lost")
	}
}

func TestParseAuthParams(t *testing.T) {
	got := authParams(`Bearer realm="a, b", resource_metadata="https://x/y", scope="s1 s2", error=invalid_token`)
	if got["realm"] != "a, b" || got["resource_metadata"] != "https://x/y" || got["scope"] != "s1 s2" || got["error"] != "invalid_token" {
		t.Errorf("got %v", got)
	}
}

func TestTokenRateLimitedKeepsConnection(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusRequestTimeout} {
		m, f, id, pid := setup(t)
		f.set(func() { f.tokenStatus, f.tokenError = status, "" })
		connectedRow(t, m, f, id, pid)
		tok, err := m.Token(context.Background(), store.ProjectConn(id, pid))
		if err != nil || tok != "access-1" {
			t.Errorf("status %d: Token = %q, %v (want the old token)", status, tok, err)
		}
		if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); !ok {
			t.Errorf("status %d: connection cleared", status)
		}
		row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
		if row.RefreshToken != "refresh-1" {
			t.Errorf("status %d: refresh token lost", status)
		}
	}
}

func TestTokenTerminalErrorCode(t *testing.T) {
	// A terminal OAuth error code signs out even with an unusual status.
	m, f, id, pid := setup(t)
	f.set(func() { f.tokenStatus, f.tokenError = http.StatusForbidden, "invalid_client" })
	connectedRow(t, m, f, id, pid)
	if _, err := m.Token(context.Background(), store.ProjectConn(id, pid)); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v", err)
	}
}

func TestStartRejectsForeignResource(t *testing.T) {
	for _, res := range []string{"https://mcp.atlassian.com/v2/mcp", "%s/other", "%s/mcpx"} {
		m, f, id, pid := setup(t)
		if strings.Contains(res, "%s") {
			res = fmt.Sprintf(res, f.srv.URL)
		}
		f.set(func() { f.prmResource = res })
		if _, err := m.Start(context.Background(), store.ProjectConn(id, pid)); err == nil {
			t.Errorf("resource %q accepted", res)
		}
		if _, err := m.st.GetMCPOAuth(store.ProjectConn(id, pid)); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("resource %q: a row was saved", res)
		}
		f.mu.Lock()
		calls := f.dcrCalls
		f.mu.Unlock()
		if calls != 0 {
			t.Errorf("resource %q: DCR called", res)
		}
	}
}

func TestResourceMatches(t *testing.T) {
	cases := []struct {
		resource, item string
		ok             bool
	}{
		{"https://mcp.atlassian.com/v2/mcp", "https://mcp.atlassian.com/v2/mcp", true},
		{"https://mcp.atlassian.com/", "https://mcp.atlassian.com/v2/mcp", true},
		{"https://mcp.atlassian.com", "https://mcp.atlassian.com/v2/mcp", true},
		{"https://mcp.atlassian.com/v2", "https://mcp.atlassian.com/v2/mcp", true},
		{"https://mcp.atlassian.com/v2/mcp", "https://evil.example/v2/mcp", false},
		{"http://mcp.atlassian.com/v2/mcp", "https://mcp.atlassian.com/v2/mcp", false},
		{"https://mcp.atlassian.com/v", "https://mcp.atlassian.com/v2/mcp", false},
		{"https://mcp.atlassian.com/v2/mcp/extra", "https://mcp.atlassian.com/v2/mcp", false},
	}
	for _, c := range cases {
		if got := resourceMatches(c.resource, c.item); got != c.ok {
			t.Errorf("resourceMatches(%q, %q) = %v", c.resource, c.item, got)
		}
	}
}
