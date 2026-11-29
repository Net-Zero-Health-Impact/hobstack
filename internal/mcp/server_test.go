package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeBackend struct {
	callers map[string]Caller
	calls   []string
	err     error
}

func (f *fakeBackend) Resolve(tok string) (Caller, bool) { c, ok := f.callers[tok]; return c, ok }
func (f *fakeBackend) CreateTask(c Caller, title, desc, assignee, continues, stage string) (string, error) {
	f.calls = append(f.calls, "create_task|"+title+"|"+desc+"|"+assignee+"|"+continues)
	return "Created T-1 for " + assignee, f.err
}
func (f *fakeBackend) StartTask(c Caller, title, desc, continues string) (string, error) {
	f.calls = append(f.calls, "start_task|"+title+"|"+desc+"|"+continues)
	return "Started T-1", f.err
}
func (f *fakeBackend) ListTasks(c Caller, status string) (string, error) {
	f.calls = append(f.calls, "list_tasks|"+status)
	return "No tasks.", f.err
}
func (f *fakeBackend) AcceptTask(c Caller, task, note string) (string, error) {
	f.calls = append(f.calls, "accept_task|"+task+"|"+note)
	return "ok", f.err
}
func (f *fakeBackend) SendBack(c Caller, task, feedback string) (string, error) {
	f.calls = append(f.calls, "send_back|"+task+"|"+feedback)
	return "ok", f.err
}
func (f *fakeBackend) ReportDone(c Caller, task, summary string) (string, error) {
	f.calls = append(f.calls, "report_done|"+task+"|"+summary)
	return "ok", f.err
}
func (f *fakeBackend) LeaveForUser(c Caller, task string, items []string) (string, error) {
	f.calls = append(f.calls, "leave|"+task+"|"+strings.Join(items, ";"))
	return "2 items left for the user", f.err
}
func (f *fakeBackend) LeaveSteps(c Caller, task string, steps []string) (string, error) {
	f.calls = append(f.calls, "steps|"+task+"|"+strings.Join(steps, ";"))
	return "2 steps left for the user.", f.err
}
func (f *fakeBackend) AskDecisions(c Caller, task string, qs []DecisionInput) (string, error) {
	var parts []string
	for _, q := range qs {
		parts = append(parts, fmt.Sprintf("%s?%s?%v", q.Question, strings.Join(q.Options, "/"), q.Multi))
	}
	f.calls = append(f.calls, "decisions|"+task+"|"+strings.Join(parts, ";"))
	return fmt.Sprintf("%d decisions waiting for the user.", len(qs)), f.err
}
func (f *fakeBackend) AttachFiles(c Caller, task string, paths []string) (string, error) {
	f.calls = append(f.calls, "attach|"+task+"|"+strings.Join(paths, ";"))
	return "Attached 2 files.", f.err
}
func (f *fakeBackend) RequestMCP(c Caller, in MCPRequestInput) (string, error) {
	return "requested " + in.Name, nil
}

func (f *fakeBackend) AttachToChat(c Caller, paths []string, note string) (string, error) {
	return "attached to chat", nil
}

func (f *fakeBackend) DeleteFiles(c Caller, paths []string) (string, error) {
	return "deleted " + strings.Join(paths, ","), nil
}

func (f *fakeBackend) TickLeftForUser(c Caller, task string, items []int) (string, error) {
	f.calls = append(f.calls, fmt.Sprint("tick|", task, "|", items))
	return "ok", f.err
}
func (f *fakeBackend) CommentTask(c Caller, task, text string) (string, error) {
	f.calls = append(f.calls, "comment|"+task+"|"+text)
	return "ok", f.err
}
func (f *fakeBackend) ReviewApprove(c Caller, task, note string) (string, error) {
	f.calls = append(f.calls, "review_approve|"+task+"|"+note)
	return "ok", f.err
}
func (f *fakeBackend) ReviewReject(c Caller, task, feedback string) (string, error) {
	f.calls = append(f.calls, "review_reject|"+task+"|"+feedback)
	return "ok", f.err
}

func (f *fakeBackend) ProposeSetup(c Caller, args json.RawMessage) (string, error) {
	f.calls = append(f.calls, "propose_setup|"+c.SetupID+"|"+string(args))
	return "Proposal received.", f.err
}

func (f *fakeBackend) ProposeAgent(c Caller, args json.RawMessage) (string, error) {
	f.calls = append(f.calls, "propose_agent|"+string(args))
	return "ok", f.err
}

func (f *fakeBackend) SaveDiagram(c Caller, args json.RawMessage) (string, error) {
	f.calls = append(f.calls, "save_diagram|"+c.MapRunID+"|"+string(args))
	return "Saved.", f.err
}

