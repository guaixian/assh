package server

import (
	"sync"
	"time"
)

type Event struct {
	Type string    `json:"type"`
	Data any       `json:"data,omitempty"`
	At   time.Time `json:"at"`
}

type Hub struct {
	mu    sync.RWMutex
	next  int
	subs  map[int]chan Event
	ring  []Event
	max   int
}

func NewHub() *Hub { return &Hub{subs: map[int]chan Event{}, max: 200} }

func (h *Hub) Publish(t string, data any) {
	ev := Event{Type: t, Data: data, At: time.Now().UTC()}
	h.mu.Lock()
	h.ring = append(h.ring, ev)
	if len(h.ring) > h.max {
		h.ring = h.ring[len(h.ring)-h.max:]
	}
	for _, ch := range h.subs {
		select {
		case ch <- ev:
		default:
			// A slow browser must not stall command execution.
		}
	}
	h.mu.Unlock()
}

func (h *Hub) Subscribe() (int, chan Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.next++
	id := h.next
	ch := make(chan Event, 64)
	h.subs[id] = ch
	return id, ch
}

func (h *Hub) Unsubscribe(id int) {
	h.mu.Lock()
	if ch, ok := h.subs[id]; ok {
		delete(h.subs, id)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *Hub) Recent() []Event {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Event, len(h.ring))
	copy(out, h.ring)
	return out
}
