#!/usr/bin/env bash
# install-pane-holder.sh — build reck-pane-holder and install it at a
# versioned path, without ever overwriting a binary a running holder uses.
#
#   ops/install-pane-holder.sh <bin dir>
#
# Each build goes to <bin dir>/reck-pane-holder-<hash>, where <hash> is the
# first 12 hex digits of the build's sha256 (the build is reproducible:
# -trimpath, no VCS stamp, so the same source gives the same name). The file
# is written under a temporary name and renamed into place, and the stable
# name <bin dir>/reck-pane-holder is a symlink switched to it by rename.
# reck-stationd resolves that link at start (see defaultPaneHolderPath), so
# new chats run the new build after the daemon restarts, while chats already
# running keep the file they were started from: it is never replaced, and
# on Linux a file removed from under a running process stays readable to
# it. The current build and the one the link pointed to before are kept
# (or, without one, the newest other build); older builds are removed.
#
# Called by install-station-linux.sh. See
# docs/plans/chats-survive-daemon-restart.md, phase 3.

set -euo pipefail

BIN_DIR="${1:?usage: install-pane-holder.sh <bin dir>}"
REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PKG=./daemon/cmd/reck-pane-holder

mkdir -p "${BIN_DIR}"
tmp_plain="$(mktemp "${BIN_DIR}/.reck-pane-holder.build.XXXXXX")"
tmp_final="$(mktemp "${BIN_DIR}/.reck-pane-holder.final.XXXXXX")"
tmp_link="${BIN_DIR}/.reck-pane-holder.link.$$"
trap 'rm -f "${tmp_plain}" "${tmp_final}" "${tmp_link}"' EXIT

# The name comes from a build without a version stamp; the installed file
# carries that name as its --version (and in its hello to the daemon).
( cd "${REPO_ROOT}" && go build -trimpath -buildvcs=false -o "${tmp_plain}" "${PKG}" )
hash="$(sha256sum "${tmp_plain}" | cut -c1-12)"
target="${BIN_DIR}/reck-pane-holder-${hash}"

if [[ -e "${target}" ]]; then
  echo "    reck-pane-holder-${hash} already installed (kept)"
  touch -c "${target}" # newest, for the pruning below
else
  ( cd "${REPO_ROOT}" && go build -trimpath -buildvcs=false \
      -ldflags "-X main.version=${hash}" -o "${tmp_final}" "${PKG}" )
  chmod 0755 "${tmp_final}"
  mv -f "${tmp_final}" "${target}" # rename: atomic, never in place
  echo "    installed ${target}"
fi

# What the link pointed to before this run: never pruned.
prev=""
if [[ -L "${BIN_DIR}/reck-pane-holder" ]]; then
  prev="$(readlink "${BIN_DIR}/reck-pane-holder")"
  [[ "${prev}" == /* ]] || prev="${BIN_DIR}/${prev}"
fi

# Switch the stable name by rename, so it never points at nothing.
ln -sfn "$(basename "${target}")" "${tmp_link}"
mv -fT "${tmp_link}" "${BIN_DIR}/reck-pane-holder"
echo "    ${BIN_DIR}/reck-pane-holder -> $(basename "${target}")"

# Keep the current build and the previous one; remove the rest.
mapfile -t others < <(ls -1t "${BIN_DIR}"/reck-pane-holder-* 2>/dev/null | grep -vxF "${target}" || true)
keep="${prev}"
if [[ -z "${keep}" || "${keep}" == "${target}" || ! -e "${keep}" ]]; then
  keep="${others[0]:-}" # no previous link: the newest other build
fi
for f in "${others[@]}"; do
  [[ "${f}" == "${keep}" ]] && continue
  rm -f -- "${f}"
  echo "    removed old ${f}"
done
