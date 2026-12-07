package artifacts

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func panelRow(t *testing.T, s *Store, chat string, placed, shown int) {
	t.Helper()
	b := s.b.(dbBackend)
	b.d.W.Exec(`INSERT INTO orchestrators(machine, id, name) VALUES ('m1','main','O') ON CONFLICT DO NOTHING`)
	if _, err := b.d.W.Exec(`INSERT INTO orchestrator_chats(machine, orchestrator_id, chat_id, placed, shown) VALUES ('m1','main',?,?,?)`, chat, placed, shown); err != nil {
		t.Fatal(err)
	}
}

func TestOrchestratorStrip_OneChipPerArtifactNewestFirst(t *testing.T) {
	d := openTestDB(t)
	s := NewDBStore(d, "m1")
	up := func(project, session, url, title string, at time.Time) {
		if _, err := s.Upsert(project, session, proto.PaneArtifact{URL: url, Title: title}, 0, at); err != nil {
			t.Fatal(err)
		}
	}
	up("p1", "a", urlA, "A", t0)
	up("p2", "b", urlA, "A", t0.Add(time.Minute)) // same artifact, newer in b
	up("p1", "a", urlB, "B", t0.Add(2*time.Minute))
	up("p3", "out", urlC, "C", t0.Add(time.Hour)) // not in the panel
	up("p1", "own", urlC, "C", t0.Add(30*time.Second))
	if _, _, err := s.Remove("p1", "own", urlC, t0.Add(31*time.Second)); err != nil {
		t.Fatal(err)
	}
	panelRow(t, s, ChatID("m1", "p1", "a"), 1, 0)
	panelRow(t, s, ChatID("m1", "p2", "b"), 0, 1)
	panelRow(t, s, ChatID("m1", "p9", "gone"), 0, 0)

	got, err := OrchestratorStrip(d, "m1", "main", ChatID("m1", "p1", "own"), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Title != "B" || got[1].Title != "A" {
		t.Fatalf("strip = %+v", got)
	}
	a := got[1]
	if len(a.Sources) != 2 || a.Sources[0].ChatID != ChatID("m1", "p2", "b") || a.Sources[1].ChatID != ChatID("m1", "p1", "a") {
		t.Fatalf("sources = %+v", a.Sources)
	}
	if !a.UpdatedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("chip time = %v", a.UpdatedAt)
	}
	if capped, _ := OrchestratorStrip(d, "m1", "main", "", 1); len(capped) != 1 || capped[0].Title != "B" {
		t.Fatalf("capped = %+v", capped)
	}
}

func TestOrchestratorStrip_OwnChatCounts(t *testing.T) {
	d := openTestDB(t)
	s := NewDBStore(d, "m1")
	if _, err := s.Upsert("__orchestrator__", "me", proto.PaneArtifact{URL: urlA, Title: "Mine"}, 0, t0); err != nil {
		t.Fatal(err)
	}
	got, err := OrchestratorStrip(d, "m1", "main", ChatID("m1", "__orchestrator__", "me"), 10)
	if err != nil || len(got) != 1 || got[0].Title != "Mine" {
		t.Fatalf("own chips = %+v, %v", got, err)
	}
}
