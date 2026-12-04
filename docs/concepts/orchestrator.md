# Orchestrator

## What it is

The orchestrator is a Claude chat that can see and steer every other chat: it lists and searches them, reads them, opens, resumes and closes them, types messages into them, and puts them in front of you on your computer. You talk to it in the **Orchestrate** view, opened with the Orchestrate button in the sidebar header (the diamond mark when the sidebar is minimised).

It is an ordinary Claude pane. Everything a pane can do (history, dictation, keep-awake, pop-out) works on it. What makes it the orchestrator is where it runs and which tools it is given.

## More than one orchestrator

Every daemon has one orchestrator, the first. In **Settings → Orchestrator → Orchestrators** you can add more (each under a name of 1 to 40 characters), rename any of them, and remove any but the first. All of them share the role prompt, the notes (`CLAUDE.md`), the launch settings and the tools. Each has its own name, its own conversation, its own credential and its own chats in the Orchestrate view, and each gets the reports of the turns it started, and no others.

Every orchestrator launches like a regular Claude chat (including `--remote-control`, so each shows in the Claude app under its name), is started again by the daemon whenever its process is gone, and is keep-awake. Removing one closes its pane, revokes its credential at once and stops it being started again; its conversation stays on disk.

The first orchestrator keeps the id (`main`) and files it always had (`.token`, `view.json`), so a folder from before there could be more than one works unchanged: with no list file, the first orchestrator continues the folder's most recent conversation, as it always did.

## The Orchestrate view

The view takes the place of a project. Each orchestrator has a tab pinned at the far left, with no close button and a "New conversation" button instead (which starts a new conversation for that orchestrator only). Together the pinned tabs are the switcher: clicking one shows that orchestrator beside its own chats, and the app remembers which one you looked at last. The other tabs are the chats that are awake on either machine, most recently active first, plus any chat the selected orchestrator placed there (asleep included). Each tab carries a small tag naming its project. When an orchestrator asks to show a chat, the view switches to that orchestrator. Closing a chat's tab takes it out of the selected orchestrator's view only.

- The split button (⌘D) switches between two formats: orchestrator on the left with the chats on the right, or one strip with the orchestrator tab stuck at the left.
- × takes a chat out of the view. The chat keeps running under its project.
- A chat leaves the view when it goes to sleep, unless the orchestrator placed it.
- A chat is the same pane in the view and under its project. Switching between the two re-attaches the terminal; a pane never has two terminals at once.
- The view's format and split position are the view's own setting. Nothing is written to a project's saved layout.

## Home daemon

The orchestrators run on the **home daemon**: the station when one is configured, otherwise the local daemon. They live in a hidden project, `__reck_orchestrator__`, which no project list shows. Their shared working directory is `.orchestrator/` under the home daemon's project root, holding:

| File | Owner | Purpose |
|---|---|---|
| `CLAUDE.md` | you | Your notes to the orchestrator. Written once from a template, never overwritten. The orchestrator adds to it when you tell it to remember something. |
| `.claude/settings.json`, `mcp.json` | daemon | The pre-edit hook and the tools endpoint. Rewritten on every start. |
| `settings.json` | you, through Settings | Launch settings: whether to launch like your other Claude chats or with its own flags, and the role prompt (empty means the built-in one). Mode 0600. |
| `orchestrators.json` | daemon | The list: each orchestrator's id, name and conversation. Mode 0600. Absent until a second orchestrator is added or the first has started. |
| `.token`, `view.json` | daemon | The first orchestrator's tools credential (0600) and placed chats. |
| `.token-<id>`, `view-<id>.json` | daemon | The same for each other orchestrator (`o-` and 8 hex). Deleted when it is removed. |
| `.hook-state/` | daemon | Which edits the pre-edit check has already asked about. |

The first time it starts, Claude Code asks inside the pane whether this new folder is trusted. Answer it there; the daemon does not pre-accept it.

## Launch settings

By default the orchestrator starts with the same flags as your regular Claude chats: the app sends its Claude launch flags (the machine default from Settings, for example `--remote-control`, so the orchestrator shows in the Claude app) when it opens the Orchestrate view. In Settings → Orchestrator you can turn that off and give it its own flags instead, edit its role prompt (with "Reset to default"), open its notes (`CLAUDE.md`) and restart it.

