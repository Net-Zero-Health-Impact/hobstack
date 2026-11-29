package prompt

import (
	"strings"
	"testing"
)

func TestBrainstormTurn(t *testing.T) {
	c := BrainstormContext{
		Topic: "Faster checkout", Description: "Make checkout quicker", Message: "Think about mobile",
		Files:    []FileRef{{Name: "mock.png", Path: "/tmp/p/mock.png"}},
		Picked:   []BrainstormIdea{{Author: "Ada", Kind: "idea", Title: "One-tap pay", Text: "Use wallets", Basis: "cart.go"}},
		QA:       []BrainstormQA{{Author: "Ada", Question: "Which market?", Answer: "EU"}},
		Unpicked: []string{"Loyalty points"}, Own: []BrainstormIdea{{Title: "Saved carts"}},
		QuestionsLeft: 0,
	}
	got := BrainstormTurn(c)
	for _, want := range []string{"Faster checkout", "Make checkout quicker", "Think about mobile", "/tmp/p/mock.png",
		"One-tap pay", "brainstorm_reply", "Do not ask more questions", "Loyalty points", "Saved carts", "Which market?", "EU"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "different idea") {
		t.Error("without Another there should be no 'different idea'")
	}
	c.QuestionsLeft = 2
	c.Another = true
	got = BrainstormTurn(c)
	if strings.Contains(got, "Do not ask more questions") {
		t.Error("with questions left the prohibition should not be there")
	}
	if !strings.Contains(got, "different idea") {
		t.Error("'different idea' is missing")
	}
	// the wild ideas are marked, the ordinary ones are not
	c.Picked = append(c.Picked, BrainstormIdea{Author: "Rook", Kind: "wild", Title: "Pay by voice"})
	got = BrainstormTurn(c)
	if !strings.Contains(got, "- Pay by voice (wild) (Rook)") {
		t.Errorf("the wild idea is not marked:\n%s", got)
	}
	if strings.Contains(got, "One-tap pay (wild)") {
		t.Error("a regular idea marked wild")
	}
}

func TestCombineTurn(t *testing.T) {
	got := BrainstormCombineTurn(BrainstormCombine{
		Topic: "Launch plan", Description: "How we launch",
		A: BrainstormIdea{Author: "Ana", Title: "Host", Text: "Self host it", Basis: "docs/a.md"},
		B: BrainstormIdea{Author: "Dan", Title: "Async", Text: "Queue everything", Basis: "worker.go"},
	})
	for _, w := range []string{"Launch plan", "How we launch", "Host", "(Ana)", "Self host it", "Basis: docs/a.md",
		"Async", "(Dan)", "Queue everything", "Basis: worker.go", "one coherent idea", "what you left out",
		"Do not ask questions", "exactly one brainstorm_reply call"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	for _, w := range []string{"Current message from the user", "different idea"} {
		if strings.Contains(got, w) {
			t.Errorf("must not contain %q", w)
		}
	}
}

func TestWriteIdeaCombinedFrom(t *testing.T) {
	got := BrainstormTurn(BrainstormContext{Topic: "T", Picked: []BrainstormIdea{
		{Author: "Dan", Title: "Title", CombinedFrom: "Host + Async"}}})
	if !strings.Contains(got, "- Title (combined from Host + Async) (Dan)") {
		t.Errorf("the label is missing:\n%s", got)
	}
}
