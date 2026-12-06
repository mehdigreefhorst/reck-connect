package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

func shellFor(t *testing.T) []string {
	t.Helper()
	for _, sh := range []string{"/bin/sh", "/bin/bash", "/bin/zsh"} {
		if _, err := os.Stat(sh); err == nil {
			return []string{sh, "-l"}
		}
	}
	t.Skip("no shell found")
	return nil
}

func proj(t *testing.T, id string) Project {
	return Project{ID: id, Name: "Name " + id, Cwd: t.TempDir(), Shell: shellFor(t)}
}

func ids(r *Registry) string {
	var out []string
	for _, p := range r.Projects {
		out = append(out, p.ID)
	}
	return strings.Join(out, ",")
}

func mustLoad(t *testing.T, s ProjectStore) *Registry {
	t.Helper()
	r, _, err := s.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return r
}

func find(r *Registry, id string) (Project, bool) {
	for _, p := range r.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

func testProjectStore(t *testing.T, newStore func(t *testing.T) ProjectStore) {
	t.Run("AppendThenLoad", func(t *testing.T) {
		s := newStore(t)
		p := proj(t, "alpha")
		p.Preamble = "line one\nline two\n"
		p.DefaultPane = "shell"
		if err := s.Append(p); err != nil {
			t.Fatal(err)
		}
		got, ok := find(mustLoad(t, s), "alpha")
		if !ok || !got.Available || got.Name != p.Name || got.Cwd != filepath.Clean(p.Cwd) ||
			got.Preamble != p.Preamble || got.DefaultPane != "shell" || got.Shell[0] != p.Shell[0] {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("MissingCwdIsUnavailable", func(t *testing.T) {
		s := newStore(t)
		p := proj(t, "gone")
		p.Cwd = filepath.Join(p.Cwd, "nope")
		if err := s.Append(p); err != nil {
			t.Fatal(err)
		}
		got, ok := find(mustLoad(t, s), "gone")
		if !ok || got.Available {
			t.Fatalf("got %+v, %v", got, ok)
		}
	})
	t.Run("DuplicateRejected", func(t *testing.T) {
		s := newStore(t)
		if err := s.Append(proj(t, "dup")); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(proj(t, "dup")); err == nil {
			t.Fatal("duplicate accepted")
		}
	})
	t.Run("Archive", func(t *testing.T) {
		s := newStore(t)
		s.Append(proj(t, "a"))
		if err := s.SetArchived("a", true); err != nil {
			t.Fatal(err)
		}
		if p, _ := find(mustLoad(t, s), "a"); !p.Archived {
			t.Fatal("not archived")
		}
		s.SetArchived("a", false)
		if p, _ := find(mustLoad(t, s), "a"); p.Archived {
			t.Fatal("still archived")
		}
	})
	t.Run("DisplayName", func(t *testing.T) {
		s := newStore(t)
		s.Append(proj(t, "a"))
		s.SetDisplayName("a", "Shown")
		if p, _ := find(mustLoad(t, s), "a"); p.DisplayName != "Shown" {
			t.Fatalf("display = %q", p.DisplayName)
		}
		s.SetDisplayName("a", "")
		if p, _ := find(mustLoad(t, s), "a"); p.DisplayName != "" {
			t.Fatalf("display = %q", p.DisplayName)
		}
	})
	t.Run("RemoveKeepsOrder", func(t *testing.T) {
		s := newStore(t)
		for _, id := range []string{"p1", "p2", "p3", "p4", "p5"} {
			if err := s.Append(proj(t, id)); err != nil {
				t.Fatal(err)
			}
		}
		if got := ids(mustLoad(t, s)); got != "p1,p2,p3,p4,p5" {
			t.Fatalf("order = %s", got)
		}
		if err := s.Remove("p3"); err != nil {
			t.Fatal(err)
		}
		if got := ids(mustLoad(t, s)); got != "p1,p2,p4,p5" {
			t.Fatalf("after remove = %s", got)
		}
		s.Append(proj(t, "p6"))
		if got := ids(mustLoad(t, s)); got != "p1,p2,p4,p5,p6" {
			t.Fatalf("after append = %s", got)
		}
	})
	t.Run("UnknownIDIsANoOp", func(t *testing.T) {
		s := newStore(t)
		s.Append(proj(t, "a"))
		for name, err := range map[string]error{
			"archive": s.SetArchived("zz", true),
			"display": s.SetDisplayName("zz", "x"),
			"remove":  s.Remove("zz"),
		} {
			if err != nil {
				t.Errorf("%s of an unknown id: %v", name, err)
			}
		}
		if got := ids(mustLoad(t, s)); got != "a" {
			t.Fatalf("projects = %s", got)
		}
	})
}

func newFileStore(t *testing.T) ProjectStore {
	p := filepath.Join(t.TempDir(), "projects.toml")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return FileProjects(p)
}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestFileProjects(t *testing.T) { testProjectStore(t, newFileStore) }

func TestDBProjects(t *testing.T) {
	testProjectStore(t, func(t *testing.T) ProjectStore { return DBProjects(openDB(t), "station") })
}

func TestDBProjects_MachinesDoNotCollide(t *testing.T) {
	d := openDB(t)
	st, mac := DBProjects(d, "station"), DBProjects(d, "local:abcd1234")
	if err := st.Append(proj(t, "reck-connect")); err != nil {
		t.Fatal(err)
	}
	if err := mac.Append(proj(t, "reck-connect")); err != nil {
		t.Fatalf("same id on another machine: %v", err)
	}
	mac.SetArchived("reck-connect", true)
	if p, _ := find(mustLoad(t, st), "reck-connect"); p.Archived {
		t.Fatal("archiving on the Mac archived the station's project")
	}
	if got := ids(mustLoad(t, mac)); got != "reck-connect" {
		t.Fatalf("mac = %s", got)
	}
}

func writeToml(t *testing.T, dir string, projects ...Project) string {
	t.Helper()
	p := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, pr := range projects {
		if err := AppendProject(p, pr); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

var day = time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)

func TestImportProjectsFile_ImportsOnceAndRenames(t *testing.T) {
	dir := t.TempDir()
	a, b := proj(t, "one"), proj(t, "two")
	a.Archived, b.DisplayName = true, "Second"
	path := writeToml(t, dir, a, b)
	d := openDB(t)
	n, err := ImportProjectsFile(d, "station", path, day)
	if err != nil || n != 2 {
		t.Fatalf("import = %d, %v", n, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("projects.toml was not renamed")
	}
	if _, err := os.Stat(path + ".imported-20261206"); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	r := mustLoad(t, DBProjects(d, "station"))
	if ids(r) != "one,two" {
		t.Fatalf("ids = %s", ids(r))
	}
	if p, _ := find(r, "one"); !p.Archived {
		t.Error("archived flag lost")
	}
	if p, _ := find(r, "two"); p.DisplayName != "Second" {
		t.Error("display name lost")
	}
	// A projects.toml written again later (an install script) is not imported again.
	writeToml(t, dir, proj(t, "three"))
	if n, err := ImportProjectsFile(d, "station", path, day); err != nil || n != 0 {
		t.Fatalf("second import = %d, %v", n, err)
	}
	if ids(mustLoad(t, DBProjects(d, "station"))) != "one,two" {
		t.Fatal("second import changed the table")
	}
}

func TestImportProjectsFile_MissingFileIsNothing(t *testing.T) {
	d := openDB(t)
	path := filepath.Join(t.TempDir(), "projects.toml")
	if n, err := ImportProjectsFile(d, "station", path, day); err != nil || n != 0 {
		t.Fatalf("= %d, %v", n, err)
	}
	if ok, _ := d.Imported("projects", path); ok {
		t.Fatal("a missing file was recorded as imported")
	}
}

func TestImportProjectsFile_BadTOMLLeavesTheFile(t *testing.T) {
	d := openDB(t)
	path := filepath.Join(t.TempDir(), "projects.toml")
	os.WriteFile(path, []byte("[[project]\nid = "), 0o600)
	if _, err := ImportProjectsFile(d, "station", path, day); err == nil {
		t.Fatal("bad TOML imported")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("bad file was moved")
	}
	if ok, _ := d.Imported("projects", path); ok {
		t.Fatal("recorded as imported")
	}
}

func TestImportProjectsFile_KeepsProjectsLoadWouldSkip(t *testing.T) {
	// A shell that does not resolve today makes Load skip the project with a
	// warning. The import keeps the row as written, so fixing the shell
	// later brings the project back instead of having lost it.
	dir := t.TempDir()
	path := filepath.Join(dir, "projects.toml")
	os.WriteFile(path, []byte("[[project]]\nid = \"odd\"\nname = \"Odd\"\ncwd = \""+dir+"\"\nshell = [\"no-such-shell-xyz\"]\n"), 0o600)
	d := openDB(t)
	if n, err := ImportProjectsFile(d, "station", path, day); err != nil || n != 1 {
		t.Fatalf("= %d, %v", n, err)
	}
	r, warns, _ := DBProjects(d, "station").Load()
	if len(r.Projects) != 0 || len(warns) == 0 {
		t.Fatalf("Load should skip it with a warning: %v %v", ids(r), warns)
	}
}

func TestReadOnlyProjects_RefusesWrites(t *testing.T) {
	path := writeToml(t, t.TempDir(), proj(t, "a"))
	s := ReadOnlyProjects(FileProjects(path))
	if ids(mustLoad(t, s)) != "a" {
		t.Fatal("load")
	}
	if err := s.Append(proj(t, "b")); err == nil {
		t.Fatal("append accepted")
	}
	if err := s.SetArchived("a", true); err == nil {
		t.Fatal("archive accepted")
	}
}

func TestDBProjects_RemoveKeepsTheRowAndReAddRevivesIt(t *testing.T) {
	d := openDB(t)
	s := DBProjects(d, "station")
	s.Append(proj(t, "a"))
	s.Append(proj(t, "b"))
	if err := s.Remove("a"); err != nil {
		t.Fatal(err)
	}
	var n int
	d.R.QueryRow(`SELECT count(*) FROM projects WHERE id='a' AND removed_at IS NOT NULL`).Scan(&n)
	if n != 1 {
		t.Fatal("removed project row is gone")
	}
	if err := s.SetArchived("a", true); err != nil {
		t.Fatal(err)
	}
	again := proj(t, "a")
	again.Name = "Again"
	if err := s.Append(again); err != nil {
		t.Fatalf("re-adding a removed id: %v", err)
	}
	r := mustLoad(t, s)
	if ids(r) != "b,a" {
		t.Fatalf("ids = %s", ids(r))
	}
	if p, _ := find(r, "a"); p.Name != "Again" || p.Archived {
		t.Fatalf("revived = %+v", p)
	}
}

func TestImportProjectsFile_RenameFailureStillCommits(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := writeToml(t, dir, proj(t, "one"))
	d := openDB(t)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	n, err := ImportProjectsFile(d, "station", path, day)
	if !errors.Is(err, db.ErrImportedNotRenamed) || n != 1 {
		t.Fatalf("= %d, %v; want 1 and ErrImportedNotRenamed", n, err)
	}
	if ids(mustLoad(t, DBProjects(d, "station"))) != "one" {
		t.Fatal("the import was not committed")
	}
}
