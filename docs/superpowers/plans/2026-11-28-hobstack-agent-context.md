# Contextul agentilor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Sesiune Claude per task (comutator pe proiect), contor de context, prag cu predare pe sesiunea agentului, lectii din feedback in memorie si memorie cu TTL, cu masurare pe Stats.

**Architecture:** Sesiunile de task stau in `task_sessions` (ca `brainstorm_sessions`), alese in `startRunOpts`. Runner-ul masoara contextul din usage-ul ultimului mesaj assistant; `recordOutcome` il salveaza pe run si pe agent si marcheaza `handover_due` peste prag; `Reconcile` porneste run-ul de predare inaintea muncii agentului. TTL-ul memoriei e doua coloane noi plus un filtru in toate citirile si o expirare pe ticker-ul de 1 minut.

**Tech Stack:** Go (stdlib, modernc.org/sqlite), JS vanilla in `internal/web/static/js`.

**Spec:** `docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md`

## Global Constraints

- O singura migrare noua: `internal/store/migrations/044_agent_context.sql`.
- `task_sessions` si `context_limit` oprite implicit (`DEFAULT 0`).
- Optiunile pragului in UI: Off / 100K / 200K / 300K / 500K.
- `expires_in_days`: 1-90; 0 = permanent. Intrarile blocate nu expira.
- Expirarea = forget cu autorul `HobStack` si motivul `expired`.
- Cheia lectiilor: `lessons.<agent>.` cu numele normalizat (store.NormalizeMemoryKey) si taiat la 20 de caractere.
- Blocul "Earlier work in this thread": max 3 task-uri, raport taiat la 1500 caractere, max 10 fisiere per task, blocul max 6000 caractere.
- Blocul "Parent task T-N" in NotifyTurn: max 3 parinti, descrierea max 1500 caractere.
- Tot ce vede utilizatorul si prompturile: engleza. Comentariile din cod: romana.
- `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack` trec; fiecare JS schimbat trece `node --check` copiat ca `.mjs`.

## Review Focus

1. Agent cu mesaj de chat nelivrat si coada plina de task-uri (task_sessions pornit): mesajul trebuie raspuns inainte de urmatorul task, nu dupa ce se goleste coada. Test in Task 5.
2. Run de predare oprit sau esuat: sesiunea se goleste totusi si handover_due nu ramane pus (altfel bucla de predari). Test in Task 7.
3. Intrare expirata intre doua ticker-e: nu apare in index / search chiar daca forget-ul inca n-a rulat. Test in Task 2.
4. Comutatorul oprit dupa ce a fost pornit: task-urile revin pe sesiunea agentului fara erori (randurile din task_sessions sunt ignorate). Test in Task 4.
5. Doua run-uri pe acelasi task de agenti diferiti (etape): al doilea nu reia sesiunea primului. Test in Task 4.

---

### Task 1: Migrarea 044 si store-ul pentru sesiuni si context

**Files:**
- Create: `internal/store/migrations/044_agent_context.sql`
- Create: `internal/store/task_sessions.go`, `internal/store/task_sessions_test.go`
- Modify: `internal/store/projects.go` (Project, projectCols, scanProject, UpdateProject), `internal/store/agents.go` (Agent, agentCols, scanAgent), `internal/store/runs.go`, `internal/store/accounts.go:177` (SetProjectAccount), `internal/store/chat.go:11` (StartNewChat)

**Interfaces:**
- Produces:
  - `Project.TaskSessions bool` (json `taskSessions`), `Project.ContextLimit int64` (json `contextLimit`), salvate de `UpdateProject`.
  - `Agent.ContextTokens, Agent.ContextWindow int64` (json `contextTokens`, `contextWindow`), `Agent.HandoverDue bool` (json `-`).
  - `func (s *Store) TaskSession(taskID, agentID int64) (sessionID, hash string, err error)` (gol fara rand, fara eroare)
  - `func (s *Store) SetTaskSession(taskID, agentID int64, sessionID, hash string) error` (upsert)
  - `func (s *Store) SetRunContext(runID string, tokens, window int64) error`
  - `func (s *Store) SetAgentContext(agentID, tokens, window int64) error`
  - `func (s *Store) SetHandoverDue(agentID int64, due bool) error`
  - `func (s *Store) ClearAgentSession(agentID int64) error`: session_id = '', prompt_hash = '', context 0, handover_due 0; NU schimba chat_from.
  - `func (s *Store) LastTaskRunContext(taskID int64) (tokens, window int64, err error)`: ultimul run terminat pe task cu context_tokens > 0.

