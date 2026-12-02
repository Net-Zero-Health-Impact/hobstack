// Package runner starts `claude -p` processes, reads their stream-json output,
// writes it to the log and streams it live to subscribers (SSE). It knows nothing about
// projects or agents: it receives the arguments ready-built.
package runner

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrBusy     = errors.New("the agent already has an active run")
	ErrNotFound = errors.New("run not found")
)

// Spec describes a run: what arguments claude gets and where it runs.
type Spec struct {
	ID     string   // the run's id (NewID()); generated if empty
	Key    string   // one active run per key (e.g. "agent-12")
	Dir    string   // working directory
	Args   []string // the arguments for claude, without the binary
	Prompt string   // the turn message, only for the start event
	Env    []string // K=V added to the environment; non-empty = the inherited account variables are removed (see procEnv)
}

// Command is a Bash command run by the agent; OK is false when the result was is_error (failed or blocked).
type Command struct {
	Text string
	OK   bool
}

// Outcome is the result of a finished run, extracted from stream-json.
type Outcome struct {
	RunID         string
	Status        string // "done", "failed" or "stopped"
	SessionID     string // for --resume
	Result        string // the agent's final text
	CostUSD       float64
	Tokens        int64 // input + cache + output, from the result's "usage"
	ContextTokens int64 // the context at the agent's last message (input + cache); 0 = unknown
	ContextWindow int64 // the main model's window; 0 = unknown
	Error         string
	Denials       []Denial     // actions refused by permissions
	Changes       []FileChange // files modified by the agent, in the order of the results
	Commands      []Command    // the Bash commands run (including the failed ones)
	ToolUses      []string     // the names of all tool_uses in the run (e.g. mcp__server__tool)
	RateLimit     *RateLimit   // the account limits from the last rate_limit_event; nil = the run did not report them
	NeedsAuth     []string     // MCP servers that reported status "needs-auth" in the init event (sign-in required)
}

// RateLimit: how much of the Claude account's limits is used (0..1) and when each window resets.
type RateLimit struct {
	Status         string // allowed, allowed_warning, rejected
	FiveHourUsed   float64
	FiveHourResets time.Time
	SevenDayUsed   float64
	SevenDayResets time.Time
}

// Run is a single `claude -p` execution. It keeps the event history in
// memory, so an SSE client that connects late receives everything.
type Run struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Prompt    string    `json:"prompt"`
	StartedAt time.Time `json:"startedAt"`

	mu      sync.Mutex
	history [][]byte
	subs    map[chan []byte]struct{}
	done    bool
	status  string
	stopped bool
	reaped  bool // stopped by HobStack after the result (claude did not exit on its own)
	log     *os.File
	cancel  context.CancelFunc

	activity atomic.Int64 // files modified + Bash commands so far (for report_done during the run)
}

// publish adds an event to the history and to the log and sends it to subscribers.
// It is called from two goroutines (stdout and stderr), hence under a mutex.
func (r *Run) publish(line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.history = append(r.history, line)
	if r.log != nil {
		r.log.Write(line)
		r.log.Write([]byte("\n"))
	}
	for ch := range r.subs {
		select {
		case ch <- line:
		default:
			// the client cannot keep up; a refresh reloads the whole history
		}
	}
}

// Subscribe returns the history so far and a channel for what follows.
// If the run has already finished, the channel is nil and done is true.
func (r *Run) Subscribe() (replay [][]byte, ch chan []byte, done bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	replay = append([][]byte(nil), r.history...)
	if r.done {
		return replay, nil, true
	}
	ch = make(chan []byte, 1024)
	r.subs[ch] = struct{}{}
	return replay, ch, false
}

func (r *Run) Unsubscribe(ch chan []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.subs[ch]; ok {
		delete(r.subs, ch)
		close(ch)
	}
}

func (r *Run) finish(status string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	r.status = status
	for ch := range r.subs {
		delete(r.subs, ch)
		close(ch)
	}
	if r.log != nil {
		r.log.Close()
		r.log = nil
	}
}

func (r *Run) Status() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.done {
		return "running"
	}
	return r.status
}

// Manager keeps track of the runs in the current process.
type Manager struct {
	logDir string

	mu        sync.Mutex
	claudeBin string // "" = Claude Code is not installed yet (SetClaude sets it after installation)
	runs      map[string]*Run
	active    map[string]string // Key -> the active run's id
}

func NewManager(claudeBin, logDir string) *Manager {
	return &Manager{
		claudeBin: claudeBin,
		logDir:    logDir,
		runs:      map[string]*Run{},
		active:    map[string]string{},
	}
}

func (m *Manager) Get(id string) (*Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return r, nil
}

// Activity: how many files the run has modified and how many Bash commands it has run so far. ok = false if
// the run is not (or no longer) known.
func (m *Manager) Activity(id string) (int, bool) {
	r, err := m.Get(id)
	if err != nil {
		return 0, false
	}
	return int(r.activity.Load()), true
}

