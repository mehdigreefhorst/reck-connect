package summaries

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// keepPerSession is how many summaries a session keeps.
	keepPerSession = 100
	// trimAfter: the file is rewritten down to keepPerSession once it
	// holds more lines than this.
	trimAfter = 120
)

// Entry is one stored summary (or, on failure, an excerpt of the last
// reply).
type Entry struct {
	At    time.Time `json:"at"`
	Since time.Time `json:"since"`
	// Trigger is "report", "settle" or "now".
	Trigger string `json:"trigger"`
	// Outcome is "finished", "failed" or "".
	Outcome string `json:"outcome,omitempty"`
	// Kind is "summary" or "excerpt".
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	Model       string `json:"model,omitempty"`
	CacheRead   int    `json:"cache_read,omitempty"`
	InputTokens int    `json:"input_tokens,omitempty"`
	// Anchor is the start of the last reply this summary covers; the next
	// summary is asked for the work after that reply.
	Anchor string `json:"anchor,omitempty"`
	// Slot is the pane slot the session ran in, so summaries of a chat
	// can be found across a /clear.
	Slot string `json:"slot,omitempty"`
}

// Store keeps a chat's summaries: one append-only JSON-lines file per
// session (<dir>/<projectID>/<sessionID>.jsonl, the Mac) or the summaries
// table in reck.db (the station). Listing shows the newest keepPerSession;
// the files are also trimmed to them, the database keeps every one.
type Store struct {
	b backend
}

// backend stores the entries; the Store validates ids first.
type backend interface {
	append(projectID, sessionID string, e Entry) error
	// entries returns the session's entries, oldest first.
	entries(projectID, sessionID string) ([]Entry, error)
	removeProject(projectID string) error
}

// NewStore is the file store in dir.
func NewStore(dir string) *Store {
	return &Store{b: &fileBackend{dir: dir, files: map[string]*sync.Mutex{}}}
}

// validID refuses ids that could leave the store's directory.
func validID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || strings.ContainsRune(id, 0) {
		return fmt.Errorf("summaries: invalid id %q", id)
	}
	return nil
}

func validIDs(projectID, sessionID string) error {
	if err := validID(projectID); err != nil {
		return err
	}
	return validID(sessionID)
}

// Append adds one entry to the session's summaries.
func (s *Store) Append(projectID, sessionID string, e Entry) error {
	if err := validIDs(projectID, sessionID); err != nil {
		return err
	}
	return s.b.append(projectID, sessionID, e)
}

// fileBackend: one JSON-lines file per session.
type fileBackend struct {
	dir   string
	mu    sync.Mutex
	files map[string]*sync.Mutex
}

func (s *fileBackend) path(projectID, sessionID string) string {
	return filepath.Join(s.dir, projectID, sessionID+".jsonl")
}

func (s *fileBackend) lockFor(path string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.files[path]
	if !ok {
		m = &sync.Mutex{}
		s.files[path] = m
	}
	return m
}

func (s *fileBackend) append(projectID, sessionID string, e Entry) error {
	path := s.path(projectID, sessionID)
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l := s.lockFor(path)
	l.Lock()
	defer l.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return s.trimLocked(path)
}

func (s *fileBackend) entries(projectID, sessionID string) ([]Entry, error) {
	path := s.path(projectID, sessionID)
	l := s.lockFor(path)
	l.Lock()
	defer l.Unlock()
	return readLocked(path)
}

// readLocked returns the file's entries in file order (oldest first).
// Unparseable lines are skipped.
func readLocked(path string) ([]Entry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// trimLocked rewrites the file down to the newest keepPerSession entries
// once it holds more than trimAfter.
func (s *fileBackend) trimLocked(path string) error {
	entries, err := readLocked(path)
	if err != nil || len(entries) <= trimAfter {
		return err
	}
	keep := entries[len(entries)-keepPerSession:]
	var buf bytes.Buffer
	for _, e := range keep {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *fileBackend) removeProject(projectID string) error {
	err := os.RemoveAll(filepath.Join(s.dir, projectID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns up to limit entries older than before (zero = from the
// newest), newest first. Only the newest keepPerSession are visible.
func (s *Store) List(projectID, sessionID string, before time.Time, limit int) ([]Entry, error) {
	if err := validIDs(projectID, sessionID); err != nil {
		return nil, err
	}
	entries, err := s.b.entries(projectID, sessionID)
	if err != nil {
		return nil, err
	}
	if len(entries) > keepPerSession {
		entries = entries[len(entries)-keepPerSession:]
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].At.After(entries[j].At) })
	out := []Entry{}
	for _, e := range entries {
		if !before.IsZero() && !e.At.Before(before) {
			continue
		}
		if limit > 0 && len(out) >= limit {
			break
		}
		out = append(out, e)
	}
	return out, nil
}

// Latest is the session's newest entry.
func (s *Store) Latest(projectID, sessionID string) (Entry, bool) {
	list, err := s.List(projectID, sessionID, time.Time{}, 1)
	if err != nil || len(list) == 0 {
		return Entry{}, false
	}
	return list[0], true
}

// LatestOf is the newest entry with the given trigger.
func (s *Store) LatestOf(projectID, sessionID, trigger string) (Entry, bool) {
	list, err := s.List(projectID, sessionID, time.Time{}, 0)
	if err != nil {
		return Entry{}, false
	}
	for _, e := range list {
		if e.Trigger == trigger {
			return e, true
		}
	}
	return Entry{}, false
}

// RemoveProject deletes every summary of a project.
func (s *Store) RemoveProject(projectID string) error {
	if err := validID(projectID); err != nil {
		return err
	}
	return s.b.removeProject(projectID)
}