- [ ] **Step 1: Scrie migrarea**

```sql
ALTER TABLE projects ADD COLUMN task_sessions INTEGER NOT NULL DEFAULT 0;
ALTER TABLE projects ADD COLUMN context_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN handover_due INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE runs ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0;
CREATE TABLE task_sessions (
  task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  agent_id    INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  session_id  TEXT NOT NULL,
  prompt_hash TEXT NOT NULL,
  PRIMARY KEY (task_id, agent_id)
);
ALTER TABLE project_memory ADD COLUMN ttl_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE project_memory ADD COLUMN expires_at TEXT;
```

(Coloanele de memorie sunt folosite in Task 2; o singura migrare.)

- [ ] **Step 2: Scrie testele care pica** in `task_sessions_test.go`:
  - `TestTaskSessionRoundTrip`: fara rand -> `"", "", nil`; dupa `SetTaskSession(t, a, "s1", "h1")` -> `"s1","h1"`; al doilea Set suprascrie; alt agent pe acelasi task -> gol.
  - `TestTaskSessionsGoneWithAccountChange`: dupa `SetProjectAccount` cu alt cont, `TaskSession` -> gol.
  - `TestClearAgentSessionKeepsChat`: agent cu session, context 182000/1000000, handover_due; `ClearAgentSession` -> session gol, context 0, HandoverDue false, iar `ListChat` arata aceleasi mesaje (chat_from neschimbat).
  - `TestStartNewChatResetsContext`: `StartNewChat` pune ContextTokens 0.
  - `TestProjectSessionSettingsSaved`: UpdateProject cu TaskSessions true, ContextLimit 200000 -> GetProject le intoarce.
  - `TestLastTaskRunContext`: doua run-uri pe task (64000, apoi 0) -> 64000.

- [ ] **Step 3: Ruleaza** `go test ./internal/store -run 'TaskSession|ClearAgentSession|StartNewChatResetsContext|ProjectSessionSettings|LastTaskRunContext'` — Expected: FAIL (functii nedefinite).

- [ ] **Step 4: Implementeaza** functiile din Interfaces; `SetProjectAccount` sterge si `task_sessions` ale task-urilor proiectului si pune context 0 pe agenti (langa stergerea brainstorm_sessions); `StartNewChat` pune context_tokens/window 0 si handover_due 0.

- [ ] **Step 5: Ruleaza** `go test ./internal/store` — Expected: PASS (si testele vechi).

- [ ] **Step 6: Commit** `git commit -m "store: task sessions, agent context and session settings (migration 044)"`

---

### Task 2: Memoria cu TTL in store

**Files:**
- Modify: `internal/store/memory.go`, `internal/store/memory_test.go`

**Interfaces:**
- Consumes: coloanele `ttl_days`, `expires_at` din Task 1.
- Produces:
  - `Memory.TTLDays int` (json `ttlDays`), `Memory.ExpiresAt *time.Time` (json `expiresAt`).
  - `MemoryWrite.TTLDays *int`: nil = pastreaza ttl-ul existent (0 la intrare noua); valoare = seteaza (0 = permanent).
  - `func (s *Store) TouchMemory(id int64, now time.Time) error`: expires_at = now + ttl_days (no-op la ttl 0).
  - `func (s *Store) ExpireMemory(projectID int64, now time.Time) ([]Memory, error)`: forget pe intrarile active, neblocate, cu expires_at <= now; intoarce ce a expirat. `projectID 0` = toate proiectele.
  - `const MemoryExpiredBy = "HobStack"`, `const MemoryExpiredReason = "expired"`.
  - `const MaxMemoryTTLDays = 90`.

