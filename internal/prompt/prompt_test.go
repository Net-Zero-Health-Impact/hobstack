package prompt

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hobstack/internal/store"
)

var proj = store.Project{Name: "ApiUnit", Goal: "Import from OpenAPI 3.1", Context: "Stack: PHP 8.3"}

func ptrID(v int64) *int64 { return &v }

// the sentence for leads about lines of work (continues in create_task)
const continuesSentence = `When a new task continues earlier work (a fix after an audit, a follow-up of T-85), pass continues: "T-85" to mcp__team__create_task so it is grouped with it.`

func TestSystemRoles(t *testing.T) {
	a := store.Agent{Name: "Sub", Role: "Tech Lead", Background: "Knows Laravel.", DoneDef: "summary and changed files"}
	cases := []struct {
		name      string
		links     Links
		want, not []string
	}{
		{"worker", Links{BossName: "Atlas"},
			[]string{"# Role\nYou are Sub, Tech Lead, in the project ApiUnit. You report to Atlas.",
				"# When you finish a task\nCall mcp__team__report_done with: summary and changed files",
				"# How you work\nWork only on the task you received", "# Background\nKnows Laravel."},
			[]string{"create_task", "review_approve"}},
		{"sub-lead", Links{BossName: "Atlas", IsLead: true},
			[]string{"mcp__team__create_task", "stop without calling report_done", `"Takes"`, continuesSentence},
			[]string{"Work only on the task you received", "review_approve"}},
		{"root lead", Links{IsLead: true},
			[]string{"You report to the user.", "mcp__team__create_task", continuesSentence,
				"# When you finish\nWhen the goal is reached, write the user a summary. The summary includes: summary and changed files"},
			[]string{"report_done"}},
		{"reviewer", Links{BossName: "Atlas", IsReviewer: true},
			[]string{"mcp__team__review_approve", "mcp__team__review_reject", "Work only on the task you received",
				"Read the changed files to check the work; do not rely only on the summary."},
			[]string{"create_task", "continues:"}},
		{"solo", Links{},
			[]string{"You report to the user.", "You talk directly with the user"},
			[]string{"mcp__team__create_task", "report_done"}},
	}
	for _, c := range cases {
		got := System(proj, a, c.links)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q from:\n%s", c.name, w, got)
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: should not have %q in:\n%s", c.name, n, got)
			}
		}
	}
	if got := System(store.Project{Name: "X"}, store.Agent{Name: "A"}, Links{}); !strings.Contains(got, "You are A, agent, in the project X.") {
		t.Errorf("empty role: %s", got)
	}
	// lead root: the sentence about the summary appears only once
	if got := System(proj, a, Links{IsLead: true}); strings.Count(got, "write the user a summary") != 1 {
		t.Errorf("the sentence repeats:\n%s", got)
	}
}

