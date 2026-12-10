# File Map

"Where does X live?" index, organized by concern. Key entry points and package boundaries only — not every file. For the complete wire protocol, see [`../../proto/proto.md`](../../proto/proto.md).

---

## Daemon internals (`daemon/`)

### Entry point

| Path | Description |
|---|---|
| `daemon/cmd/reck-stationd/main.go` | Daemon entry point: flag parsing, token resolution, hook install, sessions setup, HTTP server start |
| `daemon/cmd/reck-stationd/pane_holder.go` | `--pane-holder` (auto: on for a Linux station, off on macOS), holder binary lookup, the boot step (reattach, or stop leftovers with the switch off), spool drain timing |
| `daemon/cmd/reck-stationd/stop_holders.go` | `reck-stationd stop-pane-holders`: stops every holder through its socket (run by the station uninstall) |

### `internal/config`

| Path | Description |
|---|---|
| `internal/config/config.go` | `projects.toml` load/validate/write; `ManagedProjectsRoot` var; `ValidateProjectID`; `DeriveID` |
| `internal/config/token.go` | Bearer token resolution from `/etc/reck-stationd/token` or `DAEMON_TOKEN` env |
| `internal/config/slugify.go` | Slug generation helpers |
| `internal/config/binres.go` | Binary path resolution (`ResolveBinary`) |
| `internal/config/path_guard.go` | Path containment checks for project cwd safety |

### `internal/pty`

| Path | Description |
|---|---|
| `internal/pty/manager.go` | `Manager`: owns all live panes across projects; `AddProject`, `RemoveProject`, `CreatePane`, `CreatePaneWith`, `DeletePane` |
| `internal/pty/pane.go` | `Pane`: PTY lifecycle, `Write`, `ReplayTail`, `RecordEvent`, `AgentState`, `EventLog` |
| `internal/pty/claude_args.go` | Builds Claude pane argv (binary, `--resume`, `--append-system-prompt`, extra args) |
| `internal/pty/argv_redact.go` | Redacts bearer tokens from logged argv for safety |
| `internal/pty/backend.go`, `backend_holder.go` | The pane backend seam (direct, launcher, holder); the holder-backed pane |
| `internal/pty/holder_switch.go`, `holder_scope.go`, `holder_launch.go`, `holder_host.go` | The pane-holder switch; starting holders through the launcher in `reck-pane-<id>.scope` systemd scopes, with fallbacks |
| `internal/pty/holder_meta.go` | The pane meta a holder keeps for the next daemon (identity, hook secret, agent state, event times) |
| `internal/pty/holder_reattach.go` | Detach at shutdown, reattach at boot, holders left alone (`StopHeldElsewhere`), leftovers with the switch off, `HolderStatus` for `/health` |
| `internal/pty/holder_spool.go` | Replay of hook events spooled while no daemon was up |

### `internal/http`

| Path | Description |
|---|---|
| `internal/http/router.go` | Chi router, all HTTP/WS routes, `authMiddleware`, `corsMiddleware`, CSWSH origin check, all handlers |
| `internal/http/hookauth.go` | Per-pane signature check for hook callbacks; `ErrHookDuplicate` for an event already applied from the spool |
| `internal/http/spool_replay.go` | Applies spooled hook events through the live handlers (`Server.ReplaySpool`) |
| `internal/http/pane_holders.go` | `POST /pane-holders/{pane_id}/stop`: stop a holder the daemon left alone (daemon bearer only) |
| `internal/http/chats.go`, `orchestrator.go`, `orchestrator_list.go` | Chat list/search/read/send routes, reports, the orchestrator's routes and channel, the list of orchestrators |

### `internal/orchestrator`

