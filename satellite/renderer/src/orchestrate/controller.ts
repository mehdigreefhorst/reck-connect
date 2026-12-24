// Everything the app needs to run the Orchestrate view, kept free of the
// DOM so it can be tested: which chats are shown, in what order and
// layout, and what happens when the orchestrator asks to show one.

import { applyChatFates, chatsToSettle, type ChatFate, type ChatFateApi, type CloseRow } from "./close-chats";
import type { ApiClient } from "@client-core/api/client";
import type { Chat, OrchArtifact, OrchViewMessage, Stoplight } from "@proto/proto";
import type { HostRef } from "../host";
import { chipsFromDaemon, type OrchStripArtifact, type OrchStripSource } from "./artifacts";
import type { TreeNode } from "../layout/split-tree";
import {
  buildOrchTree,
  FIRST_ORCHESTRATOR_ID,
  ORCH_LEAF_LEFT,
  ORCH_SPLIT,
  orchestratorOfTab,
  orchTabId,
  type OrchFormat,
} from "./tree";
import {
  combinedStoplight,
  entriesFromList,
  entriesFromView,
  firstOnly,
  mergeView,
  pinnedOf,
  type OrchEntry,
} from "./orchestrators";
import {
  applyFrozenOrder,
  buildOrchTabs,
  ORCHESTRATOR_PROJECT_ID,
  type OrchTab,
} from "./view-model";
import type { RemovableChat } from "./confirm-remove";

export interface OrchSettings {
  format: OrchFormat;
  /** Width of the orchestrator's side in split format, 0..1. */
  ratio: number;
  /** The orchestrator last switched to; absent means the first. */
  selected?: string;
  /** Per orchestrator: the chats closed in its view, oldest first (#343). */
  closed?: Record<string, string[]>;
}

/** Closed tabs kept per orchestrator; the oldest go first. */
export const MAX_CLOSED_TABS = 200;

export interface OrchState {
  open: boolean;
  stoplight: Stoplight;
}

export type OrchApi = Pick<
  ApiClient,
  "openOrchestrator" | "resetOrchestrator" | "removeFromOrchestrateView" | "listChats"
> &
  Partial<Pick<ApiClient, "listOrchestrators" | "setFrontOrchestrator" | "putOrchestratorPanel" | "orchestratorArtifacts">>;

export interface OrchDeps {
  /** The host the orchestrator runs on. */
  home: HostRef;
  /** Every daemon this satellite talks to right now. */
  hosts: () => HostRef[];
  api: (h: HostRef) => OrchApi;
  setTree: (t: TreeNode) => void;
  getTree: () => TreeNode | null;
  /**
   * Take the first of these orchestrators no other Reck window shows
   * (#332); `jump` brings the other window forward when none is free.
   * `show` is a chat it asked to show while no window showed it.
   */
  claim?: (ids: string[], jump: boolean) => { id: string | null; show: string | null };
  /** Other windows show every orchestrator: this window must leave the view. */
  leave?: () => void;
  /** May this window act on orchestrator `id`'s Show of a chat? */
  mayShow?: (id: string, chatId: string) => boolean;
  /** Another Reck window shows orchestrator `id`. */
  shownElsewhere?: (id: string) => boolean;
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
  /** An orchestrator's strip came from its daemon: repaint the strips. */
  onStrip?: () => void;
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

/** How long a daemon without the panel routes is left alone. */
const ROUTES_RECHECK_MS = 60_000;

/** How long a Show waits for its chat to turn up in the lists. */
const SHOW_WAIT_MS = 20_000;

export class OrchestrateController {
  private opened = false;
  private opening = false;
  /** Bumped on open and close, so late answers are recognised. */
  private gen = 0;
  /** Every orchestrator, the first one first. */
  private orchs: OrchEntry[] = firstOnly();
  private stoplight: Stoplight = "gray";
  private homeMachine: string | null = null;
  private chats: Record<HostRef, Chat[]> = { station: [], local: [] };
  private missed: Record<HostRef, number> = { station: 0, local: 0 };
  private refreshing: Promise<void> | null = null;
  /** Each orchestrator's last Show sequence; absent until its first view. */
  private showSeqs = new Map<string, number>();
  private tabs: OrchTab[] = [];
  private hover = false;
  private pendingShow: { chatId: string; until: number } | null = null;
  private settings: OrchSettings;
  private lastAutoReopen = new Map<string, number>();
  /** Per orchestrator: the panel last sent to its daemon (sorted ids). */
  private sentPanel = new Map<string, string>();
  /** Per orchestrator: its strip as its daemon's reck.db gives it. */
  private strips = new Map<string, OrchArtifact[]>();
  private stripLoading = new Set<string>();
  /**
   * Until when the home daemon is taken to have no panel or strip routes
   * (it answered 503 or 404: a Mac daemon, an older one). Asked again
   * after that, so a station that gains reck.db is noticed.
   */
  private routesMissingUntil = 0;
  /** A chats list has arrived: before it, a panel would be sent empty. */
  private chatsLoaded = false;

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

