package artifacts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// fileStoreWith writes chips the way the Mac's file store does.
func fileStoreWith(t *testing.T, dir, project, session string, arts ...proto.PaneArtifact) {
	t.Helper()
	fs := NewStore(dir)
	for _, a := range arts {
		if _, err := fs.Upsert(project, session, a, 0, a.UpdatedAt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestImportFiles_OnceAndRenamed(t *testing.T) {
	dir := t.TempDir()
	fileStoreWith(t, dir, "p1", "s1",
		proto.PaneArtifact{URL: urlA, Title: "A", Slug: "slug-a", UpdatedAt: t0},
		proto.PaneArtifact{URL: urlB, Title: "B", UpdatedAt: t0.Add(time.Minute)})
	fileStoreWith(t, dir, "p2", "s2", proto.PaneArtifact{URL: urlA, Title: "A", UpdatedAt: t0})
	d := openTestDB(t)
	rep, err := ImportFiles(d, "m1", dir, t0)
	if err != nil || rep.Files != 2 || rep.Rows != 3 || len(rep.Skipped) != 0 {
		t.Fatalf("import = %+v, %v", rep, err)
	}
	s := NewDBStore(d, "m1")
	if got, _ := s.List("p1", "s1", 0); !eq(titles(got), []string{"B", "A"}) || got[1].Slug != "slug-a" || !got[0].UpdatedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("p1/s1 = %+v", got)
	}
	if got, _ := s.List("p2", "s2", 0); !eq(titles(got), []string{"A"}) {
		t.Fatalf("p2/s2 = %v", titles(got))
	}
	if _, err := os.Stat(filepath.Join(dir, "p1", "s1.json.imported-20261206")); err != nil {
		t.Fatalf("not renamed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "p1", "s1.json")); !os.IsNotExist(err) {
		t.Fatalf("original still there: %v", err)
	}
	if again, err := ImportFiles(d, "m1", dir, t0); err != nil || again.Files != 0 {
		t.Fatalf("second run = %+v, %v", again, err)
	}
}

func TestImportFiles_BadFileLeftInPlace(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "p1", "s1.json")
	os.MkdirAll(filepath.Dir(bad), 0o700)
	os.WriteFile(bad, []byte("{not json"), 0o600)
	rep, err := ImportFiles(openTestDB(t), "m1", dir, t0)
	if err != nil || rep.Files != 0 || len(rep.Skipped) != 1 || rep.Skipped[0] != bad {
		t.Fatalf("import = %+v, %v", rep, err)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatalf("bad file moved: %v", err)
	}
}

func TestImportFiles_DoesNotOverwriteNewerRows(t *testing.T) {
	dir := t.TempDir()
	fileStoreWith(t, dir, "p1", "s1", proto.PaneArtifact{URL: urlA, Title: "old title", UpdatedAt: t0})
	d := openTestDB(t)
	put(t, NewDBStore(d, "m1"), urlA, "new title", "", 0, t0.Add(time.Hour)) // p1/sess
	if _, err := NewDBStore(d, "m1").Upsert("p1", "s1", proto.PaneArtifact{URL: urlA, Title: "new title"}, 0, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportFiles(d, "m1", dir, t0); err != nil {
		t.Fatal(err)
	}
	got, _ := NewDBStore(d, "m1").List("p1", "s1", 0)
	if len(got) != 1 || got[0].Title != "new title" || !got[0].UpdatedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("an older file overwrote a newer row: %+v", got)
	}
}

func TestImportFiles_RenameFailureStillCommits(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	fileStoreWith(t, dir, "p1", "s1", proto.PaneArtifact{URL: urlA, Title: "A", UpdatedAt: t0})
	sub := filepath.Join(dir, "p1")
	os.Chmod(sub, 0o500)
	defer os.Chmod(sub, 0o700)
	d := openTestDB(t)
	_, err := ImportFiles(d, "m1", dir, t0)
	if !errors.Is(err, db.ErrImportedNotRenamed) {
		t.Fatalf("err = %v, want ErrImportedNotRenamed", err)
	}
	if got, _ := NewDBStore(d, "m1").List("p1", "s1", 0); len(got) != 1 {
		t.Fatalf("rows not committed: %v", got)
	}
	if again, err := ImportFiles(d, "m1", dir, t0); err != nil || again.Files != 0 {
		t.Fatalf("a ledgered file was imported again: %+v %v", again, err)
	}
}
