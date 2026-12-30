# Wire Protocol — Reck Connect V2 Step 1

This document is the contract between `reck-stationd` (station daemon) and the Satellite (Electron app). Go and TypeScript definitions are hand-maintained in parallel at `proto.go` and `proto.ts`. They MUST match this doc field-for-field.

## Enum types

- `Stoplight`: `"gray" | "green" | "orange" | "red"`
- `PaneKind`: `"claude" | "shell" | "codex"`
- `PaneState`: `"running" | "hibernated" | "exited"`
- `AgentState`: `"" | "working" | "idle" | "attention"` — hook-driven agent lifecycle state

## WebSocket messages

Endpoint: `ws://<station-host>:7315/ws/<project_id>/<pane_id>`

Auth (when `DAEMON_TOKEN` is set): the bearer is carried as a `Sec-WebSocket-Protocol` subprotocol of the form `reck-bearer.<token>`. Browsers can't set Authorization headers on WS upgrades, so this is the only standard hook available; the server echoes the offered subprotocol back in the 101 response. The previous `?token=<...>` query-string fallback is removed (query strings leak into access logs, devtools, referrers). Native clients (curl, Go) can still use `Authorization: Bearer <...>`.

`data` fields are base64-encoded raw bytes from the PTY (not UTF-8 strings).

### Client → Server

| Type | Fields |
|---|---|
| `input` | `data: string` |
| `resize` | `cols: number`, `rows: number` |

### Server → Client

| Type | Fields |
|---|---|
| `hello` | `replay: string`, `cols: number`, `rows: number`, `stoplight: Stoplight` |
| `output` | `data: string` |
| `status` | `stoplight: Stoplight` |
| `exit` | `code: number` |
| `error` | `msg: string` |

`hello` is sent once on WS upgrade with the last N KB of PTY buffer replay (N = 64 KB, configurable later).

## HTTP endpoints

Base: `http://<station-host>:7315`

