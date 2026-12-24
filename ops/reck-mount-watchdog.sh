#!/usr/bin/env bash
# reck-mount-watchdog — periodic liveness check for the reck projects mount.
# Invoked every 60 s by eu.verwey.reck-mount LaunchAgent.
# Exits 0 either way (success = mount live, or remount attempted).

set -u

MOUNT_POINT="$HOME/reck/projects"
SENTINEL="$MOUNT_POINT/.reck-mount-sentinel"
SSH_HOST="reck-station"              # Host alias in ~/.ssh/config

log() {
  printf '%s reck-mount-watchdog: %s\n' "$(date '+%F %T')" "$*"
}

# RECK_STATION_ROOT is injected by the LaunchAgent's EnvironmentVariables
# block (see ops/eu.verwey.reck-mount.plist.tmpl) which install-satellite.sh
# renders with the operator-supplied value. Fail loudly if absent — a
# silent fallback to the upstream default `/Users/reck-connect/projects`
# would mount against a wrong/non-existent path and leave the mount
# point empty with no obvious cause.
if [[ -z "${RECK_STATION_ROOT:-}" ]]; then
  log "RECK_STATION_ROOT is unset — refusing to mount. Re-run install-satellite.sh with RECK_STATION_ROOT set."
  exit 1
fi
# install-satellite.sh substitutes __RECK_STATION_ROOT__ in the plist
# template. If the rendered plist still carries the placeholder
# (substitution skipped, manual edit, etc.) sshfs would mount against
# a literal path containing colons and underscores — wrong but not
# obviously so. Catch it loudly here.
if [[ "$RECK_STATION_ROOT" == __*__ ]]; then
  log "RECK_STATION_ROOT looks like an unsubstituted placeholder ($RECK_STATION_ROOT) — re-run install-satellite.sh."
  exit 0
fi
REMOTE_PATH="$RECK_STATION_ROOT"

# Overrides for ops/reck-mount-watchdog.test.sh only.
STAT="${RECK_WATCHDOG_STAT:-/usr/bin/stat}"
DISKUTIL="${RECK_WATCHDOG_DISKUTIL:-/usr/sbin/diskutil}"
UMOUNT="${RECK_WATCHDOG_UMOUNT:-/sbin/umount}"
PS="${RECK_WATCHDOG_PS:-/bin/ps}"
LIMIT_SEC="${RECK_WATCHDOG_LIMIT_SEC:-10}"

# Run a command for at most $1 seconds. On a dead mount a file call never
# returns, and may not even react to a signal; so the command runs in the
# background and is left behind (it ends once the mount is taken down)
# rather than waited for. Without this the watchdog hung on its own check
# and launchd never started another one (#353).
with_limit() {
  local ticks=$(( $1 * 5 )) pid
  shift
  "$@" >/dev/null 2>&1 &
  pid=$!
  while kill -0 "$pid" 2>/dev/null; do
    if (( ticks-- <= 0 )); then
      disown "$pid" 2>/dev/null
      kill -9 "$pid" 2>/dev/null
      return 124
    fi
    sleep 0.2
  done
  wait "$pid"
}

# The sentinel alone proves nothing: macOS keeps answering it from its cache
# after the mount has died (#355). A name nobody asked for before has to go
# to the mount: "no such file" is a live answer, silence is not.
mount_alive() {
  with_limit "$LIMIT_SEC" "$STAT" "$SENTINEL" || return 1
  with_limit "$LIMIT_SEC" "$STAT" "$MOUNT_POINT/.reck-mount-probe-$$-$RANDOM$RANDOM"
  [[ $? -ne 124 ]]
}

if mount_alive; then
  exit 0
fi

log "mount does not answer — remounting"
with_limit "$LIMIT_SEC" "$DISKUTIL" unmount force "$MOUNT_POINT" \
  || with_limit "$LIMIT_SEC" "$UMOUNT" -f "$MOUNT_POINT" || true
if ! with_limit "$LIMIT_SEC" /bin/mkdir -p "$MOUNT_POINT"; then
  log "the mount point still does not answer — will retry next tick"
  exit 0
fi

