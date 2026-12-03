// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type { ChatSummary, ChatSummariesResponse } from "@proto/proto";
import { SummariesPanel, SUMMARIES_PAGE } from "./SummariesPanel";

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
  });

  it("renders newest first with time, outcome and text", async () => {
    const api = fakeApi([{ summaries: [entry(0, { outcome: "finished", trigger: "report" }), entry(1, { kind: "excerpt" })], writing: false }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    const items = anchor.querySelectorAll(".summaries-entry");
    expect(items).toHaveLength(2);
    expect(items[0].querySelector(".summaries-text")?.textContent?.trim()).toBe("summary 0");
    expect(items[0].querySelector(".summaries-outcome")?.textContent).toBe("finished");
    expect(items[0].querySelector("time")?.getAttribute("datetime")).toBe(entry(0).at);
    expect(items[1].querySelector(".summaries-excerpt")).not.toBeNull();
    expect(items[0].querySelector(".summaries-excerpt")).toBeNull();
    expect(api.calls[0]).toEqual({ chatId: "c1", opts: { limit: SUMMARIES_PAGE } });
    panel.dispose();
  });

  it("never turns raw HTML in a summary into elements", async () => {
    const api = fakeApi([{ summaries: [entry(0, { text: '<img src=x onerror="alert(1)">' })], writing: false }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector("img")).toBeNull();
    expect(anchor.querySelector("[onerror]")).toBeNull();
    expect(anchor.querySelector(".summaries-text")?.textContent).toContain('<img src=x onerror="alert(1)">');
    panel.dispose();
  });

  it("renders a summary's markdown like the History overlay", async () => {
    const text = "**Done.**\n\n| File | Change |\n|---|---|\n| a.go | fixed |\n\nDecisions for you:\n- merge it\n- deploy";
    const api = fakeApi([{ summaries: [entry(0, { text })], writing: false }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    const body = anchor.querySelector(".summaries-text");
    expect(body?.classList.contains("transcript-md")).toBe(true);
    expect(body?.querySelector("strong")?.textContent).toBe("Done.");
    expect(body?.querySelectorAll("table td").length).toBe(2);
    expect(Array.from(body?.querySelectorAll("li") ?? []).map((li) => li.textContent)).toEqual(["merge it", "deploy"]);
    panel.dispose();
  });

  it("loads older entries when scrolled to the end", async () => {
    const first = Array.from({ length: SUMMARIES_PAGE }, (_, i) => entry(i));
    const api = fakeApi([
      { summaries: first, writing: false },
      { summaries: [entry(SUMMARIES_PAGE)], writing: false },
    ]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    await flush();
    expect(api.calls[1].opts).toEqual({ before: first[first.length - 1].at, limit: SUMMARIES_PAGE });
    expect(anchor.querySelectorAll(".summaries-entry")).toHaveLength(SUMMARIES_PAGE + 1);
    // A short page was the last one: no further calls.
    anchor.querySelector(".summaries-list")!.dispatchEvent(new Event("scroll"));
    await flush();
    expect(api.calls).toHaveLength(2);
    panel.dispose();
  });

  it('shows "Writing summary…" while writing', async () => {
    const api = fakeApi([{ summaries: [], writing: true }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-writing")?.textContent).toBe("Writing summary…");
    panel.dispose();
  });

  it("shows an empty state", async () => {
    const api = fakeApi([{ summaries: [], writing: false }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
    await panel.open();
    expect(anchor.querySelector(".summaries-empty")?.textContent).toContain("No summaries yet");
    expect(anchor.querySelector(".summaries-writing")).toBeNull();
    panel.dispose();
  });

  it('"Summarise now" calls summarizeNow and shows writing', async () => {
    const api = fakeApi([{ summaries: [], writing: false }]);
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose: () => {} });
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
    const panel = new SummariesPanel({ anchor, chatId: "c1", api, onClose });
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
});
