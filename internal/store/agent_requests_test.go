package store

import (
	"errors"
	"testing"
)

func newRequest(t *testing.T, s *Store, projectID, leadID int64, name string) AgentRequest {
	t.Helper()
	r := AgentRequest{ProjectID: projectID, LeadID: leadID, RunID: "run-1", Reason: "need QA",
		Spec: AgentSpec{Name: name, Role: "QA", Model: "sonnet", Instructions: "test it", Tools: []string{"write"}}}
	if err := s.AddAgentRequest(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCreatedByRoundTrip(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
	if err := s.CreateAgent(&a); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAgent(a.ID)
	if err != nil || got.CreatedBy == nil || *got.CreatedBy != lead.ID {
		t.Fatalf("created_by: %v %v", got.CreatedBy, err)
	}
	if lead2, _ := s.GetAgent(lead.ID); lead2.CreatedBy != nil {
		t.Fatal("the lead created with the project has no created_by")
	}
}

func TestAgentRequestLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	got, err := s.GetAgentRequest(r.ID)
	if err != nil || got.Status != AgentRequestOpen || got.Spec.Name != "Quinn" || got.Spec.Tools[0] != "write" || got.Reason != "need QA" {
		t.Fatalf("%+v %v", got, err)
	}
	if n, _ := s.CountOpenAgentRequests(p.ID); n != 1 {
		t.Fatalf("open = %d", n)
	}
	if open, _ := s.OpenAgentRequestNamed(p.ID, "quinn"); !open {
		t.Fatal("the name must be found case-insensitively")
	}
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &a); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentRequest(r.ID)
	if got.Status != AgentRequestApproved || got.AgentID == nil || *got.AgentID != a.ID || got.ClosedAt == nil {
		t.Fatalf("after approve: %+v", got)
	}
	// a second approval (double click) does not create another agent
	b := Agent{ProjectID: p.ID, Name: "Quinn2", Model: "sonnet", ParentID: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &b); !errors.Is(err, ErrConflict) {
		t.Fatalf("second approval: %v", err)
	}
	if _, err := s.FindAgentByName(p.ID, "Quinn2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("the agent from the second approval must not exist")
	}
	if list, _ := s.ListOpenAgentRequests(p.ID); len(list) != 0 {
		t.Fatalf("open: %+v", list)
	}
}

func TestApproveAgentRequestNameTaken(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	newAgent(t, s, p.ID, "Quinn", &lead.ID)
	a := Agent{ProjectID: p.ID, Name: "Quinn", Model: "sonnet", ParentID: &lead.ID}
	if err := s.ApproveAgentRequest(r.ID, &a); !errors.Is(err, ErrConflict) {
		t.Fatalf("name taken: %v", err)
	}
	if got, _ := s.GetAgentRequest(r.ID); got.Status != AgentRequestOpen {
		t.Fatal("the request stays open")
	}
}

func TestDismissAgentRequest(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	r := newRequest(t, s, p.ID, lead.ID, "Quinn")
	if err := s.DismissAgentRequest(r.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAgentRequest(r.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("second time: %v", err)
	}
	if err := s.DismissAgentRequest(9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nonexistent: %v", err)
	}
	if open, _ := s.OpenAgentRequestNamed(p.ID, "Quinn"); open {
		t.Fatal("a closed request no longer holds the name")
	}
}

func TestCountAddedBy(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	for _, name := range []string{"A1", "A2"} {
		a := Agent{ProjectID: p.ID, Name: name, Model: "sonnet", ParentID: &lead.ID, CreatedBy: &lead.ID}
		if err := s.CreateAgent(&a); err != nil {
			t.Fatal(err)
		}
	}
	manual := newAgent(t, s, p.ID, "Manual", &lead.ID) // created by the user: not counted
	newRequest(t, s, p.ID, lead.ID, "R1")
	closed := newRequest(t, s, p.ID, lead.ID, "R2")
	s.DismissAgentRequest(closed.ID)
	if n, err := s.CountAddedBy(lead.ID); err != nil || n != 3 {
		t.Fatalf("CountAddedBy = %d %v, want 3", n, err)
	}
	// a detached agent no longer counts
	a1, _ := s.FindAgentByName(p.ID, "A1")
	a1.ParentID, a1.Detached = nil, true
	if err := s.UpdateAgent(a1); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountAddedBy(lead.ID); n != 2 {
		t.Fatalf("after detach = %d, want 2", n)
	}
	// an agent moved by the user under another agent is no longer in the lead's direct team
	a2, _ := s.FindAgentByName(p.ID, "A2")
	a2.ParentID = &manual.ID
	if err := s.UpdateAgent(a2); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountAddedBy(lead.ID); n != 1 {
		t.Fatalf("after move = %d, want 1", n)
	}
}
