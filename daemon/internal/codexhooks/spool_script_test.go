package codexhooks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool/spooltest"
)

// Phase 5: the codex hook spools a failed POST on holder panes only.
func TestCodexHookScript_spoolsOnlyWithTheEnv(t *testing.T) {
	spooltest.Require(t)
	const pane = "p_0123456789ab"
	script := spooltest.WriteScript(t, "reck-codex-hook.sh", hookShimContent)
	holderDir := spooltest.HolderDir(t)
	dir := hookspool.Dir(holderDir)
	env := spooltest.Env{PaneID: pane, ProjectID: "proj1", DaemonURL: spooltest.ClosedURL(t)}

	spooltest.Run(t, script, env, `{"session_id":"t1"}`, "stop")
	if ents, _ := os.ReadDir(holderDir); len(ents) != 0 {
		t.Fatalf("spooled without RECK_EVENT_SPOOL: %v", ents)
	}

	env.Spool = filepath.Join(dir, pane+".jsonl")
	spooltest.Run(t, script, env, `{"session_id":"t1"}`, "stop")
	got, err := hookspool.Take(dir, pane)
	if err != nil || len(got.Entries) != 1 {
		t.Fatalf("Take = %+v, %v", got, err)
	}
	if e := got.Entries[0]; e.Agent != "codex" || e.Kind != "stop" || !spooltest.Signed(e) {
		t.Fatalf("entry = %+v", e)
	}
}
