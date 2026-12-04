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

// L5: the orchestrator token never goes into the holder's meta.
func TestHolderMeta_leavesOutOrchestratorToken(t *testing.T) {
	p := New("proj", proto.PaneKindClaude)
	b := p.holderMeta([]string{"claude"}, "/w", []string{"A=1", "RECK_ORCH_TOKEN=s3cret", "B=2"})
	if strings.Contains(string(b), "s3cret") || strings.Contains(string(b), "RECK_ORCH_TOKEN") {
		t.Fatalf("meta carries the orchestrator token: %s", b)
	}
	var m holderPaneMeta
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.LaunchEnv, ",") != "A=1,B=2" {
		t.Fatalf("launch env = %q", m.LaunchEnv)
	}
}
