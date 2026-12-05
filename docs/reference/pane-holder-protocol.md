# Pane holder protocol

`reck-pane-holder` keeps one chat alive while `reck-stationd` restarts. It owns
the chat's pty, is the chat's parent, and keeps reading the chat's output into
a ring buffer whether or not a daemon is attached. The daemon talks to it over
a private unix socket.

Design and phases: [`../plans/chats-survive-daemon-restart.md`](../plans/chats-survive-daemon-restart.md).
Pane holders are **on by default on a Linux station** (`--pane-holder=auto`)
and never used on macOS. Operators: see
[What survives a daemon restart](#what-survives-a-daemon-restart) below.
Code: `daemon/internal/holder/proto` (the source of truth; its package doc
mirrors this page), `daemon/internal/holder`, `daemon/cmd/reck-pane-holder`.

## Running it

```
reck-pane-holder [flags] -- command [args...]
```

| Flag | Default | Meaning |
|---|---|---|
| `--id` | | Pane id; the socket is `<dir>/<id>.sock`. `[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}` |
| `--dir` | `~/.reck/holders` (Linux and macOS) | Socket dir, created `0700` |
| `--socket` | | Explicit socket path instead of `--dir/--id`; its dir gets the same checks |
| `--cwd` | holder's cwd | Child working directory |
| `--cols`, `--rows` | 80, 24 | Initial pty size |
| `--ring-bytes` | 256 KiB (max 4 MiB) | Output kept while detached |
| `--stop-grace` | 2 s | SIGTERM → SIGKILL delay for `stop` |
| `--exit-linger` | 24 h | How long an uncollected exit status is kept |
| `--log` | discard | Log file, opened with `O_NOFOLLOW` and `fchmod 0600` (stderr is redirected there) |
| `--version` | | Prints `reck-pane-holder <version> (protocol <major>.<minor>)` |

At startup the holder calls `setsid`. If it already leads a process group (the
launcher starts it as a session leader on a small pty), it drops that
controlling terminal with `TIOCNOTTY` instead, so the launcher's pty going away
can't touch it. The child inherits the holder's environment. Stdin and stdout go to
`/dev/null`. SIGHUP and SIGPIPE are caught and dropped (caught, not ignored,
so the chat does not inherit an ignored disposition). SIGTERM and SIGINT act
like a `stop` frame. Exit codes: 0 after a stop, 1 on a startup failure, 2 on
bad usage.

The holder exits only after `stop`, SIGTERM/SIGINT, or when the child has
exited and nobody stopped the holder within `--exit-linger`. **A client
disconnecting never ends it.**

## What survives a daemon restart

On a Linux station every chat runs in its own `reck-pane-holder`, in its own
systemd user scope `reck-pane-<pane id>.scope`. Restarting, upgrading or
crashing `reck-stationd` (`systemctl --user restart reck-stationd`, the
install script, a panic, `kill -9`) does **not** end a chat or any job it
started (`sleep 600 &`, a dev server, an import). The next daemon takes each
chat back under the same pane id, with the output written in the meantime,
and replays the hook events the chat fired while no daemon was up, so the
stoplight is right. The satellite reconnects to the same tabs.

What still ends a chat:

- Putting it to sleep (idle or memory sleep, or by hand): that stops the chat
  and its jobs, as before; waking starts it again on a new holder.
- Closing the chat, archiving or removing its project, uninstalling.
- A reboot, a logout without linger, or the user's systemd manager stopping.
- `systemctl --user stop 'reck-pane-*.scope'`, or killing the processes.
- The holder itself crashing or being OOM-killed.
- A daemon with holders turned off (`RECK_PANE_HOLDER=off` in
  `~/.config/reck/.env`, or `--pane-holder=off`): at boot it stops every
  holder an earlier run left and resumes their chats once
  (`claude --resume`). A boot where holders could not be enabled (holder
  binary gone, ...) is different: the running holders are still taken back
  (`/health`: `degraded`), only new chats lose the holder.
- Holders that could not get a scope at enable time (no `systemd-run`, no
  user bus): `/health` says `"scoped": false` with the reason, and such chats
  end with the daemon.

Check it:

```sh
systemctl --user list-units 'reck-pane-*'        # one scope per running chat
pgrep -af reck-pane-holder
curl -s -H "Authorization: Bearer $(cat ~/.config/reck/token)" \
  http://127.0.0.1:7315/health | jq .pane_holders
journalctl --user -u reck-stationd | grep -E 'pane.holder|reattach|restore-orphans'
```

`/health`'s `pane_holders`:

| Field | Meaning |
|---|---|
| `enabled` | New chats start under a holder |
| `degraded`, `degraded_reason` | Holders were asked for but could not be enabled this boot: running ones were taken back, new chats get none |
| `scoped`, `scope_note` | New holders get their own systemd scope (and so survive a restart); if not, why |
| `count`, `versions` | Holders panes run on now, by holder build (`reck-pane-holder-<hash>`'s `--version`). A holder keeps its build until its chat next sleeps or is closed, so after an install that ships a new holder, older builds show here until then |
| `reattached` | Chats taken back at the last boot |
| `incompatible` | Holders speaking a protocol this daemon doesn't; left running, their chats not resumed |
| `unreachable` | Holders that could not be dialled or taken back at boot; left alone the same way |
| `spool` | Hook events replayed since start: `applied`, `stale` (older than the newest state change: applied without moving the state), `invalid`, `usage_dropped` |

A holder listed under `incompatible` or `unreachable` keeps its chat running
with no pane. To end it (its chat can then be resumed):

```sh
curl -s -X POST -H "Authorization: Bearer $(cat ~/.config/reck/token)" \
  http://127.0.0.1:7315/pane-holders/<pane id>/stop
```

The route answers 409 while a stop for that pane runs. It takes only the daemon token (an orchestrator's token is refused)
and answers 404 for a pane with no holder left alone. Closing or removing the
chat's project stops it too.

## How the daemon starts it (Linux)

With pane holders on, `reck-stationd` sends the unchanged
`reck-pane-launcher` an ordinary `SpawnRequest` whose argv is

```
systemd-run --user --scope --quiet --collect --unit=reck-pane-<id>.scope \
  --property=TimeoutStopSec=5 -- \
  reck-pane-holder-<hash> --id <id> --dir <dir> --log <dir>/<id>.log \
  --cwd <project> --cols <c> --rows <r> -- <chat argv>
```

`systemd-run --scope` moves itself into the new scope and execs the holder in
place, so the holder, the chat and every job the chat starts live in
`reck-pane-<id>.scope`, outside `reck-stationd.service`'s cgroup. The pid the
launcher reports is the holder's; the daemon checks it against `hello.pid`.

- **Start window.** The daemon keeps the master of the launcher's small pty
  and the launcher's control connection until the holder's `hello` (before
  that, a hang-up could reach the holder before it catches SIGHUP). If the
  launcher reports an exit first (for example systemd-run could not create
  the scope), the start fails at once with the exit code and what was printed
  on that pty. Then both are closed: the launcher going away later must not
  look like a dead child to the daemon.
- **Not the daemon's child.** The daemon has no wait handle for the holder.
  `forceKill` and a failed start use the pid from `hello`, and only while it
  is still the leader of its own process group and, on Linux, still in the
  pane's scope (a recycled pid is not).
- **End.** After a stop the daemon asked for (close, delete, sleep) or a
  collected exit, it runs `systemctl --user stop reck-pane-<id>.scope` before
  it reports the pane ended, which also ends jobs that left the chat's
  session; a close or delete also removes the log.
- **Leftover scope.** Before a start, if nothing listens on the pane's
  socket, the same stop clears a scope a dead daemon left behind. If
  systemd-run still reports the unit as existing, the daemon stops and
  resets it and tries once more.
- **Fallback.** If `systemd-run` is missing or a throw-away
  `reck-pane-probe-<rand>.scope` can't be created when the switch is turned
  on, holders start as the daemon's direct children and die with its cgroup;
  a warning says so. A chat whose own scope fails at start falls back the
  same way. Without a
  launcher (`--pane-launcher=""`), systemd-run itself is the daemon's child.
- **Binary.** `ops/install-pane-holder.sh` installs each build at
  `~/.local/bin/reck-pane-holder-<hash>` by rename and points
  `~/.local/bin/reck-pane-holder` at it; the daemon resolves the link at
  start. A running holder's file is never overwritten.
- **macOS.** Never: the switch is refused there (decision 4 of the plan).

## Restart: detach, reattach, replay

- **Shutdown.** On SIGTERM the daemon sends each holder a final `set-meta`
  (agent state, session, size, event times), then `detach`, and does not
  stop it. On a crash the holder only sees its connection drop; the meta is
  at most one event old (it is pushed on every agent-state or session
  change, and within 1 s of any hook event).
- **Boot.** Before the orchestrator's first round and before
  `RestoreOrphans`, the daemon dials every `<dir>/*.sock`: it reattaches a
  holder whose meta names a known project (same pane id, hook secret,
  session; the ring becomes the replay), removes a stale socket, stops a
  holder for an unknown project or a chat the user closed, and leaves an
  incompatible or unreachable one running (listed in `/health`). With the
  switch off it stops every holder in the dir instead.
- **Missed hook events.** Holder panes get
  `RECK_EVENT_SPOOL=<dir>/spool/<pane id>.jsonl`. A hook whose POST fails
  appends the signed event there (0700 dir, 0600 file, 1 MiB cap). The daemon
  replays it after each reattach, 5 s after it starts serving, every 30 s,
  and after a live event from that pane: same HMAC and project checks as the
  live route, no ±60 s window. A spooled event older than the newest event
  that set the pane's agent state is applied for its side effects but does
  not move the state. An event already applied this way and then arriving
  live is answered `200 {"duplicate":true}`.
- **Uninstall.** `ops/uninstall-station-linux.sh` stops the daemon, then
  every holder (`reck-stationd stop-pane-holders`), then any
  `reck-pane-*.scope` left, and removes the holder dir with its logs and
  spool.

## Security

- Socket dir: `~/.reck/holders`, not `$XDG_RUNTIME_DIR` (logind deletes that
  when the user's last session ends unless linger is on) and not `/tmp` (macOS
  cleans it). Opened with `O_NOFOLLOW|O_DIRECTORY` and checked on that fd: a
  real directory owned by the current uid. A dir the holder creates is set to
  `0700` with `fchmod`. A dir that already existed is never re-moded; it is
  refused if group or others can write to it (so `/tmp` is refused, and
  `$HOME` keeps its mode).
- Socket: bound under `umask 0177`, so it is created `0600` with no chmod by
  path. An existing socket is replaced only if connecting to it fails with
  `ECONNREFUSED` (nothing listening); a live one, one it can't probe
  (`EACCES`, timeout) or a non-socket file is an error. On stop the holder
  unlinks the path only if it is still the socket it bound (same inode).
- Every accepted connection's peer uid is read from the kernel (`SO_PEERCRED`
  on Linux, `LOCAL_PEERCRED` on macOS). Another uid is closed without a hello.
- The client checks the holder the same way, and also that the socket peer's
  pid (`SO_PEERCRED` / `LOCAL_PEERPID`) equals the pid in `hello`.
- Unix socket only; no network listener.

## Framing

```
+--------+---------------------+-----------------+
| kind   | length              | payload         |
| 1 byte | 4 bytes, big-endian | length bytes    |
+--------+---------------------+-----------------+
```

`length` ≤ 4 MiB. Control payloads are JSON objects; `input`, `output`,
`replay` and `set-meta` payloads are raw bytes.

## Conversation

1. Client connects; the holder checks the peer uid.
2. Holder sends `hello` (always the first frame).
3. Without attaching, a client may send `stop` or `state?`.
4. `attach` makes the connection the attached client. A previously attached
   client gets `detached{"reason":"replaced"}` and is closed. The holder sends
   one `replay` frame (the ring), then `output` frames, and `exit` once the
   child has exited (immediately after `replay` if it already has).
5. Only the attached client may send `input`, `resize`, `signal`, `set-meta`;
   others get an `error` frame.
6. `detach` or closing the socket only detaches. Frames a client sent before
   closing (its last `input`) are still read and applied. A client that is
   *replaced* by a new attach is closed at once, and frames it sent but the
   holder had not read yet are dropped.

Each client has a pending-output buffer bounded in bytes (ring size + 1 MiB),
written in one go whenever the socket accepts more, so many tiny pty reads cost
nothing. A client that falls further behind, or whose replay or exit frame
can't be queued, is sent `detached{"reason":"slow"}` (queued output is dropped,
the detached frame always goes out, with a 5 s write deadline) and closed, so
the chat never blocks on a slow daemon. It reattaches and gets replay + exit.

Input and signals share one queue (at most 1 MiB of input) and a separate
pty writer, so "input, then signal" keeps its order and a child that doesn't
read its input never blocks `resize`, `state`, `detach` or `stop` on the same
connection. A signal still queued 500 ms after it arrived (the pty writer is
stuck on input such a child never reads) is delivered directly, ahead of that
input. `SIGTERM` and `SIGKILL` are never queued: they go to the child's group
at once. Input beyond the queue gets an `error` frame.

## Frames (protocol 1.0)

| Kind | Name | Dir | Payload |
|---|---|---|---|
| `0x01` | `hello` | H→C | `{"proto_major","proto_minor","holder_version","capabilities":[],"pid","state":{…}}` **frozen** |
| `0x02` | `stop` | C→H | optional `{"grace_ms"}` **frozen** |
| `0x10` | `attach` | C→H | optional `{"proto_major","proto_minor"}` |
| `0x11` | `detach` | C→H | empty |
| `0x12` | `input` | C→H | raw bytes for the pty |
| `0x13` | `resize` | C→H | `{"cols","rows"}` (1-10000) |
| `0x14` | `signal` | C→H | `{"signal"}` (1-64), sent to the child's process group, in order after earlier `input` (`SIGTERM`/`SIGKILL` at once; others at most 500 ms behind input the pty writer is stuck on) |
| `0x15` | `set-meta` | C→H | opaque bytes (≤ 64 KiB), returned as `state.meta` |
| `0x16` | `state?` | C→H | empty; answered with `state` |
| `0x20` | `replay` | H→C | raw ring bytes, once, right after `attach` |
| `0x21` | `output` | H→C | raw pty output |
| `0x22` | `exit` | H→C | `{"code","signal"}`: exited → `code`; killed → `code:-1`, `signal` |
| `0x23` | `state` | H→C | `{"child_pid","running","exit","cols","rows","attached","meta","started_unix_ms","buffered_bytes","total_bytes"}` |
| `0x24` | `detached` | H→C | `{"reason"}`: `replaced`, `slow` or `stopping` |
| `0x25` | `error` | H→C | `{"kind","message"}` |

Exit: when the child exits, the holder reads its status **without reaping
it** (`waitid(WEXITED|WNOWAIT)` on Linux; kqueue `NOTE_EXIT|NOTE_EXITSTATUS`
on macOS, plus a once-a-second check of `p_xstat` from `kern.proc.pid` so an
event missed by a late registration can't hang). The
zombie keeps the child's pid, which is also its pgid and sid, reserved until
stop, so a later `signal` or `stop`, even after the 24 h linger, can never
reach an unrelated process that was given a recycled pid. If that wait ever
fails, the holder reaps at once and never signals that pid, group or session
again; the same holds after the reap in `stop`.

`stop`: SIGTERM to the child's session (its process group plus any other
group in its session, such as an interactive shell's background jobs), wait up
to the grace for the child to exit and the rest of the session to empty,
SIGKILL whatever is left, reap the child if it has exited (a leader stuck in
uninterruptible I/O is left for init or launchd rather than hanging the
holder), send `exit` to the attached client
and `detached{"stopping"}` to everyone, remove the socket (if still ours),
exit.

## Versioning

- **Frozen forever:** the frame header, `hello` (`0x01`) with the fields
  `proto_major`, `proto_minor`, `holder_version`, `capabilities`, `pid`, and
  `stop` (`0x02`, meaning "end the chat, then exit"). Any future daemon can
  identify and stop any holder ever shipped.
- **Minor bump:** only adds frame kinds, optional JSON fields or capabilities.
  Both sides skip unknown kinds and ignore unknown fields.
- **Major bump:** may change everything else. A daemon speaks its current major
  and the previous one (`proto.SupportsMajor`). A holder with any other major is
  reported and left running (only `stop` is used on it), never silently
  orphaned.
- `set-meta` bytes are opaque to the holder, so pane metadata can grow without
  a holder change.
