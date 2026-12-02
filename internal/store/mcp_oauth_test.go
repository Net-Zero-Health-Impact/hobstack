package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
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
	if _, err := s.GetMCPOAuth(ProjectConn(it.ID, p.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no row yet: %v", err)
	}
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	conn := time.Now().UTC().Truncate(time.Second)
	in := MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: p.ID, ClientID: "cid", ClientSecret: "sec", RedirectURI: "http://127.0.0.1:7777/cb",
		TokenEndpoint: "https://example.com/token", Resource: "https://example.com/mcp", OAuthScope: "read",
		AccessToken: "at", RefreshToken: "rt", ExpiresAt: &exp, ConnectedAt: &conn}
	if err := s.SaveMCPOAuth(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMCPOAuth(ProjectConn(it.ID, p.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got.Scope != ScopeProject || got.ScopeID != p.ID || got.ClientID != "cid" || got.ClientSecret != "sec" || got.RedirectURI != in.RedirectURI || got.TokenEndpoint != in.TokenEndpoint ||
		got.Resource != in.Resource || got.OAuthScope != "read" || got.AccessToken != "at" || got.RefreshToken != "rt" ||
		got.ExpiresAt == nil || !got.ExpiresAt.Equal(exp) || got.ConnectedAt == nil || !got.ConnectedAt.Equal(conn) {
		t.Fatalf("%+v", got)
	}
	if ok, _ := s.MCPOAuthConnected(ProjectConn(it.ID, p.ID)); !ok {
		t.Fatal("must be connected")
	}
	if err := s.ClearMCPOAuthTokens(ProjectConn(it.ID, p.ID), "revoked"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetMCPOAuth(ProjectConn(it.ID, p.ID))
	if ok, _ := s.MCPOAuthConnected(ProjectConn(it.ID, p.ID)); ok {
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
	if ok, _ := s.MCPOAuthConnected(ProjectConn(it.ID, p.ID)); !ok {
		t.Fatal("upsert must reconnect")
	}
}

func TestMCPOAuthDeletedWithItem(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: p.ID, AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLibraryItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(ProjectConn(it.ID, p.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("row must be gone: %v", err)
	}
}

// Two projects with the same item have independent rows; deleting a project removes only its row.
func TestMCPOAuthPerProject(t *testing.T) {
	s := newStore(t)
	a, _ := newProject(t, s)
	b, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: a.ID, ClientID: "ca", AccessToken: "ta", RefreshToken: "ra"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: b.ID, ClientID: "cb"}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.MCPOAuthConnected(ProjectConn(it.ID, a.ID)); !ok {
		t.Fatal("A must be connected")
	}
	if ok, _ := s.MCPOAuthConnected(ProjectConn(it.ID, b.ID)); ok {
		t.Fatal("B must not be connected")
	}
	// clearing A leaves B's registration alone
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: b.ID, ClientID: "cb", AccessToken: "tb"})
	if err := s.ClearMCPOAuthTokens(ProjectConn(it.ID, a.ID), "gone"); err != nil {
		t.Fatal(err)
	}
	gb, err := s.GetMCPOAuth(ProjectConn(it.ID, b.ID))
	if err != nil || gb.AccessToken != "tb" || gb.ClientID != "cb" || gb.LastError != "" {
		t.Fatalf("%+v %v", gb, err)
	}
	ga, _ := s.GetMCPOAuth(ProjectConn(it.ID, a.ID))
	if ga.ClientID != "ca" || ga.AccessToken != "" {
		t.Fatalf("%+v", ga)
	}
	if err := s.DeleteProject(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(ProjectConn(it.ID, a.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("A's row must go with the project: %v", err)
	}
	if _, err := s.GetMCPOAuth(ProjectConn(it.ID, b.ID)); err != nil {
		t.Fatalf("B's row must stay: %v", err)
	}
}

// MCPOAuthConnections lists the accounts used by the projects where the item is on (own row or default),
// then those projects, each with its effective status and where it comes from.
func TestMCPOAuthConnections(t *testing.T) {
	s := newStore(t)
	a, _ := newProject(t, s)
	b, _ := newProject(t, s)
	c, _ := newProject(t, s) // installed but turned off
	d, _ := newProject(t, s) // not installed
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
	// b runs on the "Work" account, a on Default
	work, _ := s.AddAccount("Work", "tok-1234567890")
	if _, err := s.SetProjectAccount(b.ID, &work.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	conn := time.Now().UTC().Truncate(time.Second)
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: a.ID, AccessToken: "ta", ConnectedAt: &conn})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: b.ID, LastError: "revoked"})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeAccount, ScopeID: work.ID, AccessToken: "tw", ConnectedAt: &conn})
	got, err := s.MCPOAuthConnections(it.ID)
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	// the accounts first (Default, then by name), each with a project on it for the API calls
	if got[0].Scope != ScopeAccount || got[0].AccountID != 0 || got[0].Name != "Default" || got[0].Connected || got[0].ProjectID != a.ID {
		t.Fatalf("Default: %+v", got[0])
	}
	if got[1].Scope != ScopeAccount || got[1].AccountID != work.ID || got[1].Name != "Work" || !got[1].Connected ||
		got[1].ConnectedAt == nil || got[1].ProjectID != b.ID {
		t.Fatalf("Work: %+v", got[1])
	}
	// a: its own connection; b: through Work (its own row is only a failed one)
	if got[2].Scope != ScopeProject || got[2].ProjectID != a.ID || got[2].ProjectName != a.Name || !got[2].Connected ||
		got[2].Via != ScopeProject || got[2].ConnectedAt == nil || got[2].AccountName != "Default" {
		t.Fatalf("a: %+v", got[2])
	}
	if got[3].ProjectID != b.ID || !got[3].Connected || got[3].Via != ScopeAccount || got[3].AccountName != "Work" ||
		got[3].AccountID != work.ID || got[3].LastError != "revoked" {
		t.Fatalf("b: %+v", got[3])
	}
	// a default item is on in every project without a turned-off row
	if err := s.SetLibraryDefault(it.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.MCPOAuthConnections(it.ID)
	if len(got) != 5 || got[4].ProjectID != d.ID || got[4].Connected || got[4].Via != "" { // c stays off
		t.Fatalf("%+v", got)
	}
}

