// Package proto defines the wire protocol between reck-stationd and Satellite.
// Keep in sync with proto.ts and proto.md.
package proto

import "encoding/json"

type Stoplight string

const (
	StoplightGray   Stoplight = "gray"
	StoplightGreen  Stoplight = "green"
	StoplightOrange Stoplight = "orange"
	StoplightRed    Stoplight = "red"
)

// StoplightSeverity provides a numeric ordering for project-level aggregation.
// Higher number = higher severity.
func StoplightSeverity(s Stoplight) int {
	switch s {
	case StoplightRed:
		return 3
	case StoplightOrange:
		return 2
	case StoplightGreen:
		return 1
	default:
		return 0
	}
}

type PaneKind string

const (
	PaneKindClaude PaneKind = "claude"
	PaneKindShell  PaneKind = "shell"
	PaneKindCodex  PaneKind = "codex"
)

type PaneState string

const (
	PaneStateRunning PaneState = "running"
	// PaneStateHibernated: the pane keeps its id, session and scrollback
	// but has no child process. The daemon stopped an idle Claude pane to
	// free memory (or restored it without spawning at boot) and resumes
	// it on the next user input.
	PaneStateHibernated PaneState = "hibernated"
	PaneStateExited     PaneState = "exited"
)

// AgentState is the canonical state of an AI-agent pane (e.g. Claude Code,
// Codex, Gemini CLI), driven by lifecycle hook events forwarded to the
// daemon. "unknown" is the default before any event has arrived.
type AgentState string

const (
	AgentStateUnknown   AgentState = ""
	AgentStateWorking   AgentState = "working"
	AgentStateIdle      AgentState = "idle"
	AgentStateAttention AgentState = "attention"
)

// --- WebSocket: Client → Server ---

type InputMessage struct {
	Type string `json:"type"` // "input"
	Data string `json:"data"` // base64
}

type ResizeMessage struct {
	Type string `json:"type"` // "resize"
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// --- WebSocket: Server → Client ---

type HelloMessage struct {
	Type      string    `json:"type"`   // "hello"
	Replay    string    `json:"replay"` // base64 (may be "")
	Cols      int       `json:"cols"`
	Rows      int       `json:"rows"`
	Stoplight Stoplight `json:"stoplight"`
}

type OutputMessage struct {
	Type string `json:"type"` // "output"
	Data string `json:"data"` // base64
}

type StatusMessage struct {
	Type      string    `json:"type"` // "status"
	Stoplight Stoplight `json:"stoplight"`
}

type ExitMessage struct {
	Type string `json:"type"` // "exit"
	Code int    `json:"code"`
}

type ErrorMessage struct {
	Type string `json:"type"` // "error"
	Msg  string `json:"msg"`
}

// --- HTTP response bodies ---

// HealthResponse is returned by GET /health.
//
// UptimeSec is int64 on the wire for consistency with time.Duration
// derivations on the daemon side, but TypeScript clients decode JSON
// numbers into float64 with precision limited to Number.MAX_SAFE_INTEGER
// (2^53 - 1 ≈ 9e15). Since uptime is in seconds that gives ~285 million
// years of safe range — no real daemon will ever approach it, but the
// proto doc is explicit about the bound so nobody changes this field to
// nanoseconds without reconsidering the drift.
type HealthResponse struct {
	Status    string `json:"status"`
	Version   string `json:"version"`
	UptimeSec int64  `json:"uptime_sec"`
	// CodexAvailable is true when the station resolved a codex binary on
	// PATH at startup (len(codexCmd) > 0). The Satellite reads it to show
	// the "Codex" new-pane button only where a codex pane can actually
	// spawn. Omitted/false ⇒ hide it (older daemons that don't send the
	// field decode to false, which is the safe default).
	CodexAvailable bool `json:"codex_available"`
	// Machine names this daemon in chat ids: "station", or "local:<id>"
	// for a satellite's local daemon.
	Machine string `json:"machine,omitempty"`
	// PaneHolders reports the pane holders (docs/plans/chats-survive-daemon-
	// restart.md, phases 4-6): whether chats run in them, whether they get
	// their own systemd scopes (and so survive a daemon restart), how many
	// run and on which holder versions, what the boot scan found, and the
	// replay of hook events spooled while no daemon was up. Always present
	// on a daemon that has panes; enabled=false with the switch off.
	PaneHolders *PaneHolderStatus `json:"pane_holders,omitempty"`
}

// PaneHolderStatus is /health's view of the pane holders.
type PaneHolderStatus struct {
	// Enabled: new chats start under a reck-pane-holder (--pane-holder;
	// on by default on a Linux station, never on macOS).
	Enabled bool `json:"enabled"`
	// Degraded: holders were asked for but could not be enabled this boot
	// (DegradedReason says why: no holder binary, ...). The chats already
	// running in holders were still taken back; new chats use daemon-held
	// ptys and end on the next restart. Fix the cause and restart.
	Degraded       bool   `json:"degraded,omitempty"`
	DegradedReason string `json:"degraded_reason,omitempty"`
	// Scoped: new holders start in their own systemd user scope
	// (reck-pane-<pane id>.scope), out of the daemon's cgroup, so their
	// chats survive a daemon restart. ScopeNote says why not, when not.
	Scoped    bool   `json:"scoped"`
	ScopeNote string `json:"scope_note,omitempty"`
	// Count is the panes running on a holder now; Versions counts them by
	// holder build (the version in each holder's hello).
	Count    int            `json:"count"`
	Versions map[string]int `json:"versions,omitempty"`
	// Reattached chats kept running through the last restart.
	Reattached int `json:"reattached"`
	// Incompatible holders speak a protocol (or keep a meta version) this
	// daemon doesn't. They are left running: their chats keep going without
	// a pane here, and are not resumed (that would run the conversation
	// twice) until the holder is stopped: POST /pane-holders/{pane_id}/stop,
	// or close or remove the project.
	Incompatible []PaneHolderIssue `json:"incompatible,omitempty"`
	// Unreachable holders could not be dialled or taken back at boot (but
	// may still run their chat); stopped the same way.
	Unreachable []PaneHolderIssue `json:"unreachable,omitempty"`
	// Spool counts the hook events replayed from the spool since this
	// daemon started.
	Spool PaneHolderSpoolStats `json:"spool"`
	// Current is the holder build new chats (and woken ones) start on;
	// empty when unknown or holders are off. PendingUpgrade counts the
	// Claude chats still on another build, which the daemon moves over
	// by putting them to sleep and waking them once they are idle (see
	// GET /settings/holder-upgrade). Upgraded counts the chats moved
	// over since this daemon started, UpgradeFailed the cycles that did
	// not land on Current. UpgradesPaused, when set, says why no chat is
	// moved now (a wake could not start a holder of Current; it waits for
	// another install).
	Current        string `json:"current,omitempty"`
	PendingUpgrade int    `json:"pending_upgrade"`
	Upgraded       int    `json:"upgraded"`
	UpgradeFailed  int    `json:"upgrade_failed,omitempty"`
	UpgradesPaused string `json:"upgrades_paused,omitempty"`
}

// PaneHolderSpoolStats counts replayed spool lines (phase 5).
type PaneHolderSpoolStats struct {
	// Applied lines went through the live hook handlers.
	Applied int `json:"applied"`
	// Stale lines were older than the newest event that set the pane's
	// agent state: applied for their side effects, the state kept.
	Stale int `json:"stale"`
	// Invalid lines could not be read as an entry for their pane.
	Invalid int `json:"invalid"`
	// UsageDropped are usage samples left out because a newer one was in
	// the same drain.
	UsageDropped int `json:"usage_dropped"`
}

// PaneHolderIssue is one holder the daemon could not take back.
type PaneHolderIssue struct {
	PaneID        string `json:"pane_id"`
	HolderVersion string `json:"holder_version,omitempty"`
	ProtoMajor    int    `json:"proto_major"`
	ProtoMinor    int    `json:"proto_minor"`
	Reason        string `json:"reason"`
}

type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Cwd       string    `json:"cwd"`
	Stoplight Stoplight `json:"stoplight"`
	PaneCount int       `json:"pane_count"`
	// PaneStoplights is the per-pane effective stoplight list, ordered by
	// pane creation (same order as ProjectDetail.Panes). an earlier release: the
	// rail's indicator dots previously all shared the project aggregate
	// stoplight, so one busy pane flipped every dot on the row — the
	// count was useful, the color wasn't. With per-pane colors, the rail
	// glance can show "one working, one idle" without opening the project.
	//
	// Always emitted by phase-post-rollout daemons (no omitempty). TS clients
	// treat the field as optional and fall back to broadcasting the
	// project aggregate across PaneCount dots when talking to an older
	// daemon that omits it.
	PaneStoplights []Stoplight `json:"pane_stoplights"`
	// PaneIDs lines up with PaneStoplights one-for-one (same iteration
	// order on byProj[id], i.e. pane creation order). an earlier release — the
	// rail dots are ordered by layout position rather than creation
	// order, which the renderer can only do if it knows which paneId
	// each stoplight slot corresponds to. Without this field the
	// renderer falls back to creation order and dot positions can stop
	// matching the panes they describe.
	//
	// Always emitted by phase-post-rollout daemons (no omitempty so the
	// JSON encoder produces `[]` rather than `null` for zero-pane
	// projects, matching the PaneStoplights convention). Older
	// daemons omit the field entirely; the TS client treats `undefined`
	// as "no reorder info" and renders in PaneStoplights order.
	PaneIDs []string `json:"pane_ids"`
	// Archived is true when the user put the project to sleep: its panes
	// are killed to free RAM while its session rows keep was_live=true, so
	// the project can be restored on demand. Persisted in projects.toml.
	// Always emitted (no omitempty) so TS clients can rely on it.
	Archived bool `json:"archived"`
	// DisplayName is the user-given override. Empty means no override —
	// clients fall back to Name. Persisted in projects.toml so it survives
	// daemon restart and is shared across every client (desktop, Mini).
	DisplayName string `json:"display_name,omitempty"`
	// Available reports whether the project's cwd was reachable on the
	// daemon host at the most recent config.Load (hybrid mode rev 3.1,
	// phase 7). False means the project entry exists in projects.toml but
	// the directory is missing — the rail still renders the project so
	// the user can see it's stale instead of silently losing it.
	//
	// Always emitted by phase-7+ daemons (no omitempty). TS clients
	// declare it optional and treat `undefined` (older daemons) as
	// available=true — that matches the pre-phase-7 behaviour where any
	// project the daemon reported was, by definition, present on disk.
	Available bool `json:"available"`
}

