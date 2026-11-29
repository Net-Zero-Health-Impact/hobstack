package setup

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"hobstack/internal/mcp"
	"hobstack/internal/models"
	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

const (
	StatusRunning = "running"
	StatusReady   = "ready"
	StatusFailed  = "failed"
	StatusStopped = "stopped"
)

var ErrNotFound = errors.New("the setup session does not exist (maybe the server was restarted)")

var (
	ErrBusy     = errors.New("HobStack is still working; wait for the answer")
	ErrNotReady = errors.New("the proposal is not ready yet")
	// ErrNothingToUndo: the session's change history is empty
	ErrNothingToUndo = errors.New("there is nothing to undo")
)

// ChatMessage: a message from the conversation with HobStack after the analysis.
// Role: "user", "hobstack" or "event" (stop, error, undo).
type ChatMessage struct {
	Role string    `json:"role"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Starter is the part of runner.Manager that we need (replaced in tests).
type Starter interface {
	Start(spec runner.Spec, onDone func(runner.Outcome)) (*runner.Run, error)
	Stop(runID string) error
}

// Account: the Claude account the analyst runs on (ID 0 + Env nil = Default, the logged-in CLI).
type Account struct {
	ID  int64
	Env []string
}

// Session is one analysis from the wizard. Lives only in memory. Runs on the server
// even when the wizard page is closed; the Projects page shows it as a card.
type Session struct {
	ID          string    `json:"id"`
	RunID       string    `json:"runId"`
	Title       string    `json:"title"` // for the card: the proposed name, otherwise the folder or the description
	Workdirs    []string  `json:"workdirs"`
	Description string    `json:"description"`
	Model       string    `json:"model"`     // the analyst's model, for Retry
	ProjectID   int64     `json:"projectId"` // 0 = new project; otherwise folder mode (agents for an existing folder)
	FolderID    int64     `json:"folderId"`
	AccountID   int64     `json:"accountId"` // the account chosen at step 1 (0 = Default); becomes the created project's account
	Status      string    `json:"status"`
	Proposal    *Proposal `json:"proposal"`
	Error       string    `json:"error"`
	CreatedAt   time.Time `json:"createdAt"`

	Chat      []ChatMessage `json:"chat"`      // the conversation with HobStack after the analysis; always non-nil
	Busy      bool          `json:"busy"`      // a chat run is in progress
	ChatRunID string        `json:"chatRunId"` // the chat run in progress
	Version   int           `json:"version"`   // grows with every new proposal or Undo

	claudeSession string              // the analyst's Claude session, for --resume
	history       []*Proposal         // previous versions (Undo), at most 20
	chatTools     map[string][]string // the tools allowed per agent (lowercase) in the current chat
	chatChanged   bool                // the current chat run proposed something

	token   string
	tempDir string   // the empty folder used when there is no project folder; lives as long as the session
	cwd     string   // the folder the analyst runs in (Claude keeps sessions per cwd, for --resume)
	addDirs []string // the other folders the analyst can read (--add-dir)
	env     []string // the runs' environment (the account token); does not go out in JSON
	hidden  bool     // hidden from the list (Dismiss or project created from it)

	existing    []string // folder mode: the names of the agents that already exist
	brief       string   // folder mode: the project and the team, for the analyst's message
	projectName string   // folder mode: fills in the missing name from the proposal
}

type Manager struct {
	starter  Starter
	baseURL  string
	tempRoot string

	mu       sync.Mutex
	sessions map[string]*Session
	tokens   map[string]string // MCP token -> session id
}

func New(st Starter, baseURL, tempRoot string) *Manager {
	// sessions are only in memory: after a restart the temporary folders are left orphaned
	if tempRoot != "" {
		if entries, err := os.ReadDir(tempRoot); err == nil {
			for _, e := range entries {
				if err := os.RemoveAll(filepath.Join(tempRoot, e.Name())); err != nil {
					log.Printf("setup: nu pot sterge %s: %v", e.Name(), err)
				}
			}
		}
	}
	return &Manager{starter: st, baseURL: baseURL, tempRoot: tempRoot,
		sessions: map[string]*Session{}, tokens: map[string]string{}}
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Start starts the analyst on the default account.
func (m *Manager) Start(workdirs []string, description, model string) (Session, error) {
	return m.StartAs(Account{}, workdirs, description, model)
}

// StartAs validates the request and starts the analyst on the given account.
func (m *Manager) StartAs(acct Account, workdirs []string, description, model string) (Session, error) {
	description = strings.TrimSpace(description)
	if err := tooLong("description", description, 4000); err != nil {
		return Session{}, err
	}
	if !models.Valid(model) {
		return Session{}, ValidationError("unknown model: " + model)
	}
	dirs := []string{}
	for _, w := range workdirs {
		if w = strings.TrimSpace(w); w == "" {
			continue
		}
		dir, err := expandHome(w)
		if err != nil {
			return Session{}, err
		}
		if !filepath.IsAbs(dir) {
			return Session{}, ValidationError("the folder must be an absolute path: " + w)
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return Session{}, ValidationError("the folder does not exist: " + dir)
		}
		if dir = filepath.Clean(dir); !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) > maxFolders {
		return Session{}, ValidationError(fmt.Sprintf("at most %d folders", maxFolders))
	}
	if len(dirs) == 0 && description == "" {
		return Session{}, ValidationError("choose a folder or describe what you want to do")
	}
	// a single empty folder says nothing about the project: without a description we have nothing to analyze
	if len(dirs) == 1 && description == "" {
		if entries, _ := os.ReadDir(dirs[0]); len(entries) == 0 {
			return Session{}, ValidationError("the folder is empty: describe what you want to do")
		}
	}

	m.cleanupOld()
	s := &Session{ID: randomHex(8), RunID: runner.NewID(), Title: titleFor(dirs, description),
		Workdirs: dirs, Description: description, Model: model, AccountID: acct.ID,
		Status: StatusRunning, CreatedAt: time.Now(), token: randomHex(16), Chat: []ChatMessage{}, env: acct.Env}
	if len(dirs) > 0 {
		s.cwd, s.addDirs = dirs[0], dirs[1:]
	} else {
		s.tempDir = filepath.Join(m.tempRoot, s.ID)
		if err := os.MkdirAll(s.tempDir, 0o755); err != nil {
			return Session{}, err
		}
		s.cwd = s.tempDir
	}

	m.mu.Lock()
	m.sessions[s.ID] = s
	m.tokens[s.token] = s.ID
	m.mu.Unlock()

	spec := runner.Spec{
		ID: s.RunID, Key: "setup-" + s.ID, Dir: s.cwd,
		Args:   m.args(s, model, turnPrompt(s)),
		Prompt: turnPrompt(s),
		Env:    s.env,
	}
	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(s.ID, o) }); err != nil {
		m.finish(s.ID, runner.Outcome{RunID: s.RunID, Status: "failed", Error: err.Error()})
		return Session{}, err
	}
	return m.snapshot(s), nil
}

// FolderInput: the existing project, the analyzed folder and the current team.
type FolderInput struct {
	Project store.Project
	Folder  store.Folder
	Team    []store.Agent
	Env     []string // the project's account (Server.projectEnv)
}

// StartFolder starts the analyst for a folder of an existing project:
// proposes the folder's context and new agents for it (folder mode).
func (m *Manager) StartFolder(in FolderInput, description, model string) (Session, error) {
	description = strings.TrimSpace(description)
	if err := tooLong("description", description, 4000); err != nil {
		return Session{}, err
	}
	if !models.Valid(model) {
		return Session{}, ValidationError("unknown model: " + model)
	}
	dir := filepath.Clean(in.Folder.Path)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return Session{}, ValidationError("the folder does not exist: " + dir)
	}
	existing := make([]string, 0, len(in.Team))
	for _, a := range in.Team {
		existing = append(existing, a.Name)
	}
	m.cleanupOld()
	s := &Session{ID: randomHex(8), RunID: runner.NewID(), Title: in.Project.Name + " · " + in.Folder.Name,
		Workdirs: []string{dir}, Description: description, Model: model,
		ProjectID: in.Project.ID, FolderID: in.Folder.ID,
		Status: StatusRunning, CreatedAt: time.Now(), token: randomHex(16), Chat: []ChatMessage{},
		existing: existing, brief: folderBrief(in), projectName: in.Project.Name, cwd: dir, env: in.Env}
	for _, f := range in.Project.Folders {
		if filepath.Clean(f.Path) != dir {
			s.addDirs = append(s.addDirs, f.Path) // the other folders: read-only
		}
	}
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.tokens[s.token] = s.ID
	m.mu.Unlock()

	spec := runner.Spec{ID: s.RunID, Key: "setup-" + s.ID, Dir: s.cwd, Args: m.args(s, model, turnPrompt(s)), Prompt: turnPrompt(s), Env: s.env}
	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(s.ID, o) }); err != nil {
		m.finish(s.ID, runner.Outcome{RunID: s.RunID, Status: "failed", Error: err.Error()})
		return Session{}, err
	}
	return m.snapshot(s), nil
}

// args: the analyst's arguments for a turn (analysis or chat). turn is the turn's message.
func (m *Manager) args(s *Session, model, turn string) []string {
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{
		"allow": []string{"Read", "Glob", "Grep", "LS", "mcp__team__propose_setup"},
		"deny": []string{"Write", "Edit", "MultiEdit", "NotebookEdit", "Bash", "WebFetch", "WebSearch",
			"Agent", "TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TodoWrite"},
	}})
	system := systemPrompt
	if s.ProjectID != 0 {
		system += "\n\n" + folderSystemPrompt
	}
	out := []string{
		"-p", turn,
		"--output-format", "stream-json", "--verbose",
		"--model", model,
		"--append-system-prompt", system,
		"--setting-sources", "user",
		// without it, a tool that is not allowed blocks the run waiting for an approval
		"--permission-mode", "dontAsk",
		"--settings", string(settings),
		"--mcp-config", prompt.MCPConfig(m.baseURL+"/mcp/"+s.token, nil),
		"--strict-mcp-config",
	}
	for _, dir := range s.addDirs {
		out = append(out, "--add-dir", dir) // the analyst also reads the other folders
	}
	return out
}

// finish is called by the runner when the analyst has stopped.
func (m *Manager) finish(id string, o runner.Outcome) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return
	}
	if s.Busy && o.RunID == s.ChatRunID {
		m.finishChat(s, o)
		return
	}
	if s.Status != StatusRunning {
		return
	}
	delete(m.tokens, s.token)
	// the temporary folder stays: a later --resume must run in the same cwd
	if o.SessionID != "" {
		s.claudeSession = o.SessionID
	}
	switch {
	case o.Status == "stopped":
		s.Status = StatusStopped
	case s.Proposal != nil:
		s.Status = StatusReady // even if the run failed after proposing
	case o.Status == "failed":
		s.Status, s.Error = StatusFailed, firstNonEmpty(o.Error, o.Result, "the analysis failed")
	default:
		s.Status, s.Error = StatusFailed, "The AI did not propose anything. Try again."
	}
}

// finishChat closes a chat run; the session status stays ready. Called with m.mu held.
func (m *Manager) finishChat(s *Session, o runner.Outcome) {
	delete(m.tokens, s.token)
	s.Busy, s.ChatRunID, s.chatTools = false, "", nil
	if o.SessionID != "" {
		s.claudeSession = o.SessionID
	}
	// a run that did not change the proposal leaves no entry for Undo;
	// s.Proposal stays the version sent (with the user's edits)
	if !s.chatChanged && len(s.history) > 0 {
		s.history = s.history[:len(s.history)-1]
	}
	now := time.Now()
	switch {
	case o.Status == "stopped":
		s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "Stopped.", At: now})
	case o.Status == "failed":
		s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "HobStack failed: " + firstNonEmpty(o.Error, o.Result, "unknown error"), At: now})
	default:
		s.Chat = append(s.Chat, ChatMessage{Role: "hobstack", Text: firstNonEmpty(o.Result, "Done."), At: now})
	}
}

// Chat sends a message to HobStack (the analyst, resumed with --resume) about the
// proposal. current is the proposal from the page, with the user's edits.
func (m *Manager) Chat(id, message string, current Proposal) (Session, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return Session{}, ValidationError("the message is empty")
	}
	if err := tooLong("message", message, 4000); err != nil {
		return Session{}, err
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return Session{}, ErrNotFound
	}
	if s.Busy {
		m.mu.Unlock()
		return Session{}, ErrBusy
	}
	// a hidden session may have lost its temporary folder
	if s.hidden || s.Status != StatusReady || s.claudeSession == "" {
		m.mu.Unlock()
		return Session{}, ErrNotReady
	}
	existing := s.existing
	m.mu.Unlock()

	// own copy: the caller's proposal is not shared with the session
	current, err := cloneProposal(current)
	if err != nil {
		return Session{}, err
	}
	if err := ValidateProposal(&current, false, existing); err != nil {
		return Session{}, err
	}
	tools := map[string][]string{}
	for _, a := range current.Agents {
		tools[strings.ToLower(a.Name)] = a.Tools
	}
	turn, err := chatTurn(current, message)
	if err != nil {
		return Session{}, err
	}

	m.mu.Lock()
	if s.Busy { // another message won in the meantime
		m.mu.Unlock()
		return Session{}, ErrBusy
	}
	if s.hidden || s.Status != StatusReady { // a Dismiss between the two locks deletes the temporary folder
		m.mu.Unlock()
		return Session{}, ErrNotReady
	}
	// the version sent (with the user's edits) becomes the current proposal and
	// goes into the history: Undo after HobStack's change brings it back exactly like this
	p := current
	s.Proposal = &p
	s.history = append(s.history, &p)
	if len(s.history) > 20 {
		s.history = s.history[len(s.history)-20:]
	}
	s.Chat = append(s.Chat, ChatMessage{Role: "user", Text: message, At: time.Now()})
	s.Busy, s.ChatRunID, s.chatTools, s.chatChanged = true, runner.NewID(), tools, false
	delete(m.tokens, s.token)
	s.token = randomHex(16)
	m.tokens[s.token] = s.ID
	args := append(m.args(s, s.Model, turn), "--resume", s.claudeSession)
	spec := runner.Spec{ID: s.ChatRunID, Key: "setup-" + s.ID, Dir: s.cwd, Args: args, Prompt: turn, Env: s.env}
	m.mu.Unlock()

	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(s.ID, o) }); err != nil {
		m.finish(s.ID, runner.Outcome{RunID: spec.ID, Status: "failed", Error: err.Error()})
		return Session{}, err
	}
	return m.snapshot(s), nil
}

// Undo brings back the proposal from before the last change.
func (m *Manager) Undo(id string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, ErrNotFound
	}
	if s.Busy {
		return Session{}, ErrBusy
	}
	if len(s.history) == 0 {
		return Session{}, ErrNothingToUndo
	}
	s.Proposal = s.history[len(s.history)-1]
	s.history = s.history[:len(s.history)-1]
	s.Version++
	s.Chat = append(s.Chat, ChatMessage{Role: "event", Text: "Undid the last change.", At: time.Now()})
	return *s, nil
}

// cloneProposal makes a deep copy (slices are not shared).
func cloneProposal(p Proposal) (Proposal, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return Proposal{}, err
	}
	var out Proposal
	err = json.Unmarshal(raw, &out)
	return out, err
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func (m *Manager) Get(id string) (Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return Session{}, false
	}
	return *s, true
}

func (m *Manager) snapshot(s *Session) Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *s
}

// List returns the visible sessions, newest first (for the Projects page).
func (m *Manager) List() []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Session{}
	for _, s := range m.sessions {
		if !s.hidden {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Dismiss removes the session from the list; if the analysis is still running, it stops it.
// The session stays accessible by id until the 24h cleanup.
func (m *Manager) Dismiss(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	s.hidden = true
	running, runID, tempDir := s.Status == StatusRunning, s.RunID, s.tempDir
	if s.Busy {
		running, runID = true, s.ChatRunID
	}
	m.mu.Unlock()
	if running {
		// the temporary folder is deleted at cleanup, after the run has stopped
		return m.starter.Stop(runID)
	}
	if tempDir != "" {
		os.RemoveAll(tempDir)
	}
	return nil
}

func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	s, ok := m.sessions[id]
	runID := ""
	if ok {
		runID = s.RunID
		if s.Busy {
			runID = s.ChatRunID // stops the chat run in progress
		}
	}
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	return m.starter.Stop(runID)
}

// cleanupOld deletes finished sessions older than 24h.
func (m *Manager) cleanupOld() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.Status != StatusRunning && !s.Busy && time.Since(s.CreatedAt) > 24*time.Hour {
			delete(m.sessions, id)
			if s.tempDir != "" {
				os.RemoveAll(s.tempDir)
			}
		}
	}
}

// propose is called from MCP by the analyst.
func (m *Manager) propose(id string, raw json.RawMessage) (string, error) {
	var p Proposal
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", ValidationError("the proposal is not valid JSON: " + err.Error())
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	var running, busy, folderMode bool
	var workdirs, existing []string
	var projectName string
	var chatTools map[string][]string
	if ok {
		running, workdirs, existing, folderMode = s.Status == StatusRunning, s.Workdirs, s.existing, s.ProjectID != 0
		projectName, busy, chatTools = s.projectName, s.Busy, s.chatTools
	}
	m.mu.Unlock()
	// accepted during the analysis (running) or in a chat run (busy)
	if !ok || !(running || busy) {
		return "", ErrNotFound
	}
	// Workdirs and existing do not change after start
	if folderMode && strings.TrimSpace(p.Name) == "" {
		p.Name = projectName // the analyst may omit the name; we use the project's
	}
	if folderMode {
		// in folder mode "agents[].folder" is ignored (all agents go in the analyzed folder)
		for i := range p.Agents {
			p.Agents[i].Folder = ""
		}
	}
	if busy {
		// in chat: HobStack keeps the tools chosen by the user, but does not add web
		if err := ValidateProposal(&p, false, existing); err != nil {
			return "", err
		}
		// rename: a single sent agent disappeared and a single one is new => it is the same agent,
		// so keep its tools
		var newNames []string
		seen := map[string]bool{}
		for _, a := range p.Agents {
			n := strings.ToLower(a.Name)
			seen[n] = true
			if _, known := chatTools[n]; !known {
				newNames = append(newNames, n)
			}
		}
		var missing []string
		for n := range chatTools {
			if !seen[n] {
				missing = append(missing, n)
			}
		}
		renamedFrom := map[string]string{}
		if len(missing) == 1 && len(newNames) == 1 {
			renamedFrom[newNames[0]] = missing[0]
		}
		for _, a := range p.Agents {
			n := strings.ToLower(a.Name)
			allowed := chatTools[n]
			if old, ok := renamedFrom[n]; ok {
				allowed = chatTools[old]
			}
			for _, tool := range a.Tools {
				if slices.Contains(safeTools, tool) || slices.Contains(allowed, tool) {
					continue
				}
				return "", ValidationError(fmt.Sprintf("you may not add the web tool (%s: %s); the user adds it", a.Name, tool))
			}
		}
	} else if err := ValidateProposal(&p, true, existing); err != nil {
		return "", err
	}
	check := CheckFolderPaths(&p, workdirs)
	if folderMode {
		check = CheckFolderProposal(&p, workdirs[0])
	}
	if check != nil {
		return "", check
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.Status != StatusRunning && !s.Busy {
		return "", ErrNotFound
	}
	s.Proposal = &p // a new proposal replaces the old one
	s.Version++
	if s.Busy {
		s.chatChanged = true
		// its chat reply reaches the user
		return "Proposal received. Now reply to the user in one or two sentences with what you changed.", nil
	}
	if !folderMode {
		s.Title = p.Name // in folder mode the title stays "<project> · <folder>"
	}
	return "Proposal received. You are done: do nothing else.", nil
}

// Wrap puts the wizard's tokens in front of the team's backend.
func (m *Manager) Wrap(inner mcp.Backend) mcp.Backend { return &backend{Backend: inner, m: m} }

type backend struct {
	mcp.Backend
	m *Manager
}

func (b *backend) Resolve(token string) (mcp.Caller, bool) {
	b.m.mu.Lock()
	id, ok := b.m.tokens[token]
	b.m.mu.Unlock()
	if ok {
		return mcp.Caller{SetupID: id}, true
	}
	return b.Backend.Resolve(token)
}

func (b *backend) ProposeSetup(c mcp.Caller, args json.RawMessage) (string, error) {
	if c.SetupID == "" {
		return "", errors.New("propose_setup is only for the setup wizard")
	}
	return b.m.propose(c.SetupID, args)
}

// ProposeAgent: only the AI agent draft has the tool (see internal/draft).
func (b *backend) ProposeAgent(mcp.Caller, json.RawMessage) (string, error) {
	return "", errors.New("propose_agent is only for agent drafts")
}

// titleFor gives a title for the card until the proposal arrives: the folder name,
// otherwise the first line of the description, shortened.
func titleFor(workdirs []string, description string) string {
	if len(workdirs) > 0 {
		return filepath.Base(workdirs[0])
	}
	line, _, _ := strings.Cut(description, "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 60 {
		line = strings.TrimSpace(string(r[:60])) + "…"
	}
	return line
}

// expandHome turns ~/x into the full path.
func expandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}
