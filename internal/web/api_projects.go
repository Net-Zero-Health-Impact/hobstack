package web

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"hobstack/internal/store"
	"hobstack/internal/team"
)

type folderInput struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Context string `json:"context"`
}

const maxFolders = 6

type projectInput struct {
	Name        string        `json:"name"`
	Goal        string        `json:"goal"`
	Context     string        `json:"context"`
	Workdir     string        `json:"workdir"` // the old API: a single folder
	Folders     []folderInput `json:"folders"`
	MaxParallel int           `json:"maxParallel"`
	BudgetUSD   float64       `json:"budgetUsd"`
	// Autonomy: pointer, so a PUT without the field does not reset the checkbox
	Autonomy *bool `json:"autonomy"`
	// Category: pointer, so a PUT without the field keeps the category; "" = no category
	Category *string `json:"category"`
	// AccountID: the Claude account; absent = unchanged (PUT) / Default (POST); 0 = Default
	AccountID *int64 `json:"accountId"`
	// TaskSessions / ContextLimit: pointers, so a PUT without the field keeps them
	TaskSessions *bool  `json:"taskSessions"`
	ContextLimit *int64 `json:"contextLimit"`
}

// contextLimits: the thresholds from the UI ("Clear an agent's session after"); 0 = off.
var contextLimits = map[int64]bool{0: true, 100000: true, 200000: true, 300000: true, 500000: true}

// folders validates the folders and creates on disk the missing ones (last
// step). Without a list, a single folder from Workdir, as before.
func (in projectInput) folders(projectName, workspaces string) ([]store.Folder, error) {
	list := in.Folders
	if len(list) == 0 {
		list = []folderInput{{Path: in.Workdir}}
	}
	if len(list) > maxFolders {
		return nil, badRequest(fmt.Sprintf("at most %d folders", maxFolders))
	}
	out := make([]store.Folder, 0, len(list))
	names := map[string]bool{}
	for _, f := range list {
		name, ctx := strings.TrimSpace(f.Name), strings.TrimSpace(f.Context)
		for _, err := range []error{maxLen("folder name", name, 40), maxLen("folder context", ctx, 20000)} {
			if err != nil {
				return nil, err
			}
		}
		// the given names are checked before we create anything on disk
		if name != "" {
			if names[strings.ToLower(name)] {
				return nil, badRequest("two folders named " + name)
			}
			names[strings.ToLower(name)] = true
		}
		out = append(out, store.Folder{ID: f.ID, Name: name, Path: strings.TrimSpace(f.Path), Context: ctx})
	}
	paths := map[string]bool{}
	for i := range out {
		f := &out[i]
		hint := projectName // a new folder in ~/HobStack: slug from the project (+ the folder's name)
		if i > 0 {
			hint += " " + f.Name
		}
		dir, err := resolveWorkdir(f.Path, hint, workspaces)
		if err != nil {
			return nil, err
		}
		f.Path = dir
		if paths[dir] {
			return nil, badRequest("two folders with the path " + dir)
		}
		paths[dir] = true
		if err := checkNotNested(out[:i], dir); err != nil {
			return nil, err
		}
		if f.Name == "" {
			f.Name = store.FolderName(dir)
			if names[strings.ToLower(f.Name)] {
				return nil, badRequest("two folders named " + f.Name + "; give one of them another name")
			}
			names[strings.ToLower(f.Name)] = true
		}
	}
	return out, nil
}

// checkNotNested refuses a folder located inside another (or vice versa):
// an agent in the outer folder could write into the inner one. The paths are
// already resolved; the folders in `prev` are the ones checked before.
func checkNotNested(prev []store.Folder, dir string) error {
	sep := string(filepath.Separator)
	for _, o := range prev {
		if strings.HasPrefix(dir, o.Path+sep) {
			return badRequest("folder " + dir + " is inside folder " + o.Path)
		}
		if strings.HasPrefix(o.Path, dir+sep) {
			return badRequest("folder " + o.Path + " is inside folder " + dir)
		}
	}
	return nil
}

