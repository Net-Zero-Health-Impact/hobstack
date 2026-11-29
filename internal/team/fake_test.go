package team

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"hobstack/internal/events"
	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// fakeStarter replaces the runner: it records what would have been started, and
// the test decides when and how each run ends (finish).
type fakeStarter struct {
	mu      sync.Mutex
	specs   []runner.Spec
	onDone  map[string]func(runner.Outcome)
	stopped []string
	failErr error // if set, the next Start fails with it
	// activity: how many changes (files + commands) each run has made so far; missing = unknown
	activity map[string]int
}

// Activity imitates runner.Manager.Activity for tests.
func (f *fakeStarter) Activity(runID string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.activity[runID]
	return n, ok
}

// setActivity sets a run's activity.
func (f *fakeStarter) setActivity(runID string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activity == nil {
		f.activity = map[string]int{}
	}
	f.activity[runID] = n
}

func newFakeStarter() *fakeStarter {
	return &fakeStarter{onDone: map[string]func(runner.Outcome){}}
}

func (f *fakeStarter) Start(spec runner.Spec, onDone func(runner.Outcome)) (*runner.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failErr != nil {
		err := f.failErr
		f.failErr = nil
		return nil, err
	}
	f.specs = append(f.specs, spec)
	f.onDone[spec.ID] = onDone
	return nil, nil
}

func (f *fakeStarter) Stop(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeStarter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

// last returns the last run started for the agent.
func (f *fakeStarter) last(t *testing.T, a store.Agent) runner.Spec {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("agent-%d", a.ID)
	for i := len(f.specs) - 1; i >= 0; i-- {
		if f.specs[i].Key == key {
			return f.specs[i]
		}
	}
	t.Fatalf("niciun run pentru %s", a.Name)
	return runner.Spec{}
}

// finish simulates the claude process ending.
func (f *fakeStarter) finish(id string, o runner.Outcome) {
	f.mu.Lock()
	cb := f.onDone[id]
	f.mu.Unlock()
	o.RunID = id
	cb(o)
}

type fixture struct {
	st   *store.Store
	tm   *Team
	fs   *fakeStarter
	p    store.Project
	lead store.Agent
	rook store.Agent
	vera store.Agent
	db   string // the database path (for tests that break it on purpose)
}

// setup: project with lead + two workers (Rook can write files, Vera cannot).
func setup(t *testing.T) *fixture {
	t.Helper()
	db := filepath.Join(t.TempDir(), "t.db")
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	p := store.Project{Name: "ApiUnit", Goal: "Import OpenAPI", Workdir: t.TempDir(), MaxParallel: 2}
	lead, err := st.CreateProject(&p)
	if err != nil {
		t.Fatal(err)
	}
	rook := store.Agent{ProjectID: p.ID, Name: "Rook", Role: "Backend Dev", ParentID: &lead.ID, Model: "sonnet", Tools: []string{"write"}}
	vera := store.Agent{ProjectID: p.ID, Name: "Vera", Role: "QA", ParentID: &lead.ID, Model: "haiku"}
	for _, a := range []*store.Agent{&rook, &vera} {
		if err := st.CreateAgent(a); err != nil {
			t.Fatal(err)
		}
	}
	fs := newFakeStarter()
	tm := New(st, fs, events.NewHub(), "http://127.0.0.1:7777")
	return &fixture{st: st, tm: tm, fs: fs, p: p, lead: lead, rook: rook, vera: vera, db: db}
}

// agent adds an agent to the fixture's project; parent/reviewer can be nil.
func (f *fixture) agent(t *testing.T, name string, parent, reviewer *store.Agent) store.Agent {
	t.Helper()
	a := store.Agent{ProjectID: f.p.ID, Name: name, Role: "Dev", Model: "haiku"}
	if parent != nil {
		a.ParentID = &parent.ID
	}
	if reviewer != nil {
		a.ReviewerID = &reviewer.ID
	}
	if err := f.st.CreateAgent(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) leadCaller() mcp.Caller {
	return mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, IsLead: true}
}

func (f *fixture) workerCaller(a store.Agent, taskID int64) mcp.Caller {
	return mcp.Caller{ProjectID: f.p.ID, AgentID: a.ID, TaskID: taskID, HasParent: true}
}

// caller finds the MCP identity of a started run, from --mcp-config.
func (f *fixture) caller(t *testing.T, spec runner.Spec) mcp.Caller {
	t.Helper()
	var cfg struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(argValue(spec.Args, "--mcp-config")), &cfg); err != nil {
		t.Fatal(err)
	}
	url := cfg.MCPServers["team"].URL
	c, ok := f.tm.Resolve(url[strings.LastIndex(url, "/")+1:])
	if !ok {
		t.Fatalf("token inactiv pentru run-ul %s", spec.ID)
	}
	return c
}

// task creates a task directly in the store, with the desired status.
func (f *fixture) task(t *testing.T, title string, who store.Agent, status string) store.Task {
	t.Helper()
	task := store.Task{ProjectID: f.p.ID, Title: title, AssigneeID: who.ID, CreatorID: &f.lead.ID}
	if err := f.st.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	if status != store.StatusQueued {
		task.Status = status
		if status == store.StatusReview {
			task.ReviewStage = store.StageLead
		}
		if err := f.st.SaveTask(&task); err != nil {
			t.Fatal(err)
		}
	}
	return task
}

func (f *fixture) wantStatus(t *testing.T, number int, status string) store.Task {
	t.Helper()
	task, err := f.st.GetTaskByNumber(f.p.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != status {
		t.Fatalf("T-%d are status %q, vreau %q", number, task.Status, status)
	}
	return task
}

// hasMessage looks for a message that contains the text in the agent's thread.
func (f *fixture) hasMessage(agentID int64, text string) bool {
	msgs, _ := f.st.ListMessages(agentID)
	for _, m := range msgs {
		if strings.Contains(m.Text, text) {
			return true
		}
	}
	return false
}

func argValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// lastOK returns the last run started for the agent, or false if none was started.
func (f *fakeStarter) lastOK(a store.Agent) (runner.Spec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fmt.Sprintf("agent-%d", a.ID)
	for i := len(f.specs) - 1; i >= 0; i-- {
		if f.specs[i].Key == key {
			return f.specs[i], true
		}
	}
	return runner.Spec{}, false
}
