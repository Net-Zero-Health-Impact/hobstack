// Package web serves the UI, the REST API, the SSE streams and the MCP server.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hobstack/internal/selfupdate"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hobstack/internal/cartograph"
	"hobstack/internal/clipfiles"
	"hobstack/internal/codefiles"
	"hobstack/internal/config"
	"hobstack/internal/draft"
	"hobstack/internal/events"
	"hobstack/internal/library"
	"hobstack/internal/mcpauth"
	"hobstack/internal/mcpregistry"
	"hobstack/internal/models"
	"hobstack/internal/runner"
	wizard "hobstack/internal/setup" // alias: in package web, "setup" is the helper from the tests
	"hobstack/internal/skillsrc"
	"hobstack/internal/store"
	"hobstack/internal/team"
)

//go:embed static
var staticFS embed.FS

// Dirs are the folders managed by the app.
type Dirs struct {
	Projects   string // the projects' files: <Projects>/<id>/files
	Workspaces string // the working folders created by default: <Workspaces>/<slug>
}

type Server struct {
	st       *store.Store
	team     *team.Team
	runs     *runner.Manager
	hub      *events.Hub
	mcp      http.Handler
	dirs     Dirs
	pick     func(context.Context) (string, error) // the native dialog for choosing a folder
	canPick  bool
	window   *AppWindow          // the app's own window (SetAppWindow); nil = browser only
	floating *FloatingButton     // the floating button on the desktop (SetFloating); nil = not supported
	dlMu     sync.Mutex          // downloads into Downloads pick a free name in turn
	viewing  viewers             // the pages that are looking at a project (notifications do not come then)
	opener   Opener              // nil = the "Open" buttons are not available
	wizard   *wizard.Manager     // nil = the "New project with AI" wizard is not available
	drafts   *draft.Manager      // nil = "Let AI draft this agent" is not available
	maps     *cartograph.Manager // nil = the project map cannot be drawn
	lib      *library.Lib        // nil = the Library routes answer 503

	registry *mcpregistry.Client // the MCP registry (search from Library -> Add MCP server)
	// catalog: the local copy of the registry (nil = search goes only to the registry); catalogCtx is the app's
	// context, used by "Update now" (the sync does not stop when the HTTP request ends)
	catalog    *mcpregistry.Catalog
	catalogCtx context.Context
	home       func() (string, error) // the user's folder for Claude configs (tests give a temporary one)

	codeCache *codefiles.Cache // the code files for @ in chat (a few seconds in memory)

	skills *skillsrc.Remote // skills.sh and GitHub (Library -> Add skill)
	preps  *preparations    // the skills prepared for Install / Update (in memory only)
	now    func() time.Time // the clock for the expiry of preparations (tests give a fake one)

	clip func(context.Context) ([]string, error) // the paths of the files in the system clipboard (tests give a fake one)

	updater      *selfupdate.Updater // nil = no in-app update
	updaterCtx   context.Context
	autoUpdateOK bool // the binary is a release version, so Settings can turn on the automatic update

	claude *claudeSetup // nil = no Claude Code page (tests)
	app    *appControl  // nil = no Settings > App (tests)

	// oauth signs in to remote MCP servers (SetMCPAuth); nil = Connect answers 503, no callback / proxy.
	// oauthProbe asks a server at install whether it needs a sign-in (nil = no probe, as in most tests).
	oauth      *mcpauth.Manager
	oauthProbe func(ctx context.Context, url string) bool
}

func New(st *store.Store, tm *team.Team, runs *runner.Manager, hub *events.Hub, mcpHandler http.Handler,
	dirs Dirs, pick func(context.Context) (string, error), canPick bool) *Server {
	s := &Server{st: st, team: tm, runs: runs, hub: hub, mcp: mcpHandler, dirs: dirs, pick: pick, canPick: canPick,
		codeCache: codefiles.NewCache(30 * time.Second),
		registry:  mcpregistry.NewClient(), home: os.UserHomeDir,
		skills: skillsrc.NewRemote(), preps: newPreparations(), now: time.Now, clip: clipfiles.Paths}
	if tm != nil {
		// a leader's install_mcp at the user's request from chat: the same path as Library > MCP > Add server
		tm.SetMCPInstaller(s.installForAgent)
	}
	return s
}

