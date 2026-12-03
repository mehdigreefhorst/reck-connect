// Everything the app needs to run the Orchestrate view, kept free of the
// DOM so it can be tested: which chats are shown, in what order and
// layout, and what happens when the orchestrator asks to show one.

import type { ApiClient } from "@client-core/api/client";
import type { Chat, OrchViewMessage, Stoplight } from "@proto/proto";
import type { HostRef } from "../host";
import type { TreeNode } from "../layout/split-tree";
import {
  buildOrchTree,
  ORCH_LEAF_LEFT,
  ORCH_SPLIT,
  ORCH_TAB_ID,
  orchTabId,
  type OrchFormat,
} from "./tree";
import {
  applyFrozenOrder,
  buildOrchTabs,
  ORCHESTRATOR_PROJECT_ID,
  type OrchTab,
} from "./view-model";

export interface OrchSettings {
  format: OrchFormat;
  /** Width of the orchestrator's side in split format, 0..1. */
  ratio: number;
}

export interface OrchState {
  open: boolean;
  stoplight: Stoplight;
}

export type OrchApi = Pick<
  ApiClient,
  "openOrchestrator" | "resetOrchestrator" | "removeFromOrchestrateView" | "listChats"
>;

export interface OrchDeps {
  /** The host the orchestrator runs on. */
  home: HostRef;
  /** Every daemon this satellite talks to right now. */
  hosts: () => HostRef[];
  api: (h: HostRef) => OrchApi;
  setTree: (t: TreeNode) => void;
  getTree: () => TreeNode | null;
  /** Bring the app (or the pane's own window, if detached) to the front. */
  raiseWindow: (paneId?: string) => void;
  /** Switch the app to the Orchestrate view; ends by calling open(). */
  requestOpen: () => Promise<void>;
  confirmReset: () => Promise<boolean>;
  /**
   * The flags regular Claude chats are launched with. The daemon starts
   * the orchestrator with them when its settings say so.
   */
  launchExtras?: () => Promise<string[]>;
  persist: (s: OrchSettings) => void;
  initial: OrchSettings;
  /** This satellite's local daemon's machine id, when it has one. */
  localMachine: () => string | null;
  /** Each host's chats, as they arrive. */
  onChats?: (host: HostRef, chats: Chat[]) => void;
  onState?: (s: OrchState) => void;
  now?: () => number;
}

/**
 * How many polls in a row a daemon may miss before its chats leave the
 * view. One slow answer must not close every tab on that machine.
 */
const MISSED_POLLS_BEFORE_DROP = 3;

/**
 * The least time between two starts the view asks for on its own when
 * the orchestrator went away, so one that dies at start is not started
 * again every second.
 */
const REOPEN_MIN_MS = 10_000;

/** How long a Show waits for its chat to turn up in the lists. */
const SHOW_WAIT_MS = 20_000;

export class OrchestrateController {
  private opened = false;
  private opening = false;
  /** Bumped on open and close, so late answers are recognised. */
  private gen = 0;
  private paneId: string | null = null;
  private stoplight: Stoplight = "gray";
  private homeMachine: string | null = null;
  private chats: Record<HostRef, Chat[]> = { station: [], local: [] };
  private missed: Record<HostRef, number> = { station: 0, local: 0 };
  private refreshing: Promise<void> | null = null;
  private baselined = false;
  private placed: string[] = [];
  private hidden = new Map<string, number>();
  private tabs: OrchTab[] = [];
  private hover = false;
  private showSeq = 0;
  private pendingShow: { chatId: string; until: number } | null = null;
  private settings: OrchSettings;
  private lastAutoReopen = -Infinity;

  constructor(private readonly deps: OrchDeps) {
    this.settings = { ...deps.initial };
  }

  private now(): number {
    return this.deps.now?.() ?? Date.now();
  }

  isOpen(): boolean {
    return this.opened;
  }

  /** True from a request to open until the orchestrator pane is known. */
  isOpening(): boolean {
    return this.opening;
  }

  /** True while a requested Show still needs the chat lists. */
  hasPendingShow(): boolean {
    return this.pendingShow !== null;
  }

