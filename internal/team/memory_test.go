package team

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hobstack/internal/store"
)

func TestRememberDefaultsToRunTask(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Dates", f.rook, store.StatusInProgress)
	events, cancel := f.tm.hub.Subscribe(f.p.ID)
	defer cancel()
	text, err := f.tm.Remember(f.workerCaller(f.rook, task.ID), "UI Dates", "show dates as DD.MM.YYYY", "", "", nil)
	if err != nil || text != "Saved ui-dates." {
		t.Fatalf("%q %v", text, err)
	}
	m, _ := f.st.GetMemoryByKey(f.p.ID, "ui-dates")
	if m.TaskID != task.ID || m.AuthorName != "Rook" || m.AuthorAgentID != f.rook.ID {
		t.Fatalf("%+v", m)
	}
	evs, _ := f.st.ListTaskEvents(task.ID)
	last := evs[len(evs)-1]
	// non-empty Body: the step also appears in Conversation, not only in Activity
	if last.Kind != "memory" || last.Text != "Rook saved memory ui-dates: show dates as DD.MM.YYYY" || last.Body == "" {
		t.Fatalf("%+v", last)
	}
	types := map[string]bool{}
	for len(events) > 0 {
		var ev struct{ Type string }
		json.Unmarshal(<-events, &ev)
		types[ev.Type] = true
	}
	if !types["memory"] || !types["task"] {
		t.Fatalf("events: %v", types)
	}
	if _, err := f.tm.Forget(f.workerCaller(f.rook, task.ID), "ui-dates", "we use ISO now"); err != nil {
		t.Fatal(err)
	}
	evs, _ = f.st.ListTaskEvents(task.ID)
	if last := evs[len(evs)-1]; last.Kind != "memory" || last.Text != "Rook forgot memory ui-dates: we use ISO now" {
		t.Fatalf("forget event: %+v", last)
	}
}

func TestRememberExplicitTask(t *testing.T) {
	f := setup(t)
	f.task(t, "One", f.rook, store.StatusDone)
	two := f.task(t, "Two", f.rook, store.StatusDone)
	c := f.workerCaller(f.rook, 0)
	if _, err := f.tm.Remember(c, "a.b", "x", "", two.Ref(), nil); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.st.GetMemoryByKey(f.p.ID, "a.b"); m.TaskID != two.ID {
		t.Fatalf("%+v", m)
	}
	if _, err := f.tm.Remember(c, "a.c", "x", "", "T-99", nil); err == nil || !strings.Contains(err.Error(), "T-99 does not exist") {
		t.Fatalf("%v", err)
	}
}

func TestRememberLockedRefused(t *testing.T) {
	f := setup(t)
	m, _ := f.st.CreateMemory(f.p.ID, store.MemoryWrite{Key: "ui.dates", Summary: "a", AuthorName: "You"}, true)
	c := f.workerCaller(f.rook, 0)
	_, err := f.tm.Remember(c, "ui.dates", "b", "", "", nil)
	if err == nil || err.Error() != "ui.dates is locked by the user. If it is wrong, tell the user (ask_user or your report)." {
		t.Fatalf("%v", err)
	}
	if _, err := f.tm.Forget(c, "ui.dates", "old"); err == nil || !strings.Contains(err.Error(), "locked by the user") {
		t.Fatalf("%v", err)
	}
	if got, _ := f.st.GetMemory(m.ID); got.Summary != "a" || got.DeletedAt != nil {
		t.Fatalf("%+v", got)
	}
}

func TestRememberRevivesUserDeleted(t *testing.T) {
	f := setup(t)
	m, _ := f.st.CreateMemory(f.p.ID, store.MemoryWrite{Key: "ui.dates", Summary: "a", AuthorName: "You"}, false)
	f.st.ForgetMemory(m.ID, store.MemoryWrite{AuthorName: "You"}, "we use ISO now", true)
	text, err := f.tm.Remember(f.workerCaller(f.rook, 0), "ui.dates", "b", "", "", nil)
	if err != nil || !strings.Contains(text, "was deleted by You on") || !strings.Contains(text, "we use ISO now") {
		t.Fatalf("%q %v", text, err)
	}
}

