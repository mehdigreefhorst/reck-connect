#!/usr/bin/env bash
# Tests for reck-mount-watchdog.sh with stand-ins for stat, diskutil, umount,
# sshfs and ps: nothing real is mounted, unmounted or signalled. The ps one
# matters most: the script kills the go-nfsv4 helpers ps lists, and with the
# real ps this test killed the live mount of the Mac it ran on.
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
    RECK_WATCHDOG_UMOUNT="$T/bin/umount" RECK_WATCHDOG_LIMIT_SEC=1 RECK_WATCHDOG_PS="$T/bin/ps" \
    bash "$HERE/reck-mount-watchdog.sh" >"$T/out" 2>&1
}

mkdir -p "$T/bin" "$T/home"
stub diskutil 'echo diskutil >>"$T/calls"'
stub umount 'echo umount >>"$T/calls"'
stub sshfs 'echo sshfs >>"$T/calls"; touch "$T/mounted"'

sleep 60 & helper=$!
stub ps "echo '$helper 1 go-nfsv4-1.2.1'; echo '$$ 1 some-other-process'"

stub stat '[[ "$1" == *sentinel ]]'
run
check "a live mount is left alone" '[[ ! -s "$T/calls" ]]'

stub stat '[[ -e "$T/mounted" ]] && exit 0; trap "" TERM ALRM; exec sleep 30'
run
check "a hung check is given up and the mount remounted" 'grep -q sshfs "$T/calls" && grep -q "remount succeeded" "$T/out"'
check "the orphaned helper is reaped, and only the helper" '! kill -0 $helper 2>/dev/null'
check "within seconds" '(( SECONDS < 10 ))'

stub stat '[[ -e "$T/mounted" && "$1" != *sentinel ]] && exit 1; [[ "$1" == *sentinel ]] && exit 0; exec sleep 30'
run
check "a dead mount whose sentinel is still cached is remounted" 'grep -q sshfs "$T/calls" && grep -q "remount succeeded" "$T/out"'

stub stat '[[ -e "$T/mounted" ]] && exit 0; exec sleep 30'
stub diskutil 'echo diskutil >>"$T/calls"; exec sleep 30'
run
check "a hung diskutil falls back to umount -f" 'grep -q umount "$T/calls" && grep -q "remount succeeded" "$T/out"'

exit $fails
