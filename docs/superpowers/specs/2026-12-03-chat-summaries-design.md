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

- After each turn, every Claude chat has a summary of that turn written by
  the chat's own model with its full context: what was done, the result,
  and the decisions the user still has to make.
- The orchestrator's report carries that summary instead of a 300-character
  quote.
- The app shows a chat's summaries from a button in the pane's corner
  stack: the latest first, earlier ones by scrolling. This works for
  running, sleeping and closed chats.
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

### Daemon

- **Trigger.** A Claude chat's turn-ending event (`finished`, `failed`,
  `needs you`), for every chat, whether or not report-back is on. (my call:
  the button should work on every chat.)
- **Short turns.** If the turn's last reply is under 600 characters it is
  stored as the summary as it is, and no fork runs. (my call)
- **Fork.** Launch flags are the pane's own, minus `--session-id`,
  `--name`, `--resume` and `--remote-control`, plus
  `--resume <session> --fork-session --session-id <new>`. It runs in a
  pseudo-terminal, in the chat's working directory, with no `RECK_*`
  variables, so its hooks reach nothing. The daemon watches the fork's
  transcript for the first assistant message that ends its turn, then kills
  the process and deletes the fork's transcript and session files. Limit:
  90 s. One fork per chat at a time; a newer turn replaces a queued one.
- **The request.** Fixed text: summarise this last turn for someone who
  did not watch it. Three parts: what was done, the result, and "Decisions
  for you" as a list (empty if none). At most 150 words. No tools.
- **Fallback.** If the fork fails or times out, the summary is the start
  and the end of the last reply (about 1,500 characters), marked as an
  excerpt.
- **Store.** One JSON file per project in the daemon's state directory,
  keyed by session id. Each entry: time, outcome, text, whether it is a
  model summary or an excerpt. The newest 100 per chat are kept. (my call)
- **Report.** The report is built after the summary is ready and carries
  the summary text. Building it no longer happens inside the hook request.
- **API.** `GET /chats/summaries?chat=<id>&limit=<n>` returns newest
  first. Each chat in `GET /chats` carries its latest summary.
  `GET /chats/search` also matches summaries and marks such hits.
- **Orchestrator.** `list_chats` shows each chat's latest summary;
  `read_chat` returns the chat's recent summaries before its messages.

### App

- A fourth corner button on Claude panes, built from the shared
  `.pane-control-btn`, below keep-awake. It opens a panel anchored to the
  corner with the latest summary on top and earlier ones below, each with
  its time and outcome; scrolling loads older ones. Esc or a second click
  closes it.
- The button is available on running, sleeping and closed (placeholder)
  chats, since summaries are read from the daemon's store, not the pane.
- A chat on the Mac asks the Mac's daemon; a station chat asks the
  station's.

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
