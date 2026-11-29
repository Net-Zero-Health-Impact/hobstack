// Package team coordinates the agent teams: it implements the MCP tools
// (create_task, report_done...), starts runs when there is something to do and
// updates the state when they finish. It is the only package that ties store,
// runner, mcp and prompt together. The source of truth is the database; in memory we keep
// only the active runs and their tokens.
package team

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"hobstack/internal/config"
	"hobstack/internal/events"
	"hobstack/internal/gitsnap"
	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// An agent's statuses, shown in the UI and in the team list.
const (
	StatusWorking = "Working"
	StatusQueued  = "Queued"
	StatusIdle    = "Idle"
)

// Starter starts and stops claude processes. In production it is *runner.Manager,
// in tests a fake that only records the calls.
type Starter interface {
	Start(spec runner.Spec, onDone func(runner.Outcome)) (*runner.Run, error)
	Stop(runID string) error
}

type Team struct {
	st      *store.Store
	runs    Starter
	hub     *events.Hub
	baseURL string // e.g. http://127.0.0.1:7777, for the MCP server URL

	// filesRoot is the root of the project folders (config.Paths.Projects).
	// Empty = agents get no files (the tests' case).
	filesRoot string

	// lib builds the project's Library plugin; nil = no Library (tests).
	lib *library.Lib
	// installMCP: direct install of an MCP server by a lead (web); nil = install_mcp always makes a request.
	installMCP MCPInstaller

	// now gives the current time (time.Now); the stuck-task detector's ticker
	// and the web use it through Now.
	now func() time.Time

	// work serializes all state changes: MCP tools, end of run,
	// reconciliation, UI actions. It is simpler than analysing every
	// goroutine combination, and the operations are short anyway.
	work sync.Mutex

	mu      sync.Mutex          // protects the fields below
	active  map[int64]activeRun // agentID -> its active run
	tokens  map[string]mcp.Caller
	pending map[int64]bool // projects that must be reconciled
	// cardHold: project -> the moment of the last account error. Until Start team only the brainstorming
	// cards touched by the user after it start (the others would fail the same way, each with its own note).
	cardHold map[int64]time.Time
	held     int // how many reasons stop new runs (Hold): the update, Claude Code missing
	wake     chan struct{}
}

type activeRun struct {
	runID       string
	projectID   int64
	taskID      int64
	token       string
	accountID   int64             // the run's Claude account; 0 = Default
	request     *store.Message    // the user's last message delivered at start (chat runs only)
	questions   []int64           // questions from other projects delivered to the run: it cannot ask in turn (anti-loop), and they are closed at the end
	snap        *gitsnap.Snapshot // the folder's git state at start (run on a task that can write); nil = no repo
	userStop    bool              // the user pressed Stop on the agent / task: the task stays stopped in the queue
	cardID      int64             // != 0 = brainstorming run for this card
	topicID     int64             // the card's topic (the Claude session is per topic and agent)
	taskSession bool              // the run is on the task's session (task_sessions), not the agent's
	handover    bool              // handover run: at the end the agent's session is cleared (handoverDone)
}

// setRequest keeps the user message that started the agent's active run.
func (t *Team) setRequest(agentID int64, m store.Message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ar, ok := t.active[agentID]; ok {
		ar.request = &m
		t.active[agentID] = ar
	}
}

// addQuestions keeps the questions (request ids) delivered to the agent's active run.
func (t *Team) addQuestions(agentID int64, ids []int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ar, ok := t.active[agentID]; ok {
		ar.questions = append(ar.questions, ids...)
		t.active[agentID] = ar
	}
}

// answeringOf: the agent's run runID (still active) received a question from a linked project.
func (t *Team) answeringOf(agentID int64, runID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	ar, ok := t.active[agentID]
	return ok && ar.runID == runID && len(ar.questions) > 0
}

