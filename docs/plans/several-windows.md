# Plan: several Reck Connect windows

Issue #332. Decided in three rounds on the [decision page](https://claude.ai/artifact/UCBjjLyeWYWBNxqQohBN9N) (source: `docs/decision-pages/multi-window-332.json`). Written 10 Dec 2026 against `origin/main` at eda5ea9, then revised after an independent review the same day (see the end). **Nothing is built until Mehdi says go on this plan.**

**In one line:** the Mac app can open more whole windows, each on its own project or orchestrator. They come back after a restart. The change is in the Mac app only: no daemon change, no daemon restart.

## What was decided

| Question | Decision |
|---|---|
| What a window is | A whole Reck window, with its own sidebar state. Typical use: two screens, one window each |
| Orchestrators | Each window can show its own. Every window keeps all orchestrator tabs; clicking one that another window shows jumps there |
| Same project twice | No: picking a project another window has open jumps to that window |
| Same chat twice | Live in both. The text wraps for the window clicked last; the other shows a small label saying why, and a click on it fits the chat to that window |
| "Show" from an orchestrator | Beside that orchestrator, as today. If no window shows that orchestrator: nowhere, its tab gets a mark and Mehdi opens it himself |
| Keyboard | Typing follows the mouse, also between Reck windows. A show never takes the keyboard from another Reck window |
| Opening | Dock menu "New Window", and right-click on a project or orchestrator tab. No shortcut |
| What New Window shows | The first project no window has open; with none left, the project list with nothing selected |
| Closing | Takes only that window away; closing the last one quits, as today |
| After a restart | All windows return to their place, on this Mac only. Part of the first version |
| Name | Follows what the window shows |

**One edge to confirm with the go.** "Nowhere, mark the tab" was answered for an orchestrator whose window is closed. When Reck has **only one window**, and it is on a project, the plan keeps today's behaviour: Show switches that window to Orchestrate. The same when it is on another orchestrator: it switches tabs. Otherwise "show me that chat", asked from the phone, would stop working whenever Reck has a single window.

## Where it stands today

| Thing | Today | Why it breaks with two windows |
|---|---|---|
| Window | One `mainWindow` in `satellite/main/main.ts`; its close quits the app; menus and progress events go to it | Everything that names it needs "which window?" |
| Saved layout | `saveLayout` reads all layouts, changes one, writes all, over two IPC calls; `savedLayouts` in `boot.ts` is read once at boot | Two windows overwrite each other's project; a window restores a stale layout and then saves it |
| Orchestrator channel | One WebSocket per app, carrying the view, the Mac bridge and chat reports | Two windows relay each report twice |
| Show | Every connected app selects that orchestrator and raises itself | Every window would switch |
| Terminal size | Last resize wins, one size per chat; every window focus re-sends its size | The other window's text breaks, and the size flaps |
| Opening a chat at another width | Types a Ctrl+L into the chat to force a redraw (`terminal-pane.ts`, `onHello`) | A second viewer types into a running chat |
| Terminal queries | Every attached terminal, hidden tabs included, answers the program's queries (cursor position, colours) | The answers arrive twice and can land as typed text |
| Start | First project in the list, standard size | Nothing is remembered |

## How it will work

Main keeps the truth about windows; each window is the existing page, loaded with `?window=<id>`.

```mermaid
flowchart TB
  M["Main process: window registry"] --> A["Window A: Orchestrate"]
  M --> B["Window B: a project"]
  M --> S["Saved windows and layouts"]
  A -->|claims an orchestrator| M
  B -->|claims a project| M
```

### 1. The window registry (`satellite/main/windows/`)

Small modules, pure where possible, so they test without Electron:

- `registry.ts`: for each window its id, what it shows (`project`, `orchestrator` or `none`), and the order windows were last used. Also says which window is the **lead**: the oldest open one.
- `window-state.ts`: validates, saves and restores the list.
- `size-owners.ts`: which window sets a chat's size, and which terminal answers its queries.