func (f *fakeBackend) DeleteDiagram(c Caller, key string) (string, error) {
	f.calls = append(f.calls, "delete_diagram|"+c.MapRunID+"|"+key)
	return "Deleted.", f.err
}

func (f *fakeBackend) BrainstormReply(c Caller, in BrainstormReplyInput) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("brainstorm_reply|%d|%s|%s|%s|%s|%s|%v", c.BrainstormCardID, in.Kind, in.Title, in.Text, in.Basis, strings.Join(in.Options, ","), in.Options))
	return "ok", f.err
}

func (f *fakeBackend) Remember(c Caller, key, summary, text, task string, expiresInDays *int) (string, error) {
	f.calls = append(f.calls, "remember|"+key+"|"+summary+"|"+text+"|"+task)
	return "ok", f.err
}
func (f *fakeBackend) Recall(c Caller, key string) (string, error) {
	f.calls = append(f.calls, "recall|"+key)
	return "ok", f.err
}
func (f *fakeBackend) SearchMemory(c Caller, query string) (string, error) {
	f.calls = append(f.calls, "search_memory|"+query)
	return "ok", f.err
}
func (f *fakeBackend) Forget(c Caller, key, reason string) (string, error) {
	f.calls = append(f.calls, "forget|"+key+"|"+reason)
	return "ok", f.err
}

func (f *fakeBackend) AskUser(c Caller, question string, options []string) (string, error) {
	f.calls = append(f.calls, "ask_user|"+question+"|"+strings.Join(options, ","))
	return "ok", f.err
}

func (f *fakeBackend) AddAgent(c Caller, in AddAgentInput) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("add_agent|%s|%s|%s|%v|%v|%s", in.Name, in.Role, in.Model, in.Tools, in.ToolsSet, in.Reason))
	return "ok", f.err
}

func (f *fakeBackend) RemoveAgent(c Caller, name string) (string, error) {
	f.calls = append(f.calls, "remove_agent|"+name)
	return "ok", f.err
}

func (f *fakeBackend) ListRecurringFor(c Caller) (string, error) {
	f.calls = append(f.calls, "list_recurring")
	return "No recurring tasks in this project.", f.err
}

func (f *fakeBackend) CreateRecurringFor(c Caller, in RecurringArgs) (string, error) {
	s := in.Schedule
	f.calls = append(f.calls, fmt.Sprintf("create_recurring|%s|%s|%s|%s|%d|%s|%s|%v",
		in.Title, in.Description, in.Assignee, s.Kind, s.EveryHours, s.At, strings.Join(s.Weekdays, ","), in.AutoAccept))
	return "ok", f.err
}

func (f *fakeBackend) UpdateRecurringFor(c Caller, ch RecurringChange) (string, error) {
	show := func(p *string) string {
		if p == nil {
			return "-"
		}
		return *p
	}
	showB := func(p *bool) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprint(*p)
	}
	sched := "-"
	if ch.Schedule != nil {
		sched = fmt.Sprintf("%s/%d", ch.Schedule.Kind, ch.Schedule.EveryHours)
	}
	f.calls = append(f.calls, fmt.Sprintf("update_recurring|%s|%s|%s|%s|%s|%s|%s",
		ch.ID, show(ch.Title), show(ch.Description), show(ch.Assignee), sched, showB(ch.AutoAccept), showB(ch.Enabled)))
	return "ok", f.err
}

func (f *fakeBackend) DeleteRecurringFor(c Caller, ref string) (string, error) {
	f.calls = append(f.calls, "delete_recurring|"+ref)
	return "ok", f.err
}

func (f *fakeBackend) ListLinkedProjects(c Caller) (string, error) {
	f.calls = append(f.calls, "list_linked_projects")
	return "Linked projects: Backend", f.err
}

func (f *fakeBackend) AskProject(c Caller, project, question string) (string, error) {
	f.calls = append(f.calls, "ask_project|"+project+"|"+question)
	return "ok", f.err
}

func (f *fakeBackend) ReplyToProject(c Caller, request, answer string) (string, error) {
	f.calls = append(f.calls, "reply_to_project|"+request+"|"+answer)
	return "ok", f.err
}

func (f *fakeBackend) RequestProjectWork(c Caller, project, title, description string) (string, error) {
	f.calls = append(f.calls, "request_project_work|"+project+"|"+title+"|"+description)
	return "ok", f.err
}

func (f *fakeBackend) ProposeLibraryItem(c Caller, in LibraryInput) (string, error) {
	f.calls = append(f.calls, "propose_library_item|"+in.Kind+"|"+in.Name+"|"+strings.Join(in.Files, ","))
	return "ok", f.err
}

