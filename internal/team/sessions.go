package team

import "hobstack/internal/store"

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

// isChatNote: mesaj scris de utilizator in chat. Raspunsurile la ask_user (Reply) tin de task.
func isChatNote(m store.Message) bool {
	return m.Author == store.AuthorUser && !m.Reply
}
