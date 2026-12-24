#!/usr/bin/env bash
# Tests ops/rollback-db.sh in a throwaway HOME with a stubbed systemctl.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
fail() { echo "FAIL: $*"; exit 1; }

setup() {
  T="$(mktemp -d)"
  export HOME="$T/home"
  mkdir -p "$HOME/.config/reck/sessions" "$HOME/.local/bin" "$T/bin"
  echo old > "$HOME/.config/reck/projects.toml.imported-20261206"
  echo older > "$HOME/.config/reck/projects.toml.imported-20261201"
  echo a > "$HOME/.config/reck/sessions/a.json.imported-20261206"
  mkdir -p "$HOME/.config/reck/artifacts/p1"
  echo chips > "$HOME/.config/reck/artifacts/p1/s1.json.imported-20261207"
  mkdir -p "$HOME/.config/reck/usage"
  echo usage > "$HOME/.config/reck/usage/usage.db.imported-20261224"
  mkdir -p "$HOME/projects/.orchestrator"
  echo orch > "$HOME/projects/.orchestrator/settings.json.imported-20261224"
  echo settings > "$HOME/.config/reck/artifacts-settings.json.imported-20261224"
  echo kept > "$HOME/.config/reck/sessions/b.json"
  mkdir -p "$HOME/projects/.orchestrator-state"
  echo list > "$HOME/projects/.orchestrator-state/orchestrators.json.imported-20261207"
  echo newer > "$HOME/.config/reck/sessions/b.json.imported-20261206"
  echo db > "$HOME/.config/reck/reck.db"
  echo wal > "$HOME/.config/reck/reck.db-wal"
  echo new > "$HOME/.local/bin/reck-stationd"
  echo prev > "$HOME/.local/bin/reck-stationd.bak-pre-db-1206"
  printf '#!/bin/sh\n[ "$2" = is-active ] && { echo %s; [ %s = active ]; exit $?; }\nexit 0\n' "$1" "$1" > "$T/bin/systemctl"
  chmod +x "$T/bin/systemctl"
  # pgrep: "running" only when the second argument says so.
  printf '#!/bin/sh\n[ "%s" = running ] && { echo 4242; exit 0; }\nexit 1\n' "${2:-stopped}" > "$T/bin/pgrep"
  chmod +x "$T/bin/pgrep"
  export PATH="$T/bin:$PATH"
}

# Refuses while the daemon runs, and changes nothing.
setup active
if bash "$here/rollback-db.sh" >/dev/null 2>&1; then fail "ran while the daemon was active"; fi
[ -f "$HOME/.config/reck/reck.db" ] || fail "changed files while refusing"
[ -f "$HOME/.config/reck/projects.toml.imported-20261206" ] || fail "renamed while refusing"

# Refuses when systemctl cannot see the daemon (no user bus) but it runs.
setup inactive running
if bash "$here/rollback-db.sh" >/dev/null 2>&1; then fail "ran while a reck-stationd process existed"; fi
[ -f "$HOME/.config/reck/reck.db" ] || fail "changed files while refusing (pgrep)"

# Dry run changes nothing.
setup inactive
bash "$here/rollback-db.sh" --dry-run >/dev/null
[ -f "$HOME/.config/reck/reck.db" ] || fail "dry run moved reck.db"
[ ! -f "$HOME/.config/reck/projects.toml" ] || fail "dry run restored a file"

# The real run.
setup inactive
bash "$here/rollback-db.sh" >/dev/null
[ "$(cat "$HOME/.config/reck/projects.toml")" = old ] || fail "projects.toml not restored from the newest copy"
[ "$(cat "$HOME/.config/reck/sessions/a.json")" = a ] || fail "a.json not restored"
[ "$(cat "$HOME/projects/.orchestrator-state/orchestrators.json")" = list ] || fail "the orchestrator list was not restored"
[ "$(cat "$HOME/.config/reck/artifacts/p1/s1.json")" = chips ] || fail "an artifact file in a project folder was not restored"
[ "$(cat "$HOME/.config/reck/usage/usage.db")" = usage ] || fail "usage.db not restored"
[ "$(cat "$HOME/projects/.orchestrator/settings.json")" = orch ] || fail "the orchestrators' settings were not restored"
[ "$(cat "$HOME/.config/reck/artifacts-settings.json")" = settings ] || fail "a settings file was not restored"
[ "$(cat "$HOME/.config/reck/sessions/b.json")" = kept ] || fail "an existing b.json was overwritten"
[ -f "$HOME/.config/reck/sessions/b.json.imported-20261206" ] || fail "the copy that could not be restored was removed"
[ ! -e "$HOME/.config/reck/reck.db" ] || fail "reck.db still in place"
[ ! -e "$HOME/.config/reck/reck.db-wal" ] || fail "reck.db-wal still in place"
ls "$HOME/.config/reck/" | grep -q '^reck.db.rolledback-' || fail "reck.db not kept aside"
[ "$(cat "$HOME/.local/bin/reck-stationd")" = prev ] || fail "binary not restored"
echo PASS

# Without an orchestrator state folder (a station that never ran one) the
# rest is still restored.
setup inactive
rm -rf "$HOME/projects"
bash "$here/rollback-db.sh" >/dev/null || fail "a missing orchestrator folder stopped the rollback"
[ -f "$HOME/.config/reck/projects.toml" ] || fail "projects.toml not restored without an orchestrator folder"
echo PASS