// PaneCapabilities describes optional per-pane features the daemon is
// willing to serve. Renderers branch on these flags to pick between
// equivalent code paths (e.g. clipboard-image vs uploads); a missing
// capability means the field is undefined in JSON, which TS clients
// must treat as "not supported by this daemon".
//
// phase 2: ClipboardImage is true only when the pane is
// a Claude pane AND the daemon is darwin (the only platform with
// the macclipboard NSPasteboard write path). Shell panes always
// report false because writing 0x16 (Ctrl+V / SYN) into an
// interactive shell does something unrelated and surprising.
//
// Wire shape unchanged from the phase 2 introduction —
// older satellites that key off the boolean continue to work; the
// underlying meaning shifted from "sidecar reachable" to "darwin
// daemon" but the value is the same in practice on every supported
// deployment.
type PaneCapabilities struct {
	ClipboardImage bool `json:"clipboard_image"`
}

type Pane struct {
	ID        string    `json:"id"`
	Kind      PaneKind  `json:"kind"`
	State     PaneState `json:"state"`
	Stoplight Stoplight `json:"stoplight"`
	Pid       *int      `json:"pid,omitempty"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	// Claude-only: the UUID we passed as --session-id (or --resume) at
	// spawn time. Empty for shell panes. Lets the Satellite surface the
	// session label on a running pane and power "resume elsewhere" flows.
	SessionID   string `json:"session_id,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	// Capabilities is the set of optional features this pane supports.
	// Always emitted by phase-2-issue-96+ daemons; older daemons omit
	// it (TS clients treat undefined as "all caps off"). an earlier release
	// phase 2.
	Capabilities PaneCapabilities `json:"capabilities"`
	// DisplayName is the user-given override. Empty means no override —
	// clients fall back to a kind-based default ("Claude" / "Shell").
	// Persisted in the sessions store keyed by the pane's identity
	// (SessionID for Claude, SlotID for shell), so the label survives
	// pane respawn and kickstart.
	DisplayName string `json:"display_name,omitempty"`
	// KeepAwake is true when the user has opted this Claude pane out of
	// idle hibernation. Omitted when false.
	KeepAwake bool `json:"keep_awake,omitempty"`
	// LastSleep is the last time this Claude pane was put to sleep and
	// why. Kept after it wakes (woke_at is then set). Omitted when none
	// was recorded.
	LastSleep *SleepRecord `json:"last_sleep,omitempty"`
	// AutoName is the daemon-derived label for Claude panes without a
	// user-set DisplayName . Populated from the latest
	// {"type":"custom-title","customTitle":"…"} record in the session's
	// own JSONL transcript under ~/.claude/projects/. Empty when the
	// user has set DisplayName (daemon skips the read — DisplayName wins),
	// when the JSONL has no title yet, or for shell panes.
	//
	// Client precedence chain for pane labels:
	//   DisplayName → AutoName → kind-based default ("Claude" / "Shell")
	//
	// Additive on the wire: old clients simply ignore it and keep the
	// Older behaviour of showing the kind default when no DisplayName
	// is set.
	AutoName string `json:"auto_name,omitempty"`
	// SlotID is the stable identifier for shell panes (Scope B).
	// Empty for Claude panes — they use SessionID instead. Same semantics
	// as SessionID in the Satellite's restore/rekey paths: regenerated
	// once on create, preserved across daemon restarts, used as the
	// resume key.
	SlotID string `json:"slot_id,omitempty"`
	// Usage is a minimal snapshot of this pane's latest token/quota
	// telemetry, for a small rail badge (e.g. "ctx 43% · 5h 61%"). Nil
	// until the pane's Claude statusline has reported at least once, and
	// always nil for non-Claude panes. Additive on the wire — old clients
	// ignore it. The full history lives in the usage SQLite store; this is
	// only the live glance value.
	Usage *PaneUsage `json:"usage,omitempty"`
	// Artifacts are the Claude artifacts this chat published, newest
	// first, for the chip strip at the bottom of the pane. Omitted when
	// there are none, and for non-Claude panes. Additive on the wire.
	Artifacts []PaneArtifact `json:"artifacts,omitempty"`
	// ContinueOffered is true when this pane resumed a chat (Claude or
	// Codex) that was cut off mid-turn, by a reboot, a restart without
	// pane holders or a holder crash, and no one has answered yet. The
	// client shows a one-click Continue: POST
	// /projects/:id/panes/:pane_id/continue sends ContinuePrompt, DELETE
	// drops the offer. Typing into the pane drops it too. Nothing is ever
	// sent without that click. Omitted when false; additive on the wire.
	ContinueOffered bool `json:"continue_offered,omitempty"`
}

// PaneUsage is the live usage glance for a pane. All fields are optional:
// context fill is per-session; the 5h/weekly quota is account-level (Max
// only, after the first response) and shared across panes.
type PaneUsage struct {
	ContextPct  *float64 `json:"context_pct,omitempty"`
	FiveHourPct *float64 `json:"five_hour_pct,omitempty"`
	SevenDayPct *float64 `json:"seven_day_pct,omitempty"`
}

type ProjectDetail struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Cwd         string `json:"cwd"`
	Panes       []Pane `json:"panes"`
	DisplayName string `json:"display_name,omitempty"`
}

