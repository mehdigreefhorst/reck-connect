import type { MakeTerminalShare } from "../terminal-share";
import type { TreeNode, SplitNode, LeafNode, NavDir, Tab } from "../layout/split-tree";
import { allLeaves, allTabs, findLeaf, findTab, focusNav, setRatio } from "../layout/split-tree";
import { hideTabs, settleActiveTabs } from "../layout/older-chats";
import { olderChatsButton, olderChatsList, type OlderChatsDeps } from "./older-chats-menu";
import { TerminalPane } from "@client-core/terminal/terminal-pane";
import type { PasteUploadResult } from "@client-core/terminal/terminal-pane";
import type { PaneWSCloseInfo } from "@client-core/api/ws";
import type { PaneArtifact, PaneUsage, Stoplight } from "@proto/proto";
import type { HostRef } from "../host";
import {
  iconClose,
  iconSplitDown,
  iconSplitRight,
  iconDetach,
  iconHistory,
  iconMic,
  iconSleep,
  iconNewConversation,
  iconKeepAwake,
  iconSummaries,
} from "./icons";
import {
  ensureHistoryButton,
  ensureKeepAwakeButton,
  ensureSummariesButton,
  setKeepAwakeButtonActive,
} from "./paneControls";
import type { PaneSleepInfo } from "../layout/pane-sleep";
import { ensureDictationFab } from "../transcription/micOverlay";
import { installVoiceErrorHint } from "../transcription/voiceErrorHint";
import { computeReorder } from "./reorder";
import { syncArtifactStrip, type StripArtifact } from "./artifact-strip";
import { syncContinueOffer } from "./continue-offer";
import { zoomedTerminalFontSize } from "./content-zoom";
import { HoverFocusController } from "./hover-focus-controller";
import { ORCHESTRATOR_NAME_MAX_CHARS } from "../orchestrate/names";

export interface PaneLayoutCallbacks {
  root: HTMLElement;
  /**
   * Resolve the pane WebSocket URL for `paneId` on `host`. Hybrid mode
   * (rev 3.1, phase 10): each tab's `host` determines which daemon the
   * WS connects to, so boot routes through `apiForHost(host).wsUrl(...)`.
   */
  buildWsUrl: (paneId: string, host: HostRef) => string;
  /**
   * Resolves the Sec-WebSocket-Protocol entries for new pane terminals
   * on `host`. Returns `[]` when auth is disabled (local daemon mode) —
   * a no-op for the WS constructor. Host-aware in phase 10 so station
   * and local clients use their own bearer tokens.
   */
  buildWsSubprotocols: (host: HostRef) => string[];
  onActiveLeafChange: (leafId: string | null) => void;
  /**
   * Fires once per newly-constructed pane terminal, right after its
   * `TerminalPane` is built. Used to install the xterm path linkifier so
   * file paths in scrollback become Cmd+clickable. Optional — consumers
   * that don't need per-pane setup omit it; existing callers are
   * unaffected.
   */
  onPaneCreated?: (paneId: string, pane: TerminalPane) => void;
  onStoplightChange: (paneId: string, s: Stoplight) => void;
  onExit: (paneId: string) => void;
  /**
   * Issue #176: the user clicked an ended tab's placeholder. The host
   * should resume the tab's session and rebind the tab to the new pane.
   */
  onResumeEndedTab?: (tabId: string) => void;
  onTreeChange: (tree: TreeNode | null) => void;
  /**
   * Fires when a pane WebSocket receives a close frame. Lets the
   * renderer distinguish auth failure (1008) from peer shutdown (1001)
   * from generic network drop — callers can route e.g. 1008 into the
   * token-prompt dialog. Optional: omitted by tests that don't care.
   */
  onPaneConnClose?: (paneId: string, info: PaneWSCloseInfo) => void;
  // Resolves current stoplight for a pane so the tab bar can render a
  // per-tab status dot. Return "gray" if unknown.
  getStoplight: (paneId: string) => Stoplight;
  // Resolves the latest usage glance for a pane so the tab bar can render
  // a minimal "ctx 43% · 5h 61%" badge on Claude tabs. Returns undefined
  // when unknown (no sample yet, non-Claude pane, or telemetry disabled).
  // Optional so tests / non-Satellite consumers can omit it.
  getUsage?: (paneId: string) => PaneUsage | undefined;
  // User events
  onSwitchTab: (leafId: string, tabId: string) => void;
  onCloseTab: (leafId: string, tabId: string) => void;
  onNewTab: (leafId: string) => void;
  onSplitRight: (leafId: string) => void;
  onSplitDown: (leafId: string) => void;
  /**
   * Drag-tab-onto-split-button gesture . Fires when the
   * user drops a tab onto the split-right or split-down icon button on
   * any leaf's tab-bar. The renderer is responsible for: (a) creating
   * a new split off `targetLeafId` in `dir`, (b) moving the dragged
   * tab into the new sibling leaf, (c) persisting the layout. No
   * pane-kind picker is shown — the existing tab moves; nothing is
   * spawned. Click (no drag) on the same button still routes through
   * `onSplitRight` / `onSplitDown` and shows the picker as before.
   * Optional so tests / non-Satellite consumers can omit it; when
   * absent, split-button drop is a no-op (the button still accepts
   * clicks).
   */
  onSplitWithTab?: (
    targetLeafId: string,
    draggedLeafId: string,
    draggedTabId: string,
    dir: "vertical" | "horizontal",
  ) => void;
  onCloseLeaf: (leafId: string) => void;
  onRenameTab: (tabId: string, newTitle: string) => void;
  onReorderTab: (leafId: string, tabId: string, newIndex: number) => void;
  /** Move a tab between two different leaves. Inserts at `targetIndex`
   * in the destination leaf. The renderer guarantees `sourceLeafId !==
   * targetLeafId`; same-leaf drags use `onReorderTab`. */
  onMoveTab: (sourceLeafId: string, tabId: string, targetLeafId: string, targetIndex: number) => void;
  /**
   * Optional hover-to-focus controller . When provided, the
   * pane layout attaches `mouseenter` / `mouseleave` on every leaf and
   * routes focus requests through the controller's gate logic.
   * Omitted in tests that don't care, and in a legacy path where the
   * pref is off (construct + attach an always-disabled controller and
   * the request path short-circuits on gate 1 instead — pick whichever
   * the caller prefers).
   */
  hoverFocus?: HoverFocusController;
  /**
   * True iff the renderer is inside `selectProject`'s cold-daemon retry
   * window . When set, every layout-mutating gesture inside this
   * component bails: splitter drag, tab drag/drop reorder, tab drag/drop
   * move between leaves, tab click switch. Pane-creation bails at the
   * boot.ts callback layer, not here. Optional so test callers and
   * non-Satellite consumers can omit it and get the Older always-
   * mutable behaviour.
   */
  isRestoring?: () => boolean;
  /**
   * Upload a pasted image blob to the daemon for `paneId` on `host`
   * .
   *
   * Phase 1: returns `{ kind: "path", path }` — the renderer types the
   * absolute path into the PTY.
   * Phase 2: returns `{ kind: "chip" }` — the daemon already wrote
   * 0x16 (Ctrl+V) into the pane PTY after the sidecar wrote the
   * pasteboard. Renderer types nothing; Claude Code creates the
   * [Image #N] chip from the pasteboard.
   *
   * Optional — when omitted, pasted images silently drop (Older
   * behaviour, same as the legacy PWA consumer). Host-aware so local
   * and station panes route through their own bearer token.
   */
  onPasteUpload?: (
    paneId: string,
    host: HostRef,
    blob: Blob,
    mime: string,
    filename?: string,
  ) => Promise<PasteUploadResult>;
  /** Optional paste-upload error hook; relayed to the TerminalPane. */
  onPasteUploadError?: (paneId: string, err: unknown, mime: string) => void;
  /**
   * Current drop prompt template (thunk so freshly-created panes pick up
   * a Preferences edit without a reload). Relayed to TerminalPane as
   * `dropPromptTemplate`; when undefined a drop types the raw path.
   */
  dropPromptTemplate?: () => string | undefined;
  /**
   * Gate a dropped file against the user's allow-list + size cap. Relayed
   * to TerminalPane as `validateDroppedFile`.
   */
  validateDroppedFile?: (file: {
    name: string;
    size: number;
    type: string;
  }) => { ok: true } | { ok: false; reason: "type" | "size" };
  /** Surface a rejected drop (e.g. a toast). Relayed as `onDropRejected`. */
  onDropRejected?: (info: {
    name: string;
    reason: "type" | "size";
    ext: string;
    sizeBytes: number;
  }) => void;
  /**
   * Detach `paneId` to its own popout window . Called by the
   * per-pane "Detach" button and the ⌘⇧O shortcut. The callback is
   * responsible for opening the actual BrowserWindow (via
   * `reckAPI.windows.detachPane`) and then calling `markDetached(paneId)`
   * on this layout so the slot flips to a placeholder. Optional — tests
   * and non-Satellite consumers omit it; when omitted, the Detach button
   * isn't rendered.
   */
  onDetachPane?: (paneId: string, leafId: string) => void;
  /**
   * Reattach `paneId` from its popout . Called by the
   * placeholder slot's tappable surface. Forwards to
   * `reckAPI.windows.reattachPane`, which closes the popout and triggers
   * the popout-closed handler in boot.ts → `handlePopoutClosed(paneId)`
   * here. Optional for the same reason as `onDetachPane`.
   */
  onReattachPane?: (paneId: string) => void;
  /**
   * Open the transcript "History" overlay for `paneId` (#51). Rendered
   * only for Claude panes — shell/codex panes have no session
   * transcript. Optional for the same reason as `onDetachPane`.
   */
  onHistoryPane?: (paneId: string, leafId: string) => void;
  /**
   * Toggle voice dictation for a Claude pane (issue #67). When present, a
   * mic button is mounted in the pane's control stack. Optional — omitted
   * when the dictation feature isn't wired.
   */
  onDictationToggle?: (paneId: string, leafId: string) => void;
  /**
   * Hibernation state for a pane: whether the daemon has put it to sleep
   * (tab gets a sleep icon and a dimmer name) and whether the user marked
   * it keep-awake. Undefined when unknown. Optional — omitted by tests and
   * consumers that don't surface hibernation.
   */
  getPaneSleep?: (paneId: string) => PaneSleepInfo | undefined;
  /**
   * "orchestrate" while the Orchestrate view is shown: its tab strip
   * mixes chats of several projects in activity order, so tabs carry a
   * project tag, cannot be dragged, and the strip has no new-tab button.
   * Default "project".
   */
  tabBarMode?: () => "project" | "orchestrate";
  /** The pointer entered (true) or left (false) a tab strip. */
  onTabStripHover?: (hovering: boolean) => void;
  /** "New conversation" on a pinned orchestrator tab; `tabId` says which. */
  onResetOrchestrator?: (tabId: string) => void;
  /**
   * Right-click in the Orchestrate view's orchestrator tab bar: on a
   * pinned orchestrator tab (`tabId`), or on the bar's empty part (null).
   * (x, y) is the pointer, in window coordinates.
   */
  onOrchestratorContextMenu?: (tabId: string | null, x: number, y: number) => void;
  /**
   * This orchestrator asked to show a chat while no window showed it (#332).
   */
  isTabMarked?: (tabId: string) => boolean;
  /** Who sets the size of a chat live in several windows (#332). */
  terminalShare?: MakeTerminalShare;
  /**
   * A pinned orchestrator tab's name was edited in place (double-click).
   * `name` is trimmed and not empty. Without it the name cannot be edited.
   */
  onRenameOrchestratorTab?: (tabId: string, name: string) => void;
  /**
   * The user flipped a Claude pane's keep-awake toggle. When present, the
   * toggle is mounted in the pane's control stack. `next` is the value
   * the user wants.
   */
  onKeepAwakeToggle?: (paneId: string, next: boolean) => void;
  /**
   * The Claude artifacts a pane's chat published, newest first, for the
   * chip strip at the bottom of the pane. Optional: no strip without it.
   */
  getPaneArtifacts?: (paneId: string) => readonly StripArtifact[];
  /** The user clicked the cross on one of a pane's artifact chips. */
  onArtifactRemove?: (paneId: string, artifact: StripArtifact) => void;
  /**
   * Whether a resumed chat cut off mid-reply offers Continue
   * (`Pane.continue_offered`). Optional: no Continue banner without it.
   */
  getContinueOffered?: (paneId: string) => boolean;
  /**
   * The user answered a pane's Continue offer: "continue" sends the
   * continue prompt, "dismiss" drops it, "typed" means they typed into
   * the pane instead (the daemon drops the offer on that input itself).
   */
  onContinueAnswer?: (paneId: string, answer: "continue" | "dismiss" | "typed") => void;
  /**
   * The summaries corner button of a Claude tab — live, sleeping or
   * ended — was clicked. `anchor` is the pane's wrapper, where the panel
   * mounts. Optional: no button without it.
   */
  onSummariesToggle?: (tab: Tab, anchor: HTMLElement) => void;
}

