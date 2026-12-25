package pty

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// What a chat's transcript says a sleep would lose, for the holder
// upgrade (holder_upgrade.go). A wake resumes the session with the
// launch flags, so state that lives only in the running Claude is gone:
//
//   - scheduled work kept in memory: a CronCreate without durable:true
//     and a ScheduleWakeup (/loop) end with the process. One that fires
//     once only counts until it has (scheduled_work.go);
//   - a permission mode other than the one a wake starts with (plan,
//     accept edits), and a model or extra directory chosen with /model
//     or /add-dir, go back to what the chat is launched with.
//
// Only what this run of Claude wrote counts: the lines after the last
// one stamped before it started (records without a timestamp, such as
// permission-mode, belong with the lines around them). What can't be
// seen here is lost on a wake as on any sleep: approvals given "for this
// session", and a mode switched after the last message.
//
// The scan also finds this run's first prompt (its first user line),
// which ends the window in which a helper may start (holder_upgrade_procs.go).

// transcriptScans counts full scans (tests check the cache).
var transcriptScans atomic.Int64

// sessionScan is what one scan found in this run's lines.
type sessionScan struct {
	// why is the first thing found that a sleep would drop ("" none).
	why string
	// modelCmd: /model was used, which a wake with the launch flags alone
	// would undo. Apart from why, since a model change does not mind.
	modelCmd string
	// modes are the permission modes this run's records name.
	modes []string
	// firstPrompt is this run's first user line; zero when none.
	firstPrompt time.Time
	// expires is when the first of the scheduled work found has fired, so
	// the scan has to be done again; zero: never.
	expires time.Time
}

// hold says why the chat must be held back, given the permission mode a
// wake would start it in; "" when nothing holds it.
func (s sessionScan) hold(launchMode string) string {
	if why := s.lost(launchMode); why != "" {
		return why
	}
	return s.modelCmd
}

// lost is hold without the /model rule: what any restart would lose.
func (s sessionScan) lost(launchMode string) string {
	if s.why != "" {
		return s.why
	}
	for _, m := range s.modes {
		if m != launchMode {
			return fmt.Sprintf("its permission mode in this run (%s) is not the one a wake starts with (%s)", m, launchMode)
		}
	}
	return ""
}

// transcriptScanCache keeps the last scan of each transcript, keyed by
// its size, mtime and the run's start: an idle chat's transcript does
// not change, so a chat held back for a while is not read every minute.
type transcriptScanCache struct {
	mu      sync.Mutex
	entries map[string]transcriptScanEntry
}

const transcriptScanCacheMax = 256

type transcriptScanEntry struct {
	size    int64
	mtime   time.Time
	started time.Time
	scan    sessionScan
}

func (c *transcriptScanCache) scan(path string, started, now time.Time) (sessionScan, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return sessionScan{}, err
	}
	c.mu.Lock()
	e, ok := c.entries[path]
	c.mu.Unlock()
	if ok && e.size == fi.Size() && e.mtime.Equal(fi.ModTime()) && e.started.Equal(started) &&
		(e.scan.expires.IsZero() || now.Before(e.scan.expires)) {
		return e.scan, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return sessionScan{}, err
	}
	defer f.Close()
	s, err := scanSessionState(f, started, now)
	if err != nil {
		return sessionScan{}, err
	}
	c.mu.Lock()
	if c.entries == nil || len(c.entries) >= transcriptScanCacheMax {
		// Bounded: transcripts of chats long gone are not kept forever.
		c.entries = map[string]transcriptScanEntry{}
	}
	c.entries[path] = transcriptScanEntry{size: fi.Size(), mtime: fi.ModTime(), started: started, scan: s}
	c.mu.Unlock()
	return s, nil
}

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
	ID    string `json:"id"`
	Name  string `json:"name"`
	Input struct {
		ID           string  `json:"id"` // CronDelete
		Durable      bool    `json:"durable"`
		Cron         string  `json:"cron"`
		Recurring    *bool   `json:"recurring"`
		DelaySeconds float64 `json:"delaySeconds"`
		Stop         bool    `json:"stop"`
	} `json:"input"`
}

// scanKeys are the byte strings a line needs for anything but its
// timestamp to matter; other lines are not decoded (Claude Code writes
// compact JSON).
var scanKeys = [][]byte{
	[]byte(`"permission-mode"`), []byte(`"CronCreate"`), []byte(`"CronDelete"`), []byte(`"ScheduleWakeup"`),
	[]byte(`<command-name>/model<`), []byte(`<command-name>/add-dir<`), []byte(`"type":"user"`),
}

var timestampKey = []byte(`"timestamp":"`)

// sessionFinding is one thing the scan noticed, at its line.
type sessionFinding struct {
	line  int
	why   string
	mode  string // a permission-mode record's mode
	model bool   // a /model command
	// until is when the work has fired; zero: it counts for the whole run.
	until time.Time
	// use is the tool call's id, to find a cron job's own id by.
	use string
}

