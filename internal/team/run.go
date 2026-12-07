package team

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"hobstack/internal/config"
	"hobstack/internal/gitsnap"
	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// runOpts: what kind of run startRunOpts starts.
type runOpts struct {
	TaskID int64                 // 0 = run without a task (chat, notifications)
	Turn   string                // the turn (the -p message)
	Card   *store.BrainstormCard // != nil = brainstorming run for the card (no task)
	// Handover = handover run (no task, on the agent's session): at the end the session is cleared
	Handover bool
	// Asks: the texts of the user's messages in the turn; a leading "/<skill>" asks for that skill to be loaded
	Asks []string
}

// startRunOpts starts a run for the agent (TaskID 0 = run without a task: chat, notifications). Called with t.work locked.
func (t *Team) startRunOpts(p store.Project, a store.Agent, agents []store.Agent, o runOpts) error {
	taskID, turn, card := o.TaskID, o.Turn, o.Card
	home := store.HomeFolder(a, p.Folders)
	if info, err := os.Stat(home.Path); err != nil || !info.IsDir() {
		return fmt.Errorf("the folder %s (%s) does not exist", home.Name, home.Path)
	}

	// the project's Claude account; fail closed: a project with an account does not run on the default one
	acct, err := t.st.ProjectAccount(p.ID)
	if err != nil {
		return fmt.Errorf("Claude account: %w", err)
	}
	var env []string
	var accountID int64
	if acct != nil {
		env, accountID = acct.Env(), acct.ID
	}

	// the project's other folders: the agent can read them (it writes only in its own)
	var extraArgs []string
	for _, f := range p.Folders {
		if f.ID == home.ID {
			continue
		}
		// a folder deleted from disk must not break the run
		if info, err := os.Stat(f.Path); err == nil && info.IsDir() {
			extraArgs = append(extraArgs, "--add-dir", f.Path)
		}
	}
	// the project's files: the agent may read the folder and sees them in the turn
	if dir := t.filesDir(p.ID); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
		files, err := t.st.ListProjectFiles(p.ID)
		if err != nil {
			return err
		}
		refs := make([]prompt.FileRef, 0, len(files))
		for _, f := range files {
			refs = append(refs, prompt.FileRef{Name: f.Name, Path: filepath.Join(dir, f.Stored)})
		}
		if block := prompt.FilesBlock(refs); block != "" {
			turn += "\n\n" + block
		}
	}

	// the files on tasks (the user's and the deliverables): any run can read them,
	// and so can chat / notifications, where the "The user attached ..." note with their paths arrives
	if t.filesRoot != "" {
		dir := config.ProjectTaskFilesDir(t.filesRoot, p.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
	}
	// brainstorming: the topics' attachments live in the project's data folder
	if card != nil && t.filesRoot != "" {
		dir := config.ProjectBrainstormDir(t.filesRoot, p.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
	}

	// Library: the project's plugin (skills, scripts) and the installed MCP servers.
	// The lines go in the turn, not in the system prompt: the session hash does not change.
	var libBuild library.Build
	if t.lib != nil {
		if b, err := t.lib.Build(p.ID); err != nil {
			log.Printf("library build for project %d: %v", p.ID, err) // the run goes on without it
		} else {
			libBuild = b
		}
	}
	if libBuild.PluginDir != "" {
		extraArgs = append(extraArgs, "--plugin-dir", libBuild.PluginDir)
	}
	if len(libBuild.TurnLines) > 0 {
		turn += "\n\nLibrary (shared tools, skills and servers installed in this project):\n" + strings.Join(libBuild.TurnLines, "\n")
	}
	// the project's memory: also in the turn; brainstorming sees it, but has no memory tools
	if idx := t.memoryTurn(p.ID, card == nil, a.Name); idx != "" {
		turn += "\n\n" + idx
	}

	// run without a task (chat, notifications, comments): read-only; changes are made on a task (start_task / create_task).
	// Only the permissions change: the system prompt stays the same, so the session continues between chat and task.
	runTools := a.Tools
	if taskID == 0 {
		runTools = prompt.ReadOnlyTools(a.Tools)
		// brainstorming does not start tasks: its turn already says what it may do
		if card == nil {
			turn += "\n\n" + prompt.ReadOnlyTurn
		}
	}

	linkedProjects, err := t.st.LinkedProjects(p.ID)
	if err != nil {
		return err
	}
	hasLinks := len(linkedProjects) > 0 // the project has links: agents get the tools for linked projects

	rules, err := t.EffectiveCommandRules(p.ID)
	if err != nil {
		return err
	}
	pl := prompt.LinksFor(a, agents)
	pl.Linked = hasLinks // hasLinks is computed above from linkedProjects
	if slices.Contains(a.Tools, "shell") {
		pl.BlockedCommands = prompt.BlockedPrefixes(rules)
	}
	system := prompt.System(p, a, pl)
	// Claude keeps sessions per cwd, so a different working folder means a different session.
	hash := prompt.Hash(home.Path + "\n" + system)
	var sessionID, sessionHash string
	onTask := false // the session belongs to the task (task_sessions), not to the agent
	if card == nil {
		var err error
		if sessionID, sessionHash, onTask, err = t.sessionFor(p, a, taskID, hash); err != nil {
			return err
		}
	} else {
		// brainstorming: a session separate from chat, one per (topic, agent); the hash differs from the chat's
		hash = prompt.Hash(home.Path + "\n" + system + "\nbrainstorm")
		var err error
		if card.Combined() {
			// combining always starts without a session (empty sessionID = no --resume)
			sessionID, sessionHash = "", ""
		} else if sessionID, sessionHash, err = t.st.BrainstormSession(card.TopicID, a.ID); err != nil {
			return err
		}
	}
	// Claude keeps the system prompt from the start of the session. If it changed
	// (agent or project edited), --resume would ignore it, so we start a new session.
	resume := sessionID != "" && sessionHash == hash
	// task started before the setting: resume the agent's chat session, but --resume keeps the session id,
	// so without --fork-session the task and the chat would write into the same conversation
	fork := resume && onTask && sessionID == a.SessionID
	// run on a task with no session to resume: the earlier work is not in the conversation. The attempt's own history comes
	// regardless of the setting (the agent's session is also cleared at the context threshold); the chat request,
	// the thread and the parent only with a new session on the task
	if taskID != 0 && !resume {
		if task, err := t.st.GetTask(taskID); err != nil {
			log.Printf("earlier work for task %d: %v", taskID, err)
		} else if block, err := t.priorWork(task, p.TaskSessions && onTask); err != nil {
			log.Printf("earlier work for %s: %v", task.Ref(), err) // the run goes on without it
		} else if block != "" {
			turn += "\n\n" + block
		}
	}
	// "/<skill>" at the start of a user message: an explicit request to load it. With a new session on the
	// task, the task started from chat does not have the conversation: the chat request ("Requested in chat") counts too.
	asks := o.Asks
	if taskID != 0 && !resume && p.TaskSessions && onTask {
		if req, err := t.chatRequest(taskID); err == nil && req != "" {
			asks = append(asks, req)
		}
	}
	if names := requestedSkills(asks, libBuild.Skills); len(names) > 0 {
		turn += "\n\n" + library.RequestedLine(names)
	}
	// brainstorming does not write to chat; an old task session is replaced without a note
	if sessionID != "" && !resume && card == nil && !onTask {
		t.note(p.ID, a.ID, "The instructions or the working folder changed; starting a new session.", true)
	}

	runID := runner.NewID()
	token := newToken()
	if err := t.st.CreateRun(&store.Run{ID: runID, AgentID: a.ID, TaskID: taskID}); err != nil {
		return err
	}
	var cardID, topicID int64
	if card != nil {
		cardID, topicID = card.ID, card.TopicID
		// the card is running on this run before the agent can call brainstorm_reply
		if err := t.st.SetCardState(card.ID, store.CardRunning, runID, ""); err != nil {
			t.st.FinishRun(runID, store.RunFailed, 0, err.Error())
			return err
		}
	}

	roles := store.RolesOf(a, agents)
	stageKind := ""
	fromRequest := false
	stages, err := t.st.ListStages(p.ID)
	if err != nil {
		return err
	}
	if taskID != 0 {
		if task, err := t.st.GetTask(taskID); err == nil {
			if i := stageIndex(stages, task.StageID); i >= 0 {
				stageKind = stages[i].Kind
			}
			fromRequest = task.RequestID != nil
		}
	}
	// safety net for files changed through the shell (cat >, sed -i, scripts): the current git state,
	// compared at the end (finish). Only on a task and only if the run can write; without a git repo it does nothing.
	var snap *gitsnap.Snapshot
	if taskID != 0 && (slices.Contains(runTools, "write") || slices.Contains(runTools, "shell")) {
		if snap, err = gitsnap.Take(home.Path); err != nil {
			log.Printf("agent %d: git snapshot: %v", a.ID, err)
			snap = nil
		}
	}
	// in a project with stages, roots create tasks even without children
	isLead := roles.IsLead || (len(stages) > 0 && roles.IsRoot)
	caller := mcp.Caller{ProjectID: p.ID, AgentID: a.ID, RunID: runID, TaskID: taskID,
		IsLead: isLead, HasParent: a.ParentID != nil, IsReviewer: roles.IsReviewer, StageKind: stageKind, HasStages: len(stages) > 0, CanAddAgents: isLead || roles.IsRoot, HasLinks: hasLinks, IsRoot: roles.IsRoot, FromRequest: fromRequest, CanWrite: slices.Contains(runTools, "write")}
	if card != nil {
		// brainstorming: only brainstorm_reply, without the team roles
		caller = mcp.Caller{ProjectID: p.ID, AgentID: a.ID, RunID: runID, BrainstormCardID: card.ID}
	}
	t.mu.Lock()
	t.tokens[token] = caller
	t.active[a.ID] = activeRun{runID: runID, projectID: p.ID, taskID: taskID, token: token, accountID: accountID, snap: snap,
		cardID: cardID, topicID: topicID, taskSession: onTask, handover: o.Handover}
	t.mu.Unlock()

	// MCP URL inline; with servers from Library (secrets in env/headers) the config goes into a
	// 0600 file, so the secrets do not show up in the process list
	mcpCfg := prompt.MCPConfig(t.baseURL+"/mcp/"+token, libBuild.MCPServers)
	mcpFile := false
	if t.lib != nil && len(libBuild.MCPServers) > 0 {
		if path, err := t.lib.WriteMCPConfig(runID, mcpCfg); err != nil {
			log.Printf("library mcp config for run %s: %v", runID, err)
			libBuild.MCPServers, libBuild.Allow = nil, nil // no servers other than the ones put on the command line
			mcpCfg = prompt.MCPConfig(t.baseURL+"/mcp/"+token, nil)
		} else {
			mcpCfg, mcpFile = path, true
		}
	}

	// the grants from "Needs you": the run's task's (not consumed); a run without a task gets
	// the chat grants (task_id NULL, deleted at New chat)
	granted, err := t.st.CommandGrants(a.ID, taskID)
	if err != nil {
		log.Printf("agent %d: command grants: %v", a.ID, err)
		granted = nil
	}
	cmdDeny := prompt.DenyPrefixes(rules, granted)

	runAgent := a // the run's permissions; the system prompt above comes from the full tools
	runAgent.Tools = runTools
	runAgent.SessionID = sessionID // args puts --resume with it (in brainstorming, the topic's session)
	spec := runner.Spec{
		ID:     runID,
		Key:    fmt.Sprintf("agent-%d", a.ID),
		Dir:    home.Path,
		Args:   append(t.args(p, runAgent, system, turn, mcpCfg, resume, fork, libBuild, cmdDeny, granted), extraArgs...),
		Prompt: turn,
		Env:    env,
	}
	agentID := a.ID
	if _, err := t.runs.Start(spec, func(o runner.Outcome) { t.finish(agentID, hash, o) }); err != nil {
		t.mu.Lock()
		delete(t.tokens, token)
		delete(t.active, a.ID)
		t.mu.Unlock()
		if mcpFile {
			t.lib.RemoveMCPConfig(runID)
		}
		t.st.FinishRun(runID, store.RunFailed, 0, err.Error())
		return err // in brainstorming, brainstormRun moves the card to failed
	}
	if card != nil {
		t.emit(p.ID, "brainstorm", map[string]int64{"topicId": card.TopicID})
	}
	// OAuth servers left out of the run because nobody signed in: a card in Needs you (only once the run started).
	// Brainstorming runs get the Library servers too, so they count as well.
	t.recordSignIns(p.ID, a.ID, taskID, libBuild.NeedsSignIn)
	t.emit(p.ID, "agent", map[string]int64{"id": a.ID})
	return nil
}

// writeDirs: where the agent writes with the write tool: its folder and the folder with the
// project's files (the howFiles prompt tells it it can save deliverables there too).
func (t *Team) writeDirs(p store.Project, a store.Agent) []string {
	dirs := []string{store.HomeFolder(a, p.Folders).Path}
	if dir := t.filesDir(p.ID); dir != "" {
		dirs = append(dirs, dir)
	}
	return dirs
}

// args builds the command line for claude.
func (t *Team) args(p store.Project, a store.Agent, system, turn, mcpCfg string, resume, fork bool, lb library.Build, cmdDeny, granted []string) []string {
	args := []string{
		"-p", turn,
		"--output-format", "stream-json", "--verbose",
		"--model", a.Model,
		"--append-system-prompt", system,
		// the user's global settings stay; the project repo's
		// .claude/settings.json is not loaded (permissions come only from us)
		"--setting-sources", "user",
		"--settings", prompt.Settings(a.Tools, t.writeDirs(p, a), lb.Allow, cmdDeny, granted),
		// without it, a disallowed tool blocks the run waiting for an approval
		"--permission-mode", "dontAsk",
		"--mcp-config", mcpCfg,
		"--strict-mcp-config",
	}
	// effort is optional: without it claude uses its default for the model
	if a.Effort != "" {
		args = append(args, "--effort", a.Effort)
	}
	// the budget is optional: with a Claude subscription you do not pay per run
	if p.BudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(p.BudgetUSD, 'f', 2, 64))
	}
	if resume {
		args = append(args, "--resume", a.SessionID)
		if fork {
			args = append(args, "--fork-session") // new session started from the resumed one
		}
	}
	return args
}

