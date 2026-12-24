package settingsdb

import (
	"errors"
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

func TestBlobs_RoundTripAndMissing(t *testing.T) {
	d := openDB(t)
	for name, b := range map[string]Blob{
		"file": File(filepath.Join(t.TempDir(), "sub", "x.json")),
		"row":  Row(d, "station", "x"),
	} {
		if _, err := b.Load(); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: missing = %v", name, err)
		}
		if err := b.Save([]byte(`{"a":1}`)); err != nil {
			t.Fatal(name, err)
		}
		if err := b.Save([]byte(`{"a":2}`)); err != nil {
			t.Fatal(name, err)
		}
		if raw, err := b.Load(); err != nil || string(raw) != `{"a":2}` {
			t.Fatalf("%s: load = %s %v", name, raw, err)
		}
	}
}

func TestRow_MachinesApart(t *testing.T) {
	d := openDB(t)
	Row(d, "station", "x").Save([]byte(`1`))
	if _, err := Row(d, "local:abcd", "x").Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("another machine's setting: %v", err)
	}
}

func TestImportFile_OnceRenamedAndBadLeft(t *testing.T) {
	d := openDB(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	good := filepath.Join(dir, "summaries-settings.json")
	os.WriteFile(good, []byte(`{"x":1}`), 0o600)
	if ok, err := ImportFile(d, "station", "summaries-settings", good, now); err != nil || !ok {
		t.Fatalf("import = %v %v", ok, err)
	}
	if raw, err := Row(d, "station", "summaries-settings").Load(); err != nil || string(raw) != `{"x":1}` {
		t.Fatalf("row = %s %v", raw, err)
	}
	if _, err := os.Stat(good + ".imported-20261207"); err != nil {
		t.Fatal("not renamed")
	}
	if ok, err := ImportFile(d, "station", "summaries-settings", good, now); err != nil || ok {
		t.Fatalf("second import = %v %v", ok, err)
	}
	bad := filepath.Join(dir, "artifacts-settings.json")
	os.WriteFile(bad, []byte(`{not json`), 0o600)
	if ok, err := ImportFile(d, "station", "artifacts-settings", bad, now); err != nil || ok {
		t.Fatalf("bad file = %v %v", ok, err)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal("a bad file must stay in place")
	}
}

// Settings saved in reck.db are newer than a file written by a start
// without reck.db: the file never replaces them.
func TestImportFile_KeepsSettingsAlreadyInTheDatabase(t *testing.T) {
	d := openDB(t)
	if err := Row(d, "station", "x").Save([]byte(`{"mine":true}`)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"mine":false}`), 0o600)
	if _, err := ImportFile(d, "station", "x", path, time.Now()); err != nil {
		t.Fatal(err)
	}
	if raw, err := Row(d, "station", "x").Load(); err != nil || string(raw) != `{"mine":true}` {
		t.Fatalf("row = %s %v", raw, err)
	}
}
