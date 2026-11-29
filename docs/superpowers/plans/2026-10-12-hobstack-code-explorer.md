# Code Explorer (Cmd/Ctrl+P) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A read-only code explorer, opened with Cmd/Ctrl+P on any page of a project: tree + search + colored code, copying a path / line reference and "Ask <agent>" which puts `@path:42-50 ` in the chat.

**Architecture:** Two new endpoints in `internal/web/api_code_tree.go` (the file list per folder, from `codeCache`, and reading a file only if it is in the list, through `os.OpenRoot`). A new JS module `static/js/code-explorer.js` with the modal; `workspace.js` adds the shortcut, the Code button and `prefillChat`. The colored code reuses `codeWithMarkers` from `file-view.js`.

**Tech Stack:** Go 1.24+ (net/http, os.OpenRoot), vanilla JS ES modules, highlight.js already included.

**Spec:** `docs/superpowers/specs/2026-10-12-hobstack-code-explorer-design.md`

## Global Constraints

- Everything the user sees (UI, messages, errors) is in English; code comments stay in Romanian.
- Read-only: no new endpoint writes to disk.
- The file list = exactly the list from @ (`s.codeCache.Files(folder.Path)`), max `codefiles.MaxFiles` (20000) per folder.
- A file is read only if it is in the folder's list; reading through `readIn` (os.OpenRoot, max `maxFileView` = 1 MB).
- Binary = NUL in the first 8 KB.
- `go vet ./...`, `go build -race ./...`, `GOOS=darwin GOARCH=arm64 go build ./cmd/hobstack`, `GOOS=windows go build ./cmd/hobstack` must pass.
- JS is checked as a module: `cp f.js "$TMPDIR/chk.mjs" && node --check "$TMPDIR/chk.mjs"`.
- localStorage only in try/catch; the key `hobstack-code-<pid>`.
- Do not restart HobStack if `pgrep -f "claude -p"` finds running agents.
- Commit only if the user asks (the repo is on `main`; no automatic commit in this session).

## Review Focus

1. A project with several folders: the copied reference has the folder prefix (`web/src/App.vue:12`), and Ask writes the absolute path when the file is not in the agent's folder — tested in Task 5 (the headless verification on a project with 2 folders, Step 6).
2. A file deleted or renamed after the list entered the cache (30 s): clicking it shows "The file no longer exists." and the tree reloads, without a generic error — tested in Task 3 (404 on a deleted file) and Task 5 Step 6.
3. Cmd+P when the task modal or the file modal is open: the explorer appears on top, Esc closes only it (the task modal stays) — Task 5 Step 6.
4. Cmd+C with text selected with the mouse in the code: the normal copy is not replaced by the reference — Task 4 (the `getSelection().toString()` condition), verified in Task 5 Step 6.
5. A folder with 20000+ files: the tree does not draw everything (only the expanded folders) and shows the `truncated` note; the search stays fast — Task 2 (`truncated` set from `MaxFiles`, tested with a reduced `MaxFiles`) and Task 4 (lazy drawing).

---

## File Structure

- Modify `internal/codefiles/codefiles.go` — `(*Cache).Invalidate(dir)`.
- Modify `internal/codefiles/codefiles_test.go` — test for Invalidate.
- Create `internal/web/api_code_tree.go` — `getProjectTree`, `getCodeFile`, `isBinary`, `treeFolderName`.
- Modify `internal/web/api_code.go` — `getTaskFile` uses `isBinary`.
- Modify `internal/web/server.go` — two routes.
- Create `internal/web/api_code_tree_test.go` — the endpoint tests.
- Modify `internal/web/static/js/file-view.js` — exports `codeWithMarkers` and `copyText`.
- Create `internal/web/static/js/code-explorer.js` — the explorer's modal.
- Modify `internal/web/static/js/workspace.js` — shortcut, the Code button, `prefillChat`.
- Modify `internal/web/static/app.css` — the `.cx-*` styles.
- Modify `CLAUDE.md` — the line "Done (code explorer...)".

---

### Task 1: `Cache.Invalidate`

**Files:**
- Modify: `internal/codefiles/codefiles.go` (after `func (c *Cache) Files`)
- Test: `internal/codefiles/codefiles_test.go`

**Interfaces:**
- Produces: `func (c *Cache) Invalidate(dir string)` — removes the folder's entry; the next `Files(dir)` rereads the disk.

- [ ] **Step 1: Write the failing test** (at the end of `codefiles_test.go`; `touch` already exists in the file)

```go
// Invalidate: a file created after the list entered the cache shows up only after invalidation
func TestCacheInvalidate(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "a.go")
	c := NewCache(time.Hour)
	if got, _ := c.Files(dir); len(got) != 1 {
		t.Fatalf("got %v", got)
	}
	touch(t, dir, "b.go")
	if got, _ := c.Files(dir); len(got) != 1 {
		t.Fatalf("cache-ul trebuia sa raspunda tot cu lista veche: %v", got)
	}
	c.Invalidate(dir)
	if got, _ := c.Files(dir); len(got) != 2 {
		t.Fatalf("dupa Invalidate: %v", got)
	}
}
```

Add `"time"` to the test's imports if it is missing.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/codefiles/ -run TestCacheInvalidate -count=1`
Expected: FAIL at compilation: `c.Invalidate undefined`.

- [ ] **Step 3: Write minimal implementation** (after `Files`)

```go
// Invalidate removes the folder from the cache: the next Files rereads it from disk.
func (c *Cache) Invalidate(dir string) {
	c.mu.Lock()
	delete(c.m, dir)
	c.mu.Unlock()
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/codefiles/ -count=1`
Expected: `ok  hobstack/internal/codefiles`

---

### Task 2: `GET /api/projects/{id}/tree`

**Files:**
- Create: `internal/web/api_code_tree.go`
- Modify: `internal/web/server.go` (next to `mux.HandleFunc("GET /api/projects/{id}/code-files", s.codeFiles)`)
- Test: `internal/web/api_code_tree_test.go`

**Interfaces:**
- Consumes: `s.codeCache.Files(dir) ([]string, error)`, `codefiles.MaxFiles`, `store.FolderName(path)`.
- Produces: JSON `{"folders":[{"id":int,"name":string,"path":string,"files":[string],"truncated":bool,"error":string?}]}`; the Go type `treeFolder`; `treeFolderName(f store.Folder) string` (the displayed name: `f.Name`, otherwise `store.FolderName(f.Path)`).

