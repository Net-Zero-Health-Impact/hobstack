# AI wizard for a folder of an existing project: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** From "Project instructions", on a saved folder, the "Set up agents with AI" button starts an analyst that proposes the folder's context and a new team for it, linked under an existing agent; the user edits and presses "Add agents".

**Architecture:** We extend `internal/setup` with a "folder" mode (Session.ProjectID/FolderID, `StartFolder`, separate prompts, validation with external names). The store gets `AddAgents` (new agents in an existing project, in one transaction). Web: one route that starts the analysis and one that adds the agents. UI: the same `setup.js`, with a folder mode.

**Tech Stack:** Go, SQLite (modernc.org/sqlite), vanilla JS (embed), Claude Code CLI headless.

**Spec:** `docs/superpowers/specs/2026-09-30-foreman-folder-setup-design.md`

## Global Constraints

- `go vet ./...`, `go build -race ./...`, `go test ./...` pass after every task; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- JS: every file in `internal/web/static/js/` is checked as a module: `cp f /tmp/x.mjs && node --check /tmp/x.mjs` (`node --check` on `.js` does not catch syntax errors).
- Everything the user sees and the prompts for agents are in English; code comments in Romanian, without diacritics.
- Existing agents are never modified by this flow.
- `agents.folder_id` NULL = the project's first folder.
- Today's wizard ("New project with AI") behaves exactly as before.
- In JS, an optional field is made `cond ? el(...) : null`, not `cond && el(...)` when the value is then used with `?.` (`?.` does not protect `false`).
- Simple code, commented where it is not obvious: the author is a beginner in Go.

## Review Focus

1. **The sub-lead reports to an existing agent**: the rule "at least one agent reports to the user" must not refuse the proposal. Test in Task 1 (`TestValidateProposalExternalBoss`).
2. **A new name identical to an existing agent** (case-insensitive): refused by the analyst and at "Add agents", with nothing created. Tests in Task 1 and Task 2.
3. **An external lead in the cycle chain**: the cycle-checking loop must not follow an external name as index 0. Test in Task 1 (`TestValidateProposalExternalBoss`, new chain -> external).
4. **The first folder vs. another**: new agents in the first folder get `folder_id` NULL, in another the folder's id. Test in Task 2.
5. **Today's wizard unchanged**: the existing calls pass `nil` as external names; the existing tests in `internal/setup` and `internal/web` pass unchanged (apart from the signature).

---

### Task 1: Validating the proposal with existing agents

**Files:**
- Modify: `internal/setup/proposal.go` (ValidateProposal, CheckFolderProposal, MembersIn)
- Modify: `internal/setup/manager.go` (apelul ValidateProposal: `nil`)
- Modify: `internal/web/api_setup.go` (apelul ValidateProposal: `nil`)
- Modify: `internal/store/projects.go` (NewMember.ParentID, ReviewerID)
- Test: `internal/setup/proposal_test.go`

**Interfaces:**
- Produces:
  - `func ValidateProposal(p *Proposal, strictTools bool, external []string) error`: `external` = the names of the existing agents (written in any case); `nil` = today's wizard
  - `func CheckFolderProposal(p *Proposal, folderPath string) error`
  - `func (p *Proposal) MembersIn(team []store.Agent) []store.NewMember`
  - `store.NewMember.ParentID, ReviewerID *int64`: links to existing agents, used when `Parent`/`Reviewer` = -1

- [ ] **Step 1: The tests**

In `proposal_test.go` update the existing calls `ValidateProposal(p, true)` -> `ValidateProposal(p, true, nil)` and `ValidateProposal(p, false)` -> `ValidateProposal(p, false, nil)`. Add (import `foreman/internal/store`):

```go
// new agents for a folder, under the existing Lead
func folderProposal() *Proposal {
	return &Proposal{Name: "Probe", Agents: []ProposedAgent{
		{Name: "Lia", Role: "Landing lead", ReportsTo: "lead"}, // existing lead, different letters
		{Name: "Max", Role: "Web dev", ReportsTo: "Lia", ReviewedBy: "Vera"},
	}}
}

func TestValidateProposalExternalBoss(t *testing.T) {
	existing := []string{"Lead", "Vera"}
	p := folderProposal()
	if err := ValidateProposal(p, true, existing); err != nil {
		t.Fatal(err)
	}
	// without external names, "lead" does not exist in the proposal
	if err := ValidateProposal(folderProposal(), true, nil); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("fara external: %v", err)
	}
	cases := map[string]func(p *Proposal){
		// a new name identical to an existing one
		"already an agent named LEAD": func(p *Proposal) { p.Agents[0].Name = "LEAD"; p.Agents[1].ReportsTo = "LEAD" },
		// a new unlinked team (nobody reports to you or to an existing agent) is always a cycle
		"the link would create a cycle": func(p *Proposal) { p.Agents[0].ReportsTo = "Max" },
		// a new chain -> external lead -> it is not followed further (no false cycle)
		"does not exist in the proposal": func(p *Proposal) { p.Agents[0].ReportsTo = "Zed" },
	}
	for want, mutate := range cases {
		q := folderProposal()
		mutate(q)
		if err := ValidateProposal(q, true, existing); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: am %v", want, err)
		}
	}
	// a new agent can report directly to the user
	q := folderProposal()
	q.Agents[0].ReportsTo = ""
	if err := ValidateProposal(q, true, existing); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFolderProposal(t *testing.T) {
	ok := []*Proposal{{}, {Folders: []ProposedFolder{{Path: "/c/landing/"}}}}
	for _, p := range ok {
		if err := CheckFolderProposal(p, "/c/landing"); err != nil {
			t.Fatalf("%+v: %v", p.Folders, err)
		}
	}
	bad := []*Proposal{
		{Folders: []ProposedFolder{{Path: "/c/client"}}},
		{Folders: []ProposedFolder{{Path: "/c/landing"}, {Path: "/c/client"}}},
	}
	for _, p := range bad {
		if err := CheckFolderProposal(p, "/c/landing"); err == nil {
			t.Fatalf("trebuia refuzat: %+v", p.Folders)
		}
	}
}

func TestMembersIn(t *testing.T) {
	p := folderProposal()
	if err := ValidateProposal(p, true, []string{"Lead", "Vera"}); err != nil {
		t.Fatal(err)
	}
	team := []store.Agent{{ID: 7, Name: "Lead"}, {ID: 9, Name: "Vera"}}
	m := p.MembersIn(team)
	if m[0].Parent != -1 || m[0].ParentID == nil || *m[0].ParentID != 7 {
		t.Fatalf("Lia: %+v", m[0])
	}
	if m[1].Parent != 0 || m[1].ParentID != nil || m[1].Reviewer != -1 || m[1].ReviewerID == nil || *m[1].ReviewerID != 9 {
		t.Fatalf("Max: %+v", m[1])
	}
}
```

