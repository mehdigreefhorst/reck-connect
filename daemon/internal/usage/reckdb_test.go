package usage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// testOpen opens the usage store kept in dir: usage.db, or with
// RECK_USAGE_BACKEND=db a reck.db inside dir, so a reopen finds it.
func testOpen(t *testing.T, dir string) (*Store, error) {
	t.Helper()
	if os.Getenv("RECK_USAGE_BACKEND") != "db" {
		return Open(dir)
	}
	d, err := db.Open(filepath.Join(dir, "reck.db"), db.Options{})
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { d.Close() })
	return OpenOn(d, "station")
}

func openReckDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOpenOn_SettingsJoinReckDBSettings(t *testing.T) {
	d := openReckDB(t)
	s, err := OpenOn(d, "station")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting("quota_poll_interval", "300"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.Setting("quota_poll_interval"); err != nil || !ok || v != "300" {
		t.Fatalf("setting = %q %v %v", v, ok, err)
	}
	var raw string
	if err := d.R.QueryRow(`SELECT value FROM settings WHERE scope = 'station' AND key = 'usage:quota_poll_interval'`).Scan(&raw); err != nil || raw != `"300"` {
		t.Fatalf("row = %q %v", raw, err)
	}
	other, _ := OpenOn(d, "local:abcd")
	if _, ok, _ := other.Setting("quota_poll_interval"); ok {
		t.Fatal("another machine's setting")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.W.Ping(); err != nil {
		t.Fatal("closing the usage store closed reck.db")
	}
}

func TestImportFile_CopiesEveryTableOnce(t *testing.T) {
	src := t.TempDir()
	old, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := old.InsertContextSample(ContextSample{TS: now, SessionID: "s1", PaneID: "p", ProjectID: "web", Agent: "claude-code", UsedPct: 12}); err != nil {
		t.Fatal(err)
	}
	if err := old.SetSetting("quota_poll_interval", "120"); err != nil {
		t.Fatal(err)
	}
	install := old.InstallID()
	// Copy while it is open: the rows may be only in the WAL.
	dir := t.TempDir()
	for _, n := range []string{DBFilename, DBFilename + "-wal", DBFilename + "-shm"} {
		if raw, err := os.ReadFile(filepath.Join(src, n)); err == nil {
			os.WriteFile(filepath.Join(dir, n), raw, 0o600)
		}
	}
	old.Close()

	d := openReckDB(t)
	day := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	n, err := ImportFile(d, "station", dir, day)
	if err != nil || n == 0 {
		t.Fatalf("import = %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, DBFilename+".imported-20261207")); err != nil {
		t.Fatal("usage.db not renamed")
	}
	if _, err := os.Stat(filepath.Join(dir, DBFilename)); !os.IsNotExist(err) {
		t.Fatal("usage.db still live")
	}
	s, err := OpenOn(d, "station")
	if err != nil {
		t.Fatal(err)
	}
	if s.InstallID() != install {
		t.Fatalf("install id %q, want %q", s.InstallID(), install)
	}
	var rows int
	d.R.QueryRow(`SELECT count(*) FROM context_samples WHERE session_id = 's1'`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("context rows = %d", rows)
	}
	if v, ok, _ := s.Setting("quota_poll_interval"); !ok || v != "120" {
		t.Fatalf("setting = %q %v", v, ok)
	}
	if again, err := ImportFile(d, "station", dir, day); err != nil || again != 0 {
		t.Fatalf("second import = %d %v", again, err)
	}
}

func TestOpenOn_InstallIDStable(t *testing.T) {
	d := openReckDB(t)
	a, err := OpenOn(d, "station")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := OpenOn(d, "station")
	if a.InstallID() == "" || a.InstallID() != b.InstallID() {
		t.Fatalf("install ids %q %q", a.InstallID(), b.InstallID())
	}
}
