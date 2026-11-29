package web

import (
	"encoding/json"
	"testing"

	"hobstack/internal/store"
)

// GET /api/projects/{id}/skills: the skills enabled in the project (the "/" list in chat); empty = [], not null
func TestProjectSkills(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	url := "/api/projects/" + itoa(p.ID) + "/skills"
	code, raw := e.do(t, "GET", url, nil)
	if code != 200 || string(raw) != "[]\n" && string(raw) != "[]" {
		t.Fatalf("fara skill-uri: %d %q", code, raw)
	}
	it := e.propose(t, store.KindSkill, "review", p.ID, map[string]string{"SKILL.md": "---\nname: review\ndescription: Reviews code\n---\nx\n"},
		func(it *store.LibraryItem) { it.Description = "Reviews code" })
	if code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/publish", map[string]any{"skipTest": true}); code != 200 {
		t.Fatalf("publish: %d %s", code, raw)
	}
	if code, raw := e.do(t, "PUT", "/api/library/"+itoa(it.ID)+"/default", map[string]any{"default": true}); code != 200 {
		t.Fatalf("default: %d %s", code, raw)
	}
	code, raw = e.do(t, "GET", url, nil)
	var got []struct{ Name, Description string }
	json.Unmarshal(raw, &got)
	if code != 200 || len(got) != 1 || got[0].Name != "review" || got[0].Description != "Reviews code" {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _ := e.do(t, "GET", "/api/projects/99999/skills", nil); code != 404 {
		t.Fatalf("proiect inexistent: %d", code)
	}
}
