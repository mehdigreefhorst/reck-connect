package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #283: each orchestrator has its own notes file next to the shared
// CLAUDE.md, named in its system prompt.
func TestOwnPreamble_NamesItsNotesFile(t *testing.T) {
	got := ownPreamble("o-12345678", "Session 6 Dec", "")
	if !strings.Contains(got, "notes/o-12345678.md") {
		t.Fatalf("the prompt must name its own notes file: %q", got)
	}
	if strings.Contains(got, "Instructions for you alone") {
		t.Fatal("no extra instructions, no extra block")
	}
	got = ownPreamble(FirstID, "Orchestrator", "Be brief.")
	if !strings.Contains(got, "notes/main.md") || !strings.Contains(got, "Be brief.") {
		t.Fatalf("notes line and extra instructions together: %q", got)
	}
}

func TestWriteNotes(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.WriteNotes(info.ID, "Today: the inbox PR."); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.ctl.Folder(), "notes", info.ID+".md")
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "Today: the inbox PR.\n" {
		t.Fatalf("notes file: %q %v", raw, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
	if err := e.ctl.WriteNotes(info.ID, strings.Repeat("x", MaxNotesChars+1)); !errors.Is(err, ErrInvalidNotes) {
		t.Fatalf("too long must be refused, got %v", err)
	}
	if err := e.ctl.WriteNotes("o-nobody", "x"); err == nil {
		t.Fatal("an unknown orchestrator has no notes")
	}
	if err := e.ctl.WriteNotes(info.ID, "  "); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("empty notes keep the file, emptied")
	}
}

func TestPreEditHook_NotesFilesAllowed(t *testing.T) {
	folder := t.TempDir()
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, p := range []string{"notes/main.md", "notes/o-12345678.md"} {
		if out := runHook(t, folder, t0, edit("s", "Write", filepath.Join(folder, p))); out != "" {
			t.Fatalf("%s: notes files are always allowed, got %q", p, out)
		}
	}
	if out := runHook(t, folder, t0, edit("s", "Write", filepath.Join(folder, "notes", "..", "x.go"))); out == "" {
		t.Fatal("a path that leaves notes/ is checked as usual")
	}
}
