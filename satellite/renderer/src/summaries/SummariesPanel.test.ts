// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type { ChatSummary, ChatSummariesResponse } from "@proto/proto";
import { SummariesPanel, SUMMARIES_PAGE, LOADING_SKELETON_ROWS, clearSummariesCache } from "./SummariesPanel";
import { createTranscriptView } from "../transcript/TranscriptView";

function entry(i: number, over: Partial<ChatSummary> = {}): ChatSummary {
  return {
    at: new Date(Date.UTC(2026, 11, 3, 10, 0) - i * 60_000).toISOString().replace(".000", ""),
    trigger: "settle",
    kind: "summary",
    text: `summary ${i}`,
    ...over,
  };
}

function fakeApi(pages: ChatSummariesResponse[]) {
  const calls: Array<{ chatId: string; opts?: { before?: string; limit?: number } }> = [];
  let i = 0;
  return {
    calls,
    getChatSummaries: vi.fn(async (chatId: string, opts?: { before?: string; limit?: number }) => {
      calls.push({ chatId, opts });
      return pages[Math.min(i++, pages.length - 1)];
    }),
    summarizeNow: vi.fn(async () => ({ started: true })),
  };
}

const flush = () => new Promise((r) => setTimeout(r, 0));

describe("SummariesPanel", () => {
  let anchor: HTMLElement;
  beforeEach(() => {
    anchor = document.createElement("div");
    document.body.appendChild(anchor);
  });
  afterEach(() => {
    anchor.remove();
    clearSummariesCache();
  });

  it("renders newest first with time, outcome and text", async () => {
    const api = fakeApi([
      { summaries: [entry(0, { outcome: "finished", trigger: "report" })], writing: false },
      { summaries: [entry(1, { kind: "excerpt" })], writing: false },
    ]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    const items = anchor.querySelectorAll(".summaries-entry");
    expect(items).toHaveLength(2);
    expect(items[0].querySelector(".summaries-text")?.textContent?.trim()).toBe("summary 0");
    expect(items[0].querySelector(".summaries-outcome")?.textContent).toBe("finished");
    expect(items[0].querySelector("time")?.getAttribute("datetime")).toBe(entry(0).at);
    expect(items[1].querySelector(".summaries-excerpt")).not.toBeNull();
    expect(items[0].querySelector(".summaries-excerpt")).toBeNull();
    expect(api.calls[0]).toEqual({ chatId: "c1", opts: { limit: 1 } });
    panel.dispose();
  });

  it("never turns raw HTML in a summary into elements", async () => {
    const api = fakeApi([{ summaries: [entry(0, { text: '<img src=x onerror="alert(1)">' })], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector("img")).toBeNull();
    expect(anchor.querySelector("[onerror]")).toBeNull();
    expect(anchor.querySelector(".summaries-text")?.textContent).toContain('<img src=x onerror="alert(1)">');
    panel.dispose();
  });

  it("renders a summary's markdown like the History overlay", async () => {
    const text = "**Done.**\n\n| File | Change |\n|---|---|\n| a.go | fixed |\n\nDecisions for you:\n- merge it\n- deploy";
    const api = fakeApi([{ summaries: [entry(0, { text })], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    const body = anchor.querySelector(".summaries-text");
    expect(body?.classList.contains("transcript-md")).toBe(true);
    expect(body?.querySelector("strong")?.textContent).toBe("Done.");
    expect(body?.querySelectorAll("table td").length).toBe(2);
    expect(Array.from(body?.querySelectorAll("li") ?? []).map((li) => li.textContent)).toEqual(["merge it", "deploy"]);
    panel.dispose();
  });

  it("loads the latest first, then the next 9, then older ones 10 at a time", async () => {
    const latest = entry(0);
    const next = Array.from({ length: 9 }, (_, i) => entry(i + 1));
    const older = Array.from({ length: SUMMARIES_PAGE }, (_, i) => entry(i + 10));
    const api = fakeApi([
      { summaries: [latest], writing: false },
      { summaries: next, writing: false },
      { summaries: older, writing: false },
      { summaries: [entry(20)], writing: false },
    ]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    await flush();
    expect(api.calls.map((c) => c.opts)).toEqual([{ limit: 1 }, { before: latest.at, limit: 9 }]);
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(10);
    expect(anchor.querySelector(".skeleton")).toBeNull();
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    await flush();
    expect(api.calls[2].opts).toEqual({ before: next[8].at, limit: SUMMARIES_PAGE });
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(20);
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    await flush();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(21);
    // A short page was the last one: no further calls.
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    await flush();
    expect(api.calls).toHaveLength(4);
    panel.dispose();
  });

  it("shows a skeleton at once, then the latest summary with skeleton rows under it", async () => {
    let releaseFirst!: () => void;
    let releaseNext!: () => void;
    const calls: Array<{ limit?: number }> = [];
    const api = {
      getChatSummaries: vi.fn((_c: unknown, opts?: { before?: string; limit?: number }) => {
        calls.push({ limit: opts?.limit });
        return new Promise<ChatSummariesResponse>((resolve) => {
          if (calls.length === 1) releaseFirst = () => resolve({ summaries: [entry(0)], writing: false });
          else releaseNext = () => resolve({ summaries: [entry(1)], writing: false });
        });
      }),
      summarizeNow: vi.fn(async () => ({ started: true })),
    };
    const panel = new SummariesPanel({ anchor, chat: { session: "s1" }, api, onClose: () => {} });
    panel.toggle();
    // Synchronously, before any response: the panel and its skeleton.
    expect(anchor.querySelector(".summaries-panel")).not.toBeNull();
    expect(anchor.querySelector(".summaries-panel .skeleton.skeleton--turns")).not.toBeNull();
    expect(calls).toEqual([{ limit: 1 }]);
    expect(api.getChatSummaries.mock.calls[0][0]).toEqual({ session: "s1" });
    releaseFirst();
    await flush();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(1);
    expect(anchor.querySelector(".summaries-list .skeleton")).not.toBeNull();
    releaseNext();
    await flush();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(2);
    expect(anchor.querySelector(".skeleton")).toBeNull();
    panel.dispose();
  });

  it("reopening shows the cached list at once and refreshes behind it", async () => {
    const api = fakeApi([
      { summaries: [entry(0)], writing: false },
      { summaries: [entry(1)], writing: false },
    ]);
    const first = new SummariesPanel({ anchor, chat: "c1", cacheKey: "station|c1", api, onClose: () => {} });
    await first.open();
    await flush();
    first.close();
    const slow = {
      getChatSummaries: vi.fn(() => new Promise<ChatSummariesResponse>(() => {})),
      summarizeNow: vi.fn(async () => ({ started: true })),
    };
    const again = new SummariesPanel({ anchor, chat: "c1", cacheKey: "station|c1", api: slow, onClose: () => {} });
    again.toggle();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(2);
    expect(anchor.querySelector(".skeleton")).toBeNull();
    expect(slow.getChatSummaries).toHaveBeenCalledTimes(1);
    again.dispose();
  });

  it("an error replaces the skeleton, and keeps cached entries", async () => {
    const failing = {
      getChatSummaries: vi.fn(async () => {
        throw new Error("404 Not Found: chat not found");
      }),
      summarizeNow: vi.fn(async () => ({ started: true })),
    };
    const panel = new SummariesPanel({ anchor, chat: { pane: "p" }, api: failing, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-error")?.textContent).toContain("chat not found");
    expect(anchor.querySelector(".skeleton")).toBeNull();
    panel.dispose();

    // The next 9 fail after the latest arrived: no skeleton rows left.
    let n = 0;
    const halfway = {
      getChatSummaries: vi.fn(async () => {
        if (n++ === 0) return { summaries: [entry(0)], writing: false };
        throw new Error("network down");
      }),
      summarizeNow: vi.fn(async () => ({ started: true })),
    };
    const p2 = new SummariesPanel({ anchor, chat: "c1", api: halfway, onClose: () => {} });
    await p2.open();
    expect(anchor.querySelector(".summaries-error")).not.toBeNull();
    expect(anchor.querySelector(".skeleton")).toBeNull();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(1);
    p2.dispose();

    // Cached entries stay under the error.
    const ok = fakeApi([{ summaries: [entry(0)], writing: false }, { summaries: [entry(1)], writing: false }]);
    const p3 = new SummariesPanel({ anchor, chat: "c1", cacheKey: "k", api: ok, onClose: () => {} });
    await p3.open();
    p3.close();
    const p4 = new SummariesPanel({ anchor, chat: "c1", cacheKey: "k", api: failing, onClose: () => {} });
    await p4.open();
    expect(anchor.querySelector(".summaries-error")).not.toBeNull();
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(2);
    expect(anchor.querySelector(".skeleton")).toBeNull();
    p4.dispose();
  });

  it("keeps clicks, keys and scrolling in the panel away from a sleeping pane", async () => {
    const onWake = vi.fn();
    const view = createTranscriptView({ host: anchor, onClose: () => {}, sleeping: { onWake } });
    view.render([{ role: "assistant", blocks: [{ kind: "text", text: "hello" }] } as never], 0);
    const outside = vi.fn();
    for (const type of ["click", "mousedown", "mouseup", "pointerdown", "pointerup", "dblclick", "wheel", "keydown", "keyup", "keypress"]) {
      anchor.addEventListener(type, outside);
    }
    const api = fakeApi([{ summaries: [entry(0)], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    await flush();
    const now = anchor.querySelector<HTMLButtonElement>(".summaries-now")!;
    now.focus();
    now.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    now.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    now.click();
    // Typing while a panel button has the focus.
    now.dispatchEvent(new KeyboardEvent("keydown", { key: "f", bubbles: true }));
    now.dispatchEvent(new KeyboardEvent("keydown", { key: "i", bubbles: true }));
    anchor.querySelector<HTMLElement>(".summaries-entry")!.click();
    anchor.querySelector(".summaries-list")!.dispatchEvent(new WheelEvent("wheel", { bubbles: true, deltaY: 40 }));
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    anchor.querySelector<HTMLButtonElement>(".summaries-close")!.click();
    expect(onWake).not.toHaveBeenCalled();
    expect(outside).not.toHaveBeenCalled();
    view.dispose();
  });

  it('shows "Writing summary…" while writing', async () => {
    const api = fakeApi([{ summaries: [], writing: true }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-writing")?.textContent).toBe("Writing summary…");
    panel.dispose();
  });

  it("shows an empty state", async () => {
    const api = fakeApi([{ summaries: [], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-empty")?.textContent).toContain("No summaries yet");
    expect(anchor.querySelector(".summaries-writing")).toBeNull();
    panel.dispose();
  });

  it('"Summarise now" calls summarizeNow and shows writing', async () => {
    const api = fakeApi([{ summaries: [], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    anchor.querySelector<HTMLButtonElement>(".summaries-now")!.click();
    await flush();
    expect(api.summarizeNow).toHaveBeenCalledWith("c1");
    expect(anchor.querySelector(".summaries-writing")).not.toBeNull();
    panel.dispose();
  });

  it("Esc and a second click close it", async () => {
    const api = fakeApi([{ summaries: [entry(0)], writing: false }]);
    const onClose = vi.fn();
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose });
    await panel.open();
    expect(panel.isOpen).toBe(true);
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(anchor.querySelector(".summaries-panel")).toBeNull();

    // The corner button toggles: open, then a second click closes.
    await panel.open();
    panel.toggle();
    expect(onClose).toHaveBeenCalledTimes(2);
    expect(panel.isOpen).toBe(false);
    panel.dispose();
  });
  it("a click outside closes it, without reaching a sleeping pane under it", async () => {
    const onWake = vi.fn();
    const view = createTranscriptView({ host: anchor, onClose: () => {}, sleeping: { onWake } });
    view.render([{ role: "assistant", blocks: [{ kind: "text", text: "hello" }] } as never], 0);
    const api = fakeApi([{ summaries: [entry(0)], writing: false }]);
    const onClose = vi.fn();
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose });
    await panel.open();
    await flush();

    // Inside the panel: stays open.
    const inside = anchor.querySelector<HTMLElement>(".summaries-entry")!;
    inside.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    inside.click();
    expect(panel.isOpen).toBe(true);

    // On the sleeping pane beside it: closes, and the click does not wake it.
    const pane = anchor.querySelector<HTMLElement>(".transcript-view, .transcript, [class*=transcript]") ?? anchor;
    pane.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    pane.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    pane.click();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(panel.isOpen).toBe(false);
    expect(onWake).not.toHaveBeenCalled();

    // The swallow is one click only: the next click reaches the pane.
    pane.click();
    expect(onWake).toHaveBeenCalledTimes(1);
    view.dispose();
  });

  it("a click elsewhere in the window closes it and still does its own job", async () => {
    const other = document.createElement("button");
    document.body.appendChild(other);
    const clicked = vi.fn();
    other.addEventListener("click", clicked);
    const api = fakeApi([{ summaries: [entry(0)], writing: false }]);
    const onClose = vi.fn();
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose });
    await panel.open();
    other.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    other.click();
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(clicked).toHaveBeenCalledTimes(1);
    other.remove();
  });

  it("a click on the corner button is left to its toggle", async () => {
    const btn = document.createElement("button");
    btn.className = "pane-controls-summaries";
    anchor.appendChild(btn);
    const api = fakeApi([{ summaries: [entry(0)], writing: false }]);
    const onClose = vi.fn();
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose });
    await panel.open();
    btn.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
    expect(onClose).not.toHaveBeenCalled();
    expect(panel.isOpen).toBe(true);
    panel.dispose();
  });
  it("while loading, the skeleton fills the panel at its full height", async () => {
    let resolve!: (r: ChatSummariesResponse) => void;
    const api = {
      getChatSummaries: vi.fn(() => new Promise<ChatSummariesResponse>((r) => (resolve = r))),
      summarizeNow: vi.fn(async () => ({ started: true })),
    };
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    void panel.open();
    const root = anchor.querySelector<HTMLElement>(".summaries-panel")!;
    expect(root.classList.contains("summaries-loading")).toBe(true);
    const rows = anchor.querySelectorAll(".summaries-list > * > *, .summaries-list [class*=skeleton] > *");
    expect(rows.length).toBeGreaterThanOrEqual(LOADING_SKELETON_ROWS);
    resolve({ summaries: [entry(0)], writing: false });
    await flush();
    expect(root.classList.contains("summaries-loading")).toBe(false);
    panel.dispose();
  });
});

describe("SummariesPanel: an entry opens its full view (#281)", () => {
  let anchor: HTMLElement;
  beforeEach(() => {
    anchor = document.createElement("div");
    document.body.appendChild(anchor);
  });
  afterEach(() => {
    anchor.remove();
    clearSummariesCache();
  });

  it("clicking an entry hands it to onOpenEntry; a click on a link in it does not", async () => {
    const api = fakeApi([
      { summaries: [entry(0, { outcome: "finished", trigger: "report", text: "see [x](https://example.com)" })], writing: false },
      { summaries: [], writing: false },
    ]);
    const onOpenEntry = vi.fn();
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {}, onOpenEntry });
    await panel.open();
    await flush();
    const item = anchor.querySelector<HTMLElement>(".summaries-entry")!;
    expect(item.classList.contains("summaries-entry-open")).toBe(true);
    expect(item.title).toMatch(/Sent and Reply/);
    item.querySelector("a")?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(onOpenEntry).not.toHaveBeenCalled();
    item.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    expect(onOpenEntry).toHaveBeenCalledWith(expect.objectContaining({ text: "see [x](https://example.com)" }));
    item.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    expect(onOpenEntry).toHaveBeenCalledTimes(2);
    panel.dispose();
  });

  it("without onOpenEntry an entry is not clickable", async () => {
    const api = fakeApi([{ summaries: [entry(0)], writing: false }, { summaries: [], writing: false }]);
    const panel = new SummariesPanel({ anchor, chat: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-entry")!.classList.contains("summaries-entry-open")).toBe(false);
    panel.dispose();
  });
});
