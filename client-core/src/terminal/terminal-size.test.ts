// A chat live in two windows (#332): one terminal sets its size, the other
// follows; only one answers the program's queries.
import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => {
  const state = {
    ws: null as null | { sent: Array<Record<string, unknown>>; cb: Record<string, (m: never) => void> },
    fit: { cols: 100, rows: 30 },
    csi: [] as Array<{ id: Record<string, string>; fn: (p: unknown[]) => boolean }>,
    osc: [] as Array<{ id: number; fn: (d: string) => boolean }>,
  };
  class Terminal {
    static last: Terminal;
    cols = 80;
    rows = 24;
    options: Record<string, unknown>;
    buffer = { active: { length: 0, viewportY: 0, baseY: 0, cursorY: 0 } };
    parser = {
      registerOscHandler: (id: number, fn: (d: string) => boolean) => (state.osc.push({ id, fn }), { dispose() {} }),
      registerCsiHandler: (id: Record<string, string>, fn: (p: unknown[]) => boolean) => (state.csi.push({ id, fn }), { dispose() {} }),
      registerDcsHandler: () => ({ dispose() {} }),
    };
    onDataCb: (d: string) => void = () => {};
    constructor(o: Record<string, unknown>) { this.options = { ...o }; Terminal.last = this; }
    loadAddon() {}
    open() {}
    resize(c: number, r: number) { this.cols = c; this.rows = r; }
    write(_d: unknown, cb?: () => void) { cb?.(); }
    refresh() {}
    onScroll() {}
    onData(cb: (d: string) => void) { this.onDataCb = cb; }
    attachCustomKeyEventHandler() {}
    hasSelection() { return false; }
    scrollToBottom() {}
    dispose() {}
    focus() {}
  }
  class FitAddon {
    // A bigger font fits fewer cells: state.fit is what fits at 14 px.
    proposeDimensions() {
      const k = 14 / Number(Terminal.last.options.fontSize);
      return { cols: Math.floor(state.fit.cols * k), rows: Math.floor(state.fit.rows * k) };
    }
    fit() { const d = this.proposeDimensions(); Terminal.last.resize(d.cols, d.rows); }
    dispose() {}
  }
  class PaneWS {
    sent: Array<Record<string, unknown>> = [];
    constructor(_u: unknown, readonly cb: Record<string, (m: never) => void>) { state.ws = this; }
    connect() {}
    close() {}
    send(m: Record<string, unknown>) { this.sent.push(m); }
    getState() { return "open"; }
  }
  return { state, Terminal, FitAddon, PaneWS };
});
vi.mock("@xterm/xterm", () => ({ Terminal: h.Terminal }));
vi.mock("@xterm/addon-fit", () => ({ FitAddon: h.FitAddon }));
vi.mock("@xterm/addon-webgl", () => ({ WebglAddon: class { constructor() { throw new Error("none"); } } }));
vi.mock("../api/ws", async (actual) => ({ ...(await actual<object>()), PaneWS: h.PaneWS }));

import { TerminalPane, type TerminalRole, type TerminalSizeShare } from "./terminal-pane";

const ALONE: TerminalRole = { follows: false, size: null, answers: true };
const FOLLOW: TerminalRole = { follows: true, size: { cols: 120, rows: 40 }, answers: false };

function setup(role: TerminalRole | null) {
  let current = role ?? ALONE;
  let push: () => void = () => {};
  const share: TerminalSizeShare = {
    role: () => current,
    onRole: (cb) => { push = cb; },
    sized: vi.fn(),
    shown: vi.fn(),
    mounted: vi.fn(),
    dispose: vi.fn(),
  };
  const pane = new TerminalPane({ wsUrl: "ws://x", ...(role ? { sizeShare: share } : {}) } as never);
  Object.defineProperty(pane.container, "clientWidth", { value: 800 });
  Object.defineProperty(pane.container, "clientHeight", { value: 600 });
  document.body.appendChild(pane.container);
  pane.mount();
  const ws = h.state.ws!;
  return {
    pane, share, term: h.Terminal.last, ws,
    become(r: TerminalRole) { current = r; push(); },
    hello: () => ws.cb.onHello({ cols: 120, rows: 40, replay: btoa("old"), stoplight: "gray" } as never),
    resizes: () => ws.sent.filter((m) => m.type === "resize"),
    inputs: () => ws.sent.filter((m) => m.type === "input"),
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  h.state.fit = { cols: 100, rows: 30 };
  h.state.csi.length = 0;
  h.state.osc.length = 0;
  document.body.innerHTML = "";
});

