package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/mcpregistry"
	"hobstack/internal/store"
)

// mcpProbeTimeout: how long we wait at Install for a local MCP server (an `npx` / `uvx` may download the package).
var mcpProbeTimeout = 30 * time.Second

const registryDownMsg = "The MCP registry is slow or not reachable right now. Try again in a minute."

const catalogReadMsg = "The local MCP catalog cannot be read right now. Try again in a minute."

// mcpIndex: which MCP servers Library already has (for "In library" in the results).
type mcpIndex struct {
	names, commands, urls map[string]bool
}

// commandKey: the command + the arguments, separated by a character that does not appear in arguments.
func commandKey(command string, args []string) string {
	return strings.Join(append([]string{strings.TrimSpace(command)}, args...), "\x00")
}

// mcpLibraryIndex reads the mcp items in any state: those declined / unpublished also have the name taken
// (Install gives them 409), so they show as "In library", consistent with 409.
func (s *Server) mcpLibraryIndex() (mcpIndex, error) {
	items, err := s.st.ListLibraryItemsAnyStatus(store.KindMCP)
	if err != nil {
		return mcpIndex{}, err
	}
	ix := mcpIndex{names: map[string]bool{}, commands: map[string]bool{}, urls: map[string]bool{}}
	for _, it := range items {
		ix.names[it.Name] = true
		if it.URL != "" {
			ix.urls[it.URL] = true
		}
		if it.Command != "" {
			ix.commands[commandKey(it.Command, it.Args)] = true
		}
	}
	return ix, nil
}

// has: the same name, or the same command+arguments, or the same URL.
func (ix mcpIndex) has(name, command string, args []string, url string) bool {
	if ix.names[name] {
		return true
	}
	if url != "" && ix.urls[url] {
		return true
	}
	return command != "" && ix.commands[commandKey(command, args)]
}

type registryView struct {
	mcpregistry.Server
	InLibrary bool `json:"inLibrary"`
}

// catalogStatus: the local catalog's state, nil (null in JSON) when there is no catalog.
func (s *Server) catalogStatus() *mcpregistry.CatalogStatus {
	if s.catalog == nil {
		return nil
	}
	st := s.catalog.Status()
	return &st
}

// searchRegistry: GET /api/library/registry?search=&cursor= — from the local catalog when ready, otherwise a proxy
// to the MCP registry (the browser stays on localhost). The response also has the catalog state.
func (s *Server) searchRegistry(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	q := r.URL.Query()
	var servers []mcpregistry.Server
	var next string
	var err error
	if s.catalog != nil && s.catalog.Ready() {
		servers, next, err = s.catalog.Search(q.Get("search"), q.Get("cursor"))
		if errors.Is(err, mcpregistry.ErrBadCursor) {
			// with the catalog state, so the UI can reload from the first page
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid cursor.", "catalog": s.catalogStatus()})
			return
		}
		if err != nil {
			// the catalog file cannot be read (spec: the only 502 with the catalog ready)
			log.Printf("mcp catalog: search: %v", err)
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": catalogReadMsg, "catalog": s.catalogStatus()})
			return
		}
	} else {
		servers, next, err = s.registry.Search(r.Context(), q.Get("search"), q.Get("cursor"))
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": registryDownMsg, "catalog": s.catalogStatus()})
			return
		}
	}
	ix, err := s.mcpLibraryIndex()
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]registryView, 0, len(servers))
	for _, sv := range servers {
		// the name proposed in Library is the one that would collide with an existing item
		in := ix.has(sv.SuggestedName, sv.Command, sv.Args, sv.URL)
		out = append(out, registryView{Server: sv, InLibrary: in})
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out, "nextCursor": next, "catalog": s.catalogStatus()})
}

// registryStatus: GET /api/library/registry/status — the catalog state (null without a catalog).
func (s *Server) registryStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"catalog": s.catalogStatus()})
}

// syncRegistry: POST /api/library/registry/sync — "Update now". The sync runs in the background on the app's
// context, not the request's (otherwise it would stop when we respond).
func (s *Server) syncRegistry(w http.ResponseWriter, r *http.Request) {
	if s.catalog == nil {
		writeErr(w, http.StatusNotFound, "The MCP catalog is not available.")
		return
	}
	st := s.catalog.Status()
	if st.Syncing {
		writeErr(w, http.StatusConflict, "The catalog is already updating.")
		return
	}
	ctx := s.catalogCtx
	if ctx == nil {
		ctx = context.Background()
	}
	cat := s.catalog
	go func() {
		// ErrSyncRunning (another one started in the meantime) is not a problem; the other errors are saved in the catalog (last_error)
		if err := cat.Sync(ctx); err != nil && !errors.Is(err, mcpregistry.ErrSyncRunning) && ctx.Err() == nil {
			log.Printf("mcp catalog: sync: %v", err)
		}
	}()
	// the goroutine may not have started yet: the response already says it is updating
	st.Syncing = true
	writeJSON(w, http.StatusAccepted, map[string]any{"catalog": st})
}

type localView struct {
	mcpregistry.LocalServer
	InLibrary bool `json:"inLibrary"`
}