func TestLinksFor(t *testing.T) {
	one, two := int64(1), int64(2)
	lead := store.Agent{ID: 1, Name: "Atlas"}
	sub := store.Agent{ID: 2, Name: "Sub", ParentID: &one}
	wes := store.Agent{ID: 3, Name: "Wes", ParentID: &two, ReviewerID: &one}
	team := []store.Agent{lead, sub, wes}
	cases := map[string]struct {
		a    store.Agent
		want Links
	}{
		"coordinator": {lead, Links{IsLead: true, IsReviewer: true, CanAddAgents: true}},
		"sub-lead":    {sub, Links{BossName: "Atlas", IsLead: true, CanAddAgents: true}},
		"worker":      {wes, Links{BossName: "Sub"}},
		"new agent":   {store.Agent{ParentID: &two}, Links{BossName: "Sub"}},
	}
	for name, c := range cases {
		if got := LinksFor(c.a, team); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestTeamBlock(t *testing.T) {
	got := Team([]Member{{Name: "Rook", Role: "Backend Dev", Responsibilities: "APIs and databases", Status: "Idle"}, {Name: "Vera"}})
	if got != "Your direct team:\n- Rook: Backend Dev, Idle\n  Takes: APIs and databases\n- Vera" {
		t.Fatalf("Team = %q", got)
	}
	if Team(nil) != "" {
		t.Fatal("an empty team must give an empty text")
	}
}

func TestContextAndTurns(t *testing.T) {
	c := TurnContext{
		Direct:    []Member{{Name: "Wes", Role: "Dev", Status: "Idle"}},
		Reviewees: []string{"Ana", "Ion"},
		OpenTasks: []OpenTask{{Ref: "T-1", Title: "Import", Done: 1, Total: 2}, {Ref: "T-4", Title: "Export"}},
	}
	ctx := "Your direct team:\n- Wes: Dev, Idle" +
		"\n\nYou review the work of: Ana, Ion" +
		"\n\nYour open tasks:\n- T-1: Import (subtasks done: 1 of 2)\n- T-4: Export (no subtasks yet)"
	if got := Context(c); got != ctx {
		t.Fatalf("Context =\n%s", got)
	}
	if Context(TurnContext{}) != "" {
		t.Fatal("empty context")
	}
	task := store.Task{Number: 3, Title: "Parser", Description: "Local only.", Feedback: "Tests are missing."}
	got := TaskTurn(c, task, []string{"T-5 [done] Lexer -> Wes"}, []string{"User: hurry up"}, nil)
	want := ctx + "\n\nTask T-3: Parser\nLocal only." +
		"\n\nSubtasks already created for this task (do not create them again):\n- T-5 [done] Lexer -> Wes" +
		"\n\nFeedback on the previous attempt:\nTests are missing." +
		"\n\nNotifications:\n- User: hurry up"
	if got != want {
		t.Fatalf("TaskTurn =\n%s\nwant\n%s", got, want)
	}
	if got := TaskTurn(TurnContext{}, store.Task{Number: 1, Title: "A"}, nil, nil, nil); got != "Task T-1: A" {
		t.Fatalf("simple: %q", got)
	}
	if got := NotifyTurn(TurnContext{}, []string{"hello"}, ""); got != "Notifications:\n- hello" {
		t.Fatalf("empty NotifyTurn: %q", got)
	}
	if got := NotifyTurn(c, []string{"x"}, ""); got != ctx+"\n\nNotifications:\n- x" {
		t.Fatalf("NotifyTurn: %q", got)
	}
}

func TestHashStable(t *testing.T) {
	if Hash("a") != Hash("a") || Hash("a") == Hash("b") || len(Hash("a")) != 64 {
		t.Fatal("Hash is not a stable sha256 hex")
	}
}

func TestSettings(t *testing.T) {
	var cfg struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(Settings([]string{"git", "write"}, nil, nil, nil, nil)), &cfg); err != nil {
		t.Fatal(err)
	}
	allow := cfg.Permissions.Allow
	for _, want := range []string{"Read", "Glob", "Grep", "mcp__team__*", "Edit", "Write", "Bash(git commit:*)"} {
		if !slices.Contains(allow, want) {
			t.Errorf("allow does not contain %s: %v", want, allow)
		}
	}
	for _, not := range []string{"Bash", "WebSearch"} {
		if slices.Contains(allow, not) {
			t.Errorf("allow should not contain %s", not)
		}
	}
	for _, want := range []string{"TaskCreate", "TodoWrite", "Agent", "Bash(npm install:*)"} {
		if !slices.Contains(cfg.Permissions.Deny, want) {
			t.Errorf("deny does not contain %s", want)
		}
	}
	// no tools: only reading + the team
	json.Unmarshal([]byte(Settings(nil, nil, nil, nil, nil)), &cfg)
	if len(cfg.Permissions.Allow) != 4 {
		t.Errorf("allow without tools = %v", cfg.Permissions.Allow)
	}
}

func TestMCPConfig(t *testing.T) {
	want := `{"mcpServers":{"team":{"type":"http","url":"http://127.0.0.1:7777/mcp/abc"}}}`
	if got := MCPConfig("http://127.0.0.1:7777/mcp/abc", nil); got != want {
		t.Fatalf("MCPConfig = %s", got)
	}
}

func TestSystemAskUser(t *testing.T) {
	for _, l := range []Links{{}, {IsLead: true}, {BossName: "Atlas"}, {BossName: "Atlas", IsReviewer: true}} {
		got := System(proj, store.Agent{Name: "A"}, l)
		if !strings.Contains(got, "mcp__team__ask_user") {
			t.Errorf("%+v: ask_user is missing", l)
		}
		has := strings.Contains(got, "Do not call report_done while you wait for the answer")
		if has != (l.BossName != "") {
			t.Errorf("%+v: howAskWait=%v", l, has)
		}
	}
}

// the worker is no longer sent to report_done for every doubt:
// what only the user can solve goes to ask_user
func TestWorkerUnclearUsesAskUser(t *testing.T) {
	got := System(proj, store.Agent{Name: "A"}, Links{BossName: "Atlas"})
	want := "If something is unclear or blocked and only the user can resolve it, use mcp__team__ask_user; " +
		"if it is a problem for your lead, call mcp__team__report_done explaining it. Do not guess."
	if !strings.Contains(got, want) {
		t.Fatalf("the rule for unclear cases is missing:\n%s", got)
	}
	if strings.Contains(got, "call mcp__team__report_done explaining the problem instead of guessing") {
		t.Fatal("the old text stayed")
	}
}

// autonomous mode: no mention of ask_user, instead the autonomy sentence
func TestSystemAutonomy(t *testing.T) {
	auto := proj
	auto.Autonomy = true
	a := store.Agent{Name: "A", Role: "Dev"}
	const want = "Full autonomy is on: the user will not answer questions. Make reasonable decisions yourself and state your assumptions in your report."
	for _, l := range []Links{{}, {IsLead: true}, {BossName: "Boss"}, {BossName: "Boss", IsLead: true}, {BossName: "Boss", IsReviewer: true}} {
		got := System(auto, a, l)
		if strings.Contains(got, "ask_user") || strings.Contains(got, "wait for the answer") {
			t.Errorf("%+v: ask_user in autonomous mode:\n%s", l, got)
		}
		if strings.Count(got, want) != 1 {
			t.Errorf("%+v: the autonomy sentence is missing:\n%s", l, got)
		}
		// normal mode stays unchanged
		if normal := System(proj, a, l); strings.Contains(normal, want) || !strings.Contains(normal, "mcp__team__ask_user") {
			t.Errorf("%+v: the normal mode changed:\n%s", l, normal)
		}
	}
	if got := System(auto, a, Links{BossName: "Boss"}); !strings.Contains(got, "call mcp__team__report_done explaining it") {
		t.Errorf("the autonomous worker still reports problems to the lead:\n%s", got)
	}
}

func TestSystemAddAgents(t *testing.T) {
	p := store.Project{Name: "P", Goal: "G"}
	lead := store.Agent{ID: 1, Name: "Lead"}
	worker := store.Agent{ID: 2, Name: "Rook", ParentID: ptrID(1)}
	team := []store.Agent{lead, worker}
	if l := LinksFor(lead, team); !l.CanAddAgents {
		t.Fatal("the root / lead can add agents")
	}
	if l := LinksFor(worker, team); l.CanAddAgents {
		t.Fatal("a worker with a boss cannot")
	}
	solo := store.Agent{ID: 3, Name: "Solo"}
	if l := LinksFor(solo, []store.Agent{solo}); !l.CanAddAgents {
		t.Fatal("a root without a team can")
	}
	if s := System(p, lead, LinksFor(lead, team)); !strings.Contains(s, "mcp__team__add_agent") || !strings.Contains(s, "mcp__team__remove_agent") {
		t.Fatalf("the lead must learn about add_agent:\n%s", s)
	}
	if s := System(p, worker, LinksFor(worker, team)); strings.Contains(s, "add_agent") {
		t.Fatal("the worker does not learn about add_agent")
	}
}

func TestSystemLinked(t *testing.T) {
	p := store.Project{Name: "P", Goal: "G"}
	lead := store.Agent{ID: 1, Name: "Lead"}
	worker := store.Agent{ID: 2, Name: "Rook", ParentID: ptrID(1)}
	team := []store.Agent{lead, worker}
	ll := LinksFor(lead, team)
	if s := System(p, lead, ll); strings.Contains(s, "list_linked_projects") {
		t.Fatal("without links nothing shows up")
	}
	ll.Linked = true
	s := System(p, lead, ll)
	for _, want := range []string{"mcp__team__list_linked_projects", "mcp__team__ask_project", "mcp__team__request_project_work", "mcp__team__reply_to_project"} {
		if !strings.Contains(s, want) {
			t.Fatalf("the root / lead must learn about %s:\n%s", want, s)
		}
	}
	wl := LinksFor(worker, team)
	wl.Linked = true
	s = System(p, worker, wl)
	if !strings.Contains(s, "mcp__team__ask_project") || strings.Contains(s, "request_project_work") || strings.Contains(s, "reply_to_project") {
		t.Fatalf("the worker only asks:\n%s", s)
	}
}

func TestLeftForUserInPrompt(t *testing.T) {
	worker := System(proj, store.Agent{Name: "A"}, Links{BossName: "Atlas"})
	sub := System(proj, store.Agent{Name: "S"}, Links{BossName: "Atlas", IsLead: true})
	root := System(proj, store.Agent{Name: "R"}, Links{IsLead: true})
	for name, got := range map[string]string{"worker": worker, "sub-lead": sub} {
		if !strings.Contains(got, "left_for_user") || !strings.Contains(got, "mcp__team__tick_left_for_user") {
			t.Fatalf("%s: the left_for_user rule is missing:\n%s", name, got)
		}
	}
	if strings.Contains(root, "left_for_user") {
		t.Fatal("the root does not leave items for the user")
	}
}

func TestFilesInPrompt(t *testing.T) {
	worker := System(proj, store.Agent{Name: "A"}, Links{BossName: "Atlas"})
	sub := System(proj, store.Agent{Name: "S"}, Links{BossName: "Atlas", IsLead: true})
	root := System(proj, store.Agent{Name: "R"}, Links{IsLead: true})
	for name, got := range map[string]string{"worker": worker, "sub-lead": sub} {
		if !strings.Contains(got, "list its path in files when you call report_done") || !strings.Contains(got, "or in the project files folder") {
			t.Fatalf("%s: the files rule is missing:\n%s", name, got)
		}
	}
	if strings.Contains(root, "in files when you call report_done") {
		t.Fatal("the root does not use report_done")
	}
}

func TestSystemBlockedCommands(t *testing.T) {
	p := store.Project{Name: "Shop"}
	a := store.Agent{Name: "Rook", Tools: []string{"shell"}}
	got := System(p, a, Links{BossName: "Lead", BlockedCommands: []string{"sudo", "docker"}})
	if !strings.Contains(got, "These commands are blocked in this project; do not try them: sudo, docker.") {
		t.Fatal(got)
	}
	if strings.Contains(System(p, a, Links{BossName: "Lead"}), "blocked in this project") {
		t.Fatal("without blocked commands the line does not show up")
	}
}

// the denials: in all modes, without ask_user (TestSystemAutonomy requires the autonomous mode not to mention it)
func TestSystemDenied(t *testing.T) {
	for _, p := range []store.Project{{Name: "X"}, {Name: "X", Autonomy: true}} {
		got := System(p, store.Agent{Name: "A"}, Links{BossName: "Boss"})
		if !strings.Contains(got, "Command and tool permissions are set in HobStack") || strings.Contains(got, "a decision, a permission") {
			t.Errorf("autonomy=%v:\n%s", p.Autonomy, got)
		}
	}
}

func TestReadOnlyTurnAndSolo(t *testing.T) {
	if !strings.Contains(ReadOnlyTurn, "mcp__team__start_task") || !strings.Contains(ReadOnlyTurn, "read-only") {
		t.Fatal(ReadOnlyTurn)
	}
	got := System(store.Project{Name: "X"}, store.Agent{Name: "A"}, Links{})
	if strings.Contains(got, "do the requested work") || !strings.Contains(got, "mcp__team__start_task") {
		t.Fatalf("%s", got)
	}
}

func TestLeftForUserUsesFollowUpTask(t *testing.T) {
	if !strings.Contains(howLeftForUser, "mcp__team__start_task") {
		t.Fatal(howLeftForUser)
	}
}

// the user's files appear after the task description, only when they exist
func TestTaskTurnUserFiles(t *testing.T) {
	task := store.Task{Number: 2, Title: "Logo", Description: "Use the brief."}
	files := []FileRef{{Name: "brief.pdf", Path: "/x/task-files/2/aa-brief.pdf"}, {Name: "colors.txt", Path: "/x/task-files/2/bb-colors.txt"}}
	got := TaskTurn(TurnContext{}, task, nil, []string{"n"}, files)
	want := "Task T-2: Logo\nUse the brief." +
		"\n\nFiles from the user (read them with Read):\n- /x/task-files/2/aa-brief.pdf (brief.pdf)\n- /x/task-files/2/bb-colors.txt (colors.txt)" +
		"\n\nNotifications:\n- n"
	if got != want {
		t.Fatalf("TaskTurn =\n%s\nwant\n%s", got, want)
	}
	if got := TaskTurn(TurnContext{}, task, nil, nil, []FileRef{}); strings.Contains(got, "Files from the user") {
		t.Fatalf("without files the block does not show up: %q", got)
	}
}

func TestTaskTurnUserFilesCap(t *testing.T) {
	var files []FileRef
	for i := 0; i < 53; i++ {
		files = append(files, FileRef{Name: fmt.Sprint(i), Path: fmt.Sprint("/t/", i)})
	}
	got := TaskTurn(TurnContext{}, store.Task{Number: 1, Title: "A"}, nil, nil, files)
	if strings.Count(got, "\n- /t/") != 50 || !strings.Contains(got, "- /t/49 (49)") || strings.Contains(got, "/t/50") ||
		!strings.Contains(got, "- ... and 3 more files") {
		t.Fatalf("the limit of 50:\n%s", got)
	}
}

func TestLeftForUserMentionsDecisionsAndSteps(t *testing.T) {
	if !strings.Contains(howLeftForUser, "decisions") || !strings.Contains(howLeftForUser, "user_steps") {
		t.Fatal(howLeftForUser)
	}
	got := System(store.Project{Name: "X"}, store.Agent{Name: "A", ParentID: ptrID(1)}, Links{BossName: "Boss"})
	if !strings.Contains(got, "user_steps") {
		t.Fatalf("%s", got)
	}
}

// the agents that write files learn that changes are made with Edit / Write (otherwise they do not show on the task with an exact diff)
func TestSystemEditsOnlyWithEditWrite(t *testing.T) {
	want := "Change files only with the Edit and Write tools, never through the shell"
	if got := System(proj, store.Agent{Name: "A", Tools: []string{"write", "shell"}}, Links{BossName: "Atlas"}); !strings.Contains(got, want) {
		t.Fatalf("the rule for the agent with write is missing:\n%s", got)
	}
	if got := System(proj, store.Agent{Name: "A", Tools: []string{"shell"}}, Links{BossName: "Atlas"}); strings.Contains(got, want) {
		t.Fatal("the agent without write does not get the rule")
	}
}

// user_steps: only what the agent could not do; with Full autonomy, once more, stricter
func TestSystemUserSteps(t *testing.T) {
	a := store.Agent{Name: "A", Role: "Dev"}
	const only = "user_steps are only for what you could not do yourself"
	const auto = "With full autonomy, run every command and check yourself"
	normal := System(proj, a, Links{BossName: "Boss"})
	if !strings.Contains(normal, only) || strings.Contains(normal, auto) || strings.Contains(normal, "steps only the user can do") {
		t.Fatalf("normal:\n%s", normal)
	}
	p := proj
	p.Autonomy = true
	if got := System(p, a, Links{BossName: "Boss"}); !strings.Contains(got, only) || !strings.Contains(got, auto) {
		t.Fatalf("autonomy:\n%s", got)
	}
}

func TestPriorBlockLimits(t *testing.T) {
	if got := PriorBlock("Earlier work in this thread:", nil); got != "" {
		t.Fatalf("without items: %q", got)
	}
	files := make([]string, 15)
	for i := range files {
		files[i] = fmt.Sprintf("src/f%02d.go", i)
	}
	got := PriorBlock("Earlier work in this thread:", []PriorTask{{
		Ref: "T-1", Title: "Login", Result: strings.Repeat("r", 3000), Files: files,
	}})
	if !strings.HasPrefix(got, "Earlier work in this thread:\nT-1: Login") {
		t.Fatalf("the start of the block:\n%s", got)
	}
	if !strings.Contains(got, strings.Repeat("r", 1500)+"...") || strings.Contains(got, strings.Repeat("r", 1501)) {
		t.Fatal("the report must be cut at 1500 characters + ...")
	}
	if !strings.Contains(got, "src/f09.go") || strings.Contains(got, "src/f10.go") || !strings.Contains(got, "- 5 more files") {
		t.Fatalf("files: max 10 + N more files:\n%s", got)
	}
	// MoreFiles (files already cut by the caller) are added up
	got = PriorBlock("X:", []PriorTask{{Ref: "T-2", Title: "A", Files: files[:2], MoreFiles: 3}})
	if !strings.Contains(got, "- 3 more files") {
		t.Fatalf("MoreFiles:\n%s", got)
	}

	var items []PriorTask
	for i := 1; i <= 5; i++ {
		items = append(items, PriorTask{Ref: fmt.Sprintf("T-%d", i), Title: "Long", Description: strings.Repeat("d", 1500), Result: strings.Repeat("r", 3000), Files: files})
	}
	got = PriorBlock("Earlier work in this thread:", items)
	if len(got) > 6000 {
		t.Fatalf("the block has %d characters, max 6000", len(got))
	}
	if !strings.Contains(got, "T-1: Long") || strings.Contains(got, "T-5: Long") {
		t.Fatal("the last tasks are cut, the first stays")
	}
}

func TestNotifyTurnWithParents(t *testing.T) {
	parents := "Parent task T-10: Checkout\nPay with card."
	got := NotifyTurn(TurnContext{}, []string{"Rook finished T-11"}, parents)
	want := parents + "\n\nNotifications:\n- Rook finished T-11"
	if got != want {
		t.Fatalf("NotifyTurn =\n%s\nwant\n%s", got, want)
	}
}

func TestHandoverTurn(t *testing.T) {
	want := "Your session is being cleared to save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory: lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary. Do not start other work. Reply with one line when done."
	got := HandoverTurn(TurnContext{OpenTasks: []OpenTask{{Ref: "T-3", Title: "Checkout"}}}, "")
	if !strings.Contains(got, want) || !strings.Contains(got, "T-3: Checkout") {
		t.Fatalf("HandoverTurn:\n%s", got)
	}
	if got := HandoverTurn(TurnContext{}, "Keys: lessons.rook.<topic>"); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "Keys: lessons.rook.<topic>") {
		t.Fatalf("HandoverTurn with memory:\n%s", got)
	}
}

func TestShortTokens(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 950: "950", 1000: "1K", 182400: "182K", 214000: "214K", 999700: "1M", 1000000: "1M", 1500000: "1.5M"} {
		if got := ShortTokens(n); got != want {
			t.Errorf("ShortTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

// agents with Shell are told to keep commands verifiable: Claude Code refuses `rm` together with `bash -c` / `$(...)`
func TestSystemSimpleShellCommands(t *testing.T) {
	want := "Keep each Bash command simple"
	if got := System(proj, store.Agent{Name: "A", Tools: []string{"shell"}}, Links{BossName: "Atlas"}); !strings.Contains(got, want) {
		t.Fatalf("the rule for the agent with shell is missing:\n%s", got)
	}
	if got := System(proj, store.Agent{Name: "A", Tools: []string{"write"}}, Links{BossName: "Atlas"}); strings.Contains(got, want) {
		t.Fatal("the agent without shell does not get the rule")
	}
}
