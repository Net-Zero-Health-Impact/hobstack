package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMemoryAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	base := "/api/projects/" + itoa(p.ID) + "/memory"
	code, raw := e.do(t, "POST", base, map[string]any{"key": "UI Dates", "summary": "DD.MM.YYYY", "body": "everywhere", "locked": true})
	if code != 201 {
		t.Fatalf("create: %d %s", code, raw)
	}
	var m struct {
		ID         int64  `json:"id"`
		Key        string `json:"key"`
		Locked     bool   `json:"locked"`
		AuthorName string `json:"authorName"`
	}
	json.Unmarshal(raw, &m)
	if m.Key != "ui-dates" || !m.Locked || m.AuthorName != "You" {
		t.Fatalf("%s", raw)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"key": "ui-dates", "summary": "x"}); code != 409 {
		t.Fatalf("duplicate: %d", code)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"key": "a/b", "summary": "x"}); code != 400 {
		t.Fatalf("bad key: %d", code)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"key": "a.b", "summary": " "}); code != 400 {
		t.Fatalf("empty summary: %d", code)
	}
	one := "/api/memory/" + itoa(m.ID)
	if code, raw := e.do(t, "PUT", one, map[string]any{"summary": "DD.MM.YYYY always", "body": ""}); code != 200 || !strings.Contains(string(raw), "always") {
		t.Fatalf("edit locked: %d %s", code, raw)
	}
	if code, _ := e.do(t, "PUT", one+"/lock", map[string]any{"locked": false}); code != 204 {
		t.Fatalf("unlock: %d", code)
	}
	if code, _ := e.do(t, "DELETE", one, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	_, raw = e.do(t, "GET", base, nil)
	if strings.Contains(string(raw), "ui-dates") {
		t.Fatalf("deleted still listed: %s", raw)
	}
	_, raw = e.do(t, "GET", base+"?deleted=1", nil)
	if !strings.Contains(string(raw), "ui-dates") {
		t.Fatalf("deleted list: %s", raw)
	}
	if code, _ := e.do(t, "POST", one+"/restore", nil); code != 204 {
		t.Fatalf("restore: %d", code)
	}
	_, raw = e.do(t, "GET", one+"/history", nil)
	var h []struct{ Action string }
	json.Unmarshal(raw, &h)
	var acts []string
	for _, v := range h {
		acts = append(acts, v.Action)
	}
	if strings.Join(acts, ",") != "restore,forget,unlock,set,lock,set" {
		t.Fatalf("history: %v", acts)
	}
	if code, _ := e.do(t, "GET", "/api/memory/999/history", nil); code != 404 {
		t.Fatalf("missing: %d", code)
	}
}

func TestMemoryListInIndex(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	base := "/api/projects/" + itoa(p.ID) + "/memory"
	for i := 0; i < 42; i++ {
		if code, raw := e.do(t, "POST", base, map[string]any{"key": "k" + itoa(int64(i)), "summary": "short"}); code != 201 {
			t.Fatalf("create %d: %d %s", i, code, raw)
		}
	}
	_, raw := e.do(t, "GET", base, nil)
	var list []struct {
		Key     string `json:"key"`
		InIndex bool   `json:"inIndex"`
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 42 {
		t.Fatalf("%v %d", err, len(list))
	}
	in := 0
	for i, m := range list {
		if m.InIndex {
			in++
			if i >= 40 {
				t.Fatalf("row %d in index", i)
			}
		}
	}
	if in != 40 {
		t.Fatalf("in index: %d", in)
	}
}

func TestMemoryTTLAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	base := "/api/projects/" + itoa(p.ID) + "/memory"
	code, raw := e.do(t, "POST", base, map[string]any{"key": "deploy.window", "summary": "Fridays", "ttlDays": 30})
	var m struct {
		ID        int64   `json:"id"`
		TTLDays   int     `json:"ttlDays"`
		ExpiresAt *string `json:"expiresAt"`
	}
	json.Unmarshal(raw, &m)
	if code != 201 || m.TTLDays != 30 || m.ExpiresAt == nil {
		t.Fatalf("create: %d %s", code, raw)
	}
	one := "/api/memory/" + itoa(m.ID)
	code, raw = e.do(t, "PUT", one, map[string]any{"summary": "Fridays", "body": "", "ttlDays": 7})
	m.ExpiresAt = nil
	json.Unmarshal(raw, &m)
	if code != 200 || m.TTLDays != 7 || m.ExpiresAt == nil {
		t.Fatalf("ttl 7: %d %s", code, raw)
	}
	// 	// without ttlDays: it stays
	code, raw = e.do(t, "PUT", one, map[string]any{"summary": "Fridays only", "body": ""})
	json.Unmarshal(raw, &m)
	if code != 200 || m.TTLDays != 7 {
		t.Fatalf("fara camp: %d %s", code, raw)
	}
	if code, _ := e.do(t, "PUT", one, map[string]any{"summary": "x", "body": "", "ttlDays": 91}); code != 400 {
		t.Fatalf("ttl 91: %d", code)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"key": "a.b", "summary": "x", "ttlDays": 91}); code != 400 {
		t.Fatalf("create ttl 91: %d", code)
	}
	code, raw = e.do(t, "PUT", one, map[string]any{"summary": "Fridays only", "body": "", "ttlDays": 0})
	m.ExpiresAt = nil
	json.Unmarshal(raw, &m)
	if code != 200 || m.TTLDays != 0 || m.ExpiresAt != nil {
		t.Fatalf("permanent: %d %s", code, raw)
	}
}