// localMCP: GET /api/library/local-mcp — the servers from the user's Claude configs.
// LocalServer has only the environment variable names; the values are not read any further.
func (s *Server) localMCP(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	out := []localView{}
	home, err := s.home()
	if err != nil || home == "" {
		writeJSON(w, http.StatusOK, map[string]any{"servers": out}) // no user folder: nothing to show
		return
	}
	ix, err := s.mcpLibraryIndex()
	if err != nil {
		fail(w, err)
		return
	}
	for _, ls := range mcpregistry.LocalServers(home) {
		in := ix.has(ls.Name, ls.Command, ls.Args, ls.URL) || ix.names[ls.SuggestedName]
		out = append(out, localView{LocalServer: ls, InLibrary: in})
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": out})
}

type mcpInstall struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"` // "local" | "remote"
	Command     string   `json:"command"`
	Args        []string `json:"args"`
	URL         string   `json:"url"`
	Secrets     []string `json:"secrets"`
	SkipTest    bool     `json:"skipTest"`  // "Install without test", after the user's confirmation
	ProjectID   int64    `json:"projectId"` // 0 = only in Library; otherwise installed and enabled in the project
	// SecretValues: the secret values for the project (only with projectId). They go into the probe's environment and are saved
	// as the project's secrets; they never appear in a response.
	SecretValues map[string]string `json:"secretValues"`
	// AgentID / AgentName: a lead's direct install_mcp (installForAgent); the item appears "made by" it.
	// They do not come from the browser. Empty = made by the user ("You").
	AgentID   int64  `json:"-"`
	AgentName string `json:"-"`
	// OAuth: the server is known to need a sign-in (the seeded Atlassian server): marked without the network probe.
	OAuth bool `json:"-"`
}

// hasMarker: the text contains a marker that is not a real value.
func hasMarker(in mcpInstall, marker string) bool {
	return strings.Contains(in.Command, marker) || strings.Contains(in.URL, marker) ||
		slices.ContainsFunc(in.Args, func(a string) bool { return strings.Contains(a, marker) })
}

