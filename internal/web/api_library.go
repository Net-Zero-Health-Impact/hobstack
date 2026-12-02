package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// SetLibrary enables the /api/library routes (without it they answer 503).
func (s *Server) SetLibrary(l *library.Lib) { s.lib = l }

// itemView: the item plus the current (newest) version and in how many projects it is installed.
// Secrets appear only as names (in item.Secrets); the values never leave the server.
type itemView struct {
	store.LibraryItem
	Version  *store.LibraryVersion `json:"version"` // null while it has no published version
	Installs int                   `json:"installs"`
	// Source: where it was installed from (Add skill), null for the other items
	Source          *store.LibrarySource `json:"source"`
	UpdateAvailable bool                 `json:"updateAvailable"` // the source has a new reference (latest != ref)
	// DefaultSecretsSet: the names of the global keys that have a value (the values never leave)
	DefaultSecretsSet []string `json:"defaultSecretsSet"`
	OffIn             int      `json:"offIn"` // in how many projects it is off (rows with enabled = 0)
	// OAuth: the sign-in state, only for remote MCP servers (the tokens never leave the server)
	OAuth *oauthView `json:"oauth,omitempty"`
}

type installedIn struct {
	ProjectID int64  `json:"projectId"`
	Project   string `json:"project"`
	Version   string `json:"version"`
	Enabled   bool   `json:"enabled"`
}

type libraryDetail struct {
	itemView
	Versions    []store.LibraryVersion `json:"versions"`
	RecentUses  []store.LibraryUse     `json:"recentUses"`
	Files       []library.FileInfo     `json:"files"`
	FilesFrom   string                 `json:"filesFrom"` // "proposal" | "version" | "" (has no files)
	InstalledIn []installedIn          `json:"installedIn"`
}

// libraryOK answers 503 if Library is not wired (old tests, builds without it).
func (s *Server) libraryOK(w http.ResponseWriter) bool {
	if s.lib == nil {
		writeErr(w, http.StatusServiceUnavailable, "the library is not available")
		return false
	}
	return true
}

func (s *Server) itemViewOf(it store.LibraryItem, installs int) (itemView, error) {
	vs, err := s.st.ListLibraryVersions(it.ID)
	if err != nil {
		return itemView{}, err
	}
	v := itemView{LibraryItem: it, Installs: installs, DefaultSecretsSet: []string{}}
	global, err := s.st.DefaultSecrets(it.ID)
	if err != nil {
		return itemView{}, err
	}
	for _, n := range it.Secrets { // in declared order
		if global[n] != "" {
			v.DefaultSecretsSet = append(v.DefaultSecretsSet, n)
		}
	}
	if v.OffIn, err = s.st.DefaultOffCount(it.ID); err != nil {
		return itemView{}, err
	}
	if len(vs) > 0 {
		v.Version = &vs[0]
	}
	if v.OAuth, err = s.oauthViewOf(it); err != nil {
		return itemView{}, err
	}
	src, err := s.st.GetLibrarySource(it.ID)
	if err == nil {
		v.Source, v.UpdateAvailable = &src, updateAvailable(src)
	} else if !errors.Is(err, store.ErrNotFound) {
		return itemView{}, err
	}
	return v, nil
}

