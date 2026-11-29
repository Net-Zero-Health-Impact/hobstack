package team

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// maxOpenProposals: how many open proposals a project can have.
const maxOpenProposals = 3

// checkProposalRoom checks the open-proposals limit and the free name. Called with t.work held.
func (t *Team) checkProposalRoom(projectID int64, in mcp.LibraryInput) error {
	n, err := t.st.CountOpenProposals(projectID)
	if err != nil {
		return err
	}
	if n >= maxOpenProposals {
		return fmt.Errorf("this project already has %d proposals waiting for the user; wait for a decision before proposing more", maxOpenProposals)
	}
	if _, err := t.st.FindLibraryItem(in.Kind, in.Name); err == nil {
		return fmt.Errorf("%s; pick another name", t.lib.NameTakenMsg(in.Kind, in.Name))
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// ProposeLibraryItem: an agent with the write tool proposes a tool / skill / MCP server for the Library.
// The database row appears only at the end, after the files are copied and the server passed the probe:
// until then the proposal exists only in a working folder (.staging-*), invisible to the user.
func (t *Team) ProposeLibraryItem(c mcp.Caller, in mcp.LibraryInput) (string, error) {
	if t.lib == nil {
		return "", errors.New("the library is not available")
	}
	if c.SetupID != "" || c.DraftID != "" || !c.CanWrite {
		return "", errors.New("propose_library_item is only for agents that can write files")
	}
	in, err := library.ValidateInput(in, false)
	if err != nil {
		return "", err
	}
	// the agent's folder: the files are copied from here
	p, err := t.st.GetProject(c.ProjectID)
	if err != nil {
		return "", err
	}
	a, err := t.st.GetAgent(c.AgentID)
	if err != nil {
		return "", err
	}
	local := in.Kind == store.KindMCP && in.URL == ""
	// a local server starts a process on the machine: that requires Shell, not just write
	if local && !slices.Contains(a.Tools, "shell") {
		return "", errors.New("Proposing a local MCP server needs the Shell tool; ask the user to add it, or propose a remote server.")
	}
	home := store.HomeFolder(a, p.Folders)
	if home.Path == "" {
		return "", errors.New("your project has no folder")
	}

	// quick check before the work on disk (repeated at the end, under lock)
	t.work.Lock()
	err = t.checkProposalRoom(c.ProjectID, in)
	t.work.Unlock()
	if err != nil {
		return "", err
	}

	// copy without t.work. The local MCP server is NOT started here (the command is chosen by the agent): it is tested by
	// Publish, on the user's action.
	var staging string
	if len(in.Files) > 0 {
		if staging, _, _, err = t.lib.CopyStaged(in.Kind, home.Path, in.Files); err != nil {
			return "", err
		}
	} else {
		// remote mcp without files: there is nothing to copy, but Publish needs a proposal folder (empty)
		if staging, err = t.lib.NewStaging(); err != nil {
			return "", err
		}
	}
	defer os.RemoveAll(staging) // after AdoptStaged it no longer exists

	t.work.Lock()
	defer t.work.Unlock()
	if err := t.checkProposalRoom(c.ProjectID, in); err != nil { // while the probe ran, someone else could have taken the spot
		return "", err
	}
	it := store.LibraryItem{Kind: in.Kind, Name: in.Name, Description: in.Description, Status: store.ItemProposed,
		SourceProjectID: c.ProjectID, SourceTaskID: c.TaskID, MadeByAgentID: a.ID, MadeBy: a.Name,
		Needs: in.Needs, Secrets: in.Secrets, Entry: in.Entry, Command: in.Command, Args: in.Args, URL: in.URL,
	}
	if in.Kind == store.KindMCP {
		it.Transport = "local"
		if !local {
			it.Transport = "remote"
		}
	}
	if err := t.st.AddLibraryItem(&it); errors.Is(err, store.ErrConflict) {
		return "", fmt.Errorf("%s; pick another name", t.lib.NameTakenMsg(in.Kind, in.Name))
	} else if err != nil {
		return "", err
	}
	if _, err := t.lib.AdoptStaged(staging, it.ID); err != nil {
		_ = t.st.DeleteLibraryItem(it.ID)
		return "", err
	}
	t.note(c.ProjectID, a.ID, fmt.Sprintf("Proposed %s %q to the library. The user decides in Needs you; keep using it in this project meanwhile.", it.Kind, it.Name), true)
	t.emit(c.ProjectID, "library", it)
	if local {
		return fmt.Sprintf("Proposed %s to the library. The user tests and publishes it; keep using it in this project meanwhile.", it.Name), nil
	}
	return fmt.Sprintf("Proposed %s to the library. The user decides in Needs you; keep using it in this project meanwhile.", it.Name), nil
}

// recordLibraryUses records which Library items the run used. A tool counts when a Bash
// command contains <build>/<project>-<hash>/bin/<name>/ (build = the root of the Library builds, so we do not
// match copies from the repo or other projects' builds); an MCP server, when the run calls
// mcp__<name>__*. At most one row per item and task: if the item's last use is already on
// the same task, we do not add again (a task has several runs). Runs without a task (chat) are not recorded:
// "Recent use" shows tasks. Skills are not tracked. Errors are logged.
func (t *Team) recordLibraryUses(ar activeRun, a store.Agent, o runner.Outcome) {
	if t.lib == nil || ar.taskID == 0 || (len(o.Commands) == 0 && len(o.ToolUses) == 0) {
		return
	}
	installs, err := t.st.EffectiveInstalls(ar.projectID) // and the default items
	if err != nil {
		log.Printf("agent %d: library uses: %v", a.ID, err)
		return
	}
	root := t.lib.BuildRoot() + string(filepath.Separator) + strconv.FormatInt(ar.projectID, 10) + "-"
	for _, in := range installs {
		if !in.Enabled {
			continue
		}
		it, err := t.st.GetLibraryItem(in.ItemID)
		if err != nil {
			continue
		}
		used := false
		switch it.Kind {
		case store.KindTool:
			re, err := regexp.Compile(regexp.QuoteMeta(root) + `[0-9A-Za-z]+` + regexp.QuoteMeta(string(filepath.Separator)+"bin"+string(filepath.Separator)+it.Name+string(filepath.Separator)))
			if err != nil {
				continue
			}
			for _, c := range o.Commands {
				if re.MatchString(c.Text) {
					used = true
					break
				}
			}
		case store.KindMCP:
			for _, n := range o.ToolUses {
				if strings.HasPrefix(n, "mcp__"+it.Name+"__") {
					used = true
					break
				}
			}
		}
		if !used {
			continue
		}
		if last, err := t.st.RecentLibraryUses(it.ID, 1); err == nil && len(last) == 1 && last[0].TaskID == ar.taskID {
			continue
		}
		if err := t.st.AddLibraryUse(it.ID, ar.taskID, a.ID); err != nil {
			log.Printf("agent %d: library use: %v", a.ID, err)
		}
	}
}
