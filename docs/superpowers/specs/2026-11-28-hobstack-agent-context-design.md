# Contextul agentilor (sesiune pe task, prag pe sesiunea agentului, memorie cu TTL)

Data: 2026-11-28. Stare: design, neaprobat. Ideea: docs/ideas/2026-11-28-agent-context.md.

## De ce

Un agent are o singura sesiune Claude (agents.session_id), reluata cu --resume de chat, de notificari si de TOATE
task-urile. Fiecare task se pune peste tot istoricul. Masurat pe 2338 de run-uri (14-28.11.2026, pret de lista):

- run-urile pe task: ~$43K, 82% din cost e contextul mostenit (median ~300K la pornire; o sesiune noua porneste de la ~36K);
- run-urile fara task (chat + notificari): ~$66K; Atlas (radacina) singur: 804 run-uri, $52K, pe sesiuni de sute de mii de tokeni;
- estimare: sesiune pe task + prag de 200K pe sesiunea agentului = ~69% mai putin (de ~3 ori).

Pe abonament nu sunt bani platiti direct, dar exact asta consuma limitele de 5 ore / saptamana.

Riscul, tot din date: task-urile pornite cu context sub 100K au fost trimise inapoi / respinse / esuate de 17% din cazuri,
cele peste 400K de 4,5% (si pe acelasi agent, si doar pe ultimele 14 zile). Sesiunea lunga tine lectii nescrise (ce vrea
reviewer-ul, conventii, preferinte). Cifra e probabil umflata (sesiunile mici vin dupa agent nou / proiect nou /
instructiuni schimbate / New chat), dar nu putem separa cauzele. Deci: lectiile trebuie scrise in memorie, iar
schimbarea porneste pe un proiect si se masoara.

## Scop

1. Sesiune noua pentru fiecare task: toate run-urile unui task (prima pornire, Send back, raspunsuri, Resume, deblocare)
   reiau sesiunea acelui task; run-urile fara task (chat, notificari) raman pe sesiunea agentului.
2. La un task care continua alta munca, tura primeste rapoartele task-urilor precedente din fir.
3. Contorul de context: cat din fereastra ocupa sesiunea (ex. "182K / 1M"), salvat pe run si afisat.
4. Prag pe sesiunea agentului: peste el, agentul isi scrie lectiile si planul in memorie (predare), apoi sesiunea
   se goleste.
5. Lectiile din feedback: dupa un Send back / o respingere, agentul e indemnat sa scrie regula in memorie.
6. Memorie cu TTL: o intrare poate expira; expirata dispare complet pentru agenti (index, recall, search).
7. Masurare: rata de trimiteri inapoi si contextul mediu pe Stats, ca sa comparam inainte / dupa.

## Non-goals / anti-goals

- Fara /compact: nu stim daca merge in `claude -p --resume`; poate veni separat.
- Fara --fork-session sau alte trucuri de sesiune.
- Brainstorming-ul ramane cum e (sesiuni per subiect, deja separate).
- Nu schimbam New chat (ramane manual, ascunde istoricul din chat).
- Anti-goal: agentii fac treaba mai prost. De aici comutatorul pe proiect (oprit implicit) si masurarea.
- Anti-goal: memoria se umple de zgomot. Lectiile sunt doar reguli care se aplica si altor task-uri, iar starea
  temporara primeste TTL.
- Anti-goal: un clear care taie un agent in mijlocul unei decizii. Predarea ruleaza intre run-uri, nu in timpul lor.

## Approaches

- **A. Sesiune pe task + prag pe sesiunea agentului + lectii in memorie** (ales): taie costul la cauza (task-urile nu
  mai mostenesc istoricul) si la notificarile liderilor (prag). Pierderea de lectii e acoperita de memorie.
- **B. O singura sesiune, doar prag de auto-clear**: mic, dar clear-ul poate cadea intre Send back si refacere, iar
  task-urile tot se aduna pana la prag. Respins.
- **C. Ca B, cu /compact in loc de clear**: pastreaza un rezumat, dar nu e verificat in -p, costa un run si sesiunea
  creste iar. Lasat pentru mai tarziu (ar putea inlocui predarea).

