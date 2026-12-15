package http

import (
	"encoding/json"
	"io"
	nethttp "net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/delivery"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/proto"
)

// A chat's request to its orchestrator (tell_orchestrator, #280).
const (
	// MaxRequestRunes bounds a request's text; a longer one is refused.
	MaxRequestRunes = 2000
	// maxRequestBody bounds the body before it is read further: room for
	// 2000 runes of 4 bytes, or of characters JSON escapes in 6.
	maxRequestBody = 16 << 10
	// requestsPerChat and requestsPerOrchestrator are per minute: a chat
	// cannot flood its orchestrator, nor many chats one orchestrator.
	requestsPerChat         = 10
	requestsPerOrchestrator = 30
)

// handleInboxRequest serves POST /panes/{id}/inbox/request. The request
// becomes a report with outcome "request", from this chat, for the
// orchestrator that last started a turn in it (or this machine's first).
// For an orchestrator here it is delivered at once and the chat hears the
// outcome; for one on another machine it goes into the report log, which
// the bridge relays.
func (s *Server) handleInboxRequest(w nethttp.ResponseWriter, r *nethttp.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody+1))
	if err != nil {
		nethttp.Error(w, "the request could not be read", nethttp.StatusBadRequest)
		return
	}
	if len(body) > maxRequestBody {
		nethttp.Error(w, "a request is at most 16 KiB", nethttp.StatusRequestEntityTooLarge)
		return
	}
	pane, ok := s.channelPaneBody(w, r, body)
	if !ok {
		return
	}
	var req proto.InboxRequestRequest
	if err := json.Unmarshal(body, &req); err != nil {
		nethttp.Error(w, "the body is not a request", nethttp.StatusBadRequest)
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" || utf8.RuneCountInString(text) > MaxRequestRunes {
		nethttp.Error(w, "a request is 1 to 2000 characters", nethttp.StatusBadRequest)
		return
	}
	v, ok := chats.SummaryViewFor(s.Manager, s.Machine, pane)
	if !ok {
		nethttp.Error(w, "this chat cannot send requests (the orchestrator's own, or no project)", nethttp.StatusForbidden)
		return
	}
	orch, _ := pane.LastOrchestrator()
	rep := proto.ChatReport{ChatID: v.ChatID, Project: v.ProjectName, ChatName: v.ChatName,
		Outcome: delivery.RequestStatus, Summary: text, SummaryKind: delivery.RequestStatus,
		At: time.Now().UTC().Format(time.RFC3339), Orchestrator: orch.ID, OrchestratorMachine: orch.Machine}
	if rep.OrchestratorMachine == "" {
		rep.OrchestratorMachine = s.Machine
	}
	limitKey := rep.OrchestratorMachine + "/" + rep.Orchestrator
	if rep.Orchestrator == "" {
		limitKey += orchestrator.FirstID // no id means the first: one bucket
	}
	if !s.requestLimits().allow(rep.ChatID, limitKey) {
		nethttp.Error(w, "too many requests; at most 10 a minute from a chat", nethttp.StatusTooManyRequests)
		return
	}
	res := s.sendRequest(rep)
	if res.Delivered && s.Summaries != nil {
		// The request is this turn's report and summary (#341).
		s.Summaries.Requested(v, orch, text)
	}
	writeJSON(w, res)
}

func (s *Server) sendRequest(rep proto.ChatReport) proto.InboxRequestResponse {
	if rep.OrchestratorMachine != s.Machine {
		if s.Reports == nil {
			return proto.InboxRequestResponse{Result: "reports are not available on this daemon"}
		}
		s.Reports.Add(rep)
		return proto.InboxRequestResponse{Delivered: true, Result: "sent to the orchestrator on " + rep.OrchestratorMachine}
	}
	if s.TellOrchestrator == nil {
		return proto.InboxRequestResponse{Result: "no orchestrator runs on this machine"}
	}
	res, err := s.TellOrchestrator(rep)
	if err != nil {
		return proto.InboxRequestResponse{Result: err.Error()}
	}
	return proto.InboxRequestResponse{Delivered: true, Result: res}
}

func (s *Server) requestLimits() *requestLimiter {
	s.requestLimiterOnce.Do(func() { s.requestLimiter = newRequestLimiter(time.Now) })
	return s.requestLimiter
}

// requestLimiter counts requests over the last minute, per chat and per
// orchestrator. ponytail: one lock and pruned slices; fine for a few chats.
type requestLimiter struct {
	mu   sync.Mutex
	now  func() time.Time
	seen map[string][]time.Time
}

func newRequestLimiter(now func() time.Time) *requestLimiter {
	return &requestLimiter{now: now, seen: map[string][]time.Time{}}
}

// allow records a request from chat to orch unless either is at its limit.
func (l *requestLimiter) allow(chat, orch string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	ck, ok := "chat:"+chat, "orch:"+orch
	if l.recent(ck, now) >= requestsPerChat || l.recent(ok, now) >= requestsPerOrchestrator {
		return false
	}
	l.seen[ck] = append(l.seen[ck], now)
	l.seen[ok] = append(l.seen[ok], now)
	return true
}

// recent prunes key's entries older than a minute and counts the rest.
func (l *requestLimiter) recent(key string, now time.Time) int {
	kept := l.seen[key][:0]
	for _, t := range l.seen[key] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.seen, key)
		return 0
	}
	l.seen[key] = kept
	return len(kept)
}