// A project uses its own connected row, otherwise the row of its Claude account (NULL account = Default = 0).
func TestEffectiveMCPOAuth(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	k, ok, err := s.EffectiveMCPOAuth(it.ID, p.ID)
	if err != nil || ok || k != AccountConn(it.ID, 0) {
		t.Fatalf("nothing yet: %+v %v %v", k, ok, err)
	}
	// the Default account is connected
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeAccount, ScopeID: 0, AccessToken: "t0"})
	if k, ok, _ = s.EffectiveMCPOAuth(it.ID, p.ID); !ok || k != AccountConn(it.ID, 0) {
		t.Fatalf("default account: %+v %v", k, ok)
	}
	// an own row without a token does not count
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: p.ID, ClientID: "c"})
	if k, ok, _ = s.EffectiveMCPOAuth(it.ID, p.ID); !ok || k != AccountConn(it.ID, 0) {
		t.Fatalf("own row not connected: %+v %v", k, ok)
	}
	// an own connected row wins
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: p.ID, ClientID: "c", AccessToken: "tp"})
	if k, ok, _ = s.EffectiveMCPOAuth(it.ID, p.ID); !ok || k != ProjectConn(it.ID, p.ID) {
		t.Fatalf("own: %+v %v", k, ok)
	}
	// moving to another account: its row (not connected) when the project has none of its own
	s.ClearMCPOAuthTokens(ProjectConn(it.ID, p.ID), "")
	work, _ := s.AddAccount("Work", "tok-1234567890")
	s.SetProjectAccount(p.ID, &work.ID, "switched")
	if k, ok, _ = s.EffectiveMCPOAuth(it.ID, p.ID); ok || k != AccountConn(it.ID, work.ID) {
		t.Fatalf("work account: %+v %v", k, ok)
	}
	if id, err := s.ProjectAccountID(p.ID); err != nil || id != work.ID {
		t.Fatalf("account id %d %v", id, err)
	}
	if _, _, err := s.EffectiveMCPOAuth(it.ID, 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
}

