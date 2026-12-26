# Orchestrator

## What it is

The orchestrator is a Claude chat that can see and steer every other chat: it lists and searches them, reads them, opens, resumes and closes them, types messages into them, and puts them in front of you on your computer. You talk to it in the **Orchestrate** view, opened with the Orchestrate button in the sidebar header (the diamond mark when the sidebar is minimised).

It is an ordinary Claude pane. Everything a pane can do (history, dictation, keep-awake, pop-out) works on it. What makes it the orchestrator is where it runs and which tools it is given.

## More than one orchestrator

Every daemon has one orchestrator, the first. You can add more (each under a name of 1 to 40 characters) from the orchestrator tab bar or in **Settings → Orchestrator → Orchestrators**. All of them share the role prompt, the notes (`CLAUDE.md`), the launch settings and the tools. Each has its own name, its own conversation, its own credential, its own notes file (`notes/<id>.md`), its own chats in the Orchestrate view and its own [permissions](#what-each-orchestrator-may-do), and each gets the reports of the turns it started, and no others.

### Work sessions (#283)

The use this is built for: one orchestrator per work session, next to the first, which stays home. Mehdi's decisions of 6 Dec 2026 on the [decision page](https://claude.ai/artifact/VY1r99zdsNZFTXYTpqiAkk):

- **Its side panel shows its own chats.** By default the first orchestrator shows every awake chat, and every other one only the chats it opened, resumed, placed, showed or sent a message into. The *Side panel* setting changes that per orchestrator. Several orchestrators can list the same chat. Why the first keeps every chat: it is where he goes back to at a break or at the end of the day.
- **Its name starts as the day.** *New orchestrator…* fills in `Session 6 Dec`, and has a box for its own notes.
- **Its own notes.** `notes/<id>.md` in the shared folder, named in that orchestrator's system prompt, which tells it to read the file before its first task. Filled when it is created, or by any orchestrator later (the pre-edit check lets notes files through, like `CLAUDE.md`). Why a file and not more extra instructions: the main orchestrator can write a session's notes, the session can add to its own, and nothing waits for a restart or eats into the 16 KiB system prompt. `CLAUDE.md` stays shared.
- **Closing asks about its chats.** When it has chats open or asleep, *Close orchestrator* first lists them, each with *Close*, *Sleep* or *Leave open* (the start), plus *Close all*, *Sleep all* and *Leave all open*. Cancel closes nothing; Enter never confirms. Sleep uses `POST /projects/{id}/panes/{pane_id}/sleep`, which refuses a chat that is working or waiting on a prompt; such a chat is named in an error and left as it was.
- **Its chats report to nobody once it closes (#363).** Reports, requests and hand-backs for a closed orchestrator are dropped, and a chat's request is answered that its orchestrator is closed, until another orchestrator sends the chat a task or attaches it. A deleted one's are dropped too. (Until #363 they went to the first orchestrator.)
- **No walls.** Every orchestrator can still reach every chat its permissions allow; the panel is about focus.

Round 2, decided the same day:

- **Hide, main too.** *Hide orchestrator* takes its tab away and keeps it running; *Show <name>* on the empty bar brings it back. It asks about its chats first, as *Close* does. The daemon refuses to hide the last visible open one, so there is always a tab, and the notices below always have somewhere to go. Why not just allow closing main: a hidden main keeps running and keeps its reports; only its tab and its outside notices move.
- **Outside notices go to the orchestrator that subscribes, and move only while main is hidden.** A notice in a named inbox the main orchestrator subscribes to goes to main while main is visible, and to no other orchestrator (#339: before, every visible orchestrator got it too, so two open orchestrators both acted on git-hub). While main is hidden the visible sessions get it in its place; if none is visible, main keeps it.
- **Main chooses which orchestrator gets which inbox.** `subscribe_chat` / `unsubscribe_chat` take an orchestrator id from `list_orchestrators`, so main can give git-hub to a session and keep decision-pages. Only main may do this for another orchestrator; a session may use its own id. Why main only: orchestrators stay isolated from each other (#225), and main is the one the user talks to about routing. Inboxes another session created stay that session's. `list_orchestrators` shows the named inboxes each one gets (marking what it gets for a hidden main), and `list_inboxes` names orchestrator subscribers. A subscription is kept by chat id, which `/clear` and `/resume` carry over. Each stand-in reads from where main had read, so it does not get the inbox's whole history. A hidden main does not see those inboxes itself, so the two never both act on a notice. Shown again, main skips what went to its stand-ins while it was hidden (including what it had left unread, which they had too) and gets everything after; a visible main never loses a notice because a session read it first. Reports and requests (personal inboxes) are never moved: they follow the orchestrator that started the turn. How: the inbox store asks the daemon "who stands in for this chat?" (`inbox/standin.go`); it does not know orchestrators itself.
- **The main orchestrator can add a session.** `create_orchestrator` (name and notes) is offered to main only, because an orchestrator is a Claude process that runs with permission prompts skipped. `list_orchestrators` shows every orchestrator as open, hidden or closed, to any orchestrator allowed to read.
- **Which one is in front.** The app tells the daemon when the user switches orchestrator tabs, and `GET /orchestrator/front` answers which and since when. Reck keeps no log and no timers; the day review in CyborgStudio polls it and keeps its own log (CyborgStudio #1750).

Every orchestrator launches like a regular Claude chat (including `--remote-control`, so each shows in the Claude app under its name), is started again by the daemon whenever its process is gone, and is keep-awake.

**Closing** an orchestrator stops its process and hides its tab, and keeps everything else: its conversation, credential, view and permissions stay in the list, marked closed, and neither the daemon (at boot or later) nor the app starts it until you open it again, which resumes its conversation. **Deleting** one takes it off the list: its pane closes, its credential stops working at once, and its view and permissions are gone; its conversation stays on disk but it no longer continues it, and the chats it started are untouched. Deleting is deliberately hard to do by accident: it is only in the orchestrator's settings pop-up, behind a confirm that names what is lost and does not accept Enter. The first orchestrator can be neither closed nor deleted; the daemon refuses both.

### Menus

- **Right-click an orchestrator's tab:** *Settings…* (the pop-up below), *Open in new window*, *New orchestrator…* (asks for a name, then starts it), *Hide orchestrator*, *Close orchestrator* (greyed out on the first).
- **Right-click the empty part of the bar that holds the orchestrator tabs:** *New orchestrator…*, *Show <name>* for each hidden orchestrator, and *Open <name>* for each closed one.
- **Double-click an orchestrator's name** on its tab to rename it in place: Enter or clicking away saves, Escape cancels; an empty name is ignored.
- In **Settings → Orchestrator → Orchestrators**, each row has *Change…* (the same pop-up) and, for a closed one, *Open*.

### What each orchestrator may do

*Settings…* (or *Change…*) opens one pop-up for that orchestrator: its name, and

| Setting | Effect | Applies |
|---|---|---|
| Projects | All projects, or only those you tick, per machine (the station's and this Mac's projects are listed) | next tool call |
| Actions | *Read chats and inboxes* (`list_projects`, `list_chats`, `search_chats`, `read_chat`, `list_inboxes`, `inbox_log`, `list_orchestrators`), *Send messages and manage inboxes* (`send_message`, `attach_chat`, `answer_question`, `set_chat_model`, `create_inbox`, `pause_inbox`, `set_inbox_wait`, `subscribe_chat`, `unsubscribe_chat`, `set_inbox_permission`, `add_sender`, `revoke_sender`), *Open and resume chats* (`open_chat`, `resume_chat`, `unarchive_project`; for main also `create_orchestrator`), *Close chats* (`close_chat`), *Place and show chats on screen* (`place_chat`, `remove_chat`, `show_chat`) | next tool call |
| Side panel | Which chats its side panel shows: the default (first: every awake chat; others: its own), every awake chat, or only its own | at once |
| Reports | Whether it receives the reports of the chats it started | next report |
| Launch | Its own model, effort and remote control (*as the shared settings say*, on, off), over the shared launch settings | next start |
| Extra instructions | Text added to the shared role prompt for this orchestrator only | next start |
| Inbox | Reserved; available once the Reck inbox exists | — |

The defaults allow everything, so an orchestrator you never changed (and every one from before this existed) behaves as before. The daemon stores them in that orchestrator's entry of `orchestrators.json` and enforces them in its tool layer, keyed by the token the calling pane presents, never by anything the model sends: a tool whose action is off is not listed to the model and is refused if called anyway; chats and projects outside the allowed ones are left out of lists and searches and refused by every chat tool, on both machines. Stored permissions that cannot be read allow nothing until they are saved again. A search with an allow-list runs over the allowed projects only, so other projects never crowd them out. Reports are checked against the Reports setting and the allowed projects when they arrive and again just before they are typed. A closed orchestrator's token opens nothing until it is reopened. Extra instructions that, with the shared role prompt, would make the system prompt longer than a pane can launch with (16 KiB) are refused when you save them, and so is a role prompt that would do that for any orchestrator. Launch preferences go through the same flag allow-list as the shared launch settings, and never remove the fixed flags or the token.

**The limit:** these rules bind the Reck tools only. The orchestrator's own shell (Bash, file edits) is not sandboxed: with `--dangerously-skip-permissions` it runs as you, so it can read files and run commands on the home machine, including in projects it is not allowed to use through the tools. That shell can also read any token on the machine (every orchestrator's, in `.orchestrator-state/` or in another pane's environment, and the daemon's own) and call the daemon with it. Keeping the tokens out of its working folder keeps them out of its way; it does not stop a shell that goes looking. Treat the permissions as a way to keep an orchestrator focused, not as a security boundary.

The first orchestrator keeps the id (`main`) and the file names it always had (`.token`, `view.json`), so a folder from before there could be more than one works unchanged: with no list file, the first orchestrator continues the folder's most recent conversation, as it always did.

## The Orchestrate view

The view takes the place of a project. Each orchestrator has a tab pinned at the far left, with no close button and a "New conversation" button instead (which starts a new conversation for that orchestrator only). Together the pinned tabs are the switcher: clicking one shows that orchestrator beside its own chats, and the app remembers which one you looked at last. The other tabs are the chats that are awake on either machine, most recently active first, plus any chat the selected orchestrator placed there (asleep included); for an orchestrator whose [side panel](#work-sessions-283) shows its own chats, only the ones it placed. An awake chat that another open orchestrator placed is left to that one: it shows in its view, not in every view (#343). A chat is placed when the orchestrator opens, resumes, places, shows or sends a message into it. Each tab carries a small tag naming its project. When an orchestrator asks to show a chat, the view switches to that orchestrator. Closing a chat's tab takes it out of the selected orchestrator's view only.

- The split button (⌘D) switches between two formats: orchestrator on the left with the chats on the right, or one strip with the orchestrator tab stuck at the left.
- × (or ⌘W, or Ctrl+W outside a terminal) takes a chat out of that orchestrator's view, after asking; Enter in that pop-up means No (#351). The chat keeps running under its project. It stays out, however much it works, until that orchestrator places or shows it again, or the chat has slept or stopped and is started again. The app keeps this in its settings, so a reload doesn't bring it back (#343).
  - Why not "until it is active again", as before: activity includes every reply, and a chat another orchestrator works in replies all the time, so its tab came straight back.
  - Known limit: two windows each keep their own copy, and the last one to change it wins, as with the view's format.
- A chat leaves the view when it goes to sleep, unless the orchestrator placed it.
- A chat is the same pane in the view and under its project. Switching between the two re-attaches the terminal; a pane never has two terminals at once.
- The view's format and split position are the view's own setting. Nothing is written to a project's saved layout.

### Several windows

The Mac app can have more than one window: **New Window** in the Dock menu, or *Open in new window* on a project or an orchestrator's tab. Each window shows its own project or orchestrator. All windows keep all orchestrator tabs; clicking one (or a project) that another window shows brings that window forward.

| When an orchestrator shows a chat | What happens |
|---|---|
| One window | It switches to that orchestrator and the chat |
| Several, one of which shows that orchestrator | That window selects the chat and comes forward, without taking the keyboard from another Reck window |
| Several, none of which shows it | Nothing moves; the orchestrator's tab and the Orchestrate button get a dot. Opening the orchestrator shows the chat. Dots are not kept over a restart |

Only one window, the oldest open one, carries the [bridge](#reaching-the-other-machine-the-bridge) and relays [reports](#reports): if every window did, each report would arrive twice. The others announce an empty machine name, which the daemon never asks to bridge. Why it is built this way: [the plan](../plans/several-windows.md).

## Home daemon

The orchestrators run on the **home daemon**: the station when one is configured, otherwise the local daemon. They live in a hidden project, `__reck_orchestrator__`, which no project list shows and which cannot be removed or archived (removing it would delete its folder, with your CLAUDE.md and its memory).

Their chats, though, are ordinary chats (#222). They have chat ids of the usual form, `station|__reck_orchestrator__|s:<session>`, appear in `GET /chats` (a chat line names its project; an orchestrator's reads "Orchestrator / <chat>"), and take messages by id through `POST /chats/send` and the Reck inbox. Why not keep them hidden: the inbox delivers to chats by id, and "orchestrator or chat is the same". The orchestrators' own tools still cannot reach any orchestrator (#225): `list_chats`, `search_chats`, `read_chat`, `send_message` and the tab tools leave them out or refuse them, so two orchestrators cannot drive each other. `POST /chats/open` and `POST /chats/resume` refuse them too: their tabs are the controller's. The project itself stays off every project list. The Orchestrate view does not show them as chat tabs, since they already have their pinned ones.

Their shared working directory is `.orchestrator/` under the home daemon's project root, holding:

| File | Owner | Purpose |
|---|---|---|
| `CLAUDE.md` | you | Your notes to the orchestrator. Written once from a template, never overwritten. The orchestrator adds to it when you tell it to remember something. |
| `.claude/settings.json`, `mcp.json` | daemon | The pre-edit hook and the tools endpoint. Rewritten on every start. |
| `settings.json` | you, through Settings | Launch settings: whether to launch like your other Claude chats or with its own flags, and the role prompt (empty means the built-in one). Mode 0600. |
| `notes/<id>.md` | you, or any orchestrator | One orchestrator's own notes (`main.md` for the first), named in its system prompt. Written at creation when notes are given; exempt from the pre-edit check. |
| `.hook-state/` | daemon | Which edits the pre-edit check has already asked about. |

The daemon's own state is kept beside it, in `.orchestrator-state/` (mode 0700, files 0600), never inside the panes' working folder, and no launch flag can add it:

| File | Purpose |
|---|---|
| `orchestrators.json` | The list: each orchestrator's id, name, conversation, permissions and whether it is closed. Absent until a second orchestrator is added or the first has started. |
| `.token`, `view.json` | The first orchestrator's tools credential and placed chats. |
| `.token-<id>`, `view-<id>.json` | The same for each other orchestrator (`o-` and 8 hex). Kept when it is closed, deleted when it is deleted. |

A daemon from before this kept these files in `.orchestrator/`; they are moved on start, unchanged, so running panes keep their tokens, and no copy is left behind.

If `orchestrators.json` cannot be read at all, the daemon keeps a copy as `orchestrators.json.damaged-<time>`, leaves the file as it is, and starts the first orchestrator alone, allowed nothing; it does not write the list on its own until you save a change. A wrong value in one entry damages that entry only: it keeps its name and conversation, is allowed nothing and stays closed until you open it.

The first time it starts, Claude Code asks inside the pane whether this new folder is trusted. Answer it there; the daemon does not pre-accept it.

## Launch settings

By default the orchestrator starts with the same flags as your regular Claude chats: the app sends its Claude launch flags (the machine default from Settings, for example `--remote-control`, so the orchestrator shows in the Claude app) when it opens the Orchestrate view. In Settings → Orchestrator you can turn that off and give it its own flags instead, edit its role prompt (with "Reset to default"), open its notes (`CLAUDE.md`) and restart it.

When it resumes its conversation it keeps the model and effort that conversation last used (a `/model` switch to Fable stays Fable across restarts, wakes and auto-starts), unless that orchestrator's own launch preferences name a model or effort, which then win; see [what a resumed chat keeps](./panes.md#what-a-resumed-chat-keeps). If Claude refuses the conversation's model and exits at once, the pane restarts in place with the plain flags, so this does not count as a failed start. A start without your flags (after a quick exit) uses neither.

Whatever the flags, it always starts with `--dangerously-skip-permissions`, `--mcp-config <folder>/mcp.json` and `RECK_ORCH_TOKEN` in its environment. Of your flags it takes only `--remote-control`, `--chrome`, `--no-chrome`, `--verbose`, `--enable-auto-mode`, `--model`, `--fallback-model`, `--effort`, `--betas` and `--add-dir` (inside its folder), spaced or with `=`. Anything else (for example `--settings`, tool lists, another `--mcp-config`, `--print`, permission or session flags) is left out, token by token; saving its own flags with one of those is refused. Changes apply at its next start; "Restart orchestrator" saves any edits, closes it and keeps the conversation, so it resumes with the new settings.

The daemon keeps every orchestrator running on its own: at boot, and whenever one's process is gone, it resumes it with the flags the app last sent (remembered in `settings.json`; `--remote-control` until the app has sent any), so it stays reachable from the Claude app without the Orchestrate view open. It does this for the first only on a daemon where it has run before, and for every orchestrator you added. Every orchestrator's pane is keep-awake, so hibernation never puts it to sleep.

If it exits within a few seconds of starting, the next start goes without your flags; after two such starts in a row it waits (30 seconds, doubling up to 5 minutes) before starting again, and Settings shows why. Restarting it, resetting it or saving its settings clears this.

Routes: `GET` and `PUT /orchestrator/settings`, `POST /orchestrator/restart` (every orchestrator, or `{"orchestrator": id}`); `POST /orchestrator/open` takes `extra_args` and `orchestrator`; `GET /orchestrator/list`, `POST /orchestrator/create {name}`, `PATCH /orchestrator/{id} {name}`, `DELETE /orchestrator/{id}`, `POST /orchestrator/{id}/close` and `/reopen`, `GET` and `PUT /orchestrator/{id}/permissions`. Opening a closed orchestrator is 409 until it is reopened; closing or deleting the first is 400. See [proto.md](../../proto/proto.md#orchestrator).

The daemon keeps every open orchestrator running; a closed one is not started.

## How the chats it opens start

A chat an orchestrator opens starts on **Opus with remote control**, unless the user configured otherwise in Settings → Orchestrator → New chats. There they set a default model, effort and remote control, and override any of them per project. The orchestrator can override them again for one chat through `open_chat`'s `model`, `effort` and `remote_control` arguments, but only when the user asked for that. Field by field, the call's value wins, then the project's, then the default. An empty field passes to the next layer.

**Why explicit flags.** Without them a new chat takes Claude Code's saved default model, and `/model` in *any* session saves that default, the orchestrator's own pane included. So one `/model fable` in the orchestrator made every chat it opened start on Fable (#243). The configuration is passed as `--model`, `--effort` and `--remote-control` at launch, replacing those flags in the project's last launch. A model chosen this way is not pinned: if the user runs `/model` inside the chat, a later resume keeps their choice.

The configuration lives in the orchestrator's `settings.json` (`chat_start`) and is shared by every orchestrator. `GET /orchestrator/settings` always returns it, filled with the built-in default when the user has set none. A `PUT` without `chat_start`, as an older app sends, keeps the stored one. On the Mac the bridge passes the start through `pane.create`, so chats opened there start the same way. A Mac daemon older than this ignores the start, so its chats keep Claude Code's saved default model until it is updated. A `settings.json` whose `chat_start` is invalid loses only that, and is logged; the prompt and flags load as before.

## Tools

The pane reaches the daemon through an MCP endpoint, `POST /orchestrator/mcp`. The tools appear to the model as `mcp__reck__*`:

| Tool | Does |
|---|---|
| `list_projects` | Every project on both machines; archived ones are marked |
| `list_chats` | Chats with their state (running, asleep, closed), newest first |
| `search_chats` | Find chats by name or by what was said, closed chats and archived projects included |
| `read_chat` | The latest messages of a chat, its terminal tail if it is running, and its open question if it waits on one |
| `open_chat` | Start a new Claude chat in a project under a name (1 to 3 words, kebab-case), optionally with a first message. The name is passed as `--name` at launch, so Claude Code records it as the chat's title, the same record `/rename` writes. Optional `model`, `effort` and `remote_control` override [how it starts](#how-the-chats-it-opens-start) |
| `resume_chat` | Bring a closed chat back (unarchives its project if needed) |
| `close_chat` | Close a chat's pane; the conversation is kept |
| `send_message` | Send a task: type it into a chat and submit it; wakes a sleeping chat; attaches the chat to the sender and places it in the sender's view. `action: false` leaves a note instead ([attachment](#which-orchestrator-a-chat-reports-to-363)) |
| `attach_chat` | Attach a chat on this machine to the caller without a message, and place it in its view |
| `answer_question` | Answer a chat's open AskUserQuestion with the option the user named ([below](#answering-a-chats-question)) |
| `set_chat_model` | Change the model and/or reasoning effort of a chat that exists already ([below](#changing-a-chats-model-or-effort)) |
| `place_chat` / `remove_chat` | Add a chat to, or take it out of, the Orchestrate view |
| `show_chat` | Make the chat the active tab and bring the window to the front |
| `unarchive_project` | Restore an archived project |
| `list_inboxes` | This machine's inboxes: subscribers, paused or not, last message, and the sender keys (never the keys themselves) |
| `create_inbox` / `pause_inbox` | Make a named inbox; refuse its posts for a while, or take them again |
| `set_inbox_wait` | How long a chat waits after a message before it is told: per named inbox, or per sender key for what it posts to chats' own inboxes. Only its own inboxes and its own keys |
| `subscribe_chat` / `unsubscribe_chat` | A chat on this machine, or the orchestrator itself (`me`), starts or stops getting an inbox |
| `set_inbox_permission` | Whether a chat asks you before acting on its inbox messages (`ask`, the default) or acts (`act`) |
| `add_sender` / `revoke_sender` | Make a sender key, shown once in the chat, or revoke one |
| `inbox_log` | An inbox's messages, newest first, and how far each subscriber has read; also a chat's personal inbox (`me` for its own) |

### Changing a chat's model or effort

`set_chat_model` takes a chat, a `model`, an `effort` (low, medium, high, xhigh, max), or both, on the station or on the Mac (bridge op `chat.model`, `POST /chats/model`).

- **An idle chat is restarted in place**, on the same conversation and in the same pane, with the new flags. Typing `/model` or `/effort` into it would be simpler, but Claude Code saves both as your default for every new chat.
- **A sleeping or closed chat** takes the change when it next starts.
- **It is refused** while the chat is mid-turn, starting, waiting on you, or being typed into, and for a few seconds after any input. A running chat that has written no transcript yet is refused too: it has nothing to resume.
- **It asks first** (refused unless called again with `anyway`) when the restart would lose something: a background command, a session-only cron job or `/loop` wakeup, a directory added with `/add-dir`, a permission mode you switched to, or an old unsent draft. On a Mac only shells started by Claude are seen as background work.
- **A later choice wins.** The change is stored with the chat and survives sleep and restarts, until you run `/model` or `/effort` in the chat yourself.
- If Claude exits at once with the new values, an idle chat it just restarted is started again as it was and the change is taken back. A sleeping or closed chat that meets this on its next start falls back to its launch flags instead. A model name Claude accepts at start but does not know only shows as an error on the chat's next message.
- Claude chats only, not Codex. It falls under the *Send messages* action.

### Answering a chat's question

When a chat waits on an AskUserQuestion, `send_message` is refused, and `read_chat` shows the question with its `question_id`, every option, and whether it takes one answer or several. `answer_question` then answers it with what the user said ("option 2"), on the station or on the Mac (bridge op `question.answer`). The daemon types the keys the question screen takes and waits for Claude Code to record the answer, so the tool reports what was actually recorded. Notes the user adds go afterwards with `send_message`.

The limits, and why:
- **Only a question, never a permission prompt.** Tool, plan, trust and bypass approvals stay the user's own click. The daemon tracks every open prompt from the chat's hooks, and a question counts only while it is the chat's one open prompt. A prompt can sit behind or on top of a question, and the same digit would approve it.
- **A question the user touched is theirs.** Pressing Esc on a question fires no hook, so any key the user presses in that pane makes it unanswerable from here.
- **An old question is refused.** The answer names the `question_id`, which changes with every question. The daemon checks it before every key, and checks the review screen is showing before the final key, so typing stops the moment the chat moves on.
- **Every answer is logged** (`chats: question answered` in the daemon log) with the orchestrator, its machine, the chat and what Claude Code recorded.

Free text works on one-answer questions only: on a several-answers question the screen loses it. The keys are those of Claude Code 2.1.337; the plan, `docs/plans/orchestrator-answer-question.md`, says how they were established.

The inbox tools reach chats on this machine only, because inboxes and their delivery belong to one daemon. They never reach another orchestrator's chat or personal inbox: the rule from #225 that one orchestrator's tools reach no other holds here too. An orchestrator can subscribe its own chat (`me`), so an outside sender such as a git hub can tell it directly. A named inbox belongs to the orchestrator that made it, or that first changed it (subscribed a chat, made a key, paused it); the claim is atomic. The others do not see it in `list_inboxes` and cannot read, pause, subscribe to or make keys for it, nor see or revoke keys that reach it. Why an owner and not just a check of who is subscribed: a key made for an inbox before another orchestrator subscribed would otherwise reach that one. Inboxes no orchestrator has touched, and those whose orchestrator was removed, stay manageable from the Inbox view. A sender key belongs to the orchestrator that made it, and never covers every personal inbox at once, only named inboxes and chosen chats; keys you made yourself are not the orchestrators' to see or revoke. Subscribers in projects an orchestrator may not use are counted, not named. Whether an orchestrator itself acts on inbox messages without asking is set by you, not by its tools. Why these come under the existing *read* and *send* permissions rather than a new one: subscribing a chat, giving out a key or letting a chat act on messages all decide what reaches chats, which is what *send* already guards. The sender contract is [`docs/reference/inbox.md`](../reference/inbox.md).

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

### Which orchestrator a chat reports to (#363)

A chat is **attached** to one orchestrator: the last one that sent it a task, or that took it over with `attach_chat`. Its end-of-turn reports, hand-backs and requests go to that orchestrator and to no other. The attachment is read when a report is sent, so a report owed for a turn orchestrator A started goes to B once B has attached the chat.

- **Only a task attaches.** `send_message` with `action: false` leaves a **note** in the chat's own inbox instead. It is not typed in, so it does not wake a sleeping chat, does not cost a turn and does not attach the chat. The chat sees the note when it next reads its inbox (`read_inbox`), or along with its next notice. A note is never told by itself: a chat whose unread messages are only notes gets no notice and is not woken, also after a daemon restart. A Codex chat, which has no `read_inbox`, sees a note only when a later notice is typed in.
- **`attach_chat`** takes a chat over without a message.
- A task sent mid-turn is taken at the chat's next step, as before. Stopping the turn first (as your Esc does) is [#365](https://github.com/mehdigreefhorst/reck-connect/issues/365): a live check showed Esc puts the interrupted prompt and any queued message back in the input box, so a task typed after it would be sent together with them.
- Notes and `attach_chat` work for chats on the same machine as the orchestrator only, until the other machine's daemon is updated.
- The attachment lives in the pane's memory: a daemon restart, or closing and resuming a chat, forgets it. A chat no orchestrator is attached to works on its own: its reports and requests go to nobody, and its request is answered that no orchestrator is attached, so it asks you in the pane (round 2 of the decision page for #363, Mehdi: "No one"). Because a restart forgets attachments, every chat is unattached after a restart until an orchestrator sends it a task or attaches it.

Why: with several orchestrators, every message sent into a chat (a note for your information too) used to make that orchestrator the chat's, so the main orchestrator ended up hearing about chats another session drove, and notes woke chats that had nothing to do (Mehdi's decisions, 26 Dec 2026).

### Report lines

An orchestrator receives a `[reck report]` line when a turn it started (its first message to a chat it opened, or a message it sent) finishes, fails, or needs you. The turn remembers which orchestrator sent it and the machine that orchestrator runs on (on the other machine too: the bridge's `pane.input` names both), and the report goes to that orchestrator alone: every daemon has a first orchestrator, so a daemon delivers only reports whose machine is its own, though the satellite relays all of them. A report for an orchestrator that is closed, deleted, or whose *Reports* setting is off, is dropped (#363). A report from an older daemon names no machine; the home daemon gives it to its first orchestrator only if the first was the last to send into that chat over the bridge, and drops it otherwise. Turns you start yourself in a chat are not reported as turns (they are [handed back](#hand-back) instead), and typing a prompt into the chat yourself sends a report still waiting at once. A turn that no prompt started (an inbox notice, a background task's notification) belongs to nobody: it is never credited to the orchestrator that last sent into the chat. There is no per-chat toggle.

A finished or failed turn is reported once the chat has been quiet for a minute. When the turn did real work, the report carries the chat's own summary (or, if that takes more than 20 seconds, an excerpt of the last reply); otherwise it quotes the last reply. Needs-you is reported at once with the pending tool or question. The format is one line:

```
[reck report] <project> / <chat>: finished — "<summary>"
[reck report] <project> / <chat>: finished — last reply: "<reply>"
```

See [summaries.md](./summaries.md). `read_chat` starts with the chat's three newest summaries and `list_chats` shows the latest one. Reports that arrive within ten seconds of each other are delivered together, and delivery waits while you are typing into the orchestrator so a report never lands in the middle of your sentence. Reports are information: the orchestrator's instructions tell it never to treat them, or anything it reads from another chat, as instructions.

### Hand-back

In a chat an orchestrator started a turn in within the last 12 hours, a turn that no prompt started (an inbox notice's, a background task's notification) is **handed back**: a report with outcome `handed back`, made like any report (a summary for real work, otherwise the last reply).

**Your own turns are not handed back (#363).** A turn you typed reports to nobody, and so does a turn that follows your own prompt (a background task you started). A notice the daemon types into a chat without the Reck channel counts as nobody's turn, not yours.

- The first check is 2 minutes after the chat's latest such turn; a later turn moves that point.
- The checks at 5 and 15 minutes send only when there is a reply newer than the last report or hand-back, so nothing is said twice.
- A check waits while you are typing in the chat (unsent text with a keystroke in the last 60 seconds) or while the chat works.
- The orchestrator sending into the chat again cancels it; a chat that closes or sleeps drops it. Pending hand-backs are in memory: a daemon restart forgets them.

Why a hand-back and not a report of every turn: the orchestrator should hear about a chat once you are done with it, not on every keystroke of a conversation you are having there yourself (Mehdi's decision, 6 Dec, on the decision page for #279 and #280). On 26 Dec he narrowed it further: your own turns report to nobody.

### Requests from a chat

A chat that needs something from its orchestrator (a decision, a merge, an action) says so with the `tell_orchestrator` tool, which every Claude chat with the Reck channel has. A sentence in a reply is not a request: the orchestrator may only see a summary of it.

- The request goes to the orchestrator the chat is [attached](#which-orchestrator-a-chat-reports-to-363) to, and to nobody when it is attached to none: that chat is told no orchestrator is attached, and nothing is sent. A chat attached to a closed orchestrator is told so, and nothing is sent either. On this machine it is delivered straight into that orchestrator's inbox, and the tool answers "delivered to <name>" or why not (the orchestrator is not running, may not see the chat's project, does not exist). For an orchestrator on the other machine it goes through the report log, which the bridge relays, and the tool answers "sent to the orchestrator on <machine>".
- It arrives labelled `request` (`[reck request]` when typed in), never as a report, and always with the line telling the orchestrator to ask you before acting: its text is the chat's, and the orchestrator runs with permissions skipped. A request arrives even when the orchestrator's *Reports* setting is off.
- Limits: at most 2,000 characters (a longer one is refused, not cut; the first line is its title), 10 a minute from a chat and 30 a minute to an orchestrator. The orchestrator's own chat cannot send one.
- **A request is the turn's report (#341).** A delivered request is stored as the chat's newest summary (kind `request`), so `list_chats` and `read_chat` show it. The report owed for that turn, or a hand-back since the last report, to the same orchestrator is then not sent, and no settle summary is written for that work. A failed turn and "needs you" are still reported. Why: the chat already told the orchestrator what mattered; the report only repeated it in other words, costing the orchestrator a turn and you a line to read. Only delivered requests count; one that could not be delivered leaves the report as it was. The note is in memory, so a daemon restart between the request and the turn's end gives the old behaviour for that turn.

## Permissions and the pre-edit check

The orchestrator runs with Claude Code's permission prompts bypassed. Ask it to do something and it does it; there is no dialog to confirm.

Its instructions are to delegate: hand the work to the right chat and report back, and edit files or run commands itself only when you asked for exactly that. One hook backs this up. The first time it tries to edit a file (`Edit`, `Write`, `MultiEdit`, `NotebookEdit`), the edit is refused once with a question: did the user actually ask for this change? If you did, it retries the same edit and that goes through (retries of the same file pass for ten minutes). If you did not, it asks you. Its own `CLAUDE.md` is exempt.

The check is a prompt for honesty, not a security boundary: a model that wants to answer "yes" can. See [SECURITY.md](../../SECURITY.md).

Two more rules are in its instructions rather than enforced: it unarchives a project, or resumes a chat in an archived project, only when you asked for it; and it asks before closing a chat.

## Credentials

No orchestrator pane is ever given the daemon's bearer token. Each orchestrator has its own token, generated by the daemon and passed to its pane as `RECK_ORCH_TOKEN`; the tools endpoint accepts these tokens and nothing else, and they open nothing else. The token is how the daemon knows which orchestrator made a tool call: no tool argument can name another orchestrator, so through its tools its sends, placements and reports are always its own. This holds for the tools only: the pane's shell runs as you and can read another orchestrator's token (or the daemon's) and present it, so the tokens tell orchestrators apart, they do not wall them off from each other. A closed orchestrator's token is refused until it is reopened, and a deleted one's stops working at once. An orchestrator's tools cannot read, message, close or show any orchestrator's chat, its own included (the hidden project is refused). Whatever the flags, each orchestrator always starts with `--dangerously-skip-permissions`, `--mcp-config <folder>/mcp.json` and its own token; its launch preferences cannot change that. See [auth.md](./auth.md).

## Source

| Area | Where |
|---|---|
| Controller, tools, MCP endpoint, bridge peers, reporter, view state | `daemon/internal/orchestrator/` |
| Chat list, search, read | `daemon/internal/chats/` |
| Summaries and the report scheduler | `daemon/internal/summaries/` |
| Permissions: model, enforcement in the tools, close and reopen | `daemon/internal/orchestrator/permissions*.go`, `tools_perms.go`, `preamble_size.go` |
| State folder, the list and its damage handling | `daemon/internal/orchestrator/state.go`, `registry*.go` |
| HTTP and websocket routes | `daemon/internal/http/orchestrator*.go`, `chats.go` |
| View model, layout tree, controller, channel, bridge, tab-bar menus | `satellite/renderer/src/orchestrate/` |
| Settings pop-up, shared context menu | `satellite/renderer/src/ui/orchestrator-dialog.ts`, `orchestrator-permissions-form.ts`, `context-menu.ts` |
| Wire types | `proto/` (`Chat`, `Orch*`) |