- [ ] **Step 2: Confirm RED**

Run: `go test ./internal/setup/`
Expected: compile error (ValidateProposal with 3 arguments, CheckFolderProposal, MembersIn, NewMember.ParentID).

- [ ] **Step 3: `store.NewMember`**

In `internal/store/projects.go`, `NewMember` becomes:

```go
type NewMember struct {
	Agent                Agent
	Parent, Reviewer     int    // index in the same list; -1 = none (or an existing agent, see below)
	Folder               int    // index in p.Folders; 0 = the first folder (saved as NULL)
	ParentID, ReviewerID *int64 // an existing agent in the project, when Parent/Reviewer = -1 (AddAgents only)
}
```

- [ ] **Step 4: `ValidateProposal`**

The new signature: `func ValidateProposal(p *Proposal, strictTools bool, external []string) error`. The function's comment gets: `external: the names of the agents that already exist in the project (folder mode); nil for a new project.`

At the start of the function:

```go
	ext := map[string]bool{} // existing agents, lowercase
	for _, n := range external {
		ext[strings.ToLower(strings.TrimSpace(n))] = true
	}
```

In the loop over the agents, after the duplicate check `if _, dup := index[key]; dup {...}`:

```go
		if ext[key] {
			return ValidationError("there is already an agent named " + a.Name + " in the project; choose another name")
		}
```

The links block is replaced with:

```go
	// the links: names from the proposal or (in folder mode) existing agents,
	// without self-links and without cycles
	roots := 0 // new agents linked to the user or to an existing agent
	for _, a := range p.Agents {
		for _, ref := range []struct{ label, name string }{{"boss", a.ReportsTo}, {"reviewer", a.ReviewedBy}} {
			if ref.name == "" {
				continue
			}
			if _, ok := index[strings.ToLower(ref.name)]; !ok && !ext[strings.ToLower(ref.name)] {
				return ValidationError(fmt.Sprintf("the %s of %s (%s) does not exist in the proposal", ref.label, a.Name, ref.name))
			}
		}
		if strings.EqualFold(a.ReportsTo, a.Name) {
			return ValidationError(a.Name + " cannot be their own boss")
		}
		if strings.EqualFold(a.ReviewedBy, a.Name) {
			return ValidationError(a.Name + " cannot be their own reviewer")
		}
		if a.ReportsTo == "" || ext[strings.ToLower(a.ReportsTo)] {
			roots++
		}
	}
	for i := range p.Agents {
		cur, steps := i, 0
		for p.Agents[cur].ReportsTo != "" {
			next, ok := index[strings.ToLower(p.Agents[cur].ReportsTo)]
			if !ok {
				break // existing lead: the chain leaves the proposal, so no cycle
			}
			cur = next
			if steps++; cur == i || steps > len(p.Agents) {
				return ValidationError("the link would create a cycle (" + p.Agents[i].Name + ")")
			}
		}
	}
	if roots == 0 {
		if len(ext) > 0 {
			return ValidationError("at least one new agent must report to the user (empty reportsTo) or to an existing agent")
		}
		return ValidationError("at least one agent must report to the user (empty reportsTo)")
	}
	return nil
```

Update the calls: `internal/setup/manager.go` (`ValidateProposal(&p, true)` -> `ValidateProposal(&p, true, nil)`; Task 3 changes it again) and `internal/web/api_setup.go` (`ValidateProposal(&in.Proposal, false)` -> `ValidateProposal(&in.Proposal, false, nil)`).

- [ ] **Step 5: `CheckFolderProposal` and `MembersIn`**

In `proposal.go`:

```go
// CheckFolderProposal: in folder mode, folders is missing or contains exactly
// the analyzed folder (folderPath, already cleaned).
func CheckFolderProposal(p *Proposal, folderPath string) error {
	if len(p.Folders) == 0 {
		return nil
	}
	if len(p.Folders) > 1 || filepath.Clean(p.Folders[0].Path) != folderPath {
		return ValidationError("put exactly this folder in folders: " + folderPath)
	}
	return nil
}

// MembersIn: like Members, but for an existing project. A lead or reviewer
// that is not in the proposal is an agent from team (ParentID/ReviewerID).
func (p *Proposal) MembersIn(team []store.Agent) []store.NewMember {
	byName := map[string]int64{}
	for _, a := range team {
		byName[strings.ToLower(a.Name)] = a.ID
	}
	out := p.Members()
	for i, a := range p.Agents {
		if id, ok := byName[strings.ToLower(a.ReportsTo)]; ok && out[i].Parent == -1 && a.ReportsTo != "" {
			out[i].ParentID = &id
		}
		if id, ok := byName[strings.ToLower(a.ReviewedBy)]; ok && out[i].Reviewer == -1 && a.ReviewedBy != "" {
			out[i].ReviewerID = &id
		}
		out[i].Folder = 0 // in folder mode, the folder comes from AddAgents
	}
	return out
}
```

