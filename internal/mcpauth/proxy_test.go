package mcpauth

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hobstack/internal/store"
)

// proxySetup returns a manager whose OAuth item "atlas" points at upstream + "/mcp", is connected
// with a token that is good for an hour ("access-1"), and a test server that serves the proxy.
// The token endpoint is the fake's (it hands out "access-2" on refresh).
func proxySetup(t *testing.T, upstream http.Handler) (*Manager, *fakeServer, int64, int64, *httptest.Server) {
	t.Helper()
	f := newFake(t)
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	s := newTestStore(t)
	id := newItem(t, s, up.URL+"/mcp")
	if err := s.SetLibraryItemAuth(id, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	pid := newProjectID(t, s, "Alpha")
	m := New(s, testBase)
	exp := time.Now().Add(time.Hour)
	conn := time.Now()
	err := s.SaveMCPOAuth(store.MCPOAuth{ItemID: id, Scope: store.ScopeProject, ScopeID: pid, ClientID: "client-1", RedirectURI: testBase + "/oauth/callback",
		TokenEndpoint: f.srv.URL + "/oauth/token", Resource: up.URL + "/mcp", AccessToken: "access-1",
		RefreshToken: "refresh-1", ExpiresAt: &exp, ConnectedAt: &conn})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp-proxy/", m.ProxyHandler())
	p := httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return m, f, id, pid, p
}

// proxyPath is the proxy URL of a name, on the test proxy server.
func proxyPath(m *Manager, p *httptest.Server, pid int64, name string) string {
	return p.URL + strings.TrimPrefix(m.ProxyURL(pid, name), testBase)
}

func TestProxyURL(t *testing.T) {
	m := New(newTestStore(t), testBase+"/")
	u := m.ProxyURL(42, "atlas")
	prefix := testBase + "/mcp-proxy/"
	if !strings.HasPrefix(u, prefix) || !strings.HasSuffix(u, "/42/atlas") {
		t.Fatalf("ProxyURL = %q", u)
	}
	secret := strings.TrimSuffix(strings.TrimPrefix(u, prefix), "/42/atlas")
	if len(secret) != 64 {
		t.Errorf("secret %q is not 32 hex bytes", secret)
	}
	if other := New(newTestStore(t), testBase); other.ProxyURL(42, "atlas") == u {
		t.Error("two managers share the secret")
	}
}

func TestProxyAddsToken(t *testing.T) {
	var mu sync.Mutex
	var gotAuth, gotPath, gotQuery, gotBody string
	m, _, _, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotAuth, gotPath, gotQuery, gotBody = r.Header.Get("Authorization"), r.URL.Path, r.URL.RawQuery, string(b)
		mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	}))

	req, _ := http.NewRequest(http.MethodPost, proxyPath(m, p, pid, "atlas")+"?x=1", strings.NewReader(`{"jsonrpc":"2.0"}`))
	req.Header.Set("Authorization", "Bearer from-client")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	mu.Lock()
	if gotAuth != "Bearer access-1" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotPath != "/mcp" || gotQuery != "x=1" || gotBody != `{"jsonrpc":"2.0"}` {
		t.Errorf("upstream got path %q query %q body %q", gotPath, gotQuery, gotBody)
	}
	mu.Unlock()

	// A sub-path after the name is appended to the item URL.
	resp, err = http.Get(proxyPath(m, p, pid, "atlas") + "/sub/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	mu.Lock()
	if gotPath != "/mcp/sub/x" {
		t.Errorf("sub-path went to %q", gotPath)
	}
	mu.Unlock()
}

func TestProxyStreamsSSE(t *testing.T) {
	release := make(chan struct{})
	m, _, _, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message\ndata: {\"n\":1}\n\n")
		w.(http.Flusher).Flush()
		<-release // the rest only comes after the client saw the first event
		_, _ = io.WriteString(w, "data: {\"n\":2}\n\n")
	}))
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	resp, err := http.Get(proxyPath(m, p, pid, "atlas"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	select {
	case l := <-lines:
		if l != "event: message" {
			t.Errorf("first line %q", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first event did not arrive before the upstream finished")
	}
	close(release)
}

func TestProxySessionHeader(t *testing.T) {
	var got atomic.Value
	m, _, _, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Mcp-Session-Id") + "|" + r.Header.Get("Mcp-Protocol-Version"))
		w.Header().Set("Mcp-Session-Id", "from-server")
		writeJSON(w, map[string]any{})
	}))
	req, _ := http.NewRequest(http.MethodPost, proxyPath(m, p, pid, "atlas"), strings.NewReader("{}"))
	req.Header.Set("Mcp-Session-Id", "from-client")
	req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "from-server" {
		t.Errorf("client got session %q", s)
	}
	if s, _ := got.Load().(string); s != "from-client|2025-06-18" {
		t.Errorf("upstream got %q", s)
	}
}

