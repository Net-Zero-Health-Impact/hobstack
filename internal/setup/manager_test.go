package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

type fakeStarter struct {
	mu      sync.Mutex
	specs   []runner.Spec
	done    map[string]func(runner.Outcome)
	stopped []string
}

func (f *fakeStarter) Start(s runner.Spec, d func(runner.Outcome)) (*runner.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, s)
	f.done[s.ID] = d
	return nil, nil
}
func (f *fakeStarter) Stop(id string) error {
	f.mu.Lock()
	f.stopped = append(f.stopped, id)
	f.mu.Unlock()
	return nil
}

// innerBackend: the team's backend; here it resolves nothing.
type innerBackend struct{ mcp.Backend }

func (innerBackend) Resolve(string) (mcp.Caller, bool) { return mcp.Caller{}, false }

func newTest(t *testing.T) (*Manager, *fakeStarter) {
	f := &fakeStarter{done: map[string]func(runner.Outcome){}}
	return New(f, "http://127.0.0.1:1", t.TempDir()), f
}

// tokenOf extracts the MCP token from the --mcp-config argument (the last part of the URL).
func tokenOf(t *testing.T, s runner.Spec) string {
	t.Helper()
	for i, a := range s.Args {
		if a == "--mcp-config" {
			var cfg struct {
				MCPServers map[string]struct {
					URL string `json:"url"`
				} `json:"mcpServers"`
			}
			json.Unmarshal([]byte(s.Args[i+1]), &cfg)
			url := cfg.MCPServers["team"].URL
			return url[strings.LastIndex(url, "/")+1:]
		}
	}
	t.Fatal("no --mcp-config")
	return ""
}

const good = `{"name":"Shop","goal":"g","context":"c","agents":[{"name":"Ana","role":"Lead","responsibilities":"x","reportsTo":""}]}`

func TestManagerHappyPath(t *testing.T) {
	m, f := newTest(t)
	dir := t.TempDir()
	s, err := m.Start([]string{dir}, "a shop", "haiku")
	if err != nil {
		t.Fatal(err)
	}
	spec := f.specs[0]
	if spec.Dir != dir || spec.ID != s.RunID || !strings.Contains(strings.Join(spec.Args, " "), "mcp__team__propose_setup") || !strings.Contains(strings.Join(spec.Args, " "), "--permission-mode dontAsk") {
		t.Fatalf("spec: %+v", spec)
	}
	b := m.Wrap(innerBackend{})
	c, ok := b.Resolve(tokenOf(t, spec))
	if !ok || c.SetupID != s.ID {
		t.Fatalf("resolve: %+v %v", c, ok)
	}
	if _, err := b.ProposeSetup(c, json.RawMessage(`{"name":"","agents":[]}`)); err == nil {
		t.Fatal("the invalid proposal should have been refused")
	}
	if _, err := b.ProposeSetup(c, json.RawMessage(good)); err != nil {
		t.Fatal(err)
	}
	// the second valid proposal replaces the first
	if _, err := b.ProposeSetup(c, json.RawMessage(strings.Replace(good, `"Shop"`, `"Shop 2"`, 1))); err != nil {
		t.Fatal(err)
	}
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "done"})
	got, _ := m.Get(s.ID)
	if got.Status != StatusReady || got.Proposal == nil || got.Proposal.Name != "Shop 2" {
		t.Fatalf("session: %+v", got)
	}
	if _, ok := b.Resolve(tokenOf(t, spec)); ok {
		t.Fatal("the token should have been deleted at the end")
	}
}

func TestManagerNoProposalFails(t *testing.T) {
	m, f := newTest(t)
	s, _ := m.Start(nil, "a notes app", "sonnet")
	spec := f.specs[0]
	if _, err := os.Stat(spec.Dir); err != nil || !strings.HasPrefix(spec.Dir, m.tempRoot) {
		t.Fatalf("without a folder a temporary folder was expected: %s %v", spec.Dir, err)
	}
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "done"})
	got, _ := m.Get(s.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "did not propose anything") {
		t.Fatalf("%+v", got)
	}
	// the temporary folder lives as long as the session (--resume must run in the same cwd)
	if _, err := os.Stat(spec.Dir); err != nil {
		t.Fatalf("the temporary folder should still exist: %v", err)
	}
	if err := m.Dismiss(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spec.Dir); !os.IsNotExist(err) {
		t.Fatal("the temporary folder should have been deleted at Dismiss")
	}
}

