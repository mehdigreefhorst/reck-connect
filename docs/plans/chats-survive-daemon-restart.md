# Chats that survive a daemon restart

Status: design only, nothing implemented yet
Branch: `docs/chats-survive-restart` (written against `main` at 9c41131)

## Goal

Restarting `reck-stationd` must not end any chat, or any job a chat started
(background imports, dev servers, `sleep 600 &`). After the restart the
satellite and the orchestrator reconnect to the same chats, with the same pane
IDs, and the output that happened meanwhile.

Today every restart ends every chat. The satellite shows "session ended", the
daemon resumes the Claude sessions with `claude --resume`, and everything the
chats had started is gone.

## TL;DR

- Give each chat its own small **pane holder** process (`reck-pane-holder`,
  Go, a few hundred lines). The holder owns the pty and the chat's process, and
  talks to the daemon over a private unix socket.
- Start holders **outside the daemon's kill path**: in their own systemd scope
  on Linux, in their own session (spawned through the existing
  `reck-pane-launcher`) on macOS.
- On shutdown the daemon **detaches** from holders instead of killing panes. On
  start it **reattaches** to every holder it finds, before the existing
  `RestoreOrphans` runs, so those chats are not resumed a second time.
- Sleep (hibernation) stays exactly as it is: stop the process, resume it
  later. Each wake starts a new holder, which is also how old holders get
  replaced after a holder upgrade.
- The first deploy still ends current chats once. After that, restarts and
  crashes of the daemon do not.

---

## 1. How it works today

### Spawning a chat

| Step | Where |
|---|---|
| Daemon starts `reck-pane-launcher` once at boot (macOS: `posix_spawn` with TCC "disclaim", so Accessibility grants attach to the launcher binary; Linux: plain child with `Setsid`). Socket under `/tmp/reck-pane-launcher-<nonce>.sock`, 0600, umask set before bind. | `daemon/cmd/reck-stationd/main.go:326-345`, `daemon/internal/launcher/launcher.go:35-101`, `daemon/internal/launcher/spawnattrs_other.go`, `daemon/cmd/reck-pane-launcher/main.go:49-59` |
| Per pane, the daemon dials the launcher and sends a `SpawnRequest` (argv, env, cwd, size). | `daemon/internal/pty/pane.go:438-470`, `daemon/internal/launcher/spawn.go:75` |
| The launcher runs `pty.StartWithSize` (child becomes session + group leader with the pty as controlling terminal), sends the **pty master fd** back via `SCM_RIGHTS`, then **closes its own copy**. | `daemon/cmd/reck-pane-launcher/main.go:95-151` |
| The launcher keeps the child as its own child: it calls `cmd.Wait` and sends `ExitNotice`; the daemon may send `KillRequest`. | `daemon/cmd/reck-pane-launcher/main.go:153-210`, `daemon/internal/launcher/protocol.go` |
| Without a launcher (empty `--pane-launcher`, tests) the daemon spawns directly. | `daemon/internal/pty/pane.go:471-482` |
| The child's env carries `RECK_PANE_ID`, `RECK_PROJECT_ID`, `RECK_DAEMON_URL` and a per-pane HMAC secret `RECK_HOOK_SECRET`. | `daemon/internal/pty/pane.go:172`, `:416-425`, `daemon/cmd/reck-stationd/main.go:552` |

So the launcher is already a separate process that parents the chat, but the
**only copy of the pty master lives in the daemon**.

### Output, scrollback, input, resize