func setup(t *testing.T) (*fakeBackend, *httptest.Server) {
	t.Helper()
	fb := &fakeBackend{callers: map[string]Caller{
		"lead":         {ProjectID: 1, AgentID: 1, IsLead: true},
		"worker":       {ProjectID: 1, AgentID: 2, TaskID: 5, HasParent: true},
		"sublead":      {ProjectID: 1, AgentID: 3, IsLead: true, HasParent: true},
		"reviewer":     {ProjectID: 1, AgentID: 4, HasParent: true, IsReviewer: true},
		"solo":         {ProjectID: 1, AgentID: 5},
		"setup":        {SetupID: "s1"},
		"map":          {ProjectID: 1, MapRunID: "m1"},
		"brainstorm":   {ProjectID: 1, AgentID: 40, BrainstormCardID: 5, IsLead: true, CanAddAgents: true},
		"writer":       {ProjectID: 1, AgentID: 30, HasParent: true, CanWrite: true},
		"stagework":    {ProjectID: 1, AgentID: 6, TaskID: 9, StageKind: "work"},
		"stagelead":    {ProjectID: 1, AgentID: 8, IsLead: true, HasStages: true},
		"stagecheck":   {ProjectID: 1, AgentID: 7, TaskID: 9, StageKind: "check"},
		"leadadd":      {ProjectID: 1, AgentID: 10, IsLead: true, CanAddAgents: true},
		"rootsolo":     {ProjectID: 1, AgentID: 11, CanAddAgents: true},
		"linkedworker": {ProjectID: 1, AgentID: 20, HasParent: true, HasLinks: true},
		"linkedlead":   {ProjectID: 1, AgentID: 21, IsLead: true, CanAddAgents: true, IsRoot: true, HasLinks: true},
		"rootfromreq":  {ProjectID: 1, AgentID: 22, IsRoot: true, CanAddAgents: true, TaskID: 9, FromRequest: true},
	}}
	mux := http.NewServeMux()
	srv := NewServer(fb)
	mux.Handle("POST /mcp/{token}", srv)
	mux.Handle("GET /mcp/{token}", srv)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return fb, ts
}

// rpc sends a JSON-RPC request and returns the HTTP status and the decoded response.
func rpc(t *testing.T, ts *httptest.Server, token, body string) (int, map[string]any) {
	t.Helper()
	res, err := http.Post(ts.URL+"/mcp/"+token, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out map[string]any
	if len(raw) > 0 && res.Header.Get("Content-Type") == "application/json" {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("invalid response %s: %v", raw, err)
		}
	}
	return res.StatusCode, out
}

func result(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	r, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	return r
}

// toolText returns the text and isError from a tools/call response.
func toolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	r := result(t, resp)
	content := r["content"].([]any)
	return content[0].(map[string]any)["text"].(string), r["isError"].(bool)
}

func TestInitializeEchoesProtocolVersion(t *testing.T) {
	_, ts := setup(t)
	code, resp := rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`)
	r := result(t, resp)
	if code != 200 || r["protocolVersion"] != "2025-11-25" || resp["id"].(float64) != 1 {
		t.Fatalf("%d %v", code, resp)
	}
	if _, ok := r["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("capabilities.tools is missing: %v", r)
	}
}

func TestNotificationAccepted(t *testing.T) {
	_, ts := setup(t)
	if code, _ := rpc(t, ts, "lead", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != http.StatusAccepted {
		t.Fatalf("notification: %d", code)
	}
}

func TestUnknownTokenAndGet(t *testing.T) {
	_, ts := setup(t)
	if code, _ := rpc(t, ts, "nobody", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusNotFound {
		t.Fatalf("unknown token: %d", code)
	}
	res, err := http.Get(ts.URL + "/mcp/lead")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", res.StatusCode)
	}
}

func TestUnknownMethod(t *testing.T) {
	_, ts := setup(t)
	_, resp := rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":"server-discover-probe-1","method":"server/discover"}`)
	e, ok := resp["error"].(map[string]any)
	if !ok || e["code"].(float64) != -32601 || resp["id"] != "server-discover-probe-1" {
		t.Fatalf("server/discover: %v", resp)
	}
}

func TestToolsListByRole(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) []string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			m := tool.(map[string]any)
			if _, ok := m["inputSchema"].(map[string]any); !ok {
				t.Fatalf("tool without inputSchema: %v", m)
			}
			out = append(out, m["name"].(string))
		}
		return out
	}
	if got := strings.Join(names("lead"), ","); got != "create_task,list_tasks,accept_task,send_back,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("lead: %s", got)
	}
	if got := strings.Join(names("worker"), ","); got != "report_done,tick_left_for_user,comment_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("worker: %s", got)
	}
	if got := strings.Join(names("sublead"), ","); got != "create_task,list_tasks,accept_task,send_back,report_done,tick_left_for_user,comment_task,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("sublead: %s", got)
	}
	if got := strings.Join(names("reviewer"), ","); got != "report_done,review_approve,review_reject,tick_left_for_user,comment_task,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("reviewer: %s", got)
	}
	if got := strings.Join(names("solo"), ","); got != "start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("solo: %s", got)
	}
}

