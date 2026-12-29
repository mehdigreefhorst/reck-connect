# Plan: an own name, an own repository, a sturdier database

Issue #370. Written 29 Dec 2026 against `origin/main` at 8d9ab8e and the live station. **Status: analysis only. Nothing is renamed, deleted, made private, installed or restarted.** The choices are on a [decision page](https://claude.ai/artifact/39s1ARK38itAgGvTddFyqu) (source: `docs/decision-pages/own-name-370.json`).

`<name>` below stands for the new name.

## The answer first

- **The project is public today.** `mehdigreefhorst/reck-connect` is a public fork with everything in it: `main` and 102 other branches, 197 issues, 173 pull requests. What has *not* happened is that the newest work went into the original project: 719 commits exist only in the fork.
- **The name and logo can go completely. The licence can't.** The original author keeps the rights to the original code, and that code is licensed for noncommercial use only. Renaming changes nothing about that.
- **Removing the fork does not remove everything.** The part that was merged into the original repository (up to its v0.2.0, July 2026) stays there, under its licence.
- **Rename what people see, and stop there.** App name, icon, texts, repository: low risk, and it is fully his own afterwards. The names underneath (programs, folders, variables on the Pi and the Mac) carry nearly all the risk of losing running chats, and nobody sees them. They are a separate, optional job.
- **The database is healthy, but it has no backup.** That comes before any renaming.

## 1. Where the project stands

### Origin

| | |
|---|---|
| Original | `Rudie-Verweij/reck-connect`, public, created 29 Apr 2026, first public code 8 Jun 2026. Brand: Reckon / Reckon Labs (`reckon.works`) |
| This project | `mehdigreefhorst/reck-connect`, public, a GitHub fork of it since 13 Jun 2026, no forks of its own |
| Against the original | 719 commits ahead, 4 behind (merges and a revert, no features) |
| Merged back | Most of the fork's work until July 2026, through pull requests; it is in the original's release v0.2.0 |
| Commits in `main` | 1,059 by Mehdi, 11 by Hugo Greefhorst, 3 by Rudie Verweij (those 3 hold the whole first version) |
| Size | 262,000 lines of code outside `docs/`, tests included. The first public version had 61,500. About 55,000 of those are still there, so roughly a fifth |

The fifth is an upper limit from `git diff --numstat` between the first public version and `main`: original lines never deleted. It says nothing about how much of the *new* code builds on them.

### What is public and what is not

| Thing | State |
|---|---|
| Fork: code, all branches, issues, pull requests, plans, decision-page sources | **Public.** Some documents hold real machine and project names. No real keys found: a pattern search over the full history of all branches gave one hit, a test dummy |
| Releases, npm or container packages, GitHub Pages of this project | None |
| Mac app | Not distributed. Built locally as `Reck Connect Satellite`, bundle id `com.reckonlabs.reckconnect.satellite`, "© 2026 Reckon Labs", signed ad hoc |
| Station daemon | Built and installed locally as `reck-stationd` |
| `mehdigreefhorst/reck-stationd-linux` | Private, a fork of a private repository of the same original author. Its fate is a separate question; not looked into |
| Continuous checks, branch protection | None |

### What the licence asks