// RenameRequest is the body for POST /projects/:id/rename and
// POST /projects/:id/panes/:pane_id/rename. An empty DisplayName clears
// the override (restore the canonical name / kind-based default).
type RenameRequest struct {
	DisplayName string `json:"display_name"`
}

// KeepAwakeRequest is the body (and the echoed response) for
// POST /projects/:id/panes/:pane_id/keep-awake. Claude panes only.
type KeepAwakeRequest struct {
	KeepAwake bool `json:"keep_awake"`
}

// HibernationSettings is the body of GET /settings/hibernation (and of
// the PUT response). While
// Enabled, idle chats sleep (longest idle first) when available memory
// drops below FloorPercent of the total, or when chats together use
// more than BudgetMB (0 = no budget). Available is false only for a
// daemon built without hibernation. AfterSeconds is the window in which
// a chat that never sleeps counts as recently active.
type HibernationSettings struct {
	Enabled      bool `json:"enabled"`
	Available    bool `json:"available"`
	AfterSeconds int  `json:"after_seconds"`
	FloorPercent int  `json:"floor_percent"`
	BudgetMB     int  `json:"budget_mb"`
}

// HibernationSettingsUpdate is the body of PUT /settings/hibernation.
// Absent fields keep their value. FloorPercent must be 10 to 60;
// BudgetMB 0 (no budget) or 512 to 65536. One invalid field rejects the
// whole request.
type HibernationSettingsUpdate struct {
	Enabled      *bool `json:"enabled,omitempty"`
	FloorPercent *int  `json:"floor_percent,omitempty"`
	BudgetMB     *int  `json:"budget_mb,omitempty"`
}

// HolderUpgradeSettings is the body of GET /settings/holder-upgrade (and
// of the PUT response). While Enabled, the daemon moves Claude chats that
// run on an older pane-holder build to the current one by putting them to
// sleep and waking them, one at a time, at most one every GapMinutes, and
// only a chat that has been idle for IdleMinutes (an orchestrator's chat:
// OrchestratorIdleMinutes; 0 = never) with nothing running but Claude and
// its MCP servers. Off by default. Available is false where chats don't
// run in pane holders (macOS, holders off or degraded); Note then says
// why. Paused, when set, says why upgrades are paused (see
// PaneHolderStatus.UpgradesPaused).
type HolderUpgradeSettings struct {
	Available               bool   `json:"available"`
	Note                    string `json:"note,omitempty"`
	Paused                  string `json:"paused,omitempty"`
	Enabled                 bool   `json:"enabled"`
	IdleMinutes             int    `json:"idle_minutes"`
	OrchestratorIdleMinutes int    `json:"orchestrator_idle_minutes"`
	GapMinutes              int    `json:"gap_minutes"`
}

// HolderUpgradeSettingsUpdate is the body of PUT /settings/holder-upgrade.
// Absent fields keep their value. IdleMinutes 5 to 1440;
// OrchestratorIdleMinutes 0 (never) or 30 to 10080; GapMinutes 1 to 240.
// One invalid field rejects the whole request.
type HolderUpgradeSettingsUpdate struct {
	Enabled                 *bool `json:"enabled,omitempty"`
	IdleMinutes             *int  `json:"idle_minutes,omitempty"`
	OrchestratorIdleMinutes *int  `json:"orchestrator_idle_minutes,omitempty"`
	GapMinutes              *int  `json:"gap_minutes,omitempty"`
}

type ProjectsListResponse struct {
	Projects []Project `json:"projects"`
}

type CreatePaneRequest struct {
	Kind PaneKind `json:"kind"`
	// Optional. When non-empty and Kind is "claude", the daemon spawns
	// `claude --resume <uuid>` instead of a fresh session. The UUID must
	// match an entry in the project's session index; otherwise the
	// request is rejected. Ignored for shell panes.
	ResumeSessionID string `json:"resume_session_id,omitempty"`
	// RestoreSlotID, when non-empty and Kind is "shell" or "codex", asks
	// the daemon to respawn the pane under a previously recorded slot id,
	// reusing the argv and cwd captured at the original create. The slot
	// id must match an entry in the project's session index of the same
	// kind or the request is rejected. Ignored for Claude panes.
	RestoreSlotID string `json:"restore_slot_id,omitempty"`
	// ExtraArgs, if non-empty, is appended to the argv of a Claude pane
	// at spawn time. Pre-split client-side (no shell quoting). Silently
	// ignored for shell panes. Subject to the daemon's allowlist — see
	// pty.ValidateClaudeExtraArgs.
	ExtraArgs []string `json:"extra_args,omitempty"`
	// GlobalPreamble is the satellite-stored "Reck Connect prompt" —
	// app-wide text the user configures in Satellite Settings, sent on
	// every CreatePane request. The claude adapter composes it as a
	// middle layer between the daemon-emitted baseline and the per-
	// project preamble (joined by the same separator). Silently ignored
	// for non-Claude panes. Subject to the same 16 KiB combined cap as
	// the other preamble layers.
	GlobalPreamble string `json:"global_preamble,omitempty"`
}

type CreatePaneResponse struct {
	PaneID string `json:"pane_id"`
}

type DeletePaneResponse struct {
	Ok bool `json:"ok"`
}

// --- Project CRUD (Track C1 additions) ---

// AddProjectRequest is the body of POST /projects.
// Cwd is optional — when empty, the daemon slugifies Name and creates
// the project under the managed projects root (/Users/reck-connect/projects/<slug>).
type AddProjectRequest struct {
	// ID is optional — if empty, daemon derives it from Name (slugified, collision-resolved).
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Cwd  string `json:"cwd,omitempty"`
	// DefaultPane is one of PaneKind ("claude" | "shell" | "codex").
	// Empty value defaults to "claude" at registration time. Stored on
	// disk as a string to keep the config.toml ergonomic, but it must
	// match a PaneKind value — config.Validate rejects anything else.
	DefaultPane PaneKind `json:"default_pane,omitempty"`
	Shell       []string `json:"shell,omitempty"`    // for shell panes; defaults to user's $SHELL
	Preamble    string   `json:"preamble,omitempty"` // optional; --append-system-prompt for claude panes
}

type AddProjectResponse struct {
	Project Project `json:"project"`
}

// PutProjectsEntry is one entry in the wholesale project-list push the
// Satellite sends to a local-mode daemon (hybrid mode rev 3.1, phase 8).
// Only ID + Cwd are wire fields — name + display label live on the
// station side; the local daemon only needs enough to spawn Claude panes
// against a mounted folder.
type PutProjectsEntry struct {
	ID  string `json:"id"`
	Cwd string `json:"cwd"`
}

// PutProjectsRequest is the body of PUT /projects. The bare-array form
// `[{id, cwd}]` is also accepted by the handler for ergonomics — both
// shapes decode to the same in-memory list. Wholesale replace, not
// incremental: missing entries from a previous push are dropped.
type PutProjectsRequest struct {
	Projects []PutProjectsEntry `json:"projects"`
}

// PutProjectsResponse is returned on a successful PUT /projects. Count
// echoes the number of entries the daemon now tracks, so the Satellite
// can sanity-check the round-trip before issuing pane-create calls.
type PutProjectsResponse struct {
	Ok    bool `json:"ok"`
	Count int  `json:"count"`
}

// --- Session persistence  ---

