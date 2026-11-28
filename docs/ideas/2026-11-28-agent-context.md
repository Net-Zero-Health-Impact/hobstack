# Idee: contextul agentilor (sesiune noua pe task, contor de context, auto-clear)

Stare: implementat (spec: docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md). Discutata pe 2026-11-28.

## Ce vrea utilizatorul
Sa vada ce context are fiecare agent in sesiunea lui si sa nu consume tokeni pe istoric de care nu mai e nevoie.
Eventual o setare pe proiect: auto clear (ca "New chat") dupa X tokeni.

## Ce am gasit (2026-11-28)
- Un agent are o singura sesiune Claude (agents.session_id), folosita si de chat si de TOATE task-urile
  (team/run.go: sessionID, sessionHash := a.SessionID, a.PromptHash). Fiecare task nou se pune peste tot istoricul.
- Forge (opus, fereastra 1M) lucra task-uri cu 650-690K tokeni de context; run-ul pe T-2072: 20 de ture, 135M
  tokeni cititi din cache, $48.7 (pret de lista). Atlas ~265K.
- Contextul nu e salvat nicaieri. runs.tokens = suma tuturor turelor din run, nu marimea sesiunii.
  Marimea reala: usage de pe ULTIMUL mesaj "assistant" (input + cache_creation + cache_read);
  result.modelUsage.<model>.contextWindow da fereastra (ex. 1000000).
- Claude compacteaza singur (compact_boundary in loguri), dar abia aproape de fereastra (1M), prea tarziu pentru cost.
- Medie 1.28 run-uri pe task; 1199 din 2076 task-uri sunt intr-un fir (follow-up, thread_id != id).
- Memoria proiectului (project_memory) e noua: 5 intrari in total. Tine decizii / conventii, nu "ce am facut pe T-N".

## Ce s-ar pierde cu sesiune noua pe task
1. Follow-up-urile: azi agentul isi aminteste task-ul precedent doar pentru ca e aceeasi sesiune; prompt.TaskTurn
   nu pune raportul task-ului precedent (doar fisierele firului / parintelui).
2. Codul deja citit: se reciteste (~20-50K pe task), mult sub ~680K recititi la fiecare tura acum.
3. Ce s-a vorbit in chat si n-a ajuns in brief sau in memorie (start_task din chat: brief-ul il scrie agentul care
   a avut conversatia, deci in mare se acopera).

## Forma propusa
- Sesiune noua pe task: toate run-urile aceluiasi task (Send back, raspunsuri, Resume) raman in sesiunea task-ului;
  chat-ul isi pastreaza sesiunea lui. Probabil o sesiune per (task, agent), ca brainstorm_sessions.
- La un task care continua altul (continues / thread_id / parinte): tura primeste raportul task-ului precedent,
  lista fisierelor modificate si deciziile luate.
- Contor de context vizibil: in chat (si pe agent / run), din usage-ul ultimului mesaj assistant si contextWindow;
  salvat pe run (ex. runs.context_tokens) si pe sesiunea curenta.
- Auto-clear pe proiect pentru chat: prag in tokeni (ex. 200K); peste el, urmatorul mesaj porneste sesiune noua
  (ca New chat, cu nota in chat). Pe task-uri pragul aproape nu mai trebuie.

## Castig estimat
Pornind de la ~30-60K in loc de ~680K, un run ca cel de $48.7 ar costa probabil de 5-10 ori mai putin; calitatea
probabil mai buna (fara sute de mii de tokeni de istoric fara legatura).

## De decis
- Sesiune noua pe task pentru toti agentii sau comutator pe proiect / agent?
- Pragul implicit de auto-clear si daca e per proiect sau global (Settings).
- Unde se vede contorul: chat, sertarul agentului, Stats.
