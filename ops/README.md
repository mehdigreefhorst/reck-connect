# V2 — Station & Satellite Ops

This directory holds everything needed to install Reck Connect V2 on the station and to mount its projects directory from a laptop Satellite over Tailscale + sshfs. The station can run on **macOS** (sections 1–9 below) or **Linux / Raspberry Pi** (see [Linux station](#linux-station)). The Satellite is always a Mac app.

## 1. Create the `reck-connect` macOS user

This is a one-time manual step. V2 runs under a dedicated user for clean isolation from the admin user (`<your-admin-user>`) and the V1 Whisper service user (`<v1-service-user>`).

1. Open **System Settings → Users & Groups → "+"**.
2. Choose **Standard** (not Administrator).
3. Full Name: `Reck Connect`
4. Short Name: `reck-connect`
5. Set a secure password (store in 1Password or keychain).
6. Click **Create User**.
7. Log in once as `reck-connect` to initialize the home directory at `/Users/reck-connect/`.
8. While logged in as `reck-connect`:
   - Install Tailscale (App Store or `brew install tailscale`) — join your tailnet.
   - Install Homebrew if not system-wide: `/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"`
   - `gh auth login` (for GitHub PAT-based git access).
9. Create the Claude Code root: `mkdir -p /Users/reck-connect/claude-code/`
10. Clone any projects you want to register under `/Users/reck-connect/claude-code/<project>/`.

## 2. Install the daemon (one command)

As the `reck-connect` user:

```bash
cd /Users/reck-connect/claude-code/Reck-Connect/v2/ops
./install-station.sh
```

This is end-to-end. It will:
- Build `reck-stationd` from source.
- Install the binary to `/usr/local/bin/reck-stationd` (requires sudo for that one step).
- Drop the launchd plist at `~/Library/LaunchAgents/eu.verwey.reck-stationd.plist` — a per-user **LaunchAgent** in Aqua scope, with `ThrottleInterval=30` so a startup-time crash can't trigger a relaunch storm. The agent runs as the `reck-connect` user inside their graphical login session.
- Create `~/.config/reck/{projects.toml,.env}` (copying an example `projects.toml` on first install).
- **Generate a random `DAEMON_TOKEN`** and write it to `~/.config/reck/token` (mode 0600) if one isn't already there. Auth is **mandatory** for the station daemon — bearer token required on every request. The token does *not* live in the launchd plist; `reck-stationd` reads the file at startup.
- `bootout` + `bootstrap` the launchd service so the new plist actually takes effect.
- Verify that `/health` returns `401` without a bearer and `200` with one.
- Print the Satellite config (`Station URL` + `Daemon Token`).

The script is idempotent: re-running it keeps the existing token, just rebuilds and reloads. If an older install has `DAEMON_TOKEN` inside the plist's `EnvironmentVariables` or a token file at the legacy `/etc/reck-stationd/token` path, the installer migrates it forward and strips the legacy locations in the same run.

To rotate the token, either:
- `rm ~/.config/reck/token && ./install-station.sh` (new token generated), or
- Edit `~/.config/reck/token` directly, then `launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd`.

### FileVault + headless cold-boot — read this before deploying

If the station has FileVault enabled (the macOS default since 10.14), a **cold boot leaves the disk locked until somebody logs in interactively**. Because `reck-stationd` runs as a per-user LaunchAgent in Aqua scope, it doesn't even attempt to start until `reck-connect` has logged in graphically — there's no Aqua session to host it. From the network, the station looks dead. From `launchctl print gui/$(id -u)/eu.verwey.reck-stationd` over SSH (if you can even reach it via Tailscale before unlock — usually you can't), the agent shows as not loaded.

This is **the** failure mode for a headless deployment.

Recovery options:

1. **Disable FileVault** for the headless deployment (simplest). System Settings → Privacy & Security → FileVault → Turn Off. Lower-friction, and you get unattended reboot recovery for free. The disk is no longer encrypted at rest, so only do this if the station lives in a physically secure spot and never moves.
2. **Auto-login after restart**. System Settings → Users & Groups → "Automatically log in as: Reck Connect". macOS will usually refuse this while FileVault is on — enabling both together requires the "unlock at boot" mechanism Apple reserves for specific recovery paths, and is brittle across OS upgrades. Workable on a dedicated station but expect to re-verify after each major macOS release.
3. **Accept the cold-boot window**. If reboots are rare and you're in front of the machine when they happen, just walk it through the login screen. The LaunchAgent picks up automatically after login. Least effort, worst for true unattended operation.

After login the LaunchAgent catches up automatically (`RunAtLoad` + `KeepAlive`). The 30 s `ThrottleInterval` paces any retries; you should not see a relaunch storm even if the daemon comes up before some dependency finishes initialising.

A reboot recovery command worth remembering for the SSH-once-it's-up phase: `launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/eu.verwey.reck-stationd.plist` will re-bootstrap an unloaded daemon without a full re-install.

### Claude login on a macOS station: one store, never over SSH

Linux stations keep the claude.ai login in exactly one place, `~/.claude/.credentials.json`, so every `claude` process reads and refreshes the same login. macOS has **two** places, and a station can end up using both:

| Where the login lives | Who reads and writes it |
|---|---|
| Login keychain, item `Claude Code-credentials` | Every Reck pane (they run in the Aqua session) |
| `~/.claude/.credentials.json` (plaintext fallback) | Any `claude` started over SSH — the keychain answers "interaction not allowed" there, so Claude Code writes the file instead |

The two copies never sync. Each `/login` mints a new grant into whichever store that process can reach. If you log in over `tailscale ssh`, the panes keep the older keychain grant, which stops being refreshed and eventually reports **"Login expired · run /login"** — while an SSH shell on the same machine says it is logged in. The reverse also happens.

Rules that keep the station on one store:

1. **Log in from a Reck pane, never from an SSH shell.** Open any Claude pane from the Satellite and run `/login` there. That writes the keychain, which every pane shares.
2. **Never export `CLAUDE_CODE_OAUTH_TOKEN` on the station** — not in a shell profile, not with `launchctl setenv`, not in the plist. The daemon strips it from pane environments (see `envDenylist` in `daemon/internal/pty/pane.go`), but a pane that does receive it runs in Claude Code's "bare" credential mode: it never reads or refreshes the stored login, so that login expires unnoticed, and Remote Control — which needs the stored login, not the token — fails with "login expired". `claude setup-token` is for CI, not for a station.
3. **If both stores exist, keep the keychain.** Close any SSH-started `claude`, then:

   ```bash
   rm ~/.claude/.credentials.json
   ```

   If a pane then asks, run `/login` inside that pane. `install-station.sh` warns when it finds two stores or a token override.

Why not the file everywhere, like Linux? Claude Code has no switch for that: it probes the keychain with `security show-keychain-info` and only uses the file when the probe returns "interaction not allowed" (exit 36). Panes in the Aqua session never get that answer. The only way to force the file would be to run the daemon outside the Aqua session, which issue #215 rules out (direct PTY spawn and pasteboard writes need Aqua).

Related: parallel sessions on one machine coordinate token renewal since Claude Code v2.1.211, so a dozen panes sharing the keychain login is fine. What is not fine is two stores.

### macOS Accessibility / AppleEvents permissions for `mcp__computer-use__*`

If a station pane uses `mcp__computer-use__*` (or any other tool that calls AX / AppleEvents APIs through Claude or an MCP server), macOS will gate the call on a TCC permission grant. **Grant Accessibility to `/usr/local/bin/reck-pane-launcher` — NOT to `/usr/local/bin/reck-stationd`.**

`reck-pane-launcher` is a small helper binary the daemon spawns at startup. It exists solely to be the TCC responsible-process for every pane child the daemon would otherwise spawn directly. macOS attributes AX / AppleEvents grants by walking the spawned-process chain back to the nearest non-disclaimed ancestor; `reck-stationd` spawns the helper with `responsibility_spawnattrs_setdisclaim`, which makes the helper its own responsible process. Every subsequent pane (and every MCP child of every pane) is then attributed to the helper.

Why this matters: macOS caches the AX trust set in each process at launch and never re-reads it. If you grant AX to a long-running daemon mid-session, the daemon won't see the grant until it restarts — and restarting `reck-stationd` kills every live pane (and every Claude conversation in them). The helper sidesteps that: granting it AX after the fact still requires a *helper* restart to pick up, but the helper has no live state to lose, so the daemon transparently respawns it without touching panes. The grant survives subsequent daemon redeploys (TCC keys on the binary path) so this is a one-time setup.

To grant:
1. System Settings → Privacy & Security → Accessibility.
2. Click "+", navigate to `/usr/local/bin/reck-pane-launcher`, add it.
3. Toggle it on.
4. `launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd` so the daemon respawns the helper and the helper picks up the grant.

To revoke: remove the entry from System Settings → Privacy & Security → Accessibility. The helper continues running but its AX-gated children will fail until you re-grant.

A Mac in local mode (the Satellite app starts `~/.local/bin/reck-stationd`) normally has no launcher: `install-local.sh` installs none, and the daemon only uses `/usr/local/bin/reck-pane-launcher` or one next to `reck-stationd` if it is there. Without one, the daemon starts chats itself, so their Accessibility calls are attributed to the Satellite app. For this reason pane holders stay off on macOS: see [the Mac no-prompt check](../docs/reference/mac-no-prompt-check.md).

### Image paste in Aqua-only sessions

A later release retired the per-user `reck-clipboard` LaunchAgent. The daemon now writes images to `NSPasteboard.general` directly via cgo (`internal/macclipboard`) since it runs as a LaunchAgent in the user's Aqua session itself. The pasteboard write only works while the user is actually logged in graphically — a fresh-boot box that hasn't seen a graphical login yet has no Aqua session, no daemon, and therefore no image-paste path. The same FileVault / cold-boot recovery options above (auto-login or manual login) bring everything online together.

## 3. Edit projects.toml

```bash
$EDITOR ~/.config/reck/projects.toml
```

Use the example at `examples/projects.toml` as a starting point. Each project needs a unique `id`, a `name`, and a `cwd` that exists.

For projects.toml changes only (no plist touched), a `kickstart` is enough:

```bash
launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd
```

Plist changes (env vars, args) require re-running `./install-station.sh` so launchd picks them up — `kickstart -k` alone reuses the cached plist and silently ignores edits.

## 4. Laptop setup (Step 2+)

Run `v2/ops/install-satellite.sh` on your laptop. It:

- Builds + installs `~/.local/bin/reck-stationd` (the daemon Satellite
  spawns for Local mode) by delegating to `install-local.sh`. Always
  runs on every install so a stale local binary can't outlive a
  daemon-side feature change (e.g. orphan auto-restore).
- Migrates legacy Electron userData (`layouts_v2`, `projectOrder`,
  `theme`, `claudeLaunchArgs`, `gaze.*`, `railWidth`) from older
  productName dirs (`~/Library/Application Support/reck-satellite/`)
  into the current dir
  (`~/Library/Application Support/reck-connect-satellite/`) without
  clobbering keys already present. Existed for the
  `reck-satellite → reck-connect-satellite` rename — keep extending
  `LEGACY_USERDATA_DIRS` if the package name ever shifts again.
- Installs FUSE-T + sshfs, generates an SSH key, wires a `reck-station`
  alias into `~/.ssh/config`, and registers a LaunchAgent
  (`eu.verwey.reck-mount`) that keeps `~/reck/projects/` mounted from
  the station's `/Users/reck-connect/projects/` via Tailscale.

Interactive step (prints after install): `ssh-copy-id` the key onto the
station so the mount can authenticate without prompting.

Pre-set `STATION_HOST` in the environment to skip the interactive
prompt (useful for scripted installs):

```bash
STATION_HOST=your-station v2/ops/install-satellite.sh
```

The hostname still runs through the same allow-list validator as the
interactive path; a bad value fails loudly either way.

Uninstall: `v2/ops/uninstall-satellite.sh`.

### FUSE-T on macOS 26 (Tahoe) — read this before upgrading

FUSE-T v1.2+ uses **FSKit**, Apple's native filesystem-extension API,
on macOS 26. On macOS 15 and older it uses an NFSv4 loopback server
(`go-nfsv4` helper). The Homebrew cask ships both paths; which one
runs is picked at mount time based on the OS version.

Two situations to know about:

1. **Upgrading macOS 15 → 26 while FUSE-T is installed.** The existing
   fuse-t bits need a refresh to register the FSKit extension. After
   the macOS upgrade, on the laptop:

   ```bash
   brew upgrade --cask fuse-t fuse-t-sshfs
   launchctl bootout  gui/"$UID"/eu.verwey.reck-mount || true
   launchctl bootstrap gui/"$UID" \
     ~/Library/LaunchAgents/eu.verwey.reck-mount.plist
   ```

   macOS 26 will prompt once (System Settings → Privacy & Security →
   Login Items & Extensions) to allow the FSKit extension. Approve
   it; the watchdog will log `sshfs failed (exit 1)` on every 60 s
   tick until you do.

2. **Leftover `go-nfsv4` helpers from before the upgrade.** The
   watchdog (`reck-mount-watchdog.sh`) reaps *orphaned* `go-nfsv4`
   helpers (PPID=1 — their sshfs parent has died) before each
   remount, so a crashed pre-26 mount can't accumulate helpers
   across ticks. Helpers still parented to a live sshfs (e.g. a
   second FUSE-T mount you have running by hand) are left alone.
   On a clean macOS 26 install the block is a no-op — FSKit spawns
   no helper. If `pgrep -u "$UID" -x go-nfsv4` still returns
   something minutes after a remount on 26, the cask didn't pick up
   FSKit — re-run the upgrade steps above.

### Install a new Mac build: `install-mac-app.sh`

```bash
set -a; . ~/.config/reck/satellite.env; set +a
(cd satellite && pnpm install && pnpm package)
(cd daemon && go build -o "$TMPDIR/reck-stationd" ./cmd/reck-stationd)   # only when the daemon changed
nohup ops/install-mac-app.sh "$PWD/satellite/release/mac-arm64/Reck Connect Satellite.app" \
  "$TMPDIR/reck-stationd" >/dev/null 2>&1 &     # leave out the daemon to install the app only
```

It installs nothing unless the build passes two checks (#300):

1. **Bundle check** (`satellite/scripts/built-app-check.mjs`): this Mac's
   station root (`RECK_STATION_ROOT` from `satellite.env`) is compiled into
   the renderer. A build without it boots to "Boot error:
   VITE_RECK_STATION_ROOT is required at build time" and can't reach the
   station. `vite build` itself now refuses to run without the value, and
   copies it from `RECK_STATION_ROOT`, so sourcing `satellite.env` is enough.
2. **Boot check** (`satellite/scripts/boot-check.mjs`): the built app is
   started once with `RECK_BOOT_CHECK=1`, an empty `HOME`, its own
   `--user-data-dir` and a mock keychain, so it touches neither the running
   app, its settings, the Keychain nor the local daemon. It reports whether
   the renderer booted and quits. Builds older than #300 lack this mode and
   are refused rather than started.

Then it waits up to 30 minutes for you to quit the running app (Cmd-Q,
"Quit Reck Connect"; it never force-kills), backs up the installed app
(`~/.local/share/reck/app-backups/`) and daemon (`reck-stationd.bak-<time>`),
installs both and opens the app. The log is
`~/.local/share/reck/install-mac-app.log`.

## 5. Logs

On the **station**:

```bash
tail -f /var/log/reck-stationd.log
```

**No automatic rotation today.** A naive `newsyslog.d` policy doesn't work here: launchd opens `StandardOutPath` once at job start and passes the fd to the child, so newsyslog's rename+recreate cycle would leave the daemon writing to the rotated (gzipped) file forever until restart. Real rotation needs daemon-side `SIGHUP` handling that reopens the log fd plus a pidfile — follow-up. In the meantime, truncate manually when the file gets uncomfortably large:

```bash
sudo truncate -s 0 /var/log/reck-stationd.log
```

On the **laptop** (mount watchdog):

```bash
tail -f ~/Library/Logs/reck-stationd/mount.log
```

## 6. Service management

Run these on the station as the `reck-connect` user — no sudo needed; the
LaunchAgent lives in Aqua scope.

```bash
# Status
launchctl print gui/$(id -u)/eu.verwey.reck-stationd

# Restart (reuses cached plist; fine for binary-only swaps)
launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd

# Stop and unload
launchctl bootout gui/$(id -u)/eu.verwey.reck-stationd

# Reload (e.g. after editing the plist)
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/eu.verwey.reck-stationd.plist
```

## 7. Optional: tell Claude panes which satellite is connecting

The daemon splices a short Reck-awareness preamble into every Claude Code pane's system prompt so Claude knows it's running on the station, not on the user's laptop. Two knobs in the launchd plist fine-tune it:

- `RECK_SATELLITE_HINT` — free-form string identifying the laptop, e.g. `"my-laptop"`. When set, the preamble uses it literally (`"The user is operating you remotely from their satellite (my-laptop)."`). Leave empty for the generic "laptop running the Reck Satellite app" fallback.
- `RECK_DISABLE_BASELINE_PREAMBLE` — set to `1` to suppress the baseline entirely; per-project preambles from `projects.toml` still apply. Use this only for debugging / clean-room sessions. Without the baseline, Claude is prone to fabricating browser / calendar / hardware MCP calls it can't actually make from the station.

Edit `eu.verwey.reck-stationd.plist.tmpl` (or the deployed plist at `~/Library/LaunchAgents/eu.verwey.reck-stationd.plist`) and re-run `./install-station.sh` — `EnvironmentVariables` changes require `bootout`+`bootstrap`, which the installer handles; `kickstart -k` alone reuses the cached plist and silently ignores env edits.

## 8. Redeploy after a daemon change

For binary-only updates — no changes to the plist template or env vars — you don't need to re-run `install-station.sh`. Build on the station, swap the binary, kickstart launchd.

From your laptop:

```bash
# Build (non-interactive SSH, so source brew env explicitly for `go`).
ssh reck-connect@your-station '
  eval "$(/opt/homebrew/bin/brew shellenv)" &&
  cd ~/claude-code/Reck-Connect && git pull --ff-only origin main &&
  cd v2 && go build -o /tmp/reck-stationd.new ./daemon/cmd/reck-stationd'

# Install + reload + verify. The `sudo install` step is the only piece
# that needs root → must run interactively (-t) so you can type the
# password; the kickstart + token read happen as the reck-connect user.
ssh -t reck-connect@your-station '
  sudo install -m 0755 /tmp/reck-stationd.new /usr/local/bin/reck-stationd &&
  launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd &&
  sleep 2 &&
  curl -s -o /dev/null -w "no-auth: %{http_code}\n" http://127.0.0.1:7315/health &&
  TOKEN=$(cat ~/.config/reck/token | tr -d "[:space:]") &&
  curl -s -o /dev/null -w "auth:    %{http_code}\n" -H "Authorization: Bearer $TOKEN" http://127.0.0.1:7315/health &&
  rm /tmp/reck-stationd.new'
```

The `tr -d '[:space:]'` matches what `install-station.sh` does internally (`cat "$TOKEN_FILE" | tr -d '[:space:]'`) — strips a trailing newline that would otherwise produce a malformed `Authorization` header.

Expect `no-auth: 401` and `auth: 200`.

Why `kickstart -k` is enough for a binary swap: it re-execs the program at `/usr/local/bin/reck-stationd` while keeping the cached plist — and the daemon reloads its bearer from `/etc/reck-stationd/token` on every startup, so rotations survive without re-running the installer. Re-run `install-station.sh` only when the plist template itself changes (env vars, program args, user/group).

## 9. Uninstall

**Canonical path: `./uninstall-station.sh`**, run as the `reck-connect` user. It removes everything `install-station.sh` placed on the system, in the order needed to avoid launchd respawning the agent mid-uninstall:

1. `bootout` the launchd agent.
2. Remove the plist (`~/Library/LaunchAgents/eu.verwey.reck-stationd.plist`).
3. Remove the binary (`/usr/local/bin/reck-stationd`, requires sudo).
4. Remove the live log (`~/Library/Logs/reck-stationd/reck-stationd.log`).
5. Remove the bearer token at `~/.config/reck/token` and any legacy copy at `/etc/reck-stationd/token` (if present).
6. Remove `~/.config/reck` (`projects.toml` + `.env`).

That leaves the system in the same state as before `install-station.sh` ran. Re-running `./install-station.sh` afterwards genuinely starts from clean state, including a freshly generated `DAEMON_TOKEN`.

If you need to pick commands à la carte (rare — prefer the script for forward compatibility):

```bash
launchctl bootout gui/$(id -u)/eu.verwey.reck-stationd
rm ~/Library/LaunchAgents/eu.verwey.reck-stationd.plist
sudo rm /usr/local/bin/reck-stationd
rm -rf ~/Library/Logs/reck-stationd
rm -f ~/.config/reck/token
rm -rf ~/.config/reck
```

The script is the canonical source of truth — if its behaviour changes (extra files to clean up, ordering tweaks, etc.) it's expected to drift ahead of this list. Diff the script if a manual run misses something.

## Linux station

The station daemon also runs on **Linux** — a Raspberry Pi 5 (8 GB+) on Pi OS Bookworm 64-bit, or any Debian/Ubuntu ARM64 host with `systemd --user` and a recent `go` toolchain. The Satellite is still a Mac app; only the station side changes. Orientation and the full macOS↔Linux command map live in [`docs/concepts/linux-station.md`](../docs/concepts/linux-station.md).

### Quick install

```bash
git clone https://github.com/mehdigreefhorst/reck-connect.git ~/src/reck-connect
cd ~/src/reck-connect
./ops/install-station-linux.sh
```

The script:

1. Builds `reck-stationd` and `reck-pane-launcher` into `~/.local/bin/`, and `reck-pane-holder` at a versioned path there (see [Pane holders](#pane-holders-linux)).
2. Generates a 0600 bearer token at `~/.config/reck/token` if absent.
3. Writes a starter `~/.config/reck/projects.toml` if absent.
4. Writes `RECK_STATION_ROOT` (default `~/projects`) to `~/.config/reck/.env` — the daemon runs in `--mode=station`, which requires it.
5. Renders `~/.config/systemd/user/reck-stationd.service` from the template and installs the `reck-xvfb.service` companion (skip with `RECK_SKIP_CLIPBOARD=1`).
6. `systemctl --user daemon-reload && enable --now`.
7. `sudo loginctl enable-linger $USER` so the service runs at boot without an interactive login (pane holders' scopes need it too).

Re-running upgrades the binaries and reloads the unit; token and config are preserved. To build for the Pi from a Mac, run `make cross`.

### Tunables (env vars)

| Var                   | Default                           |
|-----------------------|-----------------------------------|
| `RECK_ADDR`           | `0.0.0.0:7315`                    |
| `RECK_CLAUDE_BIN`     | `$(command -v claude)`            |
| `RECK_LAUNCHER_PATH`  | `~/.local/bin/reck-pane-launcher` |
| `RECK_STATION_ROOT`   | `~/projects`                      |
| `RECK_SKIP_CLIPBOARD` | unset (set `1` to skip xclip/Xvfb)|

For tailnet-only listening, pass e.g. `RECK_ADDR="$(tailscale ip -4):7315"`.

### Prereqs

```bash
sudo apt update
sudo apt install -y git curl rsync openssh-server bash python3 openssl golang-go
```

`python3` and `openssl` back the Claude Code lifecycle hook shim (it signs every event with HMAC-SHA256). `bash` is required — the shim uses bashisms, so do not switch to dash. If `golang-go` from apt is older than the version in `go.mod`, grab the latest `linux-arm64` tarball from <https://go.dev/dl/> and unpack to `/usr/local/go`.

Install Claude Code per the official Linux ARM64 instructions, then `claude login`; capture `which claude` for `RECK_CLAUDE_BIN`. Install Tailscale: `curl -fsSL https://tailscale.com/install.sh | sh && sudo tailscale up`.

### Verify

```bash
TOKEN=$(cat ~/.config/reck/token)
curl -H "Authorization: Bearer $TOKEN" http://localhost:7315/health
```

Expect JSON with `"ok": true`. From the Mac Satellite, add the station with the Pi's tailnet hostname, port `7315`, and the token contents.

### Service management & troubleshooting

```bash
journalctl --user -u reck-stationd -n 200 --no-pager
systemctl --user status reck-stationd
```

Common causes:

- "resolve claude binary failed" → wrong `--claude=` path in the unit; re-run with `RECK_CLAUDE_BIN=/abs/path/claude`.
- "resolve default shell failed" → `SHELL` unset; pin it in `~/.config/reck/.env`: `SHELL=/bin/bash`.
- "config load failed" → `~/.config/reck/projects.toml` missing, or a `cwd` that doesn't exist.
- Daemon exits immediately → `RECK_STATION_ROOT` not in `~/.config/reck/.env` (`--mode=station` requires it).
- 401 from Satellite → token mismatch; re-copy from `~/.config/reck/token`.
- Pane spawns then dies → `claude` not on the daemon's PATH or not logged in. SSH in, run `claude`, then `systemctl --user restart reck-stationd`.
- Service stops after logout → linger not enabled (`sudo loginctl enable-linger $USER`).
- "image paste unsupported" / chip never appears → the daemon's `xclip` probe failed at startup. Ensure `xclip` is on `$PATH` and `reck-xvfb.service` is active before `reck-stationd` (`systemctl --user status reck-xvfb`). Capability is probed once per daemon lifetime, so a fix needs `systemctl --user restart reck-stationd`; the renderer's `/uploads` fallback keeps paste working meanwhile. See [`docs/concepts/linux-station.md`](../docs/concepts/linux-station.md).

### Pane holders (Linux)

On a Linux station every chat runs under its own `reck-pane-holder`, which keeps the chat, and every job it started, running while `reck-stationd` restarts or crashes. This is the default (`--pane-holder=auto`: on for `--mode=station` on Linux, off on macOS and for a local daemon); the unit needs no flag for it. What survives a restart, what still ends a chat, and how to check: [`docs/reference/pane-holder-protocol.md`](../docs/reference/pane-holder-protocol.md#what-survives-a-daemon-restart). Design: [`docs/plans/chats-survive-daemon-restart.md`](../docs/plans/chats-survive-daemon-restart.md).

- **Enable fallback.** If the holder binary is missing (or not executable) on a first start, the daemon logs `pane-holder DEGRADED` and new chats use daemon-held ptys (chats already in holders are still taken back; see below). Run `ops/install-pane-holder.sh ~/.local/bin` (or the full install) and restart.

- **Out of the kill path.** The daemon starts each holder through the unchanged `reck-pane-launcher` as `systemd-run --user --scope --unit=reck-pane-<pane id>.scope -- reck-pane-holder …`, so it lives in its own scope, not in `reck-stationd.service`'s cgroup (whose `KillMode` stays `control-group`). If `systemd-run` is missing or a test scope can't be created at startup, holders start as the daemon's children instead, and the log says chats won't survive a restart. The same fallback applies to one chat whose scope fails at start (after one retry when the unit name is still taken).
- **Versioned binary.** `ops/install-pane-holder.sh` (run by the install script) installs each build as `~/.local/bin/reck-pane-holder-<hash>`, by rename, and switches the link `~/.local/bin/reck-pane-holder` to it. A running holder's binary is never overwritten. The daemon resolves the link when it starts; the current and the previous build are kept.
- **Files.** Sockets and logs are in `~/.reck/holders/` (0700): `<pane id>.sock` (0600) and `<pane id>.log` (0600), and hook events fired while no daemon was up in `~/.reck/holders/spool/<pane id>.jsonl` (0600), replayed after the restart. The log and spool are removed when the chat is closed, not when it sleeps.
- **Cleanup.** When a chat is closed, deleted or put to sleep, the daemon stops its scope once the holder is gone, which also ends jobs that left the chat's session.
- **Restart delay.** The unit restarts the daemon after 2 s (`RestartSec=2`), with no start limit (`StartLimitIntervalSec=0`), so a crash loop keeps retrying instead of leaving the daemon down; `journalctl --user -u reck-stationd` shows why.
- **Restart.** On SIGTERM the daemon detaches from every holder instead of stopping it; at boot it takes each one back under the same pane id, before any chat is resumed, so a chat that kept running is never resumed a second time, and replays the spooled hook events. `/health` reports `pane_holders`: on/off, scoped (and why not), holder count and versions, reattached, incompatible and unreachable holders, spool counters. A holder it could not take back (a newer protocol, or unreachable) is left running and its chat is not resumed until it is stopped: `curl -X POST -H "Authorization: Bearer $(cat ~/.config/reck/token)" http://127.0.0.1:7315/pane-holders/<pane id>/stop` (daemon token only), or close or remove its project. Logs of chats that ended on their own are removed at the next boot.
- **Turning it off.** Add `RECK_PANE_HOLDER=off` to `~/.config/reck/.env` (read by the unit; the install script keeps that file and prints a notice while the line is there), then `systemctl --user restart reck-stationd`. A `--pane-holder=` flag on `ExecStart` wins over the env, but the install script re-renders the unit and drops it. That boot stops every holder left in `~/.reck/holders/` (scope, log and spool included, one log line each) before resuming chats, so each chat comes back once (`claude --resume`) on a daemon-held pty, and its jobs end. Remove the line and restart to turn holders on again.
- **A name for an extra station.** `RECK_MACHINE=<name>` in `~/.config/reck/.env` (1 to 32 lowercase letters, digits, hyphens) makes the daemon's id `station:<name>`; `/health` shows it as `machine`. Leave it unset on the home station. **Set it before the first start and never change it:** chats and projects are stored under it. A name that isn't valid stops the daemon (exit 2). An orchestrator's project list that says `station` means the home station only.
- **Enable failed (degraded).** If holders are asked for but cannot be enabled on a later boot (the holder binary or its link is gone, ...), the daemon does **not** stop the running holders: it still takes their chats back, logs `pane-holder DEGRADED`, and `/health` shows `"degraded": true` with `degraded_reason`. New chats then use daemon-held ptys until the cause is fixed and the daemon restarted.
- **Holder builds.** A running holder keeps the build it started with until its chat next sleeps or is closed; `/health`'s `pane_holders.versions` counts chats per build (`reck-pane-holder-<hash>`). The install keeps the current and the previous build.
- **Logs** are capped at 5 MiB per holder.
- **Saved output (phase 7).** Every pane, holder or not (the Mac too), keeps its recent output in `~/.reck/scrollback/` (0700): `<pane id>.log` (0600, at most 128 KiB, the last 64 KiB replayed) and `<pane id>.midturn` while its agent is mid-turn. Only agent chats (Claude, Codex) save output, not shells. A chat resumed in a new pane shows that output, a terminal mode reset and a dim `— resumed after <reason> at <time> —` line. That happens by itself after a station reboot or a holder crash (the boot resumes every chat that was running) and on the Mac after any restart. Replayed output is cleaned of clipboard writes, notifications and terminal queries. If the chat was cut off mid-turn the pane offers **Continue**, and nothing is sent until it is clicked. The files go when the chat is closed or deleted; files of chats gone for 14 days are swept at boot. `uninstall-station-linux.sh --purge` removes the dir.
- **Chats slice.** New holder scopes start in `reck-chats.slice` (`--pane-holder-slice`; empty for none). If the slice can't be used, the log says so and scopes start where they did before. Holders started before keep their old scopes and are reattached as before. The memory budget reads each scope's `memory.current` (minus inactive file cache) where the user manager has the memory controller, and sums RSS otherwise. Most distributions delegate only `cpu pids` to `user@.service`; to count per scope, add `Delegate=cpu cpuset io memory pids` in `/etc/systemd/system/user@.service.d/delegate.conf` and reboot (optional). A scope's count includes the background jobs its chat started (dev servers, builds), so with it a chat whose jobs use a lot of memory ranks higher when chats are put to sleep for memory.
- **First deploy.** The first install of a daemon with holders on ends the chats running at that moment once (the old daemon kills them on its way down); they are resumed. From then on, restarts keep chats.

```bash
systemctl --user list-units 'reck-pane-*'      # one scope per chat
pgrep -af reck-pane-holder
curl -s -H "Authorization: Bearer $(cat ~/.config/reck/token)" http://127.0.0.1:7315/health | jq .pane_holders
journalctl --user -u reck-stationd | grep -E 'pane.holder|reattach'
```

### Linux uninstall

```bash
./ops/uninstall-station-linux.sh --dry-run   # what it would do
./ops/uninstall-station-linux.sh
# or also wipe ~/.config/reck and ~/.local/state/reck-stationd:
./ops/uninstall-station-linux.sh --purge
```

The uninstall stops every chat still running in a pane holder (through its socket, then any `reck-pane-*.scope` left) and removes `~/.reck/holders` (sockets, logs, event spool).

Disable boot-survival: `sudo loginctl disable-linger $USER`.
