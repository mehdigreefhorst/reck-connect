# Inbox: the sender contract

A system on the station (a git hub, a build runner, a cron job) tells Reck chats about something by
posting a message to an **inbox**. Reck stores it, then tells every chat subscribed to that inbox.
This page is everything a sender needs. The design and the reasons behind it are in
[`docs/plans/reck-inbox.md`](../plans/reck-inbox.md).

## What a sender needs

1. **An inbox name**, for example `git-hub`. Inboxes are made through the orchestrator
   (`create_inbox`); the user then picks which chats get it, through the orchestrator or in the
   Inbox view of the Reck app (the tray button in the app bar).
2. **A sender key** for that inbox, `rk_` followed by 43 characters. The orchestrator's
   `add_sender` makes one and shows it **once**; Reck keeps only its hash, so a lost key cannot be
   shown again, only replaced. Store it like a password (an environment variable or a 0600 file),
   never in a repository or a log.
3. **The station.** Posts are taken from the station itself only: `http://127.0.0.1:7315`.

That is all. A sender needs no Reck account, no daemon token, and no chat ids.

### Getting the inbox and the key

A sender cannot make either itself. Ask the user, who asks the orchestrator, for example:

> Create an inbox `git-hub`, subscribe yourself to it, and make a sender key for it labelled
> "CyborgStudio git hub".

The orchestrator answers with the key, once. The user passes it to the sender's operator, who
stores it where the sender reads it. A key can post only to the inboxes it was made for. Which
chats get those inboxes can change at any time without a new key.

### Replacing or revoking a key

There is no rotation call. The orchestrator makes a new key (`add_sender`) and revokes the old one
(`revoke_sender`). A revoked key is answered `401` from then on, the same answer as an unknown
inbox. So a sender that suddenly gets `401` on every post has had its key revoked, or its inbox
renamed: ask the user. Do not retry.

## Two kinds of inbox

| Inbox | Path | Who is told |
|---|---|---|
| Named | `/inbox/<name>`; `name` matches `[a-z0-9][a-z0-9-]{0,63}` | every chat subscribed to it |
| Personal | `/inbox/@<session id>` (a Claude chat) or `/inbox/@p:<pane id>` (a Codex chat) | that one chat |

