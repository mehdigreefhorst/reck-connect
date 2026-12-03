// The summaries panel: a chat's stored summaries, newest first, opened
// from the corner button of a Claude pane. Anchored left of the corner
// stack. A summary is markdown, rendered by the same renderer (and
// sanitising) as the History overlay's assistant text.
import type { ApiClient } from "@client-core/api/client";
import type { ChatSummary } from "@proto/proto";
import { createMarkdownRenderer, type MarkdownRenderer } from "../viewer/MarkdownRenderer";

/** How many summaries one request asks for. */
export const SUMMARIES_PAGE = 20;
/** How often the panel re-reads while a summary is being written. */
const WRITING_POLL_MS = 3000;

export interface SummariesPanelOptions {
  anchor: HTMLElement;
  chatId: string;
  api: Pick<ApiClient, "getChatSummaries" | "summarizeNow">;
  onClose(): void;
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
    this.root?.remove();
    this.md?.dispose();
    this.md = null;
    this.root = this.list = this.status = null;
    this.entries = [];
  }

  private onKey = (e: KeyboardEvent): void => {
    if (e.key !== "Escape" || !this.root) return;
    e.stopPropagation();
    this.close();
  };

  private build(): void {
    const root = el("div", "summaries-panel");
    root.setAttribute("role", "dialog");
    root.setAttribute("aria-label", "Chat summaries");
    // Clicks inside the panel stay in it: a placeholder or sleeping pane
    // beneath must not resume.
    root.addEventListener("click", (e) => e.stopPropagation());
    root.addEventListener("mousedown", (e) => e.stopPropagation());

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

  private async reload(): Promise<void> {
    const gen = this.generation;
    try {
      const res = await this.opts.api.getChatSummaries(this.opts.chatId, { limit: SUMMARIES_PAGE });
      if (gen !== this.generation) return;
      this.entries = res.summaries;
      this.hasMore = res.summaries.length === SUMMARIES_PAGE;
      this.writing = res.writing;
      this.render();
    } catch (e) {
      if (gen !== this.generation) return;
      this.showError(e);
    }
    this.schedulePoll();
  }

  private async maybeLoadOlder(): Promise<void> {
    const list = this.list;
    if (!list || !this.hasMore || this.loadingOlder || this.entries.length === 0) return;
    if (list.scrollTop + list.clientHeight < list.scrollHeight - 24) return;
    const gen = this.generation;
    this.loadingOlder = true;
    try {
      const before = this.entries[this.entries.length - 1].at;
      const res = await this.opts.api.getChatSummaries(this.opts.chatId, { before, limit: SUMMARIES_PAGE });
      if (gen !== this.generation) return;
      this.entries = [...this.entries, ...res.summaries];
      this.hasMore = res.summaries.length === SUMMARIES_PAGE;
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
      await this.opts.api.summarizeNow(this.opts.chatId);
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
    this.status.replaceChildren(el("div", "summaries-error", `Could not load summaries: ${(e as Error)?.message ?? e}`));
  }

  private render(): void {
    if (!this.list || !this.status) return;
    this.status.replaceChildren();
    if (this.writing) this.status.appendChild(el("div", "summaries-writing", "Writing summary…"));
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
    const items = this.entries.map((s) => renderEntry(s));
    this.list.replaceChildren(...items.map((i) => i.item));
    items.forEach(({ body }, i) => md.mount(body, md.render(this.entries[i].text)));
  }
}

function renderEntry(s: ChatSummary): { item: HTMLElement; body: HTMLElement } {
  const item = el("article", "summaries-entry");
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
