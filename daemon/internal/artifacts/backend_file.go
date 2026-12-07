package artifacts

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// fileBackend keeps each chat's artifacts, newest first, as one JSON file
// per session: <dir>/<projectID>/<sessionID>.json. Lists are held in
// memory once read, so the app's poll does not touch the disk. The limit
// is applied when writing: what drops off is gone.
type fileBackend struct {
	dir   string
	mu    sync.Mutex
	lists map[string][]proto.PaneArtifact
}

func (s *fileBackend) file(projectID, sessionID string) (string, error) {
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
func (s *fileBackend) load(projectID, sessionID string) ([]proto.PaneArtifact, string, error) {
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
func (s *fileBackend) save(file string, list []proto.PaneArtifact) error {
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

func (s *fileBackend) list(projectID, sessionID string, limit int) ([]proto.PaneArtifact, error) {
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

func (s *fileBackend) upsert(projectID, sessionID string, a proto.PaneArtifact, limit int, at time.Time) ([]proto.PaneArtifact, error) {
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

func (s *fileBackend) remove(projectID, sessionID, ref string, _ time.Time) ([]proto.PaneArtifact, bool, error) {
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