A sender normally posts to a named inbox, and the user decides which chats subscribe. Personal
inboxes are for a sender that must reach one particular chat. Every chat has one, the
orchestrators included. Posting to them needs a key made for those chats' personal inboxes:
the orchestrator's `add_sender` makes one for chats it names. A trusted local service that must
reach *whichever* chat owns something (the forge's decision-page "I'm done" notice) gets a
**direct key** instead, which may post to every chat's personal inbox. Only the user makes one,
behind the daemon token (`POST /inboxes/senders` with `"any_chat": true`), because no
orchestrator may reach every chat. Keep it in a separate variable (for example
`RECK_DIRECT_KEY`) from a named-inbox key.

What happens to a post to a personal inbox depends on the chat. A sleeping chat is woken, and a
closed chat is resumed, then told. A chat that is listed but can no longer be resumed keeps the
message unread. An id that matches no chat the daemon lists (one that never existed, a deleted
chat, or a session id replaced by `/clear` and no longer listed) is answered `401`, so a sender
can fall back to a named inbox. Post to the chat's current session id where you can. The session id is the last part of the chat's id
(`station|project|s:<session id>`). After `/clear`, `/resume` or the orchestrator's New
conversation the chat has a new session id: post to the new one. Its subscriptions and setting
move on their own.

## The request

```http
POST /inbox/git-hub HTTP/1.1
Host: 127.0.0.1:7315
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
| `from` | yes | who is sending, as the chat will see it; one line, at most 100 bytes |
| `title` | yes | what happened; one line, at most 300 bytes |
| `body` | no | detail; may span lines; at most 32 KiB |
| `url` | no | a link to the thing, `http` or `https` only, at most 2000 bytes |
| `ref` | no, but give one | your own id for this event; one line, at most 200 bytes; see "Retries" |

- **One line** means no control characters (newlines, tabs, NUL) and no Unicode line or paragraph
  separators. These fields are shown to a chat as single lines, so a sender cannot forge lines in
  it.
- **Unknown fields are refused** (`400`), so a typo such as `titel` fails loudly instead of being
  dropped.
- The body must be a single JSON object, UTF-8, at most about 100 KiB on the wire.

## Answers

Success answers are JSON; refusals are a one-line plain-text reason.

| Status | Body | Meaning | What the sender does |
|---|---|---|---|
| `202` | `{"id": "inb-17"}` | stored | done |
| `200` | `{"id": "inb-12", "duplicate": true}` | the same `ref` from you within 24 h; the first message's id | done; it is not delivered twice |
| `400` | the field and the rule, e.g. `title: required, one line, at most 300 bytes` | the message is not valid | fix it; do not retry as is |
| `401` | `unknown inbox or wrong key` | no key, an unknown inbox or chat, or the key may not post there (one answer for all, so names cannot be probed) | check the inbox name and the key; do not retry |
| `403` | `inboxes take posts from this machine only` | not from the station | post from the station |
| `423` | `this inbox is paused` | the user paused it | keep the message and retry later (minutes) |
| `429` | `too many messages; try again in 40s`, with `Retry-After: 40` | over the limit | retry after `Retry-After` seconds |
| `500` | `the message could not be stored; try again` | a disk error | retry with backoff |
| `503` | `inboxes are not available on this daemon` | the daemon has no inbox store | retry later; tell the user if it lasts |

A `202` or `200` means the message is **on disk**. It reaches its chats even if every one of them
is closed or the daemon restarts first. No answer at all (connection refused, a timeout) means the
daemon is down or restarting: nothing was stored.

## Limits

Each inbox takes at most **10 messages a minute and 200 a day**, counted from its log, so a daemon
restart does not reset them. Duplicates are not counted. If you have more to say, say it in fewer
messages: a body can carry a list.

The limits count outside senders only. Reck's own messages (reports, requests and hand-backs in
an orchestrator's personal inbox) are not counted. A busy orchestrator gets more than 200 reports a
day, and those must not shut out a decision page's "I'm done" (#310).

## Retries

The daemon restarts now and then, and a restart takes a few seconds. So a sender keeps its own
outbox:

- Retry on a connection error, `423`, `429`, `500` and `503`, with backoff (for example 5 s,
  doubling, at most 5 minutes), and honour `Retry-After`.
- Do not retry `400`, `401` or `403`: the same request will be refused again.
- Give every event a `ref` that names the event, not the attempt (`issue:42:assigned`, not a
  random id per try). A retry with the same `ref` within 24 hours is answered `200` with the first
  message's id and is not delivered twice, so retrying is always safe. A `ref` belongs to its
  sender: another sender using the same `ref` is not a duplicate.

## What the chats see

Reck waits a moment after a message before it tells the chat, so that what arrives close together
reaches it as one notice ("3 new: 2 in git-hub, 1 report"). The wait is a setting (#279):
- a **named inbox** has its own wait;
- a message to a **chat's own inbox** takes the wait of the **sender key** that posted it, because
  the key says what kind of message it is (a decision page's "I'm done", a forge);
- the daemon's own **reports** to the orchestrator wait **1 second**. They never interrupt it in
  the middle of a turn anyway;
- anything unset waits **10 seconds**.

Settings run from 1 to 300 seconds, in the Mac app's Inbox view or with the orchestrator's
`set_inbox_wait`. The orchestrator may only change the inboxes and keys it owns; inboxes nobody owns and the
user's own keys are the user's to set, and it cannot slow down another orchestrator's chats. When one chat has messages with
different waits, the earliest deadline wins and everything waiting goes in one notice: the wait
exists to batch, not to delay. A changed setting applies from the next message: a chat already
waiting keeps the deadline it had. Why 10 seconds by default and not longer: a burst from the forge
arrives within a fraction of a second, and a hand-over by dragging an issue on the hub board should
show up while the user still watches (45 s looked like a missed notice, #273). The chat then reads all of them at once.
A Claude chat gets the notice as a channel event and reads the messages with its `read_inbox`
tool. A chat without the channel, such as Codex, has the messages typed into it, each as one line
(`[reck inbox] inb-17 · git-hub from git-hub: Issue #42 assigned — http://127.0.0.1:3000/… (inb-17)`) with its body below, the
body at most 2 KiB there. Every notice and typed line starts with its message ids (`inb-17 · …`, or
`inb-9,411,412 · 3 new: …`), so a ⌘-click on the line in the Reck app opens exactly those messages (#281). In both cases `from` and `title` are shown exactly as sent, so keep them
short and plain.
Each message shows its inbox, `from`, `title`, `url`, `body`, id and time. Each chat has one
setting for inbox messages: read them and ask the user first (the default), or act on them. So
write the title and body as information for someone deciding what to do, not as commands.

## Examples

`curl`:

```bash
curl -sS -X POST http://127.0.0.1:7315/inbox/git-hub \
  -H "Authorization: Bearer $RECK_INBOX_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"from":"git-hub","title":"Issue #42 assigned to Reck","url":"http://127.0.0.1:3000/cyborg/reck/issues/42","ref":"issue:42:assigned"}'
```

Python, standard library only, with retries:

```python
import json, os, time, urllib.request, urllib.error

def post_to_reck(inbox, message, key=os.environ["RECK_INBOX_KEY"]):
    """Post one message; returns its id. Raises on a refusal that a retry cannot fix."""
    req = urllib.request.Request(
        f"http://127.0.0.1:7315/inbox/{inbox}",
        data=json.dumps(message).encode(),
        headers={"Authorization": f"Bearer {key}", "Content-Type": "application/json"},
        method="POST",
    )
    delay = 5
    while True:
        try:
            with urllib.request.urlopen(req, timeout=10) as resp:  # 202 or 200
                return json.load(resp)["id"]
        except urllib.error.HTTPError as e:
            if e.code in (400, 401, 403):
                raise ValueError(f"refused ({e.code}): {e.read().decode().strip()}")
            wait = int(e.headers.get("Retry-After") or delay)
        except (urllib.error.URLError, TimeoutError):
            wait = delay  # the daemon is down or restarting
        time.sleep(wait)
        delay = min(delay * 2, 300)

post_to_reck("git-hub", {
    "from": "git-hub",
    "title": "Issue #42 assigned to Reck",
    "url": "http://127.0.0.1:3000/cyborg/reck/issues/42",
    "ref": "issue:42:assigned",
})
```

## Checklist for a new sender

- [ ] The user had the orchestrator make the inbox and a key, and passed you the key; it is
      stored outside the code.
- [ ] Every event has a stable `ref`.
- [ ] `title` is one line and says what happened; details go in `body`, the link in `url`.
- [ ] Retries back off and honour `Retry-After`; `400`, `401` and `403` are not retried.
- [ ] One test post with `curl` answered `202`, and the same post again answered `200`.
- [ ] A post without the key answered `401`, and your sender does not retry it.

## The Reck channel (for whoever runs the station)

Reck tells a Claude chat about its messages with a Claude Code **channel event**, through the
Reck plugin (`reck@reck`, in `ops/claude-plugin`). Where the channel is not available it types the
messages into the chat instead. `ops/install-station-linux.sh` installs the plugin, and the daemon
then starts Claude chats with `--channels plugin:reck@reck`. Claude Code lets a channel in only
once it is allowlisted in managed settings, which takes root, once:

```bash
sudo install -D -m 0644 ~/src/reck-connect/ops/claude-plugin/reck-channels.json \
  /etc/claude-code/managed-settings.d/reck-channels.json
```

The file sets `channelsEnabled: true` and allows only the Reck plugin
(`{"plugin": "reck", "marketplace": "reck"}`). It replaces Claude Code's default list of approved
channel plugins on this machine. Chats started before it was installed pick it up when they are
next started. Without it, Claude Code ignores the channel's notices: when a notice is still unread
after 3 minutes, Reck types the messages into that chat instead, and keeps typing into it.

The channel gives each chat two tools, both allowed without a prompt (`--allowedTools`):
`read_inbox` reads the chat's new messages; `tell_orchestrator` sends a request to its
orchestrator (see [the orchestrator's requests](../concepts/orchestrator.md#requests-from-a-chat)).
Both call the daemon at `/panes/{id}/inbox/…`, signed with the pane's secret over the method, the
path and the body.
