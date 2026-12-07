package team

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"hobstack/internal/mcp"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// withTools sets the fixture lead's tools.
func withTools(t *testing.T, f *fixture, tools ...string) {
	t.Helper()
	f.lead.Tools = tools
	if err := f.st.UpdateAgent(f.lead); err != nil {
		t.Fatal(err)
	}
}

func quinn() mcp.AddAgentInput {
	return mcp.AddAgentInput{Name: "Quinn", Role: "QA", Instructions: "Write tests", Reason: "no one writes tests"}
}

func TestAddAgentRequestWithoutAutonomy(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	text, err := f.tm.AddAgent(f.leadCaller(), quinn())
	if err != nil || !strings.Contains(text, "Request sent to the user") {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("without approval the agent does not exist yet")
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].LeadID != f.lead.ID || reqs[0].Spec.Model != "sonnet" || strings.Join(reqs[0].Spec.Tools, ",") != "write" {
		t.Fatalf("%+v", reqs)
	}
}

func TestAddAgentDirectWithAutonomy(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write", "git")
	autonomous(t, f)
	in := quinn()
	in.Tools, in.ToolsSet, in.Model = []string{"git"}, true, "haiku"
	text, err := f.tm.AddAgent(f.leadCaller(), in)
	if err != nil || !strings.Contains(text, `"Quinn" added to your team`) {
		t.Fatalf("%q %v", text, err)
	}
	a, err := f.st.FindAgentByName(f.p.ID, "Quinn")
	if err != nil {
		t.Fatal(err)
	}
	if a.ParentID == nil || *a.ParentID != f.lead.ID || a.CreatedBy == nil || *a.CreatedBy != f.lead.ID ||
		a.Model != "haiku" || strings.Join(a.Tools, ",") != "git" || a.ReviewerID != nil || a.PosX != nil {
		t.Fatalf("%+v", a)
	}
}

func TestAddAgentDirectFromChat(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	if _, err := f.tm.UserMessage(f.lead.ID, "add a QA agent", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	run := f.fs.last(t, f.lead)
	c := f.caller(t, run)
	if !c.CanAddAgents {
		t.Fatal("the lead must have CanAddAgents")
	}
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); err != nil {
		t.Fatal("from chat the agent is created directly")
	}
	f.fs.finish(run.ID, runner.Outcome{Status: "done"})
}

func TestAddAgentRefusals(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	cases := []struct {
		name string
		edit func(*mcp.AddAgentInput)
		want string
	}{
		{"tool beyond the lead's", func(in *mcp.AddAgentInput) { in.Tools, in.ToolsSet = []string{"write", "shell"}, true }, "only give tools you have yourself: shell"},
		{"name taken", func(in *mcp.AddAgentInput) { in.Name = "rook" }, `an agent named "rook" already exists`},
		{"unknown model", func(in *mcp.AddAgentInput) { in.Model = "gpt" }, "unknown model: gpt"},
		{"no reason", func(in *mcp.AddAgentInput) { in.Reason = " " }, "reason is required"},
		{"no role", func(in *mcp.AddAgentInput) { in.Role = "" }, "role is required"},
		{"no instructions", func(in *mcp.AddAgentInput) { in.Instructions = "" }, "instructions are required"},
		{"unknown tool", func(in *mcp.AddAgentInput) { in.Tools, in.ToolsSet = []string{"root"}, true }, "unknown tool: root"},
	}
	for _, tc := range cases {
		in := quinn()
		tc.edit(&in)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	// a worker with a boss cannot add agents
	if _, err := f.tm.AddAgent(f.workerCaller(f.rook, 0), quinn()); err == nil {
		t.Error("a worker cannot add agents")
	}
}

func TestAddAgentLimit(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	// 4 direct agents (autonomy) + 2 requests = 6
	autonomous(t, f)
	for i := 0; i < 4; i++ {
		in := quinn()
		in.Name = fmt.Sprintf("A%d", i)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
			t.Fatal(err)
		}
	}
	f.p.Autonomy = false
	f.st.UpdateProject(f.p)
	for i := 0; i < 2; i++ {
		in := quinn()
		in.Name = fmt.Sprintf("R%d", i)
		if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.tm.AddAgent(f.leadCaller(), quinn()); err == nil || !strings.Contains(err.Error(), "already have 6 agents") {
		t.Fatalf("the 7th: %v", err)
	}
	// the name of an open request is taken
	in := quinn()
	in.Name = "r0"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err == nil || !strings.Contains(err.Error(), "waiting for approval") {
		t.Fatalf("requested name: %v", err)
	}
}

func TestApproveAgentRequest(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	task := f.task(t, "Ship it", f.lead, store.StatusInProgress)
	c := f.leadCaller()
	c.TaskID = task.ID
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	a, err := f.st.FindAgentByName(f.p.ID, "Quinn")
	if err != nil || *a.ParentID != f.lead.ID || *a.CreatedBy != f.lead.ID {
		t.Fatalf("%+v %v", a, err)
	}
	// the note to the lead is an event, not a user message (otherwise the next run would look started from chat)
	msgs, _ := f.st.ListMessages(f.lead.ID)
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Text, `The user approved your request. Agent "Quinn" added to your team. Give it work with create_task.`) || last.Kind != store.KindEvent || last.Author == store.AuthorUser || last.Delivered {
		t.Fatalf("note: %+v", last)
	}
	if !hasEvent(t, f, task.ID, "agent_requested", f.lead.Name, `Requested agent "Quinn"`) ||
		!hasEvent(t, f, task.ID, "agent_approved", "You", `Approved agent "Quinn"`) {
		t.Fatal("the history events are missing")
	}
	// the second approval (double click)
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second approval: %v", err)
	}
}

