package mcpauth

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hobstack/internal/store"
)

const (
	proxyPrefix   = "/mcp-proxy/"
	maxProxyBody  = 10 << 20 // MCP JSON-RPC bodies are small; the body is kept in memory for one retry
	refreshOn401T = 30 * time.Second
)

// ProxyURL is the address claude gets in --mcp-config for an OAuth item in a project:
// <base>/mcp-proxy/<secret>/<projectID>/<name>. The secret lives only in memory; the project picks
// whose connection (token) the request uses: its own, or its Claude account's (resolved per request).
func (m *Manager) ProxyURL(projectID int64, name string) string {
	return m.baseURL + proxyPrefix + m.proxySecret + "/" + strconv.FormatInt(projectID, 10) + "/" + url.PathEscape(name)
}

// ProxyHandler serves /mcp-proxy/{secret}/{projectID}/{name} and /mcp-proxy/{secret}/{projectID}/{name}/...:
// it forwards the request to the item's URL (plus the rest of the path and the query) with a fresh
// "Authorization: Bearer <token>" of the connection the project uses now (its own when connected, else its
// Claude account's), and streams the answer back (SSE included).
// Mount it at "/mcp-proxy/".
func (m *Manager) ProxyHandler() http.Handler {
	return http.HandlerFunc(m.serveProxy)
}

func (m *Manager) serveProxy(w http.ResponseWriter, r *http.Request) {
	// Split the escaped path, so a name or sub-path with %2F stays as it was sent.
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), proxyPrefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	secret, rest, _ := strings.Cut(path, "/")
	if subtle.ConstantTimeCompare([]byte(secret), []byte(m.proxySecret)) != 1 {
		http.NotFound(w, r)
		return
	}
	escProject, rest, _ := strings.Cut(rest, "/")
	projectID, err := strconv.ParseInt(escProject, 10, 64)
	if err != nil || projectID <= 0 {
		http.NotFound(w, r)
		return
	}
	escName, subPath, _ := strings.Cut(rest, "/")
	if subPath != "" {
		subPath = "/" + subPath
	}
	name, err := url.PathUnescape(escName)
	if err != nil || name == "" {
		http.NotFound(w, r)
		return
	}

	it, err := m.st.FindLibraryItem(store.KindMCP, name)
	if err != nil || it.Auth != store.AuthOAuth || it.Transport != "remote" || it.URL == "" {
		http.NotFound(w, r)
		return
	}
	target, err := upstreamURL(it.URL, subPath, r.URL.RawQuery)
	if err != nil {
		http.Error(w, "The server address is not valid.", http.StatusBadGateway)
		return
	}

	// Which connection: resolved at every request, so a project that just moved to another Claude account
	// (or just got its own sign-in) uses the new one at once.
	conn, _, err := m.st.EffectiveMCPOAuth(it.ID, projectID)
	if err != nil {
		http.NotFound(w, r) // an unknown (or deleted) project
		return
	}

	// The client may drop the request mid-refresh (Stop, shutdown), but the authorization server may
	// already have rotated the refresh token: no cancel, its own timeout, so the new one is saved.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), refreshOn401T)
	tok, err := m.Token(ctx, conn)
	cancel()
	if errors.Is(err, ErrNotConnected) {
		http.Error(w, "HobStack is not signed in to "+name+". Connect it in HobStack.", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "Could not get a token for "+name+".", http.StatusBadGateway)
		return
	}

	// Keep the body, so it can be sent again after a 401.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProxyBody))
	if err != nil {
		http.Error(w, "The request is too large.", http.StatusRequestEntityTooLarge)
		return
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// The secret path never goes upstream: the whole URL is replaced.
			pr.Out.URL = target
			pr.Out.Host = target.Host
			// The token is set by tokenTransport; a header from the client never passes.
			pr.Out.Header.Del("Authorization")
			pr.Out.Header.Del("Cookie")
		},
		Transport:     &tokenTransport{m: m, conn: conn, token: tok, body: body},
		FlushInterval: -1, // send every byte at once (SSE)
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("mcpauth: proxy %s: %s", name, shortNetError(err))
			http.Error(w, "Could not reach the MCP server.", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

// upstreamURL is the item URL + the sub-path after the name + the client's query.
func upstreamURL(itemURL, escSubPath, rawQuery string) (*url.URL, error) {
	u, err := url.Parse(itemURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("bad item URL")
	}
	if escSubPath != "" {
		base := strings.TrimSuffix(u.EscapedPath(), "/")
		escaped := base + escSubPath
		p, err := url.PathUnescape(escaped)
		if err != nil {
			return nil, err
		}
		u.Path, u.RawPath = p, escaped
	}
	u.RawQuery = rawQuery
	return u, nil
}

// tokenTransport sends one proxied request with the bearer token of one connection. On a 401 it refreshes
// the token once and resends the request; a second 401 signs out that connection (the one actually used:
// the project's own or its account's).
type tokenTransport struct {
	m     *Manager
	conn  store.MCPOAuthKey
	token string
	body  []byte
}

// upstream is the transport for the real requests (no timeout: SSE streams stay open).
var upstream http.RoundTripper = http.DefaultTransport

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := upstream.RoundTrip(t.withToken(req, t.token))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}

	// The client may go away, but a refresh the server already answered must still be saved
	// (a rotated refresh token would be lost otherwise): no cancel, its own timeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), refreshOn401T)
	fresh, rerr := t.m.refreshRejected(ctx, t.conn, t.token)
	cancel()
	if rerr != nil {
		// Signed out (already cleared) or a temporary failure: pass the first 401 on.
		return resp, nil
	}
	resp.Body.Close()

	resp, err = upstream.RoundTrip(t.withToken(req, fresh))
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.m.invalidateToken(t.conn, fresh, "The server rejected the sign-in. Connect again.")
	}
	return resp, err
}

// withToken makes a copy of the request with the body and the bearer token set.
func (t *tokenTransport) withToken(req *http.Request, token string) *http.Request {
	out := req.Clone(req.Context())
	out.Body = io.NopCloser(bytes.NewReader(t.body))
	out.ContentLength = int64(len(t.body))
	if len(t.body) == 0 {
		out.Body = http.NoBody
	}
	out.GetBody = nil
	out.Header.Set("Authorization", "Bearer "+token)
	return out
}
