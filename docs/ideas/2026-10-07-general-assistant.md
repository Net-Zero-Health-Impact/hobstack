# Idea: general chat (assistant) for setup and changes

Status: idea saved, brainstorming stopped before the section-by-section design. There is no spec or plan.

## What the user wants
A chat available on every page, which helps with setup and changes things on request.
It knows which page you are on ("change its model to Sonnet" = the open agent).

## Decisions made
- Scope: configuration + actions. Configuration: project, folders, agents and hierarchy/reviewer,
  stages, recurring tasks, linked projects. Actions: create tasks, Start/Stop team,
  answer the questions in "Needs you".
- Applying: proposal + Apply, then Undo. Nothing changes until Apply; after Apply,
  Undo cancels the whole batch.
- UI: floating button at the bottom right, opens a side drawer over the page. The page stays
  visible and updates on Apply.

## Recommended approach (A, not confirmed yet)
- Read-only MCP tools (`get_projects`, `get_project`) + a single write tool
  `propose_changes` with a list of operations from a closed set (update_project, add_agent,
  update_agent, remove_agent, set_stages, add_recurring, create_task, start_team,
  answer_question ...).
- The server validates; the chat shows a "Proposed" card with the effect of each operation
  ("Forge: model Opus -> Sonnet") and Apply / Drop.
- Apply runs the operations through the same store/team functions as the HTTP routes, in a
  transaction where possible.
- Undo: before Apply, the state of what changes is saved; Undo restores it only if
  nobody else changed the same things in the meantime. Actions that cannot be undone
  (e.g. an answer to a question that woke the agent) are marked "can't be undone".

Rejected: B (desired state as in propose_setup: works badly with actions and with several
projects), C (tools that block the run until Apply: fragile).

## Assumptions to confirm
- Page context: each message sends the route (project, tab, selected agent, open task);
  the server adds "The user is on: ..." and a fresh summary of the project.
- A single global conversation, saved in SQLite, with "New chat".
- It can read the current project's folders (`--add-dir`, read-only); it does not write files.

## When we resume
Resume brainstorming from "confirm approach A and the assumptions", then design by sections,
spec in docs/superpowers/specs/, plan.
