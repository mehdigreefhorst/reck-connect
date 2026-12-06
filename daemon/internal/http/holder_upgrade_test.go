package http

import (
	"bytes"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

func holderUpgradeCall(t *testing.T, base, method, bearer string, body any) (int, proto.HolderUpgradeSettings) {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req, _ := nethttp.NewRequest(method, base+"/settings/holder-upgrade", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out proto.HolderUpgradeSettings
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestHolderUpgradeSettingsRoute(t *testing.T) {
	ensureTestDaemonToken(t)
	path := filepath.Join(t.TempDir(), "holder-upgrade.json")
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{Projects: []config.Project{}, ClaudeCmd: []string{"/bin/sh"}})
	mgr.LoadHolderUpgradeSettings(path)
	srv := httptest.NewServer(newTestHandler(t, &Server{Manager: mgr, StartedAt: time.Now(), Version: "test"}))
	defer srv.Close()

	code, got := holderUpgradeCall(t, srv.URL, "GET", "", nil)
	if code != 200 || !got.Enabled || got.IdleMinutes != 30 || got.OrchestratorIdleMinutes != 120 || got.GapMinutes != 5 {
		t.Fatalf("GET = %d %+v", code, got)
	}
	// No holders in this test daemon: not available, and it says why.
	if got.Available || got.Note == "" {
		t.Fatalf("GET availability = %+v", got)
	}
	code, got = holderUpgradeCall(t, srv.URL, "PUT", "", map[string]any{"enabled": false, "idle_minutes": 60})
	if code != 200 || got.Enabled || got.IdleMinutes != 60 {
		t.Fatalf("PUT = %d %+v", code, got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("not persisted: %v", err)
	}
	for _, bad := range []map[string]any{
		{"idle_minutes": 1}, {"orchestrator_idle_minutes": 5}, {"gap_minutes": 0},
		{"enabled": true, "idle_minutes": 30, "gap_minutes": 9999},
	} {
		if code, _ := holderUpgradeCall(t, srv.URL, "PUT", "", bad); code != nethttp.StatusBadRequest {
			t.Errorf("PUT %v = %d, want 400", bad, code)
		}
	}
	if _, got := holderUpgradeCall(t, srv.URL, "GET", "", nil); got.Enabled || got.IdleMinutes != 60 {
		t.Fatalf("after rejected PUTs = %+v", got)
	}
}

// Changing it needs the daemon bearer: an orchestrator token is refused.
func TestHolderUpgradeSettingsRoute_auth(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	if code, _ := holderUpgradeCall(t, raw.URL, "PUT", "", map[string]any{"enabled": false}); code != nethttp.StatusUnauthorized {
		t.Errorf("no token: %d, want 401", code)
	}
	if code, _ := holderUpgradeCall(t, raw.URL, "PUT", s.Orchestrator.Token(), map[string]any{"enabled": false}); code != nethttp.StatusUnauthorized {
		t.Errorf("orchestrator token: %d, want 401", code)
	}
	if code, _ := holderUpgradeCall(t, raw.URL, "GET", os.Getenv("DAEMON_TOKEN"), nil); code != 200 {
		t.Errorf("daemon token GET: %d", code)
	}
}