/**
 * Per-tab DOM record. A tab is either backed by a live `TerminalPane`
 * (the normal case) or by a placeholder DOM (an earlier release — the pane has
 * been popped out into its own window). The discriminated union keeps
 * the show/hide and dispose paths honest about which branch they're in
 * so the placeholder can't accidentally call `term.refit()`.
 */
type TabRecord =
  | {
      kind: "terminal";
      tab: Tab;
      term: TerminalPane;
      wrapper: HTMLElement;
      // `wasAtBottom` is captured on the transition active→hidden (see
      // syncLeafView) and consumed on the transition hidden→active so we
      // can conditionally `scrollToBottom()` after `refit()`. Default true
      // for freshly-created records — a new tab has nothing to preserve,
      // and "start pinned" matches xterm's own default behaviour.
      wasAtBottom: boolean;
      // Rows the viewport sat above the live tail at hide-time
      // (`baseY - viewportY`). 0 when the pane was pinned. Used on
      // hidden→active to restore a partial-scroll position rather than
      // collapsing every non-tail viewport to the tail (an earlier release —
      // the boolean-only snapshot lost everything between "at tail" and
      // "scrolled up by N rows").
      viewportOffsetFromBottom: number;
      // Sentinel for "xterm-internal viewport state may be stale — a
      // refit is queued but hasn't run yet". Set to the rAF handle on
      // the hidden→active branch and cleared in the rAF callback. The
      // capture-gate in syncLeafView refuses to read xterm while this
      // is non-null: a churn race (show → hide before rAF fires) would
      // otherwise overwrite the previously-correct stored values with
      // numbers read from an un-refit terminal whose buffer has grown
      // during the prior hide window. Codex adversarial-review HIGH
      // (an earlier release round 2).
      pendingFrame: number | null;
    }
  | {
      kind: "placeholder";
      // Why there is no terminal: the pane is shown in a popout window
      // ("detached"), or its process is gone and the tab is waiting to be
      // resumed ("ended", issue #176).
      reason: PlaceholderReason;
      tab: Tab;
      wrapper: HTMLElement;
    };

type PlaceholderReason = "detached" | "ended";

interface LeafView {
  el: HTMLElement;
  tabBarEl: HTMLElement;
  termsEl: HTMLElement;
  terminals: Map<string, TabRecord>;
}

// formatPaneUsage renders the minimal tab badge string, e.g.
// "ctx 43% · 5h 61%". Returns "" when no usable value is present so the
// caller can skip the DOM node entirely. Exported for unit testing.
// Number.isFinite (not typeof === "number") guards against a NaN slipping
// in from a locally-constructed PaneUsage.
export function formatPaneUsage(u: PaneUsage | undefined): string {
  if (!u) return "";
  const parts: string[] = [];
  if (Number.isFinite(u.context_pct)) parts.push(`ctx ${Math.round(u.context_pct as number)}%`);
  if (Number.isFinite(u.five_hour_pct)) parts.push(`5h ${Math.round(u.five_hour_pct as number)}%`);
  return parts.join(" · ");
}

export class PaneLayout {
  // Shared across tab re-renders: tracks the last title mousedown by tabId
  // so a double-click gesture still fires rename even if setTree recreated the DOM between clicks.
  static lastTitleDownTabId: string | null = null;
  static lastTitleDownTs = 0;
  private static draggedTab: { leafId: string; tabId: string } | null = null;

  // The whole layout: what is edited and saved.
  private tree: TreeNode | null = null;
  // Tabs of older chats, not opened until the user asks (#368), and the
  // layout without them: what is drawn, focused and navigated.
  private folded: ReadonlySet<string> = new Set();
  private shown: TreeNode | null = null;
  private activeLeafId: string | null = null;
  private views = new Map<string, LeafView>();
  private resizeObserver?: ResizeObserver;
  private currentTheme: "light" | "dark" = "dark";
  // Content zoom factor. Terminals are canvases, so they can't inherit a CSS
  // font-size — each one is resized explicitly via xterm's fontSize, which
  // reflows the grid instead of scaling a bitmap. Held here so panes created
  // AFTER a zoom change start at the right size rather than at 1.
  private contentZoom = 1;
  // an earlier release: paneIds whose terminal lives in a popout window. The
  // syncLeafView path consults `isDetached` and renders a placeholder
  // wrapper instead of mounting a TerminalPane; drop handlers refuse
  // detached tabs as targets so the user can't drag content into a
  // pane that has no live terminal in this window.
  private detachedPanes = new Set<string>();

  constructor(private cb: PaneLayoutCallbacks) {
    this.cb.root.classList.add("pane-layout");
    if (typeof ResizeObserver !== "undefined") {
      this.resizeObserver = new ResizeObserver(() => this.layout());
      this.resizeObserver.observe(this.cb.root);
    }
  }

  /**
   * Replace the layout tree and repaint.
   *
   * `opts.persist` (default true) controls whether `onTreeChange` fires.
   * User-action paths (split / move / close / rename / reorder) take the
   * default — their setTree reflects a deliberate edit and must go to
   * disk. The reconcile path in `selectProject` passes `persist: false`
   * because the reconciled tree is a presentation projection of saved
   * intent + live daemon panes; letting it auto-save would overwrite
   * the canonical saved layout with whatever Pass 3 of reconcile
   * appended, and the user's splits would degrade irreversibly across
   * every daemon restart / app reload.
   *
   * `opts.folded` names the tabs not to open; omitted, it stays as it was.
   */
  setTree(
    tree: TreeNode | null,
    opts: { persist?: boolean; folded?: ReadonlySet<string> } = {},
  ) {
    // Cancel any pending hover-focus dwell: the leaf it was targeting
    // may be removed by this setTree call, and firing focusLeaf on a
    // stale id would stamp activeLeafId onto a now-nonexistent leaf.
    // See an earlier release 3b.
    //
    // Double optional chain: `?.` after `hoverFocus` guards the field
    // being undefined; `?.` after `cancelPending` guards a caller
    // passing a structurally-cast stub that predates the method (tests
    // or legacy callers casting `{ request, cancel, attach, detach }`
    // to `HoverFocusController`). Without the second `?.`, any such
    // stub would throw on the first setTree.
    this.cb.hoverFocus?.cancelPending?.();
    if (opts.folded) this.folded = opts.folded;
    this.tree = tree;
    this.syncShown();
    // Dispose views whose leaves are gone
    const keepLeafIds = new Set(allLeaves(this.shown).map((l) => l.id));
    for (const [leafId, view] of this.views) {
      if (!keepLeafIds.has(leafId)) {
        for (const record of view.terminals.values()) {
          if (record.kind === "terminal") record.term.dispose();
        }
        view.el.remove();
        this.views.delete(leafId);
      }
    }
    if (this.activeLeafId && !keepLeafIds.has(this.activeLeafId)) {
      this.activeLeafId = keepLeafIds.size > 0 ? [...keepLeafIds][0] : null;
      this.cb.onActiveLeafChange(this.activeLeafId);
    }
    this.render();
    if (opts.persist !== false) this.cb.onTreeChange(this.tree);
  }

