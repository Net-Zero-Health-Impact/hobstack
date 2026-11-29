# Command approvals per task — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A command approval from "Needs you" holds for the whole task (or for the chat until New chat), also works for agents without Shell and always wakes the agent.

**Architecture:** `command_grants` gets `task_id` and is no longer consumed; when a run starts, the task's (or chat's) grants go into `--settings` as `Bash(<prefix>:*)` in allow and remove the Ask prefixes from deny. The Bash denials of agents without Shell are split into pieces into requests per prefix (`prompt.NoShellRequests`), with a new kind of request (`access_requests.kind = 'command'`). Enable Shell / Allow package installs move into team and wake the agent.

**Tech Stack:** Go (stdlib, modernc.org/sqlite), JS vanilla in `internal/web/static/js`.

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md`

## Global Constraints

- `go vet ./...` and `go build -race ./...` must pass; `go test ./...` green.
- JS: copy the file as `.mjs` and run `node --check` (on `.js` it does not catch syntax errors).
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- Everything the user sees and the agents' prompts: English. Code comments: Romanian, without diacritics.
- New dependencies: none.
- Block and the fixed denials (`denyFor`) cannot be bypassed by a grant: deny wins in Claude Code.
- Commits in the repo's style: `zona: descriere scurta in romana`.

## Review Focus

1. A grant on a task must NOT reach the agent's runs on another task or in chat (and vice versa: the chat grant does not enter tasks) — test in Task 1.
2. A compound command by an agent without Shell (`cd app && git stash push`) — the pieces already allowed make no request, the rest make one request each; with no piece recognized the tool request (Enable Shell) stays — test in Task 2 (`TestNoShellRequests`).
3. Approving a computed prefix that in the meantime ended up on Block (or is a fixed denial, e.g. `npm install` without `packages`) is refused with 409, it does not create a grant — test in Task 3.
4. "Allow in this project" / "Block" on a `command` request (agent without Shell) return 409 with a clear message, they do not write a rule without effect — test in Task 3.
5. An In progress task with an open access request is not nudged by the stuck-task detector (otherwise the agent is refused again) — test in Task 4.

---

### Task 1: Grants per task (store, run, Allow on T-N)

**Files:**
- Create: `internal/store/migrations/028_task_grants.sql`
- Modify: `internal/store/commands.go` (AddCommandGrant, CommandGrants replaces TakeCommandGrants)
- Modify: `internal/store/access.go` (constants AccessTool/AccessAsk/AccessCommand, the Kind field, RecordCommandRequest, HasOpenAccessRequest)
- Modify: `internal/store/chat.go` (`newChatTx` deletes the chat grants)
- Modify: `internal/team/run.go:154-186` (the grants at start, without restoring)
- Modify: `internal/team/commands.go` (AllowCommandOnce -> AllowCommandForTask)
- Modify: `internal/web/server.go:147`, `internal/web/api_commands.go:119-121` (the allow-task route)
- Modify: `internal/web/static/js/access.js:30` (the label + the route)
- Test: `internal/store/commands_test.go`, `internal/team/commands_test.go`, `internal/web/commands_test.go`

**Interfaces:**
- Produces:
  - `store.AccessTool = ""`, `store.AccessAsk = "ask"`, `store.AccessCommand = "command"`; `AccessRequest.Kind string` (json `kind`)
  - `(*Store) AddCommandGrant(projectID, agentID int64, taskID *int64, prefix string) error`
  - `(*Store) CommandGrants(agentID, taskID int64) ([]string, error)` — taskID 0 = the chat grants
  - `(*Store) RecordCommandRequest(projectID, agentID int64, taskID *int64, detail, prefix string) error`
  - `(*Store) HasOpenAccessRequest(agentID, taskID int64) (bool, error)`
  - `(*Team) AllowCommandForTask(accessID int64) error`
  - `POST /api/access/{id}/allow-task` (replaces `allow-once`)

- [ ] **Step 1: The migration**

`internal/store/migrations/028_task_grants.sql`:

```sql
-- The grants from "Needs you" hold for the whole task (task_id) or for the chat (NULL, until New chat); they are no longer consumed.
DROP INDEX command_grants_open;
DELETE FROM command_grants WHERE used_at IS NOT NULL;
ALTER TABLE command_grants DROP COLUMN used_at;
ALTER TABLE command_grants ADD COLUMN task_id INTEGER REFERENCES tasks(id) ON DELETE CASCADE;
CREATE INDEX command_grants_agent ON command_grants(agent_id, task_id);

-- the kind of access request: '' = denied tool, 'ask' = command on an Ask rule,
-- 'command' = command outside the tools of an agent without Shell (computed prefix)
ALTER TABLE access_requests ADD COLUMN kind TEXT NOT NULL DEFAULT '';
UPDATE access_requests SET kind = 'ask' WHERE prefix <> '';
```

- [ ] **Step 2: The store tests (they fail)**

In `internal/store/commands_test.go`, in `TestCommandRulesAndGrants` replace the block `// grant-uri: luate o singura data` (the two `TakeCommandGrants`) with:

```go
	// grants: on a task or on chat (task 0), without consumption, without duplicates
	task := Task{ProjectID: p.ID, Title: "t", AssigneeID: lead.ID}
	if err := s.CreateTask(&task); err != nil {
		t.Fatal(err)
	}
	s.AddCommandGrant(p.ID, lead.ID, &task.ID, "git push")
	s.AddCommandGrant(p.ID, lead.ID, &task.ID, "git push")
	s.AddCommandGrant(p.ID, lead.ID, nil, "git stash")
	for i := 0; i < 2; i++ {
		if g, _ := s.CommandGrants(lead.ID, task.ID); len(g) != 1 || g[0] != "git push" {
			t.Fatalf("task, citirea %d: %v", i, g)
		}
	}
	if g, _ := s.CommandGrants(lead.ID, 0); len(g) != 1 || g[0] != "git stash" {
		t.Fatalf("chat: %v", g)
	}
	if g, _ := s.CommandGrants(lead.ID, task.ID+999); len(g) != 0 {
		t.Fatalf("alt task: %v", g)
	}
	// New chat deletes only the chat grants
	if _, err := s.StartNewChat(lead.ID, "New chat started."); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.CommandGrants(lead.ID, 0); len(g) != 0 {
		t.Fatalf("chat dupa New chat: %v", g)
	}
	if g, _ := s.CommandGrants(lead.ID, task.ID); len(g) != 1 {
		t.Fatalf("task dupa New chat: %v", g)
	}
```