func TestCallReportDoneWithTask(t *testing.T) {
	fb, ts := setup(t)
	rpc(t, ts, "sublead", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"report_done","arguments":{"task":"T-4","summary":"gata"}}}`)
	if len(fb.calls) != 1 || fb.calls[0] != "report_done|T-4|gata" {
		t.Fatalf("calls: %v", fb.calls)
	}
}

func TestCallReviewTools(t *testing.T) {
	fb, ts := setup(t)
	rpc(t, ts, "reviewer", `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"review_approve","arguments":{"task":3,"note":"ok"}}}`)
	rpc(t, ts, "reviewer", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"review_reject","arguments":{"task":"T-3","feedback":"tests are missing"}}}`)
	if len(fb.calls) != 2 || fb.calls[0] != "review_approve|3|ok" || fb.calls[1] != "review_reject|T-3|tests are missing" {
		t.Fatalf("calls: %v", fb.calls)
	}
}

func TestWorkerCannotReview(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"review_approve","arguments":{"task":"T-3"}}}`)
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "is not available") {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != 0 {
		t.Fatalf("the backend should not have been called: %v", fb.calls)
	}
}

func TestCallCreateTask(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_task","arguments":{"title":"Parser","description":"d","assignee":"Rook"}}}`)
	text, isErr := toolText(t, resp)
	if isErr || text != "Created T-1 for Rook" {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != 1 || fb.calls[0] != "create_task|Parser|d|Rook|" {
		t.Fatalf("calls: %v", fb.calls)
	}
	// continues reaches the backend as the agent wrote it
	rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_task","arguments":{"title":"Fix","assignee":"Rook","continues":"T-85"}}}`)
	if len(fb.calls) != 2 || fb.calls[1] != "create_task|Fix||Rook|T-85" {
		t.Fatalf("calls with continues: %v", fb.calls)
	}
}

func TestWorkerCannotCallLeadTool(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_task","arguments":{"title":"x","assignee":"Rook"}}}`)
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "is not available") {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != 0 {
		t.Fatalf("the backend should not have been called: %v", fb.calls)
	}
}

func TestBackendErrorBecomesToolError(t *testing.T) {
	fb, ts := setup(t)
	fb.err = errors.New("task T-9 does not exist")
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"gata"}}}`)
	if text, isErr := toolText(t, resp); !isErr || text != "task T-9 does not exist" {
		t.Fatalf("%q %v", text, isErr)
	}
}

func TestNumericTaskArgument(t *testing.T) {
	fb, ts := setup(t)
	rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"accept_task","arguments":{"task":3}}}`)
	if len(fb.calls) != 1 || fb.calls[0] != "accept_task|3|" {
		t.Fatalf("calls: %v", fb.calls)
	}
}

func TestInvalidJSON(t *testing.T) {
	_, ts := setup(t)
	_, resp := rpc(t, ts, "lead", `{not json`)
	if e, ok := resp["error"].(map[string]any); !ok || e["code"].(float64) != -32700 {
		t.Fatalf("JSON invalid: %v", resp)
	}
}

func TestSetupCallerSeesOnlyProposeSetup(t *testing.T) {
	fb, ts := setup(t)
	names := func(token string) []string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return out
	}
	if got := names("setup"); len(got) != 1 || got[0] != "propose_setup" {
		t.Fatalf("tools for setup: %v", got)
	}
	for _, n := range names("lead") {
		if n == "propose_setup" {
			t.Fatal("the lead must not see propose_setup")
		}
	}
	_, resp := rpc(t, ts, "setup", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"propose_setup","arguments":{"name":"Shop","agents":[]}}}`)
	if _, isErr := toolText(t, resp); isErr || len(fb.calls) != 1 || !strings.HasPrefix(fb.calls[0], `propose_setup|s1|{`) {
		t.Fatalf("call: %v %v", resp, fb.calls)
	}
	// a lead cannot call propose_setup
	_, resp = rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"propose_setup","arguments":{}}}`)
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("the lead should not be able to call propose_setup")
	}
}

func TestDraftCallerSeesOnlyProposeAgent(t *testing.T) {
	tools := toolsFor(Caller{DraftID: "d1"})
	if len(tools) != 1 || tools[0].Name != "propose_agent" {
		t.Fatalf("draft tools = %+v", tools)
	}
	if allowed(Caller{AgentID: 1, HasParent: true}, "propose_agent") {
		t.Fatal("a team agent does not have propose_agent")
	}
}

