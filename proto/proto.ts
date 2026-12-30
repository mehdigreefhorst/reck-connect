// Wire protocol types. Keep in sync with proto.go and proto.md.

export type Stoplight = "gray" | "green" | "orange" | "red";
export type PaneKind = "claude" | "shell" | "codex";
export type PaneState = "running" | "hibernated" | "exited";
export type AgentState = "" | "working" | "idle" | "attention";

// Higher = more severe. For project-level aggregation (red > orange > green > gray).
export function stoplightSeverity(s: Stoplight): number {
  switch (s) {
    case "red":
      return 3;
    case "orange":
      return 2;
    case "green":
      return 1;
    default:
      return 0;
  }
}

// --- WebSocket: Client → Server ---

export interface InputMessage {
  type: "input";
  data: string; // base64
}

export interface ResizeMessage {
  type: "resize";
  cols: number;
  rows: number;
}

export type ClientMessage = InputMessage | ResizeMessage;

// --- WebSocket: Server → Client ---

export interface HelloMessage {
  type: "hello";
  replay: string; // base64 (may be "")
  cols: number;
  rows: number;
  stoplight: Stoplight;
}

export interface OutputMessage {
  type: "output";
  data: string; // base64
}

export interface StatusMessage {
  type: "status";
  stoplight: Stoplight;
}

export interface ExitMessage {
  type: "exit";
  code: number;
}

export interface ErrorMessage {
  type: "error";
  msg: string;
}

export type ServerMessage =
  | HelloMessage
  | OutputMessage
  | StatusMessage
  | ExitMessage
  | ErrorMessage;

// --- HTTP response bodies ---

export interface HealthResponse {
  status: string;
  version: string;
  uptime_sec: number;
  /** True when the station resolved a codex binary at startup; gates the
   *  "Codex" new-pane button. Absent on older daemons ⇒ treat as false. */
  codex_available?: boolean;
  /** Names this daemon in chat ids: "station" or "local:<id>". Absent on older daemons. */
  machine?: string;
  /** Pane holders (chats that survive a daemon restart). Absent on older daemons. */
  pane_holders?: PaneHolderStatus;
}

export interface PaneHolderIssue {
  pane_id: string;
  holder_version?: string;
  proto_major: number;
  proto_minor: number;
  reason: string;
}

export interface PaneHolderStatus {
  enabled: boolean;
  degraded?: boolean;
  degraded_reason?: string;
  scoped: boolean;
  scope_note?: string;
  count: number;
  versions?: Record<string, number>;
  reattached: number;
  incompatible?: PaneHolderIssue[];
  unreachable?: PaneHolderIssue[];
  spool: { applied: number; stale: number; invalid: number; usage_dropped: number };
  /** The holder build new and woken chats start on. */
  current?: string;
  /** Claude chats still on another build, waiting to be moved over. */
  pending_upgrade?: number;
  /** Chats moved to `current` since the daemon started. */
  upgraded?: number;
  upgrade_failed?: number;
  /** Why no chat is moved now (a wake could not start the new build). */
  upgrades_paused?: string;
}

export interface Project {
  id: string;
  name: string;
  cwd: string;
  stoplight: Stoplight;
  pane_count: number;
  /**
   * Per-pane effective stoplights, ordered by pane creation (same order
   * as ProjectDetail.panes). an earlier release: lets the rail indicator dots
   * show each pane's state instead of all sharing the project aggregate.
   *
   * Optional on the wire so a renderer talking to a Older daemon
   * (which omits the field entirely) treats `undefined` as "fall back to
   * broadcasting `stoplight` across `pane_count` dots" — the Older
   * behaviour.
   */
  pane_stoplights?: Stoplight[];
  /**
   * Pane IDs aligned one-for-one with `pane_stoplights` (same creation
   * order). an earlier release — lets the renderer reorder the rail dots by
   * layout position instead of creation order, which it can only do if
   * it knows which paneId each stoplight slot corresponds to.
   *
   * Optional on the wire so a renderer talking to a Older daemon
   * (which omits the field entirely) treats `undefined` as "no reorder
   * info available — render in `pane_stoplights` order". phase-post-rollout
   * daemons always emit the field (as `[]` for zero-pane projects).
   */
  pane_ids?: string[];
  /**
   * True when the project is archived (asleep): its panes are killed to free
   * RAM, its saved layout is frozen, and it renders in the rail's Archive
   * section until restored. Optional on the wire — a daemon predating this
   * feature omits the field entirely; the renderer treats `undefined` as
   * "not archived" (same wire-compat convention as `available`).
   */
  archived?: boolean;
  /**
   * User-given override. Empty/absent means no override — render `name`.
   * Persisted in projects.toml; shared across every client.
   */
  display_name?: string;
  /**
   * True when the project's cwd was reachable on the daemon host at the
   * most recent config.Load (hybrid mode rev 3.1, phase 7). False means
   * the project entry exists in projects.toml but the directory is
   * missing — the rail can render a "stale" indicator instead of
   * silently dropping the row.
   *
   * Optional on the wire so a renderer talking to a pre-phase-7 daemon
   * (which omits the field entirely) treats `undefined` as
   * available=true — that matches the pre-phase-7 behaviour where any
   * project the daemon reported was, by definition, present on disk.
   * Phase-7+ daemons always emit the field as a real boolean.
   */
  available?: boolean;
}

