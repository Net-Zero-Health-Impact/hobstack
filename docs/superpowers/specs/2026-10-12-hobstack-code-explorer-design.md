# HobStack: code explorer (Cmd/Ctrl+P)

Date: 2026-10-12
Status: design approved in chat (sections 1 and 2).

## Goal

When you check what the agents wrote or want to show them a specific place in the code, you now have to leave HobStack
(editor, terminal) and copy the path and the line by hand. Files are visible only if they were modified on a task
(the file modal from the task).

We add a read-only code explorer, opened with a key combination on any page of a project: a tree
with the files of the project's folders, search by name, colored code with line numbers. From it you copy the path or a
line reference (`src/App.vue:12`, `src/App.vue:12-20`) and start the chat with the lead with the reference already written.

Out of scope (v1): editing, the "changed on task" marks in the explorer, URL links to a line, files of
other projects, search inside the files' content.

## UI

### Opening

- **Cmd+P** (macOS; there Ctrl+P stays with the text fields) / **Ctrl+P** (elsewhere) on any page of a project (`#/p/<pid>/...`: board, Team, Files,
  Stats, with or without the task modal open). We intercept the shortcut (`preventDefault`), so on the
  project pages the browser's print dialog no longer opens. Outside projects (Projects, Library, Settings)
  the shortcut does nothing (the browser keeps print).
- The **Code** button in the project's top bar (`title="Code explorer (⌘P)"`, Ctrl+P on other systems), next to the
  tabs.
- The same shortcut or Esc closes the explorer. Esc first closes the "⋯" list or the line selection, if they are
  open, then the explorer.
- The explorer sits above everything (including above the task modal and the file modal, higher z-index); on
  close the focus returns to where it was.

### Modal

A large modal (like the file modal, `max-width` ~1340px, height `min(880px, 100%)`), three zones:

- **Top: the search** "Go to file…", focused on open. It searches by name in the loaded list (the same order as
  `codefiles.SearchIdx`: the name starts with the text, the name contains the text, the path contains the text; on ties the shorter
  name), max 50 results in a list under the field. Up/down arrows choose, Enter opens the file (and
  shows it in the tree, with the parent folders expanded), Esc clears the search. Without text, the list does not appear.
- **Left: the tree**. One root per project folder (the folder's name), collapsed, except the one that
  contains the last opened file. Folders expand on click (and with the right arrow / Enter on the keyboard);
  folders before files, alphabetically. The opened file is highlighted. A folder with `truncated` has at the end
  the row "Only the first 20000 files are listed; use search". A folder with `error` shows the message in place of
  the tree ("Folder not found: <path>").
- **Right: the code**. A header with the path (the folder faded, the name highlighted) and the buttons Copy path, ⋯ (Copy absolute
  path). The colored code, with line numbers, read-only, as in the file modal (`codeWithMarkers`, without
  marks). With no file open: "Pick a file on the left or search with ⌘P." Binary file: "Binary file: no
  preview."; over 1 MB: "The file is larger than 1 MB: no preview."; vanished in the meantime: "The file no longer
  exists." (and the tree reloads).

On a narrow screen (<= 720px) the tree goes above the code (max 35% of the height), as in the file modal.

### Line selection and references

- A click on a line's number selects it (highlighted background); Shift+click on another number selects the range.
  A click on the same selected line deselects it. The selection is cleared when the file changes.
- With a selection, in the top-right corner of the code zone (fixed, it does not scroll with the code, so it is visible however
  long the selection is) a small bar appears:
  - **Copy reference** → `<path>:42` or `<path>:42-50`;
  - **Ask <agent>** → see below; the arrow next to it opens the list of the project's agents (non-detached) so you can
    pick another.
- Shortcuts in the explorer:
  - **Cmd/Ctrl+C** without selected text on the page: copies the reference (with a line selection) or the path (without). With
    selected text, the browser's normal copy stays untouched.
  - **Cmd/Ctrl+Shift+C**: copies the opened file's path.
- After copying: a toast "Copied <text>" (or the text itself if the clipboard is not available, as in the file modal).

### How paths are written

- **Copy path / Copy reference**: relative to the folder. With a single folder: `src/App.vue`; with several, prefixed
  with the folder's name (`web/src/App.vue`), the same as in `task_changes` (the folder's name, or
  `store.FolderName(path)` when empty).
- **Copy absolute path** (from ⋯): `<folder.path>/<rel>`, with the system's separator.
- **Ask <agent>**: like @ in chat, the path is written relative to the agent's folder when the file is there (the agent
  works in its folder: `agent.folderId`, empty = the first folder), absolute otherwise.

### Ask <agent>

- The default agent: the one open in the side panel (drawer) if there is one and it is not detached, otherwise the first non-detached root
  (`firstRootId()`). The button shows its name ("Ask Foreman").
- On click: the explorer closes, the agent's chat opens (`openAgent(id, "chat")`, like the "Chat with
  ..." button), and the message field receives `@<path>:42-50 ` at the start (the text already written stays after the reference), with
  the cursor after the reference and focus in the field. Nothing is sent automatically; the agent reads the file itself, as with @.
- If the task modal is open, the chat opens next to it (like "Watch live"), without closing it.

### What is remembered

