package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"hobstack/internal/claudecli"
)

// claudeSetup: Claude Code on the machine (the start page when it is missing or not logged in). held = HobStack started
// without claude and stopped new runs (team.Hold) until it finds it.
type claudeSetup struct {
	home    string
	ctx     context.Context
	install *claudecli.Installer
	find    func(home string) string // tests give another search

	mu      sync.Mutex
	held    bool
	version map[string]string // path -> claude --version
}

// SetClaude activates the Claude Code page. missing = claude was not found at startup (runs are stopped with
// team.Hold until it is installed). ctx lives as long as the app (the installer does not stop with the HTTP request).
func (s *Server) SetClaude(ctx context.Context, home string, missing bool) {
	s.claude = &claudeSetup{home: home, ctx: ctx, install: claudecli.NewInstaller(), find: claudecli.Find,
		held: missing, version: map[string]string{}}
}

// refind searches for claude again; if it exists now, the runner receives it and runs start.
func (s *Server) refindClaude() string {
	c := s.claude
	path := c.find(c.home)
	if path == "" {
		return ""
	}
	if s.runs.Claude() != path {
		s.runs.SetClaude(path)
		log.Printf("claude: %s", path)
	}
	c.mu.Lock()
	release := c.held
	c.held = false
	c.mu.Unlock()
	if release {
		s.team.Hold(false)
	}
	return path
}

type claudeStatus struct {
	Found          bool                   `json:"found"`
	Path           string                 `json:"path,omitempty"`
	Version        string                 `json:"version,omitempty"`
	LoggedIn       bool                   `json:"loggedIn"`
	Email          string                 `json:"email,omitempty"`
	InPath         bool                   `json:"inPath"`
	Dir            string                 `json:"dir"` // the folder that must be in PATH
	OS             string                 `json:"os"`
	InstallCommand []string               `json:"installCommand"`
	Install        claudecli.InstallState `json:"install"`
}

func (s *Server) claudeState(ctx context.Context) claudeStatus {
	c := s.claude
	st := claudeStatus{OS: runtime.GOOS, InstallCommand: claudecli.InstallCommand(), Install: c.install.State(),
		Dir: claudecli.LocalBin(c.home)}
	path := s.runs.Claude()
	if path == "" && !st.Install.Running {
		path = s.refindClaude()
	}
	if path == "" {
		return st
	}
	st.Found, st.Path, st.Dir = true, path, filepath.Dir(path)
	c.mu.Lock()
	v, ok := c.version[path]
	c.mu.Unlock()
	if !ok {
		if v, _ = claudecli.Version(ctx, path); v != "" {
			c.mu.Lock()
			c.version[path] = v
			c.mu.Unlock()
		}
	}
	st.Version = v
	actx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if a, err := s.runs.AuthStatus(actx); err == nil {
		st.LoggedIn, st.Email = a.LoggedIn, a.Email
	}
	st.InPath = claudecli.InPath(ctx, c.home, st.Dir)
	return st
}

func (s *Server) claudeAvailable(w http.ResponseWriter) bool {
	if s.claude == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Claude Code setup is not available"})
		return false
	}
	return true
}

func (s *Server) getClaude(w http.ResponseWriter, r *http.Request) {
	if !s.claudeAvailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.claudeState(r.Context()))
}

// installClaude runs the official installer (only on a click in the UI); at the end it searches for claude again.
func (s *Server) installClaude(w http.ResponseWriter, r *http.Request) {
	if !s.claudeAvailable(w) {
		return
	}
	err := s.claude.install.Start(s.claude.ctx, func(err error) {
		if path := s.refindClaude(); path == "" && err == nil {
			log.Printf("claude installer finished, but claude was not found")
		}
	})
	if errors.Is(err, claudecli.ErrRunning) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, s.claudeState(r.Context()))
}

func (s *Server) checkClaude(w http.ResponseWriter, r *http.Request) {
	if !s.claudeAvailable(w) {
		return
	}
	s.claude.mu.Lock()
	s.claude.version = map[string]string{} // the version may differ after an install from the terminal
	s.claude.mu.Unlock()
	s.refindClaude()
	writeJSON(w, http.StatusOK, s.claudeState(r.Context()))
}

// claudePath puts claude's folder in the user's PATH (so that it also works in the terminal).
func (s *Server) claudePath(w http.ResponseWriter, r *http.Request) {
	if !s.claudeAvailable(w) {
		return
	}
	dir := claudecli.LocalBin(s.claude.home)
	if p := s.runs.Claude(); p != "" {
		dir = filepath.Dir(p)
	}
	msg, err := claudecli.AddToPath(r.Context(), s.claude.home, dir)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st := s.claudeState(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"message": msg, "status": st})
}

// loginClaude opens a terminal with `claude auth login` (the login needs the browser and a terminal).
func (s *Server) loginClaude(w http.ResponseWriter, r *http.Request) {
	if !s.claudeAvailable(w) {
		return
	}
	path := s.runs.Claude()
	if path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Install Claude Code first"})
		return
	}
	if err := claudecli.OpenLogin(path); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
