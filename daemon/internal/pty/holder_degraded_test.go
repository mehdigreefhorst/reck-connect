package pty

import (
	"os"
	"testing"

	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// When the project list could not be read properly (reck.db unavailable,
// projects from an old copy), a holder of a project the daemon does not
// know is left running: its chat may belong to a project the old copy
// lacks. It is not taken back either, and a later healthy start does.
func TestReattach_degradedRegistryLeavesUnknownProjectHoldersRunning(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, host holderHost) {
		env := newReattachEnv(t, `sleep 600 & echo "BG=$!"; exec cat`)
		m1 := env.manager()
		held, err := m1.CreatePane("p2", rproto.PaneKindClaude, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		bg := backgroundPid(t, held)
		sock := holderSocketOf(t, held)
		shutdownAndWait(t, m1)

		m2 := env.manager("p1")
		m2.keepUnclaimedHolders = true
		res := m2.ReattachHolders()
		if res.Stopped != 0 || res.Reattached != 0 {
			t.Fatalf("ReattachHolders = %+v, want nothing stopped or taken", res)
		}
		if !processAlive(bg) {
			t.Fatal("the chat's job was stopped")
		}
		if _, err := os.Lstat(sock); err != nil {
			t.Fatalf("holder socket gone: %v", err)
		}
		if _, ok := m2.PaneByID(held.ID); ok {
			t.Fatal("pane of an unknown project was registered")
		}

		// A healthy start takes it back.
		m3 := env.manager()
		if res := m3.ReattachHolders(); res.Reattached != 1 {
			t.Fatalf("healthy start = %+v, want 1 reattached", res)
		}
		if _, ok := m3.PaneByID(held.ID); !ok {
			t.Fatal("healthy start did not take the chat back")
		}
		m3.ShutdownPanes()
		_ = os.Remove(sock)
	})
}
