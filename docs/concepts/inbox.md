# Inbox

Outside systems on the station (a git hub, a build runner, a cron job) tell Reck chats about
something by posting to an **inbox**. Reck keeps the message and tells every chat that gets
that inbox. The sender's side is [`docs/reference/inbox.md`](../reference/inbox.md); this page
is how it works inside, and why.

```mermaid
flowchart LR
  S["Sender (git hub)"] -- "POST /inbox/name + key" --> D["Daemon: inbox store"]
  O["Orchestrator chat"] -- "its report" --> D
  D -- "after 10 s, one notice" --> C1["Claude chat: channel event"]
  D -- "typed in" --> C2["Codex chat, or no channel"]
  C1 -- "read_inbox" --> D
```

## Inboxes and who gets them

- A **named inbox** (`git-hub`) is told to the chats subscribed to it. Every chat also has a
  **personal inbox**, `@<chat id>`. The orchestrators have one too, and that is where the reports
  of the chats they started arrive.
- Subscriptions are made by the orchestrator's tools (`subscribe_chat`) or in the **Inbox view**
  (the tray button in the app bar). A chat subscribed now gets what is posted from now on, not
  the history.
- Each chat has a **read position** per inbox. It follows the tab across `/clear` and `/resume`,
  so do personal messages sent to the old id.

## Delivery

After an unread message for a chat, Reck waits a moment, then sends **one notice** for all of
them ("3 new: 2 in git-hub, 1 report"). Why wait: a burst of messages (three issues filed at once)
should cost the chat one turn, not three. How long is a setting (#279, see
[the reference](../reference/inbox.md#what-the-chats-see)): per named inbox, and per sender key for
what it posts to a chat's own inbox. Reports wait 1 s, and anything unset waits 10 s. With mixed
waits, the earliest deadline wins.

- **Claude chats** get the notice as a Claude Code **channel event**, through the Reck plugin
  (`reck@reck`, the server is `reck-stationd channel`). It arrives as a hidden event, not as text
  the user seems to have typed, carries the sender chat and status, and starts a turn only if the
  chat is idle (otherwise Claude Code queues it). The chat reads the messages with `read_inbox`,
  which marks them read. Why not the cross-session socket: it makes one turn per message and
  frames each as another session talking, which is what the grouping is meant to avoid.
- **Elsewhere** (Codex chats, no plugin, or a channel notice still unread after 3 minutes) the
  messages are typed into the chat, under the same rules as the orchestrator's messages: never
  into a running turn, a question or a half-typed draft.
- A sleeping chat is woken, a closed one resumed. After a daemon restart every chat with unread
  messages is told again.

## Permission

Each chat has one setting for inbox messages: **ask first** (the default: read them and ask the
user before acting) or **act**. The orchestrator can set it for other chats; for itself only you
can, in the Inbox view. Messages are always framed as information from outside, never as the
user's words.

## Orchestrators

An orchestrator's inbox tools reach chats on this machine only, and never another orchestrator.
A named inbox belongs to the orchestrator that made or first changed it, and keys belong to the
orchestrator that made them. Details and the reasons are in
[`orchestrator.md`](orchestrator.md#tools). The Inbox view is yours and is not bound by
that.

## The Inbox view

The left column lists the named inboxes, then the personal inboxes that have received
something. For the selected one:
- the chats that get it, with how much each has unread;
- each chat's ask-or-act setting, which you can change;
- a picker to add a chat, and Remove to take one out;
- its recent messages, with who has read each;
- for a named inbox, its wait before a chat is told.

Below that, every sender key is listed with its own wait: the wait for what that key posts to a
chat's own inbox, for example a decision page's "I'm done".

It refreshes every 10 seconds while open. Creating inboxes and sender keys stays with the
orchestrator's tools, because a key is shown once, which belongs in a chat, not a list.

Code: `daemon/internal/inbox` (store), `daemon/internal/delivery` (gathering, channel, typing),
`daemon/internal/channel` (the plugin's server), `daemon/internal/http/inbox*.go` (routes),
`satellite/renderer/src/ui/inbox/` (the view).
