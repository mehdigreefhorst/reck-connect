package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Credentials, the list and the views are daemon state: they live in a
// folder of their own, beside the panes' working folder and never inside
// it, so an orchestrator does not find every token in its own cwd.
func TestState_OutsideThePanesFolder(t *testing.T) {
	e := newFileEnv(t)
	info, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.ViewFor(info.ID).Place("station|p1|s:1")

	state := e.ctl.StateFolder()
	if state != filepath.Join(e.root, stateFolderName) {
		t.Fatalf("state folder = %s", state)
	}
	if rel, err := filepath.Rel(e.ctl.Folder(), state); err == nil && !strings.HasPrefix(rel, "..") {
		t.Fatalf("the state folder %s must not be inside the panes' folder", state)
	}
	st, err := os.Stat(state)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("state folder must be 0700: %v %v", st, err)
	}
	for _, name := range []string{".token", ".token-" + info.ID, registryFile, "view-" + info.ID + ".json"} {
		st, err := os.Stat(filepath.Join(state, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o, want 600", name, st.Mode().Perm())
		}
		if _, err := os.Stat(filepath.Join(e.ctl.Folder(), name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s must not be in the panes' folder: %v", name, err)
		}
	}
}

// A folder from before the state folder: its files move, keeping their
// contents (so running panes keep their tokens), and no copy stays behind.
func TestState_MigratesOldFiles(t *testing.T) {
	e := newFileEnv(t)
	info, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.ViewFor(FirstID).Place("station|p1|s:kept")
	firstTok, otherTok := e.ctl.TokenFor(FirstID), e.ctl.TokenFor(info.ID)

	// Put everything back where an older daemon kept it.
	state, folder := e.ctl.StateFolder(), e.ctl.Folder()
	names := []string{".token", ".token-" + info.ID, registryFile, "view.json"}
	for _, name := range names {
		if err := os.Rename(filepath.Join(state, name), filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}

	c := e.newController(t)
	if c.TokenFor(FirstID) != firstTok || c.TokenFor(info.ID) != otherTok {
		t.Fatal("migrated tokens must keep their values")
	}
	if got := c.ViewFor(FirstID).Placed(); len(got) != 1 || got[0] != "station|p1|s:kept" {
		t.Fatalf("the view moves too: %v", got)
	}
	if len(c.List()) != 2 {
		t.Fatalf("the list moves too: %+v", c.List())
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(folder, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind in the panes' folder: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(state, name)); err != nil {
			t.Errorf("%s not in the state folder: %v", name, err)
		}
	}
}

// When both places have a file (a half-finished move), the state folder's
// copy is the one in use; the stray one is removed.
func TestState_StrayCopyRemoved(t *testing.T) {
	e := newEnv(t)
	tok := e.ctl.TokenFor(FirstID)
	stray := filepath.Join(e.ctl.Folder(), ".token")
	if err := os.WriteFile(stray, []byte("stale-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.newController(t)
	if c.TokenFor(FirstID) != tok {
		t.Fatal("the state folder's token wins")
	}
	if _, err := os.Stat(stray); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the stray token must be removed: %v", err)
	}
}

// No launch flag can give a pane the state folder.
func TestState_NotAddableAsDir(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"--add-dir", e.ctl.StateFolder()},
		{"--add-dir=" + e.ctl.StateFolder()},
		{"--add-dir", filepath.Join(e.ctl.Folder(), "..", stateFolderName)},
	} {
		kept, _ := userLaunchArgs(args, e.ctl.Folder())
		if len(kept) != 0 {
			t.Errorf("%v must be left out, kept %v", args, kept)
		}
	}
}

// A state folder someone loosened is tightened again.
func TestState_FolderTightened(t *testing.T) {
	e := newEnv(t)
	if err := os.Chmod(e.ctl.StateFolder(), 0o755); err != nil {
		t.Fatal(err)
	}
	c := e.newController(t)
	st, err := os.Stat(c.StateFolder())
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("state folder must be 0700 again: %v %v", st, err)
	}
}
