# Foreman: easy-to-give decisions on a task (questions with options, your steps, quick Accept / Send back)

Date: 2026-10-09
Status: implemented (2026-10-09).

## Goal

When a task waits for the user's decision (Review, the user decides), the agent's report mixes three things today
in free text: the Accept / Send back decision, hidden questions ("if you want X, it's a separate task") and steps that only the
user can do (variables in .env, a container restart, a seeder). The user answers by writing by hand.
The example that started the request: Luxury Motors - Dashboard, T-110.

Decisions made with the user:
- **Questions with options**: the agent sends them structured; in the modal there are buttons (radio / checkbox) plus "Other...".
- **Your steps as a checklist**: you check them off as you do them; the agent sees what you checked.
- **Easy Accept / Send back**: big buttons, quick reasons for Send back, plus an "Anything to add?" field.

Out of scope: structured questions during the work (`ask_user` stays), decisions on tasks that a
lead decides (here only when the user decides), saved question templates.

## 1. The agent (MCP)

`report_done` gets two new optional fields, next to `left_for_user` and `files`:

```
decisions: [ { question: string (1-300), options: [string (1-120)] (2-5), multi: bool (implicit false) } ]  max 5
user_steps: [ string (1-300) ]  max 10
```

- Validation in `internal/mcp/server.go`, like `validLeftForUser` / `validFiles`; a validation error refuses the whole call
  (the report does not run), with a clear message for the agent.
- The tool's answer adds `N decisions waiting for the user.` / `N steps left for the user.`.
- `user_steps` are saved in `task_todos` with `kind = 'step'` (see Data); `left_for_user` stays `kind = 'value'`.
  Both go into the box in the modal and into "Needs you" as today.
- Prompt (`internal/prompt/prompt.go`, next to `howLeftForUser`): when you have a question for the user at the end or steps
  that only they can do (configuration, restart, a seeder, a manual check), put them in `decisions` /
  `user_steps`, not in the report text. The options are short and mutually exclusive (or `multi: true`).

Decisions can be sent with any `report_done`, but the answering UI appears only when the task waits for the user's
decision (the same condition as today's Accept / Send back buttons: `UserDecides`). If a lead decides, the questions
reach them in the report note (text: `Decisions for the user: ...`), without UI.

## 2. Data (one new migration)

```
task_decisions
  id, task_id (FK tasks ON DELETE CASCADE), position, question, options (JSON []string), multi (0/1),
  asked_by TEXT (the agent's name), asked_at,
  answer (JSON []string, the choices), other TEXT (free answer), answered_at (NULL = no answer)
INDEX (task_id, position)

task_todos: ADD COLUMN kind TEXT NOT NULL DEFAULT 'value'   -- 'value' (left_for_user) | 'step' (user_steps)
```

A new `report_done` on the same task (after Send back) replaces the unanswered questions of the same agent; the ones
with an answer stay in the history. The migration number is chosen at implementation (the last one on main + 1) and checked at merge.

## 3. The modal (when the user decides)

The order in the main column, above the report:
1. **Decide** (only if there are unanswered questions): each question with its options as buttons (radio for
   `multi: false`, checkbox for `multi: true`) and an "Other..." field (short text). The choices are kept in the page until
   Accept / Send back (not saved at every click).
2. **Your steps**: today's "Left for you" box, renamed "Your steps" when it also has steps; the values and the steps in the same
   list, the steps with a "step" label. Checking works as today (saved immediately).
3. **Action area** (replaces the feedback textarea + today's buttons when the user decides):
   - an "Anything to add?" field (optional);
   - quick reasons for Send back, as small buttons: "Missing tests", "Doesn't match the mockup", "Needs more work",
     "Wrong approach" (click = adds the text to the field);
   - the big buttons **Accept** and **Send back**. Send back requires text in the field or at least one answer to a question
     (otherwise: "Write what needs to change").

On a phone everything in one column; the buttons full width.

## 4. What happens on submit

The existing endpoint `POST /api/tasks/{id}/decide` additionally receives:

```
{ action: "accept" | "send_back", feedback: string, answers: [ { id, choices: [string], other: string } ] }
```

- The answers are saved (`answer`, `other`, `answered_at`) in the same logical transaction as the decision, under `t.work`.
  The chosen options must be from `options` (otherwise 400); `multi: false` accepts at most one.
- The answers text (`answersText`): `Q1 <question>: <choices>[; other: <text>]`, one line each; questions left
  empty appear as `no answer`.
- **Accept**: the task goes to Done as today (`UserDecide` / `decideAsUser`). The agent that asked the questions gets a
  note in the queue (`delivered=false`) only if there are answers or a user note:
  `The user accepted T-x.` + the answers + `Note: <feedback>`. This way it can create the chosen follow-up on its own.
- **Send back**: the feedback sent to the agent = the user's note + the answers (the same text); the rest as today.
- History: a `decided` event (actor You) with the body = answers + note, so it appears in Conversation.

## 5. Tests

- mcp: validation of `decisions` / `user_steps` (limits, options 2-5, empty) and the call to the backend.
- store: save / list / answer; replacing unanswered questions on a new report; `kind` on todos.
- team: Accept with answers -> Done + a note with the answers to the agent that asked; Accept without answers and without
  a note -> no note; Send back -> the feedback contains the answers; invalid choice -> error; lead decides -> the questions
  in the report note.
- web: `decide` with `answers`; GET task returns `decisions` and `todos` with `kind`.
- UI: screenshots (empty instance, fake claude) at 1440 and 390: Decide with radio + checkbox + Other, Your steps,
  the quick reasons, Accept / Send back.

## Stages

1. Migration + store (task_decisions, kind on todos).
2. MCP (`decisions`, `user_steps`) + prompt.
3. team (decide with answers, notes, events) + web.
4. UI (Decide, Your steps, action area).
5. CLAUDE.md.