| What | Where |
|---|---|
| `readLoop` reads the master in 4 KiB chunks, appends to a 64 KiB raw-byte ring (`replayBuffer`), detects OSC 777 (approval prompt), fans out to WS subscribers (slow ones are dropped). | `pane.go:520-561`, ring `pane.go:370`, `:1349-1392` |
| A WS client gets `hello{replay, cols, rows, stoplight}` then live `output` frames. | `daemon/internal/ws/handler.go:153-166` |
| Input: WS `input` goes through `Manager.DeliverInput` (wakes a sleeping pane), HTTP `POST /panes/{id}/input` likewise; both end in `Pane.Write` on the master. | `ws/handler.go:229`, `daemon/internal/http/router.go:231`, `daemon/internal/pty/manager_hibernate.go:94`, `pane.go:819` |
| Resize: `Pane.Resize` → `pty.Setsize` on the master (no-op if unchanged). | `ws/handler.go:250`, `pane.go:847` |

### Agent events and usage samples

Claude hooks run `reck-claude-hook.sh` / `reck-statusline.sh`, which sign a
POST with `RECK_HOOK_SECRET` and send it to
`$RECK_DAEMON_URL/panes/$RECK_PANE_ID/agent-event` (or `/usage-sample`),
`curl --max-time 2`. The daemon checks the HMAC against `pane.HookSecret` and a
nonce store with a ±60 s window.
(`daemon/internal/hooks/reck-claude-hook.sh:36-110`, `router.go:215,219,1149,1309`, `daemon/internal/http/hookauth.go`)

If the daemon is down, the POST fails and the event is lost.

### Sleep (hibernation)

`Pane.hibernate` SIGTERMs the child's process group, SIGKILLs it after 2 s
(`killGroupAsync`), closes the master, and parks the pane as
`PaneStateHibernated` with the "Sleeping to save memory" banner. Same pane, same
subscribers. Input wakes it: `Restart` starts a new child with
`claude --resume <sid>`.
(`hibernate.go:91-199`, `:201-237`, `:241-270`, `pane.go:999-1034`, `manager_hibernate.go:167`)

Because `sleep 600 &` started by Claude's Bash tool is in the chat's process
group, **sleep kills chat jobs**. That stays as it is.

### Memory accounting

Per-chat RSS = sum of RSS over the chat pid and all its descendants, from one
`ps` table per tick. Used by memory-pressure sleep.
(`memory_sleep.go:280-302`, `procs.go:29,49`)

### Restart today

1. SIGTERM → stop background loops, `httpServer.Shutdown`, WS close 1001
   ("going away"), then **`p.Kill()` on every pane**, then stop the launcher.
   (`main.go:641-731`, kill at `:717-719`)
2. Even without step 1: the master fd dies with the daemon, so the kernel
   hangs up the pty and the chat gets SIGHUP. On Linux the unit has no
   `KillMode`, so the default `control-group` also kills every process in the
   service cgroup, which includes the launcher, all chats and all their jobs.
   (`ops/reck-stationd.service.tmpl`)
3. On start, `RestoreOrphans` walks the session index: every `WasLive` entry
   without a live pane is resumed awake or registered dormant (per
   `Entry.Awake` and the memory guard). Restored panes get **new pane IDs**.
   (`main.go:598`, `manager.go:2090-2131`, `:2281`, `:2291-2490`, `sessions/sessions.go:62-116`)
4. The satellite reconnects on 1001 and re-lists panes; tabs whose session did
   not come back become "session ended" placeholders.
   (`satellite/renderer/src/boot.ts:1656`, `:3166-3173`)

---

## 2. Options

### a. A small Go holder per chat (recommended)

A new binary `reck-pane-holder`. One process per running chat. It:

- starts the chat on a pty (session leader, as today) and is its parent, so it
  reaps it and knows the real exit code;
- always reads the master into its own ring buffer, so the chat never blocks on
  a full pty while no daemon is attached;
- listens on `<holder dir>/<pane-id>.sock` and serves one attached client at a
  time: `hello` (versions, pid, state, size, opaque metadata, ring snapshot),
  `input`, `resize`, `signal` (to the group), `output` stream, `exit`,
  `set-meta`, `detach`, `stop`;
- after the chat exits, keeps the exit status until a daemon collects it (or a
  timeout, e.g. 24 h), then exits.