/**
 * Optional per-pane features the daemon is willing to serve. Renderers
 * branch on these to pick between equivalent code paths (e.g.
 * clipboard-image vs uploads).
 *
 * `clipboard_image`: true only when the pane is a Claude pane AND the
 * daemon is on darwin (the only platform with the in-process
 * NSPasteboard write path). Shell panes always report false because
 * writing 0x16 (Ctrl+V) into a shell would do something surprising.
 *
 * Wire shape unchanged from the phase 2 introduction; issue
 * An earlier release: phase 2 retired the per-user reck-clipboard sidecar that
 * previously gated this capability.
 */
export interface PaneCapabilities {
  clipboard_image: boolean;
}

export interface Pane {
  id: string;
  kind: PaneKind;
  state: PaneState;
  stoplight: Stoplight;
  pid?: number;
  exit_code?: number;
  /** Claude-only: the UUID passed as --session-id (or --resume). */
  session_id?: string;
  session_name?: string;
  /**
   * Optional per-pane capability flags. Phase-2-of-issue-96+ daemons
   * always emit this object; older daemons omit it. Treat
   * `capabilities === undefined` as "all caps off" (the Older-phase-2
   * behaviour where every paste went through /uploads).
   */
  capabilities?: PaneCapabilities;
  /**
   * User-given override. Empty/absent means no override — render the
   * kind-based default ("Claude" / "Shell"). Persisted keyed by the
   * pane's identity: session_id for Claude, slot_id for shell.
   */
  display_name?: string;
  /**
   * True when the user has opted this Claude pane out of idle
   * hibernation. Absent when false.
   */
  keep_awake?: boolean;
  /**
   * Claude-only: the last time this pane was put to sleep and why. Kept
   * after it wakes (`woke_at` is then set). Absent when none was recorded.
   */
  last_sleep?: SleepRecord;
  /**
   * Daemon-derived fallback label for Claude panes without a user-set
   * `display_name` . Populated from the latest `custom-title`
   * record in the session's JSONL transcript under
   * `~/.claude/projects/`. Empty when `display_name` is set (daemon
   * skips the read — `display_name` wins), when the JSONL has no title
   * yet, or for shell panes.
   *
   * Client precedence chain:
   *   display_name → auto_name → kind-based default ("Claude" / "Shell")
   *
   * Additive on the wire: old clients simply ignore it and keep the
   * Older behaviour of showing the kind default.
   */
  auto_name?: string;
  /**
   * Shell-only: stable identifier for this shell pane (Scope B).
   * Regenerated on initial spawn, preserved on restore. Empty for Claude
   * panes (they use session_id instead).
   */
  slot_id?: string;
  /**
   * Minimal live token/quota glance for a small rail badge (e.g.
   * "ctx 43% · 5h 61%"). Absent until the pane's Claude statusline has
   * reported at least once, and always absent for non-Claude panes. The
   * full history lives in the daemon's usage SQLite store; this is only
   * the latest value. Additive on the wire — old clients ignore it.
   */
  usage?: PaneUsage;
  /**
   * The Claude artifacts this chat published, newest first, for the chip
   * strip at the bottom of the pane. Absent when there are none, and for
   * non-Claude panes. Additive on the wire.
   */
  artifacts?: PaneArtifact[];
  /**
   * True when this pane resumed a chat (Claude or Codex) that was cut off
   * mid-turn (a reboot, a restart without pane holders, a holder crash)
   * and nobody has answered yet. Show a one-click Continue:
   * `POST /projects/:id/panes/:pane_id/continue` sends the continue
   * prompt, `DELETE` on the same path drops the offer. Typing into the
   * pane drops it too. Nothing is sent without the click. Absent when
   * false; additive on the wire.
   */
  continue_offered?: boolean;
}

/** Answer of `POST /projects/:id/panes/:pane_id/continue`. */
export interface ContinueResponse {
  /** The chat was mid-turn again and queued the prompt itself. */
  queued: boolean;
}

/** One Claude artifact a chat published (see `Pane.artifacts`). */
export interface PaneArtifact {
  /** The artifact's page: always `https://claude.ai/artifact/<id>`. */
  url: string;
  title: string;
  /** The artifact's server-assigned id, when the publish gave one. */
  slug?: string;
  /** RFC 3339. */
  updated_at: string;
}

/** One chip on an orchestrator's strip (GET /orchestrator/artifacts). */
export interface OrchArtifact extends PaneArtifact {
  /** The chats holding it, the newest publisher first. */
  sources: OrchArtifactSource[];
}

export interface OrchArtifactSource {
  chat_id: string;
  /** RFC 3339. */
  updated_at: string;
}

export interface OrchArtifactsResponse {
  artifacts: OrchArtifact[];
}

/** Body of PUT /orchestrator/panel: the chats the app's panel shows. */
export interface OrchPanelRequest {
  /** Whose panel; empty means the first's. */
  orchestrator?: string;
  chat_ids: string[];
}

/** Body of GET and PUT /settings/artifacts. */
export interface ArtifactSettings {
  /** How many artifacts one chat keeps on its strip; the oldest drops off. */
  max_per_chat: number;
  /** How many artifacts an orchestrator's strip shows, of the chats in its view. */
  max_per_orchestrator: number;
}

