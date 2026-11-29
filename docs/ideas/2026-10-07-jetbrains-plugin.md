# Idea: JetBrains plugin for HobStack

Status: idea, nothing implemented. Recommendation: after the team templates and after going through the
installation (see 2026-10-07-company-admin.md, "Order").

## What the user wants
To manage the project's agents directly from the IDE, and to open files directly from the plugin.

## Proposed shape: thin plugin, web UI reused
- A tool window with a JCEF browser that opens http://127.0.0.1:7777 on the current project.
  A single UI: any new feature shows up automatically in the IDE too.
- The plugin only does what the browser cannot:
  1. Links the IDE project to the HobStack project by folder path (new endpoint on the server:
     "which project contains folder X"); if there is none, it offers "New project with AI" on the folder.
  2. Starts HobStack if it is not running, or shows where to install it.
  3. Native integrations (below).
- Fallback: if JCEF is disabled, "Open in browser".
- Rejected: a native UI in Kotlin/Swing (it duplicates the board, canvas, chat with every feature).

## Opening files (the JS <-> plugin bridge)
- The plugin exposes `window.hobstackIDE` in the page through `JBCefJSQuery`
  (e.g. `openFile(path, line)`, `openDiff(taskId, path)`).
- The web UI detects `window.hobstackIDE`: in the plugin, paths become "open in editor" links;
  in the browser the existing "Open in: Editor" button stays (through the server).
- What gets opened:
  - the files in a task's Changes tab, at the first hunk (`FileEditorManager` / `OpenFileDescriptor`);
  - a task's diff in the IDE's diff viewer (`DiffManager`), from the task_changes data;
  - paths in chat and in reports (`path:line`);
  - the selected agent's folder, in the Project view.
- The reverse direction, from the IDE to HobStack: "Send selection to agent" (code + path + lines in the chat),
  "Ask about this file", "Create task from selection".
- To solve: the paths in task_changes are saved with the folder name in front
  ("LM - Dashboard/tests/..."); the API must also send the absolute path.
- No: automatically opening the file an agent is editing (it changes tabs while you type);
  instead, a discreet list "Forge edits: X.php" with click.
- IDE notification for "Needs you".

## Good to know
- Kotlin + Gradle + IntelliJ Platform SDK (a new language for the author, but little code).
- The JetBrains APIs change between versions: check at every major version.
- Competition in the IDE: AI Assistant / Junie, the official Claude Code plugin. The plugin must show
  what is different (team, board, review between agents), not yet another chat.

## Spike (one day)
A JCEF tool window that opens HobStack on the current project + a click on a file in Changes that
opens it in the editor at the right line.