// markAnswering: after the run started with the given notes, keeps the questions received among them.
func (t *Team) markAnswering(agentID int64, notes []store.Message) {
	var ids []int64
	for _, n := range notes {
		if n.RequestID != nil {
			ids = append(ids, *n.RequestID)
		}
	}
	if len(ids) > 0 {
		t.addQuestions(agentID, ids)
	}
}

// requestOf returns the message kept for the agent's run runID, if it is still active.
func (t *Team) requestOf(agentID int64, runID string) (store.Message, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ar, ok := t.active[agentID]
	if !ok || ar.runID != runID || ar.request == nil {
		return store.Message{}, false
	}
	return *ar.request, true
}

func New(st *store.Store, runs Starter, hub *events.Hub, baseURL string) *Team {
	return &Team{
		st:       st,
		runs:     runs,
		hub:      hub,
		baseURL:  baseURL,
		now:      time.Now,
		active:   map[int64]activeRun{},
		tokens:   map[string]mcp.Caller{},
		pending:  map[int64]bool{},
		cardHold: map[int64]time.Time{},
		wake:     make(chan struct{}, 1),
	}
}

// SetLibrary ties Library to the runs.
func (t *Team) SetLibrary(l *library.Lib) { t.lib = l }

// SetFilesRoot sets the root with the projects' files.
func (t *Team) SetFilesRoot(root string) { t.filesRoot = root }

// filesDir returns a project's files folder, or "" without a root.
func (t *Team) filesDir(projectID int64) string {
	if t.filesRoot == "" {
		return ""
	}
	return config.ProjectFilesDir(t.filesRoot, projectID)
}

// Resolve finds the agent by the token in the MCP URL (implements mcp.Backend).
func (t *Team) Resolve(token string) (mcp.Caller, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c, ok := t.tokens[token]
	return c, ok
}

// Kick asks for the project to be reconciled. It does not block: the loop in Run (Task 9)
// picks up the request; several Kicks in a row merge into a single reconciliation.
func (t *Team) Kick(projectID int64) {
	t.mu.Lock()
	t.pending[projectID] = true
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default: // a signal is already waiting
	}
}

// Hold stops (on) or resumes starting new runs in all projects; runs in progress finish
// their work. Each Hold(true) has its Hold(false) pair (the update while agents wait, Claude Code
// missing until installed); runs start again after the last resume, when the postponed projects are reconciled.
func (t *Team) Hold(on bool) {
	t.mu.Lock()
	if on {
		t.held++
	} else if t.held > 0 {
		t.held--
	}
	free := t.held == 0
	t.mu.Unlock()
	if !on && free {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
}

// ActiveCount: how many team runs have not ended yet (the process is running or finish has not reached the lock).
func (t *Team) ActiveCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.active)
}

// Drain waits for the current reconciliation or finish to end (before the restart after an update,
// so the database is not closed in the middle of a write).
func (t *Team) Drain() {
	t.work.Lock()
	t.work.Unlock()
}

// ActiveRunID returns the agent's active run or "".
func (t *Team) ActiveRunID(agentID int64) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active[agentID].runID
}

// ProjectActive says whether any agent of the project is running now.
func (t *Team) ProjectActive(projectID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ar := range t.active {
		if ar.projectID == projectID {
			return true
		}
	}
	return false
}

func (t *Team) isActive(agentID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.active[agentID]
	return ok
}

// activeTaskID returns the task of the agent's active run; 0 = no active
// run or run without a task.
func (t *Team) activeTaskID(agentID int64) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active[agentID].taskID
}

// ActiveTaskID: the task the agent is working on now (0 = none); for the board.
func (t *Team) ActiveTaskID(agentID int64) int64 { return t.activeTaskID(agentID) }

// WorkingOn says whether the assigned agent has an active run on the given task now.
func (t *Team) WorkingOn(taskID, assigneeID int64) bool {
	if taskID == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	ar, ok := t.active[assigneeID]
	return ok && ar.taskID == taskID
}

