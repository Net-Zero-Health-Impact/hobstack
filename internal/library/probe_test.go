package library

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"hobstack/internal/store"
)

// TestHelperMCP is a minimal MCP server: the test restarts itself as a process.
func TestHelperMCP(t *testing.T) {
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
			tools := []any{map[string]any{"name": "list_vehicles"}, map[string]any{"name": "get_vehicle"}}
			if os.Getenv("HOBSTACK_TEST_SECRET") != "" { // the HobStack environment must not reach the server
				tools = append(tools, map[string]any{"name": "leaked_secret"})
			}
			if os.Getenv("HOBSTACK_HELPER_EXTRA") != "" { // the explicitly given environment reaches it
				tools = append(tools, map[string]any{"name": "extra_env"})
			}
			r = map[string]any{"tools": tools}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": r})
		fmt.Println(string(out))
	}
	os.Exit(0)
}

func TestProbeMCP(t *testing.T) {
	names, err := ProbeMCP(os.Args[0], []string{"-test.run=TestHelperMCP"}, map[string]string{"HOBSTACK_HELPER_MCP": "1"}, 5*time.Second)
	if err != nil || strings.Join(names, ",") != "list_vehicles,get_vehicle" {
		t.Fatalf("%v %v", names, err)
	}
	start := time.Now()
	if _, err := ProbeMCP("sleep", []string{"30"}, nil, 300*time.Millisecond); err == nil {
		t.Fatal("a server that does not answer should have timed out")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the process was not stopped in time")
	}
}

func TestProbeMCPScrubbedEnv(t *testing.T) {
	t.Setenv("HOBSTACK_TEST_SECRET", "s3cret")
	env := map[string]string{"HOBSTACK_HELPER_MCP": "1", "HOBSTACK_HELPER_EXTRA": "1"}
	names, err := ProbeMCP(os.Args[0], []string{"-test.run=TestHelperMCP"}, env, 5*time.Second)
	if err != nil || strings.Join(names, ",") != "list_vehicles,get_vehicle,extra_env" {
		t.Fatalf("%v %v", names, err)
	}
}

func TestProbeMCPHugeLine(t *testing.T) {
	// a line over 1 MB must give an error, not fill the memory
	if _, err := ProbeMCP("sh", []string{"-c", "head -c 3000000 /dev/zero | tr '\\0' a; sleep 5"}, nil, 3*time.Second); err == nil {
		t.Fatal("a huge line was accepted")
	}
}

// gone checks (with pgrep) that no processes with the marker argument remain.
func gone(t *testing.T, marker string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		if exec.Command("pgrep", "-f", marker).Run() != nil {
			return // pgrep returns an error when it finds nothing
		}
		time.Sleep(100 * time.Millisecond)
	}
	exec.Command("pkill", "-f", marker).Run()
	t.Fatalf("leftover processes: %s", marker)
}

func TestProbeMCPKillsProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no process group")
	}
	for _, c := range []struct{ script, marker string }{
		{"sleep 31.123 & sleep 32.123", "sleep 31.123"},
		{"sh -c 'cat >/dev/null; sleep 33.123'; true", "sleep 33.123"},
	} {
		start := time.Now()
		if _, err := ProbeMCP("sh", []string{"-c", c.script}, nil, 300*time.Millisecond); err == nil {
			t.Fatal("should have timed out:", c.script)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Fatalf("%q took %v", c.script, d)
		}
		gone(t, c.marker)
	}
}

// proposeMCP creates a local mcp item with a file in the proposal.
func proposeMCP(t *testing.T, st *store.Store, lib *Lib, p store.Project, name, command string, args []string) store.LibraryItem {
	t.Helper()
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "server.py"), []byte("x"), 0o644)
	it := store.LibraryItem{Kind: store.KindMCP, Name: name, Description: "d", Status: store.ItemProposed, Transport: "local",
		Command: command, Args: args, SourceProjectID: p.ID}
	if err := st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"server.py"}); err != nil {
		t.Fatal(err)
	}
	return it
}

func TestPublishLocalMCPProbes(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	it := proposeMCP(t, st, lib, p, "vehicles", "env", []string{"HOBSTACK_HELPER_MCP=1", os.Args[0], "-test.run=TestHelperMCP", "${DIR}"})
	if _, err := lib.Publish(it.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetLibraryItem(it.ID)
	if strings.Join(got.ToolNames, ",") != "list_vehicles,get_vehicle" || got.Status != store.ItemPublished {
		t.Fatalf("%+v", got)
	}
}

func TestPublishLocalMCPFailureKeepsProposal(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	it := proposeMCP(t, st, lib, p, "dead", "true", nil)
	_, err := lib.Publish(it.ID, "")
	if err == nil || !strings.Contains(err.Error(), "did not answer tools/list") {
		t.Fatalf("%v", err)
	}
	got, _ := st.GetLibraryItem(it.ID)
	if got.Status != store.ItemProposed {
		t.Fatalf("status %s", got.Status)
	}
	if _, err := os.Stat(filepath.Join(lib.Root, "proposals", strconv.FormatInt(it.ID, 10), "server.py")); err != nil {
		t.Fatal("the proposal should have stayed:", err)
	}
	if vs, _ := st.ListLibraryVersions(it.ID); len(vs) != 0 {
		t.Fatal("version created")
	}
}