// toProject validates the input. The length limits exist because these
// texts end up in claude's arguments, and the system limits their length.
func (in projectInput) toProject(workspaces string) (store.Project, error) {
	p := store.Project{
		Name:        strings.TrimSpace(in.Name),
		Goal:        strings.TrimSpace(in.Goal),
		Context:     strings.TrimSpace(in.Context),
		MaxParallel: in.MaxParallel,
		BudgetUSD:   in.BudgetUSD,
		Autonomy:    in.Autonomy != nil && *in.Autonomy,
	}
	if in.Category != nil {
		p.Category = strings.TrimSpace(*in.Category)
	}
	if in.TaskSessions != nil {
		p.TaskSessions = *in.TaskSessions
	}
	if in.ContextLimit != nil {
		p.ContextLimit = *in.ContextLimit
	}
	if p.Name == "" {
		return p, badRequest("project name is required")
	}
	for _, err := range []error{
		maxLen("project name", p.Name, 80),
		maxLen("goal", p.Goal, 2000),
		maxLen("category", p.Category, 40),
		maxLen("shared context", p.Context, 20000),
	} {
		if err != nil {
			return p, err
		}
	}
	// 0 (or an empty field in the UI) means no limit, for both.
	if p.MaxParallel < 0 || p.MaxParallel > 100 {
		return p, badRequest("parallel workers: empty for no limit, or between 1 and 100")
	}
	if p.BudgetUSD < 0 || (p.BudgetUSD > 0 && p.BudgetUSD < 0.05) || p.BudgetUSD > 100 {
		return p, badRequest("budget per run: empty for no limit, or between 0.05 and 100 USD")
	}
	if !contextLimits[p.ContextLimit] {
		return p, badRequest("session limit: Off, 100K, 200K, 300K or 500K tokens")
	}
	// last step: creates the folders only after the rest is valid
	folders, err := in.folders(p.Name, workspaces)
	if err != nil {
		return p, err
	}
	p.Folders, p.Workdir = folders, folders[0].Path
	return p, nil
}

// expandHome turns "~/proiect" into an absolute path.
func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
	}
	return path, nil
}

type memberBrief struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	IsLead bool   `json:"isLead"`
	IsRoot bool   `json:"isRoot"`
}

type projectCard struct {
	store.Project
	Status string        `json:"status"` // Running | Idle | Paused
	Team   []memberBrief `json:"team"`
	Done   int           `json:"done"`
	Total  int           `json:"total"`
	// OpenQuestions: questions from agents the user has not answered
	OpenQuestions int `json:"openQuestions"`
	// StuckTasks: how many tasks already nudged are still blocked ("Needs you")
	StuckTasks int `json:"stuckTasks"`
	// AccessRequests: open access requests (a tool denied to an agent)
	AccessRequests int `json:"accessRequests"`
	// AgentRequests: open requests from leads to add agents
	AgentRequests int `json:"agentRequests"`
	// WorkRequests: work requests from linked projects, awaiting approval
	WorkRequests int `json:"workRequests"`
	// MCPRequests: open install_mcp requests (the user approves them)
	MCPRequests int `json:"mcpRequests"`
	// LibraryProposals: items proposed by agents in the project, awaiting a decision (count in "N need you")
	LibraryProposals int `json:"libraryProposals"`
	// CostUSD / Tokens: the total of the project agents' runs ("Total cost" column)
	CostUSD float64 `json:"costUsd"`
	Tokens  int64   `json:"tokens"`
	// Activity: runs started per day, the last 7 days (today last); Links: linked projects
	Activity []int `json:"activity"`
	Links    int   `json:"links"`
	// FillIns: points left for the user, still open (count in "N need you")
	FillIns int `json:"fillIns"`
	// AccountName / AccountError: the project's Claude account (empty = Default) and its last error ("Needs you")
	AccountName  string         `json:"accountName"`
	AccountError string         `json:"accountError"`
	fills        []store.FillIn // the full list, we read it once (getProject reuses it)
}

type agentView struct {
	store.Agent
	store.Roles
	Status      string      `json:"status"`
	ActiveRunID string      `json:"activeRunId"`
	CurrentTask *store.Task `json:"currentTask"`
	// WorkingTaskID: the active run's task (0 = not working or working without a task)
	WorkingTaskID int64 `json:"workingTaskId"`
}

// taskView: the task plus the number of files modified by agents on it.
type taskView struct {
	store.Task
	FilesChanged int    `json:"filesChanged"`
	Attachments  int    `json:"attachments"` // distinct paths handed over on the task (report_done files)
	FromProject  string `json:"fromProject"` // the project that requested the task ("" = nobody)
}