Optional auth: `Authorization: Bearer <DAEMON_TOKEN>` — enforced if `DAEMON_TOKEN` is set in daemon env.

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/health` | — | `HealthResponse` |
| GET | `/projects` | — | `ProjectsListResponse` |
| GET | `/projects/:id` | — | `ProjectDetail` |
| POST | `/projects/:id/panes` | `CreatePaneRequest` | `CreatePaneResponse` |
| DELETE | `/projects/:id/panes/:pane_id` | — | `DeletePaneResponse` |
| POST | `/projects/:id/panes/:pane_id/rename` | `RenameRequest` | `RenameRequest` |
| POST | `/projects/:id/rename` | `RenameRequest` | `RenameRequest` |
| POST | `/projects` | `AddProjectRequest` | `AddProjectResponse` |
| PUT | `/projects` | `PutProjectsRequest` (or bare `PutProjectsEntry[]`) | `PutProjectsResponse` (hybrid mode phase 8 — `--mode=local` only; 409 on station) |
| DELETE | `/projects/:id` | — | `DeletePaneResponse` (reused — `{ok: true}`) |
| GET | `/projects/:id/sessions` | — | `SessionsListResponse` (Claude-only; shell rows are filtered out server-side to keep the legacy resume-picker contract stable — see "Capability negotiation" below) |
| POST | `/projects/:id/sessions/dismiss` | `DismissSessionsRequest` | `DismissSessionsResponse` |
| GET | `/restore-candidates[?kinds=claude,shell]` | — | `RestoreCandidatesResponse` |
| POST | `/pane-holders/:pane_id/stop` | — | `{ok, pane_id}`; stops a pane holder the daemon left alone at boot (`pane_holders.incompatible` / `.unreachable` in `/health`); daemon bearer only, 404 when there is none, 409 while a stop runs |
| POST | `/panes/:pane_id/input` | `{text, submit?}` | `{ok, bytes}` |
| GET | `/panes/:pane_id/output?bytes=N` | — | `{pane_id, agent_state, bytes, text}` |
| POST | `/panes/:pane_id/uploads` | `multipart/form-data` with `file` field | `PaneUploadResponse` |
| GET | `/panes/:pane_id/uploads` | — | `PaneUploadsListResponse` |
| POST | `/panes/:pane_id/clipboard-image` | raw image bytes; `Content-Type: image/png\|jpeg\|webp\|gif` | `{ok}` (200), 415 (unsupported MIME), 413 (too large), or 500 (NSPasteboard write failed). A later release retired the sidecar; the previous 503 fallback is gone — non-200 means renderer should fall back to the `/uploads` path. |
| GET | `/dictation/providers` | — | `DictationProvidersResponse` — which daemon-side speech providers have usable credentials; availability only, never a token |
| GET | `/dictation/stream?provider=&sample_rate=&language=` | WebSocket upgrade | Up: binary frames are PCM16 audio, text `{"type":"stop"}` finalizes. Down: `DictationStreamEvent` JSON frames. Missing/expired credential is a 412 with user-facing text BEFORE upgrade. Bearer via `reck-bearer.<token>` subprotocol (same as `/ws/…`); `sample_rate` defaults 16000, bounds 8000–48000; `language=auto` ⇒ provider default. |

### Response shapes

```ts
// uptime_sec is int64 on the Go wire but JS decodes it as float64.
// Safe range is Number.MAX_SAFE_INTEGER ≈ 9e15 (~285 million years
// in seconds), well beyond any realistic daemon uptime — the doc
// makes this explicit so nobody switches the unit to nanoseconds
// without reopening the drift discussion.
interface HealthResponse { status: string; version: string; uptime_sec: number }
interface Project { id: string; name: string; cwd: string; stoplight: Stoplight; pane_count: number; pane_stoplights?: Stoplight[]; pane_ids?: string[]; archived?: boolean; display_name?: string; available?: boolean }
// pane_stoplights — per-pane effective stoplight list, ordered by pane
// creation (same order as ProjectDetail.panes). Older daemons omit the
// field; clients fall back to broadcasting `stoplight` across
// `pane_count` dots.
// pane_ids — pane IDs aligned one-for-one with pane_stoplights (same
// creation order). Lets the renderer reorder the rail dots by layout
// position. Older daemons omit the field; clients render in
// pane_stoplights order.
interface Pane {
  id: string;
  kind: PaneKind;
  state: PaneState;
  stoplight: Stoplight;
  pid?: number;
  exit_code?: number;
  session_id?: string;   // Claude-only stable identity
  session_name?: string;
  display_name?: string; // user-set override
  keep_awake?: boolean;  // Claude-only: user opted this pane out of idle hibernation
  last_sleep?: SleepRecord; // Claude-only: last time the pane was put to sleep and why; kept after a wake (woke_at set)
  auto_name?: string;    // Claude-only daemon-derived fallback — latest custom-title from the session's JSONL transcript; empty when display_name is set or no title exists yet
  slot_id?: string;      // Shell-only stable identity (Scope B)
  capabilities?: PaneCapabilities; // newer daemons always emit; older daemons omit (treat undefined as all-caps-off)
  usage?: PaneUsage;     // Claude-only minimal token/quota glance for a rail badge; absent until the statusline reports, and for non-Claude panes; additive on the wire
  continue_offered?: boolean; // Claude/Codex: the pane resumed a chat cut off mid-turn; show a one-click Continue (POST .../continue sends it, DELETE drops it; typing drops it). Never sent without the click
}
// Why a Claude pane was last put to sleep (also on Chat.last_sleep).
// Memory figures are MiB; absent = not known or not relevant. Persisted
// with the session row as `last_sleep`; see docs/concepts/panes.md.
interface SleepRecord {
  slept_at: string;      // RFC3339
  reason: "memory_floor" | "memory_budget" | "restart_legacy" | "restart_low_memory" | "user" | "other";
  available_mb?: number; total_mb?: number; floor_percent?: number;
  budget_mb?: number; chats_mb?: number; pane_rss_mb?: number;
  need_mb?: number; idle_seconds?: number;
  making_room?: boolean; // limit crossed only once need_mb was counted
  reclaiming?: boolean;  // above the floor, still freeing up to target_percent
  target_percent?: number; // free-memory goal (memory_floor only)
  woke_at?: string;      // RFC3339; set once woken after this sleep
}
// Minimal live usage glance for a Claude pane (rail badge). context_pct
// is per-session; the 5h/weekly quota is account-level (Max only, after
// the first response) and shared across panes. All fields optional.
interface PaneUsage {
  context_pct?: number;
  five_hour_pct?: number;
  seven_day_pct?: number;
}
// Per-pane optional feature flags. `clipboard_image`: true only when
// the pane is Claude AND the daemon is darwin (the only platform with
// the in-process NSPasteboard write path). Shell panes always report
// false because writing 0x16 (Ctrl+V) to a shell would do something
// surprising.
//
// Wire shape unchanged from the original capability rollout; a later
// release retired the per-user reck-clipboard sidecar that previously
// gated the capability.
interface PaneCapabilities {
  clipboard_image: boolean;
}
interface ProjectDetail { id: string; name: string; cwd: string; panes: Pane[]; display_name?: string }
interface ProjectsListResponse { projects: Project[] }
interface CreatePaneRequest {
  kind: PaneKind;
  resume_session_id?: string;  // claude-only: spawn `claude --resume <uuid>`
  restore_slot_id?: string;    // shell + codex (Scope B): respawn under a stored SlotID; shell replays captured argv, codex resumes its thread
  extra_args?: string[];       // optional; appended to Claude pane argv, ignored for shell panes
  global_preamble?: string;    // claude-only: satellite "Reck Connect prompt", middle preamble layer (baseline + global + project)
}
interface CreatePaneResponse { pane_id: string }
interface DeletePaneResponse { ok: boolean }
interface AddProjectRequest {
  id?: string;              // optional; derived from name if omitted
  name: string;
  cwd?: string;             // optional; when omitted, daemon creates /Users/reck-connect/projects/<slug(name)>
  default_pane?: PaneKind;  // "claude" | "shell" | "codex"; defaults "claude"
  shell?: string[];                    // defaults user $SHELL
  preamble?: string;                   // optional; injected as --append-system-prompt on claude panes
}
interface AddProjectResponse { project: Project }
interface RenameRequest { display_name: string }
interface KeepAwakeRequest { keep_awake: boolean } // POST /projects/:id/panes/:pane_id/keep-awake (body and response)
// POST /projects/:id/panes/:pane_id/continue: answer a pane's Continue offer
// (Pane.continue_offered): types "Continue where you left off. …" into the
// chat, waiting for its agent to come up (a sleeping pane is woken). No body.
// 200 ContinueResponse; 404 unknown pane; 409 no offer open (already answered,
// or the user typed); other errors leave the offer open.
// DELETE /projects/:id/panes/:pane_id/continue: drop the offer, send nothing. 204.
interface ContinueResponse { queued: boolean }

