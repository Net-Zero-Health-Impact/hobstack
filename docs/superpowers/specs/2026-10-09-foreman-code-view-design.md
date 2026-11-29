# Foreman: syntax-highlighted code, the Modified tab and the file modal with markers

Date: 2026-10-09
Status: implemented (2026-10-09).

## Goal

Code appears today as plain text in three places: the diffs in the Changes tab (`changes.js`), the code blocks in
markdown (`md.js`: chat, reports, Conversation) and the text preview in the Files tab (`task-files.js`). The user
wants:
1. syntax highlighting for many languages, not only PHP;
2. on a task, a separate tab with the modified files;
3. a click on a modified file opens a modal with its code;
4. "git highlight": in the modal, the lines changed by the task marked on the margin, as in an IDE.

Decisions made with the user:
- Only highlighting and viewing, no editor (the editor would be a separate slice).
- The markers come from the diffs we already have (`task_changes`), without git: they work in projects that are not git repos too.
  A button switches to the diff view.

Out of scope: editing, `git diff` against HEAD, coloring in the chat with the agent for file names (there is no
task context there), changes made through Bash commands (they have no diff).

## 1. Syntax highlighting

The library: highlight.js 11 (the "common" build, ~35 languages: PHP, JavaScript/TypeScript, Go, Python, SQL, JSON,
YAML, Bash, CSS/SCSS, HTML/XML, Java, C#, C/C++, Rust, Ruby, Kotlin, Swift, Markdown, Diff, INI...). Put once
in `internal/web/static/vendor/highlight/` (`highlight.min.js` + `LICENSE`, BSD-3), included in the binary like the rest of the UI,
so it works without internet. The colors: the `hljs-*` classes get colors from the theme's tokens (our CSS, not a
highlight.js theme), to match the slate theme.

A new module `static/js/highlight.js`:
- `languageFor(path)`: the language by extension (`.php` -> php, `.blade.php` -> php, `.ts/.tsx` -> typescript,
  `.vue/.svelte/.twig` -> xml, `.yml` -> yaml, no known extension -> null);
- `highlightInto(el, text, language)`: puts the colored HTML in `el` (highlight.js escapes the text); `language` null =
  `highlightAuto` limited to the common languages; text over 5000 lines or 500 KB = plain text, no coloring;
- `highlightLine(text, language)`: a single line (for diff), with `ignoreIllegals`.

It applies to:
- `md.js`: the ``` blocks get the language from the block's label (```php), otherwise auto; the diff blocks (+/-) stay
  as they are, with the lines colored by the language of the label if there is one;
- `changes.js`: each diff line colored by the file's extension; the green/red background and the +/- prefix stay;
  the coloring is done only when the diff is opened (as now, `ensureDiff`);
- `task-files.js`: the text preview, by extension;
- the file modal (section 3).

Known limit: a comment or a string spanning several lines, cut by the edge of a diff hunk, may come out
wrongly colored on those lines (the diff is colored line by line).

## 2. The Modified tab

In the task modal, a new tab **Modified**, next to Changes (Changes stays as it is, with the history per run).

`GET /api/tasks/{id}/modified` returns the files modified by the task and by its sub-tasks (recursively, through
`ParentTaskID`), one row per (task, path):

```json
{ "files": [ { "taskId": 12, "ref": "T-12", "path": "app/Domains/Awb/X.php", "added": 14, "removed": 3,
               "created": false, "edits": 4, "agent": "Atlas", "at": "2026-10-09T12:10:28Z" } ] }
```

- `added` / `removed`: the sum of the +/- lines from all the file's diffs on that task;
- `created`: the first change was `create` (Write on a new file);
- `agent` / `at`: the last change;
- the order: first the current task, then the sub-tasks (by number), within each by path.

UI: one row per file (the folder dimmed, the name highlighted, `+N −M`, "new", the last agent and the time; for sub-tasks
the label "T-12" next to the path). A click on the row = the file modal. The tab's label shows the number of files. Empty:
"No file changes recorded for this task." plus the existing note about Bash commands.

## 3. The file modal

It opens from:
- the Modified tab (a click on a row);
- the Changes tab: a small "View file" button next to each file (a click on the name stays the one that opens the diff);
- the reports in the task modal: the file names that have the +/- label (`md-file`) become clickable.

`GET /api/tasks/{id}/file?path=<path>&task=<optional sub-task id>`:

```json
{ "path": "app/X.php", "content": "...", "exists": true, "binary": false, "tooLarge": false,
  "markers": { "added": [12, 13, 14], "modified": [20], "deleted": [31] }, "exact": true,
  "hunks": [ { "agent": "Atlas", "at": "...", "hunks": [ ... ] } ] }
```

Safety: the path must appear in `task_changes` for the requested task (`task`, which must be the task from the URL
or a sub-task of it); otherwise 404. The path resolution:
- relative: against the folder of the agent that made the change (`HomeFolder(agent, folders)`); if the agent no longer
  exists, the project's folders are tried in order;
- absolute: it must be inside a folder of the project (or in `projects/<pid>/files`).
The reading is done through `os.OpenRoot(folder)` + the path relative to it (as in `internal/taskfiles`), so `..` and
symlinks outside the folder are refused.

Limits: over 1 MB -> `tooLarge: true`, no content; a NUL byte in the first 8 KB -> `binary: true`, no content;
a missing file -> `exists: false` (the Diff view stays available).

The markers (Go, `store.FileMarkers(changes []TaskChange) (Markers, bool)`), computed over all the file's diffs from the
task, in their order:
- start from a file without markers; each diff is applied in turn: the `+` lines of the hunk become "added", or
  "modified" when in the same hunk, right before, there are `-` lines (replacement); the `-` lines without `+` after them leave
  a "deleted" marker on the line after the place of the deletion;
- a new diff shifts the markers below it by `newLines - oldLines`; the markers in the area replaced by a new hunk are
  recomputed from that hunk;
- `Write` on an existing file (kind `update`) without hunks: the whole file "modified"; `create`: the whole file "added";
- a diff without line numbers (`NewStart == 0`, fallback without `structuredPatch`) or truncated -> `exact: false`,
  no markers.

The modal's UI (`static/js/file-view.js`):
- title = the path (the folder dimmed), `+N −M`, button **Copy path**, button **Diff** / **File** (toggle), closing with
  Esc and a click outside (like the task modal);
- the File view: line numbers, the marker on the margin (green = added, blue = modified, red triangle between lines =
  deleted), the colored code (`highlightInto`), scroll to the first marker;
- the note when `exact` is false: "This task's changes can't be placed on lines (a change was too large or had no line
  numbers); see Diff."; otherwise a small note: "Markers show this task's changes; the file may have changed since.";
- `exists: false`: "The file no longer exists." and the Diff view open; `binary` / `tooLarge`: the suitable message and
  Diff.
- the Diff view: the task's diffs for the file, per run (agent, time), colored like in Changes.

## Tests

- store: `FileMarkers` — one `create`; two successive `edit`s where the second shifts the first's markers; replacement
  (-/+ -> modified); pure deletion (deleted); `update` without hunks; hunk without line numbers -> `exact` false.
- web:
  - `/modified`: totals per file, `created`, the sub-tasks included with `ref`, the order;
  - `/file`: content + markers for a path relative to the agent's folder; 404 for a path that is not in
    `task_changes`, for `../` and for a sub-task that is not the task's; `tooLarge`, `binary`, `exists: false`;
    absolute path outside the project's folders -> 404.
- UI: `node --check` on the new/changed modules; screenshot with headless Chrome (the Modified tab, the modal with markers and
  colored code, Changes with colored diff, a colored code block in Conversation).
