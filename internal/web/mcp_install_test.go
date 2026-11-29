package web

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"hobstack/internal/mcpregistry"
	"hobstack/internal/store"
)

// TestHelperMCPWeb is a minimal MCP server (the same as in the internal/library tests): the test restarts itself as a process.
func TestHelperMCPWeb(t *testing.T) {
	if os.Getenv("HOBSTACK_HELPER_MCP") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		json.Unmarshal(sc.Bytes(), &m)
		if m.ID == nil {
			continue
		}
		var r any = map[string]any{}
		switch m.Method {
		case "initialize":
			r = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "t", "version": "1"}}
		case "tools/list":
			tok := os.Getenv("VEH_TOKEN")
			if os.Getenv("HOBSTACK_HELPER_FAIL") == "1" { // error that repeats the secret's value
				out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": 1, "message": "rejected token " + tok}})
				fmt.Println(string(out))
				continue
			}
			tools := []any{map[string]any{"name": "list_vehicles"}, map[string]any{"name": "get_vehicle"}}
			if tok == "tok-123" { // the secret given at install reaches the probe's environment
				tools = append(tools, map[string]any{"name": "token_ok"})
			}
			r = map[string]any{"tools": tools}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": r})
		fmt.Println(string(out))
	}
	os.Exit(0)
}

// helperArgs: `env HOBSTACK_HELPER_MCP=1 <test binary> -test.run=...` starts the test server (the probe has a cleaned environment).
func helperArgs(extra ...string) []string {
	return append(append([]string{"HOBSTACK_HELPER_MCP=1"}, extra...), os.Args[0], "-test.run=^TestHelperMCPWeb$")
}

// fakeRegistry serves testdata from mcpregistry; counts the requests.
func fakeRegistry(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "mcpregistry", "testdata", "servers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
	}))
	t.Cleanup(ts.Close)
	t.Setenv("HOBSTACK_MCP_REGISTRY_URL", ts.URL)
	return ts, &n
}

type registryOut struct {
	Servers []struct {
		mcpregistry.Server
		InLibrary bool `json:"inLibrary"`
	} `json:"servers"`
	NextCursor string `json:"nextCursor"`
}

func TestRegistryProxy(t *testing.T) {
	_, n := fakeRegistry(t, http.StatusOK)
	e := setupLib(t)
	// an item with the same URL as a remote server from the registry
	it := store.LibraryItem{Kind: store.KindMCP, Name: "waystation", Description: "d", Status: store.ItemPublished,
		MadeBy: "You", Transport: "remote", URL: "https://waystation.ai/postgres/mcp"}
	if err := e.st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	code, _, raw := e.get(t, "/api/library/registry?search=postgres")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	var out registryOut
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.NextCursor == "" || len(out.Servers) == 0 {
		t.Fatalf("empty response: %s", raw)
	}
	found := map[string]bool{}
	for _, s := range out.Servers {
		found[s.Name] = s.InLibrary
	}
	if in, ok := found["ai.waystation/postgres"]; !ok || !in {
		t.Fatalf("waystation should be inLibrary: %v", found)
	}
	if found["io.github.bluwork/postgres-scout-mcp"] {
		t.Fatalf("postgres-scout is not in the library: %v", found)
	}
	if n.Load() != 1 {
		t.Fatalf("requests to the registry: %d", n.Load())
	}
}

func TestRegistryProxyUnavailable(t *testing.T) {
	fakeRegistry(t, http.StatusTooManyRequests)
	e := setupLib(t)
	code, _, raw := e.get(t, "/api/library/registry")
	if code != http.StatusBadGateway {
		t.Fatalf("%d %s", code, raw)
	}
	var out map[string]string
	json.Unmarshal(raw, &out)
	if out["error"] != "The MCP registry is slow or not reachable right now. Try again in a minute." {
		t.Fatalf("%s", raw)
	}
}