func TestApproveRevalidates(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	if _, err := f.tm.AddAgent(f.leadCaller(), quinn()); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	// meanwhile the user creates from the canvas an agent with the same name
	f.agent(t, "Quinn", &f.lead, nil)
	err := f.tm.ApproveAgentRequest(reqs[0].ID)
	var are AgentRequestError
	if !errors.As(err, &are) || !strings.Contains(err.Error(), `"Quinn" already exists`) {
		t.Fatalf("name taken: %v", err)
	}
	if r, _ := f.st.GetAgentRequest(reqs[0].ID); r.Status != store.AgentRequestOpen {
		t.Fatal("the request stays open")
	}
	// the lead lost the requested tool (Ivo's request asks for "write", then the lead is left without tools)
	in := quinn()
	in.Name = "Ivo"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
		t.Fatal(err)
	}
	withTools(t, f)
	reqs, _ = f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.ApproveAgentRequest(reqs[len(reqs)-1].ID); !errors.As(err, &are) || !strings.Contains(err.Error(), "write") {
		t.Fatalf("tool lost: %v", err)
	}
}

func TestDismissAgentRequest(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	f.tm.AddAgent(f.leadCaller(), quinn())
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.DismissAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	if !f.hasMessage(f.lead.ID, `dismissed your request to add "Quinn"`) {
		t.Fatal("the lead learns about the rejection")
	}
	if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("rejected = no agent")
	}
}

func TestRemoveAgent(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	f.tm.AddAgent(f.leadCaller(), quinn())
	q, _ := f.st.FindAgentByName(f.p.ID, "Quinn")

	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Rook"); err == nil || !strings.Contains(err.Error(), "only remove agents you added") {
		t.Fatalf("Rook: %v", err)
	}
	open := f.task(t, "Test", q, store.StatusInProgress)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "quinn"); err == nil || !strings.Contains(err.Error(), "still has open tasks: "+open.Ref()) {
		t.Fatalf("with an open task: %v", err)
	}
	open.Status = store.StatusDone
	f.st.SaveTask(&open)
	text, err := f.tm.RemoveAgent(f.leadCaller(), "Quinn")
	if err != nil || !strings.Contains(text, "removed from your team") {
		t.Fatalf("%q %v", text, err)
	}
	q, _ = f.st.GetAgent(q.ID)
	if q.ParentID != nil || !q.Detached {
		t.Fatalf("should have been detached: %+v", q)
	}
	if n, _ := f.st.CountAddedBy(f.lead.ID); n != 0 {
		t.Fatalf("the limit is freed: %d", n)
	}
}

func TestRemoveAgentMovedOrLeading(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	for _, n := range []string{"Quinn", "Ivo"} {
		in := quinn()
		in.Name = n
		f.tm.AddAgent(f.leadCaller(), in)
	}
	// the user moves Quinn under Rook
	q, _ := f.st.FindAgentByName(f.p.ID, "Quinn")
	q.ParentID = &f.rook.ID
	f.st.UpdateAgent(q)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Quinn"); err == nil || !strings.Contains(err.Error(), "not on your team") {
		t.Fatalf("moved: %v", err)
	}
	// the user puts an agent under Ivo: Ivo has its own team
	ivo, _ := f.st.FindAgentByName(f.p.ID, "Ivo")
	f.agent(t, "Kid", &ivo, nil)
	if _, err := f.tm.RemoveAgent(f.leadCaller(), "Ivo"); err == nil || !strings.Contains(err.Error(), "has its own team") {
		t.Fatalf("with a team: %v", err)
	}
}

