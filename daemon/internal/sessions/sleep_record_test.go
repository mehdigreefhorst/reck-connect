package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func seedClaude(t *testing.T, s *Store, sid string) {
	t.Helper()
	now := time.Now().UTC()
	if err := s.Upsert("p1", Entry{Kind: proto.PaneKindClaude, SessionID: sid, Cwd: "/tmp", CreatedAt: now, LastActiveAt: now, WasLive: true, Awake: boolp(true)}); err != nil {
		t.Fatal(err)
	}
}

func boolp(v bool) *bool { return &v }

// The record survives a reload from disk, with every number intact, and
// marks the row asleep in the same write.
func TestStore_SetAsleepRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	seedClaude(t, s, "sid-1")
	at := time.Date(2026, 12, 4, 9, 23, 0, 0, time.UTC)
	rec := proto.SleepRecord{
		SleptAt: at, Reason: proto.SleepReasonMemoryFloor,
		AvailableMB: 2900, TotalMB: 16000, FloorPercent: 25, BudgetMB: 6000,
		ChatsMB: 7100, PaneRSSMB: 410, NeedMB: 400, IdleSeconds: 5400,
	}
	if err := s.SetAsleep("p1", "sid-1", rec); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	e, ok, err := reloaded.Get("p1", "sid-1")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if e.Awake == nil || *e.Awake {
		t.Fatalf("Awake = %v, want false", e.Awake)
	}
	if e.LastSleep == nil {
		t.Fatal("LastSleep missing after reload")
	}
	got := *e.LastSleep
	got.SleptAt = got.SleptAt.UTC()
	if got != rec {
		t.Fatalf("LastSleep = %+v, want %+v", got, rec)
	}
}

// A bookkeeping Upsert that knows nothing about the record keeps it; one
// that brings its own (a wake stamping woke_at) replaces it.
func TestStore_UpsertPreservesLastSleep(t *testing.T) {
	s, _ := newStore(t)
	seedClaude(t, s, "sid-1")
	rec := proto.SleepRecord{SleptAt: time.Now().UTC(), Reason: proto.SleepReasonMemoryBudget, ChatsMB: 7000, BudgetMB: 6000}
	if err := s.SetAsleep("p1", "sid-1", rec); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := s.Upsert("p1", Entry{Kind: proto.PaneKindClaude, SessionID: "sid-1", Cwd: "/tmp", LastActiveAt: now, WasLive: true}); err != nil {
		t.Fatal(err)
	}
	e, _, _ := s.Get("p1", "sid-1")
	if e.LastSleep == nil || e.LastSleep.Reason != proto.SleepReasonMemoryBudget || e.LastSleep.WokeAt != nil {
		t.Fatalf("Upsert dropped LastSleep: %+v", e.LastSleep)
	}
	e.LastSleep = e.LastSleep.Woken(now)
	e.Awake = boolp(true)
	if err := s.Upsert("p1", e); err != nil {
		t.Fatal(err)
	}
	e, _, _ = s.Get("p1", "sid-1")
	if e.LastSleep == nil || e.LastSleep.WokeAt == nil || !e.LastSleep.WokeAt.Equal(now) {
		t.Fatalf("woke_at not kept: %+v", e.LastSleep)
	}
}

// Rows written before the record existed load without one, and are
// rewritten without inventing one.
func TestStore_LoadsRowsWithoutLastSleep(t *testing.T) {
	s, _ := newStore(t)
	raw := `{"entries":[{"session_id":"sid-1","name":"n","cwd":"/tmp","created_at":"2026-01-01T00:00:00Z","last_active_at":"2026-01-01T00:00:00Z","was_live":true,"kind":"claude","awake":false}]}`
	if err := os.WriteFile(filepath.Join(s.Dir(), "p1.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.Get("p1", "sid-1")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if e.LastSleep != nil {
		t.Fatalf("LastSleep = %+v, want nil for a legacy row", e.LastSleep)
	}
	if err := s.SetKeepAwake("p1", "sid-1", true); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(s.Dir(), "p1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "last_sleep") {
		t.Fatalf("rewritten legacy row grew a last_sleep: %s", b)
	}
}

func TestStore_SetAsleepUnknownIsNoop(t *testing.T) {
	s, _ := newStore(t)
	if err := s.SetAsleep("p1", "nope", proto.SleepRecord{Reason: proto.SleepReasonOther}); err != nil {
		t.Fatal(err)
	}
}