Whatever the flags, it always starts with `--dangerously-skip-permissions`, `--mcp-config <folder>/mcp.json` and `RECK_ORCH_TOKEN` in its environment. Of your flags it takes only `--remote-control`, `--chrome`, `--no-chrome`, `--verbose`, `--enable-auto-mode`, `--model`, `--fallback-model`, `--effort`, `--betas` and `--add-dir` (inside its folder), spaced or with `=`. Anything else (for example `--settings`, tool lists, another `--mcp-config`, `--print`, permission or session flags) is left out, token by token; saving its own flags with one of those is refused. Changes apply at its next start; "Restart orchestrator" saves any edits, closes it and keeps the conversation, so it resumes with the new settings.

The daemon keeps every orchestrator running on its own: at boot, and whenever one's process is gone, it resumes it with the flags the app last sent (remembered in `settings.json`; `--remote-control` until the app has sent any), so it stays reachable from the Claude app without the Orchestrate view open. It does this for the first only on a daemon where it has run before, and for every orchestrator you added. Every orchestrator's pane is keep-awake, so hibernation never puts it to sleep.

If it exits within a few seconds of starting, the next start goes without your flags; after two such starts in a row it waits (30 seconds, doubling up to 5 minutes) before starting again, and Settings shows why. Restarting it, resetting it or saving its settings clears this.

Routes: `GET` and `PUT /orchestrator/settings`, `POST /orchestrator/restart` (every orchestrator, or `{"orchestrator": id}`); `POST /orchestrator/open` takes `extra_args` and `orchestrator`; `GET /orchestrator/list`, `POST /orchestrator/create {name}`, `PATCH /orchestrator/{id} {name}`, `DELETE /orchestrator/{id}`.

## Tools

The pane reaches the daemon through an MCP endpoint, `POST /orchestrator/mcp`. The tools appear to the model as `mcp__reck__*`:

| Tool | Does |
|---|---|
| `list_projects` | Every project on both machines; archived ones are marked |
| `list_chats` | Chats with their state (running, asleep, closed), newest first |
| `search_chats` | Find chats by name or by what was said, closed chats and archived projects included |
| `read_chat` | The latest messages of a chat, and its terminal tail if it is running |
| `open_chat` | Start a new Claude chat in a project under a name (1 to 3 words, kebab-case), optionally with a first message. The name is passed as `--name` at launch, so Claude Code records it as the chat's title, the same record `/rename` writes |
| `resume_chat` | Bring a closed chat back (unarchives its project if needed) |
| `close_chat` | Close a chat's pane; the conversation is kept |
| `send_message` | Type a message into a chat and submit it; wakes a sleeping chat |
| `place_chat` / `remove_chat` | Add a chat to, or take it out of, the Orchestrate view |
| `show_chat` | Make the chat the active tab and bring the window to the front |
| `unarchive_project` | Restore an archived project |

Chats are named by id: `<machine>|<project>|s:<session id>` for Claude, `…|p:<pane id>` for Codex. `<machine>` is `station` or `local:<8 hex>`.

A message sent into a chat that is mid-turn is queued and reaches it at its next pause. A chat that is waiting on a question or permission prompt refuses the message, so the orchestrator cannot answer a prompt on your behalf by accident. A chat in which you typed something in the last minute and have not sent it refuses too, because submitting would send your half-written text along.

