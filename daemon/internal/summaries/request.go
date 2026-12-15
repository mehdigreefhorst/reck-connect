package summaries

// A chat's request to its orchestrator (tell_orchestrator, #341): the chat
// has told the orchestrator what it needs, so the turn's report would only
// repeat it. The request stands as the turn's report and as its summary.

import (
	"log/slog"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// requestNote is the last request a chat sent, and to which orchestrator.
type requestNote struct {
	orch pty.Sender
	at   time.Time
	// turn is the start of the turn that sent it (PaneView.OriginAt): a
	// request stands only for its own turn's report or hand-back.
	turn time.Time
	// until: the end of the turn the request stood for, once known; work
	// up to then needs no settle summary.
	until time.Time
}

// Requested notes that chat v delivered a request with text to orch. It
// is stored as the chat's newest summary (trigger and kind "request"), so
// list_chats and read_chat show it and no settle summary repeats it.
func (s *Scheduler) Requested(v PaneView, orch pty.Sender, text string) {
	if v.ProjectID == "" || v.SessionID == "" {
		return
	}
	now := s.now().UTC()
	s.mu.Lock()
	s.initLocked()
	s.requests[v.key()] = requestNote{orch: orch, at: now, turn: v.OriginAt}
	s.mu.Unlock()
	if s.Store == nil {
		return
	}
	e := Entry{At: now, Since: s.since(v), Trigger: "request", Kind: "request", Text: text}
	if err := s.Store.Append(v.ProjectID, v.SessionID, e); err != nil {
		slog.Warn("summaries: store a request", "project", v.ProjectID, "chat", v.ChatName, "err", err)
	}
}

// standForLocked marks chat k's request as the summary of its work up to
// t. Caller holds s.mu.
func (s *Scheduler) standForLocked(k string, t time.Time) {
	if r, ok := s.requests[k]; ok && t.After(r.until) {
		r.until = t
		s.requests[k] = r
	}
}

// settleSince is since(v), moved past the work a request stood for.
func (s *Scheduler) settleSince(v PaneView) time.Time {
	since := s.since(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.requests[v.key()]; ok && r.until.After(since) {
		return r.until
	}
	return since
}

// toldLocked: the turn of chat k that started at turn sent orch a
// request after t. Caller holds s.mu.
func (s *Scheduler) toldLocked(k string, orch pty.Sender, turn, t time.Time) bool {
	r, ok := s.requests[k]
	return ok && r.orch == orch && !turn.IsZero() && r.turn.Equal(turn) && r.at.After(t)
}
