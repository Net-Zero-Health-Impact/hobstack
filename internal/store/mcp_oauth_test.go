package store

import (
	"errors"
	"testing"
	"time"
)

// newOAuthItem makes a remote MCP library item for the tests.
func newOAuthItem(t *testing.T, s *Store, name string) LibraryItem {
	t.Helper()
	it := LibraryItem{Kind: KindMCP, Name: name, Status: ItemPublished, Transport: "remote", URL: "https://example.com/mcp"}
	if err := s.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	return it
}

func TestMCPOAuthRoundTrip(t *testing.T) {
	s := newStore(t)
	it := newOAuthItem(t, s, "atlassian")
	if _, err := s.GetMCPOAuth(it.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no row yet: %v", err)
	}
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	conn := time.Now().UTC().Truncate(time.Second)
	in := MCPOAuth{ItemID: it.ID, ClientID: "cid", ClientSecret: "sec", RedirectURI: "http://127.0.0.1:7777/cb",
		TokenEndpoint: "https://example.com/token", Resource: "https://example.com/mcp", Scope: "read",
		AccessToken: "at", RefreshToken: "rt", ExpiresAt: &exp, ConnectedAt: &conn}
	if err := s.SaveMCPOAuth(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMCPOAuth(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientID != "cid" || got.ClientSecret != "sec" || got.RedirectURI != in.RedirectURI || got.TokenEndpoint != in.TokenEndpoint ||
		got.Resource != in.Resource || got.Scope != "read" || got.AccessToken != "at" || got.RefreshToken != "rt" ||
		got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) || got.ConnectedAt == nil || !got.ConnectedAt.Equal(conn) {
		t.Fatalf("%+v", got)
	}
	if ok, _ := s.MCPOAuthConnected(it.ID); !ok {
		t.Fatal("must be connected")
	}
	if err := s.ClearMCPOAuthTokens(it.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetMCPOAuth(it.ID)
	if ok, _ := s.MCPOAuthConnected(it.ID); ok {
		t.Fatal("must be disconnected")
	}
	if got.ClientID != "cid" || got.AccessToken != "" || got.RefreshToken != "" || got.ExpiresAt != nil || got.ConnectedAt != nil || got.LastError != "revoked" {
		t.Fatalf("%+v", got)
	}
	// saving again overwrites the whole row
	in.LastError = ""
	if err := s.SaveMCPOAuth(in); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.MCPOAuthConnected(it.ID); !ok {
		t.Fatal("upsert must reconnect")
	}
}

func TestMCPOAuthDeletedWithItem(t *testing.T) {
	s := newStore(t)
	it := newOAuthItem(t, s, "atlassian")
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLibraryItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(it.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("row must be gone: %v", err)
	}
}

func TestListMCPOAuthExpiring(t *testing.T) {
	s := newStore(t)
	a := newOAuthItem(t, s, "a")
	b := newOAuthItem(t, s, "b")
	c := newOAuthItem(t, s, "c") // expiring but no refresh token
	n := time.Now()
	soon, later := n.Add(time.Minute), n.Add(time.Hour)
	s.SaveMCPOAuth(MCPOAuth{ItemID: a.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &soon})
	s.SaveMCPOAuth(MCPOAuth{ItemID: b.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &later})
	s.SaveMCPOAuth(MCPOAuth{ItemID: c.ID, AccessToken: "x", ExpiresAt: &soon})
	ids, err := s.ListMCPOAuthExpiring(n.Add(5 * time.Minute))
	if err != nil || len(ids) != 1 || ids[0] != a.ID {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestMCPAuthRequestOnePerProject(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	p2, lead2 := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	t1 := Task{ProjectID: p.ID, Title: "a", AssigneeID: lead.ID}
	t2 := Task{ProjectID: p.ID, Title: "b", AssigneeID: w.ID}
	s.CreateTask(&t1)
	s.CreateTask(&t2)
	if err := s.RecordMCPAuthRequest(p.ID, lead.ID, &t1.ID, "atlassian"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMCPAuthRequest(p.ID, w.ID, &t2.ID, "atlassian"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMCPAuthRequest(p2.ID, lead2.ID, nil, "atlassian"); err != nil {
		t.Fatal(err)
	}
	reqs, _ := s.ListOpenAccessRequests(p.ID)
	if len(reqs) != 1 || reqs[0].Count != 2 || reqs[0].AgentID != w.ID || reqs[0].Kind != AccessMCPAuth ||
		reqs[0].TaskID == nil || *reqs[0].TaskID != t2.ID || reqs[0].Detail != MCPAuthDetail("atlassian") {
		t.Fatalf("%+v", reqs)
	}
	all, err := s.ListOpenMCPAuthRequests("atlassian")
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %v", all, err)
	}
	if other, _ := s.ListOpenMCPAuthRequests("nope"); len(other) != 0 {
		t.Fatalf("%v", other)
	}
}

func TestMCPAuthRequestDoesNotHoldTask(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	task := Task{ProjectID: p.ID, Title: "a", AssigneeID: lead.ID}
	s.CreateTask(&task)
	task.Status = StatusInProgress
	s.SaveTask(&task)
	if err := s.RecordMCPAuthRequest(p.ID, lead.ID, &task.ID, "atlassian"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.HasOpenAccessRequest(lead.ID, task.ID); ok {
		t.Fatal("a sign-in card must not hold the task")
	}
	ids, err := s.RequeueInProgress(p.ID)
	if err != nil || len(ids) != 1 || ids[0] != task.ID {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestLibraryItemAuth(t *testing.T) {
	s := newStore(t)
	it := newOAuthItem(t, s, "atlassian")
	if it, _ = s.GetLibraryItem(it.ID); it.Auth != "" {
		t.Fatalf("default auth %q", it.Auth)
	}
	if err := s.SetLibraryItemAuth(it.ID, AuthOAuth); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetLibraryItem(it.ID); got.Auth != "oauth" {
		t.Fatalf("%q", got.Auth)
	}
}