func TestToolsForMapRun(t *testing.T) {
	tools := toolsFor(Caller{ProjectID: 1, MapRunID: "m1"})
	if len(tools) != 2 || tools[0].Name != "save_diagram" || tools[1].Name != "delete_diagram" {
		t.Fatalf("map tools = %+v", tools)
	}
	lead := Caller{ProjectID: 1, AgentID: 1, IsLead: true, CanAddAgents: true}
	if allowed(lead, "save_diagram") || allowed(lead, "delete_diagram") {
		t.Fatal("a lead does not have the map tools")
	}
}

func TestSaveDiagramDispatch(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "map", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"save_diagram","arguments":{"key":"overview","title":"Overview","mermaid":"flowchart TD"}}}`)
	if _, isErr := toolText(t, resp); isErr || len(fb.calls) != 1 || !strings.HasPrefix(fb.calls[0], `save_diagram|m1|{`) {
		t.Fatalf("save: %v %v", resp, fb.calls)
	}
	_, resp = rpc(t, ts, "map", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_diagram","arguments":{"key":"old"}}}`)
	if _, isErr := toolText(t, resp); isErr || fb.calls[1] != "delete_diagram|m1|old" {
		t.Fatalf("delete: %v %v", resp, fb.calls)
	}
	_, resp = rpc(t, ts, "lead", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"save_diagram","arguments":{}}}`)
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("the lead should not be able to call save_diagram")
	}
}

func TestStageTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("stagework"); got != "report_done,tick_left_for_user,comment_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("work: %s", got)
	}
	if got := names("stagecheck"); got != "report_done,review_approve,review_reject,tick_left_for_user,comment_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("check: %s", got)
	}
}

// in a project with stages, assignee is optional at create_task
func TestCreateTaskSchemaWithStages(t *testing.T) {
	_, ts := setup(t)
	required := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		for _, tool := range result(t, resp)["tools"].([]any) {
			m := tool.(map[string]any)
			if m["name"] == "create_task" {
				b, _ := json.Marshal(m["inputSchema"].(map[string]any)["required"])
				return string(b)
			}
		}
		return ""
	}
	if got := required("lead"); got != `["title","assignee"]` {
		t.Fatalf("without stages: %s", got)
	}
	if got := required("stagelead"); got != `["title"]` {
		t.Fatalf("with stages: %s", got)
	}
	// both variants have the optional continues argument
	for _, token := range []string{"lead", "stagelead"} {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		found := false
		for _, tool := range result(t, resp)["tools"].([]any) {
			m := tool.(map[string]any)
			if m["name"] != "create_task" {
				continue
			}
			props := m["inputSchema"].(map[string]any)["properties"].(map[string]any)
			c, ok := props["continues"].(map[string]any)
			found = ok && c["description"] == "Optional: the task this continues (e.g. T-85), so it is grouped with it on the board"
		}
		if !found {
			t.Fatalf("%s: create_task without continues", token)
		}
	}
}

func TestAskUserTool(t *testing.T) {
	fb, ts := setup(t)
	for _, token := range []string{"worker", "lead", "solo"} {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		found := false
		for _, tool := range result(t, resp)["tools"].([]any) {
			if tool.(map[string]any)["name"] == "ask_user" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: ask_user is missing", token)
		}
	}
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ask_user","arguments":{"question":"Q?","options":["a","b",3]}}}`)
	if _, isErr := toolText(t, resp); isErr || len(fb.calls) != 1 || fb.calls[0] != "ask_user|Q?|a,b" {
		t.Fatalf("call: %v %v", resp, fb.calls)
	}
	_, resp = rpc(t, ts, "setup", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ask_user","arguments":{"question":"Q?"}}}`)
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("setup is not allowed ask_user")
	}
}

func TestAddAgentTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("leadadd"); got != "create_task,list_tasks,accept_task,send_back,add_agent,remove_agent,list_recurring,create_recurring,update_recurring,delete_recurring,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("leadadd: %s", got)
	}
	// root without a team: create_task + list_tasks so it can give work to the new agent, without accept/send_back
	if got := names("rootsolo"); got != "create_task,list_tasks,add_agent,remove_agent,list_recurring,create_recurring,update_recurring,delete_recurring,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("rootsolo: %s", got)
	}
	for _, token := range []string{"worker", "sublead", "setup"} {
		if got := names(token); strings.Contains(got, "add_agent") {
			t.Fatalf("%s is not allowed add_agent: %s", token, got)
		}
	}
}

