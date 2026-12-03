package chats

import (
	"context"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
)

type fakeSummaries struct {
	entries map[string][]summaries.Entry // "<project>/<session>", newest first
	busy    map[string]bool
}

func (f *fakeSummaries) ListSummaries(projectID, sessionID string, before time.Time, limit int) ([]summaries.Entry, error) {
	var out []summaries.Entry
	for _, e := range f.entries[projectID+"/"+sessionID] {
		if !before.IsZero() && !e.At.Before(before) {
			continue
		}
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, e)
	}
	return out, nil
}

func (f *fakeSummaries) Busy(projectID, sessionID string) bool {
	return f.busy[projectID+"/"+sessionID]
}

func withSummaries() *fakeSummaries {
	return &fakeSummaries{
		entries: map[string][]summaries.Entry{
			"p1/s-closed": {
				{At: ago(time.Hour), Trigger: "settle", Kind: "summary", Text: "Migrated the billing tables. Decisions for you: none"},
				{At: ago(2 * time.Hour), Trigger: "report", Outcome: "finished", Kind: "excerpt", Text: "older"},
			},
		},
		busy: map[string]bool{"p1/s-run": true},
	}
}

func TestChatsList_CarriesLatestSummary(t *testing.T) {
	l := listerWith(baseSource(), true)
	l.Summaries = withSummaries()
	list, err := l.List(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	closed := find(t, list, "old chat")
	if closed.LatestSummary == nil || closed.LatestSummary.Text != "Migrated the billing tables. Decisions for you: none" ||
		closed.LatestSummary.Trigger != "settle" || closed.LatestSummary.At != ago(time.Hour).Format(time.RFC3339) {
		t.Fatalf("latest summary = %+v", closed.LatestSummary)
	}
	run := find(t, list, "runner")
	if run.LatestSummary != nil || !run.Summarizing {
		t.Fatalf("runner = %+v", run)
	}
	if cx := find(t, list, "codex-new"); cx.LatestSummary != nil || cx.Summarizing {
		t.Fatalf("codex = %+v", cx)
	}
}

func TestSearch_MatchesSummaries(t *testing.T) {
	l := listerWith(baseSource(), true)
	l.Summaries = withSummaries()
	hits, _, err := l.Search(context.Background(), "BILLING tables", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Chat.Name != "old chat" || hits[0].Source != "summary" || hits[0].Snippet == "" {
		t.Fatalf("hits = %+v", hits)
	}
}
