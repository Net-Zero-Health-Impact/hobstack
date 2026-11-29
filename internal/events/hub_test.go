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
			t.Fatalf("event = %s (%v)", raw, err)
		}
	case <-time.After(time.Second):
		t.Fatal("the subscriber of project 1 received nothing")
	}
	select {
	case raw := <-b:
		t.Fatalf("the subscriber of project 2 received %s", raw)
	default:
	}
}

func TestCancelClosesChannel(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe(1)
	cancel()
	cancel() // the second time it must not panic
	if _, ok := <-ch; ok {
		t.Fatal("the channel should have been closed")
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
		t.Fatal("Publish blocked because of a slow subscriber")
	}
	// the slow subscriber receives what was in the buffer, then the channel closes (the SSE stream ends,
	// the browser reconnects and reloads everything); a new subscriber works normally
	n := 0
	for range ch {
		n++
	}
	if n != buffer {
		t.Fatalf("in buffer: %d, want %d", n, buffer)
	}
	fresh, cancelFresh := h.Subscribe(1)
	defer cancelFresh()
	h.Publish(1, "task", 1)
	if len(fresh) != 1 {
		t.Fatal("the new subscriber did not receive the event")
	}
}
