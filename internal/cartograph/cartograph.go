// Package cartograph draws the project map: a short, read-only Claude run that reads the code and saves
// named Mermaid diagrams through the MCP tools save_diagram / delete_diagram (spec:
// docs/superpowers/specs/2026-11-29-hobstack-project-map-design.md). Modeled on internal/draft: the run's
// state lives in memory, the diagrams go straight to the database as they come.
package cartograph

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hobstack/internal/mcp"
	"hobstack/internal/models"
	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// Timeout: how long a map run is allowed to take (reading a codebase takes longer than a draft).
const Timeout = 10 * time.Minute

// The run's modes: the whole map, one diagram again, a new diagram on a question, a diagram that does not parse.
const (
	ModeFull = "full"
	ModeOne  = "one"
	ModeAsk  = "ask"
	ModeFix  = "fix"
)

// DefaultModel is used until the project has run a map with another model.
const DefaultModel = "sonnet"

// The limits from the spec.
const (
	maxTitle   = 80
	maxMermaid = 20000
	maxNotes   = 4000
	maxNodes   = 40
	maxAsk     = 1000
)

var ErrBusy = errors.New("the map is already being drawn for this project")

var keyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// diagramTypes: the first word of the Mermaid source that is accepted.
var diagramTypes = []string{"flowchart", "graph", "sequenceDiagram", "classDiagram", "stateDiagram", "stateDiagram-v2", "erDiagram"}

type Starter interface {
	Start(spec runner.Spec, onDone func(runner.Outcome)) (*runner.Run, error)
	Stop(runID string) error
}

// FolderRef is a folder the run may read. ProjectID different from Input.ProjectID = a linked project's folder.
type FolderRef struct {
	ID        int64
	ProjectID int64
	Project   string
	Name      string
	Path      string
}

// Traffic: what HobStack knows of the requests from one project to another (ask_project / request_project_work).
type Traffic struct {
	From, To        string
	Questions, Work int
	Recent          []string // the newest titles or questions, short
}

type Input struct {
	ProjectID  int64
	Name, Goal string
	Mode       string
	Key        string // ModeOne / ModeFix: the diagram
	Ask        string // ModeAsk: what to draw
	ParseError string // ModeFix: the error from the browser
	Model      string // "" = the last model used on the project, otherwise DefaultModel
	Folders    []FolderRef
	Linked     []store.LinkedProject
	Traffic    []Traffic
	Env        []string // the project's Claude account (nil = Default)
}

// Status is the state of the project's map run, as the UI sees it.
type Status struct {
	Running   bool      `json:"running"`
	Mode      string    `json:"mode,omitempty"`
	Key       string    `json:"key,omitempty"`
	StartedAt time.Time `json:"startedAt,omitzero"`
}

type run struct {
	projectID    int64
	mode, key    string
	model        string
	runID, token string
	startedAt    time.Time
	folders      map[int64]bool // the folder ids that nodes may point to
	saved        int            // diagrams saved or deleted in this run
	timedOut     bool
}

type Manager struct {
	starter  Starter
	db       *store.Store
	publish  func(projectID int64)
	baseURL  string
	tempRoot string
	// after: the clock (replaced in tests); starts fn after d
	after func(d time.Duration, fn func())

	mu     sync.Mutex
	runs   map[int64]*run  // by project: only one map run at a time
	tokens map[string]*run // the run's MCP token
}

// New: publish is called after every change of a project's map (the SSE event "map").
func New(st Starter, db *store.Store, publish func(projectID int64), baseURL, tempRoot string) *Manager {
	return &Manager{starter: st, db: db, publish: publish, baseURL: baseURL, tempRoot: tempRoot,
		after: func(d time.Duration, fn func()) { time.AfterFunc(d, fn) },
		runs:  map[int64]*run{}, tokens: map[string]*run{}}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *Manager) Start(in Input) (Status, error) {
	in.Ask = strings.TrimSpace(in.Ask)
	switch in.Mode {
	case ModeFull:
	case ModeOne, ModeFix:
		if !keyRe.MatchString(in.Key) {
			return Status{}, errors.New("say which diagram to redraw (key)")
		}
	case ModeAsk:
		if in.Ask == "" || utf8.RuneCountInString(in.Ask) > maxAsk {
			return Status{}, fmt.Errorf("say in 1-%d characters what to draw", maxAsk)
		}
	default:
		return Status{}, errors.New("unknown mode: " + in.Mode)
	}
	if in.Model == "" {
		in.Model = DefaultModel
		if pm, err := m.db.GetProjectMap(in.ProjectID); err == nil && pm.Model != "" {
			in.Model = pm.Model
		}
	}
	if !models.Valid(in.Model) {
		return Status{}, errors.New("unknown model: " + in.Model)
	}
	if len(in.Folders) == 0 || in.Folders[0].ProjectID != in.ProjectID {
		return Status{}, errors.New("the project has no folder to read")
	}
	current, err := m.db.ListDiagrams(in.ProjectID)
	if err != nil {
		return Status{}, err
	}

	m.mu.Lock()
	if _, busy := m.runs[in.ProjectID]; busy {
		m.mu.Unlock()
		return Status{}, ErrBusy
	}
	r := &run{projectID: in.ProjectID, mode: in.Mode, key: in.Key, model: in.Model, runID: runner.NewID(),
		token: randomHex(16), startedAt: time.Now().UTC(), folders: map[int64]bool{}}
	for _, f := range in.Folders {
		r.folders[f.ID] = true
	}
	m.runs[in.ProjectID] = r
	m.tokens[r.token] = r
	st := m.snapshot(r)
	m.mu.Unlock()

	turn := turnPrompt(in, current)
	spec := runner.Spec{ID: r.runID, Key: fmt.Sprintf("map-%d", in.ProjectID), Dir: in.Folders[0].Path,
		Args: m.args(r, in, turn), Prompt: turn, Env: in.Env}
	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(r, o) }); err != nil {
		m.mu.Lock()
		m.drop(r)
		m.mu.Unlock()
		return Status{}, err
	}
	m.after(Timeout, func() {
		m.mu.Lock()
		running := m.runs[r.projectID] == r
		if running {
			r.timedOut = true
		}
		m.mu.Unlock()
		if running {
			m.starter.Stop(r.runID)
		}
	})
	m.publish(in.ProjectID)
	return st, nil
}

