// Package mcpregistry searches for MCP servers in the official registry
// (registry.modelcontextprotocol.io) and turns them into something Library can install:
// a local command (npx / uvx / docker) or a remote URL. It also reads the servers
// from the user's Claude configurations (local.go), only with the variable names.
package mcpregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DefaultBaseURL is the official registry; in tests it is changed via HOBSTACK_MCP_REGISTRY_URL.
const DefaultBaseURL = "https://registry.modelcontextprotocol.io"

// The reasons shown in the UI when a server cannot be installed.
const (
	ReasonNeedsArgs    = "Needs arguments HobStack can't fill in yet"
	ReasonNeedsHeaders = "Needs headers; not supported yet"
	ReasonEnvNames     = "Uses environment variable names HobStack can't store"
	ReasonCredential   = "Has a credential in its arguments or URL; move it to env in your Claude config, then install"
)

// pageLimit is how many servers we request per page.
const pageLimit = 30

// maxBody limits how much we read from a response (protection against huge responses).
const maxBody = 8 << 20

// ErrUnavailable: the registry does not respond (timeout, status != 200, body that is not JSON).
var ErrUnavailable = errors.New("registry unavailable")

// EnvVar is an environment variable (or a header) required by the server; only the name and metadata, never the value.
type EnvVar struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
	Secret      bool   `json:"secret"`
	// Stored: the variable becomes a Secret of the Library item (the value is asked for and saved per project).
	// From the registry only the required ones: a secret without a value stops the server for agents
	// (library.missingSecret), and an optional variable left empty must not do that.
	// From the Claude configurations all of them (the user put them there).
	Stored bool `json:"stored"`
}

// Server is a normalized result from the registry.
type Server struct {
	ID          string   `json:"id"` // name@version
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Kind        string   `json:"kind"`    // "local" | "remote"
	Runtime     string   `json:"runtime"` // "npx" | "uvx" | "docker" | ""
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	URL         string   `json:"url"`
	Env         []EnvVar `json:"env"`
	// SuggestedName is a valid name in Library ([a-z0-9-]), from the last segment of the name.
	SuggestedName string `json:"suggestedName"`
	Installable   bool   `json:"installable"`
	Reason        string `json:"reason,omitempty"` // why it cannot be installed
}

// Client talks to the registry; results sit in a TTL cache on (search, cursor).
type Client struct {
	BaseURL string
	HTTP    *http.Client
	TTL     time.Duration

	mu    sync.Mutex
	cache map[cacheKey]cacheEntry
}

type cacheKey struct{ search, cursor string }

type cacheEntry struct {
	servers []Server
	next    string
	at      time.Time
}

// NewClient uses HOBSTACK_MCP_REGISTRY_URL if set (tests), otherwise the official registry;
// 60 s timeout (the registry is sometimes slow) and 10 min cache.
func NewClient() *Client {
	// only http/https URLs with a host; anything else => the official registry
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("HOBSTACK_MCP_REGISTRY_URL")), "/")
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		base = DefaultBaseURL
	}
	return &Client{
		BaseURL: base,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
		TTL:     10 * time.Minute,
	}
}

// Search returns the installable servers (or displayable with a reason) and the next page's cursor.
// Network errors / odd responses are ErrUnavailable and do not go into the cache.
func (c *Client) Search(ctx context.Context, search, cursor string) ([]Server, string, error) {
	search = strings.TrimSpace(search)
	key := cacheKey{search, cursor}
	c.mu.Lock()
	if e, ok := c.cache[key]; ok && time.Since(e.at) < c.TTL {
		c.mu.Unlock()
		return copyServers(e.servers), e.next, nil
	}
	c.mu.Unlock()

	servers, next, err := c.fetch(ctx, search, cursor)
	if err != nil {
		return nil, "", err
	}

	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[cacheKey]cacheEntry{}
	}
	// we clean up expired entries so the map does not grow forever
	for k, e := range c.cache {
		if time.Since(e.at) >= c.TTL {
			delete(c.cache, k)
		}
	}
	c.cache[key] = cacheEntry{servers: copyServers(servers), next: next, at: time.Now()}
	c.mu.Unlock()
	return servers, next, nil
}

// copyServers: deep copy, so the caller cannot change what is in the cache.
func copyServers(in []Server) []Server {
	out := make([]Server, len(in))
	for i, s := range in {
		s.Args = slices.Clone(s.Args)
		s.Env = slices.Clone(s.Env)
		out[i] = s
	}
	return out
}

// statusError: the registry answered with a status other than 200. It is still ErrUnavailable (errors.Is),
// but the catalog needs the code (a 4xx is not retried).
type statusError struct{ Code int }

func (e *statusError) Error() string { return fmt.Sprintf("%v: status %d", ErrUnavailable, e.Code) }

func (e *statusError) Is(target error) bool { return target == ErrUnavailable }

