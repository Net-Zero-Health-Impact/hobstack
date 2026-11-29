package team

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"hobstack/internal/runner"
	"hobstack/internal/store"
)

func hunk(l ...string) []runner.Hunk {
	return []runner.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Lines: l}}
}

func TestRunChangesSavedRelative(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	dir := f.p.Workdir
	outside := filepath.Join(filepath.Dir(dir), "elsewhere", "o.txt")
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{
		Status: store.RunDone,
		Changes: []runner.FileChange{
			{Tool: "Edit", Path: filepath.Join(dir, "internal", "a.go"), Kind: "edit", Patch: hunk("-a", "+b")},
			{Tool: "Edit", Path: filepath.Join(dir, "internal", "a.go"), Kind: "edit", Patch: hunk("-c", "+d"), Truncated: true},
			{Tool: "Write", Path: outside, Kind: "create"},
		},
		Commands: []runner.Command{{Text: "go test ./...", OK: false}},
	})
	cs, err := f.st.ListTaskChanges(task.ID)
	if err != nil || len(cs) != 4 {
		t.Fatalf("%+v %v", cs, err)
	}
	if cs[0].Path != filepath.Join("internal", "a.go") || cs[0].Kind != "edit" || cs[0].Tool != "Edit" ||
		cs[0].AgentName != "Rook" || cs[0].AgentID == nil || *cs[0].AgentID != f.rook.ID || cs[0].RunID == "" ||
		len(cs[0].Patch) != 1 || cs[0].Patch[0].Lines[1] != "+b" {
		t.Fatalf("%+v", cs[0])
	}
	if cs[1].Path != filepath.Join("internal", "a.go") || !cs[1].Truncated {
		t.Fatalf("%+v", cs[1])
	}
	if cs[2].Path != outside || cs[2].Kind != "create" {
		t.Fatalf("the path outside the folder stays absolute: %+v", cs[2])
	}
	if cs[3].Kind != "command" || cs[3].Tool != "Bash" || cs[3].Path != "" || cs[3].Command != "go test ./..." || cs[3].OK {
		t.Fatalf("%+v", cs[3])
	}
}

func TestRunChangesFailedRunKept(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunFailed, Error: "x",
		Changes: []runner.FileChange{{Tool: "Write", Path: filepath.Join(f.p.Workdir, "n.txt"), Kind: "create"}}})
	cs, _ := f.st.ListTaskChanges(task.ID)
	if len(cs) != 1 || cs[0].Path != "n.txt" {
		t.Fatalf("%+v", cs)
	}
}

func TestRunWithoutTaskSavesNothing(t *testing.T) {
	f := setup(t)
	if _, err := f.tm.UserMessage(f.lead.ID, "hi", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.lead).ID, runner.Outcome{Status: store.RunDone,
		Changes: []runner.FileChange{{Tool: "Write", Path: filepath.Join(f.p.Workdir, "n.txt"), Kind: "create"}}})
	counts, _ := f.st.CountChangedFiles(f.p.ID)
	if len(counts) != 0 {
		t.Fatalf("%v", counts)
	}
}

func TestRunChangesPrefixedWithFolderNameWhenMultiFolder(t *testing.T) {
	f := setup(t)
	_, landing := withFolders(t, f)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone,
		Changes: []runner.FileChange{{Tool: "Write", Path: filepath.Join(landing.Path, "src", "package.json"), Kind: "create"}}})
	cs, _ := f.st.ListTaskChanges(task.ID)
	if len(cs) != 1 || cs[0].Path != "Landing/src/package.json" {
		t.Fatalf("%+v", cs)
	}
}

// Files changed through the shell (without Edit / Write) are found from git at the end of the run.
func TestRunShellChangesFromGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
	}
	f := setup(t)
	dir := f.p.Workdir
	gitRun := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q")
	os.WriteFile(filepath.Join(dir, "a.php"), []byte("one\ntwo\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.php"), []byte("b\n"), 0o644)
	gitRun("add", "-A")
	gitRun("commit", "-q", "-m", "init")

	task := f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	// during the run: a.php via sed -i, c.php via cat >, b.php via Edit (recorded by the runner)
	os.WriteFile(filepath.Join(dir, "a.php"), []byte("one\nTWO\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "c.php"), []byte("<?php\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.php"), []byte("b2\n"), 0o644)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunDone,
		Changes: []runner.FileChange{{Tool: "Edit", Path: filepath.Join(dir, "b.php"), Kind: "edit", Patch: hunk("-b", "+b2")}}})

	cs, err := f.st.ListTaskChanges(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.TaskChange{}
	for _, c := range cs {
		got[c.Path] = c
	}
	if len(cs) != 3 {
		t.Fatalf("want b.php (Edit) + a.php, c.php (Shell): %+v", cs)
	}
	if c := got["b.php"]; c.Tool != "Edit" {
		t.Errorf("b.php keeps only the Edit diff: %+v", c)
	}
	if c := got["a.php"]; c.Tool != "Shell" || c.Kind != "edit" || len(c.Patch) != 1 || c.Patch[0].NewStart != 1 {
		t.Errorf("a.php: %+v", c)
	}
	if c := got["c.php"]; c.Tool != "Shell" || c.Kind != "create" {
		t.Errorf("c.php: %+v", c)
	}
}