// finish is called by the runner when the claude process has ended.
func (t *Team) finish(agentID int64, hash string, o runner.Outcome) {
	if t.lib != nil {
		t.lib.RemoveMCPConfig(o.RunID) // the file with secrets is no longer needed
	}
	o.Changes = t.shellChanges(agentID, o) // git, before the lock: it can take a while
	t.attachVisuals(agentID, o)            // copies files, also before the lock
	t.work.Lock()
	defer t.work.Unlock()

	t.mu.Lock()
	ar, ok := t.active[agentID]
	if ok && ar.runID == o.RunID {
		delete(t.active, agentID)
		delete(t.tokens, ar.token)
	}
	t.mu.Unlock()
	if !ok || ar.runID != o.RunID {
		log.Printf("run %s finished, but it was not active", o.RunID)
		return
	}

	if err := t.recordOutcome(ar, agentID, hash, o); err != nil {
		log.Printf("finishing run %s: %v", o.RunID, err)
	}
	// servers that claude reported as needing a sign-in (Library items of the project only): a card in Needs you
	t.recordSignIns(ar.projectID, agentID, ar.taskID, t.needsAuthServers(ar.projectID, o.NeedsAuth))
	t.saveUsage(ar.projectID, o.RateLimit)
	// questions received in the run and left open get the run's final answer (or are closed)
	t.settleQuestions(ar, o)
	t.emit(ar.projectID, "agent", map[string]int64{"id": agentID})
	t.Kick(ar.projectID)
}