- [ ] **Step 1: Write the failing tests** (`internal/web/api_code_tree_test.go`)

```go
package web

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"hobstack/internal/codefiles"
	"hobstack/internal/store"
)

type treeRes struct {
	Folders []treeFolder `json:"folders"`
}

// writeFiles: creates the files (with content "x") under dir
func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// twoFolders: a project with the folders api (first) and web
func twoFolders(t *testing.T, e *env) (store.Project, string, string) {
	t.Helper()
	api, web := t.TempDir(), t.TempDir()
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Shop", "goal": "Sell",
		"folders": []map[string]any{{"name": "api", "path": api}, {"name": "web", "path": web}}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	var p store.Project
	json.Unmarshal(raw, &p)
	return p, api, web
}

func getTree(t *testing.T, e *env, pid int64) treeRes {
	t.Helper()
	code, raw := e.do(t, "GET", "/api/projects/"+itoa(pid)+"/tree", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	var res treeRes
	json.Unmarshal(raw, &res)
	return res
}

func TestProjectTree(t *testing.T) {
	e := setup(t)
	p, api, web := twoFolders(t, e)
	writeFiles(t, api, "app/User.php", "node_modules/x/index.js")
	writeFiles(t, web, "src/App.vue")
	res := getTree(t, e, p.ID)
	if len(res.Folders) != 2 || res.Folders[0].Name != "api" || res.Folders[1].Name != "web" {
		t.Fatalf("%+v", res)
	}
	if got := res.Folders[0].Files; len(got) != 1 || got[0] != "app/User.php" {
		t.Fatalf("node_modules trebuia sarit: %v", got)
	}
	if res.Folders[0].Truncated || res.Folders[0].Error != "" || res.Folders[0].Path != api {
		t.Fatalf("%+v", res.Folders[0])
	}
	if code, _ := e.do(t, "GET", "/api/projects/999999/tree", nil); code != http.StatusNotFound {
		t.Fatalf("proiect lipsa: %d", code)
	}
}

// git repo: the files from .gitignore do not show up
func TestProjectTreeGitignore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git lipseste")
	}
	e := setup(t)
	dir := t.TempDir()
	writeFiles(t, dir, "main.go", ".env")
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env\n"), 0o644)
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	p := e.createProject(t, dir)
	files := getTree(t, e, p.ID).Folders[0].Files
	for _, f := range files {
		if f == ".env" {
			t.Fatalf(".env e ignorat de git: %v", files)
		}
	}
}

// a folder deleted from disk: an error only on it, the response stays 200
func TestProjectTreeMissingFolder(t *testing.T) {
	e := setup(t)
	p, api, web := twoFolders(t, e)
	writeFiles(t, api, "a.php")
	os.RemoveAll(web)
	res := getTree(t, e, p.ID)
	if res.Folders[0].Error != "" || len(res.Folders[0].Files) != 1 {
		t.Fatalf("%+v", res.Folders[0])
	}
	if res.Folders[1].Error != "Folder not found: "+web || res.Folders[1].Files == nil || len(res.Folders[1].Files) != 0 {
		t.Fatalf("%+v", res.Folders[1])
	}
}

// truncated: the list reached MaxFiles
func TestProjectTreeTruncated(t *testing.T) {
	old := codefiles.MaxFiles
	codefiles.MaxFiles = 2
	t.Cleanup(func() { codefiles.MaxFiles = old })
	e := setup(t)
	dir := t.TempDir()
	writeFiles(t, dir, "a.go", "b.go", "c.go")
	p := e.createProject(t, dir)
	f := getTree(t, e, p.ID).Folders[0]
	if !f.Truncated || len(f.Files) != 2 {
		t.Fatalf("%+v", f)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/web/ -run 'TestProjectTree' -count=1`
Expected: FAIL at compilation: `undefined: treeFolder`.

- [ ] **Step 3: Write minimal implementation**

`internal/web/api_code_tree.go`:

```go
package web

import (
	"errors"
	"io/fs"
	"log"
	"net/http"

	"hobstack/internal/codefiles"
	"hobstack/internal/store"
)

// treeFolder: a project folder in the code explorer (Cmd/Ctrl+P)
type treeFolder struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Files     []string `json:"files"`     // relative, with "/", like @ in the chat
	Truncated bool     `json:"truncated"` // codefiles.MaxFiles was reached
	Error     string   `json:"error,omitempty"`
}

// treeFolderName: the folder's displayed name (as in task_changes when the project has several folders)
func treeFolderName(f store.Folder) string {
	if f.Name != "" {
		return f.Name
	}
	return store.FolderName(f.Path)
}

// getProjectTree: the files of each project folder, the same list as @ in the chat.
// A folder that cannot be read comes with Error; the others work normally.
func (s *Server) getProjectTree(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	out := []treeFolder{}
	for _, f := range p.Folders {
		tf := treeFolder{ID: f.ID, Name: treeFolderName(f), Path: f.Path, Files: []string{}}
		files, err := s.codeCache.Files(f.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			tf.Error = "Folder not found: " + f.Path
		case err != nil:
			log.Printf("code tree %s: %v", f.Path, err)
			tf.Error = "Can't read the folder: " + f.Path
		default:
			tf.Files = files
			tf.Truncated = len(files) >= codefiles.MaxFiles
		}
		out = append(out, tf)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": out})
}
```

In `internal/web/server.go`, after the line with `code-files`:

```go
	mux.HandleFunc("GET /api/projects/{id}/tree", s.getProjectTree)
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/web/ -run 'TestProjectTree' -count=1 -v 2>&1 | tail -12`
Expected: all `--- PASS` (`TestProjectTreeGitignore` may be SKIP without git).

---

### Task 3: `GET /api/projects/{id}/code-file`

**Files:**
- Modify: `internal/web/api_code_tree.go`
- Modify: `internal/web/api_code.go` (`getTaskFile`, the block with `head := content` / `strings.IndexByte(head, 0)`)
- Modify: `internal/web/server.go`
- Test: `internal/web/api_code_tree_test.go`

**Interfaces:**
- Consumes: `readIn(root, rel string) (string, error)` with `errOutside`, `errTooLarge`, `fs.ErrNotExist` (from `api_code.go`); `s.codeCache.Files`, `s.codeCache.Invalidate` (Task 1); `badRequest` (string → 400 through `fail`).
- Produces: JSON `{"folder":int,"path":string,"content":string?,"binary":bool,"tooLarge":bool}`; `func isBinary(content string) bool`.

