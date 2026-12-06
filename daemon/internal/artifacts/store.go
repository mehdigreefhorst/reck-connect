package artifacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Store keeps each chat's artifacts, newest first, as one JSON file per
// session: <dir>/<projectID>/<sessionID>.json. Lists are held in memory
// once read, so the app's poll does not touch the disk.
type Store struct {
	dir   string
	mu    sync.Mutex
	lists map[string][]proto.PaneArtifact
}

func NewStore(dir string) *Store {
	return &Store{dir: dir, lists: map[string][]proto.PaneArtifact{}}
}

// validID refuses ids that could leave the store's directory.
func validID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || strings.ContainsRune(id, 0) {
		return fmt.Errorf("artifacts: invalid id %q", id)
	}
	return nil
}

func (s *Store) file(projectID, sessionID string) (string, error) {
	if err := validID(projectID); err != nil {
		return "", err
	}
	if err := validID(sessionID); err != nil {
		return "", err
	}
	return filepath.Join(s.dir, projectID, sessionID+".json"), nil
}

// load returns the chat's list; the caller holds s.mu. A missing file is
// an empty list (and is not cached, so chats without artifacts cost no
// memory). A file that cannot be read is an error, so a write cannot
// replace a list that could not be read. A file that reads but does not
// decode (cut short by a crash) is moved aside and the chat starts with
// an empty list, so one bad file cannot wedge the chat for good.
func (s *Store) load(projectID, sessionID string) ([]proto.PaneArtifact, string, error) {
	file, err := s.file(projectID, sessionID)
	if err != nil {
		return nil, "", err
	}
	if list, ok := s.lists[file]; ok {
		return list, file, nil
	}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, file, nil
	}
	if err != nil {
		return nil, "", err
	}
	var list []proto.PaneArtifact
	if err := json.Unmarshal(raw, &list); err != nil {
		aside := fmt.Sprintf("%s.corrupt-%d", file, time.Now().Unix())
		if renameErr := os.Rename(file, aside); renameErr != nil {
			return nil, "", fmt.Errorf("artifacts: %s: %w (and it could not be moved aside: %v)", file, err, renameErr)
		}
		slog.Warn("artifacts: a list file did not decode; moved aside, the chat starts empty",
			"file", file, "moved_to", aside, "err", err)
		return nil, file, nil
	}
	s.lists[file] = list
	return list, file, nil
}

// save writes list and adopts it; the caller holds s.mu. An empty list
// removes the file.
func (s *Store) save(file string, list []proto.PaneArtifact) error {
	if len(list) == 0 {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		delete(s.lists, file)
		return nil
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".artifacts-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	// Flushed before the rename, so a crash cannot leave an empty file
	// under the real name.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	s.lists[file] = list
	return nil
}

// List returns a copy of the chat's artifacts, newest first, at most
// limit of them (0 = all): a limit lowered since they were stored applies
// at once.
func (s *Store) List(projectID, sessionID string, limit int) ([]proto.PaneArtifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, _, err := s.load(projectID, sessionID)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return append([]proto.PaneArtifact(nil), list...), nil
}

// Upsert records that the chat published a at time `at`, and keeps at
// most limit entries, newest first. The same artifact is one entry: a
// newer publish moves it to the front. A publish older than what is
// stored (an event replayed late) changes neither its place nor its time.
// a.URL must already be normalized. An empty a.Title or a.Slug keeps the
// stored one.
func (s *Store) Upsert(projectID, sessionID string, a proto.PaneArtifact, limit int, at time.Time) ([]proto.PaneArtifact, error) {
	if _, ok := NormalizeURL(a.URL); !ok {
		return nil, fmt.Errorf("artifacts: not an artifact URL: %q", a.URL)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, file, err := s.load(projectID, sessionID)
	if err != nil {
		return nil, err
	}
	a.UpdatedAt = at.UTC()
	next := make([]proto.PaneArtifact, 0, len(list)+1)
	for _, e := range list {
		if !same(e, a) {
			next = append(next, e)
			continue
		}
		a = merge(e, a)
	}
	a.Title = CleanTitle(a.Title)
	next = append([]proto.PaneArtifact{a}, next...)
	// Newest first whatever order the events arrived in; equal times keep
	// the latest arrival in front.
	sort.SliceStable(next, func(i, j int) bool { return next[i].UpdatedAt.After(next[j].UpdatedAt) })
	if limit > 0 && len(next) > limit {
		next = next[:limit]
	}
	if err := s.save(file, next); err != nil {
		return nil, err
	}
	return append([]proto.PaneArtifact(nil), next...), nil
}

// merge is the entry for one artifact given what is stored and what just
// arrived. The newer of the two gives the title and the time; either
// fills what the other lacks.
func merge(stored, arrived proto.PaneArtifact) proto.PaneArtifact {
	newer, older := arrived, stored
	if stored.UpdatedAt.After(arrived.UpdatedAt) {
		newer, older = stored, arrived
	}
	if newer.Slug == "" {
		newer.Slug = older.Slug
	}
	if newer.Title == "" || (newer.Title == DefaultTitle && older.Title != "") {
		newer.Title = older.Title
	}
	return newer
}

// Remove takes the artifact ref names off the chat's list. ref is its
// URL, its slug, or the id at the end of its URL.
func (s *Store) Remove(projectID, sessionID, ref string) ([]proto.PaneArtifact, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, file, err := s.load(projectID, sessionID)
	if err != nil {
		return nil, false, err
	}
	next := make([]proto.PaneArtifact, 0, len(list))
	for _, e := range list {
		if !matches(e, ref) {
			next = append(next, e)
		}
	}
	if len(next) == len(list) {
		return append([]proto.PaneArtifact(nil), list...), false, nil
	}
	if err := s.save(file, next); err != nil {
		return nil, false, err
	}
	return append([]proto.PaneArtifact(nil), next...), true, nil
}

// same: two entries are one artifact when their URLs or slugs agree.
func same(e, a proto.PaneArtifact) bool {
	return e.URL == a.URL || (a.Slug != "" && e.Slug == a.Slug)
}

func matches(e proto.PaneArtifact, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}
	if u, ok := NormalizeURL(ref); ok {
		return e.URL == u
	}
	return e.Slug == ref || path.Base(e.URL) == ref
}
