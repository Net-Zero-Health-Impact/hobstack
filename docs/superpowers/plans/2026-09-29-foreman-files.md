# Foreman: easy working folder and attached files — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:**
- The working folder becomes optional: it is created automatically or chosen with the native dialog.
- Projects and messages can have attached files, which the agents read.

**Architecture:**
- Files live in `~/.foreman/projects/<id>/files/` and are described in the SQLite table `attachments`.
- `team` gives every run `--add-dir` to that folder and puts the paths in the turn's message.
- `web` receives the multipart uploads, protected by the `X-Foreman: 1` header, and serves the files with safe headers.
- The native dialog lives in the new package `internal/picker`.

**Tech Stack:** Go (net/http, mime/multipart), modernc.org/sqlite, JS vanilla.

**Spec:** `docs/superpowers/specs/2026-09-29-foreman-files-design.md`

## Global Constraints

- Texts for the user and agents in Romanian, **without diacritics**. Code comments, the same.
- No new dependency.
- After each task `go vet ./...`, `go build -race ./...`, `go test -race ./...` and `gofmt -l .` must pass (the last must print nothing). The cross-compile (`GOOS=windows` and `GOOS=darwin GOARCH=arm64`, `-o /dev/null`) must pass.
- Non-GET requests under `/api/` accept `Content-Type: application/json`, or `multipart/form-data` accompanied by the `X-Foreman: 1` header. Anything else gets 415.
- Limits: 50 MB per file and 200 MB per request. At most 50 project files appear in the turn's message.
- Project files are in `~/.foreman/projects/<id>/files/`. The default working folder is `~/Foreman/<slug>`.
- The code must be simple and idiomatic, because the author is a beginner in Go.
- Only the touched files go into the stage, never binaries.

## Review Focus

- **Dangerous file names:** `../../etc/passwd`, `a/b.png` or an empty name must be cleaned, and the file must always end up in the project's folder. Test: Task 1, `TestCleanFileName`.
- **HTML or SVG uploaded and opened in the browser** must not be allowed to run script on the app's origin. Test: Task 4, `TestServeFileHeaders`.
- **A file attached to a message must be linked to the message before the agent starts.** Otherwise the run would start without it. Test: Task 2, `TestMessageAttachmentsInTurn`.
- **Two projects with the same name** get different default folders. Test: Task 4, `TestDefaultWorkdirUnique`.
- **A multipart upload without `X-Foreman`** is rejected, as protection against foreign pages. Test: Task 4, `TestUploadNeedsHeader`.

## Files

```
internal/config/config.go            Paths.Projects, Paths.Workspaces, ProjectFilesDir()
internal/store/migrations/002_attachments.sql
internal/store/attachments.go        Attachment + CRUD, CleanFileName, StoredName
internal/store/messages.go           Message.Attachments filled on read
internal/store/attachments_test.go
internal/prompt/files.go             FileRef, FilesBlock
internal/prompt/files_test.go
internal/team/team.go                SetFilesRoot, filesDir
internal/team/run.go                 --add-dir; the files block in the turn
internal/team/reconcile.go           texts() with attachments; UserMessage with attachments
internal/team/files_test.go
internal/picker/picker.go            ErrCanceled, ErrUnsupported, Available(), Pick()
internal/picker/picker_darwin.go, picker_windows.go, picker_other.go
internal/web/server.go               Dirs, multipart guard, new routes, info.canPickFolder
internal/web/workdir.go              slugify, resolveWorkdir
internal/web/api_files.go            upload/list/serve/delete, multipart messages, pick-folder
internal/web/files_test.go
internal/web/api_projects.go         optional workdir; deleting the files folder on delete
cmd/foreman/main.go                  new config.Paths, web.New(..., Dirs, picker)
internal/web/static/js/api.js        upload()
internal/web/static/js/projects.js   optional workdir + "Alege..."
internal/web/static/js/workspace.js  the Files section; attachments in chat
internal/web/static/app.css          new styles
README.md
```

---

### Task 1: config + store (attachments)

