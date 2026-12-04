package orchestrator

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRegistry(t *testing.T, dir, raw string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, registryFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertLocked(t *testing.T, id string, p Permissions) {
	t.Helper()
	for _, a := range allActions {
		if p.Allows(a) {
			t.Errorf("%s: damaged must not allow %s", id, a)
		}
	}
	if p.Reports || p.AllowsProject(MachineStation, "web") {
		t.Errorf("%s: damaged must fail closed: %+v", id, p)
	}
}

// A wrong type in one entry's permissions locks that entry only; the
// others load as stored.
func TestRegistry_WrongTypeInPermissionsLocksThatEntryOnly(t *testing.T) {
	dir := t.TempDir()
	writeRegistry(t, dir, `{"orchestrators":[
		{"id":"main","name":"Orchestrator","adopted":true},
		{"id":"o-0000000a","name":"Ops","adopted":true,"permissions":{"reports":"no"}},
		{"id":"o-0000000b","name":"Research","adopted":true,"session_id":"s-b"}]}`)
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("every entry must survive: %+v", entries)
	}
	assertLocked(t, "o-0000000a", entries[1].permissions())
	if entries[1].Name != "Ops" {
		t.Errorf("the damaged entry keeps its name: %+v", entries[1])
	}
	if p := entries[2].permissions(); !p.Allows(ActionSend) || entries[2].SessionID != "s-b" {
		t.Errorf("the other entry is untouched: %+v %+v", entries[2], p)
	}
	if p := entries[0].permissions(); !p.Allows(ActionSend) {
		t.Errorf("the first is untouched: %+v", p)
	}
}

// A string where a bool belongs, outside the permissions, damages that
// entry: it keeps its id and name, is locked and is not started.
func TestRegistry_WrongTypeInEntryLocksAndClosesIt(t *testing.T) {
	dir := t.TempDir()
	writeRegistry(t, dir, `{"orchestrators":[
		{"id":"main","name":"Orchestrator","adopted":true},
		{"id":"o-0000000a","name":"Ops","adopted":"yes","session_id":"s-a"},
		{"id":"o-0000000b","name":"Research","adopted":true}]}`)
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[1].ID != "o-0000000a" || entries[1].Name != "Ops" || entries[1].SessionID != "s-a" {
		t.Fatalf("entries = %+v", entries)
	}
	assertLocked(t, "o-0000000a", entries[1].permissions())
	if !entries[1].Closed {
		t.Error("a damaged entry is not started until the user opens it")
	}
	if p := entries[2].permissions(); !p.Allows(ActionSend) || entries[2].Closed {
		t.Errorf("the other entry is untouched: %+v", entries[2])
	}
}

// The first can never be closed; damaged, it is locked instead.
func TestRegistry_DamagedFirstIsLockedNotClosed(t *testing.T) {
	dir := t.TempDir()
	writeRegistry(t, dir, `{"orchestrators":[{"id":"main","name":"Orchestrator","closed":"yes"}]}`)
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].Closed {
		t.Fatal("the first is never closed")
	}
	assertLocked(t, FirstID, entries[0].permissions())
}

// A file that cannot be read at all: the first starts locked, the file
// is backed up and left as it is.
func TestRegistry_UndecodableFileBackedUpAndFirstLocked(t *testing.T) {
	dir := t.TempDir()
	raw := `{"orchestrators":{"id":"main"}}`
	writeRegistry(t, dir, raw)
	entries, err := loadRegistry(dir)
	if !errors.Is(err, errRegistryDamaged) {
		t.Fatalf("err = %v", err)
	}
	if len(entries) != 1 || entries[0].ID != FirstID {
		t.Fatalf("entries = %+v", entries)
	}
	assertLocked(t, FirstID, entries[0].permissions())
	got, _ := os.ReadFile(filepath.Join(dir, registryFile))
	if string(got) != raw {
		t.Fatal("the damaged file must be left as it is")
	}
	backups, _ := filepath.Glob(filepath.Join(dir, registryFile+".damaged-*"))
	if len(backups) != 1 {
		t.Fatalf("one backup expected: %v", backups)
	}
	b, _ := os.ReadFile(backups[0])
	st, _ := os.Stat(backups[0])
	if string(b) != raw || st.Mode().Perm() != 0o600 {
		t.Fatalf("backup = %q mode %o", b, st.Mode().Perm())
	}
	// Loading it again (a restart) keeps the one copy.
	if _, err := loadRegistry(dir); !errors.Is(err, errRegistryDamaged) {
		t.Fatal(err)
	}
	if again, _ := filepath.Glob(filepath.Join(dir, registryFile+".damaged-*")); len(again) != 1 {
		t.Fatalf("still one backup expected: %v", again)
	}
}

// With an undecodable list the daemon never overwrites it on its own
// (starting the first records its conversation in memory only); the
// next save the user makes writes it.
func TestController_DamagedListNotOverwrittenUntilUserSaves(t *testing.T) {
	e := newEnv(t)
	raw := `not json at all`
	writeRegistry(t, e.ctl.StateFolder(), raw)
	c := e.newController(t)
	assertLocked(t, FirstID, c.permsFor(FirstID))

	p, err := c.EnsureFor(FirstID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, p, "ENV:")
	c.syncSessions()
	got, _ := os.ReadFile(filepath.Join(c.StateFolder(), registryFile))
	if string(got) != raw {
		t.Fatalf("the daemon overwrote the damaged list on its own: %q", got)
	}

	if err := c.SetPermissions(FirstID, DefaultPermissions()); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(c.StateFolder(), registryFile))
	if !strings.Contains(string(got), `"orchestrators"`) {
		t.Fatalf("a user save writes the list: %q", got)
	}
	if !c.permsFor(FirstID).Allows(ActionSend) {
		t.Fatal("saved permissions apply")
	}
}
