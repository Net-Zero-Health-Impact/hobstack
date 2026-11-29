package web

import (
	"encoding/json"
	"strings"
	"testing"

	"hobstack/internal/store"
)

// publishedMCP: a published MCP server (with the TOKEN key), proposed from project pid.
func (e *libEnv) publishedMCP(t *testing.T, pid int64, name string) store.LibraryItem {
	t.Helper()
	it := e.propose(t, store.KindMCP, name, pid, nil, func(it *store.LibraryItem) {
		it.Transport, it.Command, it.Args, it.Secrets, it.MadeBy = "local", "npx", []string{"-y", name}, []string{"TOKEN"}, "You"
	})
	if code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/publish", map[string]any{"skipTest": true}); code != 200 {
		t.Fatalf("publish: %d %s", code, raw)
	}
	return it
}

func TestLibraryDefaultAPI(t *testing.T) {
	e := setupLib(t)
	p := e.project(t)
	it := e.publishedMCP(t, p.ID, "gh")
	path := "/api/library/" + itoa(it.ID) + "/default"

	code, raw := e.do(t, "PUT", path, map[string]any{"default": true, "secrets": map[string]string{"TOKEN": "global-secret-123"}})
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	var v struct {
		IsDefault         bool     `json:"isDefault"`
		DefaultSecretsSet []string `json:"defaultSecretsSet"`
		OffIn             int      `json:"offIn"`
	}
	json.Unmarshal(raw, &v)
	if !v.IsDefault || len(v.DefaultSecretsSet) != 1 || v.DefaultSecretsSet[0] != "TOKEN" {
		t.Fatalf("%s", raw)
	}
	for _, url := range []string{"/api/library/" + itoa(it.ID), "/api/library", "/api/projects/" + itoa(p.ID) + "/library"} {
		if _, body := e.do(t, "GET", url, nil); strings.Contains(string(body), "global-secret-123") {
			t.Fatalf("the global key leaks in %s", url)
		}
	}
	if code, raw = e.do(t, "PUT", path, map[string]any{"clear": []string{"TOKEN"}}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	json.Unmarshal(raw, &v)
	if !v.IsDefault || len(v.DefaultSecretsSet) != 0 {
		t.Fatalf("clear: %s", raw)
	}
	if code, _ := e.do(t, "PUT", path, map[string]any{"secrets": map[string]string{"NOPE": "x"}}); code != 400 {
		t.Fatalf("unknown name: %d", code)
	}
	prop := e.propose(t, store.KindSkill, "draft", p.ID, map[string]string{"SKILL.md": "x"}, nil)
	if code, _ := e.do(t, "PUT", "/api/library/"+itoa(prop.ID)+"/default", map[string]any{"default": true}); code != 409 {
		t.Fatalf("unpublished: %d", code)
	}
}

// turning the flag on for a skill closes the "wanted the skill" cards in the projects that receive it
func TestLibraryDefaultClosesSkillCards(t *testing.T) {
	e := setupLib(t)
	src := e.project(t)
	it := e.propose(t, store.KindSkill, "claude-api", src.ID, map[string]string{"SKILL.md": "x"}, nil)
	if code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/publish", nil); code != 200 {
		t.Fatalf("publish: %d %s", code, raw)
	}
	p := e.project(t)
	w := e.addWorker(t, p.ID, "Atlas")
	e.st.RecordAccessDenial(p.ID, w.ID, nil, "Skill", `{"skill":"claude-api"}`, "")
	if acc := e.skillAccess(t, p.ID); len(acc) != 1 {
		t.Fatalf("%+v", acc)
	}
	if code, raw := e.do(t, "PUT", "/api/library/"+itoa(it.ID)+"/default", map[string]any{"default": true}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if acc := e.skillAccess(t, p.ID); len(acc) != 0 {
		t.Fatalf("the card stays: %+v", acc)
	}
}

type projectLibRow struct {
	Item struct {
		ID int64 `json:"id"`
	} `json:"item"`
	Installed   bool   `json:"installed"`
	Enabled     bool   `json:"enabled"`
	FromDefault bool   `json:"fromDefault"`
	Version     string `json:"version"`
	Secrets     []struct {
		Name   string `json:"name"`
		Set    bool   `json:"set"`
		Global bool   `json:"global"`
	} `json:"secrets"`
}

func (e *libEnv) projectLibRow(t *testing.T, pid, itemID int64) projectLibRow {
	t.Helper()
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(pid)+"/library", nil)
	var rows []projectLibRow
	json.Unmarshal(raw, &rows)
	for _, r := range rows {
		if r.Item.ID == itemID {
			return r
		}
	}
	t.Fatalf("item %d is missing: %s", itemID, raw)
	return projectLibRow{}
}