/** Body of PUT /settings/artifacts: a field left out keeps its value. */
export interface ArtifactSettingsUpdate {
  max_per_chat?: number;
  max_per_orchestrator?: number;
}

/** Names one artifact of a chat: its URL, its slug, or its URL's id. */
export interface ArtifactRef {
  artifact: string;
}

/** A chat's artifacts after a change, newest first. */
export interface ArtifactsResponse {
  artifacts: PaneArtifact[];
  removed?: boolean;
}

/**
 * Live usage glance for a pane. context_pct is per-session; the 5h/weekly
 * quota is account-level (Max only, after the first response) and shared
 * across panes. All fields optional.
 */
/** Why the daemon put a Claude chat to sleep. Mirrors proto.SleepReason. */
export type SleepReason =
  | "memory_floor"
  | "memory_budget"
  | "restart_legacy"
  | "restart_low_memory"
  | "user"
  | "holder_upgrade"
  | "other";

/**
 * The last time a chat was put to sleep, why, and the numbers the daemon
 * decided on (MiB; absent = not known or not relevant). Mirrors
 * proto.SleepRecord.
 */
export interface SleepRecord {
  /** RFC3339 */
  slept_at: string;
  reason: SleepReason;
  available_mb?: number;
  total_mb?: number;
  floor_percent?: number;
  budget_mb?: number;
  chats_mb?: number;
  pane_rss_mb?: number;
  need_mb?: number;
  /** A limit was crossed only once need_mb (a starting or waking chat)
   *  was counted. */
  making_room?: boolean;
  /** Free memory was above the floor but below target_percent, the
   *  floor + 5 the daemon frees up to after a crossing. */
  reclaiming?: boolean;
  /** The free-memory share being freed up to (memory_floor only). */
  target_percent?: number;
  idle_seconds?: number;
  /** RFC3339; set once the chat was woken after this sleep. */
  woke_at?: string;
}

export interface PaneUsage {
  context_pct?: number;
  five_hour_pct?: number;
  seven_day_pct?: number;
}

export interface ProjectDetail {
  id: string;
  name: string;
  cwd: string;
  panes: Pane[];
  display_name?: string;
}

/**
 * Body for POST /projects/:id/rename and
 * POST /projects/:id/panes/:pane_id/rename. An empty `display_name`
 * clears the override (restore canonical name / kind-based default).
 */
export interface RenameRequest {
  display_name: string;
}

/**
 * Body (and echoed response) for
 * POST /projects/:id/panes/:pane_id/keep-awake. Claude panes only.
 */
export interface KeepAwakeRequest {
  keep_awake: boolean;
}

/**
 * Body of GET /settings/hibernation (and of the PUT response). While
 * `enabled`, idle chats sleep (longest idle first) when available memory
 * drops below `floor_percent` of the total, or when chats together use
 * more than `budget_mb` (0 = no budget). `available` is false only for a
 * daemon built without hibernation. `after_seconds` is the window in
 * which a chat that never sleeps counts as recently active.
 */
export interface HibernationSettings {
  enabled: boolean;
  available: boolean;
  after_seconds: number;
  floor_percent: number;
  budget_mb: number;
}

/**
 * Body of PUT /settings/hibernation. Absent fields keep their value.
 * `floor_percent` 10 to 60; `budget_mb` 0 (no budget) or 512 to 65536.
 * One invalid field rejects the whole request (400).
 */
export interface HibernationSettingsUpdate {
  enabled?: boolean;
  floor_percent?: number;
  budget_mb?: number;
}

/**
 * Body of GET /settings/holder-upgrade (and of the PUT response). While
 * `enabled`, the daemon moves idle Claude chats from an older pane-holder
 * build to the current one by putting each to sleep and waking it at once:
 * one at a time, at most one every `gap_minutes`, only after `idle_minutes`
 * idle (an orchestrator: `orchestrator_idle_minutes`, 0 = never) and only
 * with nothing running but Claude and its MCP servers. `available` is
 * false where chats don't run in pane holders (`note` says why).
 */
export interface HolderUpgradeSettings {
  available: boolean;
  note?: string;
  /** Why upgrades are paused (a wake could not start the new build). */
  paused?: string;
  enabled: boolean;
  idle_minutes: number;
  orchestrator_idle_minutes: number;
  gap_minutes: number;
}

/**
 * Body of PUT /settings/holder-upgrade. Absent fields keep their value.
 * `idle_minutes` 5 to 1440; `orchestrator_idle_minutes` 0 (never) or 30 to
 * 10080; `gap_minutes` 1 to 240. One invalid field rejects the request (400).
 */
export interface HolderUpgradeSettingsUpdate {
  enabled?: boolean;
  idle_minutes?: number;
  orchestrator_idle_minutes?: number;
  gap_minutes?: number;
}

export interface ProjectsListResponse {
  projects: Project[];
}