**Files:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/store/migrations/002_attachments.sql`, `internal/store/attachments.go`, `internal/store/messages.go`, `internal/store/attachments_test.go`

**Interfaces (produces):**
- `config.Paths` gets the fields `Projects string` (`~/.foreman/projects`) and `Workspaces string` (`~/Foreman`). `Ensure()` creates `Projects`, but not `Workspaces`.
- `config.ProjectFilesDir(projectsRoot string, id int64) string` returns `filepath.Join(projectsRoot, strconv.FormatInt(id,10), "files")`.
- `store.Attachment{ID, ProjectID, MessageID int64; Kind, Name, Stored, Mime string; Size int64; CreatedAt time.Time}`, with JSON `id,projectId,messageId,kind,name,stored,mime,size,createdAt`. `MessageID` is 0 when it is not linked to a message.
- Constants: `store.KindProjectFile = "project"`, `store.KindMessageFile = "message"`.
- Pure functions:
  - `store.CleanFileName(name string) string` keeps only the base of the name (without folders), replaces control characters and `/ \ : * ? " < > |` with `_`, cuts to 120 characters and returns `fisier` if the result is empty, `.` or `..`;
  - `store.StoredName(clean string) string` returns `<16 random hex characters>-<clean>`.
- On `*Store`:
  - `AddAttachment(a *Attachment) error`
  - `GetAttachment(id int64) (Attachment, error)` (ErrNotFound)
  - `ListProjectFiles(projectID int64) ([]Attachment, error)`: `kind='project'`, ordered by `id`
  - `DeleteAttachment(id int64) error`
  - `LinkAttachments(ids []int64, messageID int64) error`: sets `message_id` only on the rows with `kind='message'` and `message_id` NULL
- `store.Message` gets the field `Attachments []Attachment` with JSON `attachments`, always non-nil. Every read of messages fills it (`ListMessages`, `Undelivered`), through a single extra query per list.

- [ ] **Step 1: Tests**

In `internal/config/config_test.go`, extend `TestDefaultPaths`: `p.Projects == root/projects`, `p.Workspaces == home/Foreman`, and `ProjectFilesDir(p.Projects, 7)` ends with `projects/7/files`.

`internal/store/attachments_test.go` (uses the helpers `newStore`, `newProject`, `newWorker` from `store_test.go`):

```go
package store

import (
	"errors"
	"strings"
	"testing"
)

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		"poza.png":           "poza.png",
		"../../etc/passwd":   "passwd",
		`C:\\tmp\\a.txt`:     "a.txt",
		"a/b.png":            "b.png",
		"":                   "fisier",
		"..":                 "fisier",
		"ra:u*?.txt":         "ra_u__.txt",
		"linie\nnoua.txt":    "linie_noua.txt",
	}
	for in, want := range cases {
		if got := CleanFileName(in); got != want {
			t.Errorf("CleanFileName(%q) = %q, vreau %q", in, got, want)
		}
	}
	if n := len([]rune(CleanFileName(strings.Repeat("x", 300) + ".png"))); n > 120 {
		t.Errorf("nume prea lung: %d", n)
	}
	a, b := StoredName("x.png"), StoredName("x.png")
	if a == b || !strings.HasSuffix(a, "-x.png") || len(a) != 16+1+len("x.png") {
		t.Errorf("StoredName: %q %q", a, b)
	}
}

func TestAttachmentsLifecycle(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	doc := Attachment{ProjectID: p.ID, Kind: KindProjectFile, Name: "spec.pdf", Stored: "aa-spec.pdf", Size: 10, Mime: "application/pdf"}
	img := Attachment{ProjectID: p.ID, Kind: KindMessageFile, Name: "bug.png", Stored: "bb-bug.png", Size: 5, Mime: "image/png"}
	for _, a := range []*Attachment{&doc, &img} {
		if err := s.AddAttachment(a); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.ListProjectFiles(p.ID)
	if err != nil || len(files) != 1 || files[0].Name != "spec.pdf" {
		t.Fatalf("ListProjectFiles = %+v, %v", files, err)
	}

	m := Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindMsg, Author: AuthorUser, Text: "vezi poza"}
	s.AddMessage(&m)
	if err := s.LinkAttachments([]int64{img.ID, doc.ID}, m.ID); err != nil {
		t.Fatal(err)
	}
	msgs, _ := s.ListMessages(lead.ID)
	if len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].Name != "bug.png" {
		t.Fatalf("mesajul trebuia sa aiba doar poza (fisierul de proiect nu se leaga): %+v", msgs)
	}
	pending, _ := s.Undelivered(lead.ID)
	if len(pending) != 1 || len(pending[0].Attachments) != 1 {
		t.Fatalf("Undelivered fara atasamente: %+v", pending)
	}
	plain := Message{ProjectID: p.ID, AgentID: lead.ID, Kind: KindEvent, Text: "x"}
	s.AddMessage(&plain)
	msgs, _ = s.ListMessages(lead.ID)
	if msgs[1].Attachments == nil {
		t.Fatal("Attachments trebuie sa fie [] nu nil")
	}

	if err := s.DeleteAttachment(doc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAttachment(doc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dupa stergere: %v", err)
	}
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAttachment(img.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("atasamentele trebuiau sterse in cascada cu proiectul")
	}
}
```

