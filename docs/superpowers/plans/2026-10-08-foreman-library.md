# Library (tools, skills, MCP): implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** a common place for scripts, skills and MCP servers made by agents (or by the user): the agents
propose, the user publishes, and the projects install them and give them to the agents at every run.

**Architecture:** the store gets the Library tables (migration 021). The new package `internal/library` copies
the files (proposal -> version), validates them and builds, per project, a Claude Code plugin
(`~/.foreman/library/build/<project-id>/`) with `skills/` and `bin/`. `team.startRun` adds `--plugin-dir` with that
folder, puts the installed MCP servers in our `--mcp-config` JSON (with the project's secrets in `env` /
`headers`), allows them in `--settings` and lists the tools in the turn message. The agents propose through the MCP tool
`propose_library_item`; the proposals appear in "Needs you" and on the Library page. The UI adds `#/library/...`.

**Tech Stack:** Go 1.22+, SQLite, vanilla JS. Claude Code 2.1.x (`--plugin-dir`).

**Spec:** `docs/superpowers/specs/2026-10-08-foreman-library-design.md`

## Spike results (2026-10-08, claude 2.1.x, with exactly our flags)

- `--plugin-dir <dir>` with `--setting-sources user`: the skills from `skills/` load (they appear as `foreman-library:<name>`)
  and the agent can use them without a `Skill` rule in allow. **Works.**
