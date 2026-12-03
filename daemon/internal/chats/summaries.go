package chats

import (
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

// SummarySource reads stored chat summaries; *summaries.Scheduler is one.
type SummarySource interface {
	ListSummaries(projectID, sessionID string, before time.Time, limit int) ([]summaries.Entry, error)
	Busy(projectID, sessionID string) bool
}

// readSummaries is how many summaries a chat read starts with.
const readSummaries = 3

// searchSummaries is how many of a chat's summaries a search looks at.
const searchSummaries = 100

// SummaryWire converts a stored entry to its wire form.
func SummaryWire(e summaries.Entry) proto.ChatSummary {
	out := proto.ChatSummary{
		At:      e.At.UTC().Format(time.RFC3339Nano),
		Trigger: e.Trigger,
		Outcome: e.Outcome,
		Kind:    e.Kind,
		Text:    e.Text,
	}
	if !e.Since.IsZero() {
		out.Since = e.Since.UTC().Format(time.RFC3339Nano)
	}
	return out
}

func hasSummaries(c proto.Chat) bool {
	return c.Kind == proto.PaneKindClaude && c.SessionID != ""
}

// withSummary adds the chat's newest summary and writing state.
func (l *Lister) withSummary(c proto.Chat) proto.Chat {
	if l.Summaries == nil || !hasSummaries(c) {
		return c
	}
	if list, err := l.Summaries.ListSummaries(c.ProjectID, c.SessionID, time.Time{}, 1); err == nil && len(list) > 0 {
		s := SummaryWire(list[0])
		c.LatestSummary = &s
	}
	c.Summarizing = l.Summaries.Busy(c.ProjectID, c.SessionID)
	return c
}

// Summaries3 is the chat's newest summaries for a read, newest first.
func (l *Lister) Summaries3(c proto.Chat) []proto.ChatSummary {
	if l.Summaries == nil || !hasSummaries(c) {
		return nil
	}
	list, err := l.Summaries.ListSummaries(c.ProjectID, c.SessionID, time.Time{}, readSummaries)
	if err != nil || len(list) == 0 {
		return nil
	}
	out := make([]proto.ChatSummary, len(list))
	for i, e := range list {
		out[i] = SummaryWire(e)
	}
	return out
}

// summaryMatch is a snippet from the newest of the chat's summaries that
// contains lowerQuery, or "".
func (l *Lister) summaryMatch(c proto.Chat, lowerQuery string) string {
	if l.Summaries == nil || !hasSummaries(c) {
		return ""
	}
	list, err := l.Summaries.ListSummaries(c.ProjectID, c.SessionID, time.Time{}, searchSummaries)
	if err != nil {
		return ""
	}
	for _, e := range list {
		if strings.Contains(strings.ToLower(e.Text), lowerQuery) {
			return snippetAround(e.Text, lowerQuery)
		}
	}
	return ""
}
