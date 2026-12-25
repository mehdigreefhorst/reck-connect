package pty

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanSessionState_ScheduledWorkUntilItFired(t *testing.T) {
	at := time.Date(2026, 12, 25, 14, 0, 0, 0, time.Local)
	once := func(cron string) string { return `"CronCreate","input":{"recurring":false,"cron":"` + cron + `"}` }
	cases := []struct {
		name, use string
		after     time.Duration
		held      bool
	}{
		{"one-shot, still to come", once("57 14 25 12 *"), 10 * time.Minute, true},
		{"one-shot, due just now", once("57 14 25 12 *"), 60 * time.Minute, true},
		{"one-shot, fired", once("57 14 25 12 *"), 2 * time.Hour, false},
		{"one-shot next year", once("0 9 2 1 *"), 48 * time.Hour, true},
		{"one-shot in the minute it was made", once("0 14 25 12 *"), time.Hour, false},
		{"one-shot, not a plain time", once("*/5 14 25 12 *"), 48 * time.Hour, true},
		{"one-shot, impossible day", once("0 9 31 2 *"), 48 * time.Hour, true},
		{"recurring", `"CronCreate","input":{"recurring":true,"cron":"57 14 25 12 *"}`, 48 * time.Hour, true},
		{"recurring by default", `"CronCreate","input":{"cron":"57 14 25 12 *"}`, 48 * time.Hour, true},
		{"durable", `"CronCreate","input":{"durable":true,"cron":"57 14 25 12 *"}`, time.Minute, false},
		{"wakeup to come", `"ScheduleWakeup","input":{"delaySeconds":1800}`, 20 * time.Minute, true},
		{"wakeup fired", `"ScheduleWakeup","input":{"delaySeconds":1800}`, 61 * time.Minute, false},
		{"wakeup without a delay", `"ScheduleWakeup","input":{}`, 61 * time.Minute, true},
		{"loop ended", `"ScheduleWakeup","input":{"stop":true}`, time.Minute, false},
	}
	for _, c := range cases {
		s, err := scanSessionState(strings.NewReader(toolLine(at, c.use)), at.Add(-time.Hour), at.Add(c.after))
		if err != nil {
			t.Fatal(err)
		}
		if held := s.why != ""; held != c.held {
			t.Errorf("%s: held %v (%q), want %v", c.name, held, s.why, c.held)
		}
	}
}

func toolLine(at time.Time, use string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"tool_use","name":%s}]}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), use)
}

// The transcript of an idle chat does not change when its reminder fires.
func TestTranscriptScanCache_RescansOnceWorkFired(t *testing.T) {
	at := time.Now()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(toolLine(at, `"ScheduleWakeup","input":{"delaySeconds":60}`)), 0o600); err != nil {
		t.Fatal(err)
	}
	var c transcriptScanCache
	for _, step := range []struct {
		after time.Duration
		held  bool
	}{{0, true}, {10 * time.Minute, true}, {time.Hour, false}} {
		s, err := c.scan(path, at.Add(-time.Minute), at.Add(step.after))
		if err != nil {
			t.Fatal(err)
		}
		if held := s.why != ""; held != step.held {
			t.Errorf("after %s: held %v, want %v", step.after, held, step.held)
		}
	}
}