export interface CreatePaneRequest {
  kind: PaneKind;
  /** Optional — when set with kind="claude", spawns `claude --resume <uuid>`. */
  resume_session_id?: string;
  /**
   * Optional — when set with kind="shell", respawns a shell pane under a
   * previously recorded slot id, reusing the argv and cwd captured at
   * the original create (Scope B).
   */
  restore_slot_id?: string;
  /**
   * Optional. When non-empty, appended to the argv of a Claude pane at
   * spawn time. Pre-split client-side (no shell quoting). Silently
   * ignored for shell panes. Subject to a narrow daemon-side allowlist.
   */
  extra_args?: string[];
  /**
   * Optional. Satellite-stored "Reck Connect prompt" — app-wide text the
   * user configures in Satellite Settings, sent on every CreatePane
   * request and composed as a middle layer between the daemon-emitted
   * baseline and the per-project preamble (joined by the same separator).
   * Silently ignored for non-Claude panes. Subject to the same 16 KiB
   * combined cap as the other preamble layers.
   */
  global_preamble?: string;
}

export interface CreatePaneResponse {
  pane_id: string;
}

export interface DeletePaneResponse {
  ok: boolean;
}

// --- Project CRUD (Track C1 pairs with Track C2) ---

export interface AddProjectRequest {
  /** Optional — daemon derives from name (slugified, collision-resolved) if empty. */
  id?: string;
  name: string;
  /** Optional — when omitted, daemon creates /Users/reck-connect/projects/<slug(name)>. */
  cwd?: string;
  default_pane?: PaneKind;  // defaults to "claude"
  shell?: string[];         // defaults to user's $SHELL on station
  preamble?: string;        // optional; --append-system-prompt for claude panes
}

export interface AddProjectResponse {
  project: Project;
}

/**
 * One entry in the wholesale project-list push from the Satellite to a
 * local-mode daemon (hybrid mode rev 3.1, phase 8 + 9). Only `id` + `cwd`
 * on the wire — the display name lives on the station side; the local
 * daemon just needs enough to spawn Claude panes against a mounted
 * folder.
 */
export interface PutProjectsEntry {
  id: string;
  cwd: string;
}

/**
 * Body of PUT /projects. The daemon's handler also accepts the bare
 * array `[{id, cwd}]`; both shapes decode to the same list. Wholesale
 * replace, not incremental — missing entries from a previous push are
 * dropped.
 */
export interface PutProjectsRequest {
  projects: PutProjectsEntry[];
}

/**
 * Returned on a successful PUT /projects. `count` echoes the number of
 * entries the daemon now tracks so the Satellite can sanity-check the
 * round-trip before issuing pane-create calls against any of those IDs.
 */
export interface PutProjectsResponse {
  ok: boolean;
  count: number;
}

// --- Session persistence  ---

export interface SessionInfo {
  /** Claude-only identifier. Empty for shell entries (they carry slot_id). */
  session_id?: string;
  /** Spawn-time seed (`<project>/<8hex>` for Claude). Stable, not a human label. */
  name: string;
  /**
   * Resolved human label: the manual tab name, else Claude's own session
   * title (`/rename`), else absent. Absent on older daemons too — fall back
   * to `name`. (issue #175)
   */
  display_name?: string;
  cwd: string;
  created_at: string; // RFC3339
  last_active_at: string; // RFC3339
  last_pane_id?: string;
  /** True when the daemon believes this session is still running. Graceful close clears it; a crash leaves it set. */
  was_live?: boolean;
  /**
   * Pane kind — "claude" | "shell" | "codex". Pre-Scope-B wire shape
   * omitted this field entirely; receivers should treat missing kind as
   * "claude" to stay compatible with old daemons.
   */
  kind?: PaneKind;
  /** Shell and codex identifier (Scope B). Empty for Claude entries. */
  slot_id?: string;
  /**
   * Codex CLI thread UUID, present only on `kind === "codex"` rows. Also
   * empty on a codex row whose pane exited before reporting a thread:
   * `codex resume` needs a known UUID, so treat a codex row without one as
   * not resumable and leave it out of the resume picker.
   *
   * Never sent back to the daemon — a codex resume is requested with
   * `restore_slot_id` and the thread id is hydrated server-side.
   */
  thread_id?: string;
}

export interface SessionsListResponse {
  sessions: SessionInfo[];
}

/**
 * One project's "was live when the daemon last observed, but isn't now"
 * sessions — computed server-side so the Satellite can render a single
 * restore prompt without fanning out per project.
 */
export interface RestoreCandidateGroup {
  project_id: string;
  project_name: string;
  sessions: SessionInfo[];
}

export interface RestoreCandidatesResponse {
  candidates: RestoreCandidateGroup[];
}

export interface DismissSessionsRequest {
  session_ids: string[];
}

export interface DismissSessionsResponse {
  dismissed: number;
}

// --- Image-paste uploads (phase 1) ---

/**
 * Returned on a successful POST /panes/:pane_id/uploads. `path` is an
 * absolute filesystem path on the daemon host — the renderer types it
 * into the PTY verbatim (followed by a space, no newline) so the user
 * can decide when to submit. The daemon generates the filename
 * server-side; client-supplied names are discarded.
 */
export interface PaneUploadResponse {
  path: string;
}

/**
 * One previously-posted image in a pane's upload tmpdir. Returned by
 * `GET /panes/:pane_id/uploads`. `path` matches what the POST returned;
 * `size_bytes` and `mod_time` are derived from stat at list time.
 * `mod_time` is RFC3339.
 */
export interface PaneUpload {
  path: string;
  size_bytes: number;
  mod_time: string;
}

/**
 * Response body for `GET /panes/:pane_id/uploads`. Sorted newest-first
 * by `mod_time`. Empty list when the pane has never received a
 * successful upload.
 */