It is placed outside the daemon's kill path: on Linux with
`systemd-run --user --scope --unit=reck-pane-<id> --collect`, on macOS by
`setsid` from the launcher (so it is in no launchd job's process group and is
reparented to launchd when its parent goes).

### b. Extend `reck-pane-launcher`

Two shapes:

- **b1. The launcher process holds every pty.** One process for all chats; it
  keeps the master instead of handing it over. Cheapest, but one crash or one
  upgrade of that process ends every chat at once, and today it is a child of
  the daemon (inside its cgroup, stopped by `Launcher.Stop`).
- **b2. The launcher binary gets a `hold` mode.** One process per chat, same
  binary. This is option a with different packaging: the holder would change
  every time the launcher changes, which is the opposite of "tiny and stable".

### c. tmux / dtach / abduco

Run each chat inside an external multiplexer session and attach to it.

- **tmux** is a full terminal emulator in the middle. It rewrites escape
  sequences: OSC 777 (our approval detection), OSC 52, bracketed paste, focus
  and mouse reporting, keyboard protocols, image paste. Claude Code sees
  `$TMUX` and changes behaviour. Not installed on macOS by default. Its strength
  (a real screen model for perfect redraw) is not worth that.
- **dtach / abduco** pass bytes through untouched and are tiny, but: no
  scrollback (only a redraw request), no exit status, no pid, no metadata, a
  fixed protocol we cannot extend, and a C dependency we have to ship for
  Linux and macOS.

### d. Pass the pty fds through a supervisor

- **systemd fd store** (`FileDescriptorStoreMax=`, `sd_notify FDSTORE=1`):
  systemd keeps the masters for us and hands them back on start. It does survive
  a crash, but only on Linux, and the chats must still be moved out of the
  service cgroup (or `KillMode=process`). Nobody reads the pty while the daemon
  is down: output stops after one pty buffer and the chat blocks; no ring.
  The chat's parent dies with the daemon, so the exit code is lost.
- **SCM_RIGHTS handoff** old daemon → new daemon during a planned restart:
  works on both OSes, but **not for crashes**, OOM kills or `kill -9`, and
  needs the two daemons to overlap.

### Comparison

| | a. Holder per chat | b1. Launcher holds all | c. tmux | c. dtach/abduco | d. fd store / handoff |
|---|---|---|---|---|---|
| Survives planned restart | yes | yes | yes | yes | yes |
| Survives daemon crash | yes | yes | yes | yes | fd store: Linux only; handoff: no |
| Blast radius of a holder bug | one chat | all chats | all chats (one server) | one chat | n/a |
| Output while daemon is down | buffered in ring | buffered | kept on screen | lost (redraw only) | blocks after pty buffer |
| Exit code after a crash | yes | yes | yes | no | no |
| Linux + macOS | both | both | needs install on Mac | needs install on both | fd store Linux only |
| Terminal fidelity | raw bytes, same as today | same | rewritten by tmux | raw bytes | raw bytes |
| Complexity | medium (new binary + protocol) | medium | medium, plus escape-sequence surprises | low code, rigid | medium, OS-specific |
| Cost per chat | one Go process, about 3-8 MB RSS (to measure) + ring | ~0 | shared server + history | well under 1 MB | ~0 |
| Socket security | ours: 0700 dir, 0600 socket, peer-uid check | ours | tmux default socket dir, own rules | umask-based | n/a |
| Upgrade path | versioned protocol; old holders keep running | upgrade ends all chats | external | external | n/a |

Cost check: a Claude Code chat is typically several hundred MB. A holder of a
few MB is around 1-2 % on top.

### Security, for whichever option

- Socket directory: Linux `$XDG_RUNTIME_DIR/reck/holders` (per-user tmpfs,
  cleared on reboot, which is the right lifetime). macOS
  `~/.reck/holders` (short enough for the 104-byte `sun_path` limit; not
  `/tmp` or `$TMPDIR`, which macOS cleans out after a few days of no access).
