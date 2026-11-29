// Package skillsrc brings in skills from outside Library: search on skills.sh, the official
// Anthropic skills and the archives from GitHub (remote.go, archive.go), the skills already installed in Claude
// (local.go) and a folder's fingerprint (fingerprint.go).
package skillsrc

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
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var (
	// ErrUnavailable: the network, a status != 200 or an invalid response.
	ErrUnavailable = errors.New("skills source unavailable")
	// ErrRateLimited: GitHub limits requests (403 with X-RateLimit-Remaining: 0, or 429).
	ErrRateLimited = errors.New("github rate limited")
	// ErrNotFound: the skill (or the repo / commit) does not exist.
	ErrNotFound = errors.New("skill not found")
	// ErrTooLarge: the skill exceeds Library's limits or the archive exceeds the read limit.
	ErrTooLarge = errors.New("skill too large")
	// ErrBadArchive: the archive has a forbidden path or a broken format.
	ErrBadArchive = errors.New("bad skill archive")
)

// srcError is an error with a user-facing message that answers to errors.Is(err, kind).
type srcError struct {
	msg  string
	kind error
}

func (e *srcError) Error() string { return e.msg }
func (e *srcError) Unwrap() error { return e.kind }

func errorf(kind error, format string, args ...any) error {
	return &srcError{msg: fmt.Sprintf(format, args...), kind: kind}
}

const (
	OfficialRepo = "anthropics/skills"

	searchTTL   = 10 * time.Minute
	officialTTL = time.Hour
	maxJSON     = 4 << 20 // JSON responses are small; the limit is only a safeguard
	maxSkillMD  = 256 << 10
	maxCached   = 200 // searches kept in cache
)

// Remote talks to skills.sh and GitHub. GET only, no credentials.
type Remote struct {
	SkillsURL, APIURL, CodeloadURL, RawURL string
	HTTP                                   *http.Client // for small requests (30 s timeout)
	fetchHTTP                              *http.Client // for archives, see fetchClient

	mu       sync.Mutex
	searches map[string]searchEntry
	official []Official
	offAt    time.Time
}

type searchEntry struct {
	hits []Hit
	at   time.Time
}

// NewRemote takes the base URLs from HOBSTACK_* (for tests only); a value that is not
// http/https with a host leaves the default.
func NewRemote() *Remote {
	r := &Remote{
		SkillsURL:   baseURL("HOBSTACK_SKILLS_URL", "https://skills.sh"),
		APIURL:      baseURL("HOBSTACK_GITHUB_API_URL", "https://api.github.com"),
		CodeloadURL: baseURL("HOBSTACK_GITHUB_CODELOAD_URL", "https://codeload.github.com"),
		RawURL:      baseURL("HOBSTACK_GITHUB_RAW_URL", "https://raw.githubusercontent.com"),
		HTTP:        &http.Client{Timeout: 30 * time.Second},
	}
	r.fetchClient()
	return r
}

func baseURL(env, def string) string {
	v := strings.TrimRight(strings.TrimSpace(os.Getenv(env)), "/")
	if v == "" {
		return def
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return def
	}
	return v
}

// partRe: a part of owner/repo or a skillId.
var partRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

func validPart(s string) bool {
	return partRe.MatchString(s) && !strings.Contains(s, "..") && s != "."
}

// ValidRepo: "owner/repo", each part with [A-Za-z0-9._-], without "..".
func ValidRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	return ok && validPart(owner) && validPart(name)
}

// ValidSkillID: [A-Za-z0-9._-], without "..".
func ValidSkillID(id string) bool { return validPart(id) }

var shaRe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// get makes the GET request with the usual client and returns the body (to be closed by the caller) only for 200.
func (r *Remote) get(ctx context.Context, u string) (io.ReadCloser, error) {
	client := r.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return r.getWith(ctx, client, u)
}

func (r *Remote) getWith(ctx context.Context, client *http.Client, u string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	req.Header.Set("User-Agent", "HobStack")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	resp.Body.Close()
	switch {
	// the primary limit (403 + X-RateLimit-Remaining: 0), the secondary one (403 + Retry-After) and 429
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			resp.Header.Get("Retry-After") != ""):
		return nil, errorf(ErrRateLimited, "GitHub is rate limiting requests; try again in a few minutes.")
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w: %s returned 404", ErrNotFound, redactURL(u))
	}
	return nil, fmt.Errorf("%w: %s returned %d", ErrUnavailable, redactURL(u), resp.StatusCode)
}

// redactURL removes the query from error messages (only the path matters).
func redactURL(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// getJSON decodes the response into v; invalid JSON = ErrUnavailable.
func (r *Remote) getJSON(ctx context.Context, u string, v any) error {
	body, err := r.get(ctx, u)
	if err != nil {
		return err
	}
	defer body.Close()
	if err := json.NewDecoder(io.LimitReader(body, maxJSON)).Decode(v); err != nil {
		return fmt.Errorf("%w: bad response from %s: %v", ErrUnavailable, redactURL(u), err)
	}
	return nil
}

// Hit is a result from skills.sh.
type Hit struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Source   string `json:"source"` // owner/repo
	SkillID  string `json:"skillId"`
	Installs int    `json:"installs"`
	Official bool   `json:"official"`
}

