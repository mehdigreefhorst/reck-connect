package artifacts

import (
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
)

// eachStore runs a behaviour test against both backends: the files (the
// Mac) and reck.db (the station). mk makes a fresh, empty store.
func eachStore(t *testing.T, run func(t *testing.T, mk func() *Store)) {
	t.Run("file", func(t *testing.T) {
		run(t, func() *Store { return NewStore(t.TempDir()) })
	})
	t.Run("db", func(t *testing.T) {
		run(t, func() *Store { return NewDBStore(openTestDB(t), "m1") })
	})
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