The IPC is typed, and checks its input and its sender.

**Claiming.** Before a window shows a project or orchestrator it calls `windows:claim`. Main answers `granted`, or `elsewhere` after bringing the owner window forward. Main is single-threaded, so two windows cannot both win. Claims belong to the window id and end only when the window claims something else or closes. A reload or crash keeps them: a daemon restart reloads every window at once, and freeing claims then would scramble who shows what.

```mermaid
sequenceDiagram
  participant B as Window B
  participant M as Main
  participant A as Window A
  B->>M: claim project X
  alt free
    M-->>B: granted
  else A shows X
    M->>A: focus
    M-->>B: elsewhere
  end
```

**Stale clicks.** `SelectSequence` only drops the window's own work; it does not undo a claim main already granted. So `selectProject` takes its sequence number before it claims, and when a granted claim turns out stale or its load fails, the window tells main what it actually shows. As the safety net, main refuses `layout:save` from a window that does not hold that project.

**One gate for orchestrators.** The selected orchestrator changes in four places today: the Orchestrate button, a tab click (which changes the tree first), a Show, and a silent fallback when the selected one is hidden, closed or deleted. All go through one `changeSelected(id)` in the controller that claims before the tree changes. The fallback is the first free visible orchestrator, else the New Window rule.

**The Orchestrate button:** the orchestrator this window last showed, if free; else the first free visible one; else jump to the most recently used orchestrator window.

**Moving out.** Right-click "Open in new window" on what the current window itself shows moves it, as one step in main: the new window holds the claim, and the old one takes the first free project by the New Window rule. For content another window has, it jumps.

### 2. What every window may do, and what only one may

| Job | Who |
|---|---|
| Poll daemons, show chats, receive the orchestrator view | every window |
| Push station projects to the Mac daemon | every window, as now. Each window learns from its own push that the Mac daemon is ready, and the push is skipped when nothing changed |
| Mac bridge and chat-report relay | the lead only |
| Turn a Show into an action | the lead hears it, main routes it |
| Sync an orchestrator's panel list and strip | the window showing it |
| Remount the project disk | main, with one guard and one cooldown for all windows |
| Tell the daemon which orchestrator is in front | a window on Orchestrate, when it is clicked |

Why this needs no daemon change: a channel that announces an empty machine name is already accepted, gets the view, and is never asked to bridge (`peer.go`). So non-lead windows announce `""`, while still knowing the real name themselves, which Show needs for chats on the Mac. When the lead closes, main names the next one; it announces the machine and starts relaying. Non-lead relays read and discard, so they start from the right place.
Known ceiling: a report that arrives in the two seconds around a lead closing can be missed. Moving the relay into main would fix it, if it ever matters.

`/orchestrator/front` keeps meaning the orchestrator last clicked, which the day review reads. Focus alone doesn't count: with typing following the mouse, moving the pointer would otherwise change the day review. The glasses no longer use this route.

**Messages that go to "the main window" today** get a proper address:

| Message | Goes to |
|---|---|
| `mount:status`, `pane:popout-closed`, token or settings changes | every window |
| `key:escape` | that same window |
| folder and save dialogs, `window:raise`, copy, clone and dictation progress | the window that asked |
| File menu items | the focused Reck window, else the last used |

A second window that pops out an already popped-out chat focuses that popout and shows the placeholder too.

### 3. Layouts and settings

- **`settings.json` is written safely first:** to a temporary file, then renamed. Today it is overwritten in place, and a half-written file reads as empty, so the next save would erase the station token, settings and every layout. Saving window positions would make that likelier.
- New IPC `layout:save(projectId, tree)`: main reads, changes and writes in one synchronous step, and checks the sender holds that project.
- `selectProject` reads that project's layout fresh after its claim, never the boot-time copy.
- Theme, project names and order are shared: main tells the other windows when one changes. Zoom already works that way.
- Sidebar collapsed or not, the Orchestrate format, split position and selected orchestrator become per window. Sidebar width stays shared.

