package http

import (
	"bytes"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hooks"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool/spooltest"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Phase 5: spooled hook events are applied through the live path.

// spoolFromScript runs the real claude hook script for each kind against a
// daemon URL that refuses, so each POST fails and is spooled, and returns
// the spool's entries.
func spoolFromScript(t *testing.T, pane *pty.Pane, kinds ...string) []hookspool.Entry {
	t.Helper()
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hooks.ClaudeHookScript())
	dir := hookspool.Dir(spooltest.HolderDir(t))
	env := spooltest.Env{PaneID: pane.ID, ProjectID: pane.ProjectID, DaemonURL: spooltest.ClosedURL(t),
		Spool: filepath.Join(dir, pane.ID+".jsonl"), HookSecret: pane.HookSecret}
	for _, k := range kinds {
		spooltest.Run(t, script, env, `{"session_id":"s1"}`, k)
		time.Sleep(5 * time.Millisecond) // distinct fire times
	}
	res, err := hookspool.Take(dir, pane.ID)
	if err != nil || res.Skipped != 0 || len(res.Entries) != len(kinds) {
		t.Fatalf("Take = %+v, %v", res, err)
	}
	return res.Entries
}

// The POST fails, the spool is written, the replay applies the Stop, and
// the agent goes idle; the events keep their fire time and are marked
// replayed.
func TestReplaySpool_scriptSpoolAppliesStop(t *testing.T) {
	s, pane := newServerWithPane(t)
	entries := spoolFromScript(t, pane, "user_prompt", "stop")
	if n := s.ReplaySpool(pane, entries); n != 2 {
		t.Fatalf("ReplaySpool applied %d, want 2", n)
	}
	if st := pane.AgentState(); st != proto.AgentStateIdle {
		t.Fatalf("agent state = %s, want idle", st)
	}
	snap := pane.EventLog().Snapshot()
	if len(snap) != 2 || snap[0].Kind != events.KindUserPrompt || snap[1].Kind != events.KindStop {
		t.Fatalf("event log = %+v", snap)
	}
	for i, ev := range snap {
		if !ev.Replayed || ev.At.UnixMilli() != entries[i].AtMs || ev.Agent != "claude-code" {
			t.Fatalf("event %d = %+v, want replayed at %d", i, ev, entries[i].AtMs)
		}
	}
}

// An event already applied (its nonce was seen, live or by an earlier
// drain) is not applied twice.
func TestReplaySpool_sameNonceAppliedOnce(t *testing.T) {
	s, pane := newServerWithPane(t)
	entries := spoolFromScript(t, pane, "stop")
	if n := s.ReplaySpool(pane, append(entries, entries...)); n != 1 {
		t.Fatalf("applied %d, want 1", n)
	}
	if n := s.ReplaySpool(pane, entries); n != 0 {
		t.Fatalf("second replay applied %d", n)
	}
}

// The hook secret is checked as for a POST; the project must match; the
// fire time may be far outside the live ±60 s window.
func TestReplaySpool_rejectsForgedAndForeignLines(t *testing.T) {
	s, pane := newServerWithPane(t)
	good := spoolFromScript(t, pane, "user_prompt")[0]

	tampered := good
	tampered.Body = strings.Replace(good.Body, `"s1"`, `"s2"`, 1)
	tampered.Nonce = "n-tampered"
	if n := s.ReplaySpool(pane, []hookspool.Entry{tampered}); n != 0 {
		t.Fatal("line with a body that does not match its signature applied")
	}

	foreign := hookspool.Entry{V: 1, AtMs: good.AtMs, PaneID: pane.ID, Route: hookspool.RouteAgentEvent, Kind: "stop",
		Agent: "claude-code", Path: good.Path, Body: `{"project_id":"other"}`, Ts: good.Ts, Nonce: "n-foreign"}
	sig, _, _ := signHookRequest(t, pane.HookSecret, "POST", foreign.Path, []byte(foreign.Body))
	foreign.Sig = sig
	if n := s.ReplaySpool(pane, []hookspool.Entry{foreign}); n != 0 {
		t.Fatal("line for another project applied")
	}

	wrongPane := good
	wrongPane.PaneID = "p_other0000000"
	wrongPane.Nonce = "n-wrongpane"
	if n := s.ReplaySpool(pane, []hookspool.Entry{wrongPane}); n != 0 {
		t.Fatal("line naming another pane applied")
	}

	old := good
	old.AtMs = time.Now().Add(-10 * time.Minute).UnixMilli()
	old.Ts = "1000000000" // far outside the live window: the HMAC still holds
	if n := s.ReplaySpool(pane, []hookspool.Entry{old}); n != 1 {
		t.Fatal("an old but genuine event was not applied")
	}
	if pane.AgentState() != proto.AgentStateWorking {
		t.Fatalf("state = %s", pane.AgentState())
	}
}