  /** Start the orchestrator if needed and paint the view. */
  async open(): Promise<void> {
    const gen = ++this.gen;
    this.opening = true;
    try {
      const extraArgs = this.deps.launchExtras ? await this.launchExtras() : [];
      if (gen !== this.gen) return;
      const res = await this.deps
        .api(this.deps.home)
        .openOrchestrator(extraArgs.length > 0 ? { extra_args: extraArgs } : {});
      if (gen !== this.gen) return;
      this.paneId = res.pane_id;
      this.opened = true;
      this.emit();
      this.render();
      await this.refresh();
    } finally {
      if (gen === this.gen) this.opening = false;
    }
  }

  private async launchExtras(): Promise<string[]> {
    try {
      return (await this.deps.launchExtras?.()) ?? [];
    } catch (e) {
      // Without the flags the orchestrator still starts, with its own.
      console.warn("[orchestrate] launch flags unavailable", e);
      return [];
    }
  }

  /** The app is leaving the view. The tree on screen is not touched. */
  close(): void {
    this.gen++;
    this.opened = false;
    this.opening = false;
    this.hover = false;
    this.emit();
  }

  /** Fetch every host's open chats and repaint. One poll at a time. */
  refresh(): Promise<void> {
    if (this.refreshing) return this.refreshing;
    const run = this.poll().finally(() => {
      if (this.refreshing === run) this.refreshing = null;
    });
    this.refreshing = run;
    return run;
  }

  private async poll(): Promise<void> {
    const gen = this.gen;
    const hosts = this.deps.hosts();
    const results = await Promise.allSettled(
      hosts.map((h) => this.deps.api(h).listChats({ states: ["running", "asleep"] })),
    );
    if (gen !== this.gen || !this.opened) return;
    hosts.forEach((h, i) => {
      const r = results[i];
      if (r.status === "fulfilled") {
        this.missed[h] = 0;
        this.chats[h] = r.value.chats;
      } else {
        // The last list stands for a slow answer or two. A daemon that
        // stays away has no chats we could attach to.
        this.missed[h] += 1;
        if (this.missed[h] < MISSED_POLLS_BEFORE_DROP) return;
        this.chats[h] = [];
      }
      this.deps.onChats?.(h, this.chats[h]);
    });
    this.render();
  }

  /** The daemon's view state: what is placed, and what to show. */
  onView(v: OrchViewMessage, first: boolean): void {
    this.homeMachine = v.machine;
    this.placed = v.placed ?? [];
    const stoplightChanged = v.stoplight !== this.stoplight;
    this.stoplight = v.stoplight;
    const seq = v.show?.seq ?? 0;
    void first;
    if (!this.baselined || seq < this.showSeq) {
      // The first message replays whatever was shown before this
      // satellite was listening; only later Shows are news. A sequence
      // that went backwards means the daemon restarted: begin again.
      this.baselined = true;
      this.showSeq = seq;
    } else if (v.show && seq > this.showSeq) {
      // Also after a reconnect: a Show issued while the channel was
      // down is still something the user asked to see.
      this.showSeq = seq;
      void this.show(v.show.chat_id);
    }
    if (this.opened) {
      if (v.pane_id) this.paneId = v.pane_id;
      else if (!this.opening) this.reopen(); // the orchestrator went away: start it again
      this.render();
    }
    if (stoplightChanged || first) this.emit();
  }

  private reopen(): void {
    const now = this.now();
    if (now - this.lastAutoReopen < REOPEN_MIN_MS) return;
    this.lastAutoReopen = now;
    this.open().catch((e) => console.warn("[orchestrate] could not start the orchestrator again", e));
  }

  private async show(chatId: string): Promise<void> {
    const machine = chatId.split("|")[0];
    if (machine !== this.homeMachine && machine !== this.deps.localMachine()) return;
    this.hidden.delete(chatId);
    this.pendingShow = { chatId, until: this.now() + SHOW_WAIT_MS };
    try {
      if (this.opened) await this.refresh();
      else await this.deps.requestOpen();
    } catch (e) {
      console.error("[orchestrate] show failed", e);
    }
  }