// SessionInfo is one row in the per-project session index, surfaced via
// GET /projects/:id/sessions and GET /restore-candidates. created_at /
// last_active_at are RFC3339. LastPaneID is the pane that most recently
// hosted this session, if any — purely informational, not a live link.
//
// WasLive is true when the index believes the pane was still running at
// the most recent observation. The daemon refreshes it periodically
// while a pane is alive; a graceful DeletePane clears it. A daemon
// crash leaves it set — that's how restore-on-reconnect knows which
// sessions to offer.
//
// Kind + SlotID were added in an earlier release Scope B. Pre-Scope-B clients
// treat Kind as missing = "claude" (the only pane that used to appear
// here) and SlotID as absent, so the wire shape stays backwards-
// compatible.
type SessionInfo struct {
	SessionID string `json:"session_id,omitempty"`
	// Name is the spawn-time seed ("<project>/<8hex>" for Claude). Stable,
	// but not a human label — see DisplayName.
	Name string `json:"name"`
	// DisplayName is the session's resolved human label: the name the user
	// typed into the tab, else Claude Code's own session title (/rename),
	// else empty. The same precedence a live pane's tab uses, so a session
	// reads the same in the resume picker as it did while running
	// (issue #175). Absent on older daemons — clients fall back to Name.
	DisplayName  string   `json:"display_name,omitempty"`
	Cwd          string   `json:"cwd"`
	CreatedAt    string   `json:"created_at"`
	LastActiveAt string   `json:"last_active_at"`
	LastPaneID   string   `json:"last_pane_id,omitempty"`
	WasLive      bool     `json:"was_live,omitempty"`
	Kind         PaneKind `json:"kind,omitempty"`
	SlotID       string   `json:"slot_id,omitempty"`
	// ThreadID is the Codex CLI thread UUID for kind=="codex" rows, and is
	// empty for every other kind. It is also empty on a codex row whose
	// pane exited before reporting a thread — `codex resume` needs a known
	// UUID, so clients should treat a codex row with no ThreadID as not
	// resumable and leave it out of the resume picker.
	//
	// Clients don't pass this back: a codex resume is requested with
	// RestoreSlotID and the daemon hydrates the thread id server-side.
	ThreadID string `json:"thread_id,omitempty"`
}

type SessionsListResponse struct {
	Sessions []SessionInfo `json:"sessions"`
}

// RestoreCandidateGroup is the server-computed "sessions worth offering
// for restore" for a single project. Sessions included here all have
// WasLive=true AND their LastPaneID is not among the panes currently
// running in the project — i.e. the daemon believed them alive but the
// process isn't there anymore, so almost certainly the daemon (or host)
// restarted since.
type RestoreCandidateGroup struct {
	ProjectID   string        `json:"project_id"`
	ProjectName string        `json:"project_name"`
	Sessions    []SessionInfo `json:"sessions"`
}

type RestoreCandidatesResponse struct {
	Candidates []RestoreCandidateGroup `json:"candidates"`
}

// DismissSessionsRequest clears the was_live flag on a batch of session
// IDs within one project. Used by the Satellite's "Skip" button on the
// restore prompt so the user isn't re-prompted next boot.
type DismissSessionsRequest struct {
	SessionIDs []string `json:"session_ids"`
}

type DismissSessionsResponse struct {
	Dismissed int `json:"dismissed"`
}

// --- Image-paste uploads (phase 1) ---

// PaneUploadResponse is returned on a successful
// POST /panes/:pane_id/uploads. Path is an absolute filesystem path on
// the daemon host — the renderer types it into the PTY verbatim
// (followed by a space, no newline) so the user can decide when to
// submit. The daemon generates the filename server-side; client-
// supplied names are discarded.
type PaneUploadResponse struct {
	Path string `json:"path"`
}

// PaneUpload is one previously-posted image in a pane's upload tmpdir.
// Returned by GET /panes/:pane_id/uploads. Path is the same absolute
// filesystem path originally returned from the POST; SizeBytes + ModTime
// are derived from os.Stat at the time of the GET so callers can surface
// file metadata without a separate roundtrip. ModTime is RFC3339.
type PaneUpload struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	ModTime   string `json:"mod_time"` // RFC3339
}

// PaneUploadsListResponse is returned by GET /panes/:pane_id/uploads.
// Uploads are sorted newest-first by ModTime so a UI can trivially show
// the most recent paste at the top. Empty list when the pane has never
// received a successful upload (the per-pane tmpdir is lazily created).
type PaneUploadsListResponse struct {
	Uploads []PaneUpload `json:"uploads"`
}

// ArchiveProjectResponse confirms a project's new archived state after an
// archive/unarchive call. Archived is the state after the call.
type ArchiveProjectResponse struct {
	Archived bool `json:"archived"`
}

// --- Daemon dictation (speech-to-text over the agent CLIs' credentials) ---

// DictationProviderStatus is one daemon-side speech provider's
// availability, from GET /dictation/providers. Availability only — the
// daemon NEVER returns a token. Reason is user-facing text present only
// when unavailable (e.g. which CLI to run to refresh a credential).
// UsesSubscription distinguishes riding a CLI subscription from metered
// API-key billing so the UI can say which one is in play.
type DictationProviderStatus struct {
	Provider         string `json:"provider"`
	Available        bool   `json:"available"`
	Reason           string `json:"reason,omitempty"`
	UsesSubscription bool   `json:"uses_subscription"`
}

// DictationProvidersResponse is the body of GET /dictation/providers.
type DictationProvidersResponse struct {
	Providers []DictationProviderStatus `json:"providers"`
}

// DictationStreamEvent is one event on the GET /dictation/stream
// WebSocket (daemon → satellite). Partial text is the unstable running
// transcript; final is a completed utterance segment. Ready fires once
// the provider session is up (debug events may precede it).
type DictationStreamEvent struct {
	Kind string `json:"kind"` // one of the DictationEvent* constants
	Text string `json:"text,omitempty"`
}

// The DictationStreamEvent kinds. The TS side switches on these exact
// strings (proto.ts's DictationStreamEvent union) — a typo at an emit site
// silently drops transcript events in the UI, so emit through these.
const (
	DictationEventReady   = "ready"
	DictationEventPartial = "partial"
	DictationEventFinal   = "final"
	DictationEventError   = "error"
	DictationEventDebug   = "debug"
)

// ChatState is where a chat is in its life, as the orchestrator sees it.
type ChatState string

const (
	ChatStateRunning ChatState = "running"
	ChatStateAsleep  ChatState = "asleep" // pane hibernated
	ChatStateClosed  ChatState = "closed" // no pane; a resumable Claude session
)

// Chat is one Claude or Codex conversation on a daemon: a live or
// sleeping pane, or a closed Claude session. Shell panes are not chats.
//
// ID is stable across daemon restarts for Claude chats
// ("<machine>|<project_id>|s:<session_id>"); Codex chats, which have no
// resumable session id here, use "<machine>|<project_id>|p:<pane_id>".
type Chat struct {
	ID           string     `json:"id"`
	Machine      string     `json:"machine"`
	ProjectID    string     `json:"project_id"`
	ProjectName  string     `json:"project_name"`
	Archived     bool       `json:"archived,omitempty"`
	Name         string     `json:"name"`
	Kind         PaneKind   `json:"kind"`
	State        ChatState  `json:"state"`
	AgentState   AgentState `json:"agent_state,omitempty"`
	Awake        bool       `json:"awake,omitempty"`
	LastActiveAt string     `json:"last_active_at"` // RFC3339
	PaneID       string     `json:"pane_id,omitempty"`
	SessionID    string     `json:"session_id,omitempty"`
	// KeepAwake mirrors Pane.KeepAwake for a chat that has a pane.
	KeepAwake bool `json:"keep_awake,omitempty"`
	// LastSleep mirrors Pane.LastSleep for a chat that has a pane.
	LastSleep *SleepRecord `json:"last_sleep,omitempty"`
	// LatestSummary is the chat's newest summary (Claude chats only).
	LatestSummary *ChatSummary `json:"latest_summary,omitempty"`
	// Summarizing: a summary of this chat is being written now.
	Summarizing bool `json:"summarizing,omitempty"`
	// Artifacts are the Claude artifacts the chat published, newest first,
	// as on its pane's strip (Pane.Artifacts). Absent when it has none.
	Artifacts []PaneArtifact `json:"artifacts,omitempty"`
}

// ChatsListResponse is the body of GET /chats.
type ChatsListResponse struct {
	Chats []Chat `json:"chats"`
}

