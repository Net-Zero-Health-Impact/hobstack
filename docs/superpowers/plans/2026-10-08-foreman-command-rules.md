# Command rules: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** the fixed list of blocked commands becomes editable rules (Allow / Ask / Block) in Settings, with a per-project
override, and the commands on Ask reach Needs you with Allow once / Allow in this project / Block / Dismiss.

**Architecture:** the store keeps the rules (`command_rules`, `project_id = 0` = global), the “Allow once” grants
(`command_grants`) and the prefix on `access_requests` (migration 023). The `prompt` package gets pure matching
functions (`internal/prompt/commands.go`) and `Settings` gets the list of prefixes to put in deny. `team` computes the
effective rules at every run, consumes the grants, turns the denials on Ask into requests with a prefix and applies the
user's decisions (waking the agent). `web` exposes the API; the UI adds `#/settings`, the section in the
project settings and the new buttons on the access card.

**Tech Stack:** Go 1.22+, SQLite (modernc.org/sqlite), vanilla JS (ES modules).

**Spec:** `docs/superpowers/specs/2026-10-08-foreman-command-rules-design.md`

## Global Constraints

- Everything the user or the agent sees is in English; code comments in Romanian (without diacritics).
- `go vet ./...`, `go build -race ./cmd/foreman`, `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and
  `GOOS=windows go build ./cmd/foreman` pass. No new dependencies. JS checked with `node --check` on a `.mjs` copy.
- States: exactly `allow`, `ask`, `block`. Global = `project_id 0`.
- Valid prefix: 1..80 characters after normalizing the spaces (single spaces, none at the ends), without the characters
  `& | ; $ \` ( ) < > * " '` and without a newline. Case-sensitive.
- Default rules (migration and Reset): `git push` = ask, `rm -rf` = ask, `brew install` = ask, `sudo` = block.
- These stay fixed in deny: `TaskCreate`, `TaskUpdate`, `TaskList`, `TaskGet`, `TodoWrite`, `Agent`; the package installs
  (`packageRules`) stay in deny without the `packages` tool. The command rules apply only to agents with `shell`.
- Matching: the command is cut on `&`, `|`, `;`; for each piece the longest matching prefix wins (whole
  words); any piece Block -> block; otherwise any Ask -> ask; otherwise allow.
- Full autonomy doesn't approve Ask requests.
- `TestOpenAppliesMigrationsOnce` goes to 23.
- Commands are run from `agentdash/`. Don't touch the app on 7777 or `~/.foreman`.

## Review Focus

1. The chained command (`echo ok && git push origin main`): the second piece catches the Ask rule, the request has the prefix `git push` (test in Task 2).
2. The project rule `git push = allow` with the global `git push = ask`: `git push` is no longer in deny for that project, but stays in another one (test in Task 3).
3. Allow once followed by two runs: the first has `git push` removed from deny, the second has it again (test in Task 3).
4. A prefix with shell characters (`git push; rm`), empty or of 81 characters: refused with 400 and a clear message, nothing saved (test in Task 4).
5. An agent without Shell refused at `git push`: the request stays “Enable Shell” (not a command one), and with `git push = block` “Enable Shell” is no longer offered (test in Task 4).

---

### Task 1: store: rules, grants, prefix on requests

