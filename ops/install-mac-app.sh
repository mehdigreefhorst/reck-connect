#!/usr/bin/env bash
# install-mac-app.sh — install a built Reck Connect Satellite (and, if given,
# the Mac's local daemon) without ever installing an app that can't boot (#300).
#
# Usage:
#   ops/install-mac-app.sh "<path>/Reck Connect Satellite.app" [<built reck-stationd>]
#
# Before anything is touched:
#   1. satellite/scripts/built-app-check.mjs: the renderer must have this Mac's
#      station root compiled in (RECK_STATION_ROOT, from the environment or
#      ~/.config/reck/satellite.env). A build without it boots to
#      "Boot error: VITE_RECK_STATION_ROOT is required at build time".
#   2. satellite/scripts/boot-check.mjs: the built app is started on its own,
#      with an empty HOME and its own user-data folder, and must boot.
# Either failing installs nothing.
#
# Then it waits (up to 30 min) for the running app to be quit by hand
# (Cmd-Q, then "Quit Reck Connect"); it never force-kills. It backs up the
# installed app and daemon, installs both, and opens the app again.
# Everything is written to the log; a refusal is also printed on stderr.
#
# Run it detached (nohup … &) when the shell that starts it lives inside the
# app, so it outlives the app's restart.
#
# Overrides (mostly for tests): RECK_INSTALL_APPS_DIR (/Applications),
# RECK_INSTALL_DAEMON (~/.local/bin/reck-stationd), RECK_INSTALL_LOG,
# RECK_INSTALL_BACKUP_DIR, RECK_INSTALL_WAIT_SECS (1800), RECK_INSTALL_NO_WAIT=1, RECK_INSTALL_NO_OPEN=1,
# RECK_INSTALL_SKIP_BOOT_CHECK=1 (tests only: no Electron in a fixture).

set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPTS="$REPO_ROOT/satellite/scripts"
BUILT="${1:-}"
DAEMON_NEW="${2:-}"
APPS_DIR="${RECK_INSTALL_APPS_DIR:-/Applications}"
DAEMON="${RECK_INSTALL_DAEMON:-$HOME/.local/bin/reck-stationd}"
LOG="${RECK_INSTALL_LOG:-$HOME/.local/share/reck/install-mac-app.log}"
BACKUP_DIR="${RECK_INSTALL_BACKUP_DIR:-$HOME/.local/share/reck/app-backups}"
STAMP="$(date '+%Y%m%d-%H%M%S')"

mkdir -p "$(dirname "$LOG")"
ts() { date '+%H:%M:%S'; }
log() { echo "$(ts) $*" >>"$LOG"; }
refuse() {
  log "refused: $*"
  echo "install-mac-app: refused: $*" >&2
  exit 1
}

[[ -n "$BUILT" && -d "$BUILT" ]] || refuse "no built app at '${BUILT}'"
[[ "$BUILT" == *.app || "$BUILT" == *.app/ ]] || refuse "'$BUILT' is not an .app bundle"
BUILT="$(cd "$BUILT" && pwd)"
APP_BUNDLE="$(basename "$BUILT")"
APP="${APP_BUNDLE%.app}"
if [[ -n "$DAEMON_NEW" ]]; then
  [[ -x "$DAEMON_NEW" ]] || refuse "no daemon binary at '$DAEMON_NEW'"
fi

log "checking $BUILT"
if ! out="$(node "$SCRIPTS/built-app-check.mjs" "$BUILT" 2>&1)"; then
  refuse "${out#refused: }"
fi
log "bundle check passed: the station root is compiled in"

if [[ "${RECK_INSTALL_SKIP_BOOT_CHECK:-}" != "1" ]]; then
  if ! out="$(cd "$REPO_ROOT/satellite" && node scripts/boot-check.mjs "$BUILT" 2>&1)"; then
    refuse "${out#refused: }"
  fi
  log "boot check passed: the built app starts"
fi