// agentReply puts the run's final answer in chat (if it has one).
func (t *Team) agentReply(ar activeRun, a store.Agent, o runner.Outcome) error {
	text := strings.TrimSpace(o.Result)
	if text == "" {
		return nil
	}
	m := store.Message{ProjectID: ar.projectID, AgentID: a.ID, Kind: store.KindMsg, Author: a.Name, Text: text, RunID: o.RunID, Delivered: true}
	if err := t.st.AddMessage(&m); err != nil {
		return err
	}
	t.emit(ar.projectID, "message", m)
	return nil
}

// shellChanges: o.Changes plus the files changed by routes other than Edit / Write (gitsnap), with
// Tool "Shell" ("Commit" for those that only entered a commit made in the run). Files already recorded by Edit / Write keep only their exact diff.
func (t *Team) shellChanges(agentID int64, o runner.Outcome) []runner.FileChange {
	t.mu.Lock()
	ar, ok := t.active[agentID]
	t.mu.Unlock()
	if !ok || ar.runID != o.RunID || ar.snap == nil {
		return o.Changes
	}
	dir := ar.snap.Dir()
	skip := map[string]bool{}
	for _, c := range o.Changes {
		if rel, err := filepath.Rel(dir, c.Path); err == nil && filepath.IsLocal(rel) {
			skip[filepath.ToSlash(rel)] = true
		}
	}
	extra, err := ar.snap.Changes(skip)
	if err != nil {
		log.Printf("run %s: git changes: %v", o.RunID, err)
		return o.Changes
	}
	out := slices.Clone(o.Changes)
	for _, c := range extra {
		var hunks []runner.Hunk
		for _, h := range c.Patch {
			hunks = append(hunks, runner.Hunk{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines, Lines: h.Lines})
		}
		tool := "Shell"
		if c.Committed {
			tool = "Commit" // only entered a commit made in the run
		}
		out = append(out, runner.FileChange{Tool: tool, Path: filepath.Join(dir, filepath.FromSlash(c.Path)), Kind: c.Kind, Patch: hunks, Truncated: c.Truncated})
	}
	return out
}

