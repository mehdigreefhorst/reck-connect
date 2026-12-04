package chats

import (
	"context"
	"fmt"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Narrowed to some projects, the search skips the others before it
// counts hits, so they cannot use up the limit.
func TestSearchIn_NarrowsBeforeTheLimit(t *testing.T) {
	names := make([]string, 60)
	for i := range names {
		names[i] = fmt.Sprintf("needle %02d", i)
	}
	src, _ := searchSource(t, names, nil)
	src.projects = append(src.projects, proto.Project{ID: "p2", Name: "P2"})
	src.sessions["p2"] = []sessions.Entry{{SessionID: "s-p2", Name: "needle in p2", Kind: proto.PaneKindClaude, LastActiveAt: ago(1000 * 3600 * 1e9)}}
	l := listerWith(src, true)

	hits, truncated, err := l.SearchIn(context.Background(), "needle", 5, []string{"p2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Chat.ProjectID != "p2" || truncated {
		t.Fatalf("hits = %+v truncated=%v", hits, truncated)
	}
	if hits, _, _ := l.SearchIn(context.Background(), "needle", 5, []string{}); len(hits) != 0 {
		t.Fatalf("no project: no hits, got %+v", hits)
	}
	if hits, _, _ := l.SearchIn(context.Background(), "needle", 5, nil); len(hits) != 5 {
		t.Fatalf("nil is every project: %d hits", len(hits))
	}
}