The code is under [PolyForm Noncommercial 1.0.0](https://polyformproject.org/licenses/noncommercial/1.0.0). The `LICENSE` file is identical in both repositories. This is a reading of the text, not legal advice.

| May go | Must stay |
|---|---|
| The name "Reck", "Reck Connect", "Reckon", "Reckon Labs" | The licence on the original parts. It can't be swapped for another one |
| Logo, banner, pitch text, the "a Reckon project" footer | Anyone who gets a copy gets these terms, or their URL, too |
| Bundle id, `eu.verwey.*` service ids, the author fields | The noncommercial limit, for the whole program as long as original code is in it |
| The security contact (it is the original author's address and must be replaced) | Lines starting with `Required Notice:`. **There are none** |
| The link to the original on GitHub | |

- The licence does not demand a credit line. Claiming the original parts as own work would still be wrong, so we add a short `NOTICE.md` anyway ("based on Reck Connect by Rudie Verweij, PolyForm Noncommercial 1.0.0"): it costs nothing and shows where the terms come from. The git history stays too, as the record of who wrote what.
- The licence gives **no right to the name**, so leaving it is the clean way.
- Nobody signed anything over. Mehdi holds the rights to his own commits, Rudie to his, Hugo to his 11.
- Noncommercial covers personal use "without any anticipated commercial application". After a written notice of a violation there are 32 days to comply.
- **Selling it, or other commercial use (use in paid work included, as we read it), needs written permission** from Rudie, and from Hugo for his part. The alternative is to replace the original fifth with newly written code, which is a large job and only clean if it is not a rewrite with the old file next to it.

### What removing the fork does

From GitHub's documentation ([detaching](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/working-with-forks/detaching-a-fork), [deleting and visibility](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/working-with-forks/what-happens-to-forks-when-a-repository-is-deleted-or-changes-visibility)):

| Route | Issues and pull requests | Notes |
|---|---|---|
| A. GitHub Support detaches the fork, then rename it and make it private | Kept ("can retain issues and pull request history") | GitHub offers this for forks that are private or have forks of their own. **This one is neither**, so expect a no. Asking costs one message from Mehdi's own account |
| B. The "Leave fork network" button | Lost | Permanent |
| **C. New private repository**, push the full history, later remove the fork | **Copied by us, see below** | Can start today; both live side by side until the new one is proven |

- **Code pushed to a fork can stay reachable through the original's network after the fork is deleted**, by commit id. Copies others made stay too. So removal stops new visitors; it does not undo publication.
- The issue numbers matter: hundreds of comments in the code say `#290`. GitHub numbers issues and pull requests in one row, starting at 1. So with route C a script makes them again in the same order in the empty new repository: each issue with its text, labels, state and comments, each pull request as a closed issue with its text and a link to its merge commit. Every number then stays right. Authors and dates go into the text, and `@names` are made harmless so nobody gets mail. Tried first on a throwaway private repository.
- Whatever the route: first a full export (a bare clone with all branches, all issues, pull requests and comments as JSON), checked by restoring it.

## 2. Everything that carries the name

In the repository: 789 files, 6,231 lines. By what breaks:

| Group | Examples | Size | How hard | What breaks while it changes |
|---|---|---|---|---|
| **1. What people see** | Window titles, texts, icon, README, banners, docs | about 60 places in code, 83 documents | Easy | Nothing |
| **2. Names only the code sees** | Go module path (734 lines in 346 files), `window.reckAPI`, 29 `.reck-*` CSS classes, Go identifiers | Most of the lines | Easy, one scripted change | Nothing for the user. **Conflicts with every open branch**, so it needs a moment with none open |
| **3. Environment** | `RECK_PANE_ID`, `RECK_DAEMON_URL`, `RECK_HOOK_SECRET`, `RECK_ORCH_TOKEN`, `RECK_STATION_ROOT`, … (about 80 names, most for tests and installers) | Medium | Medium | A running chat keeps the names it started with. A daemon or hook that only knows the new ones goes deaf to it: no status, no reports |
| **4. Wire names** | `X-Reck-Hook-*`, `X-Reck-Transcript-*`, the `reck-bearer.` WebSocket name, `reck-img://` | Small | Medium | App and daemon must match. An old app with a new daemon can't connect |
| **5. Station install** | `reck-stationd`, `reck-pane-holder`, `reck-pane-launcher`, `reck-stationd.service`, `reck-xvfb.service`, the `reck-pane-*.scope` and `reck-chats.slice` units, `~/.config/reck` (database, token), `~/.reck` (holders' sockets, scrollback) | Medium | **Hard** | Every open chat runs in a holder whose socket is in `~/.reck/holders`. A daemon that looks elsewhere doesn't see them and starts the same conversations a second time. The folder itself may not be a link (`holder/sockdir.go` refuses one): then no chat starts at all. A new scope prefix makes the daemon stop units that don't exist |
| **6. Claude Code hooks and plugin** | Hook scripts and 12 entries in `~/.claude/settings.json` marked `reck-hook-v1`, status line, the Codex hook, plugin `reck@reck`, tools `mcp__plugin_reck_reck__*`, `<channel source="reck">`, the root file `/etc/claude-code/managed-settings.d/reck-channels.json` | Medium | **Hard** | The installer knows its own hooks by exact command and by the list in `~/.claude/.reck-hooks.json`, not by the marker. If old and new version don't share that list, each event counts double. The status line would be wrapped twice. Codex has its own marker. A new plugin name must be on the root list first (needs sudo), or inbox notices stop being events. Tool names are fixed when a chat starts |
| **7. Mac app** | Bundle id, app name, `~/Library/Application Support/reck-connect-satellite`, the Keychain entry, `eu.verwey.reck-mount` LaunchAgent, ssh name `reck-station`, `~/reck/projects` | Medium | **Hard** | To macOS a new bundle id is a new app: microphone and other permissions are asked again. **All** settings, layouts included, are encrypted under the internal app name (`app.setName`, `storage.ts`): under another name the app starts empty, even with the folder copied. The Mac's own daemon keeps its machine id in `~/.config/reck/machine-id`; without it every Mac chat is cut off |
| **8. Stored data** | `reck.db` (file name), sender id `reck` on about 3,100 inbox messages, the orchestrators' project id `__reck_orchestrator__`, project id `reck-connect` inside 11 chats' ids and their message, summary and report rows, inbox keys starting `rk_` | Small | Hard for no gain | Chat ids contain the project id. Changing it cuts a chat from its history |
| **9. Folders** | `~/projects/reck-connect`, `.reck-worktrees/`, `~/src/reck-connect` (the daemon's build copy, and where the plugin is loaded from) | Small | Medium | Claude Code files sessions and memory under the folder's path. Moving the folder hides them from chats in it |

`.orchestrator` and `.orchestrator-state` don't carry the name and stay.

### Other projects that use it

| Where | What | Hard link? |
|---|---|---|
| CyborgStudio `services/forge` | Posts notices and decision pages' "I'm done" to `127.0.0.1:7315/inbox/…`; `RECK_INBOX_KEY`, `RECK_DIRECT_KEY`, `app/reck_inbox.py` | The address and keys only. The names are its own settings, so it keeps working and can follow later |
| CyborgStudio `services/taskmanager` | Reads messages for the day review: `reck_url`, `RECK_DAEMON_TOKEN` | Same |
| CyborgStudio, other hits | Docs, plans, and code copied from here (dictation) that names its source | No |
| Skills (MySkills, decision-page) | `connections/reck-connect.md`, settings rules, tool names `read_inbox`, `dismiss_artifact`, `present_artifact` | Text only; the short tool names stay |
| Notes vault | About 59 files that mention it | No. History keeps the old name |
| Nexa service desk | `CLAUDE.md` and comments naming where code came from | No |
| Git hub (Forgejo) | Project and inbox names are the hub's own (`git-hub`) | Not affected |

Dozens of worktrees of these projects repeat the same hits; they follow their main branch.

**Not checked:** the Mac itself. Its state is read from the install scripts here, not from the machine.

### What we should not rename

- **`__reck_orchestrator__` and `mcp__reck__*`**, the orchestrators' stored project and their tool names. A blind search-and-replace would hit both and detach the orchestrators from their chats and history.
- **The Mac app's internal name** `reck-connect-satellite`: it is the key to all its settings. The name on screen is a different field.
- **Stored ids** (group 8): the project keeps the id `reck-connect` and gets a new *display name*, a field that exists. No user sees the id.
- **History**: closed issues, old plans, commit messages, the vault.
- **Port 7315**, the `rk_` key prefix, the inbox names.

## 3. Name and logo

### What a good name needs here

- One or two syllables; "Connect" may follow it.
- **It must survive dictation.** Mehdi dictates in English, and "Reck Connect" arrives as "Reconnect". A Dutch word risks the same. This could not be tested from the station: say each favourite into the Mac once before choosing.
- Free enough that a search finds it.

### Shortlist

Checked 29 Dec 2026. "Free" means the registry had no such entry at that moment.

| Name | Idea | Free | Taken or in the way |
|---|---|---|---|
| **Lineside** (line-side) | Beside the railway line, where the signals stand: the app is where you watch your agents' lights | npm, PyPI, Homebrew, `lineside.dev` | `lineside.com`, `lineside.app`, `linesideconnect.com`, the GitHub name. The most starred repository with it in its name has 8 stars. Also a word in factory logistics |
| **Footplate** (foot-plate) | Where the driver stands on a steam engine | npm, PyPI, Homebrew, `footplate.dev`, `footplateconnect.com` | `footplate.com`, the GitHub name. Largest repository: 5 stars. Also a wheelchair part |
| **Seinpost** (sein-post, Dutch) | Signal post | npm, PyPI, Homebrew, the **GitHub name**, `.dev`, `.app`, `.io`, `seinpostconnect.com` | `.com`, `.nl`. English dictation may well write "signpost" |
| **Pendel** (pen-del, Dutch, German, Swedish) | Going back and forth, as you do between laptop and station | PyPI, Homebrew, `pendel.dev`, `pendel.io`, `pendelconnect.com` | npm, GitHub name, `.com`, `.app`, `.nl`. A small Dutch company in Roosendaal has the name |
| **Strook** (Dutch, one syllable) | Strip: panes side by side | npm, PyPI, Homebrew, `.dev`, `.app`, `.io`, `strookconnect.com` | `.com`, `.nl`, the GitHub name. English speakers can't place it |

**Recommendation: Lineside.** An ordinary English word, so the best chance with dictation. It fits what is on the screen already (station, stoplight), and nothing with weight in software uses it as far as this check reaches.

Dropped for a clash: Switchyard (an NVIDIA project and an agent tool with that name), Roundhouse, Homeport, Railhead, Sidetrack, Tether, Perch, Roost, Haven, Cairn, Weft, Mast, and Wissel and Sein for being hard to search or say.

**Not checked:** trademark registers (Benelux, EU, US), company registers beyond what a web search showed, App Store names outside one quick search, social media names, and what the taken domains cost. If the name will ever be sold or published, look it up at [BOIP](https://www.boip.int) and [EUIPO](https://www.tmdn.org/tmview/) first. Nothing is registered or reserved.

### Logo

Today: an orange diamond with a cream dot on near-black. The new one should not use an orange diamond. Four directions are drawn on the decision page, each at app-icon size and at 24 pixels:

1. **Signal**: a post with three lights, one lit.
2. **Points**: two rails that become one, two machines working as one.
3. **Line and dot**: a big dot (station) and a small one (laptop) on one line.
4. **Letter**: the first letter, drawn as a piece of track with a light.

The colours inside the app stay as they are. Only the icon, the loading mark if any, and the README pictures change.

## 4. The database

### What stores what

`~/.config/reck/reck.db`: SQLite, 88 MB, write-ahead log, 6 migrations. Read-only measurements on 29 Dec:

| Records | Rows | Notes |
|---|---|---|
| Messages and turns | 14,381 / 8,560 | 24 MB; up to 4.7 MB a day |
| Token use, context, quota | 94,823 / 50,096 / 116,109 | About half the file; quota rows are mostly repeats (#99) |
| Inbox messages | 3,558 | Never deleted |
| Summaries, reports | 2,303 / 1,362 | Never deleted |
| Chats, projects, artifacts, orchestrators | 630 / 28 / 82 / 3 | |

Outside it, on purpose: tokens and keys (files), scrollback and holder sockets (`~/.reck`), hook spool, hook settings of Claude Code and Codex. Separate: **the Mac's daemon keeps its own files**. The design's queue that would send the Mac's records to the station was never built, so nothing about chats on the Mac is in the database.

### What is good already

One writer connection, so our own writers can't lock each other out. A read-only handle for reading. Each migration in its own transaction, with a full copy made first. Integrity check fine, no broken references, no lock errors or failed writes in the log since 15 Dec. An inbox message is on disk before the sender gets its answer, and after a restart every chat with unread messages is told again. Hook events that arrive while the daemon is down are spooled and replayed.

**So: keep SQLite, keep this design.** Another database server would add a thing that can be down, for no gain at this size.

### Weak points

| # | What | Effect | Known as |
|---|---|---|---|
| 1 | **No backup.** The only copies are from migrations (last: 24 Dec), on the same disk. No timer or cron job on the station copies it | Disk failure loses all chats' names, history, inboxes and usage | new |
| 2 | **Failure is quiet.** If the database can't be opened the daemon runs without it: no resume, inbox off, no history. Only the log says so; `/health` and the app don't | You find out when a chat doesn't come back | new |
| 3 | No integrity check, ever | Damage is found when a query hits it, and by then copied into every backup | new |
| 4 | Summaries written while running without the database are not imported for a chat whose summary file was imported before | Lost to the app | #328 |
| 5 | A restart leaves the turn of every working chat open for good. 19 turns older than a day are open now | Busy and waiting times are wrong | #329 |
| 6 | A removed orchestrator can come back after a crash | | #330 |
| 7 | The rollback script can restore the installer's one-project list | Wrong project list after a rollback, held chats stopped | #331 |
| 8 | Summary reads load a chat's whole history every 15 s, without a limit | Slower every week | #327 |
| 9 | The inbox loads **all** messages into memory at start and walks through all of them for every "what's new?" | Same; about 1,000 a day on busy days | new |
| 10 | Every small inbox change (one "read" mark) rewrites eight tables | Wear and time on a small machine | new |
| 11 | Reports waiting to be stored are not written out when the daemon stops | The history misses them. The orchestrator still gets them: its copy goes through the inbox | new |
| 12 | Reports from the Mac are kept in a list of 256 in memory | A Mac daemon restart, or a long time disconnected, loses some | plan #367 fixes this for stations |
| 13 | A question an orchestrator could answer from its tools can't be answered after a restart | Must be answered in the chat itself | by design |
| 14 | The file is readable by every user of the machine (0644), protected only by the folder above it | It holds all chat text; it should be 0600 | new |
| 15 | 2,681 of 8,560 turns are marked "interrupted", nearly all ended at the moment the next one started, without a reply | Most are probably not interruptions: the journal expects one stop per queued message, while Claude can take several in one turn. Suspected, not proven | new |

**What a daemon restart loses:** open turns (5), a question waiting (13), stored history of the last reports (11), and which chat ignored its channel (relearned). Chats keep running, inbox messages are safe.

### What to change

1. **Backup every night and before every install**: `VACUUM INTO` a dated file, `quick_check` on the *copy*, keep 7 daily and 4 weekly, one copy off the station. A failed run sends an inbox message. The database holds all chat text, so the copy goes only where he chooses. A restore script, and one real restore as the test.
2. **Say it loudly**: `database: ok | off` with the reason in `/health`, a red line in the app.
3. Fix #327 to #331, and store waiting reports before closing (11).
4. File mode 0600, at every open, for the backups too.
5. Quota samples only when something changed (#99).
6. Settle (15) before anyone trusts those numbers.

Not proposed now: the inbox's reading and writing (9, 10): all messages together are 6 MB, so it waits until it is measurably slow. Also not: deleting old records (his choice was "keep everything"; at today's pace this is one or two GB a year), encrypting the file (the key would sit next to it), and the Mac's queue (big, see part 5).

## 5. What else makes it a proper system

Most valuable first. S: one small pull request. M: one pull request of several hundred lines with tests. L: several.

| | What | Why | Size |
|---|---|---|---|
| 1 | Backup and restore (part 4, points 1 and 4) | The only thing that can lose everything | S |
| 2 | Database state in `/health` and the app | A quiet failure is the worst kind | S |
| 3 | The five filed database bugs | Known, described, tests named | M |
| 4 | Checks on every pull request: Go and app tests, types, build | 562 test files, and nothing runs them by itself. Two tests are known to fail on `main` and stay that way | M |
| 5 | Installing as one command with the way back built in | The version is always "0.1.0", and `~/.local/bin` holds about 30 hand-made `.bak` programs. Wanted: a version from git, the last three kept, one command back | M |
| 6 | The daemon listens only on this machine and the tailnet | Today on every network address (`0.0.0.0:7315`), without encryption, with one token that can do everything. More urgent with a second station (#367) | S |
| 7 | A newer Electron | The app is on version 30, long out of support, and it shows web pages and files made by agents | M |
| 8 | An app others can install: signing, notarising, updates | Only if someone else will use it. Needs a paid Apple account | L |
| 9 | Split the largest files (`boot.ts` 4,141 lines, `manager.go` 2,845) | Each change there is slow and risky. Best done when a feature touches them | M each |
| 10 | The Mac's chats in the database | Built only if he misses them in his history | L |

The station's disk is 96% full (21 GB free). That is not this project's, but a full disk stops the database as well.

## 6. Order of the move

Rule: **after every step the orchestrator works, and the step before can be put back.** One step at a time, and never station, Mac and repository on the same day.

```mermaid
flowchart TD
  A[1 Backup and database bugs] --> B[2 Own repository]
  B --> C[3 New name on everything you see]
  C --> D[4 Public project goes]
  C -.-> E[Optional later: names underneath]
```

| Step | What | Way back | Needs his yes for | Size |
|---|---|---|---|---|
| **1. Safety** | Backup, `/health`, #327 to #331, file mode. Useful without any rename | The old program. **No database migration in this step**, see below | One restart | M |
| **2. Own repository** | Full export, restored once as a test. New private repository, full history, issues with the same numbers. Then the remotes of both clones and the open branches move. The public one stays as it is | The public one is still there | Creating the private repository | M |
| **3. The name** | Everything a person sees: app name, window titles, icon, texts, README, banners, `NOTICE.md`, security address, the project's display name. The daemon's own texts (what chats are told about where they run) come along with a restart that is needed anyway. The bundle id, which carries the other company's name, changes too. The internal app name stays, so settings, layouts and token stay | The old app, kept next to it but **not run at the same time** | Installing on the Mac; macOS will ask for the microphone and other permissions again | M |
| **4. The public project** | Removed, as he chose, after the new one has worked for two weeks | **None after a delete** | Its own plain yes | S |

**This is the recommended end.** Commands, folders and variables underneath still say `reck`, as many programs carry an old internal name.

- **An old program can't open a newer database** (`db/migrate.go`): it would run without inbox, without resume and without the second and third orchestrator. So a step whose way back is "the old program" has no migration, or its way back also restores the database copy made just before, and says what is lost since then.
- Every step on the station is first rehearsed against a second daemon with its own home folder and port, on a copy of the database.
- Step 3 changes only what is shown. A test guards the list of names that must not change.

### Optional: the names underneath

One L, three M and one S more, for names nobody sees. If he wants it, it gets its own plan and review. What the review of this one found that such a plan must hold:

1. **First a version that knows both names**: variables, headers, folders. The shared `mcp.json` of the orchestrators keeps `RECK_ORCH_TOKEN` until no old chat is left, or a running orchestrator loses its tools. A new token variable also goes on the list of values that are never written to holder metadata.
2. **Folders by linking the parent** (`~/.reck`), never `holders` itself. The scope prefix `reck-pane-` stays.
3. **One plugin per chat.** The root list may hold both, but with two enabled they compete for the same notices and some are lost.
4. **Old and new version share `~/.claude/.reck-hooks.json`**, status line and Codex included, tested forwards *and* back.
5. **The old service is disabled before the new one starts.** Two at once fight over the port, and the loser restarts every 2 seconds, rewriting hooks each time. The uninstall script is not the way: it stops every chat.
6. **The Mac**: export the settings from the old app or keep its internal name; carry over `machine-id`, `satellite.env`, the mount key and the local orchestrator folder.
7. **The scripted rename inside the code** on a day with no open branches, with the names of "What we should not rename" excluded.

### Fitting with the other two jobs

| Job | Fit |
|---|---|
| #368, opening projects | App only. Can go before or between; it doesn't touch these steps |
| #367, several stations | Not held up. Its new names (`RECK_MACHINE`, `reck-station-<name>`, `stations.toml`) follow the names underneath, which stay. If he does want those renamed, that comes first or takes in both stations. Its restart can carry step 1 and the texts of step 3 |
| Both | A new GitHub home changes their remotes and links, so step 2 happens between their pull requests |

## Risks

| Risk | What we do |
|---|---|
| The Mac app opens empty after the rename | The internal name stays; checked with a test that reads old settings with the new build, before installing |
| A text change hits a stored name | The guard test of step 3 |
| The copied issues are incomplete | Counts and a sample compared; the raw export is kept |
| The name turns out to be taken | Trademark check before step 3; the shown name is in one place |
| The backup is broken too | The check runs on the copy; one real restore |

## Independent review (29 Dec 2026)

A fresh reviewer read this plan against the code and the live station and came back with fifteen findings. They were taken over; the ones that decide something were checked again in the code. The biggest: the Mac app would have opened empty; a link in the wrong place would have stopped every chat; the way back fails after a migration; GitHub's support route doesn't fit this fork. They moved the recommended end from step 8 to the visible rename, and cut the inbox rewrite.