And add after the block `// cereri: ...` (before `DeleteProject`):

```go
	// the kind of request: Ask for a prefix, tool without prefix, command through RecordCommandRequest
	s.RecordCommandRequest(p.ID, lead.ID, &task.ID, "git stash push -u", "git stash")
	s.RecordCommandRequest(p.ID, lead.ID, &task.ID, "git stash pop", "git stash")
	s.RecordAccessDenial(p.ID, lead.ID, nil, "WebFetch", "https://x.dev", "")
	reqs, _ = s.ListOpenAccessRequests(p.ID)
	kinds := map[string]string{}
	for _, r := range reqs {
		kinds[r.Tool+"|"+r.Prefix] = r.Kind
	}
	if kinds["Bash|git push"] != AccessAsk || kinds["Bash|git stash"] != AccessCommand || kinds["WebFetch|"] != AccessTool || len(reqs) != 4 {
		t.Fatalf("%+v", reqs)
	}
	if ok, _ := s.HasOpenAccessRequest(lead.ID, task.ID); !ok {
		t.Fatal("cererea pe task nu e gasita")
	}
	if ok, _ := s.HasOpenAccessRequest(lead.ID, task.ID+999); ok {
		t.Fatal("cerere pe alt task")
	}
```

- [ ] **Step 3: Run, check that it fails**

Run: `go test ./internal/store/ -run TestCommandRulesAndGrants`
Expected: FAIL at compile time (`CommandGrants`, `RecordCommandRequest`, `HasOpenAccessRequest`, `AccessAsk` undefined).

- [ ] **Step 4: The implementation in store**

`internal/store/commands.go` — replace `AddCommandGrant` and `TakeCommandGrants`:

```go
// AddCommandGrant allows the agent's prefix on a task (taskID nil = in chat, until New chat).
// The same grant twice does not make a new row.
func (s *Store) AddCommandGrant(projectID, agentID int64, taskID *int64, prefix string) error {
	_, err := s.db.Exec(`INSERT INTO command_grants (project_id, agent_id, task_id, prefix, created_at)
		SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS
		(SELECT 1 FROM command_grants WHERE agent_id = ? AND task_id IS ? AND prefix = ?)`,
		projectID, agentID, nullPtr(taskID), prefix, now(), agentID, nullPtr(taskID), prefix)
	return err
}

// CommandGrants returns the prefixes allowed to the agent for a run on the given task
// (taskID 0 = a run without a task, i.e. the chat grants). They are not consumed: they hold as long as the task does.
func (s *Store) CommandGrants(agentID, taskID int64) ([]string, error) {
	var tid any // NULL for chat
	if taskID != 0 {
		tid = taskID
	}
	rows, err := s.db.Query(`SELECT DISTINCT prefix FROM command_grants WHERE agent_id = ? AND task_id IS ? ORDER BY prefix`,
		agentID, tid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
```

`internal/store/access.go`:
- after `import`, add:

```go
// The kinds of an access request (access_requests.kind).
const (
	AccessTool    = ""        // a denied tool (Bash without Shell, WebFetch...): Enable Shell / packages
	AccessAsk     = "ask"     // a command on an Ask rule: the rule's prefix
	AccessCommand = "command" // a command outside the tools of an agent without Shell: computed prefix
)
```

- in `AccessRequest` add after `Prefix`: `Kind string `json:"kind"` // AccessTool / AccessAsk / AccessCommand`
- `accessCols` becomes `id, project_id, agent_id, task_id, tool, detail, prefix, kind, count, dismissed, created_at, updated_at`; in `scanAccessRequest` scan `&r.Kind` after `&r.Prefix`.
- `RecordAccessDenial` becomes a wrapper, and the logic goes into `recordAccess` with `kind` in the lookup and the insert:

```go
// RecordAccessDenial records a denial of a tool (prefix "") or of a command on an Ask rule (the rule's prefix).
func (s *Store) RecordAccessDenial(projectID, agentID int64, taskID *int64, tool, detail, prefix string) error {
	kind := AccessTool
	if prefix != "" {
		kind = AccessAsk
	}
	return s.recordAccess(projectID, agentID, taskID, tool, detail, prefix, kind)
}

// RecordCommandRequest records a command refused to an agent without Shell, on the computed prefix.
func (s *Store) RecordCommandRequest(projectID, agentID int64, taskID *int64, detail, prefix string) error {
	return s.recordAccess(projectID, agentID, taskID, "Bash", detail, prefix, AccessCommand)
}
```

`recordAccess` = the old body of `RecordAccessDenial`, with `AND kind = ?` in the SELECT and `kind` in the INSERT
(`INSERT INTO access_requests (project_id, agent_id, task_id, tool, detail, prefix, kind, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`).

- at the end:

```go
// HasOpenAccessRequest says whether the agent is waiting for an approval on the task (an open request).
func (s *Store) HasOpenAccessRequest(agentID, taskID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM access_requests WHERE agent_id = ? AND task_id = ? AND dismissed = 0)`,
		agentID, taskID).Scan(&ok)
	return ok, err
}
```

`internal/store/chat.go`, in `newChatTx`, after `UPDATE agents ...`:

```go
	// chat grants hold until New chat (and until the account changes, which resets the sessions)
	if _, err := tx.Exec(`DELETE FROM command_grants WHERE agent_id = ? AND task_id IS NULL`, agentID); err != nil {
		return 0, "", err
	}
