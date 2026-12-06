package pty

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// What a chat's transcript says a sleep would lose, for the holder
// upgrade (holder_upgrade.go). A wake resumes the session with the
// launch flags, so state that lives only in the running Claude is gone:
//
//   - scheduled work kept in memory: a CronCreate without durable:true
//     and a ScheduleWakeup (/loop) end with the process;
//   - a permission mode switched during this run (plan, accept edits)
//     and a model or extra directory chosen with /model or /add-dir go
//     back to what the chat was launched with.
//
// Only what this run of Claude wrote counts: the lines after the last
// one stamped before it started (records without a timestamp, such as
// permission-mode, belong with the lines around them). What can't be
// seen here is lost on a wake as on any sleep: approvals given "for this
// session", and a mode switched after the last message.

// scheduledWakeupHorizon is how long a ScheduleWakeup call counts as
// possibly still pending.
const scheduledWakeupHorizon = 24 * time.Hour

// transcriptLine is the part of a transcript line the scan reads.
type transcriptLine struct {
	Type           string `json:"type"`
	Timestamp      string `json:"timestamp"`
	PermissionMode string `json:"permissionMode"`
	Message        struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type transcriptToolUse struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Input struct {
		Durable bool `json:"durable"`
	} `json:"input"`
}

// sessionStateHold scans the transcript at path for state a sleep would
// lose, written since started. It returns why the chat must be held
// back, "" when nothing is found. A transcript that can't be read holds
// the chat (nothing is assumed).
func sessionStateHold(path string, started, now time.Time) string {
	f, err := os.Open(path)
	if err != nil {
		return "cannot read its transcript: " + err.Error()
	}
	defer f.Close()
	why, err := scanSessionState(f, started, now)
	if err != nil {
		return "cannot read its transcript: " + err.Error()
	}
	return why
}

// sessionFinding is one thing the scan noticed, at its line.
type sessionFinding struct {
	line int
	why  string
	mode string // a permission-mode record's mode
}

func scanSessionState(r io.Reader, started, now time.Time) (string, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var found []sessionFinding
	lastBefore := -1 // the last line stamped before this run started
	for n := 0; ; n++ {
		raw, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(raw)) > 0 {
			var l transcriptLine
			if json.Unmarshal(raw, &l) == nil {
				at, stamped := parseTranscriptTime(l.Timestamp)
				if stamped && at.Before(started) {
					lastBefore = n
				}
				found = append(found, lineFindings(n, l, raw, at, stamped, now)...)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	modes := map[string]bool{}
	for _, f := range found {
		if f.line <= lastBefore {
			continue
		}
		if f.mode != "" {
			modes[f.mode] = true
			if len(modes) > 1 {
				return "its permission mode was changed in this run; a wake would reset it", nil
			}
			continue
		}
		return f.why, nil
	}
	return "", nil
}

// lineFindings reads one line: a permission-mode record, a scheduling
// tool call, or a /model or /add-dir command.
func lineFindings(n int, l transcriptLine, raw []byte, at time.Time, stamped bool, now time.Time) []sessionFinding {
	if l.Type == "permission-mode" && l.PermissionMode != "" {
		return []sessionFinding{{line: n, mode: l.PermissionMode}}
	}
	var out []sessionFinding
	if bytes.Contains(raw, []byte(`"CronCreate"`)) || bytes.Contains(raw, []byte(`"ScheduleWakeup"`)) {
		var uses []transcriptToolUse
		if json.Unmarshal(l.Message.Content, &uses) == nil {
			for _, u := range uses {
				switch {
				case u.Type != "tool_use":
				case u.Name == "CronCreate" && !u.Input.Durable:
					out = append(out, sessionFinding{line: n, why: "it scheduled a session-only cron job; a sleep would drop it"})
				case u.Name == "ScheduleWakeup" && (!stamped || now.Sub(at) < scheduledWakeupHorizon):
					out = append(out, sessionFinding{line: n, why: "it scheduled a wakeup (/loop); a sleep would drop it"})
				}
			}
		}
	}
	if l.Type == "user" {
		var text string
		if json.Unmarshal(l.Message.Content, &text) == nil {
			for _, cmd := range []string{"/model", "/add-dir"} {
				if strings.Contains(text, "<command-name>"+cmd+"</command-name>") {
					out = append(out, sessionFinding{line: n, why: cmd + " was used in this run; a wake would reset it"})
				}
			}
		}
	}
	return out
}

func parseTranscriptTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}
