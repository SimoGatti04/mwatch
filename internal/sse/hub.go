package sse

import (
	"encoding/json"
	"fmt"
	"sync"
)

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type Hub struct {
	mu      sync.RWMutex
	clients map[int64]map[chan Event]struct{}
}

func NewHub() *Hub {
	return &Hub{
		clients: make(map[int64]map[chan Event]struct{}),
	}
}

func (h *Hub) Subscribe(sessionID int64) (chan Event, func()) {
	ch := make(chan Event, 16)
	h.mu.Lock()
	if h.clients[sessionID] == nil {
		h.clients[sessionID] = make(map[chan Event]struct{})
	}
	h.clients[sessionID][ch] = struct{}{}
	h.mu.Unlock()

	cancel := func() {
		h.mu.Lock()
		if subs := h.clients[sessionID]; subs != nil {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(h.clients, sessionID)
			}
		}
		h.mu.Unlock()
		close(ch)
	}
	return ch, cancel
}

func (h *Hub) Publish(sessionID int64, eventType string, data any) {
	ev := Event{Type: eventType, Data: data}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.clients[sessionID] {
		select {
		case ch <- ev:
		default:
		}
	}
}

func FormatSSE(ev Event) string {
	b, _ := json.Marshal(ev.Data)
	return fmt.Sprintf("event: %s\ndata: %s\n\n", ev.Type, string(b))
}
