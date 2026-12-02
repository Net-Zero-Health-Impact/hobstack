package team

import (
	"errors"
	"fmt"
	"log"
	"slices"

	"hobstack/internal/store"
)

// Sign-in cards for remote MCP servers from Library that need OAuth (spec 2026-12-02-hobstack-mcp-oauth).
// One open card per (project, server) in "Needs you"; it does not hold up the task (the agent goes on without
// the server). Cards come only from real runs, never from other Build callers (e.g. the /skills list in web).

// recordSignIns records a sign-in card for each server the run goes without, for the run's agent and task,
// and tells the project's page. Called with t.work locked.
func (t *Team) recordSignIns(projectID, agentID, taskID int64, servers []string) {
	if len(servers) == 0 {
		return
	}
	var tid *int64
	if taskID != 0 {
		tid = &taskID
	}
	recorded := false
	for _, name := range servers {
		if err := t.st.RecordMCPAuthRequest(projectID, agentID, tid, name); err != nil {
			log.Printf("project %d: sign-in card for %s: %v", projectID, name, err)
			continue
		}
		recorded = true
	}
	if recorded {
		t.emit(projectID, "access", map[string]int64{})
	}
}

// needsAuthServers: the servers reported as needs-auth in the run's init that are Library MCP items
// installed (and enabled) in the project. Those not yet marked as OAuth become OAuth. Other names
// (the user's own servers, the app's "team" server) are skipped.
func (t *Team) needsAuthServers(projectID int64, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	installs, err := t.st.EffectiveInstalls(projectID)
	if err != nil {
		log.Printf("project %d: library installs: %v", projectID, err)
		return nil
	}
	var out []string
	for _, name := range names {
		it, err := t.st.FindLibraryItem(store.KindMCP, name)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				log.Printf("library item %s: %v", name, err)
			}
			continue
		}
		installed := slices.ContainsFunc(installs, func(in store.LibraryInstall) bool {
			return in.ItemID == it.ID && in.Enabled
		})
		if !installed {
			continue
		}
		if it.Auth != store.AuthOAuth {
			if err := t.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
				log.Printf("library item %s: marking oauth: %v", name, err)
				continue
			}
		}
		out = append(out, name)
	}
	return out
}

// MCPConnected: the user signed in to the server. Closes its open sign-in cards in every project and
// tells each agent on a card that the tools are available (once per agent and task: a task note on its task,
// a chat note otherwise), then wakes the projects.
func (t *Team) MCPConnected(server string) error {
	t.work.Lock()
	reqs, err := t.st.ListOpenMCPAuthRequests(server)
	if err != nil {
		t.work.Unlock()
		return err
	}
	msg := fmt.Sprintf("%s is connected now; its tools (mcp__%s__*) are available.", server, server)
	woken := map[string]bool{}
	projects := []int64{}
	for _, r := range reqs {
		if err := t.st.DismissAccessRequest(r.ID); err != nil {
			t.work.Unlock()
			return err
		}
		if !slices.Contains(projects, r.ProjectID) {
			projects = append(projects, r.ProjectID)
		}
		key := fmt.Sprint(r.AgentID, "/", ptrVal(r.TaskID))
		if woken[key] {
			continue
		}
		woken[key] = true
		if err := t.wakeAgent(r, msg); err != nil {
			t.work.Unlock()
			return err
		}
	}
	t.work.Unlock()
	for _, pid := range projects {
		t.emit(pid, "access", map[string]int64{})
		t.Kick(pid)
	}
	return nil
}

// MCPDisconnected: the user disconnected the server. Only refreshes "Needs you" in the projects that use it;
// the cards come from the next runs that go without it.
func (t *Team) MCPDisconnected(server string) {
	it, err := t.st.FindLibraryItem(store.KindMCP, server)
	if err != nil {
		return
	}
	projects, err := t.st.ListProjects()
	if err != nil {
		log.Printf("mcp disconnected %s: projects: %v", server, err)
		return
	}
	for _, p := range projects {
		installs, err := t.st.EffectiveInstalls(p.ID)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(installs, func(in store.LibraryInstall) bool { return in.ItemID == it.ID && in.Enabled }) {
			t.emit(p.ID, "access", map[string]int64{})
		}
	}
}