func scanSessionState(r io.Reader, started, now time.Time) (sessionScan, error) {
	transcriptScans.Add(1)
	br := bufio.NewReaderSize(r, 64<<10)
	var found []sessionFinding
	lastBefore := -1 // the last line stamped before this run started
	var firstUser time.Time
	firstUserLine := -1
	jobs := cronJobs{}
	for n := 0; ; n++ {
		raw, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(raw)) > 0 {
			at, stamped := lineTimestamp(raw)
			if stamped && at.Before(started) {
				lastBefore = n
				firstUserLine, firstUser = -1, time.Time{}
			}
			if hasScanKey(raw) {
				var l transcriptLine
				if json.Unmarshal(raw, &l) == nil {
					found = append(found, lineFindings(n, l, raw, at, stamped, now)...)
					jobs.note(l, raw)
					if l.Type == "user" && stamped && firstUserLine < 0 && n > lastBefore {
						firstUserLine, firstUser = n, at
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return sessionScan{}, err
		}
	}
	out := sessionScan{firstPrompt: firstUser}
	seen := map[string]bool{}
	for _, f := range found {
		if f.line <= lastBefore || jobs.deleted(f.use) {
			continue
		}
		if f.mode != "" {
			if !seen[f.mode] {
				seen[f.mode] = true
				out.modes = append(out.modes, f.mode)
			}
			continue
		}
		if !f.until.IsZero() && (out.expires.IsZero() || f.until.Before(out.expires)) {
			out.expires = f.until
		}
		if f.model {
			out.modelCmd = f.why
		} else if out.why == "" {
			out.why = f.why
		}
	}
	return out, nil
}

func hasScanKey(raw []byte) bool {
	for _, k := range scanKeys {
		if bytes.Contains(raw, k) {
			return true
		}
	}
	return false
}

// lineTimestamp reads a line's timestamp without decoding it when the key
// appears once; when it appears more often (a nested object has one), the
// line is decoded for its top-level field.
func lineTimestamp(raw []byte) (time.Time, bool) {
	switch bytes.Count(raw, timestampKey) {
	case 0:
		return time.Time{}, false
	case 1:
		i := bytes.Index(raw, timestampKey) + len(timestampKey)
		j := bytes.IndexByte(raw[i:], '"')
		if j < 0 {
			return time.Time{}, false
		}
		return parseTranscriptTime(string(raw[i : i+j]))
	}
	var l struct {
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal(raw, &l) != nil {
		return time.Time{}, false
	}
	return parseTranscriptTime(l.Timestamp)
}

// lineFindings reads one line: a permission-mode record, a scheduling
// tool call, or a /model or /add-dir command.
func lineFindings(n int, l transcriptLine, raw []byte, at time.Time, stamped bool, now time.Time) []sessionFinding {
	if l.Type == "permission-mode" && l.PermissionMode != "" {
		return []sessionFinding{{line: n, mode: l.PermissionMode}}
	}
	var out []sessionFinding
	// Only the call itself: Claude Code also writes copies of earlier
	// messages (api-request-blob lines, without a timestamp).
	if l.Type == "assistant" && (bytes.Contains(raw, []byte(`"CronCreate"`)) || bytes.Contains(raw, []byte(`"ScheduleWakeup"`))) {
		var uses []transcriptToolUse
		if json.Unmarshal(l.Message.Content, &uses) == nil {
			for _, u := range uses {
				why, until := u.scheduled(at, stamped)
				if why != "" && (until.IsZero() || now.Before(until)) {
					out = append(out, sessionFinding{line: n, why: why, until: until, use: u.ID})
				}
			}
		}
	}
	if l.Type == "user" {
		var text string
		if json.Unmarshal(l.Message.Content, &text) == nil {
			for _, cmd := range []string{"/model", "/add-dir"} {
				if strings.Contains(text, "<command-name>"+cmd+"</command-name>") {
					out = append(out, sessionFinding{line: n, model: cmd == "/model", why: cmd + " was used in this run; a wake would reset it"})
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

// launchPermissionMode is the permission mode Claude starts in with argv:
// --permission-mode, --dangerously-skip-permissions (bypassPermissions),
// else the settings' permissions.defaultMode (the project's local file,
// then the project's, then the user's in claudeDir), else "default".
func launchPermissionMode(argv []string, claudeDir, cwd string) string {
	for i, a := range argv {
		switch {
		case a == "--dangerously-skip-permissions":
			return "bypassPermissions"
		case a == "--permission-mode" && i+1 < len(argv):
			return argv[i+1]
		case strings.HasPrefix(a, "--permission-mode="):
			return strings.TrimPrefix(a, "--permission-mode=")
		}
	}
	var files []string
	if cwd != "" {
		files = append(files, filepath.Join(cwd, ".claude", "settings.local.json"), filepath.Join(cwd, ".claude", "settings.json"))
	}
	if claudeDir != "" {
		files = append(files, filepath.Join(claudeDir, "settings.json"))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var s struct {
			Permissions struct {
				DefaultMode string `json:"defaultMode"`
			} `json:"permissions"`
		}
		if json.Unmarshal(b, &s) == nil && s.Permissions.DefaultMode != "" {
			return s.Permissions.DefaultMode
		}
	}
	return "default"
}
