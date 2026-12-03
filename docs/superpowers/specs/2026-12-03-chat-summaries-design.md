# Chat summaries

Date: 2026-12-03. Builds on the orchestrator (PR #205, issue #204).

## Why

When a chat finishes a turn, the orchestrator gets a one-line report with
the first 300 characters of the chat's last reply. That is close to no
information: the decision a chat needs from the user is usually at the end
of a long reply, and what the chat did during the turn is not in the last
reply at all. The user wants the chat itself to say what happened and what
is still open, and wants to read that per chat in the app.

We optimise for the quality of what the orchestrator and the user read, not
for cost.

## Goals

- Every Claude chat gets a summary, written by the chat's own model with
  its full context, each time it settles after real work: what was done,
  the result, and the decisions the user still has to make. Short
  exchanges and chats that are still working get none.
- The orchestrator's report carries that summary instead of a 300-character
  quote.
- The app shows a chat's summaries from a button in the pane's corner
  stack: the latest first, earlier ones by scrolling. This works for
  running, sleeping and closed chats.
- Only turns the orchestrator started are reported to it.
- Chat search also searches summaries.

## Non-goals

- Summaries for Codex chats and shells. They keep today's quote.
- Editing or regenerating a summary by hand.
- A model call inside the daemon. The daemon holds no model credential.

## Anti-goals

- The summary request must never appear in the chat, its transcript, its
  input line or its terminal.
- A summary must never trigger a report, a stoplight change or another
  summary.
- No stray sessions in the chat list.

## Approaches considered

1. **Interactive fork (chosen).** The daemon starts a hidden `claude`
   process with the chat's own launch flags plus
   `--resume <session> --fork-session`, gives it one fixed request, reads
   the answer from the fork's transcript file and deletes that file.
   Measured on the station (Claude Code 2.1.335): the fork read 65.6k of
   66.4k input tokens from the pane's prompt cache and answered in about
   2 s; without `--remote-control` and without the pane's hook identity
   the hit is the same. The chat is untouched.
2. **Headless fork (`claude -p`).** Leaves no file with
   `--no-session-persistence`, but read only 24.6k of 71k tokens from
   cache: print mode builds a different prompt than the pane. Rejected.
3. **`/btw` typed into the chat.** Leaves nothing behind and runs in the
   pane's own process, but it takes over the input line the user types in,
   shows an overlay over the chat, and its answer exists only as terminal
   text that would have to be scraped. Rejected.
4. **Pass the last reply to the orchestrator and let it summarise.** No
   new process, but it sees only the last reply, and gives the app nothing
   to show. Rejected.

## Design

Decided with the owner on 2026-12-03.

### When a summary is written

One mechanism, two triggers. Every summary covers everything since the
chat's previous summary, whichever trigger wrote it.

- **The orchestrator's work settles.** A turn the orchestrator started (its
  `open_chat` first message or `send_message`) is followed by 1 minute of
  quiet. If the work since the last summary is real work (below), a summary
  is written; it goes into the orchestrator's report and into the chat's
  summary history. If it is not, the report carries the reply as it is.
  Not subject to the cap: a chat the orchestrator is working with is
  summarised every time it settles, however often that is.
- **Any chat settles.** The chat has been quiet for 10 minutes and has real
  work since its last summary. The summary goes into the history only. At
  most one per chat per 30 minutes. A "Summarise now" button in the panel
  overrides the quiet period and the cap.

**Quiet** means none of these for the whole window: the chat is mid-turn,
its transcript is being written, the user is typing in it, or processes it
started are still producing output. A chat that keeps working (a long build,
a loop, an agent that ends turn after turn) gets no summary and no report
until it really stops.

**Real work** since the last summary means any of: 5 or more tool calls,
any file edit, or about 2,000 characters of replies. A short question and
answer never counts.

The 10-minute window keeps the fork well inside the 1-hour prompt cache.

### Reports to the orchestrator

- Only turns the orchestrator started are reported. A turn the user typed
  in the chat is never reported, so working in a chat by hand never
  reaches the orchestrator.
- "Needs you" on an orchestrator-started turn is reported at once, with the
  pending tool or question, and without a summary: the chat is blocked on
  the user.