// --- Hybrid mode phase 8 + 9: local-daemon project-list push ---
// Only valid against a `--mode=local` daemon; station returns 409.
// Validation at the daemon: absolute path + permitted-prefix + no-
// traversal + no-escaping-symlink. Missing cwd is registered with
// available=false instead of rejected. The handler also accepts the
// bare-array form `[{id, cwd}]` for ergonomics; both decode to the
// same in-memory list.
interface PutProjectsEntry { id: string; cwd: string }
interface PutProjectsRequest { projects: PutProjectsEntry[] }
interface PutProjectsResponse { ok: boolean; count: number }

// --- Session persistence (extended for Scope B) ---
interface SessionInfo {
  session_id?: string;    // Claude identity, empty on shell + codex rows
  slot_id?: string;       // Shell + codex identity (Scope B), empty on Claude rows
  thread_id?: string;     // Codex thread UUID; empty elsewhere and on not-yet-resumable codex rows
  kind?: PaneKind;        // pre-Scope-B omits; clients default to "claude"
  name: string;           // spawn-time seed ("<project>/<8hex>"); stable, not a human label
  display_name?: string;  // resolved label: manual tab name, else Claude's /rename title; absent if neither (or older daemon)
  cwd: string;
  created_at: string;     // RFC3339
  last_active_at: string; // RFC3339
  last_pane_id?: string;
  was_live?: boolean;
}
interface SessionsListResponse { sessions: SessionInfo[] }
interface RestoreCandidateGroup { project_id: string; project_name: string; sessions: SessionInfo[] }
interface RestoreCandidatesResponse { candidates: RestoreCandidateGroup[] }
interface DismissSessionsRequest { session_ids: string[] }   // identity values: Claude SessionID or shell SlotID
interface DismissSessionsResponse { dismissed: number }

interface ArchiveProjectResponse { archived: boolean }

// --- Image-paste uploads ---
// POST /panes/:pane_id/uploads — multipart/form-data with one `file`
// part. Bearer-auth enforced; no loopback exemption. MIME allowlist:
// image/png, image/jpeg, image/webp, image/gif. Size cap 20 MiB. Live
// pane binding — 404 if pane id isn't currently running. Filenames are
// generated server-side ('<unix-ns>-<16-hex>.<ext>'); client-supplied
// names are discarded. Returned absolute path is bearer-authorised
// data — the renderer types it into the PTY verbatim (followed by a
// space, no newline).
interface PaneUploadResponse { path: string }