- [ ] **Step 6: GREEN and everything else**

Run: `go test ./internal/setup/ && go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/setup internal/store/projects.go internal/web/api_setup.go
git commit -m "setup: proposal with existing agents (external lead, taken names, single folder)"
```

---

### Task 2: Store: new agents in an existing project

**Files:**
- Modify: `internal/store/agents.go` (AddAgents)
- Test: `internal/store/folders_test.go`

**Interfaces:**
- Consumes: `NewMember.ParentID/ReviewerID` (Task 1)
- Produces: `func (s *Store) AddAgents(projectID, folderID int64, team []NewMember, folderContext *string) ([]Agent, error)`

- [ ] **Step 1: Testele**

In `internal/store/folders_test.go`:

```go
func TestAddAgentsToExistingProject(t *testing.T) {
	s := newStore(t)
	p := Project{Name: "Probe", Folders: []Folder{{Name: "Client", Path: "/c"}, {Name: "Landing", Path: "/l"}}}
	lead, err := s.CreateProject(&p)
	if err != nil {
		t.Fatal(err)
	}
	landing := p.Folders[1]
	ctx := "Hugo site"
	agents, err := s.AddAgents(p.ID, landing.ID, []NewMember{
		{Agent: Agent{Name: "Lia", Model: "sonnet"}, Parent: -1, Reviewer: -1, ParentID: &lead.ID},
		{Agent: Agent{Name: "Max", Model: "haiku", Tools: []string{"write"}}, Parent: 0, Reviewer: -1},
	}, &ctx)
	if err != nil {
		t.Fatal(err)
	}
	lia, _ := s.GetAgent(agents[0].ID)
	max, _ := s.GetAgent(agents[1].ID)
	if lia.ParentID == nil || *lia.ParentID != lead.ID || max.ParentID == nil || *max.ParentID != lia.ID {
		t.Fatalf("legaturi: lia=%v max=%v", lia.ParentID, max.ParentID)
	}
	if lia.FolderID == nil || *lia.FolderID != landing.ID || max.FolderID == nil || *max.FolderID != landing.ID {
		t.Fatalf("foldere: %v %v", lia.FolderID, max.FolderID)
	}
	if got, _ := s.GetProject(p.ID); got.Folders[1].Context != "Hugo site" || got.Folders[0].Context != "" {
		t.Fatalf("context: %+v", got.Folders)
	}
	if l, _ := s.GetAgent(lead.ID); l.Name != "Lead" || l.ParentID != nil {
		t.Fatalf("lead-ul existent s-a schimbat: %+v", l)
	}

	// in the first folder: folder_id NULL; without context: unchanged
	more, err := s.AddAgents(p.ID, p.Folders[0].ID, []NewMember{{Agent: Agent{Name: "Cleo", Model: "sonnet"}, Parent: -1, Reviewer: -1}}, nil)
	if err != nil || more[0].FolderID != nil {
		t.Fatalf("primul folder: %v %v", err, more[0].FolderID)
	}
	if got, _ := s.GetProject(p.ID); got.Folders[1].Context != "Hugo site" {
		t.Fatal("contextul nu trebuia atins")
	}
}

func TestAddAgentsRollsBack(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	before, _ := s.ListAgents(p.ID)
	// the second name is taken ("lead"): nothing is created
	_, err := s.AddAgents(p.ID, p.Folders[0].ID, []NewMember{
		{Agent: Agent{Name: "Nou", Model: "sonnet"}, Parent: -1, Reviewer: -1, ParentID: &lead.ID},
		{Agent: Agent{Name: "lead", Model: "sonnet"}, Parent: -1, Reviewer: -1},
	}, nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("vreau ErrConflict, am %v", err)
	}
	if after, _ := s.ListAgents(p.ID); len(after) != len(before) {
		t.Fatalf("s-au creat agenti: %d -> %d", len(before), len(after))
	}

	// a lead from another project or a folder from another project: LinkError
	p2 := Project{Name: "Altul", Workdir: "/tmp/altul"}
	lead2, _ := s.CreateProject(&p2)
	var le LinkError
	if _, err := s.AddAgents(p.ID, p.Folders[0].ID, []NewMember{{Agent: Agent{Name: "X", Model: "sonnet"}, Parent: -1, Reviewer: -1, ParentID: &lead2.ID}}, nil); !errors.As(err, &le) {
		t.Fatalf("sef strain: %v", err)
	}
	if _, err := s.AddAgents(p.ID, p2.Folders[0].ID, []NewMember{{Agent: Agent{Name: "Y", Model: "sonnet"}, Parent: -1, Reviewer: -1}}, nil); !errors.As(err, &le) {
		t.Fatalf("folder strain: %v", err)
	}
}
```

- [ ] **Step 2: Confirm RED**

Run: `go test ./internal/store/`
Expected: compile error (`AddAgents`).

- [ ] **Step 3: `AddAgents`**

In `internal/store/agents.go`:

```go
// AddAgents adds a new team to an existing project, all in the folder
// folderID, in a single transaction (on any error nothing is left).
// The links: Parent/Reviewer = index in team; with -1, ParentID/ReviewerID may
// name an existing agent of the project. Existing agents are not modified.
// folderContext != nil replaces the folder's context.
// The validation (names, cycles) is done by the caller; here: ErrConflict for a taken
// name, LinkError for a folder or an agent from another project.
func (s *Store) AddAgents(projectID, folderID int64, team []NewMember, folderContext *string) ([]Agent, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var position int
	err = tx.QueryRow(`SELECT position FROM project_folders WHERE id = ? AND project_id = ?`, folderID, projectID).Scan(&position)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, LinkError("the chosen folder is not in this project")
	}
	if err != nil {
		return nil, err
	}
	var folder *int64 // the first folder = NULL, as everywhere
	if position > 0 {
		folder = &folderID
	}

	agents := make([]Agent, len(team))
	for i, m := range team {
		a := m.Agent
		a.ID, a.ProjectID, a.ParentID, a.ReviewerID, a.Detached, a.FolderID = 0, projectID, nil, nil, false, folder
		if err := insertAgent(tx, &a); err != nil {
			return nil, err
		}
		agents[i] = a
	}
	// link: index in the new team, otherwise the given existing agent (checked to be from the project)
	link := func(i int, existing *int64) (*int64, error) {
		if i >= 0 && i < len(agents) {
			id := agents[i].ID
			return &id, nil
		}
		if existing == nil {
			return nil, nil
		}
		if !inProject(tx, *existing, projectID) {
			return nil, LinkError("the chosen boss or reviewer is not in this project")
		}
		return existing, nil
	}
	for i, m := range team {
		parent, err := link(m.Parent, m.ParentID)
		if err != nil {
			return nil, err
		}
		reviewer, err := link(m.Reviewer, m.ReviewerID)
		if err != nil {
			return nil, err
		}
		agents[i].ParentID, agents[i].ReviewerID = parent, reviewer
		if _, err := tx.Exec(`UPDATE agents SET parent_id = ?, reviewer_id = ? WHERE id = ?`,
			nullPtr(parent), nullPtr(reviewer), agents[i].ID); err != nil {
			return nil, err
		}
	}
	if folderContext != nil {
		if _, err := tx.Exec(`UPDATE project_folders SET context = ? WHERE id = ?`, *folderContext, folderID); err != nil {
			return nil, err
		}
	}
	return agents, tx.Commit()
}
```

(`inProject(q queryer, ...)` already exists and `*sql.Tx` implements `QueryRow`.)

- [ ] **Step 4: GREEN**

Run: `go test ./internal/store/ && go vet ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store
git commit -m "store: AddAgents adds a new team to an existing project"
```

---

### Task 3: Setup: session in folder mode

**Files:**
- Modify: `internal/setup/manager.go` (Session, StartFolder, args, propose)
- Modify: `internal/setup/prompt.go` (folderSystemPrompt, folderTurnPrompt)
- Test: `internal/setup/manager_test.go`

**Interfaces:**
- Consumes: `ValidateProposal(p, strict, external)`, `CheckFolderProposal` (Task 1)
- Produces:
  - `Session.ProjectID, FolderID int64` (JSON `projectId`, `folderId`)
  - `type FolderInput struct { Project store.Project; Folder store.Folder; Team []store.Agent }`
  - `func (m *Manager) StartFolder(in FolderInput, description, model string) (Session, error)`

- [ ] **Step 1: Testele**

In `manager_test.go` (import `foreman/internal/store`):