Run `go test ./internal/store/ ./internal/config/`. It must fail to compile.

- [ ] **Step 2: The migration `internal/store/migrations/002_attachments.sql`**

```sql
CREATE TABLE attachments (
  id         INTEGER PRIMARY KEY,
  project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  message_id INTEGER REFERENCES messages(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('project','message')),
  name       TEXT NOT NULL,
  stored     TEXT NOT NULL,
  size       INTEGER NOT NULL,
  mime       TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX attachments_project ON attachments(project_id);
CREATE INDEX attachments_message ON attachments(message_id);
```

`migrate()` applies the files in the order of their name, so `002` runs after `001` and on existing databases. The test `TestOpenAppliesMigrationsOnce` expected `user_version == 1`; update it to 2.

- [ ] **Step 3: Implementation**
- `internal/store/attachments.go`: the struct, the constants, `CleanFileName`, `StoredName` (with `crypto/rand` and `hex`) and the methods. `CleanFileName` uses `filepath.Base` after replacing `\` with `/`, so it also works on Windows paths.
- `internal/store/messages.go`:
  - add the `Attachments` field to the `Message` struct;
  - after `queryMessages` (and any other place that returns messages) has collected the list, run a single `SELECT ... FROM attachments WHERE message_id IN (SELECT id FROM messages WHERE <the same where>)`, or `WHERE message_id IN (?,?,...)` with the collected ids, and distribute the attachments across the messages. `AddMessage` sets `Attachments = []Attachment{}`.
- `internal/config/config.go`: the new fields, `Ensure` and `ProjectFilesDir`.

- [ ] **Step 4: Verification and commit**

Run the checks from Global Constraints, then commit with the message `store: atasamente pentru proiecte si mesaje`.

---

### Task 2: prompt + team (agents see the files)

**Files:** `internal/prompt/files.go`, `internal/prompt/files_test.go`, `internal/team/team.go`, `internal/team/run.go`, `internal/team/reconcile.go`, `internal/team/files_test.go`, plus the call sites of `UserMessage` (`internal/web/api_agents.go`, the tests in `internal/team` and `internal/web`)

**Interfaces:**
- `prompt.FileRef{Name, Path string}` and `prompt.FilesBlock(files []FileRef) string`. On an empty list it returns `""`. Otherwise it returns `"Fisiere proiect (le poti citi cu Read):\n- <Path> (<Name>)\n..."`. Over 50 files, it keeps the first 50 and adds the line `- ... si inca N fisiere`.
- `(*Team) SetFilesRoot(root string)`. If the root is empty, runs get neither `--add-dir` nor the files block; this keeps the existing tests valid.
- `(*Team) filesDir(projectID int64) string` returns `config.ProjectFilesDir(t.filesRoot, projectID)`, or `""` if the root is empty.
- `(*Team) UserMessage(agentID int64, text string, attachmentIDs []int64) (store.Message, error)`. **The signature changes**: update all the calls, with `nil` where there are no attachments. Under `t.work`, after `AddMessage`, call `LinkAttachments(attachmentIDs, m.ID)` and re-read the attachments into `m.Attachments`, **before** `emit` and `Kick`.
- In `startRun`, if `filesDir != ""`:
  - `os.MkdirAll(dir, 0o755)`;
  - add `"--add-dir", dir` to the arguments;
  - add to the turn the block `prompt.FilesBlock(...)` with the project files (`ListProjectFiles`), separated by `"\n\n"`.
  The block is added in `startRun`, so once for all three types of turns.
- `texts(...)` becomes the method `(t *Team) texts(projectID int64, msgs []store.Message, labelUser bool) []string`. For each attachment of a message, it adds to the text the line `"\nAtasat: <filesDir>/<Stored> (<Name>)"`.

- [ ] **Step 1: Tests**

`internal/prompt/files_test.go`:

```go
package prompt

