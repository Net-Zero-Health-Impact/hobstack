// Package prompt builds everything claude receives for a run: the agent's system prompt,
// the turn message, the permissions and the MCP config. They are only pure functions,
// with no database access, so they are easy to test.
package prompt

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"hobstack/internal/store"
)

// Links describes the agent's place in the team; it goes into the system prompt.
type Links struct {
	BlockedCommands []string // the commands on Block (only agents with shell; set in team/run.go)
	BossName        string   // "" = reports to the user
	IsLead          bool
	IsReviewer      bool
	CanAddAgents    bool // leader or root: has add_agent / remove_agent
	Linked          bool // the project has links to other projects (set in team/run.go)
}

// LinksFor computes Links from the team list. It also works for a new agent
// (ID 0): then only BossName can be set.
func LinksFor(a store.Agent, team []store.Agent) Links {
	r := store.RolesOf(a, team)
	l := Links{IsLead: r.IsLead, IsReviewer: r.IsReviewer, CanAddAgents: r.IsLead || r.IsRoot}
	if a.ParentID != nil {
		if boss, ok := store.FindAgent(team, *a.ParentID); ok {
			l.BossName = boss.Name
		}
	}
	return l
}

// Member is a row of "Your direct team".
type Member struct {
	Name, Role, Responsibilities, Status, Folder string
}

// OpenTask is a task received by a leader and still in progress.
type OpenTask struct {
	Ref, Title  string
	Done, Total int // sub-tasks done / total
}

// TurnContext is the state that changes from one turn to the next.
type TurnContext struct {
	Direct    []Member   // only for leaders: the agents directly under them
	Reviewees []string   // the names of the agents they review
	OpenTasks []OpenTask // the tasks received by the leader, in progress (without the current one)
	Stage     string     // the stage line for a run on a task in a stage (custom columns)
	Stages    string     // for leaders, in a project with stages: the stages and their agents
	AgentName string     // the agent receiving the turn (the prefix of the lessons from feedback)
}

const howAsk = `If you need a decision or information that only the user can give, call mcp__team__ask_user with a clear question (and short options if it is a choice), then stop. Do not guess, and do not just end your message with a question.`

// howDenied: permissions come from HobStack; a denial reaches "Needs you" on its own.
// It does not mention ask_user: in autonomous mode the prompt must not contain it.
const howDenied = `Command and tool permissions are set in HobStack, not in Claude Code settings. If something is denied, do not ask the user to allow it and do not suggest editing settings files or changing the permission mode: the denial already appears in the user's Needs you list, and approving it wakes you up. Say in one line what was denied and why you need it, then stop; do not report that work as finished while you wait. When you are told it is now allowed, run it again.`

// howShellSimple: Claude Code refuses commands it cannot verify (e.g. `rm` in the same command as `bash -c` / `$(...)`,
// verified with claude 2.1.332), and in dontAsk mode that is a denial nobody can approve.
const howShellSimple = `Keep each Bash command simple enough to check: do not put rm in the same command as bash -c or $(...). ` +
	`Run such steps as separate commands, and put longer shell logic (functions, loops building arguments) in a script file in your folder, then run the script.`

const howAskWait = `Do not call report_done while you wait for the answer.`

// howAuto replaces howAsk / howAskWait when the project is in full autonomy mode.
const howAuto = `Full autonomy is on: the user will not answer questions. Make reasonable decisions yourself and state your assumptions in your report.`

// howAutoSteps: with Full autonomy, user_steps only for what no agent can do
const howAutoSteps = `With full autonomy, run every command and check yourself; leave user_steps only for what no agent can do (for example looking at the screen).`

const howLead = `You are a lead: you have a direct team, listed in the turn message. Break the work into small, clear, verifiable tasks ` +
	`and create them with mcp__team__create_task, only for agents on your direct team, choosing by each one's "Takes" field. ` +
	`Do not do their work yourself. When you receive results, check them (you can read the changed files) and call ` +
	`mcp__team__accept_task or mcp__team__send_back with concrete feedback. Use mcp__team__list_tasks to see the status. ` +
	`Do not use any task lists other than the mcp__team__ tools. ` +
	`When a new task continues earlier work (a fix after an audit, a follow-up of T-85), pass continues: "T-85" to ` +
	`mcp__team__create_task so it is grouped with it.`