```go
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
			t.Errorf("turn prompt fara %q:\n%s", want, spec.Prompt)
		}
	}
	if sys := argAfter(spec.Args, "--append-system-prompt"); !strings.Contains(sys, "EXISTING project") {
		t.Fatalf("system prompt fara modul folder")
	}

	// the proposal: an existing lead is ok; a taken name or another folder refused; the title stays
	bk := m.Wrap(innerBackend{})
	c, _ := bk.Resolve(tokenOf(t, spec))
	taken := `{"name":"Probe","agents":[{"name":"rook","role":"x","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(taken)); err == nil || !strings.Contains(err.Error(), "already an agent") {
		t.Fatalf("nume luat: %v", err)
	}
	wrongFolder := `{"name":"Probe","folders":[{"path":"` + client + `"}],"agents":[{"name":"Lia","role":"x","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(wrongFolder)); err == nil {
		t.Fatal("alt folder trebuia refuzat")
	}
	okProp := `{"name":"Probe","folders":[{"path":"` + landing + `","context":"Hugo"}],"agents":[{"name":"Lia","role":"Landing lead","reportsTo":"Lead"}]}`
	if _, err := bk.ProposeSetup(c, json.RawMessage(okProp)); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Get(s.ID); got.Title != "Probe · Landing" || got.Proposal == nil {
		t.Fatalf("%+v", got)
	}
}

func TestStartFolderValidation(t *testing.T) {
	m, _ := newTest(t)
	in, _, _ := folderInput(t)
	if _, err := m.StartFolder(in, "", "gpt-5"); err == nil {
		t.Fatal("model invalid")
	}
	in.Folder.Path = filepath.Join(in.Folder.Path, "nu-exista")
	if _, err := m.StartFolder(in, "", "sonnet"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("folder lipsa: %v", err)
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
```

- [ ] **Step 2: Confirm RED**

Run: `go test ./internal/setup/`
Expected: compile error (`StartFolder`, `FolderInput`, `ProjectID`).

- [ ] **Step 3: The session and `StartFolder`**

In `Session` add after `Model`:

```go
	ProjectID int64 `json:"projectId"` // 0 = new project; otherwise folder mode (agents for an existing folder)
	FolderID  int64 `json:"folderId"`
```

and among the private fields:

```go
	existing []string // folder mode: the names of the agents that already exist
	brief    string   // folder mode: the project and the team, for the analyst's message
```

Add the import `foreman/internal/store`. The type and the function:

```go
// FolderInput: the existing project, the analyzed folder and the current team.
type FolderInput struct {
	Project store.Project
	Folder  store.Folder
	Team    []store.Agent
}

// StartFolder starts the analyst for a folder of an existing project:
// it proposes the folder's context and new agents for it (folder mode).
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
		Status: StatusRunning, CreatedAt: time.Now(), token: randomHex(16),
		existing: existing, brief: folderBrief(in)}
	m.mu.Lock()
	m.sessions[s.ID] = s
	m.tokens[s.token] = s.ID
	m.mu.Unlock()

	args := m.args(s, model)
	for _, f := range in.Project.Folders {
		if filepath.Clean(f.Path) != dir {
			args = append(args, "--add-dir", f.Path) // the other folders: read-only
		}
	}
	spec := runner.Spec{ID: s.RunID, Key: "setup-" + s.ID, Dir: dir, Args: args, Prompt: turnPrompt(s)}
	if _, err := m.starter.Start(spec, func(o runner.Outcome) { m.finish(s.ID, o) }); err != nil {
		m.finish(s.ID, runner.Outcome{RunID: s.RunID, Status: "failed", Error: err.Error()})
		return Session{}, err
	}
	return m.snapshot(s), nil
}
```

In `args`, the system prompt depends on the mode:

```go
	system := systemPrompt
	if s.ProjectID != 0 {
		system += "\n\n" + folderSystemPrompt
	}
```

and `"--append-system-prompt", system,` in the list. (`s.Workdirs` has a single element in folder mode, so the existing `--add-dir` loop adds nothing; the other folders are added by `StartFolder`.)

- [ ] **Step 4: The prompts (`prompt.go`)**

```go
// folderSystemPrompt is added in folder mode (agents for a folder of an existing project).
const folderSystemPrompt = `Folder mode: you are adding ONE folder to an EXISTING project. The existing team is listed in the message; do not change, repeat or rename existing agents.
- Propose only new agents that work in this folder: usually one sub-lead and 1-3 workers.
- The sub-lead reports to an existing agent (usually the root lead): put its exact name in reportsTo. New names must not match existing ones.
- Put exactly this folder in folders (its path as given), with a short name and its own context (stack, build/test/run commands, conventions). If it has a CLAUDE.md, base the context on it.
- name: repeat the project name; goal and context of the project are ignored.`

// folderBrief: the project, the folders and the existing team, for the analyst's message.
func folderBrief(in FolderInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s\n", in.Project.Name)
	if g := strings.TrimSpace(in.Project.Goal); g != "" {
		fmt.Fprintf(&b, "Goal: %s\n", g)
	}
	if c := strings.TrimSpace(in.Project.Context); c != "" {
		fmt.Fprintf(&b, "Shared context:\n%s\n", c)
	}
	fmt.Fprintf(&b, "Folder to set up: %s (%s)\n", in.Folder.Name, in.Folder.Path)
	for _, f := range in.Project.Folders {
		if f.ID != in.Folder.ID {
			fmt.Fprintf(&b, "Other folder (read only): %s (%s)\n", f.Name, f.Path)
		}
	}
	names := map[int64]string{}
	for _, a := range in.Team {
		names[a.ID] = a.Name
	}
	folderName := func(a store.Agent) string { return store.HomeFolder(a, in.Project.Folders).Name }
	b.WriteString("Existing team:")
	for _, a := range in.Team {
		line := "\n- " + a.Name
		if a.Role != "" {
			line += ": " + a.Role
		}
		line += ", folder: " + folderName(a)
		if a.ParentID != nil {
			line += ", reports to " + names[*a.ParentID]
		} else if !a.Detached {
			line += ", reports to the user"
		}
		if r := strings.TrimSpace(a.Responsibilities); r != "" {
			line += ", takes: " + r
		}
		b.WriteString(line)
	}
	return b.String()
}
```

`turnPrompt` starts with folder mode:

```go
func turnPrompt(s *Session) string {
	if s.ProjectID != 0 {
		want := "The user did not describe what these agents should do; infer it from the folder."
		if s.Description != "" {
			want = "What the new agents should do: " + s.Description
		}
		return s.brief + "\n" + want
	}
	// ... the rest unchanged
```

Add the import `fmt` in `prompt.go`.

- [ ] **Step 5: `propose` in folder mode**

In `propose`, read the session before validation (under lock) and validate according to the mode:

```go
func (m *Manager) propose(id string, raw json.RawMessage) (string, error) {
	var p Proposal
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", ValidationError("the proposal is not valid JSON: " + err.Error())
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	var running, folderMode bool
	var workdirs, existing []string
	if ok {
		running, workdirs, existing, folderMode = s.Status == StatusRunning, s.Workdirs, s.existing, s.ProjectID != 0
	}
	m.mu.Unlock()
	if !ok || !running {
		return "", ErrNotFound
	}
	// Workdirs and existing do not change after start
	if err := ValidateProposal(&p, true, existing); err != nil {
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
	if s.Status != StatusRunning {
		return "", ErrNotFound
	}
	s.Proposal = &p // a new proposal replaces the old one
	if !folderMode {
		s.Title = p.Name // in folder mode the title stays "<project> · <folder>"
	}
	return "Proposal received. You are done: do nothing else.", nil
}
```

(`ValidateProposal` with `existing` nil behaves exactly as before.)

- [ ] **Step 6: GREEN**

Run: `go test -race ./internal/setup/ && go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/setup
git commit -m "setup: folder mode (StartFolder, prompts with the existing team, validation)"
```

---

### Task 4: Web: starting the analysis and "Add agents"

**Files:**
- Modify: `internal/web/api_setup.go` (startFolderSetup, addAgentsFromSetup)
- Modify: `internal/web/server.go` (rute)
- Test: `internal/web/setup_test.go`

**Interfaces:**
- Consumes: `wizard.StartFolder`, `wizard.FolderInput`, `ValidateProposal(..., external)`, `Proposal.MembersIn`, `store.AddAgents`
- Produces:
  - `POST /api/projects/{id}/folders/{fid}/setup` `{description, model}` -> 201 the session
  - `POST /api/projects/{id}/folders/{fid}/setup` `{description, model}` -> 201 the session
  - `POST /api/projects/{id}/agents/setup` `{setupId, folderId, updateContext, proposal}` -> 201 the new agents
- [ ] **Step 1: The tests**

In `internal/web/setup_test.go` (import `strconv` if missing; `itoa` exists):

```go
func TestFolderSetupFlow(t *testing.T) {
	e := withSetup(t)
	client, landing := t.TempDir(), t.TempDir()
	_, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Probe", "folders": []map[string]any{
		{"name": "Client", "path": client}, {"name": "Landing", "path": landing},
	}})
	var p store.Project
	json.Unmarshal(raw, &p)
	d := e.folders(t, p.ID)
	landingID, leadID := d.Folders[1].ID, d.Agents[0].ID

	// start
	code, raw := e.do(t, "POST", "/api/projects/"+itoa(p.ID)+"/folders/"+itoa(landingID)+"/setup", map[string]any{"description": "pricing page", "model": "haiku"})
	var s struct {
		ID        string
		ProjectID int64 `json:"projectId"`
		FolderID  int64 `json:"folderId"`
		Title     string
	}
	json.Unmarshal(raw, &s)
	if code != 201 || s.ProjectID != p.ID || s.FolderID != landingID || s.Title != "Probe · Landing" {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/projects/"+itoa(p.ID)+"/folders/99999/setup", map[string]any{"model": "haiku"}); code != 404 {
		t.Fatalf("folder necunoscut: %d", code)
	}

	// Add agents: Lia under the existing Lead, Max under Lia; the folder's context updated
	proposal := map[string]any{"name": "Probe", "folders": []map[string]any{{"path": landing, "name": "Landing", "context": "Hugo"}},
		"agents": []map[string]any{
			{"name": "Lia", "role": "Landing lead", "model": "sonnet", "reportsTo": "Lead"},
			{"name": "Max", "role": "Web dev", "model": "haiku", "reportsTo": "Lia", "tools": []string{"write", "shell"}},
		}}
	path := "/api/projects/" + itoa(p.ID) + "/agents/setup"
	code, raw = e.do(t, "POST", path, map[string]any{"setupId": s.ID, "folderId": landingID, "updateContext": true, "proposal": proposal})
	if code != 201 {
		t.Fatalf("add: %d %s", code, raw)
	}
	d = e.folders(t, p.ID)
	if len(d.Agents) != 3 || d.Folders[1].Context != "Hugo" {
		t.Fatalf("dupa add: %+v", d)
	}
	for _, a := range d.Agents[1:] {
		if a.FolderID == nil || *a.FolderID != landingID {
			t.Fatalf("agent nou in alt folder: %+v", a)
		}
	}
	lead, _ := e.st.GetAgent(leadID)
	lia, _ := e.st.FindAgentByName(p.ID, "Lia")
	if lia.ParentID == nil || *lia.ParentID != lead.ID {
		t.Fatalf("Lia sub Lead: %+v", lia.ParentID)
	}
	// the session disappears from the list
	_, raw = e.do(t, "GET", "/api/setup", nil)
	if strings.Contains(string(raw), s.ID) {
		t.Fatal("sesiunea trebuia ascunsa")
	}

	// the second time: the names are taken -> 400, nothing new
	code, _ = e.do(t, "POST", path, map[string]any{"folderId": landingID, "proposal": proposal})
	if code != 400 {
		t.Fatalf("nume luate: %d", code)
	}
	if d := e.folders(t, p.ID); len(d.Agents) != 3 {
		t.Fatalf("s-au creat agenti: %d", len(d.Agents))
	}
	// without updateContext: the context stays
	proposal["agents"] = []map[string]any{{"name": "Zed", "role": "x", "model": "haiku", "reportsTo": "Lead"}}
	proposal["folders"] = []map[string]any{{"path": landing, "context": "altceva"}}
	if code, raw := e.do(t, "POST", path, map[string]any{"folderId": landingID, "proposal": proposal}); code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	if d := e.folders(t, p.ID); d.Folders[1].Context != "Hugo" {
		t.Fatal("contextul nu trebuia schimbat")
	}
}
```

- [ ] **Step 2: Confirm RED**

Run: `go test ./internal/web/ -run FolderSetup`
Expected: FAIL (404 on the new routes).

- [ ] **Step 3: The handlers**

In `internal/web/api_setup.go`:

```go
// projectFolder loads the project and the folder {fid} from it (404 if they are missing).
func (s *Server) projectFolder(w http.ResponseWriter, r *http.Request, folderID int64) (store.Project, store.Folder, bool) {
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return store.Project{}, store.Folder{}, false
	}
	p, err := s.st.GetProject(pid)
	if err != nil {
		fail(w, err)
		return store.Project{}, store.Folder{}, false
	}
	for _, f := range p.Folders {
		if f.ID == folderID {
			return p, f, true
		}
	}
	writeErr(w, http.StatusNotFound, "the folder is not in this project; reload the page")
	return store.Project{}, store.Folder{}, false
}

// startFolderSetup: the analyst proposes agents for a folder of an existing project.
func (s *Server) startFolderSetup(w http.ResponseWriter, r *http.Request) {
	if s.wizard == nil {
		writeErr(w, http.StatusNotImplemented, "the wizard is not available")
		return
	}
	fid, err := strconv.ParseInt(r.PathValue("fid"), 10, 64)
	if err != nil {
		fail(w, badRequest("invalid folder id"))
		return
	}
	p, folder, ok := s.projectFolder(w, r, fid)
	if !ok {
		return
	}
	var in struct {
		Description string `json:"description"`
		Model       string `json:"model"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	team, err := s.st.ListAgents(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	sess, err := s.wizard.StartFolder(wizard.FolderInput{Project: p, Folder: folder, Team: team}, in.Description, in.Model)
	if err != nil {
		setupFail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

// addAgentsFromSetup adds the proposed (edited) agents to the existing project.
func (s *Server) addAgentsFromSetup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SetupID       string          `json:"setupId"`
		FolderID      int64           `json:"folderId"`
		UpdateContext bool            `json:"updateContext"`
		Proposal      wizard.Proposal `json:"proposal"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	p, folder, ok := s.projectFolder(w, r, in.FolderID)
	if !ok {
		return
	}
	team, err := s.st.ListAgents(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	names := make([]string, 0, len(team))
	for _, a := range team {
		names = append(names, a.Name)
	}
	// the user can also tick shell/web, so no strictTools
	if err := wizard.ValidateProposal(&in.Proposal, false, names); err != nil {
		setupFail(w, err)
		return
	}
	var ctx *string
	if in.UpdateContext {
		c := ""
		if len(in.Proposal.Folders) > 0 {
			c = in.Proposal.Folders[0].Context
		}
		ctx = &c
	}
	agents, err := s.st.AddAgents(p.ID, folder.ID, in.Proposal.MembersIn(team), ctx)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "an agent with this name already exists in the project")
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	if s.wizard != nil && in.SetupID != "" {
		s.wizard.Dismiss(in.SetupID) // the session may have expired; it does not matter
	}
	s.hub.Publish(p.ID, "agent", map[string]int64{"id": agents[0].ID})
	s.hub.Publish(p.ID, "project", map[string]int64{"id": p.ID})
	writeJSON(w, http.StatusCreated, agents)
}
```

Import `strconv` if missing. In `server.go`, next to the `/api/setup` routes:

```go
	mux.HandleFunc("POST /api/projects/{id}/folders/{fid}/setup", s.startFolderSetup)
	mux.HandleFunc("POST /api/projects/{id}/agents/setup", s.addAgentsFromSetup)
```

Observation: `ValidateProposal` refuses a proposal without agents ("at least one agent"), so `agents[0]` always exists.

- [ ] **Step 4: GREEN**

Run: `go test ./internal/web/ && go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/web
git commit -m "api: wizard for an existing folder and Add agents"
```

---

### Task 5: UI: the button on the folder, the wizard in folder mode, the card

**Files:**
- Modify: `internal/web/static/js/app.js` (the route)
- Modify: `internal/web/static/js/projects.js` (button on the folder, Retry on the card)
- Modify: `internal/web/static/js/setup.js` (folder mode)

**Interfaces:**
- Consumes: the routes from Task 4; `session.projectId`, `session.folderId`
- Produces: the route `#/setup/folder/<projectId>/<folderId>`

- [ ] **Step 1: The route (`app.js`)**

Before the route `#/setup`:

```js
  { pattern: /^#\/setup\/folder\/(\d+)\/(\d+)$/, view: (root, m) => setupView(root, null, { projectId: Number(m[1]), folderId: Number(m[2]) }) },
```

Update the comment with the routes: `#/setup/folder/<project>/<folder>`.

- [ ] **Step 2: The button on the folder (`projects.js`)**

`foldersEditor(initial, canPick, agents)` gets a fourth argument, `projectId` (the call from `projectFormView` sends `id`). In `add()`, for the saved rows (`f.id` non-empty and `projectId` non-empty), in the row's action bar, next to "Remove folder":

```js
    const aiBtn = f.id && projectId ? el("a", { class: "btn small", href: `#/setup/folder/${projectId}/${f.id}`,
      title: "An AI reads this folder and proposes agents for it. Save your changes first." }, "Set up agents with AI") : null;
```

and the actions row becomes `el("div", { class: "actions" }, aiBtn, el("span", { class: "grow" }), r.removeBtn)`.

- [ ] **Step 3: Retry on the card (`projects.js`, setupCard)**

In `retry`, start the analysis according to the mode:

```js
  const retry = act(async () => {
    const next = s.projectId
      ? await api(`/api/projects/${s.projectId}/folders/${s.folderId}/setup`, { method: "POST", body: { description: s.description, model: s.model } })
      : await api("/api/setup", { method: "POST", body: { workdirs: s.workdirs, description: s.description, model: s.model } });
    await api(`/api/setup/${s.id}`, { method: "DELETE" });
    location.hash = `#/setup/${next.id}`;
  });
```

The text "New project with AI · started ..." becomes `(s.projectId ? "Agents with AI" : "New project with AI") + " · started " + ...`.

- [ ] **Step 4: Folder mode in `setup.js`**

1. The signature: `export async function setupView(root, id, target)`, where `target = { projectId, folderId }` or `null`. After the session is loaded (`if (id)`), if `session.projectId`, then `target = { projectId: session.projectId, folderId: session.folderId }`. Loading the session moves before drawing the header, so that the mode is known. Keep the existing error behavior: a toast and `#/setup`.

2. In folder mode, load the project: `const project = target ? await api(`/api/projects/${target.projectId}`) : null;` and `const folder = project?.folders.find((f) => f.id === target.folderId);`. If `folder` is missing: `toast("The folder no longer exists.")` and `location.hash = "#/"`.

3. The header:

```js
  const title = target ? `Set up agents for ${folder.name}` : "New project with AI";
  root.append(
    el("header", { class: "page-head" },
      el("div", {},
        el("div", { class: "crumbs" }, el("a", { href: "#/" }, "Projects"), " / ",
          target && [el("a", { href: `#/p/${project.id}/edit` }, project.name), " / "], title),
        el("h1", {}, title),
        el("p", { class: "muted" }, target
          ? "An AI reads this folder and proposes agents for it. Your existing team is not changed."
          : "Pick a folder (or describe the project); an AI reads it and proposes the project and the team. You decide what to keep."))),
    body);