### 4. One chat live in two windows

Three roles, kept in main per chat. Every terminal tells main when it is attached, shown or hidden.

| Role | Who | What it does |
|---|---|---|
| Viewer | a window or popout where the chat's tab is visible | shows the chat |
| Owner | the viewer whose pane, or label, was clicked last | sets the size |
| Answerer | the owner; with no viewer, the first attached terminal | answers the program's queries |

Hidden tabs have live terminals too, and today they are what answers when nothing is visible. Without the third role, a chat nobody is looking at would get no answer.

- **One viewer:** it is the owner, and all is as today.
- **Two viewers:** the owner fits the terminal to its window. The follower takes the owner's columns and rows and shrinks its font until both fit, down to 8 px; below that it scrolls, held at the bottom so Claude's input line stays in sight.
- **Becoming owner:** on releasing the mouse button in the pane, and only if nothing was dragged or selected, because a reflow halfway would lose the selection. Focus, hovering and typing do not count.
- **The owner goes away** (closed, hidden, popped out): the most recently clicked viewer left takes over.
- **The first click counts:** Reck windows get `acceptFirstMouse`, or the click that activates a window would be swallowed. Popouts too.

The follower's label reads "Sized for <window name>. Click to fit this window".

**How the size travels.** The daemon tells a terminal the size only when it connects. So the owner sends its size to main, main passes it to the followers, and only then does the owner resize the chat; otherwise new text would land on the followers' old grid. A terminal learns its role before it mounts, because connecting already fits it.

**In `client-core/src/terminal/terminal-pane.ts`** every path that fits or sends a size (`mount`, `onHello`, `refit`, `onResize`, the renderer swap, the font change) goes through one method that asks an optional `geometry` prop. Without the prop nothing changes, so the phone app is untouched. A follower sends no size and no Ctrl+L.

**Answers versus typing.** They leave xterm through the same `onData`, and some look alike (Shift+F3 and a cursor report), so filtering there would eat keys. Instead a terminal that is not the answerer swallows the *questions*, with parser handlers for the device, cursor, mode and colour queries, the way `installOscFilter` already works. Nobody answers questions that come from a replay.

### 5. Show, marks and the keyboard

- The lead passes each new Show to main. Main sends it to the window that holds that orchestrator, or stores a mark and tells every window. Deciding it in one place keeps a Show from landing in two windows or none.
- The window that gets it selects the chat's tab and comes forward. If another Reck window has the keyboard, it does so without taking it (`showInactive`, `moveTop`). If Reck is in the background, it behaves as today.
- A mark is a dot on the orchestrator's tab and on the sidebar's Orchestrate button, also in a window opened later. Opening that orchestrator shows the chat and clears it. Marks are not kept across a restart.
- **The mouse between windows.** When the pointer rests on a pane of another Reck window, main focuses that window, only if: a Reck window has focus, hover-to-focus is on, no button is held, and no dialog or menu is open. This needs its own path: today's hover code refuses as soon as its window has no focus. On a Mac, focusing a window also raises it, so a Reck window lying under another Reck window comes up when the pointer reaches its visible part.

**To find out on the Mac before phase 1:** whether macOS delivers pointer events to the Reck window that lacks focus. Polling the cursor against window frames is no substitute: it cannot see that Chrome lies on top, and would pull Reck over Chrome. If the events don't come, this part goes back to Mehdi instead of shipping a guess.

### 6. Opening, closing, restoring

- **Dock:** `app.dock.setMenu` with New Window. **Right-click:** "Open in new window" in the project menu (`rail.ts`) and the orchestrator tab menu (`tab-menu.ts`).
- **Name:** `document.title` follows the content, so macOS shows it in the Dock, the Window menu and Mission Control.
- **Closing:** not the last window: it goes, with no quit question, and leaves the saved list. Its popped-out panes stay open. The last window: exactly today's path.
- **Restoring:** main saves id, content, bounds, full screen and sidebar state on every change (debounced), under a new key `windows` that only main can write. Once quitting is confirmed the list is frozen, so windows closing one by one don't erase it; a cancelled quit freezes nothing. At start each saved window opens in place. A screen that is gone: the window moves to one that is there. A project that is gone: the New Window rule. Damaged data: one standard window.
- macOS gives apps no way to put a window on a given Space, so after a restart windows return to their screen and position, not to their Space.

