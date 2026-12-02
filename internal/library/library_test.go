package library

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"hobstack/internal/store"
)

func newEnv(t *testing.T) (*store.Store, *Lib, string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, New(filepath.Join(t.TempDir(), "library"), st), t.TempDir()
}

func project(t *testing.T, st *store.Store) store.Project {
	t.Helper()
	p := store.Project{Name: "P", Goal: "g", Workdir: t.TempDir()}
	if _, err := st.CreateProject(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func addItem(t *testing.T, st *store.Store, kind, name string) store.LibraryItem {
	t.Helper()
	it := store.LibraryItem{Kind: kind, Name: name, Description: "d " + name, Status: store.ItemProposed}
	if err := st.AddLibraryItem(&it); err != nil {
		t.Fatal(err)
	}
	return it
}

func TestCopyProposalRejectsEscapes(t *testing.T) {
	st, lib, src := newEnv(t)
	os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	os.Symlink("/etc/hosts", filepath.Join(src, "link"))
	os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	// directory with a symlink in the path: "evil" points to a folder outside
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o644)
	os.Symlink(outside, filepath.Join(src, "evil"))
	it := addItem(t, st, store.KindTool, "hi")
	for _, bad := range [][]string{
		{"../outside"}, {"/etc/hosts"}, {"link"}, {}, {"sub"}, {"evil/secret.txt"}, {"sub/../../x"},
		{"run.sh", "run.sh"}, {"run.sh", "./run.sh"}, {"."}, {""}, {"missing.txt"},
	} {
		if _, _, _, err := lib.CopyProposal(it.ID, src, bad); err == nil {
			t.Fatalf("accepted: %v", bad)
		}
	}
	dir, n, lines, err := lib.CopyProposal(it.ID, src, []string{"run.sh"})
	if err != nil || n != 1 || lines != 2 {
		t.Fatalf("%s %d %d %v", dir, n, lines, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "run.sh")); err != nil || fi.Mode()&0o100 == 0 {
		t.Fatalf("the script is not executable: %v %v", fi, err)
	}
}

func TestCopyProposalSymlinkedSrcDirAndLimits(t *testing.T) {
	st, lib, src := newEnv(t)
	it := addItem(t, st, store.KindTool, "lim")
	// srcDir itself can be a symlink (resolved once)
	link := filepath.Join(t.TempDir(), "srclink")
	os.Symlink(src, link)
	os.WriteFile(filepath.Join(src, "a.txt"), []byte("a"), 0o644)
	if _, n, _, err := lib.CopyProposal(it.ID, link, []string{"a.txt"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	var many []string
	for i := 0; i < 21; i++ {
		name := string(rune('a'+i)) + ".txt"
		os.WriteFile(filepath.Join(src, name), []byte("x"), 0o644)
		many = append(many, name)
	}
	if _, _, _, err := lib.CopyProposal(it.ID, src, many); err == nil {
		t.Fatal("more than 20 files accepted")
	}
	os.WriteFile(filepath.Join(src, "big.bin"), make([]byte, 1<<20+1), 0o644)
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"big.bin"}); err == nil {
		t.Fatal("over 1 MB accepted")
	}
	// a failed copy does not break the good proposal from before
	if _, err := os.Stat(filepath.Join(lib.Root, "proposals", "1", "a.txt")); err != nil && it.ID == 1 {
		t.Fatal("the good proposal disappeared")
	}
}

func TestBuildSkillsToolsAndMCP(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	os.MkdirAll(filepath.Join(src, "ro"), 0o755)
	os.WriteFile(filepath.Join(src, "ro", "SKILL.md"), []byte("---\nname: ro-copy\ndescription: Romanian copy\n---\nUse ș.\n"), 0o644)
	skill := addItem(t, st, store.KindSkill, "ro-copy")
	if _, _, _, err := lib.CopyProposal(skill.ID, filepath.Join(src, "ro"), []string{"SKILL.md"}); err != nil {
		t.Fatal(err)
	}
	v, err := lib.Publish(skill.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Install(p.ID, skill.ID, v.ID)
	m := store.LibraryItem{Kind: store.KindMCP, Name: "stock-db", Description: "x", Status: store.ItemPublished,
		Transport: "local", Command: "python3", Args: []string{"server.py"}, Secrets: []string{"DATABASE_URL"}}
	st.AddLibraryItem(&m)
	mv := store.LibraryVersion{ItemID: m.ID, Version: "1.0", Dir: t.TempDir()}
	st.AddLibraryVersion(&mv)
	st.Install(p.ID, m.ID, mv.ID)

	b, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.PluginDir, "skills", "ro-copy", "SKILL.md")); err != nil {
		t.Fatal("the skill is missing from the plugin")
	}
	if _, err := os.Stat(filepath.Join(b.PluginDir, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatal("plugin.json is missing")
	}
	if len(b.MCPServers) != 0 || !strings.Contains(strings.Join(b.TurnLines, "\n"), "missing secret DATABASE_URL") {
		t.Fatalf("server without its secret was started: %+v %v", b.MCPServers, b.TurnLines)
	}
	st.SetSecret(p.ID, m.ID, "DATABASE_URL", "postgres://x")
	b, _ = lib.Build(p.ID)
	srv := b.MCPServers["stock-db"].(map[string]any)
	if srv["env"].(map[string]string)["DATABASE_URL"] != "postgres://x" || b.Allow[0] != "mcp__stock-db" {
		t.Fatalf("%+v %v", srv, b.Allow)
	}
	if strings.Contains(strings.Join(b.TurnLines, "\n"), "postgres://x") {
		t.Fatal("secret in TurnLines")
	}
	os.RemoveAll(v.Dir)
	b, err = lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.PluginDir != "" {
		t.Fatalf("skill skipped, but PluginDir=%q", b.PluginDir)
	}
}

func TestBuildToolWrapperAndSecrets(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	os.WriteFile(filepath.Join(src, "go.sh"), []byte("#!/bin/sh\necho \"$KEY\"\n"), 0o755)
	it := store.LibraryItem{Kind: store.KindTool, Name: "go", Description: "d", Status: store.ItemProposed,
		Entry: "go.sh", Secrets: []string{"KEY"}, SourceProjectID: p.ID}
	st.AddLibraryItem(&it)
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"go.sh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Publish(it.ID, ""); err != nil {
		t.Fatal(err)
	}
	// the publish installed the tool in the source project
	if ins, _ := st.ListInstalls(p.ID); len(ins) != 1 {
		t.Fatalf("installs: %v", ins)
	}
	if runtime.GOOS == "windows" {
		t.Skip("no secrets on windows")
	}
	b, _ := lib.Build(p.ID)
	if !strings.Contains(strings.Join(b.TurnLines, "\n"), "missing secret KEY") || len(b.ToolPaths) != 0 {
		t.Fatalf("tool without its secret: %v %v", b.TurnLines, b.ToolPaths)
	}
	st.SetSecret(p.ID, it.ID, "KEY", "a'b $(x)")
	b, _ = lib.Build(p.ID)
	if len(b.ToolPaths) != 1 {
		t.Fatalf("%v %v", b.ToolPaths, b.TurnLines)
	}
	var path string
	for k := range b.ToolPaths {
		path = k
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("wrapper: %v %v", fi, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `export KEY='a'\''b $(x)'`) {
		t.Fatalf("wrong quoting:\n%s", data)
	}
	if strings.Contains(strings.Join(b.TurnLines, "\n"), "a'b") || !strings.Contains(strings.Join(b.TurnLines, "\n"), path) {
		t.Fatalf("TurnLines: %v", b.TurnLines)
	}
}

func TestBuildIgnoresForeignVersion(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	a := addItem(t, st, store.KindSkill, "aa")
	b2 := addItem(t, st, store.KindSkill, "bb")
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x\n"), 0o644)
	lib.CopyProposal(b2.ID, src, []string{"SKILL.md"})
	vb, _ := lib.Publish(b2.ID, "")
	st.Install(p.ID, a.ID, vb.ID) // the version belongs to another item
	b, err := lib.Build(p.ID)
	if err != nil || b.PluginDir != "" {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestPublishVersionsReadOnly(t *testing.T) {
	st, lib, src := newEnv(t)
	it := addItem(t, st, store.KindTool, "tt")
	os.WriteFile(filepath.Join(src, "run.sh"), []byte("echo 1\n"), 0o755)
	os.WriteFile(filepath.Join(src, "README"), []byte("r\n"), 0o644)
	lib.CopyProposal(it.ID, src, []string{"run.sh", "README"})
	v1, err := lib.Publish(it.ID, "first")
	if err != nil || v1.Version != "1.0" || v1.Files != 2 {
		t.Fatalf("%+v %v", v1, err)
	}
	if fi, _ := os.Stat(filepath.Join(v1.Dir, "README")); fi.Mode().Perm() != 0o444 {
		t.Fatalf("README %v", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Join(v1.Dir, "run.sh")); fi.Mode().Perm() != 0o555 {
		t.Fatalf("run.sh %v", fi.Mode())
	}
	if _, err := os.Stat(filepath.Join(lib.Root, "proposals", "1")); err == nil {
		t.Fatal("the proposal should have been deleted")
	}
	if got, _ := st.GetLibraryItem(it.ID); got.Status != store.ItemPublished {
		t.Fatal(got.Status)
	}
	// new version: new file on top of the current one
	os.WriteFile(filepath.Join(src, "extra.txt"), []byte("e\n"), 0o644)
	lib.CopyProposal(it.ID, src, []string{"extra.txt"})
	v2, err := lib.Publish(it.ID, "")
	if err != nil || v2.Version != "1.1" || v2.Files != 3 {
		t.Fatalf("%+v %v", v2, err)
	}
	if _, err := lib.Publish(it.ID, ""); err == nil {
		t.Fatal("without a proposal there is nothing to publish")
	}
}

func TestBuildConcurrent(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	it := addItem(t, st, store.KindSkill, "ss")
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x\n"), 0o644)
	lib.CopyProposal(it.ID, src, []string{"SKILL.md"})
	v, _ := lib.Publish(it.ID, "")
	st.Install(p.ID, it.ID, v.ID)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := lib.Build(p.ID)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := os.Stat(filepath.Join(b.PluginDir, "skills", "ss", "SKILL.md")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

// publishSkill publishes a skill with a single file and installs it in the project.
func publishSkill(t *testing.T, st *store.Store, lib *Lib, p store.Project, name, body string) store.LibraryItem {
	t.Helper()
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(body), 0o644)
	it := addItem(t, st, store.KindSkill, name)
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"SKILL.md"}); err != nil {
		t.Fatal(err)
	}
	v, err := lib.Publish(it.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Install(p.ID, it.ID, v.ID)
	return it
}

func TestBuildKeepsOldPluginDirAndReusesSame(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	publishSkill(t, st, lib, p, "one", "one\n")
	b1, err := lib.Build(p.ID)
	if err != nil || b1.PluginDir == "" {
		t.Fatal(b1, err)
	}
	b1b, _ := lib.Build(p.ID)
	if b1b.PluginDir != b1.PluginDir {
		t.Fatalf("same entries, other folder: %s %s", b1.PluginDir, b1b.PluginDir)
	}
	publishSkill(t, st, lib, p, "two", "two\n")
	b2, err := lib.Build(p.ID)
	if err != nil || b2.PluginDir == b1.PluginDir {
		t.Fatalf("%s %s %v", b1.PluginDir, b2.PluginDir, err)
	}
	// the old folder (possibly used by a run) stayed intact
	data, err := os.ReadFile(filepath.Join(b1.PluginDir, "skills", "one", "SKILL.md"))
	if err != nil || string(data) != "one\n" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(b1.PluginDir, "skills", "two")); err == nil {
		t.Fatal("the old folder was modified")
	}
	// old folders over 24h are cleaned at the next build, the current one stays
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(b1.PluginDir, old, old)
	b3, _ := lib.Build(p.ID)
	if b3.PluginDir != b2.PluginDir {
		t.Fatal("different build without changes")
	}
	if _, err := os.Stat(b1.PluginDir); err == nil {
		t.Fatal("the old folder should have been deleted")
	}
	if _, err := os.Stat(b2.PluginDir); err != nil {
		t.Fatal("the current folder was deleted")
	}
}

func TestCopyProposalRejectsHardlinkAndEnforcesBudget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no hardlinks")
	}
	st, lib, src := newEnv(t)
	it := addItem(t, st, store.KindTool, "hl")
	outside := filepath.Join(t.TempDir(), "id_rsa")
	os.WriteFile(outside, []byte("secret\n"), 0o600)
	if err := os.Link(outside, filepath.Join(src, "x")); err != nil {
		t.Skip("hardlink unavailable:", err)
	}
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"x"}); err == nil {
		t.Fatal("hardlink accepted")
	}
	// the 1 MB budget applies to the bytes read, split between files
	os.WriteFile(filepath.Join(src, "f1"), make([]byte, 700<<10), 0o644)
	os.WriteFile(filepath.Join(src, "f2"), make([]byte, 400<<10), 0o644)
	if _, _, _, err := lib.CopyProposal(it.ID, src, []string{"f1", "f2"}); err == nil {
		t.Fatal("over 1 MB in total accepted")
	}
}