export interface PaneUploadsListResponse {
  uploads: PaneUpload[];
}

export interface ArchiveProjectResponse {
  archived: boolean;
}

// --- Daemon dictation (speech-to-text over the agent CLIs' credentials) ---

/**
 * One daemon-side speech provider's availability, from
 * `GET /dictation/providers`. Availability only — the daemon NEVER
 * returns a token. `reason` is user-facing text present only when
 * unavailable (e.g. which CLI to run to refresh a credential).
 * `uses_subscription` distinguishes riding a CLI subscription from
 * metered API-key billing so the UI can say which one is in play.
 */
export interface DictationProviderStatus {
  provider: string;
  available: boolean;
  reason?: string;
  uses_subscription: boolean;
}

/** Response body for `GET /dictation/providers`. */
export interface DictationProvidersResponse {
  providers: DictationProviderStatus[];
}

/**
 * One event on the `GET /dictation/stream` WebSocket (daemon → satellite).
 * `partial` text is the unstable running transcript; `final` is a
 * completed utterance segment. `ready` fires once the provider session
 * is up (debug events may precede it).
 */
export interface DictationStreamEvent {
  kind: "ready" | "partial" | "final" | "error" | "debug";
  text?: string;
}

/** Where a chat is in its life, as the orchestrator sees it. */
export type ChatState = "running" | "asleep" | "closed";

/**
 * One Claude or Codex conversation on a daemon: a live or sleeping pane,
 * or a closed Claude session. Shell panes are not chats.
 *
 * `id` is stable across daemon restarts for Claude chats
 * (`<machine>|<project_id>|s:<session_id>`); Codex chats use
 * `<machine>|<project_id>|p:<pane_id>`.
 */
export interface Chat {
  id: string;
  machine: string;
  project_id: string;
  project_name: string;
  archived?: boolean;
  name: string;
  kind: PaneKind;
  state: ChatState;
  agent_state?: AgentState;
  awake?: boolean;
  /** RFC3339 */
  last_active_at: string;
  pane_id?: string;
  session_id?: string;
  /** The user opted this chat's pane out of idle hibernation. */
  keep_awake?: boolean;
  /** Why the chat's pane last went to sleep (see Pane.last_sleep). */
  last_sleep?: SleepRecord;
  /** The chat's newest summary (Claude chats only). */
  latest_summary?: ChatSummary;
  /** A summary of this chat is being written now. */
  summarizing?: boolean;
  /** The Claude artifacts the chat published, newest first, as on its pane's strip. */
  artifacts?: PaneArtifact[];
}

/** Body of GET /chats. */
export interface ChatsListResponse {
  chats: Chat[];
}

/** One user or assistant text message; tool calls and thinking are left out. */
export interface ChatMessage {
  /** The transcript line's uuid. */
  id?: string;
  role: "user" | "assistant";
  text: string;
  /** RFC3339 */
  at?: string;
  /** The git branch of the chat's folder when the line was written (#308). */
  branch?: string;
}

/** One message of GET /chats/messages (#289). */
export interface ChatMessageEntry extends ChatMessage {
  chat_id: string;
  project_id: string;
  project_name: string;
  chat_name: string;
  pane_id?: string;
}

/** GET /chats/messages: oldest first; when truncated, the next page is from=next_from. */
export interface ChatMessagesResponse {
  messages: ChatMessageEntry[];
  truncated: boolean;
  next_from?: string;
}

/** One send_message call in an orchestrator's transcript. `at` is RFC3339. */
export interface ChatSendCall {
  chat: string;
  text: string;
  at: string;
}

/** Body of GET /chats/window: a chat's messages and send_message calls between two times, oldest first. */
export interface ChatWindowResponse {
  messages: ChatMessage[];
  sends: ChatSendCall[];
  /** There were more; only the latest are here. */
  truncated?: boolean;
}

/** Body of GET /chats/read. */
export interface ChatReadResponse {
  chat: Chat;
  messages: ChatMessage[];
  /** Recent terminal output of a running pane, escape sequences removed. */
  terminal?: string;
  /** The chat's newest summaries, newest first (at most 3). */
  summaries?: ChatSummary[];
  /** The chat's open AskUserQuestion, when the orchestrator may answer it. Written by the chat. */
  question?: ChatQuestion;
}

/** A chat's open AskUserQuestion; question_id changes with every new question. */
export interface ChatQuestion {
  question_id: string;
  questions: ChatQuestionItem[];
}

export interface ChatQuestionItem {
  question: string;
  header: string;
  multi_select: boolean;
  options: ChatQuestionOption[];
}

export interface ChatQuestionOption {
  label: string;
  description: string;
}

/** Body of POST /chats/question/answer; argument of bridge op "question.answer". */
export interface ChatAnswerRequest {
  chat_id: string;
  question_id: string;
  /** One per question, in order. */
  answers: ChatAnswer[];
  orchestrator?: string;
  orchestrator_machine?: string;
}

/** Options by label or number, or free text (one-answer questions only). */
export interface ChatAnswer {
  options?: string[];
  other?: string;
}

/** The answers Claude Code recorded, keyed by question text. */
export interface ChatAnswerResponse {
  answers: Record<string, string>;
}

