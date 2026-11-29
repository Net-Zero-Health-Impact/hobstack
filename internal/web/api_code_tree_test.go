package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
		t.Fatalf("node_modules should have been skipped: %v", got)
	}
	if res.Folders[0].Truncated || res.Folders[0].Error != "" || res.Folders[0].Path != api {
		t.Fatalf("%+v", res.Folders[0])
	}
	if code, _ := e.do(t, "GET", "/api/projects/999999/tree", nil); code != http.StatusNotFound {
		t.Fatalf("missing project: %d", code)
	}
}

// git repo: files in .gitignore do not appear
func TestProjectTreeGitignore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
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
			t.Fatalf(".env is ignored by git: %v", files)
		}
	}
}

// a folder deleted from disk: error only on it, the response stays 200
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
	// binary: no content
	if code, res := getCode(t, e, p.ID, apiID, "logo.png"); code != 200 || !res.Binary || res.Content != "" {
		t.Fatalf("binary: %d %+v", code, res)
	}
	// > 1 MB: no content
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
		t.Fatalf("other project: %d", code)
	}
	// a file created after the list entered the cache: it is read (invalidation)
	writeFiles(t, api, "app/New.php")
	if code, _ := getCode(t, e, p.ID, apiID, "app/New.php"); code != 200 {
		t.Fatalf("new file: %d", code)
	}
	// a file deleted after the list entered the cache: 404
	os.Remove(filepath.Join(api, "app", "New.php"))
	if code, _ := getCode(t, e, p.ID, apiID, "app/New.php"); code != http.StatusNotFound {
		t.Fatalf("deleted file: %d", code)
	}
	// after the 404, the tree no longer has the file (the cache was invalidated)
	if files := getTree(t, e, p.ID).Folders[0].Files; slices.Contains(files, "app/New.php") {
		t.Fatalf("the deleted file stayed in the tree: %v", files)
	}
}

// git repo: a tracked file deleted from disk (rm without commit) no longer appears in the list
func TestProjectTreeGitDeleted(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
	}
	e := setup(t)
	dir := t.TempDir()
	writeFiles(t, dir, "keep.go", "old.go")
	for _, args := range [][]string{{"init", "-q"}, {"add", "keep.go", "old.go"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	os.Remove(filepath.Join(dir, "old.go"))
	p := e.createProject(t, dir)
	if files := getTree(t, e, p.ID).Folders[0].Files; slices.Contains(files, "old.go") || !slices.Contains(files, "keep.go") {
		t.Fatalf("%v", files)
	}
}

// a symlink in the folder to a file outside: listed by git (new, not ignored file), refused at read
func TestCodeFileSymlinkOutside(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
	}
	e := setup(t)
	dir, outside := t.TempDir(), t.TempDir()
	writeFiles(t, outside, "secret.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Skip("no symlink: ", err)
	}
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	p := e.createProject(t, dir)
	// link.txt is in the list (git sees it as a new file), so the refusal comes from os.OpenRoot, not from the list
	if files := getTree(t, e, p.ID).Folders[0].Files; !slices.Contains(files, "link.txt") {
		t.Fatalf("link.txt is missing from the list: %v", files)
	}
	if code, res := getCode(t, e, p.ID, p.Folders[0].ID, "link.txt"); code != http.StatusNotFound {
		t.Fatalf("symlink outside: %d %+v", code, res)
	}
}

// git submodule (gitlink): it appears in the list as a file, but it is a folder; the response says so, without 500
func TestCodeFileSubmodule(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is missing")
	}
	e := setup(t)
	dir := t.TempDir()
	inner := filepath.Join(dir, "lib")
	writeFiles(t, inner, "x.go")
	git := func(d string, args ...string) {
		t.Helper()
		full := append([]string{"-C", d, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "protocol.file.allow=always"}, args...)
		if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git(inner, "init", "-q")
	git(inner, "add", "x.go")
	git(inner, "commit", "-q", "-m", "x")
	git(dir, "init", "-q")
	git(dir, "add", "lib")
	p := e.createProject(t, dir)
	if files := getTree(t, e, p.ID).Folders[0].Files; !slices.Contains(files, "lib") {
		t.Fatalf("the submodule is missing from the list: %v", files)
	}
	q := url.Values{"folder": {itoa(p.Folders[0].ID)}, "path": {"lib"}}
	code, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID)+"/code-file?"+q.Encode(), nil)
	var res struct {
		NotRegular bool   `json:"notRegular"`
		Content    string `json:"content"`
	}
	json.Unmarshal(raw, &res)
	if code != 200 || !res.NotRegular || res.Content != "" {
		t.Fatalf("%d %s", code, raw)
	}
}

// the file as such for preview: type by extension, sandbox, only from the folder's list
func TestCodeRaw(t *testing.T) {
	e := setup(t)
	p, api, _ := twoFolders(t, e)
	writeFiles(t, api, "site/index.html", "site/logo.svg", "node_modules/x/a.png")
	fid := itoa(p.Folders[0].ID)
	res, err := http.Get(e.ts.URL + "/api/projects/" + itoa(p.ID) + "/raw/" + fid + "/site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/html; charset=utf-8" ||
		res.Header.Get("Content-Security-Policy") != "sandbox allow-scripts allow-forms allow-popups allow-modals" {
		t.Fatalf("html: %d %v", res.StatusCode, res.Header)
	}
	if code, _ := e.do(t, "GET", "/api/projects/"+itoa(p.ID)+"/raw/"+fid+"/site/logo.svg", nil); code != 200 {
		t.Fatalf("svg: %d", code)
	}
	for _, bad := range []string{"/node_modules/x/a.png", "/../etc/passwd", "/site/nope.png"} {
		if code, _ := e.do(t, "GET", "/api/projects/"+itoa(p.ID)+"/raw/"+fid+bad, nil); code == 200 {
			t.Fatalf("%s: served", bad)
		}
	}
}
