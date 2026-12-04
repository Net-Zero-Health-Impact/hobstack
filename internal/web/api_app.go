package web

import (
	"net/http"
	"runtime"

	"hobstack/internal/appprefs"
	"hobstack/internal/autostart"
)

// appControl: start at login and quitting the app from Settings (HobStack runs without a terminal).
type appControl struct {
	exe, home, logFile string
	root               string // ~/.hobstack: the marker of the start-at-login choice
	quit               func() // stops the app (the context from main)
}

// SetApp enables Settings > App.
func (s *Server) SetApp(exe, home, root, logFile string, quit func()) {
	s.app = &appControl{exe: exe, home: home, root: root, logFile: logFile, quit: quit}
}

func (s *Server) appState() map[string]any {
	a := s.app
	st := map[string]any{
		"os":        runtime.GOOS,
		"autostart": autostart.Supported() && autostart.Enabled(a.home, a.exe),
		"supported": autostart.Supported(),
		"exe":       a.exe,
		"logFile":   a.logFile,
		"running":   max(s.runs.ActiveCount(), s.team.ActiveCount()),
	}
	st["notifyDone"], st["notifyNeeds"] = appprefs.Load(a.root).Notify()
	st["floating"], st["floatingSupported"] = s.floatingState()
	for k, v := range s.windowState() {
		st[k] = v
	}
	return st
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not available"})
		return
	}
	writeJSON(w, http.StatusOK, s.appState())
}

func (s *Server) setAutostart(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not available"})
		return
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	a := s.app
	var err error
	if in.Enabled {
		err = autostart.Enable(a.home, a.exe, a.logFile)
	} else {
		err = autostart.Disable(a.home, a.exe)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	autostart.MarkChosen(a.root) // the user's choice stays (the default start no longer changes it)
	writeJSON(w, http.StatusOK, s.appState())
}

// quitApp stops HobStack. With running agents it asks for force (their runs stop and the tasks go back
// in the queue at the next start).
func (s *Server) quitApp(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not available"})
		return
	}
	var in struct {
		Force bool `json:"force"`
	}
	if err := decodeOptional(r, &in); err != nil {
		fail(w, err)
		return
	}
	if n := max(s.runs.ActiveCount(), s.team.ActiveCount()); n > 0 && !in.Force {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "agents are running", "running": n})
		return
	}
	w.WriteHeader(http.StatusNoContent)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go s.app.quit()
}