func TestPublishConcurrentSerialized(t *testing.T) {
	st, lib, src := newEnv(t)
	it := addItem(t, st, store.KindTool, "cc")
	os.WriteFile(filepath.Join(src, "run.sh"), []byte("echo 1\n"), 0o755)
	lib.CopyProposal(it.ID, src, []string{"run.sh"})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = lib.Publish(it.ID, "") }()
	}
	wg.Wait()
	ok := 0
	for _, e := range errs {
		if e == nil {
			ok++
		}
	}
	// the proposal is consumed once: a single publish succeeds, the rest get an error
	vs, _ := st.ListLibraryVersions(it.ID)
	if ok != 1 || len(vs) != 1 {
		t.Fatalf("ok=%d versions=%d %v", ok, len(vs), errs)
	}
	if _, err := os.Stat(filepath.Join(vs[0].Dir, "run.sh")); err != nil {
		t.Fatal("the files of the published version are missing")
	}
	// a version folder with a row in the database is not deleted
	lib.CopyProposal(it.ID, src, []string{"run.sh"})
	// row "9.1" with folder, then a newer "9": the next computed version is "9.1", so with a row in the database
	d := filepath.Join(lib.Root, "items", "1", "9.1")
	os.MkdirAll(d, 0o755)
	st.AddLibraryVersion(&store.LibraryVersion{ItemID: it.ID, Version: "9.1", Dir: d})
	st.AddLibraryVersion(&store.LibraryVersion{ItemID: it.ID, Version: "9", Dir: d + "-x"})
	if _, err := lib.Publish(it.ID, ""); err == nil {
		t.Fatal("a destination with a row in the database was accepted")
	}
}