  /** The whole layout, folded tabs included. Edit and save this one. */
  getTree(): TreeNode | null { return this.tree; }
  /** What is on screen. For reading only: it lacks the folded tabs. */
  getShownTree(): TreeNode | null { return this.shown; }

  /** Work out what to draw: a folded chat that has woken up is shown. */
  private syncShown(): void {
    const awake = this.foldedTabs().filter((t) => this.cb.getPaneSleep?.(t.paneId)?.hibernated === false);
    if (awake.length > 0) this.unfold(awake.map((t) => t.id));
    if (this.tree) this.tree = settleActiveTabs(this.tree, this.folded);
    this.shown = hideTabs(this.tree, this.folded);
  }

  private foldedTabs(): Tab[] {
    return allTabs(this.tree).filter((t) => this.folded.has(t.id));
  }

  private unfold(tabIds: string[]): void {
    this.folded = new Set([...this.folded].filter((id) => !tabIds.includes(id)));
  }

  private olderChats(): OlderChatsDeps {
    return {
      tabs: this.foldedTabs(),
      sleepOf: (paneId) => this.cb.getPaneSleep?.(paneId),
      onOpen: (tabId) => {
        const found = findTab(this.tree, tabId);
        if (!found || this.cb.isRestoring?.()) return;
        this.unfold([tabId]);
        this.cb.onSwitchTab(found.leaf.id, tabId);
      },
    };
  }
  getActiveLeafId(): string | null { return this.activeLeafId; }

  getActiveTabForLeaf(leafId: string): Tab | null {
    const l = findLeaf(this.shown, leafId);
    if (!l) return null;
    return l.tabs.find((t) => t.id === l.activeTabId) ?? l.tabs[0] ?? null;
  }

  // Resolve the active leaf's focused terminal record (term + wrapper +
  // tab), or null when the active tab isn't a terminal. The TTS subsystem
  // uses this to wrap the live xterm pane as a speak surface.
  getActiveTerminalRecord(): { term: TerminalPane; wrapper: HTMLElement; tab: Tab } | null {
    if (!this.activeLeafId) return null;
    const view = this.views.get(this.activeLeafId);
    if (!view) return null;
    const tab = this.getActiveTabForLeaf(this.activeLeafId);
    if (!tab) return null;
    const record = view.terminals.get(tab.id);
    if (!record || record.kind !== "terminal") return null;
    return { term: record.term, wrapper: record.wrapper, tab: record.tab };
  }

  // Resolve any pane's terminal record by pane id, active or not. The
  // transcript "History" overlay (#51) mounts into that pane's wrapper
  // regardless of which leaf currently has focus.
  getTerminalRecordByPane(
    paneId: string,
  ): { term: TerminalPane; wrapper: HTMLElement; tab: Tab } | null {
    for (const view of this.views.values()) {
      for (const record of view.terminals.values()) {
        if (record.kind === "terminal" && record.tab.paneId === paneId) {
          return { term: record.term, wrapper: record.wrapper, tab: record.tab };
        }
      }
    }
    return null;
  }

  focusLeaf(leafId: string) {
    // Defensive: hover-focus's dwell path can fire on a leaf that was
    // removed during setTree between request and apply. Early-return
    // avoids stamping activeLeafId onto a nonexistent leaf (which
    // would then fail silently in updateActiveClasses + leak the
    // stale id into the next onActiveLeafChange). Click paths always
    // hold a live leaf, so this adds one cheap lookup on the common
    // case. See an earlier release 3b.
    if (!findLeaf(this.shown, leafId)) return;
    this.activeLeafId = leafId;
    this.cb.onActiveLeafChange(leafId);
    const active = this.getActiveTabForLeaf(leafId);
    const view = this.views.get(leafId);
    if (view && active) {
      const record = view.terminals.get(active.id);
      // Placeholder records (an earlier release, detached pane) have no
      // terminal to focus. Skip silently — the popout window already
      // owns keyboard focus while detached.
      if (record?.kind === "terminal") record.term.focus();
    }
    this.updateActiveClasses();
  }

  navigate(dir: NavDir) {
    if (!this.shown || !this.activeLeafId) return;
    const next = focusNav(this.shown, this.activeLeafId, dir);
    if (next) this.focusLeaf(next);
  }

  resizeSplit(splitId: string, ratio: number) {
    if (!this.tree) return;
    this.setTree(setRatio(this.tree, splitId, ratio));
  }

  /** Re-render after external tree mutation (e.g., tab added / switched). */
  refresh() {
    this.syncShown();
    this.render();
  }

  setTheme(theme: "light" | "dark") {
    this.currentTheme = theme;
    for (const view of this.views.values()) {
      for (const record of view.terminals.values()) {
        if (record.kind === "terminal") record.term.setTheme(theme);
      }
    }
  }

  /**
   * True iff `paneId` has been popped out into its own window
   * . Consulted by syncLeafView (to render placeholder DOM
   * instead of mounting a TerminalPane) and by the tab-bar drop
   * handlers (to refuse drops on detached tabs — moving content into a
   * pane whose terminal lives in another window would silently lose
   * the action).
   */
  isDetached(paneId: string): boolean {
    return this.detachedPanes.has(paneId);
  }

  /**
   * Mark `paneId` as detached: dispose the existing TerminalPane (if
   * any), keep the tab in the split tree, and re-render so its slot
   * flips to the placeholder DOM. Called from boot.ts after a successful
   * `reckAPI.windows.detachPane(paneId)`. Idempotent — calling on an
   * already-detached pane is a no-op (the placeholder is already in
   * place).
   */
  markDetached(paneId: string): void {
    if (this.detachedPanes.has(paneId)) return;
    this.detachedPanes.add(paneId);
    // syncLeafView's create-loop sees the paneId in `detachedPanes`
    // and rebuilds the slot's wrapper as a placeholder. The tear-down
    // of the existing TerminalPane happens inside syncLeafView's
    // detached-ness reconciliation branch.
    this.refresh();
  }

  /**
   * Called by boot.ts when the popout window for `paneId` closed
   * (either via OS close button, ⌘W on the popout, or
   * `reckAPI.windows.reattachPane`). Drops the paneId from the
   * detached set and re-renders so the slot flips back to a live
   * TerminalPane. The new pane connects to the same daemon endpoint
   * and the daemon's 64KB ring buffer replays the recent scrollback,
   * so the user sees state continuous with what the popout showed.
   */
  handlePopoutClosed(paneId: string): void {
    if (!this.detachedPanes.has(paneId)) return;
    this.detachedPanes.delete(paneId);
    this.refresh();
  }

  private render() {
    if (!this.shown) {
      for (const [leafId, v] of this.views) {
        for (const record of v.terminals.values()) {
          if (record.kind === "terminal") record.term.dispose();
        }
        v.el.remove();
        this.views.delete(leafId);
      }
      this.cb.root.innerHTML = "";
      const empty = document.createElement("div");
      empty.className = "empty-state";
      const older = this.olderChats();
      const state = older.tabs.length > 0 ? "Nothing ran here in the last 24 hours." : "No panes in this project.";
      empty.innerHTML = `<span>${state}</span><span>Press <kbd>⌘T</kbd> or <kbd>⌘D</kbd> to create one.</span>`;
      if (older.tabs.length > 0) empty.appendChild(olderChatsList(older));
      this.cb.root.appendChild(empty);
      return;
    }
    // Remove any empty-state marker
    const emptyEl = this.cb.root.querySelector(".empty-state");
    if (emptyEl) emptyEl.remove();
    // Clear split handles (re-added during layout); keep leaf elements.
    for (const h of [...this.cb.root.querySelectorAll(".split-handle")]) h.remove();
    // Build/update leaf views
    for (const leaf of allLeaves(this.shown)) this.syncLeafView(leaf);
    // Position everything
    this.layout();
  }

  private layout() {
    if (!this.shown) return;
    for (const h of [...this.cb.root.querySelectorAll(".split-handle")]) h.remove();
    const rect = this.cb.root.getBoundingClientRect();
    // pane-layout has padding (8px); measure inside it
    const style = getComputedStyle(this.cb.root);
    const pad = parseFloat(style.paddingLeft) || 0;
    const w = rect.width - pad * 2;
    const h = rect.height - pad * 2;
    this.layoutNode(this.shown, pad, pad, w, h);
    this.updateActiveClasses();
  }

  private layoutNode(node: TreeNode, x: number, y: number, w: number, h: number) {
    if (node.kind === "leaf") { this.layoutLeaf(node, x, y, w, h); return; }
    this.layoutSplit(node, x, y, w, h);
  }

  private layoutLeaf(node: LeafNode, x: number, y: number, w: number, h: number) {
    const view = this.views.get(node.id);
    if (!view) return;
    Object.assign(view.el.style, {
      left: `${x}px`,
      top: `${y}px`,
      width: `${w}px`,
      height: `${h}px`,
    });
    view.el.setAttribute("data-leaf-id", node.id);
  }

  private layoutSplit(node: SplitNode, x: number, y: number, w: number, h: number) {
    if (node.dir === "vertical") {
      const leftW = Math.floor(w * node.ratio);
      this.layoutNode(node.a, x, y, leftW, h);
      this.layoutNode(node.b, x + leftW, y, w - leftW, h);
      this.addHandle("vertical", node.id, x + leftW, y, h);
    } else {
      const topH = Math.floor(h * node.ratio);
      this.layoutNode(node.a, x, y, w, topH);
      this.layoutNode(node.b, x, y + topH, w, h - topH);
      this.addHandle("horizontal", node.id, x, y + topH, w);
    }
  }

