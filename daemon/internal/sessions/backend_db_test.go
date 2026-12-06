package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestDBBackend_RoundTripsEveryField(t *testing.T) {
	b := dbBackend{d: openTestDB(t), machine: "station"}
	no, empty := false, ""
	at := time.Date(2026, 12, 6, 9, 30, 15, 123_000_000, time.UTC)
	full := Entry{
		SessionID: "sid-1", Name: "n", Cwd: "/w", CreatedAt: at, LastActiveAt: at.Add(time.Hour),
		LastPaneID: "p_7", WasLive: true, DisplayName: "Shown", AutoTitleAtRename: &empty,
		Kind: proto.PaneKindClaude, Launch: &LaunchSpec{GlobalPreamble: "hi", ExtraArgs: []string{"--model", "opus"}},
		KeepAwake: true, Awake: &no,
		LastSleep: &proto.SleepRecord{SleptAt: at, Reason: proto.SleepReasonMemoryFloor, NeedMB: 400},
	}
	shell := Entry{SlotID: "slot-1", Kind: proto.PaneKindShell, Cwd: "/w", ShellArgv: []string{"/bin/zsh", "-l"}, CreatedAt: at}
	bare := Entry{SessionID: "sid-2", Kind: proto.PaneKindClaude}
	in := []Entry{full, shell, bare}
	if err := b.save("p1", in); err != nil {
		t.Fatal(err)
	}
	got, err := b.load("p1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("round trip:\n got  %+v\n want %+v", got, in)
	}
	if got[2].Awake != nil || got[2].AutoTitleAtRename != nil || got[2].Launch != nil || got[2].LastSleep != nil {
		t.Fatal("nil pointers came back set")
	}
}

