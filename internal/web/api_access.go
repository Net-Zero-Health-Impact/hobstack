package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"hobstack/internal/prompt"
	"hobstack/internal/store"
	"hobstack/internal/team"
)

// accessView is an open access request, as the UI sees it.
type accessView struct {
	ID        int64     `json:"id"`
	AgentID   int64     `json:"agentId"`
	AgentName string    `json:"agentName"`
	TaskID    *int64    `json:"taskId"`
	Ref       string    `json:"ref"` // T-3, empty if the denial did not come from a task
	Tool      string    `json:"tool"`
	Detail    string    `json:"detail"`
	Prefix    string    `json:"prefix"` // empty = tool request; otherwise the command prefix you can allow/block
	Count     int       `json:"count"`
	UpdatedAt time.Time `json:"updatedAt"`
	// CanEnableShell: the denied tool is Bash, the agent does not have "shell" yet and
	// the command is not in the fixed denials (there Shell would not help)
	CanEnableShell bool `json:"canEnableShell"`
	// CanEnablePackages: the denied command installs packages (npm install...) and
	// the agent does not have "packages" yet
	CanEnablePackages bool   `json:"canEnablePackages"`
	CanEnableWrite    bool   `json:"canEnableWrite"` // a Write / Edit refusal of an agent without "write"
	Kind              string `json:"kind"`           // "" (tool) / "ask" / "command"
	HasShell          bool   `json:"hasShell"`       // without Shell, "Allow in this project" has no effect
	// Skill: the name of the denied skill (without the plugin prefix), if it can be solved by installing;
	// empty for skills from the Library (hobstack-library:x denied = skill with allowed-tools, installing does not help)
	Skill string `json:"skill,omitempty"`
	// SkillItemID: the skill with this name in the Library (0 = not there; it is added from the Add skill page)
	SkillItemID int64 `json:"skillItemId,omitempty"`
	// Server / ItemID: for a sign-in card (kind "mcp_auth"), the MCP server's name and its Library item (0 = not there)
	Server string `json:"server,omitempty"`
	ItemID int64  `json:"itemId,omitempty"`
	// AccountName: on a sign-in card, the project's Claude account, for Connect's "For all projects on <account>"
	AccountName string `json:"accountName,omitempty"`
}

// skillOf: the name to put on the card for a Skill denial ("" = no install button).
func skillOf(r store.AccessRequest) string {
	name := team.SkillOfDenial(r.Tool, r.Detail)
	if name == "" || strings.HasPrefix(name, "hobstack-library:") {
		return ""
	}
	return team.SkillBase(name)
}