**Files:**
- Create: `internal/store/migrations/023_command_rules.sql`
- Create: `internal/store/commands.go`
- Create: `internal/store/commands_test.go`
- Modify: `internal/store/access.go` (the `Prefix` field, `RecordAccessDenial` with a prefix)
- Modify: `internal/store/projects.go` (`DeleteProject` deletes the project's rules)
- Modify: `internal/store/store_test.go` (23 migrations)
- Modify: all the `RecordAccessDenial` calls (`internal/team/run.go`, tests) for the new parameter

**Interfaces:**
- Produces:

```go
const (CmdAllow = "allow"; CmdAsk = "ask"; CmdBlock = "block")
type CommandRule struct {
	Prefix string `json:"prefix"`
	Mode   string `json:"mode"`
}
var DefaultCommandRules = []CommandRule{{"git push", CmdAsk}, {"rm -rf", CmdAsk}, {"brew install", CmdAsk}, {"sudo", CmdBlock}}
func (s *Store) CommandRules(projectID int64) ([]CommandRule, error)            // 0 = global; by prefix
func (s *Store) SetCommandRules(projectID int64, rules []CommandRule) error      // replaces the level's list
func (s *Store) ResetGlobalCommandRules() error                                  // DefaultCommandRules
func (s *Store) AddCommandGrant(projectID, agentID int64, prefix string) error
func (s *Store) TakeCommandGrants(agentID int64) ([]string, error)               // returns and marks as used
// AccessRequest gets: Prefix string `json:"prefix"` ("" = a tool request, as today)
func (s *Store) RecordAccessDenial(projectID, agentID int64, taskID *int64, tool, detail, prefix string) error
```

The validation of the prefixes is NOT in the store (it is in `prompt`, Task 2); the store saves what it receives.

- [ ] **Step 1: the test**

`internal/store/commands_test.go`:

```go
package store

import "testing"

func TestCommandRulesAndGrants(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	global, err := s.CommandRules(0)
	if err != nil || len(global) != 4 {
		t.Fatalf("regulile implicite: %+v %v", global, err)
	}
	if err := s.SetCommandRules(p.ID, []CommandRule{{"git push", CmdAllow}, {"docker", CmdBlock}}); err != nil {
		t.Fatal(err)
	}
	proj, _ := s.CommandRules(p.ID)
	if len(proj) != 2 || proj[0].Prefix != "docker" || proj[1].Mode != CmdAllow {
		t.Fatalf("%+v", proj)
	}
	// replacement: the new list deletes the old one
	s.SetCommandRules(p.ID, []CommandRule{{"kubectl", CmdAsk}})
	if proj, _ = s.CommandRules(p.ID); len(proj) != 1 || proj[0].Prefix != "kubectl" {
		t.Fatalf("%+v", proj)
	}
	s.SetCommandRules(0, nil)
	if g, _ := s.CommandRules(0); len(g) != 0 {
		t.Fatalf("%+v", g)
	}
	s.ResetGlobalCommandRules()
	if g, _ := s.CommandRules(0); len(g) != 4 {
		t.Fatalf("reset: %+v", g)
	}
	// grants: taken only once
	s.AddCommandGrant(p.ID, lead.ID, "git push")
	if g, _ := s.TakeCommandGrants(lead.ID); len(g) != 1 || g[0] != "git push" {
		t.Fatalf("%v", g)
	}
	if g, _ := s.TakeCommandGrants(lead.ID); len(g) != 0 {
		t.Fatalf("grant folosit de doua ori: %v", g)
	}
	// requests: the same agent + tool + prefix are merged; another prefix = another request
	s.RecordAccessDenial(p.ID, lead.ID, nil, "Bash", "git push origin main", "git push")
	s.RecordAccessDenial(p.ID, lead.ID, nil, "Bash", "git push -f", "git push")
	s.RecordAccessDenial(p.ID, lead.ID, nil, "Bash", "rm -rf build", "rm -rf")
	reqs, _ := s.ListOpenAccessRequests(p.ID)
	if len(reqs) != 2 || reqs[0].Count != 2 || reqs[0].Prefix != "git push" || reqs[0].Detail != "git push -f" {
		t.Fatalf("%+v", reqs)
	}
	// deleting the project takes its rules too
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM command_rules WHERE project_id = ?`, p.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("reguli ramase: %d", n)
	}
}
```

(If `DeleteProject` refuses a project with agents, first delete what the function requires, as the existing tests for
`DeleteProject` do; check in `projects_test.go`.)

- [ ] **Step 2: run it, it must fail**

Run: `go test ./internal/store/ -run TestCommandRulesAndGrants`
Expected: FAIL (`CommandRules` undefined).

- [ ] **Step 3: the implementation**

`023_command_rules.sql`:

```sql
-- Rules for the commands of agents with Shell: global (project_id 0) and per project
CREATE TABLE command_rules (
  project_id INTEGER NOT NULL,
  prefix     TEXT NOT NULL,
  mode       TEXT NOT NULL CHECK (mode IN ('allow', 'ask', 'block')),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (project_id, prefix)
);
INSERT INTO command_rules (project_id, prefix, mode, updated_at) VALUES
  (0, 'git push', 'ask', strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  (0, 'rm -rf', 'ask', strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  (0, 'brew install', 'ask', strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  (0, 'sudo', 'block', strftime('%Y-%m-%dT%H:%M:%fZ', 'now'));
-- "Allow once": a single run of the agent is allowed the prefix
CREATE TABLE command_grants (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  agent_id   INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  prefix     TEXT NOT NULL,
  created_at TEXT NOT NULL,
  used_at    TEXT
);
CREATE INDEX command_grants_open ON command_grants(agent_id, used_at);
-- the access requests for a specific command (the Ask rule's prefix); '' = a tool request
ALTER TABLE access_requests ADD COLUMN prefix TEXT NOT NULL DEFAULT '';
```

(Check the time format used by `now()` in `store.go`; if it is other than RFC3339 with milliseconds, match
`strftime` to it so that `parseTime` can read the values.)

`commands.go`:

```go
package store

import "time"

const (
	CmdAllow = "allow"
	CmdAsk   = "ask"
	CmdBlock = "block"
)

// CommandRule: a command prefix (e.g. "git push") and what happens with it.
type CommandRule struct {
	Prefix string `json:"prefix"`
	Mode   string `json:"mode"`
}

// DefaultCommandRules: what used to be fixed-blocked before; three can be approved from Needs you.
var DefaultCommandRules = []CommandRule{
	{Prefix: "git push", Mode: CmdAsk},
	{Prefix: "rm -rf", Mode: CmdAsk},
	{Prefix: "brew install", Mode: CmdAsk},
	{Prefix: "sudo", Mode: CmdBlock},
}

// CommandRules returns a level's rules (0 = global), by prefix; the list is always non-nil.
func (s *Store) CommandRules(projectID int64) ([]CommandRule, error) {
	rows, err := s.db.Query(`SELECT prefix, mode FROM command_rules WHERE project_id = ? ORDER BY prefix`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommandRule{}
	for rows.Next() {
		var r CommandRule
		if err := rows.Scan(&r.Prefix, &r.Mode); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetCommandRules replaces all the level's rules in a transaction.
func (s *Store) SetCommandRules(projectID int64, rules []CommandRule) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM command_rules WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	ts := now()
	for _, r := range rules {
		if _, err := tx.Exec(`INSERT INTO command_rules (project_id, prefix, mode, updated_at) VALUES (?, ?, ?, ?)`,
			projectID, r.Prefix, r.Mode, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ResetGlobalCommandRules() error { return s.SetCommandRules(0, DefaultCommandRules) }

func (s *Store) AddCommandGrant(projectID, agentID int64, prefix string) error {
	_, err := s.db.Exec(`INSERT INTO command_grants (project_id, agent_id, prefix, created_at) VALUES (?, ?, ?, ?)`,
		projectID, agentID, prefix, now())
	return err
}

// TakeCommandGrants returns the agent's prefixes with an unused grant and marks them as used (one run).
func (s *Store) TakeCommandGrants(agentID int64) ([]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT prefix FROM command_grants WHERE agent_id = ? AND used_at IS NULL`, agentID)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if _, err := tx.Exec(`UPDATE command_grants SET used_at = ? WHERE agent_id = ? AND used_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339Nano), agentID); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
```

(Use `now()` from the store instead of `time.Now()` if `now()` returns a string; remove the `time` import then.)

`access.go`: the field `Prefix string `json:"prefix"`` in `AccessRequest`, `prefix` in `accessCols` and in
`scanAccessRequest`; `RecordAccessDenial(..., tool, detail, prefix string)` looks up the open row by
`agent_id = ? AND tool = ? AND prefix = ? AND dismissed = 0` and inserts it with `prefix`.

`projects.go` `DeleteProject`: before `DELETE FROM projects`, `DELETE FROM command_rules WHERE project_id = ?`
(in the same transaction if the function uses one; otherwise an `Exec` before).

`store_test.go`: `if v != 22` -> `if v != 23`, the message `vreau 23`.

The existing `RecordAccessDenial(...)` calls (in `internal/team/run.go` and in tests: `grep -rn RecordAccessDenial`)
get `""` as the last argument (Task 3 changes the call in run.go).

- [ ] **Step 4: run**

Run: `go test ./internal/store/ && go build ./... && go vet ./...`
Expected: PASS

- [ ] **Step 5: commit**

```bash
git add internal/store internal/team/run.go
git commit -m "store: command rules, Allow once grants, prefix on requests (migration 023)"
```

### Task 2: prompt: matching, deny and the line in the prompt

**Files:**
- Create: `internal/prompt/commands.go`
- Create: `internal/prompt/commands_test.go`
- Modify: `internal/prompt/settings.go` (`Settings` with `cmdDeny`; `denyAlways` without the Bash commands; `AlwaysDeniedBash` with rules)
- Modify: `internal/prompt/settings_test.go`
- Modify: `internal/prompt/prompt.go` (`Links.BlockedCommands`, the line in “How you work”)
- Modify: `internal/prompt/prompt_test.go`

**Interfaces:**
- Consumes: `store.CommandRule`, `store.CmdAllow/CmdAsk/CmdBlock` (Task 1).
- Produces:

```go
func NormalizePrefix(p string) (string, error)                              // validation + normalization
func ValidateRules(rules []store.CommandRule) ([]store.CommandRule, error)  // normalized, no duplicates, valid states
func EffectiveRules(global, project []store.CommandRule) []store.CommandRule // the project replaces the same prefix; by prefix
func MatchCommand(command string, rules []store.CommandRule) (mode, prefix string) // "" , "" = no rule
func DenyPrefixes(rules []store.CommandRule, granted []string) []string     // the Ask/Block prefixes, minus the grants
func BlockedPrefixes(rules []store.CommandRule) []string
func RuleWarnings(rules []store.CommandRule) []string
func Settings(tools []string, home string, extraAllow, cmdDeny []string) string
func AlwaysDeniedBash(command string, tools []string, rules []store.CommandRule) bool
// Links gets: BlockedCommands []string (only for agents with shell; set in team/run.go)
```

- [ ] **Step 1: the tests**

`internal/prompt/commands_test.go`:

```go
package prompt

import (
	"strings"
	"testing"

	"foreman/internal/store"
)

func rules(pairs ...string) []store.CommandRule {
	var out []store.CommandRule
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, store.CommandRule{Prefix: pairs[i], Mode: pairs[i+1]})
	}
	return out
}

func TestNormalizePrefix(t *testing.T) {
	if p, err := NormalizePrefix("  git   push "); err != nil || p != "git push" {
		t.Fatalf("%q %v", p, err)
	}
	for _, bad := range []string{"", "   ", "git push; rm", "a && b", "echo $HOME", "x|y", "`id`", "a\nb", "rm *", `say "hi"`, strings.Repeat("a", 81)} {
		if _, err := NormalizePrefix(bad); err == nil {
			t.Fatalf("acceptat: %q", bad)
		}
	}
}

func TestValidateRules(t *testing.T) {
	if _, err := ValidateRules(rules("git push", "ask", "git  push", "allow")); err == nil {
		t.Fatal("duplicat dupa normalizare acceptat")
	}
	if _, err := ValidateRules(rules("git push", "maybe")); err == nil {
		t.Fatal("stare necunoscuta acceptata")
	}
	got, err := ValidateRules(rules(" docker ", "block"))
	if err != nil || got[0].Prefix != "docker" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestEffectiveAndMatch(t *testing.T) {
	global := rules("git push", "ask", "rm -rf", "ask", "sudo", "block", "git", "allow")
	project := rules("git push", "allow", "docker", "block")
	eff := EffectiveRules(global, project)
	cases := []struct{ cmd, mode, prefix string }{
		{"git push origin main", "allow", "git push"}, // the project replaced the global rule
		{"git status", "allow", "git"},
		{"git pushx", "allow", "git"}, // whole words: "git push" doesn't catch "git pushx"
		{"echo ok && sudo rm x", "block", "sudo"}, // chained command: the second piece
		{"ls ; rm -rf build", "ask", "rm -rf"},
		{"docker ps | grep x", "block", "docker"},
		{"ls -la", "", ""},
	}
	for _, c := range cases {
		mode, prefix := MatchCommand(c.cmd, eff)
		if mode != c.mode || prefix != c.prefix {
			t.Errorf("%q -> %s %s, vreau %s %s", c.cmd, mode, prefix, c.mode, c.prefix)
		}
	}
	// Block wins over Ask between pieces
	if mode, _ := MatchCommand("rm -rf x && sudo y", eff); mode != "block" {
		t.Fatalf("mode = %s", mode)
	}
}

func TestDenyBlockedWarnings(t *testing.T) {
	eff := rules("git push", "ask", "sudo", "block", "git", "block", "git status", "allow")
	deny := DenyPrefixes(eff, []string{"git push"})
	if strings.Join(deny, ",") != "git,sudo" {
		t.Fatalf("deny = %v", deny)
	}
	if strings.Join(BlockedPrefixes(eff), ",") != "git,sudo" {
		t.Fatalf("blocked = %v", BlockedPrefixes(eff))
	}
	w := RuleWarnings(eff)
	if len(w) != 1 || !strings.Contains(w[0], "git status") || !strings.Contains(w[0], `"git"`) {
		t.Fatalf("warnings = %v", w)
	}
}
```

In `settings_test.go` add:

```go
func TestSettingsCommandDeny(t *testing.T) {
	got := Settings([]string{"shell"}, "/w", nil, []string{"git push", "sudo"})
	for _, want := range []string{`"Bash(git push:*)"`, `"Bash(sudo:*)"`, `"TaskCreate"`, `"Bash"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("lipseste %s din %s", want, got)
		}
	}
	if strings.Contains(got, "rm -rf") {
		t.Fatal("rm -rf nu mai e fix: vine doar din reguli")
	}
}
```

and update the existing tests that expected `Bash(git push:*)` / `Bash(rm -rf:*)` from the fixed list: they now give
the prefixes through `cmdDeny`. The tests for `AlwaysDeniedBash` get rules:

```go
func TestAlwaysDeniedBashWithRules(t *testing.T) {
	eff := []store.CommandRule{{Prefix: "git push", Mode: store.CmdAsk}, {Prefix: "sudo", Mode: store.CmdBlock}}
	if !AlwaysDeniedBash("sudo ls", []string{"shell"}, eff) || !AlwaysDeniedBash("git push", nil, eff) {
		t.Fatal("regulile Ask/Block trebuie sa conteze")
	}
	if AlwaysDeniedBash("ls", nil, eff) || !AlwaysDeniedBash("npm install x", nil, eff) || AlwaysDeniedBash("npm install x", []string{"packages"}, eff) {
		t.Fatal("pachetele raman legate de tool-ul packages")
	}
}
```

In `prompt_test.go`:

```go
func TestSystemBlockedCommands(t *testing.T) {
	p := store.Project{Name: "Shop"}
	a := store.Agent{Name: "Rook", Tools: []string{"shell"}}
	got := System(p, a, Links{BossName: "Lead", BlockedCommands: []string{"sudo", "docker"}})
	if !strings.Contains(got, "These commands are blocked in this project; do not try them: sudo, docker.") {
		t.Fatal(got)
	}
	if strings.Contains(System(p, a, Links{BossName: "Lead"}), "blocked in this project") {
		t.Fatal("fara comenzi blocate nu apare linia")
	}
}
```

- [ ] **Step 2: run it, it must fail**

Run: `go test ./internal/prompt/`
Expected: FAIL (the functions don't exist).

- [ ] **Step 3: the implementation**

`internal/prompt/commands.go`:

```go
package prompt

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"foreman/internal/store"
)

// forbiddenPrefixChars: the shell characters that would make the prefix something other than the start of a command.
const forbiddenPrefixChars = "&|;$`()<>*\"'\n\r"

// NormalizePrefix cleans up the spaces and validates a command prefix.
func NormalizePrefix(p string) (string, error) {
	if strings.ContainsAny(p, forbiddenPrefixChars) {
		return "", fmt.Errorf("%q: use only words separated by spaces (no & | ; $ ` ( ) < > * or quotes)", strings.TrimSpace(p))
	}
	p = strings.Join(strings.Fields(p), " ")
	if p == "" {
		return "", errors.New("the command can't be empty")
	}
	if len([]rune(p)) > 80 {
		return "", fmt.Errorf("%q: at most 80 characters", p)
	}
	return p, nil
}

// ValidateRules normalizes the prefixes and refuses duplicates and unknown states.
func ValidateRules(rules []store.CommandRule) ([]store.CommandRule, error) {
	out := make([]store.CommandRule, 0, len(rules))
	seen := map[string]bool{}
	for _, r := range rules {
		p, err := NormalizePrefix(r.Prefix)
		if err != nil {
			return nil, err
		}
		if r.Mode != store.CmdAllow && r.Mode != store.CmdAsk && r.Mode != store.CmdBlock {
			return nil, fmt.Errorf("%q: the rule must be allow, ask or block", p)
		}
		if seen[p] {
			return nil, fmt.Errorf("%q appears twice", p)
		}
		seen[p] = true
		out = append(out, store.CommandRule{Prefix: p, Mode: r.Mode})
	}
	return out, nil
}

// EffectiveRules: the global rules, with the project's on top of them (same prefix = the project's).
func EffectiveRules(global, project []store.CommandRule) []store.CommandRule {
	by := map[string]string{}
	for _, r := range global {
		by[r.Prefix] = r.Mode
	}
	for _, r := range project {
		by[r.Prefix] = r.Mode
	}
	out := make([]store.CommandRule, 0, len(by))
	for p, m := range by {
		out = append(out, store.CommandRule{Prefix: p, Mode: m})
	}
	slices.SortFunc(out, func(a, b store.CommandRule) int { return strings.Compare(a.Prefix, b.Prefix) })
	return out
}

// matchPart: the rule with the longest prefix for a single command (whole words).
func matchPart(cmd string, rules []store.CommandRule) (store.CommandRule, bool) {
	var best store.CommandRule
	found := false
	for _, r := range rules {
		if cmd == r.Prefix || strings.HasPrefix(cmd, r.Prefix+" ") {
			if !found || len(r.Prefix) > len(best.Prefix) {
				best, found = r, true
			}
		}
	}
	return best, found
}

// MatchCommand returns the state and the prefix of the rule that decides the command (Block > Ask > Allow between pieces);
// "", "" if no rule matches.
func MatchCommand(command string, rules []store.CommandRule) (mode, prefix string) {
	rank := map[string]int{store.CmdAllow: 1, store.CmdAsk: 2, store.CmdBlock: 3}
	parts := strings.FieldsFunc(command, func(r rune) bool { return r == '&' || r == '|' || r == ';' })
	for _, part := range parts {
		cmd := strings.Join(strings.Fields(part), " ")
		if r, ok := matchPart(cmd, rules); ok && rank[r.Mode] > rank[mode] {
			mode, prefix = r.Mode, r.Prefix
		}
	}
	return mode, prefix
}

// DenyPrefixes: the Ask and Block prefixes, without those with a grant (Allow once), sorted.
func DenyPrefixes(rules []store.CommandRule, granted []string) []string {
	out := []string{}
	for _, r := range rules {
		if (r.Mode == store.CmdAsk || r.Mode == store.CmdBlock) && !slices.Contains(granted, r.Prefix) {
			out = append(out, r.Prefix)
		}
	}
	slices.Sort(out)
	return out
}

// BlockedPrefixes: the prefixes on Block (for the line in the prompt), sorted.
func BlockedPrefixes(rules []store.CommandRule) []string {
	out := []string{}
	for _, r := range rules {
		if r.Mode == store.CmdBlock {
			out = append(out, r.Prefix)
		}
	}
	slices.Sort(out)
	return out
}

// RuleWarnings: a longer Allow under a shorter Ask/Block can't be honored (in claude deny wins).
func RuleWarnings(rules []store.CommandRule) []string {
	out := []string{}
	for _, a := range rules {
		if a.Mode != store.CmdAllow {
			continue
		}
		for _, d := range rules {
			if d.Mode != store.CmdAllow && strings.HasPrefix(a.Prefix, d.Prefix+" ") {
				out = append(out, fmt.Sprintf("%q can't be allowed while %q is %s: the shorter rule wins.", a.Prefix, d.Prefix, d.Mode))
			}
		}
	}
	return out
}
```

`settings.go`:
- `denyAlways` stays only with `"TaskCreate", "TaskUpdate", "TaskList", "TaskGet", "TodoWrite", "Agent"` (the Bash
  commands now come from rules); the comment is updated.
- `Settings(tools []string, home string, extraAllow, cmdDeny []string) string`: deny = `denyFor(tools)` +
  `"Bash(" + p + ":*)"` for each `p` in `cmdDeny`, for any agent (for those without Bash it changes nothing,
  but it keeps the rule simple).
- `AlwaysDeniedBash(command string, tools []string, rules []store.CommandRule) bool`: true if
  `bashMatches(command, denyFor(tools))` or `MatchCommand(command, rules)` returns `ask` / `block`.
- Imports `foreman/internal/store` (check that it doesn't create a cycle: `prompt` already imports `store` in `prompt.go`).

`prompt.go`: in `Links` the field `BlockedCommands []string // the commands on Block (only agents with shell; set in team/run.go)`;
in `System`, after computing `how` and before `section(&b, "How you work", ...)`:

```go
	if len(l.BlockedCommands) > 0 {
		how = append(how, "These commands are blocked in this project; do not try them: "+strings.Join(l.BlockedCommands, ", ")+".")
	}
```

The `prompt.Settings(...)` call in `internal/team/run.go` temporarily gets `nil` as the last argument (Task 3
completes it). The `prompt.AlwaysDeniedBash` call in `internal/web/api_access.go` temporarily gets `nil` (Task 4).

- [ ] **Step 4: run**

Run: `go test ./internal/prompt/ && go build ./... && go vet ./...`
Expected: PASS

- [ ] **Step 5: commit**

```bash
git add internal/prompt internal/team/run.go internal/web/api_access.go
git commit -m "prompt: command rule matching, deny from rules, blocked commands in the prompt"
```

### Task 3: team: the rules at run, the denials on Ask and the user's decisions

**Files:**
- Create: `internal/team/commands.go`
- Create: `internal/team/commands_test.go`
- Modify: `internal/team/run.go` (`startRun`: effective rules, grants, `BlockedCommands`; `args` with `cmdDeny`; `recordDenials` with a prefix)

**Interfaces:**
- Consumes: Task 1 (`CommandRules`, `TakeCommandGrants`, `AddCommandGrant`, `SetCommandRules`, `RecordAccessDenial` with a prefix, `GetAccessRequest`, `DismissAccessRequest`), Task 2 (`EffectiveRules`, `MatchCommand`, `DenyPrefixes`, `BlockedPrefixes`, `Settings`).
- Produces:

```go
func (t *Team) EffectiveCommandRules(projectID int64) ([]store.CommandRule, error)
func (t *Team) AllowCommandOnce(accessID int64) error
func (t *Team) AllowCommandInProject(accessID int64) error
func (t *Team) BlockCommandInProject(accessID int64) error
var ErrNotCommandRequest = errors.New("this request is not about a command")
```

- [ ] **Step 1: the tests**

`internal/team/commands_test.go`, with the fixture from `fake_test.go` (`setup(t)`; `f.rook` has tools: give it
`shell` with `f.st.UpdateAgent`; `f.fs.last(t, agent)` returns the last `runner.Spec`; see `library_test.go` for
how a run is started and how `--settings` / `--append-system-prompt` are read from `spec.Args`):

```go
package team

import (
	"strings"
	"testing"

	"foreman/internal/runner"
	"foreman/internal/store"
)

func argAfter(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestCommandRulesInRun(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"shell"}
	f.st.UpdateAgent(f.rook)
	f.st.SetCommandRules(f.p.ID, []store.CommandRule{{Prefix: "git push", Mode: store.CmdAllow}, {Prefix: "docker", Mode: store.CmdBlock}})
	f.task(t, "Ship", f.rook, store.StatusQueued)
	f.tm.Kick(f.p.ID) // or the call the existing tests use to start Rook's run
	spec := f.fs.last(t, f.rook)
	settings := argAfter(spec.Args, "--settings")
	if strings.Contains(settings, "git push") || !strings.Contains(settings, "Bash(docker:*)") || !strings.Contains(settings, "Bash(rm -rf:*)") {
		t.Fatalf("settings = %s", settings)
	}
	if !strings.Contains(argAfter(spec.Args, "--append-system-prompt"), "do not try them: docker, sudo.") {
		t.Fatal("linia cu comenzile blocate lipseste")
	}
}

func TestAskDenialAllowOnceAndProject(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"shell"}
	f.st.UpdateAgent(f.rook)
	task := f.task(t, "Ship", f.rook, store.StatusInProgress)
	ar := activeRun{projectID: f.p.ID, taskID: task.ID}
	f.tm.work.Lock()
	f.tm.recordDenials(ar, f.rook, []runner.Denial{
		{Tool: "Bash", Detail: "echo ok && git push origin main"},
		{Tool: "Bash", Detail: "sudo rm x"},
	})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Prefix != "git push" {
		t.Fatalf("doar git push (Ask) face cerere, sudo (Block) nu: %+v", reqs)
	}
	if err := f.tm.AllowCommandOnce(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	pending, _ := f.st.Undelivered(f.rook.ID)
	if len(pending) == 0 || !strings.Contains(pending[len(pending)-1].Text, "allowed once") {
		t.Fatalf("Rook nu a fost trezit: %+v", pending)
	}
	if got, _ := f.st.GetTask(task.ID); got.Status != store.StatusQueued && got.Status != store.StatusInProgress {
		t.Fatalf("status = %s", got.Status)
	}
	if r, _ := f.st.ListOpenAccessRequests(f.p.ID); len(r) != 0 {
		t.Fatal("cererea a ramas deschisa")
	}
	// the grant: Kick may already start Rook's run (and consume the grant); then that run's --settings
	// doesn't have git push in deny, otherwise the grant is still there
	if spec, ok := f.fs.lastOK(f.rook); ok {
		if strings.Contains(argAfter(spec.Args, "--settings"), "git push") {
			t.Fatal("run-ul de dupa Allow once are git push in deny")
		}
	} else if g, _ := f.st.TakeCommandGrants(f.rook.ID); len(g) != 1 || g[0] != "git push" {
		t.Fatalf("%v", g)
	}
	// Allow in this project writes the project's rule
	f.tm.work.Lock()
	f.tm.recordDenials(ar, f.rook, []runner.Denial{{Tool: "Bash", Detail: "git push"}})
	f.tm.work.Unlock()
	reqs, _ = f.st.ListOpenAccessRequests(f.p.ID)
	if err := f.tm.AllowCommandInProject(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	eff, _ := f.tm.EffectiveCommandRules(f.p.ID)
	for _, r := range eff {
		if r.Prefix == "git push" && r.Mode != store.CmdAllow {
			t.Fatalf("%+v", eff)
		}
	}
	// another project stays on the global rule (Ask)
	other, _ := f.tm.EffectiveCommandRules(f.p.ID + 999)
	for _, r := range other {
		if r.Prefix == "git push" && r.Mode != store.CmdAsk {
			t.Fatalf("%+v", other)
		}
	}
}

func TestBlockCommandAndNonCommandRequest(t *testing.T) {
	f := setup(t)
	f.rook.Tools = []string{"shell"}
	f.st.UpdateAgent(f.rook)
	f.tm.work.Lock()
	f.tm.recordDenials(activeRun{projectID: f.p.ID}, f.rook, []runner.Denial{{Tool: "Bash", Detail: "rm -rf build"}})
	f.tm.work.Unlock()
	reqs, _ := f.st.ListOpenAccessRequests(f.p.ID)
	if err := f.tm.BlockCommandInProject(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	proj, _ := f.st.CommandRules(f.p.ID)
	if len(proj) != 1 || proj[0].Prefix != "rm -rf" || proj[0].Mode != store.CmdBlock {
		t.Fatalf("%+v", proj)
	}
	// tool request (agent without Shell): the command actions refuse it
	f.vera.Tools = nil
	f.st.UpdateAgent(f.vera)
	f.st.RecordAccessDenial(f.p.ID, f.vera.ID, nil, "Bash", "ls", "")
	reqs, _ = f.st.ListOpenAccessRequests(f.p.ID)
	if err := f.tm.AllowCommandOnce(reqs[len(reqs)-1].ID); err != ErrNotCommandRequest {
		t.Fatalf("err = %v", err)
	}
}
```

(Check the names in the fixture: `f.p`, `f.rook`, `f.vera`, `f.fs.last`, `f.wantStatus`, `f.task`; `f.fs.lastOK(agent)`
is a new, small helper in `fake_test.go`: the agent's last spec and `true`, or `false` if no run has started;
after Allow once the task may already be In progress again if the run started, so `wantStatus` accepts Queued or
In progress in that case; `runner.Denial`
has the fields `Tool`, `Detail`; adapt if they differ. If `recordDenials` also needs other fields from `activeRun`,
fill them in.)

- [ ] **Step 2: run it, it must fail**

Run: `go test ./internal/team/ -run 'TestCommandRulesInRun|TestAskDenial|TestBlockCommand'`
Expected: FAIL.

- [ ] **Step 3: the implementation**

`internal/team/commands.go`:

```go
package team

import (
	"errors"
	"fmt"
	"slices"

	"foreman/internal/prompt"
	"foreman/internal/store"
)

var ErrNotCommandRequest = errors.New("this request is not about a command")

// EffectiveCommandRules: the global rules with the project's overrides.
func (t *Team) EffectiveCommandRules(projectID int64) ([]store.CommandRule, error) {
	global, err := t.st.CommandRules(0)
	if err != nil {
		return nil, err
	}
	project, err := t.st.CommandRules(projectID)
	if err != nil {
		return nil, err
	}
	return prompt.EffectiveRules(global, project), nil
}

func (t *Team) AllowCommandOnce(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		return "allowed once", t.st.AddCommandGrant(r.ProjectID, r.AgentID, r.Prefix)
	}, true)
}

func (t *Team) AllowCommandInProject(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		return "allowed in this project", t.setProjectRule(r.ProjectID, r.Prefix, store.CmdAllow)
	}, true)
}

func (t *Team) BlockCommandInProject(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		return "", t.setProjectRule(r.ProjectID, r.Prefix, store.CmdBlock)
	}, false)
}

// setProjectRule sets (or replaces) a project rule, keeping the rest.
func (t *Team) setProjectRule(projectID int64, prefix, mode string) error {
	rules, err := t.st.CommandRules(projectID)
	if err != nil {
		return err
	}
	rules = slices.DeleteFunc(rules, func(r store.CommandRule) bool { return r.Prefix == prefix })
	rules = append(rules, store.CommandRule{Prefix: prefix, Mode: mode})
	return t.st.SetCommandRules(projectID, rules)
}

// decideCommand applies the decision on a command request, closes it and, on Allow, wakes the agent
// (undelivered message) and puts the task back in the queue.
func (t *Team) decideCommand(accessID int64, apply func(store.AccessRequest) (string, error), wake bool) error {
	t.work.Lock()
	r, err := t.st.GetAccessRequest(accessID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if r.Prefix == "" {
		t.work.Unlock()
		return ErrNotCommandRequest
	}
	how, err := apply(r)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if err := t.st.DismissAccessRequest(r.ID); err != nil {
		t.work.Unlock()
		return err
	}
	if wake {
		a, err := t.st.GetAgent(r.AgentID)
		if err != nil {
			t.work.Unlock()
			return err
		}
		if r.TaskID != nil {
			if err := t.requeueTaskFor(*r.TaskID, a); err != nil {
				t.work.Unlock()
				return err
			}
		}
		msg := fmt.Sprintf("You may now run %q (%s by the user). Run it again if you still need it.", r.Detail, how)
		if _, err := t.addUserMessage(a, clip(msg), nil, true, false); err != nil {
			t.work.Unlock()
			return err
		}
	}
	t.emit(r.ProjectID, "access", map[string]int64{"agentId": r.AgentID})
	t.work.Unlock()
	t.Kick(r.ProjectID)
	return nil
}

// requeueTaskFor puts the task in the queue if it is In progress at the agent, isn't running right now and isn't waiting for
// an open question (the same conditions as requeueAnswered). Called with t.work locked.
func (t *Team) requeueTaskFor(taskID int64, a store.Agent) error {
	if t.activeTaskID(a.ID) == taskID {
		return nil
	}
	task, err := t.st.GetTask(taskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.Status != store.StatusInProgress || task.AssigneeID != a.ID {
		return nil
	}
	if waiting, err := t.st.HasOpenQuestionForTask(task.ID); err != nil || waiting {
		return err
	}
	task.Status = store.StatusQueued
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.emit(task.ProjectID, "task", task)
	return nil
}
```

(Check the current signature of `addUserMessage` in `reconcile.go`: after Left for you it has 5 arguments
`(a, text, attachmentIDs, reply, skipParent)`; use `skipParent = false`. If `requeueAnswered` can be
rewritten to call `requeueTaskFor`, do it, so that there aren't two copies of the same conditions.)

`run.go`:
- In `startRun`, before `prompt.LinksFor`: `rules, err := t.EffectiveCommandRules(p.ID)` (error -> return err);
  `granted, err := t.st.TakeCommandGrants(a.ID)` (error -> log and `granted = nil`); after `pl := prompt.LinksFor(...)`:
  `if slices.Contains(a.Tools, "shell") { pl.BlockedCommands = prompt.BlockedPrefixes(rules) }`.
  `cmdDeny := prompt.DenyPrefixes(rules, granted)` passed to `t.args`.
- `args(..., lb library.Build, cmdDeny []string)` uses `prompt.Settings(a.Tools, home, lb.Allow, cmdDeny)`.
- `recordDenials`: at the start `rules, _ := t.EffectiveCommandRules(ar.projectID)`; for a denial `d.Tool == "Bash"`
  of an agent with `shell`: `mode, prefix := prompt.MatchCommand(d.Detail, rules)`;
  `block` -> no request is created (only the event in the task's history, as today); `ask` -> a request with `prefix`;
  otherwise (no rule) -> a tool request, as today (`prefix = ""`). The deduplication key `seen` becomes `d.Tool+"|"+prefix`.
  For agents without `shell` the behavior stays unchanged (`prefix = ""`).

- [ ] **Step 4: run**

Run: `go test -race ./internal/team/ ./internal/prompt/ ./internal/store/ && go vet ./...`
Expected: PASS

- [ ] **Step 5: commit**

```bash
git add internal/team
git commit -m "team: the command rules at every run; denials on Ask become requests; Allow once / in project / Block"
```

### Task 4: API

**Files:**
- Create: `internal/web/api_commands.go`
- Create: `internal/web/commands_test.go`
- Modify: `internal/web/server.go` (routes)
- Modify: `internal/web/api_access.go` (`accessView.Prefix`; `CanEnableShell` with rules)

**Interfaces:**
- Consumes: Task 1-3.
- Produces:

```
GET  /api/settings/commands                     -> 200 [{prefix, mode}]
PUT  /api/settings/commands  [{prefix, mode}]   -> 204 | 400 {error}
POST /api/settings/commands/reset               -> 204
GET  /api/projects/{id}/commands                -> 200 {global, project, effective, warnings}
PUT  /api/projects/{id}/commands [{prefix, mode}] -> 204 | 400
POST /api/access/{id}/allow-once                -> 204 | 409 (not a command request)
POST /api/access/{id}/allow-project             -> 204 | 409
POST /api/access/{id}/block-project             -> 204 | 409

accessView: + prefix string
```
- [ ] **Step 1: the test**

`internal/web/commands_test.go` (the helpers `setup`, `e.do`, `e.createProject`, `e.addWorker` from `server_test.go`):

```go
package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestCommandSettingsAPI(t *testing.T) {
	e := setup(t)
	code, raw := e.do(t, "GET", "/api/settings/commands", nil)
	var global []store.CommandRule
	json.Unmarshal(raw, &global)
	if code != http.StatusOK || len(global) != 4 {
		t.Fatalf("%d %s", code, raw)
	}
	for _, bad := range []any{
		[]map[string]string{{"prefix": "git push; rm", "mode": "ask"}},
		[]map[string]string{{"prefix": "", "mode": "ask"}},
		[]map[string]string{{"prefix": strings.Repeat("a", 81), "mode": "ask"}},
		[]map[string]string{{"prefix": "docker", "mode": "maybe"}},
	} {
		if code, _ := e.do(t, "PUT", "/api/settings/commands", bad); code != http.StatusBadRequest {
			t.Fatalf("acceptat %v: %d", bad, code)
		}
	}
	if _, raw := e.do(t, "GET", "/api/settings/commands", nil); !strings.Contains(string(raw), "git push") {
		t.Fatal("o cerere invalida a schimbat lista")
	}
	if code, _ := e.do(t, "PUT", "/api/settings/commands", []map[string]string{{"prefix": " docker ", "mode": "block"}}); code != http.StatusNoContent {
		t.Fatalf("%d", code)
	}
	e.do(t, "POST", "/api/settings/commands/reset", nil)

	p := e.createProject(t, t.TempDir())
	path := "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/commands"
	e.do(t, "PUT", path, []map[string]string{{"prefix": "git", "mode": "block"}, {"prefix": "git status", "mode": "allow"}})
	_, raw = e.do(t, "GET", path, nil)
	var d struct {
		Effective []store.CommandRule `json:"effective"`
		Warnings  []string            `json:"warnings"`
	}
	json.Unmarshal(raw, &d)
	if len(d.Effective) != 6 || len(d.Warnings) != 1 {
		t.Fatalf("%s", raw)
	}
}

func TestAccessCommandActionsAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	w := e.addWorker(t, p.ID, "Rook")
	w.Tools = []string{"shell"}
	e.st.UpdateAgent(w)
	e.st.RecordAccessDenial(p.ID, w.ID, nil, "Bash", "git push origin main", "git push")
	e.st.RecordAccessDenial(p.ID, w.ID, nil, "Bash", "ls", "")
	reqs, _ := e.st.ListOpenAccessRequests(p.ID)
	cmdID, toolID := strconv.FormatInt(reqs[0].ID, 10), strconv.FormatInt(reqs[1].ID, 10)
	if code, _ := e.do(t, "POST", "/api/access/"+toolID+"/allow-once", nil); code != http.StatusConflict {
		t.Fatalf("cerere de tool: %d", code)
	}
	if code, raw := e.do(t, "POST", "/api/access/"+cmdID+"/allow-project", nil); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	_, raw := e.do(t, "GET", "/api/projects/"+strconv.FormatInt(p.ID, 10), nil)
	if strings.Contains(string(raw), `"prefix":"git push"`) {
		t.Fatal("cererea a ramas in Needs you")
	}
	// agent without Shell refused at sudo (Block): "Enable Shell" is no longer offered
	v := e.addWorker(t, p.ID, "Vera")
	e.st.RecordAccessDenial(p.ID, v.ID, nil, "Bash", "sudo ls", "")
	_, raw = e.do(t, "GET", "/api/projects/"+strconv.FormatInt(p.ID, 10), nil)
	if strings.Contains(string(raw), `"canEnableShell":true`) {
		t.Fatalf("Enable Shell oferit pentru o comanda blocata: %s", raw)
	}
}
```

(Check: `e.st` exists in `env`; otherwise use the existing helper for the store. Whether `do` with a slice body works.)

- [ ] **Step 2: run it, it must fail**

Run: `go test ./internal/web/ -run 'TestCommandSettingsAPI|TestAccessCommandActionsAPI'`
Expected: FAIL (missing routes).

- [ ] **Step 3: the implementation**

`api_commands.go`:

```go
package web

import (
	"errors"
	"net/http"

	"foreman/internal/prompt"
	"foreman/internal/store"
	"foreman/internal/team"
)

func (s *Server) getGlobalCommands(w http.ResponseWriter, r *http.Request) {
	rules, err := s.st.CommandRules(0)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) putGlobalCommands(w http.ResponseWriter, r *http.Request) {
	s.putCommands(w, r, 0)
}

func (s *Server) resetGlobalCommands(w http.ResponseWriter, r *http.Request) {
	if err := s.st.ResetGlobalCommandRules(); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// putCommands validates and replaces a level's list (0 = global).
func (s *Server) putCommands(w http.ResponseWriter, r *http.Request, projectID int64) {
	var in []store.CommandRule
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	rules, err := prompt.ValidateRules(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.st.SetCommandRules(projectID, rules); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getProjectCommands(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(id); err != nil {
		fail(w, err)
		return
	}
	global, err := s.st.CommandRules(0)
	if err != nil {
		fail(w, err)
		return
	}
	project, err := s.st.CommandRules(id)
	if err != nil {
		fail(w, err)
		return
	}
	eff := prompt.EffectiveRules(global, project)
	writeJSON(w, http.StatusOK, map[string]any{"global": global, "project": project, "effective": eff, "warnings": prompt.RuleWarnings(eff)})
}

func (s *Server) putProjectCommands(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(id); err != nil {
		fail(w, err)
		return
	}
	s.putCommands(w, r, id)
}

func (s *Server) accessCommand(w http.ResponseWriter, r *http.Request, act func(int64) error) {
	req, err := s.getAccess(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := act(req.ID); err != nil {
		if errors.Is(err, team.ErrNotCommandRequest) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) allowCommandOnce(w http.ResponseWriter, r *http.Request) {
	s.accessCommand(w, r, s.team.AllowCommandOnce)
}
func (s *Server) allowCommandProject(w http.ResponseWriter, r *http.Request) {
	s.accessCommand(w, r, s.team.AllowCommandInProject)
}
func (s *Server) blockCommandProject(w http.ResponseWriter, r *http.Request) {
	s.accessCommand(w, r, s.team.BlockCommandInProject)
}
```

Routes in `server.go`, next to the `/api/access` ones:

```go
	mux.HandleFunc("GET /api/settings/commands", s.getGlobalCommands)
	mux.HandleFunc("PUT /api/settings/commands", s.putGlobalCommands)
	mux.HandleFunc("POST /api/settings/commands/reset", s.resetGlobalCommands)
	mux.HandleFunc("GET /api/projects/{id}/commands", s.getProjectCommands)
	mux.HandleFunc("PUT /api/projects/{id}/commands", s.putProjectCommands)
	mux.HandleFunc("POST /api/access/{id}/allow-once", s.allowCommandOnce)
	mux.HandleFunc("POST /api/access/{id}/allow-project", s.allowCommandProject)
	mux.HandleFunc("POST /api/access/{id}/block-project", s.blockCommandProject)
```

`api_access.go`: `accessView` gets `Prefix string `json:"prefix"``; `accessViews` computes once
`rules, err := s.team.EffectiveCommandRules(projectID)` and `CanEnableShell = r.Prefix == "" && r.Tool == "Bash" &&
!has(shell) && !prompt.AlwaysDeniedBash(r.Detail, a.Tools, rules)`; `CanEnablePackages` only for `r.Prefix == ""`.
`enableTool` refuses with 409 a request with a prefix (a tool doesn't help there).

- [ ] **Step 4: run**

Run: `go test ./internal/web/ && go vet ./... && go build -race ./cmd/foreman`
Expected: PASS

- [ ] **Step 5: commit**

```bash
git add internal/web/api_commands.go internal/web/commands_test.go internal/web/server.go internal/web/api_access.go
git commit -m "web: API for the command rules and the actions on command requests"
```

### Task 5: UI: Settings, the section in the project, the card in Needs you

**Files:**
- Create: `internal/web/static/js/commands.js` (the rules editor, used by Settings and by the project)
- Create: `internal/web/static/js/settings.js` (the `#/settings` page)
- Modify: `internal/web/static/js/app.js` (the `#/settings` route)
- Modify: `internal/web/static/js/ui.js` (navigation: `Projects | Library | Settings`)
- Modify: `internal/web/static/js/projects.js` (the “Commands” section in the project form)
- Modify: `internal/web/static/js/access.js` (the buttons for requests with `prefix`)
- Modify: `internal/web/static/app.css`

**Interfaces:**
- Consumes: the routes from Task 4.

- [ ] **Step 1: the editor and the Settings page**

`commands.js`:

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

const MODES = [["allow", "Allow"], ["ask", "Ask"], ["block", "Block"]];

// modeSwitch: the Allow / Ask / Block switch; onChange(mode)
function modeSwitch(current, onChange, { inherit = null } = {}) {
  const opts = inherit ? [["", `Inherit (${inherit})`], ...MODES] : MODES;
  return el("div", { class: "seg", role: "group" }, opts.map(([v, label]) =>
    el("button", { type: "button", class: "seg-btn" + (v === current ? " active" : ""), "aria-pressed": String(v === current),
      onclick: () => onChange(v) }, label)));
}

// globalCommands: the list in Settings (immediate save of the whole list).
export function globalCommands() {
  const box = el("section", { class: "section cmd-rules" });
  let rules = [];
  async function load() {
    try { rules = await api("/api/settings/commands"); draw(); } catch (err) { toast(err.message); }
  }
  async function save(next) {
    try { await api("/api/settings/commands", { method: "PUT", body: next }); rules = next; draw(); }
    catch (err) { toast(err.message); draw(); }
  }
  function draw() {
    const input = el("input", { type: "text", maxlength: 80, placeholder: "e.g. docker", "aria-label": "Command" });
    const add = () => { const v = input.value.trim(); if (v) save([...rules, { prefix: v, mode: "ask" }]); };
    input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); add(); } });
    box.replaceChildren(
      el("h2", {}, "Commands"),
      el("p", { class: "hint" }, "Rules for terminal commands of agents with Shell. Allow runs it, Ask refuses it and asks you in Needs you, Block refuses it. Rules match how a command starts, so an agent with Shell can get around them (for example with bash -c): they are a safety net, not a sandbox."),
      el("div", { class: "cmd-table" }, rules.map((r) => el("div", { class: "cmd-row" },
        el("code", { class: "cmd-prefix" }, r.prefix),
        modeSwitch(r.mode, (m) => save(rules.map((x) => x.prefix === r.prefix ? { ...x, mode: m } : x))),
        el("button", { type: "button", class: "link-btn danger", "aria-label": `Remove ${r.prefix}`,
          onclick: () => save(rules.filter((x) => x.prefix !== r.prefix)) }, "Remove")))),
      el("div", { class: "cmd-add" }, input, el("button", { type: "button", class: "btn small", onclick: add }, "+ Add command"),
        el("span", { class: "grow" }),
        el("button", { type: "button", class: "link-btn", onclick: async () => {
          if (!confirm("Reset the command rules to the defaults?")) return;
          try { await api("/api/settings/commands/reset", { method: "POST" }); load(); } catch (err) { toast(err.message); }
        } }, "Reset to defaults")));
  }
  load();
  return box;
}

// projectCommands: the inherited global rules (Inherit / Allow / Ask / Block) + the commands only the project has.
export function projectCommands(projectId) {
  const box = el("section", { class: "section cmd-rules" });
  let data = { global: [], project: [], warnings: [] };
  async function load() {
    try { data = await api(`/api/projects/${projectId}/commands`); draw(); } catch (err) { toast(err.message); }
  }
  async function save(next) {
    try { await api(`/api/projects/${projectId}/commands`, { method: "PUT", body: next }); load(); }
    catch (err) { toast(err.message); draw(); }
  }
  const setMode = (prefix, mode) => {
    const rest = data.project.filter((x) => x.prefix !== prefix);
    save(mode ? [...rest, { prefix, mode }] : rest);
  };
  function draw() {
    const own = data.project.filter((r) => !data.global.some((g) => g.prefix === r.prefix));
    const input = el("input", { type: "text", maxlength: 80, placeholder: "e.g. docker", "aria-label": "Command" });
    const add = () => { const v = input.value.trim(); if (v) setMode(v, "ask"); };
    input.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); add(); } });
    box.replaceChildren(
      el("h2", {}, "Commands"),
      el("p", { class: "hint" }, "Defaults come from Settings. Override them here for this project, or add commands only this project has."),
      el("div", { class: "cmd-table" },
        data.global.map((g) => {
          const o = data.project.find((x) => x.prefix === g.prefix);
          return el("div", { class: "cmd-row" }, el("code", { class: "cmd-prefix" }, g.prefix),
            modeSwitch(o ? o.mode : "", (m) => setMode(g.prefix, m), { inherit: g.mode }));
        }),
        own.map((r) => el("div", { class: "cmd-row" }, el("code", { class: "cmd-prefix" }, r.prefix),
          modeSwitch(r.mode, (m) => setMode(r.prefix, m)),
          el("button", { type: "button", class: "link-btn danger", onclick: () => setMode(r.prefix, "") }, "Remove")))),
      data.warnings.length ? el("ul", { class: "cmd-warnings" }, data.warnings.map((w) => el("li", {}, w))) : null,
      el("div", { class: "cmd-add" }, input, el("button", { type: "button", class: "btn small", onclick: add }, "+ Add command")));
  }
  load();
  return box;
}
```

`settings.js`:

```js
import { el, topbar } from "./ui.js";
import { globalCommands } from "./commands.js";

// settingsView: the app's settings (for now the command rules).
export function settingsView(root) {
  root.replaceChildren(
    topbar("settings"),
    el("main", { class: "settings-page" },
      el("h1", {}, "Settings"),
      globalCommands()));
}
```

(Check the signature of `topbar` in `ui.js`: after Library it receives a string `"projects"` / `"library"` for the
main navigation; add `["settings", "Settings", "#/settings"]` to the list in `ui.js` and match the call.
In `app.js` add the route `{ pattern: /^#\/settings\/?$/, view: (root) => settingsView(root) }` in the style of the
existing routes; check how the views receive `root`.)

- [ ] **Step 2: the section in the project and the card in Needs you**

`projects.js`: in `form-side`, after `id && linksSection(...)`, add `id && projectCommands(id)` (imported from
`./commands.js`). The buttons in `commands.js` have `type="button"`, so they don't submit the project form; the input
has Enter with `preventDefault`.

`access.js`: for `r.prefix`:

```js
  if (r.prefix) {
    return el("div", { class: "question access cmd-ask" },
      el("div", { class: "question-head" }, agent ? avatar(agent.name, kindOf(agent), 20) : null,
        el("span", { class: "label" }, "COMMAND · ASK"),
        el("strong", {}, `${name} wants to run`),
        r.count > 1 ? ` (${r.count}×)` : null,
        r.ref ? ` · ${r.ref}` : null),
      el("p", { class: "question-text" }, el("code", {}, r.detail || r.prefix), " · ",
        el("span", { class: "stuck-age", "data-since": r.updatedAt }, stuckAge(r.updatedAt)), " ago"),
      el("div", { class: "actions" },
        act("Allow once", "btn small primary", `/api/access/${r.id}/allow-once`),
        act(`Allow "${r.prefix}" in this project`, "btn small", `/api/access/${r.id}/allow-project`),
        act("Block", "btn small", `/api/access/${r.id}/block-project`),
        act("Dismiss", "btn small", `/api/access/${r.id}/dismiss`)));
  }
```

placed at the start of `accessBox`, after the definition of `act` (reuse the existing helper).

`app.css`:

```css
.settings-page { max-width: 880px; margin: 0 auto; padding: 28px 24px 48px; display: grid; gap: 20px; }
.cmd-table { display: grid; gap: 6px; }
.cmd-row { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding: 6px 0; border-bottom: 1px solid var(--line); }
.cmd-prefix { flex: 1 1 160px; font-family: var(--mono); }
.seg { display: inline-flex; border: 1px solid var(--line-2); border-radius: 8px; overflow: hidden; }
.seg-btn { background: none; border: 0; padding: 5px 10px; color: var(--muted); font: inherit; font-size: 13px; cursor: pointer; }
.seg-btn.active { background: var(--col); color: var(--text); }
.cmd-add { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
.cmd-add input { max-width: 260px; }
.cmd-warnings { color: var(--amber); font-size: 13px; margin: 0; padding-left: 18px; }
```

(Check that `--mono`, `--line-2`, `--col`, `.link-btn.danger` exist; use the existing tokens.)

- [ ] **Step 3: verification**

`node --check` on `.mjs` copies of the changed JS files (in the scratchpad). Then on a separate instance
(`HOME=<scratchpad>/chome PATH=<scratchpad>/fakebin:$PATH ./foreman start --port 7799 --no-open`, `fakebin/claude`
just waits): Settings shows the 4 rules and saves a change; a project's form shows “Commands” with
Inherit; a request with a prefix inserted with sqlite3 (`INSERT INTO access_requests (..., prefix) ...`) appears in Needs you
with the 4 buttons, and Allow once closes it. Screenshots with headless Chrome through CDP (1440x900 and 420x900), read
and compared. Stop the processes you started.

- [ ] **Step 4: commit**

```bash
git add internal/web/static
git commit -m "ui: Settings with the command rules, Commands in the project, command requests in Needs you"
```

### Task 6: documentation

**Files:**
- Modify: `docs/guide/safety.md`, `docs/guide/needs-you.md`
- Modify: `CLAUDE.md` (Status)
- Modify: `docs/superpowers/specs/2026-10-08-foreman-command-rules-design.md` (Status)

- [ ] **Step 1:** `safety.md`: the “Always blocked” section becomes “Command rules”: the table with the default rules
  (git push, rm -rf, brew install = Ask; sudo = Block), where they are changed (Settings and the project settings), what
  Allow / Ask / Block mean, that the rules apply only to agents with Shell, that Claude Code's internal tools stay fixed,
  and the limit (prefixes, `bash -c`). Remove the sentence “Approvals for risky actions are planned”.
- [ ] **Step 2:** `needs-you.md`: the “wants to run” requests with Allow once / Allow in this project / Block / Dismiss.
- [ ] **Step 3:** `CLAUDE.md`, after the line “Done (Library”: `Done (command rules, spec in docs/superpowers/specs/2026-10-08-foreman-command-rules-design.md): command_rules (global + per-project override, migration 023), Allow / Ask / Block on prefixes for agents with Shell, the Settings page; denials on Ask reach Needs you with Allow once (command_grants) / Allow in this project / Block.` In “Next”, item 3 becomes “Live approvals (--permission-prompt-tool), global "Live activity" feed”.
- [ ] **Step 4:** spec: `Status: implemented (2026-10-08).`
- [ ] **Step 5: commit** `docs: command rules`.