- [ ] **Step 1: Teste care pica** in `memory_test.go`:
  - `TestMemoryTTLSetAndKept`: SetMemory cu TTLDays 7 -> ExpiresAt ~ now+7d; un SetMemory pe aceeasi cheie cu TTLDays nil -> ttl 7 pastrat, ExpiresAt reinnoit; cu TTLDays &0 -> ExpiresAt nil.
  - `TestMemoryTTLRange`: TTLDays 91 -> MemoryInputError.
  - `TestExpiredHiddenBeforeSweep` (Review Focus 3): intrare cu expires_at in trecut, fara ExpireMemory -> lipseste din `ListMemory(pid,false)` si din `SearchMemory`.
  - `TestExpireMemory`: o intrare expirata, una blocata expirata, una permanenta -> ExpireMemory intoarce doar prima; ea apare in ListMemory(pid,true) iar ultima versiune are Action "forget", AuthorName "HobStack", Reason "expired"; cea blocata ramane activa.
  - `TestRestoreRenewsTTL`: RestoreMemory pe o intrare expirata cu ttl 7 -> ExpiresAt ~ now+7d.
  - `TestWriteRevivesExpired`: SetMemory pe cheia expirata fara TTLDays -> activa, permanenta.

- [ ] **Step 2: Ruleaza** `go test ./internal/store -run 'Memory|Expire|Revives'` — Expected: FAIL.

- [ ] **Step 3: Implementeaza.** Filtrul activ devine `m.deleted_at IS NULL AND (m.expires_at IS NULL OR m.locked = 1 OR m.expires_at > ?)` (now ca text RFC3339Nano, ca restul coloanelor) in ListMemory, SearchMemory si GetMemoryByKey (o intrare expirata se citeste ca stearsa). setMemory: o scriere pe o cheie stearsa SAU expirata o reinvie; fara TTLDays la reinviere = permanenta.

- [ ] **Step 4: Ruleaza** `go test ./internal/store` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "store: memory TTL (expires_at, renew, expire)"`

---

### Task 3: Contextul din stream-json

**Files:**
- Modify: `internal/runner/tracker.go`, `internal/runner/runner.go:45` (Outcome), `internal/runner/tracker_test.go`

**Interfaces:**
- Produces: `Outcome.ContextTokens int64`, `Outcome.ContextWindow int64`.

- [ ] **Step 1: Teste care pica** in `tracker_test.go`:
  - `TestTrackerContextFromLastAssistant`: doua linii assistant cu usage (input 2, cache_creation 2468, cache_read 683630) apoi (input 5, cache_creation 100, cache_read 700000) -> ContextTokens 700105.
  - `TestTrackerContextWindow`: result cu `modelUsage` avand doua modele (`claude-haiku-5-5` outputTokens 10, contextWindow 200000; `claude-opus-5-5` outputTokens 5000, contextWindow 1000000) -> ContextWindow 1000000.
  - `TestTrackerNoContext`: fara assistant -> 0, 0.

- [ ] **Step 2: Ruleaza** `go test ./internal/runner -run TrackerContext` — Expected: FAIL.

- [ ] **Step 3: Implementeaza.** In `observeAssistant` (sau `observe` pe tipul assistant) citeste `message.usage` si pastreaza ultima suma input + cache_creation + cache_read. In ramura result citeste `modelUsage` ca `map[string]struct{OutputTokens int64 "json:\"outputTokens\""; ContextWindow int64 "json:\"contextWindow\""}` si alege modelul cu cele mai multe outputTokens. Copiaza in Outcome unde se copiaza `tokens`.

- [ ] **Step 4: Ruleaza** `go test ./internal/runner` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "runner: context size and window per run"`

---

### Task 4: Sesiunea pe task si inregistrarea contextului

**Files:**
- Create: `internal/team/sessions.go`, `internal/team/sessions_test.go`
- Modify: `internal/team/run.go:150-170` (alegerea sesiunii), `internal/team/run.go:288-310` (args: `--resume` cu sesiunea aleasa), `internal/team/run.go:404-425` (recordOutcome), `activeRun` (campul nou)