| Path | Description |
|---|---|
| `internal/orchestrator/controller.go` | Owns the orchestrators' shared folder and settings; routes reports and MCP calls to the right orchestrator |
| `internal/orchestrator/registry.go`, `registry_load.go`, `multi.go` | The list of orchestrators (`orchestrators.json`): add, rename, remove; which pane and conversation is whose; a damaged list contained |
| `internal/orchestrator/state.go` | The state folder `.orchestrator-state/` (tokens, list, views) beside the panes' folder, and moving older files into it |
| `internal/orchestrator/instance.go` | One orchestrator at run time: its token, view, tools and reporter |
| `internal/orchestrator/lifecycle.go`, `start_guard.go` | Starting (and autostarting), restarting and resetting each orchestrator |
| `internal/orchestrator/tools.go`, `backend.go` | The thirteen tools, over a local backend and (through the bridge) a remote one |
| `internal/orchestrator/mcp.go` | Serves the tools as an MCP endpoint |
| `internal/orchestrator/peer.go` | Bridge requests to a connected satellite |
| `internal/orchestrator/reporter.go` | Batches chat reports and types them into the orchestrator |
| `internal/orchestrator/view.go` | Placed chats and "show" requests |
| `internal/orchestrator/files.go`, `prompt.go` | The folder's files, the pre-edit hook, the role prompt |

### `internal/chats`

| Path | Description |
|---|---|
| `internal/chats/` | One list of chats (running, asleep, closed) across projects; search and read |
| `internal/chats/summary_views.go`, `summaries.go` | The scheduler's view of each chat, the hook wiring, and summaries in lists, search and read |

### `internal/summaries`

| Path | Description |
|---|---|
| `internal/summaries/scheduler.go` | When a chat is summarised and which turns are reported |
| `internal/summaries/fork.go`, `fork_args.go`, `sweep.go` | Forking a chat for its summary, and cleaning up after forks |
| `internal/summaries/store.go` | Summaries per session under `~/.config/reck/summaries/` |
| `internal/summaries/work.go`, `quiet.go`, `transcript.go` | Real work and quiet, measured from the transcript and the pane |

### `internal/ws`

| Path | Description |
|---|---|
| `internal/ws/handler.go` | WebSocket upgrade, PTY I/O relay, resize handling, `hello` replay on connect |

### `internal/hooks`

| Path | Description |
|---|---|
| `internal/hooks/install.go` | Installs `reck-claude-hook.sh` into `~/.claude/hooks/` and wires entries in `~/.claude/settings.json`; idempotent via `reck-hook-v1` marker |
| `internal/hooks/reck-claude-hook.sh` | Embedded shell script; POSTs lifecycle events to daemon |

### `internal/codexhooks`

| Path | Description |
|---|---|
| `internal/codexhooks/install.go` | Codex mirror of `internal/hooks`: installs `reck-codex-hook.sh` into `~/.codex/hooks/` and wires `features.hooks` + `[[hooks.<Event>]]` entries in `~/.codex/config.toml`; idempotent via `reck-codex-hook-v1` marker, round-trip preserving, snapshots the prior config |
| `internal/codexhooks/reck-codex-hook.sh` | Embedded shell script; POSTs lifecycle events to daemon with `agent=codex` |

### `internal/stoplight`

| Path | Description |
|---|---|
| `internal/stoplight/stoplight.go` | `Evaluate(Signals, time.Time)`: stoplight state machine; `IdleThreshold` = 3 s |

### `internal/agent`

| Path | Description |
|---|---|
| `internal/agent/claude.go` | Claude-specific agent-state logic and spawn config |
| `internal/agent/codex.go` | Codex spawn config, including `codex resume <thread-uuid>` argv |
| `internal/agent/shell.go` | Shell pane spawn config |
| `internal/agent/preamble.go` | Baseline preamble injection logic |
| `internal/agent/autoname.go` | Derives a display name from Claude session JSONL transcript |
| `internal/agent/adapter.go` | Adapter between agent config types and PTY pane creation |

### `internal/sessions`

| Path | Description |
|---|---|
| `internal/sessions/sessions.go` | Session persistence store: `Upsert`, `List`, `SetLive`, `SetThreadID`; JSON file per project under `~/.config/reck/sessions/` |

### `internal/events`

| Path | Description |
|---|---|
| `internal/events/events.go` | `Event` struct, `Kind` enum, `KindValid`, event log types |

### `internal/httpx`