```

- [ ] **Step 5: Run the store tests**

Run: `go test ./internal/store/`
Expected: PASS.

- [ ] **Step 6: The team tests (they fail)**

In `internal/team/commands_test.go`:
- delete `TestGrantRestoredWhenStartFails` (nothing is consumed anymore);
- in `TestAskDenialAllowOnceAndProject`: `f.tm.AllowCommandOnce` -> `f.tm.AllowCommandForTask`, and `"allowed once"` -> `"allowed on T-1"`;
- in `TestBlockCommandAndNonCommandRequest` and `TestAllowOnceGrantLifecycle`: `AllowCommandOnce` -> `AllowCommandForTask`;
- in `TestAllowRefusedWhenRuleNoLongerAsk`: the list of actions becomes `{f.tm.AllowCommandForTask, f.tm.AllowCommandInProject}`, `f.st.TakeCommandGrants(f.rook.ID)` -> `f.st.CommandGrants(f.rook.ID, task.ID)`, and `f.st.AddCommandGrant(f.p.ID, f.rook.ID, "git push")` -> `f.st.AddCommandGrant(f.p.ID, f.rook.ID, &task2.ID, "git push")` (move `task2 := ...` earlier and delete `_ = task2`);
- replace the end of `TestAllowOnceGrantLifecycle` (from `f.fs.finish(run.ID, ...)` to the end) with:

```go
	f.fs.finish(run.ID, runner.Outcome{Status: store.RunDone})
	// a run in chat (without a task) does not receive the task's grant
	f.tm.work.Lock()
	_, err := f.tm.addUserMessage(f.rook, "again", nil, false, false)
	f.tm.work.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tm.Reconcile(f.p.ID); err != nil {
		t.Fatal(err)
	}
	chat := f.fs.last(t, f.rook)
	if chat.ID == run.ID {
		t.Fatal("nu a pornit run-ul de chat")
	}
	if !strings.Contains(argAfter(chat.Args, "--settings"), "Bash(git push:*)") {
		t.Fatal("grant-ul task-ului a ajuns in chat")
	}
	f.fs.finish(chat.ID, runner.Outcome{Status: store.RunDone})
	// a second run on the same task: the grant holds
	got, _ := f.st.GetTask(task.ID)
	got.Status = store.StatusQueued
	f.st.SaveTask(&got)
	if err := f.tm.Reconcile(f.p.ID); err != nil {
		t.Fatal(err)
	}
	again := f.fs.last(t, f.rook)
	if again.ID == chat.ID || strings.Contains(argAfter(again.Args, "--settings"), "Bash(git push:*)") {
		t.Fatal("grant-ul nu a tinut pe al doilea run al task-ului")
	}
```

(`Bash(git push:*)` in settings = in deny: without a grant it appears, with a grant it disappears. The step with the "again" message is the one from the old test: after the first run the task is no longer Queued, so `Reconcile` starts the chat run.)

- [ ] **Step 7: Run, check that it fails**

Run: `go test ./internal/team/ -run 'Allow|Grant|Ask|Block'`
Expected: FAIL at compile time (`AllowCommandForTask` undefined; `TakeCommandGrants` no longer exists in `run.go`).

- [ ] **Step 8: The implementation in team**

`internal/team/run.go` — replace the block from the comment `// grant-urile "Allow once" ...` to `cmdDeny := ...`:

```go
	// the grants from "Needs you": those of the run's task, or chat ones (taskID 0); they are not consumed
	granted, err := t.st.CommandGrants(a.ID, taskID)
	if err != nil {
		log.Printf("agent %d: command grants: %v", a.ID, err)
		granted = nil
	}
	cmdDeny := prompt.DenyPrefixes(rules, granted)
```

and delete the loop `for _, g := range granted { ... AddCommandGrant ... }` from the error branch of `t.runs.Start`.

`internal/team/commands.go` — replace `AllowCommandOnce`:

```go
// AllowCommandForTask allows the agent's prefix on the request's task (without a task: in chat, until New chat).
func (t *Team) AllowCommandForTask(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		how := "allowed in this chat"
		if r.TaskID != nil {
			task, err := t.st.GetTask(*r.TaskID)
			if err != nil {
				return "", err
			}
			how = "allowed on " + task.Ref()
		}
		return how, t.st.AddCommandGrant(r.ProjectID, r.AgentID, r.TaskID, r.Prefix)
	}, true, false)
}
```

- [ ] **Step 9: Web + UI**

`internal/web/server.go:147`: `mux.HandleFunc("POST /api/access/{id}/allow-task", s.allowCommandTask)`.
`internal/web/api_commands.go`: rename `allowCommandOnce` to `allowCommandTask`, with `s.team.AllowCommandForTask`.
`internal/web/commands_test.go`: replace `allow-once` with `allow-task` (lines 58 and 73).
`internal/web/static/js/access.js:30`:

```js
        act(`Allow "${r.prefix}" ${r.ref ? `on ${r.ref}` : "in this chat"}`, "btn small primary", `/api/access/${r.id}/allow-task`),
```

- [ ] **Step 10: Verification**

Run: `go vet ./... && go test ./internal/store/ ./internal/team/ ./internal/web/ && cp internal/web/static/js/access.js /tmp/access.mjs && node --check /tmp/access.mjs`
Expected: PASS, no output from node.

- [ ] **Step 11: Commit**

```bash
git add internal/store internal/team internal/web
git commit -m "commands: grants from Needs you hold for the whole task (or for the chat until New chat)"
```

---

### Task 2: Prompt — the computed prefix and the grants in allow

**Files:**
- Modify: `internal/prompt/commands.go` (CommandPrefix, BashAllowed, Request, NoShellRequests)
- Modify: `internal/prompt/settings.go` (`Settings` gets `granted`)
- Modify: `internal/team/run.go` (`args` passes `granted`)
- Test: `internal/prompt/commands_test.go`, `internal/prompt/settings_test.go`, `internal/prompt/prompt_test.go`, `internal/prompt/folders_test.go`

**Interfaces:**
- Consumes: `store.AccessTool`, `store.AccessAsk`, `store.AccessCommand` (Task 1)
- Produces:
  - `prompt.CommandPrefix(cmd string) string`
  - `prompt.BashAllowed(cmd string, tools, granted []string) bool`
  - `type prompt.Request struct{ Prefix, Kind string }`
  - `prompt.NoShellRequests(cmd string, tools []string, rules []store.CommandRule, granted []string) (reqs []Request, blocked bool)`
  - `prompt.Settings(tools []string, home string, extraAllow, cmdDeny, granted []string) string`

- [ ] **Step 1: The tests (they fail)**

Add to `internal/prompt/commands_test.go`:

```go
func TestCommandPrefix(t *testing.T) {
	for in, want := range map[string]string{
		`git stash push -u -m "x" -- app/`: "git stash",
		"ls -la":                           "ls",
		"php artisan migrate --force":      "php artisan migrate",
		"php -v":                           "php",
		"git -C dir status":                "git",
		"npx prettier --write .":           "npx prettier",
		"./vendor/bin/phpunit --filter X":  "./vendor/bin/phpunit",
		"":                                 "",
	} {
		if got := CommandPrefix(in); got != want {
			t.Errorf("%q: %q, vrea %q", in, got, want)
		}
	}
}

func TestNoShellRequests(t *testing.T) {
	rules := []store.CommandRule{{Prefix: "git push", Mode: store.CmdAsk}, {Prefix: "sudo", Mode: store.CmdBlock}}
	git := []string{"git"}
	cases := []struct {
		cmd     string
		tools   []string
		granted []string
		want    []Request
		blocked bool
	}{
		// git stash is not in the git tool: computed prefix
		{"git stash push -u", git, nil, []Request{{"git stash", store.AccessCommand}}, false},
		// the allowed piece (git status) makes no request
		{"git status && git stash", git, nil, []Request{{"git stash", store.AccessCommand}}, false},
		// with a grant: nothing to ask, the tool request stays (Enable Shell)
		{"git stash", git, []string{"git stash"}, []Request{{"", store.AccessTool}}, false},
		// Ask rule: the rule's prefix
		{"git push origin main", git, nil, []Request{{"git push", store.AccessAsk}}, false},
		// Block: no request
		{"sudo ls", git, nil, nil, true},
		// fixed denial (install without packages): tool request
		{"npm install x", git, nil, []Request{{"", store.AccessTool}}, false},
		// two unknown pieces, without duplicates
		{"cd app && make build && make test", nil, nil, []Request{{"cd", store.AccessCommand}, {"make build", store.AccessCommand}, {"make test", store.AccessCommand}}, false},
	}
	for _, c := range cases {
		got, blocked := NoShellRequests(c.cmd, c.tools, rules, c.granted)
		if !slices.Equal(got, c.want) || blocked != c.blocked {
			t.Errorf("%q: %+v %v, vrea %+v %v", c.cmd, got, blocked, c.want, c.blocked)
		}
	}
}
```

(add `"slices"` to the import if it is missing.)

Add to `internal/prompt/settings_test.go`:

```go
func TestSettingsGranted(t *testing.T) {
	raw := Settings([]string{"git"}, "", nil, []string{"sudo"}, []string{"git stash", "sudo", "bad)*"})
	var cfg struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Permissions.Allow, "Bash(git stash:*)") {
		t.Fatalf("grant-ul lipseste din allow: %s", raw)
	}
	// Block stays in deny even if it also appears in the grants (deny wins in claude)
	if !slices.Contains(cfg.Permissions.Deny, "Bash(sudo:*)") {
		t.Fatalf("%s", raw)
	}
	if strings.Contains(raw, "bad)") {
		t.Fatalf("prefix invalid acceptat: %s", raw)
	}
}
```

(add `"encoding/json"` and `"slices"` to the imports of `settings_test.go` if they are missing.)

And in all the existing calls `Settings(a, b, c, d)` in `prompt_test.go`, `settings_test.go`, `folders_test.go` add a fifth argument `nil`.

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/prompt/`
Expected: FAIL at compile time (`CommandPrefix`, `NoShellRequests`, `Request` undefined; `Settings` with too many arguments).

- [ ] **Step 3: The implementation**

`internal/prompt/commands.go` (add `"regexp"` to the import if it is missing):

```go
// subcommandTools: tools where the second word is a subcommand (git stash, npm run...).
var subcommandTools = map[string]bool{
	"git": true, "npm": true, "npx": true, "pnpm": true, "yarn": true, "composer": true,
	"go": true, "docker": true, "cargo": true, "make": true, "kubectl": true,
}

var subcommandWord = regexp.MustCompile(`^[a-z][a-z0-9:-]*$`)

// CommandPrefix: the prefix you approve for a command (one piece, without && / |):
// the first word, plus the subcommand for tools with subcommands ("git stash", "php artisan migrate").
// A flag in place of the subcommand ("git -C dir ...") leaves only the first word.
func CommandPrefix(cmd string) string {
	words := strings.Fields(cmd)
	if len(words) == 0 {
		return ""
	}
	n := 1
	switch {
	case words[0] == "php" && len(words) > 1 && words[1] == "artisan":
		n = 2
	case !subcommandTools[words[0]]:
		return words[0]
	}
	if len(words) > n && subcommandWord.MatchString(words[n]) {
		n++
	}
	return strings.Join(words[:n], " ")
}

// BashAllowed says whether a piece of a command is allowed to the agent: with Shell anything,
// otherwise what its tools allow (git -> git status...) and the grants.
func BashAllowed(cmd string, tools, granted []string) bool {
	if slices.Contains(tools, "shell") {
		return true
	}
	var rules []string
	for _, name := range tools {
		rules = append(rules, toolRules[name]...)
	}
	for _, g := range granted {
		rules = append(rules, "Bash("+g+":*)")
	}
	return bashMatches(cmd, rules)
}

// Request: a request for "Needs you" from a refused command (Kind = store.Access*).
type Request struct {
	Prefix string
	Kind   string
}