**Interfaces:**
- Consumes: Task 1 (TaskSession, SetTaskSession, SetRunContext, SetAgentContext), Task 3 (Outcome.Context*).
- Produces:
  - `func (t *Team) sessionFor(p store.Project, a store.Agent, taskID int64, hash string) (sessionID, sessionHash string, onTask bool, err error)` in sessions.go. `onTask` = sesiunea apartine task-ului (se salveaza in task_sessions).
  - `activeRun.taskSession bool`: setat la pornire din `onTask`; recordOutcome il foloseste.
  - `func (t *Team) taskStarted(taskID int64) (bool, error)`: task-ul are deja run-uri terminate (folosit si in Task 6).

Reguli `sessionFor`:
1. `taskID == 0` sau `!p.TaskSessions` -> sesiunea agentului, `onTask=false`.
2. rand in task_sessions -> el, `onTask=true`.
3. fara rand, task-ul are run-uri anterioare (`taskStarted`) si NU exista niciun rand pentru acest task (alt agent) -> sesiunea agentului o data (task inceput inainte de setare), `onTask=true` (rezultatul se salveaza pe task).
4. altfel -> sesiune goala, `onTask=true`.

- [ ] **Step 1: Teste care pica** in `sessions_test.go` (fixture `setup`, `f.fs.last`, `f.fs.finish`, `hasFlag`, `argAfter`):
  - `TestTaskSessionsOffResumesAgentSession`: proiect fara setare, worker cu session "s-agent" -> run pe task cu `--resume s-agent`; finish cu SessionID "s2" -> agentul are "s2".
  - `TestFreshSessionPerTask`: setare pornita, worker cu session "s-agent", task nou -> fara `--resume`; finish SessionID "s-t1" -> TaskSession(t1, worker) == "s-t1", agentul ramane pe "s-agent"; Send back pe task -> urmatorul run are `--resume s-t1`.
  - `TestTaskStartedBeforeSettingResumesAgentOnce`: task cu un run terminat fara setare; pornesti setarea; urmatorul run pe task -> `--resume s-agent`; finish "s-x" -> salvat pe task, agentul neschimbat.
  - `TestStageHandoffNoForeignSession` (Review Focus 5): task_sessions(task, A) = "s-a"; agentul B ia task-ul -> fara `--resume`.
  - `TestSettingOffIgnoresTaskSessions` (Review Focus 4): rand in task_sessions, setarea oprita -> run cu sesiunea agentului.
  - `TestContextRecorded`: finish cu ContextTokens 182000, ContextWindow 1000000 pe un run fara task -> runs.context_tokens 182000 si Agent.ContextTokens 182000; pe un run pe task cu setarea pornita -> doar pe run; cu setarea oprita -> si pe agent.

- [ ] **Step 2: Ruleaza** `go test ./internal/team -run 'TaskSession|FreshSession|TaskStartedBefore|StageHandoff|SettingOff|ContextRecorded'` — Expected: FAIL.

- [ ] **Step 3: Implementeaza.** In startRunOpts inlocuieste `sessionID, sessionHash := a.SessionID, a.PromptHash` (pentru card == nil) cu `sessionFor`; nota "The instructions or the working folder changed..." ramane doar pentru sesiunea agentului (`!onTask`). In recordOutcome: `SetRunContext` mereu; daca `ar.taskSession` -> `SetTaskSession` in loc de `SetSession`; `SetAgentContext` doar cand run-ul e pe sesiunea agentului (`!ar.taskSession`, card == 0).

