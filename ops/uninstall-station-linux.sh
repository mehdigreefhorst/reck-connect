#!/usr/bin/env bash
# uninstall-station-linux.sh — disable + remove the systemd unit and the
# installed binaries, and stop every chat still running in a pane holder.
# Leaves ~/.config/reck/ in place (token, projects.toml, log files) so
# config + history survive. Pass --purge to wipe those too.
#
#   --dry-run   print what would be done; stop and remove nothing
#   --purge     also remove ~/.config/reck, ~/.local/state/reck-stationd and
#               the chats' saved output ~/.reck/scrollback
#
# Order: the daemon stops first (with pane holders on it lets every chat run
# on in its holder), then every holder is stopped through its socket (the
# chat and the jobs it started end; scope, log and spool go with it), then
# any reck-pane-*.scope still left, then the holder dir ~/.reck/holders
# (sockets, logs, the event spool), then the binaries.

set -euo pipefail

PURGE=0
DRY_RUN=0
for arg in "$@"; do
  case "${arg}" in
    --purge) PURGE=1 ;;
    --dry-run) DRY_RUN=1 ;;
    *) echo "usage: $0 [--dry-run] [--purge]" >&2; exit 2 ;;
  esac
done

UNIT_NAME="reck-stationd.service"
BIN_DIR="${HOME}/.local/bin"
UNIT_PATH="${HOME}/.config/systemd/user/${UNIT_NAME}"
# Where pane holders keep their sockets, logs and the event spool
# (holder.DefaultDir in daemon/internal/holder).
HOLDER_DIR="${HOME}/.reck/holders"
HOLDER_SCOPES="reck-pane-*.scope"

# run executes its arguments, or with --dry-run only prints them.
run() {
  if [[ "${DRY_RUN}" -eq 1 ]]; then
    echo "    [dry-run] $*"
  else
    "$@"
  fi
}

if [[ "${DRY_RUN}" -eq 1 ]]; then
  echo "==> dry run: nothing is stopped or removed"
fi

# Always stopped, active or not: a daemon in a crash loop is between
# restarts ("activating"), and a restart now would reattach the holders
# stopped below.
echo "==> stopping ${UNIT_NAME}"
run systemctl --user stop "${UNIT_NAME}" 2>/dev/null || true
if systemctl --user is-enabled --quiet "${UNIT_NAME}" 2>/dev/null; then
  echo "==> disabling ${UNIT_NAME}"
  run systemctl --user disable "${UNIT_NAME}" || true
fi
if [[ -f "${UNIT_PATH}" ]]; then
  run rm -f "${UNIT_PATH}"
fi

# Symmetric teardown of the Xvfb companion unit the installer adds.
XVFB_UNIT_NAME="reck-xvfb.service"
XVFB_UNIT_PATH="${HOME}/.config/systemd/user/${XVFB_UNIT_NAME}"
if systemctl --user is-active --quiet "${XVFB_UNIT_NAME}" 2>/dev/null; then
  echo "==> stopping ${XVFB_UNIT_NAME}"
  run systemctl --user stop "${XVFB_UNIT_NAME}" || true
fi
if systemctl --user is-enabled --quiet "${XVFB_UNIT_NAME}" 2>/dev/null; then
  echo "==> disabling ${XVFB_UNIT_NAME}"
  run systemctl --user disable "${XVFB_UNIT_NAME}" || true
fi
run rm -f "${XVFB_UNIT_PATH}"
run systemctl --user daemon-reload || true

# Pane holders outlive the daemon by design: stop them on purpose. Each
# chat ends, with the jobs it started. First through the holder sockets
# (the daemon binary, before it is removed below), then any scope left
# (a holder that no longer answers, or jobs that left their chat).
echo "==> stopping pane holders (every chat still running ends)"
# Only a daemon binary that knows the subcommand: an older one ignores it
# and would start a whole daemon. Bounded, in case a holder hangs.
if [[ -x "${BIN_DIR}/reck-stationd" ]] && grep -aq 'stop-pane-holders' "${BIN_DIR}/reck-stationd"; then
  if command -v timeout >/dev/null 2>&1; then
    run timeout 60 "${BIN_DIR}/reck-stationd" stop-pane-holders --dir "${HOLDER_DIR}" || true
  else
    run "${BIN_DIR}/reck-stationd" stop-pane-holders --dir "${HOLDER_DIR}" || true
  fi
else
  echo "    (the installed reck-stationd cannot stop holders by socket; stopping their scopes)"
fi
run systemctl --user stop "${HOLDER_SCOPES}" || true
echo "==> removing ${HOLDER_DIR} (holder sockets, logs, event spool)"
run rm -rf "${HOLDER_DIR}"

# A running holder keeps its binary's inode, so removing the files is safe
# even if a holder was left running.
run rm -f "${BIN_DIR}/reck-stationd" "${BIN_DIR}/reck-pane-launcher" \
  "${BIN_DIR}/reck-pane-holder" "${BIN_DIR}"/reck-pane-holder-*

if [[ "${PURGE}" -eq 1 ]]; then
  echo "==> --purge: removing ~/.config/reck, ~/.local/state/reck-stationd and ~/.reck/scrollback"
  run rm -rf "${HOME}/.config/reck" "${HOME}/.local/state/reck-stationd" "${HOME}/.reck/scrollback"
fi

echo "==> done."
echo "    Check that no chat is left: systemctl --user list-units '${HOLDER_SCOPES}'"
echo "    To also stop the service surviving reboots: sudo loginctl disable-linger \$USER"
