package team

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"hobstack/internal/prompt"
	"hobstack/internal/store"
)

var ErrNotCommandRequest = errors.New("this request is not about a command")
var ErrRequestClosed = errors.New("this request is already closed")

// ErrNoProjectRule: the request is on a command of an agent without Shell; a project rule would not help it.
var ErrNoProjectRule = errors.New("this agent has no Shell; allow the command on the task or enable Shell")

// ErrRuleChanged: the prefix's rule is no longer Ask, so the request is outdated.
var ErrRuleChanged = errors.New("the rule changed")

// ruleChangedError carries the message for the user and matches ErrRuleChanged.
type ruleChangedError struct{ prefix string }

func (e ruleChangedError) Error() string {
	return fmt.Sprintf("The rule for %s changed; this request is out of date.", e.prefix)
}
func (e ruleChangedError) Unwrap() error { return ErrRuleChanged }

// EffectiveCommandRules: the global rules with the project's overrides.
func (t *Team) EffectiveCommandRules(projectID int64) ([]store.CommandRule, error) {
	global, err := t.st.CommandRules(0)
	if err != nil {
		return nil, err
	}
	project, err := t.st.CommandRules(projectID)
	if err != nil {
		return nil, err
	}
	return prompt.EffectiveRules(global, project), nil
}

// AllowCommandForTask allows the agent's prefix on the request's task (without a task: in chat, until New chat).
func (t *Team) AllowCommandForTask(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		how := "allowed in this chat"
		if r.TaskID != nil {
			task, err := t.st.GetTask(*r.TaskID)
			if err != nil {
				return "", err
			}
			how = "allowed on " + task.Ref()
		}
		return how, t.st.AddCommandGrant(r.ProjectID, r.AgentID, r.TaskID, r.Prefix)
	}, true, false)
}

func (t *Team) AllowCommandInProject(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		return "allowed in this project", t.setProjectRule(r.ProjectID, r.Prefix, store.CmdAllow)
	}, true, true)
}

func (t *Team) BlockCommandInProject(accessID int64) error {
	return t.decideCommand(accessID, func(r store.AccessRequest) (string, error) {
		return "", t.setProjectRule(r.ProjectID, r.Prefix, store.CmdBlock)
	}, false, true)
}

// setProjectRule sets (or replaces) a project rule, keeping the rest.
func (t *Team) setProjectRule(projectID int64, prefix, mode string) error {
	rules, err := t.st.CommandRules(projectID)
	if err != nil {
		return err
	}
	rules = slices.DeleteFunc(rules, func(r store.CommandRule) bool { return r.Prefix == prefix })
	rules = append(rules, store.CommandRule{Prefix: prefix, Mode: mode})
	return t.st.SetCommandRules(projectID, rules)
}

// decideCommand applies the decision on a command request, closes it and, on Allow (allow), wakes the agent
// (undelivered message) and puts the task back in the queue. Allow requires the prefix to still be Ask in the current rules.
// When the decision is on the project (project), it also closes the other open requests with the same prefix in the project
// (and on Allow wakes those agents too).
func (t *Team) decideCommand(accessID int64, apply func(store.AccessRequest) (string, error), allow, project bool) error {
	t.work.Lock()
	r, err := t.st.GetAccessRequest(accessID)
	if errors.Is(err, sql.ErrNoRows) {
		err = store.ErrNotFound
	}
	if err != nil {
		t.work.Unlock()
		return err
	}
	if r.Dismissed {
		t.work.Unlock()
		return ErrRequestClosed
	}
	if r.Prefix == "" {
		t.work.Unlock()
		return ErrNotCommandRequest
	}
	if project && r.Kind != store.AccessAsk {
		t.work.Unlock()
		return ErrNoProjectRule
	}
	if project && allow {
		// an Allow rule gives nothing to an agent without Shell
		if shell, err := t.agentHasShell(r.AgentID); err != nil || !shell {
			t.work.Unlock()
			if err != nil {
				return err
			}
			return ErrNoProjectRule
		}
	}
	if allow {
		// the rule may have changed after the request (e.g. to Block): an Allow must not bypass it
		rules, err := t.EffectiveCommandRules(r.ProjectID)
		if err != nil {
			t.work.Unlock()
			return err
		}
		ok := slices.Contains(rules, store.CommandRule{Prefix: r.Prefix, Mode: store.CmdAsk})
		if r.Kind == store.AccessCommand {
			// computed prefix: allowed as long as it is not on Block and is not a fixed denial for the agent's tools
			// (an Ask rule set in the meantime does not matter: the grant lifts it)
			a, err := t.st.GetAgent(r.AgentID)
			if err != nil {
				t.work.Unlock()
				return err
			}
			mode, _ := prompt.DenyingRule(r.Prefix, rules)
			ok = mode != store.CmdBlock && !prompt.AlwaysDeniedBash(r.Prefix, a.Tools, nil)
		}
		if !ok {
			t.work.Unlock()
			return ruleChangedError{r.Prefix}
		}
	}
	how, err := apply(r)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if err := t.st.DismissAccessRequest(r.ID); err != nil {
		t.work.Unlock()
		return err
	}
	if allow {
		if err := t.wakeForCommand(r, how); err != nil {
			t.work.Unlock()
			return err
		}
	}
	if project {
		open, err := t.st.ListOpenAccessRequests(r.ProjectID)
		if err != nil {
			t.work.Unlock()
			return err
		}
		for _, o := range open {
			if o.ID == r.ID || o.Prefix != r.Prefix || o.Kind != store.AccessAsk {
				continue
			}
			if allow {
				// agents without Shell get nothing from the rule: their request stays open
				if shell, err := t.agentHasShell(o.AgentID); err != nil || !shell {
					continue
				}
			}
			if err := t.st.DismissAccessRequest(o.ID); err != nil {
				t.work.Unlock()
				return err
			}
			if allow {
				if err := t.wakeForCommand(o, how); err != nil {
					t.work.Unlock()
					return err
				}
			}
			t.emit(o.ProjectID, "access", map[string]int64{"agentId": o.AgentID})
		}
	}
	t.emit(r.ProjectID, "access", map[string]int64{"agentId": r.AgentID})
	t.work.Unlock()
	t.Kick(r.ProjectID)
	return nil
}

