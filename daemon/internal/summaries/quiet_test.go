package summaries

import (
	"testing"
	"time"
)

func TestActivity_QuietFor(t *testing.T) {
	now := time.Now()
	a := Activity{LastInput: now.Add(-5 * time.Minute), LastOutput: now.Add(-2 * time.Minute), TranscriptMod: now.Add(-3 * time.Minute)}
	if got := a.QuietSince(); !got.Equal(now.Add(-2 * time.Minute)) {
		t.Fatalf("QuietSince = %v", got)
	}
	if got := a.QuietFor(now); got != 2*time.Minute {
		t.Fatalf("QuietFor = %v", got)
	}
	a.Working = true
	if got := a.QuietFor(now); got != 0 {
		t.Fatalf("working QuietFor = %v, want 0", got)
	}
	if got := (Activity{}).QuietFor(now); got <= 0 {
		t.Fatalf("no activity at all should count as quiet, got %v", got)
	}
}
