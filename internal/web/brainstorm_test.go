package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hobstack/internal/config"
	"hobstack/internal/store"
)

// makeTopic: a topic created directly in the store, without the first round that POST /brainstorm starts (the tests
// start their own rounds); creation through the API is in TestBrainstormTopicAPI and TestCreateTopicStartsFirstRound
func (e *env) makeTopic(t *testing.T, pid int64, name string, agents ...int64) store.BrainstormTopic {
	t.Helper()
	tp := store.BrainstormTopic{ProjectID: pid, Name: name, Description: "d", Participants: agents}
	if err := e.st.CreateTopic(&tp); err != nil {
		t.Fatalf("topic: %v", err)
	}
	return tp
}

// apiTopic: a topic created through the API (with the first round started)
func (e *env) apiTopic(t *testing.T, pid int64, name string, agents ...int64) store.BrainstormTopic {
	t.Helper()
	code, raw := e.do(t, "POST", "/api/projects/"+itoa(pid)+"/brainstorm", map[string]any{"name": name, "description": "d", "participants": agents})
	if code != http.StatusCreated {
		t.Fatalf("topic: %d %s", code, raw)
	}
	var tp store.BrainstormTopic
	json.Unmarshal(raw, &tp)
	return tp
}

func TestBrainstormTopicAPI(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	other := e.createProject(t, t.TempDir())
	b := e.addWorker(t, other.ID, "Bob")
	base := "/api/projects/" + itoa(p.ID) + "/brainstorm"

	tp := e.apiTopic(t, p.ID, "Pricing", a.ID)
	if code, _ := e.do(t, "POST", base, map[string]any{"name": "Pricing", "participants": []int64{a.ID}}); code != http.StatusConflict {
		t.Fatalf("duplicate name: %d", code)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"name": "Other", "participants": []int64{b.ID}}); code != http.StatusBadRequest {
		t.Fatalf("participant from another project: %d", code)
	}
	if code, _ := e.do(t, "POST", base, map[string]any{"name": "Empty", "participants": []int64{}}); code != http.StatusBadRequest {
		t.Fatalf("no participants: %d", code)
	}
	code, raw := e.do(t, "GET", base, nil)
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, raw)
	}
	var list struct {
		Topics []struct {
			ID            int64 `json:"id"`
			OpenQuestions int   `json:"openQuestions"`
		} `json:"topics"`
		OpenQuestions int `json:"openQuestions"`
	}
	json.Unmarshal(raw, &list)
	if len(list.Topics) != 1 || list.Topics[0].ID != tp.ID || list.Topics[0].OpenQuestions != 0 || list.OpenQuestions != 0 {
		t.Fatalf("list: %s", raw)
	}
	// PATCH: archiving
	if code, raw := e.do(t, "PATCH", "/api/brainstorm/"+itoa(tp.ID), map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("patch: %d %s", code, raw)
	}
	if got, _ := e.st.GetTopic(tp.ID); !got.Archived || got.Name != "Pricing" {
		t.Fatalf("after patch: %+v", got)
	}
	if code, _ := e.do(t, "GET", "/api/brainstorm/9999", nil); code != http.StatusNotFound {
		t.Fatalf("missing topic: %d", code)
	}
}

func TestBrainstormRoundWithFiles(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	b := e.addWorker(t, p.ID, "Bob")
	tp := e.makeTopic(t, p.ID, "Logo", a.ID, b.ID)
	png := []byte("\x89PNG\r\n\x1a\n0000")
	code, raw := upload(t, e, "/api/brainstorm/"+itoa(tp.ID)+"/rounds", map[string]string{"text": "ideas please"}, map[string][]byte{"mock.png": png}, true)
	if code != http.StatusCreated {
		t.Fatalf("round: %d %s", code, raw)
	}
	var made struct {
		Round store.BrainstormRound  `json:"round"`
		Cards []store.BrainstormCard `json:"cards"`
	}
	json.Unmarshal(raw, &made)
	if len(made.Cards) != 2 || made.Cards[0].Status != store.CardWaiting {
		t.Fatalf("cards: %s", raw)
	}
	code, raw = e.do(t, "GET", "/api/brainstorm/"+itoa(tp.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("get: %d %s", code, raw)
	}
	var got struct {
		Files  []store.BrainstormFile `json:"files"`
		Rounds []struct {
			Text  string `json:"text"`
			Cards []struct {
				AgentName string `json:"agentName"`
				Busy      string `json:"busy"`
			} `json:"cards"`
		} `json:"rounds"`
	}
	json.Unmarshal(raw, &got)
	if len(got.Files) != 1 || got.Files[0].Name != "mock.png" || len(got.Rounds) != 1 || len(got.Rounds[0].Cards) != 2 || got.Rounds[0].Cards[0].AgentName == "" {
		t.Fatalf("detail: %s", raw)
	}
	dir := filepath.Join(config.ProjectBrainstormDir(e.dirs.Projects, p.ID), itoa(tp.ID))
	// Stored does not come out of the API: we read it from the store
	sf, err := e.st.GetTopicFile(got.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, sf.Stored)); err != nil || string(data) != string(png) {
		t.Fatalf("file on disk: %v", err)
	}
	// download
	res, err := http.Get(e.ts.URL + "/api/brainstorm/" + itoa(tp.ID) + "/files/" + itoa(got.Files[0].ID))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("serve: %v %v", err, res)
	}
	res.Body.Close()
	// deletion
	if code, _ := e.do(t, "DELETE", "/api/brainstorm/"+itoa(tp.ID)+"/files/"+itoa(got.Files[0].ID), nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, sf.Stored)); !os.IsNotExist(err) {
		t.Fatalf("the file should have been deleted: %v", err)
	}
	// no traces of staging
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("left in %s: %v", dir, entries)
	}
}

