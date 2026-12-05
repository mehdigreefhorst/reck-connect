package pty

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// L2: on a Mac the exec host refuses whatever goos it was configured with.
func TestExecHolderHost_refusesOnThisMacWhateverItsGoos(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	h := &execHolderHost{goos: "linux", bin: "/bin/sh", dir: t.TempDir()}
	if _, err := h.Start(holderStartRequest{PaneID: "p_1", Argv: []string{"true"}}); !errors.Is(err, ErrPaneHolderRefusedOnDarwin) {
		t.Fatalf("err = %v, want ErrPaneHolderRefusedOnDarwin", err)
	}
}

// L5: the orchestrator token never goes into the holder's meta. Phase 4
// names it there by the digest of its value only, so a reattaching daemon
// can ask the orchestrator for it.
func TestHolderMeta_leavesOutOrchestratorToken(t *testing.T) {
	p := New("proj", proto.PaneKindClaude)
	b := p.holderMeta([]string{"claude"}, "/w", []string{"A=1", "RECK_ORCH_TOKEN=s3cret", "B=2"})
	if strings.Contains(string(b), "s3cret") || strings.Contains(string(b), "RECK_ORCH_TOKEN=") {
		t.Fatalf("meta carries the orchestrator token: %s", b)
	}
	var m holderPaneMeta
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.LaunchEnv, ",") != "A=1,B=2" {
		t.Fatalf("launch env = %q", m.LaunchEnv)
	}
	if len(m.EnvRefs) != 1 || m.EnvRefs[0].Name != "RECK_ORCH_TOKEN" || m.EnvRefs[0].Digest != EnvDigest("s3cret") {
		t.Fatalf("env refs = %+v", m.EnvRefs)
	}
}