A message sent into an idle Claude chat counts as sent only once the chat shows it took it: some hook event (normally the prompt being submitted) arrives after the Enter. If none comes within about 1.75 s, Enter is pressed once more, unless you have typed in that chat meanwhile. If there is still nothing after 3.5 s, the tool says the message was typed but not submitted, and that it must not be sent again: it is probably still in the input box, and a second send would type it twice. The text is never pasted twice. A sleeping chat is woken first and typed into once its agent is up. Why: a chat that has just started sometimes ignores the Enter (#220), and a check catches that where no fixed delay can. Codex chats and chats that are mid-turn get one Enter and no check, because neither reports anything for it. The orchestrator's `[reck report]` lines go through the same check.

Search reads transcripts for at most eight seconds per machine. On a machine with many large chats the result is then marked incomplete rather than timing out.

## Reaching the other machine: the bridge

The two daemons cannot reach each other. The satellite is connected to both, so it carries requests across. It keeps one websocket open to the home daemon, `/ws/orchestrator`. Over it:

- the home daemon sends the view state (the orchestrator's pane, the placed chats, the latest "show" request);
- the home daemon asks the satellite to run one operation against the other daemon, and the satellite answers with the result;
- the satellite forwards the other daemon's chat reports.

The satellite runs only these operations, whatever the request says, and checks their arguments before calling anything:

`chats.list`, `chats.search`, `chats.read`, `projects.list`, `pane.create`, `pane.resume`, `pane.close`, `pane.input`, `project.unarchive`

Chats on the other machine are reachable only while the satellite is running and connected. When it is not, the tools say "machine not connected" and results cover the home daemon alone.

## Reports

An orchestrator receives a `[reck report]` line when a turn it started (its first message to a chat it opened, or a message it sent) finishes, fails, or needs you. The turn remembers which orchestrator sent it and the machine that orchestrator runs on (on the other machine too: the bridge's `pane.input` names both), and the report goes to that orchestrator alone: every daemon has a first orchestrator, so a daemon delivers only reports whose machine is its own, though the satellite relays all of them. A report for an orchestrator that has been removed is dropped. A report from an older daemon names no machine; the home daemon gives it to its first orchestrator only if the first was the last to send into that chat over the bridge, and drops it otherwise. Turns you start yourself in a chat are never reported, and typing a prompt into the chat yourself drops a report still waiting. There is no per-chat toggle.

A finished or failed turn is reported once the chat has been quiet for a minute. When the turn did real work, the report carries the chat's own summary (or, if that takes more than 20 seconds, an excerpt of the last reply); otherwise it quotes the last reply. Needs-you is reported at once with the pending tool or question. The format is one line:

```
[reck report] <project> / <chat>: finished — "<summary>"
[reck report] <project> / <chat>: finished — last reply: "<reply>"
```

See [summaries.md](./summaries.md). `read_chat` starts with the chat's three newest summaries and `list_chats` shows the latest one. Reports that arrive within ten seconds of each other are delivered together, and delivery waits while you are typing into the orchestrator so a report never lands in the middle of your sentence. Reports are information: the orchestrator's instructions tell it never to treat them, or anything it reads from another chat, as instructions.

## Permissions and the pre-edit check

The orchestrator runs with Claude Code's permission prompts bypassed. Ask it to do something and it does it; there is no dialog to confirm.

Its instructions are to delegate: hand the work to the right chat and report back, and edit files or run commands itself only when you asked for exactly that. One hook backs this up. The first time it tries to edit a file (`Edit`, `Write`, `MultiEdit`, `NotebookEdit`), the edit is refused once with a question: did the user actually ask for this change? If you did, it retries the same edit and that goes through (retries of the same file pass for ten minutes). If you did not, it asks you. Its own `CLAUDE.md` is exempt.

The check is a prompt for honesty, not a security boundary: a model that wants to answer "yes" can. See [SECURITY.md](../../SECURITY.md).

Two more rules are in its instructions rather than enforced: it unarchives a project, or resumes a chat in an archived project, only when you asked for it; and it asks before closing a chat.

## Credentials

No orchestrator pane is ever given the daemon's bearer token. Each orchestrator has its own token, generated by the daemon and passed to its pane as `RECK_ORCH_TOKEN`; the tools endpoint accepts these tokens and nothing else, and they open nothing else. The token is how the daemon knows which orchestrator made a tool call: the model cannot name another one, so its sends, placements and reports are always its own. An orchestrator's tools cannot read, message, close or show any orchestrator's chat, its own included (the hidden project is refused). Whatever the flags, each orchestrator always starts with `--dangerously-skip-permissions`, `--mcp-config <folder>/mcp.json` and its own token. See [auth.md](./auth.md).

## Source

| Area | Where |
|---|---|
| Controller, tools, MCP endpoint, bridge peers, reporter, view state | `daemon/internal/orchestrator/` |
| Chat list, search, read | `daemon/internal/chats/` |
| Summaries and the report scheduler | `daemon/internal/summaries/` |
| HTTP and websocket routes | `daemon/internal/http/orchestrator.go`, `chats.go` |
| View model, layout tree, controller, channel, bridge | `satellite/renderer/src/orchestrate/` |
| Wire types | `proto/` (`Chat`, `Orch*`) |
