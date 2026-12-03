package http

import (
	"bytes"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

func newHibernationServer(t *testing.T, settingsPath string) *httptest.Server {
	t.Helper()
	ensureTestDaemonToken(t)
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{
		Projects:              []config.Project{},
		ClaudeCmd:             []string{"/bin/sh"},
		HibernateAfter:        pty.DefaultHibernateAfter,
		HibernateSettingsPath: settingsPath,
	})
	srv := httptest.NewServer(newTestHandler(t, &Server{Manager: mgr, StartedAt: time.Now(), Version: "test"}))
	t.Cleanup(srv.Close)
	return srv
}

func hibernationCall(t *testing.T, base, method string, body any) (int, proto.HibernationSettings) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := nethttp.NewRequest(method, base+"/settings/hibernation", rd)
	req.Header.Set("Content-Type", "application/json")
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out proto.HibernationSettings
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestHibernationSettings_DefaultLimits(t *testing.T) {
	srv := newHibernationServer(t, filepath.Join(t.TempDir(), "hibernation.json"))
	code, got := hibernationCall(t, srv.URL, "GET", nil)
	if code != 200 || got.FloorPercent != pty.DefaultFloorPercent() || got.BudgetMB != 0 || !got.Available || got.Enabled {
		t.Fatalf("GET = %d %+v, want floor 25, no budget, available, off", code, got)
	}
}

func TestHibernationSettings_RejectsOutOfRange(t *testing.T) {
	srv := newHibernationServer(t, filepath.Join(t.TempDir(), "hibernation.json"))
	bad := []map[string]any{
		{"floor_percent": 9},
		{"floor_percent": 61},
		{"floor_percent": 0},
		{"budget_mb": 1},
		{"budget_mb": 511},
		{"budget_mb": 65537},
		{"budget_mb": -1},
		// One bad value rejects the whole request: nothing is applied.
		{"enabled": true, "floor_percent": 30, "budget_mb": 100},
	}
	for _, body := range bad {
		if code, _ := hibernationCall(t, srv.URL, "PUT", body); code != nethttp.StatusBadRequest {
			t.Errorf("PUT %v = %d, want 400", body, code)
		}
	}
	_, got := hibernationCall(t, srv.URL, "GET", nil)
	if got.Enabled || got.FloorPercent != pty.DefaultFloorPercent() || got.BudgetMB != 0 {
		t.Fatalf("after rejected PUTs: %+v, want unchanged defaults", got)
	}
}

func TestHibernationSettings_PersistAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hibernation.json")
	srv := newHibernationServer(t, path)
	code, got := hibernationCall(t, srv.URL, "PUT", map[string]any{"enabled": true, "floor_percent": 30, "budget_mb": 4096})
	if code != 200 || !got.Enabled || got.FloorPercent != 30 || got.BudgetMB != 4096 {
		t.Fatalf("PUT = %d %+v", code, got)
	}
	// Edges are accepted; budget 0 means no budget.
	for _, body := range []map[string]any{{"floor_percent": 10}, {"floor_percent": 60}, {"budget_mb": 512}, {"budget_mb": 65536}, {"budget_mb": 0}} {
		if code, _ := hibernationCall(t, srv.URL, "PUT", body); code != 200 {
			t.Fatalf("PUT %v = %d, want 200", body, code)
		}
	}
	if code, _ := hibernationCall(t, srv.URL, "PUT", map[string]any{"floor_percent": 40, "budget_mb": 2048}); code != 200 {
		t.Fatal("PUT limits failed")
	}
	// An older client sending only `enabled` leaves the limits alone.
	if code, _ := hibernationCall(t, srv.URL, "PUT", map[string]any{"enabled": true}); code != 200 {
		t.Fatal("PUT enabled failed")
	}

	restarted := newHibernationServer(t, path)
	_, got = hibernationCall(t, restarted.URL, "GET", nil)
	if !got.Enabled || got.FloorPercent != 40 || got.BudgetMB != 2048 {
		t.Fatalf("after restart: %+v, want enabled, floor 40, budget 2048", got)
	}
}
