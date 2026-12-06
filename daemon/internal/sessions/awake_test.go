package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestStore_SetAwakeRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	now := time.Now().UTC()
	if err := s.Upsert("p1", Entry{Kind: proto.PaneKindClaude, SessionID: "sid-1", Cwd: "/tmp", CreatedAt: now, LastActiveAt: now, WasLive: true}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false, true} {
		if err := s.SetAwake("p1", "sid-1", want); err != nil {
			t.Fatalf("SetAwake(%v): %v", want, err)
		}
		// A fresh store reads the file back.
		reloaded, err := reopenTestStore(t, s)
		if err != nil {
			t.Fatal(err)
		}
		e, ok, err := reloaded.Get("p1", "sid-1")
		if err != nil || !ok {
			t.Fatalf("Get: ok=%v err=%v", ok, err)
		}
		if e.Awake == nil || *e.Awake != want {
			t.Fatalf("Awake = %v, want %v", e.Awake, want)
		}
	}
	// A bookkeeping Upsert that knows nothing about the flag keeps it.
	if err := s.Upsert("p1", Entry{Kind: proto.PaneKindClaude, SessionID: "sid-1", Cwd: "/tmp", LastActiveAt: now, WasLive: true}); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := s.Get("p1", "sid-1"); e.Awake == nil || !*e.Awake {
		t.Fatalf("Upsert dropped Awake: %v", e.Awake)
	}
	// Unknown identity is a no-op.
	if err := s.SetAwake("p1", "nope", true); err != nil {
		t.Fatal(err)
	}
}

func TestStore_LoadsRowsWithoutAwake(t *testing.T) {
	s, err := NewStore(filepath.Join(t.TempDir(), "sessions")) // a file-format test
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{"entries":[{"session_id":"sid-1","name":"n","cwd":"/tmp","created_at":"2026-01-01T00:00:00Z","last_active_at":"2026-01-01T00:00:00Z","was_live":true,"kind":"claude"}]}`
	if err := os.WriteFile(filepath.Join(s.Dir(), "p1.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.Get("p1", "sid-1")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if e.Awake != nil {
		t.Fatalf("Awake = %v, want nil for a legacy row", *e.Awake)
	}
}
