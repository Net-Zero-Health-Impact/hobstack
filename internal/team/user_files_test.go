package team

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hobstack/internal/config"
	"hobstack/internal/store"
)

// stage writes the files in the staging folder, like the upload from the web.
func stage(t *testing.T, dir string, names ...string) []StagedFile {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var out []StagedFile
	for i, n := range names {
		stored := fmt.Sprintf("%02d%s-%s", i, filepath.Base(dir), n)
		if err := os.WriteFile(filepath.Join(dir, stored), []byte("data "+n), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, StagedFile{Dir: dir, Stored: stored, Name: n, Mime: "text/plain", Size: int64(len("data " + n))})
	}
	return out
}

func hasAddDir(args []string, dir string) bool {
	for i, a := range args {
		if a == "--add-dir" && i+1 < len(args) && args[i+1] == dir {
			return true
		}
	}
	return false
}

// the files exist (row + copy in task-files/<task>) before the agent starts on the task
func TestUserCreateTaskWithFiles(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	staging := filepath.Join(root, "staging")
	files := stage(t, staging, "brief.txt", "colors.txt")

	task, err := f.tm.UserCreateTaskWithFiles(f.p.ID, "Logo", "Use the brief.", f.rook.ID, 0, files)
	if err != nil {
		t.Fatal(err)
	}
	dest := config.TaskFilesDir(root, f.p.ID, task.ID)
	list, err := f.st.ListUserTaskFiles(task.ID)
	// newest first: brief.txt came in first
	if err != nil || len(list) != 2 || list[1].Name != "brief.txt" || list[1].Path != "brief.txt" || !list[1].FromUser() {
		t.Fatalf("%+v %v", list, err)
	}
	brief := list[1]
	if _, err := os.Stat(filepath.Join(dest, brief.Stored)); err != nil {
		t.Fatalf("the copy is not in task-files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staging, files[0].Stored)); !os.IsNotExist(err) {
		t.Fatalf("staging should have been moved: %v", err)
	}

	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	tr := turn(spec)
	if !strings.Contains(tr, "Files from the user (read them with Read):\n- "+filepath.Join(dest, list[0].Stored)+" (colors.txt)\n- "+
		filepath.Join(dest, brief.Stored)+" (brief.txt)") {
		t.Fatalf("the turn without the user's files:\n%s", tr)
	}
	if parent := config.ProjectTaskFilesDir(root, f.p.ID); !hasAddDir(spec.Args, parent) {
		t.Fatalf("missing --add-dir %s: %v", parent, spec.Args)
	}
}

// a task without files: no block in the turn and no --add-dir on the task's folder (only the task-files parent)
func TestUserTaskWithoutFilesNoAddDir(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	task, err := f.tm.UserCreateTaskWithFiles(f.p.ID, "Logo", "", f.rook.ID, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	if hasAddDir(spec.Args, config.TaskFilesDir(root, f.p.ID, task.ID)) || strings.Contains(turn(spec), "Files from the user") {
		t.Fatalf("without files: %v", spec.Args)
	}
}

// a wrong assignee: nothing is created, staging stays (the caller deletes it)
func TestUserCreateTaskWithFilesFails(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	files := stage(t, filepath.Join(root, "staging"), "brief.txt")
	var ae AssignError
	if _, err := f.tm.UserCreateTaskWithFiles(f.p.ID, "Logo", "", 0, 0, files); !errors.As(err, &ae) {
		t.Fatalf("%v", err)
	}
	if tasks, _ := f.st.ListTasks(f.p.ID); len(tasks) != 0 {
		t.Fatalf("task created: %+v", tasks)
	}
	// an impossible rename cancels everything (the just-created task is deleted)
	bad := []StagedFile{{Dir: filepath.Join(root, "nope"), Stored: "x-a.txt", Name: "a.txt"}}
	if _, err := f.tm.UserCreateTaskWithFiles(f.p.ID, "Logo", "", f.rook.ID, 0, bad); err == nil {
		t.Fatal("the rename should have failed")
	}
	if tasks, _ := f.st.ListTasks(f.p.ID); len(tasks) != 0 {
		t.Fatalf("task left after failure: %+v", tasks)
	}
}

// kicked: Kick was called for the project (and nobody has consumed the signal yet)
func (f *fixture) kicked() bool {
	f.tm.mu.Lock()
	defer f.tm.mu.Unlock()
	return f.tm.pending[f.p.ID]
}

func (f *fixture) clearKick() {
	f.tm.mu.Lock()
	defer f.tm.mu.Unlock()
	delete(f.tm.pending, f.p.ID)
}

func undeliveredWith(t *testing.T, f *fixture, a store.Agent, text string) bool {
	t.Helper()
	und, _ := f.st.Undelivered(a.ID)
	for _, m := range und {
		if strings.Contains(m.Text, text) {
			return true
		}
	}
	return false
}

func TestAddUserFiles(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	working := f.task(t, "A", f.rook, store.StatusInProgress)
	queued := f.task(t, "B", f.vera, store.StatusQueued)

	f.clearKick()
	saved, err := f.tm.AddUserFiles(working.ID, stage(t, filepath.Join(root, "s1"), "a.txt", "b.txt"))
	if err != nil || len(saved) != 2 || !saved[0].FromUser() {
		t.Fatalf("%+v %v", saved, err)
	}
	dest := config.TaskFilesDir(root, f.p.ID, working.ID)
	pathA := "- " + filepath.Join(dest, saved[0].Stored) + " (a.txt)"
	// the note has absolute paths, so the agent can read them also from a run without a task
	if !undeliveredWith(t, f, f.rook, "The user attached 2 files to T-1:\n"+pathA) {
		und, _ := f.st.Undelivered(f.rook.ID)
		t.Fatalf("the note for Rook is missing: %+v", und)
	}
	if !f.kicked() {
		t.Fatal("a task in progress should have woken the team")
	}
	evs, _ := f.st.ListTaskEvents(working.ID)
	if last := evs[len(evs)-1]; last.Kind != "user_files" || last.Actor != "You" || !strings.Contains(last.Body, pathA) {
		t.Fatalf("event: %+v", last)
	}

	// a queued task does not need the note: the files go into its turn
	f.clearKick()
	before, _ := f.st.Undelivered(f.vera.ID)
	if _, err := f.tm.AddUserFiles(queued.ID, stage(t, filepath.Join(root, "s2"), "c.txt")); err != nil {
		t.Fatal(err)
	}
	if after, _ := f.st.Undelivered(f.vera.ID); len(after) != len(before) {
		t.Fatalf("extra note for a queued task: %+v", after)
	}
	if evs, _ := f.st.ListTaskEvents(queued.ID); evs[len(evs)-1].Kind != "user_files" {
		t.Fatalf("the event is missing: %+v", evs)
	}

	// a deleted task receives no files
	if err := f.st.ArchiveTasks([]int64{queued.ID}, queued.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AddUserFiles(queued.ID, stage(t, filepath.Join(root, "s3"), "d.txt")); !errors.Is(err, ErrArchived) {
		t.Fatalf("on a deleted one: %v", err)
	}
	if _, err := f.tm.AddUserFiles(9999, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing task: %v", err)
	}
}

// blocked: note + wake-up; review / done: only the event (no note, no wake-up)
func TestAddUserFilesByStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		note   bool
	}{
		{store.StatusBlocked, true},
		{store.StatusReview, false},
		{store.StatusDone, false},
		{store.StatusQueued, false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := setup(t)
			root := t.TempDir()
			f.tm.SetFilesRoot(root)
			task := f.task(t, "A", f.rook, tc.status)
			f.clearKick()
			before, _ := f.st.Undelivered(f.rook.ID)
			saved, err := f.tm.AddUserFiles(task.ID, stage(t, filepath.Join(root, "s"), "spec.pdf"))
			if err != nil {
				t.Fatal(err)
			}
			after, _ := f.st.Undelivered(f.rook.ID)
			if got := len(after) > len(before); got != tc.note {
				t.Fatalf("note: %v, want %v (%+v)", got, tc.note, after)
			}
			if f.kicked() != tc.note {
				t.Fatalf("kick: %v, want %v", f.kicked(), tc.note)
			}
			path := filepath.Join(config.TaskFilesDir(root, f.p.ID, task.ID), saved[0].Stored)
			evs, _ := f.st.ListTaskEvents(task.ID)
			if last := evs[len(evs)-1]; last.Kind != "user_files" || !strings.Contains(last.Body, path) {
				t.Fatalf("event: %+v", last)
			}
		})
	}
}