## Setari pe proiect (migrarea 044)

- `projects.task_sessions INTEGER NOT NULL DEFAULT 0`: "Fresh session per task". Oprit implicit.
- `projects.context_limit INTEGER NOT NULL DEFAULT 0`: pragul in tokeni pentru sesiunea agentului; 0 = fara prag.
  UI: optiuni Off / 100K / 200K / 300K / 500K (implicit Off).
- In Instructions > General, sectiunea "Agent sessions", cu o linie de explicatie fiecare. Schimbarea nu reseteaza
  nimic: se aplica de la urmatorul run.

## 1. Sesiune pe task

Tabel nou `task_sessions (task_id, agent_id, session_id, prompt_hash, PRIMARY KEY (task_id, agent_id))`, ca
brainstorm_sessions. In startRunOpts (internal/team/run.go):

- run pe task (TaskID != 0) si `p.TaskSessions`: sesiunea vine din task_sessions(task, agent); lipsa = sesiune noua.
  La final (recordOutcome) se salveaza acolo, nu pe agent.
- altfel: ca azi, agents.session_id.
- Hash-ul se calculeaza ca azi (folder + system prompt), deci instructiunile schimbate pornesc si sesiunea task-ului din nou.
- Agentul (agent_id) face parte din cheie: in etape alt agent poate lua task-ul dupa Send back si nu poate relua
  sesiunea altuia.
- Randurile se sterg cu task-ul (FK ON DELETE CASCADE) si la schimbarea contului proiectului (unde azi se reseteaza
  sesiunile agentilor; acolo se sterg si cele de brainstorming). New chat nu le atinge.
- Un run pe task NU actualizeaza agents.session_id, deci chat-ul nu vede ce s-a facut pe task. Notificarile care ajung
  in chat (KindEvent) raman, ca azi.
- Task deja inceput (are run-uri, dar nu are rand in task_sessions: setarea pornita in timpul lui): primul lui run reia
  o data sesiunea agentului, ca azi; sesiunea rezultata se salveaza in task_sessions, apoi task-ul o reia pe ea.
- Sesiune noua pe un task deja inceput (hash schimbat, cont schimbat): tura primeste raportul (tasks.result) si
  feedback-ul anterior al task-ului, taiate ca in blocul de mai jos ("Earlier attempt on this task").
- Notele nelivrate (decis cu utilizatorul): cu task_sessions pornit, un run pe task primeste doar notele legate de acel
  task (messages cu task-ul lui; vezi planul pentru cum se recunosc). Mesajele utilizatorului din chat si celelalte
  notificari raman nelivrate si pornesc un run pe sesiunea agentului imediat ce agentul e liber (notifyRun), ca azi.
  Fara setare, step 1 din Reconcile ramane neschimbat.
- Implementat (review final): coloana `messages.task_id` (migrarea 044) leaga nota de task (raspunsuri ask_user, aprobari /
  wakeAgent, Reopen fara etapa); NULL = chat. Notele fara task merg intai intr-un run de chat, pe pauza doar ele trezesc agentul.

### Deciziile liderului (decis cu utilizatorul)

Deciziile si rapoartele pe sub-task-uri (accept / send back, rapoarte intermediare, review, comentarii) raman run-uri
fara task, pe sesiunea agentului. Cu task_sessions pornit, tura lor (NotifyTurn) primeste pentru fiecare task-parinte
mentionat in note un bloc "Parent task T-N": titlul, descrierea (max 1500 caractere) si sub-task-urile lui cu starea
(ca subtaskLines). Max 3 parinti per tura. Fara mutarea deciziilor pe sesiunea task-ului (ar cere note grupate pe task
si mai multe sesiuni pe o trezire).

## 2. Munca precedenta in tura (doar cu task_sessions pornit)

Implementat (review final): un task pornit din chat (pasul "requested") primeste primul sectiunea "Requested in chat:" cu
mesajul utilizatorului (max 1500); "Earlier attempt on this task" (fara feedback, e deja in TaskTurn) vine si cu setarea oprita.

