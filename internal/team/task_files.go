package team

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hobstack/internal/config"
	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
	"hobstack/internal/taskfiles"
)

// copyTaskFile is taskfiles.Copy; tests replace it to see whether t.work is free during the copy.
var copyTaskFile = taskfiles.Copy

// attachTarget: what must be known in order to copy, read under t.work.
type attachTarget struct {
	task  store.Task
	agent store.Agent
	roots []string
	home  string
	files string // the project's files (the Files page); paths from there are shown relative
	dest  string
}

func (t *Team) attachTarget(c mcp.Caller, ref string) (attachTarget, error) {
	t.work.Lock()
	defer t.work.Unlock()
	var task store.Task
	var a store.Agent
	var err error
	if strings.TrimSpace(ref) == "" && c.TaskID != 0 {
		// attach_files and the automatic attach: the run's task, for anyone working on it (also the reviewer)
		if task, err = t.st.GetTask(c.TaskID); err != nil {
			return attachTarget{}, err
		}
		if task.Status == store.StatusArchived {
			return attachTarget{}, fmt.Errorf("%s was deleted by the user", task.Ref())
		}
		if a, err = t.st.GetAgent(c.AgentID); err != nil {
			return attachTarget{}, err
		}
	} else if task, a, err = t.todoTask(c, ref); err != nil {
		return attachTarget{}, err
	}
	if t.filesRoot == "" {
		return attachTarget{}, errors.New("files cannot be attached in this setup")
	}
	p, err := t.st.GetProject(task.ProjectID)
	if err != nil {
		return attachTarget{}, err
	}
	roots := make([]string, 0, len(p.Folders)+1)
	for _, f := range p.Folders {
		roots = append(roots, f.Path)
	}
	// the project's files: agents get them through --add-dir and often write deliverables there
	files := t.filesDir(p.ID)
	roots = append(roots, files)
	return attachTarget{task: task, agent: a, roots: roots, home: store.HomeFolder(a, p.Folders).Path,
		files: files, dest: config.TaskFilesDir(t.filesRoot, p.ID, task.ID)}, nil
}