// getPage does GET /v0/servers?<q> and returns the body (max maxBody); the timeout comes from hc.
// Any problem (network, status != 200) is ErrUnavailable. Used by Client and Catalog.
func getPage(ctx context.Context, hc *http.Client, baseURL string, q url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/v0/servers?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{Code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return body, nil
}

func (c *Client) fetch(ctx context.Context, search, cursor string) ([]Server, string, error) {
	q := url.Values{}
	if search != "" {
		q.Set("search", search)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	q.Set("version", "latest")
	q.Set("limit", fmt.Sprint(pageLimit))
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	body, err := getPage(ctx, hc, c.BaseURL, q)
	if err != nil {
		return nil, "", err
	}
	var page apiPage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, "", fmt.Errorf("%w: invalid response: %v", ErrUnavailable, err)
	}
	out := []Server{}
	for _, e := range page.Servers {
		if s, ok := normalize(e); ok {
			out = append(out, s)
		}
	}
	return out, page.Metadata.NextCursor, nil
}

// --- shape of the registry response (only the fields used) ---

type apiPage struct {
	Servers  []apiEntry `json:"servers"`
	Metadata struct {
		NextCursor string `json:"nextCursor"`
	} `json:"metadata"`
}

type apiEntry struct {
	Server apiServer `json:"server"`
	Meta   struct {
		Official *struct {
			Status    string `json:"status"`
			IsLatest  *bool  `json:"isLatest"`
			UpdatedAt string `json:"updatedAt"`
		} `json:"io.modelcontextprotocol.registry/official"`
	} `json:"_meta"`
}

type apiServer struct {
	Name        string       `json:"name"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Version     string       `json:"version"`
	Packages    []apiPackage `json:"packages"`
	Remotes     []apiRemote  `json:"remotes"`
}

type apiPackage struct {
	RegistryType     string     `json:"registryType"`
	Identifier       string     `json:"identifier"`
	Version          string     `json:"version"`
	Transport        apiRemote  `json:"transport"`
	RuntimeArguments []apiInput `json:"runtimeArguments"`
	PackageArguments []apiInput `json:"packageArguments"`
	EnvVars          []apiInput `json:"environmentVariables"`
}

type apiRemote struct {
	Type    string     `json:"type"`
	URL     string     `json:"url"`
	Headers []apiInput `json:"headers"`
}

// apiInput covers the arguments (positional / named), the environment variables and the headers.
type apiInput struct {
	Type        string                     `json:"type"` // "positional" | "named" | "" (some entries do not have it)
	Name        string                     `json:"name"`
	Value       string                     `json:"value"`
	Default     string                     `json:"default"`
	Description string                     `json:"description"`
	IsRequired  bool                       `json:"isRequired"`
	IsSecret    bool                       `json:"isSecret"`
	Variables   map[string]json.RawMessage `json:"variables"`
}

// runtimes: registryType -> the command that starts it.
var runtimes = map[string]string{"npm": "npx", "pypi": "uvx", "oci": "docker"}

// normalize transforms an entry from the registry; ok=false if it has nothing we know how to build.
// We prefer an installable local package, then an installable remote; if none is installable,
// we show the first candidate with the reason.
func normalize(e apiEntry) (Server, bool) {
	if o := e.Meta.Official; o != nil {
		if o.IsLatest != nil && !*o.IsLatest {
			return Server{}, false
		}
		if o.Status == "deleted" {
			return Server{}, false
		}
	}
	s := e.Server
	if s.Name == "" {
		return Server{}, false
	}
	base := Server{
		ID:            s.Name + "@" + s.Version,
		Name:          s.Name,
		Title:         s.Title,
		Description:   s.Description,
		Version:       s.Version,
		SuggestedName: SuggestName(s.Name),
	}

	var candidates []Server
	for _, p := range s.Packages {
		if c, ok := fromPackage(base, p); ok {
			candidates = append(candidates, c)
			break // the first buildable package
		}
	}
	for _, r := range s.Remotes {
		if c, ok := fromRemote(base, r); ok {
			candidates = append(candidates, c)
			break // the first streamable-http / sse remote
		}
	}
	if len(candidates) == 0 {
		return Server{}, false
	}
	for _, c := range candidates {
		if c.Installable {
			return c, true
		}
	}
	return candidates[0], true
}

func fromPackage(base Server, p apiPackage) (Server, bool) {
	runtime, ok := runtimes[p.RegistryType]
	if !ok || p.Transport.Type != "stdio" || !safeIdentifier.MatchString(p.Identifier) || !safeVersion(p.Version) {
		return Server{}, false
	}
	s := base
	s.Kind = "local"
	s.Runtime = runtime
	s.Command = runtime
	s.Installable = true
	for _, v := range p.EnvVars {
		if v.Name == "" {
			continue
		}
		s.Env = append(s.Env, EnvVar{Name: v.Name, Description: v.Description, Required: v.IsRequired, Secret: v.IsSecret, Stored: v.IsRequired})
	}

	// the arguments for the runtime (npx / uvx / docker) can change where the package comes from
	// (e.g. --registry) or what the container sees (-v): we ignore the optional ones,
	// and a required one makes the server uninstallable
	pkgArgs, ok := buildArgs(p.PackageArguments)
	for _, a := range p.RuntimeArguments {
		if a.IsRequired {
			ok = false
		}
	}
	if !ok {
		s.Installable = false
		s.Reason = ReasonNeedsArgs
	} else if !validEnvNames(s.Env) {
		s.Installable = false
		s.Reason = ReasonEnvNames
	}

	var args []string
	switch p.RegistryType {
	case "npm":
		id := p.Identifier
		if p.Version != "" {
			id += "@" + p.Version
		}
		args = []string{"-y", id}
	case "pypi":
		id := p.Identifier
		if p.Version != "" {
			id += "==" + p.Version
		}
		args = []string{id}
	case "oci":
		args = []string{"run", "-i", "--rm"}
		// and the optional ones: docker skips -e NAME when the variable is not set in the environment
		for _, v := range s.Env {
			args = append(args, "-e", v.Name)
		}
		args = append(args, ociImage(p.Identifier, p.Version))
	}
	s.Args = append(args, pkgArgs...)
	return s, true
}

// safeIdentifier: a package identifier cannot start with "-" (it would become an option) and has no
// odd characters (spaces, ; etc.).
var safeIdentifier = regexp.MustCompile(`^[A-Za-z0-9@][A-Za-z0-9._/@:+-]*$`)

// safeVersion: the version does not start with "-" and has no spaces.
func safeVersion(v string) bool {
	return !strings.HasPrefix(v, "-") && !strings.ContainsFunc(v, unicode.IsSpace)
}

// Copy of the rule from library.ValidSecretName (internal/library/validate.go): the variable names become
// Secrets of the Library item, so they must pass the same validation. Copied so we do not tie
// the package to library (and store); keep them in sync.
var envNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)

var reservedEnv = []string{"PATH", "HOME", "SHELL", "LD_PRELOAD", "LD_LIBRARY_PATH", "BASH_ENV", "ENV", "IFS", "PS4"}

func validEnvName(n string) bool {
	return envNameRe.MatchString(n) && !slices.Contains(reservedEnv, n) && !strings.HasPrefix(n, "DYLD_")
}

func validEnvNames(env []EnvVar) bool {
	for _, v := range env {
		if !validEnvName(v.Name) {
			return false
		}
	}
	return true
}

// ociImage adds ":<version>" only if the identifier does not already have a tag or digest.
func ociImage(id, version string) string {
	last := id[strings.LastIndex(id, "/")+1:]
	if version == "" || strings.Contains(last, ":") || strings.Contains(last, "@") {
		return id
	}
	return id + ":" + version
}

// buildArgs builds the arguments: the fixed or the default value; an optional argument without a
// value is skipped; a required one without a value (or with {variables} to fill in) => ok=false.
func buildArgs(in []apiInput) ([]string, bool) {
	var out []string
	ok := true
	for _, a := range in {
		v := a.Value
		if v == "" {
			v = a.Default
		}
		if v != "" && hasPlaceholders(v, a.Variables) {
			v = ""
		}
		named := a.Type == "named" || (a.Type == "" && a.Name != "")
		if v == "" {
			if a.IsRequired {
				ok = false
			}
			continue
		}
		if named {
			out = append(out, a.Name+"="+v)
		} else {
			out = append(out, v)
		}
	}
	return out, ok
}

// hasPlaceholders: the value contains {name} that the user must fill in.
func hasPlaceholders(v string, vars map[string]json.RawMessage) bool {
	for name := range vars {
		if strings.Contains(v, "{"+name+"}") {
			return true
		}
	}
	return false
}

func fromRemote(base Server, r apiRemote) (Server, bool) {
	if (r.Type != "streamable-http" && r.Type != "sse") || r.URL == "" {
		return Server{}, false
	}
	s := base
	s.Kind = "remote"
	s.URL = r.URL
	s.Installable = true
	for _, h := range r.Headers {
		if h.IsRequired {
			s.Installable = false
			s.Reason = ReasonNeedsHeaders
			break
		}
	}
	// template URLs ({tenant} etc.) we cannot fill in yet
	if s.Installable && strings.Contains(r.URL, "{") {
		s.Installable = false
		s.Reason = ReasonNeedsArgs
	}
	return s, true
}

var notNameChar = regexp.MustCompile(`[^a-z0-9-]+`)
var dashes = regexp.MustCompile(`-{2,}`)

// SuggestName makes a Library name from the server name: the segment after the last "/",
// lowercase, anything other than [a-z0-9-] becomes "-", no "-" at the ends, max 40.
// Library names must start with a letter, so we prefix "mcp-" when it starts with a digit.
func SuggestName(name string) string {
	n := strings.ToLower(name[strings.LastIndex(name, "/")+1:])
	n = notNameChar.ReplaceAllString(n, "-")
	n = dashes.ReplaceAllString(n, "-")
	n = strings.Trim(n, "-")
	if n == "" {
		return "mcp"
	}
	if n[0] >= '0' && n[0] <= '9' {
		n = "mcp-" + n
	}
	if len(n) > 40 {
		n = strings.TrimRight(n[:40], "-")
	}
	// Library names have at least 2 characters, and "team" is the app's MCP server
	if len(n) < 2 {
		n = "mcp-" + n
	}
	if n == "team" {
		n = "team-mcp"
	}
	return n
}
