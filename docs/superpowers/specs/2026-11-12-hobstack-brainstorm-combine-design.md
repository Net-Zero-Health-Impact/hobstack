# Brainstorm: combined ideas and new cards

Date: 2026-11-12. Status: design approved in discussion, to be planned. It starts from Brainstorm (v1.0.10,
docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md).

## Why

Two things came out after the first use:

1. Two agents often come with ideas that go well together (for example "the host is one of the players" and "asynchronous sessions").
   The user wants to combine them into a single idea, without rewriting them from scratch.
2. The idea cards "look awful": today each card shows all the text in markdown, so in the same round they have very different
   heights and the rounds become a wall of text. It is hard to see at a glance what ideas there are.

## Goals

- The cards of a round can be read at a glance (variant B from the sketches: equal tiles).
- Two ideas can be combined; an agent writes the combined idea, and the user can edit it.
- The originals stay in the thread, marked as combined.

## What it is not (non-goals)

- No more than two ideas are combined at once (the user asked for "two ideas into a single one"). A combined idea can
  be combined again with another.
- Questions are not combined, only finished ideas (idea / wild).
- Agents do not read each other in rounds; combining is the only place where an agent sees another's idea, and it sees it only
  because the user gave it.

## Anti-goal

A combined idea that is just the two texts pasted one under the other. The prompt asks for a single coherent idea, which keeps
what is good in each, resolves the conflicts between them and says what it left aside.

## What the user decided

- An agent combines; the user can edit the result afterwards.
- The originals stay visible, marked as combined.
- The card design: variant B from the sketches (.superpowers/brainstorm/46333-1794439036/content/cards-variants.html):
  tiles of the same height, the agent's color as a line on top, author + role, large title, 3 lines of the text, the status
  label at the bottom; wild ideas with a purple tint, questions teal with the answer buttons directly on the tile.
- A checkmark on the tile + a bar at the bottom "N selected · Combine with <agent> ▾ · Clear · Combine".

## Behavior

### The tiles (design B)

- A round = the user's message + a grid of tiles (4 per row on a wide screen, 2 on medium, 1 on a phone), all of the
  same height in a row.
- On the tile: the top line in the agent's color (ui.toneOf), avatar + name + role, the checkmark (only on finished ideas), the title
  (max 2 lines), the text cut to 3 lines (without heavy markdown: the plain text from the markdown), at the bottom the labels:
  Picked, Wild, Merged, Combined, Edited, or the status (Waiting, busy on T-42 / Thinking… / Stopped / Failed / Skipped).
- Wild: a background with a purple tint (a discreet gradient), without a dotted border. Open question: teal background, the options as
  small buttons on the tile + Other (opens a modal with a text field). Answered question: a normal tile with "You: <answer>".
- A waiting / running / failed card: a faded tile with the status and the fitting button (Run now / Stop / Retry) directly on the tile.
- A click on the tile (outside the checkmark and the buttons) opens the idea's modal: title, author, the full text in markdown,
  "Based on", and the actions Pick / Unpick, Another idea, Retry, Edit (only combined ideas). The left / right arrows
  go to the neighboring tile in the same round, Esc closes.
- The Picked area at the top stays, with the same tile style, smaller.

### Combining

1. The checkmark appears on finished ideas (kind idea / wild, status done), from any round of the topic, including the
   combined ones. With at least one checkmark the bottom bar appears (fixed at the bottom of the thread).
2. With exactly 2 checked, the Combine button is active; with 1 or more than 2 it is disabled, with the explanation "Select two ideas".
3. "Combine with <agent> ▾": by default the author of the first checked idea; the list = the topic's participants.
4. Combine creates a new "waiting" card for the chosen agent, with the two sources, and clears the checkmarks. It runs like any
   brainstorming card: when the agent is free, Run now goes before the queue, Stop / Retry likewise.
5. The run receives in the prompt the two complete ideas (title, author, text, based on) and the request to write a single idea
   (see Anti-goal). It still answers with brainstorm_reply; kind can only be idea or wild (a question is refused by the tool
   for this card, with a message telling it to propose).
6. The combined card appears in a separate "Combined" row, directly under the round that contains the newest of the two
   sources, with the label "Combined from: <title 1> + <title 2>" (the titles are links: they scroll to the tile and highlight it).
7. The two sources get the label "Merged" (a link to the combined idea). They can still be picked (Pick), combined
   again or opened. If the combined idea fails, is stopped or is combined again, the sources stay "Merged" only while
   a finished or running combined card made from them exists.
8. Edit on the combined idea (in the modal): title and text editable; Save keeps the user's text and puts the label
   "Edited". Basis stays the agent's. Edit does not start any run.
9. The combined idea goes into Save to Files and Send to lead like any picked idea, with the line "Combined from: ...".

### What the agent sees in later rounds

Combined ideas appear in the context like any idea (picked in full, unpicked only the title), with "(combined from A + B)". The text
edited by the user replaces the agent's.

## Constraints

- Go + SQLite (new migration), embedded vanilla JS UI, live through SSE (the existing "brainstorm" event).
- Texts seen by the user and the prompts in English; code comments in Romanian.
- The existing theme (cool slate, Figtree, the tokens from app.css). Verification with headless Chrome screenshots (wide and phone).

## Decisions I made (verifiable by the user)

- Ideas from different rounds of the same topic can be combined.
- Only combined ideas can be edited (ordinary ideas stay as the agent wrote them).
- The idea's modal instead of the tile expanding in the row (the row stays equal).
- The agent chosen for combining must be a participant of the topic.
- Max 2 sources; a combined idea can be a source for another combination.

## Decisions at verification (also mine)

- The combine run has its own prompt (not BrainstormTurn with the round's message): the topic's name and description,
  the attachments, the topic's picked ideas (as context), the two complete sources and the combine request. Without
  "Another", without questions (QuestionsLeft = 0, brainstorm_reply refuses kind question on this card).
- The combine run does NOT resume the (topic, agent) session: it is a run without --resume, with no saved session (read-only,
  like the others). This way it does not fill the agent's session and does not depend on what it saw in the rounds.
- In the context of later rounds the sources stay as before (picked = in full, unpicked = title in "do not repeat");
  the combined idea appears in addition, with "(combined from A + B)". Nothing is hidden.
- Edit only on a combined card with status done. It does not touch the already saved file (the next Save to Files overwrites it).
  Combined cards have no "Another idea". Retry on a failed / stopped combined card keeps the sources.
- "Merged" is computed at read time from the sources of the combined cards with status done / waiting / running; it is not
  stored. The same pair can be combined several times; the order of the sources does not matter (A = the first checked).
  The sources of a combined idea that is itself a source stay Merged.
- The agent that combines must be a participant now (otherwise 400); removed later = Skipped, like any card.
- The "Combined" row is inserted right after the newer source's round (between rounds if a newer one exists); combined
  cards do not appear in their round's grid.

## Left to the builder

- The schema: for example brainstorm_cards with source_a / source_b (NULL on normal cards) and edited; the combined
  card's round_id = the newer source's round (NOT NULL stays valid). The exact names of the columns and endpoints.
- How the role colors and the tile's height cap are chosen.
- The length limits for editing (the same as brainstorm_reply).
