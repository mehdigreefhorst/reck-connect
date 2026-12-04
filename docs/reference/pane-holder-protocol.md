# Pane holder protocol

`reck-pane-holder` keeps one chat alive while `reck-stationd` restarts. It owns
the chat's pty, is the chat's parent, and keeps reading the chat's output into
a ring buffer whether or not a daemon is attached. The daemon talks to it over
a private unix socket.

Design and phases: [`../plans/chats-survive-daemon-restart.md`](../plans/chats-survive-daemon-restart.md)
(phase 1 is this binary and protocol; the daemon does not use it yet).
Code: `daemon/internal/holder/proto` (the source of truth; its package doc
mirrors this page), `daemon/internal/holder`, `daemon/cmd/reck-pane-holder`.

## Running it

```
reck-pane-holder [flags] -- command [args...]
```

| Flag | Default | Meaning |
|---|---|---|
| `--id` | | Pane id; the socket is `<dir>/<id>.sock`. `[A-Za-z0-9_-][A-Za-z0-9._-]{0,63}` |
| `--dir` | `$XDG_RUNTIME_DIR/reck/holders` (Linux), `~/.reck/holders` (macOS) | Socket dir, created `0700` |
| `--socket` | | Explicit socket path instead of `--dir/--id` (its dir must already exist) |
| `--cwd` | holder's cwd | Child working directory |
| `--cols`, `--rows` | 80, 24 | Initial pty size |
| `--ring-bytes` | 256 KiB (max 4 MiB) | Output kept while detached |
| `--stop-grace` | 2 s | SIGTERM → SIGKILL delay for `stop` |
| `--exit-linger` | 24 h | How long an uncollected exit status is kept |
| `--log` | discard | Log file (stderr is redirected there) |
| `--version` | | Prints `reck-pane-holder <version> (protocol <major>.<minor>)` |

The child inherits the holder's environment. Stdin and stdout go to
`/dev/null`. SIGHUP and SIGPIPE are caught and dropped (caught, not ignored,
so the chat does not inherit an ignored disposition). SIGTERM and SIGINT act
like a `stop` frame. Exit codes: 0 after a stop, 1 on a startup failure, 2 on
bad usage.

The holder exits only after `stop`, SIGTERM/SIGINT, or when the child has
exited and nobody stopped the holder within `--exit-linger`. **A client
disconnecting never ends it.**

## Security

- Socket dir: created with `Mkdir 0700`, then `Lstat`-checked: a real
  directory, not a symlink, owned by the current uid; a looser mode is
  tightened to `0700`.
- Socket: bound under `umask 077`, then `chmod 0600`. A stale socket (nothing
  listening) is replaced; a live one or a non-socket file is an error.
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
6. `detach` or closing the socket only detaches.

A client that falls more than 1024 frames behind is sent
`detached{"reason":"slow"}` and dropped, so the chat never blocks on a slow
daemon. It reattaches and gets the ring as replay.

## Frames (protocol 1.0)

| Kind | Name | Dir | Payload |
|---|---|---|---|
| `0x01` | `hello` | H→C | `{"proto_major","proto_minor","holder_version","capabilities":[],"pid","state":{…}}` **frozen** |
| `0x02` | `stop` | C→H | optional `{"grace_ms"}` **frozen** |
| `0x10` | `attach` | C→H | optional `{"proto_major","proto_minor"}` |
| `0x11` | `detach` | C→H | empty |
| `0x12` | `input` | C→H | raw bytes for the pty |
| `0x13` | `resize` | C→H | `{"cols","rows"}` (1-10000) |
| `0x14` | `signal` | C→H | `{"signal"}` (1-64), sent to the child's process group |
| `0x15` | `set-meta` | C→H | opaque bytes (≤ 64 KiB), returned as `state.meta` |
| `0x16` | `state?` | C→H | empty; answered with `state` |
| `0x20` | `replay` | H→C | raw ring bytes, once, right after `attach` |
| `0x21` | `output` | H→C | raw pty output |
| `0x22` | `exit` | H→C | `{"code","signal"}`: exited → `code`; killed → `code:-1`, `signal` |
| `0x23` | `state` | H→C | `{"child_pid","running","exit","cols","rows","attached","meta","started_unix_ms","buffered_bytes","total_bytes"}` |
| `0x24` | `detached` | H→C | `{"reason"}`: `replaced`, `slow` or `stopping` |
| `0x25` | `error` | H→C | `{"kind","message"}` |

`stop`: SIGTERM to the child's session (its process group plus any other
group in its session, such as an interactive shell's background jobs), wait up
to the grace for the child to be reaped and the session to empty, SIGKILL
whatever is left, send `exit` to the attached client, `detached{"stopping"}` to
everyone, remove the socket, exit.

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
