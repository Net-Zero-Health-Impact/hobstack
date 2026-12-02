package team

import (
	"path/filepath"
	"strings"
	"testing"

	"hobstack/internal/library"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// installRemoteMCP: a remote MCP server published in Library and installed in the project (Library wired to
// team). With oauth = true the item signs in through OAuth and, with no mcp_oauth row, is not connected.
func installRemoteMCP(t *testing.T, f *fixture, projectID int64, name string, oauth bool) store.LibraryItem {
	t.Helper()
	if f.tm.lib == nil {
		f.tm.SetLibrary(library.New(filepath.Join(t.TempDir(), "library"), f.st))
	}
	it, err := f.st.FindLibraryItem(store.KindMCP, name)
	if err != nil {
		it = store.LibraryItem{Kind: store.KindMCP, Name: name, Description: "d", Status: store.ItemPublished,
			Transport: "remote", URL: "https://example.invalid/mcp"}
		if err := f.st.AddLibraryItem(&it); err != nil {
			t.Fatal(err)
		}
		if oauth {
			// AddLibraryItem does not save Auth
			if err := f.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
				t.Fatal(err)
			}
		}
	}
	// an item already installed in another project keeps its version
	vs, err := f.st.ListLibraryVersions(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var v store.LibraryVersion
	if len(vs) > 0 {
		v = vs[0]
	} else {
		v = store.LibraryVersion{ItemID: it.ID, Version: "1.0", Dir: t.TempDir()}
		if err := f.st.AddLibraryVersion(&v); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.Install(projectID, it.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	return it
}

// signInCards: the open mcp_auth cards of the project.
func signInCards(t *testing.T, f *fixture, projectID int64) []store.AccessRequest {
	t.Helper()
	reqs, err := f.st.ListOpenAccessRequests(projectID)
	if err != nil {
		t.Fatal(err)
	}
	out := []store.AccessRequest{}
	for _, r := range reqs {
		if r.Kind == store.AccessMCPAuth {
			out = append(out, r)
		}
	}
	return out
}

// a run whose Library build leaves an OAuth server out (nobody signed in) makes one card; later runs merge into it
func TestSignInCardFromBuild(t *testing.T) {
	f := setup(t)
	installRemoteMCP(t, f, f.p.ID, "atlas", true)

	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	cards := signInCards(t, f, f.p.ID)
	if len(cards) != 1 {
		t.Fatalf("want one card, got %+v", cards)
	}
	c := cards[0]
	if c.Detail != store.MCPAuthDetail("atlas") || c.AgentID != f.rook.ID || c.TaskID == nil || *c.TaskID != task.ID || c.Count != 1 {
		t.Fatalf("card %+v", c)
	}

	// the run ends; a second run (same task, sent back to the queue) merges into the same card
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunStopped})
	f.wantStatus(t, task.Number, store.StatusQueued)
	mustReconcile(t, f)
	cards = signInCards(t, f, f.p.ID)
	if len(cards) != 1 || cards[0].Count != 2 {
		t.Fatalf("want the same card with count 2, got %+v", cards)
	}
}

// a server reported as needs-auth in the run's init: a Library item of the project becomes oauth and gets a card;
// other names (the user's own servers, the app's "team") do nothing
func TestSignInCardFromNeedsAuth(t *testing.T) {
	f := setup(t)
	it := installRemoteMCP(t, f, f.p.ID, "srv", false) // auth unknown: Build puts it in the config

	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if cards := signInCards(t, f, f.p.ID); len(cards) != 0 {
		t.Fatalf("no card before the run reports it: %+v", cards)
	}
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, Result: "done",
		NeedsAuth: []string{"srv", "mine", "team"}})

	got, err := f.st.GetLibraryItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Auth != store.AuthOAuth {
		t.Fatalf("auth = %q, want oauth", got.Auth)
	}
	cards := signInCards(t, f, f.p.ID)
	if len(cards) != 1 || cards[0].Detail != store.MCPAuthDetail("srv") || cards[0].TaskID == nil || *cards[0].TaskID != task.ID {
		t.Fatalf("want one card for srv, got %+v", cards)
	}
}

// a Library item that is not installed in the project: needs-auth for it makes no card
func TestSignInCardNeedsAuthNotInstalled(t *testing.T) {
	f := setup(t)
	other := store.Project{Name: "Other", Workdir: t.TempDir()}
	if _, err := f.st.CreateProject(&other); err != nil {
		t.Fatal(err)
	}
	it := installRemoteMCP(t, f, other.ID, "srv", false)

	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, Result: "done", NeedsAuth: []string{"srv"}})
	if cards := signInCards(t, f, f.p.ID); len(cards) != 0 {
		t.Fatalf("no card for a server not installed here: %+v", cards)
	}
	if got, _ := f.st.GetLibraryItem(it.ID); got.Auth != "" {
		t.Fatalf("auth changed: %q", got.Auth)
	}
}

