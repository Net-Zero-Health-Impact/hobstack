# HobStack: deleting agents with finished tasks; simpler board and Team

Date: 2026-11-05
Status: requested by the user: "so we can delete agents that have tasks. Only if they are in progress or something we
shouldn't be able to. But if they are done it should work. and they should stay unassigned"; "let's remove those 4" (the
All tasks / Mine / folder filters on the board); "in team when I click an agent, open the drawer with the chat with him".

## Deleting agents (store.DeleteAgent, migration 034)

- tasks.assignee_id is NOT NULL with a key to agents; rebuilding the tasks table in SQLite (with ON DELETE CASCADE in
  the child tables) is risky on user data, so an agent with finished tasks is not physically deleted: agents.deleted.
- With no tasks at all: the row is deleted as before (recurring tasks are left without an assignee through ON DELETE SET NULL).
- Only done tasks (and deleted after they were done): deleted = 1, detached, with no lead / reviewer / session, the name becomes
  "<name> (deleted <id>)" (the unique index on names is freed); its recurring tasks are left without an assignee.
  ListAgents and FindAgentByName no longer return it: on the board and in the modal its tasks appear unassigned
  (GET /api/tasks/{id} gives assignee "" for a deleted agent).
- Any other task (queued, in_progress, review, blocked, deleted before they were done): OpenTasksError with T-N, 409.
- A finished task of a deleted agent, reopened to Queued: Blocked, with the event "assign it to an agent" (Assign works
  on Blocked).

## Board and Team

- Board: the All tasks, Mine and folder buttons are gone; Filter (the assignee) and the avatars remain.
- Team: a click on an agent on the canvas opens the drawer on Chat (double-click = Details).
- Search on the board ("the ability to search for a task by title"): the Search tasks field in the board bar; the title is
  compared without diacritics and capital letters, "T-215" / "215" finds the number; Esc clears. The Done column shows all
  matches while a search is active.
