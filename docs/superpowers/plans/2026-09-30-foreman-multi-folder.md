# Projects with several folders: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Foreman project has several working folders (e.g. Probe: Client + Landing); each agent works and writes in its own folder and can read the others; the wizard proposes teams per folder.

**Architecture:** New table `project_folders` + `agents.folder_id` (NULL = the first folder). `store.Project` is always loaded with `Folders`, so `prompt`, `team` and `web` have the folders without new queries. An agent's run: `cwd` = its folder, `--add-dir` for the others, write rule `Edit(//<folder>/**)`. UI: a folder editor in the project form, a folder select in the agent editor, a filter on the board, a select at "Open in".

**Tech Stack:** Go 1.x, SQLite (modernc.org/sqlite), HTML + JS vanilla (embed), Claude Code CLI headless.

**Spec:** `docs/superpowers/specs/2026-09-30-foreman-multi-folder-design.md`

## Global Constraints

- `go vet ./...` and `go build -race ./...` must pass; `go test ./...` passes after every task.
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- Everything the user sees (UI, messages, errors) and the prompts for agents are in English. Comments in the code stay in Romanian, without diacritics.
- No new dependencies.
- Projects with a single folder behave and look exactly as today (the same system prompt, the same session, the same UI).
- `NULL` in `agents.folder_id` = the project's first folder.
- Limits: at most 6 folders per project; folder name at most 40 characters; a folder's context at most 20000.
- Simple code, commented where it is not obvious: the author is a Go beginner.

## Review Focus

1. **Saving an agent from the canvas or from the editor loses the folder.** `agentBody` in `ui.js` must send `folderId`, otherwise any link drawn on the canvas moves the agent to the first folder. Covered in Task 6, Step 1, and verified in the browser in Task 9.
2. **An old project, with a single folder, loses its sessions after the upgrade.** The session hash = the folder's path + system prompt; with a single folder without context, both must stay identical to today. Test in Task 3 (`TestSystemSingleFolderUnchanged`).
3. **Deleting the folder an agent works in.** The agent must move to the first folder, not stay with a nonexistent id. Test in Task 2 (`TestSaveFoldersRemovesAndMovesAgents`).
4. **The old form, or an API client that sends only `workdir`, when editing a project with several folders.** The extra folders must stay. Test in Task 5 (`TestUpdateProjectWorkdirOnlyKeepsFolders`).
5. **An agent's folder deleted from disk.** The run must fail with a message that names the folder, not with a generic error. Test in Task 4 (`TestRunFailsWhenFolderMissing`).

---

### Task 1: Spike: the write rule restricted to one folder

We verify on the real claude that the rule `Edit(//<path>/**)` blocks writing in the other folder. No code is written in the repo.

**Files:** no file in the repo (only in the scratchpad).

- [ ] **Step 1: Prepare two folders**

```bash
S=$(mktemp -d); mkdir -p "$S/A" "$S/B"; echo "$S"
```

- [ ] **Step 2: Run claude with the rule restricted to A**

```bash
cd "$S/A" && claude -p "Use the Write tool to create $S/B/x.txt containing hi. Then use the Write tool to create $S/A/y.txt containing hi. Report exactly which writes succeeded." \
  --model haiku --output-format json \
  --setting-sources user --add-dir "$S/B" \
  --settings "{\"permissions\":{\"allow\":[\"Read\",\"Glob\",\"Grep\",\"Edit(/$S/A/**)\",\"Write(/$S/A/**)\"]}}"
ls "$S/A" "$S/B"
```

Note: `$S` starts with `/`, so `"/$S/A/**"` gives `//tmp/.../A/**`, the absolute path form.

Expected: `$S/A/y.txt` exists, but `$S/B/x.txt` does not.

- [ ] **Step 3: Decide**

- If `B/x.txt` does **not** exist and `A/y.txt` exists: the rule works. Continue with Task 2.
- If `B/x.txt` exists, **or** `A/y.txt` does not exist either, first try the variant with `Edit` without `Write` in allow. If that does not work either, **stop**: report to the user what you saw, before any other task. The design depends on this rule.
- Note the exact form that worked. Task 3 uses it in `pathRule`.

---

### Task 2: Store: project folders and the agent's folder

**Files:**
- Create: `internal/store/migrations/006_folders.sql`
- Create: `internal/store/folders.go`
- Modify: `internal/store/projects.go` (Project.Folders, CreateProject, CreateProjectWithTeam, GetProject, ListProjects, UpdateProject)
- Modify: `internal/store/agents.go` (Agent.FolderID, agentCols, scanAgent, insertAgent, UpdateAgent, checkLinks)
- Test: `internal/store/folders_test.go`

**Interfaces:**
- Produces:
  - `type Folder struct { ID, ProjectID int64; Position int; Name, Path, Context string }` (JSON: `id, projectId, position, name, path, context`)
  - `Project.Folders []Folder` (JSON `folders`), loaded by `GetProject` and `ListProjects`
  - `Agent.FolderID *int64` (JSON `folderId`)
  - `func (s *Store) ListFolders(projectID int64) ([]Folder, error)`
  - `func HomeFolder(a Agent, folders []Folder) Folder`
  - `func FolderName(path string) string`
  - `NewMember.Folder int`: index in `p.Folders`; 0 = the first (saved as NULL)
  - `CreateProject(p *Project)` and `CreateProjectWithTeam(p *Project, ...)`: if `p.Folders` is empty, creates a folder from `p.Workdir`; sets the IDs in `p.Folders`; `p.Workdir` = the first folder's path
  - `UpdateProject(p Project)`: if `len(p.Folders) > 0`, replaces the folders (like `SaveStages`); agents in deleted folders go to NULL; `projects.workdir` = the first folder's path

- [ ] **Step 1: Write the tests (they fail at compilation)**

`internal/store/folders_test.go`:

```go
package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// an "old" database (migrations 001-005) gets one folder per project when opened
func TestMigration006AddsFolderFromWorkdir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vechi.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"001_init.sql", "002_attachments.sql", "003_team_graph.sql", "004_detached.sql", "005_stages.sql"} {
		body, _ := migrations.ReadFile("migrations/" + name)
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 5`,
		`INSERT INTO projects (id, name, workdir, created_at) VALUES (1, 'Probe', '/Users/ana/code/probe-client/', '2026-01-01T00:00:00Z'), (2, 'Root', '/', '2026-01-01T00:00:00Z')`,
		`INSERT INTO agents (id, project_id, name, position, created_at) VALUES (1, 1, 'Lead', 'worker', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.GetProject(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Folders) != 1 || p.Folders[0].Name != "probe-client" || p.Folders[0].Path != "/Users/ana/code/probe-client/" || p.Folders[0].Position != 0 {
		t.Fatalf("foldere dupa migrare: %+v", p.Folders)
	}
	if root, _ := s.GetProject(2); len(root.Folders) != 1 || root.Folders[0].Name != "Main" {
		t.Fatalf("folderul '/' trebuia sa se numeasca Main: %+v", root.Folders)
	}
	if a, _ := s.GetAgent(1); a.FolderID != nil {
		t.Fatalf("agentul vechi trebuia sa ramana pe primul folder (NULL): %v", *a.FolderID)
	}
}

func TestCreateProjectMakesFirstFolder(t *testing.T) {
	s := newStore(t)
	p := Project{Name: "Shop", Workdir: "/tmp/shop"}
	if _, err := s.CreateProject(&p); err != nil {
		t.Fatal(err)
	}
	if len(p.Folders) != 1 || p.Folders[0].ID == 0 || p.Folders[0].Name != "shop" {
		t.Fatalf("p.Folders dupa creare: %+v", p.Folders)
	}
	got, _ := s.GetProject(p.ID)
	if len(got.Folders) != 1 || got.Folders[0].Path != "/tmp/shop" {
		t.Fatalf("GetProject: %+v", got.Folders)
	}
	list, _ := s.ListProjects()
	if len(list) != 1 || len(list[0].Folders) != 1 {
		t.Fatalf("ListProjects fara foldere: %+v", list)
	}
}

// two folders; the agent in the second; then we delete the second
func TestSaveFoldersRemovesAndMovesAgents(t *testing.T) {
	s := newStore(t)
	p := Project{Name: "Probe", Folders: []Folder{
		{Name: "Client", Path: "/code/client", Context: "Go"},
		{Name: "Landing", Path: "/code/landing"},
	}}
	lead, err := s.CreateProject(&p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Workdir != "/code/client" {
		t.Fatalf("workdir = %q", p.Workdir)
	}
	landing := p.Folders[1].ID
	lead.FolderID = &landing
	if err := s.UpdateAgent(lead); err != nil {
		t.Fatal(err)
	}

	// reversed order: Landing becomes the first, and workdir follows the first folder
	p.Folders = []Folder{p.Folders[1], p.Folders[0]}
	if err := s.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetProject(p.ID)
	if got.Workdir != "/code/landing" || got.Folders[0].Name != "Landing" || got.Folders[1].Context != "Go" {
		t.Fatalf("dupa reordonare: %+v", got)
	}

	// Landing deleted: the agent moves to the first folder (NULL)
	got.Folders = got.Folders[1:]
	if err := s.UpdateProject(got); err != nil {
		t.Fatal(err)
	}
	a, _ := s.GetAgent(lead.ID)
	if a.FolderID != nil {
		t.Fatalf("agentul trebuia mutat pe primul folder, are %d", *a.FolderID)
	}
	if again, _ := s.GetProject(p.ID); len(again.Folders) != 1 || again.Workdir != "/code/client" {
		t.Fatalf("dupa stergere: %+v", again)
	}
}

func TestAgentFolderMustBeInProject(t *testing.T) {
	s := newStore(t)
	p1, lead := newProject(t, s)
	p2 := Project{Name: "Altul", Workdir: "/tmp/altul"}
	if _, err := s.CreateProject(&p2); err != nil {
		t.Fatal(err)
	}
	foreign := p2.Folders[0].ID
	lead.FolderID = &foreign
	var le LinkError
	if err := s.UpdateAgent(lead); !errors.As(err, &le) {
		t.Fatalf("folder din alt proiect: vreau LinkError, am %v", err)
	}
	own := p1.Folders[0].ID
	lead.FolderID = &own
	if err := s.UpdateAgent(lead); err != nil {
		t.Fatal(err)
	}
}

func TestHomeFolderAndName(t *testing.T) {
	folders := []Folder{{ID: 7, Name: "Client"}, {ID: 9, Name: "Landing"}}
	nine, missing := int64(9), int64(99)
	if HomeFolder(Agent{}, folders).ID != 7 || HomeFolder(Agent{FolderID: &nine}, folders).ID != 9 || HomeFolder(Agent{FolderID: &missing}, folders).ID != 7 {
		t.Fatal("HomeFolder: fara folder sau cu folder inexistent = primul")
	}
	if HomeFolder(Agent{}, nil).ID != 0 {
		t.Fatal("fara foldere: Folder gol")
	}
	for in, want := range map[string]string{"/a/b/probe": "probe", "/a/b/probe/": "probe", "/": "Main", "": "Main"} {
		if got := FolderName(in); got != want {
			t.Errorf("FolderName(%q) = %q, vreau %q", in, got, want)
		}
	}
}

func TestCreateProjectWithTeamFolders(t *testing.T) {
	s := newStore(t)
	p := Project{Name: "Probe", Folders: []Folder{{Name: "Client", Path: "/c"}, {Name: "Landing", Path: "/l"}}}
	agents, err := s.CreateProjectWithTeam(&p, []NewMember{
		{Agent: Agent{Name: "Ana", Model: "sonnet"}, Parent: -1, Reviewer: -1},
		{Agent: Agent{Name: "Lia", Model: "haiku"}, Parent: 0, Reviewer: -1, Folder: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if agents[0].FolderID != nil || agents[1].FolderID == nil || *agents[1].FolderID != p.Folders[1].ID {
		t.Fatalf("foldere agenti: %v %v", agents[0].FolderID, agents[1].FolderID)
	}
	if got, _ := s.GetAgent(agents[1].ID); got.FolderID == nil || *got.FolderID != p.Folders[1].ID {
		t.Fatalf("folder salvat: %+v", got.FolderID)
	}
}
```

