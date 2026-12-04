package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Pins the wire names the satellite's proto.ts reads.
func TestSleepRecord_WireShape(t *testing.T) {
	at := time.Date(2026, 12, 4, 9, 23, 0, 0, time.UTC)
	p := Pane{ID: "p", LastSleep: &SleepRecord{SleptAt: at, Reason: SleepReasonMemoryFloor, AvailableMB: 2900, TotalMB: 16000, FloorPercent: 25}}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"last_sleep":{`, `"slept_at":"2026-12-04T09:23:00Z"`, `"reason":"memory_floor"`,
		`"available_mb":2900`, `"total_mb":16000`, `"floor_percent":25`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("%s missing %s", raw, want)
		}
	}
	if strings.Contains(string(raw), "woke_at") {
		t.Fatalf("woke_at should be omitted before a wake: %s", raw)
	}
	raw, _ = json.Marshal(Pane{ID: "p"})
	if strings.Contains(string(raw), "last_sleep") {
		t.Fatalf("no record, no field: %s", raw)
	}
}

func TestSleepRecord_WokenKeepsFirstWake(t *testing.T) {
	var nilRec *SleepRecord
	if nilRec.Woken(time.Now()) != nil {
		t.Fatal("nil stays nil")
	}
	first := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	r := (&SleepRecord{Reason: SleepReasonOther}).Woken(first)
	r2 := r.Woken(first.Add(time.Hour))
	if !r2.WokeAt.Equal(first) {
		t.Fatalf("woke_at = %v, want the first wake", r2.WokeAt)
	}
}
