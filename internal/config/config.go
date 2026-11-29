package config

import (
	"os"
	"path/filepath"
	"strconv"
)

// AppName is the application's name. The data folder, the database
// file and the displayed texts are derived from it. To rename the application: change the
// constant, rename cmd/<name> and run `go mod edit -module <name>`
// plus a replace on the imports.
const AppName = "hobstack"

// DisplayName is the name displayed in the UI (the page title, the wizard panel).
const DisplayName = "HobStack"

// Version is the application's version (semver without "v"), set at build:
//
//	go build -ldflags "-X hobstack/internal/config.Version=1.0.0"
//
// (scripts/build-release.sh for releases, scripts/build.sh locally). A plain go build stays "dev".
var Version = "dev"

// UpdateRepo is the GitHub repo with the releases (in-app update).
const UpdateRepo = "vladutt/hobstack"

// Paths holds all the on-disk locations used by the application.
type Paths struct {
	Root string // ~/.hobstack
	DB   string // ~/.hobstack/hobstack.db
	Logs string // ~/.hobstack/logs/runs

	Projects   string // the projects' files
	Workspaces string // default working folders; not created here
}

func Default() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	root := filepath.Join(home, "."+AppName)
	if dir := InstallDir(); dir != "" {
		root = filepath.Join(dir, "data")
	}
	return PathsAt(home, root), nil
}

// PathsAt returns the locations for the data in root.
func PathsAt(home, root string) Paths {
	return Paths{
		Root: root,
		DB:   filepath.Join(root, AppName+".db"),
		Logs: filepath.Join(root, "logs", "runs"),

		Projects:   filepath.Join(root, "projects"),
		Workspaces: filepath.Join(home, "HobStack"),
	}
}

// InstallMarker: the file put by the installer next to the exe; with it, the data lives in <folder>/data, next to the binary.
const InstallMarker = AppName + ".portable"

// InstallDir: the binary's folder if HobStack is installed with the installer (it has InstallMarker next to it), otherwise "".
func InstallDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, InstallMarker)); err != nil {
		return ""
	}
	return dir
}

// Ensure creates the folders if they do not exist.
func (p Paths) Ensure() error {
	for _, d := range []string{p.Root, p.Logs, p.Projects} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// ProjectFilesDir returns the folder with a project's files.
func ProjectFilesDir(projectsRoot string, id int64) string {
	return filepath.Join(projectsRoot, strconv.FormatInt(id, 10), "files")
}

// ProjectBrainstormDir: the folder with the project's brainstorming files (<dir>/<topicID>/ per topic).
func ProjectBrainstormDir(projectsRoot string, projectID int64) string {
	return filepath.Join(projectsRoot, strconv.FormatInt(projectID, 10), "brainstorm")
}

// ProjectTaskFilesDir: the folder with the files from a project's tasks (task-files/<task>/ under it).
func ProjectTaskFilesDir(projectsRoot string, projectID int64) string {
	return filepath.Join(projectsRoot, strconv.FormatInt(projectID, 10), "task-files")
}

// TaskFilesDir: the copies of the files handed over on a task (report_done files).
func TaskFilesDir(projectsRoot string, projectID, taskID int64) string {
	return filepath.Join(ProjectTaskFilesDir(projectsRoot, projectID), strconv.FormatInt(taskID, 10))
}
