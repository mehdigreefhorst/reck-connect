# Operations

**The canonical operations manual is [`../ops/README.md`](../ops/README.md). This page maps common ops tasks to that manual and adds cross-cutting concerns spanning multiple subsystems.**

## Task reference

| Task | Where to go |
|---|---|
| Install station daemon | `ops/README.md` §2 — runs `./install-station.sh` as `reck-connect` |
| Install satellite mount | `ops/README.md` §4 — runs `./install-satellite.sh` on the laptop |
| Manage `projects.toml` | `ops/README.md` §3 — edit `~/.config/reck/projects.toml`; `kickstart -k` to reload |
| Rotate `DAEMON_TOKEN` | `ops/README.md` §2 — edit `/etc/reck-stationd/token`, then `kickstart -k`; see also [concepts/auth.md](./concepts/auth.md) |
| Service status / restart | `ops/README.md` §6 — `launchctl print`, `kickstart -k`, `bootout`, `bootstrap` |
| Binary-only redeploy | `ops/README.md` §8 — build on station, swap binary, `kickstart -k` |
| Uninstall station | `ops/uninstall-station.sh` (canonical); `ops/README.md` §9 for manual steps |
| Uninstall satellite | `ops/uninstall-satellite.sh` |

## Log locations

### Station daemon log

**Linux station:** the user journal. The daemon logs JSON lines to stderr and the systemd unit (`ops/reck-stationd.service.tmpl`) sends both streams to the journal:

```bash
journalctl --user -u reck-stationd -f
```

Units installed before this change appended to `~/.local/state/reck-stationd/reck-stationd.log` instead, so the journal stayed empty; re-run `ops/install-station-linux.sh` to switch.

**macOS station path:** `~/Library/Logs/reck-stationd.log` (the LaunchAgent installed by `install-station.sh`). `/var/log/reck-stationd.log` belonged to the old system LaunchDaemon, which `install-station.sh` disables (renames its plist to `.disabled`).

**This Mac's local daemon** (started by the satellite app, not by launchd) has no log file: the app captures its output and prints it, prefixed `[reck-stationd]`, on its own stdout/stderr. You only see it when the app is started from a terminal.

Daemon stdout and stderr both land here (set by `StandardOutPath` / `StandardErrorPath` in `eu.verwey.reck-stationd.plist.tmpl`). The log is JSON-structured (`slog.NewJSONHandler`).

```bash
tail -f ~/Library/Logs/reck-stationd.log
```

**No automatic rotation is in place.** `newsyslog` cannot rotate this file cleanly because launchd opens the `StandardOutPath` fd at job start and passes it to the child — a rename+recreate cycle leaves the daemon writing to the rotated file until it restarts. Real rotation requires daemon-side `SIGHUP` handling to reopen the fd, plus a pidfile — a known gap. In the meantime, truncate manually:

```bash
truncate -s 0 ~/Library/Logs/reck-stationd.log
```

### Mount watchdog log (laptop)

**Path:** `~/Library/Logs/reck-stationd/mount.log`

The `eu.verwey.reck-mount` LaunchAgent writes both stdout and stderr here (substituted from `__HOME__` in the plist template by `install-satellite.sh`). Per-user (directory is mode 0700) and survives reboots.

A secondary file `~/Library/Logs/reck-stationd/mount-sshfs.err` captures raw sshfs stderr on each failed mount attempt; overwritten each tick.

```bash
tail -f ~/Library/Logs/reck-stationd/mount.log
```

### Satellite app log

The Electron app writes to the standard macOS location:

```
~/Library/Logs/reck-satellite/
```

Access via Console.app or `tail -f ~/Library/Logs/reck-satellite/main.log`.

## Pane hibernation

Every Claude pane is a `claude` process of roughly 170–380 MB. To keep that
from adding up on a small station, the daemon can stop the process of a
Claude pane that is not being used and start it again when you continue it.

