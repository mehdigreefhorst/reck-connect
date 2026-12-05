package orchestrator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// A chat reattached after a daemon restart keeps running with the token in
// its own environment. The holder meta names that token only by digest;
// the controller recognises it, gives it back (so a later wake gets it),
// and maps the pane to the orchestrator the token belongs to.
func TestResolveHolderEnv_mapsTokenDigestToItsOrchestrator(t *testing.T) {
	e := newEnv(t)
	second, err := e.ctl.Create("Research")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.ctl.EnsureFor(second.ID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	inst, _ := e.ctl.instance(second.ID)
	first, _ := e.ctl.instance(FirstID)
	if inst.token == first.token {
		t.Fatal("orchestrators share a token")
	}
	// As after a restart: the controller has not seen this pane yet.
	e.ctl.regMu.Lock()
	inst.paneID = ""
	e.ctl.regMu.Unlock()

	got, ok := e.ctl.resolveHolderEnv(p.ID, ProjectID, TokenEnv, pty.EnvDigest(inst.token))
	if !ok || got != inst.token {
		t.Fatalf("resolve = %q %v, want the second orchestrator's token", got, ok)
	}
	if pf, ok := e.ctl.PaneFor(second.ID); !ok || pf.ID != p.ID {
		t.Fatalf("PaneFor(second) = %v %v, want the reattached pane", pf, ok)
	}
	if pf, ok := e.ctl.PaneFor(FirstID); ok && pf.ID == p.ID {
		t.Fatal("the first orchestrator took the second's pane")
	}

	for _, tc := range []struct{ name, project, env, digest string }{
		{"unknown token", ProjectID, TokenEnv, pty.EnvDigest("someone-else")},
		{"other project", "p1", TokenEnv, pty.EnvDigest(inst.token)},
		{"other variable", ProjectID, "DAEMON_TOKEN", pty.EnvDigest(inst.token)},
	} {
		if v, ok := e.ctl.resolveHolderEnv(p.ID, tc.project, tc.env, tc.digest); ok || v != "" {
			t.Fatalf("%s: resolved to %q", tc.name, v)
		}
	}
}

// An orchestrator whose holder survived the restart is taken back by the
// controller's first round, before any autostart: one pane, the same id,
// no second start (no resume), and its token maps to it. main runs the
// scan first too; Run doing it as well means no ordering in main can
// start a second orchestrator next to the running one.
func TestRun_reattachesOrchestratorHolderBeforeAutostart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("pane holders run on Linux only")
	}
	bin := buildHolderBinary(t)
	dir, err := os.MkdirTemp("", "orh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := pty.EnablePaneHolders(pty.PaneHolderConfig{Bin: bin, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pty.DisablePaneHolders)

	e := newEnv(t)
	first, err := e.ctl.EnsureFor(FirstID, 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	waitOutput(t, first, "ENV:")
	inst, _ := e.ctl.instance(FirstID)
	token := inst.token
	starts := e.startCount(t)
	sock := filepath.Join(dir, first.ID+".sock")
	e.mgr.ShutdownPanes()
	waitDetached(t, sock)

	// The next daemon run: a new manager and controller on the same state.
	e.mgr = e.newManager(t)
	ctl := e.newController(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { ctl.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	deadline := time.Now().Add(5 * time.Second)
	var p *pty.Pane
	for time.Now().Before(deadline) {
		if pf, ok := ctl.PaneFor(FirstID); ok {
			p = pf
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if p == nil || p.ID != first.ID {
		got := "none"
		if p != nil {
			got = p.ID
		}
		t.Fatalf("PaneFor(first) = %s, want the reattached pane %s", got, first.ID)
	}
	time.Sleep(300 * time.Millisecond) // a wrong autostart would land now
	if n := len(e.mgr.PanesInProject(ProjectID)); n != 1 {
		t.Fatalf("orchestrator project has %d panes, want 1", n)
	}
	if got := e.startCount(t); got != starts {
		t.Fatalf("orchestrator started %d more times after the restart", got-starts)
	}
	reInst, _ := ctl.instance(FirstID)
	if reInst.token != token {
		t.Fatal("the orchestrator's token changed across the restart")
	}
	// A sleep and wake of the reattached pane starts it with its own token
	// (restored through the resolver), never DAEMON_TOKEN.
	if err := e.mgr.HibernatePane(p.ID); err != nil {
		t.Fatalf("HibernatePane: %v", err)
	}
	if err := e.mgr.WakePane(p.ID); err != nil {
		t.Fatalf("WakePane: %v", err)
	}
	want := "ENV:" + token + "|unset"
	deadline = time.Now().Add(5 * time.Second)
	for strings.Count(string(p.ReplayTail(1<<16)), want) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("woken orchestrator lacks its token; replay %q", p.ReplayTail(1<<16))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitDetached(t *testing.T, sock string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, err := client.Dial(sock, time.Second)
		if err == nil {
			st := c.Hello.State
			_ = c.Close()
			if st != nil && !st.Attached {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("holder never saw the detach")
}

func buildHolderBinary(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "reck-pane-holder")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if b, err := exec.Command(goBin, "build", "-o", out, "github.com/rudie-verweij/reck-connect/daemon/cmd/reck-pane-holder").CombinedOutput(); err != nil {
		t.Fatalf("build reck-pane-holder: %v: %s", err, b)
	}
	return out
}
