package delivery

import (
	"context"
	"errors"
	"sync"
	"time"
)

// LiveFor: a channel that polled this recently counts as connected
// between polls.
const LiveFor = 5 * time.Second

// maxQueued caps the notices kept for a pane between polls.
const maxQueued = 20

// Hub hands notices to the Reck channel servers inside chats. Each one
// long-polls for its pane; see `reck-stationd channel`.
type Hub struct {
	now   func() time.Time
	mu    sync.Mutex
	panes map[string]*slot
}

type slot struct {
	waiting  int
	lastSeen time.Time
	queue    []Notice
	wake     chan struct{}
}

func NewHub(now func() time.Time) *Hub {
	return &Hub{now: now, panes: map[string]*slot{}}
}

func (h *Hub) slotLocked(paneID string) *slot {
	s, ok := h.panes[paneID]
	if !ok {
		s = &slot{wake: make(chan struct{}, 1)}
		h.panes[paneID] = s
	}
	return s
}

// Connected: the pane's channel is polling now, or did a moment ago.
func (h *Hub) Connected(paneID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.panes[paneID]
	return ok && (s.waiting > 0 || h.now().Sub(s.lastSeen) < LiveFor)
}

// Notify queues n for the pane's channel. An error when it has none.
func (h *Hub) Notify(paneID string, n Notice) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.panes[paneID]
	if !ok || (s.waiting == 0 && h.now().Sub(s.lastSeen) >= LiveFor) {
		return errors.New("the chat's channel is not connected")
	}
	s.queue = append(s.queue, n)
	if len(s.queue) > maxQueued {
		s.queue = s.queue[len(s.queue)-maxQueued:]
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

// Wait is one poll: it returns the queued notices, waiting up to timeout
// for one when there are none.
func (h *Hub) Wait(ctx context.Context, paneID string, timeout time.Duration) []Notice {
	h.mu.Lock()
	s := h.slotLocked(paneID)
	s.waiting++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		s.waiting--
		s.lastSeen = h.now()
		h.mu.Unlock()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		h.mu.Lock()
		if len(s.queue) > 0 {
			out := s.queue
			s.queue = nil
			h.mu.Unlock()
			return out
		}
		h.mu.Unlock()
		select {
		case <-s.wake:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}