/**
 * Body of POST /chats/model; argument of bridge op "chat.model". An empty
 * field stays as it is. `anyway` goes ahead although the restart ends
 * something running or scheduled in the chat.
 */
export interface ChatModelRequest {
  chat_id: string;
  model?: string;
  effort?: string;
  anyway?: boolean;
}

/** Launch values; "" means Claude Code's own default. */
export interface ChatModel {
  model: string;
  effort: string;
}

export interface ChatModelResponse {
  status: "applied" | "next_start" | "unchanged";
  before: ChatModel;
  after: ChatModel;
  /** False when the restarted chat had not finished starting yet. */
  ready: boolean;
}

/** One chat matching a search. `snippet` is empty when only the name matched. */
export interface ChatSearchHit {
  chat: Chat;
  snippet: string;
  matched_name?: boolean;
  /** "summary" when the snippet comes from one of the chat's summaries. */
  source?: "summary";
}

/** One stored summary of a chat. Times are RFC 3339. */
export interface ChatSummary {
  at: string;
  since?: string;
  trigger: "report" | "settle" | "now";
  outcome?: "finished" | "failed" | "";
  /** "excerpt" when the summary failed and the last reply was kept. */
  kind: "summary" | "excerpt";
  text: string;
}

/** Body of GET /chats/summaries. */
export interface ChatSummariesResponse {
  summaries: ChatSummary[];
  /** A summary of the chat is being written now. */
  writing: boolean;
}

/** Body of POST /chats/summaries/now. */
export interface ChatSummarizeNowRequest {
  chat_id?: string;
  /** Name the chat by its session or pane instead of chat_id. */
  session_id?: string;
  pane_id?: string;
}

/** Answer of POST /chats/summaries/now. */
export interface ChatSummarizeNowResponse {
  started: boolean;
}

/** Body of GET /chats/search. */
export interface ChatSearchResponse {
  hits: ChatSearchHit[];
  truncated?: boolean;
}

/** A chat finished or failed a turn, or is waiting on the user. */
export interface ChatReport {
  seq: number;
  chat_id: string;
  project: string;
  chat_name: string;
  outcome: "finished" | "needs you" | "failed";
  /**
   * What the chat did: its own summary (summary_kind "summary"), its last
   * reply for a short turn ("reply"), an excerpt of its last reply when
   * the summary failed ("excerpt"), or, for "needs you", the pending tool
   * or question.
   */
  summary: string;
  summary_kind?: "summary" | "reply" | "excerpt" | "";
  /** RFC3339 */
  at: string;
  /** RFC3339: when the reported turn started; absent when unknown. */
  turn_at?: string;
  /**
   * The orchestrator that started the turn; the report goes to it alone,
   * on the machine `orchestrator_machine`. Absent means that machine's first.
   */
  orchestrator?: string;
  /** The machine whose daemon runs that orchestrator; only that daemon delivers the report. */
  orchestrator_machine?: string;
}

/**
 * Body of GET /chats/reports. `epoch` changes when the daemon restarts; a
 * reader holding a different epoch must reset its cursor to 0.
 */
export interface ChatReportsResponse {
  epoch: string;
  reports: ChatReport[];
}

/**
 * Optional body of POST /orchestrator/open. `extra_args` are the flags the
 * app starts regular Claude panes with; the daemon uses them only when the
 * orchestrator's settings say so, and only when it starts the pane.
 */
export interface OrchestratorOpenRequest {
  cols?: number;
  rows?: number;
  extra_args?: string[];
  /** Which orchestrator; absent means the first. */
  orchestrator?: string;
}

/**
 * Optional body of POST /orchestrator/reset and /orchestrator/restart.
 * Absent: reset the first orchestrator; restart every one.
 */
export interface OrchestratorTarget {
  orchestrator?: string;
}

/** One orchestrator in GET /orchestrator/list. */
export interface OrchestratorInfo {
  id: string;
  name: string;
  /** The orchestrator every daemon has; it cannot be removed. */
  first: boolean;
  /** Closed by the user: kept, but not started until reopened. */
  closed?: boolean;
  /** Hidden by the user: no tab, but it keeps running (#283). */
  hidden?: boolean;
  /** Its running pane; absent while it has none. */
  pane_id?: string;
  stoplight: Stoplight;
  last_start_error?: string;
}

/**
 * GET/PUT /orchestrator/{id}/permissions: what one orchestrator may do
 * with the Reck tools. Defaults allow everything. They bind the Reck
 * tools only; the orchestrator's own shell is not sandboxed.
 */
export interface OrchestratorPermissions {
  projects: OrchestratorProjectScope;
  actions: OrchestratorActions;
  /** It receives the reports of the chats it started. */
  reports: boolean;
  launch: OrchestratorLaunchPrefs;
  /** Added to the shared role prompt for this orchestrator, from its next start. */
  extra_instructions: string;
  /** Reserved for the Reck inbox. */
  inbox: boolean;
  /** Which chats its side panel shows: "all", "own", or "" for the
   *  default (all for the first orchestrator, own for every other). */
  panel?: "" | "all" | "own";
}

/** "station" is the home station only; an extra one is "station:<name>". */
export type OrchestratorMachine = "station" | `station:${string}` | "mac";

export interface OrchestratorProjectScope {
  mode: "all" | "list";
  list: OrchestratorProject[];
}