- [ ] **Step 1: Write the failing tests** (add to `api_code_tree_test.go`)

```go
type codeFileRes struct {
	Folder   int64  `json:"folder"`
	Path     string `json:"path"`
	Content  string `json:"content"`
	Binary   bool   `json:"binary"`
	TooLarge bool   `json:"tooLarge"`
}

func getCode(t *testing.T, e *env, pid, folder int64, path string) (int, codeFileRes) {
	t.Helper()
	q := url.Values{"folder": {itoa(folder)}, "path": {path}}
	code, raw := e.do(t, "GET", "/api/projects/"+itoa(pid)+"/code-file?"+q.Encode(), nil)
	var res codeFileRes
	json.Unmarshal(raw, &res)
	return code, res
}

func TestCodeFile(t *testing.T) {
	e := setup(t)
	p, api, web := twoFolders(t, e)
	writeFiles(t, api, "app/User.php", "node_modules/x/index.js")
	os.WriteFile(filepath.Join(api, "app", "User.php"), []byte("<?php\necho 1;\n"), 0o644)
	os.WriteFile(filepath.Join(api, "logo.png"), append([]byte("PNG"), 0, 1, 2), 0o644)
	os.WriteFile(filepath.Join(api, "big.txt"), make([]byte, maxFileView+1), 0o644)
	writeFiles(t, web, "src/App.vue")
	apiID, webID := p.Folders[0].ID, p.Folders[1].ID

	code, res := getCode(t, e, p.ID, apiID, "app/User.php")
	if code != 200 || res.Content != "<?php\necho 1;\n" || res.Binary || res.TooLarge || res.Path != "app/User.php" || res.Folder != apiID {
		t.Fatalf("%d %+v", code, res)
	}
	// the second folder
	if code, res := getCode(t, e, p.ID, webID, "src/App.vue"); code != 200 || res.Content != "x" {
		t.Fatalf("web: %d %+v", code, res)
	}
	// binary: without content
	if code, res := getCode(t, e, p.ID, apiID, "logo.png"); code != 200 || !res.Binary || res.Content != "" {
		t.Fatalf("binar: %d %+v", code, res)
	}
	// > 1 MB: without content
	if code, res := getCode(t, e, p.ID, apiID, "big.txt"); code != 200 || !res.TooLarge || res.Content != "" {
		t.Fatalf("mare: %d %+v", code, res)
	}
	// in the folder, but not in the list (node_modules): 404
	if code, _ := getCode(t, e, p.ID, apiID, "node_modules/x/index.js"); code != http.StatusNotFound {
		t.Fatalf("node_modules: %d", code)
	}
	// bad paths: 400
	for _, bad := range []string{"", "../x", "/etc/passwd", "app/../../x"} {
		if code, _ := getCode(t, e, p.ID, apiID, bad); code != http.StatusBadRequest {
			t.Fatalf("%q: %d", bad, code)
		}
	}
	// another project's folder: 404
	other := e.createProject(t, t.TempDir())
	if code, _ := getCode(t, e, other.ID, apiID, "app/User.php"); code != http.StatusNotFound {
		t.Fatalf("alt proiect: %d", code)
	}
	// file created after the list entered the cache: it is read (invalidation)
	writeFiles(t, api, "app/New.php")
	if code, _ := getCode(t, e, p.ID, apiID, "app/New.php"); code != 200 {
		t.Fatalf("fisier nou: %d", code)
	}
	// file deleted after the list entered the cache: 404
	os.Remove(filepath.Join(api, "app", "New.php"))
	if code, _ := getCode(t, e, p.ID, apiID, "app/New.php"); code != http.StatusNotFound {
		t.Fatalf("fisier sters: %d", code)
	}
}

// symlink from the folder to a file outside: listed by git (new unignored file), refused at reading
func TestCodeFileSymlinkOutside(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git lipseste")
	}
	e := setup(t)
	dir, outside := t.TempDir(), t.TempDir()
	writeFiles(t, outside, "secret.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("fara symlink: ", err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	p := e.createProject(t, dir)
	if code, res := getCode(t, e, p.ID, p.Folders[0].ID, "link.txt"); code != http.StatusNotFound {
		t.Fatalf("symlink in afara: %d %+v", code, res)
	}
}
```

Add `"net/url"` to the test file's imports.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/web/ -run 'TestCodeFile' -count=1`
Expected: FAIL: `TestCodeFile` gets 404 (the route does not exist) at the first read: `404 {...}`.

- [ ] **Step 3: Write minimal implementation**

In `api_code_tree.go`, add the imports `"path/filepath"`, `"slices"`, `"strconv"`, `"strings"` and:

```go
// codeFileView: a file opened in the code explorer
type codeFileView struct {
	Folder   int64  `json:"folder"`
	Path     string `json:"path"`
	Content  string `json:"content,omitempty"`
	Binary   bool   `json:"binary"`
	TooLarge bool   `json:"tooLarge"`
}

// isBinary: NUL in the first 8 KB (as in the task's file modal)
func isBinary(content string) bool {
	head := content
	if len(head) > 8192 {
		head = head[:8192]
	}
	return strings.IndexByte(head, 0) >= 0
}

// getCodeFile: a file from the code explorer (?folder=<id>&path=<rel>). It is read only if it is in
// the folder's list (the same as at @): a file ignored by git or from node_modules cannot be requested
// by writing the path. Reading through os.OpenRoot (readIn), so ".." and symlinks to the outside are refused.
func (s *Server) getCodeFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	p, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	fid, _ := strconv.ParseInt(r.URL.Query().Get("folder"), 10, 64)
	i := slices.IndexFunc(p.Folders, func(f store.Folder) bool { return f.ID == fid })
	if i < 0 {
		fail(w, store.ErrNotFound)
		return
	}
	folder := p.Folders[i]
	rel := r.URL.Query().Get("path")
	if rel == "" || strings.Contains(rel, "\\") || !filepath.IsLocal(filepath.FromSlash(rel)) {
		fail(w, badRequest("bad path"))
		return
	}
	if !s.inCodeList(folder.Path, rel) {
		fail(w, store.ErrNotFound)
		return
	}
	v := codeFileView{Folder: folder.ID, Path: rel}
	content, err := readIn(folder.Path, filepath.FromSlash(rel))
	switch {
	case errors.Is(err, errOutside), errors.Is(err, fs.ErrNotExist):
		fail(w, store.ErrNotFound)
		return
	case errors.Is(err, errTooLarge):
		v.TooLarge = true
	case err != nil:
		fail(w, err)
		return
	case isBinary(content):
		v.Binary = true
	default:
		v.Content = content
	}
	writeJSON(w, http.StatusOK, v)
}

// inCodeList: rel is in the folder's list; if not, the list is reread once (a file just created)
func (s *Server) inCodeList(dir, rel string) bool {
	files, err := s.codeCache.Files(dir)
	if err == nil && slices.Contains(files, rel) {
		return true
	}
	s.codeCache.Invalidate(dir)
	files, err = s.codeCache.Files(dir)
	return err == nil && slices.Contains(files, rel)
}
```

