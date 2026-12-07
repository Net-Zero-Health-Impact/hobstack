# HobStack (formerly foreman, initially agentdash)

Local, personal tool (NOT SaaS) for controlling Claude Code agents.
A single Go binary installed on the machine; UI in the browser at 127.0.0.1:7777.
The author is a senior PHP/Laravel developer, a beginner in Go: simple, idiomatic code, commented where it is not obvious.

## Decisions made
- Go instead of Laravel/FrankenPHP: a single binary, a natural daemon, goroutines for streaming.
- Claude Code CLI headless (`claude -p --output-format stream-json --verbose --resume <sid>`), not the Agent SDK.
- Agents live in SQLite (~/.hobstack/hobstack.db), per project. Each runs in its own folder (cwd) and writes only there.
- The team is a hierarchy (a graph on the canvas): each agent has a lead (`parent_id`) or is a root (talks to the user).
  An agent with no lead can also be unlinked (`detached`): it does not work and gets no messages until you link it on the canvas.
  An agent with a direct team is a lead; a sub-lead breaks the task it received into sub-tasks and reports it upward.
  Optionally, an agent has a reviewer (`reviewer_id`): the work goes first to the reviewer, then to the lead who created the task.
- Orchestration through MCP: the app is an MCP server (/mcp/<token>); leads create and decide tasks, agents with a lead report,
  reviewers approve or reject. Scheduler in internal/team.
- Permissions only from the app: inline --settings + --setting-sources user + --permission-mode dontAsk (without it, in -p a tool
  that is not allowed blocks the run forever, verified with claude 2.1.285); fixed deny on TaskCreate/TodoWrite/Agent; risky actions (git push, sudo, rm -rf...) come from the command rules (Settings + project, Allow/Ask/Block).
- The app's name is config.AppName ("hobstack", shown as config.DisplayName "HobStack"), easy to change.
- Live output through SSE (not websockets). UI: HTML + vanilla JS, embedded with `embed`.
  The project's stream sends a ping every 15 s as an event ({"type":"ping"}, not a comment); workspace.js reopens it
  and reloads everything (resync) after 45 s with nothing (also checked on visibilitychange / online). A subscriber with a full buffer is
  removed by events.Hub (channel closed, the stream ends, the browser reconnects), no longer losing events silently.
- No Docker at runtime; Docker only for dev if needed.
- A single active run per agent. Stop kills the whole process group.
- In -p, claude does not exit after "result" while it has a command in the background (dev server): the runner stops it (SIGKILL on
  its group, the background command has its own group and stays) after runner.AfterResultGrace (10 s); the run stays done.
- Listens only on localhost, no authentication.
- Preference: minimal dependencies. SQLite through modernc.org/sqlite (pure Go, no CGO).

