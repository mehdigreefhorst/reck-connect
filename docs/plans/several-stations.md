# Plan: more than one station

Issue #367. Written 29 Dec 2026 against `origin/main` at 8d9ab8e. **Status: plan only. Nothing is built, installed, connected or rented.** The choices are on a decision page (source: `docs/decision-pages/several-stations-367.json`).

**In one line:** the Pi stays the home station (orchestrators, inboxes, live services). An extra station, first the Radxa, runs the same `reck-stationd` with its own name, its own copy of the code and its own small keys. The Mac app opens chats on either, and the Pi's daemon talks to the extra station directly, so the orchestrator reaches it with the laptop closed.

## The answer first

- **Is it possible?** Yes. The daemon already works with several machines by id, because of the Mac. What is fixed to "one station" is mostly the Mac app and its file access.
- **Does it solve the slowness?** For memory, yes. On 29 Dec at noon the Pi (8 GB) ran 20 Claude processes taking 4.5 GB, had 8 GB in swap, and its disk was 96% full with 22 GB free.
- **The next limit is the Claude plan, not the machine.** The weekly limit went from 0 to 37% in the 17 hours after its reset (28 Dec 19:00 to 29 Dec 12:02). At that pace it is full on 30 Dec, late afternoon. A faster machine makes it full sooner. The five weekly limits before this one peaked at 23, 98, 15, 63 and 44%, so in most weeks there is room. This decides whether renting is worth it.
- **The neural engine does not make chats faster.** Claude runs at Anthropic. A board's neural engine only runs models converted for it. Browser tests and rendering gain from the board's processor and memory instead.

## What assumes one station today

| Part | Today | Where | Change |
|---|---|---|---|
| Machine name | Every station daemon calls itself `station`; the Mac is `local:<8 hex>` | `daemon/internal/orchestrator/files.go` `MachineID` | A name per extra station |
| Mac app: hosts | A closed pair, `"station" \| "local"`, with one address and one token | `satellite/renderer/src/host.ts`, `config.ts`, `api-for-host.ts`, `daemon/connection-for-host.ts`, the same type again in `satellite/main/daemon-spawn.ts` and `preload.ts` | A list of stations |
| Mac app: branches | `host === "station" ? … : …` treats everything else as the Mac | `boot.ts`, `new-pane-dialog.ts`, `popout.ts`, `file-viewer.ts`, `image-protocol.ts`, `main.ts` | One helper that says "is this a station" |
| Saved layout | A tab with an unknown host is invalid | `VALID_HOSTS`, `layout/split-tree.ts` | Accept named stations; keep a tab whose station is off |
| Orchestrate view | Hides a chat whose machine is neither home nor this Mac | `orchestrate/controller.ts:577` | Look the machine up in the list |
| Orchestrator to another machine | Goes through the open Mac app; one app speaks for one machine | `orchestrator/peer.go`, `orchestrate/bridge.ts` | The Pi's daemon calls the extra station itself |
| Orchestrator permissions | Any machine that is not `station` counts as the Mac | `orchestrator/permissions.go` `machineKind`, `tools.go` `where` | Name the station |
| Reports, requests | A report of another machine reaches home through the Mac app | `ReportRelay` in `bridge.ts` | The Pi polls `GET /chats/reports` |
| Inboxes | Posts are taken from the same machine only; a chat of another machine is unknown (`401`) | `http/inbox.go`, `docs/reference/inbox.md`; #314 is the same gap for the Mac | The Pi passes a chat's own mail on |
| Projects | Each daemon has its own list; the app shows the station's | `boot.ts`, `project-push.ts` | Same project id on both means same project |
| Files | One sshfs mirror (`~/reck/projects`), one ssh name (`reck-station`), one root compiled in | `station-ssh.ts`, `reck-mount-watchdog.sh`, `install-satellite.sh`, `VITE_RECK_STATION_ROOT` | A mirror and an ssh name per station; the same root path on all |
| Add project, copy, clone | Write to the one station over ssh | `rsync-copy.ts`, `git-clone.ts` | v1: home station only |
| Logins | Claude, `gh`, skills, `.env` files, ssh keys belong to the Linux user on the Pi | outside Reck | Set up per station, with small keys |
| Heavy-job queue | `flock /tmp/cyborg-heavy.lock` is per machine | convention | Each station has its own queue; that is right |

## Design

```mermaid
flowchart LR
  subgraph laptop [Laptop]
    APP[Reck app]
  end
  subgraph pi [Pi, home station]
    HD[reck-stationd]
    ORCH[Orchestrators and inboxes]
    LIVE[Live services and client data]
  end
  subgraph radxa [Radxa, extra station]
    XD[reck-stationd]
    XC[Chats with all permissions]
  end
  APP -->|panes| HD
  APP -->|panes| XD
  HD -->|list, open, send, reports| XD
  ORCH --- HD
  XC --- XD
```

