package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestProjectCategoryAPI(t *testing.T) {
	e := setup(t)
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "Acme", "workdir": t.TempDir(), "category": "  Work  "})
	var p struct {
		ID       int64
		Category string
	}
	json.Unmarshal(raw, &p)
	if code != http.StatusCreated || p.Category != "Work" {
		t.Fatalf("POST: %d %s", code, raw)
	}
	// PUT without category: it stays
	if code, raw := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme 2"}); code != 200 || !strings.Contains(string(raw), `"category":"Work"`) {
		t.Fatalf("PUT fara camp: %d %s", code, raw)
	}
	if code, raw := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "category": ""}); code != 200 || !strings.Contains(string(raw), `"category":""`) {
		t.Fatalf("PUT gol: %d %s", code, raw)
	}
	if code, _ := e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "category": strings.Repeat("c", 41)}); code != http.StatusBadRequest {
		t.Fatalf("categorie prea lunga: %d", code)
	}
	e.do(t, "PUT", "/api/projects/"+itoa(p.ID), map[string]any{"name": "Acme", "category": "Clients"})
	if _, raw := e.do(t, "GET", "/api/projects", nil); !strings.Contains(string(raw), `"category":"Clients"`) {
		t.Fatalf("lista: %s", raw)
	}
}

func TestProjectSessionSettingsAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	path := "/api/projects/" + itoa(p.ID)
	if code, raw := e.do(t, "PUT", path, map[string]any{"name": "Acme", "taskSessions": true, "contextLimit": 200000}); code != 200 {
		t.Fatalf("PUT: %d %s", code, raw)
	}
	_, raw := e.do(t, "GET", path, nil)
	if !strings.Contains(string(raw), `"taskSessions":true`) || !strings.Contains(string(raw), `"contextLimit":200000`) {
		t.Fatalf("GET: %s", raw)
	}
	// PUT without fields: they stay
	e.do(t, "PUT", path, map[string]any{"name": "Acme"})
	if _, raw := e.do(t, "GET", path, nil); !strings.Contains(string(raw), `"taskSessions":true`) || !strings.Contains(string(raw), `"contextLimit":200000`) {
		t.Fatalf("PUT fara campuri: %s", raw)
	}
	// POST saves them too
	code, raw := e.do(t, "POST", "/api/projects", map[string]any{"name": "New", "workdir": t.TempDir(), "taskSessions": true, "contextLimit": 300000})
	if code != http.StatusCreated || !strings.Contains(string(raw), `"taskSessions":true`) || !strings.Contains(string(raw), `"contextLimit":300000`) {
		t.Fatalf("POST: %d %s", code, raw)
	}
	var created struct{ ID int64 }
	json.Unmarshal(raw, &created)
	if _, raw := e.do(t, "GET", "/api/projects/"+itoa(created.ID), nil); !strings.Contains(string(raw), `"contextLimit":300000`) {
		t.Fatalf("POST GET: %s", raw)
	}
	for _, bad := range []int64{-1, 150000, 1000000} {
		if code, _ := e.do(t, "PUT", path, map[string]any{"name": "Acme", "contextLimit": bad}); code != http.StatusBadRequest {
			t.Fatalf("contextLimit %d: %d", bad, code)
		}
	}
	if code, raw := e.do(t, "PUT", path, map[string]any{"name": "Acme", "taskSessions": false, "contextLimit": 0}); code != 200 ||
		!strings.Contains(string(raw), `"taskSessions":false`) || !strings.Contains(string(raw), `"contextLimit":0`) {
		t.Fatalf("oprire: %d %s", code, raw)
	}
	// the agent's context shows up in the project view
	w := e.addWorker(t, p.ID, "Rook")
	if err := e.st.SetAgentContext(w.ID, 182000, 1000000); err != nil {
		t.Fatal(err)
	}
	if _, raw := e.do(t, "GET", path, nil); !strings.Contains(string(raw), `"contextTokens":182000`) || !strings.Contains(string(raw), `"contextWindow":1000000`) {
		t.Fatalf("agent: %s", raw)
	}
}