| Path | Description |
|---|---|
| `internal/httpx/decode.go` | Shared `DecodeJSONBody` helper (size cap, trailing-data rejection) |

---

### `internal/holder` (pane holder; on for a Linux station)

| Path | Description |
|---|---|
| `cmd/reck-pane-holder/main.go` | Holder binary: flags, stdio to `/dev/null`, signal handling |
| `internal/holder/proto/` | Holder wire protocol (framing, kinds, messages, version rules); see [`pane-holder-protocol.md`](pane-holder-protocol.md) |
| `internal/holder/holder.go`, `conn.go`, `child.go` | Holder server: pty + child, ring, attach/detach, stop |
| `internal/holder/sockdir.go` | 0700 holder dir and 0600 socket |
| `internal/holder/peercred/` | Peer uid/pid per OS (`SO_PEERCRED`, `LOCAL_PEERCRED`) |
| `internal/holder/client/` | Connecting side (daemon, tests) |
| `internal/hookspool/` | Hook event spool (`<holder dir>/spool/<pane id>.jsonl`): format, take, sweep |

## Satellite internals (`satellite/`)

### Main process

| Path | Description |
|---|---|
| `satellite/main/main.ts` | Electron main: window creation, menu, IPC handlers (config, daemon, dialog, mount, rsync) |
| `satellite/main/windows/registry.ts`, `ipc.ts` | Which Reck window shows which project or orchestrator; its IPC |
| `satellite/main/windows/size-owners.ts`, `size-ipc.ts` | Which window sets the size of a chat shown in several; its IPC |
| `satellite/main/windows/window-state.ts` | Checks the saved windows and places them on the screens there are |
| `satellite/main/daemon-spawn.ts` | `startDaemon`, `stopDaemon`, `isDaemonRunning`, `findDaemonBinary`; `will-quit` SIGTERM fallback (graceful quit path is `confirmQuitWithLocalDaemon` in `main.ts`) |
| `satellite/main/storage.ts` | `safeStorage`-backed config read/write; `CONFIG_KEYS` allowlist |
| `satellite/main/ipc-validation.ts` | `checkExternalUrl`, `resolveInsideMountPoint` — input validation for IPC handlers |
| `satellite/main/rsync-copy.ts` | rsync-based folder copy for "Add from existing folder" flow |

### Preload

| Path | Description |
|---|---|
| `satellite/preload/preload.ts` | `contextBridge` surface; exposes `reckAPI` to the renderer |

### Renderer

| Path | Description |
|---|---|
| `satellite/renderer/src/main.ts` | Renderer entry point; mounts the app shell |
| `satellite/renderer/src/boot.ts` | Boot sequence: reads config, picks mode, renders mode-chooser or main UI |
| `satellite/renderer/src/this-window.ts` | What this window shows, and may show, next to the other Reck windows |
| `satellite/renderer/src/terminal-share.ts` | Whose size a terminal follows, with its label and clicks |
| `satellite/renderer/src/config.ts` | `reckAPI` type declaration (`Window.reckAPI`); typed wrappers around IPC |
| `satellite/renderer/src/daemon/connection.ts` | Typed HTTP client layer for the daemon REST surface |
| `satellite/renderer/src/daemon/mount-hint.ts` | Mount status polling and display |
| `satellite/renderer/src/layout/split-tree.ts` | Tmux-style pane split-tree model |
| `satellite/renderer/src/layout/reconcile.ts` | Reconciles daemon pane list against the local split-tree |
| `satellite/renderer/src/restore-candidates.ts` | Restore-candidates prompt logic |
| `satellite/renderer/src/select-project.ts` | Project selection from the rail |
| `satellite/renderer/src/ui/` | UI components: rail, pane-layout, dialogs, mode-chooser, etc. |
| `satellite/renderer/src/summaries/SummariesPanel.ts` | The summaries panel behind a Claude pane's corner button |

---

### Renderer: Orchestrate view

