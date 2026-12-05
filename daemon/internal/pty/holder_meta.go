package pty

import (
	"encoding/json"
	"log/slog"
	"os/exec"
	"strings"
)

// holderMetaVersion is the version of holderPaneMeta. The holder treats
// the bytes as opaque; only the daemon reads them back (phase 4 reattach).
const holderMetaVersion = 1

// holderMetaLimit keeps the meta under the holder's 64 KiB set-meta limit.
const holderMetaLimit = 60 << 10

// holderPaneMeta is what a daemon needs to take a running pane back after a
// restart: its identity, the hook secret its hooks sign with, and how it was
// launched. Phase 4 adds fields as it needs them; readers ignore unknown ones.
//
// The meta is a same-uid secret: it carries the hook secret, and any
// process of the user can read it from the holder (as it can read the
// chat's environment). The orchestrator token is left out of LaunchEnv
// (metaEnv); phase 4 gets a fresh one from the orchestrator if a
// reattached pane needs it.
type holderPaneMeta struct {
	V           int      `json:"v"`
	PaneID      string   `json:"pane_id"`
	ProjectID   string   `json:"project_id"`
	Kind        string   `json:"kind"`
	SlotID      string   `json:"slot_id,omitempty"`
	SessionID   string   `json:"session_id,omitempty"`
	SessionName string   `json:"session_name,omitempty"`
	HookSecret  string   `json:"hook_secret"`
	Cwd         string   `json:"cwd"`
	Argv        []string `json:"argv,omitempty"`
	LaunchEnv   []string `json:"launch_env,omitempty"`
}

// holderMeta encodes the pane's metadata for a holder about to run argv.
// An argv too large for the holder's limit is left out rather than failing
// the start.
func (p *Pane) holderMeta(argv []string, cwd string, extraEnv []string) []byte {
	sessID, sessName := p.CurrentSession()
	m := holderPaneMeta{
		V: holderMetaVersion, PaneID: p.ID, ProjectID: p.ProjectID, Kind: string(p.Kind),
		SlotID: p.SlotID, SessionID: sessID, SessionName: sessName, HookSecret: p.HookSecret,
		Cwd: cwd, Argv: argv, LaunchEnv: metaEnv(extraEnv),
	}
	b, err := json.Marshal(m)
	if err == nil && len(b) > holderMetaLimit {
		slog.Warn("pane holder: launch argv too large for the holder meta, leaving it out", "pane_id", p.ID, "bytes", len(b))
		m.Argv = nil
		b, err = json.Marshal(m)
	}
	if err != nil {
		slog.Warn("pane holder: encode meta", "pane_id", p.ID, "err", err)
		return nil
	}
	return b
}

// metaEnvDenied are launch env variables never written to the meta. The
// orchestrator token's name is orchestrator.TokenEnv (that package imports
// this one); TestHolderMeta_deniesOrchestratorTokenEnv keeps them in step.
var metaEnvDenied = []string{"RECK_ORCH_TOKEN="}

// metaEnv is env without the variables in metaEnvDenied.
func metaEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		keep := true
		for _, p := range metaEnvDenied {
			if strings.HasPrefix(kv, p) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

// startHolder starts the pane's child under a holder. The returned Cmd is a
// stub carrying the child's argv, dir, env and pid, never started or waited,
// so LaunchArgv, Pid and Info read as for any other pane.
func (p *Pane) startHolder(host holderHost, spawnCmd, env []string, cwd string, cols, rows int, extraEnv []string) (*exec.Cmd, *holderBackend, error) {
	req := holderStartRequest{PaneID: p.ID, Argv: spawnCmd, Env: env, Dir: cwd, Cols: cols, Rows: rows}
	hb, err := startHolderBackend(host, req, p.holderMeta(spawnCmd, cwd, extraEnv))
	if err != nil {
		return nil, nil, err
	}
	return stubCmd(spawnCmd, cwd, env, hb.Pid()), hb, nil
}