// ErrNotToolRequest: the tool cannot be enabled from this request.
var ErrNotToolRequest = errors.New("this tool can't be enabled from this request")

// writeTools: the tools that the agent's "write" tool allows; a denial of one of them is solved with "write".
var writeTools = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}

// IsWriteTool says whether a denied tool is one of the file-writing tools.
func IsWriteTool(tool string) bool { return slices.Contains(writeTools, tool) }

// EnableTool adds the tool ("shell", "packages" or "write") to the request's agent, closes the request and wakes it.
// Shell: for a Bash tool request or a computed command; packages: only for a Bash tool request;
// write: only for an Edit / Write / MultiEdit / NotebookEdit tool request.
func (t *Team) EnableTool(accessID int64, tool string) error {
	t.work.Lock()
	r, err := t.st.GetAccessRequest(accessID)
	if errors.Is(err, sql.ErrNoRows) {
		err = store.ErrNotFound
	}
	if err != nil {
		t.work.Unlock()
		return err
	}
	if r.Dismissed {
		t.work.Unlock()
		return ErrRequestClosed
	}
	wrongTool := r.Tool != "Bash" || r.Kind == store.AccessAsk || (tool == "packages" && r.Kind != store.AccessTool)
	if tool == "write" {
		wrongTool = !IsWriteTool(r.Tool) || r.Kind != store.AccessTool
	}
	if wrongTool {
		t.work.Unlock()
		return ErrNotToolRequest
	}
	a, err := t.st.GetAgent(r.AgentID)
	if err != nil {
		t.work.Unlock()
		return err
	}
	if !slices.Contains(a.Tools, tool) {
		a.Tools = append(a.Tools, tool)
		if err := t.st.UpdateAgent(a); err != nil {
			t.work.Unlock()
			return err
		}
		t.emit(a.ProjectID, "agent", map[string]int64{"id": a.ID})
	}
	dismiss := t.st.DismissAccessRequest(r.ID)
	switch tool {
	case "shell":
		// with Shell, the agent's other Bash tool/command requests no longer make sense
		dismiss = t.st.DismissShellRequests(r.AgentID)
	case "write":
		// likewise the agent's other Write / Edit requests
		dismiss = t.st.DismissToolRequests(r.AgentID, writeTools)
	}
	if err := dismiss; err != nil {
		t.work.Unlock()
		return err
	}
	msg := "You now have the Shell tool (enabled by the user). Run your command again if you still need it."
	switch tool {
	case "packages":
		msg = "You may now install packages (enabled by the user). Run your command again if you still need it."
	case "write":
		msg = "You may now create and edit files (enabled by the user). Do the change again if you still need it."
	}
	if err := t.wakeAgent(r, msg); err != nil {
		t.work.Unlock()
		return err
	}
	t.emit(r.ProjectID, "access", map[string]int64{"agentId": r.AgentID})
	t.work.Unlock()
	t.Kick(r.ProjectID)
	return nil
}

// agentHasShell says whether the agent has the "shell" tool.
func (t *Team) agentHasShell(agentID int64) (bool, error) {
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		return false, err
	}
	return slices.Contains(a.Tools, "shell"), nil
}

// wakeForCommand: wakeAgent with the message for an allowed prefix. Called with t.work locked.
// If the agent still has open requests on the same task (or in chat), it waits for the last approval:
// otherwise the run would be refused again on the command that is not yet approved.
func (t *Team) wakeForCommand(r store.AccessRequest, how string) error {
	var tid int64
	if r.TaskID != nil {
		tid = *r.TaskID
	}
	if waiting, err := t.st.HasOpenAccessRequest(r.AgentID, tid); err != nil || waiting {
		return err
	}
	return t.wakeAgent(r, fmt.Sprintf("You may now run commands starting with %q (%s by the user). Run your command again if you still need it.", r.Prefix, how))
}

// wakeAgent puts the request's task back in the queue and leaves the agent an undelivered message. Called with t.work locked.
func (t *Team) wakeAgent(r store.AccessRequest, msg string) error {
	a, err := t.st.GetAgent(r.AgentID)
	if err != nil {
		return err
	}
	if r.TaskID != nil {
		if err := t.requeueTaskFor(*r.TaskID, a); err != nil {
			return err
		}
	}
	_, err = t.addUserMessageOn(a, clip(msg), nil, true, true, r.TaskID)
	return err
}

// requeueTaskFor puts the task in the queue if it is In progress at the agent, is not running right now and is not waiting for
// an open question (same conditions as requeueAnswered). Called with t.work locked.
func (t *Team) requeueTaskFor(taskID int64, a store.Agent) error {
	if t.activeTaskID(a.ID) == taskID {
		return nil
	}
	task, err := t.st.GetTask(taskID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if task.Status != store.StatusInProgress || task.AssigneeID != a.ID {
		return nil
	}
	if waiting, err := t.st.HasOpenQuestionForTask(task.ID); err != nil || waiting {
		return err
	}
	task.Status = store.StatusQueued
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	t.emit(task.ProjectID, "task", task)
	return nil
}
