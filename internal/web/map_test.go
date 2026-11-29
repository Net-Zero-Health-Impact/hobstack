package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"hobstack/internal/cartograph"
	"hobstack/internal/store"
)

func TestMapAPI(t *testing.T) {
	e := setup(t)
	base := func(p store.Project) string { return "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/map" }
	p := e.createProject(t, t.TempDir())
	if code, _ := e.do(t, "POST", base(p), map[string]string{"mode": "full"}); code != http.StatusNotImplemented {
		t.Fatalf("without a manager: %d", code)
	}
	st := &draftStarter{}
	e.srv.SetMap(cartograph.New(st, e.st, func(int64) {}, "http://127.0.0.1:1", t.TempDir()))

	other := store.Project{Name: "Billing", Goal: "Invoices", Workdir: t.TempDir()}
	if _, err := e.st.CreateProject(&other); err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkProjects(p.ID, other.ID); err != nil {
		t.Fatal(err)
	}

	code, raw := e.do(t, "GET", base(p), nil)
	var got struct {
		Diagrams []store.Diagram  `json:"diagrams"`
		Map      store.ProjectMap `json:"map"`
		Stale    map[string]int   `json:"stale"`
		Status   cartograph.Status
		Folders  []struct {
			ID        int64  `json:"id"`
			ProjectID int64  `json:"projectId"`
			Project   string `json:"project"`
		} `json:"folders"`
	}
	json.Unmarshal(raw, &got)
	if code != http.StatusOK || got.Diagrams == nil || len(got.Diagrams) != 0 || got.Map.DrawnAt != nil || got.Status.Running {
		t.Fatalf("empty map: %d %s", code, raw)
	}
	if len(got.Folders) != 2 || got.Folders[1].ProjectID != other.ID || got.Folders[1].Project != "Billing" {
		t.Fatalf("folders: %s", raw)
	}

	if code, _ := e.do(t, "POST", base(p), map[string]string{"mode": "one"}); code != http.StatusBadRequest {
		t.Fatalf("one without key: %d", code)
	}
	if code, _ := e.do(t, "POST", base(p), map[string]string{"mode": "one", "key": "nope"}); code != http.StatusBadRequest {
		t.Fatalf("one with an unknown key: %d", code)
	}
	code, raw = e.do(t, "POST", base(p), map[string]string{"mode": "full"})
	if code != http.StatusAccepted || !strings.Contains(string(raw), `"running":true`) {
		t.Fatalf("start: %d %s", code, raw)
	}
	if args := strings.Join(st.specs[0].Args, " "); !strings.Contains(args, "--add-dir "+other.Workdir) || !strings.Contains(st.specs[0].Prompt, "Billing") {
		t.Fatalf("linked project not in the run: %s", args)
	}
	if code, _ := e.do(t, "POST", base(p), map[string]string{"mode": "full"}); code != http.StatusConflict {
		t.Fatalf("second start: %d", code)
	}
	if code, _ := e.do(t, "POST", base(p)+"/stop", nil); code != http.StatusNoContent {
		t.Fatalf("stop: %d", code)
	}

	e.st.SaveDiagram(store.Diagram{ProjectID: p.ID, Key: "overview", Title: "Overview", Mermaid: "flowchart TD"})
	if code, _ := e.do(t, "DELETE", base(p)+"/diagrams/nope", nil); code != http.StatusNotFound {
		t.Fatalf("delete unknown: %d", code)
	}
	if code, _ := e.do(t, "DELETE", base(p)+"/diagrams/overview", nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
}