describe("a terminal that sets the size", () => {
  it("fits, sends its size, nudges a redraw, and reports the size first", () => {
    const t = setup(ALONE);
    t.hello();
    vi.advanceTimersByTime(200);
    expect(t.resizes()).toEqual([{ type: "resize", cols: t.term.cols, rows: t.term.rows }]);
    expect(t.inputs()).toHaveLength(1);
    expect(t.share.sized).toHaveBeenCalledWith(t.term.cols, t.term.rows);
  });

  it("without a share behaves the same", () => {
    const t = setup(null);
    t.hello();
    vi.advanceTimersByTime(200);
    expect(t.resizes()).toHaveLength(1);
    expect(t.inputs()).toHaveLength(1);
    expect(h.state.csi).toHaveLength(0);
  });
});

describe("a terminal that follows", () => {
  it("takes the owner's grid and sends no size and no redraw", () => {
    const t = setup(FOLLOW);
    t.hello();
    t.pane.refit();
    vi.advanceTimersByTime(200);
    expect([t.term.cols, t.term.rows]).toEqual([120, 40]);
    expect(t.ws.sent).toEqual([]);
    expect(t.share.sized).not.toHaveBeenCalled();
  });

  it("shrinks its font until the grid fits, on both axes, but not below 8 px", () => {
    const t = setup(FOLLOW);
    t.hello();
    const font = Number(t.term.options.fontSize);
    expect(Math.floor((100 * 14) / font)).toBeGreaterThanOrEqual(120);
    expect(Math.floor((30 * 14) / font)).toBeGreaterThanOrEqual(40);
    h.state.fit = { cols: 20, rows: 5 };
    t.pane.refit();
    expect(t.term.options.fontSize).toBe(8);
  });

  it("never makes the font bigger than the user's", () => {
    h.state.fit = { cols: 400, rows: 200 };
    const t = setup(FOLLOW);
    const before = setup(ALONE).term.options.fontSize;
    t.hello();
    expect(t.term.options.fontSize).toBe(before);
  });

  it("still passes on what is typed", () => {
    const t = setup(FOLLOW);
    t.term.onDataCb("x");
    expect(t.inputs()).toHaveLength(1);
  });

  it("waits with its size while the owner's is not known yet", () => {
    const t = setup({ follows: true, size: null, answers: false });
    t.hello();
    vi.advanceTimersByTime(200);
    expect(t.ws.sent).toEqual([]);
  });

  it("becoming the owner restores the font and sends its size; following again does not", () => {
    const t = setup(FOLLOW);
    t.hello();
    t.become(ALONE);
    expect(t.resizes()).toHaveLength(1);
    expect(Number(t.term.options.fontSize)).toBeGreaterThan(8);
    t.become(FOLLOW);
    expect(t.resizes()).toHaveLength(1);
    expect(t.term.cols).toBe(120);
  });

  it("keeps the zoomed font for when it owns the size again", () => {
    const t = setup(FOLLOW);
    t.hello();
    t.pane.setFontSize(20);
    t.become(ALONE);
    expect(t.term.options.fontSize).toBe(20);
  });
});

describe("the program's queries", () => {
  const query = (final: string, prefix?: string) =>
    h.state.csi.filter((c) => c.id.final === final && c.id.prefix === prefix).map((c) => c.fn([6]));

  it("are swallowed by a terminal that does not answer", () => {
    setup(FOLLOW);
    for (const [f, p] of [["c", undefined], ["c", ">"], ["n", undefined], ["n", "?"], ["p", "?"]] as const) {
      expect(query(f, p)).toEqual([true]);
    }
    const colour = h.state.osc.filter((o) => o.id === 11).at(-1)!;
    expect(colour.fn("?")).toBe(true);
    expect(colour.fn("#ffffff")).toBe(false);
  });

  it("pass in the one that does", () => {
    setup(ALONE);
    expect(query("n")).toEqual([false]);
    expect(h.state.osc.filter((o) => o.id === 11).at(-1)!.fn("?")).toBe(false);
  });
});
