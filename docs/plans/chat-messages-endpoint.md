# Plan: an endpoint that lists the messages of all chats

Issue #289. Approved by Mehdi on 6 Dec, from the call with Rudie. Reck Connect stays general:
it only exposes the data. The day review, time per issue and other custom logic live in
CyborgStudio, which calls this endpoint from its MCP server. Rudie's advice was to start minimal.

## The endpoint

`GET /chats/messages`, read-only, with these query parameters:

| Parameter | Required | Meaning |
|---|---|---|
| `from` | yes | RFC3339. Only messages written at or after this time. |
| `to` | no | RFC3339, default now. Only messages before this time. |
| `project` | no | A project id: only that project's chats. |
| `chat` | no | A chat id (as in `/chats`): only that chat. |
| `role` | no | `user` or `assistant`; default both. |
| `limit` | no | At most this many messages, default 500, at most 2000. |

`from` must be before `to`, and the range is at most 31 days. Any other value is a 400 with a
clear message.

The response (`proto.ChatMessagesResponse`):

```json
{
  "messages": [
    {"chat_id": "station|web|s:…", "project_id": "web", "project_name": "Web",
     "chat_name": "fix-login", "pane_id": "p_…", "role": "user",
     "text": "…", "at": "2026-12-06T10:15:02Z"}
  ],
  "truncated": false
}
```

- Messages are ordered by time, oldest first, across all chats.
- `truncated` is true when the limit was reached or the read budget ran out. The caller then
  asks again from the last `at`.
- `pane_id` is empty for a chat that has no pane now (closed).

## What counts as a message

A message is the same thing `/chats/read` returns: user and assistant text from Claude
transcripts. Tool calls, tool results, thinking, meta lines and sidechains are left out. The
endpoint reuses `scanMessages`, so there is one definition.

Which chats are read:

- every chat `Lister.List` knows, open or closed, archived included;
- not the orchestrator's own chats, because `List` leaves out hidden projects;
- not Codex or shell panes, which have no transcript.

## Cost

There may be many large transcripts, and this Pi is short of memory.

- **Skip by modification time.** A transcript last written before `from` holds nothing in the
  range, so it is not opened.
- **Read as a stream** with `scanMessages`. Keep only the messages in range, and stop once the
  limit is reached per chat.
- **A read budget of 8 s**, like search (`DefaultSearchBudget`). Past it the answer is
  `truncated`.
- **The limit bounds memory.** At most 2000 messages are held, and each text is capped at
  8,000 runes, marked with "…".

## Who may call it

It exposes chat content, so it gets the same gate as `/chats/read`, which already does:

- It needs the daemon's bearer token. It is not on the pane-HMAC allowlist and not on the
  loopback exemption.
- The orchestrator's tools do not get it. CyborgStudio calls it with the daemon token from this
  machine.
- Nothing changes about where the port listens. The rule stands that the daemon's port does not
  become public.

Why not loopback-only: `/chats/read` and `/chats/search` are not loopback-only either, and the
satellite reaches them with the token. A stricter rule for this route alone would protect
nothing those routes leave open.

## Tests first

- **chats package** (`MessagesBetween`):
  - messages from two chats are merged in time order;
  - `from` and `to` bound them, `from` inclusive and `to` exclusive;
  - the role filter;
  - the project and chat filters;
  - a transcript older than `from` is not opened;
  - the limit sets `truncated`;
  - an exhausted budget sets `truncated`;
  - a message with an unreadable timestamp is skipped;
  - a long text is cut.
- **http:**
  - no token gives 401;
  - a missing or bad `from`, `to` before `from`, a range over 31 days, a bad role and a bad
    limit each give 400;
  - a valid request returns the messages with their chat fields.

## Not in this change

- **Chats on the Mac.** This lists the station's chats only, which is where Mehdi's chats run.
  The bridge could relay it later if CyborgStudio needs it.
- **An MCP tool in Reck.** CyborgStudio's MCP server wraps the endpoint, per the rule from the
  call.
- **Paging with a cursor.** `truncated` plus the last `at` is enough for a start.