// ChatMessage is one user or assistant text message from a transcript.
// Tool calls, tool results and thinking are left out.
type ChatMessage struct {
	// ID is the transcript line's uuid: stable, for de-duplicating.
	ID   string `json:"id,omitempty"`
	Role string `json:"role"` // "user" | "assistant"
	Text string `json:"text"`
	At   string `json:"at,omitempty"` // RFC3339, as written by the agent
	// Branch is the git branch of the chat's folder when the line was
	// written (Claude Code's gitBranch); a chat in a worktree it cd'd into
	// still shows its start folder's branch (#308).
	Branch string `json:"branch,omitempty"`
}

// ChatMessageEntry is one message in GET /chats/messages: the message
// and the chat it is from. At is UTC RFC3339Nano.
type ChatMessageEntry struct {
	ChatMessage
	ChatID      string `json:"chat_id"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	ChatName    string `json:"chat_name"`
	PaneID      string `json:"pane_id,omitempty"`
}

// ChatMessagesResponse is the body of GET /chats/messages (#289): the
// messages in the range, oldest first. Truncated: there were more; the
// next page is from=NextFrom. The page holds everything before NextFrom
// and nothing at or after it, so pages neither overlap nor leave gaps.
type ChatMessagesResponse struct {
	Messages  []ChatMessageEntry `json:"messages"`
	Truncated bool               `json:"truncated"`
	NextFrom  string             `json:"next_from,omitempty"`
}

// ChatSendCall is one send_message call in an orchestrator's transcript:
// the chat it sent to, the text, and when (RFC3339).
type ChatSendCall struct {
	Chat string `json:"chat"`
	Text string `json:"text"`
	At   string `json:"at"`
}

// ChatWindowResponse is the body of GET /chats/window: a chat's text
// messages and send_message calls between two times, oldest first.
// Truncated: there were more, and only the latest are here.
type ChatWindowResponse struct {
	Messages  []ChatMessage  `json:"messages"`
	Sends     []ChatSendCall `json:"sends"`
	Truncated bool           `json:"truncated,omitempty"`
}

// ChatReadResponse is the body of GET /chats/read.
type ChatReadResponse struct {
	Chat     Chat          `json:"chat"`
	Messages []ChatMessage `json:"messages"`
	// Terminal is the recent terminal output of a running pane, with
	// escape sequences removed. Empty for closed and sleeping chats.
	Terminal string `json:"terminal,omitempty"`
	// Summaries are the chat's newest summaries, newest first (at most 3).
	Summaries []ChatSummary `json:"summaries,omitempty"`
	// Question is the chat's open AskUserQuestion, when the orchestrator
	// may answer it (POST /chats/question/answer). Written by the chat.
	Question *ChatQuestion `json:"question,omitempty"`
}

// ChatQuestion is a chat's open AskUserQuestion. QuestionID changes with
// every new question; an answer names it, so an answer to an old one is
// refused.
type ChatQuestion struct {
	QuestionID string             `json:"question_id"`
	Questions  []ChatQuestionItem `json:"questions"`
}

// ChatQuestionItem is one question of it.
type ChatQuestionItem struct {
	Question    string               `json:"question"`
	Header      string               `json:"header"`
	MultiSelect bool                 `json:"multi_select"`
	Options     []ChatQuestionOption `json:"options"`
}

// ChatQuestionOption is one option of a question.
type ChatQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// ChatAnswerRequest is the body of POST /chats/question/answer: one answer
// per question, in order.
type ChatAnswerRequest struct {
	ChatID     string       `json:"chat_id"`
	QuestionID string       `json:"question_id"`
	Answers    []ChatAnswer `json:"answers"`
	// Orchestrator / OrchestratorMachine: who answers, for the log. Set by
	// the daemon or the bridge, never from what a model wrote.
	Orchestrator        string `json:"orchestrator,omitempty"`
	OrchestratorMachine string `json:"orchestrator_machine,omitempty"`
}

// ChatAnswer answers one question: options by label or number, or free
// text (single-select questions only).
type ChatAnswer struct {
	Options []string `json:"options,omitempty"`
	Other   string   `json:"other,omitempty"`
}

// ChatAnswerResponse carries the answers Claude Code recorded, keyed by
// question text.
type ChatAnswerResponse struct {
	Answers map[string]string `json:"answers"`
}

// ChatModelRequest is the body of POST /chats/model ("chat.model"): change
// the model and/or effort of an existing Claude chat. An empty field stays
// as it is. Anyway goes ahead although the restart ends something running
// or scheduled in the chat.
type ChatModelRequest struct {
	ChatID string `json:"chat_id"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Anyway bool   `json:"anyway,omitempty"`
}

// When a changed model or effort takes effect.
const (
	ChatModelApplied   = "applied"    // the chat was restarted with it
	ChatModelNextStart = "next_start" // the chat is asleep or closed
	ChatModelUnchanged = "unchanged"  // the chat had it already
)

// ChatModel is a model and effort as launch values; "" means Claude Code's
// own default.
type ChatModel struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// ChatModelResponse says what changed. Ready is false when the restarted
// chat had not finished starting when the daemon answered.
type ChatModelResponse struct {
	Status string    `json:"status"`
	Before ChatModel `json:"before"`
	After  ChatModel `json:"after"`
	Ready  bool      `json:"ready"`
}

// ChatSearchHit is one chat matching a search, with a snippet around the
// first match in its transcript (empty when only the name matched).
type ChatSearchHit struct {
	Chat        Chat   `json:"chat"`
	Snippet     string `json:"snippet"`
	MatchedName bool   `json:"matched_name,omitempty"`
	// Source is "summary" when the snippet comes from one of the chat's
	// summaries rather than its transcript.
	Source string `json:"source,omitempty"`
}

