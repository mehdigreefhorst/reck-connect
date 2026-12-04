package orchestrator

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// With an allow-list the search is narrowed where it runs, so many hits
// in other projects cannot crowd out the allowed ones; a machine with
// nothing allowed is not searched at all.
func TestTools_SearchNarrowedBeforeTheLimit(t *testing.T) {
	e := newToolEnv(t)
	p := onlyProjects(proto.OrchestratorProject{Machine: MachineStation, ProjectID: "web"})
	e.withPerms(&p)
	for i := 0; i < 40; i++ {
		e.station.hits = append(e.station.hits, proto.ChatSearchHit{Chat: chat("station", "api", fmt.Sprintf("api-%02d", i), proto.ChatStateClosed, time.Minute)})
	}
	e.station.hits = append(e.station.hits, proto.ChatSearchHit{Chat: chat("station", "web", "the-one", proto.ChatStateClosed, time.Hour)})
	found, err := e.tools.SearchChats(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(found, "the-one") || strings.Contains(found, "api-") {
		t.Fatalf("search_chats:\n%s", found)
	}
	if got := strings.Join(e.station.calls, ";"); got != "search x 20 [web]" {
		t.Fatalf("station calls = %q", got)
	}
	if len(e.local.calls) != 0 {
		t.Fatalf("the Mac has no allowed project and must not be searched: %v", e.local.calls)
	}

	// All projects: no narrowing.
	all := DefaultPermissions()
	e.withPerms(&all)
	e.station.calls = nil
	if _, err := e.tools.SearchChats(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.station.calls, ";"); got != "search x 20 all" {
		t.Fatalf("station calls = %q", got)
	}
}
