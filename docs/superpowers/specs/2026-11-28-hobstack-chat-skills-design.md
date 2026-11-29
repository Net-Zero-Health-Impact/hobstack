# Skills from chat with "/" (short design)

Date: 2026-11-28. Status: implemented.

## Why
The user wants to explicitly call a project skill from a message to an agent, without hoping the agent picks it
on its own from the description. As with `@` for files: `/` at the start of the message opens the list.

## What it does
- In the chat with an agent, `/` as the first character of the message opens the list of skills enabled in the project
  (Library: installed and enabled + "Default for all projects" not turned off), with the name and description. Filtering by the
  text after `/` (starts with, then contains; case-insensitive). Arrows / Enter / Tab choose, Esc closes, as for `@`.
- Choosing writes `/<name> ` at the start of the message; the user then writes the request.
- The message stays saved and displayed exactly as the user wrote it.
- When the run starts, HobStack looks at the messages written by the user that go into the turn (not the agents' notes)
  and, for each one that starts with `/<name>` where the name is a skill in the project's plugin, adds to the turn the line
  (with a new session on the task, the chat message that started the task also counts, "Requested in chat"):
  `The user asked for these skills in their message: <hobstack-library:nume, ...>. Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message.`
  The full name `/hobstack-library:<name>` is also accepted.
- A `/x` that is not a skill enabled in the project adds nothing: the text reaches the agent like any message.
- Empty list: "No skills in this project" (with a filter: "No matching skill").

## Non-goals
- No Claude Code / user skills (`~/.claude`): in HobStack runs they are refused.
- Only the agent's chat. Task comments and New task: later, if needed.
- We do not rely on the native interpretation of `claude -p "/skill"` (unverified); the explicit request in the turn is
  the same mechanism as "Always load" (verified with claude 2.1.332).

## Approaches
1. **Explicit request in the turn (chosen):** HobStack recognizes `/name` and adds the load line. Works reliably,
   like "Always load"; the user's text stays untouched.
2. The text sent unchanged, left to the CLI: unreliable in `-p` and with the plugin-prefixed name.
3. A separate chip in the composer (skill chosen as an attachment, not text): more UI, no gain over `/name` in text.

## Left to the implementer
- A small endpoint `GET /api/projects/{id}/skills` -> `[{name, description}]` (only the enabled skills, sorted by name),
  instead of `/library` (which brings versions and secrets).
- The list in the composer reuses mentions.js (a shared picker for `@` and `/`), with no duplicated code.
