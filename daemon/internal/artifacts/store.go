package artifacts

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Store keeps each chat's artifacts, newest first. Where they are kept is
// its backend: one JSON file per chat (the Mac), or reck.db (the station).
type Store struct {
	b backend
}

type backend interface {
	list(projectID, sessionID string, limit int) ([]proto.PaneArtifact, error)
	upsert(projectID, sessionID string, a proto.PaneArtifact, limit int, at time.Time) ([]proto.PaneArtifact, error)
	remove(projectID, sessionID, ref string, at time.Time) ([]proto.PaneArtifact, bool, error)
}

// NewStore keeps the lists as files under dir.
func NewStore(dir string) *Store {
	return &Store{b: &fileBackend{dir: dir, lists: map[string][]proto.PaneArtifact{}}}
}

// validID refuses ids that could leave the store's directory.
func validID(id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") || strings.ContainsRune(id, 0) {
		return fmt.Errorf("artifacts: invalid id %q", id)
	}
	return nil
}

func checkIDs(projectID, sessionID string) error {
	if err := validID(projectID); err != nil {
		return err
	}
	return validID(sessionID)
}

// List returns a copy of the chat's artifacts, newest first, at most
// limit of them (0 = all): a limit lowered since they were stored applies
// at once.
func (s *Store) List(projectID, sessionID string, limit int) ([]proto.PaneArtifact, error) {
	if err := checkIDs(projectID, sessionID); err != nil {
		return nil, err
	}
	return s.b.list(projectID, sessionID, limit)
}

// Upsert records that the chat published a at time `at`, and returns at
// most limit entries, newest first. The same artifact is one entry: a
// newer publish moves it to the front. A publish older than what is
// stored (an event replayed late) changes neither its place nor its time.
// a.URL must already be normalized. An empty a.Title or a.Slug keeps the
// stored one.
func (s *Store) Upsert(projectID, sessionID string, a proto.PaneArtifact, limit int, at time.Time) ([]proto.PaneArtifact, error) {
	if _, ok := NormalizeURL(a.URL); !ok {
		return nil, fmt.Errorf("artifacts: not an artifact URL: %q", a.URL)
	}
	if err := checkIDs(projectID, sessionID); err != nil {
		return nil, err
	}
	return s.b.upsert(projectID, sessionID, a, limit, at)
}

// Remove takes the artifact ref names off the chat's list at time `at`.
// ref is its URL, its slug, or the id at the end of its URL. A removal
// replayed late keeps its own time; in reck.db one older than the chip's
// newest publish hides nothing.
func (s *Store) Remove(projectID, sessionID, ref string, at time.Time) ([]proto.PaneArtifact, bool, error) {
	if err := checkIDs(projectID, sessionID); err != nil {
		return nil, false, err
	}
	return s.b.remove(projectID, sessionID, ref, at)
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
