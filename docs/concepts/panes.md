# Panes

A pane is one PTY-backed child process, hosted by `reck-stationd` inside a project. Every pane has a kind, a lifecycle state, and an optional persistent identity that survives daemon restarts.

Source: `daemon/internal/pty/pane.go`, `daemon/internal/pty/manager.go`, `daemon/internal/agent/`, `proto/proto.go`.

## Pane Kinds

Defined in `proto/proto.go`:

```go
type PaneKind string

const (
    PaneKindClaude PaneKind = "claude"
    PaneKindShell  PaneKind = "shell"
    PaneKindCodex  PaneKind = "codex"
)
```

| Kind | What it spawns | Session persistence | Preamble injection |
|------|----------------|--------------------|--------------------|
| `claude` | `claude` binary (resolved at daemon startup) | Yes — `SessionID` (RFC 4122 UUID), stored in sessions index | Yes — baseline + project preamble via `--append-system-prompt` |
| `shell` | Project's configured shell (default: `$SHELL -l`) | Yes — `SlotID` (RFC 4122 UUID), stored argv+cwd | No |
| `codex` | `codex` binary (resolved at daemon startup; optional) | Yes — `SlotID` (reuses the shell slot mechanism), stored argv+cwd | Yes — global + project via `-c developer_instructions` (no Claude-shaped baseline) |