// MCPOAuthUsers: the projects a connection serves. An account's: those on it with the item on and no own
// connected row; a project's: only that project.
func TestMCPOAuthUsers(t *testing.T) {
	s := newStore(t)
	a, _ := newProject(t, s) // Default, item on, no own row
	b, _ := newProject(t, s) // Default, item on, own connection
	c, _ := newProject(t, s) // Work, item on
	d, _ := newProject(t, s) // Default, item not on
	it := newOAuthItem(t, s, "atlassian")
	v := LibraryVersion{ItemID: it.ID, Version: "v1", Dir: t.TempDir()}
	s.AddLibraryVersion(&v)
	for _, p := range []Project{a, b, c} {
		s.Install(p.ID, it.ID, v.ID)
	}
	work, _ := s.AddAccount("Work", "tok-1234567890")
	s.SetProjectAccount(c.ID, &work.ID, "switched")
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: b.ID, AccessToken: "tb"})
	got, err := s.MCPOAuthUsers(AccountConn(it.ID, 0))
	if err != nil || len(got) != 1 || got[0] != a.ID {
		t.Fatalf("default users %v %v (d=%d)", got, err, d.ID)
	}
	if got, _ = s.MCPOAuthUsers(AccountConn(it.ID, work.ID)); len(got) != 1 || got[0] != c.ID {
		t.Fatalf("work users %v", got)
	}
	if got, _ = s.MCPOAuthUsers(ProjectConn(it.ID, b.ID)); len(got) != 1 || got[0] != b.ID {
		t.Fatalf("project users %v", got)
	}
}

// Migration 047 keeps the rows of 046 (one per item and project) as 'project' connections.
func TestMigration047KeepsProjectRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := migrations.ReadDir("migrations")
	for i, e := range entries[:46] {
		body, _ := migrations.ReadFile("migrations/" + e.Name())
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		db.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1))
	}
	ts := "2026-12-01T00:00:00Z"
	for _, q := range []string{
		`INSERT INTO projects (id, name, workdir, created_at) VALUES (7, 'P', '/tmp/p', '` + ts + `')`,
		`INSERT INTO library_items (id, kind, name, description, status, transport, url, created_at) VALUES (3, 'mcp', 'atlassian', '', 'published', 'remote', 'https://x/mcp', '` + ts + `')`,
		`INSERT INTO mcp_oauth (item_id, project_id, client_id, access_token, refresh_token, expires_at, connected_at, last_error)
			VALUES (3, 7, 'cid', 'at', 'rt', '` + ts + `', '` + ts + `', '')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	row, err := s.GetMCPOAuth(ProjectConn(3, 7))
	if err != nil || row.ClientID != "cid" || row.AccessToken != "at" || row.RefreshToken != "rt" || row.ExpiresAt == nil || row.ConnectedAt == nil {
		t.Fatalf("%+v %v", row, err)
	}
	if k, ok, _ := s.EffectiveMCPOAuth(3, 7); !ok || k != ProjectConn(3, 7) {
		t.Fatalf("%+v %v", k, ok)
	}
}

// Deleting a project or an account deletes its connections (there is no FK for the scope).
func TestMCPOAuthDeletedWithScope(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	q, _ := newProject(t, s)
	it := newOAuthItem(t, s, "atlassian")
	work, _ := s.AddAccount("Work", "tok-1234567890")
	other, _ := s.AddAccount("Other", "tok-0987654321")
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: p.ID, AccessToken: "tp"})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeProject, ScopeID: q.ID, AccessToken: "tq"})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeAccount, ScopeID: work.ID, AccessToken: "tw"})
	s.SaveMCPOAuth(MCPOAuth{ItemID: it.ID, Scope: ScopeAccount, ScopeID: other.ID, AccessToken: "to"})
	// a project id equal to the account id must not take the account's row with it
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(ProjectConn(it.ID, p.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("project row must go: %v", err)
	}
	if err := s.DeleteAccount(work.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMCPOAuth(AccountConn(it.ID, work.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("account row must go: %v", err)
	}
	for _, k := range []MCPOAuthKey{ProjectConn(it.ID, q.ID), AccountConn(it.ID, other.ID)} {
		if _, err := s.GetMCPOAuth(k); err != nil {
			t.Fatalf("%+v must stay: %v", k, err)
		}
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
	s.SaveMCPOAuth(MCPOAuth{ItemID: a.ID, Scope: ScopeProject, ScopeID: p.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &soon})
	s.SaveMCPOAuth(MCPOAuth{ItemID: a.ID, Scope: ScopeProject, ScopeID: p2.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &later})
	s.SaveMCPOAuth(MCPOAuth{ItemID: b.ID, Scope: ScopeProject, ScopeID: p.ID, AccessToken: "x", RefreshToken: "r", ExpiresAt: &later})
	s.SaveMCPOAuth(MCPOAuth{ItemID: c.ID, Scope: ScopeProject, ScopeID: p.ID, AccessToken: "x", ExpiresAt: &soon})
	keys, err := s.ListMCPOAuthExpiring(n.Add(5 * time.Minute))
	if err != nil || len(keys) != 1 || keys[0] != ProjectConn(a.ID, p.ID) {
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
