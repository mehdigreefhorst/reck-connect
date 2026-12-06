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

A chat can subscribe to inboxes with different waits. The rule is that **the
earliest deadline wins**:

- Each pending message has its own deadline, `m.At + waitFor(m)`.
- The chat's deadline is the earliest of those, over its unnoticed pending
  messages.
- At that moment the chat gets **one notice with everything pending**,
  including slower messages that were still gathering.

Why deliver slower messages early: the chat reads its whole inbox anyway,
and splitting them would mean two interruptions instead of one. The wait
exists to batch, not to delay.

### Code changes (daemon)

After the review (H2), the deadline is a **pure function of the pending
messages**. No wait is passed through `OnPosted` or `Tell`:

- **Settings:** `inbox.Inbox` and `inbox.Sender` get `Wait *int` (seconds,
  `omitempty`; nil means the default). State files written before this change
  load unchanged.
- **The wait of one message:** `Store.waitFor(m)` gives
  - the inbox's wait for a named inbox;
  - the sender's wait for a personal inbox;
  - the default (10 s) for the daemon's own reports, a revoked sender, an
    unset value, or an out-of-range value from a hand-edited state file (M2).
- **The chat's deadline:** `Store.GatherDeadline(chatID, after int)
  (time.Time, bool)` is the earliest `m.At + waitFor(m)` over the pending
  messages newer than `after`, the last one the chat was told about.
- **Two phases per chat in `Deliverer`** (review H1):
  - **gathering** has a deadline and a generation number. `Tell`
    recomputes the deadline. If it is earlier, it starts a new timer and bumps
    the generation, so the old timer does nothing when it fires.
  - **flushing** starts when the timer fires. From then until `done`, `Tell`
    changes nothing, as today. Retries (`again`) belong to the flush and are
    never shortened, so no second flush can start.
- **Every path uses the same deadline:** `done`'s re-arm, `checkRead` (now:
  an immediate deadline), and the startup `Tell(ChatsWithPending())` all ask
  `GatherDeadline`. A 1 s message that arrives during a flush therefore gets
  1 s after it, not 10 s.
- **Unchanged:** `GatherWindow` (10 s) stays as the default. `MoveChat` is
  not affected: sender ids, inbox names and waits don't change. Only the
  station daemon's `main.go` wires `OnPosted` and `Tell`.

### How it is set

After the review (H3), **the orchestrator sets waits only on what it may
already manage**:

- **`set_inbox_wait(inbox, seconds | "default")`** works on named inboxes the
  orchestrator can reach, checked with `reachableInbox`. It does **not** claim
  an unowned inbox as a side effect (M1).
- **`set_sender_wait(sender, seconds | "default")`** works only on keys that
  pass `senderReachable`, which means keys this orchestrator made. User keys
  and keys that may post to every personal inbox (`@`) are refused. One
  orchestrator could otherwise slow every other orchestrator's chats, or the
  page-"done" signal Mehdi watches.
- **The user's own keys** (such as the direct key the decision page posts
  "done" with) are set through a token-protected daemon endpoint,
  `POST /inboxes/senders/wait`, called on Mehdi's word from a station chat.
  A settings screen in the Mac app can come later.
- **Showing the waits:** `list_inboxes` and the sender list show each wait.
  `GET /inboxes` returns `wait_seconds` for **named inboxes only** (M3). The
  satellite's `proto.ts` mirror and its e2e fixtures get the optional field
  (M4).
- **The values after deploy:**
  - `decision-pages` 1 s, set by the orchestrator;
  - the direct key 1 s, through the endpoint;
  - `git-hub` stays on the default.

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

1. **Reports** (a chat finished, to the orchestrator): keep them on the 10 s
   default? Proposal: yes. Several chats often finish together, and one
   notice is better.
2. **Lower bound**: allow 0 s? Proposal: yes. A double "done" is already
   deduplicated by `ref`.
3. **Is a setting needed at all?** The reviewer's simpler alternative is one
   flat default of 2 s for everything. Forge bursts arrive within ~0.1 s, so
   2 s still batches them, and nothing needs to be set. Proposal: build the
   setting as asked. The flat default remains the cheap fallback if he
   prefers it.

## Review (independent, before code)

- **H1, H2:** the double flush and the lost wait are fixed by the
  pending-based deadline and the gathering/flushing phases above.
- **H3:** the orchestrator may no longer touch user keys.
- **M1–M4:** folded in above. M5 is moot, because the anchor is `m.At`.
- **Tests to add:**
  - `checkRead` with a short-wait message;
  - a `Tell` during a flush, followed by the `done` re-arm using the
    message's own wait;
  - a `Tell` with a shorter wait during a held flush causes no second flush;
  - updating `TestGatherWindow_TenSeconds` and the `delays[0]` assertion.

## Deploy

Same as #274 and #278: one install and daemon restart, with Mehdi's go. Then
the orchestrator sets the two waits. The Mac app shows the value after its
next rebuild.

## Decisions (Mehdi, decision page, 6 Dec)

These replace the proposals above where they differ.

- **A setting per inbox**, settable in the Reck Connect app as well as by the orchestrator. The
  app's Inbox view has a wait dropdown per named inbox and one per sender key. The user may set
  any key's wait, their own included, through `POST /inboxes/wait`. The orchestrator's
  `set_inbox_wait` only changes its own inboxes and keys.
- **Reports wait 1 s** (`inbox.ReportWait`). A report never interrupts the orchestrator mid-turn.
- **A floor of 1 s:** waits run from 1 to 300 s. In the API, 0 means "back to the default".
- **Restart now** for #274 and #278 (done, 6 Dec 12:18), and again when this is merged.
