// Package mcpauth signs HobStack in to remote MCP servers that use OAuth (MCP authorization spec
// 2025-06-18): discovery (RFC 9728 + RFC 8414), dynamic client registration (RFC 7591), the
// authorization code flow with PKCE S256 and the resource parameter (RFC 8707), and token refresh.
//
// Secrets (tokens, client secret, code verifier) never go into logs or error texts.
package mcpauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"hobstack/internal/store"
)

// ErrNotConnected: the connection has no usable token for the item; the user has to sign in (again).
var ErrNotConnected = errors.New("not connected")

const (
	flowTTL       = 10 * time.Minute // how long a started sign-in waits for the callback
	refreshBefore = 5 * time.Minute  // refresh a token this long before it expires
)

// Manager runs the sign-in flows and hands out fresh access tokens.
type Manager struct {
	st          *store.Store
	baseURL     string // e.g. "http://127.0.0.1:7777" (no trailing slash)
	redirectURI string // baseURL + "/oauth/callback"
	proxySecret string // random, made in New: the proxy path needs it, so other local programs can't use the proxy
	now         func() time.Time

	mu             sync.Mutex
	pending        map[string]pendingFlow            // by state
	connLocks      map[store.MCPOAuthKey]*sync.Mutex // one per connection: a single refresh at a time
	onConnected    func(k store.MCPOAuthKey)         // after a sign-in
	onDisconnected func(k store.MCPOAuthKey)         // after a connection was lost
}

// pendingFlow is a started sign-in, waiting for the browser to come back to the callback.
type pendingFlow struct {
	conn          store.MCPOAuthKey // the connection the sign-in is for (a project's or a Claude account's)
	verifier      string            // PKCE code verifier (secret)
	clientID      string
	clientSecret  string
	tokenEndpoint string
	resource      string
	scope         string
	created       time.Time
}

// New makes a Manager. baseURL is where HobStack listens, like "http://127.0.0.1:7777".
func New(st *store.Store, baseURL string) *Manager {
	baseURL = strings.TrimSuffix(baseURL, "/")
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic("mcpauth: no random source: " + err.Error()) // crypto/rand does not fail on supported systems
	}
	return &Manager{
		st:          st,
		baseURL:     baseURL,
		redirectURI: baseURL + "/oauth/callback",
		proxySecret: hex.EncodeToString(secret),
		now:         time.Now,
		pending:     map[string]pendingFlow{},
		connLocks:   map[store.MCPOAuthKey]*sync.Mutex{},
	}
}

// OnConnected sets the function called after a successful sign-in (set once, at wiring).
func (m *Manager) OnConnected(fn func(k store.MCPOAuthKey)) {
	m.mu.Lock()
	m.onConnected = fn
	m.mu.Unlock()
}

// OnDisconnected sets the function called when a connection is lost (set once, at wiring).
func (m *Manager) OnDisconnected(fn func(k store.MCPOAuthKey)) {
	m.mu.Lock()
	m.onDisconnected = fn
	m.mu.Unlock()
}

// notify calls a callback outside every lock.
func (m *Manager) notify(connected bool, k store.MCPOAuthKey) {
	m.mu.Lock()
	fn := m.onDisconnected
	if connected {
		fn = m.onConnected
	}
	m.mu.Unlock()
	if fn != nil {
		fn(k)
	}
}

// connLock returns the connection's mutex, creating it the first time. Two projects on one Claude
// account share the account's connection, so they share this lock too: a rotating refresh token is
// used by one refresh only.
func (m *Manager) connLock(k store.MCPOAuthKey) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.connLocks[k]
	if l == nil {
		l = &sync.Mutex{}
		m.connLocks[k] = l
	}
	return l
}

