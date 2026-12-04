package web

import (
	"testing"

	"hobstack/internal/store"
)

func seededAtlassian(t *testing.T, e *libEnv) []store.LibraryItem {
	t.Helper()
	items, err := e.st.ListLibraryItemsAnyStatus(store.KindMCP)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestSeedAtlassian(t *testing.T) {
	e := setupLib(t)
	for range 2 {
		if err := e.srv.SeedLibrary(); err != nil {
			t.Fatal(err)
		}
	}
	items := seededAtlassian(t, e)
	if len(items) != 1 {
		t.Fatalf("items: %d", len(items))
	}
	it := items[0]
	if it.Name != "atlassian-mcp-server" || it.URL != "https://mcp.atlassian.com/v2/mcp" || it.Transport != "remote" ||
		it.Auth != store.AuthOAuth || it.Status != store.ItemPublished || it.MadeBy != "You" || it.IsDefault {
		t.Fatalf("%+v", it)
	}
	if it.Description != "Connect to Atlassian Jira, Confluence, Loom, and more to search, create, and manage your work." {
		t.Fatalf("description %q", it.Description)
	}
	if ins, err := e.st.ListItemInstalls(it.ID); err != nil || len(ins) != 0 {
		t.Fatalf("installs %v %v", ins, err)
	}
}

func TestSeedAtlassianNotAfterDelete(t *testing.T) {
	e := setupLib(t)
	if err := e.srv.SeedLibrary(); err != nil {
		t.Fatal(err)
	}
	if err := e.st.DeleteLibraryItem(seededAtlassian(t, e)[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.SeedLibrary(); err != nil {
		t.Fatal(err)
	}
	if n := len(seededAtlassian(t, e)); n != 0 {
		t.Fatalf("re-added after delete: %d", n)
	}
}

func TestSeedAtlassianExisting(t *testing.T) {
	e := setupLib(t)
	own := store.LibraryItem{Kind: store.KindMCP, Name: "jira", Description: "mine", Status: store.ItemDeclined,
		Transport: "remote", URL: "https://mcp.atlassian.com/v1/sse", MadeBy: "You"}
	if err := e.st.AddLibraryItem(&own); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.SeedLibrary(); err != nil {
		t.Fatal(err)
	}
	if items := seededAtlassian(t, e); len(items) != 1 || items[0].Name != "jira" {
		t.Fatalf("%+v", items)
	}
	if done, _ := e.st.SeedDone("atlassian-mcp"); !done {
		t.Fatal("seed not marked")
	}
}

// Atlassian's own setup: a local mcp-remote proxy, the host only in the arguments
func TestSeedAtlassianExistingProxy(t *testing.T) {
	e := setupLib(t)
	own := store.LibraryItem{Kind: store.KindMCP, Name: "atlassian-local", Description: "mine", Status: store.ItemPublished,
		Transport: "local", Command: "npx", Args: []string{"-y", "mcp-remote", "https://mcp.atlassian.com/v1/sse"}, MadeBy: "You"}
	if err := e.st.AddLibraryItem(&own); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.SeedLibrary(); err != nil {
		t.Fatal(err)
	}
	if items := seededAtlassian(t, e); len(items) != 1 || items[0].Name != "atlassian-local" {
		t.Fatalf("%+v", items)
	}
}