// NoShellRequests splits the command refused to an agent without Shell into requests, by pieces:
// Block rule = no request (blocked); Ask rule = the rule's prefix (if it has no grant yet);
// fixed denial (npm install without packages) = tool request; allowed piece = nothing;
// otherwise the computed prefix. With no request and no Block the tool request (Enable Shell) stays,
// so the user sees the denial.
func NoShellRequests(cmd string, tools []string, rules []store.CommandRule, granted []string) (reqs []Request, blocked bool) {
	add := func(r Request) {
		if !slices.Contains(reqs, r) {
			reqs = append(reqs, r)
		}
	}
	for _, part := range splitCommand(cmd) {
		mode, pfx := MatchCommand(part, rules)
		if mode != store.CmdBlock && mode != store.CmdAsk {
			mode, pfx = DenyingRule(part, rules)
		}
		switch {
		case mode == store.CmdBlock:
			blocked = true
		case mode == store.CmdAsk:
			if !slices.Contains(granted, pfx) {
				add(Request{pfx, store.AccessAsk})
			}
		case bashMatches(part, denyFor(tools)):
			add(Request{"", store.AccessTool})
		case BashAllowed(part, tools, granted):
			// already allowed
		default:
			add(Request{CommandPrefix(part), store.AccessCommand})
		}
	}
	if len(reqs) == 0 && !blocked {
		reqs = []Request{{"", store.AccessTool}}
	}
	return reqs, blocked
}
```

`internal/prompt/settings.go` — the signature and the comment of `Settings`:

```go
// granted: the prefixes approved from "Needs you" for this run, put in allow as Bash(prefix:*)
// (also for agents without Shell). A deny (Block, fixed denial) still wins.
func Settings(tools []string, home string, extraAllow, cmdDeny, granted []string) string {
```

and, after the loop `for _, name := range ValidTools { ... }`:

```go
	for _, g := range granted {
		// the prefixes come from rules or from CommandPrefix; nothing that could break out of Bash(...:*)
		if g != "" && !strings.ContainsAny(g, "()*") {
			allow = append(allow, "Bash("+g+":*)")
		}
	}
```

`internal/team/run.go`: `t.args(...)` gets `granted []string` after `cmdDeny` (the call in `startRun`: `t.args(p, a, system, turn, mcpCfg, resume, libBuild, cmdDeny, granted)`) and passes it to `prompt.Settings(a.Tools, store.HomeFolder(a, p.Folders).Path, lb.Allow, cmdDeny, granted)`. Also look for other calls of `t.args` (`grep -n "t.args(" internal/team/*.go`) and add `nil`.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/prompt/ ./internal/team/`
Expected: PASS.

- [ ] **Step 5: Team test: a grant to an agent without Shell reaches allow**

Add to `internal/team/commands_test.go`:

```go
func TestTaskGrantAllowsCommandWithoutShell(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Stash", f.rook, store.StatusQueued)
	f.st.AddCommandGrant(f.p.ID, f.rook.ID, &task.ID, "git stash")
	if err := f.tm.Reconcile(f.p.ID); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(argAfter(f.fs.last(t, f.rook).Args, "--settings"), `"Bash(git stash:*)"`) {
		t.Fatal("grant-ul nu e in allow")
	}
}
```

Run: `go test ./internal/team/ -run TestTaskGrantAllowsCommandWithoutShell`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/prompt internal/team
git commit -m "commands: the computed prefix (CommandPrefix, NoShellRequests) and grants in allow"
```

---

### Task 3: Requests per prefix for agents without Shell (team, API, card)

**Files:**
- Modify: `internal/team/run.go:390-449` (`recordDenials`)
- Modify: `internal/team/commands.go` (the check on Allow by kind, `ErrNoProjectRule`)
- Modify: `internal/web/api_access.go` (`accessView`: Kind, HasShell, CanEnableShell)
- Modify: `internal/web/api_commands.go` (409 for `ErrNoProjectRule`)
- Modify: `internal/web/static/js/access.js` (the card per prefix)
- Test: `internal/team/commands_test.go`, `internal/web/commands_test.go`

**Interfaces:**
- Consumes: `prompt.NoShellRequests`, `prompt.Request` (Task 2); `store.RecordCommandRequest`, `store.CommandGrants`, `AccessRequest.Kind` (Task 1); `AllowCommandForTask` (Task 1)
- Produces: `team.ErrNoProjectRule`; `accessView` JSON with `kind`, `hasShell`

- [ ] **Step 1: The team tests (they fail)**

```go
func TestNoShellDenialAllowOnTask(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Stash", f.rook, store.StatusInProgress)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID, taskID: task.ID}, f.rook, []runner.Denial{
		{Tool: "Bash", Detail: `git stash push -u -m "wip" -- app/`},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Prefix != "git stash" || reqs[0].Kind != store.AccessCommand || reqs[0].TaskID == nil || *reqs[0].TaskID != task.ID {
		t.Fatalf("%+v", reqs)
	}
	// Allow in this project / Block make no sense without Shell
	for _, act := range []func(int64) error{f.tm.AllowCommandInProject, f.tm.BlockCommandInProject} {
		if err := act(reqs[0].ID); !errors.Is(err, ErrNoProjectRule) {
			t.Fatalf("err = %v", err)
		}
	}
	if err := f.tm.AllowCommandForTask(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := f.st.CommandGrants(f.rook.ID, task.ID); len(g) != 1 || g[0] != "git stash" {
		t.Fatalf("grants = %v", g)
	}
	pending, _ := f.st.Undelivered(f.rook.ID)
	want := `You may now run commands starting with "git stash" (allowed on T-1 by the user). Run your command again if you still need it.`
	if len(pending) == 0 || pending[len(pending)-1].Text != want {
		t.Fatalf("%+v", pending)
	}
	f.wantStatus(t, task.Number, store.StatusQueued)
}

func TestNoShellAllowRefusedWhenBlockedNow(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Stash", f.rook, store.StatusInProgress)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID, taskID: task.ID}, f.rook, []runner.Denial{{Tool: "Bash", Detail: "git stash"}})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	f.st.SetCommandRules(f.p.ID, []store.CommandRule{{Prefix: "git stash", Mode: store.CmdBlock}})
	if err := f.tm.AllowCommandForTask(reqs[0].ID); !errors.Is(err, ErrRuleChanged) {
		t.Fatalf("err = %v", err)
	}
	if g, _ := f.st.CommandGrants(f.rook.ID, task.ID); len(g) != 0 {
		t.Fatalf("grants = %v", g)
	}
}

func TestNoShellDenialSkipsGrantedAndBlocked(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Stash", f.rook, store.StatusInProgress)
	f.st.AddCommandGrant(f.p.ID, f.rook.ID, &task.ID, "git stash")
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID, taskID: task.ID}, f.rook, []runner.Denial{
		{Tool: "Bash", Detail: "sudo ls"},
		{Tool: "Bash", Detail: "git stash && make build"},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Prefix != "make build" {
		t.Fatalf("doar make build: %+v", reqs)
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/team/ -run NoShell`
Expected: FAIL at compile time (`ErrNoProjectRule` undefined), then on the assertions.

- [ ] **Step 3: `recordDenials`**

In `internal/team/run.go`, before the loop `for _, d := range denials`, after `hasShell := ...`:

```go
	granted, err := t.st.CommandGrants(a.ID, ar.taskID)
	if err != nil {
		log.Printf("agent %d: command grants: %v", a.ID, err)
	}
```

Replace the loop body (from `prefix := ""` to `t.denialEvent(task, a, d)` inclusive) with:

```go
		// the requests for this denial; by default the tool request (Enable Shell, WebFetch...)
		reqs := []prompt.Request{{Prefix: "", Kind: store.AccessTool}}
		if d.Tool == "Bash" {
			cmd := d.Command // the whole command; Detail is shortened to 120 characters
			if cmd == "" {
				cmd = d.Detail
			}
			if hasShell {
				// agent with shell: the rules decide (block = no request, ask = request on the prefix)
				mode, pfx := prompt.MatchCommand(cmd, rules)
				if mode != store.CmdBlock && mode != store.CmdAsk {
					// claude refused although the deciding rule is Allow (or missing): we look for the deny that worked
					mode, pfx = prompt.DenyingRule(cmd, rules)
				}
				if mode == store.CmdBlock {
					t.denialEvent(task, a, d)
					continue
				}
				if mode == store.CmdAsk {
					reqs = []prompt.Request{{Prefix: pfx, Kind: store.AccessAsk}}
				}
			} else {
				// agent without shell: one request for each missing prefix
				var blocked bool
				reqs, blocked = prompt.NoShellRequests(cmd, a.Tools, rules, granted)
				if len(reqs) == 0 {
					if blocked {
						t.denialEvent(task, a, d)
					}
					continue
				}
			}
		}
		added := false
		for _, r := range reqs {
			key := d.Tool + "|" + r.Kind + "|" + r.Prefix
			if seen[key] {
				continue
			}
			seen[key] = true
			var err error
			if r.Kind == store.AccessCommand {
				err = t.st.RecordCommandRequest(ar.projectID, a.ID, tid, d.Detail, r.Prefix)
			} else {
				err = t.st.RecordAccessDenial(ar.projectID, a.ID, tid, d.Tool, d.Detail, r.Prefix)
			}
			if err != nil {
				log.Printf("agent %d: access denial: %v", a.ID, err)
				continue
			}
			added = true
		}
		if added {
			recorded = true
			t.denialEvent(task, a, d)
		}
```

(the variable `err` in the loop shadows the one above on purpose; if `go vet` complains, rename it to `rerr`.)

- [ ] **Step 4: The check on Allow and `ErrNoProjectRule`**

In `internal/team/commands.go`:

```go
// ErrNoProjectRule: the request is on a command of an agent without Shell; a project rule would not help it.
var ErrNoProjectRule = errors.New("this agent has no Shell; allow the command on the task or enable Shell")
```

In `decideCommand`, after the `r.Prefix == ""` check:

```go
	if project && r.Kind != store.AccessAsk {
		t.work.Unlock()
		return ErrNoProjectRule
	}
```

and replace the block `if allow { ... }` (the rule check) with:

```go
	if allow {
		// the rule may have changed after the request (e.g. to Block): an Allow must not bypass it
		rules, err := t.EffectiveCommandRules(r.ProjectID)
		if err != nil {
			t.work.Unlock()
			return err
		}
		ok := slices.Contains(rules, store.CommandRule{Prefix: r.Prefix, Mode: store.CmdAsk})
		if r.Kind == store.AccessCommand {
			// computed prefix: allowed as long as it is not on Block and is not a fixed denial for the agent's tools
			a, err := t.st.GetAgent(r.AgentID)
			if err != nil {
				t.work.Unlock()
				return err
			}
			ok = !prompt.AlwaysDeniedBash(r.Prefix, a.Tools, rules)
		}
		if !ok {
			t.work.Unlock()
			return ruleChangedError{r.Prefix}
		}
	}
```

- [ ] **Step 5: Run the team tests**

Run: `go test ./internal/team/`
Expected: PASS.

- [ ] **Step 6: API (the test fails, then the implementation)**

Add to `internal/web/commands_test.go`:

```go
func TestAccessCommandKindAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	w := e.addWorker(t, p.ID, "Beacon")
	w.Tools = []string{"git"}
	e.st.UpdateAgent(w)
	e.st.RecordCommandRequest(p.ID, w.ID, nil, "git stash push", "git stash")
	reqs, _ := e.st.ListOpenAccessRequests(p.ID)
	id := itoa(reqs[0].ID)
	code, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	if code != 200 || !strings.Contains(string(raw), `"kind":"command"`) || !strings.Contains(string(raw), `"hasShell":false`) || !strings.Contains(string(raw), `"canEnableShell":true`) {
		t.Fatalf("%d %s", code, raw)
	}
	if code, raw := e.do(t, "POST", "/api/access/"+id+"/allow-project", nil); code != http.StatusConflict || !strings.Contains(string(raw), "no Shell") {
		t.Fatalf("allow-project: %d %s", code, raw)
	}
	if code, raw := e.do(t, "POST", "/api/access/"+id+"/allow-task", nil); code != http.StatusNoContent {
		t.Fatalf("allow-task: %d %s", code, raw)
	}
	if g, _ := e.st.CommandGrants(w.ID, 0); len(g) != 1 || g[0] != "git stash" {
		t.Fatalf("grants = %v", g)
	}
}
```

(`GET /api/projects/{id}` returns `access`, as in `TestAccessInResponses`.)

`internal/web/api_access.go`, in `accessView` add:

```go
	Kind     string `json:"kind"`     // "" (tool) / "ask" / "command"
	HasShell bool   `json:"hasShell"` // without Shell, "Allow in this project" has no effect
```

and in `accessViews`, in the loop over agents:

```go
				hasShell := slices.Contains(a.Tools, "shell")
				v.AgentName, v.HasShell = a.Name, hasShell
				// Enable Shell helps with a Bash tool request (if it is not a fixed denial) and with a computed command
				v.CanEnableShell = r.Tool == "Bash" && !hasShell &&
					(r.Kind == store.AccessCommand || (r.Kind == store.AccessTool && !prompt.AlwaysDeniedBash(r.Detail, a.Tools, rules)))
				v.CanEnablePackages = r.Kind == store.AccessTool && r.Tool == "Bash" && !slices.Contains(a.Tools, "packages") && prompt.NeedsPackages(r.Detail)
```

(and `Kind: r.Kind` in the initialization of `v`).

`internal/web/api_commands.go`, in `accessCommand`, add `|| errors.Is(err, team.ErrNoProjectRule)` to the 409 condition.

Run: `go test ./internal/web/`
Expected: PASS.

- [ ] **Step 7: The card**

In `internal/web/static/js/access.js`, replace the branch `if (r.prefix) { ... }`:

```js
  if (r.prefix) {
    // ask = Ask rule (with Shell); command = command outside the tools of an agent without Shell
    const where = r.ref ? `on ${r.ref}` : "in this chat";
    return el("div", { class: "question access cmd-ask" },
      el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
        el("span", { class: "label" }, r.kind === "ask" ? "COMMAND · ASK" : "COMMAND"),
        el("strong", {}, `${name} wants to run`),
        el("span", {}, (r.count > 1 ? ` (${r.count}×)` : "") + (r.ref ? ` · ${r.ref}` : ""))),
      el("p", { class: "question-text" }, el("code", {}, r.detail || r.prefix), " · ",
        el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
      el("div", { class: "actions" },
        act(`Allow "${r.prefix}" ${where}`, "btn small primary", `/api/access/${r.id}/allow-task`),
        r.kind === "ask" && r.hasShell ? act(`Allow "${r.prefix}" in this project`, "btn small", `/api/access/${r.id}/allow-project`) : null,
        r.kind === "ask" ? act("Block", "btn small", `/api/access/${r.id}/block-project`) : null,
        r.canEnableShell ? act(`Enable Shell for ${name}`, "btn small", `/api/access/${r.id}/enable-shell`) : null,
        act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
  }
```

Also update the comment at the top of the file (the buttons of the card per prefix).

Run: `cp internal/web/static/js/access.js /tmp/access.mjs && node --check /tmp/access.mjs`
Expected: no output.

- [ ] **Step 8: Commit**

```bash
git add internal/team internal/web
git commit -m "commands: prefix requests for agents without Shell, Allow on T-N in Needs you"
```

---

### Task 4: Enable Shell wakes the agent, tasks waiting for approval, the prompt

**Files:**
- Modify: `internal/team/commands.go` (`EnableTool`, `wake`)
- Modify: `internal/web/api_access.go` (`enableTool` calls team)
- Modify: `internal/team/stuck.go` (the In progress case)
- Modify: `internal/prompt/prompt.go` (`howAsk`, `howDenied`)
- Modify: `internal/mcp/tools.go:191` (the ask_user description)
- Test: `internal/team/commands_test.go`, `internal/team/stuck_test.go`, `internal/prompt/prompt_test.go`

**Interfaces:**
- Consumes: `store.HasOpenAccessRequest`, `AccessRequest.Kind` (Task 1)
- Produces: `(*Team) EnableTool(accessID int64, tool string) error`, `team.ErrNotToolRequest`

- [ ] **Step 1: The tests (they fail)**

In `internal/team/commands_test.go`:

```go
func TestEnableShellWakesAgent(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"git"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Stash", f.rook, store.StatusInProgress)
	f.st.RecordCommandRequest(f.p.ID, f.rook.ID, &task.ID, "git stash", "git stash")
	f.st.RecordAccessDenial(f.p.ID, f.rook.ID, nil, "WebFetch", "https://x.dev", "")
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if err := f.tm.EnableTool(reqs[1].ID, "shell"); !errors.Is(err, ErrNotToolRequest) {
		t.Fatalf("WebFetch: %v", err)
	}
	if err := f.tm.EnableTool(reqs[0].ID, "packages"); !errors.Is(err, ErrNotToolRequest) {
		t.Fatalf("packages pe o comanda: %v", err)
	}
	if err := f.tm.EnableTool(reqs[0].ID, "shell"); err != nil {
		t.Fatal(err)
	}
	got, _ := f.st.GetAgent(f.rook.ID)
	if !slices.Contains(got.Tools, "shell") || !slices.Contains(got.Tools, "git") {
		t.Fatalf("%v", got.Tools)
	}
	if !f.hasMessage(f.rook.ID, "You now have the Shell tool (enabled by the user).") {
		t.Fatal("Rook nu a fost trezit")
	}
	f.wantStatus(t, task.Number, store.StatusQueued)
	if err := f.tm.EnableTool(reqs[0].ID, "shell"); !errors.Is(err, ErrRequestClosed) {
		t.Fatalf("a doua oara: %v", err)
	}
}
```

(add `"slices"` to the import.)

In `internal/team/stuck_test.go`:

```go
// an orphan waiting for a command approval is not stuck
func TestStuckOrphanWaitingForAccess(t *testing.T) {
	f := setup(t)
	task := f.task(t, "A", f.rook, store.StatusInProgress)
	f.st.RecordCommandRequest(f.p.ID, f.rook.ID, &task.ID, "git stash", "git stash")
	f.tm.CheckStuck(task.UpdatedAt.Add(6 * time.Minute))
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusInProgress || got.NudgedAt != nil {
		t.Fatalf("%+v", got)
	}
}
```

In `internal/prompt/prompt_test.go`:

```go
// denials: in all modes, without ask_user (TestSystemAutonomy requires the autonomous mode not to mention it)
func TestSystemDenied(t *testing.T) {
	for _, p := range []store.Project{{Name: "X"}, {Name: "X", Autonomy: true}} {
		got := System(p, store.Agent{Name: "A"}, Links{BossName: "Boss"})
		if !strings.Contains(got, "Command and tool permissions are set in Foreman") || strings.Contains(got, "a decision, a permission") {
			t.Errorf("autonomy=%v:\n%s", p.Autonomy, got)
		}
	}
}
```

- [ ] **Step 2: Run, check that it fails**

Run: `go test ./internal/team/ ./internal/prompt/ -run 'EnableShell|WaitingForAccess|Prompt'`
Expected: FAIL (`EnableTool`, `ErrNotToolRequest` undefined).

- [ ] **Step 3: `EnableTool` and `wake`**

In `internal/team/commands.go`:

```go
// ErrNotToolRequest: the tool cannot be started from this request.
var ErrNotToolRequest = errors.New("only shell access can be enabled from here")

// EnableTool adds the tool ("shell" or "packages") to the request's agent, closes the request and wakes it.
// Shell: for a Bash tool request or a computed command; packages: only for a Bash tool request.
func (t *Team) EnableTool(accessID int64, tool string) error {
	t.work.Lock()
	r, err := t.st.GetAccessRequest(accessID)
	if errors.Is(err, sql.ErrNoRows) {
		err = store.ErrNotFound
	}
	if err != nil {
		t.work.Unlock()
		return err
	}
	if r.Dismissed {
		t.work.Unlock()
		return ErrRequestClosed
	}
	if r.Tool != "Bash" || r.Kind == store.AccessAsk || (tool == "packages" && r.Kind != store.AccessTool) {
		t.work.Unlock()
		return ErrNotToolRequest
	}
	a, err := t.st.GetAgent(r.AgentID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if !slices.Contains(a.Tools, tool) {
		a.Tools = append(a.Tools, tool)
		if err := t.st.UpdateAgent(a); err != nil {
			t.work.Unlock()
			return err
		}
		t.emit(a.ProjectID, "agent", map[string]int64{"id": a.ID})
	}
	if err := t.st.DismissAccessRequest(r.ID); err != nil {
		t.work.Unlock()
		return err
	}
	msg := "You now have the Shell tool (enabled by the user). Run your command again if you still need it."
	if tool == "packages" {
		msg = "You may now install packages (enabled by the user). Run your command again if you still need it."
	}
	if err := t.wake(r, msg); err != nil {
		t.work.Unlock()
		return err
	}
	t.emit(r.ProjectID, "access", map[string]int64{"agentId": r.AgentID})
	t.work.Unlock()
	t.Kick(r.ProjectID)
	return nil
}
```

Split `wakeForCommand` in two:

```go
// wakeForCommand: wake with the message for an allowed prefix. It is called with t.work locked.
func (t *Team) wakeForCommand(r store.AccessRequest, how string) error {
	return t.wake(r, fmt.Sprintf("You may now run commands starting with %q (%s by the user). Run your command again if you still need it.", r.Prefix, how))
}

// wake puts the request's task back in the queue and leaves the agent an undelivered message. It is called with t.work locked.
func (t *Team) wake(r store.AccessRequest, msg string) error {
	a, err := t.st.GetAgent(r.AgentID)
	if err != nil {
		return err
	}
	if r.TaskID != nil {
		if err := t.requeueTaskFor(*r.TaskID, a); err != nil {
			return err
		}
	}
	_, err = t.addUserMessage(a, clip(msg), nil, true, true)
	return err
}
```

- [ ] **Step 4: Web**

In `internal/web/api_access.go`, replace the body of `enableTool` with:

```go
// enableTool starts the tool ("shell" or "packages") through team, which wakes the agent.
func (s *Server) enableTool(w http.ResponseWriter, r *http.Request, tool string) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.EnableTool(id, tool); err != nil {
		if errors.Is(err, team.ErrNotToolRequest) || errors.Is(err, team.ErrRequestClosed) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

(import `foreman/internal/team`; remove the imports left unused. `fail` returns 404 for `store.ErrNotFound` — check the test `TestAccessDismiss` with `enable-shell` on 99999.)

`TestAccessEnableShell` (web): a second press on the same row is no longer possible (the request is closed), but the test uses a new row (`make`) — it stays 204. Run it and see.

- [ ] **Step 5: The stuck-task detector**

In `internal/team/stuck.go`, the `store.StatusInProgress` case, after the loop over `open` (questions), before `return stuckOrphan, a, true`:

```go
		// an open access request on the task = it waits for the user's approval (it is already in "Needs you")
		if waiting, err := t.st.HasOpenAccessRequest(a.ID, task.ID); err != nil || waiting {
			return "", store.Agent{}, false
		}
```

- [ ] **Step 6: The prompt**

`internal/prompt/prompt.go`:

```go
const howAsk = `If you need a decision or information that only the user can give, call mcp__team__ask_user with a clear question (and short options if it is a choice), then stop. Do not guess, and do not just end your message with a question.`

// howDenied: permissions come from Foreman; a denial reaches "Needs you" on its own.
const howDenied = `Command and tool permissions are set in Foreman, not in Claude Code settings. If something is denied, do not ask the user to allow it and do not suggest editing settings files or changing the permission mode: the denial already appears in the user's Needs you list, and approving it wakes you up. Say in one line what was denied and why you need it, then stop without calling report_done for that work. When you are told it is now allowed, run it again.`
```

and after `switch { case p.Autonomy: ... }` (before `if len(l.BlockedCommands) > 0`): `how = append(how, howDenied)`.

`internal/mcp/tools.go:191`: `"Ask the user a question when you need a decision or information only they can give (not for denied commands: those reach the user on their own). After calling it, stop: the answer arrives later as a message. Do not call report_done while you wait."`

- [ ] **Step 7: Ruleaza totul**

Run: `go vet ./... && go test ./...`
Expected: PASS. If a prompt test compares the exact text of the "How you work" section, update the expectation with `howDenied`.

- [ ] **Step 8: Commit**

```bash
git add internal/team internal/web internal/prompt internal/mcp
git commit -m "comenzi: Enable Shell trezeste agentul; agentii nu mai cer aprobari in chat"
```

---

### Task 5: Final verification and documentation

**Files:**
- Modify: `CLAUDE.md` (the Status section)
- Modify: `docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md` (Status)

- [ ] **Step 1: The checks from the conventions**

Run:
```bash
go vet ./... && go build -race ./... && go test ./... \
 && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman \
 && GOOS=windows go build -o /dev/null ./cmd/foreman \
 && cp internal/web/static/js/access.js /tmp/access.mjs && node --check /tmp/access.mjs
```
Expected: everything passes.

- [ ] **Step 2: Screenshot (memory: verify the UI with screenshots)**

Start the app on a temporary database, create a project with an agent with the `git` tool, insert from `sqlite3` a `command` request (`INSERT INTO access_requests (project_id, agent_id, task_id, tool, detail, prefix, kind, created_at, updated_at) VALUES (...,'Bash','git stash push -u','git stash','command', datetime('now'), datetime('now'))`) and an `ask` one for an agent with Shell. Take a screenshot with headless Chrome through CDP on the project's board (the Needs you column) and check: "Allow "git stash" on T-1" primary, Enable Shell, Dismiss on the `command` card; Allow / Allow in this project / Block / Dismiss on the `ask` card.

- [ ] **Step 3: Optional verification with the real claude (`cd`)**

With a `git` agent on a task that asks for `cd <subfolder> && git stash list`, see whether the denial includes `cd` (a separate "cd" card). If so, report to the user before adding `Bash(cd:*)` to `alwaysAllow` (a separate decision, not in this plan).

- [ ] **Step 4: Documentation**

In `CLAUDE.md`, after the entry "command rules", add:

```
Done (task approvals, spec in docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md): a grant from Needs you
(command_grants.task_id, migration 028) holds for all the agent's runs on the task (NULL = chat, until New chat) and goes into
--settings as Bash(prefix:*) in allow; agents without Shell receive requests on a computed prefix (prompt.NoShellRequests,
access_requests.kind 'command'); Enable Shell / Allow package installs wake the agent (team.EnableTool); a task with an open access
request is not "stuck"; the prompt (howDenied) says permissions come from Foreman.
```

In the spec: `Status: implementat (2026-10-09).`

- [ ] **Step 5: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md
git commit -m "docs: command approvals per task"
```