## Status
Done (slice 1, spec in docs/superpowers/specs/2026-09-29-foreman-slice1-design.md): projects, teams,
orchestration through MCP, live board, chat per agent, SQLite.
Done (teams as a graph, spec in docs/superpowers/specs/2026-09-29-foreman-team-graph-design.md): hierarchy with several
roots and sub-leads, reviewer per agent, canvas editor.
Done (wizard, spec in docs/superpowers/specs/2026-09-30-foreman-setup-wizard-design.md): "New project with AI":
a Claude analyst (read-only) reads the folder and proposes the project and the team through the MCP tool propose_setup;
the user edits the proposal and creates everything in one transaction. Package: internal/setup.
The analysis runs in the background (sessions only in memory): it appears on Projects as a card (Analyzing / Ready / Failed), reopened through #/setup/<id>.
Done (folders, spec in docs/superpowers/specs/2026-09-30-foreman-multi-folder-design.md): a project has one or more
folders (table project_folders; the first is the default). Each agent works and writes in its own folder (agents.folder_id,
NULL = the first), reads the rest through --add-dir. The wizard proposes teams and context per folder.
Done (wizard per folder, spec in docs/superpowers/specs/2026-09-30-foreman-folder-setup-design.md): "Set up agents with AI"
on a folder of an existing project; the analyst proposes the folder's context and new agents under an existing agent,
added with store.AddAgents.
Done ("Needs you", spec in docs/superpowers/specs/2026-09-30-foreman-needs-you-design.md): the MCP tool ask_user;
open questions appear on the project, on the card, in chat and on the agent; the answer wakes the agent and puts the task back in
the queue (a task that waits for an answer is not re-queued on Stop team / restart).
Done (chat in the wizard, spec in docs/superpowers/specs/2026-09-30-foreman-wizard-chat-design.md): at step 3, the panel
"HobStack" resumes the analyst's session (--resume) and changes the proposal on request, with Undo.
Done (blocked tasks, spec in docs/superpowers/specs/2026-10-01-foreman-stuck-tasks-design.md): a check every 1 min;
a task that has not moved for 5 min (a decision at an idle agent or In progress with no run) is pushed automatically once, then appears in
"Needs you" with Nudge again / Open <agent>.
Done (task modal, spec in docs/superpowers/specs/2026-10-01-foreman-task-modal-design.md): history per task
(task_events) recorded on all paths; compact card on the board and a modal with description, history, hidden report and actions.
Done (full autonomy, spec in docs/superpowers/specs/2026-10-01-foreman-autonomy-design.md): a per-project switch (agents do not
ask, the root decides in the user's place, no loop on a block); access requests from permission_denials appear in
"Needs you" in all modes, with Enable Shell / Dismiss. A root's own task (start_task from a notification:
no creator, not from the board, no stage; team.ownRootTask) moves to Done by itself even without autonomy, after the reviewer if it has one
("Accepted automatically (the root lead's own task)"); before, it stayed Blocked on the user. A task created from the board and given to the root does not move to Done by itself
even in autonomous mode (the user decides), and a run stopped without report_done (when the agent could call it) is not accepted automatically.
Done (new chat): the "New chat" button in an agent's chat deletes the Claude session (the next message starts a new one) and
hides the history (agents.chat_from); the old messages stay saved, visible through "Earlier messages".
Done (conversation on a task, spec in docs/superpowers/specs/2026-10-01-foreman-task-conversation-design.md): task_events with
recipient and full text; the Conversation tab in the modal shows the brief, the reports, the feedback, the questions and what
each agent said in the runs on the task.
Done (changes on a task, spec in docs/superpowers/specs/2026-10-02-foreman-task-changes-design.md): from stream-json
(tool_use + tool_use_result.structuredPatch) the Edit/Write diffs and the Bash commands are saved per task (task_changes);
the "N files" label on the card and the Changes tab in the modal.
Done (custom columns, spec in docs/superpowers/specs/2026-09-30-foreman-stages-design.md): work stages per
project (work/check, agents per stage, the first free agent takes the task); after the last stage the lead decides
(or the user for tasks created from the board). Projects with no stages work as before.
Done (recurring tasks, spec in docs/superpowers/specs/2026-10-03-foreman-recurring-tasks-design.md): per-project tasks
that create tasks on a schedule (every N hours, daily, weekly; local time), on the ticker in team.Run and once at
startup (a single run for the missed ones); skipped while the previous occurrence is open; optional auto-accept.
Package: internal/schedule.
Done (Run history, spec in docs/superpowers/specs/2026-10-10-hobstack-recurring-history-design.md): a modal per recurring
task (#/p/<pid>/tasks/recurring/<rid>, from "N runs" on the Recurring panel): Files (the files of all runs and of the
sub-tasks, grouped by path, T-N on versions) and Runs (paginated 20 at a time, report excerpt, archived ones faded);
store.RecurringHistory / RecurringCounts / RecurringFiles, GET /api/recurring/{id}/history and /files, recurring-history.js.
Done (Flow, spec in docs/superpowers/specs/2026-10-03-foreman-task-flow-design.md): the Flow tab in the task modal shows
the delegation tree from the root (store.TaskFlow, GET /api/tasks/{id}/flow), with the steps from task_events and the sub-tasks
interleaved; the "requested" step links the task to the chat message that started it (activeRun.request, in memory only).
Done (the lead adds agents, spec in docs/superpowers/specs/2026-10-06-foreman-lead-adds-agents-design.md):
the MCP tools add_agent / remove_agent for leads and roots (and with no team); the agent goes under the lead, with
tools from the lead's, max 6 added; directly with Full autonomy or at the user's request from chat, otherwise
approval in "Needs you" (agent_requests); remove = detach.
Done (linked projects, spec in docs/superpowers/specs/2026-10-06-foreman-project-links-design.md): the user links
projects (no direction); agents ask the linked project's root questions (ask_project / reply_to_project, max 3 open,
anti-loop) and leads request work (request_project_work: a task for the target root, approved in "Needs you" at the target,
directly only at the user's request from chat); the report returns to Done (afterDone).
Done (work threads): create_task takes continues ("T-85"); tasks.thread_id (display only) links follow-ups to the task that started the work; on the board only Done groups (tree + thread, only finished members); in the other columns each task has its own card
(label "↳ T-3" / "follow-up of T-3"), and "working" comes from the active run (agentView.workingTaskId).
Done (the packages tool): "Install packages" per agent takes npm install / composer require / pip install / go get
out of the fixed deny (the command rules remain valid); their denials appear in "Needs you" with Allow package installs.
A package install inside a long chained command: the card's detail is the install itself (prompt.PackageCommand), not the
command's first 120 characters, so the button appears. A Write / Edit / MultiEdit / NotebookEdit denial (inside the agent's folder)
of an agent without "write" has "Allow writing files for <agent>" (POST /api/access/{id}/enable-write, team.EnableTool "write":
closes the agent's other write cards and wakes it).
Done (UI redesign after the mockups in ../screenshots): cool slate theme + Figtree font (static/fonts); top bar (ui.topbar)
instead of the sidebar; Projects as a table; on a project the board is full width with "Needs you" as the first column, Done with "Show N more";
the chat and the agent's details in a side panel that closes (state in localStorage "hobstack-drawer"); the task modal in
two columns (content + details); avatars colored by name (ui.toneOf, amber = root); the canvas fits the nodes.
The team sits on the top bar's first row (see two-row navigation below; click = chat with the agent); over TEAM_SHOWN (5)
the first 4 are seen and "+N", which opens the list of the rest.
Done (Stats, spec in docs/superpowers/specs/2026-10-08-foreman-project-stats-design.md): the Stats tab on the project
(Today / 7d / 30d / All): spend and tokens per agent and per day, tasks created/finished, median to Done,
runs' success rate, files and commands, questions; store.ProjectStats + GET /api/projects/{id}/stats, SVG charts in stats.js.
Done (no pause at startup): on restart the old runs become interrupted, the tasks in progress go back to Queued and
the teams start by themselves (Recover wakes the projects and the deciders). The pause is set only by the user (Stop team) or by a run
that cannot start (anti-loop); migration 020 removed once the projects from the pauses set by the old restarts.
Done (AI draft for a new agent, spec in docs/superpowers/specs/2026-10-08-foreman-agent-draft-design.md): the package
internal/draft, a short read-only run with the propose_agent tool; the New agent page fills in the untouched fields.
The cost does not count in Total cost.
Done (Left for you, spec in docs/superpowers/specs/2026-10-08-foreman-left-for-you-design.md): report_done
left_for_user, tick_left_for_user, comment_task; the user's comments wake the assignee; task_todos
(migration 021); the To fill in card in Needs you. With several cards, the bar "N tasks to fill in · Mark all done" ticks
everything at once (team.UserTickAll, POST /api/projects/{id}/fill-ins/done; with Full autonomy the steps stay untouched).
Done (Library, spec in docs/superpowers/specs/2026-10-08-foreman-library-design.md): tools, skills and MCP servers
reused between projects. The library_* tables (migration 022); package internal/library: proposals copied with OpenRoot,
read-only versions, a plugin per project by hash (--plugin-dir), MCP servers through --mcp-config (a 0600 file with
secrets), probes at Publish (30 s; no probes for user-made items; "Publish without test" after confirmation).
The MCP tool propose_library_item (local MCP only with Shell). API + UI #/library,
Instructions > Library with secrets per project, "Recent use" on the item's page (tool anchored on <build>/<pid>-<hash>/bin/<name>/ in the
Bash commands, MCP by mcp__<name>__*, only runs on a task).
Done (command rules, spec in docs/superpowers/specs/2026-10-08-foreman-command-rules-design.md): command_rules
(global + per-project override, migration 023), Allow / Ask / Block on prefixes for agents with Shell, the Settings page;
denials on Ask reach Needs you with Allow once (command_grants) / Allow in this project / Block.
Done (grants per task, spec in docs/superpowers/specs/2026-10-09-foreman-task-grants-design.md): a grant from Needs you
(command_grants.task_id, migration 029) holds for all the agent's runs on the task (NULL = chat, until New chat) and goes into
--settings as Bash(prefix:*) in allow ("Allow once" became "Allow "<prefix>" on T-N"); agents without Shell get requests on
a computed prefix (prompt.NoShellRequests / CommandPrefix, access_requests.kind 'command'); Enable Shell / Allow package installs
wake the agent (team.EnableTool); a task with an open access request is not "stuck", does not go to review when the run
stops without report_done and is not re-queued on Stop team / restart; the prompt (howDenied) says the permissions come from
HobStack and the agent does not ask for approvals in chat. No card for the commands that claude allows by itself (cd, ls, cat, head,
tail, grep... verified with claude 2.1.295) and no prefix for interpreters/wrappers or `git -C` (they stay Enable Shell);
`cd dir && git ...` is refused by claude without Shell even with Bash(cd:*). The installs (npm i, yarn/pnpm/bun add, pip3, cargo,
gem, composer install, go install) are in the fixed deny without the packages tool.
Done (read-only chat, spec in docs/superpowers/specs/2026-10-09-foreman-chat-read-only-design.md): a run with no task
(chat, notifications, comments) gets prompt.ReadOnlyTools (no write/packages, git read-only: git-read; shell kept for checks, through the command
rules, Ask requests are chat ones and chat grants go into the run) and the line prompt.ReadOnlyTurn (only commands
that verify: logs, queues, docker exec, tests); the system prompt stays the same (the session continues). Changes are made on a task: the MCP tool
start_task (only in runs with no task) creates a Queued task for the agent, with no stages, empty CreatorID, ByUser for
requests from chat, max 3 in progress (Queued / In progress; the event self_started); with the team stopped the answer says
the task starts at Start team. Comments on the task ask for changes through a follow-up task. Edit/Write denials (and Bash without shell) from runs with no
task do not make access requests. Verified with claude 2.1.295 (agent without shell): Edit, the > redirect, tee and git commit are refused, git log passes.
Done (colored code and modified files, spec in docs/superpowers/specs/2026-10-09-foreman-code-view-design.md):
highlight.js 11.9.0 (common ES build, 36 languages, static/vendor/highlight, BSD-3) through static/js/highlight.js (languageFor,
highlightInto, highlightLine; no coloring over 5000 lines / 500 KB) in markdown, diffs (changes.js: diffBlock) and
previews. The Modified tab on a task (GET /api/tasks/{id}/modified, with the sub-tasks) and the file modal (file-view.js,
GET /api/tasks/{id}/file?path=&task=): the file as it is now on disk, only paths from task_changes, through os.OpenRoot, max 1 MB,
binary = NUL in the first 8 KB; the added/modified/deleted marks from store.FileMarkers (the fragments applied in order;
exact=false without line numbers / truncated / Write without fragments). Opened from Modified, "View file" from Changes and the
+/- file names in reports; Esc closes only the file modal.
Done (files only at the top): the "Changes" summary above the tabs is the only list of files (GET /modified, with the
sub-tasks; the first 3, "N more files" expands them) and opens the file modal directly; the Changes and Modified tabs
are gone, the commands run are in the Commands tab (only when there are any). The file modal has on the left the list of modified
files (grouped by folders, the up/down arrows move between them), File/Diff stays when the file changes.
Done (code explorer, spec in docs/superpowers/specs/2026-10-12-hobstack-code-explorer-design.md): Cmd/Ctrl+P or the
"Code explorer" item in the project's Open menu opens code-explorer.js (read-only): tree by folders (lazy drawing, state in
localStorage "hobstack-code-<pid>"), search by name, colored code. GET /api/projects/{id}/tree (the list from @, with
truncated/error) and /code-file?folder=&path= (only paths from the list, cache invalidated once, readIn + isBinary). Click / Shift+click
on numbers selects lines: Copy reference (path:42-50, the folder prefix with several folders), Ask <agent> puts
"@path:42-50 " in chat (prefillChat; the path as for @). Cmd+C with no selected text = the reference, Cmd+Shift+C = the path.
The shortcuts use modKey (Cmd on macOS, Ctrl elsewhere). A deleted file disappears from the list (cache invalidated on 404,
git ls-files --deleted subtracted); a submodule / special file comes with notRegular (readIn refuses what is not a regular file).
Search in a file in the explorer (Cmd/Ctrl+F or Find): "N of M", Enter / Shift+Enter, Aa, max 2000 results; the matches
are marked with <mark> in the already colored text nodes (wrapRange), Cmd/Ctrl+Enter selects the result's line (Copy
reference / Ask); it resumes when the file changes, Esc closes only the search.
Preview in the explorer: images (png, jpg, gif, webp, avif, bmp, ico) and SVGs are seen directly (SVG with the explorer's Code button), HTML
pages only at the Preview button, in an isolated iframe. GET /api/projects/{id}/raw/{folder}/{path...} (the path in the URL, so the page finds its relative CSS / JS / pictures;
only files from the folder's list, os.OpenRoot, max 50 MB, CSP sandbox without
allow-same-origin: opaque origin, it does not touch the HobStack API).
Markdown files (.md / .markdown) get a Preview button too (the choice is kept: "md" in "hobstack-code-<pid>"): md-doc.js draws
them as a document with el() only (raw HTML never becomes HTML; HTML blocks keep their text and <img>), from md-doc-logic.js parseDoc
(tested: headings, tables, nested / task lists, quotes, code, front matter, reference links; the chat keeps its minimal md.js). Relative
images load through /raw (only files from the list), links to other files of the folder open them in the explorer (#anchor scrolls to the
heading, GitHub-style ids), external links open in the browser, links to files outside the list stay dotted text.
Done (project switcher, replaced by the shared field of the two-row navigation below): the order of the projects
with no text is the recently opened first (localStorage "hobstack-recent-projects", max 20, updated in app.js on
entering #/p/<id>; project-switcher.js readRecent / touchRecent), then the favorites, the current one last; with text, the name starts
with / contains, then the category (omnibox-logic.js rankProjects). The project list stays in memory (project-cache.js, also filled by the Projects page): it appears immediately and is requested
again in the background only after a successful non-GET request on /api/projects* / /api/setup* (api.js) or if it is over 60 s old.
In the app's own window (window.hobstackApp), recent-rail.js puts on the left in the middle at most 5 recent projects (the order in the
switcher, without the current one; the initial in the project's color, an amber dot with "need you", the name on hover); click = the project.
Settings > App "Recent projects on the side" (localStorage "hobstack-recent-rail", on by default); .page / .ws-main get
room on the left while the bar is visible.
Done (files on a task, spec in docs/superpowers/specs/2026-10-08-foreman-task-files-design.md): report_done files
(max 20) copies the deliverables as a snapshot in projects/<pid>/task-files/<task>/ (task_files, migration 024; package
internal/taskfiles, only from the project's folders and projects/<pid>/files, through os.OpenRoot); the event files_attached; the Files tab in the
modal (image/PDF/Markdown/text preview, Download, versions, "From subtasks"), the 📎 N label on the card; HTML/SVG are not
served inline (serveStored, shared with the uploaded files).
Done (the user's files on a task): the user puts files on a task in the new task form (Attach files / drag & drop,
POST /api/projects/{id}/tasks multipart) and in the Files tab of the modal (always visible, Upload / drop, no upload on deleted
tasks; POST /api/tasks/{id}/files, 50 MB / 200 MB as for the project). All in task_files, no migration: agent_id NULL and the author
"You" (store.UserFileAuthor, TaskFile.FromUser); GET /files returns them separately ("user", the section "From you"). The files are
written first to staging (task-files/.staging-*, taskfiles.Save), and team.UserCreateTaskWithFiles / AddUserFiles move them with
rename and add them under t.work before Kick (on error the just-created task is deleted); max 50 per task (TooManyFilesError,
400). The turn on a task has the block "Files from the user" (prompt.TaskTurn, max 50 rows): the task's, then the thread's
(ThreadID) and the parent's, with no duplicates. Any run of the project gets --add-dir on projects/<pid>/task-files. Upload on
a task in progress / blocked: a note in the queue with the paths ("- <path> (<name>)") + Kick; review / done: only the event; in the queue:
nothing. The user_files event (with the paths) goes into the history and the conversation. The agent name "You" is reserved
(store.ReservedAgentName: CheckAgentFields, the wizard's proposal, the draft).
Done (Claude account per project, spec in docs/superpowers/specs/2026-10-09-foreman-claude-accounts-design.md):
claude_accounts (migration 025; token from `claude setup-token`, a private field, it does not leave the API) + projects.account_id (NULL =
Default, the logged-in CLI). runner.Spec.Env sets CLAUDE_CODE_OAUTH_TOKEN and removes the inherited account variables (only on
projects with an account; Default inherits the environment untouched). Settings > Claude accounts: Check (runner.Check, haiku without the
user's settings, under a tenth of a cent) and claude auth status for Default. Changing the account requires the team stopped and
resets the sessions (like New chat); an authentication error (runner.IsAuthError) pauses the project, puts the task back in
Queued and the card "Claude account failed" in Needs you. The wizard picks the account at step 1; the draft and the wizard per folder
use the project's account.
Done (move and delete, spec in docs/superpowers/specs/2026-10-09-foreman-task-move-delete-design.md): drag & drop on the
board = the column's action (team.MoveTask: Accept, Send back, Unblock, Reopen, Close, moves between stages; In progress and
Review do not accept a drop), the "⋯" menu on the card (Move to… / Delete). Delete = archive (status archived, migration 026,
archived_from/archived_root): the run stops, the linked questions/requests close, ListTasks/Subtasks no longer
return them; a toast with Undo and the "Deleted (N)" panel with Restore.
Done (@ in chat): in the chat with an agent, @ opens the list of the project's code files (package internal/codefiles:
git ls-files with .gitignore, otherwise a walk without node_modules/vendor/dist/build/hidden folders; max 20000 per folder,
cache 30 s; GET /api/projects/{id}/code-files?q=&agent=); choosing writes @path (relative to the agent's folder, absolute
in the others), the agent reads the file by itself. UI: static/js/mentions.js.
@ also works in the comment on a task: ?task= puts first the files modified by the task and by sub-tasks (label
"changed", the most recent first, no duplicates), with paths relative to the folder of the agent that receives the comment.
Done (account limits on Stats): the runner keeps the last rate_limit_event from stream-json (the 5-hour window and the
weekly one: utilization + resetsAt, status allowed/allowed_warning/rejected) in Outcome.RateLimit; team.finish saves it
on the project's account (account_usage, migration 028, account_id 0 = Default); GET /api/projects/{id}/stats has "usage" and
"account"; the "Claude usage" card at the top of Stats (bars, % left, reset time, "Updated … ago").
Done (project categories): projects.category (migration 027, free text, max 40; "work" takes the spelling of an
existing category). On Projects: filters All / <category> / Uncategorized (the choice in localStorage "hobstack-category") and
grouping the table by categories; the search also searches in the category. The Category field (category.js, categoryInput) has the list of
existing categories with the number of projects, open on focus, plus "Create "X""; it is in the project form and at step 3
of the wizard (POST /api/projects/setup takes category). With a category, the "Link a project" list in the project form shows only projects from the
same category (existing links stay; it is rebuilt when you change the field). The category label on the row (visible when you filter or search; click
= filter) and in the project header (click = Projects filtered).
Done (easy decisions, spec in docs/superpowers/specs/2026-10-09-foreman-easy-decisions-design.md): report_done takes
decisions (max 5 questions with 2-5 options, multi) and user_steps (max 10, in task_todos with kind step); task_decisions (migration
030). When the user decides, the modal shows Decide (radio/checkbox + Other), Your steps and the action area (note, quick reasons,
big Accept / Send back); POST /decide takes answers: on Accept each agent that asked gets in the queue only
its own answers (and the note), on Send back the answers go into the feedback; the decided event after the decision; an identical answer
resent = no-op.
Done (MCP install from the registry, spec in docs/superpowers/specs/2026-10-09-foreman-mcp-install-design.md): the package
internal/mcpregistry searches the official registry (GET /v0/servers, cache 10 min, timeout 10 s, HOBSTACK_MCP_REGISTRY_URL
only http/https) and builds the command (npx/uvx/docker, without optional runtimeArguments; required arguments or headers
= not installable) and reads the servers from ~/.claude.json and Claude Desktop with the credential values hidden
(<hidden>, the server becomes not installable). Library > MCP > + Add server (#/library/mcp/add[?project=]): search, From
your Claude, Install with a name, the exact command confirmed, the key values for the project (secretValues, used for the
probe) and Install without test; POST /api/library/install-mcp creates the published item and installs it in the project
atomically.
Done (rename to HobStack): the Go module, cmd/hobstack, the binary, the texts and the prompts (HOBSTACK_MCP_REGISTRY_URL,
X-HobStack). On first start config.MoveLegacyData moves ~/.foreman to ~/.hobstack (foreman.db -> hobstack.db, with -wal/-shm)
and leaves a symlink on the old path; store.RewriteDataRoot replaces the path in the agents' instructions, briefs, recurring
tasks and task_changes.path. The history stays as it was written (the old events have the actor "Foreman"; two real agents
are named that). The localStorage keys "foreman-*" move to "hobstack-*" in app.js. The default folder for new projects: ~/HobStack.
Done (local MCP catalog, spec in docs/superpowers/specs/2026-10-10-hobstack-mcp-catalog-design.md): the official registry
answers in 5-40 s to new searches, so mcpregistry.Catalog keeps the latest version of each server in
~/.hobstack/mcp-registry.db (a separate file, schema with user_version, rebuilt if broken). The first full sync
goes page by page (full_cursor + full_started in meta, resumed after a restart; a rejected cursor = restart from page 1), then
an update with updated_since = last_sync_at - 1 h (deleted/deprecated and the versions refused by normalize remove the row).
A goroutine in cmd/hobstack: at startup and every hour if Due (24 h). GET /api/library/registry searches locally when it is
ready (words with instr, exact name first, 30 per page), otherwise at the registry with a 60 s timeout; the response has catalog
(state/count/updatedAt/syncing/lastError); /registry/status and POST /registry/sync (202/409). UI: the status row
with Update now (poll every 3 s while it runs), cancellable search (api() takes signal; errors have status and data).
Done (Add skill from Claude and skills.sh, spec in docs/superpowers/specs/2026-10-10-hobstack-skill-install-design.md): limits of
200 files / 10 MB for skills; library_sources (migration 031) keeps the item's source. Package internal/skillsrc: skills.sh search,
the Official list from anthropics/skills, Fetch in two passes pinned to the folder's commit, local sources (Claude Code, claude.ai
synced, plugins), Fingerprint. Endpoints /api/library/skills/*; the prepared folders have a 30-min token; the install
publishes the item and optionally enables it; source/check|prepare|update replace the version with PublishReplaceStaged under the
item's lock. UI #/library/skill/add (Official / From your Claude), warnings for scripts and sensitive content, "Update
available" with a diff, daily check of the sources (CheckSources, at startup and hourly; ErrRateLimited stops the loop).
Done (no review when nothing changed): report_done skips the reviewer if the current run did not modify files and
did not run commands (runner.Manager.Activity, counted from stream-json during the run) and the reviewer's last decision on the
task was approved (team.skipReview); the report goes to the decider, the event review_skipped. After a rejection, at the first
report or with unknown activity, the reviewer gets it as before.
Done (pasted images): Cmd+V with an image in chat (it already existed), in the New task form (adds to Files) and anywhere in the task
modal (uploads to Files, like Upload; not on deleted tasks); static/js/paste.js (onPasteFiles: text pastes normally, the
generic name "image.png" becomes screenshot-HHMMSSmmm.png; fileThumb / releaseThumb: thumbnails on a blob URL in chips and in the list).
Done (changes through shell): agents with write get in the prompt the rule howEdits (files are changed only with Edit / Write,
not with cat >, heredoc, sed -i or scripts). Safety net, the package internal/gitsnap: when a run on a task that can write starts, Take keeps
HEAD and the already modified files in the agent's folder (with content, max 1 MB / 32 MB); at the end
(team.shellChanges, before the lock) Changes compares with the current state (git status + the commits made in the run, hash-object,
diff through git diff --no-index) and adds the files changed otherwise, with Tool "Shell" (create / edit / delete, max 100). Without a git repo it
does nothing; ignored files are not seen; an agent that works in the same folder at the same time may appear too.
GIT_OPTIONAL_LOCKS=0 so it does not take index.lock. UI: the "shell" label (shellTag) in Changes and in the file modal list (modifiedView.shell).
Done (readable chat): the user's messages stay plain text, but the ``` blocks become colored code (md.userText); a user message over 12 lines / 1200 characters and
the agents' code blocks over 18 lines are shown collapsed (md.collapsible,
the .fold* classes: 10 / 14 lines, "Show all · N lines"). The input field grows with the text up to min(45vh, 360px).
Done (several pasted files): Firefox gives the page only the first file copied from Finder / Explorer (verified with Firefox 157;
Chrome gives them all). On a paste with files, paste.js (fromSystem) asks the server for the files in the system clipboard
(package internal/clipfiles: JXA / NSPasteboard on macOS, PowerShell Get-Clipboard -Format FileDropList on Windows,
wl-paste / xclip text/uri-list elsewhere; max 50) through POST /api/clipboard/files and /api/clipboard/file (only POST with JSON;
the content only for a path that is in the clipboard right now, a regular file, max 50 MB). They are taken from there only if there are
more than the browser gave and among them is the browser's first file; otherwise (screenshot, error) the browser's
stay. Works in chat, New task and the task modal.
Done (the lead and recurring tasks, spec in docs/superpowers/specs/2026-10-16-hobstack-lead-recurring-design.md):
leads and roots have list_recurring / create_recurring / update_recurring / delete_recurring (team/recurring_tools.go);
changes only in a run started from a user message (requestOf; Full autonomy does not count), only for
themselves, the direct team or the first stage (root), and only on the tasks in their zone. The occurrences go as for the
user's tasks. recurring_tasks.created_by (migration 032), "Created by <agent>" in the Recurring panel; the trim and the limits of the
title / description are in team (RecurringInput.clean), shared with the UI.
Done (steps for the user only when really needed): user_steps (report_done) are only what the agent could not do and
maybe only a human can (visual check, account, device); the commands, tests and checks it runs by itself and says so in the
report (howLeftForUser, the description of user_steps). With Full autonomy the prompt adds howAutoSteps, and the steps (task_todos kind
step) no longer go into "need you" (store.ListFillIns(pid, withSteps=!autonomy)); they stay on the task, in Your steps.
Done (shell for code agents): the wizard (setup.safeTools = write, shell, git) proposes shell to agents that write or test
code, so they can run their tests and the build; web stays only with the user (and in the wizard's chat). The new agent from the
canvas starts with write + shell, like the New agent form.
Done (files committed on a task): gitsnap.Changes also returns the files that only went into a commit made in the run (already
modified at start, the same content; the new HEAD descends from the old one, so not reset/checkout back), with the diff from the
commit (Change.Committed, Tool "Commit" in task_changes); in the UI the "commit" label (commitTag, modifiedView.commit).
Done (writes outside the folder): an Edit / Write / MultiEdit / NotebookEdit denial on an absolute path outside the
agent's folder (team.writeOutside) no longer makes an access request in Needs you (the user has nothing to approve), only the denied
event stays on the task; howEdits says that temporary files and test scripts also stay in the agent's folder, not in /tmp or ~/.hobstack.
Done (own columns beside the standard ones, spec in docs/superpowers/specs/2026-11-02-hobstack-stages-beside-columns-design.md):
the board always has Queued | In progress | <stages> | Review | Done; the stages are optional stops (from the board: Assignee
"<stage>: first free agent" or "+ Add a task" on the column; the lead: create_task with stage). tasks.via_stages (migration 033):
Send back returns to the stage only the tasks that went through stages; dragged to Queued, the task leaves the stages.
The own columns are reordered by dragging their header on the board onto another own column (stage-order.js moveStage, tested;
saved with the same PUT /api/projects/{id}/stages as the Columns panel); the standard columns do not move.
A lead's create_task into a stage with no agents makes a standalone task (no parent): it waits in the column until the user
assigns it, and the lead's own task (e.g. a recurring import from Jira) does not wait for it; a stage with agents keeps the subtask.
Done (tab title): "<Project> · <Section> — HobStack" (app.js updateTitle).
Done (versions and in-app update, spec in docs/superpowers/specs/2026-11-05-hobstack-self-update-design.md):
tags vX.Y.Z (the first v1.0.0), config.Version through -ldflags (a plain go build = "dev"; scripts/build.sh puts git describe),
`hobstack version`. On a tag push, .github/workflows/release.yml runs the tests and scripts/build-release.sh (archives
hobstack_<ver>_<os>_<arch>.tar.gz/.zip + checksums.txt) and publishes the release (the notes = the annotated tag's message). The package
internal/selfupdate: the list of releases from GitHub (config.UpdateRepo, /releases?per_page=30, the highest version that is not a draft / pre-release; not /releases/latest, which is the last one published) at startup + hourly, Newer by semver; Update:
sha256 from checksums.txt, the binary in <exe>.new, probe `version`, the old one -> .prev, team.Hold until no run is running anymore,
a VACUUM INTO copy in ~/.hobstack/backups (the last 3), restart through selfupdate.Reexec with --no-open. UI (update.js): modal on
entry with the version and the notes (Later / Skip this version), the badge in the top bar (ui.setTopbarExtra), Settings > Version;
/api/update*.
Done (automatic update + Settings sections): Settings > Updates "Update automatically" (app.json autoUpdate, off by default; PUT
/api/update/auto, refused on local builds: only release versions, web.SetUpdater autoOK). cmd/hobstack autoUpdate looks every minute and
calls Updater.StartAuto once selfupdate.AutoDue (a newer installable release, not skipped, state idle, no agent working for AutoIdle = 5 min;
a failed update waits for the user). StartAuto never holds the team while waiting (restartWhenIdle gentle: Hold only at a moment with no
run, re-checked after the hold); Status.Auto. Before the restart main records app.json autoUpdated {from, to, at}: Settings shows "Updated
automatically from vX" and the first page on the new version a toast. "Skip this version" moved to the server (app.json skipVersion, PUT
/api/update/skip; the old localStorage key is migrated once); GET /api/update adds autoUpdate / autoSupported / skipped / autoUpdated. With
auto on, the update window does not open by itself and the badge reads "vX installs when idle". Any page reloads when the server comes
back with another version. Settings (settings.js) is a menu on the left with one section at a time (#/settings/<general|interface|
notifications|accounts|commands|updates>, replaceState on switch; a row of links under 760 px); app-settings.js has settingRow / toggle /
sectionHead (rows with the control on the right) and the General / Interface / Notifications sections.
Done (Claude Code from the app, spec in docs/superpowers/specs/2026-11-05-hobstack-claude-setup-design.md): HobStack starts
even without claude (claudecli.Find: PATH, ~/.local/bin, npm global...; team.Hold is a counter, shared with the update;
runner.SetClaude after the install, runner.ErrNoClaude while it is missing). The start page claude-setup.js: Install (the official installer, live output),
Add to PATH (Windows: the user PATH; macOS/Linux: ~/.zshrc / ~/.bash_profile), Log in (terminal with claude auth login);
/api/claude*. With no command (double-click) the binary does start; on error in its own console (Windows) it waits for Enter.
Done (icon, no terminal, start at login, spec in docs/superpowers/specs/2026-11-05-hobstack-background-design.md):
assets/hobstack.ico + cmd/hobstack/rsrc_windows_amd64.syso (scripts/winres, stdlib only), favicon.png. On Windows the release is a
GUI exe (-H windowsgui, no window; a windowless console through cmd.exe CREATE_NO_WINDOW + AttachConsole, inherited
by the agents' commands) and writes to hobstack.log (errors in a MessageBox); started a second time it opens the instance
that is running; the icon next to the clock (cmd/hobstack/tray_windows.go, Shell_NotifyIconW: click = Open, menu Open / Quit).
internal/autostart (Run key / LaunchAgent app.hobstack / XDG autostart; on by default once per release version, the
autostart-chosen marker in the data folder keeps the choice; when on, the entry is moved at every start to the current exe) and Quit in Settings > App (/api/app*).
Windows installer: installer/hobstack.nsi (NSIS, no admin, folder of choice, Desktop / Start menu shortcuts, uninstaller),
built in scripts/build-release.sh; hobstack.portable next to the exe = the data in <folder>/data (config.InstallDir, a move
from ~/.hobstack through config.MoveToInstall); `hobstack quit [--force]` stops the running instance.
Done (macOS and Linux like Windows, spec in docs/superpowers/specs/2026-11-05-hobstack-background-design.md): macOS:
the menu bar (cmd/hobstack/menubar_darwin.go, cgo + Cocoa; start in a goroutine, [NSApp run] on the main thread),
a universal HobStack.app in HobStack-<v>.dmg (scripts/build-mac.sh, job `mac` on macos-latest; afterSwap re-signs the
bundle after an update), PATH from the login shell when started without a terminal. Linux: tray through fyne.io/systray
(StatusNotifierItem) and `hobstack install` / `uninstall` (menu, Desktop, ~/.local/bin, data next to the exe). After
starting a release version, <exe>.prev is deleted (selfupdate.CleanupPrevious).
Done (refused skills): claude allows by itself the skills from plugins (Library) without allowed-tools and refuses
the ones that come with Claude Code (e.g. claude-api) or give themselves tools through allowed-tools. "Skill" does NOT go into allow: a skill
with allowed-tools would bypass the permissions (verified with claude 2.1.328, an agent without Shell ran Bash through a skill). One card
per skill (detail normalized to {"skill":"<name>"}, team.SkillOfDenial / SkillDetail, merged by detail in store);
the card "<agent> wanted the skill "x"" has "Add "x" to this project": POST /api/access/{id}/install-skill if it is in Library,
otherwise #/library/skill/add?project=<pid>&q=<name>. Any install of the skill in the project (card, Add skill, PUT library)
calls team.SkillAvailable: its cards close and the agent gets the note with "hobstack-library:<name>".
"Open <agent>" from Needs you (access requests, blocked tasks) stays on the page and opens the agent's panel on Details.
Done (own files, spec in docs/superpowers/specs/2026-11-05-hobstack-own-files-design.md): an agent deletes without
asking what it created itself (task_changes kind create, in its folder, uncommitted in git): the MCP tool delete_files and, for
a plain `rm` stopped by Ask on files that are only its own, HobStack deletes in its place with no card (team/own_files.go).
Done (clean chat): the team's notifications (KindEvent: approvals, reports, send-backs) appear in chat only as a
short row (up to the first ": ", max 200; workspace.js eventNode), with T-N clickable to the task; the whole text stays in
Conversation on the task. The markdown code blocks and the user's messages have the Copy button (md.js codeBlock).
Done (deleting agents with finished tasks, spec in docs/superpowers/specs/2026-11-05-hobstack-delete-agents-design.md):
agents.deleted (migration 034); store.DeleteAgent deletes the row with no tasks, marks deleted (and frees the name) with
tasks that are only done, refuses with OpenTasksError (T-N) otherwise; ListAgents hides them, their tasks appear unassigned, reopened ones
become Blocked. Board without the All tasks / Mine / folders filters; click on an agent in Team = the drawer on Chat.
Search on the board (workspace.js taskSearch): title without diacritics / capitals or number (T-215, 215), Esc clears; with a
search, Done shows all the matches (no "Show N more").
Done (visual files, spec in docs/superpowers/specs/2026-11-08-hobstack-visual-files-design.md): at the end of a run on a
task, the images / SVGs / PDFs created in the run are attached by themselves (team.attachVisuals, max 10 x 10 MB); the MCP tool
attach_files (all agents; on a task = task_files, in chat = an agent message with attachments); no duplicates for an
unchanged file; the rule howVisuals. task_files.source / attachments.source (migration 035); Open / Show in Finder (Explorer) on
the files in Files and in chat (POST .../open|reveal, the original while it exists, otherwise the copy; Open only safe types); SVG with preview as <img>.
Pictures in chat open in a modal (image-viewer.js: the arrows move between the pictures in chat, Esc / click on the background closes,
Open / Show in Finder / Download), not in another tab.
Paths in chat messages (paths.js: in text and `code`, not in ``` blocks) become a link if they exist in the project: POST
/api/projects/{id}/paths verifies them (absolute only in the project's folders and its files; relative to the agent's folder,
then to the others; a name / a tail that matches a single file from the list; :line ignored), click = POST /reveal
(the file selected in Finder / Explorer, a folder opens). A file from the code list (the /paths response has folder + file, web.codeRef)
opens in the code explorer at the line from the path (Checkout.tsx:42 selected and centered; openCodeExplorer start / goTo);
Cmd/Ctrl+click stays Show in Finder; folders and files outside the list still go to Finder. Ranges (:64-68) are recognized and
selected. Paths are also searched in the linked projects, after the project's own (resolveIn, linkedFolders); a file from
there has "project" in the response and opens that project's explorer, with the agents from here for Ask (absolute path).
Done (agents ask for MCP servers, spec in docs/superpowers/specs/2026-11-08-hobstack-agent-mcp-install-design.md): the MCP tool
install_mcp (all agents) makes a request (mcp_requests, migration 036; max 5 open, a name from Library = enabling it);
the user ALWAYS approves it in Needs you, even with Full autonomy (the exact command, optional keys, Install / Decline; Install =
web.createMCP, the same path as Library > MCP > Add server, only in the request's project); the agent learns through a note in the queue.
Exception: a lead / a root in a run started from a user message in chat (requestOf, like create_recurring;
Full autonomy does not count) installs directly, if the server needs no keys (team.SetMCPInstaller -> web.installForAgent, with the probe;
a failed probe = team.MCPTestError, the request still goes to Needs you; a name from Library is only enabled). The new item has
MadeBy = the lead and source_project_id = the project (set after publishing); the item's page shows "Made by <agent> in <project>".
Done (Stop on agent / task, no Stop team): POST /api/agents/{id}/stop (the Stop button in the "is working" block in chat),
POST /api/tasks/{id}/stop|resume (the ⋯ menu on the card and the modal). team/stop.go: activeRun.userStop; at the end of the stopped run the
task stays in Queued with tasks.stopped (migration 037), "Stopped by you" on the card, Reconcile skips it (the agent moves to the
next task); Resume, dragging to Queued or into a stage resume it; SaveTask clears stopped when the task leaves Queued.
A queued task not yet started can be stopped directly. A stopped chat run leaves the row "Stopped by the user." in chat.
Tasks that wait for an answer / an approval / sub-tasks stay In progress, as with Stop team.
Done (macOS Developer ID signing + notarization, only in GitHub Actions; guide in docs/macos-signing.md): scripts/build-mac.sh
without MACOS_SIGN_IDENTITY stays ad-hoc (nothing is configured locally); with it, it signs the binaries in the tar.gz, the .app and the
.dmg (hardened runtime, timestamp) and notarization is mandatory (MACOS_NOTARY_APPLE_ID / _TEAM_ID / _PASSWORD, otherwise an
error): notarized .dmg + staple, the binaries sent in a zip (the tar.gz files unchanged), at the end spctl. The `mac` job
imports the certificate (the secrets MACOS_CERT_P12, MACOS_CERT_PASSWORD) into a temporary keychain with `security`, only if
the secret exists; without it the build is ad-hoc. The in-app update re-signs ad-hoc (no quarantine, Gatekeeper does not check).
Done (Brainstorm, spec in docs/superpowers/specs/2026-11-11-hobstack-brainstorm-design.md): the Brainstorm tab on the project (#/p/<pid>/brainstorm/<topic>,
static/js/brainstorm.js; the topics appear like channels). The brainstorm_* tables (migration 038, internal/store/brainstorm.go): topics, participants,
rounds (the user's message), cards (one card per agent per round, status waiting / running / done / stopped / failed / skipped), files, sessions.
Each participant answers a message with a card: an idea, a wild one or a question with 2-5 options + Other (max 2 questions per agent per round), through the
MCP tool brainstorm_reply (the run's only tool; if it does not call it, the final text becomes an idea, the first row being the title). The runs are
read-only, with a separate Claude session per (topic, agent) in brainstorm_sessions (deleted when the account changes). Reconcile starts a card
only when the agent is free (no non-stopped Queued task, no notes; on pause other agents' notes do not block it) and not on archived topics;
it also works with the team stopped (Stop team does not stop the brainstorming runs), like chat; a failed account = card Failed + pause, and until Start team only the cards touched by the user after the error start (Retry, Run now, new message; team.cardHold, only in memory); "Run now" goes ahead of the queue. Stop = card Stopped
with Retry; removed or deleted agents -> Skipped (an agent with cards is deleted only as history, deleted = 1); Recover puts running cards back in waiting. The topic's attachments stay in
projects/<pid>/brainstorm/<topic>/ (--add-dir). Outputs: Pick; Save to Files (brainstorm-<tid>-<slug>.md in Files, overwritten through a temporary file + rename); Send to lead (a
user chat message to a lead, with the link "Topic: #/p/<pid>/brainstorm/<tid>"). The questions do not appear in Needs you, only as a badge on the tab. API:
/api/projects/{id}/brainstorm, /api/brainstorm/{tid}..., /api/brainstorm/cards/{id}/{action}; the SSE event "brainstorm" {topicId} (0 = several topics).
Done (Brainstorm: combine and tiles, spec in docs/superpowers/specs/2026-11-12-hobstack-brainstorm-combine-design.md):
the ideas of a round are equal tiles (4 / 2 / 1 per row, the agent's color on top, a plain excerpt from markdown); click = the
idea's modal (static/js/brainstorm-idea.js: full text, Pick, Another idea, the arrows between the row's tiles, Esc). Two
finished ideas (idea / wild, and the combined ones) are ticked and combined from the bottom bar ("N selected · Combine with <agent> ·
Clear · Combine", active only with exactly 2; by default the author of the first tick): POST /api/brainstorm/{tid}/combine -> team.Combine
creates a waiting card with the sources (migration 039: brainstorm_cards.source_a / source_b / edited), in the round of the newest
source; the run (prompt.BrainstormCombineTurn) has no session and no questions (brainstorm_reply only idea / wild). The card appears in the
"Combined" row under the round, with "Combined from: A + B" (link: scrolls to the source); the sources have the label "Merged" (store.MergedSources
on read, only while a finished or in-progress combined one exists). Edit in the modal on the combined idea (team.EditCombined, POST
cards/{id}/edit) keeps the user's text and sets "Edited"; it starts no run.
Done (pictures in README): the board (hero, under the description) and the section "## Screenshots" (task, team, chat, projects) from
docs/images/*.png. The pictures come from the landing page (hobstack-landing/app/src/assets/hs-*.png), shrunk with sips to 1600 px
width (~1.6 MB all); they are design captures with demo data ("Meridian Auto"), not from the real app.
Done (own window on macOS, spec in docs/superpowers/specs/2026-11-18-hobstack-app-window-design.md): HobStack opens by default in an NSWindow with
a WKWebView (cmd/hobstack/window_darwin.go, Objective-C next to the menu bar) on the UI at 127.0.0.1; window_other.go = browser (Linux).
The preference "Open HobStack in"
(App window / Browser, Settings > App) and the size / position / zoom in <data>/app.json (internal/appprefs, saved with a
delay on move / resize / zoom). main.openUI decides window or browser; a second start = POST
/api/app/show (old version: browser); after an update --show-window only if the window was open (restartArgs). In the window:
the Dock icon comes from Info.plist in HobStack.app, and outside the bundle (local build, tar.gz) from dockicon.png
(NSApp.applicationIconImage, hsSetDockIcon); the menus HobStack / Edit / View (Back, Forward, zoom) / Window, confirm / alert / prompt as sheets, NSOpenPanel for
input file, other origins and target=_blank in the system browser; when closed it hides (the page stays), leaves the Dock; a click on the Dock
reopens it; Quit from the Dock / logout = a clean stop (NSTerminateLater). The UI knows about the window through window.hobstackApp: a[download]
goes through POST /api/app/download (the server calls its handler, ~/Downloads, "name (2).ext") + /api/app/reveal.
Done (own window on Windows, plan in docs/superpowers/plans/2026-11-19-hobstack-app-window-windows.md): a Win32
window + WebView2 through github.com/wailsapp/go-webview2 (pure Go, the release stays CGO_ENABLED=0; cmd/hobstack/window_windows.go),
on its own thread (LockOSThread, COM STA, per-monitor DPI), the WebView2 data in <data>/webview2. Without the WebView2 Runtime
(webviewloader) = browser and the reason in Settings. X / Alt+F4 / Ctrl+W hide the window, Ctrl+, = Settings; the rest of the
shortcuts are WebView2's. External links, target=_blank, window.open and the title go through window_shim.js (injected,
JSON messages to Go, verified by parseBridge in window_logic.go: http/https to another origin, the /api/ files opened
with target=_blank and mailto, re-escaped; only in the main page, after the page's handlers). A WebView2 that does not start
(error / 20 s) = one more try after 2 s, then browser until restart; the library does os.Exit after the error callback,
so onError closes the window and stays in the message loop. Before the restart after an update closeWindow closes the
controller (vtable Close) so the new process finds <data>/webview2 free. WM_DPICHANGED = RasterizationScale;
hidden / minimized = PutIsVisible(false). The WEBVIEW2_* set by the library are removed from the environment (the agents do not inherit them).
The second start calls AllowSetForegroundWindow before /api/app/show. Not yet tested on a real Windows machine.
Done (system notifications, spec in docs/superpowers/specs/2026-11-19-hobstack-notifications-design.md): the package
internal/notify (Watcher, logic only): "<Project> finished" / "is waiting for you" when a project that ran at least one run on a
task sits stopped for 60 s (pause = stopped; a new run cancels), "<Project> needs you" for the new items in Needs you (stable
key per card, gathered for 10 s; "waiting" no longer comes if "needs you" left just then). At startup what exists is "seen".
web.NotifySnapshots (the same sources as "N need you", the short row per card), Viewing (POST /api/app/viewing from viewing.js:
the open project + focus, expires at 45 s; then nothing is sent). Switches: Settings > App (app.json notifyDone /
notifyNeeds, PUT /api/app/notify) and per project in Instructions (projects.notify, migration 040, PUT /api/projects/{id}/notify).
cmd/hobstack/notify_loop.go every 5 s (each notification in the log); macOS: UNUserNotificationCenter in HobStack.app (click =
the project), otherwise osascript with no click; Windows: the icon's balloon (NIF_INFO, click NIN_BALLOONUSERCLICK); Linux: notify-send
(--action --wait, not on old versions). Click = openUI on url#/p/<id>; an already open window moves to the hash (windowHash).
UNUserNotificationCenter and the Windows balloon not yet tested (verified on macOS only the osascript path).
Done (project tabs, spec in docs/superpowers/specs/2026-11-19-hobstack-project-tabs-design.md): project-tabs.js,
on the top bar's first row (ui.topbar -> tabStrip) on all pages; with the tabs off only the current project's tab shows, and the tab's
tooltip carries the project's state (status, category, need you). The open project enters
the queue by itself (max 8, the oldest that is not current leaves); x / middle click closes (the current tab -> the neighbor); each
tab remembers the last address in the project; Cmd/Ctrl+1..9; colored initial, teal dot (Running) and amber number (needsCount),
re-read every 15 s. localStorage "hobstack-tabs" / "hobstack-tab-routes" / "hobstack-tabs-off" (Settings > App "Project tabs").
Settings > App "Close tabs I haven't opened for" (Never / 1 h / 4 h / 12 h / 1 day / 3 days / 1 week; "hobstack-tabs-max-age"): each
tab keeps when its project was last on screen ("hobstack-tab-seen", the current one refreshed on every redraw / every 15 s) and the older
ones close on their own, never the current one; only Monday-Friday time counts (weekdayMs, local time), so tabs do not close over the weekend,
and "1 week" = 5 weekdays (the old 7-day value is mapped); a tab with no time yet starts counting then (project-tabs-logic.js pruneTabs, tested).
The tab's x always keeps its place (visibility only), so the tabs do not move on hover.
The transition between pages (app.js route): the new page is drawn hidden (.view-pending, absolute over #view) while the old one
stays on screen faded (.view-leaving, only under the top bar: .ws-body on a project); when r.view ends (or after 2.5 s)
the old one leaves, scroll to top and an opacity fade (no transform: it would move the fixed elements). The thin .route-progress bar
appears after 120 ms. Everything off with prefers-reduced-motion.
Done (light task list): GET /api/projects/{id} sends the tasks without description / result / feedback (the board
does not show them; the modal takes the whole task from /api/tasks/{id}); a project with 475 Done tasks: 2.3 MB -> ~0.37 MB. Done
stays paginated on the page ("Show N more"); server-side pagination (groups by threads, search) only if still needed.
Done (Finder in front): on macOS the folders / files opened from HobStack (the links in chat, Show in Finder) go
through opener.Native = cmd/hobstack/finder_darwin.go: NSWorkspace (openURLs with activates / activateFileViewerSelectingURLs)
after yieldActivationToApplication to Finder (macOS 14+). With `open` from the background Finder became active, but its window
stayed under the HobStack window. Without cgo / on other systems: the system commands, as before.
Done (Windows window at DPI scale): everything looked small at 125% / 150% because go-webview2 v1.0.23
(ICoreWebView2Controller3.PutRasterizationScale) sends a pointer instead of a double, and Embed turns off scale detection
(raw pixels), so the page stayed at 1.0. window_windows.go putRasterScale calls the vtbl directly with
math.Float64bits (like PutZoomFactor; correct only on amd64, the only Windows build), at startup and at WM_DPICHANGED,
with a log on error; scaleFromDPI (window_logic.go, tested) = DPI / 96. GetRasterizationScale from the library is correct (out pointer).
Done (Library defaults, spec in docs/superpowers/specs/2026-11-25-hobstack-library-defaults-design.md): "Default for all
projects" on a published item (library_items.is_default, migration 041): it goes into all projects on the latest version.
store.EffectiveInstalls = the project's rows + virtual installs (FromDefault) for the published defaults without a row;
EffectiveSecrets = the global keys (library_default_secrets, a fallback for any project that has the item) overridden by
the project's values. Build / inputsHash, recordLibraryUses, install_mcp and the Library page in the project use them.
Turning off in the project = an enabled 0 row (DisableInstall); turning on the flag deletes the enabled rows (they move to
default), the turn-offs stay; InstallWithSecrets on a default deletes the row (all install paths turn the default back on); Install (Publish, the
source project) no longer turns a turned-off row back on and does nothing on a default. install_mcp on a turned-off default = a request in Needs you.
PUT /api/library/{id}/default {default?, secrets?, clear?} (on turn-on: SkillAvailable in the projects that get it);
itemView.defaultSecretsSet / offIn, projectLibraryView.fromDefault, secretView.global. UI: the toggle and "Global keys" on
the item's page (removing the flag asks for confirmation), the Default label in the lists and in Instructions > Library ("Latest vX", "global").
Done (tabs in Instructions): the page #/p/<id>/edit has the tabs General (Brief, Folders) | Team (How the team works, Agent
sessions) | Linked projects | Commands | Skills | MCP servers | Tools (Tools only when the project has tools), centered, no side column;
General and Team in two columns from 1200 px, the other tabs one column (max 880 px). The first four are panes of the one form (Save sends them all; an invalid field shows its tab first), the Library ones
show the number turned on; ?tab=team|links|commands|skills|mcp|tools in the address (changed through replaceState, the panes stay in
the page, so unsaved fields are not lost). libraryInstalls(pid, kind, onRows).
Done (always-loaded skills): a skill otherwise loads only when its description matches (verified: the 3 defaults
had not been called at all). "Always load": the global flag library_items.always_load (on the skill's page, under Default for all projects;
PUT /api/library/{id}/default {alwaysLoad}) and the project's choice library_always (migration 042; Instructions > Skills, "global" /
Reset; PUT /api/projects/{id}/library/{item}/always {on: true|false|null}, null = follows the flag). store.AlwaysLoadIn decides;
library.Build puts in the turn the line AlwaysLoadLine ("load each of these with the Skill tool, unless it is already loaded in this
conversation": in a resumed session it does not reload). Only the skills turned on in the project. Verified with claude 2.1.332: it calls Skill first.
Done (project memory, spec in docs/superpowers/specs/2026-11-27-hobstack-project-memory-design.md): facts and
decisions with a key (area.topic), a one-line summary (max 140), optional text (max 4000), author, task and history
(project_memory / project_memory_versions, migration 043; store/memory.go, max 200 active per project). The MCP tools
remember / recall / search_memory / forget (team/memory.go) for all agents, and in chat; not for the draft, wizard, brainstorming.
The index (prompt.MemoryIndex: pinned, then recent; max 40 rows / 3000 characters, "N more") goes into the turn next to the Library
lines, not into the system prompt (sessions stay); brainstorming sees it without tools. The rule howMemory in the system prompt.
An entry pinned by the user cannot be changed / deleted by agents (an error that tells them to notify the user); a write on a
deleted key revives it unpinned, and Restore / Undo keep the pin. API /api/projects/{id}/memory, /api/memory/{id}...
(409 on an existing key); the Memory tab (memory.js, #/p/<pid>/memory/<id>: a table Key / Fact / Agent / Task / When with a filter by key area
(the part before the first "."), and an inspector on the right with the selected entry, Edit / Lock / Delete inline and the history;
container queries: below 1080 px of width, e.g. with the agent drawer open, the inspector sits above the table), the SSE event "memory". The active list has inIndex
(prompt.MemoryIndexShown, the same limits as the index); when they do not all fit, the tab shows the warning "The memory index is
full" and the label "Not in turn" on the entries left out. Verified with claude
2.1.332: the lead saved a decision from chat by itself, and a new session answered from the index.
Done (funny names for new agents): static/js/agent-names.js (AGENT_NAMES, 159 names from docs/ideas/agent-names.csv,
max 40 characters, no "You"; randomAgentName(taken, avoid) picks a free one, otherwise "New agent N"). The New agent page comes with the
proposed name and the 🎲 dice in the field (another name; it does not count as touched, so the AI draft can replace it); the new agent on the canvas also takes a name from the list.
Done (agents' context, spec in docs/superpowers/specs/2026-11-28-hobstack-agent-context-design.md): migration 044,
projects.task_sessions + context_limit (Instructions > General "Agent sessions": a new Claude session per task, auto-clear over N
tokens, 0 = off). The table task_sessions (task, agent -> session; store/task_sessions.go) and team.sessionFor (sessions.go): a run
with no task or the setting off = the agent's session; an existing session on the task = resumed; a task started before the setting (has finished runs,
nobody has a session on it) = the agent's session once, with --fork-session; otherwise a new session; never another
agent's session. messages.task_id (also in migration 044, store.Message.TaskID): the answers to ask_user (q.TaskID), the approvals that wake
the agent (wakeAgent: commands, Enable Shell, skills) and the Reopen note with no stage (noteOnTask) belong to the task; chat, comments
and notifications stay NULL. With a session per task, the run on a task gets only its own notes (notesOf), the notes with no task (and those
whose task is no longer Queued / In progress at the agent: chatNotes) first start a chat run (the task stays Queued), and on pause
they wake the agent only the user's messages with no task; with the setting off, as before. In
startRunOpts, any run on a task with no session to resume gets on an already worked task "Earlier attempt on this task" (report and files; the feedback is in TaskTurn), and with the setting
off (the agent's session is also cleared at the threshold); only with a new session on the task: "Requested in chat:" (the message from the
"requested" step, max 1500) first, then "Earlier work in this thread" (PriorBlock). start_task asks for a self-contained description (the task
can start on a new session, with no conversation); NotifyTurn has "Parent task T-N". runs.context_tokens / context_window (runner) and agents.context_tokens / context_window / handover_due;
UI: ui.contextChip, a chip "CONTEXT 182K / 1M" with a fill bar against the auto-clear threshold (or the model window; amber from 80%, red at the limit) in the chat head, compact in the task modal. Over the limit, handover_due: a
HandoverTurn turn (the agent saves its lessons / plan with remember, expires_in_days for what is temporary), then
store.ClearAgentSession (like New chat) and the note "Session cleared at <N> tokens..." (without "lessons saved" if the handover did not reach
done); with the threshold turned off in the meantime, handover_due is only deleted. The context ignores assistant messages with usage 0. The keys lessons.<agent>. (prompt.LessonsPrefix, from
feedback) appear first in the agent's memory index. Memory has a TTL: ttl_days / expires_at (MaxMemoryTTLDays 90), remember with
expires_in_days, renewed on recall, a sweep every minute (team.expireMemory) = forget by HobStack with the reason "expired";
recall on an expired key says "expired on <date>". Stats: the cards "Sent back" (the Done tasks in the period sent back,
%) and "Avg context" (average runs.context_tokens per task / in chat), in StatsTotals (SentBackPct, AvgContextTask, AvgContextChat).
Done (skills from chat, spec in docs/superpowers/specs/2026-11-28-hobstack-chat-skills-design.md): in the chat with an agent,
`/` as the first character opens the list of the skills turned on in the project (GET /api/projects/{id}/skills, from library.Build.Skills:
exactly what goes into the plugin; held 30 s in workspace.js). Choosing writes "/<name> ". When the run starts, team.requestedSkills
looks for "/<name>" (and /hobstack-library:<name>) at the start of the messages written by the user (runOpts.Asks = team.userAsks from the
run's notes; the agents' notes do not ask for skills; with a new session on the task also the chat request that started the task) and
adds library.RequestedLine (loads the skill with Skill and follows it for that message); an unknown /x stays text. mentions.js
has a shared picker (attachPicker) for @ and / (attachSkills, slashAt, filterSkills: starts with, then contains).
Done (project map, spec in docs/superpowers/specs/2026-11-29-hobstack-project-map-design.md): the Map tab (#/p/<pid>/map/<key>,
static/js/map.js + static/map.css, both loaded with the tab) shows named Mermaid diagrams of how the project works, with markdown notes.
They are drawn on request by the cartographer (package internal/cartograph, modeled on internal/draft): a read-only run (Read / Glob /
Grep / LS + the MCP tools save_diagram / delete_diagram, Caller.MapRunID), one per project, 10 min timeout, works with the team stopped,
with --add-dir on the project's other folders and the linked projects' folders; the turn lists the folders with ids and the traffic between
the projects (store.LinkTraffic). Modes: full (Generate / Refresh; may delete), one (Refresh this), ask (+ Draw…, or the "What should it draw?" field on the empty page), fix (Fix with AI, with the
browser's parse error). Migration 045: project_diagrams (key, title, mermaid, notes, nodes JSON; max 12 per project) and project_maps
(drawn_at only after a successful full run, the last model and cost, last_error). Staleness per diagram (store.DiagramStaleness): tasks
done now with task_changes whose latest accepted / user_accepted is after the diagram's updated_at; amber from 5. Nodes with a file open the
code explorer (a linked project's file opens that project's explorer). API /api/projects/{id}/map (GET, POST {mode, key, ask, error, model},
/stop, DELETE /diagrams/{key}); the SSE event "map". Mermaid 11.17.2 (MIT) vendored in static/vendor/mermaid, securityLevel strict.
The canvas reaches the bottom of the window (notes under it); on open a small diagram is scaled up to fill it (fitView growOnly; a
large one stays at scale 1) until the user zooms / pans (view.moved); Fit fits it fully; Full screen (setFull) puts the title row +
canvas over the page (z 25, under the modals), refitted, Esc exits.
Done (two-row navigation, spec in docs/superpowers/specs/2026-11-29-hobstack-two-row-nav-design.md): the top bar
(ui.topbar / ui.projectTopbar, --topbar-h 113px) has two rows on every page. Row 1: logo, project tabs, + (focuses the field), and on a
project the team (the root lead first as a chip with idle / working / paused, then the avatars) and Start / Stop team; the update badge.
Row 2 (a grid: left | center | right): the main nav, the breadcrumbs or the project's sections (Tasks, Team, Files, Memory, Map,
Brainstorm, Stats as one group), the shared field (omnibox.js, max 640 px, centered in the window while the sides fit) and the page's
buttons at the right edge (Open, Instructions, + Task on a project; Open has "Code explorer" first, then, on a project with several folders, "Folder" (this project's folders as
"<name> — <path with ~>"), then Open in Folder / Browser / Editor). The breadcrumbs, the status chips and
"Chat with <root>" are gone from the project page. The field: Cmd/Ctrl+K focuses it from anywhere (the bar rises over the modals while
focused, body.omni-up); empty = recent projects; typing = the current project's tasks (the board's rule: title without diacritics or
T-N; open first, then Done by most recent; max 6) and the projects (max 5); Enter opens the task's modal / the project (Cmd/Ctrl+Enter
= new browser tab); with no match Enter sends the text to the root lead as a chat message and opens that chat. The Projects page keeps
its own table search instead (Cmd/Ctrl+K focuses it). The pure logic is in omnibox-logic.js, tested with
`node --test scripts/jstest/*.test.mjs` (Node 22; a directory argument does not work).
Done (promo demo kit, W-73 from Probe Videos): agentdash/.demo/ (gitignored) is an isolated demo instance. run.sh starts it with
HOME=.demo/home on port 7788, a fake claude in fakebin/ that streams stream-json and calls the app's own MCP, and HTTP(S)_PROXY on the closed
127.0.0.1:9, so there's no network. seed/ fills an empty DB through internal/store (`run.sh reset|stop|status`). promo-kit/ has brand.md
(palette, fonts, taglines, do-not list), flows.md (exact labels with file:line), 23 screenshots at 2x, 7 MP4s and the logos. Nothing
changed in internal/ or cmd/; the only repo change is the /.demo/ line in .gitignore.
Done (commands Claude Code cannot verify): with Bash allowed, claude still refuses (dontAsk = denied) a command it cannot
check, e.g. `rm` in the same command as `bash -c` / `$(...)` (verified with claude 2.1.332; each part alone passes, and with no deny
rules too). For an agent with Shell, a Bash denial that no command rule and no fixed deny explains (team.recordDenials) no longer
makes a card in Needs you (it had only Dismiss and left the task In progress forever): only the denied event; on a task the run's end
puts it back in Queued with a note to split the command or use a script (unverifiedNote, at most maxUnverifiedRequeues = 2 per task,
then the run ends as any run without report_done); in chat a note in the thread. The prompt rule howShellSimple for agents with Shell.
Done (onboarding, spec in docs/superpowers/specs/2026-11-30-hobstack-onboarding-design.md): onboarding.js. On #/ the first time, a 5-step
intro modal (what HobStack is, project = folders + team, the board, Needs you, ⌘K and tabs; Back / Next / Skip, Esc, arrows; the end
"Set up a project with AI" or "I'll look around"), never over the Claude setup page (app.js waits for claude-setup.claudeChecked; closing that
page calls maybeShowIntro) or the update window. Then each page shows once a tip card ("Got it") at the top of .ws-main / .page /
.settings-page, placed by app.js after every route and on a project's section change (before .lib-page / .lib-item, which redraw); the texts sit in onboarding.js TIPS by page key
(onboarding-logic.js pageKey, tested; add MCP / skill have none). No tips before the intro is done. localStorage "hobstack-intro-done" /
"hobstack-tips-seen"; Settings > App "Show tips again" clears both.
Done (MCP sign-in, spec in docs/superpowers/specs/2026-12-02-hobstack-mcp-oauth-design.md): remote MCP servers that need OAuth
(Atlassian and the like) are signed in from HobStack. A sign-in belongs to one project or to one Claude account (scope 'account', scope_id =
claude_accounts.id, 0 = Default); a project uses its own connected row, otherwise its account's (store.EffectiveMCPOAuth, projects.account_id
NULL = 0), resolved at every proxied request and at Build, so a project that changes its account uses the new account's sign-in at once.
Package internal/mcpauth: discovery (RFC 9728 protected resource, RFC 8414 authorization server), dynamic client registration, PKCE S256, the
resource check, one refresh lock per connection key store.MCPOAuthKey (item, scope, scope id: two projects on one account share one lock and
one refresh) and RefreshLoop (refreshes before expiry). Migration 046: library_items.auth and mcp_oauth; migration 047 rebuilt mcp_oauth keyed by
(item_id, scope, scope_id) (the 046 rows kept as 'project'; the OAuth scope column became oauth_scope); no FK on scope_id, so
DeleteProject / DeleteAccount delete their rows. Claude never gets the token: the project's MCP config points to the proxy
/mcp-proxy/<secret>/<projectID>/<name>, which adds a fresh token of the effective connection per request (a 401 = refresh + one retry; a final
401 signs out the connection actually used, only while the rejected token is still the current one). library.Build: connected = the proxy URL;
not connected = the server is left out, with SignInLine in the turn and Build.NeedsSignIn; runner Outcome.NeedsAuth comes from system/init. Team:
the card (access_requests kind mcp_auth, one per (project, server)) goes to Needs you and does not hold tasks; MCPConnected / MCPDisconnected(key)
act on store.MCPOAuthUsers (an account's connection: the projects on it with the item on and no own connected row; a project's: that project).
Routes: POST /api/projects/{pid}/library/{id}/oauth/start {scope: project|account} (account = the project's account), DELETE
.../oauth?scope=project|account, GET /oauth/callback ("Connected to <server> for <project>" / "for all projects on <account>"). The install-time probe
reports NeedsOAuth (the server is installed anyway, not connected). The item view's oauth.connections lists the accounts used by the projects with the
item (Default first), then the projects with connected (effective) / via (project / account / "") / accountName; the project library view's
oauth is the effective state + via. UI: Connect asks where (mcp-signin.js, a details menu: "All projects on <account>" first, "Only this project");
the Library item page lists Claude accounts then projects ("via <account>", "Own sign-in", "Not connected", Use own sign-in / Reconnect /
Disconnect); the Needs you card (accessView.accountName) and Instructions > MCP servers (library-cards.js signIn: on each turned-on remote
server the project's state, "Connected via <account>" with Reconnect / Use own sign-in / Disconnect, "Connected · own sign-in" with
Reconnect / Disconnect, otherwise Sign in needed + Connect and the last error; re-read on window focus); SSE event mcp_auth to the projects that use the connection.
An AUTH_TOKEN set by the user still wins (no OAuth then). Verified with the real Atlassian server (com.atlassian/atlassian-mcp-server, claude 2.1.333): sign-in from HobStack, then a run had it "connected" with 26 tools. Linear, Notion and Sentry advertise dynamic client registration too; GitHub (api.githubcopilot.com) does not (it stays AUTH_TOKEN).
Done (floating button, spec in docs/superpowers/specs/2026-12-03-hobstack-floating-button-design.md): Settings > App
"Floating button on the desktop" (off by default, applied at once) shows a round 48 pt HobStack button above all windows, on
every Space and over full-screen apps (cmd/hobstack/floating_darwin.go: a borderless, non-activating NSPanel at the status
level). Click = openUI (like Open HobStack in the menu bar); a press that moves 4 pt or more drags it, and the origin is saved
in app.json (floating, floatPos). floatOrigin (floating_logic.go, tested) keeps the saved origin only while the whole button fits
on a connected screen, otherwise the bottom-right corner of the main screen's visible frame, 24 pt from the edges. GET /api/app
has floating / floatingSupported, PUT /api/app/floating {on} (409 where not supported). macOS (cgo build) only; elsewhere the
switch is not shown (floating_other.go).
Done (Atlassian in Library): at startup web.SeedLibrary adds once per installation the published remote MCP item
atlassian-mcp-server (https://mcp.atlassian.com/v2/mcp, auth oauth, no project install, not a default), unless an MCP item on
the host mcp.atlassian.com already exists; the seeds table (migration 048) records it, so an item the user deletes is not added again.
Done (effort per agent): agents.effort (migration 049; "" = Claude Code's default, no flag) goes to claude as
`--effort <low|medium|high|xhigh|max>` on every run of the agent (team.args), so it changes without New chat; models.Efforts /
ValidEffort (from claude --help 2.1.337; haiku accepts the flag too), checked in team.CheckAgentFields, served in /api/info "efforts".
PUT /api/agents/{id} without "effort" keeps the saved one (agentInput.Effort is a pointer). UI: the Effort select (ui.effortSelect)
next to Model on New agent, in the agent editor and on each agent at step 3 of the wizard; the chat head shows "Sonnet (high effort)".
The wizard's propose_setup and add_agent take an optional effort (enum models.Efforts): the analyst's rule leaves it empty for most agents
(high for a lead / reviewer on hard work, low for mechanical work); an unknown value in the proposal falls back to "" like the model,
add_agent refuses it; AgentSpec.Effort travels in agent_requests.spec (JSON, no migration) and the Needs you card shows it. Not in the AI draft.
Next (separate sub-projects, each with spec + plan):
2. Library of agents reused between projects, team templates
3. Live approvals (--permission-prompt-tool), global "Live activity" feed
4. Runs & logs, Settings
After: service install, goreleaser, git worktrees.
Saved ideas (no spec): general chat on any page, which proposes changes with Apply/Undo (docs/ideas/2026-10-07-general-assistant.md);
self-hosted company admin, only limits and settings, no commands on machines (docs/ideas/2026-10-07-company-admin.md);
thin JetBrains plugin (the web UI in JCEF + opening files/diffs in the IDE) (docs/ideas/2026-10-07-jetbrains-plugin.md).
Turbo mode: clones of an agent on tasks in parallel, each in its own git worktree, merge at Done
(docs/ideas/2026-11-18-turbo-mode.md).

## Conventions
- `go vet ./...` and `go build -race` must pass.
- The JS in static/ is checked as a module: copy the file as .mjs and run `node --check` (on .js it does not catch syntax errors).
- Check the cross-compile: `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack` and `GOOS=windows go build ./cmd/hobstack`.
- Everything in the project is written in English: UI text, messages, errors, agent prompts, code comments, docs and commit messages. (Older code may still have Romanian comments; translate the ones you touch.)
