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

// runOpts: ce fel de run porneste startRunOpts.
type runOpts struct {
	TaskID int64                 // 0 = run fara task (chat, notificari)
	Turn   string                // tura (mesajul -p)
	Card   *store.BrainstormCard // != nil = run de brainstorming pentru card (fara task)
	// Handover = run de predare (fara task, pe sesiunea agentului): la final sesiunea se goleste
	Handover bool
	// Asks: textele mesajelor utilizatorului din tura; un "/<skill>" la inceput cere incarcarea skill-ului
	Asks []string
}

// startRunOpts porneste un run pentru agent (TaskID 0 = run fara task: chat, notificari). Se apeleaza cu t.work blocat.
func (t *Team) startRunOpts(p store.Project, a store.Agent, agents []store.Agent, o runOpts) error {
	taskID, turn, card := o.TaskID, o.Turn, o.Card
	home := store.HomeFolder(a, p.Folders)
	if info, err := os.Stat(home.Path); err != nil || !info.IsDir() {
		return fmt.Errorf("the folder %s (%s) does not exist", home.Name, home.Path)
	}

	// contul Claude al proiectului; fail closed: un proiect cu cont nu ruleaza pe cel implicit
	acct, err := t.st.ProjectAccount(p.ID)
	if err != nil {
		return fmt.Errorf("Claude account: %w", err)
	}
	var env []string
	var accountID int64
	if acct != nil {
		env, accountID = acct.Env(), acct.ID
	}

	// celelalte foldere ale proiectului: agentul le poate citi (scrie doar in al lui)
	var extraArgs []string
	for _, f := range p.Folders {
		if f.ID == home.ID {
			continue
		}
		// un folder sters de pe disc nu trebuie sa strice run-ul
		if info, err := os.Stat(f.Path); err == nil && info.IsDir() {
			extraArgs = append(extraArgs, "--add-dir", f.Path)
		}
	}
	// fisierele proiectului: agentul are voie sa citeasca folderul si le vede in tura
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

	// fisierele de pe task-uri (ale utilizatorului si livrabilele): orice run le poate citi,
	// si chat-ul / notificarile, unde ajunge nota "The user attached ..." cu caile lor
	if t.filesRoot != "" {
		dir := config.ProjectTaskFilesDir(t.filesRoot, p.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
	}
	// brainstorming: atasamentele subiectelor stau in folderul de date al proiectului
	if card != nil && t.filesRoot != "" {
		dir := config.ProjectBrainstormDir(t.filesRoot, p.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		extraArgs = append(extraArgs, "--add-dir", dir)
	}

	// Library: pluginul proiectului (skill-uri, scripturi) si serverele MCP instalate.
	// Liniile merg in tura, nu in system prompt: hash-ul sesiunii nu se schimba.
	var libBuild library.Build
	if t.lib != nil {
		if b, err := t.lib.Build(p.ID); err != nil {
			log.Printf("library build for project %d: %v", p.ID, err) // run-ul merge si fara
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
	// memoria proiectului: tot in tura; brainstorming-ul o vede, dar n-are tool-urile ei
	if idx := t.memoryTurn(p.ID, card == nil, a.Name); idx != "" {
		turn += "\n\n" + idx
	}

	// run fara task (chat, notificari, comentarii): doar citire; modificarile se fac pe task (start_task / create_task).
	// Doar permisiunile se schimba: system prompt-ul ramane acelasi, ca sesiunea sa continue intre chat si task.
	runTools := a.Tools
	if taskID == 0 {
		runTools = prompt.ReadOnlyTools(a.Tools)
		// brainstorming-ul nu porneste task-uri: tura lui spune deja ce are voie
		if card == nil {
			turn += "\n\n" + prompt.ReadOnlyTurn
		}
	}

	linkedProjects, err := t.st.LinkedProjects(p.ID)
	if err != nil {
		return err
	}
	hasLinks := len(linkedProjects) > 0 // proiectul are legaturi: agentii primesc tool-urile pentru proiecte legate

	rules, err := t.EffectiveCommandRules(p.ID)
	if err != nil {
		return err
	}
	pl := prompt.LinksFor(a, agents)
	pl.Linked = hasLinks // hasLinks e calculat mai sus din linkedProjects
	if slices.Contains(a.Tools, "shell") {
		pl.BlockedCommands = prompt.BlockedPrefixes(rules)
	}
	system := prompt.System(p, a, pl)
	// Claude tine sesiunile pe cwd, deci un alt folder de lucru inseamna alta sesiune.
	hash := prompt.Hash(home.Path + "\n" + system)
	var sessionID, sessionHash string
	onTask := false // sesiunea e a task-ului (task_sessions), nu a agentului
	if card == nil {
		var err error
		if sessionID, sessionHash, onTask, err = t.sessionFor(p, a, taskID, hash); err != nil {
			return err
		}
	} else {
		// brainstorming: sesiune separata de chat, una per (subiect, agent); hash-ul difera de al chat-ului
		hash = prompt.Hash(home.Path + "\n" + system + "\nbrainstorm")
		var err error
		if card.Combined() {
			// combinarea porneste mereu fara sesiune (sessionID gol = fara --resume)
			sessionID, sessionHash = "", ""
		} else if sessionID, sessionHash, err = t.st.BrainstormSession(card.TopicID, a.ID); err != nil {
			return err
		}
	}
	// Claude retine system prompt-ul de la inceputul sesiunii. Daca s-a schimbat
	// (agent sau proiect editat), --resume l-ar ignora, deci pornim sesiune noua.
	resume := sessionID != "" && sessionHash == hash
	// task inceput inainte de setare: reia sesiunea de chat a agentului, dar --resume pastreaza id-ul sesiunii,
	// deci fara --fork-session task-ul si chat-ul ar scrie in aceeasi conversatie
	fork := resume && onTask && sessionID == a.SessionID
	// run pe task fara sesiune de reluat: munca precedenta nu e in conversatie. Propria incercare vine
	// oricum ar fi setarea (sesiunea agentului se goleste si la pragul de context); cererea din chat,
	// firul si parintele doar cu sesiune noua pe task
	if taskID != 0 && !resume {
		if task, err := t.st.GetTask(taskID); err != nil {
			log.Printf("earlier work for task %d: %v", taskID, err)
		} else if block, err := t.priorWork(task, p.TaskSessions && onTask); err != nil {
			log.Printf("earlier work for %s: %v", task.Ref(), err) // run-ul merge si fara
		} else if block != "" {
			turn += "\n\n" + block
		}
	}
	// "/<skill>" la inceputul unui mesaj al utilizatorului: cererea explicita de incarcare. Cu sesiune noua pe
	// task, task-ul pornit din chat nu are conversatia: cererea din chat ("Requested in chat") conteaza si ea.
	asks := o.Asks
	if taskID != 0 && !resume && p.TaskSessions && onTask {
		if req, err := t.chatRequest(taskID); err == nil && req != "" {
			asks = append(asks, req)
		}
	}
	if names := requestedSkills(asks, libBuild.Skills); len(names) > 0 {
		turn += "\n\n" + library.RequestedLine(names)
	}
	// brainstorming-ul nu scrie in chat; o sesiune de task veche se inlocuieste fara nota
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
		// cardul e running pe acest run inainte ca agentul sa poata chema brainstorm_reply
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
	// plasa de siguranta pentru fisierele schimbate prin shell (cat >, sed -i, scripturi): starea git de acum,
	// comparata la final (finish). Doar pe task si doar daca run-ul poate scrie; fara repo git nu face nimic.
	var snap *gitsnap.Snapshot
	if taskID != 0 && (slices.Contains(runTools, "write") || slices.Contains(runTools, "shell")) {
		if snap, err = gitsnap.Take(home.Path); err != nil {
			log.Printf("agent %d: git snapshot: %v", a.ID, err)
			snap = nil
		}
	}
	// intr-un proiect cu etape, radacinile creeaza task-uri chiar fara copii
	isLead := roles.IsLead || (len(stages) > 0 && roles.IsRoot)
	caller := mcp.Caller{ProjectID: p.ID, AgentID: a.ID, RunID: runID, TaskID: taskID,
		IsLead: isLead, HasParent: a.ParentID != nil, IsReviewer: roles.IsReviewer, StageKind: stageKind, HasStages: len(stages) > 0, CanAddAgents: isLead || roles.IsRoot, HasLinks: hasLinks, IsRoot: roles.IsRoot, FromRequest: fromRequest, CanWrite: slices.Contains(runTools, "write")}
	if card != nil {
		// brainstorming: doar brainstorm_reply, fara rolurile din echipa
		caller = mcp.Caller{ProjectID: p.ID, AgentID: a.ID, RunID: runID, BrainstormCardID: card.ID}
	}
	t.mu.Lock()
	t.tokens[token] = caller
	t.active[a.ID] = activeRun{runID: runID, projectID: p.ID, taskID: taskID, token: token, accountID: accountID, snap: snap,
		cardID: cardID, topicID: topicID, taskSession: onTask, handover: o.Handover}
	t.mu.Unlock()

	// URL-ul MCP in linie; cu servere din Library (secrete in env/headers) config-ul merge intr-un
	// fisier 0600, ca secretele sa nu apara in lista de procese
	mcpCfg := prompt.MCPConfig(t.baseURL+"/mcp/"+token, libBuild.MCPServers)
	mcpFile := false
	if t.lib != nil && len(libBuild.MCPServers) > 0 {
		if path, err := t.lib.WriteMCPConfig(runID, mcpCfg); err != nil {
			log.Printf("library mcp config for run %s: %v", runID, err)
			libBuild.MCPServers, libBuild.Allow = nil, nil // fara servere decat sa le pun in linia de comanda
			mcpCfg = prompt.MCPConfig(t.baseURL+"/mcp/"+token, nil)
		} else {
			mcpCfg, mcpFile = path, true
		}
	}

	// grant-urile din "Needs you": ale task-ului run-ului (nu se consuma); un run fara task primeste
	// grant-urile de chat (task_id NULL, sterse la New chat)
	granted, err := t.st.CommandGrants(a.ID, taskID)
	if err != nil {
		log.Printf("agent %d: command grants: %v", a.ID, err)
		granted = nil
	}
	cmdDeny := prompt.DenyPrefixes(rules, granted)

	runAgent := a // permisiunile run-ului; system prompt-ul de mai sus vine din tool-urile intregi
	runAgent.Tools = runTools
	runAgent.SessionID = sessionID // args pune --resume cu ea (la brainstorming, sesiunea subiectului)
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
		return err // la brainstorming, brainstormRun trece cardul pe failed
	}
	if card != nil {
		t.emit(p.ID, "brainstorm", map[string]int64{"topicId": card.TopicID})
	}
	t.emit(p.ID, "agent", map[string]int64{"id": a.ID})
	return nil
}

// writeDirs: unde scrie agentul cu tool-ul write: folderul lui si folderul cu fisierele
// proiectului (promptul howFiles ii spune ca poate salva livrabilele si acolo).
func (t *Team) writeDirs(p store.Project, a store.Agent) []string {
	dirs := []string{store.HomeFolder(a, p.Folders).Path}
	if dir := t.filesDir(p.ID); dir != "" {
		dirs = append(dirs, dir)
	}
	return dirs
}

// args construieste linia de comanda pentru claude.
func (t *Team) args(p store.Project, a store.Agent, system, turn, mcpCfg string, resume, fork bool, lb library.Build, cmdDeny, granted []string) []string {
	args := []string{
		"-p", turn,
		"--output-format", "stream-json", "--verbose",
		"--model", a.Model,
		"--append-system-prompt", system,
		// setarile globale ale utilizatorului raman; .claude/settings.json din
		// repo-ul proiectului nu se incarca (permisiunile vin doar de la noi)
		"--setting-sources", "user",
		"--settings", prompt.Settings(a.Tools, t.writeDirs(p, a), lb.Allow, cmdDeny, granted),
		// fara el, un tool nepermis blocheaza run-ul in asteptarea unei aprobari
		"--permission-mode", "dontAsk",
		"--mcp-config", mcpCfg,
		"--strict-mcp-config",
	}
	// bugetul e optional: cu abonament Claude nu platesti per run
	if p.BudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(p.BudgetUSD, 'f', 2, 64))
	}
	if resume {
		args = append(args, "--resume", a.SessionID)
		if fork {
			args = append(args, "--fork-session") // sesiune noua pornita din cea reluata
		}
	}
	return args
}

// finish e apelata de runner cand procesul claude s-a terminat.
func (t *Team) finish(agentID int64, hash string, o runner.Outcome) {
	if t.lib != nil {
		t.lib.RemoveMCPConfig(o.RunID) // fisierul cu secrete nu mai trebuie
	}
	o.Changes = t.shellChanges(agentID, o) // git, inainte de lock: poate dura
	t.attachVisuals(agentID, o)            // copiaza fisiere, tot inainte de lock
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
	t.saveUsage(ar.projectID, o.RateLimit)
	// intrebarile primite in run si ramase deschise primesc raspunsul final al run-ului (sau se inchid)
	t.settleQuestions(ar, o)
	t.emit(ar.projectID, "agent", map[string]int64{"id": agentID})
	t.Kick(ar.projectID)
}

// agentReply pune in chat raspunsul final al run-ului (daca are unul).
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

// shellChanges: o.Changes plus fisierele schimbate pe alte drumuri decat Edit / Write (gitsnap), cu
// Tool "Shell" ("Commit" pentru cele doar intrate intr-un commit facut in run). Fisierele deja inregistrate de Edit / Write raman doar cu diff-ul lor exact.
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
			tool = "Commit" // doar intrat intr-un commit facut in run
		}
		out = append(out, runner.FileChange{Tool: tool, Path: filepath.Join(dir, filepath.FromSlash(c.Path)), Kind: c.Kind, Patch: hunks, Truncated: c.Truncated})
	}
	return out
}