func (s *Server) listLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != store.KindTool && kind != store.KindSkill && kind != store.KindMCP {
		fail(w, badRequest("kind: tool, skill or mcp"))
		return
	}
	items, err := s.st.ListLibraryItems(kind)
	if err != nil {
		fail(w, err)
		return
	}
	counts, err := s.st.InstallCounts()
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]itemView, 0, len(items))
	for _, it := range items {
		v, err := s.itemViewOf(it, counts[it.ID])
		if err != nil {
			fail(w, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// filesDir picks where the files are read from: ?version=1.0 asks for that version; otherwise the proposal (if it exists),
// otherwise the newest version. "" = has no files.
func (s *Server) filesDir(it store.LibraryItem, version string) (dir, from string, err error) {
	vs, err := s.st.ListLibraryVersions(it.ID)
	if err != nil {
		return "", "", err
	}
	if version != "" {
		for _, v := range vs {
			if v.Version == version {
				return v.Dir, "version", nil
			}
		}
		return "", "", store.ErrNotFound
	}
	if p := s.lib.ProposalDir(it.ID); dirExists(p) {
		return p, "proposal", nil
	}
	if len(vs) > 0 {
		return vs[0].Dir, "version", nil
	}
	return "", "", nil
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func (s *Server) getLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	installs, err := s.st.ListItemInstalls(id)
	if err != nil {
		fail(w, err)
		return
	}
	view, err := s.itemViewOf(it, len(installs))
	if err != nil {
		fail(w, err)
		return
	}
	versions, err := s.st.ListLibraryVersions(id)
	if err != nil {
		fail(w, err)
		return
	}
	uses, err := s.st.RecentLibraryUses(id, 10)
	if err != nil {
		fail(w, err)
		return
	}
	d := libraryDetail{itemView: view, Versions: versions, RecentUses: uses, Files: []library.FileInfo{}, InstalledIn: []installedIn{}}
	dir, from, err := s.filesDir(it, "")
	if err != nil {
		fail(w, err)
		return
	}
	if dir != "" {
		d.Files, d.FilesFrom = library.ListFiles(dir), from
	}
	names := map[int64]string{}
	for _, v := range versions {
		names[v.ID] = v.Version
	}
	for _, in := range installs {
		name := ""
		if p, err := s.st.GetProject(in.ProjectID); err == nil {
			name = p.Name
		}
		d.InstalledIn = append(d.InstalledIn, installedIn{ProjectID: in.ProjectID, Project: name, Version: names[in.VersionID], Enabled: in.Enabled})
	}
	writeJSON(w, http.StatusOK, d)
}

// libraryFile serves a file of the item as plain text. Never as HTML: the content is written by agents.
func (s *Server) libraryFile(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	dir, _, err := s.filesDir(it, r.URL.Query().Get("version"))
	if err != nil {
		fail(w, err)
		return
	}
	if dir == "" {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	data, err := library.ReadFileIn(dir, r.PathValue("path"))
	switch {
	case errors.Is(err, library.ErrBadPath):
		writeErr(w, http.StatusBadRequest, "bad file path")
		return
	case errors.Is(err, library.ErrTooBig):
		writeErr(w, http.StatusRequestEntityTooLarge, "file is bigger than 512 KB")
		return
	case err != nil:
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	w.Write(data)
}

// decodeOptional: optional JSON body (a POST without a body is valid).
func decodeOptional(r *http.Request, v any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return badRequest("invalid body")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return badRequest("invalid JSON")
	}
	return nil
}

func idValue(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, badRequest("invalid id")
	}
	return id, nil
}

// libraryErr: errors the user can fix (probe failed, nothing to publish) are 422.
func libraryErr(w http.ResponseWriter, err error) {
	if errors.Is(err, library.ErrStatus) {
		writeErr(w, http.StatusConflict, "the item changed state; reload and try again")
		return
	}
	var ue library.UserError
	if errors.As(err, &ue) {
		writeErr(w, http.StatusUnprocessableEntity, ue.Msg)
		return
	}
	fail(w, err)
}

func (s *Server) announceLibrary(it store.LibraryItem) {
	if it.SourceProjectID != 0 {
		s.hub.Publish(it.SourceProjectID, "library", it)
	}
}

func (s *Server) publishLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Note     string `json:"note"`
		SkipTest bool   `json:"skipTest"` // "Publish without test": the local MCP server is no longer started
	}
	if err := decodeOptional(r, &in); err != nil {
		fail(w, err)
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if err := maxLen("note", in.Note, 300); err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	if it.Status != store.ItemProposed && it.Status != store.ItemPublished {
		writeErr(w, http.StatusConflict, "only a proposal or a published item can be published")
		return
	}
	// no locks held here: Publish can take a while (the probe of a local MCP server)
	publish := s.lib.Publish
	if in.SkipTest {
		publish = s.lib.PublishSkipTest
	}
	v, err := publish(id, in.Note)
	if err != nil {
		libraryErr(w, err)
		return
	}
	if cur, err := s.st.GetLibraryItem(id); err == nil {
		s.announceLibrary(cur)
	}
	writeJSON(w, http.StatusOK, v)
}

// declineLibraryItem: the proposal does not enter Library. With {"keep": true} (default, when the proposal has a source project)
// it stays installed in the source project ("Keep in <project>"): a snapshot of the files is taken as a version,
// which the project keeps using, and the item stays hidden from Library (declined).
// {"keep": false} rejects it entirely and deletes the proposal's files.
func (s *Server) declineLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Keep     *bool `json:"keep"`
		SkipTest bool  `json:"skipTest"`
	}
	if err := decodeOptional(r, &in); err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	if it.Status != store.ItemProposed {
		writeErr(w, http.StatusConflict, "only a proposal can be declined")
		return
	}
	keep := it.SourceProjectID != 0
	if in.Keep != nil {
		keep = *in.Keep && it.SourceProjectID != 0
	}
	if keep {
		// snapshot + install in the source + declined, in a single step under lock (never published)
		if _, err := s.lib.KeepInSource(id, "Kept in the project", in.SkipTest); err != nil {
			libraryErr(w, err)
			return
		}
	} else {
		// the files and the state, under the item's lock
		if err := s.lib.Decline(id); err != nil {
			libraryErr(w, err)
			return
		}
	}
	it.Status = store.ItemDeclined
	s.announceLibrary(it)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) unpublishLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return
	}
	if it.Status != store.ItemPublished {
		writeErr(w, http.StatusConflict, "only a published item can be unpublished")
		return
	}
	if err := s.st.SetLibraryStatus(id, store.ItemUnpublished); err != nil {
		fail(w, err)
		return
	}
	it.Status = store.ItemUnpublished
	s.announceLibrary(it)
	w.WriteHeader(http.StatusNoContent)
}

