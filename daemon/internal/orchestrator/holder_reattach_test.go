package orchestrator

import (
	"testing"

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
