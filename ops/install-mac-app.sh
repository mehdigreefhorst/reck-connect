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
# RECK_INSTALL_BACKUP_DIR, RECK_INSTALL_NO_WAIT=1, RECK_INSTALL_NO_OPEN=1,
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
if [[ "${RECK_INSTALL_NO_WAIT:-}" != "1" ]]; then
  log "waiting for the app to be quit (pid $(app_pid)); up to 30 min"
  for _ in $(seq 1 1800); do [[ -z "$(app_pid)" ]] && break; sleep 1; done
  [[ -z "$(app_pid)" ]] || refuse "the app was still running after 30 min"
  for _ in $(seq 1 20); do pgrep -f "reck-stationd --mode=local" >/dev/null || break; sleep 0.5; done
  log "app is down"
fi

if [[ -n "$DAEMON_NEW" ]]; then
  if [[ -f "$DAEMON" ]]; then
    cp -p "$DAEMON" "$DAEMON.bak-$STAMP" || refuse "could not back up the daemon"
  fi
  mkdir -p "$(dirname "$DAEMON")"
  cp "$DAEMON_NEW" "$DAEMON" && chmod +x "$DAEMON" || refuse "could not install the daemon"
  log "daemon installed (old one kept as $(basename "$DAEMON").bak-$STAMP)"
fi

if [[ -d "$APPS_DIR/$APP_BUNDLE" ]]; then
  mkdir -p "$BACKUP_DIR"
  tar -czf "$BACKUP_DIR/$APP.$STAMP.app.tgz" -C "$APPS_DIR" "$APP_BUNDLE" || refuse "could not back up the installed app"
  log "old app backed up to $BACKUP_DIR/$APP.$STAMP.app.tgz"
  rm -rf "${APPS_DIR:?}/$APP_BUNDLE"
fi
cp -R "$BUILT" "$APPS_DIR/" || refuse "could not copy the app into $APPS_DIR"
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