**One home, the rest are workers.** Orchestrators, named inboxes and settings stay on the Pi. An extra station is an ordinary daemon. We do not sync two databases, and there is no election or fail-over: if the Radxa is off, only its chats are gone.

**Trust goes one way.** The Pi holds the extra station's token. The extra station never gets the Pi's token, an ssh key to the Pi, or one to the Mac. So a chat gone wild there cannot drive the Pi through Reck.

### 1. A name for each station

`RECK_MACHINE=<name>` in the extra station's `.env` makes its id `station:<name>` (`[a-z0-9-]{1,32}`). Unset stays `station`, so the Pi, its chat ids and its database do not change. An invalid name stops the daemon at start. `MACHINE_ID` in `bridge.ts` and the id checks in the daemon accept the new form. The chat id format already has room: `station:radxa|reck-connect|s:<uuid>`.

### 2. The Mac app

- `HostRef` becomes `"station" | "local" | "station:<name>"`. `"station"` stays the home station, so settings and layouts need no migration.
- Settings get a list of extra stations: name, address, on or off. The token goes into the same safe storage, one per station.
- The registries for clients and connections are already keyed by host. They loop over the list. One station down does not grey out another; that isolation exists.
- *New pane* shows a chip per station that has this project: `Pi`, `Radxa`, `This Mac`. A tab on an extra station carries its name.
- The rail shows a project once if the id is the same on both, plus projects that exist only on the extra station.
- Every `host === "station"` is checked one by one: does it mean "home" or "any station"? The type change makes the compiler find most of them; `=== "station" ? a : b` compiles silently, so those are listed and tested by hand.

### 3. Files on the laptop

Every station uses the same user name and the same root, `/home/strijders/projects`. That keeps the compiled-in root valid and makes paths equal everywhere.

- Mirror per extra station: `~/reck/stations/<name>/projects`, next to today's `~/reck/projects`, which stays. The watchdog takes the ssh name and mount point as parameters, with one LaunchAgent per station.
- ssh name per station: `reck-station-<name>`. `station-ssh.ts`, the search workers and the image protocol take the host instead of a constant.
- The file viewer gets the tab's host with each request, so the same path on two stations never opens the wrong copy.
- Not in v1: "This Mac" chats on an extra station's mirror, and adding a project to an extra station from the app.

### 4. The orchestrator reaches the extra station directly

The daemon has a `Backend` interface with two forms: this daemon, and "through the Mac app". A third calls the other daemon's existing HTTP routes (`/chats`, `/chats/open`, `/chats/send`, `/chats/reports`, …).

