package store

import "testing"

func TestStartNewChat(t *testing.T) {
	s := newStore(t)
	p, _ := newProject(t, s)
	w := newWorker(t, s, p.ID, "Rook")
	if err := s.SetSession(w.ID, "sess-1", "hash-1"); err != nil {
		t.Fatal(err)
	}
	add := func(text string, delivered bool) Message {
		m := Message{ProjectID: p.ID, AgentID: w.ID, Kind: KindMsg, Author: AuthorUser, Text: text, Delivered: delivered}
		if err := s.AddMessage(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	add("old 1", true)
	add("old 2", true)
	pending := add("nelivrat", false)

	// without New chat: the whole thread, nothing hidden
	msgs, earlier, err := s.ListChat(w.ID)
	if err != nil || len(msgs) != 3 || earlier != 0 {
		t.Fatalf("before: %d messages, %d hidden, %v", len(msgs), earlier, err)
	}

	note, err := s.StartNewChat(w.ID, "New chat started.")
	if err != nil {
		t.Fatal(err)
	}
	if note.Kind != KindEvent || note.Text != "New chat started." || !note.Delivered {
		t.Fatalf("note: %+v", note)
	}
	a, _ := s.GetAgent(w.ID)
	if a.SessionID != "" || a.PromptHash != "" {
		t.Fatalf("the session should have been cleared: %q %q", a.SessionID, a.PromptHash)
	}
	add("new", true)

	// after: the undelivered message stays visible, the old delivered ones are hidden
	msgs, earlier, err = s.ListChat(w.ID)
	if err != nil || earlier != 2 || len(msgs) != 3 {
		t.Fatalf("after: %d messages, %d hidden, %v", len(msgs), earlier, err)
	}
	if msgs[0].ID != pending.ID || msgs[1].ID != note.ID || msgs[2].Text != "new" {
		t.Fatalf("order: %+v", msgs)
	}
	// the full history stays saved
	if all, _ := s.ListMessages(w.ID); len(all) != 5 {
		t.Fatalf("full history: %d", len(all))
	}
	if _, err := s.StartNewChat(999999, "x"); err == nil {
		t.Fatal("nonexistent agent: want an error")
	}
}
