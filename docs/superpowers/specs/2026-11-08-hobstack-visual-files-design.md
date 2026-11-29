# Visual files reach the user (screenshots, images, SVG, PDF)

## Why
Agents take screenshots (tests, browser), and make SVGs, images and exports, but the user only saw them if the
agent put them in report_done. They want to be able to check them: on the task or in chat, with Open and Show in Finder / Explorer.

## What it does
- Automatically, at the end of every run on a task (team.attachVisuals, from finish, before t.work): files created
  or changed in the run (Write / Edit and through the shell, from gitsnap) with the extension png, jpg, jpeg, gif, webp, avif, svg, pdf
  are attached to the task (max 10 per run, max 10 MB each). Files ignored by git are not seen through the shell; for them
  there is the tool.
- The MCP tool attach_files (paths, max 20; notes only in chat), for all agents (except wizard / draft):
  - run on a task: task_files as with report_done files, for everyone working on the run's task (and the reviewer);
  - run without a task (chat): the copies go to the project's files as "message" attachments and appear in a message from the
    agent (text = notes or "Attached <name>").
- No duplicates: a file with the same original path, the same size and unchanged since it was attached is skipped
  ("Already attached, unchanged"); a changed one comes in as a new version.
- The howVisuals rule in "How you work" for all agents: whatever can be seen gets attached with attach_files; screenshots
  and exports stay in the agent's folder, not in /tmp.
- task_files.source and attachments.source (migration 035): the original path, absolute.
- POST /api/task-files/{id}/open|reveal and /api/files/{id}/open|reveal: the original while it exists, otherwise the copy
  (the response says original true/false). Open only for types that don't launch anything (images, PDF, text, office,
  media, html); the rest only Reveal. Reveal: open -R (macOS), explorer /select, (Windows), xdg-open on the folder (Linux).
- UI: Open / Show in Finder (Explorer / folder) on the rows in Files and in the preview (task-files.js), under the attachments
  in chat (workspace.js attachmentNode); static/js/open-file.js. The SVG has a preview as <img> (its scripts don't
  run there); HTML stays without a preview.

## Decisions
- The copy stays (snapshot), as with report_done: the file in the project can change or be deleted.
- No automatic attaching in chat: runs without a task don't modify files.
