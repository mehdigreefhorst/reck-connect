package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestSetPanel_ShownRowsBesidePlacedOnes(t *testing.T) {
	e := newDBEnv(t)
	e.ctl.ViewFor(FirstID).Place("c|placed")
	if err := e.ctl.SetPanel(FirstID, []string{"c|placed", "c|awake"}); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetPanel(FirstID, []string{"c|other"}); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.db.R.Query(`SELECT chat_id, placed, shown FROM orchestrator_chats ORDER BY chat_id`)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id string
		var p, s int
		rows.Scan(&id, &p, &s)
		got = append(got, fmt.Sprintf("%s:%d%d", id, p, s))
	}
	if strings.Join(got, " ") != "c|other:01 c|placed:10" {
		t.Fatalf("panel rows = %v", got)
	}
	if p := e.newController(t).ViewFor(FirstID).Placed(); len(p) != 1 || p[0] != "c|placed" {
		t.Fatalf("the app's panel changed what was placed: %v", p)
	}
	if err := e.ctl.SetPanel("o-00000000", nil); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestSetPanel_WithoutTheDatabase(t *testing.T) {
	e := newFileEnv(t)
	if err := e.ctl.SetPanel(FirstID, []string{"c|x"}); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("files: %v", err)
	}
	if _, err := e.ctl.ArtifactStrip(FirstID, 10); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("files strip: %v", err)
	}
}

// A list held in memory after a failed read is the first alone; saving it
// (the user's next rename) must not mark the others removed. Only Remove
// removes.
func TestDBState_AShortListSavedRemovesNothing(t *testing.T) {
	e := newDBEnv(t)
	if _, err := e.ctl.Create("Two"); err != nil {
		t.Fatal(err)
	}
	st := dbState{d: e.db, machine: "station"}
	if err := st.saveList([]entry{{ID: FirstID, Name: "Boss"}}); err != nil {
		t.Fatal(err)
	}
	if l := e.newController(t).List(); len(l) != 2 || l[0].Name != "Boss" {
		t.Fatalf("list after saving a short one = %+v", l)
	}
}

func TestDBSettings_KeptInReckDBAndImportedOnce(t *testing.T) {
	e := newDBEnv(t)
	s := e.ctl.Settings()
	s.Prompt = "be brief"
	if err := e.ctl.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.ctl.Folder(), settingsFile)); !os.IsNotExist(err) {
		t.Fatal("settings written to the file on reck.db")
	}
	if got := e.newController(t).Settings(); got.Prompt != "be brief" {
		t.Fatalf("after a restart: %+v", got)
	}
}

func TestDBSettings_TheFileIsImported(t *testing.T) {
	e := newFileEnv(t)
	s := e.ctl.Settings()
	s.Prompt = "from the file"
	if err := e.ctl.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	e.db = openTestDB(t)
	if got := e.newController(t).Settings(); got.Prompt != "from the file" {
		t.Fatalf("imported: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.ctl.Folder(), settingsFile)); !os.IsNotExist(err) {
		t.Fatal("settings.json not renamed")
	}
}

func TestDBSettings_FailedSaveChangesNothing(t *testing.T) {
	e := newDBEnv(t)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: "FIRST"}); err != nil {
		t.Fatal(err)
	}
	e.db.W.Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON settings BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if err := e.ctl.SetSettings(Settings{UsePaneDefaults: true, Prompt: "SECOND"}); err == nil {
		t.Fatal("want the save error")
	}
	if got := e.ctl.Settings().Prompt; got != "FIRST" {
		t.Fatalf("settings after a failed save: %q", got)
	}
}