- [ ] **Step 4: Ruleaza** `go test ./internal/team` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "team: fresh Claude session per task (project setting)"`

---

### Task 5: Mesajele de chat nu intra in sesiunea task-ului

**Files:**
- Modify: `internal/team/reconcile.go` (pasul 1, ~270-335), `internal/team/sessions_test.go`

**Interfaces:**
- Consumes: Task 4.
- Produces: `func isChatNote(m store.Message) bool` (Author == store.AuthorUser && !m.Reply) in sessions.go.

Regula (doar cu `p.TaskSessions`): inainte sa porneasca un task pentru agentul `a`, daca `Undelivered(a.ID)` contine o nota de chat -> `notifyRun(a)` (livreaza toate notele pe sesiunea agentului) si task-ul asteapta urmatorul tur; altfel task-ul primeste notele ca azi (fara chat, deci toate). Fara setare, pasul 1 nu se schimba.

- [ ] **Step 1: Teste care pica:**
  - `TestChatNoteBeforeNextTask` (Review Focus 1): setare pornita, worker cu doua task-uri Queued si un mesaj al utilizatorului nelivrat -> primul run e fara task (sesiunea agentului, turn-ul contine mesajul); dupa finish, urmatorul run e pe task si turn-ul lui nu contine mesajul.
  - `TestAnswerGoesToTask`: o nota Reply (raspuns la ask_user) -> intra in run-ul pe task.
  - `TestChatNoteInTaskWhenOff`: setare oprita -> mesajul intra in turn-ul task-ului (ca azi).

- [ ] **Step 2: Ruleaza** `go test ./internal/team -run 'ChatNote|AnswerGoesToTask'` — Expected: FAIL.

- [ ] **Step 3: Implementeaza** in pasul 1 din Reconcile, dupa alegerea agentului si inainte de `task.Status = store.StatusInProgress`.

- [ ] **Step 4: Ruleaza** `go test ./internal/team` — Expected: PASS.

- [ ] **Step 5: Commit** `git commit -m "team: chat messages stay on the agent session with per-task sessions"`

---

### Task 6: Munca precedenta in tura si parintele in deciziile liderului

**Files:**
- Modify: `internal/prompt/prompt.go` (TaskTurn :348, NotifyTurn :383), `internal/prompt/prompt_test.go`
- Modify: `internal/team/reconcile.go` (construirea turei la pasul 1 si in notesRun), `internal/team/sessions.go`, `internal/team/sessions_test.go`

**Interfaces:**
- Produces:
  - `type PriorTask struct { Ref, Title, Description, Result string; Files []string; MoreFiles int }` in prompt.
  - `func PriorBlock(title string, items []PriorTask) string`: titlul, apoi pentru fiecare `Ref: Title`, raportul taiat la 1500 caractere + "...", fisierele (max 10, "- N more files"); tot blocul max 6000 caractere (taie ultimele task-uri). Gol fara items.
  - `TaskTurn` primeste un parametru nou la final `prior string` (bloc gata facut, pus dupa descrierea task-ului).
  - `NotifyTurn` primeste un parametru nou `parents string`, pus inaintea notificarilor.
  - `func (t *Team) priorWork(task store.Task, freshOnStarted bool) (string, error)` in sessions.go:
    - task-urile Done din `task.ThreadID` (fara task-ul curent), cele mai recente primele, apoi parintele (titlu + descriere, fara raport); max 3; titlul blocului `"Earlier work in this thread:"`.
    - daca task-ul a mai rulat (`taskStarted`) -> in loc de cele de mai sus, blocul `"Your earlier attempt on this task:"` cu propriul Result si Feedback.
  - `func (t *Team) parentBlocks(projectID, agentID int64, notes []store.Message) (string, error)`: refs `T-N` din textul notelor -> task-urile lor cu ParentTaskID -> parintii distincti creati de sau asignati agentului (max 3); pentru fiecare `"Parent task T-N: titlu"`, descrierea (1500) si `subtaskLines`.

Cand se folosesc (doar cu `p.TaskSessions`): `priorWork` doar cand run-ul porneste fara sesiune de reluat (sessionFor a intors sessionID gol); `parentBlocks` in notesRun pentru orice run fara task.

- [ ] **Step 1: Teste care pica**, prompt: `TestPriorBlockLimits` (raport 3000 caractere -> taiat la 1500 + "..."; 15 fisiere -> 10 + "5 more files"; 5 task-uri lungi -> blocul <= 6000); `TestTaskTurnWithPrior` (blocul apare dupa descriere); `TestNotifyTurnWithParents`.
- [ ] **Step 2: Teste care pica**, team: `TestFollowUpGetsThreadReports` (T-1 Done cu Result "added login", T-2 continues T-1 -> turn-ul T-2 contine "Earlier work in this thread" si "added login"); `TestResumedTaskNoPriorBlock` (al doilea run pe task cu sesiune -> fara bloc); `TestFreshSessionOnStartedTaskGetsOwnAttempt` (hash schimbat -> "Your earlier attempt on this task" cu Feedback); `TestLeadDecisionGetsParent` (setare pornita, worker raporteaza sub-task-ul lui T-10 -> turn-ul liderului contine "Parent task T-10").
- [ ] **Step 3: Ruleaza** `go test ./internal/prompt ./internal/team -run 'Prior|TaskTurnWithPrior|NotifyTurnWithParents|FollowUp|ResumedTask|OwnAttempt|LeadDecisionGetsParent'` — Expected: FAIL.
- [ ] **Step 4: Implementeaza**; apelurile existente ale TaskTurn / NotifyTurn primesc `""` cand setarea e oprita.
- [ ] **Step 5: Ruleaza** `go test ./internal/prompt ./internal/team` — Expected: PASS.
- [ ] **Step 6: Commit** `git commit -m "team: earlier work and parent task in turns with per-task sessions"`

---

### Task 7: Pragul si predarea

**Files:**
- Modify: `internal/prompt/prompt.go` (HandoverTurn), `internal/team/sessions.go`, `internal/team/run.go` (recordOutcome, activeRun), `internal/team/reconcile.go`, `internal/team/sessions_test.go`

**Interfaces:**
- Consumes: Task 1 (SetHandoverDue, ClearAgentSession), Task 4.
- Produces:
  - `func HandoverTurn(c TurnContext, memory string) string` cu textul exact:
    "Your session is being cleared to save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory: lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary. Do not start other work. Reply with one line when done."
  - `activeRun.handover bool`.
  - `func (t *Team) handoverRun(p store.Project, a store.Agent, agents []store.Agent) error`: run fara task pe sesiunea agentului, tura HandoverTurn, fara note livrate.
  - nota de chat (KindEvent), text exact: `fmt.Sprintf("Session cleared at %s tokens to save tokens; lessons saved to memory.", short(tokens))` cu `short(214000) == "214K"`, `short(1000000) == "1M"`.

Reguli:
- recordOutcome: run fara task (TaskID 0, card 0), care nu e predare, `p.ContextLimit > 0` si `o.ContextTokens >= p.ContextLimit` -> `SetHandoverDue(true)`. Run-urile pe task nu marcheaza niciodata (nici cu task_sessions oprit).
- recordOutcome pe un run de predare (orice Status: done / failed / stopped) -> `ClearAgentSession`, nota de chat, Kick.
- Reconcile: un agent liber cu HandoverDue porneste `handoverRun` inaintea pasilor 0 si 1 pentru el; pe pauza doar daca are o nota de chat nelivrata.

- [ ] **Step 1: Teste care pica:** `TestHandoverAfterLimit` (ContextLimit 200000, run de chat cu 214000 -> HandoverDue; urmatorul run e predarea, turn-ul contine "being cleared", `--resume` cu sesiunea veche, nota de chat nu e livrata in el; dupa finish sesiunea agentului e goala, mesajul "Session cleared at 214K tokens" exista, urmatorul run e fara `--resume` si primeste nota); `TestHandoverStoppedStillClears` (Review Focus 2: finish cu Status "stopped" -> sesiune goala, HandoverDue false); `TestHandoverDoesNotRetrigger` (run de predare cu 300000 -> nu pune din nou HandoverDue); `TestTaskRunNoHandover` (run pe task cu 300000 si setarea task_sessions oprita -> HandoverDue false); `TestNoLimitNoHandover` (ContextLimit 0).
- [ ] **Step 2: Ruleaza** `go test ./internal/team -run Handover` — Expected: FAIL.
- [ ] **Step 3: Implementeaza.**
- [ ] **Step 4: Ruleaza** `go test ./internal/team ./internal/prompt` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "team: hand over and clear the agent session past the project's context limit"`