// SetSetup enables the "New project with AI" wizard.
func (s *Server) SetSetup(m *wizard.Manager) { s.wizard = m }

// SetCatalog enables the local catalog of the MCP registry; ctx lives as long as the app (the syncs started from the UI).
func (s *Server) SetCatalog(cat *mcpregistry.Catalog, ctx context.Context) {
	s.catalog = cat
	s.catalogCtx = ctx
}

// SetDraft enables "Let AI draft this agent".
func (s *Server) SetDraft(m *draft.Manager) { s.drafts = m }

// SetMap enables drawing the project map (the Map tab).
func (s *Server) SetMap(m *cartograph.Manager) { s.maps = m }

func (s *Server) Handler() http.Handler {
	static, _ := fs.Sub(staticFS, "static")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("GET /api/update", s.getUpdate)
	mux.HandleFunc("POST /api/update/check", s.checkUpdate)
	mux.HandleFunc("POST /api/update", s.startUpdate)
	mux.HandleFunc("POST /api/update/cancel", s.cancelUpdate)
	mux.HandleFunc("PUT /api/update/auto", s.setAutoUpdate)
	mux.HandleFunc("PUT /api/update/skip", s.skipUpdate)
	mux.HandleFunc("GET /api/claude", s.getClaude)
	mux.HandleFunc("GET /api/app", s.getApp)
	mux.HandleFunc("PUT /api/app/autostart", s.setAutostart)
	mux.HandleFunc("POST /api/app/quit", s.quitApp)
	mux.HandleFunc("PUT /api/app/open-in", s.setOpenIn)
	mux.HandleFunc("PUT /api/app/notify", s.setAppNotify)
	mux.HandleFunc("PUT /api/app/floating", s.setFloating)
	mux.HandleFunc("POST /api/app/viewing", s.setViewing)
	mux.HandleFunc("POST /api/app/show", s.showApp)
	mux.HandleFunc("POST /api/app/download", s.downloadFile)
	mux.HandleFunc("POST /api/app/reveal", s.revealDownload)
	mux.HandleFunc("POST /api/claude/install", s.installClaude)
	mux.HandleFunc("POST /api/claude/check", s.checkClaude)
	mux.HandleFunc("POST /api/claude/path", s.claudePath)
	mux.HandleFunc("POST /api/claude/login", s.loginClaude)

	mux.HandleFunc("GET /api/projects", s.listProjects)
	mux.HandleFunc("POST /api/projects", s.createProject)
	mux.HandleFunc("GET /api/projects/{id}", s.getProject)
	mux.HandleFunc("PUT /api/projects/{id}", s.updateProject)
	mux.HandleFunc("DELETE /api/projects/{id}", s.deleteProject)
	mux.HandleFunc("PUT /api/projects/{id}/favorite", s.setFavorite)
	mux.HandleFunc("PUT /api/projects/{id}/notify", s.setProjectNotify)
	mux.HandleFunc("POST /api/projects/{id}/stop", s.stopProject)
	mux.HandleFunc("POST /api/projects/{id}/resume", s.resumeProject)
	mux.HandleFunc("GET /api/projects/{id}/events", s.projectEvents)
	mux.HandleFunc("POST /api/projects/{id}/open", s.openProject)
	mux.HandleFunc("GET /api/projects/{id}/stats", s.getProjectStats)
	mux.HandleFunc("GET /api/projects/{id}/memory", s.listMemory)
	mux.HandleFunc("POST /api/projects/{id}/memory", s.createMemory)
	mux.HandleFunc("PUT /api/memory/{id}", s.updateMemory)
	mux.HandleFunc("DELETE /api/memory/{id}", s.deleteMemory)
	mux.HandleFunc("PUT /api/memory/{id}/lock", s.lockMemory)
	mux.HandleFunc("POST /api/memory/{id}/restore", s.restoreMemory)
	mux.HandleFunc("GET /api/memory/{id}/history", s.memoryHistory)

	mux.HandleFunc("GET /api/setup", s.listSetups)
	mux.HandleFunc("POST /api/setup", s.startSetup)
	mux.HandleFunc("DELETE /api/setup/{id}", s.dismissSetup)
	mux.HandleFunc("GET /api/setup/{id}", s.getSetup)
	mux.HandleFunc("POST /api/setup/{id}/stop", s.stopSetup)
	mux.HandleFunc("POST /api/setup/{id}/chat", s.chatSetup)
	mux.HandleFunc("POST /api/setup/{id}/undo", s.undoSetup)
	mux.HandleFunc("POST /api/projects/{id}/agents/draft", s.startDraft)
	mux.HandleFunc("GET /api/projects/{id}/map", s.getMap)
	mux.HandleFunc("POST /api/projects/{id}/map", s.startMap)
	mux.HandleFunc("POST /api/projects/{id}/map/stop", s.stopMap)
	mux.HandleFunc("DELETE /api/projects/{id}/map/diagrams/{key}", s.deleteDiagram)
	mux.HandleFunc("GET /api/drafts/{id}", s.getDraft)
	mux.HandleFunc("POST /api/drafts/{id}/stop", s.stopDraft)
	mux.HandleFunc("POST /api/projects/{id}/folders/{fid}/setup", s.startFolderSetup)
	mux.HandleFunc("POST /api/projects/{id}/agents/setup", s.addAgentsFromSetup)
	mux.HandleFunc("POST /api/projects/setup", s.createProjectFromSetup)

	mux.HandleFunc("POST /api/projects/{id}/agents", s.createAgent)
	mux.HandleFunc("PUT /api/agents/{id}", s.updateAgent)
	mux.HandleFunc("DELETE /api/agents/{id}", s.deleteAgent)
	mux.HandleFunc("PUT /api/agents/{id}/position", s.setAgentPosition)
	mux.HandleFunc("GET /api/agents/{id}/messages", s.listMessages)
	mux.HandleFunc("POST /api/agents/{id}/messages", s.postMessage)
	mux.HandleFunc("POST /api/agents/{id}/new-chat", s.newChat)
	mux.HandleFunc("POST /api/agents/{id}/stop", s.stopAgent)
	mux.HandleFunc("POST /api/prompt-preview", s.promptPreview)

	mux.HandleFunc("GET /api/projects/{id}/files", s.listFiles)
	mux.HandleFunc("POST /api/projects/{id}/files", s.uploadFiles)
	mux.HandleFunc("GET /api/files/{id}", s.serveFile)
	mux.HandleFunc("POST /api/files/{id}/open", s.openAttachment)
	mux.HandleFunc("POST /api/files/{id}/reveal", s.openAttachment)
	mux.HandleFunc("DELETE /api/files/{id}", s.deleteFile)
	mux.HandleFunc("POST /api/pick-folder", s.pickFolder)
	mux.HandleFunc("POST /api/clipboard/files", s.clipboardFiles)
	mux.HandleFunc("POST /api/clipboard/file", s.clipboardFile)
	mux.HandleFunc("GET /api/folder-context", s.folderContext)

	mux.HandleFunc("PUT /api/projects/{id}/stages", s.saveStages)
	mux.HandleFunc("POST /api/projects/{id}/tasks", s.createUserTask)
	mux.HandleFunc("POST /api/projects/{id}/recurring", s.createRecurring)
	mux.HandleFunc("PUT /api/recurring/{id}", s.updateRecurring)
	mux.HandleFunc("DELETE /api/recurring/{id}", s.deleteRecurring)
	mux.HandleFunc("POST /api/recurring/{id}/run", s.runRecurring)
	mux.HandleFunc("GET /api/recurring/{id}/history", s.recurringHistory)
	mux.HandleFunc("GET /api/recurring/{id}/files", s.recurringFiles)
	mux.HandleFunc("GET /api/projects/{id}/brainstorm", s.listBrainstorm)
	mux.HandleFunc("POST /api/projects/{id}/brainstorm", s.createTopic)
	mux.HandleFunc("GET /api/brainstorm/{id}", s.getTopic)
	mux.HandleFunc("PATCH /api/brainstorm/{id}", s.patchTopic)
	mux.HandleFunc("POST /api/brainstorm/{id}/rounds", s.newRound)
	mux.HandleFunc("POST /api/brainstorm/{id}/files", s.uploadTopicFiles)
	mux.HandleFunc("GET /api/brainstorm/{id}/files/{fid}", s.serveTopicFile)
	mux.HandleFunc("DELETE /api/brainstorm/{id}/files/{fid}", s.deleteTopicFile)
	mux.HandleFunc("POST /api/brainstorm/{id}/combine", s.combineCards)
	mux.HandleFunc("POST /api/brainstorm/cards/{id}/{action}", s.cardAction)
	mux.HandleFunc("POST /api/brainstorm/{id}/save", s.saveBrainstorm)
	mux.HandleFunc("POST /api/brainstorm/{id}/send", s.sendBrainstorm)
	mux.HandleFunc("GET /api/tasks/{id}", s.getTask)
	mux.HandleFunc("GET /api/tasks/{id}/changes", s.getTaskChanges)
	mux.HandleFunc("GET /api/tasks/{id}/modified", s.getTaskModified)
	mux.HandleFunc("GET /api/tasks/{id}/file", s.getTaskFile)
	mux.HandleFunc("GET /api/tasks/{id}/flow", s.getTaskFlow)
	mux.HandleFunc("GET /api/tasks/{id}/files", s.getTaskFiles)
	mux.HandleFunc("POST /api/tasks/{id}/files", s.uploadTaskFiles)
	mux.HandleFunc("GET /api/task-files/{id}", s.serveTaskFile)
	mux.HandleFunc("POST /api/task-files/{id}/open", s.openTaskFile)
	mux.HandleFunc("POST /api/task-files/{id}/reveal", s.openTaskFile)
	mux.HandleFunc("POST /api/tasks/{id}/decide", s.decideTask)
	mux.HandleFunc("POST /api/questions/{id}/answer", s.answerQuestion)
	mux.HandleFunc("POST /api/questions/{id}/dismiss", s.dismissQuestion)
	mux.HandleFunc("POST /api/access/{id}/dismiss", s.dismissAccess)
	mux.HandleFunc("POST /api/access/{id}/enable-shell", s.enableShell)
	mux.HandleFunc("POST /api/access/{id}/enable-packages", s.enablePackages)
	mux.HandleFunc("POST /api/access/{id}/enable-write", s.enableWrite)
	mux.HandleFunc("POST /api/access/{id}/install-skill", s.installSkillAccess)
	mux.HandleFunc("GET /api/settings/commands", s.getGlobalCommands)
	mux.HandleFunc("PUT /api/settings/commands", s.putGlobalCommands)
	mux.HandleFunc("POST /api/settings/commands/reset", s.resetGlobalCommands)
	mux.HandleFunc("GET /api/accounts", s.listAccounts)
	mux.HandleFunc("GET /api/accounts/default", s.defaultAccount)
	mux.HandleFunc("POST /api/accounts", s.createAccount)
	mux.HandleFunc("PUT /api/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE /api/accounts/{id}", s.deleteAccount)
	mux.HandleFunc("POST /api/accounts/{id}/check", s.checkAccountRoute)
	mux.HandleFunc("GET /api/projects/{id}/commands", s.getProjectCommands)
	mux.HandleFunc("PUT /api/projects/{id}/commands", s.putProjectCommands)
	mux.HandleFunc("POST /api/access/{id}/allow-task", s.allowCommandTask)
	mux.HandleFunc("POST /api/access/{id}/allow-project", s.allowCommandProject)
	mux.HandleFunc("POST /api/access/{id}/block-project", s.blockCommandProject)
	mux.HandleFunc("GET /api/projects/{id}/links", s.listLinks)
	mux.HandleFunc("POST /api/projects/{id}/links", s.createLink)
	mux.HandleFunc("DELETE /api/projects/{id}/links/{other}", s.deleteLink)
	mux.HandleFunc("POST /api/project-requests/{id}/approve", s.approveProjectRequest)
	mux.HandleFunc("POST /api/project-requests/{id}/dismiss", s.dismissProjectRequest)
	mux.HandleFunc("POST /api/agent-requests/{id}/approve", s.approveAgentRequest)
	mux.HandleFunc("POST /api/agent-requests/{id}/dismiss", s.dismissAgentRequest)
	mux.HandleFunc("POST /api/mcp-requests/{id}/install", s.installMCPRequest)
	mux.HandleFunc("POST /api/mcp-requests/{id}/decline", s.declineMCPRequest)
	mux.HandleFunc("POST /api/tasks/{id}/assign", s.assignTask)
	mux.HandleFunc("POST /api/tasks/{id}/accept", s.acceptTask)
	mux.HandleFunc("POST /api/tasks/{id}/move", s.moveTask)
	mux.HandleFunc("DELETE /api/tasks/{id}", s.deleteTask)
	mux.HandleFunc("POST /api/tasks/{id}/restore", s.restoreTask)
	mux.HandleFunc("POST /api/tasks/{id}/stop", s.stopTask)
	mux.HandleFunc("POST /api/tasks/{id}/resume", s.resumeTask)
	mux.HandleFunc("GET /api/projects/{id}/archived", s.listArchived)
	mux.HandleFunc("GET /api/projects/{id}/code-files", s.codeFiles)
	mux.HandleFunc("GET /api/projects/{id}/tree", s.getProjectTree)
	mux.HandleFunc("GET /api/projects/{id}/code-file", s.getCodeFile)
	mux.HandleFunc("POST /api/projects/{id}/paths", s.checkPaths)
	mux.HandleFunc("POST /api/projects/{id}/reveal", s.revealPath)
	mux.HandleFunc("GET /api/projects/{id}/raw/{folder}/{path...}", s.getCodeRaw)
	mux.HandleFunc("POST /api/tasks/{id}/unblock", s.unblockTask)
	mux.HandleFunc("POST /api/tasks/{id}/nudge", s.nudgeTask)
	mux.HandleFunc("POST /api/tasks/{id}/comments", s.commentTask)
	mux.HandleFunc("PUT /api/tasks/{id}/todos/{pos}", s.setTodo)
	mux.HandleFunc("POST /api/projects/{id}/fill-ins/done", s.tickAllFillIns)

	mux.HandleFunc("GET /api/library", s.listLibrary)
	mux.HandleFunc("POST /api/library", s.createLibraryItem)
	mux.HandleFunc("GET /api/library/registry", s.searchRegistry)
	mux.HandleFunc("GET /api/library/registry/status", s.registryStatus)
	mux.HandleFunc("POST /api/library/registry/sync", s.syncRegistry)
	mux.HandleFunc("GET /api/library/local-mcp", s.localMCP)
	mux.HandleFunc("POST /api/library/install-mcp", s.installMCP)
	mux.HandleFunc("GET /api/library/skills/search", s.searchSkills)
	mux.HandleFunc("GET /api/library/skills/local", s.localSkills)
	mux.HandleFunc("POST /api/library/skills/prepare", s.prepareSkill)
	mux.HandleFunc("GET /api/library/skills/prepare/{token}/file", s.prepFile)
	mux.HandleFunc("DELETE /api/library/skills/prepare/{token}", s.dropPrep)
	mux.HandleFunc("POST /api/library/skills/install", s.installSkill)
	mux.HandleFunc("POST /api/library/items/{id}/source/check", s.checkSource)
	mux.HandleFunc("POST /api/library/items/{id}/source/prepare", s.prepareSourceUpdate)
	mux.HandleFunc("POST /api/library/items/{id}/source/update", s.updateFromSource)
	mux.HandleFunc("GET /api/library/{id}", s.getLibraryItem)
	mux.HandleFunc("GET /api/library/{id}/files/{path...}", s.libraryFile)
	mux.HandleFunc("POST /api/library/{id}/publish", s.publishLibraryItem)
	mux.HandleFunc("POST /api/library/{id}/decline", s.declineLibraryItem)
	mux.HandleFunc("POST /api/library/{id}/unpublish", s.unpublishLibraryItem)
	mux.HandleFunc("GET /api/projects/{id}/library", s.listProjectLibrary)
	mux.HandleFunc("GET /api/projects/{id}/skills", s.projectSkills)
	mux.HandleFunc("PUT /api/projects/{id}/library/{item}", s.putProjectLibrary)
	mux.HandleFunc("PUT /api/projects/{id}/library/{item}/always", s.putProjectAlways)
	mux.HandleFunc("PUT /api/library/{id}/default", s.putLibraryDefault)
	// MCP sign-in (OAuth): each project has its own connection to a remote server
	mux.HandleFunc("POST /api/projects/{id}/library/{item}/oauth/start", s.startOAuth)
	mux.HandleFunc("DELETE /api/projects/{id}/library/{item}/oauth", s.disconnectOAuth)

	mux.HandleFunc("GET /api/runs/{id}/events", s.streamRun)

	// MCP: POST for JSON-RPC; GET only to answer 405 (Claude also tries GET).
	// The routes are split by method so they do not conflict with "GET /".
	mux.Handle("POST /mcp/{token}", s.mcp)
	mux.Handle("GET /mcp/{token}", s.mcp)

	// MCP sign-in: the authorization server sends the browser back here (outside /api/, a short redirect URI)
	mux.HandleFunc("GET /oauth/callback", s.oauthCallback)
	// the local proxy that adds the token to the agents' requests to OAuth MCP servers; split by method
	// (POST: JSON-RPC, GET: the SSE stream, DELETE: end of session) so it does not conflict with "GET /"
	for _, m := range []string{"GET", "POST", "DELETE"} {
		mux.HandleFunc(m+" /mcp-proxy/", s.serveMCPProxy)
	}
	return guard(mux)
}

