#!/usr/bin/env bash
# reck-statusline.sh — bridges the Claude Code statusline payload into the
# reck-stationd usage-telemetry endpoint, then renders a statusline.
#
# Claude Code invokes the configured statusLine command once per render
# with the status JSON on stdin. Unlike lifecycle hooks (an additive
# array), settings.json.statusLine is a single value — so this shim is
# installed as THE statusLine and, to avoid hijacking a user's own
# statusline, it chains to whatever statusLine command was configured
# before Reck took over.
#
#   $1 = the user's prior statusLine command, captured at install time
#        (may be empty). Rendered by piping the same payload into it.
#
# Forwarding is best-effort and fully fail-closed: if the per-pane env the
# daemon injects at spawn is absent (i.e. this Claude session isn't a reck
# pane), we forward nothing and just render. Forwarding runs in the
# background so it never adds latency to the statusline render.
#
# Auth mirrors reck-claude-hook.sh: HMAC-SHA256 over METHOD + "\n" + PATH
# + "\n" + BODY with the pane's RECK_HOOK_SECRET, plus a timestamp and
# nonce for replay defense.

set -uo pipefail

PRIOR="${1:-}"

# Read the status payload once; JSON never contains NUL so a shell var is
# a faithful carrier for both the forward and the chained render.
PAYLOAD="$(cat)"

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

# --- forward to the daemon (background, best-effort) ---
if [ -n "${RECK_PANE_ID:-}" ] && [ -n "${RECK_DAEMON_URL:-}" ] \
   && [ -n "${RECK_HOOK_SECRET:-}" ] && [ -n "${RECK_PROJECT_ID:-}" ]; then
  (
    DAEMON_BASE="${RECK_DAEMON_URL%/}"
    PATH_PART="/panes/${RECK_PANE_ID}/usage-sample"
    URL="${DAEMON_BASE}${PATH_PART}?agent=claude-code"

    BODY_FILE="$(mktemp -t reck-sl-body.XXXXXXXX)" || exit 0
    CANON_FILE="$(mktemp -t reck-sl-canon.XXXXXXXX)" || { rm -f "$BODY_FILE"; exit 0; }
    trap 'rm -f "$BODY_FILE" "$CANON_FILE"' EXIT

    # Merge project_id into the payload root (required by the daemon) and
    # write the exact bytes we will sign + send. python3 ships with the
    # Xcode CLT the daemon already depends on; jq is not guaranteed.
    AT_MS="$(printf '%s' "$PAYLOAD" | python3 -c '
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
' "$RECK_PROJECT_ID" "$BODY_FILE")" || exit 0

    TS="$(date +%s)"
    NONCE="$(openssl rand -hex 16)"
    {
      printf 'POST\n'
      printf '%s\n' "$PATH_PART"
      cat "$BODY_FILE"
    } > "$CANON_FILE"
    SIG="$(openssl dgst -sha256 -hmac "$RECK_HOOK_SECRET" -hex < "$CANON_FILE" | awk '{print $NF}')"

    if ! curl -sS --max-time 2 \
      -X POST "$URL" \
      -H "Content-Type: application/json" \
      -H "X-Reck-Hook-Sig: $SIG" \
      -H "X-Reck-Hook-Ts: $TS" \
      -H "X-Reck-Hook-Nonce: $NONCE" \
      --data-binary "@$BODY_FILE" \
      >/dev/null 2>&1; then
      # No daemon answered: spool only on holder panes (see the block above).
      if [ -n "${RECK_EVENT_SPOOL:-}" ]; then
        python3 -c "$RECK_SPOOL_PY" "$RECK_EVENT_SPOOL" "$RECK_PANE_ID" usage-sample "" claude-code \
          "$PATH_PART" "$BODY_FILE" "$SIG" "$TS" "$NONCE" "$AT_MS" >/dev/null 2>&1 || true
      fi
    fi
  ) &
fi

# --- render the statusline ---
# Chain to the user's prior statusLine if we captured one; otherwise emit
# a minimal, sensible default (model + context% + 5h quota%) so the line
# isn't blank. Any failure degrades to an empty line — a statusline must
# never error.
if [ -n "$PRIOR" ]; then
  printf '%s' "$PAYLOAD" | bash -c "$PRIOR"
else
  printf '%s' "$PAYLOAD" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
parts = []
m = (d.get("model") or {}).get("display_name")
if m:
    parts.append(str(m))
cw = d.get("context_window") or {}
up = cw.get("used_percentage")
if up is not None:
    parts.append("ctx %d%%" % round(up))
rl = (d.get("rate_limits") or {}).get("five_hour") or {}
fh = rl.get("used_percentage")
if fh is not None:
    parts.append("5h %d%%" % round(fh))
sys.stdout.write(" · ".join(parts))
' 2>/dev/null || true
fi
