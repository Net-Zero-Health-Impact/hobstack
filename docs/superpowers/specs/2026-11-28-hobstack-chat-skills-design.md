# Skill-uri din chat cu "/" (design scurt)

Data: 2026-11-28. Stare: implementat.

## De ce
Utilizatorul vrea sa cheme explicit un skill al proiectului dintr-un mesaj catre un agent, fara sa spere ca agentul
il alege singur dupa descriere. Ca la `@` pentru fisiere: `/` la inceputul mesajului deschide lista.

## Ce face
- In chat-ul cu un agent, `/` ca prim caracter al mesajului deschide lista skill-urilor pornite in proiect
  (Library: instalate si pornite + "Default for all projects" neoprite), cu numele si descrierea. Filtrare dupa
  textul de dupa `/` (incepe cu, apoi contine; fara litere mari). Sageti / Enter / Tab aleg, Esc inchide, ca la `@`.
- Alegerea scrie `/<nume> ` la inceputul mesajului; utilizatorul scrie apoi cererea.
- Mesajul ramane salvat si afisat exact cum l-a scris utilizatorul.
- La pornirea run-ului, HobStack se uita la mesajele scrise de utilizator care intra in tura (nu la notele agentilor)
  si, pentru fiecare care incepe cu `/<nume>` unde numele e skill in pluginul proiectului, adauga in tura linia
  (cu sesiune noua pe task, conteaza si mesajul din chat care a pornit task-ul, "Requested in chat"):
  `The user asked for these skills in their message: <hobstack-library:nume, ...>. Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message.`
  Acceptat si numele complet `/hobstack-library:<nume>`.
- Un `/x` care nu e skill pornit in proiect nu adauga nimic: textul ajunge la agent ca orice mesaj.
- Lista goala: "No skills in this project" (cu filtru: "No matching skill").

## Non-scopuri
- Fara skill-urile Claude Code / ale utilizatorului (`~/.claude`): in run-urile HobStack sunt refuzate.
- Doar chat-ul agentului. Comentariile pe task si New task: mai tarziu, daca e nevoie.
- Nu ne bazam pe interpretarea nativa a lui `claude -p "/skill"` (neverificata); cererea explicita in tura e
  acelasi mecanism ca "Always load" (verificat cu claude 2.1.332).

## Abordari
1. **Cerere explicita in tura (aleasa):** HobStack recunoaste `/nume` si adauga linia de incarcare. Merge sigur,
   ca "Always load"; textul utilizatorului ramane neatins.
2. Textul trimis neschimbat, lasat pe seama CLI-ului: nesigur in `-p` si cu numele prefixat de plugin.
3. Chip separat in composer (skill ales ca atasament, nu text): mai mult UI, fara castig fata de `/nume` in text.

## Lasat implementatorului
- Endpoint mic `GET /api/projects/{id}/skills` -> `[{name, description}]` (doar skill-urile pornite, sortate dupa nume),
  in loc de `/library` (care aduce versiuni si secrete).
- Lista din composer refoloseste mentions.js (picker comun pentru `@` si `/`), fara cod duplicat.
