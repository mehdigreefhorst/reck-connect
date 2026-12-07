package inbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

func openDBStore(t *testing.T, dir, machine string, c *clock) *Store {
	t.Helper()
	d, err := db.Open(filepath.Join(dir, "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := OpenDB(d, machine, c.now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// withState builds a store holding every kind of state.
func withState(t *testing.T, s *Store) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.CreateInboxFor("issues", orch))
	must(s.Subscribe("issues", chatB))
	must(s.Subscribe("issues", chatA))
	must(s.SetPaused("issues", true))
	wait := 7
	must(s.SetInboxWait("issues", &wait))
	_, _, err := s.AddSenderFor(orch, "hub", []string{"issues", Personal(chatA)})
	must(err)
	must(s.SetPermission(chatA, PermissionAct))
	must(s.MoveChat(chatA+"-old", chatA))
}

func TestDBStore_StateSurvivesAReopen(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	s := openDBStore(t, dir, "station", c)
	withState(t, s)
	if _, err := s.PostInternal("issues", Message{From: "x", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	again := openDBStore(t, dir, "station", c)
	if got := again.st; !sameState(got, s.st) {
		t.Fatalf("state after reopen:\n got %+v\nwant %+v", got, s.st)
	}
	in := again.Inbox("issues")
	if in == nil || len(in.Subscribers) != 2 || in.Subscribers[0] != chatB || !in.Paused || in.Owner != orch || *in.Wait != 7 {
		t.Fatalf("inbox after reopen: %+v", in)
	}
	if got := again.Messages("issues", 10); len(got) != 1 || got[0].Title != "one" {
		t.Fatalf("messages after reopen: %+v", got)
	}
	id, err := again.PostInternal("issues", Message{From: "x", Title: "two"})
	if err != nil || id != "inb-2" {
		t.Fatalf("numbering continues: %q %v", id, err)
	}
}

func TestDBStore_NumbersOrderPastNine(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	s := openDBStore(t, dir, "station", c)
	if err := s.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 11; i++ {
		if _, err := s.PostInternal("issues", Message{From: "x", Title: "m"}); err != nil {
			t.Fatal(err)
		}
	}
	again := openDBStore(t, dir, "station", c)
	if again.next != 11 || again.msgs[10].ID != "inb-11" || again.msgs[1].ID != "inb-2" {
		t.Fatalf("next=%d order=%v", again.next, []string{again.msgs[1].ID, again.msgs[10].ID})
	}
}

func TestDBStore_MachinesApart(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	a := openDBStore(t, dir, "station", c)
	if err := a.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	b := openDBStore(t, dir, "local:abcd1234", c)
	if b.Inbox("issues") != nil {
		t.Fatal("another machine's inbox is visible")
	}
}

func TestImportFiles_OnceAndRenamed(t *testing.T) {
	t.Setenv("RECK_INBOX_BACKEND", "") // the files themselves
	dir, c := t.TempDir(), newClock()
	fs := open(t, dir, c)
	withState(t, fs)
	if _, err := fs.PostInternal("issues", Message{From: "x", Title: "one"}); err != nil {
		t.Fatal(err)
	}
	want := fs.st
	fs.Close()
	// A torn last line from a crash.
	f, _ := os.OpenFile(filepath.Join(dir, "log.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"id":"inb-2","tit`)
	f.Close()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	n, err := ImportFiles(d, "station", dir, now)
	if err != nil || n != 1 {
		t.Fatalf("import = %d, %v", n, err)
	}
	for _, name := range []string{"state.json", "log.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, name+".imported-20261207")); err != nil {
			t.Fatalf("%s not renamed: %v", name, err)
		}
	}
	s, err := OpenDB(d, "station", c.now)
	if err != nil {
		t.Fatal(err)
	}
	if !sameState(s.st, want) {
		t.Fatalf("imported state:\n got %+v\nwant %+v", s.st, want)
	}
	if got := s.Messages("issues", 10); len(got) != 1 {
		t.Fatalf("imported messages: %+v", got)
	}
	if again, err := ImportFiles(d, "station", dir, now); err != nil || again != 0 {
		t.Fatalf("second import = %d, %v", again, err)
	}
}

// A store that was never saved imports nothing and renames nothing.
func TestImportFiles_NothingThere(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n, err := ImportFiles(d, "station", filepath.Join(t.TempDir(), "missing"), time.Now()); err != nil || n != 0 {
		t.Fatalf("import = %d, %v", n, err)
	}
}

// sameState compares states as stored: times at the database's precision.
func sameState(a, b state) bool {
	norm := func(st state) string {
		st = withMaps(st)
		senders := make([]Sender, len(st.Senders))
		for i, x := range st.Senders {
			x.CreatedAt = x.CreatedAt.Truncate(time.Millisecond).UTC()
			senders[i] = x
		}
		st.Senders = senders
		raw, _ := json.Marshal(st)
		return string(raw)
	}
	return norm(a) == norm(b)
}

// refuse makes reck.db refuse inserts into table, as a full disk would.
func refuse(t *testing.T, s *Store, table string) func() {
	t.Helper()
	d := s.b.(dbBackend).d
	if _, err := d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	return func() { d.W.Exec(`DROP TRIGGER refuse`) }
}

func TestDBStore_FailedSaveIsNotKept(t *testing.T) {
	s := openDBStore(t, t.TempDir(), "station", newClock())
	if err := s.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	undo := refuse(t, s, "inbox_senders")
	if key, _, err := s.AddSender("ci", []string{"issues"}); err == nil || key != "" {
		t.Fatalf("want an error and no key, got %q %v", key, err)
	}
	undo()
	if len(s.Senders()) != 0 || s.Inbox("issues") == nil {
		t.Fatalf("memory is not what is stored: senders %v, inbox %v", s.Senders(), s.Inbox("issues"))
	}
}

func TestDBStore_FailedAppendLeavesNoTrace(t *testing.T) {
	dir, c := t.TempDir(), newClock()
	s := openDBStore(t, dir, "station", c)
	if err := s.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	undo := refuse(t, s, "inbox_messages")
	if _, err := s.PostInternal("issues", Message{From: "x", Title: "lost"}); err == nil {
		t.Fatal("want the write error")
	}
	undo()
	id, err := s.PostInternal("issues", Message{From: "x", Title: "kept"})
	if err != nil || id != "inb-1" {
		t.Fatalf("the next post takes the unused id: %q %v", id, err)
	}
	if got := openDBStore(t, dir, "station", c).Messages("issues", 10); len(got) != 1 || got[0].Title != "kept" {
		t.Fatalf("after reopening: %+v", got)
	}
}

// Review C1: a failed save whose read-back also fails keeps the stored
// state in memory, so the next save does not write a wiped inbox.
func TestDBStore_FailedSaveAndFailedReadKeepTheState(t *testing.T) {
	s := openDBStore(t, t.TempDir(), "station", newClock())
	if err := s.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	d := s.b.(dbBackend).d
	undo := refuse(t, s, "inbox_senders")
	d.W.Exec(`ALTER TABLE inbox_flags RENAME TO inbox_flags_away`)
	if _, _, err := s.AddSender("ci", []string{"issues"}); err == nil {
		t.Fatal("want the save error")
	}
	undo()
	d.W.Exec(`ALTER TABLE inbox_flags_away RENAME TO inbox_flags`)
	if s.Inbox("issues") == nil || len(s.Senders()) != 0 {
		t.Fatalf("memory after a failed save: inbox %v senders %v", s.Inbox("issues"), s.Senders())
	}
}

// Review I1: files left in place by a crash after the commit are renamed
// on the next start, and a degraded start can tell the inbox moved.
func TestImportFiles_RenamesWhatACrashLeft(t *testing.T) {
	t.Setenv("RECK_INBOX_BACKEND", "")
	dir, c := t.TempDir(), newClock()
	fs := open(t, dir, c)
	if err := fs.CreateInbox("issues"); err != nil {
		t.Fatal(err)
	}
	fs.Close()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	if _, err := ImportFiles(d, "station", dir, now); err != nil {
		t.Fatal(err)
	}
	if !MovedToDB(dir) {
		t.Fatal("a moved inbox is not marked")
	}
	// The crash: the renames never happened.
	for _, n := range []string{"state.json", "log.jsonl"} {
		os.Rename(filepath.Join(dir, n+".imported-20261207"), filepath.Join(dir, n))
	}
	if n, err := ImportFiles(d, "station", dir, now); err != nil || n != 0 {
		t.Fatalf("second import = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("the files the crash left are still live")
	}
}

// Review M5 (re-graded): one bad log line does not stop the import (and
// with it reck.db on every start).
func TestImportFiles_SkipsABadLogLine(t *testing.T) {
	t.Setenv("RECK_INBOX_BACKEND", "")
	dir, c := t.TempDir(), newClock()
	fs := open(t, dir, c)
	fs.CreateInbox("issues")
	fs.PostInternal("issues", Message{From: "x", Title: "one"})
	fs.Close()
	f, _ := os.OpenFile(filepath.Join(dir, "log.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"id":"inb-1","inbox":"issues","title":"again"}` + "\n" + `{"id":"x","inbox":"issues"}` + "\n")
	f.Close()
	d, _ := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	defer d.Close()
	if n, err := ImportFiles(d, "station", dir, time.Now()); err != nil || n != 1 {
		t.Fatalf("import = %d, %v", n, err)
	}
}