  private addHandle(orient: "vertical" | "horizontal", splitId: string, x: number, y: number, extent: number) {
    const handle = document.createElement("div");
    handle.className = "split-handle " + orient;
    if (orient === "vertical") {
      Object.assign(handle.style, { left: `${x}px`, top: `${y}px`, height: `${extent}px` });
    } else {
      Object.assign(handle.style, { left: `${x}px`, top: `${y}px`, width: `${extent}px` });
    }
    handle.onmousedown = (e) => this.startSplitDrag(e, handle, splitId, orient);
    this.cb.root.appendChild(handle);
  }

  private startSplitDrag(e: MouseEvent, handle: HTMLElement, splitId: string, orient: "vertical" | "horizontal") {
    // An earlier release: drop the drag if we're inside selectProject's retry window.
    // The ratio change would land in setTree → reconcile would silently
    // revert it on the post-retry repaint. CSS also disables pointer
    // events on .restoring-layout .split-handle as a belt-and-braces
    // visual signal; this is the runtime gate.
    if (this.cb.isRestoring?.()) return;
    e.preventDefault();
    handle.classList.add("dragging");
    const rect = this.cb.root.getBoundingClientRect();
    const pad = parseFloat(getComputedStyle(this.cb.root).paddingLeft) || 0;
    const onMove = (ev: MouseEvent) => {
      const ratio =
        orient === "vertical"
          ? (ev.clientX - rect.left - pad) / (rect.width - pad * 2)
          : (ev.clientY - rect.top - pad) / (rect.height - pad * 2);
      this.resizeSplit(splitId, ratio);
    };
    const onUp = () => {
      handle.classList.remove("dragging");
      window.removeEventListener("mousemove", onMove);
      window.removeEventListener("mouseup", onUp);
      requestAnimationFrame(() => this.refitAllActiveTerminals(false));
    };
    window.addEventListener("mousemove", onMove);
    window.addEventListener("mouseup", onUp);
  }

