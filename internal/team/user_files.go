package team

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"hobstack/internal/config"
	"hobstack/internal/prompt"
	"hobstack/internal/store"
)

// StagedFile is a file uploaded by the user, already written to disk in Dir/Stored (staging),
// but still without a row in task_files. The move into task-files/<task>/ happens under t.work.
type StagedFile struct {
	Dir    string // the staging folder (same disk as task-files, so rename works)
	Stored string // the name on disk (random prefix + name), kept after the move
	Name   string // the displayed name (cleaned with store.CleanFileName)
	Mime   string
	Size   int64
}

// MaxUserFiles: how many files the user can put on a task.
const MaxUserFiles = 50

// TooManyFilesError: MaxUserFiles would be exceeded (web: 400).
type TooManyFilesError string

func (e TooManyFilesError) Error() string { return string(e) }

var errNoFilesRoot = errors.New("files cannot be attached in this setup")

// UserCreateTaskWithFiles is UserCreateTask with the user's files: their rows exist
// before Kick, so the agent cannot start on the task without them. On error nothing remains
// created; the staging files are deleted by the caller.
func (t *Team) UserCreateTaskWithFiles(projectID int64, title, description string, agentID, stageID int64, files []StagedFile) (store.Task, error) {
	t.work.Lock()
	defer t.work.Unlock()
	return t.userCreateTask(projectID, title, description, agentID, taskOrigin{files: files, stageID: stageID})
}

// AddUserFiles: the user puts files on an existing task. By status:
// in progress / blocked: the assignee gets a note with the paths and the team is woken;
// review / done: only the event (no note and no extra run);
// queued: nothing, the files go into its turn.
func (t *Team) AddUserFiles(taskID int64, files []StagedFile) ([]store.TaskFile, error) {
	saved, kick, err := t.addUserFiles(taskID, files)
	if kick != 0 {
		t.Kick(kick) // after Unlock, as in UserComment
	}
	return saved, err
}

// addUserFiles is the body of AddUserFiles, under t.work; returns the project to wake (0 = none).
func (t *Team) addUserFiles(taskID int64, files []StagedFile) ([]store.TaskFile, int64, error) {
	t.work.Lock()
	defer t.work.Unlock()
	task, err := t.st.GetTask(taskID)
	if err != nil {
		return nil, 0, err
	}
	if task.Status == store.StatusArchived {
		return nil, 0, archivedError(task.Ref())
	}
	if len(files) == 0 {
		return []store.TaskFile{}, 0, nil
	}
	existing, err := t.st.ListUserTaskFiles(task.ID)
	if err != nil {
		return nil, 0, err
	}
	if err := checkUserFilesCap(task, len(existing), len(files)); err != nil {
		return nil, 0, err
	}
	saved, err := t.placeUserFiles(task, files)
	if err != nil {
		return nil, 0, err
	}
	who := ""
	if a, err := t.st.GetAgent(task.AssigneeID); err == nil {
		who = a.Name
	}
	lines := t.fileLines(task, saved)
	t.userFilesEvent(task, who, lines)
	t.emit(task.ProjectID, "task", task)
	if task.Status != store.StatusInProgress && task.Status != store.StatusBlocked {
		return saved, 0, nil
	}
	n := len(saved)
	text := fmt.Sprintf("The user attached %d %s to %s:\n%s", n, plural(n, "file", "files"), task.Ref(), strings.Join(lines, "\n"))
	if err := t.note(task.ProjectID, task.AssigneeID, clip(text), false); err != nil {
		log.Printf("task %d: user files note: %v", task.ID, err)
		return saved, 0, nil
	}
	return saved, task.ProjectID, nil
}

// checkUserFilesCap: at most MaxUserFiles user files on a task.
func checkUserFilesCap(task store.Task, have, adding int) error {
	if have+adding <= MaxUserFiles {
		return nil
	}
	if have == 0 {
		return TooManyFilesError(fmt.Sprintf("a task can have at most %d of your files; you chose %d", MaxUserFiles, adding))
	}
	return TooManyFilesError(fmt.Sprintf("a task can have at most %d of your files; %s already has %d and you are adding %d",
		MaxUserFiles, task.Ref(), have, adding))
}

// placeUserFiles moves the files from staging into task-files/<task>/ and adds them in a
// transaction. On error it deletes the moved copies. Called with t.work held.
func (t *Team) placeUserFiles(task store.Task, files []StagedFile) ([]store.TaskFile, error) {
	if t.filesRoot == "" {
		return nil, errNoFilesRoot
	}
	dest := config.TaskFilesDir(t.filesRoot, task.ProjectID, task.ID)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	var moved []string
	undo := func() {
		for _, name := range moved {
			removeQuiet(dest, name)
		}
	}
	rows := make([]*store.TaskFile, 0, len(files))
	for _, f := range files {
		if err := os.Rename(filepath.Join(f.Dir, f.Stored), filepath.Join(dest, f.Stored)); err != nil {
			undo()
			return nil, fmt.Errorf("saving %s: %w", f.Name, err)
		}
		moved = append(moved, f.Stored)
		rows = append(rows, &store.TaskFile{TaskID: task.ID, ProjectID: task.ProjectID, AgentName: store.UserFileAuthor,
			Path: f.Name, Name: f.Name, Stored: f.Stored, Size: f.Size, Mime: f.Mime})
	}
	if err := t.st.AddTaskFiles(rows); err != nil {
		undo()
		return nil, err
	}
	out := make([]store.TaskFile, len(rows))
	for i, r := range rows {
		out[i] = *r
	}
	return out, nil
}

// userFilesEvent: "You attached N files" in the history; the body has the rows "- <path> (<name>)".
func (t *Team) userFilesEvent(task store.Task, to string, lines []string) {
	n := len(lines)
	t.taskMsg(task, "user_files", actorUser, to, fmt.Sprintf("You attached %d %s", n, plural(n, "file", "files")),
		strings.Join(lines, "\n"))
}

// fileLines: "- <absolute path> (<name>)", as in the turn (prompt.TaskTurn).
func (t *Team) fileLines(task store.Task, list []store.TaskFile) []string {
	dir := config.TaskFilesDir(t.filesRoot, task.ProjectID, task.ID)
	out := make([]string, len(list))
	for i, f := range list {
		out[i] = fmt.Sprintf("- %s (%s)", filepath.Join(dir, f.Stored), f.Name)
	}
	return out
}

// userFileRefs: the user's files for a task's turn, with the absolute path of the copy:
// the task's, then those of the thread it continues (ThreadID) and of the parent, without duplicates;
// in each group the newest first.
func (t *Team) userFileRefs(task store.Task) []prompt.FileRef {
	if t.filesRoot == "" || task.ID == 0 {
		return nil
	}
	ids := []int64{task.ID}
	for _, id := range []*int64{task.ThreadID, task.ParentTaskID} {
		if id != nil && !slices.Contains(ids, *id) {
			ids = append(ids, *id)
		}
	}
	var refs []prompt.FileRef
	for _, id := range ids {
		list, err := t.st.ListUserTaskFiles(id)
		if err != nil {
			log.Printf("task %d: user files: %v", id, err)
			continue
		}
		dir := config.TaskFilesDir(t.filesRoot, task.ProjectID, id)
		for _, f := range list {
			refs = append(refs, prompt.FileRef{Name: f.Name, Path: filepath.Join(dir, f.Stored)})
		}
	}
	return refs
}