// saveUsage remembers the limits of the project's Claude account (Stats shows them); a run that did not
// report them does not erase what we already know.
func (t *Team) saveUsage(projectID int64, rl *runner.RateLimit) {
	if rl == nil {
		return
	}
	p, err := t.st.GetProject(projectID)
	if err != nil {
		return
	}
	account := int64(0) // Default
	if p.AccountID != nil {
		account = *p.AccountID
	}
	u := store.AccountUsage{AccountID: account, Status: rl.Status, FiveHourUsed: rl.FiveHourUsed,
		FiveHourResets: rl.FiveHourResets, SevenDayUsed: rl.SevenDayUsed, SevenDayResets: rl.SevenDayResets}
	if err := t.st.SaveAccountUsage(u); err != nil {
		log.Printf("project %d: saving usage: %v", projectID, err)
	}
}

func (t *Team) recordOutcome(ar activeRun, agentID int64, hash string, o runner.Outcome) error {
	if err := t.st.FinishRun(o.RunID, o.Status, o.CostUSD, o.Error); err != nil {
		return err
	}
	tokens := o.Tokens
	if tokens == 0 {
		tokens = -1 // no result (run stopped or failed): do not look for it in the log at startup anymore
	}
	if err := t.st.SetRunTokens(o.RunID, tokens); err != nil {
		return err
	}
	if err := t.st.SetRunContext(o.RunID, o.ContextTokens, o.ContextWindow); err != nil {
		return err
	}
	if ar.cardID != 0 {
		return t.finishCard(ar, agentID, hash, o)
	}
	if ar.handover {
		return t.handoverDone(ar, agentID, o)
	}
	if o.SessionID != "" {
		var err error
		if ar.taskSession {
			// the task's session: the agent keeps its chat session
			err = t.st.SetTaskSession(ar.taskID, agentID, o.SessionID, hash)
		} else {
			err = t.st.SetSession(agentID, o.SessionID, hash)
		}
		if err != nil {
			return err
		}
	}
	// the agent's context is that of its chat session; a run with no reported context does not erase it
	if !ar.taskSession && o.ContextTokens > 0 {
		if err := t.st.SetAgentContext(agentID, o.ContextTokens, o.ContextWindow); err != nil {
			return err
		}
	}
	// the project's threshold: a run without a task above it prepares the handover (Reconcile starts it)
	if ar.taskID == 0 && o.ContextTokens > 0 {
		if p, err := t.st.GetProject(ar.projectID); err != nil {
			return err
		} else if p.ContextLimit > 0 && o.ContextTokens >= p.ContextLimit {
			if err := t.st.SetHandoverDue(agentID, true); err != nil {
				return err
			}
		}
	}
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		return err
	}
	if err := t.agentReply(ar, a, o); err != nil {
		return err
	}
	unverified := t.recordDenials(ar, a, o.Denials)
	t.recordChanges(ar, a, o)
	t.recordLibraryUses(ar, a, o)
	if o.Status == store.RunFailed && runner.IsAuthError(o.Error) {
		return t.authFailed(ar, a, o.Error)
	}
	if o.Status == store.RunFailed {
		t.note(ar.projectID, a.ID, "Run failed: "+o.Error, true)
	}
	if ar.taskID == 0 {
		if ar.userStop && o.Status == store.RunStopped {
			return t.note(ar.projectID, a.ID, stoppedText(nil), true)
		}
		return nil
	}

	task, err := t.st.GetTask(ar.taskID)
	if err != nil {
		return err
	}
	// called report_done, Stop team put it back in Queued, or (in stages)
	// the task has already moved to another agent, who is now working on it
	if task.Status != store.StatusInProgress || task.AssigneeID != agentID {
		return nil
	}
	agents, err := t.st.ListAgents(ar.projectID)
	if err != nil {
		return err
	}
	subs, err := t.st.Subtasks(task.ID)
	if err != nil {
		return err
	}
	var open []string
	for _, s := range subs {
		if s.Status != store.StatusDone {
			open = append(open, s.Ref())
		}
	}
	// A sub-lead that broke the task down stops without report_done. The task
	// stays in progress (however the run ended) until all
	// sub-tasks reach Done; then afterDone puts it back in the queue.
	if len(open) > 0 {
		if o.Status == store.RunStopped {
			return nil
		}
		t.taskEvent(task, "waiting_subtasks", a.Name, "Waiting for subtasks "+strings.Join(open, ", "))
		return t.note(ar.projectID, a.ID, fmt.Sprintf("%s is waiting for its subtasks: %s.", task.Ref(), strings.Join(open, ", ")), true)
	}
	// rule: the task waits as long as it has any open question on it,
	// or an access request from the agent (approval from "Needs you" puts it back in the queue)
	waiting, err := t.st.HasOpenQuestionForTask(task.ID)
	if err != nil {
		return err
	}
	approval, err := t.st.HasOpenAccessRequest(a.ID, task.ID)
	if err != nil {
		return err
	}
	waiting = waiting || approval
	switch o.Status {
	case store.RunStopped:
		if waiting {
			return nil // stays In progress; the answer puts it in the queue
		}
		task.Status = store.StatusQueued
		task.Stopped = ar.userStop // stopped by the user: nobody resumes it until Resume
	case store.RunFailed:
		task.Status = store.StatusReview
		task.ReviewStage = store.StageLead
		task.Result = "run failed: " + o.Error
		// in autonomous mode the root decides; a failed run is never accepted
		// automatically: without a decider it stays with the user, as today
		boss, hasBoss := decider(task, agents, t.autonomyOf(ar.projectID))
		// nobody can decide: the user decides (blocked; those in stages stay at "To lead")
		if !hasBoss && task.StageID == nil && !task.ByUser {
			task.Status, task.ReviewStage = store.StatusBlocked, store.StageNone
		}
		if err := t.st.SaveTask(&task); err != nil {
			return err
		}
		t.taskEvent(task, "failed", a.Name, fmt.Sprintf("%s's run failed: %s", a.Name, o.Error))
		if task.Status == store.StatusBlocked {
			t.taskEvent(task, "blocked", actorHobStack, "Blocked: no one can decide, you decide")
		}
		t.emit(ar.projectID, "task", task)
		if !hasBoss {
			return nil
		}
		return t.note(ar.projectID, boss.ID, clip(fmt.Sprintf("%s's run on %s failed: %s", a.Name, task.Ref(), o.Error)), false)
	default:
		// the user was asked (ask_user): the task waits for the answer, it does not go to review
		if waiting {
			if approval {
				return t.note(ar.projectID, a.ID, task.Ref()+" is waiting for your approval in Needs you.", true)
			}
			return t.note(ar.projectID, a.ID, task.Ref()+" is waiting for your answer.", true)
		}
		// Claude Code refused a command it could not verify and nothing was left to approve: back to the queue with
		// the note on splitting it (at most twice per task, so the same command does not loop)
		if unverified {
			n, err := t.unverifiedRequeues(task.ID)
			if err != nil {
				return err
			}
			if n < maxUnverifiedRequeues {
				task.Status = store.StatusQueued
				t.taskEvent(task, "requeued", actorHobStack, unverifiedRequeueText)
				if err := t.noteOnTask(task, a.ID, task.Ref()+": "+unverifiedNote); err != nil {
					return err
				}
				break
			}
		}
		// the run asked, but the user already answered (during the run):
		// the task goes back to the queue; the answer is already an undelivered message for the agent
		asked, err := t.st.HasQuestionForRun(o.RunID)
		if err != nil {
			return err
		}
		if asked {
			task.Status = store.StatusQueued
			break
		}
		task.Result = strings.TrimSpace(o.Result)
		// body is the report (the run's final answer); toReview picks the recipient.
		// A root (outside stages) may not call report_done: its answer is
		// the report. Anyone else who stopped without saying they were done (e.g. asked
		// something in text): not accepted automatically, the lead or the user decides.
		reported := a.ParentID == nil && task.StageID == nil
		ev := taskNote{kind: "reported", actor: a.Name, text: a.Name + " finished without report_done",
			body: orDefault(task.Result, "(finished without a report)")}
		_, err = t.toReview(&task, a, agents, fmt.Sprintf("%s finished %s without report_done", a.Name, task.Ref()), ev, reported)
		return err
	}
	if err := t.st.SaveTask(&task); err != nil {
		return err
	}
	switch {
	case o.Status == store.RunStopped && ar.userStop:
		t.taskEvent(task, "stopped", actorUser, fmt.Sprintf("You stopped %s; it waits in Queued until you resume it", a.Name))
		t.note(ar.projectID, a.ID, stoppedText(&task), true)
	case o.Status == store.RunStopped:
		t.taskEvent(task, "requeued", actorHobStack, "Stopped; back in the queue")
	}
	t.emit(ar.projectID, "task", task)
	return nil
}