  private syncLeafView(leaf: LeafNode) {
    let view = this.views.get(leaf.id);
    if (!view) {
      const el = document.createElement("div");
      el.className = "pane-leaf";
      const tabBar = document.createElement("div");
      tabBar.className = "tab-bar";
      const terms = document.createElement("div");
      terms.className = "pane-terminals";
      el.appendChild(tabBar);
      el.appendChild(terms);
      el.addEventListener("mousedown", () => this.focusLeaf(leaf.id));
      // Hover-to-focus . The controller itself enforces the
      // pref gate, so wiring the listeners unconditionally is fine —
      // they're no-ops when the pref is off. The `apply` thunk is the
      // regular `focusLeaf` path so click-focus and hover-focus end up
      // in the same place. Listeners capture `leaf.id` at leaf-create
      // time; `pane-leaf` elements are recreated if a leaf is removed
      // and re-added, so no re-binding needed across setTree.
      if (this.cb.hoverFocus) {
        const ctrl = this.cb.hoverFocus;
        el.addEventListener("mouseenter", () => {
          ctrl.request(leaf.id, () => this.focusLeaf(leaf.id));
        });
        el.addEventListener("mouseleave", () => ctrl.cancel());
      }
      this.cb.root.appendChild(el);
      view = { el, tabBarEl: tabBar, termsEl: terms, terminals: new Map() };
      this.views.set(leaf.id, view);

      // Tab-bar-level drag handlers catch drops that miss the per-tab
      // listeners — e.g. the empty stretch after the last tab, or the +
      // button. These are attached once per leaf; per-tab drops call
      // stopPropagation() so they don't fire both. The bar still falls
      // back to appending at the end of its leaf.
      // Right-click on the empty part of the bar holding the pinned
      // orchestrator tabs (a tab's own right-click is handled per tab).
      tabBar.addEventListener("contextmenu", (e) => {
        if (!this.cb.onOrchestratorContextMenu || !this.orchestrateMode()) return;
        if ((e.target as HTMLElement).closest(".tab")) return;
        if (!tabBar.querySelector(".tab-pinned")) return;
        e.preventDefault();
        this.cb.onOrchestratorContextMenu(null, e.clientX, e.clientY);
      });
      tabBar.addEventListener("pointerenter", () => this.cb.onTabStripHover?.(true));
      tabBar.addEventListener("pointerleave", () => this.cb.onTabStripHover?.(false));
      tabBar.addEventListener("dragover", (e) => {
        const dragged = PaneLayout.draggedTab;
        if (!dragged || this.orchestrateMode()) return;
        // Ignore if the current leaf has no tabs (shouldn't happen —
        // empty leaves are collapsed), or if same-leaf and the only tab
        // in the leaf is the dragged one.
        const sameLeaf = dragged.leafId === leaf.id;
        const currentLeaf = findLeaf(this.tree, leaf.id);
        if (sameLeaf && currentLeaf && currentLeaf.tabs.length === 1) return;
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
      });
      tabBar.addEventListener("drop", (e) => {
        const dragged = PaneLayout.draggedTab;
        if (!dragged || this.orchestrateMode()) return;
        e.preventDefault();
        const currentLeaf = findLeaf(this.tree, leaf.id);
        if (!currentLeaf) return;
        // an earlier release: if the dragged tab itself is detached, refuse
        // the drop. Moving a detached tab between leaves would lose
        // track of which window owns its terminal.
        const draggedTab = currentLeaf.tabs.find((x) => x.id === dragged.tabId)
          ?? findLeaf(this.tree, dragged.leafId)?.tabs.find((x) => x.id === dragged.tabId);
        if (draggedTab && this.isDetached(draggedTab.paneId)) return;
        if (dragged.leafId === leaf.id) {
          // Same-leaf fallback drop → move to end of its own list.
          this.cb.onReorderTab(leaf.id, dragged.tabId, currentLeaf.tabs.length - 1);
        } else {
          // Cross-leaf fallback → append to end of target leaf.
          this.cb.onMoveTab(dragged.leafId, dragged.tabId, leaf.id, currentLeaf.tabs.length);
        }
      });
    }

    // Sync terminals: create for new tabs, dispose for removed ones.
    // an earlier release: a record's `kind` distinguishes a live TerminalPane
    // from a placeholder DOM (pane is detached). The dispose branch
    // also reconciles state when a tab's detached-ness changes between
    // syncs — e.g. handlePopoutClosed flips a placeholder back to a
    // live terminal and re-runs syncLeafView.
    const liveTabsById = new Map(leaf.tabs.map((t) => [t.id, t]));
    for (const [tabId, record] of view.terminals) {
      const liveTab = liveTabsById.get(tabId);
      if (!liveTab) {
        if (record.kind === "terminal") record.term.dispose();
        record.wrapper.remove();
        view.terminals.delete(tabId);
        continue;
      }
      // Tab still exists — but whether it should be a terminal or a
      // placeholder (and which placeholder) may have flipped: a popout
      // closed, or an ended tab was resumed. Drop the stale record so
      // the create loop below rebuilds it in the right kind.
      // The same goes for a tab that now names another pane: the
      // orchestrator's tab keeps its id across "New conversation", and a
      // terminal is bound to one pane on one host for its whole life.
      const want = this.placeholderReasonFor(liveTab);
      const have = record.kind === "placeholder" ? record.reason : null;
      const repointed =
        record.tab.paneId !== liveTab.paneId || record.tab.host !== liveTab.host;
      if (want !== have || repointed) {
        if (record.kind === "terminal") record.term.dispose();
        record.wrapper.remove();
        view.terminals.delete(tabId);
      }
    }
    for (const t of leaf.tabs) {
      if (view.terminals.has(t.id)) continue;
      const wrapper = document.createElement("div");
      wrapper.className = "pane-terminal";
      if (t.ended) {
        // Issue #176: the pane's process is gone. Building a
        // TerminalPane would open a WebSocket to a pane id the daemon no
        // longer knows; show a card that resumes the session instead.
        wrapper.classList.add("pane-ended-placeholder");
        const card = document.createElement("div");
        card.className = "pane-detached-card";
        const title = document.createElement("div");
        title.className = "pane-detached-title";
        title.textContent = "Session ended";
        const subtitle = document.createElement("div");
        subtitle.className = "pane-detached-subtitle";
        subtitle.textContent = "Click to resume this session, or close the tab.";
        card.appendChild(title);
        card.appendChild(subtitle);
        wrapper.appendChild(card);
        wrapper.addEventListener("click", (e) => {
          e.stopPropagation();
          this.cb.onResumeEndedTab?.(t.id);
        });
        this.mountSummariesButton(wrapper, t);
        view.termsEl.appendChild(wrapper);
        view.terminals.set(t.id, { kind: "placeholder", reason: "ended", tab: t, wrapper });
        continue;
      }
      if (this.detachedPanes.has(t.paneId)) {
        // an earlier release: render a placeholder DOM in lieu of a TerminalPane.
        // The placeholder is itself tappable — clicking anywhere on it
        // calls `onReattachPane`, which closes the popout window and
        // (via popout-closed → handlePopoutClosed) replaces this record
        // with a fresh TerminalPane that picks up where the popout
        // left off via the daemon's 64KB ring buffer replay.
        wrapper.classList.add("pane-detached-placeholder");
        wrapper.setAttribute("data-pane-id", t.paneId);
        const card = document.createElement("div");
        card.className = "pane-detached-card";
        const title = document.createElement("div");
        title.className = "pane-detached-title";
        title.textContent = "Detached";
        const subtitle = document.createElement("div");
        subtitle.className = "pane-detached-subtitle";
        subtitle.textContent =
          "Close the popout window to recall this pane, or click here.";
        card.appendChild(title);
        card.appendChild(subtitle);
        wrapper.appendChild(card);
        wrapper.addEventListener("click", (e) => {
          e.stopPropagation();
          this.cb.onReattachPane?.(t.paneId);
        });
        view.termsEl.appendChild(wrapper);
        view.terminals.set(t.id, { kind: "placeholder", reason: "detached", tab: t, wrapper });
        continue;
      }
      const term = new TerminalPane({
        wsUrl: this.cb.buildWsUrl(t.paneId, t.host),
        sizeShare: this.cb.terminalShare?.(`${t.host}|${t.paneId}`),
        // Thunk, not a static array: the bearer token can rotate
        // mid-session (1008 → user pastes a new token in the
        // update-token dialog). Re-resolving on every reconnect
        // means the next attempt automatically picks up the fresh
        // token without rebuilding existing pane terminals.
        // Host-aware so a station→local mixed layout routes each
        // tab's WS through its own daemon's client.
        wsSubprotocols: () => this.cb.buildWsSubprotocols(t.host),
        onStoplight: (s) => this.cb.onStoplightChange(t.paneId, s),
        onExit: (_c) => this.cb.onExit(t.paneId),
        onConnState: (_state, closeInfo) => {
          // Only close-driven transitions carry closeInfo. Forward to
          // the caller so boot.ts can route auth-failure close codes
          // (1008) into the token-prompt dialog, etc.
          if (closeInfo) this.cb.onPaneConnClose?.(t.paneId, closeInfo);
        },
        // Image-paste upload (phase 1). Thread through the
        // pane + host tuple so the callback can pick the right
        // daemon client. When the callback is undefined the
        // TerminalPane installs no paste handler and pasted images
        // drop as before.
        onPasteUpload: this.cb.onPasteUpload
          ? (blob, mime, filename) =>
              this.cb.onPasteUpload!(t.paneId, t.host, blob, mime, filename)
          : undefined,
        onPasteUploadError: this.cb.onPasteUploadError
          ? (err, mime) => this.cb.onPasteUploadError!(t.paneId, err, mime)
          : undefined,
        // Voice-dictation hint (Phase 0): only Claude panes run `/voice`,
        // so watch just those for its station-capture failure and, once,
        // toast the user. `installVoiceErrorHint` mounts into the pane
        // wrapper; the sink no-ops after it has fired.
        onDecodedOutput:
          t.kind === "claude"
            ? installVoiceErrorHint(wrapper).onOutput
            : undefined,
        dropPromptTemplate: this.cb.dropPromptTemplate?.(),
        validateDroppedFile: this.cb.validateDroppedFile,
        onDropRejected: this.cb.onDropRejected,
        theme: this.currentTheme,
      });
      wrapper.appendChild(term.container);
      view.termsEl.appendChild(wrapper);
      // A background tab must not create a WebGL context at all (#252):
      // say whether it is shown before mount() loads the renderer.
      term.setVisible(t.id === leaf.activeTabId);
      term.mount();
      // Install the xterm path linkifier on the freshly-mounted pane so
      // file paths in scrollback become Cmd+clickable (hover-driven — no
      // cost until the user hovers a line). Optional; a no-op when unset.
      this.cb.onPaneCreated?.(t.paneId, term);
      // History (clock) toggle for Claude panes lives in the pane's top-right
      // control stack (alongside search + TTS), not the tab bar. `wrapper` is
      // the same anchor boot.ts mounts search/TTS into, so they share one stack.
      if (this.cb.onHistoryPane && t.kind === "claude") {
        ensureHistoryButton(wrapper, {
          icon: iconHistory,
          onToggle: () => {
            this.focusLeaf(leaf.id);
            this.cb.onHistoryPane?.(t.paneId, leaf.id);
          },
        });
      }
      // Keep-awake toggle — Claude panes only, same control stack. Its
      // pressed state follows getPaneSleep and is synced on every tab-bar
      // render (see renderTabBar).
      if (this.cb.onKeepAwakeToggle && t.kind === "claude") {
        ensureKeepAwakeButton(wrapper, {
          icon: iconKeepAwake,
          onToggle: () => {
            const current = this.cb.getPaneSleep?.(t.paneId)?.keepAwake ?? false;
            this.cb.onKeepAwakeToggle?.(t.paneId, !current);
          },
        });
        setKeepAwakeButtonActive(wrapper, this.cb.getPaneSleep?.(t.paneId)?.keepAwake ?? false);
      }
      this.mountSummariesButton(wrapper, t);
      // Voice-dictation mic (issue #67) — Claude panes only: the floating
      // draggable button anchored to the pane's bottom-left (the chosen
      // design), not the top-right stack. Focuses the pane, then toggles
      // dictation there.
      if (this.cb.onDictationToggle && t.kind === "claude") {
        ensureDictationFab(wrapper, {
          icon: iconMic,
          onToggle: () => {
            this.focusLeaf(leaf.id);
            this.cb.onDictationToggle?.(t.paneId, leaf.id);
          },
        });
      }
      // A pane created while the app is already zoomed must match the rest,
      // not start at the default size and only catch up on the next ⌘+.
      if (this.contentZoom !== 1) {
        term.setFontSize(zoomedTerminalFontSize(this.contentZoom));
      }
      view.terminals.set(t.id, {
        kind: "terminal",
        tab: t,
        term,
        wrapper,
        wasAtBottom: true,
        viewportOffsetFromBottom: 0,
        pendingFrame: null,
      });
    }

    // Show active, hide others. Fix for #93: capture `wasAtBottom`
    // at hide-time so we know, on re-show, whether the pane was
    // live-tailing (snap to bottom after refit) or the user had
    // scrolled up to read history (leave scroll offset alone). The
    // symptom this addresses: PTY output streams into the xterm
    // buffer of a hidden pane, viewport stays pinned to the last
    // visible row, and `refit()` alone doesn't correct it — the
    // user saw "pinned above the tail until first keystroke".
    //
    // Fix for #104: restore-on-show must fire ONLY on the
    // hidden→active edge, not on every refresh pass. Earlier code
    // snapped scroll to bottom every time `syncLeafView` ran with
    // the pane already active — so a user who'd scrolled up to read
    // history got yanked to tail on any `layout.refresh()` trigger
    // (stoplight change, PTY output in a sibling pane, etc.). Gating
    // on `wasHidden` confines the behaviour to the first paint after
    // a hide, matching the original #93 intent.
    //
    // Fix for #187: also capture the partial-scroll offset
    // (`baseY - viewportY`) on the same active→hidden edge. The
    // boolean-only snapshot collapsed every non-tail viewport down to
    // "leave alone", which left users at an arbitrary intermediate
    // position after a tab round-trip — the first keystroke then
    // snapped to baseY via xterm's scroll-on-input behaviour. We
    // restore the offset relative to the *post-refit* baseY so output
    // accumulated while the pane was hidden cannot push the target
    // out of bounds (the restore call clamps internally). Heeds the
    // An earlier release: revert: capture only on the genuine active→hidden edge,
    // never on subsequent refresh ticks while the pane stays hidden —
    // hidden xterm viewports go stale as buffers grow, so re-reading
    // them mid-hide produces nonsense.
    //
    // Codex adversarial-review fix (#187 round 2): the capture path is
    // also unsafe between a hidden→active edge and the rAF that runs
    // refit() for it. xterm-internal `viewportY` / `baseY` haven't yet
    // been brought up to date — but the pane is now visible, so a
    // subsequent active→hidden in the same syncLeafView (or a nearby
    // one before rAF flushes) would happily overwrite the
    // previously-correct stored values with stale reads. Gate the
    // capture on `pendingFrame === null` so the read is only allowed
    // once xterm has had a chance to settle. Cancel-prior + reset the
    // sentinel at the top of the rAF callback to keep the gate honest.
    //
    // Round 3 narrowing: only TRACK pendingFrame for hidden→active
    // restores. Active-stay-active refresh ticks (sibling output,
    // stoplight change, etc.) also rAF a refit, but xterm there is
    // already current — the rAF is just a layout sync. If we set
    // pendingFrame on every refresh, a user who scrolls, then sees a
    // refresh tick, then switches away before the rAF flushes, would
    // have their capture suppressed by the (irrelevant) refresh-tick
    // sentinel and lose their scroll position on the round-trip.
    //
    // Issue #252: only shown panes hold a WebGL renderer (Chromium keeps at
    // most 16 contexts per window). Hidden panes give theirs back as they
    // are hidden; shown panes take one after the loop, so a tab switch
    // frees the old tab's slot before the new tab asks for one.
    const shown: TerminalPane[] = [];
    for (const [tabId, record] of view.terminals) {
      const isActive = tabId === leaf.activeTabId;
      const wasHidden = record.wrapper.classList.contains("hidden");
      // Placeholder records  don't have a TerminalPane to
      // capture/restore scroll state from, so the wasAtBottom dance is
      // confined to the terminal branch.
      if (record.kind === "terminal") {
        if (!isActive && !wasHidden && record.pendingFrame === null) {
          // active → hidden transition with no restore-rAF in flight:
          // xterm is current, so the read is meaningful. Remember
          // current tail state + partial-scroll offset.
          record.wasAtBottom = record.term.isAtBottom();
          record.viewportOffsetFromBottom = record.wasAtBottom
            ? 0
            : record.term.getViewportOffsetFromBottom();
        }
      }
      record.wrapper.classList.toggle("hidden", !isActive);
      if (record.kind === "terminal") {
        if (isActive) shown.push(record.term);
        else record.term.setVisible(false);
      }
      if (isActive && record.kind === "terminal") {
        const wasAtBottom = record.wasAtBottom;
        const offset = record.viewportOffsetFromBottom;
        if (wasHidden) {
          // hidden → active edge: refit + restore. Track this rAF with
          // pendingFrame so a hide-before-flush race correctly
          // suppresses re-capture from stale xterm state. Cancel any
          // prior in-flight restore for this record so a fast
          // hidden→active→hidden→active churn doesn't queue obsolete
          // callbacks.
          if (record.pendingFrame !== null) {
            cancelAnimationFrame(record.pendingFrame);
            record.pendingFrame = null;
          }
          record.pendingFrame = requestAnimationFrame(() => {
            // Clear the sentinel FIRST so the gate above resolves
            // correctly even if the body throws — a thrown refit()
            // must not strand the record in a "pending forever" state.
            record.pendingFrame = null;
            // refit() must run BEFORE the restore — a resize can
            // change baseY, and the offset restore needs the
            // post-refit value to remain visually anchored.
            record.term.refit();
            if (wasAtBottom) {
              record.term.scrollToBottom();
            } else if (offset > 0) {
              record.term.restoreViewportOffsetFromBottom(offset);
            }
          });
        } else {
          // active → active refresh tick: just refit. xterm is
          // current; we deliberately do NOT touch pendingFrame so the
          // capture-gate stays open for any active→hidden transition
          // that may follow before this rAF fires.
          requestAnimationFrame(() => {
            record.term.refit();
          });
        }
      }
    }

    // Runs on every refresh; setVisible(true) on an already-shown pane is
    // a no-op, so refreshes never shuffle WebGL slots between panes.
    for (const term of shown) term.setVisible(true);

    // Render tab bar
    this.renderTabBar(leaf, view);
  }

