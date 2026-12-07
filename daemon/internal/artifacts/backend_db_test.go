package artifacts

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestDBStore_RemovedKeptAndLateReplayDoesNotRevive(t *testing.T) {
	d := openTestDB(t)
	s := NewDBStore(d, "m1")
	put(t, s, urlA, "A", "slug-a", 20, t0)
	if _, removed, err := s.Remove("p1", "sess", urlA, t0.Add(time.Minute)); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	got := put(t, s, urlA, "A", "slug-a", 20, t0) // the same publish, replayed
	if len(got) != 0 {
		t.Fatalf("a replay older than the removal brought the chip back: %+v", got)
	}
	var removedAt any
	if err := d.R.QueryRow(`SELECT removed_at FROM chat_artifacts`).Scan(&removedAt); err != nil || removedAt == nil {
		t.Fatalf("the removed link was not kept marked: %v %v", removedAt, err)
	}
}

func TestDBStore_NewerPublishRevives(t *testing.T) {
	s := NewDBStore(openTestDB(t), "m1")
	put(t, s, urlA, "A", "", 20, t0)
	if _, _, err := s.Remove("p1", "sess", urlA, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got := put(t, s, urlA, "A again", "", 20, time.Now().Add(time.Hour))
	if !eq(titles(got), []string{"A again"}) {
		t.Fatalf("a newer publish did not bring it back: %v", titles(got))
	}
}

func TestDBStore_KeepsEverythingPastTheLimit(t *testing.T) {
	s := NewDBStore(openTestDB(t), "m1")
	put(t, s, urlA, "A", "", 2, t0)
	put(t, s, urlB, "B", "", 2, t0.Add(time.Second))
	got := put(t, s, urlC, "C", "", 2, t0.Add(2*time.Second))
	if !eq(titles(got), []string{"C", "B"}) {
		t.Fatalf("limited = %v", titles(got))
	}
	all, err := s.List("p1", "sess", 0)
	if err != nil || !eq(titles(all), []string{"C", "B", "A"}) {
		t.Fatalf("raising the limit shows all again = %v, %v", titles(all), err)
	}
}

func TestDBStore_OneArtifactAcrossChats(t *testing.T) {
	d := openTestDB(t)
	s := NewDBStore(d, "m1")
	put(t, s, urlA, "A", "slug-a", 20, t0)
	if _, err := s.Upsert("p2", "other", proto.PaneArtifact{URL: urlA, Title: "A"}, 20, t0); err != nil {
		t.Fatal(err)
	}
	var arts, links int
	d.R.QueryRow(`SELECT count(*) FROM artifacts`).Scan(&arts)
	d.R.QueryRow(`SELECT count(*) FROM chat_artifacts`).Scan(&links)
	if arts != 1 || links != 2 {
		t.Fatalf("artifacts=%d links=%d, want 1 and 2", arts, links)
	}
	var chat string
	d.R.QueryRow(`SELECT chat_id FROM chat_artifacts ORDER BY chat_id LIMIT 1`).Scan(&chat)
	if chat != ChatID("m1", "p1", "sess") || chat != "m1|p1|s:sess" {
		t.Fatalf("chat id = %q", chat)
	}
}

func TestDBStore_MachinesApart(t *testing.T) {
	d := openTestDB(t)
	put(t, NewDBStore(d, "m1"), urlA, "A", "", 20, t0)
	if got, err := NewDBStore(d, "m2").List("p1", "sess", 0); err != nil || len(got) != 0 {
		t.Fatalf("m2 sees m1's chip: %v %v", got, err)
	}
}

// Hook events replayed late keep their own times: a removal at T1 and a
// republish at T2 > T1 end with the chip shown, whatever the wall clock
// says when the replay runs.
func TestDBStore_ReplayedRemoveUsesItsOwnTime(t *testing.T) {
	s := NewDBStore(openTestDB(t), "m1")
	put(t, s, urlA, "A", "", 20, t0)
	if _, removed, err := s.Remove("p1", "sess", urlA, t0.Add(time.Minute)); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if got := put(t, s, urlA, "A", "", 20, t0.Add(2*time.Minute)); len(got) != 1 {
		t.Fatalf("a republish after a replayed removal stayed hidden: %v", got)
	}
	// A stale removal (older than the newest publish) hides nothing.
	if _, removed, err := s.Remove("p1", "sess", urlA, t0.Add(90*time.Second)); err != nil || removed {
		t.Fatalf("stale remove = %v %v", removed, err)
	}
}
