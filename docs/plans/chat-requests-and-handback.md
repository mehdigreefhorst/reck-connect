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

## Review (independent, before code) and what changed

The independent review blocked the plan on two points (C1, C2) and found three more High ones.
They change the design as follows; where this section and the sections above differ, this one
holds.

- **C1. A request is not a report.**
  - The orchestrator runs with permissions skipped, and a request is an ask from a chat whose
    text that chat controls. It therefore always carries the "comes from outside, ask the user
    before acting" line, in the channel notice and in typed delivery alike. A report's
    "everything is a report, no line" rule does not apply to it.
  - `[reck request]` joins the markers a body cannot forge.
  - There are two caps: 10 requests a minute per chat and 30 a minute per orchestrator.
- **C2. A turn with no submit belongs to nobody.**
  - A turn that an inbox notice or a task's notification starts has no keystrokes.
    `FinishTurn` now says whether the Stop matched a submitted turn. If it did not, the turn's
    origin is "none": it is not the orchestrator's, so it anchors a hand-back and never cancels
    one.
  - This also fixes today's misattribution of such turns to the last orchestrator turn.
  - The pane's last orchestrator is a separate field. `MarkOrchestratorTurn` sets it, and a user
    submit never clears it.
- **H1. The chat hears what became of its request.**
  - For an orchestrator on this machine, the request is delivered directly, not through the
    report log, so the result can come back to the chat. It is one of: delivered, no
    orchestrator here may see this project, or the orchestrator is not running.
  - For an orchestrator on the other machine, it goes into the report log, which the bridge
    relays. The tool then says "sent to the orchestrator on <machine>".
  - A chat no orchestrator has worked in, or whose last orchestrator is unknown after a
    restart, goes to the first orchestrator, subject to its own permissions.
- **H2. No endless hand-backs.**
  - A hand-back is sent only within 12 hours of the orchestrator's last turn in that chat.
  - "New" means an assistant reply after the last report or hand-back for that chat, so a
    hand-back never repeats what a report already said.
  - The orchestrator answering with `send_message` starts an orchestrator turn, which cancels
    the hand-back. That is the intended way to stop it.
- **H3. The excerpt fix, checked against the real case.**
  - In inb-173 the final text has the timestamp 10:50:13.795, before the Stop. Yet it was not
    in the file when the daemon measured the file at the Stop.
  - So the timestamp records when Claude Code made the line, not when it reached the file, and
    choosing by time (`<= EndedAt`) picks it.
  - The next turn's text needs a new prompt and a model call, so it is always seconds later.
  - The fix is committed with that case as its test.
- **Medium.**
  - The request body is signed with the pane's secret: the HMAC already covers the body, and
    the channel client now passes it.
  - The route is added to the paths that use pane auth.
  - The body is capped at 4 KiB.
  - The request's title is its first line, cut to the title limit.
  - `wireMessage` and `read_inbox` label requests too.
  - `PaneView` gains `TypingAt`, the last keystroke of unsent input.
  - A chat that closes or sleeps drops its pending hand-back.
- **Dropped: the summary prompt change.** Every summary would have carried a "Requests: none".
  The tool and the hand-back cover Mehdi's case.
- **Rollout.** Chats get the tool and its permission when they next start. A daemon restart
  restarts them all.

## Code review (independent, after code) and what changed

- **M1:** the body cap is 16 KiB, not 4 KiB. 2000 characters that JSON escapes (`<` is 6 bytes) or that take 4 bytes each still fit, and the 2000-character check remains the real limit.
- **M2:** only a user's turn makes an owed report due. A turn nobody started (a notice's, a task's) anchors a hand-back but leaves the report waiting for its quiet minute.
- **Lows fixed:**
  - a request for the other machine's orchestrator is ignored by the local report subscriber;
  - "no id" and the first orchestrator share one rate bucket;
  - the 12 h window is also checked when a hand-back would be sent;
  - the orchestrator's prompt says what a `[reck request]` is.
- **Changed in the text, not the code:** every check, the first included, sends only when there is a reply newer than the last report or hand-back. The first normally has one.
- **Left as is:**
  - a retry after a timeout can deliver a request twice; this is rare, and the orchestrator sees both;
  - `covered` grows by one entry per chat.