func TestRememberUpdateReply(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	f.tm.Remember(c, "ui.dates", "old", "", "", nil)
	if text, _ := f.tm.Remember(c, "ui.dates", "new", "", "", nil); text != "Updated ui.dates (was: old)." {
		t.Fatalf("%q", text)
	}
	if text, _ := f.tm.Remember(c, "ui.dates", "new", "", "", nil); text != "ui.dates is already saved with this text." {
		t.Fatalf("%q", text)
	}
}

func TestRecall(t *testing.T) {
	f := setup(t)
	task := f.task(t, "Dates", f.rook, store.StatusInProgress)
	c := f.workerCaller(f.rook, task.ID)
	f.tm.Remember(c, "ui.dates", "DD.MM.YYYY", "Everywhere, also in exports.", "", nil)
	text, err := f.tm.Recall(c, "ui.dates")
	for _, want := range []string{"ui.dates: DD.MM.YYYY", "Everywhere, also in exports.", "Saved by Rook", task.Ref()} {
		if err != nil || !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q (%v)", want, text, err)
		}
	}
	f.tm.Forget(c, "ui.dates", "replaced by ISO")
	if text, _ := f.tm.Recall(c, "ui.dates"); !strings.Contains(text, "was forgotten by Rook on") || !strings.Contains(text, "replaced by ISO") {
		t.Fatalf("%q", text)
	}
	f.tm.Remember(c, "ui.times", "24h", "", "", nil)
	if text, _ := f.tm.Recall(c, "ui.time"); text != "No memory ui.time. Closest keys: ui.times" {
		t.Fatalf("%q", text)
	}
}

func TestSearchAndForgetTools(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	f.tm.Remember(c, "ui.dates", "DD.MM.YYYY", "", "", nil)
	f.tm.Remember(c, "api.auth", "tokens in Redis", "", "", nil)
	if text, _ := f.tm.SearchMemory(c, "redis"); text != "- api.auth: tokens in Redis" {
		t.Fatalf("%q", text)
	}
	if text, _ := f.tm.SearchMemory(c, "nothing"); text != "No memory matches \"nothing\"." {
		t.Fatalf("%q", text)
	}
	if text, err := f.tm.Forget(c, "ui.dates", "wrong"); err != nil || text != "Forgot ui.dates." {
		t.Fatalf("%q %v", text, err)
	}
	if _, err := f.tm.Forget(c, "ui.nope", ""); err == nil {
		t.Fatal("forgot an unknown key")
	}
}

