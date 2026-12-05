// Package hookspool reads the spool of hook events and usage samples that
// a chat's hook scripts could not deliver while no daemon was up: phase 5
// of docs/plans/chats-survive-daemon-restart.md.
//
// Only chats running in a pane holder spool: the daemon gives their panes
// RECK_EVENT_SPOOL=<holder dir>/spool/<pane id>.jsonl. When a hook's (or
// the statusline's) POST fails, the script appends one JSON line (Entry)
// carrying exactly what the POST would have: the route, kind and agent,
// the signed body and its HMAC headers, and when the event fired. The
// daemon replays a pane's spool after it takes the pane back.
//
// The writer protocol (in the scripts; see daemon/internal/hooks): open
// for append (O_NOFOLLOW, 0600, in the 0700 spool dir), take an exclusive
// flock with a short bounded wait, check that the open file is still the
// spool path (a drain may have renamed it away; if so reopen), then write
// the whole line in one write. At the size cap the oldest lines go (usage
// samples first). A writer never blocks a hook for long and never fails it.
//
// The reader (Take) renames the spool to <pane>.jsonl.taking, takes the
// flock on it (so a writer that opened it before the rename finishes
// first; bounded: a lock held too long leaves the file for the next
// drain), reads it and removes it. A writer that opened it before the
// rename and gets the lock after the drain finds it is no longer the spool
// and reopens the path. So each line is taken once: by this drain or by
// the next.
package hookspool

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
)

const (
	// Version is the Entry format written by the scripts.
	Version = 1
	// EnvVar names the spool file in a holder pane's env. Absent (every
	// pane not on a holder), the scripts never spool.
	EnvVar = "RECK_EVENT_SPOOL"
	// DirName is the spool dir inside the holder dir.
	DirName = "spool"
	// MaxLineBytes bounds one spooled line; the scripts drop a larger event.
	MaxLineBytes = 64 << 10
	// MaxFileBytes is the size a spool is kept under by its writers.
	MaxFileBytes = 1 << 20
	// readLimit bounds what a drain reads of one file whatever its size.
	readLimit = 2 * MaxFileBytes

	// RouteAgentEvent and RouteUsageSample are the endpoints a line was
	// meant for: /panes/<id>/agent-event and /panes/<id>/usage-sample.
	RouteAgentEvent  = "agent-event"
	RouteUsageSample = "usage-sample"

	suffix       = ".jsonl"
	takingSuffix = ".taking"
)

// Entry is one spooled POST.
type Entry struct {
	V int `json:"v"`
	// AtMs is when the hook fired (unix ms).
	AtMs   int64  `json:"at_ms"`
	PaneID string `json:"pane_id"`
	Route  string `json:"route"`
	// Kind is the agent-event kind; empty for a usage sample.
	Kind  string `json:"kind,omitempty"`
	Agent string `json:"agent"`
	// Path is the request path that was signed.
	Path string `json:"path"`
	// Body is the exact signed request body.
	Body  string `json:"body"`
	Sig   string `json:"sig"`
	Ts    string `json:"ts"`
	Nonce string `json:"nonce"`
}

var (
	agentRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	sigRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// The daemon bounds a nonce at 64 bytes; the scripts send 32 hex.
	nonceRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	tsRE    = regexp.MustCompile(`^-?[0-9]{1,19}$`)
)

// Dir is the spool dir for a holder dir.
func Dir(holderDir string) string { return filepath.Join(holderDir, DirName) }

// EnsureDir creates the spool dir private to this user (0700), or checks an
// existing one is (a real directory, ours, not writable by others).
func EnsureDir(dir string) error { return holder.EnsureDir(dir) }

// Path is the spool file of a pane: <dir>/<pane id>.jsonl.
func Path(dir, paneID string) (string, error) {
	if err := holder.ValidID(paneID); err != nil {
		return "", err
	}
	return filepath.Join(dir, paneID+suffix), nil
}

// Validate checks a parsed line belongs to paneID and is something the
// daemon would accept as a POST: a known route and kind, the matching
// path, a plausible agent and HMAC headers, and a bounded body.
func (e Entry) Validate(paneID string) error {
	switch {
	case e.V != Version:
		return fmt.Errorf("version %d", e.V)
	case e.PaneID != paneID:
		return fmt.Errorf("names pane %q", e.PaneID)
	case e.Path != "/panes/"+paneID+"/"+e.Route:
		return fmt.Errorf("path %q", e.Path)
	case !agentRE.MatchString(e.Agent):
		return fmt.Errorf("agent %q", e.Agent)
	case !sigRE.MatchString(e.Sig) || !nonceRE.MatchString(e.Nonce) || !tsRE.MatchString(e.Ts):
		return errors.New("missing or malformed signature headers")
	case len(e.Body) == 0 || len(e.Body) > MaxLineBytes:
		return fmt.Errorf("body of %d bytes", len(e.Body))
	case e.AtMs <= 0:
		return errors.New("no time")
	}
	switch e.Route {
	case RouteAgentEvent:
		if !events.KindValid(events.Kind(e.Kind)) {
			return fmt.Errorf("kind %q", e.Kind)
		}
	case RouteUsageSample:
		if e.Kind != "" {
			return fmt.Errorf("usage sample with kind %q", e.Kind)
		}
	default:
		return fmt.Errorf("route %q", e.Route)
	}
	return nil
}

