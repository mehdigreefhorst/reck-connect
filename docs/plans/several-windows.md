# Plan: several Reck Connect windows

Issue #332. Decided in three rounds on the [decision page](https://claude.ai/artifact/UCBjjLyeWYWBNxqQohBN9N) (source: `docs/decision-pages/multi-window-332.json`). Written 10 Dec 2026 against `origin/main` at eda5ea9. **Nothing is built until Mehdi says go on this plan.**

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

**One edge to confirm with the go.** "Nowhere, mark the tab" was answered for an orchestrator whose window is closed. When Reck has **only one window**, and it is on a project, the plan keeps today's behaviour: Show switches that window to Orchestrate. Otherwise "show me that chat", asked from the phone, would stop working for anyone using a single window.

## Where it stands today

| Thing | Today | Why it breaks with two windows |
|---|---|---|
| Window | One `mainWindow` in `satellite/main/main.ts`; its close quits the app; menus and progress events go to it | Everything that names it needs "which window?" |
| Saved layout | `saveLayout` reads all layouts, changes one, writes all, over two IPC calls; `savedLayouts` in `boot.ts` is read once at boot | Two windows overwrite each other's project; a window restores a stale layout and then saves it |
| Orchestrator channel | One WebSocket per app, carrying the view, the Mac bridge and chat reports | Two windows relay each report twice |
| Show | Every connected app selects that orchestrator and raises itself | Every window would switch |
| Terminal size | Last resize wins, one size per chat; every window focus re-sends its size | The other window's text breaks, and the size flaps |
| Opening a chat at another width | Types a Ctrl+L into the chat to force a redraw (`terminal-pane.ts`, `onHello`) | A second viewer types into a running chat |
| Terminal queries | Every attached terminal answers the program's queries (cursor position, colours) | The answers arrive twice and can land as typed text |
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
- `size-owners.ts`: which window sets a chat's size.
- `ipc.ts`: the typed, validated IPC for the above.

**Claiming.** Before a window shows a project or orchestrator it calls `windows:claim`. Main answers `granted`, or `elsewhere` after bringing the owner window forward. Main is single-threaded, so two windows cannot both win. A claim ends when the window claims something else, closes, crashes or reloads (a reload claims again).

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

`selectProject` and `selectOrchestrate` claim first and leave everything alone on `elsewhere`. A claim that is superseded by a newer click is dropped by the existing `SelectSequence`. If loading fails after a grant, the window claims its previous content back.

**The Orchestrate button** in a window: the orchestrator this window last showed, if free; else the first free visible one; else jump to the most recently used orchestrator window.

**Moving out.** Right-click "Open in new window" on what the current window itself shows moves it: the new window gets it, and the old one takes the first free project by the New Window rule. For content another window has, it jumps.

### 2. What every window may do, and what only one may

| Job | Who |
|---|---|
| Poll daemons, show chats, receive the orchestrator view | every window |
| Mac bridge and chat-report relay | the lead only |
| Push station projects to the Mac daemon | the lead only |
| Sync an orchestrator's panel list and strip | the window showing it; for the rest, the lead |
| Tell the daemon which orchestrator is in front | the window that gets focus while on Orchestrate |

Why this needs no daemon change: a channel that announces an empty machine name is already accepted, gets the view, and is never asked to bridge (`peer.go`). So non-lead windows announce `""`. When the lead closes, main names the next one; it announces the machine and starts relaying. Non-lead relays read and discard, so they start from the right place.
Known ceiling: a report that arrives in the two seconds around a lead closing can be missed. Moving the relay into main would fix it, if it ever matters.

`/orchestrator/front` keeps meaning the orchestrator last clicked, which the day review reads. The glasses no longer use it.

### 3. Layouts and settings

- New IPC `layout:save(projectId, tree)`: main reads, changes and writes in one synchronous step. The other whole-map settings (project names, launch flags per project) get the same treatment.
- `selectProject` reads that project's layout fresh after its claim, never the boot-time copy.
- Theme, project names and order are shared: main tells the other windows when one changes. Zoom already works that way.
- Sidebar collapsed or not, the Orchestrate format, split position and selected orchestrator become per window. Sidebar width stays shared.

### 4. One chat live in two windows

A window is a **viewer** of a chat while the chat's tab is visible in it (a tab behind another does not count). Popped-out panes are viewers too. For each chat, main holds the **owner**: the viewer clicked last.

