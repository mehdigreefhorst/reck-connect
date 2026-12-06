package http

import (
	"encoding/json"
	"errors"
	nethttp "net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Phase 6 of docs/plans/chats-survive-daemon-restart.md: /health reports
// the pane holders, and an operator can stop a holder the daemon left
// alone.

// With the switch off, /health says so (and nothing else about holders).
func TestHealth_paneHoldersOff(t *testing.T) {
	s := newServer(t)
	s.Manager.ReattachHolders() // switch off: a no-op
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()

	r, err := nethttp.Get(srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var h proto.HealthResponse
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		t.Fatal(err)
	}
	ph := h.PaneHolders
	if ph == nil {
		t.Fatal("/health has no pane_holders")
	}
	if ph.Enabled || ph.Scoped || ph.Count != 0 || ph.Reattached != 0 || len(ph.Incompatible) != 0 || len(ph.Versions) != 0 {
		t.Fatalf("pane_holders = %+v, want off and empty", ph)
	}
	if ph.Spool != (proto.PaneHolderSpoolStats{}) {
		t.Fatalf("spool = %+v, want zeros", ph.Spool)
	}
}

// The wire names operators read (docs/reference/pane-holder-protocol.md).
func TestHealth_paneHoldersWireNames(t *testing.T) {
	b, err := json.Marshal(proto.PaneHolderStatus{Enabled: true, Scoped: true, Count: 2,
		Versions: map[string]int{"abc": 2}, Spool: proto.PaneHolderSpoolStats{Applied: 1, Stale: 2, Invalid: 3, UsageDropped: 4}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"enabled":true`, `"scoped":true`, `"count":2`, `"versions":{"abc":2}`, `"reattached":0`,
		`"spool":{"applied":1,"stale":2,"invalid":3,"usage_dropped":4}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
}

// POST /pane-holders/{pane_id}/stop needs the daemon bearer: no token and
// an orchestrator token are refused before the handler runs; with the
// daemon token, a pane with no holder left alone is a 404.
func TestStopPaneHolderRoute_auth(t *testing.T) {
	s, _ := newServerWithReporting(t)
	withOrchestrator(t, s)
	raw := httptest.NewServer(s.Router())
	defer raw.Close()
	info, err := s.Orchestrator.Create("Ops")
	if err != nil {
		t.Fatal(err)
	}

	post := func(bearer string) int {
		t.Helper()
		req, _ := nethttp.NewRequest("POST", raw.URL+"/pane-holders/p-nope/stop", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := nethttp.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(""); code != nethttp.StatusUnauthorized {
		t.Errorf("no token: want 401, got %d", code)
	}
	for _, tok := range []string{s.Orchestrator.Token(), s.Orchestrator.TokenFor(info.ID)} {
		if tok == "" {
			t.Fatal("no orchestrator token")
		}
		if code := post(tok); code != nethttp.StatusUnauthorized {
			t.Errorf("orchestrator token: want 401, got %d", code)
		}
	}
	if code := post(os.Getenv("DAEMON_TOKEN")); code != nethttp.StatusNotFound {
		t.Errorf("daemon token, no such holder: want 404, got %d", code)
	}
	// Only POST.
	req, _ := nethttp.NewRequest("GET", raw.URL+"/pane-holders/p-nope/stop", nil)
	req.Header.Set("Authorization", "Bearer "+os.Getenv("DAEMON_TOKEN"))
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != nethttp.StatusMethodNotAllowed {
		t.Errorf("GET: want 405, got %d", resp.StatusCode)
	}
}

// Phase 5 review low: an event already applied from the spool is a plain
// sentinel, not a HookAuthError with Code 200, so a caller that maps every
// HookAuthError to http.Error never writes a 200 error.
func TestNonceStore_duplicateIsASentinel(t *testing.T) {
	s := NewNonceStore()
	if !s.MarkReplayed("p1", "n1") {
		t.Fatal("MarkReplayed refused a new nonce")
	}
	err := s.CheckAndStore("p1", "n1")
	if !errors.Is(err, ErrHookDuplicate) {
		t.Fatalf("CheckAndStore = %v, want ErrHookDuplicate", err)
	}
	var hae *HookAuthError
	if errors.As(err, &hae) {
		t.Fatalf("duplicate is a HookAuthError (code %d)", hae.Code)
	}
}

// The inbox channel never spools, so a nonce marked as replayed there is
// refused (not answered 200 with an error body).
func TestInboxChannel_replayedNonceRefused(t *testing.T) {
	s, srv, paneID, _ := channelServer(t)
	pane, _ := s.Manager.PaneByID(paneID)
	path := "/panes/" + paneID + "/inbox/read"
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, nil)
	s.hookNonceStore().MarkReplayed(paneID, nonce)
	req, _ := nethttp.NewRequest("POST", srv.URL+path, nil)
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		t.Fatalf("replayed nonce on the channel: %d, want a refusal", resp.StatusCode)
	}
}
