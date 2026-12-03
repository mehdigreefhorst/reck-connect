package summaries

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// forkRecord is one running fork in the state file.
type forkRecord struct {
	Pid       int       `json:"pid,omitempty"`
	NewID     string    `json:"new_id"`
	Cwd       string    `json:"cwd"`
	StartedAt time.Time `json:"started_at"`
}

func readRecords(path string) ([]forkRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var recs []forkRecord
	if err := json.Unmarshal(b, &recs); err != nil {
		return nil, err
	}
	return recs, nil
}

func writeRecords(path string, recs []forkRecord) error {
	if recs == nil {
		recs = []forkRecord{}
	}
	b, err := json.Marshal(recs)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (f *Forker) mutateRecords(fn func([]forkRecord) []forkRecord) error {
	if f.StateFile == "" {
		return nil
	}
	f.stateMu.Lock()
	defer f.stateMu.Unlock()
	recs, err := readRecords(f.StateFile)
	if err != nil {
		recs = nil
	}
	return writeRecords(f.StateFile, fn(recs))
}

func (f *Forker) addRecord(r forkRecord) error {
	return f.mutateRecords(func(recs []forkRecord) []forkRecord { return append(recs, r) })
}

func (f *Forker) setPid(newID string, pid int) error {
	return f.mutateRecords(func(recs []forkRecord) []forkRecord {
		for i := range recs {
			if recs[i].NewID == newID {
				recs[i].Pid = pid
			}
		}
		return recs
	})
}

func (f *Forker) removeRecord(newID string) error {
	return f.mutateRecords(func(recs []forkRecord) []forkRecord {
		out := recs[:0]
		for _, r := range recs {
			if r.NewID != newID {
				out = append(out, r)
			}
		}
		return out
	})
}

// Sweep removes what forks of a previous daemon run left behind: the
// process (only when its command line still names the fork, so a reused
// pid is never killed), its transcript and folders, and its history line.
func Sweep(stateFile, projectsDir, historyPath string) error {
	recs, err := readRecords(stateFile)
	if err != nil {
		_ = os.Remove(stateFile)
		return err
	}
	for _, r := range recs {
		if r.NewID == "" || validID(r.NewID) != nil {
			continue
		}
		if r.Pid > 0 && processNames(r.Pid, r.NewID) {
			_ = syscall.Kill(-r.Pid, syscall.SIGKILL)
			_ = syscall.Kill(r.Pid, syscall.SIGKILL)
		}
		removeForkFiles(projectsDir, historyPath, r.NewID, r.Cwd)
	}
	return writeRecords(stateFile, nil)
}

// processNames reports whether pid is alive and its command line contains
// needle.
func processNames(pid int, needle string) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	var cmdline string
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil {
			return false
		}
		cmdline = string(bytes.ReplaceAll(b, []byte{0}, []byte{' '}))
	} else {
		out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return false
		}
		cmdline = string(out)
	}
	return strings.Contains(cmdline, needle)
}

// historyMu serialises this daemon's rewrites of history.jsonl.
var historyMu sync.Mutex

// removeForkFiles deletes a fork's transcript, its session folder, its
// session-env folder and its lines in history.jsonl.
func removeForkFiles(projectsDir, historyPath, newID, cwd string) {
	if validID(newID) != nil {
		return
	}
	if projectsDir != "" && cwd != "" {
		for _, p := range forkTranscriptPaths(projectsDir, cwd, newID) {
			_ = os.Remove(p)
			_ = os.RemoveAll(strings.TrimSuffix(p, ".jsonl"))
		}
	}
	if projectsDir != "" {
		_ = os.RemoveAll(filepath.Join(filepath.Dir(projectsDir), "session-env", newID))
	}
	if historyPath != "" {
		_ = removeHistoryLines(historyPath, newID)
	}
}

// removedHistoryProject is the project of a neutralised fork line: no
// chat runs there, so up-arrow history never shows it.
const removedHistoryProject = "/nonexistent/reck-summary-fork-removed"

// removeHistoryLines neutralises the lines of history.jsonl written by
// session newID: each is overwritten in place, at the same length, by a
// valid entry with no text for a project that does not exist.
//
// The file is never rewritten or renamed: other panes append to it at any
// time without a lock, and a rewrite would lose a line appended between
// the read and the swap (or written through a descriptor opened before
// it). An in-place write of the same length cannot touch their bytes.
func removeHistoryLines(path, newID string) error {
	historyMu.Lock()
	defer historyMu.Unlock()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if !bytes.Contains(b, []byte(newID)) {
		return nil
	}
	if historyBeforeRename != nil {
		historyBeforeRename()
	}
	for off := 0; off < len(b); {
		end := bytes.IndexByte(b[off:], '\n')
		if end < 0 {
			break // a last line without its newline is still being written
		}
		ln := b[off : off+end]
		var h struct {
			SessionID string `json:"sessionId"`
		}
		if bytes.Contains(ln, []byte(newID)) && json.Unmarshal(ln, &h) == nil && h.SessionID == newID {
			if repl, ok := neutralHistoryLine(len(ln)); ok {
				if _, err := f.WriteAt(repl, int64(off)); err != nil {
					return err
				}
			}
		}
		off += end + 1
	}
	return nil
}

// neutralHistoryLine is a valid history entry of exactly n bytes (padded
// with trailing spaces, which JSON allows), or false when n is too short.
func neutralHistoryLine(n int) ([]byte, bool) {
	line, _ := json.Marshal(map[string]any{
		"display": "", "pastedContents": map[string]any{}, "timestamp": 0,
		"project": removedHistoryProject, "sessionId": "",
	})
	if len(line) > n {
		return nil, false
	}
	return append(line, bytes.Repeat([]byte(" "), n-len(line))...), true
}

// historyBeforeRename, tests only, runs between the read of history.jsonl
// and the in-place write.
var historyBeforeRename func()
