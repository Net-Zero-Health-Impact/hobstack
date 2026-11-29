package store

import (
	"errors"
	"testing"
)

func newTopic(t *testing.T, s *Store, pid int64, name string, agents ...int64) BrainstormTopic {
	t.Helper()
	tp := BrainstormTopic{ProjectID: pid, Name: name, Participants: agents}
	if err := s.CreateTopic(&tp); err != nil {
		t.Fatal(err)
	}
	return tp
}

func TestBrainstormTopicNameUnique(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	newTopic(t, s, p.ID, "Ideas", lead.ID)
	dup := BrainstormTopic{ProjectID: p.ID, Name: "Ideas"}
	if err := s.CreateTopic(&dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	p2, _ := newProject(t, s)
	newTopic(t, s, p2.ID, "Ideas")
}

func TestBrainstormRoundCards(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID, w.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "first"}
	cards, err := s.AddRound(&r, tp.Participants)
	if err != nil || len(cards) != 2 {
		t.Fatalf("cards=%v err=%v", cards, err)
	}
	for _, c := range cards {
		if c.Status != CardWaiting || c.RoundID != r.ID {
			t.Fatalf("card: %+v", c)
		}
	}
	got, ok, err := s.NextCard(lead.ID, false)
	if err != nil || !ok || got.AgentID != lead.ID {
		t.Fatalf("next: %+v %v %v", got, ok, err)
	}
	r2 := BrainstormRound{TopicID: tp.ID, Text: "second"}
	cards2, _ := s.AddRound(&r2, []int64{lead.ID})
	if err := s.SetCardPriority(cards2[0].ID, true); err != nil {
		t.Fatal(err)
	}
	got, ok, _ = s.NextCard(lead.ID, true)
	if !ok || got.ID != cards2[0].ID {
		t.Fatalf("priority next: %+v", got)
	}
	got, _, _ = s.NextCard(lead.ID, false)
	if got.ID != cards2[0].ID {
		t.Fatalf("priority first: %+v", got)
	}
	if _, ok, _ := s.NextCard(w.ID, true); ok {
		t.Fatal("w n-are card prioritar")
	}
}

func TestBrainstormAnswerOnce(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "x"}
	cards, _ := s.AddRound(&r, tp.Participants)
	q := cards[0]
	if err := s.FinishCard(q.ID, CardQuestion, "Which?", "A or B?", "", []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishCard(q.ID, CardIdea, "t", "x", "", nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("finish twice: %v", err)
	}
	open, _ := s.OpenQuestions(p.ID)
	if open[tp.ID] != 1 {
		t.Fatalf("open = %v", open)
	}
	if err := s.AnswerCard(q.ID, "Yes"); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerCard(q.ID, "No"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second answer: %v", err)
	}
	open, _ = s.OpenQuestions(p.ID)
	if open[tp.ID] != 0 {
		t.Fatalf("open = %v", open)
	}
	got, _ := s.GetCard(q.ID)
	if got.Answer != "Yes" || len(got.Options) != 2 {
		t.Fatalf("card: %+v", got)
	}
	if n, _ := s.QuestionsAsked(r.ID, lead.ID); n != 1 {
		t.Fatalf("asked = %d", n)
	}
}

func TestBrainstormSkipOrphans(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID, w.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "x"}
	cards, _ := s.AddRound(&r, tp.Participants)
	tp.Participants = []int64{lead.ID}
	if err := s.UpdateTopic(tp); err != nil {
		t.Fatal(err)
	}
	n, err := s.SkipOrphanCards(p.ID)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for _, c := range cards {
		got, _ := s.GetCard(c.ID)
		want := CardWaiting
		if c.AgentID == w.ID {
			want = CardSkipped
		}
		if got.Status != want {
			t.Fatalf("agent %d: %s, vreau %s", c.AgentID, got.Status, want)
		}
	}
}

func TestBrainstormSessionsResetOnAccount(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	if err := s.SetBrainstormSession(tp.ID, lead.ID, "sess", "h"); err != nil {
		t.Fatal(err)
	}
	if sid, _, _ := s.BrainstormSession(tp.ID, lead.ID); sid != "sess" {
		t.Fatalf("sid = %q", sid)
	}
	a, _ := s.AddAccount("Work", "tok-1234567890")
	if _, err := s.SetProjectAccount(p.ID, &a.ID, "changed"); err != nil {
		t.Fatal(err)
	}
	if sid, _, _ := s.BrainstormSession(tp.ID, lead.ID); sid != "" {
		t.Fatalf("sid = %q", sid)
	}
}

// Fix: an agent with no tasks but with brainstorming cards stays as history (deleted = 1):
// the chosen ideas do not disappear, the waiting cards become skipped.
func TestBrainstormDeleteAgentKeepsCards(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID, w.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "x"}
	cards, _ := s.AddRound(&r, []int64{w.ID})
	picked := BrainstormCard{TopicID: tp.ID, RoundID: r.ID, AgentID: w.ID, Status: CardDone, Kind: CardIdea, Title: "Rollback", Picked: true}
	if err := s.AddCard(&picked); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(w.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetCard(picked.ID); err != nil || !got.Picked {
		t.Fatalf("ideea aleasa: %+v %v", got, err)
	}
	if a, err := s.GetAgent(w.ID); err != nil || !a.Deleted {
		t.Fatalf("agent: %+v %v", a, err)
	}
	if _, err := s.SkipOrphanCards(p.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetCard(cards[0].ID); got.Status != CardSkipped {
		t.Fatalf("cardul in asteptare: %s", got.Status)
	}
}

// Fix: NextCard does not return the cards of archived topics.
func TestBrainstormNextCardSkipsArchived(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "x"}
	cards, _ := s.AddRound(&r, tp.Participants)
	if err := s.SetCardPriority(cards[0].ID, true); err != nil {
		t.Fatal(err)
	}
	tp.Archived = true
	if err := s.UpdateTopic(tp); err != nil {
		t.Fatal(err)
	}
	for _, prio := range []bool{false, true} {
		if c, ok, err := s.NextCard(lead.ID, prio); err != nil || ok {
			t.Fatalf("priority=%v: %+v %v %v", prio, c, ok, err)
		}
	}
}