---

### Task 8: Lectiile din feedback si TTL-ul in tool-urile de memorie

**Files:**
- Modify: `internal/prompt/prompt.go` (TaskTurn, regula howMemory), `internal/prompt/memory.go` (MemoryIndex), `internal/team/memory.go` (Remember, Recall, memoryTurn), `internal/team/reconcile.go` (Run: ExpireMemory pe tick), `internal/mcp/tools.go:274` (remember), `internal/mcp/server.go` (parametrul nou), testele din `internal/prompt/memory_test.go`, `internal/team/memory_test.go`

**Interfaces:**
- Consumes: Task 2.
- Produces:
  - `func LessonsPrefix(agentName string) string` in prompt: `"lessons." + normalizat(name)[:20] + "."` (taie si un "." / "-" final).
  - `MemoryIndex(entries []store.Memory, withTools bool, agentName string)`: ordinea blocate, apoi cheile cu LessonsPrefix(agentName), apoi restul in ordinea primita; `agentName ""` = ordinea de azi. `MemoryIndexShown` ramane pe ordinea generala.
  - `(*Team).Remember(c mcp.Caller, key, summary, text, task string, expiresInDays *int)`.
  - Linia din TaskTurn cand `t.Feedback != ""`, dupa blocul de feedback (cu prefixul calculat):
    `"When you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), save it with mcp__team__remember under " + LessonsPrefix(name) + "<topic>."`
  - Fraza noua in howMemory: `"Give temporary facts (the state of a branch, work in progress, a temporary workaround) expires_in_days; keep rules and decisions permanent."`
  - Parametrul remember: `"expires_in_days": integer, "Optional: days until this entry expires if nobody reads it (1-90); reading it with recall renews it. Leave empty for rules and decisions; 0 makes it permanent."`; descrierea remember mentioneaza `lessons.<your-name>.<topic>` pentru lectiile din feedback.
  - Recall pe o cheie expirata: `"<key> expired on <YYYY-MM-DD>."` (ultima versiune forget cu motivul "expired"); recall reusit cheama `TouchMemory`.

