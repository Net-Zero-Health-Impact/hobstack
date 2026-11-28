package team

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// sessionFor alege sesiunea Claude pe care o reia un run. onTask = sesiunea apartine task-ului,
// deci rezultatul run-ului se salveaza in task_sessions, nu pe agent.
//
// Reguli:
//  1. run fara task sau proiect fara "sesiune noua pe task": sesiunea agentului (ca inainte);
//  2. agentul are deja o sesiune pe task: o reia;
//  3. task inceput inainte de setare (are run-uri terminate) si nimeni n-are inca sesiune pe el:
//     sesiunea agentului, o singura data (contextul de pana acum nu se pierde), cu --fork-session
//     in startRunOpts, ca task-ul sa primeasca alt id si sa nu continue in conversatia de chat;
//  4. altfel sesiune noua. Un agent nu reia niciodata sesiunea altui agent (predarea intre etape).
func (t *Team) sessionFor(p store.Project, a store.Agent, taskID int64, hash string) (sessionID, sessionHash string, onTask bool, err error) {
	if taskID == 0 || !p.TaskSessions {
		return a.SessionID, a.PromptHash, false, nil
	}
	sessionID, sessionHash, err = t.st.TaskSession(taskID, a.ID)
	if err != nil || sessionID != "" {
		return sessionID, sessionHash, true, err
	}
	started, err := t.taskStarted(taskID)
	if err != nil {
		return "", "", true, err
	}
	if started {
		taken, err := t.st.TaskHasSessions(taskID)
		if err != nil {
			return "", "", true, err
		}
		if !taken {
			return a.SessionID, a.PromptHash, true, nil
		}
	}
	return "", "", true, nil
}

// taskStarted: task-ul are deja run-uri terminate (a fost lucrat macar o data).
func (t *Team) taskStarted(taskID int64) (bool, error) {
	return t.st.TaskHasFinishedRuns(taskID)
}

// waitsForTask: nota legata de un task pe care agentul inca il are de lucrat (Queued / In progress la el).
// Cu sesiune noua pe task, o astfel de nota ramane nelivrata pana la run-ul acelui task.
func waitsForTask(m store.Message, tasks []store.Task, agentID int64) bool {
	if m.TaskID == nil {
		return false
	}
	i := slices.IndexFunc(tasks, func(x store.Task) bool { return x.ID == *m.TaskID })
	return i >= 0 && tasks[i].AssigneeID == agentID &&
		(tasks[i].Status == store.StatusQueued || tasks[i].Status == store.StatusInProgress)
}

// chatNotes: notele pentru un run fara task (pe sesiunea agentului) cand proiectul are sesiune pe task:
// cele fara task si cele al caror task nu mai asteapta agentul (terminat, sters, dat altcuiva),
// ca sa nu ramana nelivrate la nesfarsit.
func chatNotes(msgs []store.Message, tasks []store.Task, agentID int64) []store.Message {
	return slices.DeleteFunc(slices.Clone(msgs), func(m store.Message) bool { return waitsForTask(m, tasks, agentID) })
}

// notesOf: notele legate de task-ul dat (intra in tura run-ului pe el).
func notesOf(msgs []store.Message, taskID int64) []store.Message {
	return slices.DeleteFunc(slices.Clone(msgs), func(m store.Message) bool { return m.TaskID == nil || *m.TaskID != taskID })
}

// Limitele contextului dintr-o sesiune noua.
const (
	priorMax   = 3 // task-uri in blocul "Earlier work in this thread"
	parentsMax = 3 // parinti in tura unui lider
)