// AgentStatus returns the displayed status and the current task (in progress or the next one).
func (t *Team) AgentStatus(a store.Agent, tasks []store.Task) (string, *store.Task) {
	pending, _ := t.st.HasUndelivered(a.ID)
	var current *store.Task
	for _, want := range []string{store.StatusInProgress, store.StatusQueued} {
		for i := range tasks {
			if current == nil && tasks[i].AssigneeID == a.ID && tasks[i].Status == want && !tasks[i].Stopped {
				current = &tasks[i]
			}
		}
	}
	return t.statusOf(a, tasks, pending), current
}

func (t *Team) statusOf(a store.Agent, tasks []store.Task, pending bool) string {
	if t.isActive(a.ID) {
		return StatusWorking
	}
	if pending {
		return StatusQueued
	}
	for _, task := range tasks {
		if task.AssigneeID == a.ID && task.Status == store.StatusQueued && !task.Stopped {
			return StatusQueued
		}
	}
	return StatusIdle
}

func (t *Team) emit(projectID int64, typ string, data any) {
	if t.hub != nil {
		t.hub.Publish(projectID, typ, data)
	}
}

// note adds an event to an agent's thread. delivered=false puts it in
// the agent's queue: it gets it at the next run (that is how the lead learns of results).
func (t *Team) note(projectID, agentID int64, text string, delivered bool) error {
	return t.addNote(store.Message{ProjectID: projectID, AgentID: agentID, Kind: store.KindEvent, Text: text, Delivered: delivered})
}

// noteOnTask leaves the agent an undelivered note for the run on the given task (with a new session on the task
// it does not enter a chat run).
func (t *Team) noteOnTask(task store.Task, agentID int64, text string) error {
	return t.addNote(store.Message{ProjectID: task.ProjectID, AgentID: agentID, Kind: store.KindEvent, Text: text, TaskID: &task.ID})
}

// addNote saves the note and tells the UI.
func (t *Team) addNote(m store.Message) error {
	if err := t.st.AddMessage(&m); err != nil {
		return err
	}
	t.emit(m.ProjectID, "message", m)
	return nil
}

func newToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// noteMax limits the texts put in notifications: the turn message ends up as a
// command-line argument, and the operating system limits their length.
const noteMax = 4000

func clip(s string) string {
	r := []rune(s)
	if len(r) <= noteMax {
		return s
	}
	return string(r[:noteMax]) + " [...]"
}

// ProposeSetup belongs to the wizard (setup package); the team does not serve it.
func (t *Team) ProposeSetup(mcp.Caller, json.RawMessage) (string, error) {
	return "", errors.New("propose_setup is not available here")
}

// ProposeAgent: only the AI agent draft has the tool (see internal/draft).
func (t *Team) ProposeAgent(mcp.Caller, json.RawMessage) (string, error) {
	return "", errors.New("propose_agent is only for agent drafts")
}

// SaveDiagram / DeleteDiagram: only the project map's cartographer has them (see internal/cartograph).
func (t *Team) SaveDiagram(mcp.Caller, json.RawMessage) (string, error) {
	return "", errors.New("save_diagram is only for the project map")
}

func (t *Team) DeleteDiagram(mcp.Caller, string) (string, error) {
	return "", errors.New("delete_diagram is only for the project map")
}

// ErrAgentBusy: the agent has an active run (New chat asks for it to be stopped first).
var ErrAgentBusy = errors.New("the agent is working; stop it first")

// NewChat starts a new chat with the agent: new Claude session at the next
// message, and the thread shows only what follows (the history stays saved).
func (t *Team) NewChat(agentID int64) (store.Message, error) {
	t.work.Lock()
	defer t.work.Unlock()
	if t.ActiveRunID(agentID) != "" {
		return store.Message{}, ErrAgentBusy
	}
	m, err := t.st.StartNewChat(agentID, "New chat started.")
	if err != nil {
		return store.Message{}, err
	}
	t.emit(m.ProjectID, "message", m)
	return m, nil
}