func TestProxyRejects(t *testing.T) {
	var hits atomic.Int32
	m, _, id, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		writeJSON(w, map[string]any{})
	}))
	// A second remote item without OAuth.
	plain := store.LibraryItem{Kind: store.KindMCP, Name: "plain", Status: store.ItemPublished, Transport: "remote", URL: "http://127.0.0.1:9/mcp"}
	if err := m.st.AddLibraryItem(&plain); err != nil {
		t.Fatal(err)
	}

	get := func(u string) int {
		t.Helper()
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get(p.URL + "/mcp-proxy/wrong-secret/1/atlas"); c != http.StatusNotFound {
		t.Errorf("wrong secret: %d", c)
	}
	if c := get(p.URL + "/mcp-proxy/"); c != http.StatusNotFound {
		t.Errorf("no secret: %d", c)
	}
	if c := get(proxyPath(m, p, pid, "nobody")); c != http.StatusNotFound {
		t.Errorf("unknown name: %d", c)
	}
	if c := get(proxyPath(m, p, pid, "plain")); c != http.StatusNotFound {
		t.Errorf("non-OAuth item: %d", c)
	}
	if c := get(proxyPath(m, p, 9999, "atlas")); c != http.StatusNotFound {
		t.Errorf("unknown project: %d", c)
	}
	if c := get(strings.Replace(proxyPath(m, p, pid, "atlas"), fmt.Sprintf("/%d/", pid), "/x/", 1)); c != http.StatusNotFound {
		t.Errorf("bad project id: %d", c)
	}
	if err := m.st.ClearMCPOAuthTokens(store.ProjectConn(id, pid), "signed out"); err != nil {
		t.Fatal(err)
	}
	if c := get(proxyPath(m, p, pid, "atlas")); c != http.StatusUnauthorized {
		t.Errorf("not connected: %d", c)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("upstream reached %d times", n)
	}
}