prompt.TaskTurn primeste un bloc nou "Earlier work in this thread", doar la primul run al task-ului pe sesiune noua
(fara sesiune de reluat). Sursa, in ordine, fara dubluri, max 3 task-uri:

1. task-urile Done din acelasi fir (thread_id), cele mai recente primele, fara task-ul curent;
2. task-ul parinte (parent_task_id), daca nu e deja in lista: doar titlul si descrierea (inca nu are raport).

Pentru fiecare: `T-N: titlu`, raportul (tasks.result) taiat la 1500 de caractere ("... (read more with
mcp__team__get_task)" daca exista un tool de citit task-ul; altfel doar "..."), si primele 10 fisiere modificate
(store.FileMarkers / task_changes), cu "N more". Tot blocul max ~6000 de caractere.

## 3. Contorul de context

- runner/tracker.go: la fiecare mesaj "assistant", `contextTokens = input + cache_creation + cache_read` din usage
  (ultimul castiga); din "result", `modelUsage.<model>.contextWindow` (modelul cu cele mai multe output tokens: ordinea
  map-ului e aleatoare; 0 daca lipseste).
  Outcome.ContextTokens / ContextWindow.
- runs.context_tokens, runs.context_window (migrarea 044), scrise in recordOutcome. Run-urile vechi raman 0
  (fara completare din loguri).
- Contextul sesiunii agentului = cel al ultimului run fara task terminat de dupa ultima golire. Se tine pe agent:
  `agents.context_tokens`, `agents.context_window`, puse la 0 de New chat, de predare si de schimbarea contului.
  Fara task_sessions, si run-urile pe task actualizeaza contorul agentului (sunt pe aceeasi sesiune), fara sa
  declanseze predarea.
  Pentru o sesiune de task: valoarea ultimului run pe task (din runs).
- UI:
  - In chat-ul agentului, in header, langa New chat: "Context 182K / 1M" (gri; amber peste 80% din prag sau din
    fereastra cand nu exista prag). Tooltip: "Tokens the agent's chat session carries into every turn."
  - In modala de task, la detalii: "Context 64K" (ultimul run pe task).
  - Fara contor cand valoarea e 0.

## 4. Pragul si predarea

Dupa un run fara task (chat / notificari), in recordOutcome: daca `p.ContextLimit > 0` si
`ContextTokens >= p.ContextLimit`, agentul primeste `agents.handover_due = 1`.

In Reconcile, pentru un agent liber cu handover_due, inaintea notelor si a task-urilor lui:

- run de predare pe sesiunea agentului, fara task, cu tura prompt.HandoverTurn: "Your session is being cleared to
  save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory:
  lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary.
  Do not start other work. Reply with one line when done." Tool-uri: ca un run fara task (ReadOnlyTools + memorie).
  Fara notele nelivrate (raman pentru run-ul urmator). Run-ul de predare nu seteaza din nou handover_due (decizia mea).
- la final, oricare ar fi rezultatul (si esuat): agents.session_id = '', prompt_hash = '', context = 0,
  handover_due = 0. Istoricul din chat ramane vizibil (spre deosebire de New chat); in chat apare nota
  "Session cleared at 214K tokens to save tokens; lessons saved to memory." (KindEvent).
- un run de predare oprit de utilizator (Stop) goleste sesiunea la fel.
- pe pauza (Stop team): predarea ruleaza doar daca agentul are un mesaj al utilizatorului de livrat (ca notesRun).
- Pragul nu se aplica sesiunilor de task (se termina cu task-ul) si nici cand task_sessions e oprit (in acest caz
  task-urile cresc sesiunea agentului, iar golirea vine la urmatorul run fara task peste prag).

  Decizia mea: fara task_sessions, run-urile pe task nu declanseaza predarea, ca sa nu se goleasca sesiunea intre un
  Send back si refacere. Daca task_sessions e oprit si pragul pornit, efectul e doar pe chat / notificari.