  /** The orchestrator last told to the daemon as in front. */
  private toldFront: string | null = null;

  /** The orchestrator last painted: a repaint of the same one is no switch. */
  private frontSeen: string | null = null;

  /** Another window may have been in front since (#332). */
  lostFront(): void {
    this.toldFront = null;
  }

  /** The user clicked in this window: its orchestrator is in front. */
  tellFront(): void {
    if (this.opened) this.reportFront(this.selectedId());
  }

  /** Tell the home daemon which orchestrator is in front, once per switch (#283). */
  private reportFront(id: string): void {
    this.frontSeen = id;
    if (id === this.toldFront) return;
    this.toldFront = id;
    this.deps.api(this.deps.home).setFrontOrchestrator?.(id).catch((e: unknown) => {
      this.toldFront = null; // try again on the next render
      this.frontSeen = null;
      console.warn("[orchestrate] could not tell the daemon which orchestrator is in front", e);
    });
  }

  /** The orchestrator whose chats are shown. */
  private selectedId(): string {
    const want = this.settings.selected ?? FIRST_ORCHESTRATOR_ID;
    // A hidden or closed one has no tab: show the first one that has.
    const shown = (id: string) => this.orchs.some((o) => o.id === id && !o.hidden && !o.closed);
    if (shown(want)) return want;
    if (shown(FIRST_ORCHESTRATOR_ID)) return FIRST_ORCHESTRATOR_ID;
    return this.orchs.find((o) => !o.hidden && !o.closed)?.id ?? FIRST_ORCHESTRATOR_ID;
  }

  /** The orchestrator this window holds among the windows; null outside the view. */
  private held: string | null = null;

  /** Take the first free one of `ids` for this window. */
  private take(ids: string[], jump: boolean): string | null {
    const got = this.deps.claim?.(ids, jump) ?? { id: ids[0] ?? null, show: null };
    if (got.id === null) return null;
    this.held = got.id;
    if (got.show !== null) {
      this.unhide(got.id, got.show);
      this.pendingShow = { chatId: got.show, until: this.now() + SHOW_WAIT_MS };
    }
    return got.id;
  }

  /** This window's orchestrator first, then the others that have a tab. */
  private candidates(): string[] {
    const own = this.selectedId();
    const rest = this.orchs.filter((o) => o.id !== own && !o.hidden && !o.closed).map((o) => o.id);
    return [own, ...rest];
  }

  /** Hold the orchestrator to paint; false when other windows show them all. */
  private hold(jump: boolean): boolean {
    const ids = this.candidates();
    if (ids[0] === this.held) return true;
    const got = this.take(ids, jump);
    if (got === null) return false;
    if (got !== ids[0]) this.settings = { ...this.settings, selected: got };
    return true;
  }

