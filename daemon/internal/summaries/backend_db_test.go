package summaries

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestDBStore_KeepsEveryEntryListsTheNewest(t *testing.T) {
	d := openDB(t)
	s := NewDBStore(d, "station")
	e := entryAt(0)
	e.Outcome, e.Model, e.CacheRead, e.InputTokens, e.Anchor, e.Slot, e.Since = "finished", "haiku", 5, 7, "anc", "slot-1", e.At.Add(-time.Hour)
	if err := s.Append("p1", "sid", e); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 130; i++ {
		if err := s.Append("p1", "sid", entryAt(i)); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	d.R.QueryRow(`SELECT count(*) FROM summaries WHERE chat_id = 'station|p1|s:sid'`).Scan(&n)
	if n != 130 {
		t.Fatalf("rows = %d, want every one kept", n)
	}
	got, _ := s.List("p1", "sid", time.Time{}, 1000)
	if len(got) != keepPerSession || got[0].Text != "summary 129" {
		t.Fatalf("listed %d, newest %q", len(got), got[0].Text)
	}
	again := NewDBStore(d, "station")
	all, _ := again.b.entries("p1", "sid")
	first := all[0]
	if first.Outcome != "finished" || first.Model != "haiku" || first.CacheRead != 5 || first.InputTokens != 7 ||
		first.Anchor != "anc" || first.Slot != "slot-1" || !first.Since.Equal(e.Since) || !first.At.Equal(e.At) {
		t.Fatalf("round trip: %+v", first)
	}
}

func TestDBStore_MachinesAndProjectsApart(t *testing.T) {
	d := openDB(t)
	a, b := NewDBStore(d, "station"), NewDBStore(d, "local:abcd1234")
	a.Append("p1", "sid", entryAt(0))
	a.Append("p2", "sid", entryAt(1))
	b.Append("p1", "sid", entryAt(2))
	if got, _ := b.List("p1", "sid", time.Time{}, 10); len(got) != 1 || got[0].Text != "summary 2" {
		t.Fatalf("other machine: %+v", got)
	}
	if err := a.RemoveProject("p1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := a.List("p1", "sid", time.Time{}, 10); len(got) != 0 {
		t.Fatalf("removed project still listed: %+v", got)
	}
	if got, _ := a.List("p2", "sid", time.Time{}, 10); len(got) != 1 {
		t.Fatal("another project was removed")
	}
	if got, _ := b.List("p1", "sid", time.Time{}, 10); len(got) != 1 {
		t.Fatal("another machine's project was removed")
	}
}

func TestImportFiles_OnceAndRenamed(t *testing.T) {
	dir := t.TempDir()
	fs := NewStore(dir)
	fs.Append("p1", "sid", entryAt(0))
	fs.Append("p1", "sid", entryAt(1))
	fs.Append("p2", "other", entryAt(2))
	f, _ := os.OpenFile(filepath.Join(dir, "p1", "sid.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("{torn\n")
	f.Close()
	d := openDB(t)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	rep, err := ImportFiles(d, "station", dir, now)
	if err != nil || rep.Files != 2 || rep.Rows != 3 {
		t.Fatalf("import = %+v, %v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "p1", "sid.jsonl.imported-20261207")); err != nil {
		t.Fatal("not renamed")
	}
	if got, _ := NewDBStore(d, "station").List("p1", "sid", time.Time{}, 10); len(got) != 2 {
		t.Fatalf("imported: %+v", got)
	}
	if rep, err := ImportFiles(d, "station", dir, now); err != nil || rep.Files != 0 {
		t.Fatalf("second import = %+v, %v", rep, err)
	}
}

// testStore is the file store in dir, or with RECK_SUMMARIES_BACKEND=db a
// reck.db store (the suite's behaviour tests run on both).
func testStore(t *testing.T, dir string) *Store {
	t.Helper()
	if os.Getenv("RECK_SUMMARIES_BACKEND") != "db" {
		return NewStore(dir)
	}
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return NewDBStore(d, "station")
}
