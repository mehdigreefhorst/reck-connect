# Inbox: the sender contract

A system on the station (a git hub, a build runner, a cron job) tells Reck chats about something by
posting a message to an **inbox**. Reck stores it, then delivers it to every chat subscribed to
that inbox. This page is everything a sender needs. The design and the reasons behind it are in
[`docs/plans/reck-inbox.md`](../plans/reck-inbox.md).

## Two kinds of inbox

| Inbox | Path | Who reads it |
|---|---|---|
| Named | `/inbox/<name>`, `name` matches `[a-z0-9][a-z0-9-]{0,63}` | every chat subscribed to it |
| Personal | `/inbox/@<session id>` (a Claude chat) or `/inbox/@p:<pane id>` (a Codex chat) | that one chat |

Every chat has a personal inbox, the orchestrator included. Its session id is the last part of
its chat id (`station|project|s:<session id>`). The personal inbox follows the chat's tab: after
`/clear`, `/resume` or the orchestrator's New conversation, post to the new session id. The
chat's subscriptions and permission move with it on their own.

## Request

```http
POST http://127.0.0.1:7315/inbox/git-hub
Authorization: Bearer rk_…
Content-Type: application/json

{
  "from": "git-hub",
  "title": "Issue #42 assigned to Reck",
  "body": "Optional detail, up to 32 KiB.",
  "url": "http://127.0.0.1:3000/cyborg/reck/issues/42",
  "ref": "issue:42:assigned"
}
```

| Field | Required | Rules |
|---|---|---|
| `from` | yes | who is sending; one line, at most 100 bytes |
| `title` | yes | one line, at most 300 bytes |
| `body` | no | at most 32 KiB |
| `url` | no | an `http` or `https` link, at most 2000 bytes |
| `ref` | no | the sender's own id for this event; one line, at most 200 bytes; see "Retries" |

"One line" means no control characters (newlines, tabs, NUL) and no Unicode line or paragraph
separators: these fields are shown to a chat as single lines, so a sender cannot forge lines in it.
Unknown fields are refused, so a typo (`titel`) fails loudly instead of being dropped.

**From this machine only.** The daemon refuses any post that does not come from `127.0.0.1` or
`::1` (`403`). Do not put a tunnel (`tailscale serve`, cloudflared) in front of the daemon: it
would forward outside traffic from loopback, and then the key is the only protection.

**The key.** A sender key (`rk_…`) is shown once, when it is made. Reck stores only its hash. A
key opens only the inboxes it was made for (named ones, or personal inboxes) and nothing else on
the daemon. Keys are made and revoked with the orchestrator's `add_sender` and `revoke_sender`
tools (Phase 4 of the plan).

## Answers

| Status | Meaning | What the sender does |
|---|---|---|
| `202` | stored; `{"id": "inb-17"}` | done |
| `200` | a duplicate `ref`; `{"id": "inb-12", "duplicate": true}`, the first message's id | done |
| `400` | the body is not valid; the text names the field | fix the message; do not retry as is |
| `401` | no key, an unknown inbox or chat, or the key may not post to it (one answer, so names cannot be probed) | check the inbox name and key |
| `403` | not from this machine | post from the station |
| `423` | the inbox is paused | keep it and retry later |
| `429` | over the limit; `Retry-After` in seconds | retry after that |
| `500` / `503` | not stored (disk error, or the daemon has no inbox store) | retry later |

A `202` or `200` means the message is on disk: it will be delivered even if every subscribed chat
is closed or the daemon restarts first.

## Limits

Each inbox takes at most **10 messages a minute and 200 a day**. The count comes from the message
log, so a daemon restart does not reset it. Duplicates are not counted.

## Retries

The daemon may be restarting, so a sender keeps its own outbox: retry on `423`, `429`, `5xx` and
connection errors, with backoff, honouring `Retry-After`. Give every event a `ref` (for example
`issue:42:assigned`). A retry with the same `ref` within 24 hours is answered `200` with the
first message's id, and is not delivered twice. A `ref` belongs to its sender: another sender
using the same `ref` is not a duplicate.

## Example

```bash
curl -sS -X POST http://127.0.0.1:7315/inbox/git-hub \
  -H "Authorization: Bearer $RECK_INBOX_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"from":"git-hub","title":"Issue #42 assigned to Reck","ref":"issue:42:assigned"}'
```