// saveUsage tine minte limitele contului Claude al proiectului (Stats le arata); un run care nu le-a
// raportat nu sterge ce stim deja.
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
		tokens = -1 // fara rezultat (run oprit sau esuat): nu-l mai cautam in log la pornire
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
			// sesiunea task-ului: agentul isi pastreaza sesiunea de chat
			err = t.st.SetTaskSession(ar.taskID, agentID, o.SessionID, hash)
		} else {
			err = t.st.SetSession(agentID, o.SessionID, hash)
		}
		if err != nil {
			return err
		}
	}
	// contextul agentului e al sesiunii lui de chat; un run fara context raportat nu-l sterge
	if !ar.taskSession && o.ContextTokens > 0 {
		if err := t.st.SetAgentContext(agentID, o.ContextTokens, o.ContextWindow); err != nil {
			return err
		}
	}
	// pragul proiectului: un run fara task peste el pregateste predarea (Reconcile o porneste)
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
	t.recordDenials(ar, a, o.Denials)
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
	// a apelat report_done, Stop team l-a pus inapoi in Queued, sau (in etape)
	// task-ul a trecut deja la alt agent, care lucreaza acum la el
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
	// Un sub-lider care a spart task-ul se opreste fara report_done. Task-ul
	// ramane in lucru (oricum s-ar fi terminat run-ul) pana cand toate
	// sub-task-urile ajung in Done; atunci afterDone il pune inapoi in coada.
	if len(open) > 0 {
		if o.Status == store.RunStopped {
			return nil
		}
		t.taskEvent(task, "waiting_subtasks", a.Name, "Waiting for subtasks "+strings.Join(open, ", "))
		return t.note(ar.projectID, a.ID, fmt.Sprintf("%s is waiting for its subtasks: %s.", task.Ref(), strings.Join(open, ", ")), true)
	}
	// regula: task-ul asteapta cat timp are orice intrebare deschisa pe el,
	// sau o cerere de acces a agentului (aprobarea din "Needs you" il pune inapoi in coada)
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
			return nil // ramane In progress; raspunsul il pune in coada
		}
		task.Status = store.StatusQueued
		task.Stopped = ar.userStop // oprit de utilizator: nu-l reia nimeni pana la Resume
	case store.RunFailed:
		task.Status = store.StatusReview
		task.ReviewStage = store.StageLead
		task.Result = "run failed: " + o.Error
		// in modul autonom decide radacina; un run esuat nu se accepta niciodata
		// automat: fara decident ramane la utilizator, ca azi
		boss, hasBoss := decider(task, agents, t.autonomyOf(ar.projectID))
		// nimeni nu poate decide: decide utilizatorul (blocat; cele din etape raman la "La lider")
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
		// a intrebat utilizatorul (ask_user): task-ul asteapta raspunsul, nu merge in review
		if waiting {
			if approval {
				return t.note(ar.projectID, a.ID, task.Ref()+" is waiting for your approval in Needs you.", true)
			}
			return t.note(ar.projectID, a.ID, task.Ref()+" is waiting for your answer.", true)
		}
		// run-ul a intrebat, dar utilizatorul a raspuns deja (in timpul run-ului):
		// task-ul revine in coada; raspunsul e deja un mesaj nelivrat pentru agent
		asked, err := t.st.HasQuestionForRun(o.RunID)
		if err != nil {
			return err
		}
		if asked {
			task.Status = store.StatusQueued
			break
		}
		task.Result = strings.TrimSpace(o.Result)
		// body e raportul (raspunsul final al run-ului); destinatarul il alege toReview.
		// O radacina (in afara etapelor) nu are voie la report_done: raspunsul ei e
		// raportul. Oricine altcineva s-a oprit fara sa spuna ca a terminat (de ex. a
		// intrebat ceva in text): nu se accepta automat, decide liderul sau utilizatorul.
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

