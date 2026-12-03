package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestSetReportBack_RoundTrips(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e := Entry{SessionID: NewUUID(), Name: "c", Kind: proto.PaneKindClaude, CreatedAt: now, LastActiveAt: now}
	if err := s.Upsert("p1", e); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "p1.json"))
	if strings.Contains(string(raw), "report_back") {
		t.Fatalf("unset flag must be omitted from disk: %s", raw)
	}
	off := false
	if err := s.SetReportBack("p1", e.SessionID, &off); err != nil {
		t.Fatal(err)
	}
	// A bookkeeping re-upsert knows nothing about the flag and must keep it.
	if err := s.Upsert("p1", e); err != nil {
		t.Fatal(err)
	}
	s2, _ := NewStore(dir)
	got, ok, err := s2.Get("p1", e.SessionID)
	if err != nil || !ok || got.ReportBack == nil || *got.ReportBack {
		t.Fatalf("want persisted false override, got %+v ok=%v err=%v", got.ReportBack, ok, err)
	}
	if err := s2.SetReportBack("p1", e.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s2.Get("p1", e.SessionID); got.ReportBack != nil {
		t.Fatalf("nil clears the override, got %v", *got.ReportBack)
	}
}
