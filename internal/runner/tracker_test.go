package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func denialsOf(line string) []Denial {
	var tr tracker
	tr.observe([]byte(line))
	return tr.outcome("r", nil, false).Denials
}

func TestTrackerDenials(t *testing.T) {
	d := denialsOf(`{"type":"result","permission_denials":[` +
		`{"tool_name":"Bash","tool_input":{"command":"ls /","description":"x"}},` +
		`{"tool_name":"Edit","tool_input":{"file_path":"/a/b.go","old_string":"x"}},` +
		`{"tool_name":"Foo","tool_input":{"a":1}}]}`)
	if len(d) != 3 || d[0] != (Denial{"Bash", "ls /", "ls /"}) || d[1] != (Denial{"Edit", "/a/b.go", ""}) || d[2] != (Denial{"Foo", `{"a":1}`, ""}) {
		t.Fatalf("%+v", d)
	}
	if d := denialsOf(`{"type":"result","result":"ok"}`); d != nil {
		t.Fatalf("%+v", d)
	}
	long := strings.Repeat("x", 200)
	d = denialsOf(`{"type":"result","is_error":true,"permission_denials":[{"tool_name":"Bash","tool_input":{"command":"` + long + `"}}]}`)
	if len(d) != 1 || d[0].Detail != long[:120]+"..." {
		t.Fatalf("%+v", d)
	}
}

func TestTrackerTokens(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"result","total_cost_usd":0.5,"usage":{"input_tokens":8,"cache_creation_input_tokens":100,"cache_read_input_tokens":1000,"output_tokens":20}}`))
	if o := tr.outcome("r", nil, false); o.Tokens != 1128 || o.CostUSD != 0.5 {
		t.Fatalf("%+v", o)
	}
}

func TestLogTokens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "r.jsonl")
	os.WriteFile(path, []byte(`{"type":"system"}`+"\n"+`{"type":"result","usage":{"input_tokens":1,"output_tokens":2}}`+"\n"), 0o644)
	if n, ok := LogTokens(path); !ok || n != 3 {
		t.Fatalf("%d %v", n, ok)
	}
	os.WriteFile(path, []byte(`{"type":"assistant"}`+"\n"), 0o644)
	if _, ok := LogTokens(path); ok {
		t.Fatal("log without a result")
	}
	if _, ok := LogTokens(filepath.Join(dir, "missing.jsonl")); ok {
		t.Fatal("log missing")
	}
}

func TestDenialKeepsFullCommand(t *testing.T) {
	long := strings.Repeat("a", 200) + " && git push"
	line := `{"type":"result","permission_denials":[{"tool_name":"Bash","tool_input":{"command":` + strconv.Quote(long) + `}}]}`
	d := denialsOf(line)
	if len(d) != 1 || d[0].Command != long || !strings.HasSuffix(d[0].Detail, "...") || len([]rune(d[0].Detail)) != 123 {
		t.Fatalf("%+v", d)
	}
}

// rate_limit_event: the account limits (5 hours and weekly), taken from a real log
func TestTrackerRateLimit(t *testing.T) {
	var tr tracker
	if o := tr.outcome("r", nil, false); o.RateLimit != nil {
		t.Fatalf("no event: %+v", o.RateLimit)
	}
	tr.observe([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1791556800,"rateLimitType":"five_hour","overageStatus":"rejected","overageDisabledReason":"org_level_disabled","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.05,"resetsAt":1791556800},"seven_day":{"utilization":0.46,"resetsAt":1791788400}}},"uuid":"0190d7e0","session_id":"71612d81"}`))
	tr.observe([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","unifiedWindows":{"five_hour":{"utilization":0.81,"resetsAt":1791556800},"seven_day":{"utilization":0.47,"resetsAt":1791788400}}}}`))
	o := tr.outcome("r", nil, true) // a stopped run also reports the limits
	rl := o.RateLimit
	if rl == nil || rl.Status != "allowed_warning" || rl.FiveHourUsed != 0.81 || rl.SevenDayUsed != 0.47 ||
		rl.FiveHourResets.Unix() != 1791556800 || rl.SevenDayResets.Unix() != 1791788400 {
		t.Fatalf("%+v", rl)
	}
}

func TestTrackerContextFromLastAssistant(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":2,"cache_creation_input_tokens":2468,"cache_read_input_tokens":683630,"output_tokens":16}}}`))
	tr.observe([]byte(`{"type":"assistant","message":{"id":"m2","usage":{"input_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":700000,"output_tokens":9}}}`))
	if o := tr.outcome("r", nil, false); o.ContextTokens != 700105 {
		t.Fatalf("%+v", o)
	}
}

func TestTrackerContextWindow(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"result","modelUsage":{` +
		`"claude-haiku-5-5":{"outputTokens":10,"contextWindow":200000},` +
		`"claude-opus-5-5":{"outputTokens":5000,"contextWindow":1000000}}}`))
	if o := tr.outcome("r", nil, false); o.ContextWindow != 1000000 {
		t.Fatalf("%+v", o)
	}
}

func TestTrackerNoContext(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"result","result":"ok"}`))
	if o := tr.outcome("r", nil, false); o.ContextTokens != 0 || o.ContextWindow != 0 {
		t.Fatalf("%+v", o)
	}
}

// an assistant message with zero usage (e.g. a synthetic error) does not erase the measured context
func TestTrackerContextIgnoresZeroUsage(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":5,"cache_creation_input_tokens":100,"cache_read_input_tokens":700000,"output_tokens":9}}}`))
	tr.observe([]byte(`{"type":"assistant","message":{"id":"m2","usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`))
	if o := tr.outcome("r", nil, false); o.ContextTokens != 700105 {
		t.Fatalf("%+v", o)
	}
}

func TestTrackerNeedsAuth(t *testing.T) {
	var tr tracker
	tr.observe([]byte(`{"type":"system","subtype":"init","mcp_servers":[{"name":"hobstack","status":"connected"},{"name":"atlassian-mcp-server","status":"needs-auth"}]}`))
	tr.observe([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`))
	o := tr.outcome("r", nil, false)
	if len(o.NeedsAuth) != 1 || o.NeedsAuth[0] != "atlassian-mcp-server" {
		t.Fatalf("%+v", o.NeedsAuth)
	}
}