func (m *Manager) args(r *run, in Input, turn string) []string {
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{
		"allow": []string{"Read", "Glob", "Grep", "LS", "mcp__team__save_diagram", "mcp__team__delete_diagram"},
		"deny": []string{"Write", "Edit", "MultiEdit", "NotebookEdit", "Bash", "WebFetch", "WebSearch",
			"Agent", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TodoWrite"},
	}})
	out := []string{
		"-p", turn,
		"--output-format", "stream-json", "--verbose",
		"--model", in.Model,
		"--append-system-prompt", systemPrompt,
		"--setting-sources", "user",
		"--permission-mode", "dontAsk",
		"--settings", string(settings),
		"--mcp-config", prompt.MCPConfig(m.baseURL+"/mcp/"+r.token, nil),
		"--strict-mcp-config",
	}
	for _, f := range in.Folders[1:] {
		out = append(out, "--add-dir", f.Path) // the other folders and the linked projects' folders, read-only
	}
	return out
}

// drop forgets the run; called with m.mu held
func (m *Manager) drop(r *run) {
	if m.runs[r.projectID] == r {
		delete(m.runs, r.projectID)
	}
	delete(m.tokens, r.token)
}

func (m *Manager) finish(r *run, o runner.Outcome) {
	m.mu.Lock()
	if m.runs[r.projectID] != r {
		m.mu.Unlock()
		return
	}
	m.drop(r)
	timedOut, saved := r.timedOut, r.saved
	m.mu.Unlock()

	errMsg := ""
	switch {
	case timedOut:
		errMsg = "The map took too long (10 min). The diagrams saved so far stay; try again or draw one part at a time."
	case o.Status == "failed":
		errMsg = firstNonEmpty(o.Error, o.Result, "the map run failed")
	case o.Status == "done" && saved == 0 && (r.mode != ModeFull || m.hasNoDiagrams(r.projectID)):
		// a full Refresh on a map that is still right may change nothing: that is a success
		errMsg = "The AI did not draw any diagram. Try again."
	}
	full := r.mode == ModeFull && o.Status == "done"
	_ = m.db.RecordMapRun(r.projectID, r.model, o.CostUSD, full, errMsg) // a deleted project: nothing to record
	m.publish(r.projectID)
}

func (m *Manager) hasNoDiagrams(projectID int64) bool {
	list, err := m.db.ListDiagrams(projectID)
	return err == nil && len(list) == 0
}

// Status: the project's map run (Running false when none is running).
func (m *Manager) Status(projectID int64) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[projectID]; ok {
		return m.snapshot(r)
	}
	return Status{}
}

// snapshot: called with m.mu held
func (m *Manager) snapshot(r *run) Status {
	return Status{Running: true, Mode: r.mode, Key: r.key, StartedAt: r.startedAt}
}

// Stop stops the project's map run; nothing running is not an error.
func (m *Manager) Stop(projectID int64) error {
	m.mu.Lock()
	r, ok := m.runs[projectID]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	return m.starter.Stop(r.runID)
}

type diagramArgs struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Mermaid string `json:"mermaid"`
	Notes   string `json:"notes"`
	Nodes   []struct {
		ID     string `json:"id"`
		Folder int64  `json:"folder"`
		Path   string `json:"path"`
		Line   int    `json:"line"`
	} `json:"nodes"`
}