export interface OrchestratorProject {
  machine: OrchestratorMachine;
  project_id: string;
}

export interface OrchestratorActions {
  read: boolean;
  send: boolean;
  open: boolean;
  close: boolean;
  place: boolean;
}

export interface OrchestratorLaunchPrefs {
  /** Empty: the shared flags decide. */
  model: string;
  /** "" or low, medium, high, xhigh, max. */
  effort: string;
  remote_control: "inherit" | "on" | "off";
}

/** GET /orchestrator/list; PATCH and DELETE /orchestrator/{id} answer it too. */
export interface OrchestratorList {
  orchestrators: OrchestratorInfo[];
}

/** Body of PATCH /orchestrator/{id}: 1 to 40 characters. */
export interface OrchestratorNameRequest {
  name: string;
}

/** Body of POST /orchestrator/create: a name, and optional notes (at most
 *  8000 characters) that become its own notes file, notes/<id>.md. */
/** GET /orchestrator/front: the orchestrator last switched to in an app (#283). */
export interface OrchestratorFront {
  id: string;
  name: string;
  is_main: boolean;
  /** When it came in front, RFC 3339. */
  since: string;
}

export interface OrchestratorCreateRequest {
  name: string;
  notes?: string;
}

/** Body of PUT /orchestrator/settings. An empty prompt means the built-in one. */
export interface OrchestratorSettingsUpdate {
  use_pane_defaults: boolean;
  extra_args: string[];
  prompt: string;
  /** When present, replaces the summaries and reports group. */
  summaries?: SummariesSettings;
  /** When present, replaces the start configuration; absent keeps it. */
  chat_start?: ChatStartSettings;
}

/** How a new chat starts; an empty field leaves it to the next layer. */
export interface ChatStart {
  /** e.g. "opus". */
  model?: string;
  effort?: "low" | "medium" | "high" | "xhigh" | "max";
  remote_control?: "on" | "off";
}

/** Start configuration for chats the orchestrator opens: a default and per-project overrides by project id. */
export interface ChatStartSettings {
  default: ChatStart;
  projects: Record<string, ChatStart>;
}

/** Limits of chat summaries and reports; ranges in `summaries_ranges`. */
export interface SummariesSettings {
  enabled: boolean;
  report_quiet_seconds: number;
  settle_quiet_minutes: number;
  settle_cap_minutes: number;
  real_tool_calls: number;
  real_file_edit: boolean;
  real_reply_chars: number;
  fork_timeout_seconds: number;
  max_forks: number;
  summary_words: number;
}

/** Accepted range of a numeric setting. */
export interface SettingRange {
  min: number;
  max: number;
}

/**
 * GET / PUT /orchestrator/settings response: the stored settings, the
 * built-in prompt, and the notes file's path on the daemon's machine.
 */
export interface OrchestratorSettings extends OrchestratorSettingsUpdate {
  default_prompt: string;
  notes_path: string;
  /** The orchestrator's last failed start (it exited right away); absent when fine. */
  last_start_error?: string;
  /** The summaries and reports group; absent when the daemon has none. */
  summaries?: SummariesSettings;
  summaries_ranges?: Record<string, SettingRange>;
}

/** The orchestrator pane; attach to it like any pane of `project_id`. */
export interface OrchestratorOpenResponse {
  project_id: string;
  pane_id: string;
  /** Which orchestrator the pane is. */
  orchestrator: string;
}

/** Daemon → satellite on /ws/orchestrator: the whole Orchestrate view state. */
export interface OrchViewMessage {
  type: "view";
  /** The daemon's own machine id. */
  machine: string;
  /** The orchestrator pane; absent while none is running. */
  pane_id?: string;
  stoplight: Stoplight;
  /** Chat ids the orchestrator put in the view. */
  placed: string[];
  /**
   * Latest "show this chat" request. Act on it only when `seq` is higher
   * than the last one seen on this connection; the first message of a
   * connection sets that baseline.
   */
  show?: OrchShow;
  /**
   * Every orchestrator's own view, the first one first. The fields above
   * repeat the first one's. Absent from a daemon with one orchestrator only.
   */
  orchestrators?: OrchViewEntry[];
}

/** One orchestrator's part of the Orchestrate view; show seqs count per orchestrator. */
export interface OrchViewEntry {
  id: string;
  name: string;
  first: boolean;
  /** Closed by the user: no tab until opened again. */
  closed?: boolean;
  /** Hidden by the user: no tab, but it keeps running (#283). */
  hidden?: boolean;
  pane_id?: string;
  stoplight: Stoplight;
  placed: string[];
  show?: OrchShow;
  /** Its side panel shows only `placed`, not every awake chat. */
  own_chats_only?: boolean;
}

export interface OrchShow {
  chat_id: string;
  seq: number;
}

/** Satellite → daemon: names the satellite's local daemon ("" if none). */
export interface OrchHello {
  type: "hello";
  machine: string;
}

/** Daemon → satellite: run one operation against the local daemon. */
export interface OrchBridgeRequest {
  type: "bridge_request";
  id: string;
  op: string;
  args?: unknown;
}

/** Satellite → daemon. */
export interface OrchBridgeResponse {
  type: "bridge_response";
  id: string;
  ok: boolean;
  result?: unknown;
  error?: string;
}

