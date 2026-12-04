package web

import (
	"fmt"
	"net/http"
	"net/url"

	"hobstack/internal/store"
)

// atlassianSeed: the Atlassian (Jira, Confluence) MCP server, added to Library once per installation so a new user
// finds it there; enabling it in a project and signing in stay the user's choice.
const atlassianSeed = "atlassian-mcp"

var atlassianItem = mcpInstall{
	Name:        "atlassian-mcp-server",
	Description: "Connect to Atlassian Jira, Confluence, Loom, and more to search, create, and manage your work.",
	Kind:        "remote",
	URL:         "https://mcp.atlassian.com/v2/mcp",
	SkipTest:    true,
	OAuth:       true,
}

// SeedLibrary adds the startup data that is not there yet (today: the Atlassian MCP server). Each seed runs once:
// an item the user deletes afterwards is not added again. An existing server on the same host (any name or state)
// counts as done. On error nothing is marked, so the next start tries again.
func (s *Server) SeedLibrary() error {
	if s.lib == nil {
		return nil
	}
	if done, err := s.st.SeedDone(atlassianSeed); err != nil || done {
		return err
	}
	host := hostOf(atlassianItem.URL)
	items, err := s.st.ListLibraryItemsAnyStatus(store.KindMCP)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.URL != "" && hostOf(it.URL) == host {
			return s.st.MarkSeed(atlassianSeed)
		}
	}
	if _, f := s.createMCP(atlassianItem); f != nil && f.status != http.StatusConflict {
		switch {
		case f.err != nil:
			return f.err
		case f.libErr != nil:
			return f.libErr
		default:
			return fmt.Errorf("%s: %s", atlassianItem.Name, f.msg)
		}
	}
	// a 409 (another item already has the name) also counts as done: the user has their own
	return s.st.MarkSeed(atlassianSeed)
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