- Directory `0700`, created with `Mkdir` + `Lstat` check (owner = us, not a
  symlink); socket bound under `umask 077`, then `chmod 0600`, as the launcher
  already does.
- Holder: on every accept, read the peer's uid (`SO_PEERCRED` on Linux,
  `LOCAL_PEERCRED` on macOS, both in `golang.org/x/sys/unix`, already a
  dependency) and drop anyone who is not its own uid.
- Daemon: check the holder's uid the same way (guards against a squatted
  socket), and check the peer pid equals the holder pid in `hello`.
- The hook secret stays inside the user's own processes: the daemon hands it to
  the holder as part of the opaque metadata and gets it back on reattach. Any
  same-uid process can already read it from the chat's environment, so this
  adds no exposure.

---

## 3. Recommendation

**Option a: one tiny `reck-pane-holder` per chat.**

Why:

- It is the only option that keeps chats through a crash on both Linux and
  macOS, keeps the real exit code, and buffers output while the daemon is away.
- A holder bug costs one chat, not all of them.
- Bytes pass through unchanged, so OSC 777 detection, bracketed paste, image
  paste and the satellite's xterm behave exactly as now.
- We own the protocol, so it can carry what we need (pid, exit code, pane
  metadata, versions) and can grow without breaking older holders.

Shape of the change:

```
today:   daemon ── launcher ── claude          (daemon holds pty master)
planned: daemon ── launcher ─┐
                             └─ holder ── claude ── jobs   (holder holds master)
         daemon <== unix socket ==> holder
```

- On macOS the launcher spawns the holder (new frame `SpawnHolder`) with
  `setsid`. The holder is not disclaimed, so TCC still attributes the chat to
  the launcher binary, as today (to verify, see risks).
- On Linux the launcher (or the daemon) runs
  `systemd-run --user --scope --unit=reck-pane-<id> --collect -- reck-pane-holder …`.
  If the user bus is not reachable, it falls back to a plain spawn, logs a
  warning, and that chat simply will not survive a restart.
- `KillMode` stays `control-group`: holders are no longer in the daemon's
  cgroup, and anything else the daemon leaves behind is still cleaned up.

### How jobs a chat started stay alive

`sleep 600 &` is a child of the chat, which is a child of the holder, which is
in its own scope (Linux) or its own session (macOS). Stopping the daemon
touches none of them: no `p.Kill()` at shutdown, no cgroup kill, and the pty
master is held by the holder, so there is no hang-up.

### Planned restart vs crash

| | Planned restart (SIGTERM) | Crash (panic, OOM kill, `kill -9`) |
|---|---|---|
| Daemon side | WS close 1001 (as today); sends each holder `set-meta` with a final snapshot (agent state, session, size) and `detach`; does **not** kill panes. | Holder sees its connection drop. |
| Holder | Keeps reading into the ring. | Same. |
| Agent state on reattach | From the snapshot. | From the last `set-meta`: the daemon pushes one on every agent-state or session change, so it is at most one event stale. |
| Gap | Seconds. | Seconds on macOS (launchd / Electron), up to `RestartSec=30` on Linux (see question 2). |
| On start | Reattach to every holder, then `RestoreOrphans` for the rest. | Same. |

On reattach the daemon re-registers the pane with the **same pane ID**, hook
secret, kind, project, session and launch env from the metadata, seeds the
64 KiB replay from the holder's ring, and marks the agent as ready (the chat
already sent `session_start` before the restart). `RestoreOrphans` already
skips entries whose `LastPaneID` is live (`manager.go:2324`), so a reattached
chat is not resumed twice. The satellite needs no change: it reconnects on
1001 and finds the same pane IDs.

Hook events fired during the gap would be lost; phase 5 adds a small spool so
the hook script writes them to a file when the POST fails and the daemon
replays them on reattach. Without that, a chat that finished its turn during
the gap could stay "working" until its next event.

### What still ends a chat