// Search searches skills.sh. Under 2 characters: nil, nil without a request. The Official results
// (anthropics/skills) first, then skills.sh order; 10 min cache on the text.
func (r *Remote) Search(ctx context.Context, q string) ([]Hit, error) {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) < 2 {
		return nil, nil
	}
	r.mu.Lock()
	if e, ok := r.searches[q]; ok && time.Since(e.at) < searchTTL {
		r.mu.Unlock()
		return slices.Clone(e.hits), nil
	}
	r.mu.Unlock()

	var resp struct {
		Skills []Hit `json:"skills"`
	}
	if err := r.getJSON(ctx, r.SkillsURL+"/api/search?q="+url.QueryEscape(q), &resp); err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrRateLimited) {
			// for skills.sh any unexpected response means "unavailable"
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return nil, err
	}
	hits := make([]Hit, 0, len(resp.Skills))
	for _, h := range resp.Skills {
		// the data is external: we keep only what can be installed
		if !ValidRepo(h.Source) || !ValidSkillID(h.SkillID) {
			continue
		}
		h.Official = strings.EqualFold(h.Source, OfficialRepo)
		if h.Name == "" {
			h.Name = h.SkillID
		}
		hits = append(hits, h)
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Official && !hits[j].Official })

	r.mu.Lock()
	if r.searches == nil || len(r.searches) >= maxCached {
		r.searches = map[string]searchEntry{}
	}
	r.searches[q] = searchEntry{hits: slices.Clone(hits), at: time.Now()}
	r.mu.Unlock()
	return hits, nil
}

// Official is a skill from anthropics/skills/skills.
type Official struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"` // the path in the repo, e.g. "skills/pdf"
}

// Official returns the official skills (the folders in anthropics/skills/skills) with the description
// from SKILL.md (raw.githubusercontent.com, does not consume from the API limit); 1 h cache.
func (r *Remote) Official(ctx context.Context) ([]Official, error) {
	r.mu.Lock()
	if r.official != nil && time.Since(r.offAt) < officialTTL {
		list := slices.Clone(r.official)
		r.mu.Unlock()
		return list, nil
	}
	r.mu.Unlock()

	var entries []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := r.getJSON(ctx, r.APIURL+"/repos/"+OfficialRepo+"/contents/skills", &entries); err != nil {
		return nil, err
	}
	list := []Official{}
	for _, e := range entries {
		if e.Type == "dir" && ValidSkillID(e.Name) {
			list = append(list, Official{Name: e.Name, Path: "skills/" + e.Name})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

	// descriptions in parallel, 4 at a time; a missing SKILL.md leaves the description empty,
	// and the list is not kept in cache (the next request tries again)
	var failed atomic.Bool
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range list {
		wg.Add(1)
		go func(o *Official) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			body, err := r.get(ctx, r.RawURL+"/"+OfficialRepo+"/HEAD/"+o.Path+"/SKILL.md")
			if err != nil {
				failed.Store(true)
				return
			}
			defer body.Close()
			data, err := io.ReadAll(io.LimitReader(body, maxSkillMD))
			if err != nil {
				failed.Store(true)
			}
			_, o.Description = Frontmatter(data)
		}(&list[i])
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if !failed.Load() {
		r.mu.Lock()
		r.official, r.offAt = slices.Clone(list), time.Now()
		r.mu.Unlock()
	}
	return list, nil
}

// HeadCommit: the current commit of the default branch (commits/HEAD).
func (r *Remote) HeadCommit(ctx context.Context, repo string) (string, error) {
	if !ValidRepo(repo) {
		return "", fmt.Errorf("invalid repository %q", repo)
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := r.getJSON(ctx, r.APIURL+"/repos/"+repo+"/commits/HEAD", &c); err != nil {
		return "", err
	}
	if !shaRe.MatchString(c.SHA) {
		return "", fmt.Errorf("%w: bad commit from GitHub", ErrUnavailable)
	}
	return c.SHA, nil
}

// PathCommit: the last commit on the default branch that touches the path (commits?path=&per_page=1);
// none = ErrNotFound.
func (r *Remote) PathCommit(ctx context.Context, repo, path string) (string, error) {
	return r.PathCommitAt(ctx, repo, path, "")
}

// PathCommitAt: like PathCommit, but the history starts from commit at (&sha=at); at "" = the default branch.
// On install: the commit that last changed the folder in the downloaded archive (not one that came in meanwhile).
func (r *Remote) PathCommitAt(ctx context.Context, repo, path, at string) (string, error) {
	if !ValidRepo(repo) {
		return "", fmt.Errorf("invalid repository %q", repo)
	}
	if at != "" && !shaRe.MatchString(at) {
		return "", fmt.Errorf("invalid commit %q", at)
	}
	var list []struct {
		SHA string `json:"sha"`
	}
	u := r.APIURL + "/repos/" + repo + "/commits?path=" + url.QueryEscape(path) + "&per_page=1"
	if at != "" {
		u += "&sha=" + at
	}
	if err := r.getJSON(ctx, u, &list); err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", errorf(ErrNotFound, "No commits for %s in %s.", path, repo)
	}
	if !shaRe.MatchString(list[0].SHA) {
		return "", fmt.Errorf("%w: bad commit from GitHub", ErrUnavailable)
	}
	return list[0].SHA, nil
}

// fetchClient is the client for archives: no timeout on the whole body (a big archive on a slow network
// can take long), only 30 s until the response headers; the rest is stopped by the request's ctx.
func (r *Remote) fetchClient() *http.Client {
	if r.fetchHTTP == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.ResponseHeaderTimeout = 30 * time.Second
		r.fetchHTTP = &http.Client{Transport: tr}
	}
	return r.fetchHTTP
}