// ChatSummary is one stored summary of a chat. Times are RFC 3339.
type ChatSummary struct {
	At    string `json:"at"`
	Since string `json:"since,omitempty"`
	// Trigger is "report", "settle" or "now".
	Trigger string `json:"trigger"`
	// Outcome is "finished", "failed" or "".
	Outcome string `json:"outcome,omitempty"`
	// Kind is "summary", or "excerpt" when the summary could not be
	// written and the start and end of the last reply were kept instead.
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// ChatSummariesResponse is the body of GET /chats/summaries.
type ChatSummariesResponse struct {
	Summaries []ChatSummary `json:"summaries"`
	// Writing: a summary of the chat is being written now.
	Writing bool `json:"writing"`
}

// ChatSummarizeNowRequest is the body of POST /chats/summaries/now.
type ChatSummarizeNowRequest struct {
	ChatID string `json:"chat_id,omitempty"`
	// SessionID or PaneID name the chat instead of ChatID.
	SessionID string `json:"session_id,omitempty"`
	PaneID    string `json:"pane_id,omitempty"`
}

// ChatSummarizeNowResponse answers POST /chats/summaries/now.
type ChatSummarizeNowResponse struct {
	Started bool `json:"started"`
}

// ChatSearchResponse is the body of GET /chats/search.
type ChatSearchResponse struct {
	Hits      []ChatSearchHit `json:"hits"`
	Truncated bool            `json:"truncated,omitempty"`
}

// ChatReport is one "this chat needs the orchestrator's attention" entry:
// a turn finished or failed, or the chat is waiting on the user.
type ChatReport struct {
	Seq      uint64 `json:"seq"`
	ChatID   string `json:"chat_id"`
	Project  string `json:"project"`
	ChatName string `json:"chat_name"`
	Outcome  string `json:"outcome"` // "finished" | "needs you" | "failed" | "handed back" | "request" (#280)
	// Summary is what the chat did: its own summary of the turn
	// (SummaryKind "summary"), its last reply when the turn was short
	// ("reply"), an excerpt of its last reply when the summary could not
	// be written ("excerpt"), or, for "needs you", the pending tool or
	// question ("").
	Summary     string `json:"summary"`
	SummaryKind string `json:"summary_kind,omitempty"`
	At          string `json:"at"` // RFC3339
	// TurnAt is when the reported turn started (RFC3339), "" when unknown.
	TurnAt string `json:"turn_at,omitempty"`
	// Orchestrator is the id of the orchestrator that started the turn,
	// and OrchestratorMachine the machine whose daemon runs it; the report
	// is delivered to that orchestrator alone, by that daemon only. An
	// empty Orchestrator with a machine means that machine's first. A
	// report with no machine comes from an older daemon: the home daemon
	// gives it to its first orchestrator only when the first was the last
	// to send into that chat over the bridge, and drops it otherwise.
	Orchestrator        string `json:"orchestrator,omitempty"`
	OrchestratorMachine string `json:"orchestrator_machine,omitempty"`
}

// ChatReportsResponse is the body of GET /chats/reports. Epoch changes
// whenever the daemon restarts; a reader holding a different epoch must
// reset its cursor to 0.
type ChatReportsResponse struct {
	Epoch   string       `json:"epoch"`
	Reports []ChatReport `json:"reports"`
}

// OrchestratorOpenRequest is the optional body of POST /orchestrator/open:
// the terminal size to start the pane with, and the flags the app starts
// regular Claude panes with. The flags are used only when the
// orchestrator's settings say so, and only when the pane is started.
type OrchestratorOpenRequest struct {
	Cols      int      `json:"cols,omitempty"`
	Rows      int      `json:"rows,omitempty"`
	ExtraArgs []string `json:"extra_args,omitempty"`
	// Orchestrator is the id of the orchestrator to open; empty means the
	// first.
	Orchestrator string `json:"orchestrator,omitempty"`
}

// OrchestratorTarget is the optional body of POST /orchestrator/reset and
// /orchestrator/restart. Empty: reset the first orchestrator; restart
// every one.
type OrchestratorTarget struct {
	Orchestrator string `json:"orchestrator,omitempty"`
}

// OrchestratorInfo is one orchestrator in GET /orchestrator/list.
type OrchestratorInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// First is the orchestrator every daemon has; it cannot be removed.
	First bool `json:"first"`
	// Closed: the user closed it. It keeps its conversation and
	// permissions and is not started until POST /orchestrator/{id}/reopen.
	Closed bool `json:"closed,omitempty"`
	// Hidden: the user hid its tab; it keeps running and is started like
	// any open one (#283).
	Hidden bool `json:"hidden,omitempty"`
	// PaneID is its running pane, "" while it has none.
	PaneID    string    `json:"pane_id,omitempty"`
	Stoplight Stoplight `json:"stoplight"`
	// LastStartError describes its last failed start; empty when that
	// went well.
	LastStartError string `json:"last_start_error,omitempty"`
}

// OrchestratorList is the response of GET /orchestrator/list.
type OrchestratorList struct {
	Orchestrators []OrchestratorInfo `json:"orchestrators"`
}

// OrchestratorFront is the response of GET /orchestrator/front: the
// orchestrator whose tab the user last switched to in an app, and when
// (#283). Kept in memory only.
type OrchestratorFront struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	IsMain bool   `json:"is_main"`
	// Since is when it came in front, RFC 3339 in UTC.
	Since string `json:"since"`
}

// OrchestratorCreateRequest is the body of POST /orchestrator/create: a
// name as in OrchestratorNameRequest, and optional notes (at most 8000
// characters) that become its own notes file, notes/<id>.md (#283).
type OrchestratorCreateRequest struct {
	Name  string `json:"name"`
	Notes string `json:"notes,omitempty"`
}

// OrchestratorNameRequest is the body of PATCH /orchestrator/{id}: 1 to
// 40 characters, no control characters.
type OrchestratorNameRequest struct {
	Name string `json:"name"`
}

// OrchestratorPermissions are what one orchestrator may do with the Reck
// tools: GET and PUT /orchestrator/{id}/permissions, stored in its entry
// of orchestrators.json. A field missing from a stored entry or a PUT
// keeps its default, and the defaults allow everything (the behaviour
// from before there were permissions). They bind the Reck tools only:
// the orchestrator's own shell is not sandboxed.
type OrchestratorPermissions struct {
	Projects OrchestratorProjectScope `json:"projects"`
	Actions  OrchestratorActions      `json:"actions"`
	// Reports: the orchestrator receives the reports of the chats it
	// started.
	Reports bool                    `json:"reports"`
	Launch  OrchestratorLaunchPrefs `json:"launch"`
	// ExtraInstructions are added to the shared role prompt for this
	// orchestrator only, from its next start.
	ExtraInstructions string `json:"extra_instructions"`
	// Inbox is reserved for the Reck inbox; it does nothing yet.
	Inbox bool `json:"inbox"`
	// Panel is which chats its side panel in the Orchestrate view shows:
	// "all" (every awake chat, plus its own), "own" (only the chats it
	// opened, resumed, placed, showed or sent into), or "" for the
	// default: all for the first orchestrator, own for every other (#283).
	Panel string `json:"panel"`
}

// OrchestratorProjectScope is Mode "all", or "list": only the projects
// in List.
type OrchestratorProjectScope struct {
	Mode string                `json:"mode"`
	List []OrchestratorProject `json:"list"`
}

// OrchestratorProject is one allowed project: Machine "station" (the home
// station), "station:<name>" (an extra one) or "mac" (the satellite's own
// machine) and the project's id there.
type OrchestratorProject struct {
	Machine   string `json:"machine"`
	ProjectID string `json:"project_id"`
}

// OrchestratorActions are the groups of Reck tools an orchestrator may
// call. read: list_projects, list_chats, search_chats, read_chat. send:
// send_message. open: open_chat, resume_chat, unarchive_project. close:
// close_chat. place: place_chat, remove_chat, show_chat.
type OrchestratorActions struct {
	Read  bool `json:"read"`
	Send  bool `json:"send"`
	Open  bool `json:"open"`
	Close bool `json:"close"`
	Place bool `json:"place"`
}

// OrchestratorLaunchPrefs override the shared launch flags for one
// orchestrator, from its next start. An empty Model or Effort leaves the
// shared flags in charge. RemoteControl is "inherit", "on" or "off".
type OrchestratorLaunchPrefs struct {
	Model         string `json:"model"`
	Effort        string `json:"effort"`
	RemoteControl string `json:"remote_control"`
}

// OrchestratorSettingsUpdate is the body of PUT /orchestrator/settings.
// An empty prompt means the built-in one.
type OrchestratorSettingsUpdate struct {
	UsePaneDefaults bool     `json:"use_pane_defaults"`
	ExtraArgs       []string `json:"extra_args"`
	Prompt          string   `json:"prompt"`
	// Summaries, when present, replaces the summaries and reports group.
	Summaries *SummariesSettings `json:"summaries,omitempty"`
	// ChatStart, when present, replaces the start configuration; absent
	// keeps it (an older app does not send it).
	ChatStart *ChatStartSettings `json:"chat_start,omitempty"`
}

// SummariesSettings are the limits of chat summaries and reports (see
// docs/concepts/summaries.md). Every number has a range, given in
// OrchestratorSettings.SummariesRanges.
type SummariesSettings struct {
	Enabled            bool `json:"enabled"`
	ReportQuietSeconds int  `json:"report_quiet_seconds"`
	SettleQuietMinutes int  `json:"settle_quiet_minutes"`
	SettleCapMinutes   int  `json:"settle_cap_minutes"`
	RealToolCalls      int  `json:"real_tool_calls"`
	RealFileEdit       bool `json:"real_file_edit"`
	RealReplyChars     int  `json:"real_reply_chars"`
	ForkTimeoutSeconds int  `json:"fork_timeout_seconds"`
	MaxForks           int  `json:"max_forks"`
	SummaryWords       int  `json:"summary_words"`
}

