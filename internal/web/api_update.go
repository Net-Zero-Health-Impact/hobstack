package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"hobstack/internal/appprefs"
	"hobstack/internal/selfupdate"
)

// SetUpdater enables the update button; ctx lives as long as the app (the update does not stop with the HTTP request).
// autoOK: this binary can update itself automatically (a release version, not a local build).
func (s *Server) SetUpdater(u *selfupdate.Updater, ctx context.Context, autoOK bool) {
	s.updater = u
	s.updaterCtx = ctx
	s.autoUpdateOK = autoOK
}

// updateView is GET /api/update: the updater's state plus the preferences from app.json (Settings > Updates).
type updateView struct {
	selfupdate.Status
	AutoUpdate    bool              `json:"autoUpdate"`    // install new versions by themselves when no agent works
	AutoSupported bool              `json:"autoSupported"` // false on local builds
	Skipped       string            `json:"skipped"`       // "Skip this version"
	AutoUpdated   *appprefs.Updated `json:"autoUpdated,omitempty"`
}

func (s *Server) updateState() updateView {
	v := updateView{Status: s.updater.Status(), AutoSupported: s.autoUpdateOK}
	if root := s.prefsRoot(); root != "" {
		p := appprefs.Load(root)
		v.AutoUpdate, v.Skipped, v.AutoUpdated = p.AutoUpdateOn(), p.SkipVersion, p.AutoUpdated
	}
	return v
}

// prefsRoot: the folder with app.json ("" when Settings > App is not enabled, e.g. in tests)
func (s *Server) prefsRoot() string {
	if s.app == nil {
		return ""
	}
	return s.app.root
}

func (s *Server) getUpdate(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updates are not available"})
		return
	}
	writeJSON(w, http.StatusOK, s.updateState())
}

// setAutoUpdate: PUT /api/update/auto {on}
func (s *Server) setAutoUpdate(w http.ResponseWriter, r *http.Request) {
	root := s.prefsRoot()
	if s.updater == nil || root == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updates are not available"})
		return
	}
	var in struct {
		On bool `json:"on"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if in.On && !s.autoUpdateOK {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a local build does not update itself automatically"})
		return
	}
	if err := appprefs.Update(root, func(p *appprefs.Prefs) { p.AutoUpdate = &in.On }); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.updateState())
}

// skipUpdate: PUT /api/update/skip {version}; "" = skip nothing
func (s *Server) skipUpdate(w http.ResponseWriter, r *http.Request) {
	root := s.prefsRoot()
	if s.updater == nil || root == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updates are not available"})
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	v := strings.TrimPrefix(strings.TrimSpace(in.Version), "v")
	if len(v) > 40 {
		fail(w, badRequest("version is too long"))
		return
	}
	if err := appprefs.Update(root, func(p *appprefs.Prefs) { p.SkipVersion = v }); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.updateState())
}

// checkUpdate does a git fetch now (it can take a few seconds) and returns the new state.
func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updates are not available"})
		return
	}
	s.updater.Check(r.Context()) // the error stays in Status.CheckError
	writeJSON(w, http.StatusOK, s.updateState())
}

func (s *Server) startUpdate(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "updates are not available"})
		return
	}
	if err := s.updater.Start(s.updaterCtx); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, selfupdate.ErrBusy) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, s.updateState())
}

func (s *Server) cancelUpdate(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil || !s.updater.Cancel() {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "the update is not waiting for agents"})
		return
	}
	writeJSON(w, http.StatusOK, s.updateState())
}
