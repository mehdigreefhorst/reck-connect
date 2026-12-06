// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { installNoticeLinkProvider } from "./NoticeLinkProvider";
import type { NoticeLine } from "../ui/inbox/notice-line";

interface FakeLink {
  text: string;
  range: { start: { x: number; y: number }; end: { x: number; y: number } };
  activate: (event: MouseEvent, text: string) => void;
  hover?: (event: MouseEvent, text: string) => void;
  leave?: () => void;
}

function fakeTerminal(lines: Array<string | { text: string; isWrapped: boolean }>) {
  const buf = lines.map((l) => {
    const o = typeof l === "string" ? { text: l, isWrapped: false } : l;
    return { isWrapped: o.isWrapped, translateToString: () => o.text };
  });
  let provider: { provideLinks: (n: number, cb: (l: unknown[] | undefined) => void) => void } | null = null;
  const term = {
    registerLinkProvider(p: unknown) {
      provider = p as typeof provider;
      return { dispose: vi.fn() };
    },
    buffer: { active: { getLine: (i: number) => buf[i], baseY: 0, cursorY: 0 } },
  };
  const links = (line1: number): FakeLink[] => {
    let out: FakeLink[] = [];
    provider!.provideLinks(line1, (l) => (out = (l ?? []) as FakeLink[]));
    return out;
  };
  return { term, links };
}

const click = (meta: boolean, shift = false) => new MouseEvent("click", { metaKey: meta, shiftKey: shift });

function setup(lines: Parameters<typeof fakeTerminal>[0], preferred: "popup" | "inbox" = "popup") {
  const t = fakeTerminal(lines);
  const onActivate = vi.fn<[NoticeLine, "popup" | "inbox", MouseEvent], void>();
  installNoticeLinkProvider(t.term as never, { preferred: () => preferred, onActivate });
  return { ...t, onActivate };
}

describe("installNoticeLinkProvider", () => {
  it("underlines a notice line from its arrow to its end", () => {
    const { links } = setup(["⏺ ← reck: inb-412 · decision-page: Decision page done. 1 new: 1 direct."]);
    const l = links(1);
    expect(l).toHaveLength(1);
    expect(l[0].range.start).toEqual({ x: 3, y: 1 });
    expect(l[0].text.startsWith("← reck: inb-412")).toBe(true);
  });

  it("⌘-click opens the preferred way, ⇧⌘-click the other, a plain click nothing", () => {
    const { links, onActivate } = setup(["← reck: inb-412 · a: b. 1 new: 1 direct."]);
    const [l] = links(1);
    l.activate(click(false), l.text);
    expect(onActivate).not.toHaveBeenCalled();
    l.activate(click(true), l.text);
    expect(onActivate.mock.calls[0][1]).toBe("popup");
    expect(onActivate.mock.calls[0][0].ids).toEqual(["inb-412"]);
    l.activate(click(true, true), l.text);
    expect(onActivate.mock.calls[1][1]).toBe("inbox");
  });

  it("with the Inbox view preferred, ⌘ opens the Inbox and ⇧⌘ the pop-up", () => {
    const { links, onActivate } = setup(["← reck: inb-1 · a: b. 1 new: 1 direct."], "inbox");
    const [l] = links(1);
    l.activate(click(true), l.text);
    l.activate(click(true, true), l.text);
    expect(onActivate.mock.calls.map((c) => c[1])).toEqual(["inbox", "popup"]);
  });

  it("the hover tooltip says what ⌘-click and ⇧⌘-click do", () => {
    const { links } = setup(["← reck: inb-1 · a: b. 1 new: 1 direct."]);
    links(1)[0].hover!(new MouseEvent("mousemove", { clientX: 10, clientY: 10 }), "");
    expect(document.querySelector(".reck-link-tooltip")?.textContent).toBe(
      "⌘-click: open the message · ⇧⌘-click: open it in the Inbox",
    );
    links(1)[0].leave!();
  });

  it("a ⌘-click takes the tooltip away: the card opens there", () => {
    const { links } = setup(["← reck: inb-1 · a: b. 1 new: 1 direct."]);
    const [l] = links(1);
    l.hover!(new MouseEvent("mousemove", { clientX: 10, clientY: 10 }), "");
    expect((document.querySelector(".reck-link-tooltip") as HTMLElement).style.display).toBe("block");
    l.activate(click(true), l.text);
    expect((document.querySelector(".reck-link-tooltip") as HTMLElement).style.display).toBe("none");
  });

  it("a soft-wrapped line is one link over both rows", () => {
    const { links, onActivate } = setup([
      "← reck: inb-412 · decision-page: Decision pa",
      { text: "ge done. 1 new: 1 direct.", isWrapped: true },
    ]);
    const l = links(2);
    expect(l.map((x) => x.range.start.y)).toEqual([1, 2]);
    l[1].activate(click(true), l[1].text);
    expect(onActivate.mock.calls[0][0].rest).toBe("decision-page: Decision page done. 1 new: 1 direct.");
  });

  it("a line Claude Code wrapped itself (indented rows below) is one link, from any of its rows", () => {
    const { links, onActivate } = setup([
      "⏺ ← reck: inb-412 · decision-page: Decision page",
      "  done. 1 new: 1 direct. Read them with",
      "  read_inbox.",
      "",
      "⏺ Something else",
    ]);
    for (const row of [1, 2, 3]) {
      const l = links(row);
      expect(l.map((x) => x.range.start.y), `row ${row}`).toEqual([1, 2, 3]);
    }
    const l = links(3);
    l[2].activate(click(true), l[2].text);
    expect(onActivate.mock.calls[0][0].rest).toBe("decision-page: Decision page done. 1 new: 1 direct. Read them with read_inbox.");
    expect(links(5)).toEqual([]);
  });

  it("stops at a tool's output row and at another notice", () => {
    const { links } = setup([
      "← reck: inb-1 · a: b. 1 new: 1 direct.",
      "  ⎿  tool output",
      "← reck: inb-2 · c: d. 1 new: 1 direct.",
    ]);
    expect(links(1).map((x) => x.range.start.y)).toEqual([1]);
    expect(links(2)).toEqual([]);
    expect(links(3).map((x) => x.range.start.y)).toEqual([3]);
  });

  it("a line cut with … still opens", () => {
    const { links, onActivate } = setup(["← reck: inb-412 · decision-page: Decision pa…"]);
    const [l] = links(1);
    l.activate(click(true), l.text);
    expect(onActivate.mock.calls[0][0]).toMatchObject({ ids: ["inb-412"], cut: true });
  });

  it("a typed request line (#280) is a link too", () => {
    const { links, onActivate } = setup(["[reck request] inb-5 · web / fix: request: merge #12"]);
    const [l] = links(1);
    expect(l).toBeDefined();
    l.activate(click(true), l.text);
    expect(onActivate.mock.calls[0][0]).toMatchObject({ source: "typed-request", ids: ["inb-5"] });
  });

  it("ordinary text gets no link", () => {
    const { links } = setup(["just some output", "the ← reck line"]);
    expect(links(1)).toEqual([]);
    expect(links(2)).toEqual([]);
  });
});