func (m *Manager) save(r *run, raw json.RawMessage) (string, error) {
	var a diagramArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", errors.New("invalid arguments: " + err.Error())
	}
	a.Key, a.Title = strings.TrimSpace(a.Key), strings.TrimSpace(a.Title)
	switch {
	case !keyRe.MatchString(a.Key):
		return "", errors.New("key: lowercase a-z, 0-9 and -, max 40 characters, e.g. checkout-flow")
	case a.Title == "" || utf8.RuneCountInString(a.Title) > maxTitle:
		return "", fmt.Errorf("title: 1-%d characters", maxTitle)
	case strings.TrimSpace(a.Mermaid) == "" || utf8.RuneCountInString(a.Mermaid) > maxMermaid:
		return "", fmt.Errorf("mermaid: 1-%d characters; split a big diagram into several", maxMermaid)
	case !knownType(a.Mermaid):
		return "", errors.New("mermaid: start with flowchart, graph, sequenceDiagram, classDiagram, stateDiagram(-v2) or erDiagram")
	case (r.mode == ModeOne || r.mode == ModeFix) && a.Key != r.key:
		return "", fmt.Errorf("key: this run only redraws %q; save it with that key", r.key)
	case utf8.RuneCountInString(a.Notes) > maxNotes:
		return "", fmt.Errorf("notes: at most %d characters", maxNotes)
	case len(a.Nodes) > maxNodes:
		return "", fmt.Errorf("nodes: at most %d", maxNodes)
	}
	d := store.Diagram{ProjectID: r.projectID, Key: a.Key, Title: a.Title, Mermaid: a.Mermaid, Notes: strings.TrimSpace(a.Notes)}
	var dropped []string
	for _, n := range a.Nodes {
		p := filepath.FromSlash(strings.TrimSpace(n.Path))
		if n.ID == "" || !r.folders[n.Folder] || p == "" || !filepath.IsLocal(p) {
			dropped = append(dropped, n.ID)
			continue
		}
		d.Nodes = append(d.Nodes, store.DiagramNode{ID: n.ID, Folder: n.Folder, Path: filepath.ToSlash(p), Line: max(n.Line, 0)})
	}
	if _, err := m.db.SaveDiagram(d); err != nil {
		if errors.Is(err, store.ErrTooManyDiagrams) {
			return "", err
		}
		return "", errors.New("could not save the diagram: " + err.Error())
	}
	m.mu.Lock()
	r.saved++
	m.mu.Unlock()
	m.publish(r.projectID)
	out := "Saved " + a.Key + "."
	if len(dropped) > 0 {
		out += " These nodes were not linked (folder not in the list, or the path is not relative inside it): " + strings.Join(dropped, ", ") + "."
	}
	return out, nil
}

// knownType: the first line that is not empty and not a %% comment starts with a known diagram type.
func knownType(src string) bool {
	for line := range strings.SplitSeq(src, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		word, _, _ := strings.Cut(line, " ")
		for _, t := range diagramTypes {
			if word == t {
				return true
			}
		}
		return false
	}
	return false
}

func (m *Manager) remove(r *run, key string) (string, error) {
	if r.mode != ModeFull {
		return "", errors.New("delete_diagram is only for redrawing the whole map")
	}
	if err := m.db.DeleteDiagram(r.projectID, strings.TrimSpace(key)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("there is no diagram %q", key)
		}
		return "", err
	}
	m.mu.Lock()
	r.saved++
	m.mu.Unlock()
	m.publish(r.projectID)
	return "Deleted " + key + ".", nil
}

func (m *Manager) Wrap(inner mcp.Backend) mcp.Backend { return &backend{Backend: inner, m: m} }

type backend struct {
	mcp.Backend
	m *Manager
}

func (b *backend) Resolve(token string) (mcp.Caller, bool) {
	b.m.mu.Lock()
	r, ok := b.m.tokens[token]
	b.m.mu.Unlock()
	if ok {
		return mcp.Caller{ProjectID: r.projectID, MapRunID: r.runID}, true
	}
	return b.Backend.Resolve(token)
}

// runOf: the running map run of the caller
func (b *backend) runOf(c mcp.Caller) (*run, error) {
	if c.MapRunID == "" {
		return nil, errors.New("this tool is only for the project map")
	}
	b.m.mu.Lock()
	defer b.m.mu.Unlock()
	r, ok := b.m.runs[c.ProjectID]
	if !ok || r.runID != c.MapRunID {
		return nil, errors.New("this map run is no longer running")
	}
	return r, nil
}

func (b *backend) SaveDiagram(c mcp.Caller, args json.RawMessage) (string, error) {
	r, err := b.runOf(c)
	if err != nil {
		return "", err
	}
	return b.m.save(r, args)
}

func (b *backend) DeleteDiagram(c mcp.Caller, key string) (string, error) {
	r, err := b.runOf(c)
	if err != nil {
		return "", err
	}
	return b.m.remove(r, key)
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
