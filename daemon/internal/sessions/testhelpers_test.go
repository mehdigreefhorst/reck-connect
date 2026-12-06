package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// newTestStore is the store most tests run against: JSON files, or reck.db
// when RECK_SESSIONS_BACKEND=db, so the whole suite proves both backends
// keep the same rules.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	if os.Getenv("RECK_SESSIONS_BACKEND") == "db" {
		return NewDBStore(openTestDB(t), "station")
	}
	s, err := NewStore(filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

// reopenTestStore is a fresh Store over the same data, as after a restart.
func reopenTestStore(t *testing.T, s *Store) (*Store, error) {
	t.Helper()
	if b, ok := s.backend.(dbBackend); ok {
		return NewDBStore(b.d, b.machine), nil
	}
	return NewStore(s.Dir())
}

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// sameMs compares times at the database's precision.
func sameMs(a, b time.Time) bool { return a.UnixMilli() == b.UnixMilli() }