**Off by default.** Turn it on in Settings → Behavior → *Sleep idle Claude
chats to save memory*. There is one block per daemon: the station's and
this Mac's local daemon, each saving its own machine's memory. A change
applies at once without a restart and is remembered in `hibernation.json`
beside that daemon's `projects.toml`. Leave it off on a machine with plenty
of memory, or if you rely on reaching every chat from the Claude app: a
sleeping chat has no process, so it is not reachable there until you
continue it.

**When a chat goes to sleep.** Chats sleep by memory, not by idle time: a
chat stays awake as long as there is room for it. Every 5 seconds, and
before a chat starts or wakes, the daemon reads the machine's available
memory (`MemAvailable` from `/proc/meminfo` on Linux; `kern.memorystatus_level`,
the percentage the kernel's own memory-pressure logic uses, on macOS).
Chats sleep when either limit is crossed:

- **Free-memory floor** (10–60%; default 25% on Linux, 10% on macOS):
  available memory has dropped below it. On Linux this keeps the daemon
  well ahead of an OOM killer such as earlyoom (10%). macOS compresses and
  swaps instead and a normal Mac sits at 20–50%, so its default only fires
  under real pressure. Once below the floor, chats keep going to sleep
  until available memory is back at the floor plus 5 points, so the daemon
  does not stop one chat after another every few seconds.
- **Chat memory budget** (default none; 512–65536 MB): all Claude chats
  together, counting each chat's whole process tree, use more than this.
  Codex chats never sleep, so they are not counted.

The chat idle longest (latest transcript write, input, start or wake) goes
first. Before a chat starts or wakes, the daemon makes room for about
400 MB first; the start waits at most 2 seconds for that. A chat is never
put to sleep when:

- Claude is mid-turn or has a permission prompt or question open.
- The `claude` process has child processes (a background shell, dev
  server, monitor or stdio MCP server).
- The pane is marked *keep awake*.
- It was used in the last 10 minutes, unless available memory is below
  the emergency level (12% on Linux, 5% on macOS).

When nothing can sleep and memory is still short, the daemon logs
`hibernation: memory is low and no idle chat can sleep` (at most once a
minute), checks again after a minute or as soon as memory drops further,
and lets new chats start anyway; it never stops a working chat.

**What you see.** The tab keeps its place, shows a moon icon and a greyer
name, and the pane shows the conversation itself, rebuilt from the
transcript, with a bar at the bottom: *Sleeping to save memory · click or
type to continue this chat*. You can scroll and read it without waking
anything. Clicking the conversation or typing into the pane resumes the
session with `claude --resume`; what you typed is delivered once Claude is
up. Scrolling, selecting text, following a link or switching tabs does not
wake it.

**After a daemon restart.** Each Claude chat comes back the way it was:
the daemon records on the chat's session whether it was awake or asleep,
so a chat that was awake is started again and one that was asleep stays
asleep. Awake chats are started only as far as memory allows (one reading
of available memory, about 400 MB per chat); the rest come back asleep
and the log counts them as `slept_for_memory`. A chat saved by an older
daemon, which never recorded this, comes back asleep while hibernation is
on. Shell and Codex panes start as before.

**Keep awake.** The eye button in a Claude pane's top-right controls opts
that pane out. Use it for a pane that is waiting on an in-session timer
(`/loop`, a scheduled wakeup): such a pane looks idle to the daemon, and
hibernating it cancels the timer.

**What is lost when a pane hibernates.** Text typed into Claude's input box
but not sent, and in-session timers.

**Configuration.** Settings switches it on and off and sets the floor and
the budget per daemon (`GET`/`PUT /settings/hibernation` with `enabled`,
`floor_percent`, `budget_mb`; a `PUT` changes only the fields it sends and
rejects an out-of-range value with 400). While it is off, panes are never
stopped and a restart spawns every previously-live pane again. Turning it
off does not wake panes that are already asleep. The daemon logs
`sleep: chat put to sleep` (with the reason and the numbers),
`wake pane` and `restore pane dormant`; see *Why a chat is asleep* below. The old `--hibernate-after` flag is
gone: remove it from any custom service file, or the daemon will not start.

### Why a chat is asleep

Every time a chat is put to sleep the daemon records why on the chat's
session row (`last_sleep` in `~/.config/reck/sessions/<project>.json`) and
logs one line. The sleeping pane shows it in one line above the bar, e.g.
*Asleep since 09:23 — free memory was 18% (floor 25%)*, and the pane and
chat APIs return it as `last_sleep`. The record stays after the chat wakes
(`woke_at` is then set) and is replaced at the next sleep.

| `reason` | Meaning |
|---|---|
| `memory_floor` | Available memory was below the floor (or still under floor + 5 after crossing it). |
| `memory_budget` | All Claude chats together used more than the memory budget. |
| `restart_low_memory` | The daemon restarted; the chat was awake, but there was not enough memory to start every awake chat. |
| `restart_legacy` | The daemon restarted; the chat was saved by an older daemon that never recorded awake or asleep. |
| `user` | You put it to sleep (reserved: no control does this yet). |
| `other` | Anything else, such as a direct `HibernatePane` call. |

A chat that was already asleep before a restart keeps the reason it went
to sleep for.

The numbers: `available_mb`, `total_mb` (machine memory at the decision),
`floor_percent`, `budget_mb`, `chats_mb` (all running Claude chats
together), `pane_rss_mb` (this chat), `need_mb` (room being made for a
chat that was starting or waking; 0 for the periodic check) and
`idle_seconds`. A figure that is 0 or missing was not known or not
relevant. `making_room: true` means the machine was within its limits
until the starting or waking chat's `need_mb` was counted;
`reclaiming: true` means free memory was above the floor but still below
`target_percent` (floor + 5) after an earlier crossing. The overlay line
says so ("made room for another chat", "still freeing memory") and rounds
the free share down, so it never shows a share at or above the floor it
crossed.

The log has one line per chat and, for the memory rule, one line per pass
that put chats to sleep, all with a message starting `sleep:`:

```bash
# Linux station
journalctl --user -u reck-stationd | grep '"msg":"sleep:'
# macOS station
grep '"msg":"sleep:' ~/Library/Logs/reck-stationd.log
```

```json
{"level":"INFO","msg":"sleep: sweep","trigger":"memory check","reason":"memory_floor","picked":26,"slept":26,"available_mb":2950,"total_mb":16000,"floor_percent":25,"budget_mb":0,"chats_mb":9800,"need_mb":0}
{"level":"INFO","msg":"sleep: chat put to sleep","reason":"memory_floor","project":"p1","pane":"p_ab12","session":"3f2a9c1e…","available_mb":2950,"total_mb":16000,"floor_percent":25,"budget_mb":0,"chats_mb":9800,"pane_rss_mb":410,"need_mb":0,"idle_for":"1h32m0s"}
```

`trigger` is `memory check` for the periodic check and `making room for a
chat` before a chat starts or wakes. Many chats sleeping in the same
second is one sweep: `picked` and `chats_mb` show how far over the limit
the machine was.

## Artifact strip

A Claude chat that publishes a Claude artifact gets a chip for it along the
bottom edge of its pane, newest on the left. A click opens the artifact in
the browser; the cross on a chip's corner takes it off the strip (the
artifact itself stays). The strip is not there while a chat has no
artifacts. Design: `docs/superpowers/specs/2026-12-06-artifact-chip-strip-design.md`.