Note: `"app/../../x"` is not local → 400; `"/etc/passwd"` is not local → 400. `strings.Contains(rel, "\\")` refuses Windows separators (the paths in the list have only `/`).

In `internal/web/server.go`:

```go
	mux.HandleFunc("GET /api/projects/{id}/code-file", s.getCodeFile)
```

In `internal/web/api_code.go`, in `getTaskFile`, replace:

```go
		v.Exists = true
		head := content
		if len(head) > 8192 {
			head = head[:8192]
		}
		if strings.IndexByte(head, 0) >= 0 {
			v.Binary = true
		} else {
			v.Content = content
		}
```

with:

```go
		v.Exists = true
		if isBinary(content) {
			v.Binary = true
		} else {
			v.Content = content
		}
```

(if `strings` stays unused in `api_code.go`, the compiler says so; at the moment it is also used in `readTaskFile`, so it stays.)

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/web/ -count=1 2>&1 | tail -3 && go vet ./...`
Expected: `ok  hobstack/internal/web`, no output from vet.

---

### Task 4: The explorer's modal (`code-explorer.js` + CSS)

**Files:**
- Modify: `internal/web/static/js/file-view.js`
- Create: `internal/web/static/js/code-explorer.js`
- Modify: `internal/web/static/app.css` (after the block `/* modala de fisier ... */`, before `.change-row`)

**Interfaces:**
- Consumes: `GET /api/projects/{id}/tree` (Task 2), `GET /api/projects/{id}/code-file` (Task 3); `api(path, opts)` from `api.js` (errors have `.status`); `el`, `toast` from `ui.js`; `languageFor` from `highlight.js`.
- Note: choosing another agent from the arrow next to "Ask" sends directly to it (and remembers it for the rest
  of the explorer's session).
- Produces:
  - from `file-view.js`: `export function codeWithMarkers(text, lang, markers)` (exists, it just becomes an export) and `export async function copyText(text)`.
  - from `code-explorer.js`: `export function openCodeExplorer({ projectId, project, defaultAgentId, onAsk, onClose })` → `{ close() }`. `project` = `state.project` (has `agents[]` with `id, name, folderId, detached`); `onAsk(agentId, text)` (Task 5); `onClose()` called once on close.

- [ ] **Step 1: Export helpers in `file-view.js`**

Change `function codeWithMarkers(` to `export function codeWithMarkers(`. Add after the imports:

```js
// copyText: the text to the clipboard, with a toast; without a clipboard (http without permission) the toast shows the text
export async function copyText(text) {
  try { await navigator.clipboard.writeText(text); toast(`Copied ${text}`, "ok"); } catch { toast(text); }
}
```

And the Copy path button in `openFileView` becomes:

```js
  const copy = el("button", { type: "button", class: "btn small", onclick: () => copyText(current.path) }, "Copy path");
```

- [ ] **Step 2: Create `code-explorer.js`**

```js
import { api } from "./api.js";
import { el } from "./ui.js";
import { languageFor } from "./highlight.js";
import { codeWithMarkers, copyText } from "./file-view.js";

const isMac = /Mac|iPhone|iPad/.test(navigator.platform);
export const shortcutLabel = isMac ? "⌘P" : "Ctrl+P";

// searchFiles: search by name, in the order from codefiles.SearchIdx: the name starts with q, the name
// contains q, the path contains q; on a tie the shorter name, then the path. items: [{ folder, path }].
export function searchFiles(items, q, limit) {
  q = q.trim().toLowerCase();
  if (!q) return [];
  const hits = [];
  for (const it of items) {
    const lp = it.path.toLowerCase();
    const name = lp.slice(lp.lastIndexOf("/") + 1);
    const tier = name.startsWith(q) ? 0 : name.includes(q) ? 1 : lp.includes(q) ? 2 : -1;
    if (tier >= 0) hits.push({ it, tier, n: name.length, lp });
  }
  hits.sort((a, b) => a.tier - b.tier || a.n - b.n || (a.lp < b.lp ? -1 : a.lp > b.lp ? 1 : 0));
  return hits.slice(0, limit).map((h) => h.it);
}

// absPath: the absolute path, with the project folder's separator
function absPath(folder, rel) {
  const sep = folder.path.includes("\\") && !folder.path.includes("/") ? "\\" : "/";
  return folder.path.replace(/[\\/]+$/, "") + sep + rel.split("/").join(sep);
}

// openCodeExplorer: the project's code explorer, read-only (Cmd/Ctrl+P).
// - defaultAgentId: the agent for "Ask" (the one from the panel or the root)
// - onAsk(agentId, text): opens the agent's chat with the text at the start of the field
// - onClose(): after closing
// Returns { close() }.
export function openCodeExplorer({ projectId, project, defaultAgentId, onAsk, onClose }) {
  const storeKey = `hobstack-code-${projectId}`;
  let saved = {};
  try { saved = JSON.parse(localStorage.getItem(storeKey) || "{}") || {}; } catch {}
  const openDirs = new Set(Array.isArray(saved.open) ? saved.open : []); // "<folderId>/<path>" ("<id>/" = root)
  let folders = [];        // the /tree response
  let all = [];            // [{ folder, path }] for search
  let current = null;      // { folder, path } open
  let sel = null;          // { from, to } the selected lines
  let anchorLine = null;   // the line Shift+click starts from
  let agentId = defaultAgentId;
  let seq = 0;             // the last file request
  let results = [];        // the search results
  let active = 0;          // the chosen result
  let closed = false;

  const agents = (project.agents || []).filter((a) => !a.detached);
  const agentName = (id) => agents.find((a) => a.id === id)?.name || "agent";

  function persist() {
    try { localStorage.setItem(storeKey, JSON.stringify({ open: [...openDirs], last: current })); } catch {}
  }

  // ---------- paths for copying and chat ----------
  const folderOf = (id) => folders.find((f) => f.id === id);
  // copyPath: relative to the folder; with several folders, prefixed with the folder's name
  const copyPath = (c) => (folders.length > 1 ? `${folderOf(c.folder).name}/${c.path}` : c.path);
  // chatPath: like @ in the chat: relative to the agent's folder, absolute otherwise
  function chatPath(c, aid) {
    const a = agents.find((x) => x.id === aid);
    const home = a?.folderId ?? folders[0]?.id;
    return c.folder === home ? c.path : absPath(folderOf(c.folder), c.path);
  }
  const lines = () => (sel ? (sel.from === sel.to ? `:${sel.from}` : `:${sel.from}-${sel.to}`) : "");

  // ---------- DOM ----------
  const search = el("input", { type: "search", class: "cx-search", placeholder: "Go to file…", "aria-label": "Go to file",
    autocomplete: "off", spellcheck: "false" });
  const resultsBox = el("ul", { class: "cx-results", role: "listbox", hidden: true });
  const tree = el("nav", { class: "cx-tree", "aria-label": "Project files" }, el("p", { class: "hint" }, "Loading..."));
  const pathBox = el("span", { class: "change-path" });
  const menuBox = el("div", { class: "cx-menu", hidden: true });
  const moreBtn = el("button", { type: "button", class: "btn small", "aria-label": "More", hidden: true,
    onclick: (e) => { e.stopPropagation(); toggleMenu([["Copy absolute path", () => copyText(absPath(folderOf(current.folder), current.path))]]); } }, "⋯");
  const copyBtn = el("button", { type: "button", class: "btn small", hidden: true, onclick: () => copyText(copyPath(current)) }, "Copy path");
  const codeBox = el("div", { class: "cx-code" }, el("p", { class: "hint cx-empty" }, `Pick a file on the left or search with ${shortcutLabel}.`));
  const bar = el("div", { class: "cx-bar", hidden: true });
  const closeBtn = el("button", { type: "button", class: "modal-close", "aria-label": "Close", onclick: () => close() }, "×");
  const box = el("div", { class: "modal cx", role: "dialog", "aria-modal": "true", "aria-label": "Code explorer" },
    el("div", { class: "cx-top" }, el("div", { class: "cx-search-wrap" }, search, resultsBox), closeBtn),
    el("div", { class: "cx-main" }, tree,
      el("div", { class: "cx-view" },
        el("div", { class: "fv-head cx-head" }, pathBox, el("span", { class: "fv-actions" }, copyBtn, moreBtn), menuBox),
        codeBox)));
  const overlay = el("div", { class: "modal-overlay cx-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  const before = document.activeElement;

  // ---------- the small menu (⋯ and the agent choice) ----------
  function toggleMenu(items, anchor) {
    if (!menuBox.hidden) { menuBox.hidden = true; return; }
    menuBox.replaceChildren(...items.map(([label, fn]) => el("button", { type: "button", class: "filter-item",
      onclick: () => { menuBox.hidden = true; fn(); } }, label)));
    menuBox.classList.toggle("cx-menu-bar", !!anchor);
    if (anchor) { bar.append(menuBox); } else { box.querySelector(".cx-head").append(menuBox); }
    menuBox.hidden = false;
  }

  // ---------- the tree ----------
  // buildNode: { dirs: Map(name -> node), files: [name] } from the list of paths
  function buildNode(files) {
    const root = { dirs: new Map(), files: [] };
    for (const p of files) {
      const parts = p.split("/");
      let n = root;
      for (const d of parts.slice(0, -1)) {
        if (!n.dirs.has(d)) n.dirs.set(d, { dirs: new Map(), files: [] });
        n = n.dirs.get(d);
      }
      n.files.push(parts[parts.length - 1]);
    }
    return root;
  }

  // renderDir: the rows of an expanded folder; subfolders are drawn only if they are open
  function renderDir(f, node, dir, depth, out) {
    const pad = `${10 + depth * 14}px`;
    for (const name of [...node.dirs.keys()].sort((a, b) => a.localeCompare(b))) {
      const path = dir + name + "/";
      const key = `${f.id}/${path}`;
      const open = openDirs.has(key);
      out.push(el("button", { type: "button", class: "cx-dir", style: `padding-left:${pad}`, "aria-expanded": String(open),
        onclick: () => { if (open) openDirs.delete(key); else openDirs.add(key); persist(); renderTree(); } },
        el("span", { class: "cx-caret" }, open ? "▾" : "▸"), name));
      if (open) renderDir(f, node.dirs.get(name), path, depth + 1, out);
    }
    for (const name of [...node.files].sort((a, b) => a.localeCompare(b))) {
      const path = dir + name;
      const on = current && current.folder === f.id && current.path === path;
      out.push(el("button", { type: "button", class: "cx-file" + (on ? " on" : ""), style: `padding-left:${pad}`, title: path,
        "aria-current": on ? "true" : null, onclick: () => openFile({ folder: f.id, path }, false) }, name));
    }
  }

  function renderTree() {
    const out = [];
    for (const f of folders) {
      const key = `${f.id}/`;
      const open = openDirs.has(key);
      out.push(el("button", { type: "button", class: "cx-dir cx-root", "aria-expanded": String(open),
        onclick: () => { if (open) openDirs.delete(key); else openDirs.add(key); persist(); renderTree(); } },
        el("span", { class: "cx-caret" }, open ? "▾" : "▸"), f.name));
      if (!open) continue;
      if (f.error) { out.push(el("p", { class: "hint cx-note" }, f.error)); continue; }
      f.node ||= buildNode(f.files);
      renderDir(f, f.node, "", 1, out);
      if (f.truncated) out.push(el("p", { class: "hint cx-note" }, `Only the first ${f.files.length} files are listed; use search.`));
    }
    tree.replaceChildren(...out);
  }

  // reveal: expands the file's parent folders and brings it into the visible area
  function reveal(c) {
    openDirs.add(`${c.folder}/`);
    const parts = c.path.split("/");
    for (let i = 1; i < parts.length; i++) openDirs.add(`${c.folder}/${parts.slice(0, i).join("/")}/`);
    persist();
    renderTree();
    tree.querySelector(".cx-file.on")?.scrollIntoView({ block: "nearest" });
  }

  async function loadTree() {
    try {
      const res = await api(`/api/projects/${projectId}/tree`);
      if (closed) return;
      folders = res.folders || [];
      all = folders.flatMap((f) => f.files.map((path) => ({ folder: f.id, path })));
      search.disabled = false;
      // on first opening: the root of the first folder expanded
      if (!openDirs.size && folders[0]) openDirs.add(`${folders[0].id}/`);
      renderTree();
    } catch (err) {
      if (closed) return;
      search.disabled = true;
      tree.replaceChildren(el("p", { class: "hint cx-note" }, err.message),
        el("button", { type: "button", class: "btn small", onclick: () => { tree.replaceChildren(el("p", { class: "hint" }, "Loading...")); loadTree(); } }, "Retry"));
    }
  }

  // ---------- the file ----------
  async function openFile(c, doReveal = true) {
    current = { folder: c.folder, path: c.path };
    sel = null;
    anchorLine = null;
    bar.hidden = true;
    persist();
    if (doReveal) reveal(current); else renderTree();
    const f = folderOf(c.folder);
    const cut = c.path.lastIndexOf("/") + 1;
    pathBox.replaceChildren(el("span", { class: "change-dir" }, (folders.length > 1 ? f.name + "/" : "") + c.path.slice(0, cut)),
      el("span", { class: "change-name" }, c.path.slice(cut)));
    copyBtn.hidden = moreBtn.hidden = false;
    codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "Loading..."));
    const my = ++seq;
    try {
      const q = new URLSearchParams({ folder: String(c.folder), path: c.path });
      const v = await api(`/api/projects/${projectId}/code-file?${q}`);
      if (my !== seq || closed) return;
      if (v.binary) codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "Binary file: no preview."));
      else if (v.tooLarge) codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "The file is larger than 1 MB: no preview."));
      else codeBox.replaceChildren(codeWithMarkers(v.content, languageFor(c.path), null), bar);
      codeBox.scrollTop = 0;
      codeBox.scrollLeft = 0;
    } catch (err) {
      if (my !== seq || closed) return;
      if (err.status === 404) {
        codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, "The file no longer exists."));
        loadTree(); // the list may be up to 30 s old
      } else {
        codeBox.replaceChildren(el("p", { class: "hint cx-empty" }, err.message));
      }
    }
  }

  // ---------- line selection ----------
  function paintSelection() {
    const rows = codeBox.querySelectorAll(".fv-line");
    rows.forEach((row, i) => row.classList.toggle("cx-sel", !!sel && i + 1 >= sel.from && i + 1 <= sel.to));
    if (!sel) { bar.hidden = true; return; }
    const first = rows[sel.from - 1];
    const ask = el("button", { type: "button", class: "btn small primary", onclick: () => ask(agentId) }, `Ask ${agentName(agentId)}`);
    const pick = agents.length > 1 ? el("button", { type: "button", class: "btn small primary cx-pick", "aria-label": "Ask another agent",
      onclick: (e) => { e.stopPropagation(); toggleMenu(agents.filter((a) => a.id !== agentId).map((a) => [`Ask ${a.name}`, () => { agentId = a.id; ask(a.id); }]), true); } }, "▾") : null;
    bar.replaceChildren(el("button", { type: "button", class: "btn small", onclick: () => copyText(copyPath(current) + lines()) }, "Copy reference"),
      el("span", { class: "cx-ask" }, ask, pick));
    bar.hidden = false;
    bar.style.top = `${Math.max(0, first.offsetTop - bar.offsetHeight - 4)}px`;
  }

  codeBox.addEventListener("click", (e) => {
    const num = e.target.closest(".fv-num");
    if (!num || !current) return;
    const n = Number(num.textContent);
    if (!n) return;
    if (e.shiftKey && anchorLine) sel = { from: Math.min(anchorLine, n), to: Math.max(anchorLine, n) };
    else if (sel && sel.from === n && sel.to === n) { sel = null; anchorLine = null; }
    else { sel = { from: n, to: n }; anchorLine = n; }
    window.getSelection()?.removeAllRanges(); // Shift+click does not leave text selected
    paintSelection();
  });

  function ask(aid) {
    const text = `@${chatPath(current, aid)}${lines()} `;
    close();
    onAsk(aid, text);
  }

  // ---------- search ----------
  function renderResults() {
    if (!results.length) {
      resultsBox.hidden = !search.value.trim();
      resultsBox.replaceChildren(el("li", { class: "mention-empty" }, "No matching file"));
      return;
    }
    resultsBox.replaceChildren(...results.map((r, i) => {
      const cut = r.path.lastIndexOf("/") + 1;
      const f = folderOf(r.folder);
      return el("li", { class: "mention-item" + (i === active ? " active" : ""), role: "option", "aria-selected": String(i === active),
        onmousedown: (e) => { e.preventDefault(); choose(i); } },
        el("span", { class: "mention-name" }, r.path.slice(cut)),
        el("span", { class: "mention-dir" }, (folders.length > 1 ? f.name + "/" : "") + r.path.slice(0, cut)));
    }));
    resultsBox.hidden = false;
    resultsBox.children[active]?.scrollIntoView({ block: "nearest" });
  }
  function choose(i) {
    const r = results[i];
    if (!r) return;
    search.value = "";
    results = [];
    resultsBox.hidden = true;
    openFile(r);
  }
  search.addEventListener("input", () => { results = searchFiles(all, search.value, 50); active = 0; renderResults(); });
  search.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (!results.length) return;
      e.preventDefault();
      active = (active + (e.key === "ArrowDown" ? 1 : results.length - 1)) % results.length;
      renderResults();
    } else if (e.key === "Enter") {
      e.preventDefault();
      choose(active);
    }
  });
  search.addEventListener("blur", () => setTimeout(() => { resultsBox.hidden = true; }, 150));
  search.addEventListener("focus", () => { if (search.value.trim()) renderResults(); });

  // in the tree: the right arrow expands a folder, the left one collapses it (Enter works like a click on the button)
  tree.addEventListener("keydown", (e) => {
    const b = e.target.closest(".cx-dir");
    if (!b) return;
    const open = b.getAttribute("aria-expanded") === "true";
    if ((e.key === "ArrowRight" && !open) || (e.key === "ArrowLeft" && open)) {
      e.preventDefault();
      const label = b.textContent;
      b.click();
      // the button was redrawn: focus on the new button with the same text
      [...tree.querySelectorAll(".cx-dir")].find((x) => x.textContent.slice(1) === label.slice(1))?.focus();
    }
  });

  // ---------- keyboard ----------
  // capture: Esc / Tab do not reach the task modal underneath
  function onKey(e) {
    const mod = e.metaKey || e.ctrlKey;
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      if (!menuBox.hidden) menuBox.hidden = true;
      else if (document.activeElement === search && search.value) { search.value = ""; results = []; resultsBox.hidden = true; }
      else if (sel) { sel = null; anchorLine = null; paintSelection(); }
      else close();
    } else if (e.key === "Tab") {
      e.stopPropagation();
    } else if (mod && e.shiftKey && e.key.toLowerCase() === "c" && current) {
      e.preventDefault();
      copyText(copyPath(current));
    } else if (mod && !e.shiftKey && e.key.toLowerCase() === "c" && current && document.activeElement !== search
      && !(window.getSelection()?.toString())) {
      e.preventDefault();
      copyText(copyPath(current) + lines());
    }
  }
  const onDocClick = (e) => { if (!menuBox.hidden && !menuBox.contains(e.target)) menuBox.hidden = true; };

  function close() {
    if (closed) return;
    closed = true;
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
    document.removeEventListener("click", onDocClick);
    before?.focus?.();
    onClose?.();
  }

  document.addEventListener("keydown", onKey, true);
  document.addEventListener("click", onDocClick);
  document.body.append(overlay);
  search.disabled = true;
  search.focus();
  loadTree().then(() => {
    // the last opened file, if it is still in the list
    const last = saved.last;
    if (!closed && last && all.some((x) => x.folder === last.folder && x.path === last.path)) openFile(last);
    if (!closed) search.focus();
  });
  return { close };
}
```

- [ ] **Step 3: Add CSS** (in `app.css`, after the rule `.fv-diff .diff { ... }`)

```css
/* code explorer (Cmd/Ctrl+P): search on top, tree on the left, code on the right; over the file modal */
.cx-overlay { z-index: 70; }
.modal.cx { display: flex; flex-direction: column; max-width: 1340px; height: min(880px, 100%); }
.cx-top { display: flex; align-items: center; gap: 10px; padding: 12px 14px 12px 18px; border-bottom: 1px solid var(--line); }
.cx-search-wrap { position: relative; flex: 1; min-width: 0; }
.cx-search { width: 100%; font: 14px var(--sans); }
.cx-results { position: absolute; left: 0; right: 0; top: calc(100% + 6px); z-index: 5; max-height: 360px; overflow-y: auto;
  margin: 0; padding: 4px; list-style: none; background: var(--deep); border: 1px solid var(--line-2); border-radius: 10px; box-shadow: 0 8px 24px rgba(0, 0, 0, .35); }