// connecting in one project closes only that project's cards and wakes its agents: a task note on its task,
// a chat note otherwise; the other project's card for the same server stays (it has its own connection)
func TestMCPConnectedOnlyThatProject(t *testing.T) {
	f := setup(t)
	other := store.Project{Name: "Other", Workdir: t.TempDir()}
	otherLead, err := f.st.CreateProject(&other)
	if err != nil {
		t.Fatal(err)
	}
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	if err := f.st.RecordMCPAuthRequest(f.p.ID, f.rook.ID, &task.ID, "atlas"); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RecordMCPAuthRequest(other.ID, otherLead.ID, nil, "atlas"); err != nil {
		t.Fatal(err)
	}
	// a card for another server stays
	if err := f.st.RecordMCPAuthRequest(f.p.ID, f.vera.ID, nil, "linear"); err != nil {
		t.Fatal(err)
	}

	it := installRemoteMCP(t, f, f.p.ID, "atlas", true)
	installRemoteMCP(t, f, other.ID, "atlas", true)
	if err := f.tm.MCPConnected(store.ProjectConn(it.ID, f.p.ID), "atlas"); err != nil {
		t.Fatal(err)
	}
	if open, _ := f.st.ListOpenMCPAuthRequests(f.p.ID, "atlas"); len(open) != 0 {
		t.Fatalf("atlas cards still open: %+v", open)
	}
	if open, _ := f.st.ListOpenMCPAuthRequests(other.ID, "atlas"); len(open) != 1 {
		t.Fatalf("the other project's atlas card was closed: %+v", open)
	}
	if open, _ := f.st.ListOpenMCPAuthRequests(f.p.ID, "linear"); len(open) != 1 {
		t.Fatalf("the linear card was closed: %+v", open)
	}
	note := "atlas is connected now; its tools (mcp__atlas__*) are available."
	msgs, _ := f.st.ListMessages(f.rook.ID)
	onTask := false
	for _, m := range msgs {
		if strings.Contains(m.Text, note) && m.TaskID != nil && *m.TaskID == task.ID {
			onTask = true
		}
	}
	if !onTask {
		t.Fatalf("Rook did not get the note on its task: %+v", msgs)
	}
	f.wantStatus(t, task.Number, store.StatusQueued)
	if f.hasMessage(otherLead.ID, note) {
		t.Fatal("the other project's lead was woken by a connection it does not have")
	}
	if f.hasMessage(f.vera.ID, note) {
		t.Fatal("Vera has no atlas card and got the note")
	}

	// connecting the other project too: its lead (a card with no task) gets the chat note
	if err := f.tm.MCPConnected(store.ProjectConn(it.ID, other.ID), "atlas"); err != nil {
		t.Fatal(err)
	}
	msgs, _ = f.st.ListMessages(otherLead.ID)
	inChat := false
	for _, m := range msgs {
		if strings.Contains(m.Text, note) && m.TaskID == nil {
			inChat = true
		}
	}
	if !inChat {
		t.Fatalf("the other project's lead did not get the chat note: %+v", msgs)
	}
}

// the card does not hold the task: a run that ends without report_done goes to review as usual
func TestSignInCardDoesNotHoldTask(t *testing.T) {
	f := setup(t)
	installRemoteMCP(t, f, f.p.ID, "atlas", true)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if len(signInCards(t, f, f.p.ID)) != 1 {
		t.Fatal("no card")
	}
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone, Result: "did what I could"})
	f.wantStatus(t, task.Number, store.StatusReview)
}

// Connecting a Claude account closes the cards and wakes the agents in the projects on that account that
// have the item and no connection of their own; not in a project with its own, nor on another account.
func TestMCPConnectedAccount(t *testing.T) {
	f := setup(t) // f.p runs on Default
	it := installRemoteMCP(t, f, f.p.ID, "atlas", true)
	own := store.Project{Name: "Own", Workdir: t.TempDir()} // Default, signed in on its own
	ownLead, _ := f.st.CreateProject(&own)
	installRemoteMCP(t, f, own.ID, "atlas", true)
	if err := f.st.SaveMCPOAuth(store.MCPOAuth{ItemID: it.ID, Scope: store.ScopeProject, ScopeID: own.ID, AccessToken: "t"}); err != nil {
		t.Fatal(err)
	}
	work := store.Project{Name: "Work", Workdir: t.TempDir()} // another account
	workLead, _ := f.st.CreateProject(&work)
	installRemoteMCP(t, f, work.ID, "atlas", true)
	acc, err := f.st.AddAccount("Work", "tok-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetProjectAccount(work.ID, &acc.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ pid, agent int64 }{{f.p.ID, f.rook.ID}, {own.ID, ownLead.ID}, {work.ID, workLead.ID}} {
		if err := f.st.RecordMCPAuthRequest(c.pid, c.agent, nil, "atlas"); err != nil {
			t.Fatal(err)
		}
	}

	if err := f.tm.MCPConnected(store.AccountConn(it.ID, 0), "atlas"); err != nil {
		t.Fatal(err)
	}
	note := "atlas is connected now; its tools (mcp__atlas__*) are available."
	if open, _ := f.st.ListOpenMCPAuthRequests(f.p.ID, "atlas"); len(open) != 0 {
		t.Fatalf("the card on the Default project stays: %+v", open)
	}
	if !f.hasMessage(f.rook.ID, note) {
		t.Fatal("Rook was not told")
	}
	if open, _ := f.st.ListOpenMCPAuthRequests(own.ID, "atlas"); len(open) != 1 || f.hasMessage(ownLead.ID, note) {
		t.Fatalf("the project with its own connection was touched: %+v", open)
	}
	if open, _ := f.st.ListOpenMCPAuthRequests(work.ID, "atlas"); len(open) != 1 || f.hasMessage(workLead.ID, note) {
		t.Fatalf("the project on another account was touched: %+v", open)
	}
}
