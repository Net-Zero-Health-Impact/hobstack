# HobStack (fost foreman, initial agentdash)

Tool local, personal (NU SaaS), pentru controlul agentilor Claude Code.
Un singur binar Go instalat pe masina; UI in browser pe 127.0.0.1:7777.
Autorul e senior PHP/Laravel, incepator in Go: cod simplu, idiomatic, comentat unde nu e evident.

## Decizii luate
- Go in loc de Laravel/FrankenPHP: binar unic, daemon natural, goroutines pentru streaming.
- Claude Code CLI headless (`claude -p --output-format stream-json --verbose --resume <sid>`), nu Agent SDK.
- Agentii traiesc in SQLite (~/.hobstack/hobstack.db), per proiect. Fiecare ruleaza in folderul lui (cwd) si scrie doar acolo.
- Echipa e o ierarhie (graf pe canvas): fiecare agent are un sef (`parent_id`) sau e radacina (vorbeste cu utilizatorul).
  Un agent fara sef poate fi si nelegat (`detached`): nu lucreaza si nu primeste mesaje pana il legi pe canvas.
  Un agent cu echipa directa e lider; un sub-lider sparge task-ul primit in sub-task-uri si il raporteaza in sus.
  Optional, un agent are un reviewer (`reviewer_id`): munca trece intai pe la reviewer, apoi la liderul care a creat task-ul.
- Orchestrare prin MCP: aplicatia e server MCP (/mcp/<token>); liderii creeaza si decid task-uri, agentii cu sef raporteaza,
  reviewerii aproba sau resping. Scheduler in internal/team.
- Permisiuni doar din aplicatie: --settings inline + --setting-sources user + --permission-mode dontAsk (fara el, in -p un tool
  nepermis blocheaza run-ul la nesfarsit, verificat cu claude 2.1.285); deny fix pe TaskCreate/TodoWrite/Agent; actiunile riscante (git push, sudo, rm -rf...) vin din regulile pentru comenzi (Settings + proiect, Allow/Ask/Block).
- Numele aplicatiei e config.AppName ("hobstack", afisat config.DisplayName "HobStack"), usor de schimbat.
- Live output prin SSE (nu websockets). UI: HTML + JS vanilla, embedded cu `embed`.
  Stream-ul proiectului trimite un ping la 15 s ca eveniment ({"type":"ping"}, nu comentariu); workspace.js il redeschide
  si reincarca tot (resync) dupa 45 s fara nimic (verificat si la visibilitychange / online). Un abonat cu buffer-ul plin e
  scos de events.Hub (channel inchis, stream-ul se termina, browserul se reconecteaza), nu mai pierde evenimente in tacere.
- Fara Docker la runtime; Docker doar pentru dev daca e nevoie.
- Un singur run activ per agent. Stop omoara tot process group-ul.
- In -p, claude nu iese dupa "result" cat are o comanda in fundal (server de dev): runner-ul il opreste (SIGKILL pe
  grupul lui, comanda din fundal are grupul ei si ramane) dupa runner.AfterResultGrace (10 s); run-ul ramane done.
- Asculta doar pe localhost, fara autentificare.
- Preferinta: dependente minime. SQLite prin modernc.org/sqlite (pure Go, fara CGO).