func TestPublishRemovesOrphanDest(t *testing.T) {
	st, lib, src := newEnv(t)
	it := addItem(t, st, store.KindTool, "or")
	os.WriteFile(filepath.Join(src, "run.sh"), []byte("echo 1\n"), 0o755)
	lib.CopyProposal(it.ID, src, []string{"run.sh"})
	v1, _ := lib.Publish(it.ID, "")
	orphan := filepath.Join(lib.Root, "items", "1", "1.1")
	os.MkdirAll(orphan, 0o755)
	os.WriteFile(filepath.Join(orphan, "junk"), []byte("x"), 0o644)
	lib.CopyProposal(it.ID, src, []string{"run.sh"})
	v2, err := lib.Publish(it.ID, "")
	if err != nil || v2.Version != "1.1" || v1.Version != "1.0" {
		t.Fatalf("%+v %v", v2, err)
	}
	if _, err := os.Stat(filepath.Join(orphan, "run.sh")); err != nil {
		t.Fatal("the proposal file is missing")
	}
	if _, err := os.Stat(filepath.Join(orphan, "junk")); err == nil {
		t.Fatal("orphan leftover")
	}
}

func TestBuildToolMissingEntryAndBadName(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	os.WriteFile(filepath.Join(src, "a.sh"), []byte("echo\n"), 0o755)
	it := store.LibraryItem{Kind: store.KindTool, Name: "nt", Description: "d", Status: store.ItemProposed, Entry: "gone.sh", SourceProjectID: p.ID}
	st.AddLibraryItem(&it)
	lib.CopyProposal(it.ID, src, []string{"a.sh"})
	if _, err := lib.Publish(it.ID, ""); err != nil {
		t.Fatal(err)
	}
	b, err := lib.Build(p.ID)
	if err != nil || len(b.ToolPaths) != 0 || !strings.Contains(strings.Join(b.TurnLines, "\n"), "entry file gone.sh is missing") {
		t.Fatalf("%+v %v", b, err)
	}
	bad := addItem(t, st, store.KindSkill, "Bad_Name")
	if _, err := lib.Publish(bad.ID, ""); err == nil {
		t.Fatal("a disallowed name was accepted")
	}
}