const howAddAgents = `You can grow your team with mcp__team__add_agent: only when no current member fits part of the work, ` +
	`or when you have independent sub-tasks to run in parallel. Check your team first. A new agent starts working when you ` +
	`give it a task with mcp__team__create_task. When an agent you added has no more work, remove it with mcp__team__remove_agent.`

const howLinked = `This project is linked with other projects. Use mcp__team__list_linked_projects to see them. ` +
	`To ask one of them something, use mcp__team__ask_project; the answer arrives later as a message. ` +
	`Only ask what your own team cannot answer.`

const howLinkedLead = `To have a linked project do work for you, use mcp__team__request_project_work.`

const howLinkedRoot = `Questions from linked projects arrive as messages with a reference like Q-7: answer each with ` +
	`mcp__team__reply_to_project. Work requested by a linked project arrives as a task: when it is done, call ` +
	`mcp__team__report_done on it.`

const howSubLead = `When you receive a task from your boss, break it into subtasks for your team and stop without calling report_done. ` +
	`When the task comes back to you with all subtasks done, check the result and call mcp__team__report_done ` +
	`with the summary.`

const howLeftForUser = `If the work needs values only the user can give (a company name, a registration number, a contact ` +
	`e-mail), do not stop: use a clear placeholder, list each value in left_for_user when you call report_done, and finish. ` +
	`The user answers in the task's comments; then fill them in through a follow-up task (mcp__team__start_task with ` +
	`continues set to that task), tick them with mcp__team__tick_left_for_user and reply with mcp__team__comment_task. ` +
	`If you have a question for the user at the end, put it in decisions when you call report_done, not in the summary text. ` +
	`user_steps are only for what you could not do yourself and only a person can (a visual check, signing in to an ` +
	`account, a physical device). Run commands, tests and checks yourself and do not list them as steps or as a guide ` +
	`to try the work; say in the summary what you ran and the result.`

const howFiles = `When the task asks for a file as its result (a document, an image, an export), save it in your folder ` +
	`(or in the project files folder, with its absolute path) and list its path in files when you call report_done, ` +
	`so the user can open it from the task. Do this on every run of a recurring task too.`

// howVisuals: what can be seen (screenshots, images, SVG, PDF, exports) reaches the user through attach_files.
const howVisuals = `When you build or check something the user can look at (a screenshot from a test or a browser, an ` +
	`image, an SVG, a PDF, an export, a generated page), call attach_files with those files so the user can open and ` +
	`check them: on a task they go to the task's Files, in a chat they appear in your message. Save screenshots and ` +
	`exports in your folder, not in /tmp. On a task, images, SVGs and PDFs you create are also attached automatically ` +
	`when your run ends.`

// howEdits: changes through Edit / Write show on the task with an exact diff; those through shell only through the git safety net (gitsnap).
const howEdits = `Change files only with the Edit and Write tools, never through the shell: no cat, echo or printf ` +
	`redirected into a file, no heredocs, no sed -i, no scripts (python, php, node) that rewrite files. HobStack records ` +
	`Edit and Write changes on the task, so the user and the reviewer see the exact diff. Use the shell to run things ` +
	`(tests, builds, linters, git) and let tools that generate files (formatters, code generators, installers) write them. ` +
	`Write only inside your own folder (your working directory). Scratch files and throwaway test scripts go there too, ` +
	`for example in a folder ignored by git, and you delete them when done; never in /tmp, your home folder or HobStack's ` +
	`data folder: writes outside your folder are refused.`

const howWorker = `Work only on the task you received and do not change anything outside it. ` +
	`When you finish, call mcp__team__report_done with the requested summary. ` +
	`If something is unclear or blocked and only the user can resolve it, use mcp__team__ask_user; ` +
	`if it is a problem for your lead, call mcp__team__report_done explaining it. Do not guess.`

// howWorkerAuto is howWorker without ask_user (full autonomy mode).
const howWorkerAuto = `Work only on the task you received and do not change anything outside it. ` +
	`When you finish, call mcp__team__report_done with the requested summary. ` +
	`If something is a problem for your lead, call mcp__team__report_done explaining it.`

const howReviewer = `You check the work of the agents listed under "You review the work of" (in the turn message). When you receive a task to check, ` +
	`read the result and the changed files, then call mcp__team__review_approve if it is good, or ` +
	`mcp__team__review_reject with concrete feedback: what is wrong and what needs to change. ` +
	`Read the changed files to check the work; do not rely only on the summary.`

