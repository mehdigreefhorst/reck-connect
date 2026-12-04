package events

import "testing"

func TestTotalKeepsCountingPastTheRing(t *testing.T) {
	l := NewLog(2)
	if l.Total() != 0 {
		t.Fatalf("empty log total = %d", l.Total())
	}
	for i := 0; i < 5; i++ {
		l.Append(Event{Kind: KindStop})
	}
	if l.Len() != 2 || l.Total() != 5 {
		t.Fatalf("len=%d total=%d, want 2 and 5", l.Len(), l.Total())
	}
}
