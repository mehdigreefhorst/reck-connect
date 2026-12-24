#!/usr/bin/env bash
# rollback-db.sh — undo the move of Reck's records into reck.db.
#
# Puts every file the daemon imported back under its own name (from the
# newest <name>.imported-YYYYMMDD copy; an existing file is never
# overwritten), sets reck.db aside as reck.db.rolledback-<unix>, and puts
# back the daemon binary saved as reck-stationd.bak-pre-db-1206.
#
# Anything written only to reck.db after the upgrade (new chats, renames,
# new projects) is not in the old files and is lost to the old daemon;
# the set-aside database still holds it.
#
# Stop the daemon first: systemctl --user stop reck-stationd.service
# Usage: ops/rollback-db.sh [--dry-run]
set -euo pipefail

DRY=0
[ "${1:-}" = "--dry-run" ] && DRY=1
CFG="${HOME}/.config/reck"
# The station's orchestrator state lives under its projects root.
ORCH_STATE="${RECK_ORCH_STATE:-${HOME}/projects/.orchestrator-state}"
# The orchestrators' own folder: their settings.json.
ORCH_DIR="${RECK_ORCH_DIR:-${HOME}/projects/.orchestrator}"
BIN="${HOME}/.local/bin/reck-stationd"
STAMP="$(date +%s)"

run() {
  echo "  $*"
  if [ "$DRY" = 0 ]; then "$@"; fi
}

# systemctl --user cannot see the unit without a user bus (ssh without
# XDG_RUNTIME_DIR, sudo), so a running process also counts.
if { command -v systemctl >/dev/null 2>&1 &&
     systemctl --user is-active reck-stationd.service >/dev/null 2>&1; } ||
   pgrep -x reck-stationd >/dev/null 2>&1; then
  echo "reck-stationd is running; stop it first: systemctl --user stop reck-stationd.service" >&2
  exit 1
fi

echo "==> restoring imported files"
# Newest copy per original name: sort the copies, keep the last per name.
dirs=()
for d in "$CFG" "$ORCH_STATE" "$ORCH_DIR"; do [ -d "$d" ] && dirs+=("$d"); done
[ "${#dirs[@]}" -gt 0 ] && find "${dirs[@]}" -name '*.imported-[0-9]*' -type f 2>/dev/null | sort | while read -r copy; do
  orig="${copy%.imported-*}"
  newest="$(ls -1 "$orig".imported-[0-9]* 2>/dev/null | sort | tail -n 1)"
  [ "$copy" = "$newest" ] || continue
  if [ -e "$orig" ]; then
    echo "  skip $orig: it exists (kept $copy)"
    continue
  fi
  run mv "$copy" "$orig"
done

echo "==> setting reck.db aside"
for f in "$CFG/reck.db" "$CFG/reck.db-wal" "$CFG/reck.db-shm"; do
  [ -e "$f" ] || continue
  b="$(basename "$f")"
  run mv "$f" "$CFG/${b/reck.db/reck.db.rolledback-$STAMP}"
done

echo "==> restoring the previous daemon binary"
if [ -f "$BIN.bak-pre-db-1206" ]; then
  [ -e "$BIN" ] && run mv "$BIN" "$BIN.rolledback-$STAMP"
  run cp -p "$BIN.bak-pre-db-1206" "$BIN"
else
  echo "  no $BIN.bak-pre-db-1206; binary left as it is"
fi

[ "$DRY" = 1 ] && echo "(dry run: nothing changed)"
echo "done. Start the daemon: systemctl --user start reck-stationd.service"
