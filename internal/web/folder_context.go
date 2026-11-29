package web

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxFolderContext is the same limit as for "Context for this folder".
const maxFolderContext = 20000

// folderContext: GET /api/folder-context?path=... reads CLAUDE.md from the folder,
// so the form can fill in "Context for this folder". It reads only this
// file; a missing folder or CLAUDE.md means found=false, not an error
// (the folder may be created only when the project is saved).
func (s *Server) folderContext(w http.ResponseWriter, r *http.Request) {
	dir, err := expandHome(strings.TrimSpace(r.URL.Query().Get("path")))
	if err != nil {
		fail(w, err)
		return
	}
	if dir == "" || !filepath.IsAbs(dir) {
		fail(w, badRequest("the folder must be an absolute path, e.g. /Users/you/project or ~/project"))
		return
	}
	body, err := os.ReadFile(filepath.Join(filepath.Clean(dir), "CLAUDE.md"))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		writeJSON(w, http.StatusOK, map[string]any{"found": false, "content": "", "truncated": false})
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	content := strings.TrimSpace(string(body))
	truncated := utf8.RuneCountInString(content) > maxFolderContext
	if truncated {
		content = string([]rune(content)[:maxFolderContext])
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": true, "content": content, "truncated": truncated})
}