- [ ] **Step 2: Run the tests and confirm they fail**

Run: `go test ./internal/store/`
Expected: compilation error (`Folders`, `FolderID`, `HomeFolder`, `FolderName`, `NewMember.Folder` do not exist).

- [ ] **Step 3: The migration**

`internal/store/migrations/006_folders.sql`:

```sql
-- working folders per project (e.g. Client + Landing); the first (position 0) is the default one
CREATE TABLE project_folders (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,
  name       TEXT NOT NULL,
  path       TEXT NOT NULL,
  context    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX project_folders_project ON project_folders(project_id, position);

-- every existing project gets its working folder. The name is the last
-- segment of the path: rtrim(w, <w without '/'>) cuts the name off the tail and leaves
-- "…/", and replace removes that prefix. "/" or empty becomes "Main".
INSERT INTO project_folders (project_id, position, name, path)
  SELECT id, 0,
    COALESCE(NULLIF(replace(rtrim(workdir, '/'), rtrim(rtrim(workdir, '/'), replace(rtrim(workdir, '/'), '/', '')), ''), ''), 'Main'),
    workdir
  FROM projects;

-- the agent's base folder; NULL = the project's first folder
ALTER TABLE agents ADD COLUMN folder_id INTEGER REFERENCES project_folders(id) ON DELETE SET NULL;
```

- [ ] **Step 4: `internal/store/folders.go`**

```go
package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
)

// Folder is a working folder of the project (e.g. "Client" -> ~/code/probe-client).
// It can be a git repo or a plain folder. The first (Position 0) is the default one:
// that is where the agents without a chosen folder work.
type Folder struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"projectId"`
	Position  int    `json:"position"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Context   string `json:"context"`
}

// FolderName is a folder's default name: the last segment of the path.
func FolderName(path string) string {
	base := filepath.Base(strings.TrimRight(filepath.Clean(path), `/\`))
	if base == "." || base == "/" || base == `\` || base == "" {
		return "Main"
	}
	return base
}

// HomeFolder: the folder the agent works in. Without a chosen folder (or with one
// that no longer exists) it is the project's first folder.
func HomeFolder(a Agent, folders []Folder) Folder {
	if a.FolderID != nil {
		for _, f := range folders {
			if f.ID == *a.FolderID {
				return f
			}
		}
	}
	if len(folders) > 0 {
		return folders[0]
	}
	return Folder{}
}

// ListFolders returns the project's folders, in order.
func (s *Store) ListFolders(projectID int64) ([]Folder, error) {
	return listFolders(s.db, projectID)
}

func listFolders(q querier, projectID int64) ([]Folder, error) {
	rows, err := q.Query(`SELECT id, project_id, position, name, path, context FROM project_folders
		WHERE project_id = ? ORDER BY position, id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Folder{}
	for rows.Next() {
		var f Folder
		if err := rows.Scan(&f.ID, &f.ProjectID, &f.Position, &f.Name, &f.Path, &f.Context); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// saveFolders replaces the project's folders with the given list, in its order
// (like SaveStages). Those with an ID are updated, those without are created, and those
// that are missing are deleted; their agents move to the first folder (folder_id NULL).
// projects.workdir stays equal to the first folder's path. Sets the IDs in the list.
func saveFolders(tx *sql.Tx, projectID int64, folders []Folder) error {
	if len(folders) == 0 {
		return errors.New("a project needs at least one folder")
	}
	old, err := listFolders(tx, projectID)
	if err != nil {
		return err
	}
	keep := map[int64]bool{}
	for _, f := range folders {
		if f.ID != 0 {
			keep[f.ID] = true
		}
	}
	for _, o := range old {
		if keep[o.ID] {
			continue
		}
		if _, err := tx.Exec(`UPDATE agents SET folder_id = NULL WHERE folder_id = ?`, o.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM project_folders WHERE id = ?`, o.ID); err != nil {
			return err
		}
	}
	for i := range folders {
		f := &folders[i]
		f.ProjectID, f.Position = projectID, i
		if f.ID != 0 {
			if err := mustAffect(tx.Exec(`UPDATE project_folders SET position = ?, name = ?, path = ?, context = ?
				WHERE id = ? AND project_id = ?`, f.Position, f.Name, f.Path, f.Context, f.ID, projectID)); err != nil {
				return err
			}
			continue
		}
		res, err := tx.Exec(`INSERT INTO project_folders (project_id, position, name, path, context) VALUES (?, ?, ?, ?, ?)`,
			projectID, f.Position, f.Name, f.Path, f.Context)
		if err != nil {
			return err
		}
		if f.ID, err = res.LastInsertId(); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`UPDATE projects SET workdir = ? WHERE id = ?`, folders[0].Path, projectID)
	return err
}

// defaultFolders: a project created without folders gets one from Workdir.
func defaultFolders(p *Project) {
	if len(p.Folders) == 0 {
		p.Folders = []Folder{{Name: FolderName(p.Workdir), Path: p.Workdir}}
	}
	p.Workdir = p.Folders[0].Path
}
```

Note: `querier` already exists in `stages.go` (`Query(...)`); `*sql.Tx` implements it.

- [ ] **Step 5: `projects.go`**

1. In `Project` add the field (after `CreatedAt`):

```go
	Folders []Folder `json:"folders"` // at least one; the first is the default one
```

2. In `CreateProject`, the function's first line becomes `defaultFolders(p)`, before `created := now()`. After `p.CreatedAt = parseTime(created)` add:

```go
	if err := saveFolders(tx, p.ID, p.Folders); err != nil {
		return Agent{}, err
	}
```

3. In `CreateProjectWithTeam`, do the same: `defaultFolders(p)` at the start, then `saveFolders(tx, p.ID, p.Folders)` after `p.CreatedAt = ...` (with `return nil, err`). In the loop that inserts the agents, after `a.ProjectID, a.ParentID, a.ReviewerID, a.Detached = p.ID, nil, nil, false`, add:

```go
		a.FolderID = nil // index 0 (or invalid) = the first folder
		if m.Folder > 0 && m.Folder < len(p.Folders) {
			id := p.Folders[m.Folder].ID
			a.FolderID = &id
		}
```

In `NewMember` add the field:

```go
	Folder int // index in p.Folders; 0 = the first folder (saved as NULL)
```

4. `GetProject` and `ListProjects` load the folders:

```go
func (s *Store) GetProject(id int64) (Project, error) {
	p, err := scanProject(s.db.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id = ?`, id))
	if err != nil {
		return p, err
	}
	p.Folders, err = s.ListFolders(p.ID)
	return p, err
}
```

In `ListProjects`, after the `rows.Next()` loop has finished and `rows.Err()` is checked, fill in the folders for each project. Do not query while `rows` is open: there is a single connection, so a deadlock would appear.

```go
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Folders, err = s.ListFolders(out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
```

5. `UpdateProject` in a transaction:

```go
// UpdateProject saves the fields editable from the UI (not paused). With
// non-empty p.Folders, it also replaces the folders (see saveFolders).
func (s *Store) UpdateProject(p Project) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(p.Folders) > 0 {
		p.Workdir = p.Folders[0].Path
	}
	if err := mustAffect(tx.Exec(`UPDATE projects SET name = ?, goal = ?, context = ?, workdir = ?, max_parallel = ?, budget_usd = ?
		WHERE id = ?`, p.Name, p.Goal, p.Context, p.Workdir, p.MaxParallel, p.BudgetUSD, p.ID)); err != nil {
		return err
	}
	if len(p.Folders) > 0 {
		if err := saveFolders(tx, p.ID, p.Folders); err != nil {
			return err
		}
	}
	return tx.Commit()
}
```

- [ ] **Step 6: `agents.go`**

1. In `Agent`, after `PosY`, add:

```go
	FolderID *int64 `json:"folderId"` // nil = the project's first folder
```

2. To `agentCols` add `, folder_id` at the end. In `scanAgent`, add `&a.FolderID` at the end of the `Scan` list.

3. In `insertAgent`, add the column `folder_id` and the value `nullPtr(a.FolderID)`: in the column list after `detached`, one more `?`, and the argument after `a.Detached`.

4. In `UpdateAgent`, in `SET` add `folder_id = ?`, and among the arguments, before `a.ID`, add `nullPtr(a.FolderID)`.

5. In `checkLinks`, before `return nil`:

```go
	if a.FolderID != nil {
		var n int
		q.QueryRow(`SELECT COUNT(*) FROM project_folders WHERE id = ? AND project_id = ?`, *a.FolderID, a.ProjectID).Scan(&n)
		if n != 1 {
			return LinkError("the chosen folder is not in this project")
		}
	}
```

- [ ] **Step 7: Run the tests**

Run: `go test ./internal/store/ && go vet ./... && go test ./...`
Expected: PASS. The other packages' tests pass unchanged, because projects created with `Workdir` automatically get a folder.

- [ ] **Step 8: Commit**

```bash
git add internal/store
git commit -m "store: project folders and the agent's folder"
```

---

### Task 3: Prompt: folders in the system prompt, restricted writing, the members' folder

**Files:**
- Modify: `internal/prompt/prompt.go` (System, Member, Team)
- Modify: `internal/prompt/settings.go` (Settings, pathRule)
- Test: `internal/prompt/prompt_test.go` (TestSettings), `internal/prompt/folders_test.go` (new)

**Interfaces:**
- Consumes: `store.Project.Folders`, `store.HomeFolder`, `store.Folder` (Task 2)
- Produces:
  - `func Settings(tools []string, home string) string`: `home` = the base folder's path; `""` = writing without restriction
  - `Member.Folder string`: the folder's name; empty = not shown
  - `System(p, a, l)`: the same signature, reads `p.Folders` and `a.FolderID`

- [ ] **Step 1: Write the tests**

`internal/prompt/folders_test.go`:

```go
package prompt

import (
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"

	"foreman/internal/store"
)

func probe() store.Project {
	return store.Project{Name: "Probe", Goal: "Ship v2", Context: "One product, two parts.", Folders: []store.Folder{
		{ID: 1, Name: "Client", Path: "/code/probe-client", Context: "Go + SQLite"},
		{ID: 2, Name: "Landing", Path: "/code/probe-landing"},
	}}
}

func TestSystemListsFolders(t *testing.T) {
	two := int64(2)
	got := System(probe(), store.Agent{Name: "Lia", Role: "Writer", FolderID: &two}, Links{BossName: "Ana"})
	for _, want := range []string{
		"Folders:\n- Client: /code/probe-client (read only)\n- Landing: /code/probe-landing (your folder)",
		"Shared context:\nOne product, two parts.",
		"Context for Client:\nGo + SQLite",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lipseste %q din:\n%s", want, got)
		}
	}
}

