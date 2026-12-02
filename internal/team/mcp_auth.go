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

// MCPConnected: the user signed a connection in to the server, a project's own (k.Scope "project") or a
// Claude account's (k.Scope "account"). In every project that uses that connection (the project itself; for
// an account, the projects on it that have the item and no connection of their own) it closes the open
// sign-in cards for the server and tells each agent on a card that the tools are available (once per agent
// and task: a task note on its task, a chat note otherwise), then wakes the project. The other projects keep
// their cards: their connection is still missing.
func (t *Team) MCPConnected(k store.MCPOAuthKey, server string) error {
	pids, err := t.st.MCPOAuthUsers(k)
	if err != nil {
		return err
	}
	for _, pid := range pids {
		if err := t.mcpConnectedIn(pid, server); err != nil {
			return err
		}
	}
	return nil
}

// mcpConnectedIn closes the project's sign-in cards for the server and wakes the agents on them.
func (t *Team) mcpConnectedIn(projectID int64, server string) error {
	t.work.Lock()
	reqs, err := t.st.ListOpenMCPAuthRequests(projectID, server)
	if err != nil {
		t.work.Unlock()
		return err
	}
	msg := fmt.Sprintf("%s is connected now; its tools (mcp__%s__*) are available.", server, server)
	woken := map[string]bool{}
	for _, r := range reqs {
		if err := t.st.DismissAccessRequest(r.ID); err != nil {
			t.work.Unlock()
			return err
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
	t.emit(projectID, "access", map[string]int64{})
	if len(reqs) > 0 {
		t.Kick(projectID)
	}
	return nil
}

// MCPDisconnected: a connection to the server was lost (Disconnect, a refused refresh, a final 401). Only
// refreshes "Needs you" in the projects that used it; the cards come from the next runs that go without it.
func (t *Team) MCPDisconnected(k store.MCPOAuthKey, server string) {
	pids, err := t.st.MCPOAuthUsers(k)
	if err != nil {
		log.Printf("mcp disconnected %s: %v", server, err)
		return
	}
	for _, pid := range pids {
		t.emit(pid, "access", map[string]int64{})
	}
}
