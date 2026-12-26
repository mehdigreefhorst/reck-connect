# Chats report only to the orchestrator they are attached to (#363)

Mehdi's decisions (page: https://claude.ai/artifact/BqRvKNvbcSrEga4VayYLsa,
26 Dec 2026). Round 2 (where an unattached chat's requests go), answered the same
evening: "No one". Its reports and requests go to nobody and the chat is
told to ask the user in the pane.

| Question | Decision |
|---|---|
| What attaches a chat | The last orchestrator that sent it a task. A note never moves it. |
| Your own turns | Report to nobody. |
| Closed orchestrator | Its chats report to nobody until attached again. |
| Moving a chat | A task moves it; an attach tool also moves it, without a message. |
| A message with no action | Waits in the chat's inbox until the chat reads it: no wake, no notice. |
| A task mid-turn | Lands at the next step, as today; a flag can stop the turn and send at once. |

## Today (what the code does)

- `pty.Pane.lastOrch` (turn_origin.go) is the "attachment": set by
  `MarkOrchestratorTurn` on every `chats.Send` from an orchestrator.
- Requests (`http/inbox_request.go`) go to `pane.LastOrchestrator()`; none
  means main (`Controller.recipient`).
- Hand-backs (`summaries/handback.go`) report turns no orchestrator
  started (the user's, a notice's) to `LastOrchestrator` within 12 h.
- `Controller.recipient` sends a closed orchestrator's reports and
  requests to main (#283).
- `send_message` always types and submits; it wakes a sleeping chat.

## Changes

```mermaid
flowchart LR
  T[send_message task] --> A[pane attached to sender]
  AT[attach_chat] --> A
  N[send_message action false] --> I[note in chat's own inbox, no wake, no notice]
  A --> R[requests and end-of-turn reports go there only]
  C[attached orchestrator closed] --> X[dropped, the chat is told]
```

1. **Own turns report to nobody** (`summaries/handback.go`
   `anchorHandBackLocked`): a turn with `Origin == OriginUser` cancels
   the hand-back like an orchestrator turn does. Turns no submit started
   (a notice's, a task notification's) are still handed back: Mehdi's
   answer was about his own turns.
2. **Closed means nobody** (`orchestrator/controller.go` `recipient`): a
   closed orchestrator's reports and requests are dropped, not sent to
   main. The request handler answers the chat "the orchestrator this chat
   is attached to is closed; ask the user in the pane", not delivered.
   Its end-of-turn reports are dropped with a debug log.
3. **attach_chat tool** (`orchestrator/tools.go`, `mcp.go`): attaches a
   chat on this machine to the calling orchestrator without a message:
   `pty.Pane.Attach(orch Sender, at)` sets `lastOrch`/`lastOrchAt` and
   places the chat in the caller's view. A chat on another machine:
   refused with a clear error (the Mac daemon has no such endpoint yet).
4. **send_message `action`** (default true). `action: false` is a note:
   it is not typed. It is posted with `inbox.Store.PostInternal` into the
   chat's own inbox (`@<chat id>`) with `Status: "note"` and `From` the
   orchestrator's name. Notes:
   - never wake or notify: `GatherDeadline` and `ChatsWithPending` skip
     them, and `PostInternal` does not call `onPosted` for one;
   - do not attach the chat (no `MarkOrchestratorTurn`);
   - are read with `read_inbox` like any message, and come along with
     the chat's next notice, since `Pending` still returns them.
   Status is an existing persisted column, so no schema change.
   Chats on another machine: refused with a clear error.
5. **send_message `interrupt`** (default false, only with a task): types
   Esc first, as the user stops a turn, waits until the pane is ready for
   input (bounded), drops the pane's open turns so the next Stop is the
   task's, then sends as today. Local chats only.
6. **Orchestrator prompt** (`orchestrator/prompt.go`) and tool
   descriptions: send a task only when the chat must act; information is
   a note (`action: false`) or not sent at all; chats find things out
   themselves.
7. **Docs**: `docs/concepts/orchestrator.md`, attachment section.

## Not changed (and why)

- Attachment is still in memory on the pane: a daemon restart forgets it,
  as today. Persisting it is a separate change if it is missed.
- After a daemon restart every chat is unattached (attachment is in
  memory), so its requests go nowhere until an orchestrator sends it a
  task or attaches it.
- The peer protocol: notes, interrupts and attach for Mac chats wait for
  a Mac daemon update, which needs Mehdi's word to install.

## Tests (written first)

- handback: a user turn after an orchestrator's turn sends no hand-back;
  a notice turn still does.
- controller: a closed orchestrator's report is dropped; its request is
  refused, not delivered to main.
- http request: a chat attached to a closed orchestrator gets the
  "closed" answer, not delivered.
- pty: `Attach` sets `LastOrchestrator`.
- tools: attach_chat attaches and places; a remote chat is refused.
- inbox: a note posted to a personal inbox is in `Pending`, gives no
  `GatherDeadline`, is not in `ChatsWithPending`, and does not call
  `onPosted`.
- tools: send_message with `action: false` posts a note and does not send;
  `interrupt` types Esc before the task.

## After the independent review (26 Dec)

All findings accepted; the plan above changes as follows.

1. **Interrupt** happens inside `chats.SendToPane`'s `Ready`, under the
   input lock and after the draft, prompt and attention checks. Esc is
   typed only to a working Claude chat. The daemon records and notifies
   the same `KindUserInterrupt` event the websocket handler does, pauses
   briefly, and then pastes as to an idle chat (with proof of submit).
   There is no separate step to drop turns: `noteSubmitLocked` does that
   once the state is no longer working.
2. **Notes never wake**:
   - the deliverer computes `fresh` from non-note messages only;
   - `ChatsWithPending` filters at its final check;
   - a note does not place the chat in the view;
   - notes have their own label in `format.go` and `wireMessage`;
   - the tool says that a chat without the Reck channel (Codex) only sees
     notes with its next typed notice.
3. **Reports go to the current attachment.** `Scheduler.report` and
   `toldLocked` address `v.LastOrchestrator` (fresh from the pane view
   where the chat is open) and fall back to the turn's orchestrator. A
   report owed to A goes to B once B has attached the chat.
4. **Typed notices are nobody's turns.** After a typed delivery the
   deliverer marks the pane's submit as `OriginNone`
   (`pty.Pane.MarkSystemTurn`), so it is still handed back.
5. **The user's work is never handed back.** A turn no submit started is
   not handed back when the pane's last submit was the user's
   (`PaneView.LastSubmitByUser`).
6. **Closed is said plainly.** `Controller.Request` answers "the
   orchestrator this chat is attached to is closed" before `recipient`.
   `Report` logs a dropped relayed request.
7. A task that ends in `ErrNotSubmitted` still attaches the chat.

Known limits, stated in the PR:
- the attachment is lost on a daemon restart, and when a chat is closed
  and resumed;
- a station chat attached to a closed Mac orchestrator still reaches the
  Mac's main until the Mac daemon is updated;
- whether Esc puts Claude Code's already-queued input back in the input
  box is checked live before the merge.

## After the live check (26 Dec)

The `interrupt` flag was taken out again before install: Esc puts the
interrupted prompt and any queued message back into the input box, so a
task typed after it is sent together with them. Rebuilding it safely
(refuse when the box is not empty) is #365.