- The per-chat report-back toggle is removed (owner's decision): with
  reports limited to the orchestrator's own turns it has no job left. Its
  button, `PUT /panes/{id}/report-back`, `Pane.report_back`, the
  `set_report_back` tool and the bridge's `pane.report_back` go.

### The fork

- Launch flags are the pane's own, minus `--session-id`, `--name`,
  `--resume`, `--remote-control`, `--dangerously-skip-permissions` and
  `--permission-mode`, plus `--model <the chat's last model>` and
  `--resume <session> --fork-session --session-id <new>`. It runs in a
  pseudo-terminal, in the session's own working directory, from the pane's
  base environment without any `RECK_*` variable or orchestrator token.
- It is started through the pane launcher, recorded in a state file, and
  swept on daemon start.
- The daemon reads the answer that follows the request's own line in the
  fork's transcript, kills the fork on any `tool_use`, then deletes the
  fork's files and its line in `~/.claude/history.jsonl`.
- The request: summarise the work since <the previous summary's time> for
  someone who did not watch it: what was done, the result, and "Decisions
  for you" as a list (empty if none). At most 150 words. No tools.
- Limit: 90 s. At most 2 forks at once across the daemon. On failure the
  stored entry is an excerpt (start and end of the last reply), marked as
  such.
- Never for the orchestrator's own pane, Codex chats or shells.

### Store and API

- One append-only JSON-lines file per session under
  `<state>/summaries/<project>/`, keyed by session id, with the pane's slot
  recorded so a `/clear` does not hide earlier summaries. Newest 100 kept.
- `GET /chats/summaries?chat=<id>&limit=<n>` returns newest first;
  `POST /chats/summaries/now?chat=<id>` runs one now. Each chat in
  `GET /chats` carries its latest summary; `GET /chats/search` also matches
  summaries. `list_chats` and `read_chat` include them for the
  orchestrator.

### App

- A corner button on Claude panes, built from the shared
  `.pane-control-btn`. It opens a panel anchored to the corner stack: the
  latest summary on top, older ones by scrolling, each with its time and
  outcome, and a "Summarise now" button. Esc or a second click closes it.
  Nothing is added to the History overlay.
- Available on running, sleeping and closed chats; the summaries come from
  the daemon's store. Shows "writing summary…" while one is being written
  and an empty state when there is none.

## Left to the builder

- The exact wording of the request.
- The icon.
- How the panel looks beyond the above.

## Risks

- **Cost on quota.** Each long turn costs one cached read of the chat's
  context plus a short reply. Accepted by the user.
- **Claude Code changes.** The cache hit depends on interactive mode
  building the same prompt as the pane. If a later version breaks that,
  summaries still work but cost full price; nothing detects this today.
- **Fork process left running** if the daemon dies mid-summary. The fork
  is in the daemon's process group on the station service, so a restart
  kills it; on the Mac it would idle until it is found.

## Measured on the station, 2026-12-03 (Claude Code 2.1.335)

| Fork variant | Cache read | Cache write | Result |
|---|---|---|---|
| Interactive, pane flags | 65.6k of 66.6k | ~1k | answered in ~2 s |
| Interactive, pane flags, without `--remote-control` and `RECK_*` | 65.6k | 0.8k | same |
| Interactive, without `--dangerously-skip-permissions` and plan mode | 65.6k | 0.9k | same: safe to drop |
| Interactive, `--settings {"disableAllHooks":true}` | 28.0k | 38.7k | cache miss: hooks cannot be disabled this way |
| Headless `claude -p` | 24.6k of 71k | 46.7k | cache miss |
| Large chat (railway-coworking), pane flags | 348.6k | 2.1k | full hit, twice; no compaction |
| Guards, chat of 88.6k (obsidian-brain), each after a warming run without guards: none | 58.7k | 29.9k | baseline; the chat's own cache had partly expired |
| + `--permission-mode default` | 58.8k | 29.8k | no cost |
| + deny-all `PreToolUse` hook via `--settings <file>` | 58.7k | 30.6k | no cost |
| Both (production) | 58.8k | 29.8k | no cost |

- A fork writes its request to `~/.claude/history.jsonl`, the up-arrow history of every pane in that project. The daemon must remove that line after each fork.
- `/btw` leaves no transcript and no session, but its answer exists only as an overlay in the pane's terminal, and it is typed into the user's own input line.

## Review findings to settle before building

From an independent review of this design (2026-12-03):

1. **The fork must not act.** Run it without `--dangerously-skip-permissions` and without `--permission-mode` (measured: no cache cost), and kill it on the first `tool_use` it writes. Project and user hooks still run in the fork.
2. **Do not fork on `needs you`.** The turn is not over; report at once with the pending tool or question.
3. **Pin the turn.** Record the transcript length and session id at Stop; skip the fork if the user has started a new turn before it reads.
4. **Detect the answer by the request's own line**, not by the first end-of-turn message: the fork's transcript starts with a copy of the whole chat.
5. **Pass `--model`** from the transcript's last assistant line, so a chat switched with `/model` is summarised by its own model and keeps its cache.
6. **Process lifetime.** Forks are not in the daemon's process group. Spawn them through the pane launcher, record each one, and sweep leftovers on daemon start.
7. **Environment.** Start from the pane's base environment, minus every `RECK_*` variable and the orchestrator token.
8. **Never summarise the orchestrator's own pane.**
9. **Report timing.** Wait at most about 15 to 20 s for a summary, then report with the excerpt; the summary is still stored and readable afterwards.
10. **Trigger.** Decide by turn activity (tool calls, messages), not by the length of the last reply.
11. **Where to show it.** The History overlay already shows a chat's transcript for running and sleeping chats; summaries may belong there instead of behind a new button.
12. **Store.** One append-only file per session; key by session id and keep the pane's slot, so a `/clear` does not hide the earlier summaries.
