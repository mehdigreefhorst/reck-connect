//go:build e2e && linux

package main

// Phase 10 of docs/plans/chats-survive-daemon-restart.md, end to end: a
// chat started on holder build v1 survives a restart onto an install of
// v2 (the link moved), sits idle, and the daemon moves it to v2 by
// sleeping and waking it: same pane, same session, input still works, and
// /health counts it.
//
//	go test -tags e2e -run TestRestartE2E_idleChatUpgraded ./daemon/cmd/reck-stationd/

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// idleClaude reports idle through the real Stop hook (the upgrade needs
// an idle its hooks reported), then does nothing: no job, no output after
// READY.
const idleClaude = `#!/bin/sh
case " $* " in *" -p "*|*" --print "*) exit 0;; esac
echo '{"session_id":"e2e"}' | bash "$HOME/.claude/hooks/reck-claude-hook.sh" stop >/dev/null 2>&1
echo READY
exec cat
`

func TestRestartE2E_idleChatUpgraded(t *testing.T) {
	st := newE2EStation(t)
	st.useUserSystemd()
	st.installHooks()
	if err := os.WriteFile(st.claude, []byte(idleClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	// Two holder builds, as ops/install-pane-holder.sh installs them, and
	// the stable name a link to the first.
	binDir := filepath.Dir(st.holder)
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	for _, v := range []string{"v1", "v2"} {
		out := filepath.Join(binDir, "reck-pane-holder-"+v)
		if b, err := exec.Command(goBin, "build", "-ldflags", "-X main.version="+v, "-o", out,
			"github.com/rudie-verweij/reck-connect/daemon/cmd/reck-pane-holder").CombinedOutput(); err != nil {
			t.Fatalf("build holder %s: %v\n%s", v, err, b)
		}
	}
	link := func(v string) {
		tmp := st.holder + ".tmp"
		_ = os.Remove(tmp)
		if err := os.Symlink("reck-pane-holder-"+v, tmp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, st.holder); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(st.holder); err != nil {
		t.Fatal(err)
	}
	link("v1")
	// One "minute" of the setting is a second; idle 5 of them.
	st.extra = []string{"--holder-upgrade-minute=1s"}
	st.start()
	if resp, err := st.do(http.MethodPut, "/settings/holder-upgrade", map[string]any{"enabled": true, "idle_minutes": 5}); err != nil || resp.StatusCode != 200 {
		t.Fatalf("PUT settings: %v %v", resp, err)
	}

	paneID := st.createPane()
	st.waitWS(paneID, "READY")
	waitUntil(t, 15*time.Second, "agent idle (Stop hook)", func() bool { return st.agentState(paneID) == proto.AgentStateIdle })
	sid := st.pane(paneID).SessionID
	if sid == "" {
		t.Fatal("pane has no session id")
	}
	// A transcript, so the wake is a real --resume of that session.
	tdir := filepath.Join(st.home, ".claude", "projects", sessions.EncodeCwd(filepath.Join(st.home, "proj")))
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 15*time.Second, "/health knows the current build", func() bool { return st.holders().Current != "" })
	if h := st.holders(); h.Current != "v1" || h.Versions["v1"] != 1 || h.PendingUpgrade != 0 {
		t.Fatalf("/health before = %+v", h)
	}

	// The deploy: new build installed (the link moves), daemon restarted.
	st.stop(syscall.SIGTERM)
	link("v2")
	st.start()
	// /health never runs the holder binary: it shows the build once the
	// upgrade loop has read it, just after start.
	waitUntil(t, 15*time.Second, "/health knows the current build", func() bool { return st.holders().Current != "" })
	if h := st.holders(); h.Current != "v2" || h.Versions["v1"] != 1 || h.Reattached != 1 {
		t.Fatalf("/health after restart = %+v, want the chat reattached on v1, current v2", h)
	}
	if got := st.agentState(paneID); got != proto.AgentStateIdle {
		t.Fatalf("agent state after the restart = %q, want idle (kept by the holder)", got)
	}

	waitUntil(t, 60*time.Second, "chat moved to v2", func() bool {
		h := st.holders()
		return h.Upgraded == 1 && h.Versions["v2"] == 1 && h.PendingUpgrade == 0
	})
	p := st.pane(paneID)
	if p.State != proto.PaneStateRunning || p.SessionID != sid {
		t.Fatalf("pane after upgrade = %+v, want running, session %s", p, sid)
	}
	if !strings.Contains(st.log(), "holder upgrade: chat moved to the current holder build") {
		t.Fatal("the upgrade was not logged")
	}
	out := st.sendAndRead(paneID, "after-upgrade\r", "after-upgrade", 2)
	if strings.Contains(out, "Sleeping to save memory") {
		t.Fatal("the upgrade left the sleeping line in the chat")
	}
	// Exactly one holder runs for the chat, in its scope.
	socks, _ := filepath.Glob(filepath.Join(st.home, ".reck", "holders", "*.sock"))
	if len(socks) != 1 || !unitActive(e2eUnitPrefix+paneID+".scope") {
		t.Fatalf("sockets %v, scope active %v", socks, unitActive(e2eUnitPrefix+paneID+".scope"))
	}
	st.deletePane(paneID)
}

func (st *e2eStation) holders() proto.PaneHolderStatus {
	st.t.Helper()
	var h proto.HealthResponse
	st.getJSON("/health", &h)
	if h.PaneHolders == nil {
		st.t.Fatal("/health has no pane_holders")
	}
	return *h.PaneHolders
}

func (st *e2eStation) pane(id string) proto.Pane {
	st.t.Helper()
	for _, p := range st.panes() {
		if p.ID == id {
			return p
		}
	}
	st.t.Fatalf("pane %s not listed", id)
	return proto.Pane{}
}
