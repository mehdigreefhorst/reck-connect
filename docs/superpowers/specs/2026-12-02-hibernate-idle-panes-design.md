# Hibernate idle Claude panes and restore lazily at boot

Date: 2026-12-02

## Problem

The station (a Raspberry Pi 5, 8 GB) runs out of memory. Measured on 2026-12-02:

| What | Processes | RAM | Swapped out |
|---|---|---|---|
| `claude` panes | 24 | ~5.0 GB | ~1.0 GB |
| `reck-stationd` + `reck-pane-launcher` | 2 | 43 MB | — |

- Every `claude` process costs 165–380 MB, almost all private heap. That floor belongs to Claude Code and we cannot lower it.
- All 24 panes were started in the same second by `RestoreOrphans` at daemon boot (`daemon/cmd/reck-stationd/main.go`), and most then sat at 0.2% CPU.
- Nothing ever stops a pane that is not being used.

So the cost that is ours is the number of live processes, not their size.

## Goal

Keep a `claude` process alive only for panes that are in use. A pane the user is not using keeps its place in the layout, its name and its conversation, but no process.

With three panes in use out of 24, that is roughly 6 GB down to under 1 GB.

## Behaviour

### A pane has three states

`running`, `hibernated`, `exited`. `hibernated` is new: the pane is registered under the same pane id, keeps its session id, display name, replay buffer and websocket subscribers, and has no child process.

### When a pane hibernates

A background check runs every 60 seconds. It hibernates a pane only when all of these hold:

1. It is a Claude pane. Shell and Codex panes are never hibernated.
2. Its state is `running`.
3. Its agent state is `idle` or `unknown`. A pane that is `working` or needs `attention` (a permission prompt) is never hibernated.
4. The `claude` process has no child processes. If the child count cannot be read, the pane is treated as having children.
5. It has been quiet for at least **75 minutes**. Quiet is measured from the latest of: the last transcript write, the last user input sent to the pane, and the time the process was started or woken.
6. It is not marked keep-awake.

Whether the pane is visible, focused or has a satellite attached does not matter.

75 minutes is longer than the 1-hour prompt-cache lifetime the panes use, so by the time a pane hibernates its cache has already expired on Anthropic's side. Hibernating cannot cost cached tokens.

The threshold is the daemon flag `--hibernate-after` (default `75m`). `0` turns the whole feature off, including lazy restore.

### What hibernating does

- The daemon stops the `claude` process the same way it stops a pane today, and waits for it to exit.
- Subscribers do **not** get an `exit` message and the websocket stays open.
- The daemon writes one line to the pane's output, so it lands in the terminal and in the replay buffer:
  `Sleeping to save memory. Start typing to resume.`
  preceded by escape sequences that switch off focus reporting, mouse reporting and bracketed paste, which the dead process had enabled.
- Stoplight becomes gray. Agent state becomes `unknown`.
- The per-pane upload directory and other cleanup hooks are left alone; they run only when the pane is closed.

### What wakes a pane

Only real user input sent to that pane: typing, paste, dictation, an image paste. Looking at the pane, clicking it or resizing it does not wake it.

Terminal chatter that xterm sends on its own does not count as input and is dropped while the pane sleeps: focus in/out reports, mouse reports, and replies to terminal queries.

### What waking does

- The daemon starts `claude --resume <session id>` in the same pane, with the cwd, extra arguments and global preamble the session was last launched with.
- Input that arrives while the process is starting is queued (up to 64 KiB, in order) and delivered once Claude reports its session has started, or after 10 seconds, whichever comes first. The keystroke that woke the pane is delivered too.
- If the resume fails (transcript gone, worktree gone, binary missing), the pane becomes `exited`, subscribers get an error message, queued input is dropped, and the daemon does not retry.

### Lazy restore at boot

When the daemon starts, Claude panes that were live before are registered as `hibernated` instead of being spawned. They have no scrollback, so their replay buffer holds only the sleeping line. They wake on input like any other hibernated pane.

Shell and Codex panes are restored eagerly, as today. Unarchiving a project follows the same rule as boot.

### Keep awake

A per-pane toggle in the pane controls. A keep-awake pane is never hibernated. The flag is stored with the session, so it survives a daemon restart, but at boot a keep-awake pane is still restored hibernated until first used.

This exists for one case the daemon cannot detect: a pane waiting on an in-session timer (`/loop`, a scheduled wakeup) has no child process and looks idle. Hibernating it would silently cancel the timer.

### What the user sees

- A hibernated pane's tab shows a sleep icon and its name is drawn in a dimmer grey, so sleeping panes are easy to tell apart from running ones.
- The terminal shows the sleeping line under the existing scrollback.
- Typing resumes the conversation after a few seconds.

## Known losses

- Text typed into Claude's input box but not sent is lost when the pane hibernates.
- In-session timers are cancelled unless the pane is marked keep-awake.
- A pane with a stdio MCP server never hibernates, because the server is a child process. The Pi has none today. Telling MCP servers apart from background work is out of scope.

## Out of scope

- Reducing the memory of a single `claude` process.
- Hibernating shell or Codex panes.
- Persisting scrollback across a daemon restart.
- Routing browser opens from the station to the satellite.
- Reading the cache lifetime per pane from the transcript; one flat threshold covers both the 5-minute and the 1-hour cache.
