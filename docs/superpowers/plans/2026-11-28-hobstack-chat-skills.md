# Skill-uri din chat cu "/" — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** In chat-ul cu un agent, `/` la inceputul mesajului deschide lista skill-urilor proiectului; un mesaj care incepe cu `/<skill>` face run-ul sa incarce acel skill.

**Architecture:** `library.Build` intoarce si skill-urile puse in pluginul proiectului (`Build.Skills`). La pornirea run-ului (`team.startRunOpts`), randurile `- User: /<nume>` din tura sunt potrivite cu `Build.Skills` si se adauga o linie de incarcare explicita (ca "Always load"). UI: `GET /api/projects/{id}/skills` (din acelasi `Build`) si un picker comun in mentions.js, folosit de `@` si de `/`.

**Tech Stack:** Go (stdlib, regexp), JS vanilla (module ES), SQLite prin store-ul existent.

**Spec:** docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md

## Global Constraints

- Linia din tura, exact: `The user asked for these skills in their message: <lista>. Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message.` — `<lista>` = `hobstack-library:<nume>` despartite de `, `, in ordinea primei aparitii, fara dubluri.
- Recunoscut doar la inceputul unui mesaj al utilizatorului: rand de tura care incepe cu `- User: /` (formatul din `prompt.bullets` peste `team.texts`: `"- " + "User: " + text`); numele = textul pana la primul spatiu / sfarsit de rand; acceptat si `hobstack-library:<nume>`. Potrivire exacta (case-sensitive) cu numele din plugin.
- Un `/x` care nu e skill in plugin nu adauga nimic. Mesajul utilizatorului se salveaza si se afiseaza neschimbat.
- Textele UI: "No skills in this project", "No matching skill", aria-label "Project skills".
- Lista se deschide doar cand `/` e primul caracter al textului si cursorul e inca in primul cuvant.
- Cod: comentarii in romana; tot ce vede utilizatorul si prompturile in engleza.
- Trebuie sa treaca: `go vet ./...`, `go test ./...`, `go build -race ./cmd/hobstack`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack`, `node --check` pe fiecare JS schimbat copiat ca .mjs.

## Review Focus

1. Mesaj din chat transmis prin sef ("User -> Atlas: /x ...") nu trebuie sa declanseze skill-ul la sef — doar randurile `- User: /` (testat in Task 1).
2. Build din cache (hash neschimbat) trebuie sa intoarca tot `Skills` (testat in Task 1).
3. Skill oprit in proiect (rand enabled 0, default oprit) nu apare nici in lista, nici in linia din tura (testat in Task 1).
4. Enter cu lista deschisa alege skill-ul, nu trimite mesajul; `@` continua sa mearga identic dupa refactor (verificat in Task 2 cu screenshot si test manual in pagina).
5. `/` in mijlocul textului (ex. o cale `src/x`) nu deschide lista (`slashAt` testat in Task 2).

---

### Task 1: Backend — skill-urile din Build, linia din tura, endpoint-ul

**Files:**
- Modify: `internal/library/library.go` (Build struct, bucla din Build, functie noua langa `AlwaysLoadLine`)
- Create: `internal/team/skill_requests.go`, `internal/team/skill_requests_test.go`
- Modify: `internal/team/run.go` (dupa blocul `libBuild.TurnLines`, ~linia 117)
- Modify: `internal/web/api_library.go` (handler nou), `internal/web/server.go` (ruta)
- Test: `internal/library/always_test.go` (sau un fisier nou `skills_test.go` in acelasi pachet), `internal/web/` test nou `chat_skills_test.go`

**Interfaces:**
- Produces:
  - `type SkillInfo struct { Name, Description string }` in library; `Build.Skills []SkillInfo` — skill-urile puse in plugin (acelasi `case store.KindSkill` care face `pluginItems++`), sortate dupa Name; completat si pe cache hit.
  - `func RequestedLine(skills []string) string` in library (skills = nume complete `hobstack-library:x`) — textul exact din Global Constraints.
  - `func requestedSkills(turn string, skills []library.SkillInfo) []string` in team — intoarce numele complete, ordinea primei aparitii, fara dubluri.
  - `GET /api/projects/{id}/skills` -> `200 [{"name":"x","description":"..."}]` (lista goala `[]`, nu null); 503 prin `libraryOK` fara Library; 404 pe proiect inexistent; eroarea Build -> `fail`.

- [ ] **Step 1: Teste care pica**

`internal/team/skill_requests_test.go`, `TestRequestedSkills`, tabel (turele ca in `NotifyTurn` / `TaskTurn`):
- `"Notifications:\n- User: /review check this"` cu skills `[review]` -> `["hobstack-library:review"]`
- `"Notifications:\n- User: /hobstack-library:review"` -> `["hobstack-library:review"]`
- `"Notifications:\n- User: /review a\n- User: /deploy\n- User: /review"` cu `[deploy, review]` -> `["hobstack-library:review","hobstack-library:deploy"]`
- `"Notifications:\n- User -> Atlas: /review x"` -> `nil` (nota trimisa sefului)
- `"Notifications:\n- User: /unknown x"` -> `nil`; `"- User: please /review"` -> `nil`; `"- User: /Review"` cu `[review]` -> `nil`
- un test care construieste tura cu `prompt.NotifyTurn(prompt.TurnContext{}, t.texts(...)-echivalent: []string{"User: /review x"}, "")` si verifica potrivirea, ca formatul sa ramana legat de `bullets`.

Library: `TestBuildSkills` — proiect cu doua skill-uri pornite si unul oprit (rand enabled 0): `Build.Skills` are cele doua, sortate, cu descrierea; al doilea `Build` (cache hit) intoarce aceleasi `Skills`. `TestRequestedLine`: `RequestedLine([]string{"hobstack-library:a","hobstack-library:b"})` == textul exact.

Web: `TestProjectSkills` — GET pe un proiect cu un skill pornit intoarce `[{"name":..., "description":...}]`; proiect fara skill-uri -> `[]`.

- [ ] **Step 2:** `go test ./internal/team/ ./internal/library/ ./internal/web/ -run 'RequestedSkills|BuildSkills|RequestedLine|ProjectSkills'` — FAIL (nedefinite).

- [ ] **Step 3: Implementare**
- library: `SkillInfo`, `Build.Skills` (append in `case store.KindSkill`, dupa verificarea folderului versiunii; sortare dupa Name la final), `RequestedLine`.
- team: `requestedSkills` cu regex multiline `(?m)^- User: /(\S+)`; in `run.go`, dupa liniile Library: `if names := requestedSkills(turn, libBuild.Skills); len(names) > 0 { turn += "\n\n" + library.RequestedLine(names) }`. Potrivirea se face pe tura dinainte de blocurile adaugate de HobStack (calculeaz-o pe `o.Turn` / tura de la inceputul functiei, nu dupa ce s-au lipit FilesBlock / memoria).
- web: `projectSkills` (`libraryOK`, `pathID`, `GetProject`, `s.lib.Build(pid)`, `writeJSON` cu `[]` cand e gol), ruta `GET /api/projects/{id}/skills` langa celelalte `/api/projects/{id}/library`.

- [ ] **Step 4:** testele de la Step 2 PASS; apoi `go vet ./... && go test ./...`.

- [ ] **Step 5: Commit** `feat: chat "/" skill requests (backend)`

---

### Task 2: UI — picker comun, lista `/` in chat, documentatie

**Files:**
- Modify: `internal/web/static/js/mentions.js` (picker comun + `slashAt` + `attachSkills`)
- Modify: `internal/web/static/js/workspace.js` (~linia 268, langa `attachMentions`)
- Modify: `internal/web/static/app.css` (doar daca descrierea skill-ului cere un stil; refoloseste `.mention-*`)
- Modify: `CLAUDE.md` (paragraf "Gata (skill-uri din chat ...)" inainte de "Urmeaza"), spec-ul (Stare: implementat)

**Interfaces:**
- Consumes: `GET /api/projects/{id}/skills` din Task 1.
- Produces (mentions.js):
  - `export function slashAt(text, caret)` -> `{ start: 0, query }` cand `text` incepe cu `/` si `caret` e in primul cuvant (`/^\/(\S*)$/` pe `text.slice(0, caret)`), altfel `null`.
  - `attachPicker(input, anchor, { find, search, insert, row, empty, label, idPrefix })` — logica comuna (lista, sageti, Enter/Tab cu `stopImmediatePropagation`, Esc, debounce 120 ms, `seq`, blur). `attachMentions(input, anchor, search)` ramane cu aceeasi semnatura si acelasi comportament, construit pe picker.
  - `export function attachSkills(input, anchor, load)` — `load()` -> Promise<[{name, description}]>; filtrare locala (fara litere mari: incepe cu, apoi contine); insert `"/" + name + " "` in locul tokenului; rand: numele + descrierea (`.mention-name` / `.mention-dir`); gol: "No skills in this project" fara query, "No matching skill" cu query. ID-urile randurilor distincte de cele ale lui `@` (doua liste in acelasi composer).

- [ ] **Step 1: Test** pentru `slashAt` cu node (fisier temporar in scratchpad care importa mentions.js copiat ca .mjs, sau un test in stilul celor existente daca proiectul are teste JS — verifica intai): `slashAt("/", 1)` -> `{start:0, query:""}`; `slashAt("/rev", 4)` -> query `"rev"`; `slashAt("/rev x", 6)` -> `null`; `slashAt("see src/x", 9)` -> `null`; `slashAt(" /a", 3)` -> `null`.

- [ ] **Step 2: Implementare** picker comun + `attachSkills`; in workspace.js: `attachSkills(input, composerEl, () => cached())`, unde lista e ceruta la deschidere si tinuta 30 s (reincarcata la evenimentul SSE `library`, daca exista unul pe proiect; altfel doar TTL-ul).

- [ ] **Step 3: Verificare**
- `node --check` pe mentions.js si workspace.js copiate ca .mjs.
- In aplicatie (build local pe alt port sau instanta de dev, NU restart la instanta utilizatorului cat ruleaza `claude -p`): proiect cu cel putin un skill pornit; `/` in chat arata lista; Enter alege si scrie `/nume `; Enter din nou trimite; `@` merge ca inainte; `src/x` in mijlocul textului nu deschide nimic. Screenshot cu Chrome headless (CDP) al listei deschise.
- `go vet ./... && go test ./...`.

- [ ] **Step 4: Documentatie** — paragraf in CLAUDE.md: "Gata (skill-uri din chat, spec in docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md): ..." (endpoint, Build.Skills, linia din tura, picker comun). Spec: "Stare: implementat".

- [ ] **Step 5: Commit** `feat: "/" skill picker in agent chat`
