# The Mac no-prompt check (phase 8)

Phase 8 of [chats that survive a daemon restart](../plans/chats-survive-daemon-restart.md)
was a manual check on a real Mac. It had to show that chats running under a
`reck-pane-holder` keep the Accessibility grant they use today, with no prompt
and no new entry, also after the daemon and the launcher restart (decision 4).
Phase 9 (holders on the Mac, quitting the app keeps local chats) waited on it.

**Result: the check was not run, because it can't be done safely.** Running it
would only produce the prompt that decision 4 rules out. So the Mac keeps
today's behaviour: the daemon holds the ptys, and a daemon restart ends local
chats, which are then resumed. Holders stay refused on macOS. Nothing changes
on the station.

## Results

| Date | Build | Result | Notes |
|---|---|---|---|
| 2026-12-06 | `main` at b58a43d, Satellite app and `~/.local/bin/reck-stationd` as installed, macOS 26.6.2 | **Not run: not feasible** | No launcher on this Mac, so chats are attributed to the Satellite app. A process whose responsible process exits becomes its own responsible process (measured below). #306 |

Add a row if the check is ever attempted again. Never run it on a build that
fails the "Before you start" conditions in the plan.

## What was found

### 1. The launcher could start a holder without any change

`reck-pane-launcher` runs whatever argv it gets in a `SpawnRequest`
(`daemon/cmd/reck-pane-launcher/main.go`, `handlePane`). It starts it with
`exec.Command` and `creack/pty`, as a session leader on a small pty, with no
disclaim. A holder started that way would be the launcher's child and
inherit the launcher as its TCC responsible process, and the holder starts
`claude` the same way, so `claude` would inherit it too. The launcher's binary
and protocol would not need to change. This part of the plan holds.

### 2. This Mac does not run the launcher

The plan assumes that the Mac's chats already run under
`reck-pane-launcher` and that the launcher has the Accessibility grant. On this
Mac, neither is true:

- No `reck-pane-launcher` is installed (`/usr/local/bin` and `~/.local/bin`
  have none, and the app bundle doesn't ship one). Only a Mac set up as a
  station with `ops/install-station.sh` gets one.
- The Satellite app starts the local daemon (`satellite/main/daemon-spawn.ts`).
  With no launcher, the daemon starts each chat itself (`pane-launcher
  unavailable; falling back to in-process spawn`).
- The TCC responsible process, measured with the macOS call
  `responsibility_get_pid_responsible_for_pid`:

  | Process | Responsible process |
  |---|---|
  | `Reck Connect Satellite` (the app) | itself |
  | `reck-stationd --mode=local` (the app's child) | the app |
  | `claude` in a local chat (the daemon's child) | the app |

So any Accessibility use from a local chat today is attributed to **Reck
Connect Satellite**. Starting holders "through the launcher" here would first
mean installing a launcher. That is a new binary that TCC has never seen and
that has no grant, so the first Accessibility call from a chat would prompt.
That breaks decision 4 before the check even begins.

### 3. When the responsible process exits, a chat becomes its own responsible process

This is the risk in the plan's risk table ("a holder may not keep the
launcher as its responsible process once the launcher exits"). It was measured
without touching TCC. A test program was spawned with the same disclaim the
daemon uses for the launcher, so it was its own responsible process. It forked
a child (holder-like: `setsid`, then running on its own), and then exited:

| Moment | Child's responsible process |
|---|---|
| Parent still running | the parent |
| Parent gone (child reparented to launchd) | **the child itself** |
| A process the child forks after that (as `claude` would start `osascript` or an MCP server) | **that new process itself** |

The launcher exits whenever the daemon stops: `main.go` calls
`paneLauncher.Stop()` at shutdown, and the next daemon starts a new launcher
with a new pid. In local mode the responsible process is the app, and phase 9
exists to let chats live on after the app quits. Either way, a chat that
survives the restart has lost the process its grant comes from. Its
Accessibility calls would then be attributed to `reck-pane-holder`, `claude`,
`node` or `osascript`. None of them has a grant, so the expected result is a prompt
("… would like to control this computer using accessibility features") or a
`-1719` failure.

What was not observed is `tccd`'s own decision in that state, because that
needs exactly the prompt-risking step. But the kernel no longer links the
process to the launcher or the app, so nothing is left that could carry the
grant.

### 4. Possible workarounds, and why none works here

- **Keep the launcher running across daemon restarts** (a fixed socket path
  through `RECK_LAUNCHER_SOCK`, and no `Launcher.Stop` at shutdown). The
  launcher binary stays the same, but its lifecycle in the daemon changes. This
  only helps a Mac run as a launchd station with a granted launcher. It does
  not help this Mac, where the grant sits on the app that phase 9 quits.
- **Let the daemon start holders itself in local mode.** They would inherit
  the app while it runs, so nothing changes from today. But after the app
  quits they lose it, as in finding 3, and that quit is the case phase 9 is
  for.
- **A launcher run by its own LaunchAgent.** This is a new TCC identity, so it
  needs a new grant. Decision 4 rules that out.

## Reproducing the measurement

Nothing here touches TCC or System Settings, and nothing prompts. Build it
outside `~/Desktop` (unsigned binaries there trigger file-access prompts):

```sh
mkdir -p /tmp/resp && cd /tmp/resp
cat > resp.c <<'EOF'
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
extern pid_t responsibility_get_pid_responsible_for_pid(pid_t);
int main(int argc, char **argv) {
  for (int i = 1; i < argc; i++)
    printf("%s -> %d\n", argv[i], responsibility_get_pid_responsible_for_pid(atoi(argv[i])));
  return 0;
}
EOF
cc -o resp resp.c
# the app, the local daemon, and the chats:
./resp $(pgrep -f 'Reck Connect Satellite$') $(pgrep -f 'reck-stationd --mode=local') $(pgrep -f '/claude( |$)')
```

For the exit case, spawn a program with `posix_spawn` plus
`responsibility_spawnattrs_setdisclaim(&attr, 1)` (as
`daemon/internal/launcher/spawnattrs_darwin.go` does). Have it fork a child
that calls `setsid` and sleeps, then exit, and query the child's pid with
`resp` before and after.

## If this is ever revisited

Only a change to an outside condition would justify another try: macOS
keeping responsibility after the parent exits, or the Mac moving to a launchd
station whose launcher already has the grant. Even then, the launcher must
survive daemon restarts (finding 4). The original step-by-step procedure stays
in the plan, under "Phase 8: the Mac no-prompt check". Record every attempt in
the results table above.