func TestBrainstormSaveOverwrites(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	tp := e.makeTopic(t, p.ID, "Big Plan", a.ID)
	_, cards, err := e.tm.NewRound(tp.ID, "go")
	if err != nil {
		t.Fatal(err)
	}
	save := func() string {
		code, raw := e.do(t, "POST", "/api/brainstorm/"+itoa(tp.ID)+"/save", nil)
		if code != http.StatusOK {
			t.Fatalf("save: %d %s", code, raw)
		}
		var out struct{ Name string }
		json.Unmarshal(raw, &out)
		return out.Name
	}
	name := save()
	if name != "brainstorm-"+itoa(tp.ID)+"-big-plan.md" {
		t.Fatalf("name: %q", name)
	}
	if err := e.st.FinishCard(cards[0].ID, store.CardIdea, "Golden Idea", "text", "", nil); err != nil {
		t.Fatal(err)
	}
	if code, raw := e.do(t, "POST", "/api/brainstorm/cards/"+itoa(cards[0].ID)+"/pick", nil); code != http.StatusNoContent {
		t.Fatalf("pick: %d %s", code, raw)
	}
	save()
	files, _ := e.st.ListProjectFiles(p.ID)
	n := 0
	for _, f := range files {
		if f.Name == name {
			n++
			data, err := os.ReadFile(filepath.Join(config.ProjectFilesDir(e.dirs.Projects, p.ID), f.Stored))
			if err != nil || !strings.Contains(string(data), "Golden Idea") || f.Size != int64(len(data)) {
				t.Fatalf("content: %v %q size=%d", err, data, f.Size)
			}
		}
	}
	if n != 1 {
		t.Fatalf("files: %d", n)
	}
	// writing through a temporary file + rename leaves no traces
	entries, _ := os.ReadDir(config.ProjectFilesDir(e.dirs.Projects, p.ID))
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".save-") {
			t.Fatalf("temp file left: %s", en.Name())
		}
	}
}

func TestBrainstormCardConflicts(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	b := e.addWorker(t, p.ID, "Bob")
	tp := e.makeTopic(t, p.ID, "X", a.ID, b.ID)
	_, cards, err := e.tm.NewRound(tp.ID, "go")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishCard(cards[0].ID, store.CardIdea, "Idea", "t", "", nil); err != nil {
		t.Fatal(err)
	}
	card := func(id int64, action string) string { return "/api/brainstorm/cards/" + itoa(id) + "/" + action }
	if code, _ := e.do(t, "POST", card(cards[0].ID, "answer"), map[string]string{"answer": "yes"}); code != http.StatusConflict {
		t.Fatalf("answer on idea: %d", code)
	}
	if code, _ := e.do(t, "POST", card(cards[1].ID, "pick"), nil); code != http.StatusConflict {
		t.Fatalf("pick on waiting: %d", code)
	}
}

