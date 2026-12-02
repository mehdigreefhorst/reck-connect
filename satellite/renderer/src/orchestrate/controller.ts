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
  persist: (s: OrchSettings) => void;
  initial: OrchSettings;
  /** This satellite's local daemon's machine id, when it has one. */
  localMachine: () => string | null;
  /** Each host's chats, as they arrive. */
  onChats?: (host: HostRef, chats: Chat[]) => void;
  onState?: (s: OrchState) => void;
  now?: () => number;
}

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
  private placed: string[] = [];
  private hidden = new Map<string, number>();
  private tabs: OrchTab[] = [];
  private hover = false;
  private showSeq = 0;
  private pendingShow: { chatId: string; until: number } | null = null;
  private settings: OrchSettings;

  constructor(private readonly deps: OrchDeps) {
    this.settings = { ...deps.initial };
  }

  private now(): number {
    return this.deps.now?.() ?? Date.now();
  }

  isOpen(): boolean {
    return this.opened;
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
      const res = await this.deps.api(this.deps.home).openOrchestrator();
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

  /** The app is leaving the view. The tree on screen is not touched. */
  close(): void {
    this.gen++;
    this.opened = false;
    this.opening = false;
    this.hover = false;
    this.emit();
  }

  /** Fetch every host's open chats and repaint. */
  async refresh(): Promise<void> {
    const gen = this.gen;
    const hosts = this.deps.hosts();
    const results = await Promise.allSettled(
      hosts.map((h) => this.deps.api(h).listChats({ states: ["running", "asleep"] })),
    );
    if (gen !== this.gen || !this.opened) return;
    hosts.forEach((h, i) => {
      const r = results[i];
      // A daemon that does not answer has no chats we could attach to.
      this.chats[h] = r.status === "fulfilled" ? r.value.chats : [];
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
    if (first) {
      // A reconnect replays the last Show; only later ones are news.
      this.showSeq = seq;
    } else if (v.show && seq > this.showSeq) {
      this.showSeq = seq;
      void this.show(v.show.chat_id);
    }
    if (this.opened) {
      if (v.pane_id) this.paneId = v.pane_id;
      else if (!this.opening) void this.open(); // the orchestrator went away: start it again
      this.render();
    }
    if (stoplightChanged || first) this.emit();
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
    this.hidden.set(tab.chatId, this.now());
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
    await this.deps.api(this.deps.home).resetOrchestrator();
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