- **Sleep / hibernation**: unchanged, by design. It kills the chat and its
  jobs; wake starts a new holder.
- A holder crash (bug, panic, being OOM-killed itself).
- Reboot, logout, or the user manager stopping (Linux without linger).
- Closing the chat, removing its project, uninstalling.
- `systemctl --user stop 'reck-pane-*.scope'`, or killing processes by hand.
- macOS: quitting the Satellite app, if we decide so (question 1).

---

## 4. Migration and versions

### First deploy

The running daemon owns the current chats' pty masters and kills them on
SIGTERM. Nothing the new code does can save them, because the old binary does
the killing. So the first deploy of the holder-enabled daemon **ends current
chats once**, exactly like today's restarts: they come back via
`claude --resume`, and their jobs are lost. Do it at a quiet time. From then on
restarts keep chats.

The new daemon also keeps working with no holders at all (flag off, or holder
binary missing): it uses today's launcher path.

### Version handshake (daemon ↔ holder)

- Frames are length-prefixed `kind + payload`, like `launcher/frame.go`.
- **Frozen core**: the first frame from the holder (`hello`) carries
  `{protocol_major, protocol_minor, holder_version, capabilities[]}`, and a
  `stop` frame (kill the group, exit) is defined in version 1 and never changes
  meaning. Any future daemon can always identify and stop any holder.
- Minor bumps only add frame kinds or optional fields; both sides ignore what
  they do not know (the launcher already does this).
- A daemon supports the current major and the previous one. A holder with a
  major the daemon does not speak is reported in the log and in `/health`, left
  running, and its chat is shown as "running on an old holder, will restart on
  next sleep". It is never silently orphaned.
- The pane metadata blob is opaque to the holder: the daemon writes and reads
  it, so adding fields to pane metadata never needs a holder change.

### Upgrading the holder itself

A running holder cannot be swapped without ending its chat, so:

- Keep it tiny and boring: no dependencies beyond `creack/pty` and
  `x/sys/unix`, no config, no network, a fuzzed frame parser.
- Install each holder build at a versioned path
  (`…/reck-pane-holder-v<N>`), always by write-then-rename. On macOS,
  overwriting a running signed binary in place gets the process killed by the
  kernel's code-signing check, so `cp` over a live holder would end chats.
  Install scripts keep the last two versions.
- New chats start on the new holder. Old chats move over the next time they
  sleep and wake, which idle sleep does on its own. If needed later, the daemon
  can sleep-and-wake idle chats on old holders on purpose.

---

## 5. Phased plan

Each phase is one PR, ships on its own, and leaves chats working.