Liderul dupa golire: tura are deja echipa si task-urile lui deschise (TurnContext.OpenTasks); list_tasks si memoria
completeaza. Fara alte blocuri noi in tura liderului.

## 5. Lectiile din feedback

- prompt.TaskTurn, cand task-ul are Feedback: dupa blocul "Feedback on the previous attempt" o linie:
  "When you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), save it
  with mcp__team__remember under lessons.<your-name>.<topic>." (numele normalizat ca cheie si taiat la 20 de
  caractere, ca cheia sa incapa in limita de 60; decizia mea; promptul primeste deja prefixul gata facut).
- Descrierea tool-ului remember mentioneaza cheile lessons.<agent>.*.
- Indexul de memorie pentru un agent (memoryTurn primeste agentul): blocate, apoi lessons.<agentul>.*, apoi restul
  dupa updated_at. Lectiile altor agenti raman in index (pot fi utile), dupa ale lui. MemoryIndexShown (tab-ul Memory)
  ramane pe ordinea generala.
- Nu e captura automata (anti-goal din spec-ul memoriei): agentul decide daca e o regula.

## 6. Memorie cu TTL

Migrarea 044: `project_memory.ttl_days INTEGER NOT NULL DEFAULT 0` (0 = permanent), `expires_at TEXT` (NULL = nu expira).

- remember primeste `expires_in_days` (optional, 1-90): seteaza ttl_days si expires_at = acum + ttl. O actualizare a
  intrarii fara expires_in_days pastreaza ttl-ul existent si reinnoieste expires_at; `expires_in_days: 0` o face
  permanenta.
- Reinnoire la folosire: recall reuseste => expires_at = acum + ttl_days. Aparitia in index NU reinnoieste (altfel
  nu ar expira nimic).
- Expirarea: ticker-ul de 1 minut din team.Run cheama store.ExpireMemory(now): pentru fiecare intrare activa,
  neblocata, cu expires_at <= now -> forget cu autorul "HobStack", motivul "expired". In plus, ListMemory /
  SearchMemory / recall filtreaza expires_at > now, ca sa dispara exact la timp. Evenimentul SSE "memory".
- Blocata = nu expira (expires_at ignorat cat e blocata; deblocata, expira la urmatoarea verificare daca a trecut).
- "Dispare complet": nu mai e in index, search_memory n-o gaseste. recall pe cheia ei raspunde ca la o intrare
  stearsa ("expired on <data>"), ca agentul sa nu o recreeze din greseala identic. Decizia mea; se poate face si "not found".
- O scriere pe o cheie expirata o reinvie (ca azi pe una stearsa), cu TTL-ul nou daca e dat, altfel permanenta.
- Restore din tab-ul Memory: expires_at = acum + ttl_days (daca are ttl).
- Regula howMemory din system prompt (o singura modificare, reseteaza sesiunile o data): "Give temporary facts (the
  state of a branch, work in progress, a temporary workaround) expires_in_days; keep rules and decisions permanent."
- UI (memory.js): eticheta "expires in 5d" pe intrare; in Edit campul "Expires after" (Never / 1 / 7 / 30 / 90 days);
  in lista Deleted, motivul "expired" se vede ca la orice stergere. API-ul PUT /api/memory/{id} primeste ttlDays.

## 7. Masurare (Stats)

Pe tab-ul Stats, in perioada aleasa:

- "Sent back": procentul task-urilor terminate in perioada care au avut macar un eveniment sent_back / rejected.
- "Avg context per run": media runs.context_tokens (doar run-urile cu valoare), separat pe task / fara task.

Fara alte grafice. Comparatia inainte / dupa o face utilizatorul schimband perioada.

## Lasat la builder

- Numele exacte ale functiilor si locul codului (team/sessions.go pare potrivit pentru 1 si 4).
- Formatul exact al cifrelor in UI ("182K", "1M").
- Testele: store (task_sessions, ExpireMemory, ttl), prompt (TaskTurn cu munca precedenta, HandoverTurn, ordinea
  indexului), team (alegerea sesiunii, handover_due si golirea), tracker (context din usage si contextWindow).