.cx-results[hidden] { display: none; }
.cx-main { display: flex; flex: 1; min-height: 0; }
.cx-tree { width: 300px; flex: none; overflow: auto; border-right: 1px solid var(--line); background: var(--deep); padding: 8px 0 14px; }
.cx-dir, .cx-file { display: flex; align-items: center; gap: 6px; width: 100%; background: none; border: 0; border-left: 2px solid transparent;
  color: var(--soft); cursor: pointer; text-align: left; padding: 4px 12px; font: 12.5px var(--mono); font-variant-ligatures: none; white-space: nowrap; }
.cx-dir:hover, .cx-file:hover, .cx-dir:focus-visible, .cx-file:focus-visible { background: #191d23; color: var(--text); outline: none; }
.cx-file { padding-left: 30px; }
.cx-file.on { background: var(--card); color: var(--text); border-left-color: var(--blue); }
.cx-root { font: 600 13px var(--sans); color: var(--text); padding-top: 8px; }
.cx-caret { width: 12px; flex: none; color: var(--muted); font-size: 10px; }
.cx-note { padding: 4px 14px; margin: 0; font-size: 12.5px; }
.cx-view { display: flex; flex-direction: column; flex: 1; min-width: 0; min-height: 0; }
.cx-head { position: relative; min-height: 52px; }
.cx-code { position: relative; overflow: auto; flex: 1; min-height: 0; padding: 8px 0 16px; }
.cx-empty { padding: 8px 18px; }
.cx-code .fv-num { cursor: pointer; }
.cx-code .fv-num:hover { color: var(--text); }
.cx-code .fv-line.cx-sel { background: rgba(240, 180, 75, .1); }
.cx-code .fv-line.cx-sel .fv-gutter { background: var(--amber); }
.cx-bar { position: absolute; left: calc(4.2em + 20px); z-index: 2; display: flex; gap: 6px; align-items: center; padding: 4px;
  background: var(--deep); border: 1px solid var(--line-2); border-radius: 9px; box-shadow: 0 6px 18px rgba(0, 0, 0, .35); font-family: var(--sans); }
.cx-bar[hidden] { display: none; }
.cx-ask { display: inline-flex; }
.cx-ask .btn:first-child:not(:last-child) { border-top-right-radius: 0; border-bottom-right-radius: 0; }
.cx-pick { border-top-left-radius: 0; border-bottom-left-radius: 0; margin-left: 1px; padding-left: 7px; padding-right: 7px; }
.cx-menu { position: absolute; right: 14px; top: calc(100% - 4px); z-index: 6; min-width: 200px; display: grid; gap: 2px; padding: 6px;
  background: var(--col); border: 1px solid var(--line-2); border-radius: 10px; box-shadow: 0 10px 30px rgba(0, 0, 0, .35); }
.cx-menu[hidden] { display: none; }
.cx-menu.cx-menu-bar { right: auto; left: 0; top: calc(100% + 4px); }
@media (max-width: 720px) {
  .cx-main { flex-direction: column; }
  .cx-tree { width: auto; max-height: 35%; border-right: 0; border-bottom: 1px solid var(--line); }
}
```

- [ ] **Step 4: Syntax check**

Run:
```bash
cd internal/web/static/js && for f in file-view.js code-explorer.js; do cp $f "$TMPDIR/chk.mjs" && node --check "$TMPDIR/chk.mjs" && echo "$f ok"; done
```
Expected: `file-view.js ok`, `code-explorer.js ok`.

---

### Task 5: Integration in workspace (shortcut, the Code button, Ask) + verification

**Files:**
- Modify: `internal/web/static/js/workspace.js` (imports; `renderHeader`; next to `openAgent`; `cleanup` and the `if (gone())` branch)
- Modify: `CLAUDE.md`

**Interfaces:**
- Consumes: `openCodeExplorer`, `shortcutLabel` from `code-explorer.js` (Task 4); `openAgent(id, panel)`, `firstRootId()`, `input` (the chat's textarea), `state` from `workspaceView`.
- Produces: `toggleExplorer()`, `prefillChat(agentId, text)` (internal to `workspaceView`).

- [ ] **Step 1: Import and state**

At the imports:

```js
import { openCodeExplorer, shortcutLabel } from "./code-explorer.js";
```

Next to `let dragging = null;` (after `folderChips`):

```js
  let explorer = null; // the open code explorer (Cmd/Ctrl+P), null = closed
```

- [ ] **Step 2: `toggleExplorer`, `prefillChat` and the shortcut** (after the function `openAgent`)

```js
  // toggleExplorer: opens / closes the code explorer (Cmd/Ctrl+P, the Code button)
  function toggleExplorer() {
    if (explorer) { explorer.close(); return; }
    const rootId = state.project.agents.find((a) => a.isRoot && !a.detached)?.id ?? firstRootId();
    explorer = openCodeExplorer({
      projectId, project: state.project,
      defaultAgentId: state.drawer && state.selected ? state.selected : rootId,
      onAsk: prefillChat,
      onClose: () => { explorer = null; },
    });
  }

  // prefillChat: the open agent's chat, with text at the start of the field (the typed text stays after it)
  async function prefillChat(agentId, text) {
    if (!(state.drawer && state.selected === agentId && state.panel === "chat")) await openAgent(agentId, "chat");
    input.value = text + input.value.replace(/^\s+/, "");
    input.setSelectionRange(text.length, text.length);
    input.dispatchEvent(new Event("input", { bubbles: true })); // the field's height, the draft
    input.focus();
  }

  // Cmd/Ctrl+P on the project's pages: the code explorer instead of the print dialog
  const onShortcut = (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "p") {
      e.preventDefault();
      toggleExplorer();
    }
  };
  document.addEventListener("keydown", onShortcut);