// recordDenials saves permission denials as access requests (one distinct
// tool once per run) and adds them to the task's history.
// It returns true when an agent with Shell had a Bash command refused that no HobStack rule explains
// (Claude Code could not verify it): there is no card for those, the caller requeues the task with a note.
// Runs under t.work, so it takes no locks.
func (t *Team) recordDenials(ar activeRun, a store.Agent, denials []runner.Denial) (unverified bool) {
	var task *store.Task
	var tid *int64
	if ar.taskID != 0 {
		if tk, err := t.st.GetTask(ar.taskID); err == nil {
			task, tid = &tk, &tk.ID
		}
	}
	rules, err := t.EffectiveCommandRules(ar.projectID)
	if err != nil {
		log.Printf("agent %d: command rules: %v", a.ID, err)
	}
	hasShell := slices.Contains(a.Tools, "shell")
	granted, err := t.st.CommandGrants(a.ID, ar.taskID)
	if err != nil {
		log.Printf("agent %d: command grants: %v", a.ID, err)
	}
	home := ""
	if folders, err := t.st.ListFolders(ar.projectID); err != nil {
		log.Printf("agent %d: folders: %v", a.ID, err)
	} else {
		home = store.HomeFolder(a, folders).Path
	}
	seen := map[string]bool{}
	recorded := false
	for _, d := range denials {
		// intentionally denied (fixed list in settings; Task is the old name of Agent)
		if d.Tool == "Task" || prompt.AlwaysDeniedTool(d.Tool) {
			continue
		}
		// run without a task: writing is cut off on purpose (the agent starts a task), it is not an access request;
		// Bash likewise, only for agents without shell (with shell, the Ask / Block rules decide below, as on a task)
		if ar.taskID == 0 && (slices.Contains([]string{"Edit", "Write", "MultiEdit", "NotebookEdit"}, d.Tool) || d.Tool == "Bash" && !hasShell) {
			continue
		}
		// write outside the agent's folder: claude refuses it anyway and the user has nothing
		// to approve (the agent writes only in its folder); it stays only in the task's history
		if writeOutside(d, home) {
			t.denialEvent(task, a, d)
			continue
		}
		// the requests for this denial; by default the tool request (Enable Shell, WebFetch...)
		reqs := []prompt.Request{{Prefix: "", Kind: store.AccessTool}}
		if d.Tool == "Bash" {
			cmd := d.Command // the whole command; Detail is cut to 120 characters
			if cmd == "" {
				cmd = d.Detail
			}
			// `rm` on files created by the agent itself: HobStack deletes them, without a card (a Block rule stays Block)
			if task != nil {
				if targets, ok := rmTargets(cmd); ok && !blockedCommand(cmd, rules) {
					if abs, err := t.ownTargets(a, home, targets); err == nil && len(abs) > 0 {
						t.deleteOwn(task, a, home, abs)
						continue
					}
				}
			}
			if hasShell {
				// agent with shell: the rules decide (block = no request, ask = request on prefix)
				mode, pfx := prompt.MatchCommand(cmd, rules)
				if mode != store.CmdBlock && mode != store.CmdAsk {
					// claude refused although the deciding rule is Allow (or missing): we look for the deny that applied
					mode, pfx = prompt.DenyingRule(cmd, rules)
				}
				if mode == store.CmdBlock {
					t.denialEvent(task, a, d)
					continue
				}
				if mode == store.CmdAsk {
					reqs = []prompt.Request{{Prefix: pfx, Kind: store.AccessAsk}}
				} else if !prompt.AlwaysDeniedBash(cmd, a.Tools, rules) {
					// no rule refused it: Claude Code itself could not verify the command (e.g. `rm` together with
					// `bash -c` / `$(...)`) and in dontAsk mode that is a denial. The user has nothing to approve.
					t.denialEvent(task, a, d)
					if task == nil && !unverified {
						t.note(ar.projectID, a.ID, unverifiedNote, true)
					}
					unverified = true
					continue
				}
			} else {
				// agent without shell: one request per missing prefix
				var blocked bool
				reqs, blocked = prompt.NoShellRequests(cmd, a.Tools, rules, granted)
				if len(reqs) == 0 {
					if blocked {
						t.denialEvent(task, a, d)
					}
					continue
				}
			}
		}
		// a package install inside a long command: the card shows the install itself, not the first 120
		// characters of the command (where the install may not appear), so Needs you offers "Allow package installs"
		if d.Tool == "Bash" && len(reqs) == 1 && reqs[0].Kind == store.AccessTool {
			if pkg := prompt.PackageCommand(firstNonEmpty(d.Command, d.Detail)); pkg != "" {
				d.Detail = shortDetail(pkg)
			}
		}
		added := false
		if sk := SkillOfDenial(d.Tool, d.Detail); sk != "" {
			d.Detail = SkillDetail(sk) // one card per skill (store merges Skill by detail)
		}
		for _, r := range reqs {
			key := d.Tool + "|" + r.Kind + "|" + r.Prefix
			if d.Tool == "Skill" {
				key += "|" + d.Detail
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			var rerr error
			if r.Kind == store.AccessCommand {
				rerr = t.st.RecordCommandRequest(ar.projectID, a.ID, tid, d.Detail, r.Prefix)
			} else {
				rerr = t.st.RecordAccessDenial(ar.projectID, a.ID, tid, d.Tool, d.Detail, r.Prefix)
			}
			if rerr != nil {
				log.Printf("agent %d: access denial: %v", a.ID, rerr)
				continue
			}
			added = true
		}
		if added {
			recorded = true
			t.denialEvent(task, a, d)
		}
	}
	if recorded {
		t.emit(ar.projectID, "access", map[string]any{"agentId": a.ID})
	}
	return unverified
}

// unverifiedNote: what the agent is told when Claude Code refused a command it could not verify.
const unverifiedNote = "Claude Code refused this command because it could not verify it (for example `rm` in the same command as " +
	"`bash -c` or `$(...)`); no HobStack rule blocked it and there is nothing to approve. Run it again as separate, simple " +
	"commands, or put the complex part in a script file in your folder and run that script, then continue."

const unverifiedRequeueText = "Claude Code refused a command it could not verify; back in the queue with a note to split it"

// maxUnverifiedRequeues: how many times a task goes back to the queue for such refusals (anti-loop).
const maxUnverifiedRequeues = 2

// unverifiedRequeues counts the task's requeues for commands Claude Code could not verify.
func (t *Team) unverifiedRequeues(taskID int64) (int, error) {
	evs, err := t.st.ListTaskEvents(taskID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range evs {
		if e.Kind == "requeued" && e.Text == unverifiedRequeueText {
			n++
		}
	}
	return n, nil
}

// blockedCommand: the deciding rule for the command is Block (then not even its own files are deleted automatically).
func blockedCommand(cmd string, rules []store.CommandRule) bool {
	mode, _ := prompt.MatchCommand(cmd, rules)
	if mode != store.CmdBlock && mode != store.CmdAsk {
		mode, _ = prompt.DenyingRule(cmd, rules)
	}
	return mode == store.CmdBlock
}

// writeOutside: the denial is a write (Edit / Write...) on an absolute path outside the
// home folder. Detail is the path, possibly shortened with "..."; the folder prefix stays.
func writeOutside(d runner.Denial, home string) bool {
	if home == "" || !slices.Contains([]string{"Edit", "Write", "MultiEdit", "NotebookEdit"}, d.Tool) {
		return false
	}
	path := strings.TrimSuffix(d.Detail, "...")
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// denialEvent adds the denial to the task's history (if the denial was on a task).
func (t *Team) denialEvent(task *store.Task, a store.Agent, d runner.Denial) {
	if task == nil {
		return
	}
	text := fmt.Sprintf("%s was denied %s", a.Name, d.Tool)
	if d.Detail != "" {
		text += ": " + d.Detail
	}
	t.taskEvent(*task, "denied", a.Name, text)
}

// recordChanges saves the run's file changes and commands on the task
// (for any status). Paths become relative to the agent's folder when they are in
// it. Errors are logged. Runs under t.work, so it takes no locks.
func (t *Team) recordChanges(ar activeRun, a store.Agent, o runner.Outcome) {
	if ar.taskID == 0 || (len(o.Changes) == 0 && len(o.Commands) == 0) {
		return
	}
	task, err := t.st.GetTask(ar.taskID)
	if err != nil {
		log.Printf("agent %d: task changes: %v", a.ID, err)
		return
	}
	p, err := t.st.GetProject(ar.projectID)
	if err != nil {
		log.Printf("agent %d: task changes: %v", a.ID, err)
		return
	}
	homeFolder := store.HomeFolder(a, p.Folders)
	home := homeFolder.Path
	// with several folders, the relative path gets the folder name as a prefix (otherwise it is ambiguous)
	prefix := ""
	if len(p.Folders) > 1 {
		prefix = homeFolder.Name
		if prefix == "" {
			prefix = store.FolderName(homeFolder.Path)
		}
		prefix += "/"
	}

	now := time.Now()
	var cs []store.TaskChange
	for _, c := range o.Changes {
		path := c.Path
		if home != "" {
			if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				path = rel
				if prefix != "" {
					path = prefix + filepath.ToSlash(rel)
				}
			}
		}
		var hunks []store.Hunk
		for _, h := range c.Patch {
			hunks = append(hunks, store.Hunk{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines, Lines: h.Lines})
		}
		cs = append(cs, store.TaskChange{TaskID: task.ID, RunID: o.RunID, AgentID: &a.ID, AgentName: a.Name, At: now,
			Kind: c.Kind, Tool: c.Tool, Path: path, Patch: hunks, Truncated: c.Truncated})
	}
	for _, cmd := range o.Commands {
		cs = append(cs, store.TaskChange{TaskID: task.ID, RunID: o.RunID, AgentID: &a.ID, AgentName: a.Name, At: now,
			Kind: "command", Tool: "Bash", Command: cmd.Text, OK: cmd.OK})
	}
	if err := t.st.AddTaskChanges(cs); err != nil {
		log.Printf("agent %d: task changes: %v", a.ID, err)
		return
	}
	t.emit(ar.projectID, "task", task)
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// shortDetail cuts a card's detail to 120 characters, like the runner does for denials.
func shortDetail(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "..."
	}
	return s
}
