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

// Claude Code writes copies of earlier messages, without a timestamp.
func TestScanSessionState_IgnoresCopiedMessages(t *testing.T) {
	line := `{"type":"api-request-blob","message":{"content":[{"type":"tool_use","name":"CronCreate","input":{"recurring":true,"cron":"* * * * *"}}]}}` + "\n"
	s, err := scanSessionState(strings.NewReader(line), time.Now(), time.Now())
	if err != nil || s.why != "" {
		t.Fatalf("held by a copy: %q (%v)", s.why, err)
	}
}

func TestScanSessionState_DeletedCronJob(t *testing.T) {
	at := time.Now()
	create := func(use string) string {
		return strings.Replace(toolLine(at, `"CronCreate","input":{"recurring":true,"cron":"*/5 * * * *"}`), `"type":"tool_use"`, `"type":"tool_use","id":"`+use+`"`, 1)
	}
	result := func(use, id string) string {
		return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":"Scheduled recurring job %s (every 5 minutes)."}]}}`+"\n",
			at.UTC().Format(time.RFC3339Nano), use, id)
	}
	del := func(id string) string { return toolLine(at, `"CronDelete","input":{"id":"`+id+`"}`) }
	cases := []struct {
		name, body string
		held       bool
	}{
		{"deleted", create("t1") + result("t1", "2b4ae4c5") + del("2b4ae4c5"), false},
		{"another one deleted", create("t1") + result("t1", "2b4ae4c5") + del("550f0d8c"), true},
		{"one of two deleted", create("t1") + result("t1", "2b4ae4c5") + create("t2") + result("t2", "550f0d8c") + del("2b4ae4c5"), true},
		{"no result seen", create("t1") + del("2b4ae4c5"), true},
		{"delete without an id", create("t1") + result("t1", "2b4ae4c5") + del(""), true},
	}
	for _, c := range cases {
		s, err := scanSessionState(strings.NewReader(c.body), at.Add(-time.Hour), at)
		if err != nil {
			t.Fatal(err)
		}
		if held := s.why != ""; held != c.held {
			t.Errorf("%s: held %v, want %v", c.name, held, c.held)
		}
	}
}
