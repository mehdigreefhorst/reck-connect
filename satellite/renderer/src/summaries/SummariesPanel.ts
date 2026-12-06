// The summaries panel: a chat's stored summaries, newest first, opened
// from the corner button of a Claude pane. Anchored left of the corner
// stack. A summary is markdown, rendered by the same renderer (and
// sanitising) as the History overlay's assistant text.
//
// Loading: the panel opens at once with a skeleton. The latest summary is
// fetched alone and shown first, then the next NEXT_PAGE behind it (skeleton
// rows hold their place), then older ones a page at a time on scroll. Each
// chat's list is cached, so reopening shows it at once and refreshes.
import type { ApiClient, ChatRef } from "@client-core/api/client";
import type { ChatSummary } from "@proto/proto";
import { createMarkdownRenderer, type MarkdownRenderer } from "../viewer/MarkdownRenderer";
import { createSkeleton } from "../ui/skeleton";

/** How many older summaries one scroll to the end asks for. */
export const SUMMARIES_PAGE = 10;
/** The ones fetched right after the latest. */
const NEXT_PAGE = 9;
/** Skeleton rows while nothing has loaded: enough to fill the panel at its
 *  full height (the list clips the rest). */
export const LOADING_SKELETON_ROWS = 6;
/** Skeleton rows standing in for those. */
const NEXT_SKELETON_ROWS = 2;
/** How often the panel re-reads while a summary is being written. */
const WRITING_POLL_MS = 3000;
/** Events that must not reach the pane under the panel (a sleeping pane
 *  wakes on a click or a keystroke). */
const SWALLOWED_EVENTS = [
  "click", "dblclick", "auxclick", "contextmenu",
  "mousedown", "mouseup", "pointerdown", "pointerup",
  "touchstart", "touchend", "wheel",
  "keydown", "keyup", "keypress",
] as const;

export interface SummariesPanelOptions {
  anchor: HTMLElement;
  /** The chat, by chat id or by its session or pane. */
  chat: ChatRef;
  /** Key of this chat's cached list; no caching without it. */
  cacheKey?: string;
  api: Pick<ApiClient, "getChatSummaries" | "summarizeNow">;
  onClose(): void;
  /** Open an entry's full view: the summary with the turn's Sent and Reply,
   *  as a ⌘-clicked notice line opens a report (#281). */
  onOpenEntry?(s: ChatSummary): void;
}

/** Each chat's last loaded list, for instant reopening. */
const cache = new Map<string, ChatSummary[]>();

/** Forget every cached list (tests). */
export function clearSummariesCache(): void {
  cache.clear();
}

const OUTCOME_LABEL: Record<string, string> = {
  finished: "finished",
  failed: "failed",
};
const TRIGGER_LABEL: Record<string, string> = {
  report: "reported",
  settle: "settled",
  now: "asked for",
};

function formatTime(at: string): string {
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return at;
  return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls: string, text?: string): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  node.className = cls;
  if (text !== undefined) node.textContent = text;
  return node;
}

/** Stop the mousedown and click that follow a dismissing pointerdown. */
function swallowNextClick(): void {
  const stop = (e: Event): void => {
    e.stopPropagation();
    e.preventDefault();
  };
  const done = (): void => {
    document.removeEventListener("mousedown", stop, true);
    document.removeEventListener("click", stopClick, true);
  };
  const stopClick = (e: Event): void => {
    stop(e);
    done();
  };
  document.addEventListener("mousedown", stop, true);
  document.addEventListener("click", stopClick, true);
  // A press that never becomes a click (a drag) must not eat a later one.
  setTimeout(done, 1000);
}

export class SummariesPanel {
  private root: HTMLElement | null = null;
  private list: HTMLElement | null = null;
  private status: HTMLElement | null = null;
  private entries: ChatSummary[] = [];
  private writing = false;
  private hasMore = false;
  private loadingOlder = false;
  private poll: ReturnType<typeof setTimeout> | null = null;
  private generation = 0;
  private md: MarkdownRenderer | null = null;
  /** The entries after the first are still on their way. */
  private loadingNext = false;
  private loaded = false;
  /** The last load failed: the error shows, never a skeleton. */
  private error: string | null = null;

  constructor(private readonly opts: SummariesPanelOptions) {}

  get isOpen(): boolean {
    return this.root !== null;
  }

  /** Open, or close when already open (the corner button's click). */
  toggle(): void {
    if (this.isOpen) this.close();
    else void this.open();
  }

  async open(): Promise<void> {
    if (this.root) return;
    this.generation++;
    this.build();
    document.addEventListener("keydown", this.onKey, true);
    document.addEventListener("pointerdown", this.onPointerDown, true);
    const cached = this.opts.cacheKey ? cache.get(this.opts.cacheKey) : undefined;
    if (cached) {
      this.entries = cached;
      this.loaded = true;
    }
    this.render();
    await this.reload();
  }

