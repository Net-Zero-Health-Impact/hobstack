package web

import (
	"net/http"

	"hobstack/internal/appprefs"
)

// FloatingButton: what main tells the web layer about the floating button on the desktop (macOS).
// Unset or not Supported = the UI does not show the switch.
type FloatingButton struct {
	Supported bool
	Apply     func(on bool) // shows / hides the button at once
}

// SetFloating enables the "Floating button on the desktop" switch and PUT /api/app/floating.
func (s *Server) SetFloating(f FloatingButton) { s.floating = &f }

// floatingState: the floating button fields of GET /api/app.
func (s *Server) floatingState() (on, supported bool) {
	return appprefs.Load(s.app.root).FloatingOn(), s.floating != nil && s.floating.Supported
}

func (s *Server) setFloating(w http.ResponseWriter, r *http.Request) {
	if s.app == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "not available"})
		return
	}
	var in struct {
		On bool `json:"on"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if s.floating == nil || !s.floating.Supported {
		writeErr(w, http.StatusConflict, "floating button is not available")
		return
	}
	if err := appprefs.Update(s.app.root, func(p *appprefs.Prefs) { p.Floating = &in.On }); err != nil {
		fail(w, err)
		return
	}
	if s.floating.Apply != nil {
		s.floating.Apply(in.On)
	}
	writeJSON(w, http.StatusOK, s.appState())
}