// accessViews returns the project's open requests (the list is always non-nil).
func (s *Server) accessViews(projectID int64, agents []store.Agent, tasks []store.Task) ([]accessView, error) {
	reqs, err := s.st.ListOpenAccessRequests(projectID)
	if err != nil {
		return nil, err
	}
	rules, err := s.team.EffectiveCommandRules(projectID)
	if err != nil {
		return nil, err
	}
	out := make([]accessView, 0, len(reqs))
	account := "" // the project's Claude account name, read once for the sign-in cards
	for _, r := range reqs {
		v := accessView{ID: r.ID, AgentID: r.AgentID, TaskID: r.TaskID, Tool: r.Tool, Detail: r.Detail, Prefix: r.Prefix, Kind: r.Kind, Count: r.Count, UpdatedAt: r.UpdatedAt}
		for _, a := range agents {
			if a.ID == r.AgentID {
				hasShell := slices.Contains(a.Tools, "shell")
				v.AgentName, v.HasShell = a.Name, hasShell
				// Enable Shell helps with a Bash tool request (if it is not a fixed denial) and with a computed command
				v.CanEnableShell = r.Tool == "Bash" && !hasShell &&
					(r.Kind == store.AccessCommand || (r.Kind == store.AccessTool && !prompt.AlwaysDeniedBash(r.Detail, a.Tools, rules)))
				v.CanEnableWrite = r.Kind == store.AccessTool && team.IsWriteTool(r.Tool) && !slices.Contains(a.Tools, "write")
				v.CanEnablePackages = r.Kind == store.AccessTool && r.Tool == "Bash" && !slices.Contains(a.Tools, "packages") && prompt.NeedsPackages(r.Detail)
			}
		}
		if v.Skill = skillOf(r); v.Skill != "" {
			if it, err := s.st.FindLibraryItem(store.KindSkill, v.Skill); err == nil && it.Status == store.ItemPublished {
				v.SkillItemID = it.ID
			}
		}
		if r.Kind == store.AccessMCPAuth {
			v.Server, v.ItemID = s.mcpAuthServer(r.Detail)
			if account == "" {
				id, err := s.st.ProjectAccountID(projectID)
				if err != nil {
					return nil, err
				}
				account = s.accountName(id)
			}
			v.AccountName = account
		}
		if r.TaskID != nil {
			for _, t := range tasks {
				if t.ID == *r.TaskID {
					v.Ref = t.Ref()
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// mcpAuthServer reads the server name from a sign-in card's detail ({"server":"<name>"}) and finds its Library item.
func (s *Server) mcpAuthServer(detail string) (string, int64) {
	server := mcpAuthName(detail)
	if server == "" {
		return "", 0
	}
	it, err := s.st.FindLibraryItem(store.KindMCP, server)
	if err != nil {
		return server, 0
	}
	return server, it.ID
}

// mcpAuthName reads just the server name from a sign-in card's detail ("" = not readable).
func mcpAuthName(detail string) string {
	var d struct {
		Server string `json:"server"`
	}
	if json.Unmarshal([]byte(detail), &d) != nil {
		return ""
	}
	return d.Server
}

// getAccess looks up the request; a missing one is reported as 404.
func (s *Server) getAccess(r *http.Request) (store.AccessRequest, error) {
	id, err := pathID(r)
	if err != nil {
		return store.AccessRequest{}, err
	}
	req, err := s.st.GetAccessRequest(id)
	if errors.Is(err, sql.ErrNoRows) {
		return req, store.ErrNotFound
	}
	return req, err
}

func (s *Server) dismissAccess(w http.ResponseWriter, r *http.Request) {
	req, err := s.getAccess(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.st.DismissAccessRequest(req.ID); err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(req.ProjectID, "access", map[string]int64{"agentId": req.AgentID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) enableShell(w http.ResponseWriter, r *http.Request) {
	s.enableTool(w, r, "shell")
}

func (s *Server) enablePackages(w http.ResponseWriter, r *http.Request) {
	s.enableTool(w, r, "packages")
}

func (s *Server) enableWrite(w http.ResponseWriter, r *http.Request) {
	s.enableTool(w, r, "write")
}

// enableTool turns on the tool ("shell", "packages" or "write") through team, which wakes the agent.
func (s *Server) enableTool(w http.ResponseWriter, r *http.Request, tool string) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.team.EnableTool(id, tool); err != nil {
		if errors.Is(err, team.ErrNotToolRequest) || errors.Is(err, team.ErrRequestClosed) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// installSkillAccess: POST /api/access/{id}/install-skill — the denied skill, already in the Library, is installed
// (latest version) and enabled in the request's project; team.SkillAvailable closes the cards and wakes the agent.
func (s *Server) installSkillAccess(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	req, err := s.getAccess(r)
	if err != nil {
		fail(w, err)
		return
	}
	name := skillOf(req)
	if req.Dismissed || name == "" {
		writeErr(w, http.StatusConflict, "This request can't be solved by installing a skill.")
		return
	}
	it, err := s.st.FindLibraryItem(store.KindSkill, name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && it.Status != store.ItemPublished) {
		writeErr(w, http.StatusConflict, "\""+name+"\" is not in the Library yet. Add it first.")
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	vs, err := s.st.ListLibraryVersions(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	if len(vs) == 0 {
		writeErr(w, http.StatusConflict, "this item has no published version")
		return
	}
	if err := s.installInProject(req.ProjectID, it.ID, vs[0].ID, nil); err != nil {
		fail(w, err)
		return
	}
	s.hub.Publish(req.ProjectID, "project", map[string]int64{"id": req.ProjectID})
	if err := s.team.SkillAvailable(req.ProjectID, it.Name); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// skillInstalled: after an install from the Library into a project; a skill closes its cards (errors only in the log).
func (s *Server) skillInstalled(pid int64, it store.LibraryItem) {
	if it.Kind != store.KindSkill {
		return
	}
	if err := s.team.SkillAvailable(pid, it.Name); err != nil {
		log.Printf("skill %s installed in project %d: %v", it.Name, pid, err)
	}
}
