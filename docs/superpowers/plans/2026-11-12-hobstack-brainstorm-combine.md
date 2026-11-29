# Brainstorm: combined ideas and tiles — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The user combines two brainstorming ideas into one (written by an agent, editable afterwards), and the cards of a round become equal tiles, easy to read, with the details in a modal.

**Architecture:** The combined card is an ordinary `brainstorm_cards` row with two sources (`source_a`, `source_b`), placed in the round of the newer source; it runs through the same Reconcile / startRunOpts / brainstorm_reply, but with its own prompt, without a resumed session and without questions. "Merged" is computed at read time. The UI (brainstorm.js) draws the rounds as a grid of tiles, a "Combined" row after the newer source's round, a modal per idea and the combine bar.

**Tech Stack:** Go, SQLite (modernc), embedded vanilla JS, SSE.

**Spec:** docs/superpowers/specs/2026-11-12-hobstack-brainstorm-combine-design.md (extends docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md). The chosen sketch: .superpowers/brainstorm/46333-1794439036/content/cards-variants.html, variant B.

## Global Constraints

- `go vet ./...` and `go build -race ./...` pass; cross-compile `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` and `GOOS=windows go build ./cmd/hobstack`.
- JS: copy the file as .mjs and `node --check` (on .js it does not catch syntax errors).
- Everything the user sees and the prompts: English. Comments in the code: Romanian.
- The existing theme from internal/web/static/app.css (the tokens `--card`, `--line-2`, `--amber*`, `--teal*`, `--purple`, Figtree). No new dependencies.
- The idea text limits stay those of brainstorm_reply: title 1-120, text 1-4000 characters (also at Edit).
- Commits only local on the working branch; no push (push only to the `hobstack` remote, at the user's request).

## Review Focus

1. A deleted source / deleted agent / a source that is no longer a finished idea when Combine is pressed: 409 with a clear message, not an orphan card.
2. The combined card must not write or resume the (topic, agent) session: a combine run followed by a normal round resumes the old session untouched (test in Task 3).
3. brainstorm_reply with kind question on a combined card: refused with a message, the card stays running (the agent can still answer).
4. A "Combined" row between rounds when there are rounds newer than the sources; the combined card does not also appear in its round's grid (test in Task 4 on the JSON shape).
5. Tiles with a 120-character title / a 4000-character text / no text (waiting): the same height in a row, nothing leaves the tile (checked with a capture in Task 5).

---

### Task 1: Store — the sources, Edited, Merged

**Files:**
- Create: `internal/store/migrations/039_brainstorm_combine.sql`
- Modify: `internal/store/brainstorm.go`
- Test: `internal/store/brainstorm_test.go`

**Interfaces:**
- Produces:
  - `BrainstormCard.SourceA, SourceB *int64` (json `sourceA`, `sourceB`; nil on normal cards) and `Edited bool` (json `edited`).
  - `func (s *Store) EditCard(id int64, title, text string) error` — only a `done` card with non-null `source_a`; otherwise `ErrConflict`; sets `edited = 1`, `updated_at`.
  - `func MergedSources(cards []BrainstormCard) map[int64]int64` — source -> the id of the newest combined card with status done / waiting / running that uses it.
  - `func (c BrainstormCard) Combined() bool` — `c.SourceA != nil`.

- [ ] **Step 1: Migration 039**: `ALTER TABLE brainstorm_cards ADD COLUMN source_a INTEGER;` `source_b INTEGER;` `edited INTEGER NOT NULL DEFAULT 0;` (no FK: the sources stay as history; cards are not deleted individually).
- [ ] **Step 2: Failing tests**:
  - `TestAddCardWithSources`: AddCard with SourceA=&a, SourceB=&b -> GetCard returns the same pointers and `Combined()==true`; a card without sources returns nil/nil.
  - `TestEditCard`: on a done combined card -> title/text changed, `Edited==true`; on a waiting combined card -> `ErrConflict`; on a done normal card -> `ErrConflict`.
  - `TestMergedSources`: cards a,b (done), c=combined(a,b) done, d=combined(a,b) failed, e=combined(c,x) waiting -> map {a:c, b:c, c:e, x:e}; if c becomes failed -> a,b are missing from the map.
- [ ] **Step 3:** `go test ./internal/store -run 'AddCardWithSources|EditCard|MergedSources'` -> FAIL.
- [ ] **Step 4: Implementation**: the columns in `brainstormCardCols`, `scanCard` (with `nullPtr` on insert, like `follows_id`), `AddCard`, `EditCard` (UPDATE ... WHERE id=? AND status='done' AND source_a IS NOT NULL; 0 rows -> ErrConflict), `MergedSources` (pure; "newest" = larger id).
- [ ] **Step 5:** the tests pass, plus `go test ./internal/store`.
- [ ] **Step 6: Commit** `Brainstorm store: combined cards (sources, edited, merged)`.

### Task 2: Prompt — the combine turn and the label in the context

**Files:**
- Modify: `internal/prompt/brainstorm.go`
- Test: `internal/prompt/brainstorm_test.go`

**Interfaces:**
- Produces:
  - `BrainstormIdea.CombinedFrom string` — "A + B" (the sources' titles); `writeIdea` adds `(combined from A + B)` after the title when it is not empty.
  - `type BrainstormCombine struct { Topic, Description string; Files []FileRef; Picked []BrainstormIdea; A, B BrainstormIdea }`
  - `func BrainstormCombineTurn(c BrainstormCombine) string`

- [ ] **Step 1: Failing tests**:
  - `TestCombineTurn`: the result contains the topic name, the description, both complete ideas (title, author, text, `Basis:`), "one coherent idea", "what you left out", "Do not ask questions", "exactly one brainstorm_reply call"; it does NOT contain "Current message from the user" nor "different idea".
  - `TestWriteIdeaCombinedFrom`: a picked idea with CombinedFrom "Host + Async" appears as `- Title (combined from Host + Async) (Dan)`.
- [ ] **Step 2:** `go test ./internal/prompt -run 'CombineTurn|CombinedFrom'` -> FAIL.
- [ ] **Step 3: Implementation**: the same blocks as BrainstormTurn for the topic / attachments / Picked (extract them into a common helper if they repeat), then "Combine these two ideas into one:" with A and B (writeIdea with author), then the rules: "Write one coherent idea that keeps the best of both and resolves where they conflict; it is not the two texts one after the other.", "Say briefly in the text what you left out and why.", "Say in basis what you rely on.", "Use kind wild only if the combined idea is truly bold.", "Do not ask questions.", "Reply with exactly one brainstorm_reply call."
- [ ] **Step 4:** the tests pass, `go test ./internal/prompt`.
- [ ] **Step 5: Commit** `Brainstorm prompt: combine turn`.

### Task 3: Team — Combine, run without a session, Edit, rules

**Files:**
- Modify: `internal/team/brainstorm.go`, `internal/team/run.go`
- Test: `internal/team/brainstorm_test.go`

**Interfaces:**
- Consumes: Task 1 (`SourceA/SourceB`, `EditCard`, `Combined()`), Task 2 (`BrainstormCombineTurn`, `CombinedFrom`).
- Produces:
  - `func (t *Team) Combine(topicID, aID, bID, agentID int64) (store.BrainstormCard, error)`
  - `func (t *Team) EditCombined(cardID int64, title, text string) error`

- [ ] **Step 1: Failing tests** (in the style of the existing tests in the file, with the fake runner):
  - `TestCombineCreatesWaitingCard`: two done ideas from different rounds, a participating agent -> a waiting card with SourceA/SourceB, RoundID = the newer round, AgentID = the chosen agent.
  - `TestCombineRejects`: the same idea twice, a question, a waiting idea, cards from different topics, an archived topic -> `CardStateError`; an agent that is not a participant -> `BrainstormError`.
  - `TestCombineRunNoSession`: the topic has a saved session S for the agent; the combined card's run starts without `--resume` (Spec without a session), the turn comes from BrainstormCombineTurn, and after the end `BrainstormSession` is still S.
  - `TestCombineReplyNoQuestion`: brainstorm_reply with kind question on the combined card -> error "Do not ask questions; combine the two ideas.", the card stays running; with kind idea -> done.
  - `TestAnotherIdeaOnCombined`: AnotherIdea on a combined card -> `CardStateError`.
  - `TestEditCombined`: new title/text -> saved, Edited; empty title or >120, text >4000 -> `BrainstormError`; on a normal card -> `CardStateError`.
  - `TestContextShowsCombinedFrom`: a picked combined idea appears in the next normal turn with "(combined from <A> + <B>)"; the markdown (BrainstormMarkdown) and SendToLead have the line "Combined from: <A> + <B>".
- [ ] **Step 2:** `go test ./internal/team -run 'Combine|EditCombined|AnotherIdeaOnCombined|ContextShowsCombinedFrom'` -> FAIL.
- [ ] **Step 3: Implementation**:
  - `Combine`: under `t.work`, GetCard on both, both with TopicID == topicID, `isIdea` on both, different ids, topic not archived; the agent in `topic.Participants` and in ListAgents (not deleted); `AddCard` with RoundID = max(RoundID), SourceA = the first, SourceB = the second; emit "brainstorm" + Kick (like `cardAction`).
  - `brainstormTurn`: if `card.Combined()`, build `BrainstormCombine` (topic, attachments, Picked without the two sources, A/B with author) and return `BrainstormCombineTurn`. In the normal branch set `CombinedFrom` on the combined ideas (the sources' titles from `cards`).
  - `run.go`: for `card.Combined()` do not read `BrainstormSession` (empty sessionID -> no resume).
  - `finishCard`: read the card before `SetBrainstormSession` and skip the save for combined cards.
  - `BrainstormReply`: on a combined card, kind question -> the error above.
  - `AnotherIdea`: refuse combined cards ("Another idea does not work on a combined idea.").
  - `EditCombined`: trim, the limits (120 / 4000, both required), `cardAction(cardID, false, ...)` -> `EditCard`; ErrConflict -> `CardStateError("Only a finished combined idea can be edited.")`.
  - `BrainstormMarkdown` / `sendToLeadLocked`: for combined ideas add "Combined from: A + B".
- [ ] **Step 4:** the tests pass, `go test ./internal/team`, `go vet ./...`.
- [ ] **Step 5: Commit** `Brainstorm: combine two ideas into one`.

### Task 4: API — combine, edit, the topic's shape

**Files:**
- Modify: `internal/web/api_brainstorm.go`, `internal/web/server.go`
- Test: `internal/web/brainstorm_test.go`

**Interfaces:**
- Consumes: Task 3 (`Combine`, `EditCombined`), Task 1 (`MergedSources`).
- Produces (JSON for Tasks 5-6):
  - `POST /api/brainstorm/{id}/combine` body `{"a":<cardId>,"b":<cardId>,"agentId":<id>}` -> 201 with the card; errors through `fail` (BrainstormError 400, CardStateError 409, as now).
  - `POST /api/brainstorm/cards/{id}/edit` body `{"title":"","text":""}` -> 204.
  - `GET /api/brainstorm/{id}`: every `roundView` has `cards` (without the combined ones) and `combined` ([]cardView, always non-nil); `cardView` has `mergedInto` (*int64) and `combinedFrom` ([]{"id","title"}, empty on normal ones).

- [ ] **Step 1: Failing tests**:
  - `TestCombineEndpoint`: 201 and the card has sourceA/sourceB; a second request with a question -> 409; a non-participant agentId -> 400; `{id}` (the topic from the URL) different from the cards' topic -> 409.
  - `TestEditEndpoint`: 204 on a done combined card, 409 on a normal card.
  - `TestTopicCombinedShape`: after combining, the new source's round has the card in `combined`, not in `cards`; the sources have `mergedInto` = the combined card's id; the combined card has `combinedFrom` with both titles.
- [ ] **Step 2:** `go test ./internal/web -run 'CombineEndpoint|EditEndpoint|TopicCombinedShape'` -> FAIL.
- [ ] **Step 3: Implementation**: the new route in server.go next to the other brainstorm ones; handler `combineCards` (the topicID from the URL goes into `Combine`, which checks it); "edit" in the switch in `cardAction`; in `getTopic` compute `store.MergedSources(cards)` and the titles by id, and put the cards with `Combined()` in `combined`.
- [ ] **Step 4:** the tests pass, `go test ./internal/web`.
- [ ] **Step 5: Commit** `Brainstorm API: combine and edit`.

### Task 5: UI — tiles and the idea modal

**Files:**
- Modify: `internal/web/static/js/brainstorm.js` (`renderThread`, `card`, `cardBody`, `questionBody`, `renderPicked`), `internal/web/static/app.css` (the `.bs-*` block, ~line 1861-1946)
- Create (if brainstorm.js goes past ~700 lines): `internal/web/static/js/brainstorm-idea.js` with the modal

**Interfaces:**
- Consumes: the shape from Task 4 (`cards`, `combined`, `mergedInto`, `combinedFrom`, `edited`).
- Produces: `card(c)` returns the tile; `openIdea(c, siblings)` opens the modal (also used by Task 6).

- [ ] **Step 1: Tiles** (sketch B): `.bs-cards` grid `repeat(4, minmax(0,1fr))` when wide, 2 under ~1100px, 1 on a phone (the existing media query); all the tiles of a row the same height (grid `align-items: stretch`, no fixed height if the text is cut). Tile: `border-top: 3px solid` the agent's color (`ui.toneOf` / the avatar's color), a row with avatar + name + role, title (max 2 rows, `-webkit-line-clamp`), plain text (cleaned markdown: no `#`, `*`, ```` ``` ````) cut at 3 rows, at the bottom the labels Picked / Wild / Merged / Combined / Edited or the state. Wild: a discreet purple gradient (no dotted border). Open question: teal background, the options as small buttons on the tile + Other (opens the modal with a text field, as now). Waiting / running / stopped / failed / skipped: a faded tile with the state ("Waiting, busy on T-42", "Thinking…") and its button (Run now / Stop / Retry) directly on the tile.
- [ ] **Step 2: The idea modal**: a click on a tile (not on buttons / the checkbox) -> a modal with the author, title, the full text (md), "Based on", "Combined from: A + B" (a link: closes the modal, scrolls to the tile, highlights it for 1.5 s), and the actions Pick/Unpick, Another idea (not on combined ones), Retry, Edit (only combined done: title + textarea, Save / Cancel -> `POST cards/{id}/edit`). ←/→ go to the neighboring tile in the same row, Esc closes. It refreshes on the SSE event "brainstorm" if the card changed.
- [ ] **Step 3: Picked**: the top area stays, with small tiles (title + author), click = modal.
- [ ] **Step 4: Verification**: `node --check` on the .mjs copy; build + local start on another port with a test HOME/data (do NOT restart the user's instance if `pgrep -f "claude -p"` finds anything); a topic with 4 realistic-ish cards (one wild, an open question, one waiting, one with a 120 title and a long text) -> headless Chrome captures through CDP at 1440px and 390px; the tiles have the same height in a row and nothing leaves them.
- [ ] **Step 5: Commit** `Brainstorm UI: idea tiles and idea modal`.

### Task 6: UI — selection, the Combine bar, the Combined row; docs

**Files:**
- Modify: `internal/web/static/js/brainstorm.js`, `internal/web/static/app.css`, `CLAUDE.md` (only the new paragraph, see Step 4)

**Interfaces:**
- Consumes: Task 4 (endpoints, shape), Task 5 (`card`, `openIdea`).

- [ ] **Step 1: Selection**: a checkbox on the done idea/wild tiles (and done combined ones), in the top right corner; the selection state in memory (a Set of ids, kept on re-render, cleared when the topic changes and after Combine). The checkbox does not open the modal.
- [ ] **Step 2: The bottom bar** (sticky at the base of the thread, above the composer): appears with >=1 checked: "<N> selected · Combine with <agent select> · Clear · Combine". The select: the topic's participants, by default the author of the first checked one (if it is no longer a participant, the first participant). Combine active only with exactly 2, otherwise disabled with `title="Select two ideas"`. Combine -> `POST /api/brainstorm/{tid}/combine`; error -> a toast with the server's message.
- [ ] **Step 3: The Combined row**: after the round's grid, if `round.combined` is not empty: the label "Combined" + a grid of tiles; on the tile "Combined from: A + B" (a link as in the modal). The sources with `mergedInto` have the label "Merged" (click: scrolls to the combined card). A CDP capture at 1440px with a waiting combined card and a done (edited) one.
- [ ] **Step 4: CLAUDE.md**: add after the paragraph "Done (Brainstorm, ...)" a paragraph "Done (Brainstorm: combining and tiles, spec in docs/superpowers/specs/2026-11-12-hobstack-brainstorm-combine-design.md): ..." (migration 039 source_a/source_b/edited, Combine / EditCombined, run without a session and without questions, MergedSources at read time, the Combined row, tiles + modal). CAUTION: CLAUDE.md has uncommitted changes by someone else (the paragraph about the README): commit ONLY your own hunk (e.g. `git diff CLAUDE.md` -> a patch with only your hunk -> `git apply --cached`), leave the rest uncommitted. Do not touch README.md and docs/images/.
- [ ] **Step 5:** `go vet ./...`, `go build -race ./...`, `go test ./...`, cross-compile darwin/windows, `node --check` on the JS.
- [ ] **Step 6: Commit** `Brainstorm UI: combine ideas`.
