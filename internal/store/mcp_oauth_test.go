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
	p, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	if _, err := s.GetMCPOAuth(it.ID, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no row yet: %v", err)
	}
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	conn := time.Now().UTC().Truncate(time.Second)
	in := MCPOAuth{ItemID: it.ID, ProjectID: p.ID, ClientID: "cid", ClientSecret: "sec", RedirectURI: "http://127.0.0.1:7777/cb",
		TokenEndpoint: "https://example.com/token", Resource: "https://example.com/mcp", Scope: "read",
		AccessToken: "at", RefreshToken: "rt", ExpiresAt: &exp, ConnectedAt: &conn}
	if err := s.SaveMCPOAuth(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMCPOAuth(it.ID, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != p.ID || got.ClientID != "cid" || got.ClientSecret != "sec" || got.RedirectURI != in.RedirectURI || got.TokenEndpoint != in.TokenEndpoint ||
		got.Resource != in.Resource || got.Scope != "read" || got.AccessToken != "at" || got.RefreshToken != "rt" ||
		got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) || got.ConnectedAt == nil || !got.ConnectedAt.Equal(conn) {
		t.Fatalf("%+v", got)
	}
	if ok, _ := s.MCPOAuthConnected(it.ID, p.ID); !ok {
		t.Fatal("must be connected")
	}
	if err := s.ClearMCPOAuthTokens(it.ID, p.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetMCPOAuth(it.ID, p.ID)
	if ok, _ := s.MCPOAuthConnected(it.ID, p.ID); ok {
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
	if ok, _ := s.MCPOAuthConnected(it.ID, p.ID); !ok {
		t.Fatal("upsert must reconnect")
	}
}

func TestMCPOAuthDeletedWithItem(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: p.ID, AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLibraryItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(it.ID, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("row must be gone: %v", err)
	}
}

// Two projects with the same item have independent rows; deleting a project removes only its row.
func TestMCPOAuthPerProject(t *testing.T) {
	s := newStore(t)
	a, _ := newProject(t, s)
	b, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: a.ID, ClientID: "ca", AccessToken: "ta", RefreshToken: "ra"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: b.ID, ClientID: "cb"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.MCPOAuthConnected(it.ID, a.ID); !ok {
		t.Fatal("A must be connected")
	}
	if ok, _ := s.MCPOAuthConnected(it.ID, b.ID); ok {
		t.Fatal("B must not be connected")
	}
	// clearing A leaves B's registration alone
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: b.ID, ClientID: "cb", AccessToken: "tb"})
	if err := s.ClearMCPOAuthTokens(it.ID, a.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	gb, err := s.GetMCPOAuth(it.ID, b.ID)
	if err != nil || gb.AccessToken != "tb" || gb.ClientID != "cb" || gb.LastError != "" {
		t.Fatalf("%+v %v", gb, err)
	}
	ga, _ := s.GetMCPOAuth(it.ID, a.ID)
	if ga.ClientID != "ca" || ga.AccessToken != "" {
		t.Fatalf("%+v", ga)
	}
	if err := s.DeleteProject(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(it.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("A's row must go with the project: %v", err)
	}
	if _, err := s.GetMCPOAuth(it.ID, b.ID); err != nil {
		t.Fatalf("B's row must stay: %v", err)
	}
}

// MCPOAuthConnections lists the projects where the item is on (own row or default), with their status.
func TestMCPOAuthConnections(t *testing.T) {
	s := newStore(t)
	a, _ := newProject(t, s)
	b, _ := newProject(t, s)
	c, _ := newProject(t, s) // installed but turned off
	newProject(t, s)         // not installed
	it := newOAuthItem(t, s, "atlassian")
	v := LibraryVersion{ItemID: it.ID, Version: "v1", Dir: t.TempDir()}
	if err := s.AddLibraryVersion(&v); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Project{a, b, c} {
		if err := s.Install(p.ID, it.ID, v.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DisableInstall(c.ID, it.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	conn := time.Now().UTC().Truncate(time.Second)
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: a.ID, AccessToken: "ta", ConnectedAt: &conn})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, ProjectID: b.ID, LastError: "revoked"})
	got, err := s.MCPOAuthConnections(it.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if got[0].ProjectID != a.ID || got[0].ProjectName != a.Name || !got[0].Connected || got[0].ConnectedAt == nil {
		t.Fatalf("%+v", got[0])
	}
	if got[1].ProjectID != b.ID || got[1].Connected || got[1].LastError != "revoked" {
		t.Fatalf("%+v", got[1])
	}
	// a default item is on in every project without a turned-off row
	if err := s.SetLibraryDefault(it.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.MCPOAuthConnections(it.ID)
	if len(got) != 3 { // a, b and the project with no install; c stays off
		t.Fatalf("%+v", got)
	}
}

func TestListMCPOAuthExpiring(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	p2, _ := newProject(t, s)
	a := newOAuthItem(t, s, "a")
	b := newOAuthItem(t, s, "b")
	c := newOAuthItem(t, s, "c") // expiring but no refresh token
	n := time.Now()
	soon, later := n.Add(time.Minute), n.Add(time.Hour)
	s.SaveMCPOAuth(MCPOAuth{ItemID: a.ID, ProjectID: p.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &soon})
	s.SaveMCPOAuth(MCPOAuth{ItemID: a.ID, ProjectID: p2.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &later})
	s.SaveMCPOAuth(MCPOAuth{ItemID: b.ID, ProjectID: p.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &later})
	s.SaveMCPOAuth(MCPOAuth{ItemID: c.ID, ProjectID: p.ID, AccessToken: "x", ExpiresAt: &soon})
	keys, err := s.ListMCPOAuthExpiring(n.Add(5 * time.Minute))
	if err != nil || len(keys) != 1 || keys[0] != (MCPOAuthKey{ItemID: a.ID, ProjectID: p.ID}) {
		t.Fatalf("%v %v", keys, err)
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
	mine, err := s.ListOpenMCPAuthRequests(p.ID, "atlassian")
	if err != nil || len(mine) != 1 || mine[0].ProjectID != p.ID {
		t.Fatalf("%v %v", mine, err)
	}
	if other, _ := s.ListOpenMCPAuthRequests(p2.ID, "atlassian"); len(other) != 1 || other[0].ProjectID != p2.ID {
		t.Fatalf("%v", other)
	}
	if other, _ := s.ListOpenMCPAuthRequests(p.ID, "nope"); len(other) != 0 {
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