// Usage samples go to the same store as live ones.
func TestReplaySpool_usageSampleIngested(t *testing.T) {
	s, pane := newServerWithPane(t)
	store := attachUsage(t, s)
	body := string(statuslineBody(pane.ProjectID))
	path := "/panes/" + pane.ID + "/usage-sample"
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, []byte(body))
	e := hookspool.Entry{V: 1, AtMs: time.Now().UnixMilli(), PaneID: pane.ID, Route: hookspool.RouteUsageSample,
		Agent: "claude-code", Path: path, Body: body, Sig: sig, Ts: ts, Nonce: nonce}
	if n := s.ReplaySpool(pane, []hookspool.Entry{e}); n != 1 {
		t.Fatalf("applied %d", n)
	}
	cs, _ := store.LatestContextForSession("sess-9")
	if cs == nil || cs.PaneID != pane.ID {
		t.Fatalf("context sample not stored: %+v", cs)
	}
}

// A replay never uses up the live nonce cap: after replaying more lines
// than one pane may have nonces live, a live POST still goes through.
func TestReplaySpool_doesNotFillTheLiveNonceStore(t *testing.T) {
	s, pane := newServerWithPane(t)
	var es []hookspool.Entry
	for i := 0; i < perPaneNonceCap+10; i++ {
		body := `{"project_id":"` + pane.ProjectID + `"}`
		path := "/panes/" + pane.ID + "/agent-event"
		sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, []byte(body))
		es = append(es, hookspool.Entry{V: 1, AtMs: time.Now().UnixMilli(), PaneID: pane.ID, Route: hookspool.RouteAgentEvent,
			Kind: "pre_tool", Agent: "claude-code", Path: path, Body: body, Sig: sig, Ts: ts, Nonce: nonce})
	}
	if n := s.ReplaySpool(pane, es); n != len(es) {
		t.Fatalf("applied %d of %d", n, len(es))
	}
	if n := s.hookNonceStore().Len(); n != 0 {
		t.Fatalf("live nonce store holds %d entries after a replay", n)
	}
}

// An event whose POST reached the daemon (but timed out at the hook, so it
// was spooled too) is not applied a second time.
func TestReplaySpool_eventSeenLiveSkipped(t *testing.T) {
	s, pane := newServerWithPane(t)
	e := spoolFromScript(t, pane, "stop")[0]
	if err := s.hookNonceStore().CheckAndStore(pane.ID, e.Nonce); err != nil {
		t.Fatal(err)
	}
	if n := s.ReplaySpool(pane, []hookspool.Entry{e}); n != 0 {
		t.Fatalf("applied %d, want 0", n)
	}
}

// M1: a hook fired while the daemon boots sits in the listen backlog,
// times out at curl and is spooled; the boot drain replays it, then the
// server accepts the backlogged request. That request must not apply the
// event a second time: it is answered 200 as a duplicate.
func TestReplaySpool_thenLiveSameEventIsDuplicate(t *testing.T) {
	s, pane := newServerWithPane(t)
	e := spoolFromScript(t, pane, "stop")[0]
	if n := s.ReplaySpool(pane, []hookspool.Entry{e}); n != 1 {
		t.Fatalf("replay applied %d", n)
	}
	srv := httptest.NewServer(s.Router())
	defer srv.Close()
	req, _ := nethttp.NewRequest("POST", srv.URL+e.Path+"?kind="+e.Kind+"&agent="+e.Agent, strings.NewReader(e.Body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HookAuthHeaderSig, e.Sig)
	req.Header.Set(HookAuthHeaderTs, e.Ts)
	req.Header.Set(HookAuthHeaderNonce, e.Nonce)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"duplicate":true`) {
		t.Fatalf("live POST after replay = %d %s, want 200 duplicate", resp.StatusCode, b)
	}
	if n := len(pane.EventLog().Snapshot()); n != 1 {
		t.Fatalf("event applied %d times", n)
	}
	// A nonce never seen is still accepted and stored as before.
	if err := s.hookNonceStore().CheckAndStore(pane.ID, "fresh-nonce"); err != nil {
		t.Fatalf("fresh nonce: %v", err)
	}
}

// M2: a live event from a pane asks the manager to drain that pane's
// spool, so a line whose POST timed out but arrived is deduplicated inside
// the live nonce window rather than at the next restart.
func TestAgentEvent_liveEventTriggersSpoolDrain(t *testing.T) {
	s, pane := newServerWithPane(t)
	var mu sync.Mutex
	var drained []string
	s.SpoolDrain = func(p *pty.Pane) {
		mu.Lock()
		drained = append(drained, p.ID)
		mu.Unlock()
	}
	srv := httptest.NewServer(s.Router())
	defer srv.Close()
	body := []byte(`{"project_id":"` + pane.ProjectID + `"}`)
	path := "/panes/" + pane.ID + "/agent-event"
	sig, ts, nonce := signHookRequest(t, pane.HookSecret, "POST", path, body)
	req, _ := nethttp.NewRequest("POST", srv.URL+path+"?kind=stop&agent=claude-code", bytes.NewReader(body))
	req.Header.Set(HookAuthHeaderSig, sig)
	req.Header.Set(HookAuthHeaderTs, ts)
	req.Header.Set(HookAuthHeaderNonce, nonce)
	resp, err := nethttp.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(drained) != 1 || drained[0] != pane.ID {
		t.Fatalf("drains = %v, want one for %s", drained, pane.ID)
	}
}
