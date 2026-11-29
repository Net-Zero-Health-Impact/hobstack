package web

import (
	"context"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// The files from the system clipboard: Firefox gives the page only the first file on paste,
// so the page asks the server (local) for all of them. Both routes are POST with JSON: a foreign
// page cannot call them without a preflight (see guard), so it cannot read the files.

type clipFile struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	TooBig bool   `json:"tooBig"` // over 50 MB, as on upload: the page no longer asks for it
}

// clipPaths: the paths from the clipboard, with a timeout (osascript / PowerShell may hang)
func (s *Server) clipPaths(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	paths, err := s.clip(ctx)
	if err != nil {
		log.Printf("clipboard files: %v", err)
		return nil
	}
	return paths
}

// clipboardFiles: the regular files from the clipboard (folders and what does not exist are skipped)
func (s *Server) clipboardFiles(w http.ResponseWriter, r *http.Request) {
	files := []clipFile{}
	for _, p := range s.clipPaths(r.Context()) {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		files = append(files, clipFile{Path: p, Name: filepath.Base(p), Size: fi.Size(), TooBig: fi.Size() > maxFileSize})
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// clipboardFile: a file's content, only if it is in the clipboard right now
func (s *Server) clipboardFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.Path == "" || !slices.Contains(s.clipPaths(r.Context()), in.Path) {
		writeErr(w, http.StatusNotFound, "this file is no longer on the clipboard")
		return
	}
	f, err := os.Open(in.Path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "cannot read the file")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, "not a regular file")
		return
	}
	if fi.Size() > maxFileSize {
		writeErr(w, http.StatusBadRequest, "file exceeds 50 MB")
		return
	}
	ct := mime.TypeByExtension(filepath.Ext(in.Path))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	io.Copy(w, io.LimitReader(f, maxFileSize))
}