  /** Before opening the view: false when another window came forward instead. */
  takeForOpen(): boolean {
    const ids = this.candidates();
    // Before the list is known, take the remembered one on trust.
    const want = this.settings.selected;
    if (want !== undefined && !this.entry(want)) ids.unshift(want);
    const got = this.take(ids, true);
    if (got === null) return false;
    this.settings = { ...this.settings, selected: got };
    return true;
  }

  /** This window's orchestrator moved to another window: show the next free one. */
  movedOut(): void {
    this.held = null;
    this.render();
  }

  /** May the user switch to this tab? Not to an orchestrator another window shows. */
  maySwitchTo(tabId: string): boolean {
    const id = orchestratorOfTab(tabId);
    return id === null || id === this.held || this.take([id], true) === id;
  }

  /** The name of the orchestrator on screen. */
  shownName(): string {
    return this.current().name;
  }

  shownId(): string {
    return this.selectedId();
  }

  /** Show `id` when the view opens next. */
  preselect(id: string): void {
    this.settings = { ...this.settings, selected: id };
  }

  private current(): OrchEntry {
    return this.orchs.find((o) => o.id === this.selectedId()) ?? this.orchs[0];
  }

  private openBody(id: string, extraArgs: string[]) {
    const base = extraArgs.length > 0 ? { extra_args: extraArgs } : {};
    return id === FIRST_ORCHESTRATOR_ID ? base : { ...base, orchestrator: id };
  }

  private withPane(id: string, paneId: string): void {
    this.orchs = this.orchs.map((o) => (o.id === id ? { ...o, paneId } : o));
  }

  /** Start every orchestrator that is not running and paint the view. */
  async open(): Promise<void> {
    const gen = ++this.gen;
    this.opening = true;
    try {
      const extraArgs = this.deps.launchExtras ? await this.launchExtras() : [];
      if (gen !== this.gen) return;
      const api = this.deps.api(this.deps.home);
      // The first starts at once; the others once the list is known.
      const firstOpen = api.openOrchestrator(this.openBody(FIRST_ORCHESTRATOR_ID, extraArgs));
      firstOpen.catch(() => {}); // read below, once the list is in
      const listed = await this.listOrchestrators(api);
      this.orchs = entriesFromList(listed, this.orchs);
      // A closed orchestrator stays closed until the user opens it.
      const ids = [
        FIRST_ORCHESTRATOR_ID,
        ...this.orchs.filter((o) => o.id !== FIRST_ORCHESTRATOR_ID && !o.closed).map((o) => o.id),
      ];
      const results = await Promise.allSettled([
        firstOpen,
        ...ids.slice(1).map((id) => api.openOrchestrator(this.openBody(id, extraArgs))),
      ]);
      if (gen !== this.gen) return;
      results.forEach((r, i) => {
        if (r.status === "fulfilled") this.withPane(ids[i], r.value.pane_id);
        else if (ids[i] !== FIRST_ORCHESTRATOR_ID) console.warn("[orchestrate] could not start", ids[i], r.reason);
      });
      // The first orchestrator is the one the view cannot do without.
      if (results[0].status === "rejected") throw results[0].reason;
      this.opened = true;
      this.emit();
      this.render();
      await this.refresh();
    } finally {
      if (gen === this.gen) this.opening = false;
    }
  }

  private async listOrchestrators(api: OrchApi) {
    try {
      return (await api.listOrchestrators?.())?.orchestrators ?? [];
    } catch (e) {
      // A daemon with one orchestrator only: the first.
      console.warn("[orchestrate] orchestrator list unavailable", e);
      return [];
    }
  }

  /** Orchestrator `id` as last known, or null. */
  entry(id: string): OrchEntry | null {
    return this.orchs.find((o) => o.id === id) ?? null;
  }

  /** Orchestrator `id`'s chats that are open or asleep, for its close pop-up (#283). */
  chatsToSettle(id: string): CloseRow[] {
    return chatsToSettle(this.entry(id)?.placed ?? [], this.chats);
  }