## Stare
Gata (felia 1, spec in docs/superpowers/specs/2026-09-29-foreman-slice1-design.md): proiecte, echipe,
orchestrare prin MCP, board live, chat per agent, SQLite.
Gata (echipe ca graf, spec in docs/superpowers/specs/2026-09-29-foreman-team-graph-design.md): ierarhie cu mai multe
radacini si sub-lideri, reviewer per agent, editor canvas.
Gata (wizard, spec in docs/superpowers/specs/2026-09-30-foreman-setup-wizard-design.md): "Proiect nou cu AI":
un analist Claude (doar citire) citeste folderul si propune proiectul si echipa prin tool-ul MCP propose_setup;
utilizatorul editeaza propunerea si creeaza totul intr-o tranzactie. Pachet: internal/setup.
Analiza ruleaza in fundal (sesiuni doar in memorie): apare pe Proiecte ca un card (Analyzing / Ready / Failed), redeschis prin #/setup/<id>.
Gata (foldere, spec in docs/superpowers/specs/2026-09-30-foreman-multi-folder-design.md): un proiect are unul sau mai multe
foldere (tabel project_folders; primul e implicit). Fiecare agent lucreaza si scrie in folderul lui (agents.folder_id,
NULL = primul), citeste restul prin --add-dir. Wizard-ul propune echipe si context per folder.
Gata (wizard pe folder, spec in docs/superpowers/specs/2026-09-30-foreman-folder-setup-design.md): "Set up agents with AI"
pe un folder al unui proiect existent; analistul propune contextul folderului si agenti noi sub un agent existent,
adaugati cu store.AddAgents.
Gata ("Needs you", spec in docs/superpowers/specs/2026-09-30-foreman-needs-you-design.md): tool-ul MCP ask_user;
intrebarile deschise apar pe proiect, pe card, in chat si pe agent; raspunsul trezeste agentul si pune task-ul inapoi in
coada (un task care asteapta raspuns nu e re-pus in coada la Stop team / restart).
Gata (chat in wizard, spec in docs/superpowers/specs/2026-09-30-foreman-wizard-chat-design.md): la pasul 3, panoul
"HobStack" reia sesiunea analistului (--resume) si schimba propunerea la cerere, cu Undo.
Gata (task-uri blocate, spec in docs/superpowers/specs/2026-10-01-foreman-stuck-tasks-design.md): verificare la 1 min;
un task nemiscat 5 min (decizie la un agent idle sau In progress fara run) e impins automat o data, apoi apare in
"Needs you" cu Nudge again / Open <agent>.
Gata (modala de task, spec in docs/superpowers/specs/2026-10-01-foreman-task-modal-design.md): istoric per task
(task_events) inregistrat pe toate drumurile; card compact pe board si modala cu descriere, istoric, raport ascuns si actiuni.
Gata (full autonomy, spec in docs/superpowers/specs/2026-10-01-foreman-autonomy-design.md): comutator per proiect (agentii nu
intreaba, radacina decide in locul utilizatorului, fara bucla la blocaj); cererile de acces din permission_denials apar in
"Needs you" in toate modurile, cu Enable Shell / Dismiss. Task-ul propriu al unei radacini (start_task dintr-o notificare:
fara creator, nu din board, fara etapa; team.ownRootTask) trece singur in Done si fara autonomie, dupa reviewer daca are
("Accepted automatically (the root lead's own task)"); inainte ramanea Blocked la utilizator. Un task creat din board si dat radacinii nu trece singur in Done
nici in modul autonom (decide utilizatorul), iar un run oprit fara report_done (cand agentul il putea chema) nu se accepta automat.
Gata (new chat): butonul "New chat" din chat-ul unui agent sterge sesiunea Claude (urmatorul mesaj porneste una noua) si
ascunde istoricul (agents.chat_from); mesajele vechi raman salvate, vizibile prin "Earlier messages".
Gata (conversatia pe task, spec in docs/superpowers/specs/2026-10-01-foreman-task-conversation-design.md): task_events cu
destinatar si text complet; tab-ul Conversation din modala arata brief-ul, rapoartele, feedback-ul, intrebarile si ce a
spus fiecare agent in run-urile pe task.
Gata (modificarile pe task, spec in docs/superpowers/specs/2026-10-02-foreman-task-changes-design.md): din stream-json
(tool_use + tool_use_result.structuredPatch) se salveaza diff-urile Edit/Write si comenzile Bash per task (task_changes);
eticheta "N files" pe card si tab-ul Changes in modala.
Gata (coloane proprii, spec in docs/superpowers/specs/2026-09-30-foreman-stages-design.md): etape de lucru per
proiect (lucru/verificare, agenti per etapa, primul agent liber ia task-ul); dupa ultima etapa decide liderul
(sau utilizatorul pentru task-urile create din board). Proiectele fara etape merg ca inainte.
Gata (sarcini recurente, spec in docs/superpowers/specs/2026-10-03-foreman-recurring-tasks-design.md): sarcini per
proiect care creeaza task-uri pe un program (la N ore, zilnic, saptamanal; ora locala), pe ticker-ul din team.Run si o data
la pornire (o singura rulare pentru cele ratate); sarite cat timp aparitia precedenta e deschisa; auto-accept optional.
Pachet: internal/schedule.
Gata (Run history, spec in docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md): modala per sarcina
recurenta (#/p/<pid>/tasks/recurring/<rid>, din "N runs" pe panoul Recurring): Files (fisierele tuturor rularilor si ale
sub-task-urilor, grupate pe cale, T-N pe versiuni) si Runs (paginat cate 20, excerpt din raport, arhivatele estompate);
store.RecurringHistory / RecurringCounts / RecurringFiles, GET /api/recurring/{id}/history si /files, recurring-history.js.
Gata (Flow, spec in docs/superpowers/specs/2026-10-03-foreman-task-flow-design.md): tab-ul Flow din modala de task arata
arborele de delegare de la radacina (store.TaskFlow, GET /api/tasks/{id}/flow), cu pasii din task_events si sub-task-urile
intercalate; pasul "requested" leaga task-ul de mesajul din chat care l-a pornit (activeRun.request, doar in memorie).
Gata (liderul adauga agenti, spec in docs/superpowers/specs/2026-10-06-foreman-lead-adds-agents-design.md):
tool-urile MCP add_agent / remove_agent pentru lideri si radacini (si fara echipa); agentul intra sub lider, cu
tool-uri din ale liderului, max 6 adaugati; direct cu Full autonomy sau la cererea utilizatorului din chat, altfel
aprobare in "Needs you" (agent_requests); remove = detasare.
Gata (proiecte legate, spec in docs/superpowers/specs/2026-10-06-foreman-project-links-design.md): utilizatorul leaga
proiecte (fara sens); agentii pun intrebari radacinii proiectului legat (ask_project / reply_to_project, max 3 deschise,
anti-bucla) si liderii cer munca (request_project_work: task pentru radacina tinta, aprobat in "Needs you" la tinta,
direct doar la cererea utilizatorului din chat); raportul se intoarce la Done (afterDone).
Gata (fire de lucru): create_task primeste continues ("T-85"); tasks.thread_id (doar afisare) leaga follow-up-urile de task-ul care a pornit munca; pe board doar Done grupeaza (arbore + fir, doar membrii gata); in celelalte coloane fiecare task are cardul lui
(eticheta "↳ T-3" / "follow-up of T-3"), iar "working" vine din run-ul activ (agentView.workingTaskId).
Gata (tool-ul packages): "Install packages" per agent scoate npm install / composer require / pip install / go get
din deny-ul fix (regulile pentru comenzi raman valabile); refuzurile lor apar in "Needs you" cu Allow package installs.
Gata (redesign UI dupa mockup-urile din ../screenshots): tema ardezie rece + font Figtree (static/fonts); bara de sus (ui.topbar)
in loc de sidebar; Proiecte ca tabel; pe proiect board-ul pe toata latimea cu "Needs you" ca prima coloana, Done cu "Show N more";
chat-ul si detaliile agentului intr-un panou lateral care se inchide (starea in localStorage "hobstack-drawer"); modala de task pe
doua coloane (continut + detalii); avatare colorate dupa nume (ui.toneOf, amber = radacina); canvas-ul se incadreaza pe noduri.
Echipa nu mai e in bara de sus: avatarele stau langa filtrele board-ului (clic = chat cu agentul); peste TEAM_SHOWN (5)
se vad primii 4 si "+N", care deschide lista restului.
Gata (Stats, spec in docs/superpowers/specs/2026-10-08-foreman-project-stats-design.md): tab-ul Stats pe proiect
(Today / 7d / 30d / All): cheltuiala si tokeni pe agent si pe zi, task-uri create/terminate, mediana pana la Done,
rata de succes a run-urilor, fisiere si comenzi, intrebari; store.ProjectStats + GET /api/projects/{id}/stats, grafice SVG in stats.js.
Gata (fara pauza la pornire): la restart run-urile vechi devin interrupted, task-urile in lucru revin in Queued si
echipele pornesc singure (Recover trezeste proiectele si decidentii). Pauza o pune doar utilizatorul (Stop team) sau un run
care nu poate porni (anti-bucla); migrarea 020 a scos o data proiectele de pe pauzele puse de restarturile vechi.
Gata (draft AI pentru agent nou, spec in docs/superpowers/specs/2026-10-08-foreman-agent-draft-design.md): pachetul
internal/draft, run scurt doar citire cu tool-ul propose_agent; pagina Agent nou completeaza campurile neatinse.
Costul nu intra in Total cost.
Gata (Left for you, spec in docs/superpowers/specs/2026-10-08-foreman-left-for-you-design.md): report_done
left_for_user, tick_left_for_user, comment_task; comentariile utilizatorului trezesc asignatul; task_todos
(migrarea 021); cardul To fill in in Needs you. Cu mai multe carduri, bara "N tasks to fill in · Mark all done" bifeaza
tot dintr-o data (team.UserTickAll, POST /api/projects/{id}/fill-ins/done; cu Full autonomy pasii raman neatinsi).
Gata (Library, spec in docs/superpowers/specs/2026-10-08-foreman-library-design.md): tool-uri, skill-uri si servere MCP
refolosite intre proiecte. Tabelele library_* (migrarea 022); pachet internal/library: propuneri copiate cu OpenRoot,
versiuni read-only, plugin per proiect pe hash (--plugin-dir), serverele MCP prin --mcp-config (fisier 0600 cu
secrete), probe la Publish (30 s; fara probe pentru elementele facute de utilizator; "Publish without test" dupa confirmare).
Tool-ul MCP propose_library_item (MCP local doar cu Shell). API + UI #/library,
Instructions > Library cu secrete per proiect, "Recent use" pe pagina item-ului (tool ancorat pe <build>/<pid>-<hash>/bin/<nume>/ in comenzile
Bash, MCP dupa mcp__<nume>__*, doar run-uri pe task).
Gata (reguli pentru comenzi, spec in docs/superpowers/specs/2026-10-08-foreman-command-rules-design.md): command_rules
(globale + override pe proiect, migrarea 023), Allow / Ask / Block pe prefixe pentru agentii cu Shell, pagina Settings;
refuzurile pe Ask ajung in Needs you cu Allow once (command_grants) / Allow in this project / Block.
Gata (aprobari pe task, spec in docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md): un grant din Needs you
(command_grants.task_id, migrarea 029) tine pe toate run-urile agentului pe task (NULL = chat, pana la New chat) si intra in
--settings ca Bash(prefix:*) in allow ("Allow once" a devenit "Allow "<prefix>" on T-N"); agentii fara Shell primesc cereri pe
prefix calculat (prompt.NoShellRequests / CommandPrefix, access_requests.kind 'command'); Enable Shell / Allow package installs
trezesc agentul (team.EnableTool); un task cu cerere de acces deschisa nu e "stuck", nu merge in review cand run-ul se
opreste fara report_done si nu e repus in coada la Stop team / restart; promptul (howDenied) spune ca permisiunile vin din
HobStack si ca agentul nu cere aprobari in chat. Fara card pentru comenzile pe care claude le permite singur (cd, ls, cat, head,
tail, grep... verificat cu claude 2.1.295) si fara prefix pentru interpretoare/wrapper-e sau `git -C` (raman Enable Shell);
`cd dir && git ...` e refuzat de claude fara Shell chiar cu Bash(cd:*). Instalarile (npm i, yarn/pnpm/bun add, pip3, cargo,
gem, composer install, go install) sunt in refuzul fix fara tool-ul packages.
Gata (chat doar de citire, spec in docs/superpowers/specs/2026-10-09-foreman-chat-read-only-design.md): un run fara task
(chat, notificari, comentarii) primeste prompt.ReadOnlyTools (fara write/packages, git doar citire: git-read; shell ramas pentru verificari, prin regulile
pentru comenzi, cererile Ask sunt de chat si grant-urile de chat intra in run) si linia prompt.ReadOnlyTurn (comenzi doar
care verifica: loguri, cozi, docker exec, teste); system prompt-ul ramane acelasi (sesiunea continua). Modificarile se fac pe task: tool-ul MCP
start_task (doar in run-urile fara task) creeaza un task Queued pentru agent, fara etape, CreatorID gol, ByUser pentru
cererile din chat, max 3 in lucru (Queued / In progress; evenimentul self_started); cu echipa oprita raspunsul spune
ca task-ul porneste la Start team. Comentariile pe task cer modificarile printr-un task de continuare. Refuzurile Edit/Write (si Bash fara shell) din run-urile fara task nu fac
cereri de acces. Verificat cu claude 2.1.295 (agent fara shell): Edit, redirectarea >, tee si git commit sunt refuzate, git log trece.
Gata (cod colorat si fisierele modificate, spec in docs/superpowers/specs/2026-10-09-foreman-code-view-design.md):
highlight.js 11.9.0 (build common ES, 36 de limbaje, static/vendor/highlight, BSD-3) prin static/js/highlight.js (languageFor,
highlightInto, highlightLine; fara colorare peste 5000 linii / 500 KB) in markdown, diff-uri (changes.js: diffBlock) si
previzualizari. Tab-ul Modified pe task (GET /api/tasks/{id}/modified, cu sub-task-urile) si modala de fisier (file-view.js,
GET /api/tasks/{id}/file?path=&task=): fisierul de acum de pe disc, doar cai din task_changes, prin os.OpenRoot, max 1 MB,
binar = NUL in primii 8 KB; marcajele added/modified/deleted din store.FileMarkers (fragmentele aplicate in ordine;
exact=false fara numere de linie / trunchiat / Write fara fragmente). Deschisa din Modified, "View file" din Changes si
numele de fisiere +/- din rapoarte; Esc inchide doar modala de fisier.
Gata (fisierele doar sus): rezumatul "Changes" de deasupra tab-urilor e singura lista de fisiere (GET /modified, cu
sub-task-urile; primele 3, "N more files" le desfasoara) si deschide direct modala de fisier; tab-urile Changes si Modified au
disparut, comenzile rulate sunt in tab-ul Commands (doar cand exista). Modala de fisier are in stanga lista fisierelor
modificate (grupate pe foldere, sagetile sus/jos trec intre ele), File/Diff ramane la schimbarea fisierului.
Gata (explorer de cod, spec in docs/superpowers/specs/2026-10-12-hobstack-code-explorer-design.md): Cmd/Ctrl+P sau butonul
Code pe paginile proiectului deschide code-explorer.js (doar citire): arbore pe foldere (desenare lenesa, starea in
localStorage "hobstack-code-<pid>"), cautare dupa nume, cod colorat. GET /api/projects/{id}/tree (lista de la @, cu
truncated/error) si /code-file?folder=&path= (doar cai din lista, cache invalidat o data, readIn + isBinary). Clic / Shift+clic
pe numere selecteaza linii: Copy reference (cale:42-50, prefixul folderului cu mai multe foldere), Ask <agent> pune
"@cale:42-50 " in chat (prefillChat; calea ca la @). Cmd+C fara text selectat = referinta, Cmd+Shift+C = calea.
Scurtaturile folosesc modKey (Cmd pe macOS, Ctrl in rest). Un fisier sters dispare din lista (cache invalidat la 404,
git ls-files --deleted scazut); un submodul / fisier special vine cu notRegular (readIn refuza ce nu e fisier obisnuit).
Cautare in fisier in explorer (Cmd/Ctrl+F sau Find): "N of M", Enter / Shift+Enter, Aa, max 2000 rezultate; potrivirile
se marcheaza cu <mark> in nodurile de text deja colorate (wrapRange), Cmd/Ctrl+Enter selecteaza linia rezultatului (Copy
reference / Ask); se reia la schimbarea fisierului, Esc inchide doar cautarea.
Preview in explorer: imaginile (png, jpg, gif, webp, avif, bmp, ico) si SVG-urile se vad direct (SVG cu butonul Code), paginile
HTML doar la butonul Preview, intr-un iframe izolat. GET /api/projects/{id}/raw/{folder}/{path...} (calea in URL, ca pagina sa-si
gaseasca CSS-ul / JS-ul / pozele relative; doar fisiere din lista folderului, os.OpenRoot, max 50 MB, CSP sandbox fara
allow-same-origin: origine opaca, nu atinge API-ul HobStack).
Gata (switcher de proiecte): Cmd/Ctrl+K pe orice pagina (sau butonul ⌘K de langa logo) deschide project-switcher.js:
fara text, proiectele deschise recent primele (localStorage "hobstack-recent-projects", max 20, actualizat in app.js la intrarea
pe #/p/<id>), apoi favoritele, cel curent ultimul; cu text, numele incepe / contine, apoi categoria. Enter pastreaza tab-ul
(Stats -> Stats), Cmd/Ctrl+Enter in tab nou; sta peste explorer-ul de cod (explorer-ul si modala de fisier ignora tastele din .ps-overlay).
Lista proiectelor din switcher sta in memorie (project-cache.js, umpluta si de pagina Proiecte): apare imediat si se cere din
nou in fundal doar dupa o cerere reusita non-GET pe /api/projects* / /api/setup* (api.js) sau daca are peste 60 s.
In fereastra proprie (window.hobstackApp), recent-rail.js pune in stanga pe mijloc cel mult 5 proiecte recente (ordinea din
switcher, fara cel curent; initiala in culoarea proiectului, punct amber cu "need you", numele la hover); clic = proiectul.
Settings > App "Recent projects on the side" (localStorage "hobstack-recent-rail", pornita implicit); .page / .ws-main primesc
loc in stanga cat se vede bara.
Gata (fisiere pe task, spec in docs/superpowers/specs/2026-10-08-foreman-task-files-design.md): report_done files
(max 20) copiaza livrabilele ca snapshot in projects/<pid>/task-files/<task>/ (task_files, migrarea 024; pachet
internal/taskfiles, doar din folderele proiectului si projects/<pid>/files, prin os.OpenRoot); evenimentul files_attached; tab-ul Files din
modala (preview imagine/PDF/Markdown/text, Download, versiuni, "From subtasks"), eticheta 📎 N pe card; HTML/SVG nu
se servesc inline (serveStored, comun cu fisierele urcate).
Gata (fisierele utilizatorului pe task): utilizatorul pune fisiere pe task in formularul de task nou (Attach files / drag & drop,
POST /api/projects/{id}/tasks multipart) si in tab-ul Files din modala (mereu vizibil, Upload / drop, fara upload pe task-urile
sterse; POST /api/tasks/{id}/files, 50 MB / 200 MB ca la proiect). Tot in task_files, fara migrare: agent_id NULL si autorul
"You" (store.UserFileAuthor, TaskFile.FromUser); GET /files le intoarce separat ("user", sectiunea "From you"). Fisierele se
scriu intai in staging (task-files/.staging-*, taskfiles.Save), iar team.UserCreateTaskWithFiles / AddUserFiles le muta cu
rename si le adauga sub t.work inainte de Kick (la eroare task-ul abia creat se sterge); max 50 pe task (TooManyFilesError,
400). Tura pe task are blocul "Files from the user" (prompt.TaskTurn, max 50 randuri): ale task-ului, apoi ale firului
(ThreadID) si ale parintelui, fara dubluri. Orice run al proiectului primeste --add-dir pe projects/<pid>/task-files. Upload pe
un task in lucru / blocat: nota in coada cu caile ("- <cale> (<nume>)") + Kick; review / done: doar evenimentul; in coada:
nimic. Evenimentul user_files (cu caile) intra in istoric si in conversatie. Numele de agent "You" e rezervat
(store.ReservedAgentName: CheckAgentFields, propunerea din wizard, draft-ul).
Gata (cont Claude per proiect, spec in docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md):
claude_accounts (migrarea 025; token din `claude setup-token`, camp privat, nu iese din API) + projects.account_id (NULL =
Default, CLI-ul logat). runner.Spec.Env pune CLAUDE_CODE_OAUTH_TOKEN si scoate variabilele de cont mostenite (doar pe
proiectele cu cont; Default mosteneste mediul neatins). Settings > Claude accounts: Check (runner.Check, haiku fara setarile
utilizatorului, sub o zecime de cent) si claude auth status pentru Default. Schimbarea contului cere echipa oprita si
reseteaza sesiunile (ca New chat); o eroare de autentificare (runner.IsAuthError) pune proiectul pe pauza, task-ul inapoi in
Queued si cardul "Claude account failed" in Needs you. Wizard-ul alege contul la pasul 1; draft-ul si wizard-ul pe folder
folosesc contul proiectului.
Gata (mutare si stergere, spec in docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md): drag & drop pe
board = actiunea coloanei (team.MoveTask: Accept, Send back, Unblock, Reopen, Close, mutare intre etape; In progress si
Review nu primesc drop), meniul "⋯" de pe card (Move to… / Delete). Delete = arhivare (status archived, migrarea 026,
archived_from/archived_root): run-ul se opreste, intrebarile/cererile legate se inchid, ListTasks/Subtasks nu le mai
intorc; toast cu Undo si panoul "Deleted (N)" cu Restore.
Gata (@ in chat): in chat-ul cu un agent, @ deschide lista fisierelor de cod ale proiectului (pachet internal/codefiles:
git ls-files cu .gitignore, altfel parcurgere fara node_modules/vendor/dist/build/foldere ascunse; max 20000 pe folder,
cache 30 s; GET /api/projects/{id}/code-files?q=&agent=); alegerea scrie @cale (relativa in folderul agentului, absoluta
in celelalte), agentul citeste singur fisierul. UI: static/js/mentions.js.
@ merge si in comentariul de pe task: ?task= pune primele fisierele modificate de task si de sub-task-uri (eticheta
"changed", cele mai recente primele, fara dubluri), cu caile relative la folderul agentului care primeste comentariul.
Gata (limitele contului pe Stats): runner-ul retine ultimul rate_limit_event din stream-json (fereastra de 5 ore si cea
saptamanala: utilization + resetsAt, status allowed/allowed_warning/rejected) in Outcome.RateLimit; team.finish il salveaza
pe contul proiectului (account_usage, migrarea 028, account_id 0 = Default); GET /api/projects/{id}/stats are "usage" si
"account"; cardul "Claude usage" sus pe Stats (bare, % ramas, ora resetului, "Updated … ago").
Gata (categorii de proiecte): projects.category (migrarea 027, text liber, max 40; "work" ia scrierea unei categorii
existente). Pe Proiecte: filtre All / <categorie> / Uncategorized (alegerea in localStorage "hobstack-category") si
gruparea tabelului pe categorii; cautarea cauta si in categorie. Campul Category (category.js, categoryInput) are lista
categoriilor existente cu numarul de proiecte, deschisa la focus, plus "Create "X""; e in formularul de proiect si la pasul 3
din wizard (POST /api/projects/setup primeste category). Cu o categorie, lista "Link a project" din formularul proiectului arata doar proiectele din
aceeasi categorie (legaturile existente raman; se reface cand schimbi campul). Eticheta categoriei pe rand (vizibila cand filtrezi sau cauti; click
= filtru) si in header-ul proiectului (click = Proiecte filtrate).
Gata (decizii usor de dat, spec in docs/superpowers/specs/2026-10-09-foreman-easy-decisions-design.md): report_done primeste
decisions (max 5 intrebari cu 2-5 optiuni, multi) si user_steps (max 10, in task_todos cu kind step); task_decisions (migrarea
030). Cand decide utilizatorul, modala arata Decide (radio/checkbox + Other), Your steps si zona de actiune (nota, motive rapide,
Accept / Send back mari); POST /decide primeste answers: la Accept fiecare agent care a intrebat primeste in coada doar
raspunsurile lui (si nota), la Send back raspunsurile intra in feedback; evenimentul decided dupa decizie; raspuns identic
retrimis = no-op.
Gata (install MCP din registru, spec in docs/superpowers/specs/2026-10-09-foreman-mcp-install-design.md): pachetul
internal/mcpregistry cauta in registrul oficial (GET /v0/servers, cache 10 min, timeout 10 s, HOBSTACK_MCP_REGISTRY_URL
doar http/https) si construieste comanda (npx/uvx/docker, fara runtimeArguments optionale; argumente sau header-e
obligatorii = neinstalabil) si citeste serverele din ~/.claude.json si Claude Desktop cu valorile credentialelor ascunse
(<hidden>, serverul devine neinstalabil). Library > MCP > + Add server (#/library/mcp/add[?project=]): cautare, From
your Claude, Install cu nume, comanda exacta confirmata, valorile cheilor pentru proiect (secretValues, folosite la
proba) si Install without test; POST /api/library/install-mcp creeaza elementul publicat si il instaleaza in proiect
atomic.
Gata (redenumire in HobStack): modulul Go, cmd/hobstack, binarul, textele si prompturile (HOBSTACK_MCP_REGISTRY_URL,
X-HobStack). La prima pornire config.MoveLegacyData muta ~/.foreman in ~/.hobstack (foreman.db -> hobstack.db, cu -wal/-shm)
si lasa un symlink pe calea veche; store.RewriteDataRoot inlocuieste calea in instructiunile agentilor, brief-uri, sarcinile
recurente si task_changes.path. Istoricul ramane cum a fost scris (evenimentele vechi au actorul "Foreman"; doi agenti reali se
numesc asa). Cheile din localStorage "foreman-*" trec pe "hobstack-*" in app.js. Folderul implicit pentru proiecte noi: ~/HobStack.
Gata (catalog MCP local, spec in docs/superpowers/specs/2026-10-10-hobstack-mcp-catalog-design.md): registrul oficial
raspunde in 5-40 s la cautarile noi, deci mcpregistry.Catalog tine ultima versiune a fiecarui server in
~/.hobstack/mcp-registry.db (fisier separat, schema cu user_version, refacut daca e stricat). Prima sincronizare completa
pagina cu pagina (full_cursor + full_started in meta, reluata dupa restart; cursor respins = reia de la pagina 1), apoi
actualizare cu updated_since = last_sync_at - 1 h (deleted/deprecated si versiunile refuzate de normalize scot randul).
Goroutine in cmd/hobstack: la pornire si la fiecare ora daca Due (24 h). GET /api/library/registry cauta local cand e
gata (cuvinte cu instr, nume exact primul, 30 pe pagina), altfel la registru cu timeout 60 s; raspunsul are catalog
(state/count/updatedAt/syncing/lastError); /registry/status si POST /registry/sync (202/409). UI: randul de stare cu
Update now (poll la 3 s cat ruleaza), cautare anulabila (api() primeste signal; erorile au status si data).
Gata (Add skill din Claude si skills.sh, spec in docs/superpowers/specs/2026-10-10-hobstack-skill-install-design.md): limite 200 de
fisiere / 10 MB pentru skill-uri; library_sources (migrarea 031) tine sursa elementului. Pachet internal/skillsrc: cautare skills.sh,
lista Official din anthropics/skills, Fetch in doua treceri fixat pe commit-ul folderului, surse locale (Claude Code, claude.ai
sincronizat, plugin-uri), Fingerprint. Endpointuri /api/library/skills/*; folderele pregatite au token de 30 min; instalarea
publica elementul si optional il activeaza; source/check|prepare|update inlocuiesc versiunea cu PublishReplaceStaged sub lock-ul
elementului. UI #/library/skill/add (Official / From your Claude), avertismente pentru script-uri si continut sensibil, "Update
available" cu diff, verificare zilnica a surselor (CheckSources, la pornire si din ora in ora; ErrRateLimited opreste bucla).
Gata (fara review cand nu s-a schimbat nimic): report_done sare peste reviewer daca run-ul curent n-a modificat fisiere si
n-a rulat comenzi (runner.Manager.Activity, numarat din stream-json in timpul run-ului) si ultima decizie a reviewer-ului pe
task a fost approved (team.skipReview); raportul merge la decident, evenimentul review_skipped. Dupa o respingere, la primul
raport sau cu activitatea necunoscuta, reviewer-ul il primeste ca inainte.
Gata (imagini lipite): Cmd+V cu o imagine in chat (deja era), in formularul New task (adauga la Files) si oriunde in modala de
task (urca in Files, ca Upload; nu pe task-urile sterse); static/js/paste.js (onPasteFiles: textul se lipeste normal, numele
generic "image.png" devine screenshot-HHMMSSmmm.png; fileThumb / releaseThumb: miniaturi pe URL blob in chip-uri si in lista).
Gata (modificari prin shell): agentii cu write primesc in prompt regula howEdits (fisierele se schimba doar cu Edit / Write,
nu cu cat >, heredoc, sed -i sau scripturi). Plasa de siguranta, pachetul internal/gitsnap: la pornirea unui run pe task care
poate scrie, Take retine HEAD-ul si fisierele deja modificate din folderul agentului (cu continutul, max 1 MB / 32 MB); la final
(team.shellChanges, inainte de lock) Changes compara cu starea de acum (git status + commit-urile facute in run, hash-object,
diff prin git diff --no-index) si adauga fisierele schimbate altfel, cu Tool "Shell" (create / edit / delete, max 100). Fara repo
git nu face nimic; fisierele ignorate nu se vad; un agent care lucreaza in acelasi folder in acelasi timp poate aparea si el.
GIT_OPTIONAL_LOCKS=0 ca sa nu ia index.lock. UI: eticheta "shell" (shellTag) in Changes si in lista modalei de fisier (modifiedView.shell).
Gata (chat lizibil): mesajele utilizatorului raman text simplu, dar blocurile ``` devin cod colorat (md.userText); un mesaj al
utilizatorului peste 12 linii / 1200 de caractere si blocurile de cod ale agentilor peste 18 linii se arata restranse (md.collapsible,
clasele .fold*: 10 / 14 linii, "Show all · N lines"). Campul de scris creste cu textul pana la min(45vh, 360px).
Gata (mai multe fisiere lipite): Firefox da paginii doar primul fisier copiat din Finder / Explorer (verificat cu Firefox 157;
Chrome le da pe toate). La paste cu fisiere, paste.js (fromSystem) cere serverului fisierele din clipboard-ul sistemului
(pachetul internal/clipfiles: JXA / NSPasteboard pe macOS, PowerShell Get-Clipboard -Format FileDropList pe Windows,
wl-paste / xclip text/uri-list in rest; max 50) prin POST /api/clipboard/files si /api/clipboard/file (doar POST cu JSON;
continutul doar pentru o cale aflata chiar atunci in clipboard, fisier obisnuit, max 50 MB). Se iau de acolo doar daca sunt
mai multe decat a dat browserul si printre ele e primul fisier al browserului; altfel (captura de ecran, eroare) raman ale
browserului. Merge in chat, New task si modala de task.
Gata (liderul si sarcinile recurente, spec in docs/superpowers/specs/2026-10-16-hobstack-lead-recurring-design.md):
liderii si radacinile au list_recurring / create_recurring / update_recurring / delete_recurring (team/recurring_tools.go);
schimbarile doar intr-un run pornit dintr-un mesaj al utilizatorului (requestOf; Full autonomy nu ajunge), doar pentru ei
insisi, echipa directa sau prima etapa (radacina), si doar pe sarcinile din zona lor. Aparitiile merg ca la sarcinile
utilizatorului. recurring_tasks.created_by (migrarea 032), "Created by <agent>" in panoul Recurring; trim-ul si limitele
titlului / descrierii sunt in team (RecurringInput.clean), comune cu UI-ul.
Gata (pasii pentru utilizator doar cand chiar trebuie): user_steps (report_done) sunt doar ce agentul n-a putut face si
poate doar un om (verificare vizuala, cont, dispozitiv); comenzile, testele si verificarile le ruleaza singur si le spune in
raport (howLeftForUser, descrierea user_steps). Cu Full autonomy promptul adauga howAutoSteps, iar pasii (task_todos kind
step) nu mai intra in "need you" (store.ListFillIns(pid, withSteps=!autonomy)); raman pe task, in Your steps.
Gata (shell pentru agentii de cod): wizard-ul (setup.safeTools = write, shell, git) propune shell agentilor care scriu sau
testeaza cod, ca sa-si ruleze testele si build-ul; web ramane doar la utilizator (si in chat-ul wizard-ului). Agentul nou de pe
canvas porneste cu write + shell, ca formularul Agent nou.
Gata (fisierele commit-uite pe task): gitsnap.Changes intoarce si fisierele doar intrate intr-un commit facut in run (deja
modificate la pornire, acelasi continut; HEAD-ul nou descinde din cel vechi, deci nu reset/checkout inapoi), cu diff-ul din
commit (Change.Committed, Tool "Commit" in task_changes); in UI eticheta "commit" (commitTag, modifiedView.commit).
Gata (scrieri in afara folderului): un refuz Edit / Write / MultiEdit / NotebookEdit pe o cale absoluta din afara folderului
agentului (team.writeOutside) nu mai face cerere de acces in Needs you (n-are ce aproba utilizatorul), ramane doar evenimentul
denied pe task; howEdits spune ca fisierele temporare si scripturile de test stau tot in folderul agentului, nu in /tmp sau ~/.hobstack.
Gata (coloanele proprii langa cele standard, spec in docs/superpowers/specs/2026-11-02-hobstack-stages-beside-columns-design.md):
board-ul are mereu Queued | In progress | <etape> | Review | Done; etapele sunt opriri optionale (din board: Assignee
"<etapa>: first free agent" sau "+ Add a task" pe coloana; liderul: create_task cu stage). tasks.via_stages (migrarea 033):
Send back intoarce in etapa doar task-urile trecute prin etape; tras pe Queued, task-ul iese din etape.
Gata (titlul tab-ului): "<Proiect> · <Sectiune> — HobStack" (app.js updateTitle).
Gata (versiuni si update din aplicatie, spec in docs/superpowers/specs/2026-11-05-hobstack-self-update-design.md):
taguri vX.Y.Z (prima v1.0.0), config.Version prin -ldflags (go build simplu = "dev"; scripts/build.sh pune git describe),
`hobstack version`. La push-ul unui tag, .github/workflows/release.yml ruleaza testele si scripts/build-release.sh (arhive
hobstack_<ver>_<os>_<arch>.tar.gz/.zip + checksums.txt) si publica release-ul (notele = mesajul tag-ului adnotat). Pachetul
internal/selfupdate: lista de release-uri de pe GitHub (config.UpdateRepo, /releases?per_page=30, versiunea cea mai mare fara draft / pre-release; nu /releases/latest, care e cel publicat ultimul) la pornire + din ora in ora, Newer pe semver; Update:
sha256 din checksums.txt, binarul in <exe>.new, proba `version`, vechiul -> .prev, team.Hold pana nu mai ruleaza niciun run,
copie VACUUM INTO in ~/.hobstack/backups (ultimele 3), restart prin selfupdate.Reexec cu --no-open. UI (update.js): modala la
intrare cu versiunea si notele (Later / Skip this version), insigna din bara de sus (ui.setTopbarExtra), Settings > Version;
/api/update*.
Gata (Claude Code din aplicatie, spec in docs/superpowers/specs/2026-11-05-hobstack-claude-setup-design.md): HobStack porneste
si fara claude (claudecli.Find: PATH, ~/.local/bin, npm global...; team.Hold e contor, impartit cu update-ul; runner.SetClaude
dupa instalare, runner.ErrNoClaude cat lipseste). Pagina de start claude-setup.js: Install (installerul oficial, output live),
Add to PATH (Windows: PATH-ul de utilizator; macOS/Linux: ~/.zshrc / ~/.bash_profile), Log in (terminal cu claude auth login);
/api/claude*. Fara comanda (dublu-clic) binarul face start; la eroare intr-o consola proprie (Windows) asteapta Enter.
Gata (iconita, fara terminal, pornire la login, spec in docs/superpowers/specs/2026-11-05-hobstack-background-design.md):
assets/hobstack.ico + cmd/hobstack/rsrc_windows_amd64.syso (scripts/winres, doar stdlib), favicon.png. Pe Windows release-ul e
exe GUI (-H windowsgui, fara fereastra; consola fara fereastra prin cmd.exe CREATE_NO_WINDOW + AttachConsole, mostenita
de comenzile agentilor) si scrie in hobstack.log (erorile in MessageBox); pornit a doua oara deschide instanta
care ruleaza; iconita langa ceas (cmd/hobstack/tray_windows.go, Shell_NotifyIconW: clic = Open, meniu Open / Quit).
internal/autostart (Run key / LaunchAgent app.hobstack / XDG autostart; pornita implicit o data de o versiune de release,
marcajul autostart-chosen din folderul datelor pastreaza alegerea; pornita, intrarea e mutata la fiecare pornire pe exe-ul curent) si Quit in Settings > App (/api/app*).
Installer Windows: installer/hobstack.nsi (NSIS, fara admin, folder la alegere, scurtaturi Desktop / Start menu, uninstaller),
construit in scripts/build-release.sh; hobstack.portable langa exe = datele in <folder>/data (config.InstallDir, o mutare
din ~/.hobstack prin config.MoveToInstall); `hobstack quit [--force]` opreste instanta care ruleaza.
Gata (macOS si Linux ca pe Windows, spec in docs/superpowers/specs/2026-11-05-hobstack-background-design.md): macOS:
bara de meniu (cmd/hobstack/menubar_darwin.go, cgo + Cocoa; start intr-o goroutine, [NSApp run] pe firul principal),
HobStack.app universal in HobStack-<v>.dmg (scripts/build-mac.sh, job `mac` pe macos-latest; afterSwap re-semneaza
bundle-ul dupa update), PATH din shell-ul de login cand e pornit fara terminal. Linux: tray prin fyne.io/systray
(StatusNotifierItem) si `hobstack install` / `uninstall` (meniu, Desktop, ~/.local/bin, datele langa exe). Dupa
pornirea unei versiuni de release, <exe>.prev se sterge (selfupdate.CleanupPrevious).
Gata (skill-uri refuzate): claude permite singur skill-urile din plugin-uri (Library) fara allowed-tools si le refuza pe
cele care vin cu Claude Code (ex. claude-api) sau isi dau tool-uri prin allowed-tools. "Skill" NU intra in allow: un skill
cu allowed-tools ar ocoli permisiunile (verificat cu claude 2.1.328, un agent fara Shell a rulat Bash prin skill). Un card
per skill (detail normalizat la {"skill":"<nume>"}, team.SkillOfDenial / SkillDetail, comasat dupa detail in store);
cardul "<agent> wanted the skill "x"" are "Add "x" to this project": POST /api/access/{id}/install-skill daca e in Library,
altfel #/library/skill/add?project=<pid>&q=<nume>. Orice instalare a skill-ului in proiect (card, Add skill, PUT library)
cheama team.SkillAvailable: cardurile lui se inchid si agentul primeste nota cu "hobstack-library:<nume>".
"Open <agent>" din Needs you (cereri de acces, task-uri blocate) ramane pe pagina si deschide panoul agentului pe Details.
Gata (fisierele proprii, spec in docs/superpowers/specs/2026-11-05-hobstack-own-files-design.md): un agent sterge fara
sa intrebe ce a creat el (task_changes kind create, in folderul lui, necommis in git): tool-ul MCP delete_files si, pentru
un `rm` simplu oprit de Ask pe fisiere doar ale lui, HobStack sterge in locul lui fara card (team/own_files.go).
Gata (chat curat): notificarile echipei (KindEvent: aprobari, rapoarte, trimiteri inapoi) apar in chat doar ca un rand
scurt (pana la primul ": ", max 200; workspace.js eventNode), cu T-N clicabil spre task; textul intreg ramane in
Conversation pe task. Blocurile de cod din markdown si din mesajele utilizatorului au butonul Copy (md.js codeBlock).
Gata (stergerea agentilor cu task-uri gata, spec in docs/superpowers/specs/2026-11-05-hobstack-delete-agents-design.md):
agents.deleted (migrarea 034); store.DeleteAgent sterge randul fara task-uri, marcheaza deleted (si elibereaza numele) cu
task-uri doar done, refuza cu OpenTasksError (T-N) altfel; ListAgents ii ascunde, task-urile lui apar neasignate, redeschise
devin Blocked. Board fara filtrele All tasks / Mine / foldere; clic pe agent in Team = sertarul pe Chat.
Cautare pe board (workspace.js taskSearch): titlu fara diacritice / litere mari sau numar (T-215, 215), Esc goleste; cu
cautare, Done arata toate potrivirile (fara "Show N more").
Gata (fisierele vizuale, spec in docs/superpowers/specs/2026-11-08-hobstack-visual-files-design.md): la finalul unui run pe
task, imaginile / SVG-urile / PDF-urile create in run se ataseaza singure (team.attachVisuals, max 10 x 10 MB); tool-ul MCP
attach_files (toti agentii; pe task = task_files, in chat = mesaj al agentului cu atasamente); fara dubluri pentru un fisier
neschimbat; regula howVisuals. task_files.source / attachments.source (migrarea 035); Open / Show in Finder (Explorer) pe
fisierele din Files si din chat (POST .../open|reveal, originalul cat exista, altfel copia; Open doar tipuri sigure); SVG cu preview ca <img>.
Pozele din chat se deschid intr-o modala (image-viewer.js: sagetile trec intre pozele din chat, Esc / clic pe fundal inchide,
Open / Show in Finder / Download), nu in alt tab.
Caile din mesajele de chat (paths.js: in text si `cod`, nu in blocurile ```) devin link daca exista in proiect: POST
/api/projects/{id}/paths le verifica (absolute doar in folderele proiectului si fisierele lui; relative la folderul agentului,
apoi la celelalte; un nume / o coada care se potriveste unui singur fisier din lista; :linie ignorat), clic = POST /reveal
(fisierul selectat in Finder / Explorer, un folder se deschide). Un fisier din lista de cod (raspunsul /paths are folder + file, web.codeRef)
se deschide in explorer-ul de cod la linia din cale (Checkout.tsx:42 selectata si centrata; openCodeExplorer start / goTo);
Cmd/Ctrl+clic ramane Show in Finder; folderele si fisierele din afara listei merg tot in Finder. Intervalele (:64-68) se recunosc si
se selecteaza. Caile se cauta si in proiectele legate, dupa cele ale proiectului (resolveIn, linkedFolders); un fisier de
acolo are "project" in raspuns si se deschide explorer-ul acelui proiect, cu agentii de aici pentru Ask (cale absoluta).
Gata (agentii cer servere MCP, spec in docs/superpowers/specs/2026-11-08-hobstack-agent-mcp-install-design.md): tool-ul MCP
install_mcp (toti agentii) face o cerere (mcp_requests, migrarea 036; max 5 deschise, un nume din Library = activarea lui);
o aproba MEREU utilizatorul in Needs you, si cu Full autonomy (comanda exacta, cheile optionale, Install / Decline; Install =
web.createMCP, acelasi drum ca Library > MCP > Add server, doar in proiectul cererii); agentul afla printr-o nota in coada.
Exceptie: un lider / o radacina intr-un run pornit dintr-un mesaj al utilizatorului din chat (requestOf, ca la create_recurring;
Full autonomy nu ajunge) instaleaza direct, daca serverul nu cere chei (team.SetMCPInstaller -> web.installForAgent, cu proba;
proba picata = team.MCPTestError, cererea merge totusi in Needs you; un nume din Library doar se activeaza). Elementul nou are
MadeBy = liderul si source_project_id = proiectul (pus dupa publicare); pagina item-ului arata "Made by <agent> in <proiect>".
Gata (Stop pe agent / task, fara Stop team): POST /api/agents/{id}/stop (butonul Stop din blocul "is working" din chat),
POST /api/tasks/{id}/stop|resume (meniul ⋯ de pe card si modala). team/stop.go: activeRun.userStop; la finalul run-ului oprit
task-ul ramane in Queued cu tasks.stopped (migrarea 037), "Stopped by you" pe card, Reconcile il sare (agentul trece la
urmatorul task); Resume, tragerea pe Queued sau intr-o etapa il reiau; SaveTask curata stopped cand task-ul iese din Queued.
Un task din coada inca nepornit poate fi oprit direct. Un run de chat oprit lasa randul "Stopped by the user." in chat.
Task-urile care asteapta un raspuns / o aprobare / sub-task-uri raman In progress, ca la Stop team.
Gata (semnare macOS Developer ID + notarizare, doar in GitHub Actions; ghid in docs/macos-signing.md): scripts/build-mac.sh
fara MACOS_SIGN_IDENTITY ramane ad-hoc (local nu se configureaza nimic); cu ea semneaza binarele din tar.gz, .app-ul si
.dmg-ul (hardened runtime, timestamp) si notarizarea e obligatorie (MACOS_NOTARY_APPLE_ID / _TEAM_ID / _PASSWORD, altfel
eroare): .dmg notarizat + staple, binarele trimise intr-un zip (tar.gz-urile neschimbate), la final spctl. Job-ul `mac`
importa certificatul (secretele MACOS_CERT_P12, MACOS_CERT_PASSWORD) intr-un keychain temporar cu `security`, doar daca
exista secretul; fara el build-ul e ad-hoc. Update-ul din aplicatie re-semneaza ad-hoc (fara carantina, Gatekeeper nu verifica).
Gata (Brainstorm, spec in docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md): tab-ul Brainstorm pe proiect (#/p/<pid>/brainstorm/<topic>,
static/js/brainstorm.js; subiectele apar ca niste canale). Tabelele brainstorm_* (migrarea 038, internal/store/brainstorm.go): topics, participants,
rounds (mesajul utilizatorului), cards (un card per agent per runda, status waiting / running / done / stopped / failed / skipped), files, sessions.
Fiecare participant raspunde la un mesaj cu un card: idee, wild sau intrebare cu 2-5 optiuni + Other (max 2 intrebari per agent pe runda), prin
tool-ul MCP brainstorm_reply (singurul tool al run-ului; daca nu-l cheama, textul final devine idee, primul rand fiind titlul). Run-urile sunt
doar citire, cu sesiune Claude separata per (subiect, agent) in brainstorm_sessions (stearsa la schimbarea contului). Reconcile porneste un card
doar cand agentul e liber (fara task Queued nestopat, fara note; pe pauza notele altor agenti nu-l blocheaza) si nu pe subiectele arhivate;
merge si cu echipa oprita (Stop team nu opreste run-urile de brainstorming), ca chat-ul; contul picat = card Failed + pauza, iar pana la Start team pornesc doar cardurile atinse de utilizator dupa eroare (Retry, Run now, mesaj nou; team.cardHold, doar in memorie); "Run now" trece inaintea cozii. Stop = card Stopped
cu Retry; agentii scosi sau stersi -> Skipped (un agent cu carduri se sterge doar ca istoric, deleted = 1); Recover pune cardurile running inapoi in waiting. Atasamentele subiectului stau in
projects/<pid>/brainstorm/<topic>/ (--add-dir). Iesiri: Pick; Save to Files (brainstorm-<tid>-<slug>.md in Files, suprascris prin fisier temporar + rename); Send to lead (mesaj de chat
al utilizatorului catre un lider, cu linkul "Topic: #/p/<pid>/brainstorm/<tid>"). Intrebarile nu apar in Needs you, doar ca insigna pe tab. API:
/api/projects/{id}/brainstorm, /api/brainstorm/{tid}..., /api/brainstorm/cards/{id}/{action}; eveniment SSE "brainstorm" {topicId} (0 = mai multe subiecte).
Gata (Brainstorm: combinare si tile-uri, spec in docs/superpowers/specs/2026-11-12-hobstack-brainstorm-combine-design.md):
ideile unei runde sunt tile-uri egale (4 / 2 / 1 pe rand, culoarea agentului sus, extras simplu din markdown); clic = modala
ideii (static/js/brainstorm-idea.js: text complet, Pick, Another idea, sagetile intre tile-urile randului, Esc). Doua idei
terminate (idee / wild, si cele combinate) se bifeaza si se combina din bara de jos ("N selected · Combine with <agent> ·
Clear · Combine", activ doar cu exact 2; implicit autorul primei bife): POST /api/brainstorm/{tid}/combine -> team.Combine
creeaza un card waiting cu sursele (migrarea 039: brainstorm_cards.source_a / source_b / edited), in runda celei mai noi surse;
run-ul (prompt.BrainstormCombineTurn) e fara sesiune si fara intrebari (brainstorm_reply doar idea / wild). Cardul apare in
randul "Combined" de sub runda, cu "Combined from: A + B" (link: deruleaza la sursa); sursele au eticheta "Merged" (store.MergedSources
la citire, doar cat exista un combinat terminat sau in lucru). Edit in modala pe ideea combinata (team.EditCombined, POST
cards/{id}/edit) pastreaza textul utilizatorului si pune "Edited"; nu porneste niciun run.
Gata (poze in README): board-ul (hero, sub descriere) si sectiunea "## Screenshots" (task, team, chat, projects) din
docs/images/*.png. Pozele vin de pe landing page (hobstack-landing/app/src/assets/hs-*.png), micsorate cu sips la 1600 px
latime (~1.6 MB toate); sunt capturi de design cu date demo ("Meridian Auto"), nu din aplicatia reala.
Gata (fereastra proprie pe macOS, spec in docs/superpowers/specs/2026-11-18-hobstack-app-window-design.md): HobStack se
deschide implicit intr-un NSWindow cu WKWebView (cmd/hobstack/window_darwin.go, Objective-C langa bara de meniu) pe UI-ul de
pe 127.0.0.1; window_other.go = browser (Linux). Preferinta "Open HobStack in"
(App window / Browser, Settings > App) si marimea / pozitia / zoom-ul in <date>/app.json (internal/appprefs, salvate cu
intarziere la mutare / redimensionare / zoom). main.openUI decide fereastra sau browserul; a doua pornire = POST
/api/app/show (versiune veche: browser); dupa update --show-window doar daca fereastra era deschisa (restartArgs). In fereastra:
iconita din Dock vine din Info.plist in HobStack.app, iar in afara bundle-ului (build local, tar.gz) din dockicon.png
(NSApp.applicationIconImage, hsSetDockIcon); meniurile HobStack / Edit / View (Back, Forward, zoom) / Window, confirm / alert / prompt ca foi, NSOpenPanel la input file,
alte origini si target=_blank in browserul de sistem; inchisa se ascunde (pagina ramane), iese din Dock; clic pe Dock o
redeschide; Quit din Dock / logout = oprire curata (NSTerminateLater). UI-ul stie de fereastra prin window.hobstackApp: a[download]
merge prin POST /api/app/download (serverul isi cheama handler-ul, ~/Downloads, "nume (2).ext") + /api/app/reveal.
Gata (fereastra proprie pe Windows, plan in docs/superpowers/plans/2026-11-19-hobstack-app-window-windows.md): fereastra
Win32 + WebView2 prin github.com/wailsapp/go-webview2 (Go pur, release-ul ramane CGO_ENABLED=0; cmd/hobstack/window_windows.go),
pe un fir al ei (LockOSThread, COM STA, DPI per monitor), datele WebView2 in <date>/webview2. Fara WebView2 Runtime
(webviewloader) = browser si motivul in Settings. X / Alt+F4 / Ctrl+W ascund fereastra, Ctrl+, = Settings; restul
scurtaturilor sunt ale WebView2. Linkurile externe, target=_blank, window.open si titlul trec prin window_shim.js (injectat,
mesaje JSON catre Go, verificate de parseBridge in window_logic.go: http/https catre alta origine, fisierele /api/ deschise
cu target=_blank si mailto, re-escapate; doar in pagina principala, dupa handler-ele paginii). WebView2 care nu porneste
(eroare / 20 s) = inca o incercare dupa 2 s, apoi browser pana la repornire; biblioteca face os.Exit dupa callback-ul de
eroare, deci onError inchide fereastra si ramane in bucla de mesaje. Inainte de restart-ul dupa update closeWindow inchide
controller-ul (vtable Close) ca procesul nou sa gaseasca <date>/webview2 liber. WM_DPICHANGED = RasterizationScale;
ascunsa / minimizata = PutIsVisible(false). WEBVIEW2_* puse de biblioteca se scot din mediu (agentii nu le mostenesc).
A doua pornire cheama AllowSetForegroundWindow inainte de /api/app/show. Netestat inca pe o masina Windows reala.
Gata (notificari de sistem, spec in docs/superpowers/specs/2026-11-19-hobstack-notifications-design.md): pachetul
internal/notify (Watcher, doar logica): "<Proiect> finished" / "is waiting for you" cand un proiect care a rulat macar un run
pe task sta oprit 60 s (pauza = oprit; un run nou anuleaza), "<Proiect> needs you" pentru elementele noi din Needs you (cheie
stabila per card, adunate 10 s; "waiting" nu mai vine daca "needs you" a plecat chiar atunci). La pornire ce exista e "vazut".
web.NotifySnapshots (aceleasi surse ca "N need you", randul scurt per card), Viewing (POST /api/app/viewing din viewing.js:
proiectul deschis + focus, expira la 45 s; atunci nu se trimite nimic). Comutatoare: Settings > App (app.json notifyDone /
notifyNeeds, PUT /api/app/notify) si per proiect in Instructions (projects.notify, migrarea 040, PUT /api/projects/{id}/notify).
cmd/hobstack/notify_loop.go la 5 s (fiecare notificare in log); macOS: UNUserNotificationCenter in HobStack.app (clic =
proiectul), altfel osascript fara clic; Windows: balonul iconitei (NIF_INFO, clic NIN_BALLOONUSERCLICK); Linux: notify-send
(--action --wait, fara pe versiunile vechi). Clic = openUI pe url#/p/<id>; fereastra deja deschisa trece pe hash (windowHash).
UNUserNotificationCenter si balonul Windows netestate inca (verificat pe macOS doar drumul osascript).
Gata (tab-uri de proiecte, spec in docs/superpowers/specs/2026-11-19-hobstack-project-tabs-design.md): project-tabs.js,
un rand sub bara de sus (ui.topbar -> tabStrip, body.has-ptabs = --topbar-h 104px) pe toate paginile. Proiectul deschis intra
singur la coada (max 8, pleaca cel mai vechi care nu e curent); x / clic cu rotita inchide (tab-ul curent -> vecinul); fiecare
tab tine minte ultima adresa din proiect; Cmd/Ctrl+1..9; initiala colorata, punct teal (Running) si numar amber (needsCount),
recitite la 15 s. localStorage "hobstack-tabs" / "hobstack-tab-routes" / "hobstack-tabs-off" (Settings > App "Project tabs").
Trecerea intre pagini (app.js route): pagina noua se deseneaza ascunsa (.view-pending, absolut peste #view) cat cea veche
ramane pe ecran estompata (.view-leaving, doar sub bara de sus: .ws-body pe proiect); cand r.view se termina (sau dupa 2,5 s)
cea veche pleaca, scroll sus si fade de opacitate (fara transform: ar muta elementele fixe). Bara subtire .route-progress
apare dupa 120 ms. Totul oprit cu prefers-reduced-motion.
Gata (lista de task-uri usoara): GET /api/projects/{id} trimite task-urile fara description / result / feedback (board-ul
nu le arata; modala ia task-ul intreg din /api/tasks/{id}); un proiect cu 475 de task-uri Done: 2,3 MB -> ~0,37 MB. Done
ramane paginat in pagina ("Show N more"); paginarea pe server (grupuri pe fire, cautare) doar daca mai e nevoie.
Gata (Finder in fata): pe macOS folderele / fisierele deschise din HobStack (link-urile din chat, Show in Finder) trec
prin opener.Native = cmd/hobstack/finder_darwin.go: NSWorkspace (openURLs cu activates / activateFileViewerSelectingURLs)
dupa yieldActivationToApplication catre Finder (macOS 14+). Cu `open` din fundal Finder devenea activ, dar fereastra lui
ramanea sub fereastra HobStack. Fara cgo / pe alte sisteme: comenzile de sistem, ca inainte.
Gata (fereastra Windows la scala DPI): totul aparea mic pe 125% / 150% fiindca go-webview2 v1.0.23
(ICoreWebView2Controller3.PutRasterizationScale) trimite un pointer in loc de double, iar Embed opreste detectarea
scalei (raw pixels), deci pagina ramanea la 1.0. window_windows.go putRasterScale apeleaza direct vtbl-ul cu
math.Float64bits (ca PutZoomFactor; corect doar pe amd64, singurul build Windows), la pornire si la WM_DPICHANGED,
cu log la eroare; scaleFromDPI (window_logic.go, testat) = DPI / 96. GetRasterizationScale din biblioteca e corect (out pointer).
Gata (Library defaults, spec in docs/superpowers/specs/2026-11-25-hobstack-library-defaults-design.md): "Default for all
projects" pe un element publicat (library_items.is_default, migrarea 041): intra in toate proiectele pe ultima versiune.
store.EffectiveInstalls = randurile proiectului + instalari virtuale (FromDefault) pentru default-urile published fara rand;
EffectiveSecrets = cheile globale (library_default_secrets, fallback pentru orice proiect care are elementul) suprascrise de
valorile proiectului. Build / inputsHash, recordLibraryUses, install_mcp si pagina Library din proiect le folosesc. Oprirea in
proiect = rand enabled 0 (DisableInstall); pornirea flag-ului sterge randurile pornite (trec pe default), opririle raman;
InstallWithSecrets pe un default sterge randul (toate drumurile de instalare repornesc default-ul); Install (Publish, proiectul
sursa) nu mai reporneste un rand oprit si nu face nimic pe un default. install_mcp pe un default oprit = cerere in Needs you.
PUT /api/library/{id}/default {default?, secrets?, clear?} (la pornire: SkillAvailable in proiectele care il primesc);
itemView.defaultSecretsSet / offIn, projectLibraryView.fromDefault, secretView.global. UI: comutatorul si "Global keys" pe
pagina item-ului (scoaterea flag-ului cere confirmare), eticheta Default in liste si in Instructions > Library ("Latest vX", "global").
Gata (tab-uri in Instructions): pagina #/p/<id>/edit are tab-urile General (formularul) | Skills | MCP servers | Tools
(Tools doar cand proiectul are tool-uri), cu numarul celor pornite; ?tab=skills|mcp|tools in adresa (schimbat prin
replaceState, panourile raman in pagina, deci campurile nesalvate din General nu se pierd). libraryInstalls(pid, kind, onRows).
Gata (skill-uri incarcate mereu): un skill se incarca altfel doar cand descrierea lui se potriveste (verificat: cele 3 default-uri
nu fusesera chemate deloc). "Always load": flag-ul global library_items.always_load (pe pagina skill-ului, sub Default for all projects;
PUT /api/library/{id}/default {alwaysLoad}) si alegerea proiectului library_always (migrarea 042; Instructions > Skills, "global" /
Reset; PUT /api/projects/{id}/library/{item}/always {on: true|false|null}, null = urmeaza flag-ul). store.AlwaysLoadIn decide;
library.Build pune in tura linia AlwaysLoadLine ("load each of these with the Skill tool, unless it is already loaded in this
conversation": intr-o sesiune reluata nu se reincarca). Doar skill-urile pornite in proiect. Verificat cu claude 2.1.332: cheama Skill primul.
Gata (memoria proiectului, spec in docs/superpowers/specs/2026-11-27-hobstack-project-memory-design.md): fapte si
decizii cu cheie (area.topic), rezumat de un rand (max 140), text optional (max 4000), autor, task si istoric
(project_memory / project_memory_versions, migrarea 043; store/memory.go, max 200 active per proiect). Tool-urile MCP
remember / recall / search_memory / forget (team/memory.go) pentru toti agentii, si in chat; nu la draft, wizard, brainstorming.
Indexul (prompt.MemoryIndex: blocate, apoi recente; max 40 randuri / 3000 caractere, "N more") intra in tura langa liniile
Library, nu in system prompt (sesiunile raman); brainstorming-ul il vede fara tool-uri. Regula howMemory in system prompt.
O intrare blocata de utilizator nu poate fi schimbata / stearsa de agenti (eroare care ii spune sa-l anunte); o scriere pe o
cheie stearsa o reinvie neblocata, iar Restore / Undo pastreaza blocarea. API /api/projects/{id}/memory, /api/memory/{id}...
(409 pe cheie existenta); tab-ul Memory (memory.js, #/p/<pid>/memory/<id>), evenimentul SSE "memory". Lista activa are inIndex
(prompt.MemoryIndexShown, aceleasi limite ca indexul); cand nu incap toate, tab-ul arata avertismentul "The memory index is
full" si eticheta "Not in turn" pe intrarile ramase afara. Verificat cu claude
2.1.332: liderul a salvat singur o decizie din chat, iar o sesiune noua a raspuns din index.
Gata (nume amuzante pentru agenti noi): static/js/agent-names.js (AGENT_NAMES, 159 de nume din docs/ideas/agent-names.csv,
max 40 caractere, fara "You"; randomAgentName(taken, avoid) alege unul liber, altfel "New agent N"). Pagina Agent nou vine cu
numele propus si zarul 🎲 din camp (alt nume; nu conteaza ca atins, deci draft-ul AI il poate inlocui); agentul nou de pe canvas ia si el un nume din lista.
Gata (contextul agentilor, spec in docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md): migrarea 044,
projects.task_sessions + context_limit (Instructions > General "Agent sessions": sesiune Claude noua pe task, auto-clear peste N
tokeni, 0 = oprit). Tabelul task_sessions (task, agent -> sesiune; store/task_sessions.go) si team.sessionFor (sessions.go): run
fara task sau setare oprita = sesiunea agentului; sesiune existenta pe task = reluata; task inceput inainte de setare (are run-uri
terminate, nimeni fara sesiune pe el) = sesiunea agentului o data, cu --fork-session; altfel sesiune noua; niciodata sesiunea altui
agent. messages.task_id (tot in migrarea 044, store.Message.TaskID): raspunsurile la ask_user (q.TaskID), aprobarile care trezesc
agentul (wakeAgent: comenzi, Enable Shell, skill-uri) si nota de Reopen fara etapa (noteOnTask) tin de task; chat-ul, comentariile
si notificarile raman NULL. Cu sesiune pe task, run-ul pe task primeste doar notele lui (notesOf), notele fara task (si cele al
caror task nu mai e Queued / In progress la agent: chatNotes) pornesc intai un run de chat (task-ul ramane Queued), iar pe pauza
trezesc agentul doar mesajele utilizatorului fara task; fara setare, ca inainte. In startRunOpts, orice run pe task fara sesiune de
reluat primeste pe un task deja lucrat "Earlier attempt on this task" (raport si fisiere; feedback-ul e in TaskTurn), si cu setarea
oprita (sesiunea agentului se goleste si la prag); doar cu sesiune noua pe task: "Requested in chat:" (mesajul din pasul
"requested", max 1500) primul, apoi "Earlier work in this thread" (PriorBlock). start_task cere o descriere de sine statatoare (task-ul
poate porni pe sesiune noua, fara conversatie); NotifyTurn are "Parent task T-N". runs.context_tokens / context_window (runner) si agents.context_tokens / context_window / handover_due;
UI: contorul "Context 182K / 1M" in chat (fmtTokens) si "Context" in modala de task. Peste limita, handover_due: o tura
HandoverTurn (agentul isi salveaza lectiile / planul cu remember, expires_in_days pentru ce e temporar), apoi
store.ClearAgentSession (ca New chat) si nota "Session cleared at <N> tokens..." (fara "lessons saved" daca predarea n-a ajuns
la done); cu pragul oprit intre timp, handover_due doar se sterge. Contextul ignora mesajele assistant cu usage 0. Cheile lessons.<agent>. (prompt.LessonsPrefix, din
feedback) apar primele in indexul memoriei agentului. Memoria are TTL: ttl_days / expires_at (MaxMemoryTTLDays 90), remember cu
expires_in_days, reinnoit la recall, sweep la fiecare minut (team.expireMemory) = forget de catre HobStack cu motivul "expired";
recall pe o cheie expirata spune "expired on <data>". Stats: carduri "Sent back" (task-urile Done din perioada trimise inapoi, %)
si "Avg context" (medie runs.context_tokens pe task / in chat), in StatsTotals (SentBackPct, AvgContextTask, AvgContextChat).
Gata (skill-uri din chat, spec in docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md): in chat-ul cu un agent,
`/` ca prim caracter deschide lista skill-urilor pornite in proiect (GET /api/projects/{id}/skills, din library.Build.Skills:
exact ce intra in plugin; tinuta 30 s in workspace.js). Alegerea scrie "/<nume> ". La pornirea run-ului, team.requestedSkills
cauta "/<nume>" (si /hobstack-library:<nume>) la inceputul mesajelor scrise de utilizator (runOpts.Asks = team.userAsks din notele
run-ului; notele agentilor nu cer skill-uri; cu sesiune noua pe task si cererea din chat care a pornit task-ul) si
adauga library.RequestedLine (incarca skill-ul cu Skill si urmeaza-l pentru acel mesaj); un /x necunoscut ramane text. mentions.js
are un picker comun (attachPicker) pentru @ si / (attachSkills, slashAt, filterSkills: incepe cu, apoi contine).
Urmeaza (sub-proiecte separate, fiecare cu spec + plan):
2. Librarie de agenti refolositi intre proiecte, template-uri de echipa
3. Aprobari live (--permission-prompt-tool), feed global "Live activity"
4. Runs & logs, Settings
Dupa: service install, goreleaser, git worktrees.
Idei salvate (fara spec): chat general pe orice pagina, care propune modificari cu Apply/Undo (docs/ideas/2026-10-07-general-assistant.md);
admin self-hosted al companiei, doar limite si setari, fara comenzi pe masini (docs/ideas/2026-10-07-company-admin.md);
plugin JetBrains subtire (UI-ul web in JCEF + deschis fisiere/diff-uri in IDE) (docs/ideas/2026-10-07-jetbrains-plugin.md).
Modul Turbo: clone ale unui agent pe task-uri in paralel, fiecare in worktree-ul lui git, merge la Done
(docs/ideas/2026-11-18-turbo-mode.md).

## Conventii
- `go vet ./...` si `go build -race` trebuie sa treaca.
- JS-ul din static/ se verifica ca modul: copiaza fisierul ca .mjs si ruleaza `node --check` (pe .js nu prinde erorile de sintaxa).
- Verifica cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` si `GOOS=windows go build ./cmd/hobstack`.
- Tot ce vede utilizatorul (UI, mesaje, erori) si prompturile pentru agenti sunt in engleza. Comentariile din cod raman in romana.