- [ ] **Step 1: Teste care pica:** prompt `TestLessonsPrefix` (`"Forge"` -> `"lessons.forge."`; nume de 40 caractere -> segment de 20); `TestMemoryIndexOwnLessonsFirst`; `TestTaskTurnLessonLine` (cu feedback -> linia cu prefixul agentului; fara feedback -> fara linie). team `TestRememberWithTTL` (expires_in_days 7 -> ExpiresAt), `TestRecallRenews`, `TestRecallExpired` (raspunsul "expired on"), `TestTickExpiresMemory` (apel direct la functia chemata de tick -> evenimentul SSE "memory" emis).
- [ ] **Step 2: Ruleaza** `go test ./internal/prompt ./internal/team ./internal/mcp -run 'Lesson|OwnLessons|TTL|Recall|Expire'` — Expected: FAIL.
- [ ] **Step 3: Implementeaza.** Pe tick: `t.expireMemory(now)` cheama `store.ExpireMemory(0, now)` si emite "memory" pe fiecare proiect atins. Schimbarea lui howMemory reseteaza o data sesiunile (acceptat in spec).
- [ ] **Step 4: Ruleaza** `go test ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "memory: lessons from feedback, per-agent order and TTL in the MCP tools"`

---

### Task 9: API si UI (setari, contor, TTL)

**Files:**
- Modify: `internal/web/api_projects.go` (taskSessions, contextLimit in body / view), `internal/web/api_memory.go` (ttlDays in POST si PUT), view-ul agentului (contextTokens, contextWindow) si al task-ului (`context` din LastTaskRunContext in GET /api/tasks/{id})
- Modify: `internal/web/static/js/projects.js` (~293, sectiunea "Agent sessions"), `internal/web/static/js/workspace.js` (~1693, contorul langa New chat), `internal/web/static/js/task-modal.js` (detalii: "Context 64K"), `internal/web/static/js/memory.js` (eticheta si campul TTL)
- Tests: `internal/web/*_test.go` existente pentru proiect / memorie (adauga cazurile)