func TestProjectLibraryDefaultToggle(t *testing.T) {
	e := setupLib(t)
	src := e.project(t)
	it := e.publishedMCP(t, src.ID, "gh")
	e.do(t, "PUT", "/api/library/"+itoa(it.ID)+"/default", map[string]any{"default": true})
	p := e.project(t)
	if r := e.projectLibRow(t, p.ID, it.ID); !r.Installed || !r.Enabled || !r.FromDefault || r.Version == "" {
		t.Fatalf("%+v", r)
	}
	path := "/api/projects/" + itoa(p.ID) + "/library/" + itoa(it.ID)
	if code, raw := e.do(t, "PUT", path, map[string]any{"installed": false}); code != 204 {
		t.Fatalf("%d %s", code, raw)
	}
	if r := e.projectLibRow(t, p.ID, it.ID); r.Enabled || r.FromDefault {
		t.Fatalf("turned off: %+v", r)
	}
	eff, _ := e.st.EffectiveInstalls(p.ID)
	if len(eff) != 1 || eff[0].Enabled {
		t.Fatalf("%+v", eff)
	}
	if code, raw := e.do(t, "PUT", path, map[string]any{"installed": true}); code != 204 {
		t.Fatalf("%d %s", code, raw)
	}
	if r := e.projectLibRow(t, p.ID, it.ID); !r.Enabled || !r.FromDefault {
		t.Fatalf("turned back on: %+v", r)
	}
	if l, _ := e.st.ListInstalls(p.ID); len(l) != 0 {
		t.Fatalf("the row should have been deleted: %+v", l)
	}
}

func TestProjectLibraryGlobalSecretView(t *testing.T) {
	e := setupLib(t)
	src := e.project(t)
	it := e.publishedMCP(t, src.ID, "gh")
	e.do(t, "PUT", "/api/library/"+itoa(it.ID)+"/default", map[string]any{"default": true, "secrets": map[string]string{"TOKEN": "g"}})
	p := e.project(t)
	if r := e.projectLibRow(t, p.ID, it.ID); len(r.Secrets) != 1 || !r.Secrets[0].Global || r.Secrets[0].Set {
		t.Fatalf("%+v", r)
	}
	path := "/api/projects/" + itoa(p.ID) + "/library/" + itoa(it.ID)
	if code, raw := e.do(t, "PUT", path, map[string]any{"secrets": map[string]string{"TOKEN": "own"}}); code != 204 {
		t.Fatalf("%d %s", code, raw)
	}
	if r := e.projectLibRow(t, p.ID, it.ID); !r.Secrets[0].Set {
		t.Fatalf("%+v", r)
	}
}

// an off switch stays off even when the flag is removed: the row shows up unticked, and unticking it does not delete it
func TestProjectLibraryOptOutSurvivesFlagOff(t *testing.T) {
	e := setupLib(t)
	src := e.project(t)
	it := e.publishedMCP(t, src.ID, "gh")
	def := "/api/library/" + itoa(it.ID) + "/default"
	e.do(t, "PUT", def, map[string]any{"default": true})
	p := e.project(t)
	path := "/api/projects/" + itoa(p.ID) + "/library/" + itoa(it.ID)
	e.do(t, "PUT", path, map[string]any{"installed": false})
	e.do(t, "PUT", def, map[string]any{"default": false})
	if r := e.projectLibRow(t, p.ID, it.ID); r.Installed || r.Enabled {
		t.Fatalf("turned off, no flag: %+v", r)
	}
	if code, raw := e.do(t, "PUT", path, map[string]any{"installed": false}); code != 204 {
		t.Fatalf("%d %s", code, raw)
	}
	e.do(t, "PUT", def, map[string]any{"default": true})
	eff, _ := e.st.EffectiveInstalls(p.ID)
	if len(eff) != 1 || eff[0].Enabled {
		t.Fatalf("the turn-off was lost: %+v", eff)
	}
}

// an off default does not show "Update to vX" (the button would turn it back on)
func TestProjectLibraryNoUpdateOnOptOut(t *testing.T) {
	e := setupLib(t)
	src := e.project(t)
	it := e.propose(t, store.KindSkill, "ro-copy", src.ID, map[string]string{"SKILL.md": "v1"}, nil)
	e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/publish", nil)
	e.do(t, "PUT", "/api/library/"+itoa(it.ID)+"/default", map[string]any{"default": true})
	p := e.project(t)
	e.do(t, "PUT", "/api/projects/"+itoa(p.ID)+"/library/"+itoa(it.ID), map[string]any{"installed": false})
	e.writeProposal(t, it.ID, map[string]string{"SKILL.md": "v2"})
	if code, raw := e.do(t, "POST", "/api/library/"+itoa(it.ID)+"/publish", nil); code != 200 {
		t.Fatalf("publish v2: %d %s", code, raw)
	}
	_, raw := e.do(t, "GET", "/api/projects/"+itoa(p.ID)+"/library", nil)
	var rows []struct {
		Item   struct{ ID int64 } `json:"item"`
		Update bool               `json:"updateAvailable"`
	}
	json.Unmarshal(raw, &rows)
	for _, r := range rows {
		if r.Item.ID == it.ID && r.Update {
			t.Fatalf("update on a turned-off default: %s", raw)
		}
	}
}