- One viewer: it owns the size; everything is as today.
- Two viewers: the owner fits the terminal to its window. The follower takes the owner's columns and rows and draws the same text, with a smaller font if it must, down to 8 px, after which it scrolls sideways.
- A click in the pane, or on the label, makes that window the owner. Focus alone, hovering and typing do not.
- The owner closes, hides or pops the tab: the most recently clicked remaining viewer takes over.

The follower's label reads "Sized for <window name>. Click to fit this window".

In `client-core/src/terminal/terminal-pane.ts` every path that fits or sends a size (`onHello`, `refit`, `onResize`, the renderer swap, the font change) goes through one method that asks an optional `geometry` prop. Without the prop nothing changes, so the phone app is untouched. A follower sends no size and no Ctrl+L. Only the owner answers the terminal's queries; typed, pasted and dropped input goes through from either window.

### 5. Show, marks and the keyboard

- A Show acts only in the window whose claim is that orchestrator: it selects the chat's tab and brings the window forward. If another Reck window has the keyboard, it comes forward without taking it (`showInactive`, `moveTop`). If Reck is in the background, it behaves as today.
- No window shows it: every window marks the orchestrator's tab and the sidebar's Orchestrate button with a dot. Opening that orchestrator shows the chat and clears the mark. Marks are not kept across a restart.
- **The mouse between windows.** When the pointer rests on a pane of another Reck window, main focuses that window, only if: a Reck window has focus, hover-to-focus is on, no button is held, and no dialog or menu is open. The existing "after a blur, leave the pane first" rule is skipped for a focus that came this way.

**To find out on the Mac first:** whether macOS delivers pointer events to the Reck window that lacks focus. Polling the cursor against window frames is no substitute: it cannot see that Chrome lies on top, and would pull Reck over Chrome. If the events don't come, this part goes back to Mehdi instead of shipping a guess.

### 6. Opening, closing, restoring

- **Dock:** `app.dock.setMenu` with New Window. **Right-click:** "Open in new window" in the project menu (`rail.ts`) and the orchestrator tab menu (`tab-menu.ts`).
- **Name:** `document.title` follows the content, so macOS shows it in the Dock, the Window menu and Mission Control.
- **Menus:** File items go to the focused Reck window, else the last used one. Progress and dictation events go to the window that asked.
- **Closing:** not the last window: it goes, with no quit question, and leaves the saved list. Its popped-out panes stay open. The last window: exactly today's path.
- **Restoring:** main saves id, content, bounds, full screen and sidebar state on every change (debounced), under a new allowlisted key `windows`. On quit the list is frozen first, so windows closing one by one don't erase it. At start each saved window opens in place. A screen that is gone: the window moves to one that is there. A project that is gone: the New Window rule. Damaged data: one standard window.
- macOS gives apps no way to put a window on a given Space, so after a restart windows return to their screen and position, not to their Space.

## Build order

Five phases, one issue and PR each, test first. They stack on `feat/multi-window` and reach the Mac **together**: after phase 1 alone, a chat seen twice would break.

| # | Phase | Done when |
|---|---|---|
| 1 | Window registry, claims, opening, closing, names, safe layout saving, one lead | Two windows on two projects; picking the other's project jumps; closing one leaves the other; both layouts survive |
| 2 | An orchestrator per window, Show, marks, no keyboard stealing | Two orchestrators in two windows; a Show moves only the right one; a closed one gets a mark |
| 3 | One chat live twice | Both windows readable at different widths; a click switches; no stray input reaches the chat |
| 4 | Remembering windows | Quit and start: same windows, same places |
| 5 | Typing follows the mouse between windows | Needs the Mac check above |

## Tests

- **Unit (vitest):** claims (granted, elsewhere, two at once, close, crash, reload), the New Window rule (all open, archived, empty list), lead hand-over, size owners (click, hide, close, popout), saved-window validation (damaged, missing screen, deleted project, duplicate claims), frozen list on quit, Show and mark rules with one, two and no matching windows, atomic layout saving.
- **Terminal (vitest):** a follower never sends a size, a Ctrl+L or a query answer; without the prop, behaviour is unchanged.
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
| A bad saved list keeps Reck from starting | Validated, with one standard window as the fallback |

## Not in this plan

A typed window name, shortcuts, project-only windows without a sidebar, sharing windows between Macs, and the same project in two windows.

Installing the new build on the Mac is asked separately when it is ready.