  /** Close, sleep or leave each chat, on its own machine; the failures, as text. */
  applyChatFates(rows: CloseRow[], fates: Map<string, ChatFate>): Promise<string[]> {
    return applyChatFates(rows, fates, (h) => this.deps.api(h) as unknown as ChatFateApi);
  }

  /** The open orchestrators the user hid, for "Show …" items (#283). */
  hiddenOrchestrators(): { id: string; name: string }[] {
    return this.orchs.filter((o) => o.hidden && !o.closed).map((o) => ({ id: o.id, name: o.name }));
  }

  /** The orchestrators the user closed, for "Open …" items. */
  closedOrchestrators(): { id: string; name: string }[] {
    return this.orchs.filter((o) => o.closed).map((o) => ({ id: o.id, name: o.name }));
  }

  /**
   * Read the list again after it changed here (added, renamed, closed,
   * reopened or deleted), start any open orchestrator without a pane,
   * and repaint.
   */
  async refreshList(): Promise<void> {
    const api = this.deps.api(this.deps.home);
    this.orchs = entriesFromList(await this.listOrchestrators(api), this.orchs);
    if (!this.opened) return;
    const starting = this.orchs.filter((o) => !o.closed && o.paneId === null).map((o) => this.openOne(o.id));
    const results = await Promise.allSettled(starting);
    for (const r of results) if (r.status === "rejected") console.warn("[orchestrate] could not start", r.reason);
    this.render();
  }