# FUSE-T (≤macOS 15) runs an NFSv4 loopback helper alongside sshfs. The
# helper basename used to be `go-nfsv4`; FUSE-T 1.2.x renamed it to
# `go-nfsv4-<version>` (e.g. `go-nfsv4-1.2.1`), and a future 1.3.x will
# carry its own suffix. Match by prefix, not exact equality, so the
# reaper keeps working across helper versions.
#
# If the sshfs parent dies unexpectedly (Tailscale flap, perl-alarm kill
# from this script, OOM) the helper can outlive it as an orphan, hold an
# idle NFS endpoint, and accumulate across watchdog ticks — one leaked
# helper per dead sshfs, never reaped by hand.
#
# diskutil unmount force handles the kernel-side teardown, but does NOT
# reap the userland helper. Do it explicitly here, but *narrowly*: only
# kill helper processes whose parent has died (PPID=1, reparented to
# launchd). A helper serving another live FUSE-T mount still has its
# sshfs as parent and is left alone. SIGTERM first, settle, SIGKILL any
# stragglers.
#
# macOS 26 (Tahoe) FUSE-T uses FSKit instead and spawns no helper, so
# the ps query returns nothing and the block is a no-op. See
# ops/README.md §"FUSE-T on macOS 26" for the upgrade recipe.
# `ucomm` is BSD ps's basename-only command column; `comm` on macOS
# reports the full exec path, which would miss a prefix match.
orphan_pids=$("$PS" -u "$UID" -o pid=,ppid=,ucomm= 2>/dev/null \
  | awk '$2 == 1 && $3 ~ /^go-nfsv4/ { print $1 }')
if [[ -n "$orphan_pids" ]]; then
  # Flatten newlines to spaces for the log line.
  log "reaping orphaned go-nfsv4 helpers (PPID=1): $(echo $orphan_pids)"
  # shellcheck disable=SC2086 # intentional word-splitting of pid list
  kill $orphan_pids 2>/dev/null || true
  sleep 1
  for pid in $orphan_pids; do
    if kill -0 "$pid" 2>/dev/null; then
      log "go-nfsv4 pid $pid still alive after SIGTERM — SIGKILL"
      kill -9 "$pid" 2>/dev/null || true
    fi
  done
fi

if ! command -v sshfs >/dev/null 2>&1; then
  log "sshfs binary not found on PATH — is fuse-t-sshfs installed?"
  exit 0
fi

# sshfs stderr capture moved out of /tmp into the same per-user log dir
# the LaunchAgent's StandardErrorPath now uses. install-satellite.sh
# creates this directory before bootstrapping the agent; we mkdir -p
# here too so an out-of-band run still finds a writable location.
LOG_DIR="$HOME/Library/Logs/reck-stationd"
mkdir -p "$LOG_DIR"
SSHFS_ERR="$LOG_DIR/mount-sshfs.err"
: >"$SSHFS_ERR"

# Hard 15s timeout — sshfs with -o reconnect can otherwise background-retry
# indefinitely and block this script from ever exiting, which freezes
# launchd's StartInterval and leaves the mount dead until manual kick.
# macOS has no timeout(1); perl's alarm is always available. The outer
# 2>/dev/null suppresses bash's "Alarm clock: 14" diagnostic that would
# otherwise land in the log when perl is killed by its own alarm.
( /usr/bin/perl -e 'alarm shift @ARGV; exec @ARGV' 15 sshfs \
    "$SSH_HOST:$REMOTE_PATH" "$MOUNT_POINT" \
    -o reconnect,ServerAliveInterval=15,ServerAliveCountMax=3 \
    -o volname="Reck Projects" \
    -o noappledouble \
    -o auto_cache \
    `# Cache TTLs cut redundant stat/readdir round-trips during editor + LSP` \
    `# storms (a cold walk over ~5k files dropped from 15s to sub-second in` \
    `# local benchmarks). Trade: external writes on the station appear with` \
    `# up to 60s lag — acceptable for code/docs.` \
    -o cache_timeout=60,cache_stat_timeout=60,cache_dir_timeout=60,cache_link_timeout=60 \
    `# Cipher selection moved to the ~/.ssh/config Host reck-station` \
    `# block — fuse-t-sshfs's option parser splits comma-separated -o` \
    `# values into multiple options, breaking '-o Ciphers=A,B' which` \
    `# sshfs then tries to interpret 'B' as its own option. The` \
    `# Ciphers directive in ssh_config is the canonical place anyway.` \
    -o Compression=yes \
    -o defer_permissions 2>"$SSHFS_ERR" ) 2>/dev/null
ec=$?
if [[ $ec -ne 0 ]]; then
  if [[ -s "$SSHFS_ERR" ]]; then
    log "sshfs failed (exit $ec): $(tr '\n' ' ' <"$SSHFS_ERR")"
  else
    log "sshfs failed (exit $ec)"
  fi
fi

sleep 1
if mount_alive; then
  log "remount succeeded"
else
  log "remount did not produce a live sentinel — will retry next tick"
fi
exit 0
