# Foreman: "Let AI draft this agent" (New agent page)

Date: 2026-10-08
Status: proposal, to be approved (mockup 05 from ../screenshots). The New agent page already exists, without this box.

## Goal

On the New agent page (`#/p/<id>/agents/new`), the user writes what the team is missing ("someone to handle the e-mail
templates") and gets proposed: name, role, responsibilities (including what it does NOT take), model, lead,
reviewer and tools. They edit them in the form before "Add to team".

## How

- `POST /api/projects/{id}/agents/draft {ask, model}` starts a short `claude -p` run (no session, no
  `--resume`), read-only, in the project's default folder: the same mechanism as the wizard's analyst
  (`internal/setup`), but with a smaller prompt and a single MCP tool `propose_agent(...)` with the form's fields.
- The prompt receives: the project's goal and context, the team (name, role, responsibilities, lead, reviewer), the request.
  Rule: the responsibilities do not overlap with those of other agents; the name is unique and short.
- The answer comes through SSE as in the wizard (or polling at 1 s, the run takes ~20-40 s); the "Draft" button shows
  "Drafting..." and can be stopped.
- The form is filled only in the empty fields or those untouched by the user; a field typed by hand is not overwritten.

## Limits

- Only one active draft per project; 90 s timeout; the cost goes into the project's "Total cost" (a run with agent_id NULL?
  to decide: either a separate table, or a hidden technical agent). Recommendation: `runs.agent_id` stays mandatory, so
  the draft's cost is kept in `setup` as for the wizard and does not enter the total.

## Steps

1. Endpoint + short run reusing `internal/setup` (new prompt, `propose_agent` tool).
2. The box from the mockup ("Let AI draft this agent", field + "Draft") and the form filling.
