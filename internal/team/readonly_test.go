package team

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// allowOf returns permissions.allow from a run's --settings.
func allowOf(t *testing.T, spec runner.Spec) []string {
	t.Helper()
	var cfg struct {
		Permissions struct{ Allow []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(argAfter(spec.Args, "--settings")), &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg.Permissions.Allow
}

// chatRun: the user writes to the agent in chat; returns the started (active) run.
func chatRun(t *testing.T, f *fixture, a store.Agent, text string) runner.Spec {
	t.Helper()
	f.tm.work.Lock()
	_, err := f.tm.addUserMessage(a, text, nil, false, false)
	f.tm.work.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	return f.fs.last(t, a)
}

func TestChatRunIsReadOnly(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write", "shell", "git"}
	f.st.UpdateAgent(f.rook)
	run := chatRun(t, f, f.rook, "change the discount rule")
	allow := allowOf(t, run)
	for _, a := range allow {
		if strings.HasPrefix(a, "Edit") || strings.HasPrefix(a, "Write") || a == "Bash(git commit:*)" {
			t.Fatalf("%s in allow in a chat run: %v", a, allow)
		}
	}
	// the shell stays in chat (checks), through the command rules
	if !slices.Contains(allow, "mcp__team__*") || !slices.Contains(allow, "Bash") || !slices.Contains(allow, "Bash(git log:*)") {
		t.Fatalf("%v", allow)
	}
	if !strings.Contains(argAfter(run.Args, "-p"), prompt.ReadOnlyTurn) {
		t.Fatal("the read-only line is missing from the turn")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone})
	// the run on a task has the full tools
	f.task(t, "Change", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	work := f.fs.last(t, f.rook)
	if !slices.Contains(allowOf(t, work), "Bash") || strings.Contains(argAfter(work.Args, "-p"), prompt.ReadOnlyTurn) {
		t.Fatalf("task run: %v", allowOf(t, work))
	}
}

// chat -> task: the same system prompt, so the same Claude session (--resume)
func TestReadOnlyRunKeepsSession(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write", "shell"}
	f.st.UpdateAgent(f.rook)
	run := chatRun(t, f, f.rook, "hi")
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone, SessionID: "s-1"})
	f.task(t, "Change", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	work := f.fs.last(t, f.rook)
	if argAfter(work.Args, "--append-system-prompt") != argAfter(run.Args, "--append-system-prompt") || argAfter(work.Args, "--resume") != "s-1" {
		t.Fatalf("the session does not continue: resume=%q", argAfter(work.Args, "--resume"))
	}
}

// write refusals from a run without a task are intentional (Bash only without shell); WebFetch still makes a request
func TestChatRunWriteDenialsMakeNoRequest(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"write"}
	f.st.UpdateAgent(f.rook)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID}, f.rook, []runner.Denial{
		{Tool: "Edit", Detail: "app/x.php"}, {Tool: "Write", Detail: "a"}, {Tool: "NotebookEdit"}, {Tool: "Bash", Detail: "php artisan test"},
		{Tool: "WebFetch", Detail: "https://x.dev"},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Tool != "WebFetch" {
		t.Fatalf("%+v", reqs)
	}
}

// with shell, chat runs commands through rules: Ask makes a chat request, and the approval enters the next chat run
func TestChatRunShellFollowsRules(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"shell"}
	f.st.UpdateAgent(f.rook)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID}, f.rook, []runner.Denial{
		{Tool: "Bash", Detail: "git push origin main"}, {Tool: "Bash", Detail: "sudo ls"},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Prefix != "git push" || reqs[0].TaskID != nil {
		t.Fatalf("only git push (Ask) makes a chat request: %+v", reqs)
	}
	if err := f.tm.AllowCommandForTask(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.rook)
	if allow := allowOf(t, run); !slices.Contains(allow, "Bash") || !slices.Contains(allow, "Bash(git push:*)") {
		t.Fatalf("the chat run lacks the shell and the grant: %v", allow)
	}
}