// guard protects the API from cross-site requests: a site in the browser can send
// a "simple" POST (text/plain) to 127.0.0.1, and DNS rebinding also bypasses the
// origin policy. That is why we check Host and Content-Type.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Host: only 127.0.0.1 or localhost, on all routes (including /mcp and static)
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" {
			writeErr(w, http.StatusForbidden, "host not allowed")
			return
		}
		// ".." in an /api path: ServeMux would answer with a redirect, we refuse outright
		if strings.HasPrefix(r.URL.Path, "/api/") {
			for _, seg := range strings.Split(r.URL.Path, "/") {
				if seg == ".." {
					writeErr(w, http.StatusBadRequest, "bad path")
					return
				}
			}
		}
		// Content-Type: requests that change state must be JSON, even
		// without a body (stop/resume/accept), or multipart with a custom header
		// (a form from another site cannot send X-HobStack). /mcp is exempt.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet {
			ct := r.Header.Get("Content-Type")
			ok := strings.HasPrefix(ct, "application/json") ||
				(strings.HasPrefix(ct, "multipart/form-data") && r.Header.Get("X-HobStack") == "1")
			if !ok {
				writeErr(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json (or multipart with X-HobStack: 1)")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"name": config.DisplayName, "canPickFolder": s.canPick, "models": models.All, "efforts": models.Efforts, "editors": s.editors(), "os": runtime.GOOS})
}

// badRequest is a validation error; the message reaches the UI as is (400).
type badRequest string

func (e badRequest) Error() string { return string(e) }

func maxLen(label, value string, max int) error {
	if utf8.RuneCountInString(value) > max {
		return badRequest(fmt.Sprintf("%s: at most %d characters", label, max))
	}
	return nil
}

// fail translates an error into an HTTP response.
func fail(w http.ResponseWriter, err error) {
	var br badRequest
	var le store.LinkError
	var re team.RecurringError
	var ae team.AssignError
	var tmf team.TooManyFilesError
	var are team.AgentRequestError
	var pre team.ProjectRequestError
	var bse team.BrainstormError
	var cse team.CardStateError
	switch {
	case errors.As(err, &bse):
		writeErr(w, http.StatusBadRequest, bse.Error())
	case errors.As(err, &cse):
		writeErr(w, http.StatusConflict, cse.Error())
	case errors.As(err, &br):
		writeErr(w, http.StatusBadRequest, br.Error())
	case errors.As(err, &re), errors.As(err, &ae), errors.As(err, &tmf):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &le):
		writeErr(w, http.StatusBadRequest, le.Error())
	case errors.As(err, &are):
		writeErr(w, http.StatusConflict, are.Error())
	case errors.As(err, &pre):
		writeErr(w, http.StatusConflict, pre.Error())
	case errors.Is(err, store.ErrSameProject):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrAccountInUse):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, team.ErrNotBlocked), errors.Is(err, team.ErrNotStuck), errors.Is(err, team.ErrAgentBusy):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict with the current state")
	default:
		log.Printf("API error: %v", err)
		writeErr(w, http.StatusInternalServerError, "internal error, see the server log")
	}
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, badRequest("invalid id")
	}
	return id, nil
}

func decode(r *http.Request, v any) error { return decodeMax(r, v, 1<<20) }

// decodeMax: like decode, with another body limit.
func decodeMax(r *http.Request, v any, max int64) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, max)).Decode(v); err != nil {
		return badRequest("invalid JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