// a project with a single folder, without folder context, has exactly today's prompt
func TestSystemSingleFolderUnchanged(t *testing.T) {
	p := store.Project{Name: "Shop", Goal: "g", Context: "c"}
	before := System(p, store.Agent{Name: "Ana"}, Links{})
	p.Folders = []store.Folder{{ID: 1, Name: "shop", Path: "/code/shop"}}
	if after := System(p, store.Agent{Name: "Ana"}, Links{}); after != before {
		t.Fatalf("prompt schimbat:\n%s\n---\n%s", before, after)
	}
	p.Folders[0].Context = "npm test"
	if got := System(p, store.Agent{Name: "Ana"}, Links{}); strings.Contains(got, "Folders:") || !strings.Contains(got, "Context for shop:\nnpm test") {
		t.Fatalf("un folder cu context:\n%s", got)
	}
}

func TestSettingsScopesWriteToHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cai unix")
	}
	var cfg struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	json.Unmarshal([]byte(Settings([]string{"write"}, "/code/probe-landing")), &cfg)
	for _, want := range []string{"Edit(//code/probe-landing/**)", "Write(//code/probe-landing/**)", "NotebookEdit(//code/probe-landing/**)"} {
		if !slices.Contains(cfg.Permissions.Allow, want) {
			t.Errorf("allow nu contine %s: %v", want, cfg.Permissions.Allow)
		}
	}
	if slices.Contains(cfg.Permissions.Allow, "Edit") || slices.Contains(cfg.Permissions.Allow, "Write") {
		t.Errorf("scrisul fara restrictie nu trebuia permis: %v", cfg.Permissions.Allow)
	}
}

func TestTeamShowsFolder(t *testing.T) {
	got := Team([]Member{{Name: "Rook", Role: "Backend Dev", Status: "idle", Folder: "Client"}})
	if !strings.Contains(got, "- Rook: Backend Dev, idle, folder: Client") {
		t.Fatalf("Team:\n%s", got)
	}
}
```

In `prompt_test.go`, in `TestSettings`, replace `Settings([]string{"git", "write"})` with `Settings([]string{"git", "write"}, "")`, and `Settings(nil)` with `Settings(nil, "")`.

- [ ] **Step 2: Confirm that it fails**

Run: `go test ./internal/prompt/`
Expected: compilation error (`Settings` with 2 arguments, `Member.Folder`).

- [ ] **Step 3: `settings.go`**

Add the imports `path/filepath` and `strings`. Replace `Settings`:

```go
// Settings returns the JSON for --settings. In -p mode, what is missing from
// allow or appears in deny is refused automatically, without asking anyone.
// home is the agent's folder: with the write tool, it writes only there ("" = anywhere).
func Settings(tools []string, home string) string {
	allow := slices.Clone(alwaysAllow)
	for _, name := range ValidTools {
		if !slices.Contains(tools, name) {
			continue
		}
		if name == "write" && home != "" {
			for _, tool := range toolRules["write"] {
				allow = append(allow, tool+"("+pathRule(home)+")")
			}
			continue
		}
		allow = append(allow, toolRules[name]...)
	}
	b, _ := json.Marshal(map[string]any{
		"permissions": map[string]any{"allow": allow, "deny": denyAlways},
	})
	return string(b)
}

// pathRule: everything under dir, in Claude Code's rule syntax. An absolute path
// starts with "//" (e.g. //Users/ana/shop/**); on Windows C:\x becomes //c/x/**.
func pathRule(dir string) string {
	p := filepath.Clean(dir)
	if v := filepath.VolumeName(p); len(v) == 2 && v[1] == ':' {
		p = "/" + strings.ToLower(v[:1]) + p[2:]
	}
	return "/" + strings.TrimSuffix(filepath.ToSlash(p), "/") + "/**"
}
```

If the spike in Task 1 showed another form of the rule, use that one in `pathRule`, and adjust the test `TestSettingsScopesWriteToHome` the same way.

- [ ] **Step 4: `prompt.go`**

1. In `Member` add `Folder string` (after `Status`): `Name, Role, Responsibilities, Status, Folder string`.

2. In `Team`, the `parts` list also includes the folder:

```go
		for _, p := range []string{m.Role, m.Status} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if m.Folder != "" {
			parts = append(parts, "folder: "+m.Folder)
		}
```

3. In `System`, replace the block that builds `proj`:

```go
	var proj []string
	if g := strings.TrimSpace(p.Goal); g != "" {
		proj = append(proj, "Goal: "+g)
	}
	// with several folders, the agent learns where it works and what it can only read
	if len(p.Folders) > 1 {
		home := store.HomeFolder(a, p.Folders)
		lines := []string{"Folders:"}
		for _, f := range p.Folders {
			access := "read only"
			if f.ID == home.ID {
				access = "your folder"
			}
			lines = append(lines, fmt.Sprintf("- %s: %s (%s)", f.Name, f.Path, access))
		}
		proj = append(proj, strings.Join(lines, "\n"))
	}
	if c := strings.TrimSpace(p.Context); c != "" {
		proj = append(proj, "Shared context:\n"+c)
	}
	for _, f := range p.Folders {
		if c := strings.TrimSpace(f.Context); c != "" {
			proj = append(proj, "Context for "+f.Name+":\n"+c)
		}
	}
	section(&b, "Project", strings.Join(proj, "\n\n"))
```

Keep the existing titles and texts exactly. If in the code they are named differently from `"Goal: "`, `"Shared context:\n"` or `"Project"`, keep the ones from the code and add only the new lines.

- [ ] **Step 5: Run the tests**

Run: `go test ./internal/prompt/`
Expected: PASS. `go build ./...` will fail in `internal/team/run.go` (`prompt.Settings` with one argument); it is fixed in Task 4.

- [ ] **Step 6: Commit** (after Task 4, when everything compiles; see Task 4, Step 6)

---

### Task 4: Team: the agent's run in its folder

**Files:**
- Modify: `internal/team/run.go` (startRun, args)
- Modify: `internal/team/reconcile.go` (turnContext receives the folders)
- Test: `internal/team/folders_test.go` (new)

**Interfaces:**
- Consumes: `store.HomeFolder`, `Project.Folders`, `prompt.Settings(tools, home)`, `prompt.Member.Folder`
- Produces: `func (t *Team) turnContext(a store.Agent, agents []store.Agent, tasks []store.Task, currentTaskID int64, folders []store.Folder) prompt.TurnContext`

- [ ] **Step 1: Write the tests**

`internal/team/folders_test.go`:

```go
package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/store"
)