  /**
   * Make a Claude tab's artifact strip show what its chat has published.
   * An ended tab's paneId is stale, so it shows none.
   */
  private syncArtifacts(wrapper: HTMLElement, t: Tab): void {
    const getArtifacts = this.cb.getPaneArtifacts;
    if (!getArtifacts || t.kind !== "claude") return;
    const artifacts = t.ended ? [] : getArtifacts(t.paneId);
    syncArtifactStrip(wrapper, artifacts, {
      onRemove: (artifact) => this.cb.onArtifactRemove?.(t.paneId, artifact),
    });
  }

  /**
   * Show a resumed chat's Continue banner while the daemon offers it. An
   * ended tab's paneId is stale, so it shows none.
   */
  private syncContinue(wrapper: HTMLElement, t: Tab): void {
    const get = this.cb.getContinueOffered;
    if (!get) return;
    const offered = !t.ended && (t.kind === "claude" || t.kind === "codex") && get(t.paneId);
    const answer = (a: "continue" | "dismiss" | "typed") => () => this.cb.onContinueAnswer?.(t.paneId, a);
    syncContinueOffer(wrapper, offered, {
      onContinue: answer("continue"),
      onDismiss: answer("dismiss"),
      onTyped: answer("typed"),
    });
  }

  private mountSummariesButton(wrapper: HTMLElement, t: Tab): void {
    if (!this.cb.onSummariesToggle || t.kind !== "claude") return;
    // The button's own click stops propagation, so it never resumes an
    // ended tab or wakes a sleeping one.
    ensureSummariesButton(wrapper, {
      icon: iconSummaries,
      onToggle: () => this.cb.onSummariesToggle?.(t, wrapper),
    });
  }

  /**
   * Which placeholder (if any) a tab should render instead of a live
   * terminal. "ended" wins: an ended tab's paneId is stale, so its
   * detached-ness is meaningless.
   */
  private placeholderReasonFor(t: Tab): PlaceholderReason | null {
    if (t.ended) return "ended";
    if (this.detachedPanes.has(t.paneId)) return "detached";
    return null;
  }

  private orchestrateMode(): boolean {
    return this.cb.tabBarMode?.() === "orchestrate";
  }

