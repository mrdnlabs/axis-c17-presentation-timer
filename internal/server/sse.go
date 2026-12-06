package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"c17timer/internal/device"
	"c17timer/internal/engine"
)

type sseClient struct {
	role engine.Role
	ch   chan []byte
}

// Hub fans snapshots out to Server-Sent Events clients. Each client has a
// bounded buffer; a client that falls behind is disconnected (it reconnects
// and fetches a fresh snapshot) instead of growing memory.
type Hub struct {
	mu      sync.Mutex
	clients map[*sseClient]struct{}
	last    *engine.Snapshot
	output  *device.OutputState
	max     int
	project func(*engine.Snapshot, engine.Role) *engine.Snapshot
}

// NewHub returns a hub allowing at most max concurrent streams; project
// returns what a role may see of a snapshot.
func NewHub(max int, project func(*engine.Snapshot, engine.Role) *engine.Snapshot) *Hub {
	return &Hub{clients: map[*sseClient]struct{}{}, max: max, project: project}
}

func frame(event string, id int64, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	if id > 0 {
		return []byte(fmt.Sprintf("event: %s\nid: %d\ndata: %s\n\n", event, id, b))
	}
	return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, b))
}

// Publish sends a snapshot to every client (projected per role).
func (h *Hub) Publish(s *engine.Snapshot) {
	if s == nil {
		return
	}
	full := frame("snapshot", s.Seq, s)
	room := frame("snapshot", s.Seq, h.project(s, engine.RoleViewer))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last != nil && s.Seq <= h.last.Seq {
		return
	}
	h.last = s
	for c := range h.clients {
		msg := room
		if c.role >= engine.RoleOperator {
			msg = full
		}
		h.sendLocked(c, msg)
	}
}

// PublishOutput sends presenter-output state to operator clients.
func (h *Hub) PublishOutput(o device.OutputState) {
	msg := frame("output", 0, o)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.output = &o
	for c := range h.clients {
		if c.role >= engine.RoleOperator {
			h.sendLocked(c, msg)
		}
	}
}

// Heartbeat sends server time to all clients (liveness and clock offset).
func (h *Hub) Heartbeat(serverTime time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	seq := int64(0)
	if h.last != nil {
		seq = h.last.Seq
	}
	msg := frame("heartbeat", 0, map[string]any{"server_time": serverTime, "seq": seq})
	for c := range h.clients {
		h.sendLocked(c, msg)
	}
}

func (h *Hub) sendLocked(c *sseClient, msg []byte) {
	select {
	case c.ch <- msg:
	default:
		delete(h.clients, c) // too slow: drop; the client will reconnect and resync
		close(c.ch)
	}
}

// Count returns the number of connected streams.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// Serve streams events to one client until it disconnects.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, role engine.Role) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	c := &sseClient{role: role, ch: make(chan []byte, 32)}
	h.mu.Lock()
	if len(h.clients) >= h.max {
		h.mu.Unlock()
		http.Error(w, "too many live connections", http.StatusServiceUnavailable)
		return
	}
	h.clients[c] = struct{}{}
	var first [][]byte
	if h.last != nil {
		first = append(first, frame("snapshot", h.last.Seq, h.project(h.last, role)))
	}
	if h.output != nil && role >= engine.RoleOperator {
		first = append(first, frame("output", 0, *h.output))
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if _, ok := h.clients[c]; ok {
			delete(h.clients, c)
			close(c.ch)
		}
		h.mu.Unlock()
	}()

	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream")
	hd.Set("Cache-Control", "no-cache, no-transform")
	hd.Set("X-Accel-Buffering", "no")
	hd.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("retry: 3000\n\n"))
	for _, m := range first {
		_, _ = w.Write(m)
	}
	fl.Flush()
	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-c.ch:
			if !ok {
				return
			}
			_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := w.Write(msg); err != nil {
				return
			}
			fl.Flush()
		}
	}
}
