#!/usr/bin/env bash
# reck-codex-hook.sh — bridges a Codex CLI lifecycle hook into the
# reck-stationd agent-event endpoint. Mirror of reck-claude-hook.sh:
# same HMAC contract, same fail-closed posture, same env-var surface.
#
# Invoked by Codex with:
#   $1 = canonical Reck kind
#        (session_start|user_prompt|pre_tool|post_tool|permission_request|
#         pre_compact|post_compact|stop)
#   stdin = raw codex hook payload (JSON; contains hook_event_name, session_id, cwd, etc.)
#
# The daemon enforces an HMAC-SHA256 signature over METHOD + "\n" +
# PATH + "\n" + BODY computed with the pane-specific RECK_HOOK_SECRET
# the daemon injects on spawn. Headers also carry a unix-second
# timestamp and a 16-byte random nonce for replay defense.
#
# Required env (all set by reck-stationd at pane spawn time):
#   RECK_PANE_ID       — the daemon's id for this pane
#   RECK_PROJECT_ID    — the project this pane belongs to
#   RECK_DAEMON_URL    — base URL of the local daemon
#   RECK_HOOK_SECRET   — the per-pane HMAC secret
#
# Fail-closed: if any required env var is missing, exit 0 silently.
# NEVER fall back to unauthenticated POST.

set -euo pipefail

KIND="${1:-}"
if [ -z "$KIND" ]; then
  exit 0
fi
if [ -z "${RECK_PANE_ID:-}" ] || [ -z "${RECK_DAEMON_URL:-}" ] \
   || [ -z "${RECK_HOOK_SECRET:-}" ] || [ -z "${RECK_PROJECT_ID:-}" ]; then
  exit 0
fi

DAEMON_BASE="${RECK_DAEMON_URL%/}"
PATH_PART="/panes/${RECK_PANE_ID}/agent-event"
URL="${DAEMON_BASE}${PATH_PART}?kind=${KIND}&agent=codex"

BODY_FILE="$(mktemp -t reck-codex-hook-body.XXXXXXXX)"
CANON_FILE="$(mktemp -t reck-codex-hook-canon.XXXXXXXX)"
trap 'rm -f "$BODY_FILE" "$CANON_FILE"' EXIT

# Read codex's stdin payload, merge in project_id at the JSON-object
# root (daemon requires it for routing). Codex's payload is JSON with
# fields like hook_event_name, session_id, turn_id, cwd, model — we
# pass it through unchanged aside from the project_id injection.
AT_MS="$(python3 -c '
import json, sys, time
project_id = sys.argv[1]
out_path = sys.argv[2]
raw = sys.stdin.read().strip()
try:
    obj = json.loads(raw) if raw else {}
    if not isinstance(obj, dict):
        obj = {"payload": obj}
except Exception:
    obj = {"payload": raw}
obj["project_id"] = project_id
with open(out_path, "w", encoding="utf-8") as f:
    f.write(json.dumps(obj, separators=(",", ":")))
print(int(time.time() * 1000))
' "$RECK_PROJECT_ID" "$BODY_FILE")"

TS="$(date +%s)"
NONCE="$(openssl rand -hex 16)"

{
  printf 'POST\n'
  printf '%s\n' "$PATH_PART"
  cat "$BODY_FILE"
} > "$CANON_FILE"

SIG="$(openssl dgst -sha256 -hmac "$RECK_HOOK_SECRET" -hex < "$CANON_FILE" \
       | awk '{print $NF}')"