func TestDBBackend_RemoveAllDeletesOnlyThatProject(t *testing.T) {
	s := NewDBStore(openTestDB(t), "station")
	for _, p := range []string{"p1", "p2"} {
		if err := s.Upsert(p, Entry{SessionID: "sid-" + p, Cwd: "/w"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveAll("p1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Get("p1", "sid-p1"); ok {
		t.Fatal("p1 entry still there")
	}
	if _, ok, _ := s.Get("p2", "sid-p2"); !ok {
		t.Fatal("p2 entry was removed too")
	}
}

func TestDBBackend_MachinesAreSeparate(t *testing.T) {
	d := openTestDB(t)
	st, mac := NewDBStore(d, "station"), NewDBStore(d, "local:abcd1234")
	st.Upsert("p1", Entry{SessionID: "sid-1", Name: "station"})
	mac.Upsert("p1", Entry{SessionID: "sid-1", Name: "mac"})
	if e, _, _ := st.Get("p1", "sid-1"); e.Name != "station" {
		t.Fatalf("station row = %+v", e)
	}
	if err := mac.RemoveAll("p1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.Get("p1", "sid-1"); !ok {
		t.Fatal("the Mac's RemoveAll removed the station's row")
	}
}

func TestDBBackend_ConcurrentTouchesLoseNothing(t *testing.T) {
	s := NewDBStore(openTestDB(t), "station")
	for i := 0; i < 20; i++ {
		if err := s.Upsert("p1", Entry{SessionID: fmt.Sprintf("sid-%d", i), Cwd: "/w"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 1000)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sid := fmt.Sprintf("sid-%d", i)
			for n := 0; n < 25; n++ {
				if err := s.Touch("p1", sid, fmt.Sprintf("pane-%d-%d", i, n), time.Now()); err != nil {
					errs <- err
				}
				if err := s.SetLive("p1", sid, n%2 == 0); err != nil {
					errs <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		e, ok, _ := s.Get("p1", fmt.Sprintf("sid-%d", i))
		if !ok || e.LastPaneID != fmt.Sprintf("pane-%d-24", i) || !e.WasLive {
			t.Fatalf("sid-%d = %+v", i, e)
		}
	}
}

func writeIndex(t *testing.T, dir, project, body string) string {
	t.Helper()
	p := filepath.Join(dir, project+".json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

var importDay = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

const twoRows = `{"entries":[
 {"session_id":"sid-a","name":"a","cwd":"/w","created_at":"2026-01-01T00:00:00Z","last_active_at":"2026-01-02T00:00:00Z","kind":"claude","awake":true},
 {"slot_id":"slot-1","name":"sh","cwd":"/w","kind":"shell","shell_argv":["/bin/zsh","-l"]}]}`

func TestImportFiles_ImportsRenamesAndIsIdempotent(t *testing.T) {
	d, dir := openTestDB(t), t.TempDir()
	p1 := writeIndex(t, dir, "p1", twoRows)
	writeIndex(t, dir, "p2", `{"entries":[{"session_id":"sid-b","cwd":"/x"}]}`)
	rep, err := ImportFiles(d, "station", dir, importDay)
	if err != nil || rep.Projects != 2 || rep.Rows != 3 || len(rep.Skipped) != 0 {
		t.Fatalf("report = %+v, %v", rep, err)
	}
	if _, err := os.Stat(p1 + ".imported-20261206"); err != nil {
		t.Fatal("p1.json was not renamed")
	}
	var ids []string
	rows, _ := d.R.Query(`SELECT id FROM chats ORDER BY id`)
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	want := []string{"station|p1|k:slot-1", "station|p1|s:sid-a", "station|p2|s:sid-b"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v", ids)
	}
	s := NewDBStore(d, "station")
	if e, ok, _ := s.Get("p1", "sid-a"); !ok || e.Awake == nil || !*e.Awake {
		t.Fatalf("sid-a = %+v", e)
	}
	// A second run imports nothing, also when the file comes back.
	os.Rename(p1+".imported-20261206", p1)
	rep, err = ImportFiles(d, "station", dir, importDay)
	if err != nil || rep.Projects != 0 || rep.Rows != 0 {
		t.Fatalf("second report = %+v, %v", rep, err)
	}
}

func TestImportFiles_SkipsAnUnparseableFile(t *testing.T) {
	d, dir := openTestDB(t), t.TempDir()
	bad := writeIndex(t, dir, "bad", `{"entries":[{"session_id"`)
	writeIndex(t, dir, "good", twoRows)
	rep, err := ImportFiles(d, "station", dir, importDay)
	if err != nil || rep.Projects != 1 || len(rep.Skipped) != 1 || rep.Skipped[0] != bad {
		t.Fatalf("report = %+v, %v", rep, err)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal("the bad file was moved")
	}
	if ok, _ := d.Imported("sessions", bad); ok {
		t.Fatal("the bad file was recorded")
	}
}

func TestImportFiles_OrphanProjectGetsAHiddenRow(t *testing.T) {
	d, dir := openTestDB(t), t.TempDir()
	writeIndex(t, dir, "gone", twoRows)
	if _, err := ImportFiles(d, "station", dir, importDay); err != nil {
		t.Fatal(err)
	}
	var removed int64
	if err := d.R.QueryRow(`SELECT removed_at FROM projects WHERE machine='station' AND id='gone'`).Scan(&removed); err != nil || removed == 0 {
		t.Fatalf("orphan project row = %d, %v", removed, err)
	}
}

func TestImportFiles_CrashBeforeRenameReimportsCleanly(t *testing.T) {
	d, dir := openTestDB(t), t.TempDir()
	p1 := writeIndex(t, dir, "p1", twoRows)
	if _, err := ImportFiles(d, "station", dir, importDay); err != nil {
		t.Fatal(err)
	}
	// The daemon then changed a row; the process had died before the rename.
	s := NewDBStore(d, "station")
	if err := s.SetDisplayName("p1", "sid-a", "Renamed since"); err != nil {
		t.Fatal(err)
	}
	os.Rename(p1+".imported-20261206", p1)
	d.W.Exec(`DELETE FROM imports WHERE source=?`, p1)
	rep, err := ImportFiles(d, "station", dir, importDay)
	if err != nil || rep.Projects != 1 {
		t.Fatalf("report = %+v, %v", rep, err)
	}
	var n int
	d.R.QueryRow(`SELECT count(*) FROM chats`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows = %d, want 2", n)
	}
	if e, _, _ := s.Get("p1", "sid-a"); e.DisplayName != "Renamed since" {
		t.Fatalf("the re-import overwrote a newer row: %+v", e)
	}
}

func TestImportFiles_MissingDirIsNothing(t *testing.T) {
	rep, err := ImportFiles(openTestDB(t), "station", filepath.Join(t.TempDir(), "none"), importDay)
	if err != nil || rep.Projects != 0 {
		t.Fatalf("= %+v, %v", rep, err)
	}
}

func TestDBBackend_TouchWritesOnlyTheChangedRow(t *testing.T) {
	d := openTestDB(t)
	s := NewDBStore(d, "station")
	at := time.Now()
	for i := 0; i < 300; i++ {
		if err := s.Upsert("big", Entry{SessionID: fmt.Sprintf("sid-%d", i), Cwd: "/w", CreatedAt: at, LastActiveAt: at, ShellArgv: []string{}}); err != nil {
			t.Fatal(err)
		}
	}
	var before, after int
	d.W.QueryRow(`SELECT total_changes()`).Scan(&before)
	if err := s.Touch("big", "sid-7", "p_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	d.W.QueryRow(`SELECT total_changes()`).Scan(&after)
	if after-before != 1 {
		t.Fatalf("a Touch wrote %d rows, want 1", after-before)
	}
}

func TestImportFiles_RenameFailureStillCommits(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	d, dir := openTestDB(t), t.TempDir()
	writeIndex(t, dir, "p1", twoRows)
	writeIndex(t, dir, "p2", `{"entries":[{"session_id":"sid-b","cwd":"/x"}]}`)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	rep, err := ImportFiles(d, "station", dir, importDay)
	if !errors.Is(err, db.ErrImportedNotRenamed) || rep.Projects != 2 || rep.Rows != 3 {
		t.Fatalf("report = %+v, %v; want both files imported and ErrImportedNotRenamed", rep, err)
	}
}