  /** The × on a tab in this view: take it out of the view, never close the chat. */
  removeTab(tabId: string): void {
    if (tabId === ORCH_TAB_ID) return;
    const tab = this.tabs.find((t) => orchTabId(t.chatId) === tabId);
    if (!tab) return;
    // Kept out until the chat is active again, judged by its own
    // machine's clock: this one may be behind it.
    this.hidden.set(tab.chatId, Math.max(this.now(), tab.lastActiveAt));
    if (this.placed.includes(tab.chatId)) {
      this.placed = this.placed.filter((id) => id !== tab.chatId);
      void this.deps
        .api(this.deps.home)
        .removeFromOrchestrateView(tab.chatId)
        .catch((e) => console.error("[orchestrate] remove from view failed", e));
    }
    this.render();
  }

  toggleFormat(): void {
    this.settings = {
      ...this.settings,
      format: this.settings.format === "split" ? "single" : "split",
    };
    this.deps.persist(this.settings);
    this.render();
  }

  /** The layout changed under the user's hand; keep the split position. */
  noteTree(tree: TreeNode | null): void {
    if (!this.opened || !tree || tree.kind !== "split" || tree.id !== ORCH_SPLIT) return;
    if (tree.ratio === this.settings.ratio) return;
    this.settings = { ...this.settings, ratio: tree.ratio };
    this.deps.persist(this.settings);
  }

  /** "New conversation": forget the orchestrator's chat and start fresh. */
  async reset(): Promise<void> {
    if (!(await this.deps.confirmReset())) return;
    const gen = this.gen;
    await this.deps.api(this.deps.home).resetOrchestrator();
    // The user may have gone to a project while the old pane shut down.
    if (gen !== this.gen || !this.opened) return;
    await this.open();
  }

  /** While the pointer is over the tab strip the order holds still. */
  setStripHover(hovering: boolean): void {
    if (this.hover === hovering) return;
    this.hover = hovering;
    if (!hovering && this.opened) this.render();
  }

  /** The project a pane shown in this view belongs to. */
  projectIdForPane(paneId: string): string | null {
    if (this.paneId !== null && paneId === this.paneId) return ORCHESTRATOR_PROJECT_ID;
    return this.tabs.find((t) => t.paneId === paneId)?.projectId ?? null;
  }

  private emit(): void {
    this.deps.onState?.({ open: this.opened, stoplight: this.stoplight });
  }

  private render(): void {
    if (!this.opened || !this.paneId) return;
    const built = buildOrchTabs({ chats: this.chats, placed: this.placed, hidden: this.hidden });
    this.tabs = applyFrozenOrder(
      built,
      this.tabs.map((t) => t.chatId),
      this.hover,
    );
    const current = this.deps.getTree();
    // Only a tree this view built says anything about its own layout.
    const mine = current && (current.id === ORCH_SPLIT || current.id === ORCH_LEAF_LEFT);
    let tree = buildOrchTree({
      orchestratorPaneId: this.paneId,
      home: this.deps.home,
      tabs: this.tabs,
      format: this.settings.format,
      previous: mine ? current : null,
      ratio: this.settings.ratio,
    });
    const shown = this.takeShow();
    if (shown) tree = activate(tree, orchTabId(shown.chatId));
    if (!mine || JSON.stringify(tree) !== JSON.stringify(current)) this.deps.setTree(tree);
    if (shown) this.deps.raiseWindow(shown.paneId);
  }

  /** The tab a pending Show asks for, once its chat is listed. */
  private takeShow(): OrchTab | null {
    const pending = this.pendingShow;
    if (!pending) return null;
    const tab = this.tabs.find((t) => t.chatId === pending.chatId);
    if (tab) {
      this.pendingShow = null;
      return tab;
    }
    if (this.now() > pending.until) this.pendingShow = null;
    return null;
  }
}

function activate(tree: TreeNode, tabId: string): TreeNode {
  if (tree.kind === "leaf") {
    return tree.tabs.some((t) => t.id === tabId) ? { ...tree, activeTabId: tabId } : tree;
  }
  return { ...tree, a: activate(tree.a, tabId), b: activate(tree.b, tabId) };
}