// AttachFiles copies the files handed over at report_done and links them to the task.
// A file that cannot be copied breaks nothing: the agent learns which one and why.
// The copy (up to 20 x 50 MB) is done without t.work: a slow disk does not stop the other agents.
func (t *Team) AttachFiles(c mcp.Caller, ref string, paths []string) (string, error) {
	tg, err := t.attachTarget(c, ref)
	if err != nil {
		return "", err
	}
	task, a, roots, home, dest := tg.task, tg.agent, tg.roots, tg.home, tg.dest

	var attached, failed, same []string
	seen := map[string]bool{}
	existing, _ := t.st.ListTaskFiles(task.ID)
	for _, raw := range paths {
		key := strings.TrimSpace(raw)
		if seen[key] {
			continue
		}
		seen[key] = true
		if alreadyAttached(existing, home, key) {
			same = append(same, key)
			continue
		}
		cp, err := copyTaskFile(roots, home, raw, dest)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		// a file from the project's files: "research/leads.csv", not the long path from ~/.hobstack
		if rel, ok := taskfiles.RelIn(tg.files, cp.Path); ok {
			cp.Path = rel
		}
		agentID := a.ID
		tf := store.TaskFile{TaskID: task.ID, ProjectID: task.ProjectID, AgentID: &agentID, AgentName: a.Name,
			Path: cp.Path, Name: cp.Name, Stored: cp.Stored, Size: cp.Size, Mime: cp.Mime, Source: cp.Source}
		if err := t.st.AddTaskFile(&tf); err != nil {
			removeQuiet(dest, cp.Stored)
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		attached = append(attached, cp.Path)
	}

	out := "No files attached."
	if n := len(attached); n > 0 {
		out = fmt.Sprintf("Attached %d %s.", n, plural(n, "file", "files"))
		t.work.Lock() // the event goes into the history like any state change
		defer t.work.Unlock()
		t.taskMsg(task, "files_attached", a.Name, actorUser,
			fmt.Sprintf("%s attached %d %s", a.Name, n, plural(n, "file", "files")),
			"- "+strings.Join(attached, "\n- "))
		t.emit(c.ProjectID, "task", task)
	}
	if len(same) > 0 {
		out += " Already attached, unchanged: " + strings.Join(same, ", ") + "."
	}
	if len(failed) > 0 {
		out += " Not attached: " + strings.Join(failed, "; ") + "."
	}
	return out, nil
}

// alreadyAttached: the file (same original path) is already on the task and has not changed since. This way the automatic
// attach at the end of the run does not duplicate what the agent attached with attach_files.
func alreadyAttached(existing []store.TaskFile, home, raw string) bool {
	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(home, raw)
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil {
		return false
	}
	for _, f := range existing { // newest first
		if f.Source != abs {
			continue
		}
		return f.Size == info.Size() && !info.ModTime().After(f.CreatedAt.Add(time.Second))
	}
	return false
}

// AttachToChat: attach_files in a run without a task (chat). The files are copied to the project's files and appear
// in an agent message, as attachments.
func (t *Team) AttachToChat(c mcp.Caller, paths []string, note string) (string, error) {
	if t.filesRoot == "" {
		return "", errors.New("files cannot be attached in this setup")
	}
	t.work.Lock()
	a, err := t.st.GetAgent(c.AgentID)
	var p store.Project
	if err == nil {
		p, err = t.st.GetProject(c.ProjectID)
	}
	t.work.Unlock()
	if err != nil {
		return "", err
	}
	roots := make([]string, 0, len(p.Folders)+1)
	for _, f := range p.Folders {
		roots = append(roots, f.Path)
	}
	dest := t.filesDir(p.ID)
	roots = append(roots, dest)
	home := store.HomeFolder(a, p.Folders).Path

	var atts []store.Attachment
	var ids []int64
	var names, failed []string
	seen := map[string]bool{}
	for _, raw := range paths {
		key := strings.TrimSpace(raw)
		if seen[key] {
			continue
		}
		seen[key] = true
		cp, err := copyTaskFile(roots, home, raw, dest)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		att := store.Attachment{ProjectID: p.ID, Kind: store.KindMessageFile, Name: cp.Name, Stored: cp.Stored,
			Mime: cp.Mime, Size: cp.Size, Source: cp.Source}
		if err := t.st.AddAttachment(&att); err != nil {
			removeQuiet(dest, cp.Stored)
			failed = append(failed, fmt.Sprintf("%s (%s)", key, err))
			continue
		}
		atts = append(atts, att)
		ids = append(ids, att.ID)
		names = append(names, cp.Name)
	}
	out := "No files attached."
	if len(atts) > 0 {
		text := strings.TrimSpace(note)
		if text == "" {
			text = "Attached " + strings.Join(names, ", ")
		}
		t.mu.Lock()
		runID := t.active[c.AgentID].runID
		t.mu.Unlock()
		t.work.Lock()
		m := store.Message{ProjectID: p.ID, AgentID: a.ID, Kind: store.KindMsg, Author: a.Name, Text: text, RunID: runID, Delivered: true}
		err := t.st.AddMessage(&m)
		if err == nil {
			err = t.st.LinkAttachments(ids, m.ID)
		}
		if err == nil {
			m.Attachments = atts
			t.emit(p.ID, "message", m)
		}
		t.work.Unlock()
		if err != nil {
			return "", err
		}
		out = fmt.Sprintf("Attached %d %s to your chat with the user.", len(atts), plural(len(atts), "file", "files"))
	}
	if len(failed) > 0 {
		out += " Not attached: " + strings.Join(failed, "; ") + "."
	}
	return out, nil
}

// visualExt: the files the user checks by looking at them (screenshots, images, SVG, PDF).
var visualExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".avif": true, ".svg": true, ".pdf": true}

const (
	maxAutoVisuals    = 10
	maxAutoVisualSize = 10 << 20
)

// visualFiles: the visual files created or changed in the run (Write / Edit and through the shell), at most maxAutoVisuals.
func visualFiles(changes []runner.FileChange) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range changes {
		if c.Kind == "delete" || seen[c.Path] || !visualExt[strings.ToLower(filepath.Ext(c.Path))] {
			continue
		}
		seen[c.Path] = true
		info, err := os.Stat(c.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxAutoVisualSize {
			continue
		}
		out = append(out, c.Path)
		if len(out) == maxAutoVisuals {
			break
		}
	}
	return out
}

// attachVisuals: at the end of a run on a task, the images / SVGs / PDFs made in the run get attached to the task by themselves
// (without duplicates with what the agent attached). Called from finish, before t.work (the copy can take a while).
func (t *Team) attachVisuals(agentID int64, o runner.Outcome) {
	t.mu.Lock()
	ar, ok := t.active[agentID]
	t.mu.Unlock()
	if !ok || ar.runID != o.RunID || ar.taskID == 0 {
		return
	}
	paths := visualFiles(o.Changes)
	if len(paths) == 0 {
		return
	}
	c := mcp.Caller{ProjectID: ar.projectID, AgentID: agentID, TaskID: ar.taskID}
	if _, err := t.AttachFiles(c, "", paths); err != nil {
		log.Printf("run %s: attaching visuals: %v", o.RunID, err)
	}
}

// removeQuiet deletes a copy left without a row in the database.
func removeQuiet(dir, name string) {
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
		log.Printf("task files: cannot remove %s: %v", name, err)
	}
}
