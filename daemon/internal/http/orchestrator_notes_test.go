package http

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// #283: an orchestrator can be created with its own notes.
func TestOrchestratorCreate_WithNotes(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	var made proto.OrchestratorInfo
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Session 6 Dec","notes":"Today: #283."}`, &made); code != 200 {
		t.Fatalf("create: %d", code)
	}
	raw, err := os.ReadFile(filepath.Join(s.Orchestrator.Folder(), "notes", made.ID+".md"))
	if err != nil || string(raw) != "Today: #283.\n" {
		t.Fatalf("notes: %q %v", raw, err)
	}

	before := len(s.Orchestrator.List())
	long := `{"name":"Too long","notes":"` + strings.Repeat("x", 8001) + `"}`
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", long, nil); code != 400 {
		t.Fatalf("notes too long: want 400, got %d", code)
	}
	if len(s.Orchestrator.List()) != before {
		t.Fatal("a refused create must create nothing")
	}
	if code := doJSON(t, "POST", srv.URL+"/orchestrator/create", `{"name":"Plain"}`, &made); code != 200 {
		t.Fatalf("create without notes: %d", code)
	}
	if _, err := os.Stat(filepath.Join(s.Orchestrator.Folder(), "notes", made.ID+".md")); !os.IsNotExist(err) {
		t.Fatalf("no notes, no file: %v", err)
	}
}
