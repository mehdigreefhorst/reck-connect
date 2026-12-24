package usage

import (
	"context"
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

// A usage.db written beside a reck.db that already has usage (a start
// without reck.db) is added to it; the install id in reck.db stays.
func TestImportFile_AddsToExistingUsage(t *testing.T) {
	d := openReckDB(t)
	s, err := OpenOn(d, "station")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	sample := func(sid string) ContextSample {
		return ContextSample{TS: at, SessionID: sid, PaneID: "p", ProjectID: "web", Agent: "claude-code", UsedPct: 1}
	}
	if err := s.InsertContextSample(sample("in-db")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	old, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.InsertContextSample(sample("in-file")); err != nil {
		t.Fatal(err)
	}
	old.Close()
	if _, err := ImportFile(d, "station", dir, at); err != nil {
		t.Fatal(err)
	}
	var rows int
	d.R.QueryRow(`SELECT count(*) FROM context_samples`).Scan(&rows)
	if rows != 2 {
		t.Fatalf("rows = %d, want both", rows)
	}
	again, _ := OpenOn(d, "station")
	if again.InstallID() != s.InstallID() {
		t.Fatal("the install id changed")
	}
}

// The daemon stopped after the commit, before the rename: the next start
// renames and copies nothing twice.
func TestImportFile_FinishesAnInterruptedRename(t *testing.T) {
	d := openReckDB(t)
	dir := t.TempDir()
	old, _ := Open(dir)
	old.InsertContextSample(ContextSample{TS: time.Now(), SessionID: "s", PaneID: "p", ProjectID: "web", Agent: "claude-code"})
	old.Close()
	day := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	if _, err := ImportFile(d, "station", dir, day); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, DBFilename)
	if err := os.Rename(path+".imported-20261224", path); err != nil {
		t.Fatal(err)
	}
	if n, err := ImportFile(d, "station", dir, day); err != nil || n != 0 {
		t.Fatalf("second start = %d %v", n, err)
	}
	if !ImportedBefore(dir) {
		t.Fatal("not renamed")
	}
	var rows int
	d.R.QueryRow(`SELECT count(*) FROM context_samples`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("rows = %d", rows)
	}
}

// stalledWriter blocks its first write until released.
type stalledWriter struct{ started, release chan struct{} }

func (w *stalledWriter) Write(b []byte) (int, error) {
	select {
	case <-w.started:
	default:
		close(w.started)
		<-w.release
	}
	return len(b), nil
}

// A slow CSV download must not hold reck.db's one writer.
func TestExport_DoesNotBlockWrites(t *testing.T) {
	d := openReckDB(t)
	s, err := OpenOn(d, "station")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	for i := 0; i < 2000; i++ {
		if _, err := d.W.Exec(`INSERT INTO turn_usage(message_id, ts, session_id) VALUES (?,?,'s')`, i, at.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	w := &stalledWriter{started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := s.ExportCSV(w, ExportParams{Dataset: DatasetTurns, Since: at.Unix() - 60, Until: at.Unix() + 60})
		done <- err
	}()
	<-w.started
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, werr := d.W.ExecContext(ctx, `INSERT INTO settings(scope, key, value, updated_at) VALUES ('station','x','1',0)`)
	close(w.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if werr != nil {
		t.Fatalf("a write waited for the export: %v", werr)
	}
}
