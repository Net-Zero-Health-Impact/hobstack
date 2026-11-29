package events

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPublishOnlyToProjectSubscribers(t *testing.T) {
	h := NewHub()
	a, cancelA := h.Subscribe(1)
	defer cancelA()
	b, cancelB := h.Subscribe(2)
	defer cancelB()

	h.Publish(1, "task", map[string]int{"id": 7})

	select {
	case raw := <-a:
		var ev struct {
			Type string         `json:"type"`
			Data map[string]int `json:"data"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil || ev.Type != "task" || ev.Data["id"] != 7 {
			t.Fatalf("eveniment = %s (%v)", raw, err)
		}
	case <-time.After(time.Second):
		t.Fatal("abonatul proiectului 1 nu a primit nimic")
	}
	select {
	case raw := <-b:
		t.Fatalf("abonatul proiectului 2 a primit %s", raw)
	default:
	}
}

func TestCancelClosesChannel(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe(1)
	cancel()
	cancel() // the second time it must not panic
	if _, ok := <-ch; ok {
		t.Fatal("channel-ul trebuia inchis")
	}
	h.Publish(1, "task", nil) // without subscribers: it must not panic
}

func TestSlowSubscriberDoesNotBlock(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe(1)
	defer cancel()
	finished := make(chan struct{})
	go func() {
		for i := 0; i < buffer*3; i++ { // nobody reads
			h.Publish(1, "message", i)
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish a blocat din cauza unui abonat lent")
	}
	// the slow subscriber receives what was in the buffer, then the channel closes (the SSE stream ends,
	// the browser reconnects and reloads everything); a new subscriber works normally
	n := 0
	for range ch {
		n++
	}
	if n != buffer {
		t.Fatalf("in buffer: %d, vreau %d", n, buffer)
	}
	fresh, cancelFresh := h.Subscribe(1)
	defer cancelFresh()
	h.Publish(1, "task", 1)
	if len(fresh) != 1 {
		t.Fatal("abonatul nou nu a primit evenimentul")
	}
}
