// Package opener opens a project's folder in the file manager,
// in an installed editor, or its html page in the browser. The commands run
// locally, on the user's computer, and only for known applications.
package opener

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

var (
	ErrNoHTML        = errors.New("no .html file found in the project folder")
	ErrUnknownEditor = errors.New("unknown or not installed editor")
)

// Editor is an editor detected on the computer.
type Editor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// spec describes how we find and start an editor on each system.
type spec struct {
	id, name string
	macApps  []string // the application name in /Applications (there may be several variants)
	command  string   // the command in PATH on Windows/Linux
}

// known is the list of editors we know how to open, in the UI order.
var known = []spec{
	{"phpstorm", "PhpStorm", []string{"PhpStorm"}, "phpstorm"},
	{"vscode", "VS Code", []string{"Visual Studio Code"}, "code"},
	{"cursor", "Cursor", []string{"Cursor"}, "cursor"},
	{"idea", "IntelliJ IDEA", []string{"IntelliJ IDEA", "IntelliJ IDEA Ultimate", "IntelliJ IDEA CE"}, "idea"},
	{"webstorm", "WebStorm", []string{"WebStorm"}, "webstorm"},
	{"goland", "GoLand", []string{"GoLand"}, "goland"},
	{"sublime", "Sublime Text", []string{"Sublime Text"}, "subl"},
	{"zed", "Zed", []string{"Zed"}, "zed"},
}

// detect returns the installed editors. The checks are received as functions,
// so it can be tested without real applications.
func detect(mac bool, appExists func(app string) bool, cmdExists func(cmd string) bool) []Editor {
	out := []Editor{}
	for _, s := range known {
		found := false
		if mac {
			for _, app := range s.macApps {
				if appExists(app) {
					found = true
					break
				}
			}
		} else {
			found = cmdExists(s.command)
		}
		if found {
			out = append(out, Editor{ID: s.id, Name: s.name})
		}
	}
	return out
}

// macAppPath returns the application's path (in /Applications or ~/Applications), or "".
func macAppPath(app string) string {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
		p := filepath.Join(dir, app+".app")
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return p
		}
	}
	return ""
}

// FindHTML looks for the page to open in the browser, only in the folder root:
// index.html has priority, otherwise the first .html file in alphabetical order.
func FindHTML(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var pages []string
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".html") {
			continue
		}
		if strings.EqualFold(e.Name(), "index.html") {
			return filepath.Join(dir, e.Name()), nil
		}
		pages = append(pages, e.Name())
	}
	if len(pages) == 0 {
		return "", ErrNoHTML
	}
	sort.Strings(pages)
	return filepath.Join(dir, pages[0]), nil
}

// Native: opening in Finder done by the application itself (macOS, cmd/hobstack/finder_darwin.go). `open` started
// from the background cannot yield the front: since macOS 14 Finder becomes active, but its window stays under the
// HobStack window. nil = the system commands (open / explorer / xdg-open).
var Native func(path string, reveal bool) error

// Opener opens things on the current system.
type Opener struct {
	editors []Editor
}

// New detects the installed editors (once, at startup).
func New() *Opener {
	mac := runtime.GOOS == "darwin"
	appExists := func(app string) bool { return macAppPath(app) != "" }
	cmdExists := func(cmd string) bool { _, err := exec.LookPath(cmd); return err == nil }
	return &Opener{editors: detect(mac, appExists, cmdExists)}
}

func (o *Opener) Editors() []Editor { return o.editors }

// OpenFolder opens the folder in the file manager.
func (o *Opener) OpenFolder(dir string) error {
	if Native != nil {
		return Native(dir, false)
	}
	name, args := folderCommand(dir)
	return start(name, args...)
}

// OpenFile opens the file with the default application (html -> browser).
func (o *Opener) OpenFile(path string) error {
	name, args := fileCommand(path)
	return start(name, args...)
}

// Reveal opens the file's folder in Finder / Explorer, with the file selected (on Linux only the folder).
func (o *Opener) Reveal(path string) error {
	if Native != nil {
		return Native(path, true)
	}
	switch runtime.GOOS {
	case "darwin":
		return start("open", "-R", path)
	case "windows":
		return start("explorer", "/select,"+path)
	default:
		return start("xdg-open", filepath.Dir(path))
	}
}

// OpenInEditor opens the folder in the editor with the given id, if it is installed.
func (o *Opener) OpenInEditor(id, dir string) error {
	for _, e := range o.editors {
		if e.ID != id {
			continue
		}
		for _, s := range known {
			if s.id == id {
				name, args := editorCommand(s, dir)
				return start(name, args...)
			}
		}
	}
	return ErrUnknownEditor
}

// start starts the command without waiting for it (the editor stays open).
func start(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait() // we collect the process when it ends, so it does not stay a zombie
	return nil
}

func folderCommand(dir string) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{dir}
	case "windows":
		return "explorer", []string{dir}
	default:
		return "xdg-open", []string{dir}
	}
}

func fileCommand(path string) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{path}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", path}
	default:
		return "xdg-open", []string{path}
	}
}

func editorCommand(s spec, dir string) (string, []string) {
	if runtime.GOOS == "darwin" {
		for _, app := range s.macApps {
			if p := macAppPath(app); p != "" {
				return "open", []string{"-a", p, dir}
			}
		}
	}
	return s.command, []string{dir}
}