- `.mcp.json` from the plugin with `--strict-mcp-config`: the server does NOT load (`mcp_servers: []`). **Does not work.**
- Local server put in our `--mcp-config` JSON + `"allow": ["mcp__<server>__<tool>"]`: connected, the tool answered.
  **This is how we do MCP.** The permission rule used: `mcp__<server>` (all the server's tools).
- Note (outside the plan): with `--setting-sources user`, the agents' runs also load the user's personal plugins / skills
  (from `~/.claude`). Existing today too; to be discussed separately.

## Global Constraints

- Everything the user or the agent sees is in English; code comments in Romanian (without diacritics).
- `go vet ./...`, `go build -race ./cmd/foreman`, cross-compile darwin/arm64 and windows pass. No new dependencies.
- Item name: `^[a-z][a-z0-9-]{1,39}$`, unique per kind. Description 1..300. Proposal: max 20 files, max 1 MB total,
  only from the agent's folder (relative path, no `..`, no symlinks). Max 3 open proposals per project.
- Secrets (name `^[A-Z][A-Z0-9_]{1,63}$`) live only in `library_secrets`; they do not go into the prompt, the UI log, the
  API answers (GET returns only the name and `set: true/false`) nor the copied proposal.
- The files of a version are read-only after publishing (`~/.foreman/library/items/<id>/<version>/`).
- On Windows, the wrappers with secrets for scripts are not generated (the script runs without them; the UI says so).
- `TestOpenAppliesMigrationsOnce` goes to 21 (or to the next number, if the Left for you plan took 020).
- Commands are run from `agentdash/`. Do not touch the app on 7777 nor `~/.foreman`.

## Review Focus

1. A proposal with a path that leaves the agent's folder (`../../.ssh/id_rsa`, symlink to outside): refused (test in Task 2).
2. A project installs an item, then the item is unpublished: the project keeps it at the installed version (test in Task 1/3).
3. Missing secret for an installed MCP: the run starts without that server and the agent learns why (a line in the turn), it does not fail (test in Task 3).
4. Two runs in parallel in the same project: the plugin build does not collide (write in a temporary folder + rename; test in Task 2).
5. An item deleted from disk (someone cleaned `~/.foreman/library`): the build skips it and logs, the run goes on (test in Task 2).

---

### Task 1: store: the Library tables

**Files:**
- Create: `internal/store/migrations/021_library.sql`
- Create: `internal/store/library.go`
- Create: `internal/store/library_test.go`
- Modify: `internal/store/store_test.go` (the number of migrations)

**Interfaces:**
- Produces:

```go
const (KindTool = "tool"; KindSkill = "skill"; KindMCP = "mcp")
const (ItemProposed = "proposed"; ItemPublished = "published"; ItemDeclined = "declined"; ItemUnpublished = "unpublished")
type LibraryItem struct {
	ID int64 `json:"id"`; Kind string `json:"kind"`; Name string `json:"name"`; Description string `json:"description"`
	Status string `json:"status"`; SourceProjectID int64 `json:"sourceProjectId"`; SourceTaskID int64 `json:"sourceTaskId"`
	MadeByAgentID int64 `json:"madeByAgentId"`; MadeBy string `json:"madeBy"` // the name at the time of the proposal, "You" for the user
	Needs []string `json:"needs"`; Secrets []string `json:"secrets"`
	Transport string `json:"transport"` // mcp: "local" | "remote"
	URL string `json:"url"`; Command string `json:"command"`; Args []string `json:"args"`
	Entry string `json:"entry"` // tool: the file that is run (e.g. "pdf-offer.sh")
	ToolNames []string `json:"toolNames"` // mcp: the exposed tools (from the probe)
	CreatedAt time.Time `json:"createdAt"`; PublishedAt *time.Time `json:"publishedAt"`
}
type LibraryVersion struct { ID, ItemID int64; Version string; Dir string; Files int; Lines int; Note string; CreatedAt time.Time } // with camelCase json tags
type LibraryInstall struct { ProjectID, ItemID, VersionID int64; Enabled bool }
func (s *Store) AddLibraryItem(it *LibraryItem) error
func (s *Store) GetLibraryItem(id int64) (LibraryItem, error)
func (s *Store) FindLibraryItem(kind, name string) (LibraryItem, error) // ErrNotFound
func (s *Store) ListLibraryItems(kind string) ([]LibraryItem, error)   // kind "" = all; without declined
func (s *Store) SetLibraryStatus(id int64, status string) error
func (s *Store) AddLibraryVersion(v *LibraryVersion) error
func (s *Store) ListLibraryVersions(itemID int64) ([]LibraryVersion, error) // newest first
func (s *Store) Install(projectID, itemID, versionID int64) error          // upsert, enabled
func (s *Store) Uninstall(projectID, itemID int64) error
func (s *Store) ListInstalls(projectID int64) ([]LibraryInstall, error)
func (s *Store) SetSecret(projectID, itemID int64, name, value string) error
func (s *Store) Secrets(projectID, itemID int64) (map[string]string, error)
func (s *Store) CountOpenProposals(projectID int64) (int, error)
func (s *Store) AddLibraryUse(itemID, taskID, agentID int64) error
func (s *Store) RecentLibraryUses(itemID int64, n int) ([]LibraryUse, error) // LibraryUse{TaskID, Number, Title, Agent, At}
```

- [ ] **Step 1: the test**

`internal/store/library_test.go`:

```go
package store

import "testing"

func TestLibraryLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	other, _ := newProject(t, s)
	it := LibraryItem{Kind: KindTool, Name: "pdf-offer", Description: "Builds a PDF offer", Status: ItemProposed,
		SourceProjectID: p.ID, MadeByAgentID: lead.ID, MadeBy: "Lead", Needs: []string{"write"}, Secrets: []string{"BRAND_KEY"}, Entry: "pdf-offer.sh"}
	if err := s.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	dup := it
	dup.ID = 0
	if err := s.AddLibraryItem(&dup); err == nil {
		t.Fatal("acelasi nume si kind de doua ori")
	}
	if n, _ := s.CountOpenProposals(p.ID); n != 1 {
		t.Fatalf("propuneri deschise = %d", n)
	}
	v := LibraryVersion{ItemID: it.ID, Version: "1.0", Dir: "/x/1.0", Files: 2, Lines: 40}
	if err := s.AddLibraryVersion(&v); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLibraryStatus(it.ID, ItemPublished); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetLibraryItem(it.ID)
	if got.Status != ItemPublished || got.PublishedAt == nil || got.Secrets[0] != "BRAND_KEY" {
		t.Fatalf("%+v", got)
	}
	if err := s.Install(other.ID, it.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	s.SetSecret(other.ID, it.ID, "BRAND_KEY", "s3cret")
	if sec, _ := s.Secrets(other.ID, it.ID); sec["BRAND_KEY"] != "s3cret" {
		t.Fatalf("%v", sec)
	}
	// unpublish: the install stays
	s.SetLibraryStatus(it.ID, ItemUnpublished)
	if ins, _ := s.ListInstalls(other.ID); len(ins) != 1 || ins[0].VersionID != v.ID {
		t.Fatalf("%+v", ins)
	}
	if list, _ := s.ListLibraryItems(KindTool); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	s.Uninstall(other.ID, it.ID)
	if ins, _ := s.ListInstalls(other.ID); len(ins) != 0 {
		t.Fatal("dezinstalarea nu a mers")
	}
}
```

- [ ] **Step 2: run, it must fail** — `go test ./internal/store/ -run TestLibraryLifecycle` -> FAIL.

- [ ] **Step 3: the implementation**

`021_library.sql`:

```sql
-- Library: tools (scripts), skills and MCP servers reused between projects
CREATE TABLE library_items (
  id                INTEGER PRIMARY KEY,
  kind              TEXT NOT NULL CHECK (kind IN ('tool', 'skill', 'mcp')),
  name              TEXT NOT NULL,
  description       TEXT NOT NULL,
  status            TEXT NOT NULL CHECK (status IN ('proposed', 'published', 'declined', 'unpublished')),
  source_project_id INTEGER REFERENCES projects(id) ON DELETE SET NULL,
  source_task_id    INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  made_by_agent_id  INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  made_by           TEXT NOT NULL DEFAULT '',
  needs             TEXT NOT NULL DEFAULT '[]',
  secrets           TEXT NOT NULL DEFAULT '[]',
  transport         TEXT NOT NULL DEFAULT '',
  url               TEXT NOT NULL DEFAULT '',
  command           TEXT NOT NULL DEFAULT '',
  args              TEXT NOT NULL DEFAULT '[]',
  entry             TEXT NOT NULL DEFAULT '',
  tool_names        TEXT NOT NULL DEFAULT '[]',
  created_at        TEXT NOT NULL,
  published_at      TEXT,
  UNIQUE (kind, name)
);
CREATE TABLE library_versions (
  id         INTEGER PRIMARY KEY,
  item_id    INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
  version    TEXT NOT NULL,
  dir        TEXT NOT NULL,
  files      INTEGER NOT NULL DEFAULT 0,
  lines      INTEGER NOT NULL DEFAULT 0,
  note       TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  UNIQUE (item_id, version)
);
CREATE TABLE library_installs (
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
  version_id INTEGER NOT NULL REFERENCES library_versions(id) ON DELETE CASCADE,
  enabled    INTEGER NOT NULL DEFAULT 1,
  PRIMARY KEY (project_id, item_id)
);
CREATE TABLE library_secrets (
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  item_id    INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  value      TEXT NOT NULL,
  PRIMARY KEY (project_id, item_id, name)
);
CREATE TABLE library_uses (
  id       INTEGER PRIMARY KEY,
  item_id  INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
  task_id  INTEGER REFERENCES tasks(id) ON DELETE SET NULL,
  agent_id INTEGER REFERENCES agents(id) ON DELETE SET NULL,
  at       TEXT NOT NULL
);
CREATE INDEX library_uses_item ON library_uses(item_id, at);
```

`library.go`: the CRUDs from Interfaces, in the style of `project_links.go` (`scanLibraryItem(sc scanner)`, the JSON lists
with `json.Marshal`/`json.Unmarshal`, `nullID` for optional keys, `mustAffect` on UPDATE/DELETE,
`SetLibraryStatus` sets `published_at = now()` at the first `published`). `ListLibraryItems` excludes `declined`, ordered
by `status = 'proposed' DESC, name`. `CountOpenProposals`: `status = 'proposed' AND source_project_id = ?`.
`RecentLibraryUses` does a JOIN with `tasks` (number, title) and `agents` (name), the last `n` by `at DESC`.

- [ ] **Step 4:** `go test ./internal/store/` -> PASS (with the migration count updated).
- [ ] **Step 5: commit** `store: Library tables (migration 021)`.

### Task 2: the `internal/library` package: proposals, versions and the plugin build

**Files:**
- Create: `internal/library/library.go` (Lib, CopyProposal, Publish, Build)
- Create: `internal/library/probe.go` (ProbeMCP for local servers)
- Create: `internal/library/library_test.go`, `internal/library/probe_test.go`

**Interfaces:**
- Consumes: the store from Task 1.
- Produces:

```go
type Lib struct { Root string; St *store.Store } // Root = ~/.foreman/library
func New(root string, st *store.Store) *Lib
// CopyProposal copies the files from the agent's folder into Root/proposals/<item-id>/ (validation: Global Constraints)
func (l *Lib) CopyProposal(itemID int64, srcDir string, files []string) (dir string, nfiles, lines int, err error)
// Publish turns the proposal (or the current version + the new files) into a read-only version and installs it in the source project
func (l *Lib) Publish(itemID int64, note string) (store.LibraryVersion, error)
// Build: the project's plugin; returns what must go on the command line and in the turn
type Build struct {
	PluginDir  string            // "" if the project has no skills / tools installed
	MCPServers map[string]any    // goes into mcpServers from --mcp-config
	Allow      []string          // "mcp__<server>" for the active servers
	TurnLines  []string          // "Library tools (run them with Bash): /.../bin/pdf-offer", "stock-db: missing secret DATABASE_URL" ...
	ToolPaths  map[string]int64  // the command path -> item (for "Recent use")
}
func (l *Lib) Build(projectID int64) (Build, error)
func ProbeMCP(command string, args []string, env map[string]string, timeout time.Duration) ([]string, error) // tools/list
```

- [ ] **Step 1: the tests**

`library_test.go` (essential fragments; write them in full):

```go
func TestCopyProposalRejectsEscapes(t *testing.T) {
	st, lib, src := newEnv(t) // temporary store, Lib on a temporary Root, source folder with files
	os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	os.Symlink("/etc/hosts", filepath.Join(src, "link"))
	it := addItem(t, st, store.KindTool, "hi")
	for _, bad := range [][]string{{"../outside"}, {"/etc/hosts"}, {"link"}, {}} {
		if _, _, _, err := lib.CopyProposal(it.ID, src, bad); err == nil {
			t.Fatalf("acceptat: %v", bad)
		}
	}
	dir, n, lines, err := lib.CopyProposal(it.ID, src, []string{"run.sh"})
	if err != nil || n != 1 || lines != 2 {
		t.Fatalf("%s %d %d %v", dir, n, lines, err)
	}
}

func TestBuildSkillsToolsAndMCP(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	// published and installed skill
	os.MkdirAll(filepath.Join(src, "ro"), 0o755)
	os.WriteFile(filepath.Join(src, "ro", "SKILL.md"), []byte("---\nname: ro-copy\ndescription: Romanian copy\n---\nUse ș.\n"), 0o644)
	skill := addItem(t, st, store.KindSkill, "ro-copy")
	lib.CopyProposal(skill.ID, filepath.Join(src, "ro"), []string{"SKILL.md"})
	v, _ := lib.Publish(skill.ID, "")
	st.Install(p.ID, skill.ID, v.ID)
	// local mcp with a missing secret
	m := store.LibraryItem{Kind: store.KindMCP, Name: "stock-db", Description: "x", Status: store.ItemPublished,
		Transport: "local", Command: "python3", Args: []string{"server.py"}, Secrets: []string{"DATABASE_URL"}}
	st.AddLibraryItem(&m)
	mv := store.LibraryVersion{ItemID: m.ID, Version: "1.0", Dir: t.TempDir()}
	st.AddLibraryVersion(&mv)
	st.Install(p.ID, m.ID, mv.ID)

	b, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.PluginDir, "skills", "ro-copy", "SKILL.md")); err != nil {
		t.Fatal("skill-ul lipseste din plugin")
	}
	if _, err := os.Stat(filepath.Join(b.PluginDir, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatal("plugin.json lipseste")
	}
	if len(b.MCPServers) != 0 || !strings.Contains(strings.Join(b.TurnLines, "\n"), "missing secret DATABASE_URL") {
		t.Fatalf("server fara secret pornit: %+v %v", b.MCPServers, b.TurnLines)
	}
	st.SetSecret(p.ID, m.ID, "DATABASE_URL", "postgres://x")
	b, _ = lib.Build(p.ID)
	srv := b.MCPServers["stock-db"].(map[string]any)
	if srv["env"].(map[string]string)["DATABASE_URL"] != "postgres://x" || b.Allow[0] != "mcp__stock-db" {
		t.Fatalf("%+v %v", srv, b.Allow)
	}
	// item deleted from disk: skipped, no error
	os.RemoveAll(v.Dir)
	if _, err := lib.Build(p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestBuildConcurrent(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); if _, err := lib.Build(p.ID); err != nil { t.Error(err) } }()
	}
	wg.Wait()
}
```

`probe_test.go`: uses the "helper process" pattern from the standard library (the test restarts itself as an MCP server):

```go
func TestHelperMCP(t *testing.T) {
	if os.Getenv("FOREMAN_HELPER_MCP") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct{ ID any `json:"id"`; Method string `json:"method"` }
		json.Unmarshal(sc.Bytes(), &m)
		if m.ID == nil {
			continue
		}
		var r any = map[string]any{}
		switch m.Method {
		case "initialize":
			r = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "t", "version": "1"}}
		case "tools/list":
			r = map[string]any{"tools": []any{map[string]any{"name": "list_vehicles"}, map[string]any{"name": "get_vehicle"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": r})
		fmt.Println(string(out))
	}
	os.Exit(0)
}

func TestProbeMCP(t *testing.T) {
	names, err := ProbeMCP(os.Args[0], []string{"-test.run=TestHelperMCP"}, map[string]string{"FOREMAN_HELPER_MCP": "1"}, 5*time.Second)
	if err != nil || strings.Join(names, ",") != "list_vehicles,get_vehicle" {
		t.Fatalf("%v %v", names, err)
	}
	if _, err := ProbeMCP("sleep", []string{"30"}, nil, 300*time.Millisecond); err == nil {
		t.Fatal("un server care nu raspunde trebuia sa expire")
	}
}
```

- [ ] **Step 2:** `go test ./internal/library/` -> FAIL.

- [ ] **Step 3: the implementation**

`library.go`, key points (write the complete code following them):

```go
// CopyProposal: each path is relative to srcDir, cleaned with filepath.Clean; we refuse "..", absolute paths,
// symlinks (os.Lstat), folders, over 20 files or 1 MB in total. The destination is deleted and recreated.
// lines = the number of lines in all the files (bytes.Count(data, "\n"), +1 if the last one does not end with \n).

// Publish: the next version ("1.0", then "1.1"...): copies Root/proposals/<id>/ into Root/items/<id>/<version>/,
// makes the files read-only (0o444, scripts 0o555), AddLibraryVersion, SetLibraryStatus(published) and Install
// in the source project (if it exists). The copied proposal is deleted after publishing.

// Build: a mutex per project (map[int64]*sync.Mutex under a global mutex) + write into Root/build/<p>.tmp-<rand>
// followed by os.RemoveAll(final) and os.Rename(tmp, final). For each active install:
//   skill -> copies the version's dir into skills/<name>/
//   tool  -> copies into bin/<name>/; if it has secrets and runtime.GOOS != "windows", writes bin/<name>/run (0o700):
//            "#!/bin/sh\nexport K='v'...\nexec \"$(dirname \"$0\")/<entry>\" \"$@\"\n" (values with ' escaped as '\''),
//            otherwise the command is the entry directly; ToolPaths[path] = item; TurnLines: "- <name>: <description> — run: <path>"
//   mcp   -> if a secret is missing: TurnLines "Library server <name> is off: missing secret <S>. Ask the user to add it in the project's Library settings.";
//            local: {"command": cmd, "args": args (with ${DIR} replaced by the version's dir), "env": secrets}
//            remote: {"type": "http", "url": url, "headers": {"Authorization": "Bearer " + the AUTH_TOKEN secret if it exists}}
//            Allow += "mcp__<name>"
// A missing version dir: log.Printf and skip. Without skills and tools: PluginDir = "".
// plugin.json: {"name": "foreman-library", "version": "1", "description": "Foreman library for project <id>"}
```

`probe.go`: starts the process (`exec.Command`, `cmd.Env = append(os.Environ(), env...)`), writes to stdin
`initialize`, `notifications/initialized`, `tools/list` (JSON per line), reads lines until the answer with `id` 2,
with `time.AfterFunc(timeout, kill)`; returns the tool names in order.

- [ ] **Step 4:** `go test ./internal/library/ -race` -> PASS.
- [ ] **Step 5: commit** `library: proposals, versions, per-project plugin build and MCP probes`.

### Task 3: integration in runs

**Files:**
- Modify: `internal/prompt/settings.go` (`MCPConfig(url string, extra map[string]any)`, `Settings(tools, folder, extraAllow)`)
- Modify: `internal/team/run.go` (Build -> `--plugin-dir`, MCP, allow, lines in the turn)
- Modify: `internal/team/team.go` (`SetLibrary(*library.Lib)`)
- Modify: `internal/setup/manager.go`, `internal/draft/draft.go` (the new `MCPConfig` calls, with `nil`)
- Modify: `cmd/foreman/main.go` (`lib := library.New(filepath.Join(paths.Root, "library"), st)`; `tm.SetLibrary(lib)`)
- Test: `internal/team/library_test.go`, `internal/prompt/settings_test.go`

**Interfaces:**
- Consumes: `library.Lib.Build` (Task 2).
- Produces: a run of an agent from a project with installed items has `--plugin-dir <dir>`, the servers in
  `--mcp-config`, `mcp__<server>` in allow and the "Library" section in the turn.

- [ ] **Step 1: the tests**

`settings_test.go`:

```go
func TestMCPConfigExtra(t *testing.T) {
	got := MCPConfig("http://x/mcp/t", map[string]any{"stock-db": map[string]any{"command": "python3"}})
	if !strings.Contains(got, `"team"`) || !strings.Contains(got, `"stock-db"`) {
		t.Fatal(got)
	}
	if !strings.Contains(Settings([]string{"write"}, "/w", []string{"mcp__stock-db"}), `"mcp__stock-db"`) {
		t.Fatal("allow-ul extra lipseste")
	}
}
```

`internal/team/library_test.go`: the `setup(t)` fixture, a published skill installed in `f.p` (through `library.New`
on a temporary Root + `CopyProposal`/`Publish`), `f.tm.SetLibrary(lib)`, starts a run for Rook (as the existing tests do,
e.g. a queued task + `f.tm.Kick`/the call used in `reconcile_test.go`), then:

```go
	spec := f.fs.last(t, f.rook)
	if !hasFlag(spec.Args, "--plugin-dir") {
		t.Fatal("fara --plugin-dir")
	}
	if !strings.Contains(spec.Args[1], "Library") { // -p <tura>
		t.Fatalf("tura nu mentioneaza Library: %s", spec.Args[1])
	}
```

- [ ] **Step 2:** the tests fail.
- [ ] **Step 3: the implementation**

`MCPConfig`:

```go
// MCPConfig: the team server plus the Library servers installed in the project (extra may be nil)
func MCPConfig(url string, extra map[string]any) string {
	servers := map[string]any{"team": map[string]any{"type": "http", "url": url}}
	for name, cfg := range extra {
		if name != "team" {
			servers[name] = cfg
		}
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": servers})
	return string(b)
}
```

`Settings` receives `extraAllow []string` added to `allow`. All existing calls receive `nil`.

`team/run.go`, in `startRun` after the block with the project files:

```go
	// Library: the project's plugin (skills, scripts) and the installed MCP servers
	var libBuild library.Build
	if t.lib != nil {
		if b, err := t.lib.Build(p.ID); err != nil {
			log.Printf("library build for project %d: %v", p.ID, err) // the run goes on without it
		} else {
			libBuild = b
		}
	}
	if libBuild.PluginDir != "" {
		extraArgs = append(extraArgs, "--plugin-dir", libBuild.PluginDir)
	}
	if len(libBuild.TurnLines) > 0 {
		turn += "\n\nLibrary (shared tools, skills and servers installed in this project):\n" + strings.Join(libBuild.TurnLines, "\n")
	}
```

and `args` receives `libBuild` (or just `MCPServers`/`Allow`) and uses `prompt.Settings(a.Tools, home, b.Allow)` and
`prompt.MCPConfig(url, b.MCPServers)`. Note: `args` is called from several places; search for `t.args(` and pass
`library.Build{}` where it is not an ordinary agent run.

- [ ] **Step 4:** `go test ./internal/... && go vet ./...` -> PASS.
- [ ] **Step 5: commit** `team: runs receive Library (plugin-dir, MCP, lines in the turn)`.

### Task 4: `propose_library_item` (agents propose)

**Files:**
- Modify: `internal/mcp/tools.go`, `internal/mcp/server.go`, `internal/mcp/server_test.go`
- Create: `internal/team/library.go`, `internal/team/library_propose_test.go`

**Interfaces:**
- Produces: `Backend.ProposeLibraryItem(c Caller, in LibraryInput) (string, error)` cu

```go
type LibraryInput struct {
	Kind, Name, Description, Entry, Command, URL string
	Files, Args, Needs, Secrets []string
}
```

the tool (only for agents with the `write` tool; `Caller.CanWrite bool`, filled in `team.Resolve` from `a.Tools`):

```go
var proposeLibraryTool = Tool{
	Name: "propose_library_item",
	Description: "Proposes something you built here for the shared Library, so other projects can use it: a script (tool), " +
		"instructions (skill, a folder with SKILL.md) or an MCP server. The user reviews and publishes it; keep using it in this project meanwhile.",
	InputSchema: schema([]string{"kind", "name", "description", "files"}, map[string]any{
		"kind":        map[string]any{"type": "string", "enum": []string{"tool", "skill", "mcp"}},
		"name":        str("lowercase-with-dashes, e.g. pdf-offer"),
		"description": str("One sentence: what it does"),
		"files":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Paths relative to your folder (max 20 files, 1 MB)"},
		"entry":       str("tool: the file to run, e.g. pdf-offer.sh"),
		"command":     str("mcp (local): the command that starts the server, e.g. python3"),
		"args":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "mcp (local): its arguments; ${DIR} is the server's folder"},
		"url":         str("mcp (remote): the server URL"),
		"needs":       map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"network", "write", "browser", "shell"}}},
		"secrets":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Names of secrets each project provides, e.g. META_TOKEN"},
	}),
}
```

The rules in `team.ProposeLibraryItem` (under `t.work`): validations from Global Constraints; max 3 open proposals per
project; `skill` requires `SKILL.md` in `files`; `tool` requires `entry` from `files`; local `mcp`: `CopyProposal` then
`library.ProbeMCP(command, args with ${DIR}=the proposal's folder, empty secrets, 10 s)` — a server that does not answer is
refused with the probe's error; `ToolNames` = the result. Creates the `proposed` item, `MadeBy` = the agent's name,
`SourceTaskID` = `c.TaskID`. Message in the agent's chat (delivered note) and SSE event `library`.
Answer: `Proposed <name> to the library. The user decides in Needs you; keep using it in this project meanwhile.`

- [ ] **Step 1: tests** (mcp: the tool appears only with `CanWrite`; team: a skill proposal passes, a 4th is refused,
  `files: ["../x"]` is refused, `tool` without `entry` is refused, a local `mcp` pointing to the helper from Task 2 passes and saves `ToolNames`).
- [ ] **Step 2-4:** implementation, `go test ./internal/... -race`, `go vet ./...`.
- [ ] **Step 5: commit** `mcp+team: propose_library_item`.

### Task 5: The Library API

**Files:**
- Create: `internal/web/api_library.go`, `internal/web/library_test.go`
- Modify: `internal/web/server.go` (routes; `SetLibrary`), `internal/web/api_projects.go` (`libraryProposals` in the project, counted in "need you")

**Interfaces:**
- Produces:

```
GET    /api/library?kind=tool|skill|mcp          -> []itemView (item + current version + installs count; without secret values)
GET    /api/library/{id}                         -> itemView + versions + recentUses + files (name, size) + installedIn
GET    /api/library/{id}/files/{path...}         -> text/plain (the file from the current version or from the proposal; max 512 KB)
POST   /api/library/{id}/publish {note}          -> 200 version
POST   /api/library/{id}/decline                 -> 204 (status declined, stays installed in the source: "Keep in <project>")
POST   /api/library/{id}/unpublish               -> 204
POST   /api/library                              -> 201 (the user: skill from text, tool from text + entry, mcp remote/local)
PUT    /api/projects/{id}/library/{item}         {installed: bool, secrets: {NAME: value}} -> 204
GET    /api/projects/{id}/library                -> [{item, installed, secrets: [{name, set}]}]
```

- [ ] **Step 1: tests** for each route (including: GET does not contain the secret's value; publishing twice creates 1.0 then 1.1; a file with `..` in the path gives 400).
- [ ] **Step 2-4:** implementation and `go test ./internal/web/`.
- [ ] **Step 5: commit** `web: Library API`.

### Task 6: UI Library

**Files:**
- Create: `internal/web/static/js/library.js` (the Tools / Skills / MCP pages and an item's page)
- Modify: `internal/web/static/js/app.js` (routes `#/library/tools|skills|mcp`, `#/library/item/<id>`)
- Modify: `internal/web/static/js/ui.js` (`topbar` gets the navigation `Projects | Library`)
- Modify: `internal/web/static/js/workspace.js` (the proposals in "Needs you"; the chat card for a proposal)
- Modify: `internal/web/static/js/projects.js` (the Instructions form: the "Library" section with installs and secrets)
- Modify: `internal/web/static/app.css`

Content (following mockups 09-13):
- **Tools** (09): the big titles `Tools  Skills  MCP` (links), the subtitle "Made by agents in one project, shared with
  every project. N tools · M waiting for you", the filters All / Mine / Recently added, the section "Proposed · needs you"
  with cards (mono name, type label, "2 h ago", description, author, needs, Review code / Decline / Publish), then
  the table Tool / What it does / Made by / Version.
- **Skills** (10): a grid of cards (icon ✦, name, Proposed / vN, description, avatars, `SKILL.md · 84 lines`) and the panel on
  the right with the start of the SKILL.md file, "No tools needed" / needs, Publish / Edit / Keep in <project>.
- **MCP** (11): the proposal card with "Exposes" (ToolNames) and "Each project provides" (the secrets as pills), "Tested in
  <project> · N/N tools respond"; the table Server / Description / Runs (Local/Remote) / Tools / Made by; the filters All /
  By agents / External.
- **Item** (12): breadcrumb `Tools / <name>`, mono title, description, the tabs Usage (how the agents call it: the command from
  the build) / Code (the files, with `md-pre`) / Versions N; "Recent use" (T-no, title, agent); right: Type, Made by,
  Approved by, Version, Needs; at the bottom Unpublish.
- **Chat** (13): when the SSE event `library` comes for a proposal of the selected agent, under its message appears
  the card "Share to Tool library?" (name, type, `N files · M lines`, needs/secrets, the note about secrets, Publish / Review code / Keep in this project).
- **Needs you**: a card per proposal of the project ("LIBRARY · TOOL", name, description, Review / Publish).
- **Instructions > Library**: the published items, with an Installed switch and fields for secrets (type password,
  "set" if it already exists); immediate save (PUT).

- [ ] **Step 1:** implement the pages (reuse `topbar`, `.ptable`, `.np-card`, `.label-tag`, `.md-pre`).
- [ ] **Step 2:** `node --check` on the `.mjs` copies; on a copy of the database (7799) create from the UI a skill and a remote
  MCP, publish, install in another project, set a secret; screenshots at 1440 and 420.
- [ ] **Step 3: commit** `ui: Library (tools, skills, MCP), proposals in Needs you and in chat`.

### Task 7: "Recent use" and documentation

**Files:**
- Modify: `internal/runner/tracker.go` (collects the tool_use names: `Outcome.ToolUses []string`)
- Modify: `internal/team/run.go` (`recordOutcome`: the Bash commands that start with a path from `ToolPaths` and the `mcp__<server>__*` tools -> `AddLibraryUse`)
- Modify: `CLAUDE.md`, the spec (the section "How they reach the agents" with the spike results)

- [ ] **Step 1: test** in `internal/team/library_test.go`: an Outcome with `Commands: [{Text: "<path>/bin/pdf-offer/pdf-offer.sh --data x"}]` and `ToolUses: ["mcp__stock-db__list_vehicles"]` produces two rows in `library_uses`.
- [ ] **Step 2-4:** implementation, `go test ./... -race`, `go vet ./...`, cross-compile.
- [ ] **Step 5:** a line in `CLAUDE.md` / Status + updated spec; commit `team+docs: Recent use for Library`.
