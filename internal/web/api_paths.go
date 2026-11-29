package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"hobstack/internal/config"
	"hobstack/internal/store"
)

// Paths from chat (web/src/App.tsx, /Users/.../site/index.html, Checkout.tsx:42) become clickable: a file from the
// code list opens in the code explorer (at the line), the rest = Show in Finder / Explorer (a folder opens). Only paths from the project's folders and from its files on disk;
// the rest of the disk cannot be requested from here.

const (
	maxPathChecks = 200
	maxPathLen    = 1024
)

// lineSuffix: ":42", ":42:7" (line and column) or ":64-68" (range) at the end of a path
var lineSuffix = regexp.MustCompile(`:\d+([-:]\d+)?$`)

// pathRoots: the project's folders (the first = the agent's folder), then the project's files and those from tasks
func (s *Server) pathRoots(p store.Project, home store.Folder) (folders []store.Folder, extra []string) {
	folders = append(folders, home)
	for _, f := range p.Folders {
		if f.ID != home.ID {
			folders = append(folders, f)
		}
	}
	if s.dirs.Projects != "" {
		extra = []string{config.ProjectFilesDir(s.dirs.Projects, p.ID), config.ProjectTaskFilesDir(s.dirs.Projects, p.ID)}
	}
	return folders, extra
}

// resolvePath finds the path on disk: absolute (or ~/) in the project's folders, relative to the agent's folder
// (then to the other folders), or a name / a path tail that matches a single file in the project.
func (s *Server) resolvePath(p store.Project, home store.Folder, raw string) (abs string, dir bool, ok bool) {
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "@")
	raw = lineSuffix.ReplaceAllString(raw, "")
	if raw == "" || len(raw) > maxPathLen || strings.ContainsRune(raw, 0) {
		return "", false, false
	}
	if rest, found := strings.CutPrefix(raw, "~/"); found {
		if h, err := os.UserHomeDir(); err == nil {
			raw = filepath.Join(h, rest)
		}
	}
	folders, extra := s.pathRoots(p, home)
	if abs, dir, ok := s.resolveIn(folders, extra, raw); ok {
		return abs, dir, true
	}
	// then the linked projects: agents read them and mention them in chat (only if it is not in this project)
	var linked []store.Folder
	for _, lp := range s.linkedFolders(p.ID) {
		linked = append(linked, lp.Folders...)
	}
	return s.resolveIn(linked, nil, raw)
}

// linkedFolders: the projects linked to pid, with their folders
func (s *Server) linkedFolders(pid int64) []store.Project {
	links, err := s.st.LinkedProjects(pid)
	if err != nil {
		return nil
	}
	var out []store.Project
	for _, l := range links {
		if lp, err := s.st.GetProject(l.ID); err == nil {
			out = append(out, lp)
		}
	}
	return out
}

// resolveIn: the search from resolvePath in a set of folders (+ roots only for absolute paths)
func (s *Server) resolveIn(folders []store.Folder, extra []string, raw string) (abs string, dir bool, ok bool) {
	roots := append([]string(nil), extra...)
	for _, f := range folders {
		roots = append(roots, f.Path)
	}
	stat := func(path string) (string, bool, bool) {
		info, err := os.Stat(path)
		if err != nil {
			return "", false, false
		}
		return path, info.IsDir(), true
	}
	if filepath.IsAbs(raw) {
		raw = filepath.Clean(raw)
		for _, r := range roots {
			if r == "" {
				continue
			}
			if rel, err := filepath.Rel(r, raw); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return stat(raw)
			}
		}
		return "", false, false
	}
	rel := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(raw, "./")))
	if !filepath.IsLocal(rel) {
		return "", false, false
	}
	for _, f := range folders {
		if f.Path == "" {
			continue
		}
		if path, d, ok := stat(filepath.Join(f.Path, rel)); ok {
			return path, d, true
		}
	}
	// "Checkout.tsx" or "pages/Checkout.tsx": a single file in the project's list ends like this
	want := filepath.ToSlash(rel)
	match := ""
	for _, f := range folders {
		files, err := s.codeCache.Files(f.Path)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file == want || strings.HasSuffix(file, "/"+want) {
				if match != "" {
					return "", false, false // ambiguous
				}
				match = filepath.Join(f.Path, filepath.FromSlash(file))
			}
		}
	}
	if match == "" {
		return "", false, false
	}
	return stat(match)
}