type projectDetail struct {
	projectCard
	Agents []agentView   `json:"agents"`
	Tasks  []taskView    `json:"tasks"`
	Stages []store.Stage `json:"stages"` // the custom columns (stages); empty = the default board
	// UserDecides: the tasks in "To lead" that the user decides (buttons in the board)
	UserDecides []int64 `json:"userDecides"`
	// UserCanDecide: the tasks the user can decide from the board
	// (the rule without autonomy, like the check in team.UserDecide); in autonomous
	// mode it includes the ones the root decides too
	UserCanDecide []int64 `json:"userCanDecide"`
	// Questions: the agents' open questions to the user
	Questions []store.Question `json:"questions"`
	// Stuck: the blocked tasks the user can nudge (always non-nil)
	Stuck []team.StuckTask `json:"stuck"`
	// Access: the open access requests (always non-nil)
	Access []accessView `json:"access"`
	// AgentRequests: the open add_agent requests (always non-nil)
	AgentRequests []agentRequestView `json:"agentRequests"`
	// MCPRequests: the open install_mcp requests (always non-nil)
	MCPRequests []mcpRequestView `json:"mcpRequests"`
	// Recurring: the project's recurring tasks (always non-nil)
	Recurring []recurringView `json:"recurring"`
	// Links: the linked projects (always non-nil)
	Links []linkView `json:"links"`
	// WorkRequests: the pending work requests from linked projects (always non-nil)
	WorkRequests []workRequestView `json:"workRequests"`
	// FillIns: the tasks with points left for the user (always non-nil)
	FillIns []store.FillIn `json:"fillIns"`
	// LibraryProposals: the open Library proposals (always non-nil)
	LibraryProposals []store.LibraryItem `json:"libraryProposals"`
	// Archived: deleted tasks (roots), for "Deleted (N)"
	Archived int `json:"archived"`
}