  /** Start one orchestrator the view lost, and paint it. */
  private async openOne(id: string): Promise<void> {
    const gen = this.gen;
    const extraArgs = this.deps.launchExtras ? await this.launchExtras() : [];
    const res = await this.deps.api(this.deps.home).openOrchestrator(this.openBody(id, extraArgs));
    if (gen !== this.gen || !this.opened) return;
    this.withPane(id, res.pane_id);
    this.render();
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
    this.held = null;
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
        this.unhideRested(r.value.chats);
        this.chatsLoaded = true;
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

  /** The daemon's view state: every orchestrator, what each placed and asked to show. */
  onView(v: OrchViewMessage, first: boolean): void {
    this.homeMachine = v.machine;
    const next = entriesFromView(v);
    this.unhideNewlyPlaced(next);
    const missing = next.filter((n) => n.paneId === null && !n.closed).map((n) => n.id);
    this.orchs = mergeView(this.orchs, next);
    const stoplight = combinedStoplight(this.orchs);
    const stoplightChanged = stoplight !== this.stoplight;
    this.stoplight = stoplight;
    void first;
    for (const o of this.orchs) this.noteShow(o);
    if (this.opened) {
      // An orchestrator went away: start it again.
      if (!this.opening) for (const id of missing) this.reopen(id);
      this.render();
    }
    if (stoplightChanged || first) this.emit();
  }

  /**
   * A chat an orchestrator places again after the user closed its tab
   * here comes back: with its own chats only, placing is the one way
   * into that panel (#283).
   */
  private unhideNewlyPlaced(next: OrchEntry[]): void {
    for (const n of next) {
      const was = this.orchs.find((o) => o.id === n.id)?.placed ?? [];
      const removing = this.removing.get(n.id);
      for (const id of n.placed) {
        // Still placed in a view sent before the daemon took in the ×.
        if (removing?.has(id)) continue;
        if (!was.includes(id)) this.unhide(n.id, id);
      }
      if (removing) for (const id of removing) if (!n.placed.includes(id)) removing.delete(id);
    }
  }

  /** Per orchestrator: chats taken out of its view that its daemon may still list as placed. */
  private removing = new Map<string, Set<string>>();

  /**
   * Act on an orchestrator's newer Show. The first message about each
   * replays whatever was shown before this satellite was listening; only
   * later Shows are news. A sequence that went backwards means the daemon
   * restarted: begin again.
   */
  private noteShow(o: OrchEntry): void {
    const seq = o.show?.seq ?? 0;
    const last = this.showSeqs.get(o.id);
    if (last === undefined || seq < last) {
      this.showSeqs.set(o.id, seq);
      return;
    }
    if (o.show && seq > last) {
      // Also after a reconnect: a Show issued while the channel was down
      // is still something the user asked to see.
      this.showSeqs.set(o.id, seq);
      if (this.deps.mayShow?.(o.id, o.show.chat_id) === false) return;
      if (!this.select(o.id, false)) return;
      void this.show(o.show.chat_id);
    }
  }

  private reopen(id: string): void {
    const now = this.now();
    if (now - (this.lastAutoReopen.get(id) ?? -Infinity) < REOPEN_MIN_MS) return;
    this.lastAutoReopen.set(id, now);
    const start = id === FIRST_ORCHESTRATOR_ID ? this.open() : this.openOne(id);
    start.catch((e) => console.warn("[orchestrate] could not start the orchestrator again", e));
  }

  /** The chats closed in orchestrator `id`'s view. */
  private hiddenIn(id: string): ReadonlySet<string> {
    return new Set(this.settings.closed?.[id] ?? []);
  }

  private setHidden(id: string, chats: string[]): void {
    const closed = { ...this.settings.closed, [id]: chats.slice(-MAX_CLOSED_TABS) };
    if (chats.length === 0) delete closed[id];
    this.settings = { ...this.settings, closed };
    this.deps.persist(this.settings);
  }

  private unhide(id: string, chatId: string): void {
    const list = this.settings.closed?.[id] ?? [];
    if (list.includes(chatId)) this.setHidden(id, list.filter((c) => c !== chatId));
  }

  /**
   * A closed chat may come back once it has slept or stopped: then it is
   * awake again by a new start, not by the turns someone else drives in
   * it (#343).
   */
  private unhideRested(chats: Chat[]): void {
    const listed = new Set(chats.map((c) => c.id));
    const machines = new Set(chats.map((c) => c.machine));
    const sleeping = new Set(chats.filter((c) => !c.awake || c.state !== "running").map((c) => c.id));
    // The list holds running and asleep chats: one of its machine's that
    // is missing has stopped.
    const rested = (c: string) => sleeping.has(c) || (machines.has(c.split("|")[0]) && !listed.has(c));
    for (const [id, list] of Object.entries(this.settings.closed ?? {})) {
      if (list.some(rested)) this.setHidden(id, list.filter((c) => !rested(c)));
    }
  }

  /** Chats an open orchestrator other than `id` placed. */
  private placedElsewhere(id: string): ReadonlySet<string> {
    // A hidden one has no panel to show them in.
    return new Set(this.orchs.filter((o) => o.id !== id && !o.closed && !o.hidden).flatMap((o) => o.placed));
  }

  /** Show orchestrator `id`'s chats beside it. */
  private select(id: string, paint = true): boolean {
    if (id === this.selectedId()) return true;
    if (!this.orchs.some((o) => o.id === id)) return false;
    if (this.opened && id !== this.held && this.take([id], true) === null) return false;
    this.settings = { ...this.settings, selected: id };
    this.deps.persist(this.settings);
    if (paint) this.render();
    return true;
  }

  private async show(chatId: string): Promise<void> {
    const machine = chatId.split("|")[0];
    if (machine !== this.homeMachine && machine !== this.deps.localMachine()) return;
    this.unhide(this.selectedId(), chatId);
    this.pendingShow = { chatId, until: this.now() + SHOW_WAIT_MS };
    try {
      if (this.opened) await this.refresh();
      else await this.deps.requestOpen();
    } catch (e) {
      console.error("[orchestrate] show failed", e);
    }
  }

  /** What the × on a tab takes out, and of which orchestrator's view; null for an orchestrator's own tab. */
  removable(tabId: string): RemovableChat | null {
    if (orchestratorOfTab(tabId) !== null) return null;
    const tab = this.tabs.find((t) => orchTabId(t.chatId) === tabId);
    if (!tab) return null;
    const cur = this.current();
    return { chatId: tab.chatId, title: tab.title, orchestratorId: cur.id, orchestratorName: cur.name };
  }

  /** The × on a tab in this view: take it out of the view, never close the chat. */
  removeTab(tabId: string): void {
    const chat = this.removable(tabId);
    if (chat) this.removeChat(chat);
  }

  /** Take a chat out of the view it was in when `removable` named it, whichever view shows now. */
  removeChat({ chatId, orchestratorId }: RemovableChat): void {
    const orch = this.orchs.find((o) => o.id === orchestratorId);
    if (!orch) return; // deleted meanwhile, its view with it
    this.setHidden(orch.id, [...(this.settings.closed?.[orch.id] ?? []).filter((c) => c !== chatId), chatId]);
    if (orch.placed.includes(chatId)) {
      this.orchs = this.orchs.map((o) =>
        o.id === orch.id ? { ...o, placed: o.placed.filter((id) => id !== chatId) } : o,
      );
      const pending = this.removing.get(orch.id) ?? new Set<string>();
      this.removing.set(orch.id, pending.add(chatId));
      const api = this.deps.api(this.deps.home);
      const removing =
        orch.id === FIRST_ORCHESTRATOR_ID
          ? api.removeFromOrchestrateView(chatId)
          : api.removeFromOrchestrateView(chatId, orch.id);
      void removing.catch((e) => console.error("[orchestrate] remove from view failed", e));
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
    if (!this.opened || !tree) return;
    // A click on another orchestrator's pinned tab switches to it.
    const switcher = tree.kind === "split" && tree.id === ORCH_SPLIT ? tree.a : tree;
    if (switcher.kind === "leaf" && switcher.id === ORCH_LEAF_LEFT) {
      const id = orchestratorOfTab(switcher.activeTabId);
      if (id !== null && !this.select(id)) this.render();
    }
    if (tree.kind !== "split" || tree.id !== ORCH_SPLIT) return;
    if (tree.ratio === this.settings.ratio) return;
    this.settings = { ...this.settings, ratio: tree.ratio };
    this.deps.persist(this.settings);
  }

  /**
   * "New conversation" on an orchestrator's tab (the shown one when no
   * tab is given): forget its chat and start it fresh.
   */
  async reset(tabId?: string): Promise<void> {
    const id = (tabId !== undefined ? orchestratorOfTab(tabId) : null) ?? this.selectedId();
    if (!(await this.deps.confirmReset())) return;
    const gen = this.gen;
    const api = this.deps.api(this.deps.home);
    await (id === FIRST_ORCHESTRATOR_ID ? api.resetOrchestrator() : api.resetOrchestrator(id));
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

  /**
   * For an orchestrator's pane, the chats whose strips make up its strip:
   * its own chat, then every Claude chat in its view (on either machine).
   * Null for any other pane.
   */
  artifactSourcesFor(paneId: string): OrchStripSource[] | null {
    const o = this.orchs.find((x) => x.paneId === paneId);
    if (!o) return null;
    const tabs = this.panelTabs(o);
    const own: OrchStripSource = {
      host: this.deps.home,
      projectId: ORCHESTRATOR_PROJECT_ID,
      paneId,
      projectTag: "",
      projectName: "",
      title: o.name,
    };
    return [
      own,
      ...tabs
        .filter((t) => t.kind === "claude")
        .map((t) => ({
          host: t.host,
          projectId: t.projectId,
          paneId: t.paneId,
          projectTag: t.projectTag,
          projectName: t.projectName,
          title: t.title,
          chatId: t.chatId,
        })),
    ];
  }

  private buildTabs(o: OrchEntry): OrchTab[] {
    return buildOrchTabs({
      chats: this.chats,
      placed: o.placed,
      hidden: this.hiddenIn(o.id),
      placedElsewhere: this.placedElsewhere(o.id),
      ownChatsOnly: o.ownChatsOnly,
    });
  }

  /** The chats an orchestrator's panel shows. */
  private panelTabs(o: OrchEntry): OrchTab[] {
    return this.opened && o.id === this.current().id
      ? this.tabs
      : this.buildTabs(o);
  }

  /**
   * An orchestrator pane's strip as its daemon's reck.db gives it, or null
   * where the daemon has no strip route (a Mac daemon, an older one): the
   * caller then gathers it from the chats' own strips.
   */
  stripFor(paneId: string): OrchStripArtifact[] | null {
    const o = this.orchs.find((x) => x.paneId === paneId);
    const list = o ? this.strips.get(o.id) : undefined;
    const sources = list ? this.artifactSourcesFor(paneId) : null;
    return list && sources ? chipsFromDaemon(list, sources) : null;
  }

  /**
   * Tells the home daemon what each orchestrator's panel shows (only when
   * it changed) and asks for each one's strip. A daemon without the
   * routes answers an error: its strips are then gathered here, as before.
   */
  private syncDaemon(): void {
    if (!this.chatsLoaded || this.now() < this.routesMissingUntil) return;
    const missing = (e: unknown): boolean => {
      const status = (e as { status?: number } | null)?.status;
      if (status !== 503 && status !== 404) return false;
      this.routesMissingUntil = this.now() + ROUTES_RECHECK_MS;
      return true;
    };
    const api = this.deps.api(this.deps.home);
    for (const o of this.orchs.filter((e) => e.paneId && !e.closed && !e.hidden && !this.deps.shownElsewhere?.(e.id))) {
      const target = o.id === FIRST_ORCHESTRATOR_ID ? undefined : o.id;
      const ids = this.panelTabs(o).map((t) => t.chatId);
      const key = [...ids].sort().join("\n");
      if (api.putOrchestratorPanel && this.sentPanel.get(o.id) !== key) {
        this.sentPanel.set(o.id, key);
        api.putOrchestratorPanel(ids, target).catch((e: unknown) => {
          // Sent again on the next change, or after the recheck time.
          missing(e);
          this.sentPanel.delete(o.id);
        });
      }
      if (!api.orchestratorArtifacts || this.stripLoading.has(o.id)) continue;
      this.stripLoading.add(o.id);
      api
        .orchestratorArtifacts(target)
        .then((r) => {
          const before = JSON.stringify(this.strips.get(o.id) ?? null);
          this.strips.set(o.id, r.artifacts ?? []);
          if (JSON.stringify(r.artifacts ?? []) !== before) this.deps.onStrip?.();
        })
        .catch((e: unknown) => {
          missing(e);
          if (this.strips.delete(o.id)) this.deps.onStrip?.();
        })
        .finally(() => this.stripLoading.delete(o.id));
    }
  }

  /** The project a pane shown in this view belongs to. */
  projectIdForPane(paneId: string): string | null {
    if (this.orchs.some((o) => o.paneId === paneId)) return ORCHESTRATOR_PROJECT_ID;
    return this.tabs.find((t) => t.paneId === paneId)?.projectId ?? null;
  }

  private emit(): void {
    this.deps.onState?.({ open: this.opened, stoplight: this.stoplight });
  }

  private render(): void {
    const pinned = pinnedOf(this.orchs);
    if (!this.opened || pinned.length === 0) return;
    if (!this.hold(false)) {
      this.deps.leave?.();
      return;
    }
    const cur = this.current();
    if (cur.id !== this.frontSeen) this.reportFront(cur.id);
    const built = this.buildTabs(cur);
    this.tabs = applyFrozenOrder(
      built,
      this.tabs.map((t) => t.chatId),
      this.hover,
    );
    const current = this.deps.getTree();
    // Only a tree this view built says anything about its own layout.
    const mine = current && (current.id === ORCH_SPLIT || current.id === ORCH_LEAF_LEFT);
    let tree = buildOrchTree({
      orchestrators: pinned,
      selected: cur.id,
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
    this.syncDaemon();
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