func TestProxy401RefreshRetry(t *testing.T) {
	var reject atomic.Bool // true = reject every token
	var calls atomic.Int32
	var mu sync.Mutex
	var bodies []string
	m, f, id, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if reject.Load() || r.Header.Get("Authorization") != "Bearer access-2" {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}))
	var gone atomic.Int32
	m.OnDisconnected(func(store.MCPOAuthKey) { gone.Add(1) })

	post := func() int {
		t.Helper()
		resp, err := http.Post(proxyPath(m, p, pid, "atlas"), "application/json", strings.NewReader(`{"id":1}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 401 on access-1, refresh to access-2, retry passes.
	if c := post(); c != http.StatusOK {
		t.Fatalf("status %d, want 200 after the refresh", c)
	}
	if n := f.refreshHits.Load(); n != 1 {
		t.Errorf("refreshes = %d, want 1", n)
	}
	mu.Lock()
	if len(bodies) != 2 || bodies[1] != `{"id":1}` {
		t.Errorf("upstream bodies %q (the retry must resend the body)", bodies)
	}
	mu.Unlock()
	if gone.Load() != 0 {
		t.Error("disconnected after a successful retry")
	}

	// Every token rejected: refresh, retry, still 401 -> signed out.
	reject.Store(true)
	calls.Store(0)
	if c := post(); c != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", c)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("upstream calls = %d, want 2 (one retry)", n)
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); ok {
		t.Error("still connected after the final 401")
	}
	if gone.Load() != 1 {
		t.Errorf("OnDisconnected called %d times, want 1", gone.Load())
	}
	row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	if row.AccessToken != "" || row.LastError == "" {
		t.Errorf("tokens not cleared: %+v", row)
	}
}

// Each project's proxy path sends that project's token; another project's path never gets it.
func TestProxyPerProject(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	m, _, id, pa, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	}))
	pb := newProjectID(t, m.st, "Beta")
	pc := newProjectID(t, m.st, "Gamma") // no connection
	later := time.Now().Add(time.Hour)
	if err := m.st.SaveMCPOAuth(store.MCPOAuth{ItemID: id, Scope: store.ScopeProject, ScopeID: pb, AccessToken: "b-access", ExpiresAt: &later}); err != nil {
		t.Fatal(err)
	}
	post := func(pid int64) int {
		t.Helper()
		resp, err := http.Post(proxyPath(m, p, pid, "atlas"), "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := post(pa); c != http.StatusOK {
		t.Fatalf("A: %d", c)
	}
	if c := post(pb); c != http.StatusOK {
		t.Fatalf("B: %d", c)
	}
	if c := post(pc); c != http.StatusUnauthorized {
		t.Errorf("C (not connected): %d", c)
	}
	if c := post(9999); c != http.StatusNotFound {
		t.Errorf("unknown project: %d", c)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auths) != 2 || auths[0] != "Bearer access-1" || auths[1] != "Bearer b-access" {
		t.Errorf("upstream got %q", auths)
	}
}

func TestInvalidateTokenKeepsNewerToken(t *testing.T) {
	m, f, id, pid := setup(t)
	connectedRow(t, m, f, id, pid) // stored access token: access-1
	var calls atomic.Int32
	m.OnDisconnected(func(store.MCPOAuthKey) { calls.Add(1) })

	// A stale 401 on an older token must not sign out a connection refreshed in the meantime.
	m.invalidateToken(store.ProjectConn(id, pid), "access-0", "The server rejected the token.")
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); !ok {
		t.Fatal("signed out by a stale rejection")
	}
	if calls.Load() != 0 {
		t.Error("OnDisconnected called for a stale rejection")
	}

	// The current token rejected: signed out.
	m.invalidateToken(store.ProjectConn(id, pid), "access-1", "The server rejected the token.")
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); ok {
		t.Error("still connected")
	}
	if calls.Load() != 1 {
		t.Errorf("OnDisconnected called %d times, want 1", calls.Load())
	}
}

// A client that goes away while the refresh is in flight must not lose the rotated refresh token.
func TestProxyRefreshSurvivesClientCancel(t *testing.T) {
	m, f, id, pid, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true})
	}))
	// The token is about to expire, so the proxy refreshes before forwarding.
	row, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	soon := time.Now().Add(time.Minute)
	row.ExpiresAt = &soon
	if err := m.st.SaveMCPOAuth(row); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	f.set(func() {
		f.refreshGate = func() {
			close(started)
			<-release
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, proxyPath(m, p, pid, "atlas"), nil) // no body: the server notices the close at once
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	cancel() // the client drops the request while the authorization server is answering
	<-done
	time.Sleep(100 * time.Millisecond) // let the proxy notice the cancel
	close(release)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid)); r.RefreshToken == "refresh-2" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	r, _ := m.st.GetMCPOAuth(store.ProjectConn(id, pid))
	t.Fatalf("rotated refresh token lost: stored %q", r.RefreshToken)
}

// saveAccountConn stores a connection for a Claude account (0 = Default) with the given access token,
// expiring at exp, refreshable at the fake's token endpoint.
func saveAccountConn(t *testing.T, m *Manager, f *fakeServer, id, accountID int64, access string, exp time.Time) {
	t.Helper()
	conn := time.Now()
	err := m.st.SaveMCPOAuth(store.MCPOAuth{ItemID: id, Scope: store.ScopeAccount, ScopeID: accountID, ClientID: "client-acc",
		RedirectURI: testBase + "/oauth/callback", TokenEndpoint: f.srv.URL + "/oauth/token", AccessToken: access,
		RefreshToken: "refresh-1", ExpiresAt: &exp, ConnectedAt: &conn})
	if err != nil {
		t.Fatal(err)
	}
}

// Two projects on one Claude account share the account's connection: concurrent requests from both
// refresh its token once (one lock per connection, not per project).
func TestProxyAccountSharedRefresh(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	m, f, id, pa, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	}))
	m.st.ClearMCPOAuthTokens(store.ProjectConn(id, pa), "") // Alpha has no own sign-in now
	pb := newProjectID(t, m.st, "Beta")
	saveAccountConn(t, m, f, id, 0, "acc-1", time.Now().Add(time.Minute)) // Default: about to expire

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		for _, pid := range []int64{pa, pb} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := http.Post(proxyPath(m, p, pid, "atlas"), "application/json", strings.NewReader("{}"))
				if err != nil {
					t.Error(err)
					return
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					t.Errorf("project %d: %d", pid, resp.StatusCode)
				}
			}()
		}
	}
	wg.Wait()
	if n := f.refreshHits.Load(); n != 1 {
		t.Errorf("refreshes = %d, want 1", n)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range auths {
		if a != "Bearer access-2" {
			t.Fatalf("upstream got %q", auths)
		}
	}
	if len(auths) != 20 {
		t.Errorf("upstream got %d requests", len(auths))
	}
}

// A project uses its own token when it has one, otherwise its account's; another project on the same
// account never gets the first project's own token. Moving to another account switches at the next request.
func TestProxyAccountResolution(t *testing.T) {
	var mu sync.Mutex
	var last string
	m, f, id, pa, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		last = r.Header.Get("Authorization")
		mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	}))
	pb := newProjectID(t, m.st, "Beta") // on Default too, no own sign-in
	post := func(pid int64) (int, string) {
		t.Helper()
		mu.Lock()
		last = ""
		mu.Unlock()
		resp, err := http.Post(proxyPath(m, p, pid, "atlas"), "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		mu.Lock()
		defer mu.Unlock()
		return resp.StatusCode, last
	}
	// Default is not connected: B gets nothing, certainly not A's own token
	if c, a := post(pb); c != http.StatusUnauthorized || a != "" {
		t.Fatalf("B without a connection: %d %q", c, a)
	}
	later := time.Now().Add(time.Hour)
	saveAccountConn(t, m, f, id, 0, "default-token", later)
	if c, a := post(pb); c != http.StatusOK || a != "Bearer default-token" {
		t.Fatalf("B via Default: %d %q", c, a)
	}
	if c, a := post(pa); c != http.StatusOK || a != "Bearer access-1" {
		t.Fatalf("A keeps its own: %d %q", c, a)
	}
	// B moves to the Work account, connected with another token
	work, err := m.st.AddAccount("Work", "tok-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	saveAccountConn(t, m, f, id, work.ID, "work-token", later)
	if _, err := m.st.SetProjectAccount(pb, &work.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	if c, a := post(pb); c != http.StatusOK || a != "Bearer work-token" {
		t.Fatalf("B via Work: %d %q", c, a)
	}
}

// A final 401 signs out the connection that was used: the account's, not the project's (which has none).
func TestProxyFinal401InvalidatesAccount(t *testing.T) {
	m, f, id, _, p := proxySetup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	pb := newProjectID(t, m.st, "Beta")
	saveAccountConn(t, m, f, id, 0, "acc-1", time.Now().Add(time.Hour))
	var gone []store.MCPOAuthKey
	var mu sync.Mutex
	m.OnDisconnected(func(k store.MCPOAuthKey) { mu.Lock(); gone = append(gone, k); mu.Unlock() })
	resp, err := http.Post(proxyPath(m, p, pb, "atlas"), "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ok, _ := m.st.MCPOAuthConnected(store.AccountConn(id, 0)); ok {
		t.Error("the account connection must be signed out")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gone) != 1 || gone[0] != store.AccountConn(id, 0) {
		t.Errorf("OnDisconnected %+v", gone)
	}
}

// A sign-in for an account saves the account's row and reports the account's key.
func TestStartFinishAccount(t *testing.T) {
	m, f, id, pid := setup(t)
	k := store.AccountConn(id, 0)
	raw, err := m.Start(context.Background(), k)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	got, err := m.Finish(context.Background(), url.Values{"state": {u.Query().Get("state")}, "code": {"abc"}})
	if err != nil || got != k {
		t.Fatalf("Finish = %+v %v", got, err)
	}
	if ok, _ := m.st.MCPOAuthConnected(k); !ok {
		t.Error("the account must be connected")
	}
	if ok, _ := m.st.MCPOAuthConnected(store.ProjectConn(id, pid)); ok {
		t.Error("an account sign-in must not make a project row")
	}
	if c, ok, _ := m.st.EffectiveMCPOAuth(id, pid); !ok || c != k {
		t.Errorf("the project must use the account: %+v %v", c, ok)
	}
	if _, err := m.Start(context.Background(), store.MCPOAuthKey{ItemID: id, Scope: "global"}); err == nil {
		t.Error("an unknown scope must be refused")
	}
	_ = f
}
