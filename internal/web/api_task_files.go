package web

import (
	"errors"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"hobstack/internal/config"
	"hobstack/internal/store"
	"hobstack/internal/taskfiles"
	"hobstack/internal/team"
)

// fileVersion: an older handover of the same path.
type fileVersion struct {
	ID        int64     `json:"id"`
	TaskID    int64     `json:"taskId"`
	Ref       string    `json:"ref,omitempty"` // T-N, only where files come from several tasks (Run history)
	Size      int64     `json:"size"`
	AgentName string    `json:"agentName"`
	CreatedAt time.Time `json:"createdAt"`
}

// fileGroup: the latest version of a path, with the older versions.
type fileGroup struct {
	store.TaskFile
	Ref      string        `json:"ref,omitempty"`
	Versions []fileVersion `json:"versions"`
}

// groupFiles: the list comes newest first; the first occurrence of a path is the current version.
// The order of the groups = the order of the current versions (newest first).
func groupFiles(list []store.TaskFile) []fileGroup {
	out := []fileGroup{}
	at := map[string]int{} // path -> index in out
	for _, f := range list {
		if i, ok := at[f.Path]; ok {
			out[i].Versions = append(out[i].Versions, fileVersion{ID: f.ID, TaskID: f.TaskID, Size: f.Size, AgentName: f.AgentName, CreatedAt: f.CreatedAt})
			continue
		}
		at[f.Path] = len(out)
		out = append(out, fileGroup{TaskFile: f, Versions: []fileVersion{}})
	}
	return out
}

// withRefs puts the task's T-N on each group and version (refs: task id -> "T-N").
func withRefs(groups []fileGroup, refs map[int64]string) []fileGroup {
	for i := range groups {
		groups[i].Ref = refs[groups[i].TaskID]
		for j := range groups[i].Versions {
			groups[i].Versions[j].Ref = refs[groups[i].Versions[j].TaskID]
		}
	}
	return groups
}

type subtaskFiles struct {
	TaskID int64       `json:"taskId"`
	Ref    string      `json:"ref"`
	Title  string      `json:"title"`
	Files  []fileGroup `json:"files"`
}

// getTaskFiles: the modal's Files tab (the task's files and the sub-tasks').
func (s *Server) getTaskFiles(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetTask(id); err != nil {
		fail(w, err)
		return
	}
	own, err := s.st.ListTaskFiles(id)
	if err != nil {
		fail(w, err)
		return
	}
	desc, err := s.st.ListDescendantFiles(id)
	if err != nil {
		fail(w, err)
		return
	}
	// desc comes ordered by task: we group by task keeping the order
	subs := []subtaskFiles{}
	var cur []store.TaskFile
	flush := func() {
		if len(cur) == 0 {
			return
		}
		sub := subtaskFiles{TaskID: cur[0].TaskID, Files: groupFiles(cur)}
		if t, err := s.st.GetTask(sub.TaskID); err == nil {
			sub.Ref, sub.Title = t.Ref(), t.Title
		}
		subs = append(subs, sub)
		cur = nil
	}
	for _, f := range desc {
		if len(cur) > 0 && cur[0].TaskID != f.TaskID {
			flush()
		}
		cur = append(cur, f)
	}
	flush()
	// the user's files ("From you") separate from the agents' deliverables
	var mine, theirs []store.TaskFile
	for _, f := range own {
		if f.FromUser() {
			mine = append(mine, f)
		} else {
			theirs = append(theirs, f)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": groupFiles(mine), "files": groupFiles(theirs), "subtasks": subs})
}

// stageUploads writes the uploaded files into a staging folder in task-files (same disk,
// so team can move them with rename). The caller deletes the folder with os.RemoveAll afterwards.
func (s *Server) stageUploads(projectID int64, files []*multipart.FileHeader) (string, []team.StagedFile, error) {
	parent := filepath.Join(s.dirs.Projects, strconv.FormatInt(projectID, 10), "task-files")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(parent, ".staging-")
	if err != nil {
		return "", nil, err
	}
	out := make([]team.StagedFile, 0, len(files))
	for _, fh := range files {
		name := store.CleanFileName(fh.Filename)
		src, err := fh.Open()
		if err != nil {
			return dir, nil, err
		}
		c, err := taskfiles.Save(src, name, dir)
		src.Close()
		if err != nil {
			return dir, nil, err
		}
		out = append(out, team.StagedFile{Dir: dir, Stored: c.Stored, Name: c.Name, Mime: normalizeMime(c.Mime), Size: c.Size})
	}
	return dir, out, nil
}

// removeStaging deletes the staging folder (what was not moved into the task).
func removeStaging(dir string) {
	if dir == "" {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("task files: cannot remove staging %s: %v", dir, err)
	}
}

// uploadTaskFiles: the user puts files on an existing task (the modal's Files tab).
func (s *Server) uploadTaskFiles(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	task, err := s.st.GetTask(id)
	if err != nil {
		fail(w, err)
		return
	}
	// checked here too, so a deleted task does not get 200 MB for nothing (team checks again under the lock)
	if task.Status == store.StatusArchived {
		writeErr(w, http.StatusConflict, task.Ref()+" was deleted; restore it first.")
		return
	}
	files, err := s.readUploads(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	if len(files) == 0 {
		fail(w, badRequest("choose at least one file"))
		return
	}
	dir, staged, err := s.stageUploads(task.ProjectID, files)
	defer removeStaging(dir)
	if err != nil {
		fail(w, err)
		return
	}
	saved, err := s.team.AddUserFiles(id, staged)
	if errors.Is(err, team.ErrArchived) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

// serveTaskFile: a handed-over file; ?download=1 forces the download.
func (s *Server) serveTaskFile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	tf, err := s.st.GetTaskFile(id)
	if err != nil {
		fail(w, err)
		return
	}
	f, err := os.Open(filepath.Join(config.TaskFilesDir(s.dirs.Projects, tf.ProjectID, tf.TaskID), tf.Stored))
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "the file is missing from disk")
			return
		}
		fail(w, err)
		return
	}
	defer f.Close()
	serveStored(w, r, f, tf.Name, tf.Mime, tf.CreatedAt, r.URL.Query().Get("download") == "1")
}
