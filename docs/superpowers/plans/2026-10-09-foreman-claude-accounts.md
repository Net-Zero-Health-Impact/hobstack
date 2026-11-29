# Claude account per project: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A project can run on a different Claude account (subscription, `CLAUDE_CODE_OAUTH_TOKEN`) than the logged-in CLI; accounts are managed in Settings, chosen per project and in the wizard, and an authentication error pauses the project and shows up in "Needs you".

**Architecture:** New table `claude_accounts` + `projects.account_id` (store). `runner.Spec.Env` puts the token in the process environment (and removes the inherited account variables); `runner.Manager.Check` / `AuthStatus` run `claude` directly for verification. `team.startRun` reads the project's account; `team.authFailed` handles the runs that failed on authentication. Web: `/api/accounts*`, `accountId` on the project and in the wizard; UI: a section in Settings, a select in the project form and in the wizard, a badge, a card in "Needs you".

**Tech Stack:** Go (stdlib), SQLite (modernc.org/sqlite), vanilla JS (ES modules).

**Spec:** `docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md`

## Global Constraints

- Everything the user sees and the texts for agents are in English; code comments in Romanian.
- `go vet ./...`, `go build -race ./...` and `go test ./...` pass.
- JS: copy the file as `.mjs` and run `node --check` (on `.js` it does not catch the errors).
- Cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/foreman` and `GOOS=windows go build ./cmd/foreman`.
- No new dependencies.
- **Migrations are numbered by position, not by file name** (`store.migrate`: `user_version` = the index in the list).
  On `main` the last one is `024_task_files.sql`, so the new file is `025_claude_accounts.sql`. The `task-move-delete` branch
  also has a 025 migration planned: **whoever reaches main second renames their migration to 026** (before the
  merge), otherwise an already migrated database skips one of them. There are no users with 025 applied yet.
- The token never appears in an API response, in a log or on the command line (only in the `claude` process's environment).
- Fail closed: a project with an account never runs on the default account.
- Commits add ONLY the task's files (`git add <paths>`).

## Deviations from the spec (decided while writing the plan)

- **Inherited environment:** the spec always removed `CLAUDE_CODE_OAUTH_TOKEN` / `ANTHROPIC_API_KEY`. The plan removes them **only
  for projects with an account** (plus `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`,
  which would otherwise win over the token or send it elsewhere). On Default the environment stays untouched: "Default" means
  exactly what `claude` started from the same shell would do (including an API key set on purpose).
- `runner.IsAuthError(msg string)` takes the error text (Outcome.Error already contains `result` when `is_error`), with
  the markers `authentication_error`, `invalid api key`, `oauth token`, `not logged in`, `/login`, `api error: 401`
  (without a bare "401": it would also catch "T-401").
- The "account has no token" branch disappears: `AddAccount`/`UpdateAccount` do not accept an empty token, and the FK prevents deleting
  an account that is in use. Any error reading the account makes the run not start (`startFailed`), so again fail closed.
- `RenameAccount` + `UpdateAccountToken` become a single `UpdateAccount(id, name, token)` (empty = unchanged).
- The default account has its own route, `GET /api/accounts/default` (runs `claude auth status`, ~0.5 s), so the list stays fast.

## Review Focus

1. **A new token put over an expired one** (Replace token): `last_error` and `checked_at` are cleared, the Check runs again, and the
   card in "Needs you" disappears on all the account's projects. Test in Task 1 (store) and Task 4 (API, the event on the project).
2. **The shell that started foreman has `ANTHROPIC_API_KEY`**: the project with an account does not see it (otherwise the key wins and the work
   ends up on the wrong account); the project on Default sees it. Test in Task 2.
3. **Changing the account while the team works**: 409 "Stop the team first", nothing saved (not even the other fields). Test in Task 4.
4. **A project from the wizard with a chosen account**: the analysis runs on the account, and the created project keeps it (including when the
   wizard's page was reopened from the card). Test in Task 5.
5. **A run that failed on authentication while working on a task**: the task goes back to Queued (not to Review with "run failed"),
   the project is paused, the note in the agent's thread. Test in Task 3.

---

### Task 1: Migration 025 + store (accounts, the project's account)

**Files:**
- Create: `internal/store/migrations/025_claude_accounts.sql`
- Create: `internal/store/accounts.go`
- Create: `internal/store/accounts_test.go`
- Modify: `internal/store/projects.go` (struct `Project`, `projectCols`, `scanProject`, the two INSERTs)
- Modify: `internal/store/chat.go` (`StartNewChat` uses `newChatTx`)

**Interfaces:**
- Produces:
  - `type Account struct { ID int64; Name string; TokenHint string; CreatedAt time.Time; CheckedAt *time.Time; LastError string; Projects int }` (+ `token` privat)
  - `func (a Account) Env() []string` → `["CLAUDE_CODE_OAUTH_TOKEN=<token>"]`
  - `var ErrAccountInUse error`
  - `func (s *Store) Accounts() ([]Account, error)`
  - `func (s *Store) Account(id int64) (Account, error)` (`ErrNotFound`)
  - `func (s *Store) AddAccount(name, token string) (Account, error)` (`ErrConflict` la nume dublat)
  - `func (s *Store) UpdateAccount(id int64, name, token string) error` (gol = neschimbat)
  - `func (s *Store) DeleteAccount(id int64) error` (`ErrAccountInUse`)
  - `func (s *Store) SetAccountCheck(id int64, errText string) error` (gol = reusit)
  - `func (s *Store) ProjectAccount(projectID int64) (*Account, error)` (nil = Default)
  - `func (s *Store) AccountProjects(id int64) ([]int64, error)`
  - `func (s *Store) SetProjectAccount(projectID int64, accountID *int64, note string) (changed bool, err error)`
  - `Project.AccountID *int64` (json `accountId`)

- [ ] **Step 1: Write the tests**

`internal/store/accounts_test.go`:

```go
package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAccountsCRUD(t *testing.T) {
	s := newStore(t)
	a, err := s.AddAccount("Work", "sk-ant-oat01-secret-ABCD")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == 0 || a.Name != "Work" || a.TokenHint != "ABCD" || a.CheckedAt != nil || a.LastError != "" {
		t.Fatalf("cont nou: %+v", a)
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("token-ul a ajuns in JSON: %s", raw)
	}
	if env := a.Env(); len(env) != 1 || env[0] != "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-secret-ABCD" {
		t.Fatalf("Env = %v", env)
	}
	if _, err := s.AddAccount("work", "alt-token-1234"); !errors.Is(err, ErrConflict) {
		t.Fatalf("nume dublat (alt caz): %v", err)
	}

	if err := s.SetAccountCheck(a.ID, "OAuth token has expired"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Account(a.ID); got.LastError != "OAuth token has expired" || got.CheckedAt != nil {
		t.Fatalf("dupa eroare: %+v", got)
	}
	if err := s.SetAccountCheck(a.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Account(a.ID); got.LastError != "" || got.CheckedAt == nil {
		t.Fatalf("dupa verificare reusita: %+v", got)
	}

	// new token: the old check says nothing about it anymore
	if err := s.SetAccountCheck(a.ID, "expired"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAccount(a.ID, "Acme", "sk-ant-oat01-new-WXYZ"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Account(a.ID)
	if got.Name != "Acme" || got.TokenHint != "WXYZ" || got.LastError != "" || got.CheckedAt != nil {
		t.Fatalf("dupa UpdateAccount: %+v", got)
	}
	// only the name: the token and the check stay
	s.SetAccountCheck(a.ID, "")
	if err := s.UpdateAccount(a.ID, "Acme Team", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Account(a.ID); got.TokenHint != "WXYZ" || got.CheckedAt == nil {
		t.Fatalf("redenumirea a atins token-ul: %+v", got)
	}
	if err := s.UpdateAccount(999, "x", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cont inexistent: %v", err)
	}

	list, err := s.Accounts()
	if err != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("Accounts = %+v, %v", list, err)
	}
}

func TestDeleteAccountInUse(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	a, _ := s.AddAccount("Work", "tok-1234567890")
	if _, err := s.SetProjectAccount(p.ID, &a.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Account(a.ID); got.Projects != 1 {
		t.Fatalf("Projects = %d", got.Projects)
	}
	if err := s.DeleteAccount(a.ID); !errors.Is(err, ErrAccountInUse) {
		t.Fatalf("stergere cont folosit: %v", err)
	}
	if _, err := s.SetProjectAccount(p.ID, nil, "back"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Account(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("contul trebuia sters: %v", err)
	}
}

func TestSetProjectAccountResetsSessions(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	worker := newWorker(t, s, p.ID, "Rook")
	for _, ag := range []Agent{lead, worker} {
		if err := s.SetSession(ag.ID, "sess-old", "hash"); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := s.AddAccount("Work", "tok-1234567890")

	changed, err := s.SetProjectAccount(p.ID, &a.ID, "Claude account changed to Work; starting a new session.")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	for _, ag := range []Agent{lead, worker} {
		got, _ := s.GetAgent(ag.ID)
		if got.SessionID != "" || got.PromptHash != "" {
			t.Fatalf("%s pastreaza sesiunea: %+v", ag.Name, got)
		}
		msgs, earlier, _ := s.ListChat(ag.ID)
		if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "changed to Work") || earlier != 0 {
			t.Fatalf("chat %s: %+v (earlier %d)", ag.Name, msgs, earlier)
		}
	}
	got, err := s.GetProject(p.ID)
	if err != nil || got.AccountID == nil || *got.AccountID != a.ID {
		t.Fatalf("AccountID = %v, %v", got.AccountID, err)
	}
	acct, err := s.ProjectAccount(p.ID)
	if err != nil || acct == nil || acct.ID != a.ID {
		t.Fatalf("ProjectAccount = %+v, %v", acct, err)
	}
	if ids, _ := s.AccountProjects(a.ID); len(ids) != 1 || ids[0] != p.ID {
		t.Fatalf("AccountProjects = %v", ids)
	}

	// same account: nothing changes, not even the sessions
	s.SetSession(lead.ID, "sess-new", "hash")
	if changed, err := s.SetProjectAccount(p.ID, &a.ID, "x"); err != nil || changed {
		t.Fatalf("acelasi cont: changed=%v err=%v", changed, err)
	}
	if got, _ := s.GetAgent(lead.ID); got.SessionID != "sess-new" {
		t.Fatal("acelasi cont a sters sesiunea")
	}

	// back to Default
	if changed, err := s.SetProjectAccount(p.ID, nil, "Claude account changed to Default; starting a new session."); err != nil || !changed {
		t.Fatalf("Default: changed=%v err=%v", changed, err)
	}
	if acct, err := s.ProjectAccount(p.ID); err != nil || acct != nil {
		t.Fatalf("Default: %+v, %v", acct, err)
	}
	if _, err := s.SetProjectAccount(999, nil, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("proiect inexistent: %v", err)
	}
}

func TestCreateProjectWithAccount(t *testing.T) {
	s := newStore(t)
	a, _ := s.AddAccount("Work", "tok-1234567890")
	p := Project{Name: "Acme", Workdir: t.TempDir(), AccountID: &a.ID}
	if _, err := s.CreateProject(&p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetProject(p.ID)
	if got.AccountID == nil || *got.AccountID != a.ID {
		t.Fatalf("CreateProject: %v", got.AccountID)
	}
	q := Project{Name: "Team", Workdir: t.TempDir(), AccountID: &a.ID}
	if _, err := s.CreateProjectWithTeam(&q, []NewMember{{Agent: Agent{Name: "Ana", Role: "Lead", Model: "sonnet"}, Parent: -1, Reviewer: -1}}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetProject(q.ID)
	if got.AccountID == nil || *got.AccountID != a.ID {
		t.Fatalf("CreateProjectWithTeam: %v", got.AccountID)
	}
	// UpdateProject does not touch the account (it changes only through SetProjectAccount)
	got.Name = "Team 2"
	got.AccountID = nil
	if err := s.UpdateProject(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.GetProject(q.ID); again.AccountID == nil {
		t.Fatal("UpdateProject a sters contul")
	}
}
```

- [ ] **Step 2: Run the tests, they must fail**

Run: `go test ./internal/store/ -run 'Account|ProjectAccount' -count=1`
Expected: FAIL at compile time (`undefined: AddAccount`, `unknown field AccountID`).

- [ ] **Step 3: The migration**

`internal/store/migrations/025_claude_accounts.sql`:

```sql
-- Claude accounts (subscription, CLAUDE_CODE_OAUTH_TOKEN from `claude setup-token`) chosen per project.
-- projects.account_id NULL = Default: the CLI logged in on the machine.
CREATE TABLE claude_accounts (
  id          INTEGER PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE COLLATE NOCASE,
  token       TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  checked_at  TEXT NOT NULL DEFAULT '',  -- last successful check; '' = never
  last_error  TEXT NOT NULL DEFAULT ''   -- last authentication error; '' = works
);
ALTER TABLE projects ADD COLUMN account_id INTEGER REFERENCES claude_accounts(id);
```

- [ ] **Step 4: `internal/store/accounts.go`**

```go
package store

import (
	"database/sql"
	"errors"
	"time"
)

// Account is a Claude (subscription) account on which the projects that choose it run, through
// CLAUDE_CODE_OAUTH_TOKEN. The token is a private field: it never reaches JSON.
type Account struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	TokenHint string     `json:"tokenHint"` // last 4 characters, so the user recognizes it
	CreatedAt time.Time  `json:"createdAt"`
	CheckedAt *time.Time `json:"checkedAt"` // last successful check; nil = never
	LastError string     `json:"lastError"` // last authentication error; empty = works
	Projects  int        `json:"projects"`  // how many projects use it
	token     string
}

// ErrAccountInUse: the account is chosen by projects; it is deleted only after you move them to another account.
var ErrAccountInUse = errors.New("the account is used by projects; move them to another account first")

// Env: the environment for the runs that use the account.
func (a Account) Env() []string { return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + a.token} }

const accountCols = `id, name, token, created_at, checked_at, last_error,
	(SELECT COUNT(*) FROM projects WHERE projects.account_id = claude_accounts.id)`

func scanAccount(sc scanner) (Account, error) {
	var a Account
	var created, checked string
	err := sc.Scan(&a.ID, &a.Name, &a.token, &created, &checked, &a.LastError, &a.Projects)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	a.CreatedAt = parseTime(created)
	if checked != "" {
		t := parseTime(checked)
		a.CheckedAt = &t
	}
	a.TokenHint = tokenHint(a.token)
	return a, nil
}

// tokenHint: the last 4 characters; a short token gets no hint (it would be almost all of it).
func tokenHint(token string) string {
	r := []rune(token)
	if len(r) < 12 {
		return ""
	}
	return string(r[len(r)-4:])
}

func (s *Store) Accounts() ([]Account, error) {
	rows, err := s.db.Query(`SELECT ` + accountCols + ` FROM claude_accounts ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Account(id int64) (Account, error) {
	return scanAccount(s.db.QueryRow(`SELECT `+accountCols+` FROM claude_accounts WHERE id = ?`, id))
}

// AddAccount saves a new account. The name is unique (case-insensitive).
// The validation (name, token format) is in web.
func (s *Store) AddAccount(name, token string) (Account, error) {
	res, err := s.db.Exec(`INSERT INTO claude_accounts (name, token, created_at) VALUES (?, ?, ?)`, name, token, now())
	if isUnique(err) {
		return Account{}, ErrConflict
	}
	if err != nil {
		return Account{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Account{}, err
	}
	return s.Account(id)
}

// UpdateAccount changes the name and/or the token (empty = unchanged). A new token clears
// the old check's result: it says nothing about it anymore.
func (s *Store) UpdateAccount(id int64, name, token string) error {
	if _, err := s.Account(id); err != nil {
		return err
	}
	if name != "" {
		_, err := s.db.Exec(`UPDATE claude_accounts SET name = ? WHERE id = ?`, name, id)
		if isUnique(err) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
	}
	if token != "" {
		if _, err := s.db.Exec(`UPDATE claude_accounts SET token = ?, checked_at = '', last_error = '' WHERE id = ?`, token, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteAccount(id int64) error {
	a, err := s.Account(id)
	if err != nil {
		return err
	}
	if a.Projects > 0 {
		return ErrAccountInUse
	}
	return mustAffect(s.db.Exec(`DELETE FROM claude_accounts WHERE id = ?`, id))
}

// SetAccountCheck saves the result of a check (Check or a run that failed on authentication).
// errText empty = success: checked_at becomes now and the error is cleared.
func (s *Store) SetAccountCheck(id int64, errText string) error {
	if errText == "" {
		return mustAffect(s.db.Exec(`UPDATE claude_accounts SET checked_at = ?, last_error = '' WHERE id = ?`, now(), id))
	}
	return mustAffect(s.db.Exec(`UPDATE claude_accounts SET last_error = ? WHERE id = ?`, errText, id))
}

// ProjectAccount: the account the project runs on; nil = Default (the logged-in CLI).
func (s *Store) ProjectAccount(projectID int64) (*Account, error) {
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT account_id FROM projects WHERE id = ?`, projectID).Scan(&id); err != nil {
		return nil, notFound(err)
	}
	if !id.Valid {
		return nil, nil
	}
	a, err := s.Account(id.Int64)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// AccountProjects: the ids of the projects that use the account.
func (s *Store) AccountProjects(id int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT id FROM projects WHERE account_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var pid int64
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// SetProjectAccount moves the project to another account (nil = Default). Each agent starts a new chat
// (like "New chat", with the note given in the thread), so a conversation does not pass from one account to another
// through --resume. Same account: nothing changes (changed = false).
func (s *Store) SetProjectAccount(projectID int64, accountID *int64, note string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur sql.NullInt64
	if err := tx.QueryRow(`SELECT account_id FROM projects WHERE id = ?`, projectID).Scan(&cur); err != nil {
		return false, notFound(err)
	}
	if (accountID == nil && !cur.Valid) || (accountID != nil && cur.Valid && cur.Int64 == *accountID) {
		return false, nil
	}
	if _, err := tx.Exec(`UPDATE projects SET account_id = ? WHERE id = ?`, nullPtr(accountID), projectID); err != nil {
		return false, err
	}
	rows, err := tx.Query(`SELECT id FROM agents WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return false, err
	}
	var agents []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		agents = append(agents, id)
	}
	rows.Close() // a single connection: we close the cursor before other commands
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, id := range agents {
		if _, _, err := newChatTx(tx, projectID, id, note); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}
```

- [ ] **Step 5: `newChatTx` in `internal/store/chat.go`**

Replace the body of `StartNewChat` between `if err := tx.QueryRow(...project_id...)` and `tx.Commit()` with the call to the helper,
and add the helper under the function:

```go
func (s *Store) StartNewChat(agentID int64, text string) (Message, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()

	var projectID int64
	if err := tx.QueryRow(`SELECT project_id FROM agents WHERE id = ?`, agentID).Scan(&projectID); err != nil {
		return Message{}, notFound(err)
	}
	id, ts, err := newChatTx(tx, projectID, agentID, text)
	if err != nil {
		return Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, err
	}
	return Message{ID: id, ProjectID: projectID, AgentID: agentID, Kind: KindEvent, Text: text,
		Delivered: true, CreatedAt: parseTime(ts), Attachments: []Attachment{}}, nil
}

// newChatTx writes the note into the agent's thread, deletes its Claude session and moves the start of
// the chat to the note (in the given transaction). It returns the note's id and its moment.
func newChatTx(tx *sql.Tx, projectID, agentID int64, text string) (int64, string, error) {
	ts := now()
	res, err := tx.Exec(`INSERT INTO messages (project_id, agent_id, kind, author, text, run_id, delivered, created_at)
		VALUES (?, ?, ?, '', ?, NULL, 1, ?)`, projectID, agentID, KindEvent, text, ts)
	if err != nil {
		return 0, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, "", err
	}
	if _, err := tx.Exec(`UPDATE agents SET session_id = '', prompt_hash = '', chat_from = ? WHERE id = ?`, id, agentID); err != nil {
		return 0, "", err
	}
	return id, ts, nil
}
```

- [ ] **Step 6: `Project.AccountID` in `internal/store/projects.go`**

In the struct, after `Favorite`:

```go
	AccountID   *int64    `json:"accountId"` // the Claude account; nil = Default (the logged-in CLI). It changes only through SetProjectAccount
```

`projectCols` and `scanProject`:

```go
const projectCols = `id, name, goal, context, workdir, paused, max_parallel, budget_usd, autonomy, favorite, created_at, account_id`

func scanProject(sc scanner) (Project, error) {
	var p Project
	var created string
	var account sql.NullInt64
	err := sc.Scan(&p.ID, &p.Name, &p.Goal, &p.Context, &p.Workdir, &p.Paused, &p.MaxParallel, &p.BudgetUSD, &p.Autonomy, &p.Favorite, &created, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	p.CreatedAt = parseTime(created)
	if account.Valid {
		p.AccountID = &account.Int64
	}
	return p, nil
}
```

In `CreateProject` and `CreateProjectWithTeam`, both INSERTs become:

```go
	res, err := tx.Exec(`INSERT INTO projects (name, goal, context, workdir, paused, max_parallel, budget_usd, autonomy, created_at, account_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Goal, p.Context, p.Workdir, p.Paused, p.MaxParallel, p.BudgetUSD, p.Autonomy, created, nullPtr(p.AccountID))
```

`UpdateProject` stays unchanged (it does not write `account_id`).

- [ ] **Step 7: Run the store tests**

Run: `go test ./internal/store/ -count=1`
Expected: PASS (including `TestOpenAppliesMigrationsOnce` and the old chat tests).

- [ ] **Step 8: Commit**

```bash
git add internal/store/migrations/025_claude_accounts.sql internal/store/accounts.go internal/store/accounts_test.go internal/store/projects.go internal/store/chat.go
git commit -m "store: Claude accounts (claude_accounts) and the project's account"
```

---

### Task 2: runner: the process environment, Check, AuthStatus, IsAuthError

**Files:**
- Create: `internal/runner/env.go`
- Create: `internal/runner/check.go`
- Create: `internal/runner/env_test.go` (no build tag: pure tests)
- Create: `internal/runner/check_test.go` (`//go:build !windows`, uses `testdata/fakeclaude.sh`)
- Modify: `internal/runner/runner.go` (`Spec.Env`, `cmd.Env` in `Start`)
- Modify: `internal/runner/testdata/fakeclaude.sh` (the `auth` and `env` modes)

**Interfaces:**
- Produces:
  - `Spec.Env []string`: `K=V` pairs; non-empty = the inherited account variables are removed and replaced with these
  - `func IsAuthError(msg string) bool`
  - `func (m *Manager) Check(ctx context.Context, env []string) error`
  - `type AuthStatus struct { LoggedIn bool; AuthMethod, Email, SubscriptionType string }` (json `loggedIn`, `authMethod`, `email`, `subscriptionType`)
  - `func (m *Manager) AuthStatus(ctx context.Context) (AuthStatus, error)`

- [ ] **Step 1: Extend `fakeclaude.sh`**

Put at the start of the file, after the comment (before `case`):

```sh
# `claude auth status --json`: the machine's fake login
if [ "$1" = "auth" ]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","email":"me@example.com","subscriptionType":"max"}'
  exit 0
fi
```

and in `case`, before `*)`:

```sh
env)
  # shows which account the process would use (the tests for Spec.Env)
  echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"token=$CLAUDE_CODE_OAUTH_TOKEN key=$ANTHROPIC_API_KEY\",\"total_cost_usd\":0,\"session_id\":\"s\"}"
  ;;
```

- [ ] **Step 2: Write the tests**

`internal/runner/env_test.go`:

```go
package runner

import (
	"slices"
	"testing"
)

func TestCleanEnv(t *testing.T) {
	in := []string{"PATH=/bin", "ANTHROPIC_API_KEY=k", "CLAUDE_CODE_OAUTH_TOKEN=t", "ANTHROPIC_BASE_URL=http://gw",
		"ANTHROPIC_AUTH_TOKEN=a", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_USE_VERTEX=1", "HOME=/h", "ANTHROPIC_MODEL=x"}
	got := cleanEnv(in)
	want := []string{"PATH=/bin", "HOME=/h", "ANTHROPIC_MODEL=x"}
	if !slices.Equal(got, want) {
		t.Fatalf("cleanEnv = %v", got)
	}
}

func TestProcEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "inherited")
	if procEnv(nil) != nil {
		t.Fatal("fara env propriu procesul mosteneste tot (nil)")
	}
	env := procEnv([]string{"CLAUDE_CODE_OAUTH_TOKEN=work"})
	if slices.Contains(env, "ANTHROPIC_API_KEY=inherited") || !slices.Contains(env, "CLAUDE_CODE_OAUTH_TOKEN=work") {
		t.Fatalf("procEnv = %v", env)
	}
}

func TestIsAuthError(t *testing.T) {
	yes := []string{
		`API Error: 401 {"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired."}}`,
		"Not logged in · Please run /login",
		"Invalid API key · Fix external API key",
		"OAuth token revoked",
	}
	no := []string{"", "Reached maximum budget ($1)", "the folder Client does not exist", "fix T-401 first", "claude exited without a result"}
	for _, m := range yes {
		if !IsAuthError(m) {
			t.Errorf("trebuia recunoscut: %q", m)
		}
	}
	for _, m := range no {
		if IsAuthError(m) {
			t.Errorf("nu e eroare de autentificare: %q", m)
		}
	}
}
```

`internal/runner/check_test.go`:

```go
//go:build !windows

package runner

import (
	"context"
	"strings"
	"testing"
)

func TestSpecEnvReplacesInheritedAuth(t *testing.T) {
	t.Setenv("FAKE_MODE", "env")
	t.Setenv("ANTHROPIC_API_KEY", "inherited")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "") // the developer's shell may have one
	m := fakeManager(t)

	_, done := start(t, m, Spec{ID: "e1", Key: "agent-1", Dir: t.TempDir(), Env: []string{"CLAUDE_CODE_OAUTH_TOKEN=work-token"}})
	if o := wait(t, done); o.Result != "token=work-token key=" {
		t.Fatalf("cu cont: %q", o.Result)
	}
	_, done = start(t, m, Spec{ID: "e2", Key: "agent-1", Dir: t.TempDir()})
	if o := wait(t, done); o.Result != "token= key=inherited" {
		t.Fatalf("Default trebuie sa mosteneasca mediul: %q", o.Result)
	}
}

func TestCheck(t *testing.T) {
	m := fakeManager(t)
	t.Setenv("FAKE_MODE", "")
	if err := m.Check(context.Background(), []string{"CLAUDE_CODE_OAUTH_TOKEN=x"}); err != nil {
		t.Fatalf("verificare reusita: %v", err)
	}
	t.Setenv("FAKE_MODE", "notlogged")
	if err := m.Check(context.Background(), []string{"CLAUDE_CODE_OAUTH_TOKEN=x"}); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("token respins: %v", err)
	}
	t.Setenv("FAKE_MODE", "crash")
	if err := m.Check(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("crash: %v", err)
	}
	missing := NewManager("/nu/exista/claude", t.TempDir())
	if err := missing.Check(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "cannot run claude") {
		t.Fatalf("binar lipsa: %v", err)
	}
}

func TestAuthStatus(t *testing.T) {
	st, err := fakeManager(t).AuthStatus(context.Background())
	if err != nil || !st.LoggedIn || st.Email != "me@example.com" || st.SubscriptionType != "max" {
		t.Fatalf("AuthStatus = %+v, %v", st, err)
	}
}
```

- [ ] **Step 3: Run the tests, they must fail**

Run: `go test ./internal/runner/ -count=1`
Expected: FAIL at compile time (`undefined: cleanEnv`, `unknown field Env`).

- [ ] **Step 4: `internal/runner/env.go`**

```go
package runner

import (
	"os"
	"slices"
	"strings"
)

// authVars choose the account (or provider) claude runs with. A run with its own account
// (Spec.Env) does not inherit them from the shell that started foreman: an inherited API key or a
// gateway would win over the account's token, and the work would end up on another account.
var authVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}

// cleanEnv removes authVars from the environment (on Windows names are case-insensitive).
func cleanEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(authVars, func(v string) bool { return strings.EqualFold(v, k) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// procEnv: the claude process's environment. Without its own env (Default) it inherits everything (nil);
// with its own env it removes the inherited account variables and adds the given ones.
func procEnv(extra []string) []string {
	if len(extra) == 0 {
		return nil
	}
	return append(cleanEnv(os.Environ()), extra...)
}

// authMarkers: fragments of claude's authentication errors (expired or
// revoked token, logged out, invalid key). Compared case-insensitively.
var authMarkers = []string{"authentication_error", "invalid api key", "oauth token", "not logged in", "/login", "api error: 401"}

// IsAuthError says whether a run's error comes from authentication.
func IsAuthError(msg string) bool {
	m := strings.ToLower(msg)
	for _, s := range authMarkers {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}
```

- [ ] **Step 5: `Spec.Env` and `cmd.Env` in `internal/runner/runner.go`**

In `Spec`, after `Prompt`:

```go
	Env    []string // K=V added to the environment; non-empty = the inherited account variables are removed (see procEnv)
```

In `Start`, after `cmd.Dir = spec.Dir`:

```go
	cmd.Env = procEnv(spec.Env)
```

- [ ] **Step 6: `internal/runner/check.go`**

```go
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Check sends a short message with the given account (env) and says whether authentication works.
// It runs in an empty temporary folder, without tools (a single turn), directly, not through
// Start: no log and no SSE. It costs as much as a short message with haiku.
func (m *Manager) Check(ctx context.Context, env []string) error {
	dir, err := os.MkdirTemp("", "foreman-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(ctx, m.claudeBin, "-p", "Reply with OK", "--model", "haiku",
		"--output-format", "json", "--setting-sources", "user", "--tools", "")
	cmd.Dir = dir
	cmd.Env = procEnv(env)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	if res, ok := lastResult(out); ok {
		if !res.IsError {
			return nil
		}
		for _, msg := range []string{strings.TrimSpace(res.Result), strings.Join(res.Errors, "; "), res.Subtype} {
			if msg != "" {
				return errors.New(msg)
			}
		}
		return errors.New("the check failed")
	}
	if ctx.Err() != nil {
		return errors.New("claude did not answer in time")
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return errors.New(msg)
	}
	if runErr != nil {
		return fmt.Errorf("cannot run claude: %w", runErr)
	}
	return errors.New("claude exited without a result")
}

type checkResult struct {
	Type    string   `json:"type"`
	Subtype string   `json:"subtype"`
	IsError bool     `json:"is_error"`
	Result  string   `json:"result"`
	Errors  []string `json:"errors"`
}

// lastResult looks for the last "result" event in the output (json or stream-json).
func lastResult(out []byte) (checkResult, bool) {
	var found checkResult
	ok := false
	for _, line := range bytes.Split(out, []byte("\n")) {
		var r checkResult
		if json.Unmarshal(bytes.TrimSpace(line), &r) == nil && r.Type == "result" {
			found, ok = r, true
		}
	}
	return found, ok
}

// AuthStatus: the default account, from `claude auth status --json` (inherited environment, as with Default).
type AuthStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	Email            string `json:"email"`
	SubscriptionType string `json:"subscriptionType"`
}

func (m *Manager) AuthStatus(ctx context.Context) (AuthStatus, error) {
	out, err := exec.CommandContext(ctx, m.claudeBin, "auth", "status", "--json").Output()
	var st AuthStatus
	// logged out: claude may exit with a non-zero code, but it still writes the JSON
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		if err != nil {
			return AuthStatus{}, err
		}
		return AuthStatus{}, jerr
	}
	return st, nil
}
```

Note: in `budget` / `notlogged` fakeclaude writes `"errors":["..."]` or `"result":null`; `Errors []string` and `Result string`
accept both (null leaves the field empty).

- [ ] **Step 7: Run the runner tests**

Run: `go test ./internal/runner/ -count=1 -race`
Expected: PASS.

- [ ] **Step 8: Commit**

```bash
git add internal/runner/env.go internal/runner/check.go internal/runner/env_test.go internal/runner/check_test.go internal/runner/runner.go internal/runner/testdata/fakeclaude.sh
git commit -m "runner: env per run (cont Claude), Check, AuthStatus, IsAuthError"
```

---

### Task 3: team: runs on the project's account, authentication errors

**Files:**
- Create: `internal/team/account.go`
- Create: `internal/team/account_test.go`
- Modify: `internal/team/team.go` (`activeRun.accountID`)
- Modify: `internal/team/run.go` (`startRun`, `recordOutcome`)

**Interfaces:**
- Consumes: `store.ProjectAccount`, `store.Account.Env`, `store.SetAccountCheck`, `store.SetProjectAccount` (teste), `runner.IsAuthError`, `runner.Spec.Env`
- Produces: `func (t *Team) authFailed(ar activeRun, a store.Agent, msg string) error` (intern)

- [ ] **Step 1: Write the tests**

`internal/team/account_test.go`:

```go
package team

import (
	"slices"
	"strings"
	"testing"

	"foreman/internal/runner"
	"foreman/internal/store"
)

// useAccount moves the fixture's project to a new account.
func useAccount(t *testing.T, f *fixture) store.Account {
	t.Helper()
	a, err := f.st.AddAccount("Work", "sk-ant-oat01-work-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetProjectAccount(f.p.ID, &a.ID, "switched"); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRunUsesProjectAccount(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if env := f.fs.last(t, f.rook).Env; env != nil {
		t.Fatalf("Default: Env = %v", env)
	}

	g := setup(t)
	useAccount(t, g)
	g.task(t, "A", g.rook, store.StatusQueued)
	mustReconcile(t, g)
	env := g.fs.last(t, g.rook).Env
	if !slices.Equal(env, []string{"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-work-1234"}) {
		t.Fatalf("cu cont: Env = %v", env)
	}
	if strings.Contains(strings.Join(g.fs.last(t, g.rook).Args, " "), "sk-ant") {
		t.Fatal("token-ul a ajuns in linia de comanda")
	}
}

func TestAuthErrorPausesProject(t *testing.T) {
	f := setup(t)
	acct := useAccount(t, f)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	msg := `API Error: 401 {"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired."}}`
	f.fs.finish(spec.ID, runner.Outcome{Status: store.RunFailed, Error: msg})

	if p, _ := f.st.GetProject(f.p.ID); !p.Paused {
		t.Fatal("proiectul trebuia pus pe pauza")
	}
	if got, _ := f.st.Account(acct.ID); !strings.Contains(got.LastError, "OAuth token has expired") {
		t.Fatalf("LastError = %q", got.LastError)
	}
	f.wantStatus(t, 1, store.StatusQueued) // not Review with "run failed": the work is not the agent's fault
	if !f.hasMessage(f.rook.ID, "Claude account Work failed to sign in") {
		t.Fatal("lipseste nota din thread")
	}
	before := f.fs.count()
	mustReconcile(t, f) // on pause: it is not retried in a loop
	if f.fs.count() != before {
		t.Fatal("un proiect pe pauza a pornit run-uri")
	}
}

func TestAuthErrorOnDefaultPauses(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	f.fs.finish(f.fs.last(t, f.rook).ID, runner.Outcome{Status: store.RunFailed, Error: "Not logged in · Please run /login"})
	if p, _ := f.st.GetProject(f.p.ID); !p.Paused {
		t.Fatal("proiectul trebuia pus pe pauza")
	}
	f.wantStatus(t, 1, store.StatusQueued)
	if !f.hasMessage(f.rook.ID, "The logged-in Claude CLI failed to sign in") {
		t.Fatal("lipseste nota din thread")
	}
}
```

- [ ] **Step 2: Run the tests, they must fail**

Run: `go test ./internal/team/ -run 'Account|AuthError' -count=1`
Expected: FAIL (`Env` nil on the project with an account; the project is not paused).

- [ ] **Step 3: `activeRun.accountID` in `internal/team/team.go`**

In `type activeRun struct`, after `token string`:

```go
	accountID int64          // the run's Claude account; 0 = Default
```

- [ ] **Step 4: `startRun` in `internal/team/run.go`**

After the folder check (`if info, err := os.Stat(home.Path)...`), add:

```go
	// the project's Claude account; fail closed: a project with an account does not run on the default one
	acct, err := t.st.ProjectAccount(p.ID)
	if err != nil {
		return fmt.Errorf("Claude account: %w", err)
	}
	var env []string
	var accountID int64
	if acct != nil {
		env, accountID = acct.Env(), acct.ID
	}
```

Note: further down in the function there is `linkedProjects, err := ...` (with `:=`) — with `err` already declared there it still works,
because `linkedProjects` is new. Do not change other declarations.

Set `accountID` on the active run (the line with `t.active[a.ID] = activeRun{...}`):

```go
	t.active[a.ID] = activeRun{runID: runID, projectID: p.ID, taskID: taskID, token: token, accountID: accountID}
```

and `Env` in the spec:

```go
	spec := runner.Spec{
		ID:     runID,
		Key:    fmt.Sprintf("agent-%d", a.ID),
		Dir:    home.Path,
		Args:   append(t.args(p, a, system, turn, mcpCfg, resume, libBuild, cmdDeny), extraArgs...),
		Prompt: turn,
		Env:    env,
	}
```

- [ ] **Step 5: `recordOutcome` in `internal/team/run.go`**

After `t.recordLibraryUses(ar, a, o)` and before `if o.Status == store.RunFailed {`:

```go
	if o.Status == store.RunFailed && runner.IsAuthError(o.Error) {
		return t.authFailed(ar, a, o.Error)
	}
```

- [ ] **Step 6: `internal/team/account.go`**

```go
package team

import (
	"fmt"

	"foreman/internal/store"
)

// authFailed: the run failed on authentication (expired or revoked token, logged-out CLI).
// Fail closed: the project goes on pause (anti-loop, as with startFailed), the error stays on the
// account (the card in "Needs you"), and the task goes back to the queue: it is not the agent's fault.
// The user restarts it (Start team), after fixing the account in Settings.
func (t *Team) authFailed(ar activeRun, a store.Agent, msg string) error {
	label := "The logged-in Claude CLI"
	if ar.accountID != 0 {
		if err := t.st.SetAccountCheck(ar.accountID, msg); err != nil {
			return err
		}
		if acct, err := t.st.Account(ar.accountID); err == nil {
			label = "Claude account " + acct.Name
		}
	}
	if err := t.st.SetPaused(ar.projectID, true); err != nil {
		return err
	}
	if ar.taskID != 0 {
		task, err := t.st.GetTask(ar.taskID)
		if err != nil {
			return err
		}
		if task.Status == store.StatusInProgress && task.AssigneeID == a.ID {
			task.Status = store.StatusQueued
			if err := t.st.SaveTask(&task); err != nil {
				return err
			}
		}
	}
	t.emit(ar.projectID, "project", map[string]int64{"id": ar.projectID})
	return t.note(ar.projectID, a.ID, fmt.Sprintf("%s failed to sign in: %s. The project is paused; fix the account in Settings, then Start team.",
		label, clip(msg)), true)
}
```

`clip` (from `team.go`) cuts the text to `noteMax` characters.

- [ ] **Step 7: Run the team tests**

Run: `go test ./internal/team/ -count=1 -race`
Expected: PASS (including `TestFailedWorkerRunGoesToReview`: its error is not an authentication one).

- [ ] **Step 8: Commit**

```bash
git add internal/team/account.go internal/team/account_test.go internal/team/team.go internal/team/run.go
git commit -m "team: runs on the project's account; auth error = pause + task back in the queue"
```

---

### Task 4: accounts API + the account on the project

**Files:**
- Create: `internal/web/api_accounts.go`
- Create: `internal/web/accounts_test.go`
- Create: `internal/web/accounts_check_test.go` (`//go:build !windows`)
- Modify: `internal/web/server.go` (routes; `fail` for `ErrAccountInUse`)
- Modify: `internal/web/api_projects.go` (`projectInput.AccountID`, `createProject`, `updateProject`, `projectCard`, `card`)

**Interfaces:**
- Consumes: Task 1 (store), Task 2 (`runs.Check`, `runs.AuthStatus`)
- Produces:
  - `GET /api/accounts` → `[]store.Account`; `GET /api/accounts/default` → `runner.AuthStatus`
  - `POST /api/accounts` `{name, token}` → 201 Account (verificat); `PUT /api/accounts/{id}` `{name?, token?}` → 200 Account
  - `DELETE /api/accounts/{id}` → 204 / 409; `POST /api/accounts/{id}/check` → 200 Account
  - project: `accountId` in POST/PUT (absent on PUT = unchanged; 0 = Default); `accountName`, `accountError` on the card and the detail
  - `func (s *Server) accountRef(id int64) (*int64, error)` and `func (s *Server) projectEnv(projectID int64) ([]string, error)` (used in Task 5)

- [ ] **Step 1: Write the tests**

`internal/web/accounts_test.go`:

```go
package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func (e *env) addAccount(t *testing.T, name, token string) int64 {
	t.Helper()
	code, raw := e.do(t, "POST", "/api/accounts", map[string]any{"name": name, "token": token})
	if code != http.StatusCreated {
		t.Fatalf("POST /api/accounts: %d %s", code, raw)
	}
	var a struct{ ID int64 }
	json.Unmarshal(raw, &a)
	return a.ID
}

func TestAccountsAPIHidesToken(t *testing.T) {
	e := setup(t) // runner with a nonexistent binary: the check fails, the account is saved anyway
	const token = "sk-ant-oat01-SECRETPART-ABCD"
	code, raw := e.do(t, "POST", "/api/accounts", map[string]any{"name": "Work", "token": token})
	if code != http.StatusCreated || strings.Contains(string(raw), "SECRETPART") {
		t.Fatalf("POST: %d %s", code, raw)
	}
	var a struct {
		ID        int64
		TokenHint string
		LastError string
	}
	json.Unmarshal(raw, &a)
	if a.TokenHint != "ABCD" || a.LastError == "" {
		t.Fatalf("cont: %+v", a)
	}
	for _, path := range []string{"/api/accounts", "/api/accounts/" + itoa(a.ID) + "/check"} {
		method := "GET"
		if strings.HasSuffix(path, "/check") {
			method = "POST"
		}
		if code, raw := e.do(t, method, path, nil); code != 200 || strings.Contains(string(raw), "SECRETPART") {
			t.Fatalf("%s %s: %d %s", method, path, code, raw)
		}
	}
	if code, raw := e.do(t, "PUT", "/api/accounts/"+itoa(a.ID), map[string]any{"name": "Acme"}); code != 200 || !strings.Contains(string(raw), `"Acme"`) {
		t.Fatalf("PUT nume: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/accounts", map[string]any{"name": "acme", "token": token}); code != http.StatusConflict {
		t.Fatalf("nume dublat: %d", code)
	}
	for _, bad := range []map[string]any{
		{"name": "", "token": token},
		{"name": "X", "token": "short"},
		{"name": "X", "token": "sk-ant oat01 with spaces"},
		{"name": strings.Repeat("n", 41), "token": token},
	} {
		if code, _ := e.do(t, "POST", "/api/accounts", bad); code != http.StatusBadRequest {
			t.Fatalf("%v: %d", bad, code)
		}
	}
	if code, _ := e.do(t, "PUT", "/api/accounts/999", map[string]any{"name": "Y"}); code != http.StatusNotFound {
		t.Fatalf("PUT inexistent: %d", code)
	}
}

func TestProjectAccountAPI(t *testing.T) {
	e := setup(t)
	acct := e.addAccount(t, "Work", "sk-ant-oat01-token-1234")
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Acme", "workdir": t.TempDir(), "accountId": acct})
	var p struct {
		ID        int64
		AccountID *int64
	}
	json.Unmarshal(raw, &p)
	if code != http.StatusCreated || p.AccountID == nil || *p.AccountID != acct {
		t.Fatalf("POST proiect: %d %s", code, raw)
	}
	var card struct{ AccountName, AccountError string }
	_, raw = e.do(t, "GET", "/api/projects/"+itoa(p.ID), nil)
	json.Unmarshal(raw, &card)
	if card.AccountName != "Work" || card.AccountError == "" { // the check failed (nonexistent binary)
		t.Fatalf("detaliu: %+v", card)
	}
	if code, _ := e.do(t, "DELETE", "/api/accounts/"+itoa(acct), nil); code != http.StatusConflict {
		t.Fatalf("stergere cont folosit: %d", code)
	}

	// changing the account deletes the agents' sessions
	lead := e.root(t, p.ID)
	e.st.SetSession(lead.ID, "sess-old", "h")
	if code, raw := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "accountId": 0}); code != 200 {
		t.Fatalf("PUT Default: %d %s", code, raw)
	}
	if got, _ := e.st.GetAgent(lead.ID); got.SessionID != "" {
		t.Fatal("sesiunea trebuia stearsa")
	}
	// without accountId in the body: the account stays
	e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "accountId": acct})
	e.st.SetSession(lead.ID, "sess-2", "h")
	if code, _ := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme 2"}); code != 200 {
		t.Fatal("PUT fara cont")
	}
	if got, _ := e.st.GetProject(p.ID); got.AccountID == nil || *got.AccountID != acct {
		t.Fatalf("PUT fara accountId a schimbat contul: %v", got.AccountID)
	}
	if got, _ := e.st.GetAgent(lead.ID); got.SessionID != "sess-2" {
		t.Fatal("PUT fara schimbare de cont a sters sesiunea")
	}
	if code, _ := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "accountId": 999}); code != http.StatusBadRequest {
		t.Fatalf("cont necunoscut: %d", code)
	}
}

func TestProjectAccountChange409WhenActive(t *testing.T) {
	e := setup(t)
	acct := e.addAccount(t, "Work", "sk-ant-oat01-token-1234")
	p := e.createProject(t, t.TempDir())
	lead := e.root(t, p.ID)
	e.tm.UserMessage(lead.ID, "porneste", nil)
	if err := e.tm.Reconcile(p.ID); err != nil {
		t.Fatal(err)
	}
	code, raw := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Renamed", "accountId": acct})
	if code != http.StatusConflict || !strings.Contains(string(raw), "Stop the team first") {
		t.Fatalf("schimbare cu echipa activa: %d %s", code, raw)
	}
	if got, _ := e.st.GetProject(p.ID); got.AccountID != nil || got.Name == "Renamed" {
		t.Fatalf("nu trebuia salvat nimic: %+v", got)
	}
}
```

`internal/web/accounts_check_test.go`:

```go
//go:build !windows

package web

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"foreman/internal/runner"
)

// withFakeClaude: the server's runner uses the fake claude from runner/testdata.
func withFakeClaude(t *testing.T, e *env) {
	t.Helper()
	bin, err := filepath.Abs("../runner/testdata/fakeclaude.sh")
	if err != nil {
		t.Fatal(err)
	}
	e.srv.runs = runner.NewManager(bin, t.TempDir())
}

func TestAccountCheckAndDefault(t *testing.T) {
	e := setup(t)
	withFakeClaude(t, e)
	t.Setenv("FAKE_MODE", "")
	id := e.addAccount(t, "Work", "sk-ant-oat01-token-1234")
	var a struct {
		LastError string
		CheckedAt *string
	}
	_, raw := e.do(t, "GET", "/api/accounts", nil)
	var list []json.RawMessage
	json.Unmarshal(raw, &list)
	json.Unmarshal(list[0], &a)
	if a.LastError != "" || a.CheckedAt == nil {
		t.Fatalf("verificare reusita: %s", list[0])
	}

	t.Setenv("FAKE_MODE", "notlogged")
	_, raw = e.do(t, "PUT", "/api/accounts/"+itoa(id), map[string]any{"token": "sk-ant-oat01-other-5678"})
	json.Unmarshal(raw, &a)
	if a.LastError != "Not logged in · Please run /login" {
		t.Fatalf("token nou respins: %s", raw)
	}

	_, raw = e.do(t, "GET", "/api/accounts/default", nil)
	var def runner.AuthStatus
	json.Unmarshal(raw, &def)
	if !def.LoggedIn || def.Email != "me@example.com" {
		t.Fatalf("default: %s", raw)
	}
}
```

- [ ] **Step 2: Run the tests, they must fail**

Run: `go test ./internal/web/ -run 'Account' -count=1`
Expected: FAIL (404 on `/api/accounts`, `accountId` ignored).

- [ ] **Step 3: `internal/web/api_accounts.go`**

```go
package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"foreman/internal/runner"
	"foreman/internal/store"
)

// checkTimeout: how long we wait for the answer when checking an account
const checkTimeout = 60 * time.Second

type accountInput struct {
	Name  *string `json:"name"`
	Token *string `json:"token"`
}

func validAccountName(name string) error {
	if name == "" {
		return badRequest("the account needs a name")
	}
	return maxLen("account name", name, 40)
}

// validToken: the token from `claude setup-token`, pasted whole (no spaces in it).
func validToken(token string) error {
	if len(token) < 20 || len(token) > 2000 || strings.ContainsAny(token, " \t\r\n") {
		return badRequest("paste the whole token printed by `claude setup-token`")
	}
	return nil
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.Accounts()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// defaultAccount: which account "Default" uses (the logged-in CLI), informational only.
func (s *Server) defaultAccount(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, err := s.runs.AuthStatus(ctx)
	if err != nil {
		log.Printf("claude auth status: %v", err)
		st = runner.AuthStatus{} // loggedIn false: the UI says we do not know
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var in accountInput
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	var name, token string
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	if in.Token != nil {
		token = strings.TrimSpace(*in.Token)
	}
	for _, err := range []error{validAccountName(name), validToken(token)} {
		if err != nil {
			fail(w, err)
			return
		}
	}
	a, err := s.st.AddAccount(name, token)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "an account named "+name+" already exists")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.checkAccount(a))
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in accountInput
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	var name, token string
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if err := validAccountName(name); err != nil {
			fail(w, err)
			return
		}
	}
	if in.Token != nil {
		token = strings.TrimSpace(*in.Token)
		if err := validToken(token); err != nil {
			fail(w, err)
			return
		}
	}
	err = s.st.UpdateAccount(id, name, token)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "an account named "+name+" already exists")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	a, err := s.st.Account(id)
	if err != nil {
		fail(w, err)
		return
	}
	if token != "" {
		a = s.checkAccount(a) // new token: we check it immediately
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.st.DeleteAccount(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) checkAccountRoute(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	a, err := s.st.Account(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.checkAccount(a))
}

// checkAccount checks the token with a short message and saves the result on the account. The account's
// projects receive an event: the card in "Needs you" appears or disappears. The context does not come
// from the request: a closed page must not leave a false error ("did not answer in time").
func (s *Server) checkAccount(a store.Account) store.Account {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	msg := ""
	if err := s.runs.Check(ctx, a.Env()); err != nil {
		msg = err.Error()
	}
	if err := s.st.SetAccountCheck(a.ID, msg); err != nil {
		log.Printf("account %d: saving the check: %v", a.ID, err)
	}
	if ids, err := s.st.AccountProjects(a.ID); err == nil {
		for _, pid := range ids {
			s.hub.Publish(pid, "project", map[string]int64{"id": pid})
		}
	}
	if fresh, err := s.st.Account(a.ID); err == nil {
		return fresh
	}
	return a
}

// accountRef: 0 = Default (nil); otherwise the account must exist.
func (s *Server) accountRef(id int64) (*int64, error) {
	if id == 0 {
		return nil, nil
	}
	if _, err := s.st.Account(id); errors.Is(err, store.ErrNotFound) {
		return nil, badRequest("unknown Claude account; reload the page")
	} else if err != nil {
		return nil, err
	}
	return &id, nil
}

// projectEnv: the environment of the runs started from web for a project (draft, wizard on a folder).
func (s *Server) projectEnv(projectID int64) ([]string, error) {
	a, err := s.st.ProjectAccount(projectID)
	if err != nil {
		return nil, fmt.Errorf("Claude account: %w", err)
	}
	if a == nil {
		return nil, nil
	}
	return a.Env(), nil
}
```

- [ ] **Step 4: Routes and `fail` in `internal/web/server.go`**

After the `/api/settings/commands...` routes:

```go
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("GET /api/accounts/default", s.defaultAccount)
	mux.HandleFunc("POST /api/accounts", s.createAccount)
	mux.HandleFunc("PUT /api/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", s.deleteAccount)
	mux.HandleFunc("POST /api/accounts/{id}/check", s.checkAccountRoute)
```

In `fail`, before `case errors.Is(err, store.ErrNotFound):`:

```go
	case errors.Is(err, store.ErrAccountInUse):
		writeErr(w, http.StatusConflict, err.Error())
```

- [ ] **Step 5: The project in `internal/web/api_projects.go`**

In `projectInput`, after `Autonomy`:

```go
	// AccountID: the Claude account; absent = unchanged (PUT) / Default (POST); 0 = Default
	AccountID *int64 `json:"accountId"`
```

In `createProject`, after `p, err := in.toProject(...)` + the error check:

```go
	if in.AccountID != nil {
		if p.AccountID, err = s.accountRef(*in.AccountID); err != nil {
			fail(w, err)
			return
		}
	}
```

In `updateProject`, after the block `if in.Autonomy == nil {...}` and **before** `s.st.UpdateProject(p)`:

```go
	// the account changes only with the team stopped: the active runs are on the old account
	changeAccount := false
	var account *int64
	if in.AccountID != nil {
		if account, err = s.accountRef(*in.AccountID); err != nil {
			fail(w, err)
			return
		}
		same := (account == nil && existing.AccountID == nil) ||
			(account != nil && existing.AccountID != nil && *account == *existing.AccountID)
		if !same {
			if s.team.ProjectActive(id) {
				writeErr(w, http.StatusConflict, "Stop the team first: agents are working on the current Claude account.")
				return
			}
			changeAccount = true
		}
	}
```

and after a successful `s.st.UpdateProject(p)`:

```go
	if changeAccount {
		name := "Default"
		if account != nil {
			if a, err := s.st.Account(*account); err == nil {
				name = a.Name
			}
		}
		if _, err := s.st.SetProjectAccount(id, account, "Claude account changed to "+name+"; starting a new session."); err != nil {
			fail(w, err)
			return
		}
	}
```

In `projectCard`, after `FillIns`:

```go
	// AccountName / AccountError: the project's Claude account (empty = Default) and its last error ("Needs you")
	AccountName  string `json:"accountName"`
	AccountError string `json:"accountError"`
```

In `card`, after `c.FillIns = len(fills)` / `c.fills = fills`:

```go
	if acct, err := s.st.ProjectAccount(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	} else if acct != nil {
		c.AccountName, c.AccountError = acct.Name, acct.LastError
	}
```

- [ ] **Step 6: Run the web tests**

Run: `go test ./internal/web/ -count=1 -race`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/web/api_accounts.go internal/web/accounts_test.go internal/web/accounts_check_test.go internal/web/server.go internal/web/api_projects.go
git commit -m "web: Claude accounts API (Check, default) and the account on the project"
```

---

### Task 5: wizard and draft on the chosen account

**Files:**
- Modify: `internal/setup/manager.go` (`Account`, `StartAs`, `Session.AccountID`, `env`, `FolderInput.Env`, three `runner.Spec`)
- Modify: `internal/setup/manager_test.go` (new test)
- Modify: `internal/draft/draft.go` (`Input.Env`)
- Modify: `internal/draft/draft_test.go` (new test)
- Modify: `internal/web/api_setup.go` (`startSetup`, `startFolderSetup`, `createProjectFromSetup`)
- Modify: `internal/web/api_draft.go` (`startDraft`)
- Modify: `internal/web/setup_test.go` (new test)

**Interfaces:**
- Consumes: `store.Account.Env`, `Server.accountRef`, `Server.projectEnv` (Task 4)
- Produces:
  - `type setup.Account struct { ID int64; Env []string }`
  - `func (m *setup.Manager) StartAs(acct Account, workdirs []string, description, model string) (Session, error)` (`Start` = `StartAs(Account{}, ...)`)
  - `setup.Session.AccountID int64` (json `accountId`); `setup.FolderInput.Env []string`; `draft.Input.Env []string`
  - `POST /api/setup` accepts `accountId`

- [ ] **Step 1: Write the tests**

In `internal/setup/manager_test.go`, at the end:

```go
func TestStartAsCarriesAccount(t *testing.T) {
	m, f := newTest(t)
	env := []string{"CLAUDE_CODE_OAUTH_TOKEN=work"}
	s, err := m.StartAs(Account{ID: 7, Env: env}, nil, "notes app", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if s.AccountID != 7 || len(f.specs) != 1 || len(f.specs[0].Env) != 1 || f.specs[0].Env[0] != env[0] {
		t.Fatalf("session=%+v env=%v", s, f.specs[0].Env)
	}
	if _, err := m.Start(nil, "notes", "sonnet"); err != nil {
		t.Fatal(err)
	}
	if f.specs[1].Env != nil {
		t.Fatalf("Start fara cont: Env = %v", f.specs[1].Env)
	}
	dir := t.TempDir()
	in := FolderInput{Project: store.Project{ID: 3, Name: "Acme", Folders: []store.Folder{{ID: 1, Name: "app", Path: dir}}},
		Folder: store.Folder{ID: 1, Name: "app", Path: dir}, Env: env}
	if _, err := m.StartFolder(in, "", "sonnet"); err != nil {
		t.Fatal(err)
	}
	if got := f.specs[2].Env; len(got) != 1 || got[0] != env[0] {
		t.Fatalf("StartFolder: Env = %v", got)
	}
}
```

The chat (`m.Chat`) uses the same `s.env`; in the test in `chat_test.go` that starts a chat after `Start`, add a
similar check only if that test already uses `StartAs`; otherwise it is covered by code (see Step 3, `Chat`).

In `internal/draft/draft_test.go`, at the end:

```go
func TestDraftCarriesEnv(t *testing.T) {
	m, f := newTest(t)
	env := []string{"CLAUDE_CODE_OAUTH_TOKEN=work"}
	if _, err := m.Start(Input{ProjectID: 1, Dir: t.TempDir(), Ask: "a QA agent", Model: "haiku", Env: env}); err != nil {
		t.Fatal(err)
	}
	if got := f.specs[0].Env; len(got) != 1 || got[0] != env[0] {
		t.Fatalf("Env = %v", got)
	}
}
```

In `internal/web/setup_test.go`, at the end:

```go
func TestSetupWithAccount(t *testing.T) {
	e := withSetup(t)
	acct := e.addAccount(t, "Work", "sk-ant-oat01-token-1234")
	code, raw := e.do(t, "POST", "/api/setup", map[string]any{"description": "notes app", "model": "sonnet", "accountId": acct})
	var sess struct {
		ID        string
		AccountID int64
	}
	json.Unmarshal(raw, &sess)
	if code != http.StatusCreated || sess.AccountID != acct {
		t.Fatalf("POST /api/setup: %d %s", code, raw)
	}
	if code, _ := e.do(t, "POST", "/api/setup", map[string]any{"description": "x", "model": "sonnet", "accountId": 999}); code != http.StatusBadRequest {
		t.Fatalf("cont necunoscut: %d", code)
	}
	proposal := map[string]any{"name": "Notes", "goal": "g", "context": "c",
		"agents": []map[string]any{{"name": "Ana", "role": "Lead", "model": "sonnet", "reportsTo": ""}}}
	code, raw = e.do(t, "POST", "/api/projects/setup", map[string]any{"setupId": sess.ID, "workdir": t.TempDir(), "proposal": proposal})
	var p struct {
		ID        int64
		AccountID *int64
	}
	json.Unmarshal(raw, &p)
	if code != http.StatusCreated || p.AccountID == nil || *p.AccountID != acct {
		t.Fatalf("proiect din wizard: %d %s", code, raw)
	}
}
```

If `setup_test.go` does not already import `net/http`, add it (or use `201` / `400` as the rest of the file).

- [ ] **Step 2: Run the tests, they must fail**

Run: `go test ./internal/setup/ ./internal/draft/ ./internal/web/ -run 'Account|Env' -count=1`
Expected: FAIL at compile time (`undefined: Account`, `unknown field Env`).

- [ ] **Step 3: `internal/setup/manager.go`**

After `type Starter interface {...}`:

```go
// Account: the Claude account the analyst runs on (ID 0 + Env nil = Default, the logged-in CLI).
type Account struct {
	ID  int64
	Env []string
}
```

In `Session`, after `FolderID`:

```go
	AccountID   int64     `json:"accountId"` // the account chosen at step 1 (0 = Default); becomes the created project's account
```

and in the private part, after `addDirs`:

```go
	env     []string // the runs' environment (the account's token); it does not go out in JSON
```

In `FolderInput`, after `Team`:

```go
	Env     []string // the project's account (Server.projectEnv)
```

`Start` becomes a wrapper; the old body moves into `StartAs`:

```go
// Start starts the analyst on the default account.
func (m *Manager) Start(workdirs []string, description, model string) (Session, error) {
	return m.StartAs(Account{}, workdirs, description, model)
}

// StartAs validates the request and starts the analyst on the given account.
func (m *Manager) StartAs(acct Account, workdirs []string, description, model string) (Session, error) {
	// ... the old body of Start, unchanged, with two changes:
}
```

Changes in the moved body:
1. when creating the session, `s := &Session{...}` gets `AccountID: acct.ID,`, and right after it: `s.env = acct.Env`;
2. `spec := runner.Spec{...}` gets `Env: s.env,`.

In `StartFolder`: when creating the session add `env: in.Env,` to the `&Session{...}` literal, and the spec becomes:

```go
	spec := runner.Spec{ID: s.RunID, Key: "setup-" + s.ID, Dir: s.cwd, Args: m.args(s, model, turnPrompt(s)), Prompt: turnPrompt(s), Env: s.env}
```

In `Chat`:

```go
	spec := runner.Spec{ID: s.ChatRunID, Key: "setup-" + s.ID, Dir: s.cwd, Args: args, Prompt: turn, Env: s.env}
```

Also look for other `runner.Spec{` in the package (`grep -n "runner.Spec{" internal/setup/*.go`): each gets `Env: s.env`.

- [ ] **Step 4: `internal/draft/draft.go`**

In `Input`, after `Ask, Model string`:

```go
	Env        []string // the project's Claude account (nil = Default)
```

In `Start`:

```go
	spec := runner.Spec{ID: d.runID, Key: "draft-" + d.ID, Dir: dir, Args: m.args(d, in.Model, turn), Prompt: turn, Env: in.Env}
```

- [ ] **Step 5: Web**

`internal/web/api_setup.go`, `startSetup`: the input struct gets

```go
		AccountID   int64    `json:"accountId"` // 0 = Default
```

and the call becomes:

```go
	var acct wizard.Account
	if in.AccountID != 0 {
		a, err := s.st.Account(in.AccountID)
		if errors.Is(err, store.ErrNotFound) {
			fail(w, badRequest("unknown Claude account; reload the page"))
			return
		} else if err != nil {
			fail(w, err)
			return
		}
		acct = wizard.Account{ID: a.ID, Env: a.Env()}
	}
	sess, err := s.wizard.StartAs(acct, in.Workdirs, in.Description, in.Model)
```

(add the imports `errors` and `foreman/internal/store` if they are missing).

`startFolderSetup`, before `s.wizard.StartFolder(...)`:

```go
	env, err := s.projectEnv(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	sess, err := s.wizard.StartFolder(wizard.FolderInput{Project: p, Folder: folder, Team: team, Env: env}, in.Description, in.Model)
```

`createProjectFromSetup`, before `s.st.CreateProjectWithTeam(&p, ...)`:

```go
	// the account chosen at step 1 stays on the session (even when the wizard's page was reopened)
	if s.wizard != nil && in.SetupID != "" {
		if sess, ok := s.wizard.Get(in.SetupID); ok && sess.AccountID != 0 {
			ref, err := s.accountRef(sess.AccountID)
			if err != nil {
				fail(w, err)
				return
			}
			p.AccountID = ref
		}
	}
```

`internal/web/api_draft.go`, `startDraft`, before `s.drafts.Start(...)`:

```go
	env, err := s.projectEnv(id)
	if err != nil {
		fail(w, err)
		return
	}
```

and `draft.Input{...}` gets `Env: env`.

- [ ] **Step 6: Run the tests**

Run: `go test ./internal/setup/ ./internal/draft/ ./internal/web/ -count=1 -race`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/setup/manager.go internal/setup/manager_test.go internal/draft/draft.go internal/draft/draft_test.go internal/web/api_setup.go internal/web/api_draft.go internal/web/setup_test.go
git commit -m "wizard and draft: run on the chosen / the project's Claude account"
```

---

### Task 6: UI (Settings, form, wizard, badge, Needs you)

**Files:**
- Create: `internal/web/static/js/accounts.js`
- Modify: `internal/web/static/js/settings.js`
- Modify: `internal/web/static/js/projects.js` (`projectFormView`, the table row)
- Modify: `internal/web/static/js/setup.js` (step 1)
- Modify: `internal/web/static/js/workspace.js` (`renderHeader`, `renderNeeds`)
- Modify: `internal/web/static/app.css`

**Interfaces:**
- Consumes: the routes from Tasks 4 and 5; the project's `accountId`, `accountName`, `accountError` fields.
- Produces: `export function accountsSettings()` (accounts.js)

- [ ] **Step 1: `internal/web/static/js/accounts.js`**

```js
import { api } from "./api.js";
import { el, toast } from "./ui.js";

// ago: "5 min ago" / "2h ago" / "3d ago", for the last check
function ago(iso) {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)}h ago`;
  return `${Math.round(s / 86400)}d ago`;
}

// accountsSettings: the Claude accounts in Settings. "Default" is the logged-in CLI (informational only);
// the others have a token from `claude setup-token` and are chosen per project.
export function accountsSettings() {
  const box = el("section", { class: "section accounts" });
  let list = [];
  let def = null;      // claude auth status; null = we do not know yet
  let busy = 0;        // the id of the account being checked/saved now (-1 = Add)
  let replacing = 0;   // the account with the "Replace token" form open
  let adding = false;

  async function load() {
    try { list = await api("/api/accounts"); } catch (err) { toast(err.message); }
    draw();
  }
  async function loadDefault() {
    try { def = await api("/api/accounts/default"); } catch { def = { loggedIn: false }; }
    draw();
  }
  // run: an action on an account; the buttons stay disabled until it finishes (Check can take a few seconds)
  async function run(id, fn) {
    busy = id; draw();
    try { await fn(); } catch (err) { toast(err.message); }
    busy = 0;
    await load();
  }

  function state(a) {
    if (busy === a.id) return el("span", { class: "acct-state" }, "Checking…");
    if (a.lastError) return el("span", { class: "acct-state bad", title: a.lastError }, a.lastError);
    if (a.checkedAt) return el("span", { class: "acct-state ok" }, `Works · checked ${ago(a.checkedAt)}`);
    return el("span", { class: "acct-state" }, "Not checked yet");
  }

  function tokenInput() {
    return el("input", { type: "password", autocomplete: "off", spellcheck: "false", placeholder: "sk-ant-oat01-…", "aria-label": "Token" });
  }

  function replaceForm(a) {
    const token = tokenInput();
    const save = () => run(a.id, async () => {
      await api(`/api/accounts/${a.id}`, { method: "PUT", body: { token: token.value.trim() } });
      replacing = 0;
    });
    token.addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); save(); } });
    queueMicrotask(() => token.focus());
    return el("div", { class: "acct-form" }, token,
      el("button", { type: "button", class: "btn small primary", disabled: !!busy, onclick: save }, "Save and check"),
      el("button", { type: "button", class: "btn small", onclick: () => { replacing = 0; draw(); } }, "Cancel"));
  }

  function row(a) {
    const used = a.projects ? `Used by ${a.projects} ${a.projects === 1 ? "project" : "projects"}` : "Not used";
    return el("div", { class: "acct-row" },
      el("div", { class: "acct-main" },
        el("strong", {}, a.name),
        el("code", { class: "acct-hint" }, a.tokenHint ? `••••${a.tokenHint}` : "••••"),
        state(a)),
      el("span", { class: "hint" }, used),
      el("span", { class: "grow" }),
      el("button", { type: "button", class: "btn small", disabled: !!busy,
        onclick: () => run(a.id, () => api(`/api/accounts/${a.id}/check`, { method: "POST" })) }, "Check"),
      el("button", { type: "button", class: "btn small", disabled: !!busy,
        onclick: () => { replacing = replacing === a.id ? 0 : a.id; draw(); } }, "Replace token"),
      el("button", { type: "button", class: "link-btn danger", disabled: !!busy || a.projects > 0,
        title: a.projects ? "Move its projects to another account first" : null,
        onclick: () => { if (confirm(`Delete the Claude account ${a.name}?`)) run(a.id, () => api(`/api/accounts/${a.id}`, { method: "DELETE" })); } }, "Delete"),
      replacing === a.id ? replaceForm(a) : null);
  }

  function defaultRow() {
    let text = "…";
    let cls = "acct-state";
    if (def && def.loggedIn) {
      text = [def.email || def.authMethod, def.subscriptionType].filter(Boolean).join(" · ");
      cls += " ok";
    } else if (def) {
      text = "Not logged in: run claude in a terminal and log in";
      cls += " bad";
    }
    return el("div", { class: "acct-row" },
      el("div", { class: "acct-main" }, el("strong", {}, "Default"), el("span", { class: "hint" }, "the logged-in Claude CLI"),
        el("span", { class: cls }, text)));
  }

  function addForm() {
    const name = el("input", { type: "text", maxlength: 40, placeholder: "e.g. Work", "aria-label": "Account name" });
    const token = tokenInput();
    const save = () => run(-1, async () => {
      await api("/api/accounts", { method: "POST", body: { name: name.value.trim(), token: token.value.trim() } });
      adding = false;
    });
    queueMicrotask(() => name.focus());
    return el("div", { class: "acct-add" },
      el("p", { class: "hint" }, "In a terminal, run ", el("code", {}, "claude setup-token"),
        " and sign in with the other account in the browser. Paste the token it prints. It is stored in Foreman's database on this machine and never shown again."),
      el("div", { class: "acct-form" }, name, token,
        el("button", { type: "button", class: "btn small primary", disabled: !!busy, onclick: save }, busy === -1 ? "Checking…" : "Add and check"),
        el("button", { type: "button", class: "btn small", onclick: () => { adding = false; draw(); } }, "Cancel")));
  }

  function draw() {
    box.replaceChildren(
      el("h2", {}, "Claude accounts"),
      el("p", { class: "hint" }, "Each project runs on Default or on one of these accounts (pick it in the project's Instructions). Use this to keep work projects on the company subscription."),
      el("div", { class: "acct-table" }, defaultRow(), list.map(row)),
      adding ? addForm() : el("div", { class: "cmd-add" },
        el("button", { type: "button", class: "btn small", disabled: !!busy, onclick: () => { adding = true; draw(); } }, "+ Add account")));
  }

  draw();
  load();
  loadDefault();
  return box;
}
```

- [ ] **Step 2: `settings.js`**

```js
import { el, topbar } from "./ui.js";
import { globalCommands } from "./commands.js";
import { accountsSettings } from "./accounts.js";

// settingsView: the app's settings: the Claude accounts and the command rules.
export function settingsView(root) {
  root.replaceChildren(
    topbar("settings"),
    el("main", { class: "settings-page" },
      el("h1", {}, "Settings"),
      accountsSettings(),
      globalCommands()));
}
```

- [ ] **Step 3: The project form (`projects.js`, `projectFormView`)**

After `const autonomy = ...`:

```js
  // the Claude account: Default (the logged-in CLI) or an account from Settings
  let accounts = [];
  try { accounts = await api("/api/accounts"); } catch { /* only Default */ }
  const currentAccount = String(p.accountId || 0);
  const account = el("select", { value: currentAccount },
    el("option", { value: "0" }, "Default · the logged-in CLI"),
    accounts.map((a) => el("option", { value: String(a.id) }, a.name)));
  const accountNote = el("p", { class: "hint warn", hidden: true },
    "Agents start new Claude sessions on the new account. Earlier messages stay saved. Stop the team first if it is working.");
  account.addEventListener("change", () => { accountNote.hidden = !id || account.value === currentAccount; });
```

In the "How the team works" section, after `el("p", { class: "hint" }, "Both are optional: ...")`:

```js
            field("Claude account", account, accounts.length ? "Which subscription the agents use." : "Add other accounts in Settings."),
            accountNote,
```

In `save`, in `body`, after `autonomy: autonomy.checked,`:

```js
      accountId: Number(account.value),
```

- [ ] **Step 4: Badge in the Projects table (`projects.js`)**

`asks` also gets the account's error:

```js
  const asks = (p.openQuestions || 0) + (p.stuckTasks || 0) + (p.accessRequests || 0) + (p.agentRequests || 0) + (p.workRequests || 0) + (p.fillIns || 0) + (p.libraryProposals || 0) + (p.accountError ? 1 : 0); // questions, stuck tasks, access requests, new-agent requests, work requests, the failed Claude account
```

After the `autonomous` badge:

```js
        p.accountName ? el("span", { class: "badge-account", title: "Claude account used by this project" }, p.accountName) : null),
```

(mind the closing parenthesis: the `autonomous` badge was the last child of `el("a", ...)`; move the `)` after the new badge).

- [ ] **Step 5: Header and "Needs you" (`workspace.js`)**

In `renderHeader`, after the `Autonomous` chip:

```js
        p.accountName ? el("span", { class: "status-chip account", title: "Claude account used by this project's agents" }, p.accountName) : null,
```

Next to the other lists in "Needs you" (after `const libraryList = ...`):

```js
  const accountList = el("div", { class: "needs-account" });
```

`needsBox` gets `accountList` first (an account error stops the whole project):

```js
  const needsBox = el("section", { class: "needs-you", "aria-live": "polite", hidden: true },
    needsTitle, accountList, questionsBox, fillList, stuckList, accessList, agentReqList, workReqList, libraryList);
```

Next to the other keys (`let accessKey = null;`):

```js
  let accountKey = null;   // the account error drawn last time
```

In `renderNeeds`, `total` gets `+ (state.project.accountError ? 1 : 0)`, and at the end:

```js
    const acKey = state.project.accountError ? `${state.project.accountName}:${state.project.accountError}` : "";
    if (acKey !== accountKey) {
      accountKey = acKey;
      accountList.replaceChildren(...(acKey ? [accountNode(state.project)] : []));
    }
```

Next to `accessNode`:

```js
  // accountNode: the project's Claude account failed on authentication; the project is paused
  function accountNode(p) {
    return el("div", { class: "question access" },
      el("div", { class: "question-head" },
        el("span", { class: "label" }, "CLAUDE ACCOUNT"),
        el("strong", {}, `Claude account ${p.accountName} failed`)),
      el("p", { class: "question-text" }, el("code", {}, p.accountError)),
      el("p", { class: "question-text hint" }, "The project is paused. Replace the token or check the account in Settings, then Start team."),
      el("div", { class: "actions" }, el("a", { class: "btn small primary", href: "#/settings" }, "Open Settings")));
  }
```

- [ ] **Step 6: Wizard (`setup.js`, step 1)**

After `const info = await api("/api/info");`:

```js
  let accounts = [];
  try { accounts = await api("/api/accounts"); } catch { /* only Default */ }
```

`form` gets `accountId: 0`:

```js
  const form = { workdirs: [""], description: "", model: "sonnet", accountId: 0 };
```

In `stepChoose`, after `const model = modelSelect();`:

```js
    // the account the analysis runs on; becomes the created project's account
    const account = accounts.length ? el("select", { value: String(form.accountId) },
      el("option", { value: "0" }, "Default · the logged-in CLI"),
      accounts.map((a) => el("option", { value: String(a.id) }, a.name))) : null;
```

after `field("Model for the analysis", ...)`:

```js
      account && field("Claude account", account, "The analysis and the new project's agents run on this account."),
```

and in `start`, `Object.assign(form, {...})` gets `accountId: Number(account?.value || 0),`.

The folder mode (`stepChooseFolder`) gets no select: it uses the project's account.

- [ ] **Step 7: CSS (`app.css`)**

After `.badge-auto`:

```css
.badge-account { font-size: 11px; font-weight: 600; color: var(--purple); background: rgba(199, 155, 242, .13); padding: 1px 8px; border-radius: 999px; margin-left: 6px; }
```

After `.status-chip.auto`:

```css
.status-chip.account { font-size: 12px; font-weight: 600; color: var(--purple); background: rgba(199, 155, 242, .13); padding: 2px 9px; border-radius: 999px; }
```

After `.cmd-row`:

```css
.acct-table { display: grid; gap: 6px; }
.acct-row { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding: 8px 0; border-bottom: 1px solid var(--line); }
.acct-main { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; min-width: 0; }
.acct-hint { color: var(--muted); font-size: 12px; }
.acct-state { font-size: 12px; color: var(--muted); }
.acct-state.ok { color: var(--teal); }
.acct-state.bad { color: var(--red); max-width: 48ch; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.acct-form { display: flex; gap: 8px; flex-wrap: wrap; width: 100%; }
.acct-form input { flex: 1 1 220px; min-width: 0; }
.acct-add { display: grid; gap: 8px; }
.hint.warn { color: var(--amber); }
```

Check first that `.hint.warn` does not already exist (`grep -n "hint.warn" internal/web/static/app.css`); if it does, do not duplicate it.

- [ ] **Step 8: Check the JS**

```bash
for f in accounts settings projects setup workspace; do cp internal/web/static/js/$f.js /tmp/check-$f.mjs && node --check /tmp/check-$f.mjs || echo "FAIL $f"; done
```

Expected: no `FAIL` line.

- [ ] **Step 9: Verification in the browser (headless Chrome, per the project's memory)**

Start the app with a temporary HOME (the data lives in `$HOME/.foreman`; it does not touch the real database):

```bash
go build -o /tmp/foreman-acct ./cmd/foreman && HOME=$(mktemp -d) /tmp/foreman-acct start --port 7788 --no-open &
```

Create a project and add an account with a fake token through the API:

```bash
curl -s -X POST localhost:7788/api/accounts -H 'Content-Type: application/json' -d '{"name":"Work","token":"sk-ant-oat01-fake-token-ABCD"}'
```

Take screenshots (headless Chrome through CDP) of: `#/settings` (Default + Work with the red error), a project's form
(`#/p/<id>/edit`, the "Claude account" select), the page of the project moved to Work (the chip in the header + the card "Claude account
Work failed" in Needs you), the Projects table (badge) and step 1 of the wizard. Check at 1280px and at 400px that the rows
break correctly and nothing goes off screen.

- [ ] **Step 10: Commit**

```bash
git add internal/web/static/js/accounts.js internal/web/static/js/settings.js internal/web/static/js/projects.js internal/web/static/js/setup.js internal/web/static/js/workspace.js internal/web/static/app.css
git commit -m "ui: Claude accounts in Settings, on the project, in the wizard and in Needs you"
```

---

### Task 7: Final verification and documentation

**Files:**
- Modify: `CLAUDE.md` (the "Status" section)
- Modify: `docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md` (Status)

- [ ] **Step 1: The checks from the conventions**

```bash
go vet ./... && go build -race ./... && go test ./... -count=1 && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/foreman && GOOS=windows go build -o /dev/null ./cmd/foreman
```

Expected: everything passes.

- [ ] **Step 2: Real test with a real token (manual, with the user)**

The user runs `claude setup-token` with the Team account, adds the account in Settings and presses Check ("Works"), moves a test
project onto it, sends a message to the root and confirms that the run works. Optionally: a wrong token → Check red.

- [ ] **Step 3: `CLAUDE.md`**

After the paragraph "Done (task files, ...)":

```
Done (Claude account per project, spec in docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md):
claude_accounts (migration 025; token from `claude setup-token`, does not leave the API) + projects.account_id (NULL = Default,
the logged-in CLI). runner.Spec.Env puts CLAUDE_CODE_OAUTH_TOKEN and removes the inherited account variables (only on projects
with an account); Check (a short message with haiku) and claude auth status in Settings > Claude accounts. Changing the account requires the team
stopped and resets the sessions (like New chat); an authentication error pauses the project, puts the task back in Queued and
the card "Claude account failed" in Needs you. The wizard chooses the account at step 1.
```

- [ ] **Step 4: Spec**

`Status: implementat (<data>).`

- [ ] **Step 5: Commit**

```bash
git add CLAUDE.md docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md
git commit -m "docs: cont Claude per proiect implementat"
```