func TestCallAddAgent(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "leadadd", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"Quinn","role":"QA","model":"haiku","tools":["write","git"],"reason":"tests"}}}`)
	if _, isErr := toolText(t, resp); isErr || fb.calls[0] != "add_agent|Quinn|QA|haiku|[write git]|true|tests" {
		t.Fatalf("%v %v", resp, fb.calls)
	}
	// without tools: ToolsSet false (the backend chooses the default)
	rpc(t, ts, "rootsolo", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"Ivo","role":"Dev","reason":"x"}}}`)
	if fb.calls[1] != "add_agent|Ivo|Dev||[]|false|x" {
		t.Fatalf("%v", fb.calls)
	}
	rpc(t, ts, "leadadd", `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"remove_agent","arguments":{"name":"Quinn"}}}`)
	if fb.calls[2] != "remove_agent|Quinn" {
		t.Fatalf("%v", fb.calls)
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"add_agent","arguments":{"name":"X"}}}`)
	if _, isErr := toolText(t, resp); !isErr || len(fb.calls) != 3 {
		t.Fatal("a worker cannot call add_agent")
	}
}

func TestLinkedProjectTools(t *testing.T) {
	_, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if got := names("linkedworker"); got != "report_done,list_linked_projects,ask_project,tick_left_for_user,comment_task,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("linkedworker: %s", got)
	}
	if got := names("linkedlead"); got != "create_task,list_tasks,accept_task,send_back,add_agent,remove_agent,list_recurring,create_recurring,update_recurring,delete_recurring,list_linked_projects,ask_project,reply_to_project,request_project_work,start_task,ask_user,attach_files,install_mcp,remember,recall,search_memory,forget" {
		t.Fatalf("linkedlead: %s", got)
	}
	// root in a run on a task coming from another project: report_done even without a boss
	if got := names("rootfromreq"); !strings.Contains(got, "report_done") || strings.Contains(got, "ask_project") {
		t.Fatalf("rootfromreq: %s", got)
	}
	for _, token := range []string{"lead", "worker", "setup"} {
		if got := names(token); strings.Contains(got, "ask_project") {
			t.Fatalf("%s without links does not have ask_project: %s", token, got)
		}
	}
}

func TestCallLinkedProjectTools(t *testing.T) {
	fb, ts := setup(t)
	calls := []string{
		`{"name":"list_linked_projects","arguments":{}}`,
		`{"name":"ask_project","arguments":{"project":"Backend","question":"Which format?"}}`,
		`{"name":"reply_to_project","arguments":{"request":"Q-7","answer":"JSON"}}`,
		`{"name":"request_project_work","arguments":{"project":"Backend","title":"Add /export","description":"CSV"}}`,
	}
	for i, c := range calls {
		_, resp := rpc(t, ts, "linkedlead", fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, i+3, c))
		if _, isErr := toolText(t, resp); isErr {
			t.Fatalf("%s: %v", c, resp)
		}
	}
	want := "list_linked_projects,ask_project|Backend|Which format?,reply_to_project|Q-7|JSON,request_project_work|Backend|Add /export|CSV"
	if got := strings.Join(fb.calls, ","); got != want {
		t.Fatalf("%s", got)
	}
	// a worker cannot request work and does not answer on behalf of the project
	for _, c := range calls[2:] {
		_, resp := rpc(t, ts, "linkedworker", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":`+c+`}`)
		if _, isErr := toolText(t, resp); !isErr {
			t.Fatalf("worker: %s", c)
		}
	}
}

func reportBody(left string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","left_for_user":` + left + `}}}`
}

func TestReportDoneLeftForUser(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "worker", reportBody(`["Company name","VAT number"]`))
	text, isErr := toolText(t, resp)
	if isErr || !strings.Contains(text, "items left for the user") {
		t.Fatalf("%q %v", text, isErr)
	}
	if got := fb.calls[len(fb.calls)-1]; got != "leave||Company name;VAT number" {
		t.Fatalf("call = %q", got)
	}
	many := make([]string, 11)
	for i := range many {
		many[i] = fmt.Sprintf("%q", fmt.Sprint("item ", i))
	}
	before := len(fb.calls)
	_, resp = rpc(t, ts, "worker", reportBody("["+strings.Join(many, ",")+"]"))
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "at most 10") {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != before {
		t.Fatal("report_done ran although left_for_user was invalid")
	}
	_, resp = rpc(t, ts, "worker", reportBody(`[" "]`))
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("empty item accepted")
	}
}