// doneIdeas makes two finished ideas in the topic (a, b) and returns them.
func (e *env) doneIdeas(t *testing.T, tp store.BrainstormTopic) (int64, int64) {
	t.Helper()
	_, cards, err := e.tm.NewRound(tp.ID, "go")
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range cards[:2] {
		if err := e.st.FinishCard(c.ID, store.CardIdea, []string{"Alpha", "Beta"}[i], "t", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	return cards[0].ID, cards[1].ID
}

func TestCombineEndpoint(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	b := e.addWorker(t, p.ID, "Bob")
	out := e.addWorker(t, p.ID, "Out")
	tp := e.makeTopic(t, p.ID, "C", a.ID, b.ID)
	other := e.makeTopic(t, p.ID, "D", a.ID, b.ID)
	ia, ib := e.doneIdeas(t, tp)
	url := "/api/brainstorm/" + itoa(tp.ID) + "/combine"
	code, raw := e.do(t, "POST", url, map[string]any{"a": ia, "b": ib, "agentId": a.ID})
	if code != http.StatusCreated {
		t.Fatalf("combine: %d %s", code, raw)
	}
	var c store.BrainstormCard
	json.Unmarshal(raw, &c)
	if c.SourceA == nil || *c.SourceA != ia || c.SourceB == nil || *c.SourceB != ib {
		t.Fatalf("sources: %s", raw)
	}
	// a question is not combined
	_, cards, _ := e.tm.NewRound(tp.ID, "more")
	if err := e.st.FinishCard(cards[0].ID, store.CardQuestion, "Q?", "t", "", []string{"x", "y"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, "POST", url, map[string]any{"a": ia, "b": cards[0].ID, "agentId": a.ID}); code != http.StatusConflict {
		t.Fatalf("question: %d", code)
	}
	if code, _ := e.do(t, "POST", url, map[string]any{"a": ia, "b": ib, "agentId": out.ID}); code != http.StatusBadRequest {
		t.Fatalf("non-participant: %d", code)
	}
	// the topic in the URL differs from the cards'
	if code, _ := e.do(t, "POST", "/api/brainstorm/"+itoa(other.ID)+"/combine", map[string]any{"a": ia, "b": ib, "agentId": a.ID}); code != http.StatusConflict {
		t.Fatalf("other topic: %d", code)
	}
}

func TestEditEndpoint(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	b := e.addWorker(t, p.ID, "Bob")
	tp := e.makeTopic(t, p.ID, "E", a.ID, b.ID)
	ia, ib := e.doneIdeas(t, tp)
	comb, err := e.tm.Combine(tp.ID, ia, ib, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishCard(comb.ID, store.CardIdea, "Both", "t", "", nil); err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"title": "Better", "text": "new text"}
	if code, raw := e.do(t, "POST", "/api/brainstorm/cards/"+itoa(comb.ID)+"/edit", body); code != http.StatusNoContent {
		t.Fatalf("edit: %d %s", code, raw)
	}
	if got, _ := e.st.GetCard(comb.ID); got.Title != "Better" || !got.Edited {
		t.Fatalf("after edit: %+v", got)
	}
	if code, _ := e.do(t, "POST", "/api/brainstorm/cards/"+itoa(ia)+"/edit", body); code != http.StatusConflict {
		t.Fatalf("edit on a normal card: %d", code)
	}
}

func TestTopicCombinedShape(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	b := e.addWorker(t, p.ID, "Bob")
	tp := e.makeTopic(t, p.ID, "S", a.ID, b.ID)
	ia, ib := e.doneIdeas(t, tp)
	comb, err := e.tm.Combine(tp.ID, ia, ib, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	code, raw := e.do(t, "GET", "/api/brainstorm/"+itoa(tp.ID), nil)
	if code != http.StatusOK {
		t.Fatalf("get: %d %s", code, raw)
	}
	type cv struct {
		ID           int64  `json:"id"`
		MergedInto   *int64 `json:"mergedInto"`
		CombinedFrom []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"combinedFrom"`
	}
	var got struct {
		Rounds []struct{ Cards, Combined []cv } `json:"rounds"`
	}
	json.Unmarshal(raw, &got)
	if len(got.Rounds) != 1 {
		t.Fatalf("rounds: %s", raw)
	}
	r := got.Rounds[0]
	if len(r.Cards) != 2 || len(r.Combined) != 1 || r.Combined[0].ID != comb.ID {
		t.Fatalf("shape: %s", raw)
	}
	for _, c := range r.Cards {
		if c.MergedInto == nil || *c.MergedInto != comb.ID {
			t.Fatalf("mergedInto: %s", raw)
		}
	}
	cf := r.Combined[0].CombinedFrom
	if len(cf) != 2 || cf[0].Title != "Alpha" || cf[1].Title != "Beta" || cf[0].ID != ia {
		t.Fatalf("combinedFrom: %s", raw)
	}
}

// "Create topic" starts the first round by itself: the description is the first message (without a description, an invitation)
func TestCreateTopicStartsFirstRound(t *testing.T) {
	e := setup(t)
	p := e.createProject(t, t.TempDir())
	a := e.addWorker(t, p.ID, "Ana")
	tp := e.apiTopic(t, p.ID, "Pricing", a.ID)
	rounds, err := e.st.TopicRounds(tp.ID)
	if err != nil || len(rounds) != 1 || rounds[0].Text != "d" {
		t.Fatalf("%v %+v", err, rounds)
	}
	code, raw := e.do(t, "POST", "/api/projects/"+itoa(p.ID)+"/brainstorm", map[string]any{"name": "Naming", "participants": []int64{a.ID}})
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	var t2 store.BrainstormTopic
	json.Unmarshal(raw, &t2)
	if rounds, _ = e.st.TopicRounds(t2.ID); len(rounds) != 1 || rounds[0].Text != `Share your first ideas on "Naming".` {
		t.Fatalf("no description: %+v", rounds)
	}
}