func TestRunTurnHasMemoryIndex(t *testing.T) {
	f := setup(t)
	// without memory: no block
	if _, err := f.tm.UserMessage(f.lead.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	mustReconcile(t, f)
	if p := f.fs.last(t, f.lead).Prompt; strings.Contains(p, "Project memory") {
		t.Fatalf("empty memory in turn: %s", p)
	}
	f.st.CreateMemory(f.p.ID, store.MemoryWrite{Key: "ui.dates", Summary: "DD.MM.YYYY", AuthorName: "You"}, false)
	f.task(t, "Dates", f.rook, store.StatusQueued)
	mustReconcile(t, f)
	if p := f.fs.last(t, f.rook).Prompt; !strings.Contains(p, "mcp__team__recall):\n- ui.dates: DD.MM.YYYY (You)") {
		t.Fatalf("task turn: %s", p)
	}
	// brainstorming: the index without recall (the run has no memory tools)
	tp := topicWith(t, f, f.vera)
	spec := startCard(t, f, f.vera, roundFor(t, f, tp, f.vera))
	if !strings.Contains(spec.Prompt, "Project memory (decisions and facts saved by the team):\n- ui.dates") ||
		strings.Contains(spec.Prompt, "mcp__team__recall") {
		t.Fatalf("brainstorm turn: %s", spec.Prompt)
	}
}

func intp(n int) *int { return &n }

func TestRememberWithTTL(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	if _, err := f.tm.Remember(c, "wip.branch", "on feature-x", "", "", intp(7)); err != nil {
		t.Fatal(err)
	}
	m, _ := f.st.GetMemoryByKey(f.p.ID, "wip.branch")
	if m.TTLDays != 7 || m.ExpiresAt == nil {
		t.Fatalf("%+v", m)
	}
	if _, err := f.tm.Remember(c, "wip.branch", "on feature-x", "", "", intp(0)); err != nil {
		t.Fatal(err)
	}
	m, _ = f.st.GetMemoryByKey(f.p.ID, "wip.branch")
	if m.TTLDays != 0 || m.ExpiresAt != nil {
		t.Fatalf("0 should make it permanent: %+v", m)
	}
	if _, err := f.tm.Remember(c, "wip.x", "x", "", "", intp(91)); err == nil {
		t.Fatal("91 days accepted")
	}
}

func TestRecallRenews(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	f.tm.Remember(c, "wip.branch", "on feature-x", "", "", intp(7))
	before, _ := f.st.GetMemoryByKey(f.p.ID, "wip.branch")
	later := time.Now().Add(3 * 24 * time.Hour)
	f.tm.now = func() time.Time { return later }
	if _, err := f.tm.Recall(c, "wip.branch"); err != nil {
		t.Fatal(err)
	}
	after, _ := f.st.GetMemoryByKey(f.p.ID, "wip.branch")
	if !after.ExpiresAt.After(*before.ExpiresAt) {
		t.Fatalf("not renewed: %v -> %v", before.ExpiresAt, after.ExpiresAt)
	}
}

func TestRecallExpired(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	f.tm.Remember(c, "wip.branch", "on feature-x", "", "", intp(1))
	m, _ := f.st.GetMemoryByKey(f.p.ID, "wip.branch")
	// expired, but not yet swept: the date comes from ExpiresAt
	f.tm.now = func() time.Time { return m.ExpiresAt.Add(time.Hour) }
	want := "wip.branch expired on " + m.ExpiresAt.Local().Format(memoryDate) + "."
	if text, err := f.tm.Recall(c, "wip.branch"); err != nil || text != want {
		t.Fatalf("unswept: %q %v", text, err)
	}
	// swept: the date comes from the last "expired" forget version
	f.tm.expireMemory(f.tm.now())
	if text, err := f.tm.Recall(c, "wip.branch"); err != nil || !strings.HasPrefix(text, "wip.branch expired on ") || !strings.HasSuffix(text, ".") || strings.Contains(text, "forgotten") {
		t.Fatalf("swept: %q %v", text, err)
	}
	// an ordinary delete keeps today's message
	f.tm.Remember(c, "ui.dates", "x", "", "", nil)
	f.tm.Forget(c, "ui.dates", "wrong")
	if text, _ := f.tm.Recall(c, "ui.dates"); !strings.Contains(text, "was forgotten") {
		t.Fatalf("%q", text)
	}
}

func TestTickExpiresMemory(t *testing.T) {
	f := setup(t)
	c := f.workerCaller(f.rook, 0)
	f.tm.Remember(c, "wip.branch", "on feature-x", "", "", intp(1))
	events, cancel := f.tm.hub.Subscribe(f.p.ID)
	defer cancel()
	f.tm.expireMemory(time.Now().Add(48 * time.Hour))
	got := false
	for len(events) > 0 {
		var ev struct{ Type string }
		json.Unmarshal(<-events, &ev)
		got = got || ev.Type == "memory"
	}
	if !got {
		t.Fatal("no memory event")
	}
	if list, _ := f.st.ListMemory(f.p.ID, false); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}
