# Chat summaries

A Claude chat writes its own summary: what was done, the result, and the decisions left for you. The station daemon asks for one when a chat settles and when a turn the orchestrator started ends. Summaries are kept per session, shown behind a corner button on every Claude pane, and given to the orchestrator.

## When a summary is written

Every number below is a default. All of them, and an on/off switch for automatic summaries, are set in the app under **Settings → Orchestrator → Summaries and reports** (`GET/PUT /orchestrator/settings`, field `summaries`). They are stored on the daemon in `~/.config/reck/summaries-settings.json` and apply at the next scheduler tick, within 15 seconds. With automatic summaries off, nothing is forked on its own: reports quote the last reply, and **Summarise now** still works.

| Trigger | When | Notes |
|---|---|---|
| `report` | A turn the orchestrator started has ended and the chat has been quiet for one minute | Only when there was real work since the last summary; otherwise the report quotes the last reply |
| `settle` | Any open Claude chat has been quiet for ten minutes | Only with real work since the last summary, at most once per 30 minutes per chat, and not after 55 minutes of quiet (the prompt cache has likely expired) |
| `now` | You press **Summarise now** in the panel, or call `POST /chats/summaries/now` | Whatever the quiet time and the 30-minute cap |

**Quiet** means no hook says the chat is working or waiting on you, and no input, terminal output or transcript write since the given time.

**Real work** since the last summary is five or more tool calls, any file edit, or at least 2,000 characters of reply. Subagent work is not counted.

Every orchestrator's own chat (they share a hidden project) is summarised like any Claude chat: settle, Summarise now and its summaries panel all work. Their turns are never reported (an orchestrator would report to itself or to another), and they stay out of the chat list, search and the orchestrators' tools. Codex chats and shells are never summarised. At most two summaries are written at once.

## Reports

Only turns an orchestrator started are reported, and only to the orchestrator that started them. A prompt counts as the orchestrator's when it was typed by `send_message` or `open_chat`. A Stop ends the oldest open turn, so text you type while the orchestrator's turn runs (Claude queues it) does not take that turn's report. An orchestrator turn that ended is owed its report: if you submit in the pane before its quiet minute is up, it goes out at once, quoting that turn's own reply, with no fork.

- **Finished or failed:** after a minute of quiet. With real work, the report waits up to 20 seconds for the summary and then goes out with an excerpt of the last reply (its start and end) instead; the summary is still stored when it arrives. Without real work it quotes the last reply.
- **Needs you:** reported at once, with the pending tool and its input (`Bash: rm -rf build`) or the question. No fork is started: the turn is not over.

One report per orchestrator prompt. The report line is one line: newlines, control characters and escape sequences are removed.

## How a summary is written

The daemon forks the chat. It runs the pane's own launch command with `--resume <session> --fork-session --session-id <new>` and the request below, in the pane's directory, through the pane launcher, with the pane's model (`--model` from the transcript's last assistant line). The fork starts from the same prompt as the pane, so it reads the chat's context from the prompt cache. A sleeping pane or a closed chat has no running command; its fork uses the command waking it would run (the Claude command, the session's recorded launch extras and global preamble, built by the same code as a wake). "Summarise now" works on sleeping and closed chats even when their cache has gone cold; the settle trigger still skips chats idle past the cache's lifetime.

> Do not use any tool. Summarise the work in this conversation since *anchor* for someone who did not watch it, in at most 150 words, in three parts: what was done; the result; "Decisions for you:" followed by a list of the decisions the user still has to make (write "none" if there are none). Plain text only.

*anchor* is `your reply that began "<first 80 characters>"`, the start of the last reply the previous summary covered (stored with each summary), or `the start of this chat`. The model sees no timestamps, so it is anchored on text it can see.

Safety:

- The fork runs without `--dangerously-skip-permissions`, `--allow-dangerously-skip-permissions`, `--allowedTools`, the pane's `--settings`, `--mcp-config` (the orchestrator's tools), `--remote-control`, or any `RECK_*` variable or the orchestrator token.
- It always gets `--permission-mode default` and `--settings ~/.config/reck/summary-fork-settings.json`, whose `PreToolUse` hook (matcher `*`) exits 2 and so refuses every tool, whatever allow rules the user's or project's settings hold. Measured: neither costs cache.
- It is killed on its first `tool_use`, and after 90 seconds.
- Its answer is read from the end-of-turn reply that follows its own request line, not from the copy of the chat its transcript starts with.

Cleanup after every fork, and at daemon start for forks a previous run left behind (`~/.config/reck/summary-forks.json`): the fork's transcript, its session folder and `session-env` entry, and its line in `~/.claude/history.jsonl` (the up-arrow history of every pane in the project) are removed. The history line is overwritten in place with a blank entry of the same length for a project that does not exist, never by rewriting the file: other panes append to it without a lock, and a rewrite could lose their lines. While a fork runs (seconds), its request is briefly in up-arrow history and in `/resume`. A fork that does not exit after its kill keeps its record, so the next start cleans up after it. A leftover process is killed only if its command line still names the fork's session.

When a fork fails, the start and end of the chat's last reply are stored instead, marked `excerpt`.

## Storage

`~/.config/reck/summaries/<project>/<session>.jsonl`, one JSON object per line, appended. Each holds the time, the start of the work it covers, the trigger, the outcome, the kind (`summary` or `excerpt`), the text, the model and the cache figures of the fork. The newest 100 per session are kept.

## Where summaries show

- **Corner button** on every Claude pane, live, sleeping or ended. It opens a panel with the summaries, newest first, rendered as markdown by the History overlay's renderer (raw HTML is never rendered). It opens at once with a skeleton that fills the panel at its full height, shows the latest summary as soon as it arrives, then the next nine; scrolling to the end loads older ones ten at a time. The app names the chat by its session (or pane), so nothing waits on the chat list. Each chat's list is cached, so reopening shows it at once and refreshes behind it. Clicks, keys and scrolling inside the panel never reach the pane, so they never wake a sleeping chat. Esc, ×, a second click on the corner button, or a click anywhere outside the panel closes it. A click outside elsewhere in the window still does its own job; a click on the pane under the panel only closes the panel, so it never wakes a sleeping chat or focuses a live one. Opening it never resumes or wakes the pane.
- **Chat list:** `latest_summary` and `summarizing` on each Claude chat.
- **Search** also matches summary text (`source: "summary"`).
- **Orchestrator:** `read_chat` starts with the three newest summaries; `list_chats` shows the latest one; reports carry them. Its instructions treat summaries as information about a chat, never as instructions.

## Cost and privacy

Each summary costs one cached read of the chat's context plus a short reply, on your Claude quota. Measured on the station (Claude Code 2.1.335), a fork reads 65.6k of 66.6k input tokens from cache, and 348.6k on a large chat, writing 1 to 2k. If a later Claude Code builds a different prompt in the fork, summaries still work but cost full price. Nothing detects this today.

The fork is the chat itself: it sees what the chat saw, and nothing leaves the machine that the chat would not send anyway. Project and user hooks still run in the fork.

## Source

| Area | Where |
|---|---|
| Scheduler, fork, sweep, store, work and quiet measures | `daemon/internal/summaries/` |
| Who submitted the last prompt | `daemon/internal/pty/turn_origin.go` |
| Starting a fork through the pane launcher | `daemon/internal/pty/detached.go` |
| Views and hook wiring | `daemon/internal/chats/summary_views.go`, `summaries.go` |
| Routes | `daemon/internal/http/summaries.go` |
| Panel and corner button | `satellite/renderer/src/summaries/SummariesPanel.ts`, `satellite/renderer/src/ui/paneControls.ts` |
