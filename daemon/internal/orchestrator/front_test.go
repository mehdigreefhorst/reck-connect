package orchestrator

import (
	"errors"
	"testing"
)

func TestFront(t *testing.T) {
	e := newEnv(t)
	if _, ok := e.ctl.FrontNow(); ok {
		t.Fatal("nothing is in front before an app says so")
	}
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.SetFront(info.ID); err != nil {
		t.Fatal(err)
	}
	f, ok := e.ctl.FrontNow()
	if !ok || f.ID != info.ID || f.Name != "Session" || f.First || f.Since.IsZero() {
		t.Fatalf("front = %+v %v", f, ok)
	}
	since := f.Since
	_ = e.ctl.SetFront(info.ID)
	if f, _ := e.ctl.FrontNow(); !f.Since.Equal(since) {
		t.Fatal("the same one again keeps its time")
	}
	if err := e.ctl.SetFront("o-nobody"); !errors.Is(err, ErrUnknownOrchestrator) {
		t.Fatalf("unknown: %v", err)
	}
	if err := e.ctl.Remove(info.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.ctl.FrontNow(); ok {
		t.Fatal("a removed one is not in front")
	}
}
