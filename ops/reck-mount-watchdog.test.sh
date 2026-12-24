#!/usr/bin/env bash
# Tests for reck-mount-watchdog.sh with stand-ins for stat, diskutil, umount
# and sshfs: nothing real is mounted, unmounted or signalled.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
fails=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fails=1; fi; }
stub() { printf '#!/bin/bash\n%s\n' "$2" >"$T/bin/$1"; chmod +x "$T/bin/$1"; }

run() {
  : >"$T/calls"; rm -f "$T/mounted"
  SECONDS=0
  HOME="$T/home" PATH="$T/bin:/usr/bin:/bin" T="$T" RECK_STATION_ROOT=/srv/projects \
    RECK_WATCHDOG_STAT="$T/bin/stat" RECK_WATCHDOG_DISKUTIL="$T/bin/diskutil" \
    RECK_WATCHDOG_UMOUNT="$T/bin/umount" RECK_WATCHDOG_LIMIT_SEC=1 \
    bash "$HERE/reck-mount-watchdog.sh" >"$T/out" 2>&1
}

mkdir -p "$T/bin" "$T/home"
stub diskutil 'echo diskutil >>"$T/calls"'
stub umount 'echo umount >>"$T/calls"'
stub sshfs 'echo sshfs >>"$T/calls"; touch "$T/mounted"'

stub stat 'exit 0'
run
check "a live mount is left alone" '[[ ! -s "$T/calls" ]]'

stub stat '[[ -e "$T/mounted" ]] && exit 0; trap "" TERM ALRM; exec sleep 30'
run
check "a hung check is given up and the mount remounted" 'grep -q sshfs "$T/calls" && grep -q "remount succeeded" "$T/out"'
check "within seconds" '(( SECONDS < 10 ))'

stub diskutil 'echo diskutil >>"$T/calls"; exec sleep 30'
run
check "a hung diskutil falls back to umount -f" 'grep -q umount "$T/calls" && grep -q "remount succeeded" "$T/out"'

exit $fails