| # | PR | What | Tests |
|---|---|---|---|
| 1 | Holder binary | `daemon/internal/holder` (frames, versions, ring buffer, peer-cred check) + `daemon/cmd/reck-pane-holder`. Not used by the daemon yet. | Unit: frame round-trip and fuzz, ring wrap, version rules. Integration with real ptys: spawn `sh`, attach, input echo, `resize` then `stty size`, detach + reattach gets ring, child exits while detached then exit code delivered, second attach supersedes first, other-uid peer rejected (skipped if not root), socket dir 0700 / socket 0600. |
| 2 | Pane backend seam | Put the pty behind a small interface in `pane.go` (write, resize, signal group, output, exit, pid) with three implementations: direct, launcher (today), holder. Flag `--pane-holder=off` by default. | Existing pane, hibernate and manager tests run against all three backends (table-driven). |
| 3 | Out of the kill path | Linux: `systemd-run --user --scope` with fallback. macOS: launcher `SpawnHolder` frame with `setsid`. Install scripts ship the versioned holder by rename. | Linux integration: holder's `/proc/<pid>/cgroup` is `reck-pane-<id>.scope` (skipped without a user bus). macOS integration: holder survives `Launcher.Stop` and is reparented to launchd. |
| 4 | Detach and reattach | Shutdown detaches instead of `p.Kill()`; boot scans the holder dir, reattaches with the same pane IDs and metadata, then runs `RestoreOrphans`. `set-meta` on session switch and agent-state change. Stale sockets removed; unknown-project holders stopped; incompatible holders reported. | Manager-level: create pane, drop the Manager, build a new one on the same holder dir: same ID, replay contains earlier output, input reaches the child, the child's background `sleep` pid is alive. Restart e2e (Go, build tag `e2e`): run the real `reck-stationd` with a fake `claude` script in a temp HOME, SIGTERM it, start it again, check over HTTP/WS; same again with SIGKILL. Run on Linux (station or a Linux box), not as ad-hoc daemons on the Mac desktop. |
| 5 | Missed events | Hook and statusline scripts spool to `<holder dir>/spool/<pane>.jsonl` when the POST fails; the daemon replays the spool on reattach (trusted because the dir is 0700). | Unit: spool parse and replay order. Integration: POST fails, spool written, reattach applies the `Stop` event and the stoplight goes green. |
| 6 | Turn it on | Default `--pane-holder=on`, docs, `/health` shows holder count and versions, uninstall stops holders. | Full Go suite, both satellite e2e suites (`test:e2e` and `test:e2e:electron`), manual station check below. |
| 7 | Optional | Per-chat memory from the scope's `memory.current` on Linux instead of `ps`; sleep-and-wake idle chats on old holders. | Unit tests for each. |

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
stat -c '%a %U %n' "$XDG_RUNTIME_DIR/reck/holders" "$XDG_RUNTIME_DIR"/reck/holders/*.sock
#    expect 700 for the dir, 600 for each socket

# 6. In the satellite: same tab, no "session ended", the reply continued
#    (lines written during the restart are there), typing a message works,
#    the stoplight turns green when the reply ends.

# 7. Crash variant: kill only the main daemon process, wait for systemd to restart it, repeat 3-6.
systemctl --user kill --kill-whom=main -s SIGKILL reck-stationd

# 8. Sleep is unchanged: put the chat to sleep from the satellite, then
ps -p "$JOB" || echo "job gone (expected)"
pgrep -af reck-pane-holder   # that chat's holder is gone
```

---

## 6. Risks and open questions

### Risks

| Risk | Mitigation |
|---|---|
| macOS TCC: holders started by the launcher may not keep the launcher as "responsible process" once the launcher exits, so Accessibility calls could start failing or prompting. | Check in phase 3 on a real Mac before anything else is built on it. Fallback: the holder gets its own disclaim and its own grant (see question 4). |
| Replacing a running holder binary in place kills it on macOS. | Versioned paths, rename-only installs (phase 3). |
| `systemd-run --user` needs the user bus, and the user manager must outlive logins (linger). | Fallback spawn with a warning; `/health` reports chats that will not survive a restart. Install script checks linger. |
| The raw replay ring can start in the middle of an escape sequence, so a reattached tab may show a few garbage characters. | Same as today's reconnect. Trim the snapshot to a safe boundary, and nudge a redraw with a resize, which Claude Code repaints on. |
| A holder bug ends a chat. | Small code, fuzzed parser, real-pty tests, holders change rarely. |
| Hook events lost during the gap. | Phase 5 spool; until then the snapshot plus the next event fix the state. |

### Questions for you

1. **Mac app quit.** Quitting Satellite stops the local daemon. Should local
   chats keep running in the background until the app is opened again (same
   behaviour as the station), or should quit stop them? Proposal: keep them,
   and add a "Stop all local chats" menu item.
2. **Crash gap on the station.** The unit has `RestartSec=30`, so after a
   crash chats run unattended for 30 s. OK to lower it to about 2 s?
3. **First deploy.** Is one last restart that ends current chats and their
   jobs (they come back via resume, as today) acceptable, at a time you pick?
4. **TCC fallback.** If phase 3 shows holders need their own Accessibility
   grant on the Mac, is a one-time re-grant acceptable?