// GET /panes/:pane_id/uploads — lists images currently staged in the
// pane's tmpdir. Same auth as the POST. Empty
// list when the pane has never received a successful upload (200, not
// 404). Ordered newest-first by mod_time.
interface PaneUpload { path: string; size_bytes: number; mod_time: string }
interface PaneUploadsListResponse { uploads: PaneUpload[] }

// --- Image-paste clipboard ---
// POST /panes/:pane_id/clipboard-image — bytes are written directly to
// NSPasteboard via cgo + AppKit (internal/macclipboard). The daemon
// itself runs in the user's Aqua session as a LaunchAgent, so the
// previous reck-clipboard sidecar workaround is gone. After the pasteboard write, the daemon writes 0x16
// (Ctrl+V) into the pane PTY; Claude Code reads the pasteboard and
// creates an [Image #N] chip. Bearer-auth, no loopback exemption.
// MIME allowlist: image/png|jpeg|webp|gif. Size cap 20 MiB. Live-pane
// binding (404 unknown). NSPasteboard rejection / unsupported MIME →
// 500 (was 503 in the sidecar era). Renderer gates on
// `Pane.capabilities.clipboard_image`; the flag is true only for
// Claude panes when the daemon is on darwin.
```

## IDs

- `project_id`: URL-safe slug, user-authored in `projects.toml`.
- `pane_id`: daemon-generated, `p_<12 hex chars>` (e.g., `p_a1b2c3d4e5f6`). Regenerated on every spawn.
- `session_id` (Claude only): RFC 4122 v4 UUID. Stable across daemon restarts — the Satellite uses it to rekey saved layouts and to resume transcripts via `claude --resume`.
- `slot_id` (shell + codex, Scope B): RFC 4122 v4 UUID. Same role as `session_id` for those kinds. Restore respawns under the recorded `slot_id`; for shell that replays the argv the daemon captured at the original create.
- `thread_id` (codex only): the Codex CLI thread UUID, captured from the pane's `SessionStart` hook payload. **Not an identity** — it is value data on a `slot_id`-keyed row, and clients never send it back. A codex row with an empty `thread_id` cannot restore a conversation (its pane exited before reporting one) and should be left out of a resume picker.

## Identity rule

Every persistent pane has exactly one identity:

- Claude panes → `session_id`. `slot_id` is always empty.
- Shell panes  → `slot_id`.    `session_id` is always empty.
- Codex panes  → `slot_id`.    `session_id` is always empty; `thread_id` rides alongside as value data.

This extends to the restore / rename / dismiss endpoints. `DismissSessionsRequest.session_ids` is misnamed for historical reasons — it accepts Claude SessionIDs or shell/codex SlotIDs interchangeably and the daemon matches on whichever identity the entry carries.

**Resuming a codex conversation** is requested with `restore_slot_id`, never `thread_id`: the daemon looks the thread up on the row and builds `codex resume <thread-uuid>` itself. `resume_session_id` and `restore_slot_id` are mutually exclusive for every kind except codex, where a restore legitimately needs both — the slot keys the row, the thread selects the conversation.

## Capability negotiation (Scope B)

`GET /restore-candidates` defaults to Claude-only output. A
post-Scope-B client that handles shell restore opts in via the
`kinds` query param:

```
GET /restore-candidates                     → Claude-only (legacy / default)
GET /restore-candidates?kinds=claude        → Claude-only (explicit)
GET /restore-candidates?kinds=claude,shell  → both
GET /restore-candidates?kinds=shell         → shell-only
```

Unknown tokens are silently ignored server-side, so a future
`?kinds=codex,...` sent to an older daemon degrades to "known kinds in
the list". An explicit list containing only unknown tokens falls back
to Claude-only rather than returning nothing — the client clearly
wants *some* restore surface.

Rationale: pre-Scope-B Satellite builds render a restore row as
`s.session_id.slice(0, 8)` and crash on a shell row (where
`session_id` is absent). The opt-in keeps legacy clients safe while
letting new clients consume the widened surface from a single
endpoint. For the same reason, `GET /projects/:id/sessions` — the
Claude-resume picker — filters shell rows out server-side
unconditionally. Shell restore lives exclusively on
`/restore-candidates` with the opt-in.

The daemon spawns a duplicate live pane would be a bug: on
`POST /projects/:id/panes` with a `restore_slot_id` that names a slot
already attached to a running pane, the daemon returns **409
Conflict**. Clients hitting this can re-poll `/restore-candidates`
and the slot will no longer be offered.

## ID derivation on Add

When `AddProjectRequest.id` is empty, the daemon derives the id from `name`:

1. Lowercase.
2. Replace any non-`[a-z0-9]` run with `-`.
3. Trim leading/trailing `-`.
4. If the result is empty or collides with an existing project id, append `-2`, `-3`, … until unique.

## Cwd fallback on Add

When `AddProjectRequest.cwd` is empty, the daemon creates the project
directory at `/Users/reck-connect/projects/<slug>` (same slug rules as
above, applied to `name`) and uses that as the project's `cwd`. When
`cwd` is provided, the daemon registers the existing directory without
creating or modifying it.

## Project availability (hybrid mode rev 3.1, phase 7)

`Project.available` reports whether the project's `cwd` was reachable on
the daemon host the last time `config.Load` ran:

- `true` — `cwd` exists and is a directory; project is fully usable.
- `false` — the entry exists in `projects.toml` but the directory is
  missing (e.g. the user moved or deleted the folder, or, for hybrid
  mode local panes, the sshfs mount is gone). The daemon used to drop
  these entries silently; rev 3.1 surfaces them so the rail can render a
  "stale" indicator instead of losing the project from the user's view.

Wire compatibility: phase-7+ daemons always emit `available` as a real
boolean. Pre-phase-7 daemons omit the field; clients should treat
`undefined` as `available = true` (the pre-phase-7 invariant — any
project the daemon reported was, by definition, present on disk).

## Stoplight semantics (per pane)

Derived from PTY output activity:

- `gray` — just spawned, no output yet
- `orange` — output bytes observed within last 5s (N)
- `green` — quiet ≥ 30s (M), no red signal
- `red` — best-effort; trailing `?`/`>`/`:` + stable for > 2s. May be unimplemented in step 1 if unreliable.

Project-level stoplight (in `/projects` rows): max severity across panes, ordering `red > orange > green > gray`. Zero panes → `gray`.

## Chats

`GET /chats?project_id=&state=running,asleep,closed&awake=1` → `ChatsListResponse`.

A chat is a Claude or Codex conversation: a running pane, a sleeping
(hibernated) pane, or a closed Claude session that can be resumed. Shell
panes are not chats, and the hidden orchestrator project is never listed.

| Field | Meaning |
|---|---|
| `id` | `<machine>|<project_id>|s:<session_id>` for Claude (stable across restarts), `…|p:<pane_id>` for Codex |
| `machine` | `station`, `station:<name>` for an extra station (`RECK_MACHINE`), or `local:<id>` for a satellite's local daemon |
| `state` | `running`, `asleep`, `closed` |
| `awake` | Shown in the Orchestrate view. With hibernation on: a Claude chat that is not asleep. Otherwise, and always for Codex: active within the hibernate threshold |
| `last_active_at` | RFC3339; latest transcript write, user input, or start |
| `archived` | The chat's project is archived |

`GET /chats/read?chat=<id>&messages=<n>` → `ChatReadResponse`. The last
`n` (default 20, max 100) user and assistant text messages of a Claude
chat, plus recent terminal output when the chat is running. 404 for an
unknown chat, 400 for a chat id that names another machine.

`GET /chats/search?q=<text>&limit=<n>[&project=<id>...]` → `ChatSearchResponse`.
Given one or more `project` ids (at most 500), only those projects' chats are
searched, before the limit applies; an invalid id is 400. The bridge's
`chats.search` takes them as `projects`.
Case-insensitive search over chat names and over user and assistant
message text, across every project including archived ones. One hit per
chat, name matches first, then newest activity first. `limit` defaults to
20 and is capped at 50; `truncated` is set when more chats matched.
Stored chat summaries are searched too; a hit whose snippet comes from a
summary carries `source: "summary"`.

`GET /chats/messages?from=<RFC3339>[&to=…][&project=<id>][&chat=<id>][&role=user|assistant][&limit=<n>]`
→ `ChatMessagesResponse` (#289). The user and assistant text messages of every Claude chat on
this daemon written in `[from, to)`, oldest first, with each one's chat, project and pane.
Messages are as in `/chats/read`; each carries its transcript `id`. The orchestrator's own
chats are never listed.

- `to` defaults to now. The range is at most 31 days. `limit` defaults to 500 and is at most
  2000.
- `truncated` means there were more. Ask again with `from=next_from`. A page holds everything
  before `next_from` and nothing at or after it, so pages neither overlap nor leave gaps.
- One read is limited to 30 s.
- Each message has `branch`: the git branch of the chat's folder when it was written (Claude Code's
  `gitBranch`), empty when the transcript has none. A chat working in a worktree it moved into
  still shows the branch of the folder it started in (#308).
- Errors: 400 for a bad or missing parameter, a hidden project, or another machine's chat id.
  503 when reading took too long (ask for a shorter range).
- Read-only, daemon token only. It is for a caller such as CyborgStudio's MCP server: Reck
  exposes the data, and the caller holds the logic. Keep the token in that server's process.

### Chat summaries

A Claude chat writes its own summary in a throwaway fork (see
`docs/summaries.md`). `GET /chats` adds `latest_summary` (a
`ChatSummary`) and `summarizing` to each Claude chat, and
`GET /chats/read` adds `summaries`, the newest three.

`GET /chats/summaries?chat=<id>&before=<rfc3339>&limit=<n>` (or
`session=<session id>` / `pane=<pane id>` instead of `chat=`) →
`ChatSummariesResponse`: `summaries` newest first (`limit` defaults to 20,
capped at 50; `before` pages back) and `writing`, set while a summary of
the chat is being written. 404 for an unknown chat, 400 for a chat that
is not a Claude chat.

`POST /chats/summaries/now` with `{"chat_id"}` (or `{"session_id"}` /
`{"pane_id"}`) → `{"started": true}`. Open, sleeping and closed chats can
be summarised. 409 while a summary of the chat is already being written or
when the fork limit is reached.

| `ChatSummary` field | Meaning |
|---|---|
| `at`, `since` | RFC3339: when it was written, and the start of the work it covers |
| `trigger` | `report` (a turn the orchestrator started), `settle` (quiet chat), `now` (asked for) |
| `outcome` | `finished`, `failed` or empty |
| `kind` | `summary`, or `excerpt` when the fork failed and the start and end of the last reply were kept |
| `text` | The summary, ending in a "Decisions for you:" line |

### A window of a chat

`GET /chats/window?chat=<id>&since=<rfc3339>&until=<rfc3339>` (or
`session=` / `pane=` instead of `chat=`, as for summaries; the
orchestrator's own chat is found that way) → `ChatWindowResponse`: the
chat's user and assistant text messages (`ChatMessage`, with `at`) and
its `send_message` calls (`ChatSendCall`: `chat`, `text`, `at`) timed
within `since`..`until`, oldest first. Either bound may be left out. At
most 400 of each; past that the latest are kept and `truncated` is set.
The app uses it to show the turn a report is about. 404 for an unknown
chat, 400 for a bad time.

### Reports

`GET /chats/reports?after=<seq>` → `ChatReportsResponse`: reports with a
sequence number above `after`, oldest first, from a ring of the last 256.
Only turns an orchestrator started are reported (see the chat summaries
section). Each `ChatReport` carries `orchestrator`, the id of the one that
started the turn, and `orchestrator_machine`, the machine whose daemon
runs it. Only that daemon delivers it, to that orchestrator alone (an
absent `orchestrator` means its first). A report with no machine comes
from an older daemon: it goes to the first orchestrator only when the
first was the last to send into that chat over the bridge, else it is
dropped. The per-chat report-back toggle is gone. `turn_at` (RFC3339,
absent when unknown) is when the reported turn started; the report's
message in the orchestrator's inbox (`InboxMessage.turn_at`) keeps it.

## Orchestrator

Every daemon can host the orchestrators: Claude panes in the hidden project
`__reck_orchestrator__`, which is never listed, persisted, archived or
removed. The satellite chooses which daemon hosts them. There is always a
first orchestrator, id `main`; others have ids `o-` and 8 hex. Wherever a
body takes `orchestrator`, leaving it out means the first.

`GET /orchestrator/list` → `OrchestratorList`: every `OrchestratorInfo`
(`id`, `name`, `first`, `pane_id`, `stoplight`, `last_start_error`), the
first one first.

`POST /orchestrator/create` with `{"name", "notes"}` → `OrchestratorInfo`. Adds an
orchestrator (name: 1 to 40 characters, none of them control, format
(bidi, zero-width) or line/paragraph separator characters; else 400).
`notes` is optional: at most 8000 characters (else 400, and nothing is
created), written to its own notes file `notes/<id>.md`.
The daemon starts it within a second. `PATCH /orchestrator/{id}` with
`{"name"}` renames one and `DELETE /orchestrator/{id}` removes one (its
pane closes, its token stops working, its conversation stays on disk);
both answer `OrchestratorList`. Removing the first is 400; an unknown id
is 404.

`POST /orchestrator/{id}/close` → `OrchestratorList`. Stops that
orchestrator's pane and keeps it listed with `closed: true`: its
conversation, token, view and permissions stay, and neither the daemon nor
`POST /orchestrator/open` (409) starts it until `POST
/orchestrator/{id}/reopen` (→ `OrchestratorList`). The first cannot be
closed (400). Closed orchestrators carry `closed` in the channel's view
entries too.

`POST /orchestrator/{id}/hide` and `/show` → `OrchestratorList` (#283).
A hidden orchestrator has no tab but keeps running, and carries `hidden:
true` in the list and the view entries; the first can be hidden too.
Hiding the last open orchestrator that is visible is 400. Reopening a
closed one shows it. While the first is hidden, the notices of the named
inboxes it subscribes to go to the visible orchestrators instead.

`GET /orchestrator/front` → `OrchestratorFront` `{id, name, is_main,
since}` (`since` RFC 3339 UTC), or 204 while no app has said which is in
front: an app sends `POST /orchestrator/{id}/front` (204; unknown id 404)
when the user switches orchestrator tabs. Kept in memory only, so it is
204 again after a daemon restart; a reader treats that as unknown.

`GET /orchestrator/{id}/permissions` → `OrchestratorPermissions`; `PUT`
with one stores it and answers what was stored. Fields:
`projects` (`mode` `all` or `list`; `list` of `{machine: "station"|"station:<name>"|"mac",
project_id}`, at most 500), `actions` (`read`, `send`, `open`, `close`,
`place`: booleans), `reports` (boolean), `launch` (`model`, `effort`
empty or `low|medium|high|xhigh|max`, `remote_control`
`inherit|on|off`), `extra_instructions` (at most 4000 characters, no
control characters but newline and tab), `inbox` (reserved) and `panel`
(`all`, `own`, or empty for the default: all for the first orchestrator,
own for every other; which chats its side panel shows). A field
left out keeps its default; the defaults allow everything. Unknown
fields, wrong types and invalid values are 400, and so are
`extra_instructions` that, with the baseline and the shared role prompt,
would make the system prompt longer than the 16 KiB a pane launches
with (`PUT /orchestrator/settings` refuses a role prompt that would do
that for any orchestrator, likewise); an unknown id is 404.
Tool rules apply to the next tool call; `launch` and
`extra_instructions` at the orchestrator's next start.

`POST /orchestrator/open` with optional `{"cols", "rows", "extra_args",
"orchestrator"}` → `OrchestratorOpenResponse` (`project_id`, `pane_id`,
`orchestrator`). Starts that orchestrator's pane if needed (resuming its
conversation) and returns it; repeated calls return the same pane. 404 for
an unknown orchestrator.

`POST /orchestrator/reset` with optional `{"orchestrator"}` → `{}`. Closes
that orchestrator's pane and forgets its conversation; its next start is
fresh. Transcripts and the other orchestrators are left alone.

`POST /orchestrator/restart` with optional `{"orchestrator"}` → `{}`.
Closes that orchestrator's pane (every one's when none is named) and keeps
the conversation.

`GET /health` carries `machine`: `station`, or `local:<id>`.

`GET /health` also carries `pane_holders` (`PaneHolderStatus`): `enabled`, `degraded`,
`degraded_reason`,
`scoped`, `scope_note`, `count`, `versions` (holder build → panes),
`reattached`, `incompatible[]` and `unreachable[]` (`{pane_id,
holder_version, proto_major, proto_minor, reason}`), and `spool`
(`applied`, `stale`, `invalid`, `usage_dropped`), and for upgrades
`current` (the build new chats get), `pending_upgrade`, `upgraded`,
`upgrade_failed` and `upgrades_paused`. See
[`docs/reference/pane-holder-protocol.md`](../docs/reference/pane-holder-protocol.md#what-survives-a-daemon-restart).

`GET /settings/holder-upgrade` → `HolderUpgradeSettings` (`available`,
`note`, `paused`, `enabled`, `idle_minutes`, `orchestrator_idle_minutes`,
`gap_minutes`); `PUT` with a `HolderUpgradeSettingsUpdate` (absent fields
keep their value; 400 for a value out of range). Off by default. While
enabled, a Linux station moves idle Claude chats from an older pane-holder
build to the current one by sleeping and waking them, one at a time.
Daemon bearer only.

### Orchestrator channel

`GET /ws/orchestrator` (websocket, same `reck-bearer.<token>` subprotocol
as pane sockets). JSON messages discriminated by `type`:

| Type | Direction | Meaning |
|---|---|---|
| `view` | daemon → satellite | Whole view state: `machine`, and `orchestrators`, each an `OrchViewEntry` (`id`, `name`, `first`, `pane_id`, `stoplight`, `placed`, `show`, `own_chats_only`: its side panel shows only `placed`). The top-level `pane_id`, `stoplight`, `placed`, `show` repeat the first orchestrator's. Sent on connect and on every change |
| `hello` | satellite → daemon | `machine`: the satellite's local daemon id, `""` if none |
| `bridge_request` | daemon → satellite | `id`, `op`, `args`: run one operation on the local daemon |
| `bridge_response` | satellite → daemon | `id`, `ok`, `result` or `error` |
| `reports` | satellite → daemon | `reports`: chat reports from the local daemon |

A `show` is acted on only when its `seq` exceeds the last one seen for the
same orchestrator on the same connection (each orchestrator counts its
own); the first `view` of a connection sets the baseline, so a
reconnect never replays an old show. The daemon pings every 10 s and drops
a satellite that does not answer. Unknown message types are ignored.

`POST /orchestrator/view/remove` with `{"chat_id", "orchestrator"}` → `{}`
takes a chat out of that orchestrator's placed set (the user closed its tab
in the Orchestrate view).

### Acting on chats

`POST /chats/send` with `{"chat_id", "text", "orchestrator",
"orchestrator_machine"}` →
`{"queued": bool}`. Types the text into the chat and submits it, as a turn
of that orchestrator (set by the bridge's `pane.input`, so the turn is
reported back to the orchestrator that sent it; 400 when either is not an id). A sleeping chat is woken and gets
the text once its agent is up; a starting chat is waited for (12 s). 409
when the chat is closed, is showing a question or permission prompt, is a
Codex chat mid-turn, or did not become ready. `queued` is true when a
Claude chat was mid-turn: Claude Code holds the message until its next pause.

`POST /chats/open` with `{"project_id"}` → `CreatePaneResponse`. Starts a
new Claude chat, launched with the same extras as the project's last one.

`POST /chats/resume` with `{"chat_id"}` → `CreatePaneResponse`. Brings a
closed chat back as a pane, with the extras it was last launched with.

### Bridge operations

The home daemon reaches the other machine by asking a connected satellite
(`bridge_request` on the orchestrator channel) to run one of exactly these
operations against its local daemon:

| Op | Args | Local route | Result |
|---|---|---|---|
| `chats.list` | `OrchChatsListArgs` | `GET /chats` | `ChatsListResponse` |
| `chats.search` | `OrchChatsSearchArgs` | `GET /chats/search` | `ChatSearchResponse` |
| `chats.read` | `OrchChatsReadArgs` | `GET /chats/read` | `ChatReadResponse` |
| `projects.list` | `{}` | `GET /projects` | `ProjectsListResponse` |
| `pane.create` | `ChatOpenRequest` | `POST /chats/open` | `CreatePaneResponse` |
| `pane.resume` | `ChatResumeRequest` | `POST /chats/resume` | `CreatePaneResponse` |
| `pane.close` | `OrchPaneCloseArgs` | `DELETE /projects/:id/panes/:pane_id` | `{}` |
| `pane.input` | `ChatSendRequest` | `POST /chats/send` | `ChatSendResponse` |
| `project.unarchive` | `OrchProjectArgs` | `POST /projects/:id/unarchive` | `{}` |

### Orchestrator tools

`POST /orchestrator/mcp` is an MCP endpoint (streamable HTTP, stateless,
JSON responses) serving the orchestrators' tools. It is exempt from the
daemon bearer and accepts only `Authorization: Bearer <orchestrator
token>`, the credential placed in each orchestrator pane's
`RECK_ORCH_TOKEN`. Each orchestrator has its own token, and the token alone
decides which orchestrator the call acts as, and so which permissions
apply: `tools/list` lists only the tools whose action is on, a call to
any other is refused, and chats and projects outside the allowed ones
(on either machine) are left out of lists and refused by the chat tools.
