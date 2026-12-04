package agent

import (
	"errors"
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// preambleSeparator joins the daemon-emitted baseline preamble and the
// per-project preamble (from projects.toml) into a single
// --append-system-prompt value.
//
// Step 0 verification for an earlier release confirmed Claude Code treats the
// combined string as one opaque prompt: it does not parse "---" as a
// structural separator, and both sections influence the model's
// behaviour simultaneously. Keeping the separator visible helps humans
// debugging `--debug-file` output, but isn't load-bearing on the CLI
// side.
const preambleSeparator = "\n\n---\n\n"

// claudeAdapter builds argv for a Claude Code pane. It handles:
//   - the shared --claude binary path
//   - --append-system-prompt with the baseline Reck-awareness preamble,
//     optionally combined with the project's own preamble
//   - --resume <uuid> when resuming, or --session-id/--name when spawning fresh
//   - user-supplied --flag args, gated by a validator injected at construction
//     time (so this package doesn't import internal/pty).
type claudeAdapter struct {
	validateExtraArgs func(args []string, cwd string) error
}

func (a *claudeAdapter) BuildSpawn(req SpawnRequest) (SpawnPlan, error) {
	if len(req.DefaultClaudeCmd) == 0 {
		return SpawnPlan{}, errors.New("claude command not configured")
	}
	if a.validateExtraArgs != nil {
		if err := a.validateExtraArgs(req.ExtraArgs, req.Project.Cwd); err != nil {
			return SpawnPlan{}, err
		}
	}
	argv := append([]string(nil), req.DefaultClaudeCmd...)

	// Compose the --append-system-prompt value as up to three layers,
	// joined by preambleSeparator:
	//
	//   1. baseline       — daemon-emitted, mode-aware (BaseStationPreamble)
	//   2. globalPreamble — satellite-stored "Reck Connect prompt", sent
	//                       per CreatePane request
	//   3. project        — per-project preamble from projects.toml
	//
	// Any layer may be empty: baseline is "" when RECK_DISABLE_BASELINE_PREAMBLE
	// is set; globalPreamble is "" when the satellite omits the field
	// (fresh install with a cleared textarea, or an older satellite that
	// doesn't know about the field); project is "" when projects.toml
	// omits `preamble`. Collect the non-empty layers in order and Join
	// them, so the separator only appears *between* layers (never
	// leading/trailing). Only emit the flag when at least one layer is
	// non-empty — otherwise we'd pass a literal "" that does nothing on
	// the CLI side but still inflates argv and muddies logs.
	if combined := ComposePreamble(req.Preamble, req.GlobalPreamble, req.Project.Preamble); combined != "" {
		if len(combined) > MaxPreambleBytes {
			return SpawnPlan{}, fmt.Errorf("claude preamble too large: %d bytes > %d", len(combined), MaxPreambleBytes)
		}
		argv = append(argv, "--append-system-prompt", combined)
	}

	// Cwd defaults to the project root for fresh spawns. On resume it must
	// instead be the directory the session actually ran in: Claude Code keys
	// its transcript folder on the process cwd, so `claude --resume <id>` only
	// rehydrates the right session when launched there. For a session that ran
	// in a git worktree that's the worktree, not the project root — launching
	// in the project root makes Claude fork a fresh transcript (issue #56).
	// ResumeEntry.Cwd is recovered/self-healed to the real runtime cwd by the
	// manager before BuildSpawn; fall back to the project root when it's empty
	// (older rows) so we always spawn somewhere valid.
	plan := SpawnPlan{AgentName: "claude-code", Cwd: req.Project.Cwd}

	switch {
	case req.ResumeEntry != nil:
		argv = append(argv, "--resume", req.ResumeEntry.SessionID)
		plan.ResumedSessionID = req.ResumeEntry.SessionID
		plan.SessionName = req.ResumeEntry.Name
		if req.ResumeEntry.Cwd != "" {
			plan.Cwd = req.ResumeEntry.Cwd
		}
	case req.Sessions != nil:
		// Fresh pane + session index available → pre-generate a UUID
		// so the daemon can record the mapping before the child exits.
		newID := sessions.NewUUID()
		if req.FreshSession != nil && req.FreshSession.SessionID != "" {
			newID = req.FreshSession.SessionID
			if req.FreshSession.Cwd != "" {
				plan.Cwd = req.FreshSession.Cwd
			}
		}
		short := newID
		if len(short) > 8 {
			short = short[:8]
		}
		name := fmt.Sprintf("%s/%s", req.Project.ID, short)
		switch {
		case req.FreshSession != nil && req.FreshSession.Name != "":
			name = req.FreshSession.Name
		case req.Name != "":
			name = req.Name
		}
		argv = append(argv, "--session-id", newID, "--name", name)
		plan.NewSessionID = newID
		plan.SessionName = name
	}

	extra := req.ExtraArgs
	if req.ResumeEntry != nil {
		// A resumed chat keeps the model/effort it last ran with (#233).
		extra = ApplySessionModel(extra, req.SessionModel, req.PinnedFlags)
		if override := sessionOverride(req.ExtraArgs, extra); len(override) > 0 {
			plan.SessionOverride = override
			plan.FallbackArgv = append(append([]string(nil), argv...), req.ExtraArgs...)
		}
	}
	argv = append(argv, extra...)
	plan.Argv = argv
	return plan, nil
}
