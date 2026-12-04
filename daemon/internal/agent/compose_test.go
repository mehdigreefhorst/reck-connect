package agent

import (
	"slices"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
)

// ComposePreamble is exactly the --append-system-prompt a Claude pane
// gets, so callers can check its size before saving what feeds it.
func TestComposePreamble_MatchesClaudeArgv(t *testing.T) {
	ctx := PreambleCtx{ProjectID: "p", ProjectName: "P", ProjectCwd: "/x"}
	got := ComposePreamble(ctx, "GLOBAL", "PROJECT")
	want := BaseStationPreamble(ctx) + preambleSeparator + "GLOBAL" + preambleSeparator + "PROJECT"
	if got != want {
		t.Fatalf("got %q", got)
	}
	plan, err := (&claudeAdapter{}).BuildSpawn(SpawnRequest{
		DefaultClaudeCmd: []string{"claude"}, Preamble: ctx, GlobalPreamble: "GLOBAL",
		Project: config.Project{ID: "p", Name: "P", Cwd: "/x", Preamble: "PROJECT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(plan.Argv, "--append-system-prompt")
	if i < 0 || plan.Argv[i+1] != got {
		t.Fatalf("argv does not carry the composed preamble: %q", plan.Argv)
	}
}

func TestComposePreamble_SkipsEmptyLayers(t *testing.T) {
	t.Setenv(reckDisableBaselineEnv, "1")
	if got := ComposePreamble(PreambleCtx{}, "", "PROJECT"); got != "PROJECT" {
		t.Fatalf("got %q", got)
	}
	if got := ComposePreamble(PreambleCtx{}, "", ""); got != "" {
		t.Fatalf("got %q", got)
	}
}
