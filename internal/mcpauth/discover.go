package mcpauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// httpTimeout bounds every request HobStack makes to a server or an authorization server.
const httpTimeout = 10 * time.Second

// maxJSON is the biggest metadata / token document we read (they are a few KB in practice).
const maxJSON = 1 << 20

// httpClient is shared by discovery and the token requests.
var httpClient = &http.Client{Timeout: httpTimeout}

// initializeBody is a minimal MCP "initialize" request, enough to make a protected server answer 401.
const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
	`"capabilities":{},"clientInfo":{"name":"HobStack","version":"1"}}}`

// NeedsOAuth says whether the remote MCP server at url asks for an OAuth sign-in:
// an unauthenticated initialize answered with 401 and "WWW-Authenticate: Bearer ...".
// Network errors and any other answer are false (unknown, not a failure).
func NeedsOAuth(ctx context.Context, url string) bool {
	resp, err := probe(ctx, url)
	if err != nil {
		return false
	}
	return resp.needsAuth
}

// probeResult is what the unauthenticated request told us.
type probeResult struct {
	needsAuth        bool   // 401 with a Bearer challenge
	resourceMetadata string // the resource_metadata parameter, if any
	scope            string // the scope parameter, if any
}

// probe sends the unauthenticated initialize and reads the Bearer challenge.
func probe(ctx context.Context, mcpURL string) (probeResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, strings.NewReader(initializeBody))
	if err != nil {
		return probeResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := httpClient.Do(req)
	if err != nil {
		return probeResult{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSON))

	if resp.StatusCode != http.StatusUnauthorized {
		return probeResult{}, nil
	}
	// A server may send several challenges; we only care about the Bearer one.
	for _, h := range resp.Header.Values("WWW-Authenticate") {
		if len(h) >= 6 && strings.EqualFold(h[:6], "bearer") {
			p := authParams(h)
			return probeResult{needsAuth: true, resourceMetadata: p["resource_metadata"], scope: p["scope"]}, nil
		}
	}
	return probeResult{}, nil
}

// authParams parses the parameters of a "Bearer k=v, k2="v 2"" challenge into a map (keys lowercased).
// Quoted values may contain commas and backslash escapes.
func authParams(header string) map[string]string {
	out := map[string]string{}
	s := header
	// Skip the scheme ("Bearer").
	if i := strings.IndexByte(s, ' '); i >= 0 {
		s = s[i+1:]
	} else {
		return out
	}
	for {
		s = strings.TrimLeft(s, " \t,")
		eq := strings.IndexByte(s, '=')
		if eq <= 0 {
			return out
		}
		key := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = strings.TrimLeft(s[eq+1:], " \t")
		var val strings.Builder
		if strings.HasPrefix(s, `"`) {
			// Quoted string: read until the closing quote, honoring \" escapes.
			i := 1
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				val.WriteByte(s[i])
				i++
			}
			s = s[min(i+1, len(s)):]
		} else {
			end := strings.IndexByte(s, ',')
			if end < 0 {
				end = len(s)
			}
			val.WriteString(strings.TrimSpace(s[:end]))
			s = s[end:]
		}
		out[key] = val.String()
	}
}

// resourceMeta is the protected resource metadata (RFC 9728), only the fields we use.
type resourceMeta struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// serverMeta is the authorization server metadata (RFC 8414 / OpenID), only the fields we use.
type serverMeta struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported"`
}

// discovery is everything Start needs to know about a server.
type discovery struct {
	resource string // the RFC 8707 resource parameter
	scope    string // "" = none
	as       serverMeta
}

// errNoMetadata is the user-facing error when a server does not describe how to sign in.
var errNoMetadata = errors.New("This server does not say how to sign in to it (no OAuth metadata found).")

