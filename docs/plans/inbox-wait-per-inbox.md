# Plan: the notice wait as a setting per inbox

Issue #279. Status: proposed, waiting for Mehdi's confirmation.

## The problem

When a message arrives for a chat, the daemon waits a fixed **gather
window** before it notifies the chat, so messages that arrive close together
come as one notice. The window was 45 s; #274 makes it 10 s (merged, not
deployed). One fixed value fits nobody well:

- **decision-pages**: Mehdi presses "I'm done" on a page and watches the
  chat. Every second of waiting is visible. He wants about 1 s.
- **git-hub** (forge events): a push or a PR merge fires several webhooks
  within ~0.1 s, and the chat should get them as one notice. 10 s is fine,
  and longer would do no harm.
- **Reports** (a chat finished its turn, to the orchestrator): currently on
  the default.

## What traffic exists today (station, last 400 messages)

| Inbox | Sender | What |
|---|---|---|
| `git-hub` (named) | forge key `snd-1915…` | forge webhooks |
| `decision-pages` (named) | forge key `snd-1915…` | page events |
| `@<chat>` (personal) | direct key `snd-4069…`, from "decision-page" | "I'm done" for the chat that owns the page |
| `@<orchestrator>` (personal) | `reck` (the daemon) | chat reports |

So the "I'm done" notices Mehdi cares most about do **not** go through the
`decision-pages` inbox: they go to the owning chat's **personal** inbox,
posted with the direct key. A setting on named inboxes alone would miss
them.

## Design

A message's wait comes from **where it was posted**, and for personal inboxes
from **who posted it**:

1. **Named inbox** → the inbox's `wait`, if set.
2. **Personal inbox** → the posting sender key's `wait`, if set.
3. Otherwise (including the daemon's own reports) → the default, 10 s.

Why the sender for personal inboxes: a personal inbox belongs to one chat,
and that chat receives very different things there (decision-page "done",
reports, other systems). The sender key is what identifies the kind of
traffic, and each system already has its own key. A wait per personal inbox
would be the wrong unit. A per-message "urgent" field was also considered and
rejected: then the sender decides its own urgency. Here the user (through
the orchestrator) decides, and a noisy sender cannot make itself instant.

Allowed values: 0 to 300 seconds, whole seconds. 0 means "as soon as
possible" (still one notice for messages already waiting).

### Mixed waits for one chat

A chat can subscribe to inboxes with different waits. The rule is **the
earliest deadline wins**:

- The first message starts the gather with deadline `now + wait`.
- A later message whose `now + wait` is earlier pulls the deadline forward.
  A later deadline never pushes it back.
- When the deadline passes, the chat gets **one notice with everything
  pending**, including slower messages that were still gathering.

Why deliver the slower messages early instead of keeping them back: the chat
reads its whole inbox anyway, and splitting them would mean two
interruptions instead of one. The wait exists to batch, not to delay.

### Code changes (daemon)

- `inbox.Inbox` and `inbox.Sender` get `Wait *int` (seconds, `omitempty`; nil
  = default). It is kept in state.json, so older state files load unchanged.
- `Store.OnPosted(cb func(chatIDs []string, wait time.Duration))`: the store
  resolves the wait (rule above) while it holds the lock, and passes it on.
- `delivery.Deliverer.Tell(chatIDs, wait)`: `arm` keeps a deadline per chat.
  If the new deadline is earlier than the armed one, it schedules an extra
  flush. A generation number per chat makes the superseded timer a no-op, so
  a chat is never flushed twice for one gather.
- `GatherWindow` (10 s) stays as the default.

### How it is set

- Orchestrator tools, owner-checked like `pause_inbox`:
  - `set_inbox_wait(inbox, seconds | "default")`
  - `set_sender_wait(sender, seconds | "default")`, for the keys the
    orchestrator may manage, and also the user's own keys. **Open question
    1** below.
- `list_inboxes` and the sender list show each wait. `GET /inboxes` returns
  `wait_seconds` (proto `InboxInfo.WaitSeconds *int`). The Mac app's Inbox
  view only shows it: no editing UI in this change (YAGNI, the orchestrator
  sets it).
- After deploy, the orchestrator sets:
  - `decision-pages` to 1 s;
  - the direct key `snd-4069…` to 1 s;
  - `git-hub` stays on the default.

  These are settings, so no inbox name is hard-coded in the daemon.

### Tests first

- Store: resolving the wait for a named inbox, a personal inbox with and
  without a sender wait, a report, an unset value, a value out of range, and
  a state.json written before this change.
- Deliverer, with the fake clock already in deliverer_test.go:
  - a 1 s message alone is noticed at 1 s;
  - a 10 s message then a 1 s message: one notice at the 1 s deadline, with
    both;
  - a 1 s message then a 10 s message: the deadline is not pushed back;
  - the superseded timer does not flush a second time.
- Orchestrator tools: an owner check, `default` clears the value, and range
  errors.

## Open questions for Mehdi

1. **Sender keys he made himself** (no orchestrator owner, like the direct
   key): may the orchestrator set their wait? Proposal: yes. The wait is
   harmless (it only changes timing, never who can post or read), so it does
   not need the owner check that guards scopes and revocation.
2. **Reports** (chat finished → orchestrator): keep the 10 s default, or make
   them configurable too? Proposal: keep 10 s. Several chats often finish
   close together, and one notice is better for the orchestrator.
3. **Lower bound**: 0 s allowed, or a floor of 1 s? Proposal: allow 0. A
   double click on "done" is already deduplicated by `ref`.

## Deploy

Same as #274 and #278: one install and daemon restart, with Mehdi's go. Then
the orchestrator sets the two waits. The Mac app shows the value after its
next rebuild.
