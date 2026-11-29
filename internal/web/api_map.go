package web

import (
	"errors"
	"net/http"

	"hobstack/internal/cartograph"
	"hobstack/internal/store"
)

// mapFolder: a folder the diagram nodes can point to (the project's, then the linked projects').
type mapFolder struct {
	ID        int64  `json:"id"`
	ProjectID int64  `json:"projectId"`
	Project   string `json:"project"`
	Name      string `json:"name"`
	Path      string `json:"-"`
}

// mapFolders: the project's folders first, then those of the linked projects
func (s *Server) mapFolders(p store.Project) []mapFolder {
	var out []mapFolder
	for _, proj := range append([]store.Project{p}, s.linkedFolders(p.ID)...) {
		for _, f := range proj.Folders {
			out = append(out, mapFolder{ID: f.ID, ProjectID: proj.ID, Project: proj.Name, Name: f.Name, Path: f.Path})
		}
	}
	return out
}

func (s *Server) getMap(w http.ResponseWriter, r *http.Request) {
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
	diagrams, err := s.st.ListDiagrams(id)
	if err != nil {
		fail(w, err)
		return
	}
	pm, err := s.st.GetProjectMap(id)
	if err != nil {
		fail(w, err)
		return
	}
	stale, err := s.st.DiagramStaleness(id)
	if err != nil {
		fail(w, err)
		return
	}
	var status cartograph.Status
	if s.maps != nil {
		status = s.maps.Status(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"diagrams": diagrams, "map": pm, "stale": stale, "status": status,
		"folders": s.mapFolders(p), "available": s.maps != nil})
}

func (s *Server) startMap(w http.ResponseWriter, r *http.Request) {
	if s.maps == nil {
		writeErr(w, http.StatusNotImplemented, "the project map is not available")
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct{ Mode, Key, Ask, Error, Model string }
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	p, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	if in.Mode == cartograph.ModeOne || in.Mode == cartograph.ModeFix {
		diagrams, err := s.st.ListDiagrams(id)
		if err != nil {
			fail(w, err)
			return
		}
		found := false
		for _, d := range diagrams {
			found = found || d.Key == in.Key
		}
		if !found {
			writeErr(w, http.StatusBadRequest, "there is no diagram with this key")
			return
		}
	}
	env, err := s.projectEnv(id)
	if err != nil {
		fail(w, err)
		return
	}
	linked, err := s.st.LinkedProjects(id)
	if err != nil {
		fail(w, err)
		return
	}
	rows, err := s.st.LinkTraffic(id)
	if err != nil {
		fail(w, err)
		return
	}
	traffic := make([]cartograph.Traffic, 0, len(rows))
	for _, t := range rows {
		traffic = append(traffic, cartograph.Traffic{From: t.FromName, To: t.ToName, Questions: t.Questions, Work: t.Work, Recent: t.Recent})
	}
	var folders []cartograph.FolderRef
	for _, f := range s.mapFolders(p) {
		folders = append(folders, cartograph.FolderRef{ID: f.ID, ProjectID: f.ProjectID, Project: f.Project, Name: f.Name, Path: f.Path})
	}
	st, err := s.maps.Start(cartograph.Input{ProjectID: id, Name: p.Name, Goal: p.Goal, Mode: in.Mode, Key: in.Key,
		Ask: in.Ask, ParseError: in.Error, Model: in.Model, Folders: folders, Linked: linked, Traffic: traffic, Env: env})
	switch {
	case errors.Is(err, cartograph.ErrBusy):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusAccepted, st)
	}
}

func (s *Server) stopMap(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if s.maps != nil {
		_ = s.maps.Stop(id) // an already finished run is not an error
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteDiagram(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.st.DeleteDiagram(id, r.PathValue("key")); err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(id, "map", nil)
	w.WriteHeader(http.StatusNoContent)
}