/** Satellite → daemon: chat reports from the satellite's local daemon. */
export interface OrchReports {
  type: "reports";
  reports: ChatReport[];
}

/** Body of POST /orchestrator/view/remove. */
export interface OrchViewRemoveRequest {
  chat_id: string;
  /** Whose view; absent means the first orchestrator's. */
  orchestrator?: string;
}

/** Body of POST /chats/send; argument of bridge op "pane.input". */
export interface ChatSendRequest {
  chat_id: string;
  text: string;
  /** On the bridge: the orchestrator sending, so the turn is reported back to it. */
  orchestrator?: string;
  /** The machine whose daemon runs that orchestrator; only it gets the report. */
  orchestrator_machine?: string;
}

/** `queued`: the chat was mid-turn; the message reaches it at its next pause. */
export interface ChatSendResponse {
  queued: boolean;
}

/** Body of POST /inboxes/senders: a user-made sender key. */
export interface InboxSenderRequest {
  label: string;
  inboxes?: string[];
  /** May post to every chat's personal inbox. */
  any_chat?: boolean;
}

/** Answer of POST /inboxes/senders; the key is shown this once. */
export interface InboxSenderCreated {
  id: string;
  label: string;
  scopes: string[];
  key: string;
}

/** Body of POST /inboxes/senders/revoke. */
export interface InboxSenderRevokeRequest {
  id: string;
}

/** Body of POST /chats/open; argument of bridge op "pane.create". */
export interface ChatOpenRequest {
  project_id: string;
  /** The chat's title, as /rename would set it. Optional. */
  name?: string;
  /** How the chat starts; absent keeps the project's last launch flags. */
  start?: ChatStart;
}

/** Body of POST /chats/resume; argument of bridge op "pane.resume". */
export interface ChatResumeRequest {
  chat_id: string;
}

/**
 * Bridge operations: what the home daemon may ask a satellite to run on
 * its local daemon. The list is closed; a satellite refuses anything else.
 */
export const ORCH_BRIDGE_OPS = [
  "chats.list",
  "chats.search",
  "chats.read",
  "projects.list",
  "pane.create",
  "pane.resume",
  "pane.close",
  "pane.input",
  "project.unarchive",
  "question.answer",
  "chat.model",
] as const;
export type OrchBridgeOp = (typeof ORCH_BRIDGE_OPS)[number];

export interface OrchChatsListArgs {
  project_id?: string;
  states?: ChatState[];
  awake_only?: boolean;
}

export interface OrchChatsSearchArgs {
  q: string;
  limit: number;
  /** Narrows the search to these projects; absent is every one. */
  projects?: string[];
}

export interface OrchChatsReadArgs {
  chat_id: string;
  messages: number;
}

export interface OrchPaneCloseArgs {
  project_id: string;
  pane_id: string;
}

export interface OrchProjectArgs {
  project_id: string;
}

// --- Inboxes (docs/reference/inbox.md; the Inbox view) ---

/** One inbox message as a chat reads it. */
export interface InboxMessage {
  id: string;
  /** An inbox name, "direct" (a personal inbox) or "report". */
  inbox: string;
  from: string;
  title: string;
  body?: string;
  url?: string;
  sender_chat?: string;
  status?: string;
  /** RFC3339. */
  at: string;
  /** For a report: when its turn started (RFC3339). */
  turn_at?: string;
}

export type InboxPermission = "ask" | "act";

/** A chat that gets an inbox. read_up_to is "" when it has read nothing. */
export interface InboxSubscriber {
  chat_id: string;
  /** "project / chat"; "" when the chat is gone. */
  name: string;
  read_up_to: string;
  unread: number;
  permission: InboxPermission;
}

/** A named inbox, or a chat's personal inbox ("@<chat id>"). owner is the orchestrator that owns it, "" for none. */
export interface InboxInfo {
  name: string;
  personal: boolean;
  paused: boolean;
  owner: string;
  subscribers: InboxSubscriber[];
  messages: number;
  last?: InboxMessage;
  /** Seconds a chat waits after a message here before it is told; absent is the default. Named inboxes only. */
  wait_seconds?: number;
}

/** One sender key in GET /inboxes (never the key). wait_seconds: for what it posts to chats' own inboxes. */
export interface InboxSenderInfo {
  id: string;
  label: string;
  scopes: string[];
  owner: string;
  wait_seconds?: number;
}

/** GET /inboxes */
export interface InboxesResponse {
  inboxes: InboxInfo[];
  senders?: InboxSenderInfo[];
  default_wait_seconds?: number;
}

/** POST /inboxes/wait: one inbox or one sender; seconds 1-300, or 0 for the default. */
export interface InboxWaitRequest {
  inbox?: string;
  sender?: string;
  seconds: number;
}

export interface InboxLogEntry {
  message: InboxMessage;
  read_by: string[];
  unread_by: string[];
}

/** GET /inboxes/messages?inbox=&limit=, newest first. */
export interface InboxMessagesResponse {
  entries: InboxLogEntry[];
}

/** POST /inboxes/subscribe and /inboxes/unsubscribe */
export interface InboxSubscribeRequest {
  inbox: string;
  chat_id: string;
}

/** POST /inboxes/permission */
export interface InboxPermissionRequest {
  chat_id: string;
  mode: InboxPermission;
}