const howSolo = `You talk directly with the user and have no team. Answer their messages; any change to the project is done in a task you start with mcp__team__start_task.`

// ReadOnlyTurn: the line in the turn of a run without a task (chat, notifications, comments). It is in the turn, not in the system
// prompt, so the session is the same for runs with and without a task.
const ReadOnlyTurn = `This conversation is read-only: you can read and analyze, but not change files or run commands that change anything. ` +
	`If you have a shell, run commands that only check or inspect (logs, status, queues, queries, docker exec to look inside a container, tests) ` +
	`and answer from what they show; do not edit files, migrate, write data, install, commit or restart anything from here. ` +
	`When the user asks for a change, start a task (mcp__team__start_task for yourself, mcp__team__create_task for your team) ` +
	`and stop: the work continues in the task. For analysis or questions, answer here; create a task only if the user asks for one. ` +
	`If a comment on a finished task needs changes, start a follow-up task with continues set to that task.`

// System compiles the agent's system prompt. It contains only stable data:
// Claude Code records it at the session's first request and resends it
// unchanged at --resume. The state that changes (team, tasks) goes in the
// turn message.
func System(p store.Project, a store.Agent, l Links) string {
	var b strings.Builder
	isRoot := l.BossName == ""

	role := a.Role
	if role == "" {
		role = "agent"
	}
	reports := "You report to the user."
	if !isRoot {
		reports = fmt.Sprintf("You report to %s.", l.BossName)
	}
	section(&b, "Role", fmt.Sprintf("You are %s, %s, in the project %s. %s", a.Name, role, p.Name, reports))
	section(&b, "Background", a.Background)
	section(&b, "Instructions", a.Instructions)

	done := strings.TrimSpace(a.DoneDef)
	if isRoot {
		text := "When the goal is reached, write the user a summary."
		if done != "" {
			text += " The summary includes: " + done
		}
		section(&b, "When you finish", text)
	} else {
		text := "Call mcp__team__report_done with a summary of the work."
		if done != "" {
			text = "Call mcp__team__report_done with: " + done
		}
		section(&b, "When you finish a task", text)
	}

	var proj []string
	if g := strings.TrimSpace(p.Goal); g != "" {
		proj = append(proj, "Goal: "+g)
	}
	// with several folders, the agent learns where it works and what it can only read
	if len(p.Folders) > 1 {
		home := store.HomeFolder(a, p.Folders)
		lines := []string{"Folders:"}
		for _, f := range p.Folders {
			access := "read only"
			if f.ID == home.ID {
				access = "your folder"
			}
			lines = append(lines, fmt.Sprintf("- %s: %s (%s)", f.Name, f.Path, access))
		}
		proj = append(proj, strings.Join(lines, "\n"))
	}
	if c := strings.TrimSpace(p.Context); c != "" {
		proj = append(proj, "Shared context:\n"+c)
	}
	for _, f := range p.Folders {
		if c := strings.TrimSpace(f.Context); c != "" {
			proj = append(proj, "Context for "+f.Name+":\n"+c)
		}
	}
	section(&b, "Project", strings.Join(proj, "\n\n"))

	// "How you work" is composed of the blocks that apply to the agent
	var how []string
	if l.IsLead {
		how = append(how, howLead)
		if !isRoot {
			how = append(how, howSubLead, howLeftForUser, howFiles)
		}
	} else if !isRoot {
		if p.Autonomy {
			how = append(how, howWorkerAuto)
		} else {
			how = append(how, howWorker)
		}
		how = append(how, howLeftForUser, howFiles)
	}
	if l.CanAddAgents {
		how = append(how, howAddAgents)
	}
	if l.Linked {
		how = append(how, howLinked)
		if l.CanAddAgents {
			how = append(how, howLinkedLead)
		}
		if isRoot {
			how = append(how, howLinkedRoot)
		}
	}
	if l.IsReviewer {
		how = append(how, howReviewer)
	}
	if isRoot && !l.IsLead && !l.IsReviewer {
		how = append(how, howSolo)
	}
	switch {
	case p.Autonomy:
		// agents do not ask questions: they decide on their own and state their assumptions
		how = append(how, howAuto)
		if slices.Contains(how, howLeftForUser) {
			how = append(how, howAutoSteps)
		}
	case isRoot:
		how = append(how, howAsk)
	default:
		how = append(how, howAsk, howAskWait)
	}
	if slices.Contains(a.Tools, "write") {
		how = append(how, howEdits)
	}
	if slices.Contains(a.Tools, "shell") {
		how = append(how, howShellSimple)
	}
	how = append(how, howMemory, howVisuals, howDenied)
	if len(l.BlockedCommands) > 0 {
		how = append(how, "These commands are blocked in this project; do not try them: "+strings.Join(l.BlockedCommands, ", ")+".")
	}
	section(&b, "How you work", strings.Join(how, "\n\n"))
	return strings.TrimSpace(b.String())
}

