package store

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func diagram(pid int64, key, title string) Diagram {
	return Diagram{ProjectID: pid, Key: key, Title: title, Mermaid: "flowchart TD\n  a --> b"}
}

func TestSaveDiagramUpsertsByKey(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	d1, err := s.SaveDiagram(diagram(p.ID, "overview", "First"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	d2, err := s.SaveDiagram(diagram(p.ID, "overview", "Second"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListDiagrams(p.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if list[0].Title != "Second" || d2.ID != d1.ID || !list[0].UpdatedAt.After(d1.UpdatedAt) {
		t.Fatalf("upsert: %+v (first %+v)", list[0], d1)
	}
}

func TestSaveDiagramCap(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	for i := range MaxDiagrams {
		if _, err := s.SaveDiagram(diagram(p.ID, fmt.Sprintf("d%d", i), "x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SaveDiagram(diagram(p.ID, "one-more", "x")); !errors.Is(err, ErrTooManyDiagrams) {
		t.Fatalf("13th: %v", err)
	}
	if _, err := s.SaveDiagram(diagram(p.ID, "d5", "replaced")); err != nil {
		t.Fatalf("replace at the cap: %v", err)
	}
	list, _ := s.ListDiagrams(p.ID)
	if len(list) != MaxDiagrams || list[0].Key != "d0" || list[5].Title != "replaced" {
		t.Fatalf("order: %+v", list)
	}
}

func TestDiagramNodesRoundTrip(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	d := diagram(p.ID, "overview", "x")
	d.Nodes = []DiagramNode{{ID: "api", Folder: 3, Path: "cmd/api.go", Line: 12}}
	if _, err := s.SaveDiagram(d); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListDiagrams(p.ID)
	if len(list[0].Nodes) != 1 || list[0].Nodes[0] != d.Nodes[0] {
		t.Fatalf("nodes: %+v", list[0].Nodes)
	}
	if err := s.DeleteDiagram(p.ID, "overview"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDiagram(p.ID, "overview"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestRecordMapRun(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	if m, err := s.GetProjectMap(p.ID); err != nil || m.DrawnAt != nil || m.Model != "" {
		t.Fatalf("empty: %+v %v", m, err)
	}
	if err := s.RecordMapRun(p.ID, "sonnet", 0.42, false, ""); err != nil {
		t.Fatal(err)
	}
	m, _ := s.GetProjectMap(p.ID)
	if m.DrawnAt != nil || m.Model != "sonnet" || m.CostUSD != 0.42 {
		t.Fatalf("partial: %+v", m)
	}
	s.RecordMapRun(p.ID, "opus", 1, true, "")
	m, _ = s.GetProjectMap(p.ID)
	if m.DrawnAt == nil || m.Model != "opus" {
		t.Fatalf("full: %+v", m)
	}
	drawn := *m.DrawnAt
	s.RecordMapRun(p.ID, "opus", 0.1, true, "boom")
	m, _ = s.GetProjectMap(p.ID)
	if !m.DrawnAt.Equal(drawn) || m.LastError != "boom" {
		t.Fatalf("failed: %+v", m)
	}
	s.RecordMapRun(p.ID, "opus", 0.1, false, "")
	if m, _ = s.GetProjectMap(p.ID); m.LastError != "" {
		t.Fatalf("error not cleared: %+v", m)
	}
}

func TestDiagramStaleness(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	if _, err := s.SaveDiagram(diagram(p.ID, "overview", "x")); err != nil {
		t.Fatal(err)
	}
	after, before := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	task := func(title, status string, changes bool, accepted ...time.Time) {
		t.Helper()
		tk := Task{ProjectID: p.ID, Title: title, AssigneeID: lead.ID}
		if err := s.CreateTask(&tk); err != nil {
			t.Fatal(err)
		}
		tk.Status = status
		if err := s.SaveTask(&tk); err != nil {
			t.Fatal(err)
		}
		for _, at := range accepted {
			if err := s.AddTaskEvent(&TaskEvent{TaskID: tk.ID, At: at, Kind: "accepted", Actor: "Lead"}); err != nil {
				t.Fatal(err)
			}
		}
		if changes {
			if err := s.AddTaskChanges([]TaskChange{{TaskID: tk.ID, RunID: "r", Kind: "edit", Tool: "Edit", Path: "a.go"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	task("A", StatusDone, true, after)
	task("B", StatusDone, false, after)
	task("C", StatusDone, true, before)
	task("D", StatusArchived, true, after)
	task("E", StatusDone, true, after, after.Add(time.Minute))
	task("F", StatusQueued, true, after)
	got, err := s.DiagramStaleness(p.ID)
	if err != nil || got["overview"] != 2 {
		t.Fatalf("staleness: %v %v", got, err)
	}
}

func TestDeleteProjectDropsMap(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	s.SaveDiagram(diagram(p.ID, "overview", "x"))
	s.RecordMapRun(p.ID, "sonnet", 0, true, "")
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM project_diagrams) + (SELECT COUNT(*) FROM project_maps)`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows left", n)
	}
}

// a successful full map confirms every diagram: staleness counts from drawn_at when it is newer
func TestStalenessFromDrawnAt(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	s.SaveDiagram(diagram(p.ID, "overview", "x"))
	tk := Task{ProjectID: p.ID, Title: "A", AssigneeID: lead.ID}
	s.CreateTask(&tk)
	tk.Status = StatusDone
	s.SaveTask(&tk)
	s.AddTaskEvent(&TaskEvent{TaskID: tk.ID, Kind: "accepted", Actor: "Lead"})
	s.AddTaskChanges([]TaskChange{{TaskID: tk.ID, RunID: "r", Kind: "edit", Tool: "Edit", Path: "a.go"}})
	if got, _ := s.DiagramStaleness(p.ID); got["overview"] != 1 {
		t.Fatalf("before the refresh: %v", got)
	}
	time.Sleep(2 * time.Millisecond)
	s.RecordMapRun(p.ID, "sonnet", 0, true, "")
	if got, _ := s.DiagramStaleness(p.ID); got["overview"] != 0 {
		t.Fatalf("after the refresh: %v", got)
	}
}
