# Chats that survive a daemon restart

Status: phases 1-6 implemented; pane holders are on by default on a Linux
station (phase 6, #268). Phase 7 (softer resume) is merged (#296), and
phase 10 (moving idle chats to the current holder build, #295) is
implemented, off by default. Phase 8, the Mac no-prompt check, was not
run because it can't be done safely, so phase 9 (Mac holders) is dropped
and the Mac keeps today's behaviour (decision 4). See
[the Mac no-prompt check](../reference/mac-no-prompt-check.md).
Written against `main` at 9c41131; the notes per phase below record what
changed on the way.

## Decisions (2026-12-04)

The user answered the open questions:

1. **Quitting the Satellite app** leaves local chats running in the
   background. A new menu item, "Stop all local chats", stops them on purpose,
   and reopening the app reconnects to them. This needs holders on the Mac, so
   it arrives with phase 9. Until then, quitting behaves as it does today.
   **Phase 9 was dropped (#306)**, so quitting the app keeps ending local
   chats.
2. **Station restart delay**: `RestartSec` goes from 30 s to 2 s. systemd's
   start limit (`StartLimitBurst=3`, `StartLimitIntervalSec=120`) stays.
3. **First deploy**: one last restart that ends current chats is fine, at a
   time the user picks.
4. **Mac Accessibility: no new prompt or re-grant, ever.** Holders on the Mac
   are a separate switch. It stays off until a check on a real Mac (phase 8)
   shows that no prompt appears. If that check fails, or can't be done safely,
   the Mac keeps today's behaviour for good: the daemon holds the ptys, and
   chats are resumed after a daemon restart. The station uses holders either
   way. Everything the station needs ships first and never waits on the Mac.
5. **Cut-off replies get a one-click "Continue"**, never an automatic prompt.
   When a chat that was mid-reply ends anyway (first deploy, the Mac before
   phase 9, a holder crash) and is resumed, the satellite offers a Continue
   button that sends T3's wording. Nothing is sent without the user's click
   (phase 7).

## Goal

Restarting `reck-stationd` must not end any chat, or any job a chat started
(background imports, dev servers, `sleep 600 &`). After the restart, the
satellite and the orchestrator reconnect to the same chats, with the same pane
IDs, and see the output written in the meantime.

Today every restart ends every chat. The satellite shows "session ended", the
daemon resumes the Claude sessions with `claude --resume`, and everything the
chats had started is gone.

## TL;DR

- Give each chat its own small **pane holder** process (`reck-pane-holder`,
  Go, a few hundred lines). The holder owns the pty and the chat's process, and
  talks to the daemon over a private unix socket.
- Start holders **outside the daemon's kill path**, through the **unchanged**
  `reck-pane-launcher`. On Linux each holder runs in its own systemd scope. On
  the Mac it runs in its own session, but only once the switch is turned on
  after the no-prompt check.
- On shutdown the daemon **detaches** from holders instead of killing panes. On
  start it **reattaches** to every holder it finds, before the existing
  `RestoreOrphans` runs, so those chats are not resumed a second time.
- Sleep (hibernation) stays exactly as it is: stop the process, resume it
  later. Each wake starts a new holder, which is also how old holders get
  replaced after a holder upgrade.
- T3 Code solves a different problem: it lets agents die on a restart and
  resumes them cleverly. Its model doesn't keep jobs alive, so it doesn't change
  the recommendation. Two of its ideas are borrowed for the cases where chats
  still end (section 3).
- The station needs phases 1-6. The Mac work is phases 8-9 and can be dropped
  without touching the station. The first deploy ends current chats once
  (agreed). After that, restarts and crashes of the daemon don't end chats on
  any machine that uses holders.

---

## 1. How it works today

### Spawning a chat

| Step | Where |
|---|---|
| The daemon starts `reck-pane-launcher` once at boot. On macOS it uses `posix_spawn` with the TCC "disclaim" attribute, so Accessibility grants attach to the launcher binary. On Linux the launcher is a plain child started with `Setsid`. Its socket is `/tmp/reck-pane-launcher-<nonce>.sock`, mode 0600, with the umask set before bind. | `daemon/cmd/reck-stationd/main.go:326-345`, `daemon/internal/launcher/launcher.go:35-101`, `daemon/internal/launcher/spawnattrs_other.go`, `daemon/cmd/reck-pane-launcher/main.go:49-59` |
| For each pane, the daemon dials the launcher and sends a `SpawnRequest` (argv, env, cwd, size). | `daemon/internal/pty/pane.go:438-470`, `daemon/internal/launcher/spawn.go:75` |
| The launcher runs `pty.StartWithSize`, which makes the child a session and process-group leader with the pty as its controlling terminal. It sends the **pty master fd** back via `SCM_RIGHTS`, then **closes its own copy**. | `daemon/cmd/reck-pane-launcher/main.go:95-151` |
| The launcher stays the child's parent: it calls `cmd.Wait` and sends `ExitNotice`. The daemon can send `KillRequest`. | `daemon/cmd/reck-pane-launcher/main.go:153-210`, `daemon/internal/launcher/protocol.go` |
| Without a launcher (empty `--pane-launcher`, or in tests) the daemon spawns the child itself. | `daemon/internal/pty/pane.go:471-482` |
| The child's env carries `RECK_PANE_ID`, `RECK_PROJECT_ID`, `RECK_DAEMON_URL` and a per-pane HMAC secret, `RECK_HOOK_SECRET`. | `daemon/internal/pty/pane.go:172`, `:416-425`, `daemon/cmd/reck-stationd/main.go:552` |

So the launcher is already a separate process that parents the chat, but the
**only copy of the pty master lives in the daemon**.

### Output, scrollback, input, resize

| What | Where |
|---|---|
| `readLoop` reads the master in 4 KiB chunks and appends them to a 64 KiB raw-byte ring (`replayBuffer`). It detects OSC 777 (approval prompt) and fans output out to WS subscribers, dropping slow ones. | `pane.go:520-561`, ring `pane.go:370`, `:1349-1392` |
| A WS client gets `hello{replay, cols, rows, stoplight}`, then live `output` frames. | `daemon/internal/ws/handler.go:153-166` |
| Input from WS and from HTTP `POST /panes/{id}/input` both go through `Manager.DeliverInput`, which wakes a sleeping pane. Both end in `Pane.Write` on the master. | `ws/handler.go:229`, `daemon/internal/http/router.go:231`, `daemon/internal/pty/manager_hibernate.go:94`, `pane.go:819` |
| Resize: `Pane.Resize` calls `pty.Setsize` on the master, and does nothing if the size is unchanged. | `ws/handler.go:250`, `pane.go:847` |

### Agent events and usage samples

Claude hooks run `reck-claude-hook.sh` and `reck-statusline.sh`. Each signs a
POST with `RECK_HOOK_SECRET` and sends it with `curl --max-time 2` to
`$RECK_DAEMON_URL/panes/$RECK_PANE_ID/agent-event` (or `/usage-sample`). The
daemon checks the HMAC against `pane.HookSecret` and checks the nonce against a
store with a ±60 s window.
(`daemon/internal/hooks/reck-claude-hook.sh:36-110`, `router.go:215,219,1149,1309`, `daemon/internal/http/hookauth.go`)

If the daemon is down, the POST fails and the event is lost.

### Sleep (hibernation)

`Pane.hibernate` SIGTERMs the child's process group, SIGKILLs it after 2 s
(`killGroupAsync`), and closes the master. The pane is parked as
`PaneStateHibernated` with the "Sleeping to save memory" banner, keeping the
same pane and the same subscribers. Input wakes it: `Restart` starts a new
child with `claude --resume <sid>`.
(`hibernate.go:91-199`, `:201-237`, `:241-270`, `pane.go:999-1034`, `manager_hibernate.go:167`)

A job like `sleep 600 &` started by Claude's Bash tool is in the chat's process
group, so **sleep kills chat jobs**. That stays as it is.

### Memory accounting

A chat's RSS is the sum over the chat's pid and all its descendants, read from
one `ps` table per tick. Memory-pressure sleep uses it.
(`memory_sleep.go:280-302`, `procs.go:29,49`)

### Restart today

1. On SIGTERM the daemon stops its background loops, runs
   `httpServer.Shutdown`, sends WS close 1001 ("going away"), then calls
   **`p.Kill()` on every pane**, then stops the launcher.
   (`main.go:641-731`, kill at `:717-719`)
2. Step 1 isn't the only killer. The master fd dies with the daemon, so the
   kernel hangs up the pty and the chat gets SIGHUP. And on Linux the unit sets
   no `KillMode`, so systemd's default, `control-group`, kills every process in
   the service cgroup: the launcher, all chats and all their jobs.
   (`ops/reck-stationd.service.tmpl`)
3. On start, `RestoreOrphans` walks the session index. Every `WasLive` entry
   without a live pane is resumed awake or registered dormant, depending on
   `Entry.Awake` and the memory guard. Restored panes get **new pane IDs**.
   (`main.go:598`, `manager.go:2090-2131`, `:2281`, `:2291-2490`, `sessions/sessions.go:62-116`)
4. The satellite reconnects after the 1001 close and lists the panes again.
   Tabs whose session did not come back become "session ended" placeholders.
   (`satellite/renderer/src/boot.ts:1656`, `:3166-3173`)

---

## 2. Options

### a. A small Go holder per chat (recommended)

A new binary, `reck-pane-holder`, with one process per running chat. It:

- starts the chat on a pty (as a session leader, as today) and is its parent,
  so it reaps the chat and knows the real exit code;
- always reads the master into its own ring buffer, so the chat never blocks on
  a full pty while no daemon is attached;
- listens on `<holder dir>/<pane-id>.sock` and serves one attached client at a
  time, with these messages: `hello` (versions, pid, state, size, opaque
  metadata, ring snapshot), `input`, `resize`, `signal` (to the group), the
  `output` stream, `exit`, `set-meta`, `detach` and `stop`;
- keeps the exit status after the chat exits until a daemon collects it or a
  timeout passes (for example 24 h), then exits.

It sits outside the daemon's kill path. On Linux it runs under
`systemd-run --user --scope --unit=reck-pane-<id> --collect`. On macOS it runs
in its own session, reparented to launchd when its parent goes.

### b. Extend `reck-pane-launcher`

Two shapes:

- **b1. The launcher process holds every pty.** One process for all chats; it
  keeps the master instead of handing it over. This is the cheapest, but one
  crash or one upgrade of that process ends every chat at once. It is also a
  child of the daemon today (inside its cgroup, stopped by `Launcher.Stop`).
  On the Mac, any change to the launcher binary risks its Accessibility grant.
- **b2. The launcher binary gets a `hold` mode.** One process per chat from the
  same binary. This is option a with different packaging. Every launcher change
  would also change the holder, the opposite of "tiny and stable", and it would
  touch the binary that carries the Mac's Accessibility grant.

### c. tmux / dtach / abduco

Run each chat inside an external multiplexer session and attach to it.

- **tmux** puts a full terminal emulator in the middle, and it rewrites escape
  sequences: OSC 777 (our approval detection), OSC 52, bracketed paste, focus
  and mouse reporting, keyboard protocols, image paste. Claude Code sees
  `$TMUX` and changes its behaviour. tmux isn't installed on macOS by default.
  Its strength, a real screen model for a perfect redraw, isn't worth that.
- **dtach / abduco** pass bytes through untouched and are tiny. But they have
  no scrollback (only a redraw request), no exit status, no pid and no
  metadata. Their protocol is fixed, so we can't extend it, and they are C
  programs we would have to ship for Linux and macOS.

### d. Pass the pty fds through a supervisor

- **systemd fd store** (`FileDescriptorStoreMax=`, `sd_notify FDSTORE=1`):
  systemd keeps the masters and hands them back on start. This survives a
  crash, but only on Linux, and the chats still have to move out of the service
  cgroup (or use `KillMode=process`). Nobody reads the pty while the daemon is
  down: output stops after one pty buffer and the chat blocks, with no ring.
  The chat's parent dies with the daemon, so the exit code is lost.
- **SCM_RIGHTS handoff** from the old daemon to the new one during a planned
  restart works on both OSes. It does **not** cover crashes, OOM kills or
  `kill -9`, and it needs the two daemons to overlap.

### e. Die and resume cleverly (the T3 Code model, section 3)

Let the chat die with the daemon. On start, resume it, tell the agent what was
cut off, and replay the saved scrollback. This is cheap and simple, but jobs
die by design.

### Comparison

| | a. Holder per chat | b1. Launcher holds all | c. tmux | c. dtach/abduco | d. fd store / handoff | e. Die + smart resume |
|---|---|---|---|---|---|---|
| Survives planned restart | yes | yes | yes | yes | yes | no, it is resumed |
| Survives daemon crash | yes | yes | yes | yes | fd store: Linux only; handoff: no | no, it is resumed |
| Chat's jobs survive | yes | yes | yes | yes | if moved out of the cgroup | **no** |
| Blast radius of a holder bug | one chat | all chats | all chats (one server) | one chat | n/a | n/a |
| Output while daemon is down | buffered in ring | buffered | kept on screen | lost (redraw only) | blocks after pty buffer | none (process gone) |
| Exit code after a crash | yes | yes | yes | no | no | n/a |
| Linux + macOS | both | both | needs install on Mac | needs install on both | fd store Linux only | both |
| Terminal fidelity | raw bytes, same as today | same | rewritten by tmux | raw bytes | raw bytes | old scrollback, new process |
| Mac Accessibility | launcher unchanged; needs the phase 8 check | launcher binary changes | own process tree | own process tree | n/a | unchanged |
| Complexity | medium (new binary + protocol) | medium | medium, plus escape-sequence surprises | low code, rigid | medium, OS-specific | low to medium |
| Cost per chat | one Go process, about 3-8 MB RSS (to measure) + ring | ~0 | shared server + history | well under 1 MB | ~0 | ~0 |
| Socket security | ours: 0700 dir, 0600 socket, peer-uid check | ours | tmux default socket dir, own rules | umask-based | n/a | n/a |
| Upgrade path | versioned protocol; old holders keep running | upgrade ends all chats | external | external | n/a | n/a |

Cost check: a Claude Code chat typically takes several hundred MB. A holder of
a few MB adds around 1-2 %.

### Security, whichever option

- Socket directory: `~/.reck/holders` on both OSes (as built; the first
  draft had `$XDG_RUNTIME_DIR/reck/holders` on Linux, but logind removes that
  dir when the user's last session ends without linger, orphaning every
  holder). Short enough for the 104-byte `sun_path` limit. Not `/tmp` or
  `$TMPDIR`: macOS removes files there after a few days without access.
- The directory is `0700`, created with `Mkdir` plus an `Lstat` check that we
  own it and it isn't a symlink. The socket is bound under `umask 077`, then set
  to `chmod 0600`, as the launcher already does.
- On every accept, the holder reads the peer's uid (`SO_PEERCRED` on Linux,
  `LOCAL_PEERCRED` on macOS, both in `golang.org/x/sys/unix`, already a
  dependency) and drops any peer that isn't its own uid.
- The daemon checks the holder's uid the same way, which guards against a
  squatted socket. It also checks that the peer pid equals the holder pid in
  `hello`.
- The hook secret stays inside the user's own processes. The daemon hands it to
  the holder as part of the opaque metadata and gets it back on reattach. Any
  same-uid process can already read it from the chat's environment, so this
  adds no exposure.

---

## 3. How T3 Code does it

T3 Code (`github.com/pingdotgg/t3code`, read at `fc171536`, 2026-12-04) is a
GUI over Claude Code, Codex and others. Its model is different from ours in a
way that matters.

**What they do**

- **Agents are headless, not terminals.** Claude runs through the Claude Agent
  SDK (`query()`, stream-json over pipes), and Codex runs as `codex app-server`
  (JSON-RPC over stdio). The conversation is stored event-sourced in SQLite, so
  the UI never depends on a live process to show history; it re-reads the
  stored events after reconnecting.
  (`apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts:1919`,
  `packages/effect-codex-app-server/src/client.ts`,
  `apps/server/src/orchestration-v2/EventStore.ts`, `ProjectionStore.ts`)
- **Agents deliberately die with the server.** Each Claude CLI is started by a
  small `/bin/sh` watcher in its own process group. The watcher kills the group
  when a pipe that only the server holds reaches EOF, "including when the server
  crashes". The pid is registered before launch, so a restarted server can reap
  anything the watcher missed.
  (`ClaudeAdapterV2.ts:427-505`)
- **Per-agent systemd scopes on Linux**, under the `app-t3code-agents.slice`
  slice, with a raised `oom_score_adj` and per-scope memory read from the
  cgroup. Agents are marked "must remain eligible for orphan cleanup"; only
  terminals are marked `survivesRestart`.
  (`packages/shared/src/AgentScope.ts:4-41,80-140`,
  `apps/server/src/process/agentScope.ts:24,470-515`)
- **On restart they resume and continue.** Recovery finds runs cut short by the
  restart, resumes the provider session, and automatically sends "Continue where
  you left off…" (and warns the agent not to repeat a state-changing command
  without checking it). Before that prompt it adds a note listing the background
  work and subagents the restart cancelled, so the agent can restart them.
  Loops are capped (3 continuations per 5 minutes).
  (`apps/server/src/orchestration-v2/RestartContinuation.ts:39-44,333`,
  `RestartBackgroundNote.ts:135-155`,
  `ProviderRuntimeRecoveryService.ts`)
- **Terminals** (node-pty, held by the server) save their scrollback to disk.
  After a restart, a new shell starts with the old history replayed, after a
  reset sequence that turns off inherited modes (alternate screen, mouse,
  bracketed paste, kitty keyboard).
  (`apps/server/src/terminal/Manager.ts:1260-1297`, `:2596`, `:3075`)

So T3 Code does **not** keep agents or their jobs alive across a server
restart. It makes dying cheap: the state lives in a database, and the agent is
resumed and told exactly what was lost.

**Does it fit us?**

Our chats are interactive Claude Code TUIs in a real terminal. The satellite
shows the terminal itself, and hooks, OSC 777, image paste and the stoplight
all hang off it. Switching to T3's headless model would mean replacing the
chat UI with a structured one, which is a different product. And the goal here
is that **jobs survive**, which T3 explicitly gives up. So **the recommendation
does not change**: a holder per chat.

**What we borrow**

| T3 idea | Use for us |
|---|---|
| Continue prompt plus a "these jobs were cancelled" note after an unplanned death | For chats that still end: the first deploy, the Mac until phase 9, a holder crash. When a chat that was mid-turn is resumed, show a one-click "Continue" in the satellite that sends T3's wording; never sent automatically (phase 7, decision 5). |
| Save scrollback and replay it with a mode reset | For resumed chats, the old screen stays visible above the new process instead of starting blank. Our sleeping banner already resets a few modes; adopt their fuller reset sequence (phase 7). |
| Per-chat systemd scope in a dedicated slice, memory from the cgroup | Matches our phase 3. Add a `reck-chats.slice` and read `memory.current` per scope (phase 7). |
| Watcher that kills the group when the owner's pipe closes, pid registered before launch | Not for chats on holders (they must outlive the daemon), but useful for summary forks (`SpawnDetached`), which should still die with the daemon. |

---

## 4. Recommendation

**Option a: one tiny `reck-pane-holder` per chat, station first.**

Why:

- It is the only option that keeps chats **and their jobs** through a crash on
  both Linux and macOS, keeps the real exit code, and buffers output while the
  daemon is away.
- A holder bug costs one chat, not all of them.
- Bytes pass through unchanged, so OSC 777 detection, bracketed paste, image
  paste and the satellite's xterm behave exactly as they do now.
- We own the protocol, so it can carry what we need (pid, exit code, pane
  metadata, versions) and can grow without breaking older holders.
- It needs **no change to `reck-pane-launcher`** (see below), so the Mac's
  Accessibility grant is untouched.

Shape of the change:

```
today:   daemon ── launcher ── claude                     (daemon holds pty master)
planned: daemon ── launcher ── holder ── claude ── jobs   (holder holds master)
         daemon <== unix socket ==> holder
```

### Starting a holder without changing the launcher

The launcher already runs any argv we send it. The daemon sends it a normal
`SpawnRequest` whose argv starts the holder:

- **Linux**: `systemd-run --user --scope --unit=reck-pane-<id> --collect --
  reck-pane-holder-v<N> …`. `systemd-run --scope` execs in place, so the holder
  keeps its pid and moves into its own scope, out of the daemon's cgroup. If the
  user bus can't be reached, the argv is the holder alone; the daemon logs a
  warning and reports in `/health` that this chat won't survive a restart.
- **macOS** (only after phase 8): `reck-pane-holder-v<N> …`, exec'd by the
  launcher with no disclaim. It inherits the launcher as its TCC responsible
  process, exactly as `claude` does today. (Phase 8 found that this holds
  only while the launcher runs, and that a local-mode Mac normally has no
  launcher (`install-local.sh` installs none): its chats are then attributed
  to the Satellite app. See
  [the Mac no-prompt check](../reference/mac-no-prompt-check.md).) **On macOS the daemon never starts a
  holder itself**: that would make `reck-stationd` the responsible process and
  could prompt. If the launcher is unavailable, the Mac uses today's path.

The launcher hands back the master of the small pty it gave the holder. The
daemon closes it at once. The holder ignores SIGHUP from that pty, points its
stdio at `/dev/null`, and runs the chat on its own pty, which is the one that
matters. `KillMode` stays `control-group`: holders are no longer in the
daemon's cgroup, and anything else the daemon leaves behind is still cleaned
up. `Launcher.Stop` already leaves the launcher's children running.

### How jobs a chat started stay alive

`sleep 600 &` is a child of the chat, which is a child of the holder, which is
in its own scope (Linux) or its own session (macOS). Stopping the daemon
touches none of them: there is no `p.Kill()` at shutdown and no cgroup kill,
and the holder holds the pty master, so there is no hang-up.

### Planned restart vs crash

| | Planned restart (SIGTERM) | Crash (panic, OOM kill, `kill -9`) |
|---|---|---|
| Daemon side | Sends WS close 1001 (as today). Sends each holder `set-meta` with a final snapshot (agent state, session, size), then `detach`. Does **not** kill panes. | The holder sees its connection drop. |
| Holder | Keeps reading into the ring. | Same. |
| Agent state on reattach | From the snapshot. | From the last `set-meta`. The daemon pushes one on every agent-state or session change, so it is at most one event stale. |
| Gap | Seconds. | About 2 s on the station (`RestartSec=2`, decision 2); seconds on the Mac. |
| On start | Reattach to every holder, then `RestoreOrphans` for the rest. | Same. |

On reattach, the daemon re-registers the pane with the **same pane ID** and
takes the hook secret, kind, project, session and launch env from the
metadata. It seeds the 64 KiB replay from the holder's ring and marks the agent
as ready, because the chat already sent `session_start` before the restart.
`RestoreOrphans` already skips entries whose `LastPaneID` is live
(`manager.go:2324`), so a reattached chat is not resumed twice. The satellite
needs no change: it reconnects after the 1001 close and finds the same pane
IDs.

Hook events fired during the gap would be lost. Phase 5 adds a small spool:
when the POST fails, the hook script writes the event to a file, and the daemon
replays it on reattach. Without that, a chat that finished its turn during the
gap could stay "working" until its next event.

With `RestartSec=2` the unit has no start limit (`StartLimitIntervalSec=0`,
phase 3): a limit of 3 starts in 120 s would leave the daemon, and every chat
not yet on a holder, down for good after a few seconds of failed starts.

### Mac app quit (decision 1, phase 9)

**Dropped with phase 9 (#306)**: quitting the app keeps ending local chats.
What follows was the plan.

The app's `will-quit` sends SIGTERM to the local daemon. With Mac holders on,
that is a planned restart: the daemon detaches and the chats keep running.
Opening the app again starts the daemon, which reattaches. The new
"Stop all local chats" menu item calls a local-daemon endpoint that puts every
local chat to sleep, which stops each chat and its jobs. The chats come back
asleep next time, the same as quitting today. Until phase 9, quitting behaves
as it does today.

### What still ends a chat

- **Sleep / hibernation**: unchanged, by design. It kills the chat and its
  jobs; waking starts a new holder.
- A holder crash (a bug, a panic, or the holder itself being OOM-killed).
- Reboot, logout, or the user manager stopping (Linux without linger).
- Closing the chat, removing its project, uninstalling.
- `systemctl --user stop 'reck-pane-*.scope'`, or killing processes by hand.
- "Stop all local chats" on the Mac.
- **On the Mac, a daemon restart**, for good: phase 9 was dropped (#306).
  Phase 7 makes this softer.

---

## 5. Migration and versions

### First deploy (decision 3)

The running daemon owns the current chats' pty masters and kills them on
SIGTERM. Nothing the new code does can save them, because the old binary does
the killing. So the first deploy of the holder-enabled daemon **ends current
chats once**, exactly like today's restarts: they come back via
`claude --resume`, and their jobs are lost. The user picks the time. From then
on, restarts keep chats.

The new daemon keeps working with no holders at all (the switch is off, or the
holder binary is missing): it uses today's launcher path.

### Version handshake (daemon ↔ holder)

- Frames are length-prefixed `kind + payload`, like `launcher/frame.go`.
- **Frozen core**: the holder's first frame (`hello`) carries
  `{protocol_major, protocol_minor, holder_version, capabilities[]}`. A `stop`
  frame (kill the group, exit) is defined in version 1 and never changes
  meaning. Any future daemon can always identify and stop any holder.
- Minor bumps only add frame kinds or optional fields. Both sides ignore what
  they don't know, as the launcher already does.
- A daemon supports the current major and the previous one. A holder with a
  major the daemon doesn't speak is reported in the log and in `/health` and
  left running. Its chat is shown as "running on an old holder, will restart on
  next sleep". It is never silently orphaned.
- The pane metadata blob is opaque to the holder: only the daemon writes and
  reads it, so adding fields to pane metadata never needs a holder change.

### Upgrading the holder itself

A running holder can't be swapped without ending its chat, so:

- Keep it tiny and boring: no dependencies beyond `creack/pty` and
  `x/sys/unix`, no config, no network, and a fuzzed frame parser.
- Install each holder build at a versioned path (`…/reck-pane-holder-v<N>`),
  always by write-then-rename. On macOS, overwriting a running signed binary in
  place gets the process killed by the kernel's code-signing check, so a `cp`
  over a live holder would end chats. Install scripts keep the last two
  versions.
- New chats start on the new holder. Old chats move over the next time they
  sleep and wake, which idle sleep does on its own. Since phase 10 the daemon
  also sleeps and wakes idle chats on old holders on purpose (below).

---

## 6. Phased plan

Each phase is one PR, ships on its own, and leaves chats working. **Phases 1-6
are everything the station needs, and none of them waits on the Mac.** The Mac
switch exists from phase 2 but stays off on macOS.

| # | PR | What | Tests |
|---|---|---|---|
| 1 | Holder binary | `daemon/internal/holder` (frames, versions, ring buffer, peer-cred check) and `daemon/cmd/reck-pane-holder`. The daemon doesn't use it yet. | Unit: frame round-trip and fuzz, ring wrap, version rules. Integration with real ptys: spawn `sh`; attach; input echo; `resize`, then `stty size`; detach and reattach gets the ring; child exits while detached, then its exit code is delivered; a second attach replaces the first; an other-uid peer is rejected (skipped unless root); socket dir 0700, socket 0600. |
| 2 | Pane backend seam | Put the pty behind a small interface in `pane.go` (write, resize, signal group, output, exit, pid) with three implementations: direct, launcher (today's) and holder. Switch `--pane-holder=off\|on`, off by default everywhere. On darwin, holders are refused unless the launcher is up. | The existing pane, hibernate and manager tests run against all three backends (table-driven). |
| 3 | Station: out of the kill path | Holders started through the unchanged launcher, wrapped in `systemd-run --user --scope`, with the fallback. The station install script ships the versioned holder by rename and checks linger. Unit file: `RestartSec=2`. | Linux integration: the holder's `/proc/<pid>/cgroup` is `reck-pane-<id>.scope` (skipped without a user bus); the holder survives `Launcher.Stop`. |
| 4 | Detach and reattach | Shutdown detaches instead of calling `p.Kill()`. Boot scans the holder dir, reattaches with the same pane IDs and metadata, then runs `RestoreOrphans`. `set-meta` on every session switch and agent-state change. Stale sockets are removed, holders for unknown projects are stopped, and incompatible holders are reported. | Manager level: create a pane, drop the Manager, build a new one on the same holder dir. Expect the same ID, a replay that contains the earlier output, input that reaches the child, and the child's background `sleep` pid still alive. Restart e2e (Go, build tag `e2e`, run on Linux): run the real `reck-stationd` with a fake `claude` script in a temp HOME, SIGTERM it, start it again, check over HTTP/WS; then the same with SIGKILL. |
| 5 | Missed events | Hook and statusline scripts spool to `<holder dir>/spool/<pane>.jsonl` when the POST fails. The daemon replays the spool on reattach; it can trust it because the dir is 0700. | Unit: spool parse and replay order. Integration: the POST fails, the spool is written, reattach applies the `Stop` event, and the stoplight goes green. |
| 6 | Station on | `--pane-holder=on` by default on Linux. Docs; `/health` shows the holder count and versions; uninstall stops holders. **First deploy happens here** (decision 3). | Full Go suite, both satellite e2e suites (`test:e2e` and `test:e2e:electron`), the manual station check below. |
| 7 | Softer resume (from T3) | For chats that still end: save scrollback and replay it with a full mode reset; a one-click "Continue" button for chats cut off mid-turn, which sends nothing until clicked (decision 5); `reck-chats.slice` with per-scope `memory.current`. Helps the Mac without holders. | Unit: mode-reset suffix and history trimming; Manager test: a pane resumed after restart shows the old scrollback and offers Continue only if it was mid-turn; no input reaches the chat until Continue is clicked. |
| 8 | Mac no-prompt check | Manual, no user-facing change (procedure below). It decides whether phase 9 happens. **Not run: it can't be done safely** ([result](../reference/mac-no-prompt-check.md), #306). | The check itself. |
| 9 | Mac holders on (only if phase 8 passes). **Dropped** (decision 4). | `--pane-holder=on` on darwin, the holder in the Mac install, app quit keeps chats, and the "Stop all local chats" menu item. | Go suite; `test:e2e:electron` (quit and reopen reattaches; the menu item puts chats to sleep); repeat the phase 8 check on the release build. |
| 10 | Optional (done, #295; off by default) | Sleep and wake idle chats on old holders on purpose. | Unit; Manager tests with real in-process holders; a station e2e across a holder install. |

### Notes for phase 4 (from phase 2, #251)

- **`detached{replaced}` leaves a holder without a pane.** When another
  client attaches, the phase 2 backend ends the pane (-1) and does not stop
  the holder, because the holder is no longer ours. With only one daemon
  that should never happen. If it does, the holder and its chat keep running
  with no pane, until something stops them or the boot scan finds them.
  Phase 4's boot scan must treat such a holder like any other unclaimed
  holder: reattach it if its meta names a known project, otherwise stop it.
- **Shutdown must detach, not stop.** Today a closed connection makes the
  backend reattach at once. Phase 4 needs a "detaching" state that suppresses
  the reattach, and must send `detach` rather than calling `prepareStop`.
- **Reattach after a restart** can reuse `holderBackend`: build it from a dial
  instead of a start, with nothing delivered yet. The replay trimming (attach,
  then `state?`; the replay ends at `total_bytes` minus the output that came
  before the state) already handles a first attach.
- **The meta** is versioned JSON (`holderPaneMeta`, v=1) and is a same-uid
  secret, because it holds the hook secret. The orchestrator token is left
  out, so a reattached orchestrated pane needs a fresh one. Push updates with
  `holderBackend.SetMeta`; a change made while reconnecting is sent on the
  next attach.
- **A holder this daemon did not start** has no known process (`Pid`, `Gone`).
  `forceKill` and the early "exited before listening" check need it. The pid
  from the holder's hello can stand in.
- **`Wait` returns only once the holder is gone.** That is what lets a wake
  reuse the pane id and socket path; keep it.

### Notes for phases 4-6 (from phase 3, #259)

- **A holder is no longer the daemon's child** on a station with systemd:
  `holderProcess.Gone` is nil and `Pid`/`holderPid` (from `hello`) stand in,
  guarded by `holderProcAlive` (pid still leads its own group). A backend
  built from a dial (phase 4 reattach) has the same shape, so `forceKill`
  and `killHolderProcess` already work for it.
- **Launcher stop no longer touches holders**: the daemon closes the
  launcher's control connection and the small pty right after `hello`, so
  `PaneHandle`'s orphan reap never fires for a holder. Shutdown still calls
  `p.Kill()` on every pane until phase 4 replaces it with detach.
- **Ending a holder cleans up through the host** (`holderEnder`): after a
  stop we asked for (close, delete, sleep) or a collected exit, and before
  `Wait` returns, the scope is stopped (ending jobs that left the chat's
  session) and, on a close or delete, the log is removed. Phase 4's
  **detach must not set `stopping`**, or it would stop the scope. A
  dial-built backend should set `proc.unit` so cleanup and the cgroup check
  in `holderProcAlive` work. A scope left by a daemon that died first is
  stopped at the pane's next start (`clearStale`); phase 4's boot scan may
  stop scopes whose holder socket is gone, and phase 6's uninstall should
  `systemctl --user stop 'reck-pane-*.scope'`.
- **Start fallbacks**: at enable, a throw-away `<prefix>probe-<rand>.scope`
  must start, else holders are plain children. Per start, a systemd-run that
  exits early is retried once in a scope after `stop` + `reset-failed` when
  the unit name is taken, otherwise the chat starts as a plain child.
- **Phase 4 is in** (#261): holders that survive a restart are reattached
  at boot before RestoreOrphans (and before the orchestrator's first
  round), so the switch may be turned on (phase 6). With it off, the boot
  stops holders an earlier run left.
- **`/health` (phase 6)** can report `pty.PaneHolderScopes()`: whether new
  holders get scopes, and why not.
- **No start limit**: `StartLimitIntervalSec` sat in `[Service]`, where
  systemd ignores it (10 s applied). It is now `StartLimitIntervalSec=0` in
  `[Unit]`, which takes effect on the next install.

### Notes for phases 5-6 (from phase 4, #261)

- **Boot order**: `bootPaneHolders` (main) runs the scan once, before the
  orchestrator's first round and before RestoreOrphans; `Controller.Run`
  calls `ReattachHolders` first as well (a no-op the second time).
- **Incompatible or unreachable holders** are kept in `heldElsewhere`:
  RestoreOrphans skips their chats and a resume is refused with
  `ErrHeldElsewhere`. Closing (archiving) or removing the project stops
  them; `Manager.StopHeldElsewhere(id)` is there for a phase-6 control
  (a button next to `/health`'s `pane_holders.incompatible`).
- **Reattached launch env** is only what the orchestrator's resolver gives
  back (its token, by digest); the meta's `launch_env` is not reused, so a
  woken satellite chat starts without the extra env of its first launch.
- **Set-meta** is asynchronous (latest wins) and every set-meta or detach
  write is bounded (2 s); a stalled holder is let go.
- **Switch off after on**: the boot stops every holder left in the dir
  (scope and log too) before RestoreOrphans (`StopLeftoverHolders`).
- **Phase 5 is in** (#266): see below.
- **Phase 6 is in** (#268): holders on by default on a Linux station; see
  "Notes for phases 7-10".

### Notes for phase 6 (from phase 5, #266)

- **The spool**: holder panes get `RECK_EVENT_SPOOL=<holder dir>/spool/<pane>.jsonl`
  (`daemon/internal/hookspool`). The claude, codex and statusline scripts
  append a failed POST there (curl failed: refused or timed out; an HTTP
  error is not spooled). 0700 dir, 0600 file, 1 MiB cap (usage samples
  dropped first), 64 KiB per line (a larger event is dropped), flock wait
  at most 1 s. Direct panes never get the variable, so with the switch off
  nothing changes.
- **Replay**: right after each reattach (boot scan), 5 s after the HTTP
  server starts (hooks fired during boot), then every 30 s and after any
  live event from a pane with a spool (`DrainHolderSpools`,
  `DrainSpoolAfterLiveEvent`), so a POST that timed out but arrived is
  deduplicated while its nonce is in the live window. Through
  `Server.ReplaySpool`, i.e. the live handlers' code minus the ±60 s
  window: HMAC with the pane's secret, nonce not seen live, project match.
  Replayed nonces go into the live nonce store's own set (not its per-pane
  cap); the same event arriving live afterwards (a request that sat in
  the listen backlog during boot) is answered `200 {"duplicate":true}` and
  not applied again. Events keep their fire time (`replayed: true` in
  `/panes/{id}/events`). Every event is replayed for its side effects
  (codex thread, session switch, event log); one older than the pane's
  last applied event (`last_event_ms`, pushed to the meta within 1 s of
  any event) does not move the agent state. Only the newest usage sample
  of a drain is replayed, stamped at replay time (the ingester's rate gate
  runs on its own clock). A drain waits at most 2 s for a writer's lock,
  else leaves the lines for the next drain.
- **Known limits**: (L1) a same-uid process can copy a spool line and put
  it back after a restart, when the in-memory dedup is gone; it could
  equally read the pane's hook secret, so this adds nothing a same-uid
  attacker lacks. (L5) order and staleness use wall-clock ms: a backwards
  clock step during a gap can order spooled lines wrongly or mark fresh
  ones stale (they are still applied, minus the state change).
- **The scripts are installed by the daemon at start** (`EnsureInstalled`
  rewrites a changed shim), so the first deploy (phase 6) ships them; a
  chat started before that deploy runs the old script until its hooks are
  re-read (Claude reads the file on every hook, so at once).
- **Cleanup**: spools go with the holder's log on a final end, in the boot
  sweep (`SweepHolderLogs`) for panes that no longer exist, and with the
  switch off (`StopLeftoverHolders`). Phase 6's uninstall should remove
  `<holder dir>/spool`.
- **`/health`** could report spooled lines applied/stale/invalid at the
  last boot (logged now as "replayed events missed while no daemon was up").
- **Phase 4 review lows fixed here**: the session-switch crash window
  (a not-live row with a live sibling on the same pane is adopted under the
  sibling), the wake crash window (a user sleep older than the holder's
  start is ignored), and switch-off leftovers (stopped in parallel; an
  unreachable one keeps its host so `StopHeldElsewhere` works with the
  switch off).

### Notes for phases 7-10 (from phase 6, #268)

- **Default.** `--pane-holder` defaults to `auto`: on for `--mode=station`
  on Linux, off on macOS and for a local daemon; `on` is still refused on
  macOS. Phase 9 changes `resolvePaneHolderMode` (`daemon/cmd/reck-stationd/
  pane_holder.go`) for darwin. Enabling also checks that the holder binary
  is an executable file; a failed enable gives new chats daemon-held ptys
  but still reattaches the running holders (see "Env and degraded mode").
- **`/health`** always has `pane_holders` now: `enabled`, `scoped` and
  `scope_note`, `count` and `versions` (from each holder's hello),
  `reattached`, `incompatible`, `unreachable`, and `spool` (`applied`,
  `stale`, `invalid`, `usage_dropped` since start). A satellite control for
  phase 7 can read it.
- **Env and degraded mode** (pre-deploy review): `RECK_PANE_HOLDER=off|on|auto`
  in `~/.config/reck/.env` sets the switch when no flag is given (survives a
  reinstall). A failed enable is not "off": the running holders are still
  reattached (`pty.AdoptPaneHolders`, adopt only), `/health` says
  `degraded`; only an explicit off stops leftovers. Holder logs are capped
  at 5 MiB.
- **Stopping a holder left alone**: `POST /pane-holders/{pane_id}/stop`
  (daemon bearer; orchestrator tokens get 401; 404 for a pane with none).
- **Uninstall** stops holders through their sockets (`reck-stationd
  stop-pane-holders`), then `reck-pane-*.scope`, and removes
  `~/.reck/holders`; `--dry-run` shows the steps.
- **Phase 5 review lows fixed**: the stale-replay decision is taken with
  the state change under `p.mu`, against the newest event time that set the
  state (`state_at_ms` in the meta; older metas fall back to
  `last_event_ms`); a drain that races a pane's close skips it;
  `ErrHookDuplicate` is a sentinel, not a `HookAuthError` with code 200.

### Manual check on the station (after phase 6)

```sh
# 1. In the satellite, open a chat and ask Claude to run:
#      sleep 600 & echo "JOB=$!"
#    Note the JOB pid. Then ask for a long reply (e.g. "count to 400, one per line").

# 2. While it is still replying:
systemctl --user restart reck-stationd

# 3. The job and the chat are alive, each chat in its own scope:
ps -o pid,ppid,pgid,etime,cmd -p "$JOB"
systemctl --user list-units 'reck-pane-*'
pgrep -af reck-pane-holder

# 4. The daemon reattached instead of resuming:
journalctl --user -u reck-stationd -n 100 | grep -E 'reattach|restore-orphans'

# 5. Private sockets:
stat -c '%a %U %n' ~/.reck/holders ~/.reck/holders/*.sock
#    expect 700 for the dir, 600 for each socket

# 6. In the satellite: same tab, no "session ended", the reply continued
#    (lines written during the restart are there), typing a message works,
#    the stoplight turns green when the reply ends.

# 7. Crash variant: kill only the main daemon process; systemd restarts it after ~2 s. Repeat 3-6.
systemctl --user kill --kill-whom=main -s SIGKILL reck-stationd

# 8. Sleep is unchanged: put the chat to sleep from the satellite, then
ps -p "$JOB" || echo "job gone (expected)"
pgrep -af reck-pane-holder   # that chat's holder is gone
```

### Phase 8: the Mac no-prompt check

**Result (2026-12-06, #306): not run, because it can't be done safely.**
Details and the measurements are in
[docs/reference/mac-no-prompt-check.md](../reference/mac-no-prompt-check.md).
In short:

- The launcher could start a holder without any change. But on the Mac in
  use, no launcher is installed. The local daemon, which the Satellite app
  starts, starts chats itself, so their TCC responsible process is the
  Satellite app. Starting holders through a launcher would bring in a new
  identity without a grant, which prompts by construction.
- A process whose responsible process exits becomes its own responsible
  process (measured). The launcher exits at every daemon stop, and phase 9
  exists to let chats outlive the app. So a chat that survives the restart
  loses the process its grant comes from.

So phase 9 is dropped, and the Mac keeps daemon-held ptys (decision 4). The
procedure below is kept for reference only.

**Goal.** Prove that chats running under a holder keep working under the
launcher's **existing** Accessibility grant, with no prompt and no new entry,
including after the daemon and the launcher restart.

**Before you start**

- The Mac already has `reck-pane-launcher` enabled under System Settings ›
  Privacy & Security › Accessibility. Take a screenshot of that list.
- Record the launcher's identity. It must be identical at the end:
  ```sh
  L=/usr/local/bin/reck-pane-launcher   # or the path /health reports
  shasum -a 256 "$L"; codesign -dv --verbose=4 "$L" 2>&1 | grep -E 'CDHash|Identifier|TeamIdentifier'
  ```
- Install the candidate build the normal way (the install script or the app),
  never as an ad-hoc daemon run from a terminal. Only the daemon and the new
  `reck-pane-holder-v<N>` change. **If the launcher's hash differs, stop**:
  the build is wrong.
- Turn the switch on for the local daemon only (`--pane-holder=on` in the
  plist or app setting), then restart the app.

**Run**

1. In a second terminal, record TCC decisions:
   `log stream --style compact --predicate 'subsystem == "com.apple.TCC"' > ~/tcc-check.log`
2. In a local chat, ask Claude to run an Accessibility-gated command:
   `osascript -e 'tell application "System Events" to get name of every UI element of window 1 of process "Finder"'`
   (open a Finder window first). Also run whatever AX tool you normally use from
   chats (for example a computer-use MCP call).
3. Confirm in `ps -o pid,ppid,command -ax | grep -E 'reck-pane-(holder|launcher)|claude'`
   that `claude` is a child of `reck-pane-holder`.
4. Quit the Satellite app and open it again; the daemon and the launcher
   restart. In the same chat (now reattached, its holder reparented to
   launchd), run step 2 again. Then open a new chat and run step 2 there.
5. Reboot is not needed.

**What "no prompt" looks like** (all must hold)

- No dialog of the kind "… would like to control this computer using
  accessibility features", at any step.
- The Accessibility list is the same as in the screenshot: no new entry, and
  `reck-pane-launcher` still on.
- Every `osascript` call prints the UI elements. It doesn't fail with
  "not allowed assistive access" (-1719 / -25211).
- `~/tcc-check.log` shows the requests attributed to `reck-pane-launcher` as
  the responsible process, allowed, with no prompting entries for any other
  binary (`reck-pane-holder`, `reck-stationd`).
- The launcher's hash and CDHash are unchanged.

**If anything fails: roll back**

1. Dismiss the dialog with **Don't Allow** (never Allow).
2. Turn the switch off (`--pane-holder=off`) and restart the app. The Mac is
   back on daemon-held ptys. Chats that were on holders end once and are
   resumed, as after any restart today.
3. If an entry appeared in the Accessibility list for anything other than the
   launcher, remove it with the minus button. Leave the launcher's entry alone.
4. Record the result in this doc. Phase 9 does not ship, and the Mac stays on
   today's behaviour (decision 4). Nothing on the station changes.

The check is the one moment a prompt could show up, so the user runs it
knowingly. If the user would rather not run it at all, phase 9 is dropped.

---

### Notes for phase 10 (#295)

What it does: once a minute the station daemon looks for a Claude chat on
a holder whose build (from its hello) differs from the build the daemon
would start now (`<holder bin> --version`, cached by path, size and mtime).
It puts at most one such chat to sleep (the usual hibernate path) and
wakes it at once (the usual `WakePane` path); the wake lands on the
current holder, same pane id, same session. Code: `daemon/internal/pty/
holder_upgrade*.go`, the guard in `daemon/internal/orchestrator/
holder_upgrade.go`, the route in `daemon/internal/http/holder_upgrade.go`.

A chat is moved only when all of these hold (checked again under the
pane lock at the moment of sleep, as for idle sleep):

- its hooks reported the agent idle (not merely unknown); no open
  prompt; no unsubmitted typed text;
- no client has it open (no subscriber), and no input for 10 minutes
  whatever the idle setting (focus and mouse reports are input);
- no input, no write to its transcript or to any subagent transcript
  (`<session>/subagents/*.jsonl`, where background subagents write) for
  the idle time (default 30 min), and no output for 2 minutes. The
  subagent transcripts count for idle sleep too (`lastActivity`), so a
  running background subagent also keeps a chat from idle sleep;
- not kept awake by the user;
- nothing runs in the chat besides the holder, Claude and its helpers. A
  helper descends from Claude through a direct child that is not a
  shell, and every process on the way has its stdin on a pipe or socket
  and started within 90 s of Claude (MCP servers start 33-53 s after it
  on the station), and before this run's first prompt (the
  UserPromptSubmit hook, or the transcript's first user line of this
  run): a tool that prompt ran could start a long-lived child on a pipe
  as early as that. A chat woken by typing therefore holds its MCP
  servers as jobs and is not moved until its next sleep. The Bash tool's commands and their background jobs sit
  on `/dev/null`; what an MCP tool starts (dev server, browser, kernel)
  inherits a pipe but starts later; a server restarted later (`/mcp`, a
  lazy language server) too: all of those count as jobs, and so does
  anything whose stdin or start can't be read. Members of the scope's
  sub-cgroups count; a descendant of the holder outside the scope (Claude
  Code can move tools and MCP servers to cgroups of their own) is a job;
  a scoped holder whose scope can't be listed is held back. A process
  outside the scope is logged once per pane;
- this run of Claude (transcript lines after the last one stamped before
  it started) scheduled nothing that lives only in memory (a CronCreate
  without `durable: true`, a ScheduleWakeup in the last 24 h), used no
  permission mode other than the one a wake starts with (from the resume
  argv: `--permission-mode`, `--dangerously-skip-permissions`, else the
  settings' `permissions.defaultMode`, else `default`) and used no
  `/model` or `/add-dir`. The scan is cached by the transcript's size,
  mtime and the run's start, and only lines holding a key it looks for
  are decoded: a wake resumes with the
  launch flags and would drop or reset those. Lost anyway, as on any
  sleep: approvals given "for this session", and a mode switched after
  the last message (no record yet);
- a dry run of the resume plan works (the chat has a session to resume).

Orchestrators (hidden `__` projects, kept awake by the daemon): moved
only after their own idle time (default 120 min; 0 = never), and never
while the orchestrator has work in flight: a pending report, or a turn it
started in another chat that is still working, waiting for attention or
has a prompt open. An unclaimed orchestrator pane is held. Their flags
and token come from the pane's launch env, as on any wake.

Where it stays off: macOS; holders off or degraded (adopt-only); the
current build unknown or the binary missing (a wake would fall back to a
daemon-held pty). Holders held by another daemon are not panes and are
never touched.

Pacing and failures: one chat at a time, then a gap (default 5 min). A
chat whose wake lands on another build is not tried again for that
build. A wake that cannot start a holder at all keeps the chat asleep
(the usual line; the next input wakes it) and pauses upgrades to that
build until another install changes the binary; `/health`
(`upgrades_paused`) and the settings block say so.

Visible: the upgrade's sleep writes only the mode reset, no "Sleeping"
line; the sleep record says `holder_upgrade` ("moving to the updated chat
helper"). Phase 7's "resumed" separator and Continue offer hang off new
panes resuming a chat, not off waking the same pane, so the upgrade shows
neither. `/health` `pane_holders` has `current`, `pending_upgrade`,
`upgraded`, `upgrade_failed`; the log has `holder upgrade:` lines.

Settings: `GET/PUT /settings/holder-upgrade` (daemon token only), saved in
`<config dir>/holder-upgrade.json`: on/off (default **off**: some work
can't be seen from outside, and a sleep ends it; the owner decides), idle minutes
(5-1440), orchestrator idle minutes (0 or 30-10080), gap (1-240). In the
satellite: one block per host under the sleep setting; the Mac's block
says it has no helpers. `--holder-upgrade-minute` (default 1m, 0 = off)
sets the check interval and the minute unit, for tests.

## 7. Risks and open questions

### Risks

| Risk | Mitigation |
|---|---|
| macOS TCC: a holder may not keep the launcher as its responsible process once the launcher exits, and Accessibility could prompt or fail. | **Kernel side confirmed during the phase 8 investigation** (an orphan becomes its own responsible process; tccd's decision was not observed, because that needs the step that could prompt): Mac holders stay off for good, and the Mac keeps today's behaviour. The launcher binary is never changed for this work. |
| Replacing a running holder binary in place kills it on macOS. | Versioned paths, rename-only installs (phases 3 and 9). |
| `systemd-run --user` needs the user bus, and the user manager must outlive logins (linger). | Fallback spawn with a warning; `/health` lists chats that won't survive a restart; the install script checks linger. |
| `RestartSec=2` reaches the start limit fast in a crash loop. | Chats keep running in holders; restart the unit by hand once fixed (section 4). |
| The raw replay ring can start in the middle of an escape sequence, so a reattached tab may show a few garbage characters. | Same as today's reconnect. Trim the snapshot to a safe boundary, and nudge a redraw with a resize, which makes Claude Code repaint. |
| A holder bug ends a chat. | Small code, a fuzzed parser, real-pty tests, and holders change rarely. Phase 7 makes the resume softer. |
| Hook events are lost during the gap. | Phase 5 spool (in, #266): spooled by the scripts, replayed on reattach. |

### Open questions

None. All questions are answered in the Decisions section.