- Config on the Pi: `~/.config/reck/stations.toml` with name, URL and the path of a 0600 token file.
- `remoteBackends()` returns these next to the Mac. A station that does not answer is listed as "not connected", as the Mac is today, and never delays the others: a short timeout, calls in parallel.
- Reports: a Go version of `ReportRelay` polls `/chats/reports?after=`, with the epoch rule for a restarted daemon. Its cursor is stored, so a Pi restart loses none.
- `open_chat` gets an optional station. With none given, a project's default station decides (decision page).
- Permissions name the machine: `station`, `station:<name>` or `mac`. An existing list that says `station` keeps meaning the Pi only.
- `Attach` (#363) is local-only today; it gets a route, because chats on the extra station must be attachable.

Why not through the Mac app, which exists: it stops when the laptop closes, and overnight work is the point.

### 5. Messages to a chat on the extra station

A decision page's "I'm done" is posted on the Pi for a chat id the Pi does not know. The Pi then asks its extra stations whose chat it is and hands it over through a new bearer-protected route on the extra station, which stores it in that chat's own inbox. Sender keys stay on the Pi. The rule "posts from this machine only" stays. This also gives #314 its shape for the Mac.

### 6. Code and state

- **Git carries the code.** Each station has its own clone and its own worktrees. Work moves by pushing a branch. No folder sync between stations: two machines writing one `.git` corrupts it.
- **Not carried on purpose:** `.env` files, databases, client files, build output. What a project needs is written down per project and placed by hand once.
- **Claude's own files:** `CLAUDE.md`, rules and skills come from the MySkills installer. Memory files are per machine and would drift, so v1 copies them once and says so.
- **A chat stays where it was started.** Moving one means: push the branch, open a new chat on the other station with a summary. Moving a running conversation is not in v1.
- **Unpushed work on a board can be lost**, so chats there push at the end of each task.

### 7. Keys for an extra station

His rule of 25 Dec: an extra or rented machine gets only what it needs, as its own small key, never the key that can do everything.

| Key | Pi today | Radxa | Rented server |
|---|---|---|---|
| GitHub | `gh` login that can change every repository | Fine-grained token, chosen repositories only, code + issues + pull requests, 90 days | Same, fewer repositories, 7 days |
| Claude | Full login | Long-lived token (`claude setup-token`), or a full login: his choice | Long-lived token only |
| Reck | Its own token | A new token, known to the Pi and the Mac app | Same, thrown away after |
| ssh to Pi, Mac, servers | yes | none | none |
| Network | tailnet | tailnet with its own tag: Pi and Mac may reach it, it may reach neither | Same, with a key that expires; nothing open on the public address |
| Project `.env` files | all | per project, only on his yes | none |
| Client data (Nexa) | yes | his choice | **never** |

The two Claude options differ in a way that matters. Per the [Claude Code docs](https://code.claude.com/docs/en/authentication), a `setup-token` credential cannot use Remote Control or load claude.ai connectors. So chats on that station can't be followed from the Claude phone app, and can't touch his mail, calendar, or the connector that merges on the git hub. Whether the Reck channel plugin and artifact publishing work with it is tested in phase 0.

A fine-grained GitHub token covers repositories of one owner. TotoScopeBeta belongs to another account, so it stays on the Pi.

**What the small keys do not solve:** a token that may push code may also push to `main` of those repositories unless GitHub protects it. A chat there also shares its machine with the other chats: whatever one can read, all can.

### 8. A rented server

The same extra station with a setup script, a budget and an end date. Verda, on-demand, read from the live price list on 29 Dec (nothing rented):

| Verda | Memory | Per hour | Per day |
|---|---|---|---|
| CPU.8V.32G | 32 GB | $0.123 | $2.96 |
| CPU.16V.64G | 64 GB | $0.219 | $5.27 |
| CPU-TURIN.32V.128G | 128 GB | $0.411 | $9.87 |

At about 230 MB per chat, 32 GB holds far more chats than the Claude plan can feed. So the smallest is enough, and the money is not the question: the weekly limit is. Spot is about half the price but can stop at any moment, which ends every chat on it.

What it needs beyond the Radxa: the rental tool's 24-hour ceiling lifted for it or a daily renewal, a firewall that closes the public address (the daemon listens on every address), and a teardown that checks everything is pushed, revokes the keys and only then deletes the disk.

**Recommendation: not now.** First the Radxa. Rent only in a week where the Radxa is also full and the weekly limit is not.

## Phases

One issue and one pull request each. Tests first.

| Phase | What | Needs his yes for |
|---|---|---|
| 0. Look and prepare | Read the Radxa's model, memory, disk, system. Install Go, Node, Claude, the daemon; run the Go tests and a browser test there; check the plugin with the chosen login. Useful at once: heavy tests can run there over ssh from the Pi | Access to the Radxa, installing, the keys |
| 1. Names and app | `RECK_MACHINE`; the station list in the app; panes on either station | Installing the app on his Mac |
| 2. Files | Second mirror, ssh name, viewer per host | Installing on his Mac |
| 3. Orchestrator | Direct backend, reports, permissions, default station per project | **One restart of the Pi's daemon** (chats survive it, holders are live) |
| 4. Messages | "I'm done" and requests reach chats on the extra station | The same restart, if 3 and 4 ship together |
| 5. Rented server | Setup and teardown script | Every rental, each time, with the price |

After phase 1 he can already run chats on the Radxa by hand. Phase 1 needs no restart of the Pi.

## Tests

- Daemon: names (unset, valid, invalid, duplicate); the direct backend against a second real daemon on a temp port; station down, slow, wrong token, restarted between two polls; no report lost or delivered twice; a permission list from before the change.
- App: the existing mock daemons with a third host: one station down while the other works; a saved tab of a station that is off or removed; the same project on both; the same path on both opens the right file.
- By hand on the Radxa: open, close the laptop, let the orchestrator send a message, get the report on the Pi.

## Risks

| Risk | What we do |
|---|---|
| `host === "station"` missed somewhere, so a Radxa pane acts as a Mac pane | List every place in the pull request; a test with a third host in each surface |
| Two versions of the daemon | `/health` gives the version; the app shows when they differ; update both together |
| The Radxa's system lacks what the daemon needs (systemd user scopes) | Phase 0 finds out before any code is written |
| Weekly limit fills faster | The usage view already shows it; it is one account over all stations |
| Token use per project on the extra station is missing in the Pi's usage view | Accepted in v1; the account limit is still right |

## Considered and not chosen

- **Move the whole station to the Radxa.** No Reck code at all, and still one station. But it also moves the live services, the client data and the full keys onto the machine for wild chats, which is the opposite of what he asked. It stays the fallback if several stations turns out too costly.
- **Radxa only as a test machine**, chats stay on the Pi. Phase 0 gives this for free, but the chats' memory is the bigger problem.
- **Two equal stations with a synced database.** Much more work for something nobody asked for.