  close(): void {
    if (!this.root) return;
    this.teardown();
    this.opts.onClose();
  }

  dispose(): void {
    this.teardown();
  }

  private teardown(): void {
    this.generation++;
    this.stopPoll();
    document.removeEventListener("keydown", this.onKey, true);
    document.removeEventListener("pointerdown", this.onPointerDown, true);
    this.root?.remove();
    this.md?.dispose();
    this.md = null;
    this.root = this.list = this.status = null;
    this.entries = [];
    this.error = null;
    this.loaded = false;
    this.loadingNext = false;
  }

  private onKey = (e: KeyboardEvent): void => {
    if (e.key !== "Escape" || !this.root) return;
    e.stopPropagation();
    this.close();
  };

  /** A press outside the panel closes it, like Esc and ×. The corner
   *  button is left to its own toggle. A press on the pane under the panel
   *  only closes: its click is swallowed, so a sleeping pane does not wake
   *  (or a live one take focus) on the click that dismissed the panel. */
  private onPointerDown = (e: PointerEvent | MouseEvent): void => {
    const root = this.root;
    const target = e.target;
    if (!root || !(target instanceof Node)) return;
    if (root.contains(target)) return;
    if (target instanceof Element && target.closest(".pane-controls-summaries")) return;
    if (this.opts.anchor.contains(target)) swallowNextClick();
    this.close();
  };

  private build(): void {
    const root = el("div", "summaries-panel");
    root.setAttribute("role", "dialog");
    root.setAttribute("aria-label", "Chat summaries");
    // Pointer and key events inside the panel stay in it: a placeholder
    // or sleeping pane beneath must not resume. (The panel's own Escape
    // listener runs in the capture phase on the document, before this.)
    for (const type of SWALLOWED_EVENTS) root.addEventListener(type, (e) => e.stopPropagation());

    const header = el("div", "summaries-header");
    header.appendChild(el("span", "summaries-title", "Summaries"));
    const now = el("button", "summaries-now", "Summarise now");
    now.type = "button";
    now.addEventListener("click", () => void this.summariseNow());
    header.appendChild(now);
    const closeBtn = el("button", "summaries-close icon-btn", "×");
    closeBtn.type = "button";
    closeBtn.title = "Close (Esc)";
    closeBtn.addEventListener("click", () => this.close());
    header.appendChild(closeBtn);

    const status = el("div", "summaries-status");
    const list = el("div", "summaries-list");
    list.addEventListener("scroll", () => void this.maybeLoadOlder());

    root.append(header, status, list);
    this.opts.anchor.appendChild(root);
    this.root = root;
    this.list = list;
    this.status = status;
  }

  /** The latest summary first, then the next NEXT_PAGE behind it. */
  private async reload(): Promise<void> {
    const gen = this.generation;
    try {
      const first = await this.opts.api.getChatSummaries(this.opts.chat, { limit: 1 });
      if (gen !== this.generation) return;
      this.error = null;
      const latest = first.summaries[0];
      this.writing = first.writing;
      this.loaded = true;
      if (!latest) {
        this.entries = [];
        this.hasMore = false;
        this.store();
        this.render();
      } else {
        // Keep what the cache had under the new latest until the rest
        // arrives; skeleton rows when there was nothing.
        const older = this.entries.filter((e) => e.at < latest.at);
        this.entries = [latest, ...older];
        this.loadingNext = older.length === 0;
        this.render();
        const next = await this.opts.api.getChatSummaries(this.opts.chat, { before: latest.at, limit: NEXT_PAGE });
        if (gen !== this.generation) return;
        this.entries = [latest, ...next.summaries];
        this.hasMore = next.summaries.length === NEXT_PAGE;
        this.loadingNext = false;
        this.store();
        this.render();
      }
    } catch (e) {
      if (gen !== this.generation) return;
      this.loadingNext = false;
      this.error = errorText(e);
      this.render();
    }
    this.schedulePoll();
  }

  private store(): void {
    if (this.opts.cacheKey) cache.set(this.opts.cacheKey, this.entries);
  }

  private async maybeLoadOlder(): Promise<void> {
    const list = this.list;
    if (!list || !this.hasMore || this.loadingOlder || this.loadingNext || this.entries.length === 0) return;
    if (list.scrollTop + list.clientHeight < list.scrollHeight - 24) return;
    const gen = this.generation;
    this.loadingOlder = true;
    try {
      const before = this.entries[this.entries.length - 1].at;
      const res = await this.opts.api.getChatSummaries(this.opts.chat, { before, limit: SUMMARIES_PAGE });
      if (gen !== this.generation) return;
      this.entries = [...this.entries, ...res.summaries];
      this.hasMore = res.summaries.length === SUMMARIES_PAGE;
      this.store();
      this.render();
    } catch (e) {
      if (gen === this.generation) this.showError(e);
    } finally {
      this.loadingOlder = false;
    }
  }