// priorWork: munca precedenta pentru un run pe task care porneste fara sesiune de reluat.
// Task-ul deja lucrat primeste propria incercare (raport si fisiere; feedback-ul il scrie TaskTurn),
// oricum ar fi setarea (sesiunea agentului se poate goli si la pragul de context). Doar cu sesiune
// noua pe task (fresh): cererea din chat care a pornit task-ul, iar pentru un task nelucrat inca
// task-urile Done din firul lui, cele mai recente primele, apoi parintele. Gol = nimic de aratat.
func (t *Team) priorWork(task store.Task, fresh bool) (string, error) {
	var blocks []string
	if fresh {
		req, err := t.chatRequest(task.ID)
		if err != nil {
			return "", err
		}
		if req = prompt.ClipText(req, prompt.PriorTextMax); req != "" {
			blocks = append(blocks, "Requested in chat:\n"+req)
		}
	}
	work, err := t.priorTasks(task, fresh)
	if err != nil {
		return "", err
	}
	if work != "" {
		blocks = append(blocks, work)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// chatRequest: mesajul utilizatorului din chat care a pornit task-ul (pasul "requested"); "" = altfel.
func (t *Team) chatRequest(taskID int64) (string, error) {
	events, err := t.st.ListTaskEvents(taskID)
	if err != nil {
		return "", err
	}
	for _, e := range events {
		if e.Kind == "requested" {
			return e.Body, nil
		}
	}
	return "", nil
}

// priorTasks: propria incercare pe un task deja lucrat; altfel (doar cu fresh) firul si parintele.
func (t *Team) priorTasks(task store.Task, fresh bool) (string, error) {
	started, err := t.taskStarted(task.ID)
	if err != nil {
		return "", err
	}
	if started {
		own := prompt.PriorTask{Ref: task.Ref(), Title: task.Title, Result: task.Result}
		if own.Files, err = t.changedPaths(task.ID); err != nil {
			return "", err
		}
		if strings.TrimSpace(own.Result) == "" && len(own.Files) == 0 {
			return "", nil
		}
		return prompt.PriorBlock("Earlier attempt on this task:", []prompt.PriorTask{own}), nil
	}
	if !fresh {
		return "", nil
	}
	if task.ThreadID == nil && task.ParentTaskID == nil {
		return "", nil
	}
	tasks, err := t.st.ListTasks(task.ProjectID)
	if err != nil {
		return "", err
	}
	var parent *store.Task
	if task.ParentTaskID != nil {
		if i := slices.IndexFunc(tasks, func(x store.Task) bool { return x.ID == *task.ParentTaskID }); i >= 0 {
			parent = &tasks[i]
		}
	}
	limit := priorMax
	if parent != nil {
		limit-- // parintele are locul lui
	}
	var done []store.Task
	if th := task.ThreadID; th != nil {
		for _, x := range tasks {
			if x.ID != task.ID && x.Status == store.StatusDone && (x.ID == *th || x.ThreadID != nil && *x.ThreadID == *th) &&
				(parent == nil || x.ID != parent.ID) {
				done = append(done, x)
			}
		}
	}
	// cele mai recente primele (UpdatedAt = momentul trecerii in Done)
	slices.SortStableFunc(done, func(a, b store.Task) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return int(b.ID - a.ID)
	})
	var items []prompt.PriorTask
	for _, x := range done[:min(len(done), limit)] {
		files, err := t.changedPaths(x.ID)
		if err != nil {
			return "", err
		}
		items = append(items, prompt.PriorTask{Ref: x.Ref(), Title: x.Title, Result: x.Result, Files: files})
	}
	if parent != nil {
		items = append(items, prompt.PriorTask{Ref: parent.Ref(), Title: parent.Title, Description: parent.Description})
	}
	return prompt.PriorBlock("Earlier work in this thread:", items), nil
}

// changedPaths: caile distincte modificate pe task, in ordinea primei modificari (fara comenzi).
func (t *Team) changedPaths(taskID int64) ([]string, error) {
	changes, err := t.st.ListTaskChanges(taskID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range changes {
		if c.Kind != "command" && c.Path != "" && !slices.Contains(out, c.Path) {
			out = append(out, c.Path)
		}
	}
	return out, nil
}

var taskRefRe = regexp.MustCompile(`\bT-(\d+)\b`)

// parentBlocks: pentru tura fara task a unui lider, task-urile parinte ale sub-task-urilor pomenite
// in note (T-N), doar cele create de agent sau asignate lui (max parentsMax): titlul, descrierea si sub-task-urile.
func (t *Team) parentBlocks(projectID, agentID int64, notes []store.Message) (string, error) {
	var nums []int
	for _, m := range notes {
		for _, g := range taskRefRe.FindAllStringSubmatch(m.Text, -1) {
			if n, err := strconv.Atoi(g[1]); err == nil && !slices.Contains(nums, n) {
				nums = append(nums, n)
			}
		}
	}
	if len(nums) == 0 {
		return "", nil
	}
	tasks, err := t.st.ListTasks(projectID)
	if err != nil {
		return "", err
	}
	byNumber := map[int]store.Task{}
	byTaskID := map[int64]store.Task{}
	for _, x := range tasks {
		byNumber[x.Number] = x
		byTaskID[x.ID] = x
	}
	var parents []store.Task
	for _, n := range nums {
		sub, ok := byNumber[n]
		if !ok || sub.ParentTaskID == nil {
			continue
		}
		par, ok := byTaskID[*sub.ParentTaskID]
		mine := par.AssigneeID == agentID || par.CreatorID != nil && *par.CreatorID == agentID
		if !ok || !mine || slices.ContainsFunc(parents, func(x store.Task) bool { return x.ID == par.ID }) {
			continue
		}
		parents = append(parents, par)
		if len(parents) == parentsMax {
			break
		}
	}
	if len(parents) == 0 {
		return "", nil
	}
	agents, err := t.st.ListAgents(projectID)
	if err != nil {
		return "", err
	}
	byID := map[int64]store.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
	}
	var blocks []string
	for _, par := range parents {
		b := "Parent task " + par.Ref() + ": " + par.Title
		if d := prompt.ClipText(par.Description, prompt.PriorTextMax); d != "" {
			b += "\n" + d
		}
		if subs := subtaskLines(par.ID, tasks, byID); len(subs) > 0 {
			b += "\nSubtasks:\n- " + strings.Join(subs, "\n- ")
		}
		blocks = append(blocks, b)
	}
	return strings.Join(blocks, "\n\n"), nil
}

// handoverRun porneste predarea: un run fara task pe sesiunea agentului, cu tura prompt.HandoverTurn.
// Notele nelivrate raman pentru run-ul urmator (sesiunea noua). Fara sesiune n-are ce preda: se goleste
// direct si nu porneste nimic (apelantul verifica isActive). Se apeleaza cu t.work blocat.
func (t *Team) handoverRun(p store.Project, a store.Agent, agents []store.Agent) error {
	if a.SessionID == "" {
		if err := t.st.ClearAgentSession(a.ID); err != nil {
			return err
		}
		t.emit(p.ID, "agent", map[string]int64{"id": a.ID})
		return nil
	}
	tasks, err := t.st.ListTasks(p.ID)
	if err != nil {
		return err
	}
	turn := prompt.HandoverTurn(t.turnContext(a, agents, tasks, 0, p.Folders), "")
	return t.startRunOpts(p, a, agents, runOpts{Turn: turn, Handover: true})
}

// handoverDone incheie run-ul de predare, oricum s-ar fi terminat (done, failed, stopped): sesiunea
// agentului se goleste (istoricul din chat ramane) si chat-ul primeste nota cu contextul de la prag.
// Contextul run-ului de predare nu se salveaza si nu marcheaza din nou predarea.
func (t *Team) handoverDone(ar activeRun, agentID int64, o runner.Outcome) error {
	a, err := t.st.GetAgent(agentID)
	if err != nil {
		return err
	}
	tokens := a.ContextTokens // contextul care a trecut pragul
	if tokens == 0 {
		tokens = o.ContextTokens
	}
	if err := t.agentReply(ar, a, o); err != nil {
		return err
	}
	if err := t.st.ClearAgentSession(agentID); err != nil {
		return err
	}
	if o.Status == store.RunFailed && !runner.IsAuthError(o.Error) {
		t.note(ar.projectID, a.ID, "Run failed: "+o.Error, true)
	}
	if ar.userStop && o.Status == store.RunStopped {
		t.note(ar.projectID, a.ID, stoppedText(nil), true)
	}
	cleared := fmt.Sprintf("Session cleared at %s tokens to save tokens; lessons saved to memory.", short(tokens))
	if o.Status != store.RunDone {
		cleared = fmt.Sprintf("Session cleared at %s tokens to save tokens.", short(tokens)) // predarea n-a ajuns la capat
	}
	if err := t.note(ar.projectID, a.ID, cleared, true); err != nil {
		return err
	}
	if o.Status == store.RunFailed && runner.IsAuthError(o.Error) {
		return t.authFailed(ar, a, o.Error)
	}
	return nil // finish face Kick: notele ramase pornesc pe sesiunea noua
}

// short scrie tokenii scurt in nota din chat: 214K, 1M.
func short(tokens int64) string { return prompt.ShortTokens(tokens) }