// discover finds the protected resource metadata and its authorization server (spec "The flow" §1).
func discover(ctx context.Context, mcpURL string) (discovery, error) {
	u, err := url.Parse(mcpURL)
	if err != nil || u.Host == "" {
		return discovery{}, errors.New("The server URL is not valid.")
	}
	p, err := probe(ctx, mcpURL)
	if err != nil {
		return discovery{}, fmt.Errorf("Could not reach the server: %s", shortNetError(err))
	}

	// Protected resource metadata: the header's URL, then the path-inserted well-known URL, then the root one.
	origin := u.Scheme + "://" + u.Host
	var candidates []string
	if p.resourceMetadata != "" {
		candidates = append(candidates, p.resourceMetadata)
	}
	if path := strings.TrimSuffix(u.EscapedPath(), "/"); path != "" {
		candidates = append(candidates, origin+"/.well-known/oauth-protected-resource"+path)
	}
	candidates = append(candidates, origin+"/.well-known/oauth-protected-resource")

	var prm resourceMeta
	found := false
	for _, c := range candidates {
		if err := getJSON(ctx, c, &prm); err == nil && len(prm.AuthorizationServers) > 0 {
			found = true
			break
		}
		prm = resourceMeta{}
	}
	if !found {
		return discovery{}, errNoMetadata
	}

	// RFC 9728 §3.3: the metadata must be about this server. Otherwise a server could name another
	// one's resource and authorization server, and HobStack would hand it that server's token.
	if prm.Resource != "" && !resourceMatches(prm.Resource, mcpURL) {
		return discovery{}, errors.New("This server's sign-in metadata names a different server; HobStack won't connect to it.")
	}

	as, err := serverMetadata(ctx, prm.AuthorizationServers[0])
	if err != nil {
		return discovery{}, err
	}

	d := discovery{resource: prm.Resource, scope: p.scope, as: as}
	if d.resource == "" {
		d.resource = mcpURL
	}
	if d.scope == "" {
		d.scope = strings.Join(prm.ScopesSupported, " ")
	}
	return d, nil
}

// resourceMatches says whether the declared resource covers the server URL: the same scheme and
// host (with port), and a path that is the server's path or one of its parent folders.
func resourceMatches(resource, serverURL string) bool {
	r, err1 := url.Parse(resource)
	s, err2 := url.Parse(serverURL)
	if err1 != nil || err2 != nil || r.Host == "" {
		return false
	}
	if !strings.EqualFold(r.Scheme, s.Scheme) || !strings.EqualFold(r.Host, s.Host) {
		return false
	}
	rp := strings.TrimSuffix(r.EscapedPath(), "/")
	sp := strings.TrimSuffix(s.EscapedPath(), "/")
	// "/v2" covers "/v2/mcp", but "/v" does not (a whole path segment must match).
	return rp == "" || rp == sp || strings.HasPrefix(sp, rp+"/")
}

// serverMetadata reads the authorization server metadata of issuer: RFC 8414 path insertion,
// then <issuer>/.well-known/oauth-authorization-server, then the OpenID configuration (both forms).
func serverMetadata(ctx context.Context, issuer string) (serverMeta, error) {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" {
		return serverMeta{}, errNoMetadata
	}
	origin := u.Scheme + "://" + u.Host
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	var candidates []string
	if path != "" {
		candidates = append(candidates,
			origin+"/.well-known/oauth-authorization-server"+path,
			origin+path+"/.well-known/oauth-authorization-server",
			origin+"/.well-known/openid-configuration"+path,
			origin+path+"/.well-known/openid-configuration")
	} else {
		candidates = append(candidates,
			origin+"/.well-known/oauth-authorization-server",
			origin+"/.well-known/openid-configuration")
	}
	for _, c := range candidates {
		var m serverMeta
		if err := getJSON(ctx, c, &m); err != nil || m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" {
			continue
		}
		return m, checkServerMeta(m)
	}
	return serverMeta{}, errNoMetadata
}

// checkServerMeta refuses servers we must not talk to: no S256 PKCE, or endpoints over plain http
// (allowed only on this machine, for local servers and tests).
func checkServerMeta(m serverMeta) error {
	if len(m.CodeChallengeMethods) > 0 && !contains(m.CodeChallengeMethods, "S256") {
		return errors.New("This server's sign-in does not support PKCE (S256); HobStack can't connect to it.")
	}
	for _, e := range []string{m.AuthorizationEndpoint, m.TokenEndpoint, m.RegistrationEndpoint} {
		if e != "" && !safeEndpoint(e) {
			return errors.New("This server's sign-in endpoints are not secure (https is required).")
		}
	}
	return nil
}

// safeEndpoint accepts https URLs, and http only on a loopback host.
func safeEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// getJSON GETs a metadata document; any non-200 answer is an error.
func getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSON))
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(out)
}

// shortNetError keeps a network error readable (the url.Error wrapper repeats the method and URL).
func shortNetError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