func TestSoloRootAddsAndDelegates(t *testing.T) {
	f := setup(t)
	solo := f.agent(t, "Solo", nil, nil) // a second root, without a team
	solo.Tools = []string{"write"}
	f.st.UpdateAgent(solo)
	autonomous(t, f)
	c := mcp.Caller{ProjectID: f.p.ID, AgentID: solo.ID, CanAddAgents: true}
	if _, err := f.tm.AddAgent(c, quinn()); err != nil {
		t.Fatal(err)
	}
	// the same Caller (the flags from the run start): create_task reads the team from the DB
	if _, err := f.tm.CreateTask(c, "Write tests", "", "Quinn", "", ""); err != nil {
		t.Fatalf("create_task for the new agent: %v", err)
	}
}

func TestAddAgentWithStagesSaysSo(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	autonomous(t, f)
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Build", Kind: "work", AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	text, err := f.tm.AddAgent(f.leadCaller(), quinn())
	if err != nil || !strings.Contains(text, "adds it to that stage") {
		t.Fatalf("%q %v", text, err)
	}
}

func TestApproveWithStagesSaysSo(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	if _, err := f.st.SaveStages(f.p.ID, []store.Stage{{Name: "Build", Kind: "work", AgentIDs: []int64{f.rook.ID}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tm.AddAgent(f.leadCaller(), quinn()); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	msgs, _ := f.st.ListMessages(f.lead.ID)
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Text, "The user approved your request.") || !strings.Contains(last.Text, "adds it to that stage") || last.Kind != store.KindEvent {
		t.Fatalf("note: %+v", last)
	}
}

// replyRun: the lead asks (without a task), the user answers or closes the question,
// and the run that delivers the answer does not count as a chat request.
func replyRun(t *testing.T, f *fixture, answer bool) runner.Spec {
	t.Helper()
	if _, err := f.tm.AskUser(mcp.Caller{ProjectID: f.p.ID, AgentID: f.lead.ID, RunID: "r"}, "Which DB?", nil); err != nil {
		t.Fatal(err)
	}
	id := openQuestionIDs(t, f)[0]
	var err error
	if answer {
		err = f.tm.AnswerQuestion(id, "Postgres")
	} else {
		err = f.tm.DismissQuestion(id)
	}
	if err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	return f.fs.last(t, f.lead)
}

func TestAddAgentAfterQuestionReplyNeedsApproval(t *testing.T) {
	for _, answer := range []bool{false, true} {
		f := setup(t)
		withTools(t, f, "write")
		run := replyRun(t, f, answer)
		text, err := f.tm.AddAgent(f.caller(t, run), quinn())
		if err != nil || !strings.Contains(text, "Request sent to the user") {
			t.Fatalf("answer=%v: %q %v", answer, text, err)
		}
		if _, err := f.st.FindAgentByName(f.p.ID, "Quinn"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("answer=%v: the answer to a question is not a chat request", answer)
		}
		if reqs, _ := f.st.ListOpenAgentRequests(f.p.ID); len(reqs) != 1 {
			t.Fatalf("answer=%v: %+v", answer, reqs)
		}
		// the answer stays in the thread as a user message, delivered
		msgs, _ := f.st.ListMessages(f.lead.ID)
		last := msgs[len(msgs)-1]
		if last.Kind != store.KindMsg || last.Author != store.AuthorUser || !last.Delivered || !last.Reply {
			t.Fatalf("answer=%v: %+v", answer, last)
		}
		f.fs.finish(run.ID, runner.Outcome{Status: "done"})
	}
}

// add_agent's effort goes into the request and from there into the approved agent; an unknown one is refused.
func TestAddAgentEffort(t *testing.T) {
	f := setup(t)
	withTools(t, f, "write")
	in := quinn()
	in.Effort = "turbo"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err == nil || !strings.Contains(err.Error(), "unknown effort") {
		t.Fatalf("unknown effort: %v", err)
	}
	in.Effort = "low"
	if _, err := f.tm.AddAgent(f.leadCaller(), in); err != nil {
		t.Fatal(err)
	}
	reqs, _ := f.st.ListOpenAgentRequests(f.p.ID)
	if len(reqs) != 1 || reqs[0].Spec.Effort != "low" {
		t.Fatalf("%+v", reqs)
	}
	if err := f.tm.ApproveAgentRequest(reqs[0].ID); err != nil {
		t.Fatal(err)
	}
	if a, err := f.st.FindAgentByName(f.p.ID, "Quinn"); err != nil || a.Effort != "low" {
		t.Fatalf("%+v %v", a, err)
	}
}
