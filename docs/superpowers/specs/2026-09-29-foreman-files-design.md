# Foreman: easy working folder and attached files

Date: 2026-09-29
Status: design approved in chat. The user asked to go straight to implementation.

## Goal

1. **The working folder** no longer has to exist beforehand. The field is optional:
   - if you leave it empty, a folder is created automatically for the project;
   - if you type a path that does not exist, it is created;
   - the "Choose..." button opens the native folder picker dialog.
2. **Attached files:**
   - on the project, in a "Files" section seen by the whole team;
   - on chat messages (screenshots, documents).
   Agents can read them, including images and PDFs, with their `Read` tool.

## Decisions

- **The default folder** is `~/Foreman/<slug>`. The slug comes from the project name: lowercase letters, digits and `-`, no diacritics. For an empty name or one without valid characters, the slug becomes `proiect`. If the folder already exists, `-2`, `-3` and so on are added.
- **An explicitly given path** (absolute or with `~`) is created with `MkdirAll` if it does not exist. If it exists but is not a folder, you get a 400 error.
- **"Choose..."** calls `POST /api/pick-folder`. The server opens the native dialog:
  - macOS: `osascript` with `choose folder`;
  - Windows: FolderBrowserDialog through PowerShell;
  - Linux: `zenity --file-selection --directory`.
  Cancel returns 204. A system without a dialog returns 501, and `GET /api/info` reports `canPickFolder`, so the UI can hide the button.
- **The files** live in `~/.foreman/projects/<id>/files/`, so never in the project's repo. The name on disk is `<16 random hex>-<cleaned name>`.
- **In SQLite**, a new table `attachments`:
  - `id`, `project_id`, `message_id` (NULL for project files);
  - `kind` (`project` or `message`);
  - `name` (the original name), `stored`, `size`, `mime`, `created_at`.
  It is deleted in cascade with the project or the message.
- **Limit:** 50 MB per file and 200 MB per request.
- **Agents get access to the files:**
  - every run gets `--add-dir <the project's files folder>`. `Read` is already allowed; the 2026-09-29 test confirmed reading a text and a PNG from the added folder;
  - each turn's message contains the block `Fisiere proiect (le poti citi cu Read):`, with at most 50 project files, each with its full path and original name. The system prompt stays unchanged, so sessions do not reset with every new file;
  - a message with attachments reaches the agent as `<text>\nAtasat: <cale> (<nume>)`, one line per file.
- **Security:**
  - the upload is `multipart/form-data`, which a foreign page can send without a preflight. That is why multipart requests also require the `X-Foreman: 1` header, which the browser does not send cross-site without a preflight;
  - files are served with `X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox`;
  - `inline` is used only for images (png, jpeg, gif, webp), PDF and plain text. The rest are served as `attachment`, so an uploaded HTML does not run on the app's origin.
- **Deletion:**
  - deleting a file also deletes it from disk;
  - deleting the project also deletes `~/.foreman/projects/<id>/`, but never the working folder.

## API

| Route | What it does |
|---|---|
| `GET /api/info` | `{name, canPickFolder}` |
| `POST /api/pick-folder` | `{path}`; 204 on cancel; 501 if the dialog is not supported |
| `POST /api/projects` and `PUT` | optional `workdir`: empty means the default; a nonexistent path is created |
| `GET /api/projects/{id}/files` | list of project files |
| `POST /api/projects/{id}/files` | multipart with the `files` field (one or more) and `X-Foreman: 1`; 201 with the created list |
| `GET /api/files/{id}` | the file's content |
| `DELETE /api/files/{id}` | 204 |
| `POST /api/agents/{id}/messages` | JSON `{text}` as now, or multipart with `text`, `files` and `X-Foreman: 1` |

- Messages (`GET` on the thread, the `POST` response and the `message` SSE events) contain `attachments: [...]`.
- A file uploaded to the project triggers the `files` SSE event.

## UI

- **Project form:** the folder field is optional, with placeholder `gol = ~/Foreman/<nume>`. The "Choose..." button appears only if `canPickFolder` is true.
- **Workspace, the "Files" section:**
  - list with name, size, open and delete;
  - an "Upload" button;
  - drag & drop over the section.
- **Chat:**
  - paperclip button (multiple file input), image paste (Cmd+V) and drag & drop over the console;
  - the chosen files appear as tags with an x before "Send";
  - in messages, images appear as thumbnails (link to the original), the rest as links.

## Outside this slice

- Agents do not add files to "Files".
- Files are not versioned.
- There is no preview for types other than images.