// any run of the project (and chat / notifications) can read task-files/
func TestTaskFilesDirOnEveryRun(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	if _, err := f.tm.UserMessage(f.lead.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	spec := f.fs.last(t, f.lead)
	dir := config.ProjectTaskFilesDir(root, f.p.ID)
	if !hasAddDir(spec.Args, dir) {
		t.Fatalf("missing --add-dir %s: %v", dir, spec.Args)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("the folder should have been created: %v", err)
	}
}

// a follow-up also sees the user's files from the continued task and from the parent
func TestFollowUpTurnListsContinuedFiles(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	origin := f.task(t, "Origin", f.lead, store.StatusDone)
	parent := f.task(t, "Parent", f.lead, store.StatusInProgress)
	fo, err := f.tm.AddUserFiles(origin.ID, stage(t, filepath.Join(root, "s1"), "origin.txt"))
	if err != nil {
		t.Fatal(err)
	}
	fp, err := f.tm.AddUserFiles(parent.ID, stage(t, filepath.Join(root, "s2"), "parent.txt"))
	if err != nil {
		t.Fatal(err)
	}
	follow := store.Task{ProjectID: f.p.ID, Title: "Follow", AssigneeID: f.rook.ID, CreatorID: &f.lead.ID,
		ThreadID: &origin.ID, ParentTaskID: &parent.ID}
	if err := f.st.CreateTask(&follow); err != nil {
		t.Fatal(err)
	}
	own, err := f.tm.AddUserFiles(follow.ID, stage(t, filepath.Join(root, "s3"), "own.txt"))
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	tr := turn(f.fs.last(t, f.rook))
	line := func(task store.Task, tf store.TaskFile) string {
		return "- " + filepath.Join(config.TaskFilesDir(root, f.p.ID, task.ID), tf.Stored) + " (" + tf.Name + ")"
	}
	want := "Files from the user (read them with Read):\n" + line(follow, own[0]) + "\n" + line(origin, fo[0]) + "\n" + line(parent, fp[0])
	if !strings.Contains(tr, want) {
		t.Fatalf("follow-up turn:\n%s\nwant\n%s", tr, want)
	}

	// the same task as thread and parent: only once
	follow2 := store.Task{ProjectID: f.p.ID, Title: "Follow2", AssigneeID: f.vera.ID, CreatorID: &f.lead.ID,
		ThreadID: &origin.ID, ParentTaskID: &origin.ID}
	if err := f.st.CreateTask(&follow2); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if tr := turn(f.fs.last(t, f.vera)); strings.Count(tr, "(origin.txt)") != 1 {
		t.Fatalf("duplicate:\n%s", tr)
	}
}

// at most 50 user files per task
func TestUserFilesCap(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	task := f.task(t, "A", f.rook, store.StatusQueued)
	names := make([]string, 49)
	for i := range names {
		names[i] = fmt.Sprintf("f%d.txt", i)
	}
	if _, err := f.tm.AddUserFiles(task.ID, stage(t, filepath.Join(root, "s1"), names...)); err != nil {
		t.Fatal(err)
	}
	var tm TooManyFilesError
	if _, err := f.tm.AddUserFiles(task.ID, stage(t, filepath.Join(root, "s2"), "x.txt", "y.txt")); !errors.As(err, &tm) ||
		!strings.Contains(err.Error(), "at most 50") {
		t.Fatalf("51 files: %v", err)
	}
	if _, err := f.tm.AddUserFiles(task.ID, stage(t, filepath.Join(root, "s3"), "z.txt")); err != nil {
		t.Fatalf("the 50th: %v", err)
	}
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprintf("m%d.txt", i)
	}
	if _, err := f.tm.UserCreateTaskWithFiles(f.p.ID, "B", "", f.rook.ID, 0, stage(t, filepath.Join(root, "s4"), many...)); !errors.As(err, &tm) {
		t.Fatalf("create with 51: %v", err)
	}
}

func TestReservedAgentName(t *testing.T) {
	for _, n := range []string{"You", "you", " YOU "} {
		a := store.Agent{Name: n, Model: "sonnet"}
		if err := CheckAgentFields(&a); err == nil || !strings.Contains(err.Error(), `"You" is reserved for the user`) {
			t.Fatalf("%q: %v", n, err)
		}
	}
	a := store.Agent{Name: "Yourself", Model: "sonnet"}
	if err := CheckAgentFields(&a); err != nil {
		t.Fatal(err)
	}
}