// Start starts claude with the arguments from spec. onDone (can be nil) is
// called once, from a goroutine, after the process has ended.
func (m *Manager) Start(spec Spec, onDone func(Outcome)) (*Run, error) {
	if spec.ID == "" {
		spec.ID = NewID()
	}
	m.mu.Lock()
	if _, busy := m.active[spec.Key]; busy {
		m.mu.Unlock()
		return nil, ErrBusy
	}
	m.active[spec.Key] = spec.ID // we reserve the slot before unlocking
	m.mu.Unlock()

	release := func() {
		m.mu.Lock()
		delete(m.active, spec.Key)
		m.mu.Unlock()
	}

	bin := m.Claude()
	if bin == "" {
		release()
		return nil, ErrNoClaude
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = procEnv(spec.Env)
	setProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		release()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		release()
		return nil, err
	}
	logFile, err := os.Create(filepath.Join(m.logDir, spec.ID+".jsonl"))
	if err != nil {
		cancel()
		release()
		return nil, err
	}

	run := &Run{
		ID:        spec.ID,
		Key:       spec.Key,
		Prompt:    spec.Prompt,
		StartedAt: time.Now(),
		subs:      map[chan []byte]struct{}{},
		log:       logFile,
		cancel:    cancel,
	}

	if err := cmd.Start(); err != nil {
		logFile.Close()
		cancel()
		release()
		return nil, fmt.Errorf("cannot start claude: %w", err)
	}

	m.mu.Lock()
	m.runs[run.ID] = run
	m.mu.Unlock()

	run.publish(mustJSON(map[string]any{"type": "app_start", "prompt": spec.Prompt}))
	go m.pump(run, cmd, stdout, stderr, onDone)
	return run, nil
}

// AfterResultGrace: how long we wait for claude to exit after the "result" event. In -p, claude does not exit while it
// has a command started in the background (e.g. a dev server); the run would stay "working" forever, and new messages
// would sit in the queue. After the grace we stop the process (a variable, for tests).
var AfterResultGrace = 10 * time.Second

func (m *Manager) pump(run *Run, cmd *exec.Cmd, stdout, stderr io.Reader, onDone func(Outcome)) {
	var tr tracker // used only by the stdout goroutine, read after wg.Wait
	var wg sync.WaitGroup
	wg.Add(2)

	resulted := make(chan struct{}) // closed at the first "result"
	exited := make(chan struct{})   // closed after cmd.Wait
	go func() {
		select {
		case <-resulted:
		case <-exited:
			return
		}
		select {
		case <-exited:
		case <-time.After(AfterResultGrace):
			run.mu.Lock()
			run.reaped = true
			run.mu.Unlock()
			run.publish(mustJSON(map[string]any{"type": "app_stderr", "text": "claude did not exit after its result (a background command is still running); HobStack ended the run"}))
			endAfterResult(cmd)
		}
	}()

	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stdout)
		// a stream-json line can exceed 64KB (e.g. a whole file that was read)
		sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		sawResult := false
		for sc.Scan() {
			line := append([]byte(nil), sc.Bytes()...)
			tr.observe(line)
			if tr.hasResult && !sawResult {
				sawResult = true
				close(resulted)
			}
			run.activity.Store(int64(len(tr.changes) + len(tr.commands)))
			run.publish(line)
		}
	}()

	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			run.publish(mustJSON(map[string]any{"type": "app_stderr", "text": sc.Text()}))
		}
	}()

	wg.Wait()
	waitErr := cmd.Wait()
	close(exited)

	run.mu.Lock()
	stopped := run.stopped
	if run.reaped && !stopped {
		waitErr = nil // the result had already arrived: the run ended normally
	}
	run.mu.Unlock()

	out := tr.outcome(run.ID, waitErr, stopped)
	done := map[string]any{"type": "app_done", "status": out.Status}
	if out.Error != "" {
		done["error"] = out.Error
	}
	run.publish(mustJSON(done))
	run.finish(out.Status)

	m.mu.Lock()
	if m.active[run.Key] == run.ID {
		delete(m.active, run.Key)
	}
	m.mu.Unlock()

	if onDone != nil {
		onDone(out)
	}
}

// Stop stops the run (the whole process group). The result comes through onDone.
func (m *Manager) Stop(id string) error {
	run, err := m.Get(id)
	if err != nil {
		return err
	}
	run.mu.Lock()
	run.stopped = true
	run.mu.Unlock()
	run.cancel()
	return nil
}

// ActiveCount: how many runs are running now (agents, wizard, draft).
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}

// ErrNoClaude: Claude Code is not installed (or HobStack did not find it).
var ErrNoClaude = errors.New("Claude Code (claude) is not installed; install it from HobStack's start page")

// SetClaude changes the claude binary (after the in-app install).
func (m *Manager) SetClaude(bin string) {
	m.mu.Lock()
	m.claudeBin = bin
	m.mu.Unlock()
}

// Claude returns the claude binary in use ("" = missing).
func (m *Manager) Claude() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.claudeBin
}

// Shutdown stops all active runs (on Ctrl+C).
func (m *Manager) Shutdown() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.active))
	for _, id := range m.active {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

// NewID generates a run id sortable by time: 20260929-130056-af8b6e.
func NewID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
