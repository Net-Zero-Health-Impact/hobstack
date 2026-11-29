package cartograph

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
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

func (f *fakeStarter) finish(i int, o runner.Outcome) {
	f.mu.Lock()
	s := f.specs[i]
	d := f.done[s.ID]
	f.mu.Unlock()
	o.RunID = s.ID
	d(o)
}

type inner struct{ mcp.Backend }

func (inner) Resolve(string) (mcp.Caller, bool) { return mcp.Caller{}, false }

type env struct {
	m         *Manager
	f         *fakeStarter
	st        *store.Store
	p         store.Project
	folder    store.Folder
	published []int64
	timers    []func()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := store.Project{Name: "Shop", Goal: "Sell things", Workdir: t.TempDir()}
	if _, err := st.CreateProject(&p); err != nil {
		t.Fatal(err)
	}
	folders, _ := st.ListFolders(p.ID)
	e := &env{f: &fakeStarter{done: map[string]func(runner.Outcome){}}, st: st, p: p, folder: folders[0]}
	e.m = New(e.f, st, func(pid int64) { e.published = append(e.published, pid) }, "http://127.0.0.1:1", t.TempDir())
	e.m.after = func(_ time.Duration, fn func()) { e.timers = append(e.timers, fn) }
	return e
}

func (e *env) input(mode string) Input {
	return Input{ProjectID: e.p.ID, Name: e.p.Name, Goal: e.p.Goal, Mode: mode, Model: "sonnet",
		Folders: []FolderRef{
			{ID: e.folder.ID, ProjectID: e.p.ID, Project: e.p.Name, Name: e.folder.Name, Path: e.folder.Path},
			{ID: 900, ProjectID: 77, Project: "Billing", Name: "api", Path: "/srv/billing"},
		}}
}

func tokenOf(t *testing.T, s runner.Spec) string {
	t.Helper()
	i := slices.Index(s.Args, "--mcp-config")
	var cfg struct {
		MCPServers map[string]struct {
			URL string `json:"url"`
		} `json:"mcpServers"`
	}
	json.Unmarshal([]byte(s.Args[i+1]), &cfg)
	url := cfg.MCPServers["team"].URL
	return url[strings.LastIndex(url, "/")+1:]
}

func (e *env) caller(t *testing.T) (mcp.Backend, mcp.Caller) {
	t.Helper()
	b := e.m.Wrap(inner{})
	c, ok := b.Resolve(tokenOf(t, e.f.specs[len(e.f.specs)-1]))
	if !ok || c.MapRunID == "" || c.ProjectID != e.p.ID {
		t.Fatalf("unresolved token: %+v", c)
	}
	return b, c
}

