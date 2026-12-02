package chats

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

const (
	// ReportLogSize is how many reports the log keeps.
	ReportLogSize = 256
	// reportLastRunes is the most of a chat's last message a report quotes.
	reportLastRunes = 300
)

// OutcomeFor maps an agent event to a report outcome. ok is false for
// events that are not worth a report.
func OutcomeFor(kind events.Kind) (outcome string, ok bool) {
	switch kind {
	case events.KindStop:
		return "finished", true
	case events.KindStopFailure:
		return "failed", true
	case events.KindPermissionRequest, events.KindElicitation:
		return "needs you", true
	}
	return "", false
}

// ReportLog is a bounded, in-memory log of chat reports. Sequence numbers
// start at 1 and never repeat within one Epoch.
type ReportLog struct {
	mu    sync.Mutex
	epoch string
	next  uint64
	ring  []proto.ChatReport
	subs  []func(proto.ChatReport)
}

func NewReportLog() *ReportLog {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return &ReportLog{epoch: hex.EncodeToString(b[:]), next: 1}
}

// Epoch identifies this log instance; it differs after a daemon restart.
func (l *ReportLog) Epoch() string { return l.epoch }

// Add assigns the report its sequence number, stores it and tells every
// subscriber. Subscribers run on the caller's goroutine, outside the lock.
func (l *ReportLog) Add(r proto.ChatReport) proto.ChatReport {
	l.mu.Lock()
	r.Seq = l.next
	l.next++
	l.ring = append(l.ring, r)
	if len(l.ring) > ReportLogSize {
		l.ring = append([]proto.ChatReport(nil), l.ring[len(l.ring)-ReportLogSize:]...)
	}
	subs := make([]func(proto.ChatReport), len(l.subs))
	copy(subs, l.subs)
	l.mu.Unlock()
	for _, cb := range subs {
		cb(r)
	}
	return r
}

// After returns the stored reports with Seq > seq, oldest first.
func (l *ReportLog) After(seq uint64) []proto.ChatReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []proto.ChatReport{}
	for _, r := range l.ring {
		if r.Seq > seq {
			out = append(out, r)
		}
	}
	return out
}

// Subscribe registers an in-process consumer of new reports.
func (l *ReportLog) Subscribe(cb func(proto.ChatReport)) {
	l.mu.Lock()
	l.subs = append(l.subs, cb)
	l.mu.Unlock()
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// NewEventReporter returns the Manager.OnPaneEvent callback that turns a
// chat's turn-ending events into reports, for chats with report-back on.
func NewEventReporter(m *pty.Manager, log *ReportLog, l *Lister) func(p *pty.Pane, e events.Event) {
	return func(p *pty.Pane, e events.Event) {
		outcome, ok := OutcomeFor(e.Kind)
		if !ok || !m.PaneReportBack(p) {
			return
		}
		r := proto.ChatReport{Outcome: outcome, At: e.At.UTC().Format(time.RFC3339)}
		if e.At.IsZero() {
			r.At = time.Now().UTC().Format(time.RFC3339)
		}
		list, err := l.List(Filter{ProjectID: p.ProjectID})
		if err != nil {
			return
		}
		for _, c := range list {
			if c.PaneID != p.ID {
				continue
			}
			r.ChatID, r.Project, r.ChatName = c.ID, c.ProjectName, c.Name
			if c.Kind == proto.PaneKindClaude && c.SessionID != "" {
				if path, found := m.TranscriptPath(c.ProjectID, c.SessionID); found {
					if last, err := LastAssistantText(path); err == nil {
						r.Last = truncateRunes(last, reportLastRunes)
					}
				}
			}
			log.Add(r)
			return
		}
	}
}