app_pid() { pgrep -a -f "$APPS_DIR/$APP_BUNDLE/Contents/MacOS/$APP\$" | head -1; }
# The same app under another brand (docs/white-label.md) has another name but
# shares the settings folder and the local daemon, so it must be quit too.
# Found by the internal name in its app.asar, which no brand changes.
other_brand_pids() {
  local pid bin app
  ps -axo pid=,comm= | while read -r pid bin; do
    [[ "$bin" == "$APPS_DIR"/*.app/Contents/MacOS/* ]] || continue
    app="${bin%%.app/Contents/MacOS/*}.app"
    [[ "$app" != "$APPS_DIR/$APP_BUNDLE" ]] || continue
    grep -aqE '"name": ?"reck-connect-satellite"' "$app/Contents/Resources/app.asar" 2>/dev/null && echo "$pid"
  done
}
if [[ "${RECK_INSTALL_NO_WAIT:-}" != "1" ]]; then
  WAIT_SECS="${RECK_INSTALL_WAIT_SECS:-1800}"
  for pid in $(other_brand_pids); do
    log "waiting for the app under its other name to be quit (pid $pid)"
    for _ in $(seq 1 "$WAIT_SECS"); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
    kill -0 "$pid" 2>/dev/null && refuse "the app under its other name (pid $pid) is still running; quit it first"
  done
  log "waiting for the app to be quit (pid $(app_pid)); up to 30 min"
  for _ in $(seq 1 1800); do [[ -z "$(app_pid)" ]] && break; sleep 1; done
  [[ -z "$(app_pid)" ]] || refuse "the app was still running after 30 min"
  for _ in $(seq 1 20); do pgrep -f "reck-stationd --mode=local" >/dev/null || break; sleep 0.5; done
  log "app is down"
fi

# Stage everything first; nothing installed is touched until both copies exist.
STAGED_APP="$APPS_DIR/.$APP_BUNDLE.new-$STAMP"
OLD_APP="$APPS_DIR/.$APP_BUNDLE.old-$STAMP"
STAGED_DAEMON="$DAEMON.new-$STAMP"
cleanup_staging() { rm -rf "$STAGED_APP"; rm -f "$STAGED_DAEMON"; }
ditto "$BUILT" "$STAGED_APP" 2>>"$LOG" || { cleanup_staging; refuse "could not copy the new app into $APPS_DIR (nothing changed)"; }
if [[ -n "$DAEMON_NEW" ]]; then
  mkdir -p "$(dirname "$DAEMON")"
  cp "$DAEMON_NEW" "$STAGED_DAEMON" 2>>"$LOG" && chmod +x "$STAGED_DAEMON" \
    || { cleanup_staging; refuse "could not stage the new daemon (nothing changed)"; }
fi
if [[ -d "$APPS_DIR/$APP_BUNDLE" ]]; then
  mkdir -p "$BACKUP_DIR"
  tar -czf "$BACKUP_DIR/$APP.$STAMP.app.tgz" -C "$APPS_DIR" "$APP_BUNDLE" \
    || { cleanup_staging; refuse "could not back up the installed app (nothing changed)"; }
  log "old app backed up to $BACKUP_DIR/$APP.$STAMP.app.tgz"
fi

# Swap the app with renames, so it is never half there; put the old one back on failure.
had_old=0
if [[ -d "$APPS_DIR/$APP_BUNDLE" ]]; then
  mv "$APPS_DIR/$APP_BUNDLE" "$OLD_APP" || { cleanup_staging; refuse "could not move the old app aside (nothing changed)"; }
  had_old=1
fi
restore_app() {
  rm -rf "${APPS_DIR:?}/$APP_BUNDLE"
  [[ $had_old == 1 ]] && mv "$OLD_APP" "$APPS_DIR/$APP_BUNDLE"
}
mv "$STAGED_APP" "$APPS_DIR/$APP_BUNDLE" || { restore_app; cleanup_staging; refuse "could not move the new app in (old app restored)"; }

# The daemon last, by rename, so it gets a new file (a signed binary
# overwritten in place can be killed on launch).
if [[ -n "$DAEMON_NEW" ]]; then
  if [[ -f "$DAEMON" ]]; then
    cp -p "$DAEMON" "$DAEMON.bak-$STAMP" || { restore_app; cleanup_staging; refuse "could not back up the daemon (old app restored)"; }
  fi
  mv -f "$STAGED_DAEMON" "$DAEMON" || { restore_app; cleanup_staging; refuse "could not install the daemon (old app restored)"; }
  log "daemon installed (old one kept as $(basename "$DAEMON").bak-$STAMP)"
fi
[[ $had_old == 1 ]] && rm -rf "$OLD_APP"
log "app installed"

if [[ "${RECK_INSTALL_NO_OPEN:-}" != "1" ]]; then
  open -a "$APPS_DIR/$APP_BUNDLE"
  for _ in $(seq 1 60); do
    lsof -nP -iTCP:7315 -sTCP:LISTEN >/dev/null 2>&1 && [[ -n "$(app_pid)" ]] && break
    sleep 0.5
  done
  log "app open: pid $(app_pid), local daemon pid $(lsof -t -nP -iTCP:7315 -sTCP:LISTEN | head -1)"
fi
exit 0