// Start begins a sign-in for a connection (a remote MCP library item for a project or for a Claude account)
// and returns the URL to open in the browser.
func (m *Manager) Start(ctx context.Context, k store.MCPOAuthKey) (string, error) {
	if k.Scope != store.ScopeProject && k.Scope != store.ScopeAccount {
		return "", errors.New("Unknown sign-in scope.")
	}
	it, err := m.st.GetLibraryItem(k.ItemID)
	if err != nil {
		return "", err
	}
	if it.Kind != store.KindMCP || it.Transport != "remote" || it.URL == "" {
		return "", errors.New("Only remote MCP servers can sign in.")
	}
	d, err := discover(ctx, it.URL)
	if err != nil {
		return "", err
	}

	// Reuse the connection's stored registration while it was made for this redirect URI; otherwise register.
	row, err := m.st.GetMCPOAuth(k)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	row.ItemID, row.Scope, row.ScopeID = k.ItemID, k.Scope, k.ScopeID
	if row.ClientID == "" || row.RedirectURI != m.redirectURI {
		if d.as.RegistrationEndpoint == "" {
			return "", errors.New("This server needs a pre-registered client; HobStack can't connect to it yet.")
		}
		id, secret, err := m.register(ctx, d.as.RegistrationEndpoint)
		if err != nil {
			return "", err
		}
		row.ClientID, row.ClientSecret, row.RedirectURI = id, secret, m.redirectURI
		// The tokens (if any) stay as they are until the new sign-in finishes.
		if err := m.saveLocked(row); err != nil {
			return "", err
		}
	}

	verifier, err := randomString(32)
	if err != nil {
		return "", err
	}
	state, err := randomString(32)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	m.mu.Lock()
	m.dropExpiredLocked()
	m.pending[state] = pendingFlow{conn: k, verifier: verifier, clientID: row.ClientID,
		clientSecret: row.ClientSecret, tokenEndpoint: d.as.TokenEndpoint, resource: d.resource,
		scope: d.scope, created: m.now()}
	m.mu.Unlock()

	authURL, err := url.Parse(d.as.AuthorizationEndpoint)
	if err != nil {
		return "", errNoMetadata
	}
	q := authURL.Query() // keep any parameters the endpoint already has
	q.Set("response_type", "code")
	q.Set("client_id", row.ClientID)
	q.Set("redirect_uri", m.redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("resource", d.resource)
	if d.scope != "" {
		q.Set("scope", d.scope)
	}
	authURL.RawQuery = q.Encode()
	return authURL.String(), nil
}

// saveLocked writes the row under the connection's lock, so it never races a refresh.
func (m *Manager) saveLocked(row store.MCPOAuth) error {
	l := m.connLock(row.Key())
	l.Lock()
	defer l.Unlock()
	// Re-read the tokens: a refresh may have rotated them since the caller read the row.
	if cur, err := m.st.GetMCPOAuth(row.Key()); err == nil {
		row.AccessToken, row.RefreshToken, row.ExpiresAt = cur.AccessToken, cur.RefreshToken, cur.ExpiresAt
		row.ConnectedAt, row.LastError = cur.ConnectedAt, cur.LastError
		row.TokenEndpoint, row.Resource, row.OAuthScope = cur.TokenEndpoint, cur.Resource, cur.OAuthScope
	}
	return m.st.SaveMCPOAuth(row)
}

// dropExpiredLocked forgets the sign-ins nobody finished. Call with m.mu held.
func (m *Manager) dropExpiredLocked() {
	for s, f := range m.pending {
		if m.now().Sub(f.created) > flowTTL {
			delete(m.pending, s)
		}
	}
}

// register makes a public client (no secret expected) through dynamic client registration.
func (m *Manager) register(ctx context.Context, endpoint string) (clientID, clientSecret string, err error) {
	body, _ := json.Marshal(map[string]any{
		"client_name":                "HobStack",
		"redirect_uris":              []string{m.redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("Could not register HobStack with the server: %s", shortNetError(err))
	}
	defer resp.Body.Close()
	var out struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Error        string `json:"error"`
		Description  string `json:"error_description"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(&out)
	if resp.StatusCode/100 != 2 || out.ClientID == "" {
		return "", "", fmt.Errorf("The server refused to register HobStack (%s).", describe(resp.StatusCode, out.Error, out.Description))
	}
	return out.ClientID, out.ClientSecret, nil
}

// Finish handles the callback query: either code + state, or error / error_description from the
// authorization server. It returns the connection the sign-in was for (the zero key when the state is unknown).
func (m *Manager) Finish(ctx context.Context, q url.Values) (store.MCPOAuthKey, error) {
	// Take the flow out at once: a state works only one time.
	state := q.Get("state")
	m.mu.Lock()
	f, ok := m.pending[state]
	delete(m.pending, state)
	m.mu.Unlock()

	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		return f.conn, fmt.Errorf("The sign-in was not completed: %s", msg)
	}
	if !ok || state == "" || m.now().Sub(f.created) > flowTTL {
		return store.MCPOAuthKey{}, errors.New("This sign-in link has expired or was already used. Start again from HobStack.")
	}
	code := q.Get("code")
	if code == "" {
		return f.conn, errors.New("The server did not send an authorization code.")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {m.redirectURI},
		"client_id":     {f.clientID},
		"code_verifier": {f.verifier},
		"resource":      {f.resource},
	}
	tok, _, err := m.tokenRequest(ctx, f.tokenEndpoint, f.clientSecret, form)
	if err != nil {
		return f.conn, err
	}

	l := m.connLock(f.conn)
	l.Lock()
	row, err := m.st.GetMCPOAuth(f.conn)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		l.Unlock()
		return f.conn, err
	}
	now := m.now()
	row.ItemID, row.Scope, row.ScopeID = f.conn.ItemID, f.conn.Scope, f.conn.ScopeID
	row.ClientID, row.ClientSecret, row.RedirectURI = f.clientID, f.clientSecret, m.redirectURI
	row.TokenEndpoint, row.Resource, row.OAuthScope = f.tokenEndpoint, f.resource, f.scope
	row.AccessToken, row.RefreshToken = tok.AccessToken, tok.RefreshToken
	row.ExpiresAt = tok.expiresAt(now)
	row.ConnectedAt = &now
	row.LastError = ""
	err = m.st.SaveMCPOAuth(row)
	l.Unlock()
	if err != nil {
		return f.conn, err
	}
	m.notify(true, f.conn)
	return f.conn, nil
}

// tokenResponse is a token endpoint answer.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

// expiresAt turns expires_in into a time; nil when the server did not say.
func (t tokenResponse) expiresAt(now time.Time) *time.Time {
	if t.ExpiresIn <= 0 {
		return nil
	}
	e := now.Add(time.Duration(t.ExpiresIn) * time.Second)
	return &e
}

// tokenRequest posts a form to the token endpoint. On failure it returns the HTTP status
// (0 for a network error), the answer (only its error / error_description are set) and an
// error text without any secret.
func (m *Manager) tokenRequest(ctx context.Context, endpoint, clientSecret string, form url.Values) (tokenResponse, int, error) {
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, 0, errors.New("The token endpoint is not valid.")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		// shortNetError drops the url.Error wrapper; the endpoint URL has no secret anyway.
		return tokenResponse{}, 0, fmt.Errorf("Could not reach the sign-in server: %s", shortNetError(err))
	}
	defer resp.Body.Close()
	var tok tokenResponse
	_ = json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(&tok)
	if resp.StatusCode != http.StatusOK || tok.AccessToken == "" {
		failed := tokenResponse{Error: tok.Error, Description: tok.Description}
		return failed, resp.StatusCode,
			fmt.Errorf("The sign-in server refused the request (%s).", describe(resp.StatusCode, tok.Error, tok.Description))
	}
	return tok, resp.StatusCode, nil
}

// refusedForGood says whether a failed refresh means the refresh token will never work again:
// a terminal OAuth error code, or a 400 / 401 answer. Anything else (429, 408, 5xx, network)
// is temporary, and the refresh token must be kept.
func refusedForGood(status int, code string) bool {
	switch code {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return true
	}
	return status == http.StatusBadRequest || status == http.StatusUnauthorized
}

// describe makes a short reason from an OAuth error answer.
func describe(status int, code, desc string) string {
	switch {
	case code != "" && desc != "":
		return code + ": " + desc
	case code != "":
		return code
	default:
		return fmt.Sprintf("HTTP %d", status)
	}
}

// Token returns a valid access token of the connection, refreshing it when it expires within 5 minutes.
// ErrNotConnected when there is no token, or the refresh was refused (the connection is then cleared).
// Concurrent callers wait on the connection's lock, so a rotating refresh token is used only once (also
// when the callers are different projects on the same Claude account: they share the connection).
func (m *Manager) Token(ctx context.Context, k store.MCPOAuthKey) (string, error) {
	l := m.connLock(k)
	l.Lock()
	tok, lost, err := m.tokenLocked(ctx, k)
	l.Unlock()
	if lost {
		m.notify(false, k)
	}
	return tok, err
}

// tokenLocked does the work of Token with the connection's lock held. lost = the connection was just cleared.
func (m *Manager) tokenLocked(ctx context.Context, k store.MCPOAuthKey) (tok string, lost bool, err error) {
	row, err := m.st.GetMCPOAuth(k)
	if errors.Is(err, store.ErrNotFound) || (err == nil && row.AccessToken == "") {
		return "", false, ErrNotConnected
	}
	if err != nil {
		return "", false, err
	}
	now := m.now()
	if row.ExpiresAt == nil || row.ExpiresAt.Sub(now) > refreshBefore {
		return row.AccessToken, false, nil
	}
	expired := !row.ExpiresAt.After(now)
	if row.RefreshToken == "" {
		if expired {
			return "", m.clearLocked(k, "The sign-in expired. Connect again."), ErrNotConnected
		}
		return row.AccessToken, false, nil // still good for a few minutes
	}

	return m.refreshLocked(ctx, row, !expired)
}

// refreshLocked trades the row's refresh token for a new access token and saves it. keepOld = on a
// temporary failure (network, 5xx, 429) return the old access token instead of the error, because it
// still works for a while. Call with the connection's lock held; lost = the connection was just cleared.
func (m *Manager) refreshLocked(ctx context.Context, row store.MCPOAuth, keepOld bool) (tok string, lost bool, err error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {row.RefreshToken},
		"client_id":     {row.ClientID},
	}
	if row.Resource != "" {
		form.Set("resource", row.Resource)
	}
	fresh, status, err := m.tokenRequest(ctx, row.TokenEndpoint, row.ClientSecret, form)
	if err != nil {
		if refusedForGood(status, fresh.Error) {
			// Refused (invalid_grant, revoked consent...): the user has to sign in again.
			return "", m.clearLocked(row.Key(), err.Error()), ErrNotConnected
		}
		// Network or server trouble, or rate limited (429 / 408): keep the connection.
		if keepOld {
			return row.AccessToken, false, nil
		}
		return "", false, err
	}
	row.AccessToken = fresh.AccessToken
	if fresh.RefreshToken != "" {
		row.RefreshToken = fresh.RefreshToken // rotated
	}
	row.ExpiresAt = fresh.expiresAt(m.now())
	row.LastError = ""
	if err := m.st.SaveMCPOAuth(row); err != nil {
		return "", false, err
	}
	return row.AccessToken, false, nil
}

// refreshRejected is called after the server answered 401 to the token `rejected`. It returns a
// token to retry with: the stored one when another caller already replaced `rejected`, otherwise
// a freshly refreshed one. ErrNotConnected when the connection has to sign in again (then cleared).
func (m *Manager) refreshRejected(ctx context.Context, k store.MCPOAuthKey, rejected string) (string, error) {
	l := m.connLock(k)
	l.Lock()
	tok, lost, err := m.refreshRejectedLocked(ctx, k, rejected)
	l.Unlock()
	if lost {
		m.notify(false, k)
	}
	return tok, err
}

func (m *Manager) refreshRejectedLocked(ctx context.Context, k store.MCPOAuthKey, rejected string) (tok string, lost bool, err error) {
	row, err := m.st.GetMCPOAuth(k)
	if errors.Is(err, store.ErrNotFound) || (err == nil && row.AccessToken == "") {
		return "", false, ErrNotConnected
	}
	if err != nil {
		return "", false, err
	}
	if row.AccessToken != rejected {
		return row.AccessToken, false, nil // refreshed in the meantime: try the new one
	}
	if row.RefreshToken == "" {
		return "", m.clearLocked(k, "The server rejected the token. Connect again."), ErrNotConnected
	}
	return m.refreshLocked(ctx, row, false)
}

// clearLocked signs the connection out (keeping the registration). It says whether it was
// connected, so the caller notifies only once. Call with the connection's lock held.
func (m *Manager) clearLocked(k store.MCPOAuthKey, reason string) bool {
	was, err := m.st.MCPOAuthConnected(k)
	if err != nil {
		log.Printf("mcpauth: %s: %v", describeKey(k), err)
	}
	if err := m.st.ClearMCPOAuthTokens(k, reason); err != nil {
		log.Printf("mcpauth: %s: clear tokens: %v", describeKey(k), err)
	}
	return was
}

// describeKey names a connection in the log ("item 3, account 0"); never a secret.
func describeKey(k store.MCPOAuthKey) string {
	return fmt.Sprintf("item %d, %s %d", k.ItemID, k.Scope, k.ScopeID)
}

// Invalidate signs the connection out (Disconnect). OnDisconnected is called only when it was
// connected until now.
func (m *Manager) Invalidate(k store.MCPOAuthKey, reason string) {
	l := m.connLock(k)
	l.Lock()
	was := m.clearLocked(k, reason)
	l.Unlock()
	if was {
		m.notify(false, k)
	}
}

// invalidateToken is Invalidate for the proxy's final 401: it signs the connection out only while
// `rejected` is still the stored access token. A late 401 on an older token must not sign out a
// connection another request has just refreshed.
func (m *Manager) invalidateToken(k store.MCPOAuthKey, rejected, reason string) {
	l := m.connLock(k)
	l.Lock()
	was := false
	if row, err := m.st.GetMCPOAuth(k); err == nil && row.AccessToken != "" && row.AccessToken == rejected {
		was = m.clearLocked(k, reason)
	}
	l.Unlock()
	if was {
		m.notify(false, k)
	}
}

// RefreshLoop refreshes, every minute, the tokens that expire in the next 5 minutes,
// so a request rarely waits on the network. It returns when ctx ends.
func (m *Manager) RefreshLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		m.refreshDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refreshDue is one pass of RefreshLoop.
func (m *Manager) refreshDue(ctx context.Context) {
	keys, err := m.st.ListMCPOAuthExpiring(m.now().Add(refreshBefore))
	if err != nil {
		log.Printf("mcpauth: list expiring: %v", err)
		return
	}
	for _, k := range keys {
		if ctx.Err() != nil {
			return
		}
		if _, err := m.Token(ctx, k); err != nil && !errors.Is(err, ErrNotConnected) {
			log.Printf("mcpauth: %s: refresh: %v", describeKey(k), err)
		}
	}
}

// randomString returns n random bytes as unpadded base64url (43 characters for 32 bytes).
func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