  private async summariseNow(): Promise<void> {
    const gen = this.generation;
    this.writing = true;
    this.render();
    try {
      await this.opts.api.summarizeNow(this.opts.chat);
    } catch (e) {
      if (gen !== this.generation) return;
      // 409: one is being written already — keep showing that.
      const status = (e as { status?: number }).status;
      if (status !== 409) {
        this.writing = false;
        this.render();
        this.showError(e);
        return;
      }
    }
    if (gen === this.generation) this.schedulePoll();
  }

  private schedulePoll(): void {
    this.stopPoll();
    if (!this.writing || !this.root) return;
    this.poll = setTimeout(() => void this.reload(), WRITING_POLL_MS);
  }

  private stopPoll(): void {
    if (this.poll) clearTimeout(this.poll);
    this.poll = null;
  }

  private showError(e: unknown): void {
    if (!this.status) return;
    this.status.replaceChildren(el("div", "summaries-error", errorText(e)));
  }

  private render(): void {
    if (!this.list || !this.status) return;
    this.status.replaceChildren();
    if (this.error) this.status.appendChild(el("div", "summaries-error", this.error));
    if (this.writing) this.status.appendChild(el("div", "summaries-writing", "Writing summary…"));
    // An error replaces the skeleton; cached entries stay under it.
    const failedEmpty = this.error !== null && this.entries.length === 0;
    this.root?.classList.toggle("summaries-loading", !this.loaded && !failedEmpty);
    if (failedEmpty) {
      this.list.replaceChildren();
      return;
    }
    if (!this.loaded) {
      this.list.replaceChildren(entrySkeleton(LOADING_SKELETON_ROWS));
      return;
    }
    if (this.entries.length === 0 && !this.writing) {
      this.list.replaceChildren(
        el("div", "summaries-empty", "No summaries yet. A chat writes one when it settles, or use Summarise now."),
      );
      return;
    }
    // Markdown is mounted after the entry is in the document: the
    // renderer's enhancement passes skip a detached container.
    this.md ??= createMarkdownRenderer({ imagesUnsupportedHost: true });
    const md = this.md;
    const items = this.entries.map((s) => renderEntry(s, this.opts.onOpenEntry));
    this.list.replaceChildren(...items.map((i) => i.item));
    if (this.loadingNext) this.list.appendChild(entrySkeleton(NEXT_SKELETON_ROWS));
    items.forEach(({ body }, i) => md.mount(body, md.render(this.entries[i].text)));
  }
}

function errorText(e: unknown): string {
  return `Could not load summaries: ${(e as Error)?.message ?? e}`;
}

function renderEntry(s: ChatSummary, onOpen?: (s: ChatSummary) => void): { item: HTMLElement; body: HTMLElement } {
  const item = el("article", "summaries-entry");
  if (onOpen) {
    item.classList.add("summaries-entry-open");
    item.tabIndex = 0;
    item.title = "Open with its Sent and Reply";
    // A link in the summary keeps its own click.
    item.addEventListener("click", (e) => {
      if (e.target instanceof Element && e.target.closest("a")) return;
      onOpen(s);
    });
    item.addEventListener("keydown", (e) => {
      if (e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      onOpen(s);
    });
  }
  const meta = el("div", "summaries-meta");
  const time = el("time", "summaries-time", formatTime(s.at));
  time.setAttribute("datetime", s.at);
  meta.appendChild(time);
  const chip = OUTCOME_LABEL[s.outcome ?? ""] ?? TRIGGER_LABEL[s.trigger] ?? s.trigger;
  const outcome = el("span", "summaries-outcome", chip);
  if (s.outcome) outcome.dataset.outcome = s.outcome;
  meta.appendChild(outcome);
  if (s.kind === "excerpt") {
    const marker = el("span", "summaries-excerpt", "excerpt");
    marker.title = "No summary could be written; this is the start and end of the last reply.";
    meta.appendChild(marker);
  }
  const body = el("div", "summaries-text transcript-md");
  item.append(meta, body);
  return { item, body };
}

/** Placeholder entries: the shared skeleton's "turns" rows (a short meta
 *  bar over text lines) are the shape of a summary. */
function entrySkeleton(rows: number): HTMLElement {
  return createSkeleton({ rows, label: "Loading summaries", variant: "turns" });
}
