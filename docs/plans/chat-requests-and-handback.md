# Plan: a chat's requests reach the orchestrator, and a chat is handed back

Issue #280. The decisions are on the decision page
https://claude.ai/artifact/CLeeaAVEDBCLcCtDHfWYXE (6 Dec):

- **A tool for every chat.** Mehdi chose it first, then asked how the case below would work.
- **Hand-back after 2 minutes of quiet**, unless he is actively typing in the chat.
- **Checks again at 5 and 15 minutes**, unless he is typing, and **only when something is new.**

## The problem (from the logs, 6 Dec)

1. **Only turns the orchestrator started are reported.** A turn that Mehdi, an inbox notice or
   a task started tells the orchestrator nothing. The rule is in
   `summaries.Scheduler.TurnEnded`.
2. **A request is buried in a one-line summary or excerpt.** Nothing marks it as a request.
3. **The excerpt of a turn can be the wrong reply.**
   - When a chat's turn ends, the daemon measures the transcript file (`TranscriptLen` in
     `chats/summary_views.go`). It later quotes the last reply written before that length.
   - Claude Code can write the turn's final text after that measurement: inb-173 quoted the
     second-to-last text, and the request was in the last one.
4. **Mehdi's case:** the orchestrator opens a chat, he answers in it himself, then goes quiet.
   The orchestrator never learns what happened.

## Design

### 1. `tell_orchestrator`: a request, sent as a request

- **The tool.** The Reck channel server inside every chat (`reck-stationd channel`) gets a
  second tool, `tell_orchestrator(text)`. It posts to `POST /panes/{id}/inbox/request`, which
  authenticates the pane the same way `inbox/wait` and `inbox/read` do.
- **What the daemon makes of it.** The daemon turns the request into a `proto.ChatReport` with
  outcome `request` and the text as its summary. It adds the report to the report log, so it
  takes the same route as every report:
  - into the right orchestrator's own inbox;
  - over the bridge to an orchestrator on the other machine;
  - typed in as a fallback.

  Why reuse the report route: routing, the bridge, delivery and the 1 s wait all already work
  there. A second path would duplicate all of it.
- **Which orchestrator gets it.** The one that last started a turn in that chat. A new pane
  field records it: `MarkOrchestratorTurn` sets it. A chat no orchestrator has worked with sends
  to the first orchestrator on its own machine.
- **How it is shown.** In the orchestrator's notice and in `read_inbox`, a request is labelled
  `request`, not `report`. The notice reads "1 new: 1 request". The line reads "request from
  <project> / <chat>: …".
- **Limits.**
  - The text runs to at most 2,000 characters. The tool returns an error rather than shorten
    a request that is too long.
  - The orchestrator's own chat (a hidden project) gets an error.
  - Each chat may send 10 requests a minute, like a post's rate limit.
- **The chat's side.** `--allowedTools` gains `mcp__plugin_reck_reck__tell_orchestrator`, so
  the call asks no permission. The channel's instructions say to use it when the chat needs
  something from the orchestrator, because a sentence in a reply is not a request.

### 2. Hand-back

The hand-back is for chats an orchestrator has worked in, which means the pane has a last
orchestrator. It follows four rules:

- **A turn ends that the orchestrator did not start** (Mehdi, a notice or a task started it):
  the daemon anchors a hand-back at that moment, for that orchestrator. A later turn of that kind
  moves the anchor, so the 2, 5 and 15 minutes always count from the chat's latest turn.
- **A turn the orchestrator starts** cancels the hand-back. The orchestrator is back, and
  reports work as today.
- **Checks run at anchor + 2, 5 and 15 minutes.**
  - Each check waits while Mehdi is typing: text in the input box with a keystroke in the
    last 60 s. The daemon already tracks unsent input for the inbox's typed delivery.
  - Each check also waits while the chat is working.
  - It sends only when the transcript has changed since the last hand-back (Mehdi's "only when
    new"). The first check always has something new: the turn that started it.
- **What is sent.** A report with outcome `handed back`, made the way a report is made today:
  a summary from a fork when summaries are on and there was real work, otherwise the last reply.

Why move the anchor on every non-orchestrator turn instead of only Mehdi's: the daemon cannot
reliably tell his prompt from a typed inbox delivery. Moving the anchor only delays a hand-back
while the chat is busy, which is what he wants anyway.

The hand-back state is in memory: a daemon restart forgets pending hand-backs.
`ponytail:` this is acceptable, because a restart already re-reports nothing. Add persistence
only if hand-backs are being lost.

### 3. The summary lists requests separately

`SummaryPrompt` gains a fourth part: "Requests for the orchestrator:" followed by anything the
chat asked the orchestrator for, or "none". This covers Mehdi's first choice, "the summary
extracts requests", as a backstop for when the tool is not used.

### 4. The fix for the excerpt that quoted the wrong reply

`PaneView` carries `EndedAt`, the time the Stop arrived, instead of `TranscriptLen`. The excerpt
is the last assistant text with a timestamp at or before `EndedAt`, read when the report is
made. By then the whole turn is in the file, and Claude Code timestamps the final text before the
Stop hook fires. The next turn's text comes after a new prompt, so it is later than `EndedAt`.

## Tests first

- **Channel:**
  - `tools/list` has both tools;
  - `tell_orchestrator` posts the text and returns the daemon's answer;
  - an empty or too-long text is an error.
- **HTTP:**
  - `/panes/{id}/inbox/request` with a wrong secret gets 401;
  - a request from the orchestrator's own pane is refused;
  - a valid request adds a report with outcome `request` for the pane's last orchestrator,
    or for the first one;
  - the rate limit gives 429.
- **Delivery format:** a request is labelled `request` in the notice and in `read_inbox`.
- **Scheduler, hand-back:**
  - a user turn in an orchestrator's chat, then 2 minutes: one hand-back;
  - typing holds it back, and it goes once the typing stops;
  - nothing new at 5 minutes: nothing is sent;
  - something new before 15 minutes: one more hand-back;
  - an orchestrator turn cancels the hand-back;
  - a chat no orchestrator has worked in gets no hand-back;
  - the anchor moves with a later turn.
- **Excerpt:** the reply is chosen by `EndedAt`, not by length. This is the inb-173 case: the
  final text is written to the file after the Stop.

## Not in this change

- **Mac chats.** The hand-back rule runs on the chat's own daemon. That is the same code, so the
  Mac daemon gets it with the app rebuild. A request from a Mac chat goes through the report
  bridge, which already relays reports.
- **A UI for hand-back timing:** YAGNI. The 2, 5 and 15 minutes are constants, set by Mehdi's
  decision.