// on an identical hash Build copies nothing: it creates no temporary folder, and the tool paths point to the existing folder
func TestBuildHitCreatesNoTmp(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	publishSkill(t, st, lib, p, "tone", "---\nname: tone\ndescription: d\n---\nx\n")
	os.WriteFile(filepath.Join(src, "go.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	tool := store.LibraryItem{Kind: store.KindTool, Name: "go", Description: "d", Status: store.ItemProposed, Entry: "go.sh"}
	st.AddLibraryItem(&tool)
	if _, _, _, err := lib.CopyProposal(tool.ID, src, []string{"go.sh"}); err != nil {
		t.Fatal(err)
	}
	v, err := lib.Publish(tool.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Install(p.ID, tool.ID, v.ID)
	b1, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	buildRoot := filepath.Join(lib.Root, "build")
	before, _ := os.ReadDir(buildRoot)
	// the build must not write to build/: a MkdirTemp would fail (does not work on windows / as root)
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		os.Chmod(buildRoot, 0o555)
		defer os.Chmod(buildRoot, 0o755)
	}
	b2, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadDir(buildRoot)
	if b2.PluginDir != b1.PluginDir || len(before) != len(after) {
		t.Fatalf("%v %v", before, after)
	}
	for path := range b2.ToolPaths {
		if !strings.HasPrefix(path, b2.PluginDir) {
			t.Fatalf("the path %s is not in %s", path, b2.PluginDir)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if len(b2.ToolPaths) != 1 || strings.Join(b1.TurnLines, "|") != strings.Join(b2.TurnLines, "|") {
		t.Fatalf("%v %v", b1.TurnLines, b2.TurnLines)
	}
}

// a reused build (hit) refreshes its mtime, otherwise cleanOld would delete it although the runs use it
func TestBuildHitRefreshesMtime(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	publishSkill(t, st, lib, p, "tone", "---\nname: tone\ndescription: d\n---\nx\n")
	b1, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(b1.PluginDir, old, old)
	b2, err := lib.Build(p.ID) // hit
	if err != nil || b2.PluginDir != b1.PluginDir {
		t.Fatal(b2.PluginDir, err)
	}
	// another build of the project (another install) -> cleanOld; the reused folder must not disappear
	publishSkill(t, st, lib, p, "tone2", "---\nname: tone2\ndescription: d\n---\nx\n")
	b3, err := lib.Build(p.ID)
	if err != nil || b3.PluginDir == b1.PluginDir {
		t.Fatal(b3.PluginDir, err)
	}
	if !dirExists(b1.PluginDir) {
		t.Fatal("the reused folder was deleted")
	}
}

func TestBuildDirNameHidesSecretValues(t *testing.T) {
	st, lib, src := newEnv(t)
	p := project(t, st)
	os.WriteFile(filepath.Join(src, "go.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	tool := store.LibraryItem{Kind: store.KindTool, Name: "go", Description: "d", Status: store.ItemProposed, Entry: "go.sh", Secrets: []string{"META_TOKEN"}}
	st.AddLibraryItem(&tool)
	lib.CopyProposal(tool.ID, src, []string{"go.sh"})
	v, err := lib.Publish(tool.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	st.Install(p.ID, tool.ID, v.ID)
	st.SetSecret(p.ID, tool.ID, "META_TOKEN", "one")
	h1, _ := lib.inputsHash(p.ID, mustInstalls(t, st, p.ID))
	if fi, err := os.Stat(filepath.Join(lib.Root, ".hashkey")); err != nil || fi.Mode().Perm() != 0o600 || fi.Size() != 32 {
		t.Fatalf("hashkey: %v %v", fi, err)
	}
	// same key after restart -> same hash; another secret -> another hash
	lib2 := New(lib.Root, st)
	if h2, _ := lib2.inputsHash(p.ID, mustInstalls(t, st, p.ID)); h2 != h1 {
		t.Fatal("unstable hash")
	}
	st.SetSecret(p.ID, tool.ID, "META_TOKEN", "two")
	if h3, _ := lib.inputsHash(p.ID, mustInstalls(t, st, p.ID)); h3 == h1 {
		t.Fatal("the secret does not change the hash")
	}
	// without a key, the hash would be reproducible from the value: with another key a different one comes out
	other := New(filepath.Join(t.TempDir(), "library"), st)
	if h4, _ := other.inputsHash(p.ID, mustInstalls(t, st, p.ID)); h4 == h1 {
		t.Fatal("the hash does not depend on the key")
	}
}

func mustInstalls(t *testing.T, st *store.Store, pid int64) []store.LibraryInstall {
	t.Helper()
	ins, err := st.ListInstalls(pid)
	if err != nil {
		t.Fatal(err)
	}
	return ins
}

func TestSweepRunFilesRemovesAllAtStartup(t *testing.T) {
	st, lib, _ := newEnv(t)
	path, err := lib.WriteMCPConfig("run1", "{}")
	if err != nil {
		t.Fatal(err)
	}
	New(lib.Root, st)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the run file stayed after the start")
	}
}

func TestPublishSkipTestLocalMCP(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	it := proposeMCP(t, st, lib, p, "slowsrv", "definitely-not-a-command-xyz", nil)
	v, err := lib.PublishSkipTest(it.ID, "")
	if err != nil || v.Version != "1.0" {
		t.Fatal(v, err)
	}
	got, _ := st.GetLibraryItem(it.ID)
	if got.Status != store.ItemPublished || len(got.ToolNames) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestDeclineUnderLock(t *testing.T) {
	st, lib, _ := newEnv(t)
	p := project(t, st)
	it := proposeMCP(t, st, lib, p, "nope", "true", nil)
	if err := lib.Decline(it.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetLibraryItem(it.ID); got.Status != store.ItemDeclined {
		t.Fatal(got.Status)
	}
	if err := lib.Decline(it.ID); err != ErrStatus {
		t.Fatalf("%v", err)
	}
}

func TestRemoveProjectBuilds(t *testing.T) {
	_, lib, _ := newEnv(t)
	for _, n := range []string{"7-aaaa", "7.tmp-x", "77-bbbb"} {
		os.MkdirAll(filepath.Join(lib.BuildRoot(), n), 0o755)
	}
	lib.RemoveProjectBuilds(7)
	for n, want := range map[string]bool{"7-aaaa": false, "7.tmp-x": false, "77-bbbb": true} {
		if dirExists(filepath.Join(lib.BuildRoot(), n)) != want {
			t.Errorf("%s exists != %v", n, want)
		}
	}
}

// oauthEnv installs a remote OAuth MCP server "atl" in a new project.
func oauthEnv(t *testing.T) (*store.Store, *Lib, store.Project, store.LibraryItem) {
	t.Helper()
	st, lib, _ := newEnv(t)
	lib.ProxyURL = func(projectID int64, name string) string {
		return fmt.Sprintf("http://127.0.0.1:7777/mcp-proxy/%d/%s", projectID, name)
	}
	p := project(t, st)
	m := store.LibraryItem{Kind: store.KindMCP, Name: "atl", Description: "x", Status: store.ItemPublished,
		Transport: "remote", URL: "https://example.com/mcp"}
	if err := st.AddLibraryItem(&m); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryItemAuth(m.ID, store.AuthOAuth); err != nil {
		t.Fatal(err)
	}
	mv := store.LibraryVersion{ItemID: m.ID, Version: "1.0", Dir: t.TempDir()}
	st.AddLibraryVersion(&mv)
	st.Install(p.ID, m.ID, mv.ID)
	return st, lib, p, m
}

func TestBuildOAuthConnected(t *testing.T) {
	st, lib, p, m := oauthEnv(t)
	if err := st.SaveMCPOAuth(store.MCPOAuth{ItemID: m.ID, Scope: store.ScopeProject, ScopeID: p.ID, AccessToken: "at", RefreshToken: "rt"}); err != nil {
		t.Fatal(err)
	}
	b, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := b.MCPServers["atl"].(map[string]any)
	if srv["type"] != "http" || srv["url"] != fmt.Sprintf("http://127.0.0.1:7777/mcp-proxy/%d/atl", p.ID) {
		t.Fatalf("%+v", srv)
	}
	if _, ok := srv["headers"]; ok {
		t.Fatal("headers on a proxied server")
	}
	if len(b.Allow) != 1 || b.Allow[0] != "mcp__atl" || len(b.NeedsSignIn) != 0 {
		t.Fatalf("%v %v", b.Allow, b.NeedsSignIn)
	}
}

func TestBuildOAuthNotConnected(t *testing.T) {
	_, lib, p, _ := oauthEnv(t)
	b, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.MCPServers) != 0 || len(b.Allow) != 0 {
		t.Fatalf("%v %v", b.MCPServers, b.Allow)
	}
	if len(b.NeedsSignIn) != 1 || b.NeedsSignIn[0] != "atl" {
		t.Fatalf("%v", b.NeedsSignIn)
	}
	if !strings.Contains(strings.Join(b.TurnLines, "\n"), SignInLine("atl")) {
		t.Fatalf("%v", b.TurnLines)
	}
}

func TestBuildAuthTokenWins(t *testing.T) {
	st, lib, p, m := oauthEnv(t)
	st.SetSecret(p.ID, m.ID, "AUTH_TOKEN", "tok")
	b, err := lib.Build(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := b.MCPServers["atl"].(map[string]any)
	if srv["url"] != "https://example.com/mcp" || srv["headers"].(map[string]string)["Authorization"] != "Bearer tok" {
		t.Fatalf("%+v", srv)
	}
	if len(b.NeedsSignIn) != 0 {
		t.Fatal(b.NeedsSignIn)
	}
}

// Connected in project A only: A goes through the proxy with A's id, B is left out with NeedsSignIn.
func TestBuildOAuthPerProject(t *testing.T) {
	st, lib, a, m := oauthEnv(t)
	b := project(t, st)
	vs, _ := st.ListLibraryVersions(m.ID)
	st.Install(b.ID, m.ID, vs[0].ID)
	if err := st.SaveMCPOAuth(store.MCPOAuth{ItemID: m.ID, Scope: store.ScopeProject, ScopeID: a.ID, AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	ba, err := lib.Build(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := ba.MCPServers["atl"].(map[string]any)
	if srv["url"] != fmt.Sprintf("http://127.0.0.1:7777/mcp-proxy/%d/atl", a.ID) || len(ba.NeedsSignIn) != 0 {
		t.Fatalf("A: %+v %v", srv, ba.NeedsSignIn)
	}
	bb, err := lib.Build(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := bb.MCPServers["atl"]; ok || len(bb.NeedsSignIn) != 1 || bb.NeedsSignIn[0] != "atl" {
		t.Fatalf("B: %v %v", bb.MCPServers, bb.NeedsSignIn)
	}
}

// Connected through the project's Claude account (no own sign-in): the server goes through the proxy.
// A project on another account stays without it.
func TestBuildOAuthViaAccount(t *testing.T) {
	st, lib, a, m := oauthEnv(t)
	b := project(t, st)
	vs, _ := st.ListLibraryVersions(m.ID)
	st.Install(b.ID, m.ID, vs[0].ID)
	work, err := st.AddAccount("Work", "tok-1234567890")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProjectAccount(b.ID, &work.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveMCPOAuth(store.MCPOAuth{ItemID: m.ID, Scope: store.ScopeAccount, ScopeID: 0, AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	ba, err := lib.Build(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := ba.MCPServers["atl"].(map[string]any)
	if srv["url"] != fmt.Sprintf("http://127.0.0.1:7777/mcp-proxy/%d/atl", a.ID) || len(ba.NeedsSignIn) != 0 {
		t.Fatalf("A via Default: %+v %v", srv, ba.NeedsSignIn)
	}
	bb, err := lib.Build(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := bb.MCPServers["atl"]; ok || len(bb.NeedsSignIn) != 1 {
		t.Fatalf("B on Work: %v %v", bb.MCPServers, bb.NeedsSignIn)
	}
}
