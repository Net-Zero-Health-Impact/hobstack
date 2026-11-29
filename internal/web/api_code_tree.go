package web

import (
	"errors"
	"io/fs"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"hobstack/internal/codefiles"
	"hobstack/internal/store"
)

// treeFolder: a project folder in the code explorer (Cmd/Ctrl+P)
type treeFolder struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Files     []string `json:"files"`     // relative, with "/", as with @ in chat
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

// getProjectTree: the files of each project folder, the same list as with @ in chat.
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

// codeFileView: a file opened in the code explorer
type codeFileView struct {
	Folder   int64  `json:"folder"`
	Path     string `json:"path"`
	Content  string `json:"content,omitempty"`
	Binary   bool   `json:"binary"`
	TooLarge bool   `json:"tooLarge"`
	// NotRegular: a folder (e.g. a git submodule) or a special file, listed by git
	NotRegular bool `json:"notRegular"`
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
// the folder's list (the same as for @): a file ignored by git or from node_modules cannot be requested
// by writing the path. Reading through os.OpenRoot (readIn), so ".." and symlinks pointing outside are refused.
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
	case errors.Is(err, fs.ErrNotExist):
		// deleted in the meantime: the cached list is old, the reloaded tree must no longer show it
		s.codeCache.Invalidate(folder.Path)
		fail(w, store.ErrNotFound)
		return
	case errors.Is(err, errOutside):
		fail(w, store.ErrNotFound)
		return
	case errors.Is(err, errTooLarge):
		v.TooLarge = true
	case errors.Is(err, errNotRegular):
		v.NotRegular = true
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