// SettingRange is the accepted range of a numeric setting.
type SettingRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// OrchestratorSettings is the response of GET and PUT
// /orchestrator/settings: the stored settings, the built-in prompt (for
// "Reset to default"), the last start failure and the path of the orchestrator's notes file on
// the daemon's machine.
type OrchestratorSettings struct {
	UsePaneDefaults bool     `json:"use_pane_defaults"`
	ExtraArgs       []string `json:"extra_args"`
	Prompt          string   `json:"prompt"`
	DefaultPrompt   string   `json:"default_prompt"`
	NotesPath       string   `json:"notes_path"`
	// LastStartError describes the orchestrator's last failed start
	// (it exited right after starting); empty when that went well.
	LastStartError string `json:"last_start_error,omitempty"`
	// Summaries is the summaries and reports group; absent when this
	// daemon does not write summaries.
	Summaries       *SummariesSettings      `json:"summaries,omitempty"`
	SummariesRanges map[string]SettingRange `json:"summaries_ranges,omitempty"`
	// ChatStart is how the chats the orchestrators open start. Absent
	// from an older daemon.
	ChatStart *ChatStartSettings `json:"chat_start,omitempty"`
}

// OrchestratorOpenResponse names the orchestrator pane. The satellite
// attaches to it like any pane of ProjectID.
type OrchestratorOpenResponse struct {
	ProjectID string `json:"project_id"`
	PaneID    string `json:"pane_id"`
	// Orchestrator is the id of the orchestrator the pane is.
	Orchestrator string `json:"orchestrator"`
}

// Messages on the orchestrator channel, GET /ws/orchestrator. Every
// message is a JSON object discriminated by "type".

// OrchViewMessage (daemon → satellite, type "view") is the whole state of
// the Orchestrate view: sent on connect and whenever it changes.
type OrchViewMessage struct {
	Type string `json:"type"`
	// Machine is the daemon's own machine id.
	Machine string `json:"machine"`
	// PaneID is the orchestrator pane, "" while none is running.
	PaneID    string    `json:"pane_id,omitempty"`
	Stoplight Stoplight `json:"stoplight"`
	// Placed are the chat ids the orchestrator put in the view.
	Placed []string `json:"placed"`
	// Show is the latest "show this chat" request. A satellite acts on it
	// only when Seq is higher than the last one it saw on this
	// connection; the first message of a connection sets that baseline.
	Show *OrchShow `json:"show,omitempty"`
	// Orchestrators is every orchestrator's own view, the first one
	// first. The fields above repeat the first one's.
	Orchestrators []OrchViewEntry `json:"orchestrators,omitempty"`
}

// OrchViewEntry is one orchestrator's part of the Orchestrate view: its
// pane, and the chats it placed and asked to show. Show sequence numbers
// count per orchestrator.
type OrchViewEntry struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	First bool   `json:"first"`
	// Closed: the user closed it; it has no tab until opened again.
	Closed bool `json:"closed,omitempty"`
	// Hidden: the user hid its tab; it keeps running (#283).
	Hidden    bool      `json:"hidden,omitempty"`
	PaneID    string    `json:"pane_id,omitempty"`
	Stoplight Stoplight `json:"stoplight"`
	Placed    []string  `json:"placed"`
	Show      *OrchShow `json:"show,omitempty"`
	// OwnChatsOnly: its side panel shows only Placed, not every awake
	// chat (its Panel setting, resolved).
	OwnChatsOnly bool `json:"own_chats_only,omitempty"`
}

// OrchShow asks satellites to bring one chat in front of the user.
type OrchShow struct {
	ChatID string `json:"chat_id"`
	Seq    uint64 `json:"seq"`
}

// OrchHello (satellite → daemon, type "hello") names the satellite's own
// local daemon, "" when it has none. It makes that machine reachable
// through this satellite.
type OrchHello struct {
	Type    string `json:"type"`
	Machine string `json:"machine"`
}

// OrchBridgeRequest (daemon → satellite, type "bridge_request") asks the
// satellite to run one operation against its local daemon.
type OrchBridgeRequest struct {
	Type string          `json:"type"`
	ID   string          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args,omitempty"`
}

// OrchBridgeResponse (satellite → daemon, type "bridge_response").
type OrchBridgeResponse struct {
	Type   string          `json:"type"`
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// OrchReports (satellite → daemon, type "reports") relays chat reports
// from the satellite's local daemon.
type OrchReports struct {
	Type    string       `json:"type"`
	Reports []ChatReport `json:"reports"`
}

// OrchViewRemoveRequest is the body of POST /orchestrator/view/remove.
type OrchViewRemoveRequest struct {
	ChatID string `json:"chat_id"`
	// Orchestrator is whose view; empty means the first's.
	Orchestrator string `json:"orchestrator,omitempty"`
}

// ChatSendRequest is the body of POST /chats/send and the argument of the
// bridge operation "pane.input".
type ChatSendRequest struct {
	ChatID string `json:"chat_id"`
	Text   string `json:"text"`
	// Orchestrator, on the bridge's pane.input, is the id of the
	// orchestrator sending, so this machine reports the turn back to it.
	Orchestrator string `json:"orchestrator,omitempty"`
	// OrchestratorMachine is the machine whose daemon runs that
	// orchestrator; its report is delivered there only.
	OrchestratorMachine string `json:"orchestrator_machine,omitempty"`
}

// ChatSendResponse: Queued is true when the chat was mid-turn, so the
// message reaches it at its next pause.
type ChatSendResponse struct {
	Queued bool `json:"queued"`
}

// InboxSenderRequest is the body of POST /inboxes/senders: a sender key
// made by the user (no orchestrator owns it). Inboxes are named inboxes;
// AnyChat lets the key post to every chat's personal inbox.
type InboxSenderRequest struct {
	Label   string   `json:"label"`
	Inboxes []string `json:"inboxes,omitempty"`
	AnyChat bool     `json:"any_chat,omitempty"`
}

// InboxSenderCreated answers POST /inboxes/senders. Key is shown this
// once; the daemon keeps only its hash.
type InboxSenderCreated struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Scopes []string `json:"scopes"`
	Key    string   `json:"key"`
}

// InboxSenderRevokeRequest is the body of POST /inboxes/senders/revoke.
type InboxSenderRevokeRequest struct {
	ID string `json:"id"`
}

// ChatOpenRequest is the body of POST /chats/open ("pane.create"): start a
// new Claude chat in a project, launched like the project's last one.
type ChatOpenRequest struct {
	ProjectID string `json:"project_id"`
	// Name is the chat's title, as /rename would set it. Optional; the
	// daemon cleans it and falls back to its "<project>/<id>" seed.
	Name string `json:"name,omitempty"`
	// Start is how the chat starts; nil keeps the project's last launch
	// flags (and so Claude Code's saved default model).
	Start *ChatStart `json:"start,omitempty"`
}

// ChatStart is how a new chat starts. An empty field leaves that part to
// the next layer (project, then default, then the launch flags).
type ChatStart struct {
	Model         string `json:"model,omitempty"`          // e.g. "opus"
	Effort        string `json:"effort,omitempty"`         // low | medium | high | xhigh | max
	RemoteControl string `json:"remote_control,omitempty"` // "on" | "off"
}

// ChatStartSettings is the start configuration for chats the
// orchestrator opens: a default and per-project overrides by project id.
type ChatStartSettings struct {
	Default  ChatStart            `json:"default"`
	Projects map[string]ChatStart `json:"projects"`
}

// ChatResumeRequest is the body of POST /chats/resume ("pane.resume").
type ChatResumeRequest struct {
	ChatID string `json:"chat_id"`
}