// the 24h cleanup deletes the temporary folder too
func TestCleanupRemovesTempDir(t *testing.T) {
	m, f := newTest(t)
	s, _ := m.Start(nil, "notes", "sonnet")
	spec := f.specs[0]
	f.done[spec.ID](runner.Outcome{RunID: spec.ID, Status: "done"})
	m.mu.Lock()
	m.sessions[s.ID].CreatedAt = time.Now().Add(-25 * time.Hour)
	m.mu.Unlock()
	m.cleanupOld()
	if _, err := os.Stat(spec.Dir); !os.IsNotExist(err) {
		t.Fatal("the temporary folder should have been deleted at cleanup")
	}
}

// --add-dir: only the other folders, each once
func TestAddDirs(t *testing.T) {
	m, f := newTest(t)
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "go.mod"), []byte("module a"), 0o644)
	m.Start([]string{a, b}, "", "sonnet")
	if n := countFlag(f.specs[0].Args, "--add-dir"); n != 1 || !hasArgPair(f.specs[0].Args, "--add-dir", b) {
		t.Fatalf("start: %v", f.specs[0].Args)
	}
	in, client, _ := folderInput(t)
	m.StartFolder(in, "", "sonnet")
	if n := countFlag(f.specs[1].Args, "--add-dir"); n != 1 || !hasArgPair(f.specs[1].Args, "--add-dir", client) {
		t.Fatalf("start folder: %v", f.specs[1].Args)
	}
	if argAfter(f.specs[1].Args, "-p") != f.specs[1].Prompt {
		t.Fatal("-p should be the turn")
	}
}

func countFlag(args []string, flag string) int {
	n := 0
	for _, a := range args {
		if a == flag {
			n++
		}
	}
	return n
}