func TestLocalMCPNoValues(t *testing.T) {
	e := setupLib(t)
	home := t.TempDir()
	e.srv.home = func() (string, error) { return home, nil }
	cfg := `{"mcpServers": {
		"vehicles": {"command": "npx", "args": ["-y", "vehicles-mcp"], "env": {"VEH_TOKEN": "sup3r-s3cret-value"}},
		"remote-one": {"type": "http", "url": "https://example.com/mcp"},
		"old-one": {"command": "uvx", "args": ["old-mcp"]}
	}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	it := store.LibraryItem{Kind: store.KindMCP, Name: "vehicles-x", Description: "d", Status: store.ItemPublished,
		MadeBy: "You", Transport: "local", Command: "npx", Args: []string{"-y", "vehicles-mcp"}}
	if err := e.st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	// a declined item (hidden from Library) has the name taken: still "In library", like 409 at Install
	old := store.LibraryItem{Kind: store.KindMCP, Name: "old-one", Description: "d", Status: store.ItemDeclined,
		MadeBy: "You", Transport: "local", Command: "other"}
	if err := e.st.AddLibraryItem(&old); err != nil {
		t.Fatal(err)
	}
	code, _, raw := e.get(t, "/api/library/local-mcp")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "sup3r-s3cret-value") {
		t.Fatalf("the secret value leaked: %s", raw)
	}
	var out struct {
		Servers []struct {
			mcpregistry.LocalServer
			InLibrary bool `json:"inLibrary"`
		} `json:"servers"`
	}
	json.Unmarshal(raw, &out)
	if len(out.Servers) != 3 {
		t.Fatalf("%s", raw)
	}
	for _, s := range out.Servers {
		switch s.Name {
		case "vehicles":
			if !s.InLibrary || len(s.Env) != 1 || s.Env[0].Name != "VEH_TOKEN" {
				t.Fatalf("vehicles: %+v", s)
			}
		case "remote-one":
			if s.InLibrary {
				t.Fatalf("remote-one is not in the library")
			}
		case "old-one":
			if !s.InLibrary {
				t.Fatalf("old-one (declined) should be inLibrary")
			}
		}
	}
}

func installBody(name string, args []string) map[string]any {
	return map[string]any{"name": name, "description": "Vehicles", "kind": "local", "command": "env", "args": args,
		"secrets": []string{"VEH_TOKEN"}}
}

func TestInstallMCPProbed(t *testing.T) {
	e := setupLib(t)
	code, raw := e.do(t, "POST", "/api/library/install-mcp", installBody("vehicles", helperArgs()))
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	it, err := e.st.FindLibraryItem(store.KindMCP, "vehicles")
	if err != nil {
		t.Fatal(err)
	}
	if it.Status != store.ItemPublished || it.MadeBy != "You" || it.Transport != "local" ||
		strings.Join(it.ToolNames, ",") != "list_vehicles,get_vehicle" || strings.Join(it.Secrets, ",") != "VEH_TOKEN" {
		t.Fatalf("%+v", it)
	}
	if vs, _ := e.st.ListLibraryVersions(it.ID); len(vs) != 1 {
		t.Fatalf("versions: %v", vs)
	}
	// same name: 409
	code, raw = e.do(t, "POST", "/api/library/install-mcp", installBody("vehicles", helperArgs()))
	if code != http.StatusConflict {
		t.Fatalf("%d %s", code, raw)
	}
}

func TestInstallMCPProbeFails(t *testing.T) {
	e := setupLib(t)
	body := installBody("broken", []string{"false"})
	code, raw := e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("%d %s", code, raw)
	}
	var out struct {
		Error      string `json:"error"`
		TestFailed bool   `json:"testFailed"`
	}
	json.Unmarshal(raw, &out)
	if !out.TestFailed || out.Error == "" {
		t.Fatalf("%s", raw)
	}
	if _, err := e.st.FindLibraryItem(store.KindMCP, "broken"); err == nil {
		t.Fatal("the item should not have been created")
	}
	// Install without test
	body["skipTest"] = true
	code, raw = e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	it, err := e.st.FindLibraryItem(store.KindMCP, "broken")
	if err != nil || it.Status != store.ItemPublished || len(it.ToolNames) != 0 {
		t.Fatalf("%+v %v", it, err)
	}
}

func TestInstallMCPInProject(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	body := installBody("vehicles", helperArgs())
	body["projectId"] = p.ID
	code, raw := e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	it, _ := e.st.FindLibraryItem(store.KindMCP, "vehicles")
	ins, err := e.st.ListInstalls(p.ID)
	if err != nil || len(ins) != 1 || ins[0].ItemID != it.ID || !ins[0].Enabled {
		t.Fatalf("%+v %v", ins, err)
	}
	// nonexistent project: nothing created
	body = installBody("other", helperArgs())
	body["projectId"] = 99999
	code, _ = e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusNotFound {
		t.Fatalf("nonexistent project: %d", code)
	}
	if _, err := e.st.FindLibraryItem(store.KindMCP, "other"); err == nil {
		t.Fatal("created on a nonexistent project")
	}
}

func TestInstallMCPRemoteNoProbe(t *testing.T) {
	e := setupLib(t)
	code, raw := e.do(t, "POST", "/api/library/install-mcp", map[string]any{"name": "remote-one", "description": "R",
		"kind": "remote", "url": "https://example.com/mcp"})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	it, err := e.st.FindLibraryItem(store.KindMCP, "remote-one")
	if err != nil || it.Transport != "remote" || it.URL != "https://example.com/mcp" || it.Status != store.ItemPublished {
		t.Fatalf("%+v %v", it, err)
	}
}

func TestInstallMCPRejects(t *testing.T) {
	e := setupLib(t)
	cases := []map[string]any{
		// the redaction placeholder is not a real argument
		{"name": "hid-a", "description": "d", "kind": "local", "command": "npx", "args": []string{"--token", mcpregistry.Hidden}, "skipTest": true},
		{"name": "hid-b", "description": "d", "kind": "remote", "url": "https://x.com/mcp?key=" + mcpregistry.Hidden, "skipTest": true},
		{"name": "hid-c", "description": "d", "kind": "local", "command": mcpregistry.Hidden, "skipTest": true},
		// validation from library
		{"name": "Bad Name", "description": "d", "kind": "local", "command": "npx", "skipTest": true},
		{"name": "no-cmd", "description": "d", "kind": "local", "skipTest": true},
		{"name": "bad-secret", "description": "d", "kind": "local", "command": "npx", "secrets": []string{"PATH"}, "skipTest": true},
		// ${DIR} makes sense only for agent proposals (their files)
		{"name": "dir-a", "description": "d", "kind": "local", "command": "node", "args": []string{"${DIR}/x.js"}, "skipTest": true},
		{"name": "dir-b", "description": "d", "kind": "local", "command": "${DIR}/run", "skipTest": true},
		{"name": "dir-c", "description": "d", "kind": "remote", "url": "https://x.com/${DIR}", "skipTest": true},
		// secret values without a project / for an undeclared name / invalid
		{"name": "sv-a", "description": "d", "kind": "local", "command": "npx", "secrets": []string{"VEH_TOKEN"}, "secretValues": map[string]string{"VEH_TOKEN": "x"}, "skipTest": true},
		// kind not matching the fields
		{"name": "mixed", "description": "d", "kind": "local", "url": "https://x.com/mcp", "skipTest": true},
		{"name": "mixed-b", "description": "d", "kind": "remote", "command": "npx", "skipTest": true},
	}
	for _, c := range cases {
		code, raw := e.do(t, "POST", "/api/library/install-mcp", c)
		if code != http.StatusBadRequest {
			t.Fatalf("%v: %d %s", c["name"], code, raw)
		}
	}
	p := e.project(t)
	for _, sv := range []map[string]string{{"OTHER_KEY": "x"}, {"VEH_TOKEN": "a\x00b"}, {"VEH_TOKEN": strings.Repeat("x", maxSecretLen+1)}, {"PATH": "x"}} {
		body := installBody("sv-b", helperArgs())
		body["projectId"], body["secretValues"], body["skipTest"] = p.ID, sv, true
		if code, raw := e.do(t, "POST", "/api/library/install-mcp", body); code != http.StatusBadRequest {
			t.Fatalf("%v: %d %s", sv, code, raw)
		}
	}
	items, _ := e.st.ListLibraryItemsAnyStatus(store.KindMCP)
	if len(items) != 0 {
		t.Fatalf("create: %+v", items)
	}
}

func TestInstallMCPSecretValues(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	body := installBody("vehicles", helperArgs())
	body["projectId"], body["secretValues"] = p.ID, map[string]string{"VEH_TOKEN": "tok-123"}
	code, raw := e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "tok-123") {
		t.Fatalf("the secret value in the response: %s", raw)
	}
	it, _ := e.st.FindLibraryItem(store.KindMCP, "vehicles")
	if !slices.Contains(it.ToolNames, "token_ok") {
		t.Fatalf("the probe did not get the secret: %v", it.ToolNames)
	}
	sec, _ := e.st.Secrets(p.ID, it.ID)
	if sec["VEH_TOKEN"] != "tok-123" {
		t.Fatalf("secret not saved: %v", sec)
	}
	ins, _ := e.st.ListInstalls(p.ID)
	if len(ins) != 1 || !ins[0].Enabled {
		t.Fatalf("%+v", ins)
	}
}

func TestInstallMCPSecretNotInProbeError(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	body := installBody("vehicles", helperArgs("HOBSTACK_HELPER_FAIL=1"))
	body["projectId"], body["secretValues"] = p.ID, map[string]string{"VEH_TOKEN": "tok-123"}
	code, raw := e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("%d %s", code, raw)
	}
	if strings.Contains(string(raw), "tok-123") || !strings.Contains(string(raw), "rejected token") {
		t.Fatalf("response: %s", raw)
	}
	if items, _ := e.st.ListLibraryItemsAnyStatus(store.KindMCP); len(items) != 0 {
		t.Fatalf("creat: %+v", items)
	}
}

func TestInstallMCPProjectInstallFailsUndoes(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	orig := installWithSecrets
	installWithSecrets = func(*store.Store, int64, int64, int64, map[string]string) error { return errors.New("disk full") }
	t.Cleanup(func() { installWithSecrets = orig })
	body := installBody("vehicles", helperArgs())
	body["projectId"], body["secretValues"] = p.ID, map[string]string{"VEH_TOKEN": "tok-123"}
	code, raw := e.do(t, "POST", "/api/library/install-mcp", body)
	if code != http.StatusInternalServerError {
		t.Fatalf("%d %s", code, raw)
	}
	if items, _ := e.st.ListLibraryItemsAnyStatus(store.KindMCP); len(items) != 0 {
		t.Fatalf("item left: %+v", items)
	}
	if ents, _ := os.ReadDir(filepath.Join(e.lib.Root, "items")); len(ents) != 0 {
		t.Fatalf("folder left: %v", ents)
	}
	// the retry works (the name was not left taken)
	installWithSecrets = orig
	if code, raw := e.do(t, "POST", "/api/library/install-mcp", body); code != http.StatusCreated {
		t.Fatalf("retry: %d %s", code, raw)
	}
}

// TestInstallMCPRegistryOptionalEnv: from the registry only the required variables become secrets (stored); a server
// installed with the secrets marked stored and only the value of the required one reaches --mcp-config for the project.
// If the optional one were also a secret, the lack of its value would stop the server for the agents.
func TestInstallMCPRegistryOptionalEnv(t *testing.T) {
	body := `{"servers":[{"server":{"name":"io.github.x/vehicles","title":"Vehicles","description":"V","version":"1.0.0",
		"packages":[{"registryType":"npm","identifier":"vehicles-mcp","version":"1.0.0","transport":{"type":"stdio"},
		"environmentVariables":[{"name":"VEH_TOKEN","isRequired":true,"isSecret":true},{"name":"VEH_DEBUG"}]}]},
		"_meta":{"io.modelcontextprotocol.registry/official":{"status":"active","isLatest":true}}}],"metadata":{"count":1}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	t.Setenv("HOBSTACK_MCP_REGISTRY_URL", ts.URL)
	e := setupLib(t)
	p := e.project(t)

	code, _, raw := e.get(t, "/api/library/registry?search=vehicles")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	var out registryOut
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Servers) != 1 {
		t.Fatalf("%v %s", err, raw)
	}
	s := out.Servers[0]
	if len(s.Env) != 2 || !s.Env[0].Stored || s.Env[1].Stored || s.Env[1].Required {
		t.Fatalf("env: %+v", s.Env)
	}
	// like mcp-add.js: the secrets are only the stored variables
	var secrets []string
	for _, v := range s.Env {
		if v.Stored {
			secrets = append(secrets, v.Name)
		}
	}
	code, raw = e.do(t, "POST", "/api/library/install-mcp", map[string]any{"name": "vehicles", "description": "V",
		"kind": "local", "command": "env", "args": helperArgs(), "secrets": secrets, "skipTest": true,
		"projectId": p.ID, "secretValues": map[string]string{"VEH_TOKEN": "tok-123"}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	b, err := e.lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.MCPServers["vehicles"]; !ok {
		t.Fatalf("the server is missing from --mcp-config: %+v", b.TurnLines)
	}
}
