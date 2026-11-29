package prompt

import (
	"fmt"
	"strings"
	"testing"

	"hobstack/internal/store"
)

func TestMemoryIndexEmpty(t *testing.T) {
	if got := MemoryIndex(nil, true, ""); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestMemoryIndexLines(t *testing.T) {
	list := []store.Memory{
		{Key: "api.auth", Summary: "tokens live in Redis", Locked: true, AuthorName: "You"},
		{Key: "ui.dates", Summary: "show dates as DD.MM.YYYY", AuthorName: "Backend Bob", TaskRef: "T-212"},
	}
	got := MemoryIndex(list, true, "")
	want := "Project memory (decisions and facts saved by the team; read the full text with mcp__team__recall):\n" +
		"- api.auth: tokens live in Redis (locked, You)\n" +
		"- ui.dates: show dates as DD.MM.YYYY (Backend Bob, T-212)"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := MemoryIndex(list, false, ""); !strings.HasPrefix(got, "Project memory (decisions and facts saved by the team):\n") ||
		strings.Contains(got, "recall") {
		t.Fatalf("no tools: %s", got)
	}
}

func TestMemoryIndexLimits(t *testing.T) {
	var list []store.Memory
	for i := 0; i < 50; i++ {
		list = append(list, store.Memory{Key: fmt.Sprintf("k%d", i), Summary: "short", AuthorName: "A"})
	}
	got := MemoryIndex(list, true, "")
	lines := strings.Split(got, "\n")
	if len(lines) != 1+40+1 || lines[41] != "- ... 10 more: search with mcp__team__search_memory" {
		t.Fatalf("%d lines, last %q", len(lines), lines[len(lines)-1])
	}
	// long, multi-byte summaries: the 3000-character limit
	list = nil
	for i := 0; i < 40; i++ {
		list = append(list, store.Memory{Key: fmt.Sprintf("k%d", i), Summary: strings.Repeat("ș", 140), AuthorName: "A"})
	}
	got = MemoryIndex(list, false, "")
	if n := len([]rune(got)); n > 3000 {
		t.Fatalf("%d characters", n)
	}
	lines = strings.Split(got, "\n")
	shown := len(lines) - 2
	if want := fmt.Sprintf("- ... %d more", 40-shown); lines[len(lines)-1] != want {
		t.Fatalf("last %q, want %q", lines[len(lines)-1], want)
	}
}

func TestSystemHasMemoryRule(t *testing.T) {
	for _, l := range []Links{{BossName: "Atlas"}, {BossName: "Atlas", IsLead: true}, {IsLead: true}, {}} {
		if got := System(proj, store.Agent{Name: "A"}, l); !strings.Contains(got, "Project memory holds decisions") {
			t.Fatalf("%+v: no memory rule", l)
		}
	}
}

func TestMemoryIndexShown(t *testing.T) {
	if n := MemoryIndexShown(nil); n != 0 {
		t.Fatalf("empty: %d", n)
	}
	var list []store.Memory
	for i := 0; i < 50; i++ {
		list = append(list, store.Memory{Key: fmt.Sprintf("k%d", i), Summary: "short", AuthorName: "A"})
	}
	if n := MemoryIndexShown(list); n != 40 {
		t.Fatalf("lines limit: %d", n)
	}
	list = list[:3]
	if n := MemoryIndexShown(list); n != 3 {
		t.Fatalf("all fit: %d", n)
	}
	// the same number as the rows of MemoryIndex (the variant with tools)
	list = nil
	for i := 0; i < 40; i++ {
		list = append(list, store.Memory{Key: fmt.Sprintf("k%d", i), Summary: strings.Repeat("ș", 140), AuthorName: "A"})
	}
	lines := strings.Split(MemoryIndex(list, true, ""), "\n")
	if n := MemoryIndexShown(list); n != len(lines)-2 || n >= 40 {
		t.Fatalf("shown %d, index lines %d", n, len(lines)-2)
	}
}

func TestLessonsPrefix(t *testing.T) {
	if got := LessonsPrefix("Forge"); got != "lessons.forge." {
		t.Fatalf("%q", got)
	}
	if got := LessonsPrefix("Backend Bob"); got != "lessons.backend-bob." {
		t.Fatalf("%q", got)
	}
	long := LessonsPrefix(strings.Repeat("abcdefghij", 4))
	if long != "lessons.abcdefghijabcdefghij." {
		t.Fatalf("%q", long)
	}
	// it also trims the trailing "-" / "."
	if got := LessonsPrefix("Aaaaaaaaaaaaaaaaaaa b"); got != "lessons.aaaaaaaaaaaaaaaaaaa." {
		t.Fatalf("%q", got)
	}
}

func TestMemoryIndexOwnLessonsFirst(t *testing.T) {
	list := []store.Memory{
		{Key: "api.auth", Summary: "a", Locked: true, AuthorName: "You"},
		{Key: "ui.dates", Summary: "b", AuthorName: "X"},
		{Key: "lessons.forge.tests", Summary: "c", AuthorName: "Forge"},
		{Key: "lessons.rook.x", Summary: "d", AuthorName: "Rook"},
	}
	got := MemoryIndex(list, true, "Forge")
	i := func(k string) int { return strings.Index(got, k+":") }
	if !(i("api.auth") < i("lessons.forge.tests") && i("lessons.forge.tests") < i("ui.dates") && i("ui.dates") < i("lessons.rook.x")) {
		t.Fatalf("order:\n%s", got)
	}
	if MemoryIndex(list, true, "") != MemoryIndex(list, true, "Nobody") {
		t.Fatal("no own lessons = original order")
	}
}

func TestTaskTurnLessonLine(t *testing.T) {
	task := store.Task{Number: 3, Title: "Parser", Feedback: "Add tests."}
	got := TaskTurn(TurnContext{AgentName: "Forge"}, task, nil, nil, nil)
	line := "When you have fixed it: if this feedback is a rule that applies to other tasks too (not just this one), save it with mcp__team__remember under lessons.forge.<topic>."
	if !strings.Contains(got, "Feedback on the previous attempt:\nAdd tests.") || !strings.Contains(got, line) ||
		strings.Index(got, line) < strings.Index(got, "Add tests.") {
		t.Fatalf("%s", got)
	}
	task.Feedback = ""
	if got := TaskTurn(TurnContext{AgentName: "Forge"}, task, nil, nil, nil); strings.Contains(got, "lessons.") {
		t.Fatalf("%s", got)
	}
}