## Build order

Five phases, one issue and PR each, test first. Before phase 1, a throwaway test build on the Mac answers two questions: do pointer events reach an unfocused Reck window, and does the first click count. Mehdi is asked before anything is put on the Mac.

The phases stack on `feat/multi-window` and reach the Mac **together**: after phase 1 alone, a chat seen twice would break.

| # | Phase | Done when |
|---|---|---|
| 1 | Safe settings file, window registry, claims (projects and orchestrators), message addresses, opening, closing, names, one lead, one disk remount | Two windows on two projects, or two orchestrators; picking what the other has jumps; closing one leaves the other; both layouts survive |
| 2 | Show, marks, no keyboard stealing, which orchestrator is in front | A Show moves only the right window; a closed one gets a mark; nothing moves the keyboard |
| 3 | One chat live twice | Both windows readable at different widths; a click switches; no stray input reaches the chat |
| 4 | Remembering windows | Quit and start: same windows, same places |
| 5 | Typing follows the mouse between windows | Needs the Mac check above |

## Tests

- **Unit (vitest):** claims (granted, elsewhere, two at once, close, reload, stale clicks, a hidden or deleted orchestrator), a refused layout save, the New Window rule (all open, archived, empty list), lead hand-over, size owners (click, drag, hide, close, popout, no viewer at all), saved-window validation (damaged, missing screen, deleted project, duplicate claims), frozen list on quit and not on a cancelled quit, Show and mark rules with one, two and no matching windows, a settings file that is cut off while being written.
- **Terminal (vitest):** a follower never sends a size or a Ctrl+L; exactly one terminal answers a query, and no key is lost; without the prop, behaviour is unchanged.
- **Electron e2e (Playwright):** two windows, jump, close one, close last, restart and restore. On the station only if memory allows; otherwise on the Mac.
- **On the Mac, by Mehdi:** two screens, unplugging one, the Dock menu, how the width change feels, the mouse between windows, Show while typing in the other window.

Docs updated with the code: `docs/concepts/orchestrator.md`, `docs/concepts/behaviors.md`, `docs/reference/file-map.md`.

## Risks

| Risk | Answer |
|---|---|
| `boot.ts` (4,000 lines) holds one window's state | Each window is its own page with its own `boot.ts`, so that state stays per window. New logic goes into new modules |
| Mid-size phones or a second Mac also resize a chat | Unchanged: they are outside this Mac's registry, and the last resize wins as today |
| Two windows double the polling and terminal connections | Small at two or three windows; no limit planned |
| Memory: each window is another Chromium page | On the Mac, not the station |
| Settings file damaged while saving | Written to a temporary file and renamed, in phase 1 |
| A bad saved list keeps Reck from starting | Validated, with one standard window as the fallback |

## Not in this plan

A typed window name, shortcuts, project-only windows without a sidebar, sharing windows between Macs, and the same project in two windows.

Installing the new build on the Mac is asked separately when it is ready.

## What the review changed

An independent reviewer read the plan against the code and confirmed that no daemon change is needed. It found four blockers, all worked in above:

1. Only the lead pushing projects would have switched off "Local" in every other window.
2. With only visible owners answering queries, a chat nobody looks at would have had no one to answer.
3. A claim granted to an outdated click would have stayed with the wrong window, and could have overwritten a layout.
4. A click on an orchestrator's tab would have bypassed claiming.

Also from the review: the settings-file fix, the message addresses, the single disk remount, the drag and first-click rules, and the Mac check moved to the front.