// installMCP: POST /api/library/install-mcp. Validation -> free name -> probe (local only, without skipTest) ->
// published item made by "You" -> optionally installed in the project. Failed probe = 422 and nothing created.
// The command was confirmed by the user in the UI before the request.
func (s *Server) installMCP(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	var in mcpInstall
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	cur, ferr := s.createMCP(in)
	if ferr != nil {
		ferr.write(w)
		return
	}
	// the item is new: installed at most in the project requested now (without an extra query)
	installs := 0
	if in.ProjectID != 0 {
		installs = 1
	}
	view, err := s.itemViewOf(cur, installs)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// mcpFail: why it could not be installed (the HTTP response, shared by Library and the agents' requests)
type mcpFail struct {
	err        error // ordinary error (fail)
	libErr     error // publish error (libraryErr)
	status     int   // otherwise: code + message
	msg        string
	testFailed bool // the probe did not answer tools/list (422): the UI offers "Install without test"
}

func (f *mcpFail) write(w http.ResponseWriter) {
	switch {
	case f.testFailed:
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": f.msg, "testFailed": true})
	case f.libErr != nil:
		libraryErr(w, f.libErr)
	case f.err != nil:
		fail(w, f.err)
	default:
		writeErr(w, f.status, f.msg)
	}
}

// createMCP: validation -> free name -> probe (local only, without skipTest) -> published item made by "You" (or by
// the lead from install_mcp) -> optionally installed in the project. Failed probe = testFailed and nothing created. The command was confirmed by the user.
func (s *Server) createMCP(in mcpInstall) (store.LibraryItem, *mcpFail) {
	bad := func(msg string) (store.LibraryItem, *mcpFail) {
		return store.LibraryItem{}, &mcpFail{err: badRequest(msg)}
	}
	// a hidden argument from the Claude configs is not the real value: it is never installed
	if hasMarker(in, mcpregistry.Hidden) {
		return bad("this server has a credential in its command, arguments or URL; move it to env in your Claude config, then install")
	}
	// ${DIR} is the folder of an agent proposal's files; a server installed from here has no files
	if hasMarker(in, "${DIR}") {
		return bad("${DIR} only works for items with files; use the full path")
	}
	switch in.Kind {
	case "local":
		if strings.TrimSpace(in.URL) != "" {
			return bad("a local server has a command, not a url")
		}
	case "remote":
		if strings.TrimSpace(in.Command) != "" || len(in.Args) > 0 {
			return bad("a remote server has a url, not a command")
		}
	default:
		return bad("kind: local or remote")
	}
	// the same validation as POST /api/library: the command and arguments come from the browser, we do not rely on them
	v, err := library.ValidateInput(mcp.LibraryInput{Kind: store.KindMCP, Name: in.Name, Description: in.Description,
		Command: in.Command, URL: in.URL, Args: in.Args, Secrets: in.Secrets}, true)
	if err != nil {
		return bad(err.Error())
	}
	if (in.Kind == "remote") != (v.URL != "") {
		return bad("an mcp needs command (local) or url (remote)")
	}
	if len(in.SecretValues) > 0 && in.ProjectID == 0 {
		return bad("secretValues need projectId: secret values are kept per project")
	}
	if err := checkSecretValues(v.Secrets, in.SecretValues, nil); err != nil {
		return store.LibraryItem{}, &mcpFail{err: err}
	}
	if in.ProjectID != 0 {
		if _, err := s.st.GetProject(in.ProjectID); err != nil {
			return store.LibraryItem{}, &mcpFail{err: err}
		}
	}
	conflict := &mcpFail{status: http.StatusConflict, msg: s.lib.NameTakenMsg(v.Kind, v.Name)}
	if _, err := s.st.FindLibraryItem(v.Kind, v.Name); err == nil {
		return store.LibraryItem{}, conflict
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.LibraryItem{}, &mcpFail{err: err}
	}

	// the probe, before creating anything, with the secret values given now (the item is new, so the project has no others).
	// Remote: Publish has no probe for remote, so none here either.
	env := map[string]string{}
	for k, val := range in.SecretValues {
		if val != "" {
			env[k] = val
		}
	}
	var tools []string
	if in.Kind == "local" && !in.SkipTest {
		names, err := library.ProbeMCP(v.Command, v.Args, env, mcpProbeTimeout)
		if err != nil {
			msg := strings.TrimSpace(err.Error())
			// the server may repeat a secret's value in the error: it does not leave the server
			for _, val := range env {
				msg = strings.ReplaceAll(msg, val, mcpregistry.Hidden)
			}
			if r := []rune(msg); len(r) > 300 {
				msg = string(r[:300]) + "..."
			}
			return store.LibraryItem{}, &mcpFail{testFailed: true, msg: "The server did not answer tools/list: " + msg}
		}
		tools = names
	}

	staging, err := s.lib.NewStaging()
	if err != nil {
		return store.LibraryItem{}, &mcpFail{err: err}
	}
	defer os.RemoveAll(staging) // after AdoptStaged it no longer exists

	madeBy := "You"
	if in.AgentName != "" {
		madeBy = in.AgentName
	}
	it := store.LibraryItem{Kind: v.Kind, Name: v.Name, Description: v.Description, MadeBy: madeBy, MadeByAgentID: in.AgentID,
		Secrets: v.Secrets, Command: v.Command, Args: v.Args, URL: v.URL, Transport: in.Kind, ToolNames: tools,
		// hidden (declined) while it is being prepared; PublishSkipTest makes it published (the probe was done above)
		Status: store.ItemDeclined}
	if err := s.st.AddLibraryItem(&it); errors.Is(err, store.ErrConflict) {
		return store.LibraryItem{}, conflict
	} else if err != nil {
		return store.LibraryItem{}, &mcpFail{err: err}
	}
	// undo deletes everything Install did: the rows (versions and installs go by cascade), the proposal and
	// the version folder (items/<id>, moved there by publish)
	undo := func() {
		_ = s.st.DeleteLibraryItem(it.ID)
		s.lib.DiscardProposal(it.ID)
		_ = os.RemoveAll(filepath.Join(s.lib.Root, "items", strconv.FormatInt(it.ID, 10)))
	}
	if _, err := s.lib.AdoptStaged(staging, it.ID); err != nil {
		undo()
		return store.LibraryItem{}, &mcpFail{err: err}
	}
	ver, err := s.lib.PublishSkipTest(it.ID, "")
	if err != nil {
		undo()
		return store.LibraryItem{}, &mcpFail{libErr: err}
	}
	if in.ProjectID != 0 {
		// the same path as PUT /api/projects/{id}/library/{item} with installed=true: the current version, enabled,
		// plus the secrets, in one transaction. On error the item disappears entirely (otherwise a retry would give 409).
		if err := s.installInProject(in.ProjectID, it.ID, ver.ID, in.SecretValues); err != nil {
			undo()
			return store.LibraryItem{}, &mcpFail{err: err}
		}
		// made by a lead: Library also shows the project (after publishing, so Publish treats it as the user's)
		if in.AgentID != 0 {
			if err := s.st.SetLibrarySourceProject(it.ID, in.ProjectID); err != nil {
				undo()
				return store.LibraryItem{}, &mcpFail{err: err}
			}
		}
		s.hub.Publish(in.ProjectID, "project", map[string]int64{"id": in.ProjectID})
	}
	if in.OAuth {
		if err := s.st.SetLibraryItemAuth(it.ID, store.AuthOAuth); err != nil {
			undo()
			return store.LibraryItem{}, &mcpFail{err: err}
		}
		it.Auth = store.AuthOAuth
	}
	s.markOAuth(&it) // a remote server that asks for a sign-in becomes "oauth" (no probe with AUTH_TOKEN)
	cur, err := s.st.GetLibraryItem(it.ID)
	if err != nil {
		return store.LibraryItem{}, &mcpFail{err: err}
	}
	return cur, nil
}

// installWithSecrets: the install in the project + the secrets, in one transaction. The variable exists so tests can
// simulate an error (and check that Install does not leave half a state).
var installWithSecrets = (*store.Store).InstallWithSecrets
