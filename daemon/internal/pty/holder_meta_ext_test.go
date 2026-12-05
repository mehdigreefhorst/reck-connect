package pty_test

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// The holder meta's deny list names the orchestrator token by hand (the
// orchestrator package imports pty, so pty can't import it). This test,
// outside pty, keeps the two in step: a renamed TokenEnv fails here.
func TestHolderMeta_deniesOrchestratorTokenEnv(t *testing.T) {
	got := pty.MetaEnvForTest([]string{"A=1", orchestrator.TokenEnv + "=s3cret", "B=2"})
	for _, kv := range got {
		if kv == orchestrator.TokenEnv+"=s3cret" {
			t.Fatalf("%s reaches the holder meta: %q", orchestrator.TokenEnv, got)
		}
	}
	if len(got) != 2 {
		t.Fatalf("meta env = %q, want A=1 and B=2 only", got)
	}
}