  private renderTabBar(leaf: LeafNode, view: LeafView) {
    view.tabBarEl.innerHTML = "";
    const orch = this.orchestrateMode();
    for (const t of leaf.tabs) {
      // In the Orchestrate view the order follows activity and the pinned
      // orchestrator tab never moves, so nothing there is dragged.
      const fixed = orch || !!t.pinned;
      const tabEl = document.createElement("div");
      tabEl.className =
        "tab" +
        (t.id === leaf.activeTabId ? " active" : "") +
        (t.ended ? " tab-ended" : "") +
        (t.pinned ? " tab-pinned" : "") +
        (t.pinned && this.cb.isTabMarked?.(t.id) ? " tab-marked" : "");
      tabEl.setAttribute("data-tab-id", t.id);
      // Hibernated pane: the daemon stopped its process to save memory.
      // The tab stays, with a sleep icon and a dimmer name, so sleeping
      // panes are easy to tell from running ones. An ended tab's paneId
      // is stale, so it never shows as sleeping.
      const sleep = t.ended ? undefined : this.cb.getPaneSleep?.(t.paneId);
      let sleepEl: HTMLElement | null = null;
      if (sleep?.hibernated) {
        tabEl.classList.add("tab-hibernated");
        sleepEl = document.createElement("span");
        sleepEl.className = "tab-sleep";
        sleepEl.innerHTML = iconSleep;
        sleepEl.title = "Sleeping to save memory — type in the pane to resume";
      }
      // Keep the pane's keep-awake toggle in step with the latest state.
      const entry = view.terminals.get(t.id);
      if (entry?.kind === "terminal") {
        setKeepAwakeButtonActive(entry.wrapper, sleep?.keepAwake ?? false);
      }
      // And its artifact strip, for a sleeping or ended chat's card too.
      if (entry) this.syncArtifacts(entry.wrapper, t);
      // And a resumed chat's Continue offer.
      if (entry) this.syncContinue(entry.wrapper, t);
      const dotEl = document.createElement("span");
      const sl = this.cb.getStoplight(t.paneId);
      dotEl.className = `tab-dot ${sl}`;
      // Hybrid-mode host badge (rev 3.1, phase 10). Only rendered on
      // local tabs \u2014 station is the visual default, absence of badge
      // implicitly marks it. Keeps single-host setups looking the same
      // and makes local panes scannable at a glance in a hybrid layout.
      let hostBadgeEl: HTMLElement | null = null;
      if (t.host === "local") {
        hostBadgeEl = document.createElement("span");
        hostBadgeEl.className = "tab-host-badge local";
        hostBadgeEl.textContent = "L";
        hostBadgeEl.title = "Running on local daemon";
      }
      const titleEl = document.createElement("span");
      titleEl.className = "tab-title";
      titleEl.textContent = t.title;
      if (t.tooltip) titleEl.title = t.tooltip;
      // Which project a chat belongs to, where the strip mixes projects.
      let tagEl: HTMLElement | null = null;
      if (t.projectTag) {
        tagEl = document.createElement("span");
        tagEl.className = "tab-project-tag";
        tagEl.textContent = t.projectTag;
        if (t.host === "local") tagEl.setAttribute("data-host", "local");
      }
      // The pinned tab cannot be closed; it offers a fresh conversation
      // instead, when the host wired one.
      let resetEl: HTMLElement | null = null;
      if (t.pinned && this.cb.onResetOrchestrator) {
        resetEl = document.createElement("span");
        resetEl.className = "tab-reset";
        resetEl.title = "New conversation";
        resetEl.innerHTML = iconNewConversation;
        resetEl.addEventListener("pointerdown", (e) => {
          e.preventDefault();
          e.stopPropagation();
          if (this.cb.isRestoring?.()) return;
          this.cb.onResetOrchestrator?.(t.id);
        });
      }
      const closeEl = document.createElement("span");
      closeEl.className = "tab-close";
      closeEl.title = "Close tab";
      closeEl.textContent = "\u00d7";
      // Close on pointerdown, NOT click: the first click also flips the
      // pane's stoplight dot (a mouse-tracking TUI like codex/Claude going
      // green\u2192grey), and rendering that change rebuilds the whole tab \u2014 so
      // the mouseup/click lands on a freshly-created \u2715 and no `click` ever
      // fires (the first click gets "eaten"; only the second works). Firing
      // on pointerdown lands the close before that re-render churn \u2014 the same
      // reason the rename gesture is re-render-resilient (see titleEl below).
      closeEl.addEventListener("pointerdown", (e) => {
        e.preventDefault();
        e.stopPropagation();
        if (this.cb.isRestoring?.()) return;
        this.cb.onCloseTab(leaf.id, t.id);
      });
      tabEl.appendChild(dotEl);
      if (sleepEl) tabEl.appendChild(sleepEl);
      if (hostBadgeEl) tabEl.appendChild(hostBadgeEl);
      tabEl.appendChild(titleEl);
      if (tagEl) tabEl.appendChild(tagEl);
      if (resetEl) tabEl.appendChild(resetEl);
      // (Per-tab usage badge removed — it cluttered every tab and repeated
      // the account-level 5h quota on each one. Usage data still collects
      // in the background; a proper usage view is a separate later pass.)
      if (!t.pinned) tabEl.appendChild(closeEl);

      tabEl.addEventListener("mousedown", (e) => e.stopPropagation());
      if (t.pinned && orch && this.cb.onOrchestratorContextMenu) {
        tabEl.addEventListener("contextmenu", (e) => {
          e.preventDefault();
          e.stopPropagation();
          this.cb.onOrchestratorContextMenu?.(t.id, e.clientX, e.clientY);
        });
      }

      tabEl.draggable = !fixed;
      tabEl.addEventListener("dragstart", (e) => {
        if (fixed) {
          e.preventDefault();
          return;
        }
        // An earlier release: refuse to begin a drag during selectProject's retry
        // window. Without this the visual move/reorder lands and is
        // then silently reverted by the post-retry reconcile. Killing
        // the gesture at dragstart also means the per-tab drop handler
        // below sees `draggedTab === null` and short-circuits, so we
        // don't need a second gate there.
        if (this.cb.isRestoring?.()) {
          e.preventDefault();
          return;
        }
        PaneLayout.draggedTab = { leafId: leaf.id, tabId: t.id };
        if (e.dataTransfer) {
          e.dataTransfer.effectAllowed = "move";
          e.dataTransfer.setData("text/plain", t.id);
        }
        tabEl.classList.add("dragging");
      });
      tabEl.addEventListener("dragover", (e) => {
        const dragged = PaneLayout.draggedTab;
        if (!dragged || fixed) return;
        // Dropping a tab onto itself is a no-op; skip the indicator.
        if (dragged.leafId === leaf.id && dragged.tabId === t.id) return;
        // an earlier release: detached tabs are not drop targets. Bail before
        // preventDefault so the drop falls through to the tab-bar
        // fallback (which itself refuses if the *dragged* tab is
        // detached).
        if (this.isDetached(t.paneId)) return;
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
        const rect = tabEl.getBoundingClientRect();
        const before = e.clientX < rect.left + rect.width / 2;
        tabEl.classList.toggle("drop-before", before);
        tabEl.classList.toggle("drop-after", !before);
      });
      tabEl.addEventListener("dragleave", () => {
        tabEl.classList.remove("drop-before", "drop-after");
      });
      tabEl.addEventListener("drop", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const dragged = PaneLayout.draggedTab;
        tabEl.classList.remove("drop-before", "drop-after");
        if (!dragged || fixed) return;
        if (dragged.leafId === leaf.id && dragged.tabId === t.id) return;
        // an earlier release: refuse drops onto detached tabs (same as the
        // dragover gate above) AND drops where the dragged tab itself
        // is detached. The dragover guard skips preventDefault so the
        // browser usually never delivers a drop here, but native drag
        // semantics aren't guaranteed across platforms — belt-and-
        // braces with an explicit check.
        if (this.isDetached(t.paneId)) return;
        const draggedTab = leaf.tabs.find((x) => x.id === dragged.tabId)
          ?? findLeaf(this.tree, dragged.leafId)?.tabs.find((x) => x.id === dragged.tabId);
        if (draggedTab && this.isDetached(draggedTab.paneId)) return;
        const rect = tabEl.getBoundingClientRect();
        const before = e.clientX < rect.left + rect.width / 2;
        // Positions count the folded tabs too: the edit is on the whole tree.
        const tabs = findLeaf(this.tree, leaf.id)?.tabs ?? leaf.tabs;
        if (dragged.leafId === leaf.id) {
          // Same-leaf reorder: reuse the existing computeReorder path so
          // the index math matches what it was before Scope C.
          const currentIds = tabs.map((x) => x.id);
          const newIds = computeReorder(currentIds, dragged.tabId, t.id, before ? "before" : "after");
          const newIndex = newIds.indexOf(dragged.tabId);
          this.cb.onReorderTab(leaf.id, dragged.tabId, newIndex);
        } else {
          // Cross-leaf move: targetIndex is the position in target leaf's
          // tabs where the moved tab should land (the source tab isn't in
          // that list, so no subtraction needed).
          const targetIdx = tabs.findIndex((x) => x.id === t.id);
          const insertIdx = before ? targetIdx : targetIdx + 1;
          this.cb.onMoveTab(dragged.leafId, dragged.tabId, leaf.id, insertIdx);
        }
      });
      tabEl.addEventListener("dragend", () => {
        PaneLayout.draggedTab = null;
        tabEl.classList.remove("dragging");
        view.tabBarEl
          .querySelectorAll<HTMLElement>(".tab")
          .forEach((el) => el.classList.remove("drop-before", "drop-after"));
        // an earlier release: a cancelled drag (Esc key, drop outside any
        // target) leaves no `drop` / `dragleave` event behind to clear
        // the split-button highlight. Sweep every split button across
        // the entire layout (a drag may have hovered split buttons
        // belonging to other leaves than the source). Cheap — at most
        // a handful of buttons in any realistic layout.
        this.cb.root
          .querySelectorAll<HTMLElement>(".split-button-drop-target")
          .forEach((el) => el.classList.remove("split-button-drop-target"));
      });

      // Detect double-click on the title via timing on tabId (resilient to DOM re-render).
      titleEl.addEventListener("mousedown", (e) => {
        // A pinned (orchestrator) tab is renamed only where the host
        // says how: the orchestrator's name lives on its daemon.
        if (t.pinned && !this.cb.onRenameOrchestratorTab) return;
        const now = Date.now();
        if (PaneLayout.lastTitleDownTabId === t.id && now - PaneLayout.lastTitleDownTs < 320) {
          // Treat as rename gesture.
          e.preventDefault();
          e.stopPropagation();
          PaneLayout.lastTitleDownTabId = null;
          PaneLayout.lastTitleDownTs = 0;
          queueMicrotask(() => {
            const liveTitle =
              this.cb.root.querySelector<HTMLElement>(`.tab[data-tab-id="${t.id}"] .tab-title`) ?? titleEl;
            this.startTabRename(t.id, liveTitle, !!t.pinned);
          });
          return;
        }
        PaneLayout.lastTitleDownTabId = t.id;
        PaneLayout.lastTitleDownTs = now;
      });

      tabEl.addEventListener("click", (e) => {
        const target = e.target as HTMLElement;
        // An earlier release: every branch below mutates the layout tree (close edits
        // tab list, switch edits activeTabId — both round-trip through
        // setTree → onTreeChange → reconcile-revert during retry).
        // Block at the top so the click is a no-op end-to-end while
        // restoring. The CSS overlay tells the user why.
        if (this.cb.isRestoring?.()) {
          e.stopPropagation();
          return;
        }
        if (target === closeEl || (resetEl && resetEl.contains(target))) {
          // Close already fired on pointerdown (above), which survives the
          // stoplight-driven tab re-render that a trailing `click` doesn't.
          // Swallow this click so it neither double-closes nor falls through
          // to onSwitchTab.
          e.stopPropagation();
          return;
        }
        if (target.isContentEditable) return;
        this.cb.onSwitchTab(leaf.id, t.id);
      });
      view.tabBarEl.appendChild(tabEl);
    }
    // The Orchestrate view's chats are opened by the orchestrator, not here.
    if (!orch) {
      const older = this.olderChats();
      if (older.tabs.length > 0 && allLeaves(this.shown)[0]?.id === leaf.id) {
        view.tabBarEl.appendChild(olderChatsButton(older));
      }
      const plus = document.createElement("button");
      plus.className = "tab-new";
      plus.title = "New tab (⌘T)";
      plus.textContent = "+";
      plus.addEventListener("mousedown", (e) => e.stopPropagation());
      plus.addEventListener("click", () => this.cb.onNewTab(leaf.id));
      view.tabBarEl.appendChild(plus);
    }

