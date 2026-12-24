package sessions

import (
	"strings"
	"testing"
	"time"
)

func stamped(at time.Time, line string) string {
	return `{"timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `",` + strings.TrimPrefix(line, "{")
}

func TestModelSettingsAfter(t *testing.T) {
	since := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	before, after := since.Add(-time.Minute), since.Add(time.Minute)
	cmd := func(name, arg string) string {
		return userText("<command-name>/" + name + "</command-name>\n<command-message>" + name + "</command-message>\n<command-args>" + arg + "</command-args>")
	}
	for name, c := range map[string]struct {
		lines []string
		want  SettingsAfter
	}{
		"only older records":      {[]string{stamped(before, assistantLine("claude-opus-5-6", "high"))}, SettingsAfter{}},
		"a record without a time": {[]string{assistantLine("claude-opus-5-6", "high")}, SettingsAfter{}},
		"a newer reply": {[]string{stamped(before, assistantLine("claude-opus-5-6", "high")), stamped(after, assistantLine("claude-sonnet-5-6", "low"))},
			SettingsAfter{ModelSettings{Model: "claude-sonnet-5-6", Effort: "low"}, true, true}},
		"a newer reply without an effort": {[]string{stamped(before, assistantLine("claude-opus-5-6", "high")), stamped(after, assistantLine("claude-sonnet-5-6", ""))},
			SettingsAfter{ModelSettings{Model: "claude-sonnet-5-6"}, true, false}},
		"an older /model": {[]string{stamped(before, cmd("model", "opus")), stamped(before, userText("<local-command-stdout>Set model to `Opus`</local-command-stdout>"))}, SettingsAfter{}},
	} {
		dir := t.TempDir()
		writeModelTranscript(t, dir, "/w", c.lines...)
		if got := ModelSettingsAfter(dir, "/w", modelTestSID, since); got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
	if got := ModelSettingsAfter(t.TempDir(), "/w", modelTestSID, since); got != (SettingsAfter{}) {
		t.Errorf("no transcript: %+v", got)
	}
}