Codex is a first-class pane kind: creatable from the New-pane dialog (the Codex button is always shown; if the selected host reports no `codex` binary via `/health` `codex_available`, clicking it shows a toast explaining what to install), labelled **"Codex"** in the tab bar, and — like shell — restart-durable via a persisted `SlotID`. It receives the app-wide "Reck Connect prompt" and the per-project preamble, injected as a codex `developer` role message via `-c developer_instructions=` (the closest analog to Claude's `--append-system-prompt`; the Claude-shaped baseline is deliberately excluded). Still deferred (no evidence the `codex` CLI supports them): `--resume` and lifecycle-hook–driven agent state. If `codex` is not on `PATH` at daemon startup, codex panes return `ErrCodexNotAvailable` at spawn time (HTTP 400) rather than executing a bare name.

## Pane State

```go
type PaneState string

const (
    PaneStateRunning PaneState = "running"
    PaneStateExited  PaneState = "exited"
)
```

Panes move from `running` to `exited` when the child process exits. There is no intermediate state. The daemon does not automatically respawn a pane after exit; the satellite offers a restore UI for sessions/slots that were live at crash time.

## PTY Implementation

Each pane owns one PTY master (`*os.File`). The daemon spawns the child via `pty.StartWithSize` (github.com/creack/pty) with a configurable initial `cols × rows`.

Two goroutines per pane:
- `readLoop` — reads from PTY master, writes to a 64 KB ring buffer (`replayBuffer`), fans out to WebSocket subscribers.
- `waitLoop` — calls `Cmd.Wait`, sets `PaneStateExited`, fires exit callbacks, closes the `exited` channel.

PTY I/O over WebSocket is base64-encoded raw bytes (not UTF-8 strings). The WS `hello` message replays the ring buffer on connect so a fresh satellite connection picks up recent output without the user missing context.

The ring buffer keeps the last 64 KB of raw terminal bytes. This is the `replay` field on `daemon/internal/pty/pane.go:Pane`.

## Pane ID

Generated at spawn time, before `exec`: `p_<12 lowercase hex chars>` (e.g. `p_a1b2c3d4e5f6`). Injected into the child as `RECK_PANE_ID`. Regenerated on every spawn — not stable across restarts.

## Persistent Identity

Panes with persistent identity survive daemon restarts and can be resumed. The two identity fields are mutually exclusive:

| Field | Kind | Type | Purpose |
|-------|------|------|---------|
| `SessionID` | claude | RFC 4122 UUID | Passed as `--session-id` (fresh) or `--resume` (restore). Stable across restarts. Used by `claude --resume <uuid>`. |
| `SlotID` | shell | RFC 4122 UUID | Stable across restarts. Keyed into the sessions store to retrieve the frozen `ShellArgv` and `Cwd` for restore. |

Codex panes have neither field.

## Claude Pane Lifecycle

1. `CreatePaneWith` is called with `kind=claude`.
2. The claude adapter generates a new UUID, calls the `claude` binary as:
   ```
   claude --session-id <uuid> --name <project>/<short-uuid> [--append-system-prompt <preamble>] [extra_args...]
   ```
3. On spawn, the daemon upserts the session entry into the sessions store with `WasLive=true`.
4. On exit, the sessions store `Touch` fires to update `LastActiveAt`.
5. On graceful `DeletePane`, `WasLive` is cleared — no restore prompt next time.

### What a resumed chat keeps

Every resume of an existing Claude session (wake from sleep, restore after a daemon restart, resume from history, the orchestrator's own restarts) runs `claude --resume <uuid>` with the session's recorded launch flags, but **with the model and effort the session last ran with**, so a `/model` switch to Fable survives every restart. The daemon reads the tail of the transcript (at most 256 KiB, or 4 MiB once if the end is one huge line). The newest reply's `requestedModel`/`effort` counts, unless a later `/model` or `/effort` command overrides it. A `/model` command counts only when its own output confirms it (`Set model to …` in the same record, or in the record whose `parentUuid` is the command's `uuid`), so a mistyped or refused model is ignored. `/model default` (or the picker's Default) and `/effort auto` mean "no override" (an `/effort` level Claude does not take changes nothing): the launch flags apply as they are. The picker's `Opus 5.5 (1M context)` maps to `opus[1m]`. (No local transcript so far has a `[1m]` in `requestedModel`; a launch alias's `[1m]` carries over to the transcript's model id.) The value replaces any `--model`/`--effort` in the flags. A full id from the transcript wins over a bare alias in the flags, so a deliberately older version stays put. A bare alias from `/model` keeps a launch value of the same family (`fable` keeps `claude-fable-5-2`). Families compare as dash-separated words, never digits. Precedence: a flag the launcher pinned on purpose (an orchestrator's own model or effort, recorded as `launch.pinned_flags`) > the session's last model/effort > the shared launch flags. Values must match `^[A-Za-z0-9][A-Za-z0-9._\[\]-]*$` (effort: `low`, `medium`, `high`, `xhigh`, `max`) before they reach argv. A missing transcript, or one that names neither, leaves the flags as they are, and the lookup never leaves the project's own transcript folders. **Fallback:** if Claude exits with an error within 5 seconds of such a resume (`ResumeEarlyExitWindow`), the pane is started once more, in place, with the plain launch flags, and the pane shows a line saying so. A kill or a sleep is never retried, and one that arrives while the fallback is starting wins over it. The fallback only reacts to a non-zero exit. Claude Code 2.1.220 (from its bundled strings) reports an unknown model as an API 404 on the first request ("There's an issue with the selected model …") rather than by exiting, so a withdrawn model most likely shows that error in the chat instead of triggering the fallback. Exit behaviour for an invalid `--model` at startup is unverified. A brand-new chat always starts with the launch flags. The recorded launch is never rewritten with the session's model, so each resume reads the transcript afresh. Codex panes are unchanged.

### Awake or asleep after a daemon restart

Each Claude session row records `awake`: true while its pane runs, false once it is hibernated (asleep). At boot, rows marked awake come back running and rows marked asleep come back as sleeping panes that start when you type.

- **Rows from before the flag** (no `awake`) follow the hibernation setting. With hibernation off they come back running, as they always did; with it off there is no sleeping state to restore to.
- **Memory guard (Linux).** Before spawning, the daemon reads available memory once and allows (available − 25% of total) / 400 MB chats to start, newest first. The rest come back asleep. A new Claude takes a while to grow to its 300–500 MB, so the daemon budgets from that one reading rather than re-reading after each spawn. On macOS there is no reading yet, so every awake row starts.
- **Chats the guard sent to sleep stay asleep** on later restarts, until you type into them: their row now says asleep.
- **Why it came back asleep** is recorded on the row as `last_sleep` (see below): `restart_low_memory` when the memory guard kept it asleep, `restart_legacy` for a row from before the flag. A row that was already asleep keeps the record from when it went to sleep.
- **A chat that exited by itself** keeps `awake` true and starts again at the next boot. This is accepted. On the station the service runs with `KillMode=control-group`, so a daemon stop takes its chats down with it while the daemon is still running. The daemon cannot tell those exits from a chat ending on its own, so it does not clear the flag on exit.

### Why a chat is asleep (`last_sleep`)

Each time a Claude pane is put to sleep the daemon stores a sleep record on its session row, in the same write that marks it asleep, and logs one `sleep: chat put to sleep` line:

```json
"last_sleep": {
  "slept_at": "2026-12-04T09:23:00Z",
  "reason": "memory_floor",
  "available_mb": 2950, "total_mb": 16000, "floor_percent": 25,
  "chats_mb": 9800, "pane_rss_mb": 410, "idle_seconds": 5520
}
```

`reason` is one of `memory_floor`, `memory_budget`, `restart_low_memory`, `restart_legacy`, `user` (reserved) or `other`. Two flags say which case of a memory reason it was, so the line shown never has to guess: `making_room` (the limit was crossed only once the ~400 MB of a starting or waking chat, `need_mb`, was counted) and `reclaiming` (free memory was back above the floor, but still under `target_percent`, the floor + 5 the daemon frees up to after a crossing). The record is **kept after the chat wakes**, with `woke_at` set by any write that marks the row awake (wake, resume, session switch), so the last reason stays readable; the next sleep replaces it. Rows written before the record existed have none. The pane list (`GET /projects/:id`) and the chats list carry it as `last_sleep`; the satellite's sleeping-pane overlay turns it into one line such as *Asleep since 09:23 — free memory was 18% (floor 25%)*. How to read the reasons and the log lines: [operations.md](../operations.md#why-a-chat-is-asleep).

## Shell Pane Lifecycle

1. Fresh create: daemon generates a new `SlotID`, stores `ShellArgv` (the resolved argv) and `Cwd` (the project's cwd at spawn time) in the sessions store with `WasLive=true`.
2. On exit: `LastActiveAt` is touched. `WasLive` stays `true` unless `DeletePane` was called.
3. Restore: `CreatePaneWith` with `RestoreSlotID` looks up the entry, replays `ShellArgv` and stored `Cwd`.

### Shell restore replays frozen argv and cwd

**Critical**: shell restore uses the `ShellArgv` and `Cwd` stored at original create time, NOT the project's current `shell` or `cwd` fields from `projects.toml`. Project configuration can drift between create time and restore time. The stored argv is the invariant.

This is enforced in `daemon/internal/agent/shell.go` `BuildSpawn`:

```go
if req.RestoreEntry != nil {
    return SpawnPlan{
        Argv: append([]string(nil), req.RestoreEntry.ShellArgv...),
        Cwd:  req.RestoreEntry.Cwd,
        // ...
    }, nil
}
```

See also: [`concepts/sessions.md`](./sessions.md) for the sessions store, [`concepts/behaviors.md`](./behaviors.md) for the restore flow.

## Claude `extra_args` Validation

`CreatePaneRequest.extra_args` allows callers to append flags to a Claude pane's argv. The daemon validates them through `ValidateClaudeExtraArgs` in `daemon/internal/pty/claude_args.go` before spawning.

Rejected flags:
- `--cwd` / `--cwd=<v>` — would escape the project sandbox.
- `--resume`, `--session-id`, `--name` — reserved for the daemon's session bookkeeping.
- `--append-system-prompt` — reserved; the daemon injects baseline + project preamble. Use the `preamble` field in `projects.toml` to add prompt content.
- `--add-dir <path>` — allowed only when `path` resolves under the project's cwd.
- `--debug-file <path>` — allowed only when `path` resolves under `os.TempDir()`.

Everything else, including `--dangerously-skip-permissions`, is allowed.

`extra_args` is silently ignored for shell panes; for codex panes it is appended verbatim to the `codex` argv (the New-pane dialog sends none).

## Codex Pane Specifics

The codex adapter (`daemon/internal/agent/codex.go`) prepends the resolved `codexCmd` path, injects the preamble (below), and appends any `ExtraArgs`. On a **restore** it instead replays the argv+cwd captured at the original spawn (mirroring the shell adapter), so a codex pane comes back running the same command in the same directory after a daemon restart — slot-identity continuity is what lets the Satellite rebind the saved tab. If `codex` was unavailable at daemon startup, `BuildSpawn` returns `ErrCodexNotAvailable` and the HTTP handler returns 400.

**Preamble.** codex has no `--append-system-prompt` flag, but its `-c`/`--config` override sets `developer_instructions`, documented in `codex-rs/config/src/config_toml.rs` as *"inserted as a `developer` role message"*. The adapter composes the app-wide "Reck Connect prompt" (`GlobalPreamble`) and the per-project preamble (`Project.Preamble`) — joined by the same `preambleSeparator` and capped at `MaxPreambleBytes` as claude — and appends `-c developer_instructions=<combined>`. It deliberately **excludes** the daemon baseline (`BaseStationPreamble`), which is Claude-shaped. Per-launch and non-invasive: nothing is written to the repo and no `AGENTS.md` is touched. The value is masked in logs via `argv_redact.go` (`developer_instructions=<redacted>`).

**Availability signal.** `GET /health` reports `codex_available` (`len(codexCmd) > 0`); the Satellite records it per-host. The "Codex" new-pane button is always shown; on a host without a codex binary, clicking it surfaces an install-guidance toast instead of silently failing.

**Still deferred** (no repo evidence the `codex` CLI supports these): `--resume` (`BuildSpawn` returns `ErrResumeUnsupported`) and lifecycle-hook–driven agent state (the daemon hook channel is already wired for every pane, but a codex-side `reck-codex-hook.sh` shim awaits confirmation that the codex CLI exposes hooks). See issue #33.

## Agent State (hook-driven)

Claude panes (and, in principle, future hooked agents) maintain an `AgentState` updated by lifecycle hook events:

```go
type AgentState string

const (
    AgentStateUnknown   AgentState = ""
    AgentStateWorking   AgentState = "working"
    AgentStateIdle      AgentState = "idle"
    AgentStateAttention AgentState = "attention"
)
```

Transitions driven by `RecordEvent` in `daemon/internal/pty/pane.go`:

| Event | → State |
|-------|---------|
| `user_prompt`, `pre_tool`, `post_tool` | `working` |
| `post_tool_failure` (is_interrupt=true) | `""` (unknown) |
| `post_tool_failure` (other) | `working` |
| `user_interrupt` | `""` (unknown) |
| `permission_request`, `permission_denied`, `elicitation` | `attention` |
| `stop`, `stop_failure` | `idle` |
| `notification`, `session_start`, `session_end` | no change (log only) |

The `AgentState` feeds the stoplight. See [`concepts/stoplight.md`](./stoplight.md) and [`concepts/hook-shims.md`](./hook-shims.md).