// card computes what is shown on the project's card.
// card also returns the blocked tasks (computed once), so getProject
// does not compute them again for the detail list.
func (s *Server) card(p store.Project) (projectCard, []store.Agent, []store.Task, []team.StuckTask, error) {
	agents, err := s.st.ListAgents(p.ID)
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	tasks, err := s.st.ListTasks(p.ID)
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	c := projectCard{Project: p, Team: []memberBrief{}, Total: len(tasks), Status: "Idle"}
	if c.OpenQuestions, err = s.st.CountOpenQuestions(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.AccessRequests, err = s.st.CountOpenAccessRequests(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.MCPRequests, err = s.st.CountOpenMCPRequests(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.AgentRequests, err = s.st.CountOpenAgentRequests(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.WorkRequests, err = s.st.CountPendingWork(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.LibraryProposals, err = s.st.CountOpenProposals(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.CostUSD, c.Tokens, err = s.st.ProjectUsage(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	if c.Activity, err = s.st.ProjectActivity(p.ID, 7, s.team.Now()); err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	linked, err := s.st.LinkedProjects(p.ID)
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	c.Links = len(linked)
	// with Full autonomy the steps left to the user do not count in "need you" (they stay on the task, in Your steps)
	fills, err := s.st.ListFillIns(p.ID, !p.Autonomy)
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	c.FillIns = len(fills)
	c.fills = fills
	if acct, err := s.st.ProjectAccount(p.ID); err != nil {
		return projectCard{}, nil, nil, nil, err
	} else if acct != nil {
		c.AccountName, c.AccountError = acct.Name, acct.LastError
	}
	for _, a := range agents {
		r := store.RolesOf(a, agents)
		c.Team = append(c.Team, memberBrief{ID: a.ID, Name: a.Name, IsLead: r.IsLead, IsRoot: r.IsRoot})
	}
	stuck, err := s.team.StuckTasks(p.ID, s.team.Now())
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	c.StuckTasks = len(stuck)
	busy := s.team.ProjectActive(p.ID)
	stages, err := s.st.ListStages(p.ID)
	if err != nil {
		return projectCard{}, nil, nil, nil, err
	}
	// a stage with no agents only holds its tasks until the user assigns them
	held := map[int64]bool{}
	for _, st := range stages {
		held[st.ID] = len(st.AgentIDs) == 0
	}
	for _, t := range tasks {
		switch t.Status {
		case store.StatusDone:
			c.Done++
		case store.StatusInProgress:
			busy = true
		case store.StatusQueued:
			// queued counts only when someone will pick it up: not stopped by the user, not held in an empty stage
			if !t.Stopped && (t.StageID == nil || !held[*t.StageID]) {
				busy = true
			}
		}
	}
	switch {
	case p.Paused:
		c.Status = "Paused"
	case busy:
		c.Status = "Running"
	}
	return c, agents, tasks, stuck, nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.st.ListProjects()
	if err != nil {
		fail(w, err)
		return
	}
	out := []projectCard{}
	for _, p := range projects {
		c, _, _, _, err := s.card(p)
		if err != nil {
			fail(w, err)
			return
		}
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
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
	c, agents, tasks, stuck, err := s.card(p)
	if err != nil {
		fail(w, err)
		return
	}
	stages, err := s.st.ListStages(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	questions, err := s.st.ListOpenQuestions(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	if questions == nil {
		questions = []store.Question{}
	}
	access, err := s.accessViews(p.ID, agents, tasks)
	if err != nil {
		fail(w, err)
		return
	}
	mcpReqs, err := s.mcpRequestViews(p.ID, agents, tasks)
	if err != nil {
		fail(w, err)
		return
	}
	agentReqs, err := s.agentRequestViews(p.ID, agents, tasks)
	if err != nil {
		fail(w, err)
		return
	}
	recurring, err := s.recurringViews(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	changed, err := s.st.CountChangedFiles(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	attached, err := s.st.CountTaskFiles(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	links, err := s.linkViews(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	workReqs, err := s.workRequestViews(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	proposals, err := s.st.ListOpenProposals(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	archived, err := s.st.CountArchivedRoots(p.ID)
	if err != nil {
		fail(w, err)
		return
	}
	views := make([]taskView, len(tasks))
	fromProject := map[int64]string{} // cache: source project id -> name
	for i, t := range tasks {
		// without the long texts (report, description, feedback): the board does not show them, and the modal takes the whole task from
		// /api/tasks/{id}. A project with hundreds of Done tasks otherwise sent MBs of reports on every open.
		t.Description, t.Result, t.Feedback = "", "", ""
		views[i] = taskView{Task: t, FilesChanged: changed[t.ID], Attachments: attached[t.ID]}
		if t.RequestID == nil {
			continue
		}
		// read errors leave the field empty
		req, err := s.st.GetProjectRequest(*t.RequestID)
		if err != nil {
			continue
		}
		name, ok := fromProject[req.FromProject]
		if !ok {
			if fp, err := s.st.GetProject(req.FromProject); err == nil {
				name = fp.Name
			}
			fromProject[req.FromProject] = name
		}
		views[i].FromProject = name
	}
	if c.fills == nil {
		c.fills = []store.FillIn{}
	}
	d := projectDetail{projectCard: c, Agents: []agentView{}, Tasks: views, Stages: stages, UserDecides: []int64{}, UserCanDecide: []int64{}, Questions: questions, Stuck: stuck, Access: access, AgentRequests: agentReqs, MCPRequests: mcpReqs, Recurring: recurring, Links: links, WorkRequests: workReqs, FillIns: c.fills, LibraryProposals: proposals, Archived: archived}
	for _, t := range tasks {
		if s.team.UserDecides(t, agents, p.Autonomy) {
			d.UserDecides = append(d.UserDecides, t.ID)
		}
		if s.team.UserDecides(t, agents, false) {
			d.UserCanDecide = append(d.UserCanDecide, t.ID)
		}
	}
	for _, a := range agents {
		status, current := s.team.AgentStatus(a, tasks)
		d.Agents = append(d.Agents, agentView{Agent: a, Roles: store.RolesOf(a, agents), Status: status, ActiveRunID: s.team.ActiveRunID(a.ID), CurrentTask: current,
			WorkingTaskID: s.team.ActiveTaskID(a.ID)})
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var in projectInput
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	for i := range in.Folders {
		in.Folders[i].ID = 0 // new project: all the folders are new
	}
	p, err := in.toProject(s.dirs.Workspaces)
	if err != nil {
		fail(w, err)
		return
	}
	if in.AccountID != nil {
		if p.AccountID, err = s.accountRef(*in.AccountID); err != nil {
			fail(w, err)
			return
		}
	}
	if _, err := s.st.CreateProject(&p); err != nil {
		fail(w, err)
		return
	}
	// ids can be reused: a folder left over from an old project has no business here
	if err := os.RemoveAll(filepath.Join(s.dirs.Projects, strconv.FormatInt(p.ID, 10))); err != nil {
		log.Printf("cleaning up old project folder %d: %v", p.ID, err)
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	existing, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	var in projectInput
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if len(in.Folders) == 0 {
		// the old API (workdir only): the folders stay; a non-empty workdir changes the first folder
		for _, f := range existing.Folders {
			in.Folders = append(in.Folders, folderInput{ID: f.ID, Name: f.Name, Path: f.Path, Context: f.Context})
		}
		if w := strings.TrimSpace(in.Workdir); w != "" && len(in.Folders) > 0 {
			in.Folders[0].Path = w
		}
	}
	known := map[int64]bool{}
	for _, f := range existing.Folders {
		known[f.ID] = true
	}
	for _, f := range in.Folders {
		if f.ID != 0 && !known[f.ID] {
			fail(w, badRequest("unknown folder; reload the page"))
			return
		}
	}
	// an empty path on an existing folder = keep the path (a new folder is not created)
	oldPath := map[int64]string{}
	for _, f := range existing.Folders {
		oldPath[f.ID] = f.Path
	}
	for i, f := range in.Folders {
		if f.ID != 0 && strings.TrimSpace(f.Path) == "" {
			in.Folders[i].Path = oldPath[f.ID]
		}
	}
	p, err := in.toProject(s.dirs.Workspaces)
	if err != nil {
		fail(w, err)
		return
	}
	p.ID, p.Paused, p.CreatedAt = existing.ID, existing.Paused, existing.CreatedAt
	if in.Autonomy == nil {
		p.Autonomy = existing.Autonomy // UpdateProject writes the field: without it in the body we keep it
	}
	if in.Category == nil {
		p.Category = existing.Category
	}
	if in.TaskSessions == nil {
		p.TaskSessions = existing.TaskSessions
	}
	if in.ContextLimit == nil {
		p.ContextLimit = existing.ContextLimit
	}
	// the account changes only with the team stopped: active runs are on the old account
	changeAccount := false
	var account *int64
	if in.AccountID != nil {
		if account, err = s.accountRef(*in.AccountID); err != nil {
			fail(w, err)
			return
		}
		same := (account == nil && existing.AccountID == nil) ||
			(account != nil && existing.AccountID != nil && *account == *existing.AccountID)
		if !same {
			if s.team.ProjectActive(id) {
				writeErr(w, http.StatusConflict, "Stop the team first: agents are working on the current Claude account.")
				return
			}
			changeAccount = true
		}
	}
	if err := s.st.UpdateProject(p); err != nil {
		fail(w, err)
		return
	}
	if changeAccount {
		name := "Default"
		if account != nil {
			if a, err := s.st.Account(*account); err == nil {
				name = a.Name
			}
		}
		if _, err := s.st.SetProjectAccount(id, account, "Claude account changed to "+name+"; starting a new session."); err != nil {
			fail(w, err)
			return
		}
	}
	saved, err := s.st.GetProject(id)
	if err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(id, "project", map[string]int64{"id": id})
	s.team.Kick(id)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if s.team.ProjectActive(id) {
		writeErr(w, http.StatusConflict, "the team is working now; stop the team before deleting the project")
		return
	}
	if err := s.team.BeforeDeleteProject(id); err != nil {
		fail(w, err)
		return
	}
	if err := s.st.DeleteProject(id); err != nil {
		fail(w, err)
		return
	}
	if s.lib != nil {
		s.lib.RemoveProjectBuilds(id) // the Library builds, with the secret wrappers
	}
	// the project's files; the working folder is never touched
	if err := os.RemoveAll(filepath.Join(s.dirs.Projects, strconv.FormatInt(id, 10))); err != nil {
		log.Printf("cannot delete files of project %d: %v", id, err)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stopProject(w http.ResponseWriter, r *http.Request) {
	s.projectAction(w, r, s.team.Stop)
}

func (s *Server) resumeProject(w http.ResponseWriter, r *http.Request) {
	s.projectAction(w, r, s.team.Resume)
}

func (s *Server) projectAction(w http.ResponseWriter, r *http.Request, action func(int64) error) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := action(id); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setFavorite sets or removes a project's star (the project list).
func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	var in struct {
		Favorite bool `json:"favorite"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	if err := s.st.SetFavorite(id, in.Favorite); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
