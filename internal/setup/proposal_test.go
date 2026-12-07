package setup

import (
	"strings"
	"testing"

	"hobstack/internal/store"
)

func valid() *Proposal {
	return &Proposal{
		Name: " Shop ", Goal: "g", Context: "c",
		Agents: []ProposedAgent{
			{Name: "Ana", Role: "Lead", Model: "sonnet", Responsibilities: "splits the work"},
			{Name: "Bob", Role: "Backend", Model: "nonexistent-model", ReportsTo: "ana", Tools: []string{"write", "write", "git"}},
		},
	}
}

func TestValidateProposalNormalizes(t *testing.T) {
	p := valid()
	if err := ValidateProposal(p, true, nil); err != nil {
		t.Fatal(err)
	}
	if p.Name != "Shop" || p.Agents[1].Model != "sonnet" || len(p.Agents[1].Tools) != 2 {
		t.Fatalf("normalization: %+v", p)
	}
	m := p.Members()
	if m[1].Parent != 0 || m[0].Parent != -1 || m[1].Reviewer != -1 {
		t.Fatalf("members: %+v", m)
	}
}

func TestValidateProposalErrors(t *testing.T) {
	cases := map[string]func(p *Proposal){
		"the link would create a cycle":  func(p *Proposal) { p.Agents[0].ReportsTo = "Bob" },
		"there is already an agent":      func(p *Proposal) { p.Agents[1].Name = "ANA" },
		"does not exist in the proposal": func(p *Proposal) { p.Agents[1].ReviewedBy = "Zed" },
		"their own reviewer":             func(p *Proposal) { p.Agents[1].ReviewedBy = "Bob" },
		"only the write, shell and git":  func(p *Proposal) { p.Agents[1].Tools = []string{"web"} },
		"project name":                   func(p *Proposal) { p.Name = "  " },
		`"You" is reserved for the user`: func(p *Proposal) { p.Agents[1].Name = "you" },
		"at least one agent":             func(p *Proposal) { p.Agents = nil },
		"at most 12 agents": func(p *Proposal) {
			for i := 0; i < 11; i++ {
				p.Agents = append(p.Agents, ProposedAgent{Name: "X" + string(rune('a'+i)), ReportsTo: "Ana"})
			}
		},
	}
	for want, mutate := range cases {
		p := valid()
		mutate(p)
		err := ValidateProposal(p, true, nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	// without strictTools, web is accepted
	p := valid()
	p.Agents[1].Tools = []string{"shell", "web"}
	if err := ValidateProposal(p, false, nil); err != nil {
		t.Fatal(err)
	}
	// the analyst may propose shell (agents that write code run their tests)
	p = valid()
	p.Agents[1].Tools = []string{"write", "shell"}
	if err := ValidateProposal(p, true, nil); err != nil {
		t.Fatal(err)
	}
}

func TestValidateProposalSingleRoot(t *testing.T) {
	p := valid()
	p.Agents = []ProposedAgent{{Name: "Solo", Role: "Dev"}}
	if err := ValidateProposal(p, true, nil); err != nil {
		t.Fatalf("a single root agent is valid: %v", err)
	}
}

// the limits are the same as in the project form, so the project created from
// the wizard can also be saved from the form
func TestValidateProposalGoalLimit(t *testing.T) {
	p := valid()
	p.Goal = strings.Repeat("x", 2001)
	if err := ValidateProposal(p, true, nil); err == nil || !strings.Contains(err.Error(), "goal") {
		t.Fatalf("got %v", err)
	}
}

func TestProposalFolders(t *testing.T) {
	p := valid()
	p.Folders = []ProposedFolder{{Path: "/c/client", Name: "Client", Context: "Go"}, {Path: "/c/landing/"}}
	p.Agents[1].Folder = "landing" // the default name, case-insensitive
	if err := ValidateProposal(p, true, nil); err != nil {
		t.Fatal(err)
	}
	if p.Folders[1].Name != "landing" {
		t.Fatalf("default name: %+v", p.Folders[1])
	}
	if m := p.Members(); m[0].Folder != 0 || m[1].Folder != 1 {
		t.Fatalf("members: %+v", m)
	}
	for want, mutate := range map[string]func(p *Proposal){
		"two folders named":              func(p *Proposal) { p.Folders[1].Name = "CLIENT" },
		"does not exist in the proposal": func(p *Proposal) { p.Agents[1].Folder = "Zed" },
	} {
		q := valid()
		q.Folders = []ProposedFolder{{Path: "/c/client", Name: "Client"}, {Path: "/c/landing", Name: "Landing"}}
		mutate(q)
		if err := ValidateProposal(q, true, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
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
			t.Errorf("should have been refused: %+v", bad.Folders)
		}
	}
	// a single folder: folders may be missing or have its own path
	if err := CheckFolderPaths(&Proposal{}, []string{"/c/a"}); err != nil {
		t.Fatal(err)
	}
	if err := CheckFolderPaths(&Proposal{Folders: []ProposedFolder{{Path: "/c/b"}}}, []string{"/c/a"}); err == nil {
		t.Fatal("the wrong path should have been refused")
	}
	if err := CheckFolderPaths(&Proposal{Folders: []ProposedFolder{{Name: "Main"}}}, nil); err != nil {
		t.Fatal(err)
	}
}

// new agents for a folder, under the existing Lead
func folderProposal() *Proposal {
	return &Proposal{Name: "Probe", Agents: []ProposedAgent{
		{Name: "Lia", Role: "Landing lead", ReportsTo: "lead"}, // existing boss, different letter case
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
		t.Fatalf("without external: %v", err)
	}
	cases := map[string]func(p *Proposal){
		// a new name identical to an existing one
		"already an agent named LEAD": func(p *Proposal) { p.Agents[0].Name = "LEAD"; p.Agents[1].ReportsTo = "LEAD" },
		// a new detached team (nobody reports to you or to an existing agent) is always a cycle
		"the link would create a cycle": func(p *Proposal) { p.Agents[0].ReportsTo = "Max" },
		// a new chain -> external boss -> not followed further (no false cycle)
		"does not exist in the proposal": func(p *Proposal) { p.Agents[0].ReportsTo = "Zed" },
	}
	for want, mutate := range cases {
		q := folderProposal()
		mutate(q)
		if err := ValidateProposal(q, true, existing); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	// a new agent may report directly to the user
	q := folderProposal()
	q.Agents[0].ReportsTo = ""
	if err := ValidateProposal(q, true, existing); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFolderProposal(t *testing.T) {
	ok := []*Proposal{{}, {Folders: []ProposedFolder{{Path: "/c/landing/"}}}, {Folders: []ProposedFolder{{Name: "Landing"}}}}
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
			t.Fatalf("should have been refused: %+v", p.Folders)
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

// The proposed effort reaches the agents; an unknown one falls back to the default, like an unknown model.
func TestValidateProposalEffort(t *testing.T) {
	p := valid()
	p.Agents[0].Effort, p.Agents[1].Effort = "high", "turbo"
	if err := ValidateProposal(p, true, nil); err != nil {
		t.Fatal(err)
	}
	if p.Agents[1].Effort != "" {
		t.Fatalf("unknown effort kept: %q", p.Agents[1].Effort)
	}
	if m := p.Members(); m[0].Agent.Effort != "high" || m[1].Agent.Effort != "" {
		t.Fatalf("members: %q %q", m[0].Agent.Effort, m[1].Agent.Effort)
	}
}
