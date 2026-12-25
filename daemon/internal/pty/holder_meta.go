package pty

import (
	"crypto/sha256"
	"encoding/hex"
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
// launched. Readers ignore unknown fields; a field added later must be
// optional, so a v=1 reader can still take the pane back.
//
// The meta is a same-uid secret: it carries the hook secret, and any
// process of the user can read it from the holder (as it can read the
// chat's environment). The orchestrator token is left out of LaunchEnv
// (metaEnv); EnvRefs names it by a digest instead, and a reattaching
// daemon asks the orchestrator for the value (Manager.SetHolderEnvResolver).
//
// AgentState is the agent's state when the meta was last pushed (on every
// session switch and agent-state change, and in the final snapshot at
// shutdown), so a reattached pane shows it until the next hook event.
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
	// EnvRefs are the launch env variables left out of LaunchEnv.
	EnvRefs    []holderEnvRef `json:"env_refs,omitempty"`
	AgentState string         `json:"agent_state,omitempty"`
	// LastEventMs is when the newest hook event the daemon applied
	// happened (unix ms; 0 none). Spooled lines older than it are stale
	// leftovers and are not replayed (phase 5).
	LastEventMs int64 `json:"last_event_ms,omitempty"`
	// StateAtMs is when the newest event that set AgentState happened
	// (unix ms; 0 none). A spooled event older than it is applied for its
	// side effects without moving the state (phase 6; a meta without it
	// falls back to LastEventMs).
	StateAtMs int64 `json:"state_at_ms,omitempty"`
	// DraftAtMs is when the message begun and not sent was typed (unix ms;
	// 0 none), so a restarted daemon does not put that chat to sleep.
	DraftAtMs int64 `json:"draft_at_ms,omitempty"`
}

// holderEnvRef names a launch env variable withheld from the meta by the
// SHA-256 of its value, so the owner of the value can recognise it.
type holderEnvRef struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// EnvDigest is the digest a withheld launch env value is named by in the
// holder meta (hex SHA-256).
func EnvDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// holderMeta encodes the pane's metadata for a holder about to run argv.
// An argv too large for the holder's limit is left out rather than failing
// the start.
func (p *Pane) holderMeta(argv []string, cwd string, extraEnv []string) []byte {
	sessID, sessName := p.CurrentSession()
	p.mu.Lock()
	agentState, stateAt, draftAt := p.agentState, p.stateAtMs, p.draftAt
	p.mu.Unlock()
	m := holderPaneMeta{
		V: holderMetaVersion, PaneID: p.ID, ProjectID: p.ProjectID, Kind: string(p.Kind),
		SlotID: p.SlotID, SessionID: sessID, SessionName: sessName, HookSecret: p.HookSecret,
		Cwd: cwd, Argv: argv, LaunchEnv: metaEnv(extraEnv), EnvRefs: metaEnvRefs(extraEnv),
		AgentState: string(agentState), LastEventMs: p.lastEventMs.Load(), StateAtMs: stateAt,
	}
	if !draftAt.IsZero() {
		m.DraftAtMs = draftAt.UnixMilli()
	}
	b, err := json.Marshal(m)
	if err == nil && len(b) > holderMetaLimit {
		if p.metaTooLargeWarned.CompareAndSwap(false, true) {
			slog.Warn("pane holder: launch argv too large for the holder meta, leaving it out", "pane_id", p.ID, "bytes", len(b))
		}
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

// metaEnvRefs names the variables of env that metaEnv leaves out.
func metaEnvRefs(env []string) []holderEnvRef {
	var out []holderEnvRef
	for _, kv := range env {
		for _, p := range metaEnvDenied {
			if strings.HasPrefix(kv, p) {
				out = append(out, holderEnvRef{Name: strings.TrimSuffix(p, "="), Digest: EnvDigest(kv[len(p):])})
				break
			}
		}
	}
	return out
}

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
	env = withSpoolEnv(host, p.ID, env)
	req := holderStartRequest{PaneID: p.ID, Argv: spawnCmd, Env: env, Dir: cwd, Cols: cols, Rows: rows}
	hb, err := startHolderBackend(host, req, p.holderMeta(spawnCmd, cwd, extraEnv))
	if err != nil {
		return nil, nil, err
	}
	return stubCmd(spawnCmd, cwd, env, hb.Pid()), hb, nil
}

// pushHolderMeta sends the pane's current metadata to its holder, so a
// daemon that crashes now finds it on reattach. A no-op for a pane not on
// a holder. Pushes are serialised, so an older snapshot never lands after
// a newer one.
func (p *Pane) pushHolderMeta() {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	hb, meta := p.currentHolderMeta()
	if hb == nil || meta == nil {
		return
	}
	if err := hb.SetMeta(meta); err != nil {
		slog.Debug("pane holder: set-meta", "pane_id", p.ID, "err", err)
	}
}

// currentHolderMeta is the pane's holder backend and its metadata now; nil
// when the pane is not running on a holder.
func (p *Pane) currentHolderMeta() (*holderBackend, []byte) {
	p.mu.Lock()
	hb, ok := p.backend.(*holderBackend)
	if !ok {
		p.mu.Unlock()
		return nil, nil
	}
	var argv []string
	if p.Cmd != nil {
		argv = append([]string(nil), p.Cmd.Args...)
	}
	cwd, env := p.Cwd, append([]string(nil), p.launchEnv...)
	p.mu.Unlock()
	return hb, p.holderMeta(argv, cwd, env)
}
