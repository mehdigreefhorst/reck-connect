package db

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

const base = `CREATE TABLE imports(area TEXT NOT NULL, source TEXT NOT NULL, rows INTEGER NOT NULL,
  imported_at INTEGER NOT NULL, PRIMARY KEY (area, source));`

func fs1() fstest.MapFS {
	return fstest.MapFS{"0001_base.sql": {Data: []byte(base)}}
}

func fs2(second string) fstest.MapFS {
	m := fs1()
	m["0002_extra.sql"] = &fstest.MapFile{Data: []byte(second)}
	return m
}

func open(t *testing.T, path string, opts Options) *DB {
	t.Helper()
	d, err := Open(path, opts)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return d
}

func version(t *testing.T, d *DB) int {
	t.Helper()
	v, err := d.Version()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func backups(t *testing.T, dir string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, "reck.db.bak-*"))
	return m
}

func tableExists(t *testing.T, d *DB, name string) bool {
	t.Helper()
	var n int
	if err := d.R.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// latest is the newest embedded migration.
func latest(t *testing.T) int {
	t.Helper()
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	steps, err := loadSteps(sub)
	if err != nil {
		t.Fatal(err)
	}
	return steps[len(steps)-1].version
}

func TestOpen_FreshFileAppliesAllMigrations(t *testing.T) {
	dir := t.TempDir()
	d := open(t, filepath.Join(dir, "reck.db"), Options{})
	defer d.Close()
	if v := version(t, d); v != latest(t) {
		t.Fatalf("version = %d, want %d", v, latest(t))
	}
	for _, tbl := range []string{"projects", "chats", "imports", "schema_migrations"} {
		if !tableExists(t, d, tbl) {
			t.Errorf("table %s missing", tbl)
		}
	}
	if b := backups(t, dir); len(b) != 0 {
		t.Errorf("a fresh database got a backup: %v", b)
	}
}

func TestOpen_IsIdempotent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reck.db")
	open(t, p, Options{}).Close()
	d := open(t, p, Options{})
	defer d.Close()
	if v := version(t, d); v != latest(t) {
		t.Fatalf("version = %d, want %d", v, latest(t))
	}
	if b := backups(t, dir); len(b) != 0 {
		t.Errorf("reopen without pending steps made a backup: %v", b)
	}
}

func TestOpen_BacksUpBeforeAPendingStep(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reck.db")
	open(t, p, Options{Migrations: fs1()}).Close()
	d := open(t, p, Options{Migrations: fs2(`CREATE TABLE extra(x INTEGER);`)})
	defer d.Close()
	if v := version(t, d); v != 2 {
		t.Fatalf("live version = %d, want 2", v)
	}
	b := backups(t, dir)
	if len(b) != 1 || filepath.Base(b[0])[:len("reck.db.bak-1-")] != "reck.db.bak-1-" {
		t.Fatalf("backups = %v, want one reck.db.bak-1-*", b)
	}
	bd := open(t, b[0], Options{Migrations: fs1()})
	defer bd.Close()
	if v := version(t, bd); v != 1 {
		t.Fatalf("backup version = %d, want 1", v)
	}
}

func TestOpen_FailingStepRollsBackAndErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reck.db")
	open(t, p, Options{Migrations: fs1()}).Close()
	if _, err := Open(p, Options{Migrations: fs2("CREATE TABLE half(x INTEGER);\nTHIS IS NOT SQL;")}); err == nil {
		t.Fatal("open with a bad step succeeded")
	}
	d := open(t, p, Options{Migrations: fs1()})
	defer d.Close()
	if v := version(t, d); v != 1 {
		t.Fatalf("version = %d, want 1", v)
	}
	if tableExists(t, d, "half") {
		t.Fatal("the failed step left a table behind")
	}
}

func TestOpen_BackupFailureStopsTheMigration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "reck.db")
	open(t, p, Options{Migrations: fs1()}).Close()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, err := Open(p, Options{Migrations: fs2(`CREATE TABLE extra(x INTEGER);`)}); err == nil {
		t.Fatal("open succeeded although the backup could not be written")
	}
	os.Chmod(dir, 0o700)
	d := open(t, p, Options{Migrations: fs1()})
	defer d.Close()
	if v := version(t, d); v != 1 {
		t.Fatalf("version = %d, want 1", v)
	}
}

func TestOpen_RejectsGapsAndDuplicates(t *testing.T) {
	gap := fstest.MapFS{"0001_a.sql": {Data: []byte(base)}, "0003_c.sql": {Data: []byte("SELECT 1;")}}
	if _, err := Open(filepath.Join(t.TempDir(), "reck.db"), Options{Migrations: gap}); err == nil {
		t.Error("a gap in the numbering was accepted")
	}
	dup := fstest.MapFS{"0001_a.sql": {Data: []byte(base)}, "0001_b.sql": {Data: []byte("SELECT 1;")}}
	if _, err := Open(filepath.Join(t.TempDir(), "reck.db"), Options{Migrations: dup}); err == nil {
		t.Error("a duplicate number was accepted")
	}
}

func TestReadHandleCannotWrite(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "reck.db"), Options{})
	defer d.Close()
	if _, err := d.R.Exec(`INSERT INTO imports(area, source, rows, imported_at) VALUES ('a','b',1,1)`); err == nil {
		t.Fatal("the read handle wrote")
	}
}

func TestRecordImport_ThenImported(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "reck.db"), Options{})
	defer d.Close()
	tx, err := d.W.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordImport(tx, "projects", "/x/projects.toml", 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.Imported("projects", "/x/projects.toml"); err != nil || !ok {
		t.Fatalf("Imported = %v, %v", ok, err)
	}
	if ok, _ := d.Imported("projects", "/y"); ok {
		t.Fatal("an unrecorded source reads as imported")
	}
}

func TestOpen_ConcurrentWritesDoNotLock(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "reck.db"), Options{})
	defer d.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 1000)
	for g := 0; g < 50; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_, err := d.W.Exec(`INSERT INTO imports(area, source, rows, imported_at) VALUES (?,?,0,0)`,
					"c", fmt.Sprintf("%d-%d", g, i))
				if err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var n int
	d.R.QueryRow(`SELECT count(*) FROM imports WHERE area='c'`).Scan(&n)
	if n != 1000 {
		t.Fatalf("rows = %d, want 1000", n)
	}
}

func TestMs_RoundTrip(t *testing.T) {
	if NowMs(time.Time{}) != 0 || !FromMs(0).IsZero() {
		t.Fatal("the zero time must map to 0 and back")
	}
	now := time.Now()
	if got := FromMs(NowMs(now)); !got.Equal(now.Truncate(time.Millisecond)) || got.Location() != time.UTC {
		t.Fatalf("round trip = %v", got)
	}
}