```

- [ ] **Step 3: The Code button in the top bar** (`renderHeader`, before `tabsNav,`)

```js
      el("button", { type: "button", class: "btn ghost", title: `Code explorer (${shortcutLabel})`, onclick: toggleExplorer }, "Code"),
```

- [ ] **Step 4: Cleanup on leaving the project**

In the branch `if (gone()) {` and in `const cleanup = () => {`, next to `document.removeEventListener("pointerdown", closeMenus);`, add:

```js
    document.removeEventListener("keydown", onShortcut);
    explorer?.close();
```

- [ ] **Step 5: Static checks**

Run:
```bash
cd internal/web/static/js && cp workspace.js "$TMPDIR/chk.mjs" && node --check "$TMPDIR/chk.mjs" && echo ok
cd ../../../.. && go vet ./... && go build -race -o /dev/null ./cmd/hobstack && GOOS=darwin GOARCH=arm64 go build -o /dev/null ./cmd/hobstack && GOOS=windows go build -o /dev/null ./cmd/hobstack && go test ./internal/... -count=1 2>&1 | grep -v '^ok' ; echo done
```
Expected: `ok`, then only `done` (no FAIL package).

- [ ] **Step 6: Verification in the browser (headless Chrome through CDP)**

If `pgrep -fl "claude -p"` finds nothing: `go build -o hobstack ./cmd/hobstack`, stop `hobstack start`, start `./hobstack start --no-open` in the background. Then a Node 22 script (in scratchpad) that, at 1440x900 and 800x800, on a project with files (and on one with 2 folders, if there is one; otherwise create a test one through the API and delete it at the end):

1. open `#/p/<pid>/tasks`, send `Input.dispatchKeyEvent` with `key: "p"`, `modifiers: 4` (Meta; 2 = Ctrl on Linux) → `.cx-overlay` exists; again → it disappears;
2. Cmd+P, type a name in `.cx-search` (`Input.insertText`), Enter → `.cx-head .change-name` has the name, `.cx-file.on` exists;
3. click on `.fv-num` 3, Shift+click on 6 (`Input.dispatchMouseEvent` with `modifiers: 8`) → 4 `.cx-sel` rows, `.cx-bar` visible;
4. `Browser.grantPermissions` with `clipboardReadWrite`, click on "Copy reference" → `navigator.clipboard.readText()` = `<path>:3-6` (with the folder prefix on the project with 2 folders);
5. click on "Ask …" → `.cx-overlay` is gone, the chat's textarea starts with `@<path>:3-6 ` (absolute if the file is in a folder other than the agent's);
6. open a task modal (`#/p/<pid>/tasks/<id>`), Cmd+P, Esc → the explorer closed, `.task-modal`/the task modal still open;
7. select text in the code with `Runtime.evaluate` (Range on a `.fv-text`), Cmd+C → the clipboard has the selected text, not the reference;
8. delete a test file after the tree has loaded, click on it → "The file no longer exists.";
9. screenshots (explorer with selection, 1440 and 800), read with Read.

Expected: all checks `true`; layout without overlaps (the reference bar above the first selected line, the tree visible at 800).

- [ ] **Step 7: CLAUDE.md**

After the line "Done (files only on top): ..." (its 4-line block), add:

```
Done (code explorer, spec in docs/superpowers/specs/2026-10-12-hobstack-code-explorer-design.md): Cmd/Ctrl+P or the Code button
on the project's pages opens code-explorer.js (read-only): a tree by folders (lazy drawing, the state in
localStorage "hobstack-code-<pid>"), search by name, colored code. GET /api/projects/{id}/tree (the list from @, with
truncated/error) and /code-file?folder=&path= (only paths from the list, cache invalidated once, readIn + isBinary). Click / Shift+click
on numbers selects lines: Copy reference (path:42-50, the folder prefix with several folders), Ask <agent> puts
"@path:42-50 " in the chat (prefillChat; the path as at @). Cmd+C without selected text = the reference, Cmd+Shift+C = the path.
```