func raw(v map[string]any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestStartValidates(t *testing.T) {
	e := newEnv(t)
	in := e.input(ModeFull)
	in.Model = "gpt"
	if _, err := e.m.Start(in); err == nil {
		t.Fatal("unknown model accepted")
	}
	for _, mode := range []string{ModeOne, ModeFix} {
		if _, err := e.m.Start(e.input(mode)); err == nil {
			t.Fatalf("%s without key accepted", mode)
		}
	}
	ask := e.input(ModeAsk)
	if _, err := e.m.Start(ask); err == nil {
		t.Fatal("empty ask accepted")
	}
	ask.Ask = strings.Repeat("x", 1001)
	if _, err := e.m.Start(ask); err == nil {
		t.Fatal("long ask accepted")
	}
	if _, err := e.m.Start(Input{ProjectID: e.p.ID, Mode: "draw"}); err == nil {
		t.Fatal("unknown mode accepted")
	}
	in = e.input(ModeFull)
	in.Model = ""
	st, err := e.m.Start(in)
	if err != nil || !st.Running || st.Mode != ModeFull {
		t.Fatalf("start: %+v %v", st, err)
	}
	if !slices.Contains(e.f.specs[0].Args, "sonnet") {
		t.Fatalf("default model: %v", e.f.specs[0].Args)
	}
	if _, err := e.m.Start(e.input(ModeFull)); err != ErrBusy {
		t.Fatalf("second start: %v", err)
	}
	e.f.finish(0, runner.Outcome{Status: "stopped"})
	e.st.RecordMapRun(e.p.ID, "opus", 0, false, "")
	in.Model = ""
	if _, err := e.m.Start(in); err != nil || !slices.Contains(e.f.specs[1].Args, "opus") {
		t.Fatalf("last model: %v %v", err, e.f.specs[1].Args)
	}
}

func TestArgsReadOnly(t *testing.T) {
	e := newEnv(t)
	if _, err := e.m.Start(e.input(ModeFull)); err != nil {
		t.Fatal(err)
	}
	s := e.f.specs[0]
	args := strings.Join(s.Args, " ")
	for _, want := range []string{"--permission-mode dontAsk", "--strict-mcp-config", "--setting-sources user", "--add-dir /srv/billing"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	if s.Dir != e.folder.Path {
		t.Errorf("cwd = %s", s.Dir)
	}
	i := slices.Index(s.Args, "--settings")
	var set struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	json.Unmarshal([]byte(s.Args[i+1]), &set)
	if !slices.Equal(set.Permissions.Allow, []string{"Read", "Glob", "Grep", "LS", "mcp__team__save_diagram", "mcp__team__delete_diagram"}) {
		t.Errorf("allow = %v", set.Permissions.Allow)
	}
	for _, d := range []string{"Write", "Edit", "Bash", "WebFetch"} {
		if !slices.Contains(set.Permissions.Deny, d) {
			t.Errorf("deny lacks %s", d)
		}
	}
}

func TestSaveDiagramValidation(t *testing.T) {
	e := newEnv(t)
	e.m.Start(e.input(ModeFull))
	b, c := e.caller(t)
	ok := map[string]any{"key": "overview", "title": "Overview", "mermaid": "%% the main parts\nflowchart TD\n  a --> b"}
	bad := []struct {
		field string
		patch map[string]any
	}{
		{"key", map[string]any{"key": "Over view"}},
		{"title", map[string]any{"title": " "}},
		{"mermaid", map[string]any{"mermaid": strings.Repeat("x", 20001)}},
		{"mermaid", map[string]any{"mermaid": "pie\n  \"a\": 1"}},
	}
	for _, tc := range bad {
		in := map[string]any{}
		for k, v := range ok {
			in[k] = v
		}
		for k, v := range tc.patch {
			in[k] = v
		}
		if _, err := b.SaveDiagram(c, raw(in)); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%v: %v", tc.patch, err)
		}
	}
	many := make([]map[string]any, 41)
	for i := range many {
		many[i] = map[string]any{"id": "n", "folder": e.folder.ID, "path": "a.go"}
	}
	in := map[string]any{"key": "overview", "title": "Overview", "mermaid": "flowchart TD", "nodes": many}
	if _, err := b.SaveDiagram(c, raw(in)); err == nil || !strings.Contains(err.Error(), "nodes") {
		t.Errorf("41 nodes: %v", err)
	}
	in["nodes"] = []map[string]any{
		{"id": "api", "folder": e.folder.ID, "path": "cmd/api.go", "line": 3},
		{"id": "bill", "folder": 900, "path": "billing.go"},
		{"id": "x", "folder": 5, "path": "a.go"},
		{"id": "y", "folder": e.folder.ID, "path": "../etc/passwd"},
		{"id": "z", "folder": e.folder.ID, "path": "/etc/passwd"},
	}
	text, err := b.SaveDiagram(c, raw(in))
	if err != nil || !strings.Contains(text, "x, y, z") {
		t.Fatalf("save: %q %v", text, err)
	}
	list, _ := e.st.ListDiagrams(e.p.ID)
	if len(list) != 1 || len(list[0].Nodes) != 2 || list[0].Nodes[1].Folder != 900 {
		t.Fatalf("saved: %+v", list)
	}
}

func TestDeleteOnlyOnFull(t *testing.T) {
	e := newEnv(t)
	e.st.SaveDiagram(store.Diagram{ProjectID: e.p.ID, Key: "old", Title: "Old", Mermaid: "flowchart TD"})
	in := e.input(ModeAsk)
	in.Ask = "draw the checkout"
	e.m.Start(in)
	b, c := e.caller(t)
	if _, err := b.DeleteDiagram(c, "old"); err == nil {
		t.Fatal("delete outside a full map accepted")
	}
	e.f.finish(0, runner.Outcome{Status: "done"})
	e.m.Start(e.input(ModeFull))
	b, c = e.caller(t)
	if _, err := b.DeleteDiagram(c, "old"); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.st.ListDiagrams(e.p.ID); len(list) != 0 {
		t.Fatalf("left: %+v", list)
	}
}

func TestFinishRecordsRun(t *testing.T) {
	e := newEnv(t)
	save := func() {
		b, c := e.caller(t)
		if _, err := b.SaveDiagram(c, raw(map[string]any{"key": "overview", "title": "O", "mermaid": "flowchart TD"})); err != nil {
			t.Fatal(err)
		}
	}
	e.m.Start(e.input(ModeFull))
	save()
	e.f.finish(0, runner.Outcome{Status: "done", CostUSD: 0.3})
	m, _ := e.st.GetProjectMap(e.p.ID)
	if m.DrawnAt == nil || m.CostUSD != 0.3 || m.LastError != "" || e.m.Status(e.p.ID).Running {
		t.Fatalf("full: %+v", m)
	}
	drawn := *m.DrawnAt

	in := e.input(ModeAsk)
	in.Ask = "checkout"
	e.m.Start(in)
	save()
	e.f.finish(1, runner.Outcome{Status: "done", CostUSD: 0.1})
	if m, _ = e.st.GetProjectMap(e.p.ID); !m.DrawnAt.Equal(drawn) {
		t.Fatalf("ask moved drawn_at: %+v", m)
	}

	e.m.Start(e.input(ModeFull))
	e.f.finish(2, runner.Outcome{Status: "failed", Error: "x"})
	if m, _ = e.st.GetProjectMap(e.p.ID); m.LastError != "x" {
		t.Fatalf("failed: %+v", m)
	}

	e.m.Start(e.input(ModeFull))
	save()
	e.timers[len(e.timers)-1]() // the timeout fires
	if len(e.f.stopped) != 1 {
		t.Fatalf("not stopped: %v", e.f.stopped)
	}
	e.f.finish(3, runner.Outcome{Status: "stopped"})
	m, _ = e.st.GetProjectMap(e.p.ID)
	if !strings.Contains(m.LastError, "too long") || !m.DrawnAt.Equal(drawn) {
		t.Fatalf("timeout: %+v", m)
	}
	if list, _ := e.st.ListDiagrams(e.p.ID); len(list) != 1 {
		t.Fatalf("saved diagrams lost: %+v", list)
	}

	e.st.DeleteDiagram(e.p.ID, "overview") // an empty map that stays empty is a failure
	e.m.Start(e.input(ModeFull))
	e.f.finish(4, runner.Outcome{Status: "done"})
	if m, _ = e.st.GetProjectMap(e.p.ID); !strings.Contains(m.LastError, "did not draw") {
		t.Fatalf("nothing drawn: %+v", m)
	}
}

func TestPublishOnSave(t *testing.T) {
	e := newEnv(t)
	e.m.Start(e.input(ModeFull))
	b, c := e.caller(t)
	b.SaveDiagram(c, raw(map[string]any{"key": "overview", "title": "O", "mermaid": "flowchart TD"}))
	e.f.finish(0, runner.Outcome{Status: "done"})
	if len(e.published) != 3 || e.published[0] != e.p.ID { // start, save, finish
		t.Fatalf("published: %v", e.published)
	}
}

func TestTurnContents(t *testing.T) {
	e := newEnv(t)
	cur := []store.Diagram{{Key: "overview", Title: "Overview", Mermaid: "flowchart TD\n  a-->b", Notes: "main"}}
	in := e.input(ModeFull)
	in.Traffic = []Traffic{{From: "Shop", To: "Billing", Questions: 2, Work: 1, Recent: []string{"How are invoices numbered?"}}}
	got := turnPrompt(in, cur)
	for _, want := range []string{"[folder " + itoa(e.folder.ID) + "] Shop / ", "[folder 900] Billing / api: /srv/billing",
		"overview", "a-->b", "Shop -> Billing: 2 questions, 1 work request", "How are invoices numbered?"} {
		if !strings.Contains(got, want) {
			t.Errorf("full turn lacks %q:\n%s", want, got)
		}
	}
	ask := e.input(ModeAsk)
	ask.Ask = "How does checkout work?"
	if got := turnPrompt(ask, cur); !strings.Contains(got, "How does checkout work?") {
		t.Errorf("ask turn: %s", got)
	}
	fix := e.input(ModeFix)
	fix.Key, fix.ParseError = "overview", "Parse error on line 2"
	if got := turnPrompt(fix, cur); !strings.Contains(got, "Parse error on line 2") || !strings.Contains(got, "overview") {
		t.Errorf("fix turn: %s", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// a full Refresh on an accurate map saves nothing: it is a success, not "did not draw"
func TestFullRefreshWithNothingToChange(t *testing.T) {
	e := newEnv(t)
	e.st.SaveDiagram(store.Diagram{ProjectID: e.p.ID, Key: "overview", Title: "O", Mermaid: "flowchart TD"})
	e.m.Start(e.input(ModeFull))
	e.f.finish(0, runner.Outcome{Status: "done"})
	m, _ := e.st.GetProjectMap(e.p.ID)
	if m.LastError != "" || m.DrawnAt == nil {
		t.Fatalf("unchanged map: %+v", m)
	}
}

// "Refresh this" / "Fix with AI" only write the diagram they were started for
func TestOneModeSavesOnlyItsKey(t *testing.T) {
	e := newEnv(t)
	e.st.SaveDiagram(store.Diagram{ProjectID: e.p.ID, Key: "overview", Title: "O", Mermaid: "flowchart TD"})
	in := e.input(ModeOne)
	in.Key = "overview"
	e.m.Start(in)
	b, c := e.caller(t)
	if _, err := b.SaveDiagram(c, raw(map[string]any{"key": "other", "title": "X", "mermaid": "flowchart TD"})); err == nil || !strings.Contains(err.Error(), "overview") {
		t.Fatalf("other key accepted: %v", err)
	}
	if _, err := b.SaveDiagram(c, raw(map[string]any{"key": "overview", "title": "O2", "mermaid": "flowchart TD"})); err != nil {
		t.Fatal(err)
	}
}