// Bridge operations: what the home daemon may ask a satellite to run on
// its local daemon. The list is closed; a satellite refuses anything else.
const (
	OrchOpChatsList        = "chats.list"        // OrchChatsListArgs → ChatsListResponse
	OrchOpChatsSearch      = "chats.search"      // OrchChatsSearchArgs → ChatSearchResponse
	OrchOpChatsRead        = "chats.read"        // OrchChatsReadArgs → ChatReadResponse
	OrchOpProjectsList     = "projects.list"     // {} → ProjectsListResponse
	OrchOpPaneCreate       = "pane.create"       // ChatOpenRequest → CreatePaneResponse
	OrchOpPaneResume       = "pane.resume"       // ChatResumeRequest → CreatePaneResponse
	OrchOpPaneClose        = "pane.close"        // OrchPaneCloseArgs → {}
	OrchOpPaneInput        = "pane.input"        // ChatSendRequest → ChatSendResponse
	OrchOpProjectUnarchive = "project.unarchive" // OrchProjectArgs → {}
	OrchOpQuestionAnswer   = "question.answer"   // ChatAnswerRequest → ChatAnswerResponse
	OrchOpChatModel        = "chat.model"        // ChatModelRequest → ChatModelResponse
)

type OrchChatsListArgs struct {
	ProjectID string      `json:"project_id,omitempty"`
	States    []ChatState `json:"states,omitempty"`
	AwakeOnly bool        `json:"awake_only,omitempty"`
}

type OrchChatsSearchArgs struct {
	Q     string `json:"q"`
	Limit int    `json:"limit"`
	// Projects narrows the search to these projects; absent is every one.
	Projects []string `json:"projects,omitempty"`
}

type OrchChatsReadArgs struct {
	ChatID   string `json:"chat_id"`
	Messages int    `json:"messages"`
}

type OrchPaneCloseArgs struct {
	ProjectID string `json:"project_id"`
	PaneID    string `json:"pane_id"`
}

type OrchProjectArgs struct {
	ProjectID string `json:"project_id"`
}

// InboxPostRequest is the body a sender posts to POST /inbox/{name} (a
// named inbox) or POST /inbox/@<session id> (one chat's personal inbox).
// See docs/reference/inbox.md.
type InboxPostRequest struct {
	From  string `json:"from"`           // the sender's label, e.g. "cyborg-hub"
	Title string `json:"title"`          // one line
	Body  string `json:"body,omitempty"` // up to 32 KiB
	URL   string `json:"url,omitempty"`  // http(s) link to the thing it is about
	// Ref is the sender's id for the event (e.g. "issue:42:assigned"). The
	// same ref within 24 h is a duplicate: answered 200 with the first id.
	Ref string `json:"ref,omitempty"`
}

// InboxPostResponse answers an accepted post (202) or a duplicate (200).
type InboxPostResponse struct {
	ID        string `json:"id"` // "inb-17"
	Duplicate bool   `json:"duplicate,omitempty"`
}

// InboxNotice is one notice for a chat's Reck channel: the text Claude
// reads and the fields shown as attributes of its <channel> tag.
type InboxNotice struct {
	Content string            `json:"content"`
	Meta    map[string]string `json:"meta,omitempty"`
}

// InboxWaitResponse answers POST /panes/{id}/inbox/wait: the notices for
// the pane's chat, empty when none came within the poll.
type InboxWaitResponse struct {
	Notices []InboxNotice `json:"notices"`
}

// InboxMessage is one inbox message as a chat reads it.
type InboxMessage struct {
	ID         string `json:"id"`
	Inbox      string `json:"inbox"` // a name, "direct" or "report"
	From       string `json:"from"`
	Title      string `json:"title"`
	Body       string `json:"body,omitempty"`
	URL        string `json:"url,omitempty"`
	SenderChat string `json:"sender_chat,omitempty"`
	Status     string `json:"status,omitempty"`
	At         string `json:"at"` // RFC3339
	// TurnAt is, for a report, when its turn started (RFC3339).
	TurnAt string `json:"turn_at,omitempty"`
}

// InboxSubscriber is one chat that gets an inbox, as the Inbox view
// shows it. ReadUpTo is the newest message it has read there ("" for
// none) and Permission what it may do with inbox messages.
type InboxSubscriber struct {
	ChatID     string `json:"chat_id"`
	Name       string `json:"name"` // "project / chat"; "" when the chat is gone
	ReadUpTo   string `json:"read_up_to"`
	Unread     int    `json:"unread"`
	Permission string `json:"permission"` // "ask" | "act"
}

// InboxInfo is one inbox in GET /inboxes: a named inbox, or a chat's
// personal inbox ("@<chat id>", Personal) once it has received something.
// Owner is the orchestrator that owns it, "" for none.
type InboxInfo struct {
	Name        string            `json:"name"`
	Personal    bool              `json:"personal"`
	Paused      bool              `json:"paused"`
	Owner       string            `json:"owner"`
	Subscribers []InboxSubscriber `json:"subscribers"`
	Messages    int               `json:"messages"`
	Last        *InboxMessage     `json:"last,omitempty"`
	// WaitSeconds: how long a chat waits after a message here before it
	// is told; nil for the default. Named inboxes only: in a personal
	// inbox the wait is the posting key's (InboxSenderInfo).
	WaitSeconds *int `json:"wait_seconds,omitempty"`
}

// InboxSenderInfo is one sender key in GET /inboxes (never the key).
// WaitSeconds is the wait for what it posts to chats' own inboxes.
type InboxSenderInfo struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Scopes      []string `json:"scopes"`
	Owner       string   `json:"owner"`
	WaitSeconds *int     `json:"wait_seconds,omitempty"`
}

// InboxesResponse answers GET /inboxes: named inboxes by name, then
// personal ones, the sender keys, and the wait used when none is set.
type InboxesResponse struct {
	Inboxes            []InboxInfo       `json:"inboxes"`
	Senders            []InboxSenderInfo `json:"senders"`
	DefaultWaitSeconds int               `json:"default_wait_seconds"`
}

// InboxWaitRequest is the body of POST /inboxes/wait: the wait of one
// named inbox or one sender key (exactly one of the two), in seconds
// from 1 to 300, or 0 for the default.
type InboxWaitRequest struct {
	Inbox   string `json:"inbox,omitempty"`
	Sender  string `json:"sender,omitempty"`
	Seconds int    `json:"seconds"`
}

// InboxLogEntry is one message with the subscribers that have and have
// not read it.
type InboxLogEntry struct {
	Message  InboxMessage `json:"message"`
	ReadBy   []string     `json:"read_by"`
	UnreadBy []string     `json:"unread_by"`
}

// InboxMessagesResponse answers GET /inboxes/messages?inbox=&limit=,
// newest first.
type InboxMessagesResponse struct {
	Entries []InboxLogEntry `json:"entries"`
}

// InboxSubscribeRequest is the body of POST /inboxes/subscribe and
// /inboxes/unsubscribe.
type InboxSubscribeRequest struct {
	Inbox  string `json:"inbox"`
	ChatID string `json:"chat_id"`
}

// InboxPermissionRequest is the body of POST /inboxes/permission.
type InboxPermissionRequest struct {
	ChatID string `json:"chat_id"`
	Mode   string `json:"mode"` // "ask" | "act"
}

// InboxReadResponse answers POST /panes/{id}/inbox/read: the chat's unread
// messages, oldest first, now marked read, and what the chat may do with
// them ("ask" or "act").
type InboxReadResponse struct {
	Messages   []InboxMessage `json:"messages"`
	Permission string         `json:"permission"`
}

// InboxRequestRequest is the body of POST /panes/{id}/inbox/request: a
// chat's request for its orchestrator (the tell_orchestrator tool, #280).
type InboxRequestRequest struct {
	Text string `json:"text"`
}

// InboxRequestResponse says what became of a request: Delivered, and in
// Result a sentence for the chat (where it went, or why it did not).
type InboxRequestResponse struct {
	Delivered bool   `json:"delivered"`
	Result    string `json:"result"`
}

// ContinueResponse answers POST /projects/:id/panes/:pane_id/continue.
// Queued: the chat was mid-turn again and queued the prompt itself.
type ContinueResponse struct {
	Queued bool `json:"queued"`
}