func TestReportDoneFiles(t *testing.T) {
	fb, ts := setup(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":["docs/a.md","b.png"]}}}`
	_, resp := rpc(t, ts, "worker", body)
	text, isErr := toolText(t, resp)
	if isErr || !strings.Contains(text, "Attached 2 files.") {
		t.Fatalf("%q %v", text, isErr)
	}
	if got := fb.calls[len(fb.calls)-1]; got != "attach||docs/a.md;b.png" {
		t.Fatalf("call = %q", got)
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("%q", fmt.Sprint("f", i, ".md"))
	}
	before := len(fb.calls)
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":[`+strings.Join(many, ",")+`]}}}`)
	if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "at most 20") {
		t.Fatalf("%q %v", text, isErr)
	}
	if len(fb.calls) != before {
		t.Fatal("report_done ran although files was invalid")
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done","files":[" "]}}}`)
	if _, isErr := toolText(t, resp); !isErr {
		t.Fatal("empty path accepted")
	}
}

func TestCallTickAndCommentTools(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"tick_left_for_user","arguments":{"task":"T-5","items":[1,"3",2.0,"x"]}}}`)
	if _, isErr := toolText(t, resp); isErr {
		t.Fatal("tick gave an error")
	}
	if got := fb.calls[len(fb.calls)-1]; got != "tick|T-5|[1 3 2]" {
		t.Fatalf("call = %q", got)
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"comment_task","arguments":{"task":5,"text":"VAT filled in"}}}`)
	if _, isErr := toolText(t, resp); isErr {
		t.Fatal("comment gave an error")
	}
	if got := fb.calls[len(fb.calls)-1]; got != "comment|5|VAT filled in" {
		t.Fatalf("call = %q", got)
	}
}

func TestProposeLibraryTool(t *testing.T) {
	fb, ts := setup(t)
	names := func(token string) string {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
		var out []string
		for _, tool := range result(t, resp)["tools"].([]any) {
			out = append(out, tool.(map[string]any)["name"].(string))
		}
		return strings.Join(out, ",")
	}
	if !strings.Contains(names("writer"), "propose_library_item") {
		t.Fatalf("writer: %s", names("writer"))
	}
	for _, token := range []string{"worker", "lead", "setup"} {
		if strings.Contains(names(token), "propose_library_item") {
			t.Fatalf("%s is not allowed: %s", token, names(token))
		}
	}
	_, resp := rpc(t, ts, "writer", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"propose_library_item","arguments":{"kind":"skill","name":"tone","description":"d","files":["SKILL.md"]}}}`)
	if _, isErr := toolText(t, resp); isErr || len(fb.calls) != 1 || fb.calls[0] != "propose_library_item|skill|tone|SKILL.md" {
		t.Fatalf("%v %v", resp, fb.calls)
	}
	_, resp = rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"propose_library_item","arguments":{"kind":"skill","name":"tone","description":"d","files":["SKILL.md"]}}}`)
	if _, isErr := toolText(t, resp); !isErr || len(fb.calls) != 1 {
		t.Fatal("a worker without write should have been refused")
	}
}

func TestCallStartTask(t *testing.T) {
	fb, ts := setup(t)
	rpc(t, ts, "solo", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"start_task","arguments":{"title":"Fix","description":"d","continues":"T-2"}}}`)
	if len(fb.calls) != 1 || fb.calls[0] != "start_task|Fix|d|T-2" {
		t.Fatalf("%v", fb.calls)
	}
	_, resp := rpc(t, ts, "worker", `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"start_task","arguments":{"title":"x"}}}`)
	if raw, _ := json.Marshal(resp); !strings.Contains(string(raw), "not available") {
		t.Fatalf("worker on a task: %s", raw)
	}
}

func reportArgs(extra string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"report_done","arguments":{"summary":"done",` + extra + `}}}`
}

func TestReportDoneDecisionsAndSteps(t *testing.T) {
	fb, ts := setup(t)
	_, resp := rpc(t, ts, "worker", reportArgs(`"decisions":[{"question":"Open a follow-up?","options":["Yes","No"]},{"question":"Which?","options":["A","B","C"],"multi":true}],"user_steps":["Set .env","Restart"]`))
	text, isErr := toolText(t, resp)
	if isErr || !strings.Contains(text, "2 decisions waiting for the user.") || !strings.Contains(text, "2 steps left for the user.") {
		t.Fatalf("%q %v", text, isErr)
	}
	want := []string{"report_done||done", "steps||Set .env;Restart", "decisions||Open a follow-up??Yes/No?false;Which??A/B/C?true"}
	if got := strings.Join(fb.calls[len(fb.calls)-3:], " | "); got != strings.Join(want, " | ") {
		t.Fatalf("order = %q", got)
	}
}