// Fix: the answer and the next card are saved together; on error neither remains.
func TestBrainstormAnswerWithFollowUp(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "x"}
	cards, _ := s.AddRound(&r, tp.Participants)
	q := cards[0]
	if err := s.FinishCard(q.ID, CardQuestion, "Which?", "A or B?", "", []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER no_cards BEFORE INSERT ON brainstorm_cards BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AnswerCardWithFollowUp(q.ID, "A"); err == nil {
		t.Fatal("fara eroare cu insert-ul blocat")
	}
	if got, _ := s.GetCard(q.ID); got.Answer != "" {
		t.Fatalf("raspunsul a ramas fara cardul urmator: %q", got.Answer)
	}
	if _, err := s.db.Exec(`DROP TRIGGER no_cards`); err != nil {
		t.Fatal(err)
	}
	next, err := s.AnswerCardWithFollowUp(q.ID, "A")
	if err != nil {
		t.Fatal(err)
	}
	if next.Status != CardWaiting || next.FollowsID == nil || *next.FollowsID != q.ID || next.AgentID != lead.ID || next.RoundID != r.ID {
		t.Fatalf("cardul urmator: %+v", next)
	}
	if got, _ := s.GetCard(q.ID); got.Answer != "A" {
		t.Fatalf("raspuns: %q", got.Answer)
	}
	if _, err := s.AnswerCardWithFollowUp(q.ID, "B"); !errors.Is(err, ErrConflict) {
		t.Fatalf("al doilea raspuns: %v", err)
	}
}

// combCard adds a card (normal or combined) with the given status.
func combCard(t *testing.T, s *Store, tp BrainstormTopic, roundID, agent int64, status string, a, b *int64) BrainstormCard {
	t.Helper()
	c := BrainstormCard{TopicID: tp.ID, RoundID: roundID, AgentID: agent, Status: status, Kind: "idea", Title: "t", Text: "x", SourceA: a, SourceB: b}
	if err := s.AddCard(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAddCardWithSources(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "r"}
	if _, err := s.AddRound(&r, nil); err != nil {
		t.Fatal(err)
	}
	a := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	b := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	c := combCard(t, s, tp, r.ID, lead.ID, CardWaiting, &a.ID, &b.ID)
	got, err := s.GetCard(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SourceA == nil || *got.SourceA != a.ID || got.SourceB == nil || *got.SourceB != b.ID || !got.Combined() {
		t.Fatalf("combinat: %+v", got)
	}
	plain, _ := s.GetCard(a.ID)
	if plain.SourceA != nil || plain.SourceB != nil || plain.Combined() || plain.Edited {
		t.Fatalf("normal: %+v", plain)
	}
}

func TestEditCard(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "r"}
	if _, err := s.AddRound(&r, nil); err != nil {
		t.Fatal(err)
	}
	a := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	b := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	done := combCard(t, s, tp, r.ID, lead.ID, CardDone, &a.ID, &b.ID)
	waiting := combCard(t, s, tp, r.ID, lead.ID, CardWaiting, &a.ID, &b.ID)
	if err := s.EditCard(done.ID, "New", "Body"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetCard(done.ID)
	if got.Title != "New" || got.Text != "Body" || !got.Edited {
		t.Fatalf("editat: %+v", got)
	}
	if err := s.EditCard(waiting.ID, "x", "y"); !errors.Is(err, ErrConflict) {
		t.Fatalf("waiting: %v", err)
	}
	if err := s.EditCard(a.ID, "x", "y"); !errors.Is(err, ErrConflict) {
		t.Fatalf("normal: %v", err)
	}
}

func TestMergedSources(t *testing.T) {
	s := newStore(t)
	p, lead := newProject(t, s)
	tp := newTopic(t, s, p.ID, "Ideas", lead.ID)
	r := BrainstormRound{TopicID: tp.ID, Text: "r"}
	if _, err := s.AddRound(&r, nil); err != nil {
		t.Fatal(err)
	}
	a := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	b := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	x := combCard(t, s, tp, r.ID, lead.ID, CardDone, nil, nil)
	c := combCard(t, s, tp, r.ID, lead.ID, CardDone, &a.ID, &b.ID)
	d := combCard(t, s, tp, r.ID, lead.ID, CardFailed, &a.ID, &b.ID)
	e := combCard(t, s, tp, r.ID, lead.ID, CardWaiting, &c.ID, &x.ID)
	cards := []BrainstormCard{a, b, x, c, d, e}
	got := MergedSources(cards)
	want := map[int64]int64{a.ID: c.ID, b.ID: c.ID, c.ID: e.ID, x.ID: e.ID}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	cards[3].Status = CardFailed
	got = MergedSources(cards)
	if _, ok := got[a.ID]; ok {
		t.Fatalf("a nu mai e folosit: %v", got)
	}
	if _, ok := got[b.ID]; ok {
		t.Fatalf("b nu mai e folosit: %v", got)
	}
}