// TakeResult is what a drain read.
type TakeResult struct {
	// Entries are the valid lines, oldest first (by AtMs; ties keep the
	// order they were written in).
	Entries []Entry
	// Skipped counts lines that were not valid entries for the pane.
	Skipped int
}

// Take drains paneID's spool: a leftover from a drain that died first, then
// the spool itself. Missing files are nothing to take. The files are gone
// afterwards, whatever their lines held.
func Take(dir, paneID string) (TakeResult, error) {
	path, err := Path(dir, paneID)
	if err != nil {
		return TakeResult{}, err
	}
	taking := path + takingSuffix
	var res TakeResult
	left, err := readAndRemove(taking, paneID, &res)
	if err != nil || left {
		// A leftover still locked is left for the next drain; renaming the
		// spool now would replace it.
		return res, err
	}
	if err := os.Rename(path, taking); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			sortEntries(res.Entries)
			return res, nil
		}
		return res, fmt.Errorf("hookspool: take %s: %w", path, err)
	}
	if _, err := readAndRemove(taking, paneID, &res); err != nil {
		return res, err
	}
	sortEntries(res.Entries)
	return res, nil
}

// lockWait bounds how long a drain waits for a writer's lock; a variable
// for tests.
var lockWait = 2 * time.Second

// lockBounded takes an exclusive flock on f, retrying for up to lockWait.
func lockBounded(f *os.File) (bool, error) {
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return false, err
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// NewestUsageOnly drops every usage sample but the newest (the ingester
// keeps only the latest values anyway); events and their order are kept.
func NewestUsageOnly(es []Entry) []Entry {
	last := -1
	for i, e := range es {
		if e.Route == RouteUsageSample {
			last = i
		}
	}
	out := make([]Entry, 0, len(es))
	for i, e := range es {
		if e.Route != RouteUsageSample || i == last {
			out = append(out, e)
		}
	}
	return out
}

func sortEntries(es []Entry) {
	sort.SliceStable(es, func(i, j int) bool { return es[i].AtMs < es[j].AtMs })
}

// readAndRemove reads file under its flock, appends its lines to res and
// removes it. A symlink or anything but a regular file of ours is removed
// unread. A file whose lock a writer holds past lockWait is left in place
// (left is true) for the next drain.
func readAndRemove(file, paneID string, res *TakeResult) (left bool, err error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		_ = os.Remove(file) // a symlink (ELOOP) or worse: never read through it
		return false, fmt.Errorf("hookspool: open %s: %w", file, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !ownedByUs(fi) {
		_ = os.Remove(file)
		return false, fmt.Errorf("hookspool: %s is not a regular file of this user", file)
	}
	locked, err := lockBounded(f)
	if err != nil {
		return true, fmt.Errorf("hookspool: lock %s: %w", file, err)
	}
	if !locked {
		return true, nil
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	data, err := io.ReadAll(io.LimitReader(f, readLimit))
	if err != nil {
		return true, fmt.Errorf("hookspool: read %s: %w", file, err)
	}
	parseInto(data, paneID, res)
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("hookspool: remove %s: %w", file, err)
	}
	return false, nil
}

func ownedByUs(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// parseInto parses newline-terminated lines; a torn last line (a writer
// that died mid-write) is skipped.
func parseInto(data []byte, paneID string, res *TakeResult) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), readLimit)
	complete := len(data) == 0 || data[len(data)-1] == '\n'
	var lines [][]byte
	for sc.Scan() {
		lines = append(lines, append([]byte(nil), sc.Bytes()...))
	}
	if !complete && len(lines) > 0 {
		lines = lines[:len(lines)-1]
		res.Skipped++
	}
	for _, l := range lines {
		e, err := parseLine(l, paneID)
		if err != nil {
			res.Skipped++
			continue
		}
		res.Entries = append(res.Entries, e)
	}
}

func parseLine(l []byte, paneID string) (Entry, error) {
	var e Entry
	if len(l) == 0 || len(l) > MaxLineBytes {
		return e, fmt.Errorf("line of %d bytes", len(l))
	}
	if err := json.Unmarshal(l, &e); err != nil {
		return e, err
	}
	return e, e.Validate(paneID)
}

// Remove deletes a pane's spool (and a drain's leftover), e.g. when its
// chat is closed for good.
func Remove(dir, paneID string) {
	path, err := Path(dir, paneID)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	_ = os.Remove(path + takingSuffix)
}

// Sweep removes the spools (and drain leftovers) in dir whose pane id keep
// rejects: panes that no longer exist. It reports how many files it removed.
func Sweep(dir string, keep func(paneID string) bool) int {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, de := range ents {
		name := de.Name()
		id := strings.TrimSuffix(strings.TrimSuffix(name, takingSuffix), suffix)
		if id == name || holder.ValidID(id) != nil || keep(id) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed
}