// libraryCreate: an item made by the user from text. Skill: content = SKILL.md. Tool: content = the file
// from entry. MCP: url (remote) or command + args (local), optional files in files.
type libraryCreate struct {
	Kind        string             `json:"kind"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Needs       []string           `json:"needs"`
	Secrets     []string           `json:"secrets"`
	Entry       string             `json:"entry"`
	Content     string             `json:"content"`
	Command     string             `json:"command"`
	Args        []string           `json:"args"`
	URL         string             `json:"url"`
	Files       []library.TextFile `json:"files"`
}

// maxCreateBody: the maximum JSON body at POST /api/library (a 10 MB skill with escapes).
const maxCreateBody = 16 << 20

// createLibraryItem makes the item, publishes it as 1.0 and returns itemView (201). It is not installed anywhere
// (it has no source project): the user installs it on each project.
func (s *Server) createLibraryItem(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	var in libraryCreate
	// up to 10 MB of files for a skill (library.Limits), plus quotes and JSON escapes: the body limit is
	// larger; the per-type limits are checked by WriteStaged
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxCreateBody+1))
	if err != nil {
		fail(w, badRequest("invalid body"))
		return
	}
	if int64(len(raw)) > maxCreateBody {
		writeErr(w, http.StatusRequestEntityTooLarge, "The files are too big (max 10 MB for a skill).")
		return
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		fail(w, badRequest("invalid JSON"))
		return
	}
	files := append([]library.TextFile(nil), in.Files...)
	switch in.Kind {
	case store.KindSkill:
		if strings.TrimSpace(in.Content) == "" {
			fail(w, badRequest("content: the text of SKILL.md"))
			return
		}
		files = append(files, library.TextFile{Path: "SKILL.md", Content: in.Content})
	case store.KindTool:
		if strings.TrimSpace(in.Content) == "" {
			fail(w, badRequest("content: the code of the entry file"))
			return
		}
		files = append(files, library.TextFile{Path: strings.TrimSpace(in.Entry), Content: in.Content})
	}
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Path
	}
	v, err := library.ValidateInput(mcp.LibraryInput{Kind: in.Kind, Name: in.Name, Description: in.Description, Entry: in.Entry,
		Command: in.Command, URL: in.URL, Files: names, Args: in.Args, Needs: in.Needs, Secrets: in.Secrets}, true)
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	conflict := func() { writeErr(w, http.StatusConflict, s.lib.NameTakenMsg(v.Kind, v.Name)) }
	if _, err := s.st.FindLibraryItem(v.Kind, v.Name); err == nil {
		conflict()
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	}
	// the files are written in a working folder, through the helpers in library (paths from the input do not reach disk directly)
	var staging string
	if len(files) > 0 {
		var ue library.UserError
		if staging, _, _, err = s.lib.WriteStaged(v.Kind, files); errors.As(err, &ue) {
			fail(w, badRequest(ue.Msg))
			return
		} else if err != nil {
			fail(w, err)
			return
		}
	} else if staging, err = s.lib.NewStaging(); err != nil {
		fail(w, err)
		return
	}
	defer os.RemoveAll(staging) // after AdoptStaged it no longer exists

	it := store.LibraryItem{Kind: v.Kind, Name: v.Name, Description: v.Description, MadeBy: "You",
		Needs: v.Needs, Secrets: v.Secrets, Entry: v.Entry, Command: v.Command, Args: v.Args, URL: v.URL,
		// hidden (declined) while it is being prepared; Publish makes it published or it is deleted if it fails
		Status: store.ItemDeclined}
	if v.Kind == store.KindMCP {
		it.Transport = "local"
		if v.URL != "" {
			it.Transport = "remote"
		}
	}
	if err := s.st.AddLibraryItem(&it); errors.Is(err, store.ErrConflict) {
		conflict()
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.lib.AdoptStaged(staging, it.ID); err != nil {
		_ = s.st.DeleteLibraryItem(it.ID)
		fail(w, err)
		return
	}
	// the user-made item is not tested: the command is theirs
	if _, err := s.lib.PublishSkipTest(it.ID, ""); err != nil {
		_ = s.st.DeleteLibraryItem(it.ID)
		s.lib.DiscardProposal(it.ID)
		libraryErr(w, err)
		return
	}
	s.markOAuth(&it) // a remote server that asks for a sign-in becomes "oauth"
	cur, err := s.st.GetLibraryItem(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	view, err := s.itemViewOf(cur, 0)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

type secretView struct {
	Name   string `json:"name"`
	Set    bool   `json:"set"`    // the project has its own value
	Global bool   `json:"global"` // no value in the project, but with a global key (Library > item)
}

type projectLibraryView struct {
	Item      itemView `json:"item"`
	Installed bool     `json:"installed"`
	Enabled   bool     `json:"enabled"`
	Version   string   `json:"version"` // the version pinned in the project ("" if not installed)
	// FromDefault: the item comes from "Default for all projects" (no row of its own, always on the latest version)
	FromDefault bool         `json:"fromDefault"`
	Update      bool         `json:"updateAvailable"`
	Secrets     []secretView `json:"secrets"`
	// AlwaysLoad: the skill is loaded on every run in the project; AlwaysOwn: it is the project's choice (not the global flag)
	AlwaysLoad bool `json:"alwaysLoad"`
	AlwaysOwn  bool `json:"alwaysOwn"`
	// OAuth: this project's sign-in state, only for remote MCP servers (the tokens never leave the server)
	OAuth *projectOAuthView `json:"oauth,omitempty"`
}

func (s *Server) secretViews(projectID int64, it store.LibraryItem) ([]secretView, error) {
	have, err := s.st.Secrets(projectID, it.ID)
	if err != nil {
		return nil, err
	}
	global, err := s.st.DefaultSecrets(it.ID)
	if err != nil {
		return nil, err
	}
	out := make([]secretView, 0, len(it.Secrets))
	for _, n := range it.Secrets {
		out = append(out, secretView{Name: n, Set: have[n] != "", Global: have[n] == "" && global[n] != ""})
	}
	return out, nil
}

// listProjectLibrary: what the project can install (the published items) and what it already has installed
// (including withdrawn items or those kept from proposals).
func (s *Server) listProjectLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(pid); err != nil {
		fail(w, err)
		return
	}
	installs, err := s.st.EffectiveInstalls(pid) // and the default items
	if err != nil {
		fail(w, err)
		return
	}
	byItem := map[int64]store.LibraryInstall{}
	for _, in := range installs {
		byItem[in.ItemID] = in
	}
	items, err := s.st.ListLibraryItems("")
	if err != nil {
		fail(w, err)
		return
	}
	counts, err := s.st.InstallCounts()
	if err != nil {
		fail(w, err)
		return
	}
	var list []store.LibraryItem
	seen := map[int64]bool{}
	for _, it := range items {
		seen[it.ID] = true
		if _, has := byItem[it.ID]; has || it.Status == store.ItemPublished {
			list = append(list, it)
		}
	}
	for _, in := range installs { // installed but hidden from the list (declined)
		if seen[in.ItemID] {
			continue
		}
		if it, err := s.st.GetLibraryItem(in.ItemID); err == nil {
			list = append(list, it)
		}
	}
	overrides, err := s.st.AlwaysLoadOverrides(pid)
	if err != nil {
		fail(w, err)
		return
	}
	out := []projectLibraryView{}
	for _, it := range list {
		view, err := s.itemViewOf(it, counts[it.ID])
		if err != nil {
			fail(w, err)
			return
		}
		secrets, err := s.secretViews(pid, it)
		if err != nil {
			fail(w, err)
			return
		}
		pv := projectLibraryView{Item: view, Secrets: secrets, AlwaysLoad: store.AlwaysLoadIn(it, overrides)}
		_, pv.AlwaysOwn = overrides[it.ID]
		if pv.OAuth, err = s.projectOAuthOf(pid, it); err != nil {
			fail(w, err)
			return
		}
		if in, has := byItem[it.ID]; has {
			// a stopped row (enabled = 0) shows unchecked: it is a stop, and it must stay one (default put back)
			pv.Installed, pv.Enabled, pv.FromDefault = in.Enabled, in.Enabled, in.FromDefault
			vs, err := s.st.ListLibraryVersions(it.ID)
			if err != nil {
				fail(w, err)
				return
			}
			for _, v := range vs {
				if v.ID == in.VersionID {
					pv.Version = v.Version
				}
			}
			// no "Update" on a stopped row: the button would restart it
			pv.Update = pv.Installed && len(vs) > 0 && vs[0].ID != in.VersionID && !in.FromDefault
		}
		out = append(out, pv)
	}
	writeJSON(w, http.StatusOK, out)
}

// projectSkills: the skills turned on in the project, for the "/" list in chat. They come from the same Build as the runs,
// so the list shows exactly what the agent can load.
func (s *Server) projectSkills(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(pid); err != nil {
		fail(w, err)
		return
	}
	b, err := s.lib.Build(pid)
	if err != nil {
		fail(w, err)
		return
	}
	out := b.Skills
	if out == nil {
		out = []library.SkillInfo{}
	}
	writeJSON(w, http.StatusOK, out)
}

const maxSecretLen = 8192

// checkSecretValues: every name (from values and from clear) is a declared secret of the item, the values have
// at most maxSecretLen and no NUL. Shared by PUT /api/projects/{id}/library/{item} and install-mcp.
func checkSecretValues(declared []string, secrets map[string]string, clear []string) error {
	check := func(name string) error {
		if !library.ValidSecretName(name) || !slices.Contains(declared, name) {
			return badRequest("secret " + name + " is not one of this item's secrets")
		}
		return nil
	}
	for name, val := range secrets {
		if err := check(name); err != nil {
			return err
		}
		if len(val) > maxSecretLen || strings.ContainsRune(val, 0) {
			return badRequest("secret " + name + ": too long or has a NUL character")
		}
	}
	for _, name := range clear {
		if err := check(name); err != nil {
			return err
		}
	}
	return nil
}

// installInProject installs and activates the version in the project and saves the secrets (empty values keep
// the existing secret), in a single transaction. The secrets are checked beforehand with checkSecretValues.
func (s *Server) installInProject(pid, itemID, versionID int64, secrets map[string]string) error {
	return installWithSecrets(s.st, pid, itemID, versionID, secrets)
}

// putProjectLibrary installs / removes an item from the project and saves its secrets.
//
//	{"installed": true|false, "secrets": {"NAME": "value"}, "clear": ["NAME"], "upgrade": true}
//
// "upgrade" moves the pin to the newest version (the secrets stay).
//
// "installed" missing = does not change the installation (only the secrets). An empty value in "secrets" keeps the
// existing secret (a form left empty deletes nothing); it is deleted only with "clear". Installing pins the
// current version; an already installed item keeps its version (it is only reactivated). The secrets stay saved
// when the item is removed (we have no way to delete them separately, and reinstalling finds them).
func (s *Server) putProjectLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	pid, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	itemID, err := idValue(r.PathValue("item"))
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Installed *bool             `json:"installed"`
		Secrets   map[string]string `json:"secrets"`
		Clear     []string          `json:"clear"`
		Upgrade   bool              `json:"upgrade"` // moves the pin to the newest version (the secrets stay)
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if _, err := s.st.GetProject(pid); err != nil {
		fail(w, err)
		return
	}
	it, err := s.st.GetLibraryItem(itemID)
	if err != nil {
		fail(w, err)
		return
	}
	if err := checkSecretValues(it.Secrets, in.Secrets, in.Clear); err != nil {
		fail(w, err)
		return
	}
	def, err := s.st.IsActiveDefault(itemID)
	if err != nil {
		fail(w, err)
		return
	}
	if def && (in.Installed == nil || !*in.Installed) {
		// default: only the project's keys (without turning it on) or turning it off in the project
		if s.putDefaultInProject(w, pid, it, in.Installed != nil, in.Secrets, in.Clear) {
			s.hub.Publish(pid, "project", map[string]int64{"id": pid})
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	installs, err := s.st.EffectiveInstalls(pid)
	if err != nil {
		fail(w, err)
		return
	}
	var cur *store.LibraryInstall
	for i := range installs {
		if installs[i].ItemID == itemID {
			cur = &installs[i]
		}
	}
	wantInstalled := cur != nil
	if in.Installed != nil {
		wantInstalled = *in.Installed
	}
	if len(in.Secrets) > 0 || len(in.Clear) > 0 {
		if !wantInstalled {
			fail(w, badRequest("install the item before setting its secrets"))
			return
		}
	}
	switch {
	case wantInstalled:
		// only published items are installed; "Keep in <project>" stays only in the source project
		allowed := it.Status == store.ItemPublished || (it.Status == store.ItemDeclined && it.SourceProjectID == pid) || cur != nil
		if !allowed {
			writeErr(w, http.StatusConflict, "only published items can be installed")
			return
		}
		versionID := int64(0)
		if cur != nil && !in.Upgrade {
			versionID = cur.VersionID
		} else {
			vs, err := s.st.ListLibraryVersions(itemID)
			if err != nil {
				fail(w, err)
				return
			}
			if len(vs) == 0 {
				writeErr(w, http.StatusConflict, "this item has no published version")
				return
			}
			versionID = vs[0].ID
		}
		// the install and the new secrets in one transaction (empty values keep the existing secret)
		if err := s.installInProject(pid, itemID, versionID, in.Secrets); err != nil {
			fail(w, err)
			return
		}
		if cur == nil || !cur.Enabled {
			s.skillInstalled(pid, it)
		}
	case cur != nil && cur.Enabled: // a row that is already off stays (it is the stop of a default, maybe put back)
		if err := s.st.Uninstall(pid, itemID); err != nil && !errors.Is(err, store.ErrNotFound) {
			fail(w, err)
			return
		}
	}
	for _, name := range in.Clear {
		if err := s.st.SetSecret(pid, itemID, name, ""); err != nil {
			fail(w, err)
			return
		}
	}
	s.hub.Publish(pid, "project", map[string]int64{"id": pid})
	w.WriteHeader(http.StatusNoContent)
}

// putDefaultInProject: a default item in the project, without turning it on. Saves the project's keys (empty values
// stay, "clear" deletes) and, with turnOff, turns it off (row with enabled = 0). false = the error is already written.
func (s *Server) putDefaultInProject(w http.ResponseWriter, pid int64, it store.LibraryItem, turnOff bool, secrets map[string]string, clear []string) bool {
	for name, val := range secrets {
		if val == "" {
			continue
		}
		if err := s.st.SetSecret(pid, it.ID, name, val); err != nil {
			fail(w, err)
			return false
		}
	}
	for _, name := range clear {
		if err := s.st.SetSecret(pid, it.ID, name, ""); err != nil {
			fail(w, err)
			return false
		}
	}
	if !turnOff {
		return true
	}
	vs, err := s.st.ListLibraryVersions(it.ID)
	if err != nil {
		fail(w, err)
		return false
	}
	if len(vs) == 0 { // a default without versions does not reach projects, so there is nothing to turn off
		return true
	}
	if err := s.st.DisableInstall(pid, it.ID, vs[0].ID); err != nil {
		fail(w, err)
		return false
	}
	return true
}
