# Opening a project opens only running and recent chats (#368)

Goal: clicking a project opens the chats that run now or were active in the last 24 hours. Older ones fold into one "N older" button and cost nothing until opened. Satellite only: no daemon change, so no daemon restart.

## Why it is slow

`selectProject` (boot.ts) hands the whole saved tree to `PaneLayout`, whose `syncLeafView` builds a `TerminalPane` (xterm, WebSocket, 64 KB replay) for every tab, shown or not. `syncSleepingPanes` then opens a transcript overlay (1 MB tail, then polling) for every sleeping tab. Numbers are in the issue.

Separately, when any saved tab has no live pane, `selectProject` retries for 12 s under the "restoring" overlay. That is meant for a daemon still bringing panes back after a restart, but runs whatever the daemon's age.

## Which chats are old

`layout/older-chats.ts`, pure:

- `lastActive(sleep: SleepRecord): number` = the later of `slept_at - idle_seconds` and `woke_at`.
- `isOlderChat(pane: Pane, now): boolean`: a Claude pane in state `hibernated`, whose `lastActive` is more than 24 h ago or that has no sleep record. A date that does not parse counts as recent (show rather than hide).

Why from `last_sleep` and not a new `last_active_at` on `Pane`: it is already on the wire of the installed daemon, so nothing has to restart. Checked on the live database: right for all 32 sleeping chats with a record; the 76 without one are all older than a day or have no transcript. A running process is never folded, whatever its age ("currently running").

## Folding, not removing

The full tree stays the one source of truth, because it is what gets saved and edited. `PaneLayout` gets a set of folded tab ids (by tab id: pane ids change) and draws `hideTabs(tree, folded)`: the same tree without those tabs, where a box left empty collapses and its neighbour gets the room. Leaf and split ids are kept.

- `setTree` first moves a leaf's `activeTabId` off a folded tab when the leaf has a shown one, so "active" always means what is on screen, and ⌘W cannot reach a hidden chat.
- Drawing, focus, navigation and refit read the shown tree; edits, drag indexes and persistence read the full one.
- `layout.getShownTree()` for the callers in boot.ts that mean "what the user sees": next/previous tab, first focus, close pane-box, sleeping overlays.
- Close pane-box closes only its shown tabs. Folded ones stay.
- `createFirstPane` replaces the tree; with folded chats present it must add to it.
- A folded tab whose pane is no longer hibernated (woken by a message or the orchestrator) unfolds at the next poll.
- The set is computed when a project opens, and after the restore wait. A chat never folds while the user is looking.
- Detached panes are not folded.

Rules from the independent review:

- `activeLeafId`, `focusLeaf` and view disposal go by the shown tree: a box with only folded tabs is never active and keeps no DOM.
- Close pane-box counts, names and closes the shown tabs, one `closeTab` each. It never calls `closeLeaf`, which would drop the folded ones from the saved layout.
- Next/previous picks from the shown tree but edits the full one. The shown tree is never passed to `setTree`.
- Unfold only when the pane's sleep state is known and says it is awake. After a daemon restart the ids are unknown for a moment, which must not open everything.

`last_sleep` can be too new, never too old: a sleep after a restart has no idle time, and a holder upgrade wakes the chat. So for a day after such an event some old chats still open. Accepted: it errs on showing.

## What it looks like

- After the last tab and before `+`, in the first shown box: a small button `18 older ▾`. It opens the app's context menu: name and "9 d ago" per row, newest first. A click opens that chat in its own box and place, asleep, showing its conversation as today.
- When every chat is old: the empty pane area says "Nothing ran here in the last 24 hours." and lists the older chats as buttons.

## The restore wait

Run the retry loop only when a host that misses a saved tab reports `/health` `uptime_sec` under 120 (a failed probe counts as that). Otherwise go straight to the existing `keepEnded: "all"` result: missing chats show as "Session ended, click to resume".

## Commits

1. test+feat: `older-chats.ts` and `hideTabs`
2. test+feat: `PaneLayout` folds
3. feat: wire into boot, with e2e
4. fix: the restore wait
5. docs

## Tests

Unit: age boundary, no record, woken, bad date, shell/codex/running; `hideTabs` with collapse, nesting, all hidden, active moved. PaneLayout: no terminal for a folded tab, the button, unfold, all-old state, persisted tree keeps everything, drag index with folded tabs in between, wakes unfold. e2e against the stand-in daemons: no socket and no transcript request for old chats; open one from the list; missing chat with an old daemon gives no overlay, with a fresh one it does.