```

4. `stepChoose`: in folder mode, the form has only:
   - `field("What should these agents do?", description)`, with placeholder "e.g. build and maintain the landing page. Optional.";
   - the model;
   - Analyze.
   
   Without the folder list. The existing branch stays unchanged for a new project. Implement with `if (target) { ...; return; }` at the start of `stepChoose`, with its own `start` that does `Object.assign(form, { description, model })` and `await begin()`.

5. `begin()`:

```js
  async function begin() {
    session = target
      ? await api(`/api/projects/${target.projectId}/folders/${target.folderId}/setup`, { method: "POST", body: { description: form.description, model: form.model } })
      : await api("/api/setup", { method: "POST", body: form });
    history.replaceState(null, "", `#/setup/${session.id}`);
    stepAnalyze();
  }
```

6. `stepReview(p)` in folder mode:
   - **The project section (Name/Goal/Shared context) does not appear.** Keep `p.rationale` in a section "3. Proposal" with "Why these agents", if it exists.
   - **The folder section:** a single row, with the folder's name (text, not editable), `el("code", {}, folder.path)`, the textarea "Context for this folder" (the value `p.folders?.[0]?.context || ""`) and the checkbox:

     ```js
     const updateCtx = el("input", { type: "checkbox", checked: !folder.context.trim() });
     // ...
     el("label", { class: "check" }, updateCtx, "Update folder context")
     ```

     plus the hint "Current context is kept unless you tick this." when the folder already has context.
   - **The agents:** without the Folder select (`many` is false, `folders` in folder mode is not built from `p.folders` for the selects). **"Reports to" / "Reviewed by"** contain, after the new agents, an `optgroup` "Existing team" with `project.agents` (value = the name).
   - **The existing names** (`const existingNames = new Map(project.agents.map((a) => [a.name.toLowerCase(), a.name]))`). In `sync()`, when `r.parentName` is not a new agent but is in `existingNames`, `r.effParent` = the existing name. That means: in the climbing loop, if `boss` is not found in `byName`, check `existingNames`. The same for `r.effReviewer` with `reviewerName`. The options are built with `opts(first)` + optgroup; the select's value stays `r.effParent`.
   - **`drawTree`:** after `walk("", 1)`, for each existing lead used by the included agents (distinct `effParent` values that are in `existingNames`), add the line `"  └ " + name + "  (existing)"` and call `walk(name, 2)`.
   - **The final button:** `"Add agents"`, with `create()` in folder mode:

     ```js
     const res = await api(`/api/projects/${project.id}/agents/setup`, { method: "POST", body: {
       setupId: session?.id, folderId: folder.id, updateContext: updateCtx.checked,
       proposal: { name: project.name, goal: "", context: "", rationale: p.rationale || "",
         folders: [{ path: folder.path, name: folder.name, context: ctxArea.value }], agents },
     } });
     location.hash = `#/p/${project.id}/team`;
     ```

     `agents` are built as now, with `folder: ""`.
   - **"Back":** leads to `stepChoose` (folder mode).

   Put the branches in small functions, `reviewFolderSection()` and `createInFolder()`, so that `stepReview` stays readable. Respect the rule: optional fields are `cond ? el(...) : null`.

- [ ] **Step 5: Verification**

Run: `for f in internal/web/static/js/*.js; do cp "$f" /tmp/fchk.mjs && node --check /tmp/fchk.mjs || echo "FAIL $f"; done && go test ./internal/web/`
Expected: no FAIL, tests PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/web/static
git commit -m "ui: Set up agents with AI on a folder, wizard in folder mode, Add agents"
```

---

### Task 6: Verification in the browser and CLAUDE.md

- [ ] **Step 1:** The full verification (vet, race, test, cross-compile, `node --check` as `.mjs`).
- [ ] **Step 2:** Prepare a test instance on port 7789, with a temporary `HOME` and a fake `claude` first in `PATH`. When the turn prompt contains "Folder to set up:", the fake `claude` calls `propose_setup` with:
  - `folders:[{path:<cwd>, context:"Hugo"}]`;
  - a sub-lead with `reportsTo:"Lead"` and a worker under it.
- [ ] **Step 3:** Walk through the flow through CDP:
  1. Create a project with 2 folders. In Project instructions, the "Set up agents with AI" button appears on the saved folders and is missing on a new row.
  2. Press the button, then Analyze. Check step 3: the folder section, "Reports to" with the group "Existing team", the tree with `(existing)`.
  3. Press "Add agents". On the canvas, the new agents are under Lead and show „· Landing”; the folder's context is updated.
  4. On Projects, the card shows "Probe · Landing" and disappears after Add agents.
  5. The "New project with AI" wizard works as before.
  
  Take screenshots at 1440x900 and read them.
- [ ] **Step 4:** In CLAUDE.md, the "Status" section, add a line:

  ```
  Done (folder wizard, spec in docs/superpowers/specs/2026-09-30-foreman-folder-setup-design.md): "Set up agents with AI" on a folder of an existing project; the analyst proposes the folder's context and new agents under an existing agent, added with store.AddAgents.
  ```

  Then commit.
