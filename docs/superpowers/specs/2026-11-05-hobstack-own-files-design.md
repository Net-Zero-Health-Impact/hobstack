# HobStack: the agent deletes its own files without asking

Date: 2026-11-05
Status: requested by the user ("If an agent made a file and wants to delete it, it should be able to delete it without
trouble if it is its own / made by it"), after a card "Canvas wants to run rm -rf .scratch" in Needs you.

## The decision

- "Its own" = created by that agent: in task_changes, kind create (Write on a new file or a new file through the shell,
  gitsnap), on any task of its own (store.AgentCreatedPaths). A folder is its own if everything in it (max 5000
  files) was created by it; an empty folder, if it had files created by the agent or a mkdir command of its own names it.
  In addition: in the agent's folder (no symlinks pointing outside, not the folder itself) and untracked by git. A relative
  path that does not exist in the agent's folder (the command ran after a cd) is looked up among the paths it created:
  ".scratch" -> "site/app/.scratch" if it is the only match.
- Files written through the shell (heredoc, cat >) outside git do not show up in task_changes, so they are not the agent's:
  deleting them stays with the user (counting them as its own after a mkdir could catch a user's folder).
- The MCP tool delete_files (paths): on task runs of agents that can write. It deletes if all the paths are its
  own, otherwise it deletes nothing and says which one is not. The deleted_files event on the task.
- The safety net: a Bash denial on a simple `rm` command (flags -r/-f/-v, paths without globs, variables or other commands)
  that the Ask rule stopped: if there is something to delete and it is all the agent's, HobStack deletes it and makes no card in
  Needs you. A Block rule stays Block; any foreign path reaches the user as before.
- The system prompt does not change (otherwise all the agents would start new sessions): the tool's description says "use it
  instead of rm".