func TestManagerStopAndValidation(t *testing.T) {
	m, f := newTest(t)
	if _, err := m.Start(nil, "  ", "sonnet"); err == nil {
		t.Fatal("empty folder and description: an error was expected")
	}
	if _, err := m.Start([]string{filepath.Join(t.TempDir(), "does-not-exist")}, "", "sonnet"); err == nil {
		t.Fatal("nonexistent folder: an error was expected")
	}
	if _, err := m.Start(nil, "x", "gpt-5"); err == nil {
		t.Fatal("invalid model: an error was expected")
	}
	s, _ := m.Start(nil, "x", "sonnet")
	if err := m.Stop(s.ID); err != nil || len(f.stopped) != 1 {
		t.Fatalf("stop: %v %v", err, f.stopped)
	}
	f.done[s.RunID](runner.Outcome{RunID: s.RunID, Status: "stopped"})
	if got, _ := m.Get(s.ID); got.Status != StatusStopped {
		t.Fatalf("%+v", got)
	}
	if err := m.Stop("nonexistent"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
}

// an empty folder without a description has nothing to analyze
func TestManagerEmptyFolderNeedsDescription(t *testing.T) {
	m, f := newTest(t)
	if _, err := m.Start([]string{t.TempDir()}, "", "sonnet"); err == nil || !strings.Contains(err.Error(), "the folder is empty") {
		t.Fatalf("got %v", err)
	}
	if len(f.specs) != 0 {
		t.Fatal("no run should have started")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o644)
	if _, err := m.Start([]string{dir}, "", "sonnet"); err != nil {
		t.Fatalf("a folder with files and no description is ok: %v", err)
	}
}

// the list for the Projects page: newest first, without the hidden ones
func TestManagerListAndDismiss(t *testing.T) {
	m, f := newTest(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o644)
	a, _ := m.Start([]string{dir}, "", "sonnet")
	b, _ := m.Start(nil, "a blog about engines", "haiku")
	if a.Title != filepath.Base(dir) || b.Title != "a blog about engines" || b.Model != "haiku" {
		t.Fatalf("titles: %q %q, model %q", a.Title, b.Title, b.Model)
	}
	list := m.List()
	if len(list) != 2 || list[0].ID != b.ID {
		t.Fatalf("list: %+v", list)
	}

	// the proposal gives the title
	c, _ := m.Wrap(innerBackend{}).Resolve(tokenOf(t, f.specs[0]))
	if _, err := m.Wrap(innerBackend{}).ProposeSetup(c, json.RawMessage(good)); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get(a.ID); got.Title != "Shop" {
		t.Fatalf("title after the proposal: %q", got.Title)
	}

	// hiding a running analysis also stops it
	if err := m.Dismiss(b.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.stopped) != 1 || f.stopped[0] != b.RunID {
		t.Fatalf("stop: %v", f.stopped)
	}
	if list := m.List(); len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("after dismiss: %+v", list)
	}
	// a hidden session can still be opened by id
	if _, ok := m.Get(b.ID); !ok {
		t.Fatal("the hidden session should still exist")
	}

	// a finished session is hidden without stop
	f.done[a.RunID](runner.Outcome{RunID: a.RunID, Status: "done"})
	if err := m.Dismiss(a.ID); err != nil || len(f.stopped) != 1 {
		t.Fatalf("dismiss finished: %v %v", err, f.stopped)
	}
	if len(m.List()) != 0 {
		t.Fatal("the list should be empty")
	}
	if err := m.Dismiss("nonexistent"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
}

func TestTitleFromLongDescription(t *testing.T) {
	m, _ := newTest(t)
	s, _ := m.Start(nil, strings.Repeat("abcde ", 30)+"\nsecond line", "sonnet")
	if len([]rune(s.Title)) > 61 || !strings.HasSuffix(s.Title, "…") {
		t.Fatalf("title: %q", s.Title)
	}
}

func TestManagerSeveralFolders(t *testing.T) {
	m, f := newTest(t)
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "go.mod"), []byte("module a"), 0o644)
	s, err := m.Start([]string{a, " ", b, a}, "", "sonnet") // empty and duplicate ignored
	if err != nil {
		t.Fatal(err)
	}
	spec := f.specs[0]
	if spec.Dir != a || !hasArgPair(spec.Args, "--add-dir", b) || len(s.Workdirs) != 2 || s.Title != filepath.Base(a) {
		t.Fatalf("spec: dir=%s args=%v session=%+v", spec.Dir, spec.Args, s)
	}
	if !strings.Contains(spec.Prompt, "- "+a) || !strings.Contains(spec.Prompt, "- "+b) {
		t.Fatalf("turn prompt:\n%s", spec.Prompt)
	}
	// the analyst must propose exactly the chosen folders
	bk := m.Wrap(innerBackend{})
	c, _ := bk.Resolve(tokenOf(t, spec))
	if _, err := bk.ProposeSetup(c, json.RawMessage(good)); err == nil || !strings.Contains(err.Error(), "folders") {
		t.Fatalf("without folders it should have been refused: %v", err)
	}
	withFolders := strings.Replace(good, `"agents"`, `"folders":[{"path":"`+a+`","name":"Client"},{"path":"`+b+`","name":"Landing"}],"agents"`, 1)
	if _, err := bk.ProposeSetup(c, json.RawMessage(withFolders)); err != nil {
		t.Fatal(err)
	}
}

func hasArgPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func folderInput(t *testing.T) (FolderInput, string, string) {
	client, landing := t.TempDir(), t.TempDir()
	return FolderInput{
		Project: store.Project{ID: 3, Name: "Probe", Goal: "Ship v2", Context: "Shared API", Folders: []store.Folder{
			{ID: 1, Name: "Client", Path: client}, {ID: 2, Name: "Landing", Path: landing},
		}},
		Folder: store.Folder{ID: 2, Name: "Landing", Path: landing},
		Team:   []store.Agent{{ID: 7, Name: "Lead", Role: "Lead"}, {ID: 8, Name: "Rook", Role: "Backend", ParentID: ptr64(7)}},
	}, client, landing
}

func ptr64(v int64) *int64 { return &v }