// section writes "# Title\ncontent"; empty sections are omitted.
func section(b *strings.Builder, title, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	fmt.Fprintf(b, "# %s\n%s\n\n", title, body)
}

// Hash identifies a system prompt; if it changes, we start a new session.
func Hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Team formats a leader's direct team for the turn message.
func Team(members []Member) string {
	if len(members) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Your direct team:")
	for _, m := range members {
		b.WriteString("\n- " + m.Name)
		var parts []string
		for _, p := range []string{m.Role, m.Status} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if m.Folder != "" {
			parts = append(parts, "folder: "+m.Folder)
		}
		if len(parts) > 0 {
			b.WriteString(": " + strings.Join(parts, ", "))
		}
		if m.Responsibilities != "" {
			b.WriteString("\n  Takes: " + m.Responsibilities)
		}
	}
	return b.String()
}

// Context gathers the part of the turn message that depends on the agent's place in the team.
func Context(c TurnContext) string {
	var parts []string
	if c.Stage != "" {
		parts = append(parts, c.Stage)
	}
	if t := Team(c.Direct); t != "" {
		parts = append(parts, t)
	}
	if c.Stages != "" {
		parts = append(parts, c.Stages)
	}
	if len(c.Reviewees) > 0 {
		parts = append(parts, "You review the work of: "+strings.Join(c.Reviewees, ", "))
	}
	if len(c.OpenTasks) > 0 {
		var b strings.Builder
		b.WriteString("Your open tasks:")
		for _, o := range c.OpenTasks {
			progress := "no subtasks yet"
			if o.Total > 0 {
				progress = fmt.Sprintf("subtasks done: %d of %d", o.Done, o.Total)
			}
			fmt.Fprintf(&b, "\n- %s: %s (%s)", o.Ref, o.Title, progress)
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n\n")
}

// TaskTurn is the message an agent starts a task with.
// userFiles: the files the user put on the task and on the continued ones (the absolute path of the copy);
// the block appears only when they exist, with at most maxFiles rows.
func TaskTurn(c TurnContext, t store.Task, subtasks, notes []string, userFiles []FileRef) string {
	var parts []string
	if ctx := Context(c); ctx != "" {
		parts = append(parts, ctx)
	}
	task := fmt.Sprintf("Task %s: %s", t.Ref(), t.Title)
	if d := strings.TrimSpace(t.Description); d != "" {
		task += "\n" + d
	}
	parts = append(parts, task)
	if len(userFiles) > 0 {
		var b strings.Builder
		b.WriteString("Files from the user (read them with Read):")
		for i, f := range userFiles {
			if i == maxFiles { // as for FilesBlock: the caller puts the newest files first
				fmt.Fprintf(&b, "\n- ... and %d more files", len(userFiles)-maxFiles)
				break
			}
			fmt.Fprintf(&b, "\n- %s (%s)", f.Path, f.Name)
		}
		parts = append(parts, b.String())
	}
	if len(subtasks) > 0 {
		parts = append(parts, bullets("Subtasks already created for this task (do not create them again):", subtasks))
	}
	if f := strings.TrimSpace(t.Feedback); f != "" {
		fb := "Feedback on the previous attempt:\n" + f
		if c.AgentName != "" {
			fb += "\n\nWhen you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), " +
				"save it with mcp__team__remember under " + LessonsPrefix(c.AgentName) + "<topic>."
		}
		parts = append(parts, fb)
	}
	if len(notes) > 0 {
		parts = append(parts, bullets("Notifications:", notes))
	}
	return strings.Join(parts, "\n\n")
}

// NotifyTurn wakes an agent without a task, with everything gathered since its last run.
// parents: the ready-made block with the parent tasks of the sub-tasks in the notifications (empty = none).
func NotifyTurn(c TurnContext, notes []string, parents string) string {
	parts := []string{}
	if ctx := Context(c); ctx != "" {
		parts = append(parts, ctx)
	}
	if p := strings.TrimSpace(parents); p != "" {
		parts = append(parts, p)
	}
	parts = append(parts, bullets("Notifications:", notes))
	return strings.Join(parts, "\n\n")
}

// handoverText: the handover turn, when the agent's session has passed the project's threshold.
const handoverText = "Your session is being cleared to save tokens. Save with mcp__team__remember what you will need later and is not already in the project memory: lessons from feedback, the user's preferences, your plan for open work. Use expires_in_days for anything temporary. Do not start other work. Reply with one line when done."

// HandoverTurn is the turn of the handover run (no task, no notifications): the agent saves to memory
// what it still needs, then the session is cleared. memory: extra hints about memory (empty = none).
// The context (team, open tasks) comes after the instruction, so the agent can write its plan.
func HandoverTurn(c TurnContext, memory string) string {
	parts := []string{handoverText}
	if ctx := Context(c); ctx != "" {
		parts = append(parts, ctx)
	}
	if m := strings.TrimSpace(memory); m != "" {
		parts = append(parts, m)
	}
	return strings.Join(parts, "\n\n")
}

// ShortTokens writes a short token count: 950, 214K, 1M, 1.5M.
func ShortTokens(n int64) string {
	switch {
	case n >= 999_500: // 999.5K would round to 1000K
		s := fmt.Sprintf("%.1f", float64(n)/1e6)
		return strings.TrimSuffix(s, ".0") + "M"
	case n >= 1000:
		return fmt.Sprintf("%dK", (n+500)/1000)
	}
	return fmt.Sprint(n)
}

// Limits of the block with the previous work (PriorBlock).
const (
	PriorTextMax  = 1500 // a task's report / description, in characters
	priorFilesMax = 10   // files per task
	priorBlockMax = 6000 // the whole block
)

// PriorTask is a task from the previous work shown in a new session.
// MoreFiles: files already removed by the caller, gathered into "N more files".
type PriorTask struct {
	Ref, Title, Description, Result string
	Files                           []string
	MoreFiles                       int
}

// ClipText cuts s to max characters and adds "..." if it cut.
func ClipText(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}

// PriorBlock describes the previous work: the title, then each task with its description, report and files.
// Over priorBlockMax the last tasks are dropped; empty without items.
func PriorBlock(title string, items []PriorTask) string {
	if len(items) == 0 {
		return ""
	}
	var parts []string
	for _, it := range items {
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s", it.Ref, it.Title)
		if d := ClipText(it.Description, PriorTextMax); d != "" {
			b.WriteString("\n" + d)
		}
		if r := ClipText(it.Result, PriorTextMax); r != "" {
			b.WriteString("\nReport:\n" + r)
		}
		more := it.MoreFiles
		if len(it.Files) > 0 || more > 0 {
			b.WriteString("\nFiles changed:")
			for i, f := range it.Files {
				if i == priorFilesMax {
					more += len(it.Files) - priorFilesMax
					break
				}
				b.WriteString("\n- " + f)
			}
			if more > 0 {
				fmt.Fprintf(&b, "\n- %d more files", more)
			}
		}
		parts = append(parts, b.String())
	}
	// the last tasks go first; the first stays, cut if it still does not fit
	block := func() string { return title + "\n" + strings.Join(parts, "\n\n") }
	out := block()
	for len(out) > priorBlockMax && len(parts) > 1 {
		parts = parts[:len(parts)-1]
		out = block()
	}
	if len(out) > priorBlockMax {
		cut := priorBlockMax - len("...")
		for cut > 0 && !utf8.RuneStart(out[cut]) { // we do not cut in the middle of a letter
			cut--
		}
		out = out[:cut] + "..."
	}
	return out
}

func bullets(title string, items []string) string {
	var b strings.Builder
	b.WriteString(title)
	for _, it := range items {
		b.WriteString("\n- " + strings.TrimSpace(it))
	}
	return b.String()
}