// recordDenials salveaza refuzurile de permisiuni ca cereri de acces (un tool
// distinct o singura data per run) si le trece in istoricul task-ului.
// Ruleaza sub t.work, deci nu ia lock-uri.
func (t *Team) recordDenials(ar activeRun, a store.Agent, denials []runner.Denial) {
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
		// refuzate intentionat (lista fixa din settings; Task e numele vechi al lui Agent)
		if d.Tool == "Task" || prompt.AlwaysDeniedTool(d.Tool) {
			continue
		}
		// run fara task: scrierea e taiata intentionat (agentul porneste un task), nu e o cerere de acces;
		// Bash la fel, doar pentru agentii fara shell (cu shell, regulile Ask / Block decid mai jos, ca pe task)
		if ar.taskID == 0 && (slices.Contains([]string{"Edit", "Write", "MultiEdit", "NotebookEdit"}, d.Tool) || d.Tool == "Bash" && !hasShell) {
			continue
		}
		// scriere in afara folderului agentului: claude o refuza oricum si nu are ce sa aprobe
		// utilizatorul (agentul scrie doar in folderul lui); ramane doar in istoricul task-ului
		if writeOutside(d, home) {
			t.denialEvent(task, a, d)
			continue
		}
		// cererile pentru acest refuz; implicit cererea de tool (Enable Shell, WebFetch...)
		reqs := []prompt.Request{{Prefix: "", Kind: store.AccessTool}}
		if d.Tool == "Bash" {
			cmd := d.Command // comanda intreaga; Detail e scurtat la 120 de caractere
			if cmd == "" {
				cmd = d.Detail
			}
			// `rm` pe fisiere create chiar de agent: le sterge HobStack, fara card (o regula Block ramane Block)
			if task != nil {
				if targets, ok := rmTargets(cmd); ok && !blockedCommand(cmd, rules) {
					if abs, err := t.ownTargets(a, home, targets); err == nil && len(abs) > 0 {
						t.deleteOwn(task, a, home, abs)
						continue
					}
				}
			}
			if hasShell {
				// agent cu shell: regulile decid (block = fara cerere, ask = cerere pe prefix)
				mode, pfx := prompt.MatchCommand(cmd, rules)
				if mode != store.CmdBlock && mode != store.CmdAsk {
					// claude a refuzat desi regula decisiva e Allow (sau lipseste): cautam deny-ul care a lucrat
					mode, pfx = prompt.DenyingRule(cmd, rules)
				}
				if mode == store.CmdBlock {
					t.denialEvent(task, a, d)
					continue
				}
				if mode == store.CmdAsk {
					reqs = []prompt.Request{{Prefix: pfx, Kind: store.AccessAsk}}
				}
			} else {
				// agent fara shell: cate o cerere pe fiecare prefix care lipseste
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
		added := false
		if sk := SkillOfDenial(d.Tool, d.Detail); sk != "" {
			d.Detail = SkillDetail(sk) // un card per skill (store comaseaza Skill dupa detail)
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
}

// blockedCommand: regula decisiva pentru comanda e Block (atunci nici fisierele proprii nu se sterg automat).
func blockedCommand(cmd string, rules []store.CommandRule) bool {
	mode, _ := prompt.MatchCommand(cmd, rules)
	if mode != store.CmdBlock && mode != store.CmdAsk {
		mode, _ = prompt.DenyingRule(cmd, rules)
	}
	return mode == store.CmdBlock
}

// writeOutside: refuzul e o scriere (Edit / Write...) pe o cale absoluta din afara
// folderului home. Detail e calea, poate scurtata cu "..."; prefixul folderului ramane.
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

// denialEvent trece refuzul in istoricul task-ului (daca refuzul a fost pe un task).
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

// recordChanges salveaza modificarile de fisiere si comenzile run-ului pe task
// (pentru orice status). Caile devin relative la folderul agentului cand sunt in
// el. Erorile se logheaza. Ruleaza sub t.work, deci nu ia lock-uri.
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
	// cu mai multe foldere, calea relativa primeste prefixul numelui folderului (altfel e ambigua)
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