**Interfaces:**
- Consumes: Task 1, 2, 4.
- Produces (texte exacte):
  - Instructions > General, sectiunea "Agent sessions":
    - checkbox "Fresh session per task", linia: "Each task starts its own Claude session instead of continuing the agent's chat. Cheaper; agents rely on the project memory for what they learned."
    - select "Clear an agent's session after": Off / 100K / 200K / 300K / 500K tokens, linia: "When an agent's chat session grows past this, it saves its lessons to memory and starts a new session."
  - Chat: `Context 182K / 1M`, tooltip "Tokens the agent's chat session carries into every turn."; clasa amber cand tokens >= 0.8 * (contextLimit || contextWindow); ascuns la 0.
  - Modala de task: `Context 64K`; ascuns la 0.
  - Memory: eticheta `expires in 5d` (`expires today` sub o zi); Edit, campul "Expires after": Never / 1 day / 7 days / 30 days / 90 days.
  - O functie comuna `fmtTokens(n)` in `ui.js` ("214K", "1M", "1.5M").

- [ ] **Step 1: Teste care pica** in web: PUT proiect cu `taskSessions: true, contextLimit: 200000` -> GET le intoarce; `contextLimit` in afara {0,100000,200000,300000,500000} -> 400; PUT /api/memory/{id} cu `ttlDays: 7` -> raspunsul are `expiresAt`; `ttlDays: 91` -> 400.
- [ ] **Step 2: Ruleaza** `go test ./internal/web` — Expected: FAIL.
- [ ] **Step 3: Implementeaza** API-ul, apoi UI-ul; evenimentul SSE "agent" sau reincarcarea existenta dupa run actualizeaza contorul (foloseste drumul existent prin care chat-ul primeste starea agentului).
- [ ] **Step 4: Ruleaza** `go test ./internal/web` si pentru fiecare JS schimbat `cp f.js /tmp/x.mjs && node --check /tmp/x.mjs` — Expected: PASS, fara erori.
- [ ] **Step 5: Verificare vizuala** (memoria utilizatorului: masoara si fa screenshot cu Chrome headless prin CDP): Instructions > General cu sectiunea noua, chat-ul cu contorul, modala cu "Context", Memory cu eticheta TTL. Pornirea serverului de test se face pe un port separat si un folder de date separat, nu peste instanta care ruleaza (nu reporni HobStack cu agenti activi).
- [ ] **Step 6: Commit** `git commit -m "ui: agent session settings, context counter and memory TTL"`

---

### Task 10: Stats si documentatia

**Files:**
- Modify: `internal/store/stats.go` (StatsTotals), `internal/store/stats_test.go`, `internal/web/static/js/stats.js`, `CLAUDE.md` (sectiunea Stare), `docs/ideas/2026-11-28-agent-context.md` (Stare: implementat, link la spec)

**Interfaces:**
- Produces: `StatsTotals.SentBackPct float64` (json `sentBackPct`: task-urile Done in perioada cu macar un eveniment `sent_back` sau `rejected`, procent 0-100), `StatsTotals.AvgContextTask int64`, `StatsTotals.AvgContextChat int64` (media runs.context_tokens > 0 pe run-urile pornite in perioada, cu / fara task).

- [ ] **Step 1: Test care pica** `TestStatsSentBackAndContext`: 4 task-uri Done in perioada, unul cu sent_back -> 25; run-uri pe task cu 100000 si 0 -> AvgContextTask 100000; run fara task cu 300000 -> AvgContextChat 300000.
- [ ] **Step 2: Ruleaza** `go test ./internal/store -run TestStatsSentBackAndContext` — Expected: FAIL.
- [ ] **Step 3: Implementeaza** in ProjectStatsTotals (deci si Prev are valorile); in stats.js doua carduri: "Sent back" (`25%`, comparatia cu Prev ca la celelalte) si "Avg context" (`64K on tasks · 182K in chat`).
- [ ] **Step 4: Ruleaza** `go test ./...`, `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`, `node --check` pe stats.js copiat — Expected: toate trec.
- [ ] **Step 5: Actualizeaza CLAUDE.md** cu un paragraf "Gata (contextul agentilor, spec in docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md): ..." in stilul celorlalte (tabele, functii, texte) si scoate ideea din "Idei salvate".
- [ ] **Step 6: Commit** `git commit -m "stats: sent-back rate and average context; docs"`
