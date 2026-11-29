// Package events sends live notifications to the browsers open on a
// project: task changed, new message, agent started/stopped. The transport is SSE (in web).
package events

import (
	"encoding/json"
	"sync"
)

// buffer: how many events a subscriber may have waiting before we lose any.
const buffer = 64

type Hub struct {
	mu   sync.Mutex
	subs map[int64]map[chan []byte]struct{}
}

func NewHub() *Hub {
	return &Hub{subs: map[int64]map[chan []byte]struct{}{}}
}

// Publish sends {type, data} to the project's subscribers. It never blocks:
// a subscriber with a full buffer (a browser that no longer reads: dead connection, frozen tab) is removed and
// its channel closed, so the SSE stream ends; the browser reconnects and reloads the full
// state. Before, it lost the event silently and the chat was left with "queued" messages.
func (h *Hub) Publish(projectID int64, typ string, data any) {
	payload, err := json.Marshal(map[string]any{"type": typ, "data": data})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[projectID] {
		select {
		case ch <- payload:
		default:
			h.remove(projectID, ch)
		}
	}
}

// remove removes the subscriber and closes its channel; called under h.mu.
// Only whoever finds it in the map closes it, so it is not closed twice.
func (h *Hub) remove(projectID int64, ch chan []byte) {
	if _, ok := h.subs[projectID][ch]; !ok {
		return
	}
	delete(h.subs[projectID], ch)
	if len(h.subs[projectID]) == 0 {
		delete(h.subs, projectID)
	}
	close(ch)
}

// Subscribe registers a subscriber. The returned function removes it and closes
// the channel; it is safe to call several times (also after Publish removed it).
func (h *Hub) Subscribe(projectID int64) (<-chan []byte, func()) {
	ch := make(chan []byte, buffer)
	h.mu.Lock()
	if h.subs[projectID] == nil {
		h.subs[projectID] = map[chan []byte]struct{}{}
	}
	h.subs[projectID][ch] = struct{}{}
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		h.remove(projectID, ch)
		h.mu.Unlock()
	}
	return ch, cancel
}