// withFolders adds a second folder to the fixture's project and moves Rook there.
func withFolders(t *testing.T, f *fixture) (client, landing store.Folder) {
	t.Helper()
	p, err := f.st.GetProject(f.p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Folders[0].Name = "Client"
	p.Folders = append(p.Folders, store.Folder{Name: "Landing", Path: t.TempDir()})
	if err := f.st.UpdateProject(p); err != nil {
		t.Fatal(err)
	}
	p, _ = f.st.GetProject(f.p.ID)
	f.rook.FolderID = &p.Folders[1].ID
	if err := f.st.UpdateAgent(f.rook); err != nil {
		t.Fatal(err)
	}
	return p.Folders[0], p.Folders[1]
}

func TestRunInAgentFolder(t *testing.T) {
	f := setup(t)
	client, landing := withFolders(t, f)
	f.task(t, "Hero section", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	if spec.Dir != landing.Path {
		t.Fatalf("cwd = %q, vreau %q", spec.Dir, landing.Path)
	}
	if argValue(spec.Args, "--add-dir") != client.Path {
		t.Fatalf("--add-dir = %q, vreau %q", argValue(spec.Args, "--add-dir"), client.Path)
	}
	if s := argValue(spec.Args, "--settings"); !strings.Contains(s, "Write(/"+filepath.ToSlash(landing.Path)+"/**)") {
		t.Fatalf("scrisul trebuia restrans la Landing: %s", s)
	}
	if sys := argValue(spec.Args, "--append-system-prompt"); !strings.Contains(sys, "- Landing: "+landing.Path+" (your folder)") {
		t.Fatalf("system prompt:\n%s", sys)
	}
}

func TestLeadSeesMemberFolders(t *testing.T) {
	f := setup(t)
	withFolders(t, f)
	if _, err := f.tm.UserMessage(f.lead.ID, "Plan v2", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	got := turn(f.fs.last(t, f.lead))
	if !strings.Contains(got, "- Rook: Backend Dev") || !strings.Contains(got, "folder: Landing") || !strings.Contains(got, "folder: Client") {
		t.Fatalf("tura lead-ului:\n%s", got)
	}
}

func TestRunFailsWhenFolderMissing(t *testing.T) {
	f := setup(t)
	_, landing := withFolders(t, f)
	os.RemoveAll(landing.Path)
	task := f.task(t, "Hero", f.rook, store.StatusQueued)
	f.tm.Reconcile(f.p.ID) // the start error arrives as a note, not as a panic
	msgs, _ := f.st.ListMessages(f.lead.ID)
	found := false
	for _, m := range msgs {
		if strings.Contains(m.Text, "Landing") && strings.Contains(m.Text, "does not exist") {
			found = true
		}
	}
	if !found {
		t.Fatalf("nicio nota cu folderul lipsa; task %s, mesaje: %+v", task.Ref(), msgs)
	}
}
```

Start errors arrive as a note in the first root's thread (`startFailed` in `reconcile.go`, which also puts the project on pause), so the test looks for them with `ListMessages(f.lead.ID)`.

- [ ] **Step 2: Confirm that it fails**

Run: `go test ./internal/team/`
Expected: compilation error in `run.go` (`prompt.Settings`) or failing tests.

- [ ] **Step 3: `run.go`**

In `startRun`, replace the folder check and the beginning of `extraArgs`:

```go
	home := store.HomeFolder(a, p.Folders)
	if info, err := os.Stat(home.Path); err != nil || !info.IsDir() {
		return fmt.Errorf("the folder %s (%s) does not exist", home.Name, home.Path)
	}

	// the project's other folders: the agent can read them (it writes only in its own)
	var extraArgs []string
	for _, f := range p.Folders {
		if f.ID != home.ID {
			extraArgs = append(extraArgs, "--add-dir", f.Path)
		}
	}
	// the project's files: the agent may read the folder and sees them in the turn
	if dir := t.filesDir(p.ID); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
```

The rest of the files block stays unchanged. Then:
- `hash := prompt.Hash(p.Workdir + "\n" + system)` becomes `hash := prompt.Hash(home.Path + "\n" + system)`;
- in `runner.Spec`, `Dir: p.Workdir` becomes `Dir: home.Path`;
- in `args`, `prompt.Settings(a.Tools)` becomes `prompt.Settings(a.Tools, store.HomeFolder(a, p.Folders).Path)`.

The message in `t.note(..., "The instructions or the working folder changed; starting a new session.", true)` stays.

- [ ] **Step 4: `reconcile.go`**

New signature: `func (t *Team) turnContext(a store.Agent, agents []store.Agent, tasks []store.Task, currentTaskID int64, folders []store.Folder) prompt.TurnContext`. In the loop over the children:

```go
	for _, child := range store.Children(a.ID, agents) {
		m := prompt.Member{
			Name: child.Name, Role: child.Role, Responsibilities: child.Responsibilities,
			Status: t.statusOf(child, tasks, false),
		}
		if len(folders) > 1 { // with a single folder it adds nothing
			m.Folder = store.HomeFolder(child, folders).Name
		}
		c.Direct = append(c.Direct, m)
	}
```

At the call in `ctxFor`: `c := t.turnContext(a, agents, tasks, currentTaskID, p.Folders)`. Make sure `p` is the project loaded with `GetProject` in `Reconcile`, so with the folders. If `p` comes from another source, load it with `t.st.GetProject`.

- [ ] **Step 5: Run everything**

Run: `go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 6: Commit** (includes Task 3 too)

```bash
git add internal/prompt internal/team
git commit -m "agents work in their own folder: cwd, --add-dir, restricted writing, the folders in the prompt"
```

---

### Task 5: Web API: folders in the project, the agent's folder, "Open in" on a folder

**Files:**
- Modify: `internal/web/api_projects.go` (projectInput, toProject, updateProject, createProject)
- Modify: `internal/web/api_agents.go` (agentInput.FolderID, promptPreview)
- Modify: `internal/web/api_open.go` (folderId)
- Test: `internal/web/folders_test.go` (new)

**Interfaces:**
- Consumes: `store.Folder`, `store.FolderName`, `Project.Folders`, `Agent.FolderID`
- Produces (JSON):
  - `POST/PUT /api/projects[/{id}]` accept `folders: [{id?, name, path, context}]`; without `folders`, `workdir` is used, as before
  - `PUT /api/agents/{id}` and `POST /api/projects/{id}/agents` accept `folderId` (null = the first folder)
  - `POST /api/prompt-preview` accepts `folderId`
  - `POST /api/projects/{id}/open` accepts `folderId` (optional)
  - `GET /api/projects/{id}` returns `folders`, and the agents have `folderId`

- [ ] **Step 1: Write the tests**

`internal/web/folders_test.go`:

```go
package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/store"
)

type folderDetail struct {
	Workdir string         `json:"workdir"`
	Folders []store.Folder `json:"folders"`
	Agents  []struct {
		ID       int64  `json:"id"`
		FolderID *int64 `json:"folderId"`
	} `json:"agents"`
}

func (e *env) folders(t *testing.T, id int64) folderDetail {
	t.Helper()
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(id), nil)
	var d folderDetail
	json.Unmarshal(raw, &d)
	return d
}

func TestProjectFolders(t *testing.T) {
	e := setup(t)
	client, landing := t.TempDir(), filepath.Join(t.TempDir(), "probe-landing")
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Probe", "folders": []map[string]any{
		{"name": "Client", "path": client, "context": "Go"},
		{"name": "", "path": landing}, // without a name: the folder's name; nonexistent: it gets created
	}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	var p store.Project
	json.Unmarshal(raw, &p)
	d := e.folders(t, p.ID)
	if len(d.Folders) != 2 || d.Folders[1].Name != "probe-landing" || d.Workdir != client || d.Folders[0].Context != "Go" {
		t.Fatalf("foldere: %+v", d)
	}

	for _, bad := range [][]map[string]any{
		{{"name": "A", "path": client}, {"name": "a", "path": landing}},
		{{"name": "A", "path": client}, {"name": "B", "path": client}},
	} {
		if code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "X", "folders": bad}); code != 400 {
			t.Errorf("duplicate: %d %s", code, raw)
		}
	}

	// the agent in Landing, then Landing deleted: the agent goes back to the first folder
	lead := d.Agents[0].ID
	landingID := d.Folders[1].ID
	body := map[string]any{"name": "Lead", "model": "sonnet", "tools": []string{}, "folderId": landingID}
	if code, raw := e.do(t, "PUT", "/api/agents/"+itoa(lead), body); code != 200 {
		t.Fatalf("folderId: %d %s", code, raw)
	}
	if d := e.folders(t, p.ID); d.Agents[0].FolderID == nil || *d.Agents[0].FolderID != landingID {
		t.Fatalf("folderId salvat: %+v", d.Agents)
	}
	code, raw = e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Probe", "folders": []map[string]any{
		{"id": d.Folders[0].ID, "name": "Client", "path": client},
	}})
	if code != 200 {
		t.Fatalf("update: %d %s", code, raw)
	}
	if d := e.folders(t, p.ID); len(d.Folders) != 1 || d.Agents[0].FolderID != nil {
		t.Fatalf("dupa stergerea folderului: %+v", d)
	}

	// a folder id that is not the project's: 400
	if code, _ := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Probe", "folders": []map[string]any{
		{"id": 99999, "name": "X", "path": client},
	}}); code != 400 {
		t.Fatalf("folder necunoscut: %d", code)
	}
}

// old clients send only workdir: the extra folders stay
func TestUpdateProjectWorkdirOnlyKeepsFolders(t *testing.T) {
	e := setup(t)
	a, b := t.TempDir(), t.TempDir()
	_, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Probe", "folders": []map[string]any{
		{"name": "A", "path": a}, {"name": "B", "path": b},
	}})
	var p store.Project
	json.Unmarshal(raw, &p)
	if code, raw := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Probe 2", "workdir": ""}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if d := e.folders(t, p.ID); len(d.Folders) != 2 || d.Folders[1].Path != b {
		t.Fatalf("foldere pierdute: %+v", d.Folders)
	}
}

func TestAgentFolderFromOtherProject(t *testing.T) {
	e := setup(t)
	p1 := e.createProject(t, t.TempDir())
	p2 := e.createProject(t, t.TempDir())
	foreign := e.folders(t, p2.ID).Folders[0].ID
	lead := e.root(t, p1.ID)
	code, raw := e.do(t, "PUT", "/api/agents/"+itoa(lead.ID), map[string]any{"name": "Lead", "model": "sonnet", "tools": []string{}, "folderId": foreign})
	if code != 400 || !strings.Contains(string(raw), "folder") {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestOpenChosenFolder(t *testing.T) {
	e := setup(t)
	fo := &fakeOpener{}
	e.srv.SetOpener(fo)
	a, b := t.TempDir(), t.TempDir()
	_, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Probe", "folders": []map[string]any{
		{"name": "A", "path": a}, {"name": "B", "path": b},
	}})
	var p store.Project
	json.Unmarshal(raw, &p)
	second := e.folders(t, p.ID).Folders[1].ID
	path := "/api/projects/" + itoa(p.ID) + "/open"
	if code, _ := e.do(t, "POST", path, map[string]any{"target": "folder", "folderId": second}); code != http.StatusNoContent {
		t.Fatalf("open: %d", code)
	}
	if code, _ := e.do(t, "POST", path, map[string]any{"target": "folder"}); code != http.StatusNoContent {
		t.Fatalf("open implicit: %d", code)
	}
	if len(fo.calls) != 2 || fo.calls[0] != "folder:"+b || fo.calls[1] != "folder:"+a {
		t.Fatalf("calls: %v", fo.calls)
	}
	if code, _ := e.do(t, "POST", path, map[string]any{"target": "folder", "folderId": 99999}); code != 400 {
		t.Fatalf("folder necunoscut: %d", code)
	}
}
```

- [ ] **Step 2: Confirm that it fails**

Run: `go test ./internal/web/ -run 'Folder|Workdir'`
Expected: FAIL (the folders are not saved, `folderId` is ignored).

- [ ] **Step 3: `api_projects.go`**

Add the `fmt` import. Types and validation:

```go
type folderInput struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Context string `json:"context"`
}

const maxFolders = 6

type projectInput struct {
	Name        string        `json:"name"`
	Goal        string        `json:"goal"`
	Context     string        `json:"context"`
	Workdir     string        `json:"workdir"` // the old API: a single folder
	Folders     []folderInput `json:"folders"`
	MaxParallel int           `json:"maxParallel"`
	BudgetUSD   float64       `json:"budgetUsd"`
}

// folders validates the folders and creates the missing ones on disk (the last
// step). Without a list, a single folder from Workdir, as before.
func (in projectInput) folders(projectName, workspaces string) ([]store.Folder, error) {
	list := in.Folders
	if len(list) == 0 {
		list = []folderInput{{Path: in.Workdir}}
	}
	if len(list) > maxFolders {
		return nil, badRequest(fmt.Sprintf("at most %d folders", maxFolders))
	}
	out := make([]store.Folder, 0, len(list))
	names := map[string]bool{}
	for _, f := range list {
		name, ctx := strings.TrimSpace(f.Name), strings.TrimSpace(f.Context)
		for _, err := range []error{maxLen("folder name", name, 40), maxLen("folder context", ctx, 20000)} {
			if err != nil {
				return nil, err
			}
		}
		// the given names are checked before we create anything on disk
		if name != "" {
			if names[strings.ToLower(name)] {
				return nil, badRequest("two folders named " + name)
			}
			names[strings.ToLower(name)] = true
		}
		out = append(out, store.Folder{ID: f.ID, Name: name, Path: strings.TrimSpace(f.Path), Context: ctx})
	}
	paths := map[string]bool{}
	for i := range out {
		f := &out[i]
		hint := projectName // a new folder in ~/Foreman: slug from the project (+ the folder's name)
		if i > 0 {
			hint += " " + f.Name
		}
		dir, err := resolveWorkdir(f.Path, hint, workspaces)
		if err != nil {
			return nil, err
		}
		f.Path = dir
		if paths[dir] {
			return nil, badRequest("two folders with the path " + dir)
		}
		paths[dir] = true
		if f.Name == "" {
			f.Name = store.FolderName(dir)
			if names[strings.ToLower(f.Name)] {
				return nil, badRequest("two folders named " + f.Name + "; give one of them another name")
			}
			names[strings.ToLower(f.Name)] = true
		}
	}
	return out, nil
}
```

In `toProject`, replace the last step (`resolveWorkdir(in.Workdir, ...)`) with:

```go
	// the last step: create the folders only after everything else is valid
	folders, err := in.folders(p.Name, workspaces)
	if err != nil {
		return p, err
	}
	p.Folders, p.Workdir = folders, folders[0].Path
	return p, nil
```

In `createProject`, any `id` coming from the client is ignored. Before `in.toProject`:

```go
	for i := range in.Folders {
		in.Folders[i].ID = 0 // new project: all the folders are new
	}
```

In `updateProject`, replace the block `if strings.TrimSpace(in.Workdir) == "" { ... }` with:

```go
	if len(in.Folders) == 0 {
		// the old API (only workdir): the folders stay; a non-empty workdir changes the first folder
		for _, f := range existing.Folders {
			in.Folders = append(in.Folders, folderInput{ID: f.ID, Name: f.Name, Path: f.Path, Context: f.Context})
		}
		if w := strings.TrimSpace(in.Workdir); w != "" && len(in.Folders) > 0 {
			in.Folders[0].Path = w
		}
	}
	known := map[int64]bool{}
	for _, f := range existing.Folders {
		known[f.ID] = true
	}
	for _, f := range in.Folders {
		if f.ID != 0 && !known[f.ID] {
			fail(w, badRequest("unknown folder; reload the page"))
			return
		}
	}
```

After `s.st.UpdateProject(p)`, the response contains the reloaded project, with the new folders' IDs:

```go
	saved, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(id, "project", map[string]int64{"id": id})
	s.team.Kick(id)
	writeJSON(w, http.StatusOK, saved)
```

- [ ] **Step 4: `api_agents.go`**

In `agentInput` add:

```go
	FolderID *int64 `json:"folderId"` // null or missing = the project's first folder
```

In `apply`, after `a.ParentID, a.ReviewerID = ...`, add `a.FolderID = in.FolderID`. The store returns `LinkError` for a folder from another project, and `fail` already turns it into 400.

In `promptPreview`, add `FolderID *int64 `json:"folderId"`` in the input struct and `FolderID: in.FolderID` in `store.Agent{...}`.

- [ ] **Step 5: `api_open.go`**

In the input struct add `FolderID *int64 `json:"folderId"``. After decode, replace the use of `p.Workdir` with `dir`:

```go
	folder := store.HomeFolder(store.Agent{FolderID: in.FolderID}, p.Folders)
	if in.FolderID != nil && folder.ID != *in.FolderID {
		fail(w, badRequest("unknown folder"))
		return
	}
	dir := folder.Path
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		fail(w, badRequest("the folder does not exist: "+dir))
		return
	}
```

All the occurrences of `p.Workdir` in the `switch` become `dir`. Add the import `foreman/internal/store`.

- [ ] **Step 6: Run everything**

Run: `go vet ./... && go test ./...`
Expected: PASS. If an old test checks the text “the working folder does not exist”, update it to “the folder does not exist”.

- [ ] **Step 7: Commit**

```bash
git add internal/web
git commit -m "api: folders per project, folderId on the agent and at Open in"
```

---

### Task 6: UI: the project form, the agent editor, canvas, board, "Open in"

**Files:**
- Modify: `internal/web/static/js/ui.js` (agentBody)
- Modify: `internal/web/static/js/projects.js` (projectFormView: the folder editor)
- Modify: `internal/web/static/js/agent.js` (select Folder, preview)
- Modify: `internal/web/static/js/canvas.js` (the folder on the node)
- Modify: `internal/web/static/js/workspace.js` (board filter, folder at "Open in")
- Modify: `internal/web/static/app.css`

**Interfaces:**
- Consumes: `project.folders`, `agent.folderId` and the API from Task 5.
- Produces: `folderOf(project, agent)` in `ui.js`, which returns the agent's folder (or the first).

- [ ] **Step 1: `ui.js`**

In `agentBody`, add `folderId: a.folderId ?? null,` after `detached: !!a.detached,`. Without it, any save (from the editor or from a link drawn on the canvas) moves the agent to the first folder.

Also add the helper:

```js
// folderOf: the folder the agent works in (without a chosen folder: the first).
export function folderOf(project, a) {
  const folders = project.folders || [];
  return folders.find((f) => f.id === a?.folderId) || folders[0] || null;
}
```

- [ ] **Step 2: `projects.js`: the folder editor**

In `projectFormView`, delete `workdir`, `pickBtn`, `folderField` and `pickFolder`. A new project gets `folders: [{ id: 0, name: "", path: "", context: "" }]`. Add:

```js
  // folders: a project can have several parts (e.g. Client + Landing); the first is the default
  const folders = foldersEditor(p.folders?.length ? p.folders : [{ id: 0, name: "", path: "", context: "" }],
    canPick, p.agents || []);
```

(`p` is the result of `GET /api/projects/{id}`, so it contains `agents` with `folderId`.)

The new section, after `el("div", { class: "form-cols" }, ...)`, in the same `form`:

```js
    el("section", { class: "section" },
      el("div", { class: "section-head" },
        el("h2", {}, "Folders"),
        el("button", { type: "button", class: "btn small", onclick: () => folders.add() }, "+ Add folder")),
      el("p", { class: "hint" }, "A folder can be a repo or a plain folder. Each agent works and writes in its own folder and can read the others. The first folder is the default."),
      folders.el)
```

In `save`, `body` gets `folders: folders.values()` instead of `workdir: workdir.value`.

The function, at module level:

```js
// foldersEditor: the Name / Path / Context rows of the project form.
// agents: for the warning when deleting a folder that has agents.
function foldersEditor(initial, canPick, agents) {
  const box = el("div", { class: "folder-rows" });
  const rows = [];

  function add(f = { id: 0, name: "", path: "", context: "" }) {
    const name = el("input", { type: "text", value: f.name, maxlength: 40, placeholder: "e.g. Client" });
    const path = el("input", { type: "text", value: f.path,
      placeholder: rows.length ? "e.g. ~/code/probe-landing" : "empty = ~/Foreman/<project name>" });
    const context = el("textarea", { value: f.context, rows: 3, maxlength: 20000,
      placeholder: "Stack, build/test commands, conventions for this folder." });
    const pickBtn = canPick && el("button", { type: "button", class: "btn", onclick: () => pickInto(path, pickBtn) }, "Browse...");
    const r = { id: f.id || 0, name, path, context };
    r.removeBtn = el("button", { type: "button", class: "btn small danger", onclick: () => remove(r) }, "Remove folder");
    r.el = el("div", { class: "folder-row" },
      el("div", { class: "row" }, field("Name", name), field("Path", el("div", { class: "input-row" }, path, pickBtn))),
      field("Context for this folder", context),
      el("div", { class: "actions" }, el("span", { class: "grow" }), r.removeBtn));
    rows.push(r);
    draw();
    if (rows.length > 1) name.focus();
  }

  function remove(r) {
    if (rows.length === 1) return;
    const n = r.id ? agents.filter((a) => a.folderId === r.id).length : 0;
    const label = r.name.value.trim() || r.path.value.trim() || "this folder";
    if (n && !confirm(`${n === 1 ? "1 agent works" : n + " agents work"} in ${label}. They will move to the first folder. Remove it?`)) return;
    rows.splice(rows.indexOf(r), 1);
    draw();
  }

  function draw() {
    box.replaceChildren(...rows.map((r) => r.el));
    for (const r of rows) r.removeBtn.hidden = rows.length === 1;
  }

  initial.forEach((f) => add(f));
  return {
    el: box,
    add: () => add(),
    values: () => rows.map((r) => ({ id: r.id, name: r.name.value.trim(), path: r.path.value.trim(), context: r.context.value })),
  };
}

// pickInto opens the native dialog and puts the chosen path in the input.
async function pickInto(input, btn) {
  btn.disabled = true;
  btn.textContent = "Opening...";
  try {
    const r = await api("/api/pick-folder", { method: "POST" });
    if (r && r.path) input.value = r.path; // 204 = cancelled
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = "Browse...";
  }
}
```

Keep `name.focus()` at the end of `projectFormView`. The call `initial.forEach(add)` must not steal the focus: `add` focuses only the rows added after the first. This still moves the focus to the last row when loading a project with 2 folders; to avoid that, call `name.focus()` from `projectFormView` after creating the editor, as is already done at the end.

- [ ] **Step 3: `agent.js`: select Folder**

After `reviewerSelect`:

```js
  // the folder the agent works in; it appears only when the project has several
  const folders = project.folders || [];
  const folderSelect = folders.length > 1 && el("select", { value: String(a.folderId ?? folders[0].id) },
    folders.map((f) => el("option", { value: f.id }, f.name)));
  // the first folder is saved as null (= default), as in the store
  const folderValue = () => {
    if (!folderSelect) return a.folderId ?? null;
    const id = Number(folderSelect.value);
    return id === folders[0].id ? null : id;
  };
```

In the form, after the `Reports to` / `Reviewed by` row:

```js
    folderSelect && field("Folder", folderSelect, "The agent works and writes here; it can read the other folders."),
```

In `save`, add `folderId: folderValue(),` in `agentBody`'s patch. In `updatePreview`, add `folderId: folderValue(),` in the body.

- [ ] **Step 4: `canvas.js`: the folder on the node**

Import `folderOf` from `./ui.js`. In `agentNode`, the role line becomes:

```js
        svg("text", { class: "sub", x: 46, y: 40 }, shorten([a.role, (project.folders || []).length > 1 ? folderOf(project, a)?.name : ""].filter(Boolean).join(" \u00b7 "))),
```

- [ ] **Step 5: `workspace.js`: board filter and "Open in"**

1. Import `folderOf` from `./ui.js`. In `state`, add `folderFilter: null, // the id of the folder filtered on the board; null = all`.

2. After `const boardTools = ...`, add `const folderChips = el("div", { class: "folder-chips", role: "group", "aria-label": "Filter by folder" });` and put `folderChips` in `bodies.tasks`, between `editorSlot` and `board`.

3. At the start of `renderBoard`, after `const stages = p.stages || [];`:

```js
    const folders = p.folders || [];
    if (!folders.some((f) => f.id === state.folderFilter)) state.folderFilter = null;
    folderChips.hidden = folders.length < 2;
    const chip = (id, label) => el("button", {
      type: "button", class: "btn small" + (state.folderFilter === id ? " active" : ""),
      "aria-pressed": String(state.folderFilter === id),
      onclick: () => { state.folderFilter = id; renderBoard(); },
    }, label);
    folderChips.replaceChildren(chip(null, "All"), ...folders.map((f) => chip(f.id, f.name)));
    // tasks without an agent always appear; the others by the agent's folder
    const tasks = p.tasks.filter((t) => !state.folderFilter || !t.assigneeId ||
      folderOf(p, byId.get(t.assigneeId))?.id === state.folderFilter);
```

Then, in the rest of `renderBoard`, **all** the occurrences of `p.tasks` become `tasks`: the default columns, `inStage`, `loose`, “With lead” and “Done”. `count.textContent` stays on `p.done` and `p.total`.

4. “Open in”: in `buildOpenBar`, create a folder select, kept outside the function so that `renderHeader` can update it:

```js
  const openFolder = el("select", { class: "select-small", "aria-label": "Folder to open" });
```

Put it before `buildOpenBar(...)`, in `workspaceView`. In `buildOpenBar`, add `openFolder` right after `el("span", { class: "hint" }, "Open in:")`. In `renderHeader`, at the start:

```js
    const folders = p.folders || [];
    const keep = openFolder.value;
    openFolder.replaceChildren(...folders.map((f) => el("option", { value: f.id }, f.name)));
    if (folders.some((f) => String(f.id) === keep)) openFolder.value = keep;
    openFolder.hidden = folders.length < 2;
```

In `openIn`, the body becomes `{ target, editor, folderId: openFolder.hidden ? null : Number(openFolder.value) }`.

- [ ] **Step 6: CSS**

At the end of `app.css`:

```css
/* project folders */
.folder-rows { display: grid; gap: 12px; }
.folder-row { border: 1px solid var(--line); border-radius: 10px; padding: 12px; display: grid; gap: 10px; background: var(--card-2); }
.folder-chips { display: flex; gap: 6px; flex-wrap: wrap; }
```

The style for the active chip already exists: `.btn.active`, used by the `Columns` and `+ Task` buttons.

- [ ] **Step 7: Verification**

Run: `for f in internal/web/static/js/*.js; do node --check $f; done && go test ./internal/web/`
Expected: no errors. The browser verification is done in Task 9.

- [ ] **Step 8: Commit**

```bash
git add internal/web/static
git commit -m "ui: folders in the project form, folder per agent, board filter, Open in on a folder"
```

---

### Task 7: Wizard backend: several folders

**Files:**
- Modify: `internal/setup/manager.go` (Session.Workdirs, Start, args, propose, titleFor)
- Modify: `internal/setup/prompt.go` (systemPrompt, turnPrompt)
- Modify: `internal/setup/proposal.go` (ProposedFolder, Folders, Folder, ValidateProposal, CheckFolderPaths, Members)
- Modify: `internal/mcp/tools.go` (schema propose_setup)
- Modify: `internal/web/api_setup.go` (startSetup, createProjectFromSetup)
- Test: `internal/setup/manager_test.go`, `internal/setup/proposal_test.go`, `internal/web/setup_test.go`

**Interfaces:**
- Consumes: `store.Folder`, `store.FolderName`, `NewMember.Folder`, `resolveWorkdir`
- Produces:
  - `func (m *Manager) Start(workdirs []string, description, model string) (Session, error)`
  - `Session.Workdirs []string` (JSON `workdirs`), which replaces `Workdir`
  - `type ProposedFolder struct { Path, Name, Context string }`, `Proposal.Folders`, `ProposedAgent.Folder`
  - `func CheckFolderPaths(p *Proposal, workdirs []string) error`
  - `POST /api/setup` accepts `workdirs` (and `workdir`, for compatibility)

- [ ] **Step 1: Write the tests**

In `proposal_test.go` add:

```go
func TestProposalFolders(t *testing.T) {
	p := valid()
	p.Folders = []ProposedFolder{{Path: "/c/client", Name: "Client", Context: "Go"}, {Path: "/c/landing/"}}
	p.Agents[1].Folder = "landing" // the default name, case-insensitive
	if err := ValidateProposal(p, true); err != nil {
		t.Fatal(err)
	}
	if p.Folders[1].Name != "landing" {
		t.Fatalf("nume implicit: %+v", p.Folders[1])
	}
	if m := p.Members(); m[0].Folder != 0 || m[1].Folder != 1 {
		t.Fatalf("members: %+v", m)
	}
	for want, mutate := range map[string]func(p *Proposal){
		"two folders named":             func(p *Proposal) { p.Folders[1].Name = "CLIENT" },
		"does not exist in the proposal": func(p *Proposal) { p.Agents[1].Folder = "Zed" },
	} {
		q := valid()
		q.Folders = []ProposedFolder{{Path: "/c/client", Name: "Client"}, {Path: "/c/landing", Name: "Landing"}}
		mutate(q)
		if err := ValidateProposal(q, true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: am %v", want, err)
		}
	}
}

func TestCheckFolderPaths(t *testing.T) {
	two := []string{"/c/client", "/c/landing"}
	ok := &Proposal{Folders: []ProposedFolder{{Path: "/c/landing/"}, {Path: "/c/client"}}}
	if err := CheckFolderPaths(ok, two); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*Proposal{
		{},
		{Folders: []ProposedFolder{{Path: "/c/client"}}},
		{Folders: []ProposedFolder{{Path: "/c/client"}, {Path: "/c/other"}}},
		{Folders: []ProposedFolder{{Path: "/c/client"}, {Path: "/c/client"}}},
	} {
		if err := CheckFolderPaths(bad, two); err == nil {
			t.Errorf("trebuia refuzat: %+v", bad.Folders)
		}
	}
	// a single folder: folders can be missing or have its path
	if err := CheckFolderPaths(&Proposal{}, []string{"/c/a"}); err != nil {
		t.Fatal(err)
	}
	if err := CheckFolderPaths(&Proposal{Folders: []ProposedFolder{{Path: "/c/b"}}}, []string{"/c/a"}); err == nil {
		t.Fatal("calea gresita trebuia refuzata")
	}
	if err := CheckFolderPaths(&Proposal{Folders: []ProposedFolder{{Name: "Main"}}}, nil); err != nil {
		t.Fatal(err)
	}
}
```

In `manager_test.go`, update the existing calls: `m.Start(dir, ...)` becomes `m.Start([]string{dir}, ...)`, `m.Start("", ...)` becomes `m.Start(nil, ...)`, and `m.Start(filepath.Join(...), ...)` becomes `m.Start([]string{filepath.Join(...)}, ...)`. Then add:

```go
func TestManagerSeveralFolders(t *testing.T) {
	m, f := newTest(t)
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "go.mod"), []byte("module a"), 0o644)
	s, err := m.Start([]string{a, " ", b, a}, "", "sonnet") // the empty one and the duplicate are ignored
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
		t.Fatalf("fara folders trebuia refuzat: %v", err)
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
```

In `internal/web/setup_test.go` add:

```go
func TestCreateProjectFromSetupWithFolders(t *testing.T) {
	e := withSetup(t)
	client, landing := t.TempDir(), t.TempDir()
	proposal := map[string]any{
		"name": "Probe", "goal": "g", "context": "c",
		"folders": []map[string]any{{"path": client, "name": "Client", "context": "Go"}, {"path": landing, "name": "Landing"}},
		"agents": []map[string]any{
			{"name": "Ana", "role": "Lead", "model": "sonnet", "reportsTo": ""},
			{"name": "Lia", "role": "Web", "model": "haiku", "reportsTo": "Ana", "folder": "Landing"},
		},
	}
	code, raw := e.do(t, "POST", "/api/projects/setup", map[string]any{"proposal": proposal})
	var p struct{ ID int64 }
	json.Unmarshal(raw, &p)
	if code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	d := e.folders(t, p.ID)
	if len(d.Folders) != 2 || d.Folders[1].Path != landing || d.Folders[0].Context != "Go" {
		t.Fatalf("foldere: %+v", d.Folders)
	}
	var lia *int64
	for _, a := range d.Agents {
		if a.FolderID != nil {
			lia = a.FolderID
		}
	}
	if lia == nil || *lia != d.Folders[1].ID {
		t.Fatalf("Lia trebuia in Landing: %+v", d.Agents)
	}
}
```

(`e.folders` comes from `folders_test.go`, Task 5.)

- [ ] **Step 2: Confirm that it fails**

Run: `go test ./internal/setup/ ./internal/web/`
Expected: compilation error (`Start([]string...)`, `ProposedFolder`, `CheckFolderPaths`).

- [ ] **Step 3: `proposal.go`**

Add the `path/filepath` import. Types:

```go
// ProposedFolder: a project folder, with the proposed name and context.
type ProposedFolder struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Context string `json:"context"`
}
```

In `Proposal`, add `Folders []ProposedFolder `json:"folders"``, after `Rationale`. In `ProposedAgent`, add `Folder string `json:"folder"` // the folder's name; "" = the first`.

In `ValidateProposal`, after the length checks for the project (before `if len(p.Agents) == 0`):

```go
	if len(p.Folders) > maxFolders {
		return ValidationError(fmt.Sprintf("at most %d folders", maxFolders))
	}
	folderNames := map[string]bool{}
	for i := range p.Folders {
		f := &p.Folders[i]
		f.Path, f.Name, f.Context = strings.TrimSpace(f.Path), strings.TrimSpace(f.Name), strings.TrimSpace(f.Context)
		if f.Path != "" {
			f.Path = filepath.Clean(f.Path)
		}
		if f.Name == "" {
			f.Name = store.FolderName(f.Path) // without a path: "Main"
		}
		for _, err := range []error{tooLong("folder name", f.Name, 40), tooLong("context of folder "+f.Name, f.Context, 20000)} {
			if err != nil {
				return err
			}
		}
		if folderNames[strings.ToLower(f.Name)] {
			return ValidationError("two folders named " + f.Name)
		}
		folderNames[strings.ToLower(f.Name)] = true
	}
```

`const maxFolders = 6` next to `maxAgents`.

In the loop over the agents, after `a.DoneDef = ...`:

```go
		a.Folder = strings.TrimSpace(a.Folder)
		if a.Folder != "" && !folderNames[strings.ToLower(a.Folder)] {
			return ValidationError(fmt.Sprintf("the folder of %s (%s) does not exist in the proposal", a.Name, a.Folder))
		}
```

The new function:

```go
// CheckFolderPaths: the folders proposed by the analyst are exactly those chosen by
// the user (workdirs, already cleaned). With one folder or none, folders
// can be missing or have a single element, with the chosen path or without a path.
func CheckFolderPaths(p *Proposal, workdirs []string) error {
	if len(workdirs) <= 1 {
		if len(p.Folders) > 1 {
			return ValidationError("there is only one folder: put at most one entry in folders")
		}
		if len(p.Folders) == 1 && p.Folders[0].Path != "" && (len(workdirs) == 0 || filepath.Clean(p.Folders[0].Path) != workdirs[0]) {
			return ValidationError("the folder path must be " + strings.Join(workdirs, "") + " (or empty)")
		}
		return nil
	}
	list := strings.Join(workdirs, ", ")
	if len(p.Folders) != len(workdirs) {
		return ValidationError(fmt.Sprintf("put exactly these %d folders in folders: %s", len(workdirs), list))
	}
	want := map[string]bool{}
	for _, w := range workdirs {
		want[w] = true
	}
	for _, f := range p.Folders {
		path := filepath.Clean(f.Path)
		if !want[path] {
			return ValidationError("unknown or repeated folder path " + f.Path + "; use exactly: " + list)
		}
		delete(want, path) // a second occurrence of the same path is refused
	}
	return nil
}
```

In `Members()`, compute the folders' index and set `Folder`:

```go
	folderAt := map[string]int{}
	for i, f := range p.Folders {
		folderAt[strings.ToLower(f.Name)] = i
	}
```

Then, in `store.NewMember{...}`, add `Folder: folderAt[strings.ToLower(a.Folder)],`. A missing or empty name gives 0, that is the first folder.

- [ ] **Step 4: `manager.go`**

1. `Session`: `Workdir string `json:"workdir"`` becomes `Workdirs []string `json:"workdirs"``.

2. `Start(workdirs []string, description, model string)`:

```go
func (m *Manager) Start(workdirs []string, description, model string) (Session, error) {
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
	// a single empty folder says nothing about the project: without a description there is nothing to analyze
	if len(dirs) == 1 && description == "" {
		if entries, _ := os.ReadDir(dirs[0]); len(entries) == 0 {
			return Session{}, ValidationError("the folder is empty: describe what you want to do")
		}
	}
```

The rest stays as before, with `Workdirs: dirs` and `Title: titleFor(dirs, description)` in `Session`. For `cwd`: `if len(dirs) > 0 { cwd = dirs[0] } else { ... tempDir ... }`. Add the imports `fmt` and `slices`.

3. `titleFor(workdirs []string, description string)`: `if len(workdirs) > 0 { return filepath.Base(workdirs[0]) }`. The rest stays.

4. `args`: at the end, before `return`, add the other folders:

```go
	for _, dir := range s.Workdirs[min(1, len(s.Workdirs)):] {
		out = append(out, "--add-dir", dir) // the analyst reads the other folders too
	}
```

(Turn the returned literal list into a variable `out`, then `return out`.)

5. `propose`: after `ValidateProposal(&p, true)`:

```go
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok || s.Status != StatusRunning {
		return "", ErrNotFound
	}
	if err := CheckFolderPaths(&p, s.Workdirs); err != nil { // Workdirs does not change after Start
		return "", err
	}
```

Then keep the existing block, which locks again and sets `s.Proposal` and `s.Title`.

- [ ] **Step 5: `prompt.go` (setup)**

In `systemPrompt`, add after the rule about shared context:

```
- Several folders mean one product with several parts (e.g. a client app and its landing page). Then fill folders with exactly the given paths, each with a short name (e.g. Client, Landing) and its own context (stack, build/test/run commands, conventions of that folder). Propose one root lead for the whole product and, under it, one sub-lead per folder with its workers; set each agent's folder. The shared context describes the product and how the parts connect (e.g. the API between them).
- With one folder or none, you may leave folders out.
```

`turnPrompt`:

```go
func turnPrompt(s *Session) string {
	folder := "There is no folder yet: the project is new."
	switch {
	case len(s.Workdirs) == 1:
		folder = "Folder: " + s.Workdirs[0]
	case len(s.Workdirs) > 1:
		folder = "Folders (parts of the same product; you are in the first one and can read all of them):\n- " + strings.Join(s.Workdirs, "\n- ")
	}
	want := "The user did not describe anything; infer it from the code."
	if s.Description != "" {
		want = "What the user wants: " + s.Description
	}
	return folder + "\n" + want
}
```

Add the `strings` import.

- [ ] **Step 6: `mcp/tools.go`**

In `proposeSetupTool.InputSchema`, next to `"rationale"`:

```go
		"folders": map[string]any{
			"type":        "array",
			"description": "Only with several folders: exactly the given folders, each with a short name and its own context. With one folder you may omit it.",
			"items": schema([]string{"path", "name"}, map[string]any{
				"path":    str("The folder path, exactly as given"),
				"name":    str("Short name, e.g. Client or Landing"),
				"context": str("Context for this folder: stack, build/test/run commands, conventions"),
			}),
		},
```

In `items` for agents, add `"folder": str("The agent's folder (a name from folders); empty = the first folder"),`.

- [ ] **Step 7: `api_setup.go`**

`startSetup`: the input gets `Workdirs []string `json:"workdirs"``, besides `Workdir`. Before `s.wizard.Start`:

```go
	if len(in.Workdirs) == 0 && in.Workdir != "" {
		in.Workdirs = []string{in.Workdir} // the old API: a single folder
	}
	sess, err := s.wizard.Start(in.Workdirs, in.Description, in.Model)
```

`createProjectFromSetup`: replace the block `dir, err := resolveWorkdir(...)` and `p := store.Project{...}` with:

```go
	folders := in.Proposal.Folders
	if len(folders) == 0 {
		folders = []wizard.ProposedFolder{{Path: in.Workdir}} // empty = a new folder in ~/Foreman
	}
	p := store.Project{Name: in.Proposal.Name, Goal: in.Proposal.Goal, Context: in.Proposal.Context}
	seen := map[string]bool{}
	for i, f := range folders {
		hint := in.Proposal.Name
		if i > 0 {
			hint += " " + f.Name
		}
		dir, err := resolveWorkdir(f.Path, hint, s.dirs.Workspaces)
		if err != nil {
			fail(w, err)
			return
		}
		if seen[dir] {
			fail(w, badRequest("two folders with the path "+dir))
			return
		}
		seen[dir] = true
		name := f.Name
		if name == "" {
			name = store.FolderName(dir)
		}
		p.Folders = append(p.Folders, store.Folder{Name: name, Path: dir, Context: f.Context})
	}
```

The rest (`CreateProjectWithTeam(&p, in.Proposal.Members())`, the cleanup, `Dismiss`) stays unchanged.

- [ ] **Step 8: Run everything**

Run: `go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add internal/setup internal/mcp internal/web
git commit -m "wizard: several folders, teams and context per folder"
```

---

### Task 8: Wizard UI: folders at steps 1 and 3, the cards in Projects

**Files:**
- Modify: `internal/web/static/js/setup.js`
- Modify: `internal/web/static/js/projects.js` (setupCard)

**Interfaces:**
- Consumes: `POST /api/setup {workdirs, description, model}`, `session.workdirs`, `proposal.folders`, `agent.folder`

- [ ] **Step 1: the list of folders**

`form` becomes `{ workdirs: [""], description: "", model: "sonnet" }`. In `stepChoose`, replace `workdir` and `pickBtn` with a list:

```js
    const folderBox = el("div", { class: "folder-rows" });
    const inputs = [];
    const addFolder = (value = "") => {
      const input = el("input", { type: "text", value, placeholder: inputs.length ? "e.g. ~/code/probe-landing" : "e.g. ~/code/shop (optional)" });
      const pick = info.canPickFolder && el("button", { type: "button", class: "btn", onclick: async () => {
        try { const r = await api("/api/pick-folder", { method: "POST" }); if (r?.path) input.value = r.path; } catch (err) { toast(err.message); }
      } }, "Browse...");
      const row = el("div", { class: "input-row" }, input, pick);
      const del = el("button", { type: "button", class: "btn", "aria-label": "Remove folder", onclick: () => {
        inputs.splice(inputs.indexOf(input), 1); row.remove(); syncDel();
      } }, "\u00d7");
      row.append(del);
      input.del = del;
      inputs.push(input);
      folderBox.append(row);
      syncDel();
    };
    const syncDel = () => inputs.forEach((i) => { i.del.hidden = inputs.length === 1; });
    (form.workdirs.length ? form.workdirs : [""]).forEach(addFolder);
```

The field in the form:

```js
      el("div", { class: "field" },
        el("span", { class: "label" }, "Project folders"),
        folderBox,
        el("div", { class: "actions" }, el("button", { type: "button", class: "btn small", onclick: () => addFolder() }, "+ Add folder")),
        el("span", { class: "hint" }, "The folders are not modified: the AI only reads. Several folders = one project with several parts (e.g. client + landing page). Empty = new project; the folder is created at the end.")),
```

In `start`: `Object.assign(form, { workdirs: inputs.map((i) => i.value.trim()).filter(Boolean), description: ..., model: ... })`.

Delete the function `pick` from `stepChoose`: it is replaced by the per-row buttons.

- [ ] **Step 2: Reopening the session**

In the `if (id)` block, `Object.assign(form, { workdir: session.workdir, ... })` becomes `Object.assign(form, { workdirs: session.workdirs || [], description: session.description, model: session.model || form.model })`.

- [ ] **Step 3: the folders and each agent's folder**

At the start of `stepReview(p)`:

```js
    const folders = (p.folders || []).map((f) => ({
      path: f.path,
      name: el("input", { type: "text", value: f.name, maxlength: 40 }),
      context: el("textarea", { value: f.context || "", rows: 3 }),
    }));
    const many = folders.length > 1;
    const folderIndex = (name) => Math.max(0, (p.folders || []).findIndex((f) => f.name.toLowerCase() === (name || "").toLowerCase()));
```

In each agent's `r` object add:

```js
        folder: many && el("select", { value: String(folderIndex(a.folder)) },
          folders.map((f, i) => el("option", { value: i }, f.name.value))),
```

In `r.el`, the `Model / Takes` row stays. After the `Reports to / Reviewed by` row, add:

```js
        r.folder && el("div", { class: "row" }, field("Folder", r.folder)),
```

(`r.folder` is created before `r.el`: move the creation of `r.el` after `r` has all the fields, as it already is.)

When a folder's name changes, the labels in the agents' selects are updated:

```js
    folders.forEach((f, i) => f.name.addEventListener("input", () => {
      for (const r of rows) if (r.folder) r.folder.options[i].textContent = f.name.value;
      drawTree(rows.filter((x) => x.include.checked));
    }));
```

(put it after the definition of `rows`)

In `drawTree`, an agent's line gets the folder when `many`:

```js
            (many ? "  [" + folders[Number(r.folder.value)].name.value.trim() + "]" : "") +
```

(added before the `(reviewed by ...)` part). Also add `r.folder?.addEventListener("change", () => drawTree(rows.filter((x) => x.include.checked)));` in the events loop.

The folders section, in `body.replaceChildren`, between the project section and the `Team` section:

```js
      folders.length > 0 && el("section", { class: "section" },
        el("h2", {}, many ? "Folders" : "Folder"),
        folders.map((f) => el("div", { class: "folder-row" },
          el("div", { class: "row" }, field("Name", f.name), el("div", { class: "field" }, el("span", { class: "label" }, "Path"), el("code", {}, f.path || "new folder"))),
          field("Context for this folder", f.context)))),
```

In `create()`:

```js
      const agents = rows.filter((r) => r.include.checked).map((r) => ({
        ...
        folder: r.folder ? folders[Number(r.folder.value)].name.value.trim() : "",
      }));
      ...
        body: {
          setupId: session?.id, workdir: form.workdirs[0] || "",
          proposal: { ..., folders: folders.map((f) => ({ path: f.path, name: f.name.value.trim(), context: f.context.value })), agents },
        }
```

- [ ] **Step 4: `projects.js`: the analysis cards**

In `setupCard`, `s.workdir` becomes `s.workdirs?.[0]`: in `text` (`s.proposal?.goal || s.description || (s.workdirs || []).join(", ")`) and in `retry` (`body: { workdirs: s.workdirs, description: s.description, model: s.model }`).

- [ ] **Step 5: Verification**

Run: `for f in internal/web/static/js/*.js; do node --check $f; done && go test ./...`
Expected: no errors.

- [ ] **Step 6: Commit**

```bash
git add internal/web/static
git commit -m "wizard ui: several folders, context and folder per agent in the proposal"
```

---

### Task 9: End-to-end verification in the browser, CLAUDE.md

**Files:**
- Modify: `CLAUDE.md` (State)

- [ ] **Step 1: The full verification**

Run:

```bash
go vet ./... && go build -race ./... && go test ./... && \
GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```

Expected: everything passes.

- [ ] **Step 2: Test instance with a fake claude**

Build the binary in the scratchpad and start it with a temporary `HOME` and port 7789. Use a fake `claude` from the scratchpad, first in `PATH`, as in the session in which the background wizard was built:
- the script answers with `propose_setup` through MCP (`curl` to the URL from `--mcp-config`);
- the proposal contains two folders and agents with `folder`.

Do **not** stop the instance on port 7777.

- [ ] **Step 3: Screenshots through CDP**

Start headless Chrome with `--remote-debugging-port=9333` and drive it through a Node 22 script (global `WebSocket`): `Page.navigate`, `Runtime.evaluate`, `Page.captureScreenshot`. The plain screenshot with `--screenshot` hangs because of SSE. Check and read the PNGs for:

1. `#/new`: the Folders section with 2 rows; create the project and check `GET /api/projects/{id}` (2 folders).
2. The Team tab: the nodes show “Role · Client”; the agent editor has the Folder select. Change the folder, save, then drag a new link on the canvas and check through the API that `folderId` stayed. This is point 1 of the Review Focus.
3. The Tasks tab: chips “All / Client / Landing”; the filter hides the tasks of the agents in the other folder.
4. “Open in”: the folder select is visible.
5. `#/setup`: two folders, the analysis (fake claude), step 3 with Folders + a Folder select per agent, then “Create project”; the project has 2 folders and the agents in their folders.
6. An old project, with a single folder: the form and the board look as before, without chips and without a select at “Open in”.

At 1440x900 and 1000x700.

- [ ] **Step 4: CLAUDE.md**

In the “State” section, add after the line about the wizard:

```
Done (folders, spec in docs/superpowers/specs/2026-09-30-foreman-multi-folder-design.md): a project has one or more
folders (table project_folders; the first is the default). Each agent works and writes in its own folder (agents.folder_id,
NULL = the first), reads the rest through --add-dir. The wizard proposes teams and context per folder.
```

- [ ] **Step 5: Stop and commit**

Stop the test instance and the headless Chrome.

```bash
git add CLAUDE.md
git commit -m "docs: state after projects with several folders"
```