| Path | Description |
|---|---|
| `renderer/src/orchestrate/view-model.ts`, `tree.ts` | Which chats are tabs, and the two layouts |
| `renderer/src/orchestrate/controller.ts`, `orchestrators.ts` | Opens, refreshes and closes the view; switches between orchestrators; acts on "show" |
| `renderer/src/orchestrate/channel.ts` | The reconnecting `/ws/orchestrator` connection |
| `renderer/src/orchestrate/bridge.ts` | Runs bridge operations against the other daemon; relays its reports |
| `e2e/mock-daemons.ts` | Two stand-in daemons for browser e2e |

## Shared protocol (`proto/`)

| Path | Description |
|---|---|
| `proto/proto.ts` | TypeScript wire types (Project, Pane, SessionInfo, etc.) |
| `proto/proto.go` | Go wire types (same contract, hand-maintained in parallel) |
| `proto/proto.md` | Authoritative contract document — source of truth for the protocol |

---

## Shared renderer (`client-core/src/`)

| Path | Description |
|---|---|
| `api/client.ts` | Typed HTTP client for daemon REST endpoints |
| `api/ws.ts` | PTY WebSocket wrapper; emits typed events |
| `terminal/terminal-pane.ts` | xterm.js pane component |
| `terminal/query-filter.ts` | Swallows a program's queries in a terminal that must not answer them |
| `terminal/osc-filter.ts` | Filters OSC escape sequences (e.g. OSC 777 approval prompts) |
| `launch-args/tokenize.ts` | Parses Claude launch-arg strings |

---

## Ops (`ops/`)

| Path | Description |
|---|---|
| `ops/install-station.sh` | Full station install: build, binary, launchd plist, token, bootstrap, verify |
| `ops/uninstall-station.sh` | Reverse of install-station.sh |
| `ops/install-station-linux.sh` | Linux station install: binaries (holder by versioned rename), token, systemd user unit, linger |
| `ops/uninstall-station-linux.sh` | Reverse of the Linux install: stops the daemon, every pane holder and its scope, removes `~/.reck/holders`; `--dry-run`, `--purge` |
| `ops/install-pane-holder.sh` | Builds `reck-pane-holder` and installs it at `~/.local/bin/reck-pane-holder-<hash>` by rename |
| `ops/reck-stationd.service.tmpl` | systemd user unit template for the Linux daemon |
| `ops/install-satellite.sh` | Laptop setup: FUSE-T + sshfs, SSH key, LaunchAgent for mount |
| `ops/uninstall-satellite.sh` | Reverse of install-satellite.sh |
| `ops/install-local.sh` | Build daemon for Local mode only (no launchd) |
| `ops/reck-mount-watchdog.sh` | 60 s watchdog: reaps orphaned go-nfsv4 helpers, remounts sshfs |
| `ops/eu.verwey.reck-stationd.plist.tmpl` | launchd plist template for the daemon |
| `ops/eu.verwey.reck-mount.plist.tmpl` | launchd LaunchAgent template for the mount watchdog |
| `ops/examples/projects.toml` | Example project registry |
| `ops/README.md` | Full ops manual (install, FileVault, service management, log paths) |

---

## Tests

| Pattern | What they cover |
|---|---|
| `daemon/internal/**/*_test.go` | Go unit tests for every daemon package |
| `satellite/main/*.test.ts` | Vitest unit tests: storage, rsync-copy, ipc-validation |
| `satellite/renderer/src/**/*.test.ts` | Vitest unit tests: layout reconcile, restore-candidates, select-project |
| `client-core/src/**/*.test.ts` | Vitest unit tests: client, ws, terminal-pane, osc-filter, tokenize |
| `satellite/e2e/smoke.spec.ts` | Playwright e2e smoke test |

---

## Existing documentation

| Path | What lives there |
|---|---|
| `docs/internals.md` | V2 layout, quickstart, escape hatch for local MCPs |
| `ops/README.md` | Full ops manual |
| `proto/proto.md` | Wire protocol — authoritative source of truth |
| `docs/README.md` | This wiki's index |
| `docs/reference/mac-no-prompt-check.md` | Phase 8 (Mac no-prompt check for pane holders): why it was not run, the TCC measurements, and a results table |
| `INSTALL.md` | End-to-end Claude-driven install runbook |