Per project in localStorage, the key `hobstack-code-<pid>` (read/write in try/catch, like the other keys):
`{ open: [<folderId>/<folder path>...], last: { folder, path } }`. On reopening, the tree has the same folders
expanded and the last file is open (if it still exists in the list; otherwise nothing open).

## API

### `GET /api/projects/{id}/tree`

Response:

```json
{ "folders": [ { "id": 3, "name": "api", "path": "/Users/x/shop/api",
                 "files": ["app/Http/Kernel.php", "composer.json"], "truncated": false, "error": "" } ] }
```

- The list is exactly the one from @ (`s.codeCache.Files(folder.Path)`): `git ls-files` with `.gitignore` (including
  untracked non-ignored files), otherwise a walk without node_modules / vendor / dist / build / hidden folders;
  max 20000 per folder (`truncated` = the limit was reached), 30 s cache. Paths with `/`.
- A folder that cannot be read (deleted from disk) comes with `error` (a message for the user) and `files: []`;
  the others work normally; the response stays 200.
- Nonexistent project: 404.

`truncated` = the list's length reached `codefiles.MaxFiles` (the variable already exists).

### `GET /api/projects/{id}/code-file?folder=<folderId>&path=<rel>`

Response:

```json
{ "folder": 3, "path": "app/Http/Kernel.php", "content": "...", "binary": false, "tooLarge": false }
```

Rules (in order):
1. The project exists (otherwise 404); `folder` is a folder of the project (otherwise 404).
2. `path` is non-empty, relative and local (`filepath.IsLocal` on the system's form); otherwise 400 "bad path".
3. `path` appears in the folder's list (`codeCache.Files`). If it does not appear, the folder's cache is invalidated and
   the list is read once more (a file just created); if it still does not appear: 404. This way a file ignored by
   git (e.g. `.env`) or from node_modules cannot be read by writing the path in the URL, even if it is in the folder.
4. Reading through `os.OpenRoot(folder.Path)` (refuses `..` and symlinks that leave the folder → 404). A vanished
   file → 404. Over 1 MB: `tooLarge: true`, without `content`. NUL in the first 8 KB: `binary: true`, without
   `content`.

Reuse: the reading is `readIn(root, rel)` from `api_code.go` (os.OpenRoot, the `maxFileView` = 1 MB limit,
`errTooLarge`, `errOutside`); the binary test (NUL in the first 8 KB) from `getTaskFile` is pulled out into a small function
`isBinary(content)` used by both endpoints.

`Cache` gets `Invalidate(dir)` for step 3.

## Front-end

- **`static/js/code-explorer.js`** (new file): `openCodeExplorer({ projectId, project, agentId, onAsk })` →
  `{ close() }`. It contains the modal, the tree, the search, the line selection and the references bar. `onAsk(agentId, text)`
  is the function from workspace that opens the chat and puts the text.
- **`static/js/file-view.js`**: exports `codeWithMarkers` (used without marks) and, if needed, the
  copy function with toast.
- **`static/js/workspace.js`**:
  - a `keydown` listener on document for Cmd/Ctrl+P while the workspace exists (removed in `destroy`);
    it opens / closes the explorer;
  - the Code button in the top bar (`renderHeader`);
  - `prefillChat(agentId, text)`: `openAgent(agentId, "chat")` (without toggle: if the chat is already open on that
    agent it stays open), then puts the text at the start of the field, moves the cursor after it and focuses.
- **`static/app.css`**: the explorer's styles (`.cx-*`), reusing the variables and styles from `.fv-*`
  (lines, numbers, tree).

## Errors

- `tree` failed (network / server): a message in place of the tree with a Retry button; the search disabled.
- `code-file` failed: the message in the code zone; the tree stays. 404 on a file from the list: "The file no longer
  exists." and the tree reloads (the list can be up to 30 s old).
- Clipboard unavailable (http without permission): a toast with the text, so you can copy it by hand.

## Tests

Go (`internal/web/api_code_tree_test.go`, with `setup` and a project on a temporary folder):
- `tree`: the files appear; `node_modules/x.js` and a file from `.gitignore` (folder with `git init`) do not appear; a
  second folder deleted from disk comes with `error` and the response is 200; nonexistent project 404.
- `code-file`: OK reading (content); a path that is not in the list (an existing ignored file) 404; `../x` and an absolute
  path 400; a symlink in the folder to a file outside (in the list through the walk) refused (404); a file with
  NUL → `binary`; a file > 1 MB → `tooLarge` without content; another project's folder 404; a file created after the
  list entered the cache is read (the invalidation).
- `codefiles`: `Invalidate` forces a re-read.

JS: `node --check` on the changed files (copied as .mjs). Verification in headless Chrome through CDP, at 1440x900
and 800x800: Cmd+P opens (and closes) the explorer from the board and from over the task modal; the search finds and
opens a file; the tree shows it; a click on line 42 + Shift+click on 50 shows the bar; Copy reference puts
`<path>:42-50` in the clipboard (read through `Runtime.evaluate` with the clipboard permission given through
`Browser.grantPermissions`); Ask opens the root's chat with `@<path>:42-50 ` in the field; screenshots read.

`go vet ./...`, `go build -race`, cross-compile darwin/arm64 and windows, as usual.