func TestStartFolder(t *testing.T) {
	m, f := newTest(t)
	in, client, landing := folderInput(t)
	s, err := m.StartFolder(in, "a landing page for pricing", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	spec := f.specs[0]
	if spec.Dir != landing || !hasArgPair(spec.Args, "--add-dir", client) || s.ProjectID != 3 || s.FolderID != 2 || s.Title != "Probe · Landing" {
		t.Fatalf("spec dir=%s session=%+v", spec.Dir, s)
	}
	for _, want := range []string{"Project: Probe", "Folder to set up: Landing (" + landing + ")", "- Rook: Backend", "reports to Lead", "a landing page for pricing"} {
		if !strings.Contains(spec.Prompt, want) {
			t.Errorf("turn prompt without %q:\n%s", want, spec.Prompt)
		}
	}
	if sys := argAfter(spec.Args, "--append-system-prompt"); !strings.Contains(sys, "EXISTING project") {
		t.Fatalf("system prompt without the folder mode")
	}

	// the proposal: existing boss ok; taken name or other folder refused; the title stays
	bk := m.Wrap(innerBackend{})
	c, _ := bk.Resolve(tokenOf(t, spec))
	taken := `{"name":"Probe","agents":[{"name":"rook","role":"x","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(taken)); err == nil || !strings.Contains(err.Error(), "already an agent") {
		t.Fatalf("name taken: %v", err)
	}
	wrongFolder := `{"name":"Probe","folders":[{"path":"` + client + `"}],"agents":[{"name":"Lia","role":"x","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(wrongFolder)); err == nil {
		t.Fatal("another folder should have been refused")
	}
	okProp := `{"name":"Probe","folders":[{"path":"` + landing + `","context":"Hugo"}],"agents":[{"name":"Lia","role":"Landing lead","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(okProp)); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get(s.ID); got.Title != "Probe · Landing" || got.Proposal == nil {
		t.Fatalf("%+v", got)
	}
	// without "name" (filled in from the project) and folder without path: accepted
	noName := `{"folders":[{"name":"Landing"}],"agents":[{"name":"Mia","role":"x","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(noName)); err != nil {
		t.Fatalf("without name: %v", err)
	}
	if got, _ := m.Get(s.ID); got.Proposal.Name != "Probe" {
		t.Fatalf("name: %q", got.Proposal.Name)
	}
	// "agents[].folder" is ignored in folder mode, even if it does not exist in "folders"
	withFolder := `{"agents":[{"name":"Zoe","role":"x","folder":"Landing","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(withFolder)); err != nil {
		t.Fatalf("agents[].folder should have been ignored: %v", err)
	}
}

func TestStartFolderValidation(t *testing.T) {
	m, _ := newTest(t)
	in, _, _ := folderInput(t)
	if _, err := m.StartFolder(in, "", "gpt-5"); err == nil {
		t.Fatal("invalid model")
	}
	in.Folder.Path = filepath.Join(in.Folder.Path, "does-not-exist")
	if _, err := m.StartFolder(in, "", "sonnet"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing folder: %v", err)
	}
}

// argAfter returns the value after a flag
func argAfter(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func TestStartAsCarriesAccount(t *testing.T) {
	m, f := newTest(t)
	env := []string{"CLAUDE_CODE_OAUTH_TOKEN=work"}
	s, err := m.StartAs(Account{ID: 7, Env: env}, nil, "notes app", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if s.AccountID != 7 || len(f.specs) != 1 || len(f.specs[0].Env) != 1 || f.specs[0].Env[0] != env[0] {
		t.Fatalf("session=%+v env=%v", s, f.specs[0].Env)
	}
	if _, err := m.Start(nil, "notes", "sonnet"); err != nil {
		t.Fatal(err)
	}
	if f.specs[1].Env != nil {
		t.Fatalf("Start without account: Env = %v", f.specs[1].Env)
	}
	dir := t.TempDir()
	in := FolderInput{Project: store.Project{ID: 3, Name: "Acme", Folders: []store.Folder{{ID: 1, Name: "app", Path: dir}}},
		Folder: store.Folder{ID: 1, Name: "app", Path: dir}, Env: env}
	if _, err := m.StartFolder(in, "", "sonnet"); err != nil {
		t.Fatal(err)
	}
	if got := f.specs[2].Env; len(got) != 1 || got[0] != env[0] {
		t.Fatalf("StartFolder: Env = %v", got)
	}
}