import (
	"fmt"
	"strings"
	"testing"
)

func TestFilesBlock(t *testing.T) {
	if FilesBlock(nil) != "" {
		t.Fatal("lista goala trebuie sa dea text gol")
	}
	got := FilesBlock([]FileRef{{Name: "spec.pdf", Path: "/f/aa-spec.pdf"}})
	if got != "Fisiere proiect (le poti citi cu Read):\n- /f/aa-spec.pdf (spec.pdf)" {
		t.Fatalf("FilesBlock = %q", got)
	}
	var many []FileRef
	for i := 0; i < 53; i++ {
		many = append(many, FileRef{Name: fmt.Sprint(i), Path: fmt.Sprint("/f/", i)})
	}
	got = FilesBlock(many)
	if strings.Count(got, "\n- /f/") != 50 || !strings.HasSuffix(got, "- ... si inca 3 fisiere") {
		t.Fatalf("limita de 50: %q", got)
	}
}
```

`internal/team/files_test.go` (uses `setup`, `mustReconcile`, `turn`, `argValue` and `f.fs.last`):

```go
package team

import (
	"path/filepath"
	"strings"
	"testing"

	"foreman/internal/store"
)

func TestFilesDirAndBlockInTurn(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	doc := store.Attachment{ProjectID: f.p.ID, Kind: store.KindProjectFile, Name: "spec.pdf", Stored: "aa-spec.pdf", Size: 1, Mime: "application/pdf"}
	f.st.AddAttachment(&doc)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	spec := f.fs.last(t, f.rook)
	dir := filepath.Join(root, "1", "files")
	if argValue(spec.Args, "--add-dir") != dir {
		t.Fatalf("--add-dir = %q, vreau %q", argValue(spec.Args, "--add-dir"), dir)
	}
	want := "Fisiere proiect (le poti citi cu Read):\n- " + filepath.Join(dir, "aa-spec.pdf") + " (spec.pdf)"
	if !strings.Contains(turn(spec), want) {
		t.Fatalf("tura nu contine blocul de fisiere:\n%s", turn(spec))
	}
}

