package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The report-back toggle is gone; rows written while it existed still load,
// and the field is dropped the next time the row is saved.
func TestStore_LoadsRowsWithRetiredReportBackField(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"entries":[{"session_id":"sid-1","name":"n","cwd":"/tmp","created_at":"2026-01-01T00:00:00Z","last_active_at":"2026-01-01T00:00:00Z","was_live":true,"kind":"claude","report_back":false}]}`
	path := filepath.Join(dir, "p1.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.Get("p1", "sid-1")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if e.Name != "n" || !e.WasLive {
		t.Fatalf("row did not load: %+v", e)
	}
	if err := s.Touch("p1", "sid-1", "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "report_back") {
		t.Fatalf("retired field survived a save: %s", saved)
	}
}