func TestReportDoneDecisionsInvalid(t *testing.T) {
	long := strings.Repeat("x", 121)
	six := strings.TrimSuffix(strings.Repeat(`{"question":"Q?","options":["a","b"]},`, 6), ",")
	steps11 := strings.TrimSuffix(strings.Repeat(`"s",`, 11), ",")
	cases := map[string]struct{ args, want string }{
		"6 questions":    {`"decisions":[` + six + `]`, "at most 5"},
		"one option":     {`"decisions":[{"question":"Q?","options":["a"]}]`, "2-5"},
		"6 options":      {`"decisions":[{"question":"Q?","options":["a","b","c","d","e","f"]}]`, "2-5"},
		"long option":    {`"decisions":[{"question":"Q?","options":["a","` + long + `"]}]`, "1-120"},
		"empty question": {`"decisions":[{"question":" ","options":["a","b"]}]`, "1-300"},
		"long question":  {`"decisions":[{"question":"` + strings.Repeat("q", 301) + `","options":["a","b"]}]`, "1-300"},
		"11 steps":       {`"user_steps":[` + steps11 + `]`, "at most 10"},
		"empty step":     {`"user_steps":[" "]`, "1-300"},
		"long step":      {`"user_steps":["` + strings.Repeat("s", 301) + `"]`, "1-300"},
	}
	for name, c := range cases {
		fb, ts := setup(t)
		_, resp := rpc(t, ts, "worker", reportArgs(c.args))
		text, isErr := toolText(t, resp)
		if !isErr || !strings.Contains(text, c.want) {
			t.Errorf("%s: %q %v", name, text, isErr)
		}
		if len(fb.calls) != 0 {
			t.Errorf("%s: report_done ran although it was invalid: %v", name, fb.calls)
		}
	}
}

func TestRecurringTools(t *testing.T) {
	fb, ts := setup(t)
	for _, token := range []string{"worker", "sublead", "reviewer", "setup", "stagework"} {
		_, resp := rpc(t, ts, token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		raw, _ := json.Marshal(resp)
		if strings.Contains(string(raw), "_recurring") {
			t.Fatalf("%s must not get recurring tools", token)
		}
	}
	calls := []string{
		`{"name":"list_recurring","arguments":{}}`,
		`{"name":"create_recurring","arguments":{"title":"Tests","description":"run","assignee":"Rook","schedule":{"kind":"weekly","at":"09:00","weekdays":["mon","fri"]},"auto_accept":true}}`,
		`{"name":"create_recurring","arguments":{"title":"Ping","schedule":{"kind":"every_hours","every_hours":"3"}}}`,
		`{"name":"update_recurring","arguments":{"id":"R-3","enabled":false}}`,
		`{"name":"update_recurring","arguments":{"id":3,"title":"New","schedule":{"kind":"every_hours","every_hours":2},"auto_accept":false}}`,
		`{"name":"delete_recurring","arguments":{"id":"R-3"}}`,
		`{"name":"update_recurring","arguments":{"id":"R-4","title":null,"description":null,"assignee":null,"schedule":null,"auto_accept":null,"enabled":true}}`,
	}
	for i, call := range calls {
		_, resp := rpc(t, ts, "leadadd", fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, i+2, call))
		if text, isErr := toolText(t, resp); isErr {
			t.Fatalf("%s: %s", call, text)
		}
	}
	want := []string{
		"list_recurring",
		"create_recurring|Tests|run|Rook|weekly|0|09:00|mon,fri|true",
		"create_recurring|Ping|||every_hours|3|||false",
		"update_recurring|R-3|-|-|-|-|-|false",
		"update_recurring|3|New|-|-|every_hours/2|false|-",
		"delete_recurring|R-3",
		"update_recurring|R-4|-|-|-|-|-|true", // null = the field does not change
	}
	if strings.Join(fb.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s", strings.Join(fb.calls, "\n"))
	}
}

func TestBrainstormToolsOnly(t *testing.T) {
	c := Caller{BrainstormCardID: 5, IsLead: true, CanAddAgents: true}
	tools := toolsFor(c)
	if len(tools) != 1 || tools[0].Name != "brainstorm_reply" {
		t.Fatalf("brainstorm tools = %+v", tools)
	}
	fb, ts := setup(t)
	rpc(t, ts, "brainstorm", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"brainstorm_reply","arguments":{"kind":"question","title":"T","text":"Q?","options":["a","b"]}}}`)
	if len(fb.calls) != 1 || !strings.HasSuffix(fb.calls[0], "|[a b]") || !strings.HasPrefix(fb.calls[0], "brainstorm_reply|5|question|T|Q?") {
		t.Fatalf("calls: %v", fb.calls)
	}
	// an ordinary agent does not have the tool
	if allowed(Caller{AgentID: 1, IsLead: true}, "brainstorm_reply") {
		t.Fatal("a regular agent does not have brainstorm_reply")
	}
}