// pathContext: the project and the agent's folder from chat (?agent / "agent" in body)
func (s *Server) pathContext(r *http.Request, agentID int64) (store.Project, store.Folder, error) {
	id, err := pathID(r)
	if err != nil {
		return store.Project{}, store.Folder{}, err
	}
	p, err := s.st.GetProject(id)
	if err != nil {
		return p, store.Folder{}, err
	}
	home := store.Folder{}
	if len(p.Folders) > 0 {
		home = p.Folders[0]
	}
	if agentID > 0 {
		if a, err := s.st.GetAgent(agentID); err == nil && a.ProjectID == p.ID {
			home = store.HomeFolder(a, p.Folders)
		}
	}
	return p, home, nil
}

// checkPaths: POST /api/projects/{id}/paths {paths, agent}: which of the paths from chat exist (only those become links).
func (s *Server) checkPaths(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
		Agent int64    `json:"agent"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if len(in.Paths) > maxPathChecks {
		in.Paths = in.Paths[:maxPathChecks]
	}
	p, home, err := s.pathContext(r, in.Agent)
	if err != nil {
		fail(w, err)
		return
	}
	found := map[string]any{}
	for _, raw := range in.Paths {
		abs, dir, ok := s.resolvePath(p, home, raw)
		if !ok {
			continue
		}
		res := map[string]any{"dir": dir}
		if !dir {
			if pid, fid, rel, ok := s.codeRef(p, abs); ok {
				res["folder"], res["file"] = fid, rel
				if pid != p.ID {
					res["project"] = pid // a file from a linked project: that project's explorer
				}
			}
		}
		found[raw] = res
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": found})
}

// codeRef: the project (its own or a linked one), the folder and the relative path (with /) of a file from the code list
// (the one in the code explorer); ok=false for files outside the list (ignored, the project's / tasks' files).
func (s *Server) codeRef(p store.Project, abs string) (int64, int64, string, bool) {
	if fid, rel, ok := s.codeRefIn(p.Folders, abs); ok {
		return p.ID, fid, rel, true
	}
	for _, lp := range s.linkedFolders(p.ID) {
		if fid, rel, ok := s.codeRefIn(lp.Folders, abs); ok {
			return lp.ID, fid, rel, true
		}
	}
	return 0, 0, "", false
}

func (s *Server) codeRefIn(folders []store.Folder, abs string) (int64, string, bool) {
	for _, f := range folders {
		if f.Path == "" {
			continue
		}
		rel, err := filepath.Rel(f.Path, abs)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		files, err := s.codeCache.Files(f.Path)
		if err != nil {
			continue
		}
		for _, file := range files {
			if file == rel {
				return f.ID, rel, true
			}
		}
	}
	return 0, "", false
}

// revealPath: POST /api/projects/{id}/reveal {path, agent}: the file selected in Finder / Explorer, the folder opened.
func (s *Server) revealPath(w http.ResponseWriter, r *http.Request) {
	if s.opener == nil {
		writeErr(w, http.StatusNotImplemented, "opening is not available on this system")
		return
	}
	var in struct {
		Path  string `json:"path"`
		Agent int64  `json:"agent"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	p, home, err := s.pathContext(r, in.Agent)
	if err != nil {
		fail(w, err)
		return
	}
	abs, dir, ok := s.resolvePath(p, home, in.Path)
	if !ok {
		writeErr(w, http.StatusNotFound, "not found in the project folders")
		return
	}
	if dir {
		err = s.opener.OpenFolder(abs)
	} else {
		err = s.opener.Reveal(abs)
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": abs, "dir": dir})
}
