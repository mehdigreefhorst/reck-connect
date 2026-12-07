package orchestrator

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// newDBEnv is newEnv with the state in reck.db.
func newDBEnv(t *testing.T) *env {
	t.Setenv("RECK_ORCH_BACKEND", "db")
	return newEnv(t)
}

// newFileEnv is newEnv on the files, for tests of the file format.
func newFileEnv(t *testing.T) *env {
	t.Setenv("RECK_ORCH_BACKEND", "")
	return newEnv(t)
}

func stateDir(e *env) string { return filepath.Join(e.root, stateFolderName) }

func TestDBState_ListSurvivesARestart(t *testing.T) {
	e := newDBEnv(t)
	two, err := e.ctl.Create("Two")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Rename(FirstID, "Boss"); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	p := DefaultPermissions()
	p.Actions.Send = false
	if err := e.ctl.SetPermissions(two.ID, p); err != nil {
		t.Fatal(err)
	}
	again := e.newController(t)
	list := again.List()
	if len(list) != 2 || list[0].Name != "Boss" || !list[0].Hidden || list[1].ID != two.ID {
		t.Fatalf("list after restart = %+v", list)
	}
	if again.permsFor(two.ID).Actions.Send {
		t.Fatal("permissions lost")
	}
	if _, err := os.Stat(filepath.Join(stateDir(e), registryFile)); !os.IsNotExist(err) {
		t.Fatal("the DB store wrote orchestrators.json")
	}
}

func TestDBState_DamagedPermissionsLoadLocked(t *testing.T) {
	e := newDBEnv(t)
	two, err := e.ctl.Create("Two")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.W.Exec(`UPDATE orchestrators SET permissions = '{not json' WHERE id = ?`, two.ID); err != nil {
		t.Fatal(err)
	}
	again := e.newController(t)
	if got := again.permsFor(two.ID); got.Actions.Send || got.Actions.Read {
		t.Fatalf("damaged permissions widened to %+v", got)
	}
	if !again.closed(two.ID) {
		t.Fatal("an orchestrator with damaged permissions must wait closed")
	}
}

func TestDBState_PlacedChatsKeptInOrder(t *testing.T) {
	e := newDBEnv(t)
	v := e.ctl.ViewFor(FirstID)
	for _, id := range []string{"c|a", "c|b", "c|c"} {
		v.Place(id)
	}
	v.Remove("c|b")
	got := e.newController(t).ViewFor(FirstID).Placed()
	if len(got) != 2 || got[0] != "c|a" || got[1] != "c|c" {
		t.Fatalf("placed after restart = %v", got)
	}
	var n int
	e.db.R.QueryRow(`SELECT count(*) FROM orchestrator_chats WHERE chat_id = 'c|b'`).Scan(&n)
	if n != 0 {
		t.Fatal("a row neither placed nor shown was kept")
	}
}

func TestDBState_RemoveKeepsTheRow(t *testing.T) {
	e := newDBEnv(t)
	two, err := e.ctl.Create("Two")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Remove(two.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.newController(t).List()) != 1 {
		t.Fatal("a removed orchestrator came back")
	}
	var removed any
	if err := e.db.R.QueryRow(`SELECT removed_at FROM orchestrators WHERE id = ?`, two.ID).Scan(&removed); err != nil || removed == nil {
		t.Fatalf("row not kept marked removed: %v %v", removed, err)
	}
}

func TestImportState_OnceAndRenamed(t *testing.T) {
	e := newFileEnv(t) // files
	two, err := e.ctl.Create("Two")
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.ViewFor(two.ID).Place("c|x")
	e.ctl.ViewFor(FirstID).Place("c|y")
	if err := e.ctl.SetHidden(two.ID, true); err != nil {
		t.Fatal(err)
	}
	e.db = openTestDB(t)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	n, err := ImportState(e.db, "station", stateDir(e), now)
	if err != nil || n != 2 {
		t.Fatalf("import = %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(stateDir(e), registryFile+".imported-20261207")); err != nil {
		t.Fatal("orchestrators.json not renamed")
	}
	again := e.newController(t)
	if l := again.List(); len(l) != 2 || !l[1].Hidden {
		t.Fatalf("imported list = %+v", l)
	}
	if p := again.ViewFor(two.ID).Placed(); len(p) != 1 || p[0] != "c|x" {
		t.Fatalf("imported placed = %v", p)
	}
	if p := again.ViewFor(FirstID).Placed(); len(p) != 1 || p[0] != "c|y" {
		t.Fatalf("imported first placed = %v", p)
	}
	if n, err := ImportState(e.db, "station", stateDir(e), now); err != nil || n != 0 {
		t.Fatalf("second import = %d, %v", n, err)
	}
}

// orchestrators.json wrote hidden but never read it back.
func TestLoadRegistry_HiddenSurvivesAReload(t *testing.T) {
	e := newFileEnv(t)
	two, err := e.ctl.Create("Two")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetHidden(two.ID, true); err != nil {
		t.Fatal(err)
	}
	if l := e.newController(t).List(); !l[1].Hidden {
		t.Fatal("hidden lost on reload")
	}
}