**How a chip gets there.** The daemon reads the chat's own `PostToolUse`
hook events. A finished call to one of the artifact connector's publishing
tools (`publish_version`, `publish_files`, `edit_version`,
`create_from_type`, `declare_capabilities` on an MCP server whose name
contains `artifacts`, or Claude Code's `Artifact`) pins the artifact its
result names; `delete_artifact` unpins it. The event is filed under the
session the hook names, so a `claude` started from a pane's shell does not
put chips on that pane's chat. Only
`https://claude.ai/artifact/<id>` links are accepted. The chat can also call
the Reck channel's `present_artifact` and `dismiss_artifact` tools. A chat
started before the daemon had these keeps its old channel until it is next
started or resumed; the automatic pickup needs no restart of the chat.

**Where it is kept.** One file per chat,
`~/.config/reck/artifacts/<project>/<session>.json`, so the strip survives a
daemon restart, an app restart and a resume. A pane shows the strip of the
session it is in now: `/clear` starts an empty one.

**Configuration.** Settings, under Behavior, sets how many artifacts a chat
keeps, per daemon (`GET`/`PUT /settings/artifacts` with `max_per_chat`, 1 to
100, default 20; an out-of-range value is rejected with 400). The oldest
drops off. The daemon logs `artifacts: recorded` for each pickup, with the
session and whether that is the session the pane is in (`on_this_pane`).

**On an orchestrator.** In the Orchestrate view an orchestrator's strip
gathers the strips of every chat in its view (the chats beside it, on both
machines) and its own, newest first. Each chip from another chat carries
that project's mini-rail initials, outlined orange for a Mac chat as on its
tab; the tooltip says which chat it came from. It keeps no list of its own:
the cross takes the chip off the strip of every chat that holds it, and a
chip a chat dismisses leaves both. The chats beside it show their own
strips. It shows at most `max_per_orchestrator` chips (Settings, under
Orchestrator; 1 to 200, default 50; kept on the home daemon). The data
comes from `GET /chats`, which carries each Claude chat's `artifacts`. A
popped-out orchestrator pane shows only its own chips.
A list file that no longer decodes is moved aside as
`<session>.json.corrupt-<time>` and the chat starts with an empty strip.

**Checking it.** `GET /projects/<id>` lists each pane's `artifacts`. If a
publish gave no chip, look for `artifacts: recorded` in the daemon log
around that time: no line means the hook event did not name an artifact
link the daemon accepts; a line with `on_this_pane=false` means the hook
named another session than the one the pane is bound to.

## The station's database (reck.db)

The station keeps its projects, chats (the session index), artifact
strips, orchestrators, the inbox, every chat report, the chats' summaries and
every prompt, reply and turn (`messages`, `turns`), the token and quota
history and Reck's settings in one SQLite file, `~/.config/reck/reck.db`, next to `projects.toml`. The Mac
does not have one; it keeps `projects.toml` and the JSON session files.
Design: `docs/superpowers/specs/2026-12-06-reck-database-design.md`.

**First start after the upgrade.** The daemon imports `projects.toml`,
every `sessions/<project>.json`, every `artifacts/<project>/<session>.json`
`inbox/state.json` + `inbox/log.jsonl` and every `summaries/<project>/<session>.jsonl` once, then renames each to
`<name>.imported-YYYYMMDD`. The renamed files are the backup; nothing is
deleted. The log says `reck.db: imported projects.toml` and
`reck.db: imported session files`, `reck.db: imported artifact files` and
`reck.db: imported the inbox` and `reck.db: imported summary files`. Reports are written to the `reports` table as they
come (the in-memory ring peers poll is unchanged).
The usage history (`usage/usage.db`, log line `reck.db: imported usage.db`)
and the settings files (`artifacts-settings.json`,
`summaries-settings.json`, the orchestrators' `settings.json`) move the same
way. A `usage.db` that cannot be imported costs only usage: the daemon logs
`usage import failed` and keeps using that file. What reck.db holds already
is never replaced by a file.
A chip taken off a strip keeps its row, marked removed. A session file that does not parse is
logged (`session file could not be read`), left in place and not imported.
A `projects.toml` that an install script writes later is ignored: the
table is the truth. Edit projects through the app.

**Upgrades.** The schema changes in numbered steps built into the daemon.
Before applying a step to an existing database, the daemon copies it to
`reck.db.bak-<version>-<unix>`. If that copy cannot be written, nothing is
applied.

**If reck.db cannot be opened** (a corrupt file, a full disk, a failed
upgrade) the daemon still starts, logs at Error level
`reck.db unavailable; running without it`, and runs without resume and
without the artifact strip; an inbox that was imported is off (POST /inbox
answers 503) rather than started empty, and so is usage tracking once
`usage.db` was imported. Settings changed during such a start are kept in a
file and are not used again once reck.db is back. Projects
then come from `projects.toml`, or read-only from its newest imported copy.

**Rollback.** Stop the daemon, then run `ops/rollback-db.sh` (`--dry-run`
first). It renames the imported files back, sets `reck.db` aside as
`reck.db.rolledback-<unix>`, and puts back `reck-stationd.bak-pre-db-1206`.
Chats, renames and projects made after the upgrade exist only in the
set-aside database.

## Cross-cutting concerns

### Reboot-mount not hardware-tested

The `eu.verwey.reck-mount` LaunchAgent has `RunAtLoad true` and `StartInterval 60`, which should remount `~/reck/projects/` after login on reboot. This path uses the same watchdog primitives as the 60-second liveness loop (which has been tested), but the full reboot sequence — laptop shuts down, restarts, user logs in, LaunchAgent fires — has not been explicitly verified on hardware. Low risk; confirm on the next organic reboot.

### `.DS_Store` leakage through sshfs

The `sshfs` mount uses `-o noappledouble` to suppress `.AppleDouble` resource-fork directories, but Finder writes `.DS_Store` and `._.DS_Store` files via a separate code path that bypasses the flag. Fix:

`install-satellite.sh` now sets `DSDontWriteNetworkStores` and restarts Finder so the pref takes effect immediately. New satellite installs are clean from the first browse. Pre-existing `.DS_Store` files already on the station persist after the pref flip — clean them up once with:

```bash
find /Users/reck-connect/projects -name '.DS_Store' -o -name '._*' -delete
```

### Station Mac housekeeping (graphical login + sleep)

`reck-stationd` is a per-user LaunchAgent in Aqua scope. Two practical
consequences for the station Mac that hosts it:

**Keep `reck-connect` graphically logged in.** The daemon stops the
moment the Aqua session ends. Logging out of `reck-connect` (or letting
the Mac shut down without auto-login) takes the station offline until
someone graphically logs back in. Fast User Switching back to your
admin account is fine — that suspends the admin session but leaves
`reck-connect`'s session running. What you must avoid is fully logging
out of `reck-connect`.

**Disable display + system sleep on the station.** System Settings →
Energy Saver (or Battery on laptops): set **Prevent automatic sleeping
when the display is off** to ON, and set the display sleep timeout to
*Never* if the station is a dedicated host. The daemon survives display
sleep but goes unreachable if the system itself sleeps; on Apple
Silicon, Power Nap behaviour is inconsistent enough that "never sleep"
is the safer default for a station Mac.

If you do want the station Mac to be useful for other things, the
minimum is: **Wake for network access** ON and system-sleep timeout
generous enough that idle satellite connections won't push the Mac to
sleep mid-session.

### FileVault cold-boot window

If the station has FileVault enabled (macOS default since 10.14), a cold boot leaves `/Users/reck-connect` locked until someone logs in interactively. The LaunchAgent is installed but won't run until the user logs in graphically (the agent is in Aqua scope, so it needs an active GUI session). The station appears dead from the network — Tailscale may not even respond until after unlock.

Full recovery options (disable FileVault, configure auto-login, or accept manual intervention) are in `ops/README.md` §2 under "FileVault + headless cold-boot". After login the daemon picks up automatically via `RunAtLoad` + `KeepAlive`.

### Log rotation incomplete

As noted in the [daemon log section](#station-daemon-log) above, log rotation is not yet implemented. See `ops/README.md` §5 for the technical explanation.
