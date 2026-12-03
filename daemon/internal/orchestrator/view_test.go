package orchestrator

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestView_PlaceRemovePersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view.json")
	v, err := NewView(path)
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	v.OnChange(func() { changes++ })
	v.Place("a")
	v.Place("b")
	v.Place("a")
	if got := v.Placed(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("placed = %v", got)
	}
	if changes != 2 {
		t.Errorf("a repeated Place is not a change: %d", changes)
	}
	v.Remove("nope")
	if changes != 2 {
		t.Errorf("removing an unknown id is not a change: %d", changes)
	}
	v2, err := NewView(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := v2.Placed(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("after reload: %v", got)
	}
	v2.Remove("a")
	v3, _ := NewView(path)
	if got := v3.Placed(); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("after remove+reload: %v", got)
	}
	got := v3.Placed()
	got[0] = "mutated"
	if v3.Placed()[0] != "b" {
		t.Error("Placed must return a copy")
	}
}

func TestView_ShowBumpsSeq(t *testing.T) {
	v, _ := NewView(filepath.Join(t.TempDir(), "view.json"))
	if v.LastShow() != nil {
		t.Fatal("no show yet")
	}
	s1 := v.Show("x")
	s2 := v.Show("x")
	if s1.Seq != 1 || s2.Seq != 2 || s2.ChatID != "x" {
		t.Fatalf("shows: %+v %+v", s1, s2)
	}
	if got := v.Placed(); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("Show places the chat once: %v", got)
	}
	if last := v.LastShow(); last == nil || last.Seq != 2 {
		t.Fatalf("LastShow: %+v", last)
	}
}

func TestView_CorruptFileStartsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "view.json")
	writeFileAtomic(path, []byte("{not json"), 0o600)
	v, err := NewView(path)
	if err != nil || len(v.Placed()) != 0 {
		t.Fatalf("a damaged view file must not stop the orchestrator: %v %v", err, v.Placed())
	}
}
