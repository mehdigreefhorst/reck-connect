package orchestrator

import (
	"errors"
	"testing"
)

// Before the first extra orchestrator is made, the first's conversation
// is written into the list; if that cannot be saved, nothing is made, or
// the first could later take the new one's pane for its own.
func TestCreate_FailsWhenTheFirstCannotBeAdopted(t *testing.T) {
	e := newEnv(t)
	if first, _ := e.ctl.entryOf(FirstID); first.Adopted {
		t.Fatal("a folder without a list starts with the first unadopted")
	}
	// Only the first save fails: adopting the first.
	saves := 0
	e.ctl.saveList = func(folder string, entries []entry) error {
		saves++
		if saves == 1 {
			return errors.New("disk full")
		}
		return saveRegistry(folder, entries)
	}
	if _, err := e.ctl.Create("Research"); err == nil {
		t.Fatal("Create must fail when the list cannot be saved")
	}
	if got := e.ctl.List(); len(got) != 1 || got[0].ID != FirstID {
		t.Fatalf("nothing may be added: %+v", got)
	}
	if e, ok := e.ctl.entryOf(FirstID); !ok || e.Adopted {
		t.Fatalf("the first must stay as it was: %+v", e)
	}
}