    // Right-side pane-box actions. an earlier release: the Detach button is
    // rendered only when the host wired `onDetachPane` (Satellite does;
    // legacy / test consumers omit it and don't see the action). It
    // detaches the leaf's currently-active tab — that's the pane the
    // user is looking at, so the gesture matches the per-pane mental
    // model. Disabled when the active tab is itself already detached.
    const actions = document.createElement("div");
    actions.className = "tab-actions";
    const activeTab = leaf.tabs.find((x) => x.id === leaf.activeTabId) ?? leaf.tabs[0] ?? null;
    const activeIsDetached = !!activeTab && this.isDetached(activeTab.paneId);
    let detachButtonHtml = "";
    // An ended tab (issue #176) has no pane to show in a popout; its
    // paneId is stale and must not reach a window or a WebSocket.
    const activeIsEnded = !!activeTab?.ended;
    if (this.cb.onDetachPane && activeTab) {
      const disabledAttr = activeIsDetached || activeIsEnded ? " disabled" : "";
      const title = activeIsEnded
        ? "Session ended — resume it before detaching"
        : activeIsDetached
        ? "Pane is already detached"
        : "Detach pane to its own window (⌘⇧O)";
      detachButtonHtml = `<button class="icon-btn" data-act="detach" title="${title}"${disabledAttr}>${iconDetach}</button>`;
    }
    // "History" (#51) now lives in the pane's top-right control stack (created
    // per Claude pane above), not the tab bar — see ensureHistoryButton.
    // In the Orchestrate view the split button switches between its two
    // layouts (orchestrator beside the chats, or one strip); the view has
    // no free-form splits and its pane-boxes are not closed.
    actions.innerHTML = orch
      ? `
      ${detachButtonHtml}
      <button class="icon-btn" data-act="split-right" title="Switch layout: side by side or one strip (⌘D)">${iconSplitRight}</button>
    `
      : `
      ${detachButtonHtml}
      <button class="icon-btn" data-act="split-right" title="Split right (⌘D)">${iconSplitRight}</button>
      <button class="icon-btn" data-act="split-down" title="Split down (⌘⇧D)">${iconSplitDown}</button>
      <button class="icon-btn" data-act="close-leaf" title="Close pane-box">${iconClose}</button>
    `;
    actions.addEventListener("mousedown", (e) => e.stopPropagation());
    actions.querySelectorAll<HTMLButtonElement>("button").forEach((btn) => {
      btn.addEventListener("click", () => {
        const act = btn.getAttribute("data-act");
        if (act === "detach") {
          if (activeTab && !activeIsDetached && !activeIsEnded) {
            this.cb.onDetachPane?.(activeTab.paneId, leaf.id);
          }
          return;
        }
        if (act === "split-right") this.cb.onSplitRight(leaf.id);
        else if (act === "split-down") this.cb.onSplitDown(leaf.id);
        else if (act === "close-leaf") this.cb.onCloseLeaf(leaf.id);
      });

      // an earlier release: drag-tab-onto-split-button gesture. Wire only on
      // the two split icon buttons. While a tab drag is in flight,
      // hovering one of these buttons highlights it as a drop target;
      // dropping moves the dragged tab into a new split alongside this
      // leaf without showing the kind picker. dragleave fires on every
      // child-boundary crossing — the split-button SVG icons set
      // `pointer-events: none` in CSS so the leave event is fired only
      // when the pointer truly leaves the button rectangle. The
      // dragend handler on the source tab clears any stuck highlight
      // (cancelled drag, drop outside any target).
      const act = btn.getAttribute("data-act");
      if (act !== "split-right" && act !== "split-down") return;
      const dir: "vertical" | "horizontal" = act === "split-right" ? "vertical" : "horizontal";
      btn.addEventListener("dragover", (e) => {
        const dragged = PaneLayout.draggedTab;
        if (!dragged) return;
        // Edge case: same leaf, dragged tab is the only tab → drop
        // would split-and-move-from-empty-leaf, which collapses on
        // closeTab and yields no split. Refuse so the user gets a
        // clear non-target signal.
        if (dragged.leafId === leaf.id) {
          const draggedLeaf = findLeaf(this.tree, dragged.leafId);
          if (draggedLeaf && draggedLeaf.tabs.length === 1) return;
        }
        // an earlier release / Codex review: refuse drops where the dragged
        // tab itself is detached. The terminal lives in a popout
        // window; moving the tab into a new split would re-home the
        // tab in the layout tree but leave the popup still owning the
        // terminal — state divergence. Mirrors the existing tab and
        // tab-bar drop guards. Bail before preventDefault so the
        // browser draws the standard "no-drop" cursor.
        const draggedTab = findLeaf(this.tree, dragged.leafId)?.tabs.find(
          (x) => x.id === dragged.tabId,
        );
        if (draggedTab && this.isDetached(draggedTab.paneId)) return;
        // Don't allow split-with-tab when no callback was wired — the
        // drop would be a no-op. Letting dragover prevent default
        // would also keep the highlight stuck since drop never fires
        // a meaningful action.
        if (!this.cb.onSplitWithTab) return;
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
        btn.classList.add("split-button-drop-target");
      });
      btn.addEventListener("dragleave", () => {
        btn.classList.remove("split-button-drop-target");
      });
      btn.addEventListener("drop", (e) => {
        const dragged = PaneLayout.draggedTab;
        btn.classList.remove("split-button-drop-target");
        if (!dragged) return;
        e.preventDefault();
        e.stopPropagation();
        // Re-check the same edge case as dragover. The dragover guard
        // already short-circuits in this case (no preventDefault), so
        // most browsers won't deliver the drop here, but native drag
        // semantics aren't guaranteed across platforms — belt-and-
        // braces with an explicit check.
        if (dragged.leafId === leaf.id) {
          const draggedLeaf = findLeaf(this.tree, dragged.leafId);
          if (draggedLeaf && draggedLeaf.tabs.length === 1) return;
        }
        // Same belt-and-braces detached-tab rejection as in dragover.
        const draggedTab = findLeaf(this.tree, dragged.leafId)?.tabs.find(
          (x) => x.id === dragged.tabId,
        );
        if (draggedTab && this.isDetached(draggedTab.paneId)) return;
        // Codex review: the boot.ts callback synchronously mutates the
        // layout tree (splitLeaf + closeTab + setTree), which can
        // replace the source tab DOM element BEFORE the browser
        // delivers `dragend` to it. If that happens, the dragend
        // listener never fires and `PaneLayout.draggedTab` stays
        // non-null + any `.split-button-drop-target` highlights on
        // OTHER leaves' split buttons stick. Do full DnD cleanup here
        // BEFORE invoking the callback — fail-closed for the
        // synchronous-mutation case. The dragend sweep stays as
        // belt-and-braces for cancelled drags (Esc, drop outside any
        // target).
        PaneLayout.draggedTab = null;
        this.cb.root
          .querySelectorAll<HTMLElement>(".split-button-drop-target")
          .forEach((el) => el.classList.remove("split-button-drop-target"));
        this.cb.onSplitWithTab?.(leaf.id, dragged.leafId, dragged.tabId, dir);
      });
    });
    view.tabBarEl.appendChild(actions);
  }

  /**
   * Edit a tab's title in place. `pinned`: an orchestrator's tab, whose
   * name is the orchestrator's (same length limit as the daemon's).
   */
  private startTabRename(tabId: string, titleEl: HTMLElement, pinned = false) {
    const original = titleEl.textContent ?? "";
    const input = document.createElement("input");
    input.type = "text";
    input.className = "tab-title-edit";
    input.value = original;
    if (pinned) input.maxLength = ORCHESTRATOR_NAME_MAX_CHARS;
    titleEl.replaceWith(input);
    input.focus();
    input.select();

    const finish = (commit: boolean) => {
      input.removeEventListener("keydown", onKey);
      input.removeEventListener("blur", onBlur);
      const next = input.value.trim();
      const newTitle = document.createElement("span");
      newTitle.className = "tab-title";
      newTitle.textContent = commit && next && next !== original ? next : original;
      newTitle.addEventListener("mousedown", (e) => {
        const now = Date.now();
        if (PaneLayout.lastTitleDownTabId === tabId && now - PaneLayout.lastTitleDownTs < 320) {
          e.preventDefault();
          e.stopPropagation();
          PaneLayout.lastTitleDownTabId = null;
          PaneLayout.lastTitleDownTs = 0;
          queueMicrotask(() => {
            const liveTitle =
              this.cb.root.querySelector<HTMLElement>(`.tab[data-tab-id="${tabId}"] .tab-title`) ?? newTitle;
            this.startTabRename(tabId, liveTitle, pinned);
          });
          return;
        }
        PaneLayout.lastTitleDownTabId = tabId;
        PaneLayout.lastTitleDownTs = now;
      });
      input.replaceWith(newTitle);
      if (commit && next && next !== original) {
        if (pinned) this.cb.onRenameOrchestratorTab?.(tabId, next);
        else this.cb.onRenameTab(tabId, next);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Enter") { e.preventDefault(); finish(true); }
      else if (e.key === "Escape") { e.preventDefault(); finish(false); }
      e.stopPropagation();
    };
    const onBlur = () => finish(true);
    input.addEventListener("keydown", onKey);
    input.addEventListener("blur", onBlur);
  }

  private refitAllActiveTerminals(pinToBottom: boolean): boolean {
    if (!this.shown) return true;
    let allLaidOut = true;
    for (const leaf of allLeaves(this.shown)) {
      const view = this.views.get(leaf.id);
      const record = view?.terminals.get(leaf.activeTabId);
      if (!record || record.kind !== "terminal") continue;
      // Fix for #93 (window-focus / visibilitychange branch): sample
      // the tail state BEFORE refit() so a layout-driven dimension
      // change can't smear the baseline. Conditionally scroll after
      // so a user who scrolled up to read history isn't yanked
      // back to the tail on Alt-Tab.
      const wasAtBottom = record.term.isAtBottom();
      if (!record.term.refit()) allLaidOut = false;
      if (pinToBottom) {
        // Project-switch path: a real scroll gesture that lands at the
        // tail, repainting a freshly remounted (possibly blank) viewport.
        record.term.nudgeScrollToBottom();
      } else if (wasAtBottom) {
        record.term.scrollToBottom();
      }
    }
    return allLaidOut;
  }

  /**
   * Re-fit every visible pane and re-send its geometry to the PTY. Used
   * by the boot wiring on window focus: a phone client may have resized
   * the shared PTY while the desktop was in the background, so on refocus
   * the desktop reasserts its own dimensions. Returns false when any
   * pane skipped its fit because the container wasn't laid out yet —
   * the project-switch path uses that to schedule a one-shot retry (and
   * passes pinToBottom so remounted panes end scrolled to the tail).
   */
  refitActive(opts?: { pinToBottom?: boolean }): boolean {
    return this.refitAllActiveTerminals(opts?.pinToBottom === true);
  }

  private updateActiveClasses() {
    for (const [leafId, view] of this.views) {
      view.el.classList.toggle("active", leafId === this.activeLeafId);
    }
  }

  /**
   * Apply a content zoom factor to every live terminal.
   *
   * Called from boot's zoom subscription. `TerminalPane.setFontSize` no-ops
   * when the size is unchanged and re-fits when it isn't, so this is cheap to
   * call on every broadcast.
   */
  setContentZoom(factor: number): void {
    this.contentZoom = factor;
    const px = zoomedTerminalFontSize(factor);
    for (const view of this.views.values()) {
      for (const record of view.terminals.values()) {
        if (record.kind === "terminal") record.term.setFontSize(px);
      }
    }
  }

  dispose() {
    // Tear down hover-focus globals (mouse/window listeners, body
    // MutationObserver) before the pane tree is gone — otherwise a
    // delayed dwell could fire on a leaf whose view we've already
    // disposed. See an earlier release 3e.
    this.cb.hoverFocus?.detach();
    for (const view of this.views.values()) {
      for (const record of view.terminals.values()) {
        if (record.kind === "terminal") record.term.dispose();
      }
      view.el.remove();
    }
    this.views.clear();
    this.resizeObserver?.disconnect();
  }

  hasLeafs(): boolean { return !!this.tree && allLeaves(this.tree).length > 0; }
  containsLeaf(leafId: string): boolean { return !!findLeaf(this.tree, leafId); }

  /**
   * Look up the active tab's bounding rect inside this layout. Returned
   * coords are window-relative (`getBoundingClientRect`). Used by the
   * Detach gesture to size the popout window to the slot the pane is
   * leaving so it materialises at the same visual area on screen.
   * Returns `null` when there's no active leaf, no active tab, or the
   * leaf's wrapper element isn't laid out yet.
   */
  getActiveLeafRect(): DOMRect | null {
    if (!this.activeLeafId) return null;
    const view = this.views.get(this.activeLeafId);
    if (!view) return null;
    return view.el.getBoundingClientRect();
  }
}

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}