func TestMessageAttachmentsInTurn(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	f.tm.SetFilesRoot(root)
	img := store.Attachment{ProjectID: f.p.ID, Kind: store.KindMessageFile, Name: "bug.png", Stored: "bb-bug.png", Size: 1, Mime: "image/png"}
	f.st.AddAttachment(&img)
	m, err := f.tm.UserMessage(f.lead.ID, "Vezi bug-ul", []int64{img.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Attachments) != 1 {
		t.Fatalf("mesajul intors trebuie sa aiba atasamentul: %+v", m)
	}
	mustReconcile(t, f)
	want := "Utilizatorul: Vezi bug-ul\nAtasat: " + filepath.Join(root, "1", "files", "bb-bug.png") + " (bug.png)"
	if got := turn(f.fs.last(t, f.lead)); !strings.Contains(got, want) {
		t.Fatalf("tura lead-ului:\n%s", got)
	}
}

func TestNoFilesRootNoAddDir(t *testing.T) {
	f := setup(t)
	f.task(t, "A", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if hasFlag(f.fs.last(t, f.rook).Args, "--add-dir") {
		t.Fatal("fara SetFilesRoot nu trebuie --add-dir")
	}
}
```

The number `"1"` in the path is the id of the project created by `setup` (the first project in the new database).

- [ ] **Step 2: Implementation** according to Interfaces. `team` can import `foreman/internal/config`.
- [ ] **Step 3: Verification and commit.** The message: `team: agentii primesc fisierele proiectului si atasamentele`.

---

### Task 3: the `picker` package (the native folder picker dialog)

**Files:** `internal/picker/picker.go`, `picker_darwin.go`, `picker_windows.go`, `picker_other.go` (build tag `!darwin && !windows`), `internal/picker/picker_test.go`

**Interfaces:**
- `var ErrCanceled = errors.New("anulat")` and `var ErrUnsupported = errors.New("dialogul de ales folder nu e disponibil pe acest sistem")`
- `func Available() bool`, `func Pick(ctx context.Context) (string, error)`
- **macOS:** `Available()` returns true. `Pick` runs `osascript`, with the arguments:
  - `-e 'tell application "System Events"'`
  - `-e 'activate'`
  - `-e 'set f to POSIX path of (choose folder with prompt "Alege folderul proiectului")'`
  - `-e 'end tell'`
  - `-e 'return f'`

  Cancel exits with a non-zero code and writes „User canceled” or `(-128)` to stderr; this is translated into `ErrCanceled`. The result is cut with `TrimSpace`, then with `TrimSuffix "/"` (without touching a lone `/`).
- **Windows:** `Available()` returns true. `Pick` runs `powershell -NoProfile -STA -Command "Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.FolderBrowserDialog; if($d.ShowDialog() -eq 'OK'){ $d.SelectedPath }"`. An empty output means `ErrCanceled`.
- **Others:** `Available()` returns `exec.LookPath("zenity") == nil`. `Pick` runs `zenity --file-selection --directory --title="Alege folderul proiectului"`; exit code 1 means `ErrCanceled`, and a missing zenity means `ErrUnsupported`.
- A pure helper, testable on any OS, in `picker.go`: `func parseResult(stdout, stderr string, err error) (string, error)`. It is used by the macOS and Linux implementations.

- [ ] **Step 1: Test `picker_test.go`**, only for `parseResult`. It opens no dialog.

```go
package picker

import (
	"errors"
	"testing"
)

func TestParseResult(t *testing.T) {
	if p, err := parseResult("/Users/x/Proiect/\n", "", nil); err != nil || p != "/Users/x/Proiect" {
		t.Fatalf("%q %v", p, err)
	}
	if p, _ := parseResult("/\n", "", nil); p != "/" {
		t.Fatalf("radacina: %q", p)
	}
	if _, err := parseResult("", "execution error: User canceled. (-128)", errors.New("exit 1")); !errors.Is(err, ErrCanceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := parseResult("", "", nil); !errors.Is(err, ErrCanceled) {
		t.Fatal("rezultat gol = cancel")
	}
	if _, err := parseResult("", "altceva", errors.New("exit 2")); err == nil || errors.Is(err, ErrCanceled) {
		t.Fatalf("eroare reala: %v", err)
	}
}
```

- [ ] **Step 2: Implementation.** In the automated tests never run `Pick()`: it would open a window on the user's screen.
- [ ] **Step 3: Verification**, including the cross-compile for windows, darwin/arm64 and `GOOS=linux go build -o /dev/null ./...`. Commit: `picker: dialog nativ de ales folder`.

---

### Task 4: web (optional folder, files, multipart messages, pick-folder) + main

**Files:** `internal/web/server.go`, `internal/web/workdir.go`, `internal/web/api_files.go`, `internal/web/api_projects.go`, `internal/web/api_agents.go`, `internal/web/files_test.go`, `internal/web/server_test.go` (setup), `cmd/foreman/main.go`

**Interfaces:**
- `type Dirs struct { Projects, Workspaces string }`
- `web.New(st, tm, runs, hub, mcpHandler, dirs Dirs, pick func(context.Context) (string, error), canPick bool) *Server`. In `main`, `web.Dirs{Projects: paths.Projects, Workspaces: paths.Workspaces}`, `picker.Pick` and `picker.Available()` are passed. Also in `main`: `tm.SetFilesRoot(paths.Projects)`.
- **guard:** a non-GET request under `/api/` passes if it has a `Content-Type` that starts with `application/json`, or `multipart/form-data` together with `r.Header.Get("X-Foreman") == "1"`. Otherwise it gets 415, with the message `Content-Type trebuie sa fie application/json (sau multipart cu X-Foreman: 1)`.
- `GET /api/info` returns `{"name": AppName, "canPickFolder": canPick}`.
- **`workdir.go`:**
  - `slugify(name string) string`: lowercase letters; `ăâîșțş ţ` become `a a i s t s t`; anything other than `[a-z0-9]` becomes `-`; repeated `-` are compressed and cut at the ends; at most 60 characters; an empty result becomes `proiect`.
  - `resolveWorkdir(input, projectName, workspaces string) (string, error)`:
    - empty input: picks `workspaces/<slug>`; if it exists, `-2`, `-3` and so on, the first one that does not exist; creates it with `MkdirAll`;
    - given input: `expandHome`; relative path: badRequest (the existing message); if it exists and is not a folder, badRequest `exista deja un fisier cu acest nume: <cale>`; if it does not exist, `MkdirAll`.
  - `toProject` uses `resolveWorkdir`.
  - On `PUT`, an empty workdir keeps the project's existing folder: empty input becomes `existing.Workdir` before `resolveWorkdir`.
- **`api_files.go`:**
  - `POST /api/projects/{id}/files`:
    - `r.Body = http.MaxBytesReader(w, r.Body, 200<<20)`, apoi `r.ParseMultipartForm(32<<20)`;
    - for each `r.MultipartForm.File["files"]`: a size over 50 MB means 400 `fisierul <nume> depaseste 50 MB`;
    - the name is cleaned with `store.CleanFileName`, and the name on disk comes from `store.StoredName`;
    - the folder `config.ProjectFilesDir(dirs.Projects, id)` is created, the file is copied with `io.Copy`;
    - the mime is taken from the part's header. If it is empty or `application/octet-stream`, it is guessed from the extension with `mime.TypeByExtension`, otherwise it stays `application/octet-stream`;
    - `st.AddAttachment` is called with kind `project`;
    - at the end: `hub.Publish(id, "files", {id})` and 201 with the list;
    - no files in the request: 400 `niciun fisier`.
  - `GET /api/projects/{id}/files`: the list, with 404 if the project does not exist.
  - `GET /api/files/{id}`:
    - headers: `Content-Type` = the saved mime, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox`;
    - `Content-Disposition`: `inline` for `image/png`, `image/jpeg`, `image/gif`, `image/webp`, `application/pdf` and `text/plain` (with charset), `attachment` for the rest. The name is given through `mime.FormatMediaType("inline"|"attachment", map[string]string{"filename": name})`;
    - the content is served with `http.ServeContent`.
  - `DELETE /api/files/{id}`: deletes the file from disk (an already missing file is ignored), then the row, publishes `files`, returns 204.
  - `POST /api/pick-folder`:
    - without an available dialog: 501 `dialogul de ales folder nu e disponibil pe acest sistem`;
    - calls `pick(r.Context())`: `ErrCanceled` gives 204, another error gives 500 with its message logged, success gives 200 `{"path": p}`.
- **`postMessage`:**
  - if `Content-Type` is multipart: the same limits apply, the text comes from `r.FormValue("text")`, the files from `files` are saved as `kind='message'` (in the agent's project), then `team.UserMessage(id, text, ids)`;
  - empty text is allowed only if there is at least one file. In that case, the text sent to the agent becomes `(vezi atasamentele)`;
  - for JSON the current behavior stays, with `team.UserMessage(id, text, nil)`.
- **`deleteProject`:** after a successful `DeleteProject`, `os.RemoveAll(filepath.Join(dirs.Projects, id))`. The working folder is never touched.

- [ ] **Step 1: Tests**

In `internal/web/files_test.go`, add a helper `upload(t, e, path, fields map[string]string, files map[string][]byte, withHeader bool) (int, []byte)`. The helper builds the body with `mime/multipart.Writer`, with the `files` field for each file, and sets `X-Foreman: 1` only when `withHeader` is true.

`setup` in `server_test.go` changes like this:
- uses `Dirs{Projects: t.TempDir(), Workspaces: t.TempDir()}`;
- passes a fake picker through fields on `env`: `e.pickPath string` and `e.pickErr error`, which can be changed from the test;
- `canPick` is true;
- calls `tm.SetFilesRoot(dirs.Projects)`;
- keeps `dirs` in `env`.

Mandatory tests (each with concrete assertions):
- `TestUploadNeedsHeader`: an upload without the header gives 415; with the header gives 201.
- `TestUploadListServeDelete`:
  - you upload `spec.pdf` (content `%PDF-1.4 x`) and `pagina.html` (`<script>alert(1)</script>`);
  - the list has 2 elements;
  - `GET` on the pdf returns 200, the correct content, a `Content-Disposition` that starts with `inline` and `Content-Security-Policy: sandbox`;
  - `DELETE` on the pdf returns 204, and the file is missing from disk (`os.Stat` on `ProjectFilesDir/stored` gives `IsNotExist`).
- `TestServeFileHeaders`: the html is served with `attachment` and `nosniff`.
- `TestUploadTooBig`: a file of 50 MB + 1 byte gives 400. It is generated with `bytes.Repeat`, and the test must stay under a few seconds.
- `TestMessageWithAttachment`:
  - multipart to `/api/agents/{rookId}/messages` with `text=uite` and `bug.png`: 201;
  - the response has `attachments` with one element;
  - `GET /api/projects/{id}/files` does NOT contain `bug.png`;
  - `GET` on Rook's messages shows the attachment.
- `TestDefaultWorkdirUnique`:
  - two `POST /api/projects` with `name: "HoReCa QR"` and without `workdir` get `Workspaces/horeca-qr` and `Workspaces/horeca-qr-2`, both created on disk;
  - a given but nonexistent workdir (`t.TempDir()+"/nou/adanc"`) is created.
  - Update `TestCreateProjectValidation`: the case „nonexistent folder” is no longer 400. Replace it with a path that exists as a **file**, so 400.
- `TestSlugify`: `HoReCa QR` → `horeca-qr`, `Țara mea!` → `tara-mea`, `   ` → `proiect`, `a--b__c` → `a-b-c`.
- `TestPickFolder`:
  - the fake picker returns `/x/y`, so 200 with `{"path":"/x/y"}`;
  - it returns `picker.ErrCanceled`, so 204;
  - `GET /api/info` contains `"canPickFolder":true`.
- `TestDeleteProjectRemovesFiles`: you upload a file, delete the project (204), and `filepath.Join(dirs.Projects, id)` no longer exists. The working folder still exists.

- [ ] **Step 2: Implementation** according to Interfaces, plus updating `main.go`. In `main`, after `tm := team.New(...)`, call `tm.SetFilesRoot(paths.Projects)`.
- [ ] **Step 3: Verification** (all tests, cross-compile), then manual verification through HTTP:
  - the server started with a temporary HOME, on port 7788, built in `/tmp`, stopped at the end by PID;
  - `curl -F` with the header `-H 'X-Foreman: 1'` for upload;
  - `curl` on `/api/info`.

  **Do not** call `/api/pick-folder` on the real binary: it would open a dialog on the user's screen.

  Commit: `web: folder de lucru optional, fisiere de proiect si atasamente in chat`.

---

### Task 5: UI

**Files:** `internal/web/static/js/api.js`, `projects.js`, `workspace.js`, `internal/web/static/app.css`

**Requirements:**
- **`api.js`:** the new export `upload(path, formData)` does `fetch(path, {method: "POST", headers: {"X-Foreman": "1"}, body: formData})`. It does not set `Content-Type`; the browser sets the boundary itself. Errors are handled as in `api()`.
- **`projects.js`, the form:**
  - the folder field no longer has `required`;
  - the placeholder is `gol = ~/Foreman/<nume proiect>`;
  - the hint becomes: „Optional. If you leave it empty, it is created automatically. A path that does not exist is created.”
  - if `(await api("/api/info")).canPickFolder`, next to the field the `Alege...` button appears, of type `button`. The button does `POST /api/pick-folder`: on a response with `path`, it fills the field; on an empty response (204), it does nothing; on error, it shows a toast. While waiting, the button's text is `Se deschide...` and the button is disabled.
- **`workspace.js`:**
  - **The new „Files” section**, under the board:
    - a header with `h2` „Files” and the `Incarca` button (a hidden file input, `multiple`);
    - the list: for each file, a link to `/api/files/{id}` (`target=_blank`, `rel=noopener`), the formatted size (B/KB/MB) and the `x` button for deletion, with `confirm`;
    - drag & drop over the section: `dragover` with `preventDefault` and a visual class, `drop` which does the upload;
    - the list reloads on the SSE event `files` and after each action;
    - empty: „No files. Drag files here or press Upload.”
  - **Attachments in chat:**
    - in the composer, before the textarea, a paperclip button (`📎`, with `aria-label` „Attach files”) with a hidden file input `multiple`;
    - paste on the textarea: if `e.clipboardData.files` has files, it adds them to the pending list. Pasted images without a name get the name `screenshot-<time>.png`;
    - drag & drop over the console adds to the pending list;
    - the pending list appears above the form as tags `name ×`; `×` removes the file from the list;
    - on send, if there are files: `FormData` with `text` and each file as `files`, sent with `upload(`/api/agents/${id}/messages`, fd)`. Otherwise, JSON as before. After success, the pending list is emptied.
    - sending is also allowed with empty text, if there are files.
  - **`messageNode`:** if `m.attachments` is not empty, under the bubble a row with attachments appears:
    - images (`mime` starting with `image/`) appear as `img` (max 180×180, `loading=lazy`, `alt` = name), inside a link to the file;
    - the rest appear as links with the name.
    - Everything is built with `el()`, without innerHTML.
- **CSS:** styles for `.files-list`, `.file-row`, `.dropping` (amber outline), `.chips`/`.chip`, `.attachments img` and the paperclip button, in the existing style (the variables `--line`, `--amber` etc.).
- [ ] **Verification:**
  - the `node --check` loop on the `.mjs` copies of each js file (no `EROARE` line);
  - `go test ./internal/web/`;
  - on the binary started with a temporary HOME and port 7788, `GET /js/workspace.js` and `/js/projects.js` return 200 and contain `X-Foreman` and `Alege...`.

  Commit: `UI: fisiere de proiect, atasamente in chat, folder optional cu Alege...`.

---

### Task 6: documentation + end-to-end test with the real Claude

- [ ] **README.md:**
  - the „Running” section mentions that the working folder is optional (`~/Foreman/<name>`);
  - a new bullet in „How it works”: attached files live in `~/.foreman/projects/<id>/files/`, agents receive them with `--add-dir` and read them with Read (including images and PDFs);
  - in „Data” the line for `~/.foreman/projects/<id>/files/` is added.
- [ ] **End-to-end test through the API**, with the real HOME, port 7788 and `--no-open`, stopped by PID:
  1. you create a project without a workdir, so in `~/Foreman/<slug>`;
  2. you set the lead to haiku, without tools;
  3. you generate a red 40×20 PNG with python (zlib, without PIL) and upload it as a project file;
  4. you send to the lead, as multipart with an attached text file (`nota.txt` with `cod: PAPAGAL-42`), the message „Ce culoare are imaginea din fisierele proiectului si ce cod scrie in nota atasata? Raspunde scurt, fara sa creezi task-uri.”;
  5. you wait for the lead's answer (at most ~2 minutes).

  **Expected:** the answer contains „rosu”/„rosie” and „PAPAGAL-42”. In the report put the turn that was sent (from `app_start` in the log) and the answer. At the end, delete the project through the API; the folder `~/Foreman/<slug>` stays on disk, and that is correct.
- [ ] Commit: `docs: fisiere atasate si folder optional`.

**The „Choose...” dialog is not tested automatically.** The user checks it at the end.
