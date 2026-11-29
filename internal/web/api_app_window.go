package web

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"hobstack/internal/appprefs"
)

// AppWindow: what main tells the web layer about the app's own window (macOS / Windows).
// Unset (tests, Linux) = the window does not exist, the UI does not show the choice.
type AppWindow struct {
	Supported bool
	Reason    string // why it is not available ("" when Supported)
	Show      func() // opens the UI as the preference says (window or browser)
}

// SetAppWindow enables the "Open HobStack in" choice and POST /api/app/show.
func (s *Server) SetAppWindow(w AppWindow) { s.window = &w }

// windowState: the window fields of GET /api/app.
func (s *Server) windowState() map[string]any {
	st := map[string]any{"openIn": appprefs.Load(s.app.root).OpenIn, "windowSupported": false, "windowReason": ""}
	if s.window != nil {
		st["windowSupported"] = s.window.Supported
		st["windowReason"] = s.window.Reason
	}
	return st
}

func (s *Server) setOpenIn(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not available"})
		return
	}
	var in struct {
		OpenIn string `json:"openIn"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.OpenIn != appprefs.OpenWindow && in.OpenIn != appprefs.OpenBrowser {
		writeErr(w, http.StatusBadRequest, `openIn must be "window" or "browser"`)
		return
	}
	if s.window == nil || !s.window.Supported {
		writeErr(w, http.StatusConflict, "app window is not available")
		return
	}
	if err := appprefs.Update(s.app.root, func(p *appprefs.Prefs) { p.OpenIn = in.OpenIn }); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.appState())
}

// showApp: the second start of HobStack asks the running instance to show its window (or the browser).
func (s *Server) showApp(w http.ResponseWriter, r *http.Request) {
	if s.window == nil || s.window.Show == nil {
		writeErr(w, http.StatusServiceUnavailable, "not available")
		return
	}
	w.WriteHeader(http.StatusNoContent)
	go s.window.Show()
}

// downloadsDir: the user's ~/Downloads (created if missing).
func (s *Server) downloadsDir() (string, error) {
	dir := filepath.Join(s.app.home, "Downloads")
	return dir, os.MkdirAll(dir, 0o755)
}

// maxNameBytes: the limit of a file name on macOS / Linux / Windows (255 bytes / characters).
const maxNameBytes = 255

// uniqueName: "report.pdf", then "report (2).pdf", "report (3).pdf"... the first free name in dir.
// "" if it finds none (name too long for the suffix, file system error, over 1000 attempts):
// without a limit, an error other than "does not exist" would loop forever.
func uniqueName(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if ext == name { // ".env": no extension to split off
		base, ext = name, ""
	}
	candidate := name
	for i := 2; i <= 1000; i++ {
		if len(candidate) > maxNameBytes {
			return ""
		}
		_, err := os.Lstat(filepath.Join(dir, candidate))
		if os.IsNotExist(err) {
			return candidate
		}
		if err != nil {
			return ""
		}
		candidate = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	return ""
}

// fileResponse: a ResponseWriter that writes the response body into a file (the download from the window).
type fileResponse struct {
	f      *os.File
	header http.Header
	status int
	err    error
}

func (fr *fileResponse) Header() http.Header { return fr.header }
func (fr *fileResponse) WriteHeader(code int) {
	if fr.status == 0 {
		fr.status = code
	}
}
func (fr *fileResponse) Write(b []byte) (int, error) {
	if fr.status == 0 {
		fr.status = http.StatusOK
	}
	n, err := fr.f.Write(b)
	if err != nil && fr.err == nil {
		fr.err = err
	}
	return n, err
}

// downloadFile: the app's own window has no browser downloads bar, so the UI asks the server to
// save the file in Downloads. The server calls its own handler (no network), only for /api/ paths.
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeErr(w, http.StatusServiceUnavailable, "not available")
		return
	}
	var in struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if !strings.HasPrefix(in.URL, "/api/") {
		writeErr(w, http.StatusBadRequest, "only HobStack files can be saved")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || filepath.Base(name) != name ||
		len(name) > maxNameBytes {
		writeErr(w, http.StatusBadRequest, "bad file name")
		return
	}
	dir, err := s.downloadsDir()
	if err != nil {
		fail(w, err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".hobstack-download-*")
	if err != nil {
		fail(w, err)
		return
	}
	defer os.Remove(tmp.Name()) // after rename it no longer exists: Remove does nothing
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, in.URL, nil)
	if err != nil {
		tmp.Close()
		writeErr(w, http.StatusBadRequest, "bad url")
		return
	}
	req.Host = r.Host // the server's host guard wants 127.0.0.1 / localhost
	fr := &fileResponse{f: tmp, header: http.Header{}}
	s.Handler().ServeHTTP(fr, req)
	closeErr := tmp.Close()
	if fr.status != http.StatusOK {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("cannot download the file (%d)", fr.status))
		return
	}
	if fr.err != nil || closeErr != nil {
		fail(w, fmt.Errorf("saving the file: %v %v", fr.err, closeErr))
		return
	}
	s.dlMu.Lock() // two downloads with the same name must not take the same free name
	defer s.dlMu.Unlock()
	free := uniqueName(dir, name)
	if free == "" {
		writeErr(w, http.StatusConflict, "a file with this name already exists in Downloads; rename or move it, then try again")
		return
	}
	dest := filepath.Join(dir, free)
	if err := os.Rename(tmp.Name(), dest); err != nil {
		fail(w, err)
		return
	}
	os.Chmod(dest, 0o644)
	writeJSON(w, http.StatusOK, map[string]string{"path": dest})
}

// revealDownload: "Show in Finder" after a download; only files directly in ~/Downloads.
func (s *Server) revealDownload(w http.ResponseWriter, r *http.Request) {
	if s.app == nil || s.opener == nil {
		writeErr(w, http.StatusServiceUnavailable, "not available")
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	dir := filepath.Join(s.app.home, "Downloads")
	path := filepath.Clean(in.Path)
	info, err := os.Lstat(path)
	if filepath.Dir(path) != dir || err != nil || !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "only files saved to Downloads")
		return
	}
	if err := s.opener.Reveal(path); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