# --- reck-spool v1 begin (identical in every Reck hook script) ---
# Phase 5 of docs/plans/chats-survive-daemon-restart.md: a chat running in
# a pane holder outlives the daemon, so its hooks can fire while no daemon
# is up. Only such panes get RECK_EVENT_SPOOL (<holder dir>/spool/<pane>.jsonl);
# when the POST fails, this appends one JSON line carrying exactly what the
# POST would have, and the daemon replays it after it takes the chat back.
# Writer protocol (see daemon/internal/hookspool): 0700 dir, 0600 file,
# O_NOFOLLOW, flock with a short bounded wait, re-check the file is still
# the spool under the lock, one write per line. At the size cap usage
# samples go first, then the oldest lines. Never blocks long, never fails.
RECK_SPOOL_PY='
import fcntl, json, os, stat, sys, time
MAX_LINE = 65536
MAX_FILE = 1048576
spool, pane, route, kind, agent, path, body_file, sig, ts, nonce, at_ms = sys.argv[1:12]
deadline = time.time() + 1.0
d = os.path.dirname(spool)
try:
    os.mkdir(d, 0o700)
except FileExistsError:
    pass
st = os.lstat(d)
if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077:
    sys.exit(0)
with open(body_file, "r", encoding="utf-8") as f:
    body = f.read()
rec = {"v": 1, "at_ms": int(at_ms), "pane_id": pane, "route": route, "agent": agent,
       "path": path, "body": body, "sig": sig, "ts": ts, "nonce": nonce}
if kind:
    rec["kind"] = kind
line = (json.dumps(rec, separators=(",", ":")) + "\n").encode("utf-8")
if len(line) > MAX_LINE:
    sys.exit(0)
USAGE = b"\"route\":\"usage-sample\""
def compact(fd):
    os.lseek(fd, 0, os.SEEK_SET)
    data = b""
    while len(data) <= 2 * MAX_FILE:
        chunk = os.read(fd, 65536)
        if not chunk:
            break
        data += chunk
    lines = [l + b"\n" for l in data.split(b"\n") if l]
    usage = [i for i, l in enumerate(lines) if USAGE in l]
    keep_usage = -1 if route == "usage-sample" or not usage else usage[-1]
    lines = [l for i, l in enumerate(lines) if USAGE not in l or i == keep_usage]
    kept, total = [], len(line)
    for l in reversed(lines):
        if total + len(l) > MAX_FILE // 2:
            break
        kept.append(l)
        total += len(l)
    kept.reverse()
    os.ftruncate(fd, 0)
    os.write(fd, b"".join(kept) + line)
while time.time() < deadline:
    fd = os.open(spool, os.O_RDWR | os.O_APPEND | os.O_CREAT | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
    try:
        locked = False
        while time.time() < deadline:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                locked = True
                break
            except BlockingIOError:
                time.sleep(0.01)
        if not locked:
            sys.exit(0)
        fs = os.fstat(fd)
        try:
            cur = os.lstat(spool)
        except FileNotFoundError:
            cur = None
        if cur is None or (cur.st_dev, cur.st_ino) != (fs.st_dev, fs.st_ino):
            continue
        if not stat.S_ISREG(fs.st_mode) or fs.st_uid != os.getuid():
            sys.exit(0)
        if fs.st_size + len(line) > MAX_FILE:
            compact(fd)
        else:
            os.write(fd, line)
        break
    finally:
        os.close(fd)
'
# --- reck-spool v1 end ---

if ! curl -sS --max-time 2 \
  -X POST "$URL" \
  -H "Content-Type: application/json" \
  -H "X-Reck-Hook-Sig: $SIG" \
  -H "X-Reck-Hook-Ts: $TS" \
  -H "X-Reck-Hook-Nonce: $NONCE" \
  --data-binary "@$BODY_FILE" \
  >/dev/null 2>&1; then
  # No daemon answered (a restart gap, or a crash). Spool only where the
  # daemon asked for it (holder panes); otherwise the event is dropped.
  if [ -n "${RECK_EVENT_SPOOL:-}" ]; then
    python3 -c "$RECK_SPOOL_PY" "$RECK_EVENT_SPOOL" "$RECK_PANE_ID" agent-event "$KIND" codex \
      "$PATH_PART" "$BODY_FILE" "$SIG" "$TS" "$NONCE" "$AT_MS" >/dev/null 2>&1 || true
  fi
fi
