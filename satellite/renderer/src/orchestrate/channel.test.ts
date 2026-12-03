import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { OrchChannel } from "./channel";

class FakeSocket {
  static all: FakeSocket[] = [];
  sent: string[] = [];
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  constructor(public url: string, public protocols: string[]) {
    FakeSocket.all.push(this);
  }
  send(data: string) { this.sent.push(data); }
  close() { this.readyState = 3; this.onclose?.(); }
  open() { this.readyState = 1; this.onopen?.(); }
  receive(msg: unknown) { this.onmessage?.({ data: JSON.stringify(msg) }); }
}
const last = () => FakeSocket.all[FakeSocket.all.length - 1];
const flush = async () => { for (let i = 0; i < 5; i++) await Promise.resolve(); };

function make(over: Partial<ConstructorParameters<typeof OrchChannel>[0]> = {}) {
  const onView = vi.fn();
  const ch = new OrchChannel({
    url: () => "ws://x/ws/orchestrator",
    protocols: () => ["reck-bearer.t"],
    machine: () => "local:mbp",
    onView,
    onBridge: async (req) => ({ type: "bridge_response", id: req.id, ok: true, result: { echoed: req.op } }),
    WebSocketCtor: FakeSocket as unknown as typeof WebSocket,
    ...over,
  });
  return { ch, onView };
}

describe("OrchChannel", () => {
  beforeEach(() => { FakeSocket.all = []; vi.useFakeTimers(); });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("connects with the bearer subprotocol and says hello", () => {
    const { ch } = make();
    ch.start();
    expect(last().url).toBe("ws://x/ws/orchestrator");
    expect(last().protocols).toEqual(["reck-bearer.t"]);
    last().open();
    expect(JSON.parse(last().sent[0])).toEqual({ type: "hello", machine: "local:mbp" });
    ch.stop();
  });

  it("delivers view messages, flagging the first of each connection", () => {
    const { ch, onView } = make();
    ch.start();
    last().open();
    const v = { type: "view", machine: "station", stoplight: "gray", placed: [] };
    last().receive(v);
    last().receive(v);
    expect(onView.mock.calls.map((c) => c[1])).toEqual([true, false]);
    last().close();
    vi.advanceTimersByTime(1000);
    last().open();
    last().receive(v);
    expect(onView.mock.calls[2][1]).toBe(true);
    ch.stop();
  });

  it("reconnects with backoff and resends hello", () => {
    const { ch } = make();
    ch.start();
    last().close();
    expect(FakeSocket.all).toHaveLength(1);
    vi.advanceTimersByTime(999);
    expect(FakeSocket.all).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(FakeSocket.all).toHaveLength(2);
    last().close();
    vi.advanceTimersByTime(1999);
    expect(FakeSocket.all).toHaveLength(2);
    vi.advanceTimersByTime(1);
    expect(FakeSocket.all).toHaveLength(3);
    last().open();
    expect(JSON.parse(last().sent[0]).type).toBe("hello");
    // A connection that opened resets the backoff.
    last().close();
    vi.advanceTimersByTime(1000);
    expect(FakeSocket.all).toHaveLength(4);
    ch.stop();
  });

  it("backoff is capped at 30 s", () => {
    const { ch } = make();
    ch.start();
    for (let i = 0; i < 10; i++) {
      last().close();
      vi.advanceTimersByTime(30_000);
    }
    expect(FakeSocket.all).toHaveLength(11);
    ch.stop();
  });

  it("stop() closes the socket and does not reconnect", () => {
    const { ch } = make();
    ch.start();
    last().open();
    ch.stop();
    vi.advanceTimersByTime(60_000);
    expect(FakeSocket.all).toHaveLength(1);
    expect(last().readyState).toBe(3);
  });

  it("answers a bridge request with the handler's result", async () => {
    const { ch } = make();
    ch.start();
    last().open();
    last().receive({ type: "bridge_request", id: "7", op: "chats.list", args: {} });
    await flush();
    expect(JSON.parse(last().sent[1])).toEqual({ type: "bridge_response", id: "7", ok: true, result: { echoed: "chats.list" } });
    ch.stop();
  });

  it("a handler rejection becomes ok:false with the message", async () => {
    const { ch } = make({ onBridge: async () => { throw new Error("local daemon is not running"); } });
    ch.start();
    last().open();
    last().receive({ type: "bridge_request", id: "8", op: "chats.list" });
    await flush();
    expect(JSON.parse(last().sent[1])).toEqual({ type: "bridge_response", id: "8", ok: false, error: "local daemon is not running" });
    ch.stop();
  });

  it("sends reports only while connected", () => {
    const { ch } = make();
    ch.start();
    const r = [{ seq: 1, chat_id: "c", project: "P", chat_name: "n", outcome: "finished" as const, summary: "", at: "" }];
    expect(ch.sendReports(r)).toBe(false);
    last().open();
    expect(ch.sendReports(r)).toBe(true);
    expect(JSON.parse(last().sent[1])).toEqual({ type: "reports", reports: r });
    expect(ch.sendReports([])).toBe(true);
    expect(last().sent).toHaveLength(2);
    ch.stop();
  });

  it("ignores malformed messages", () => {
    const { ch, onView } = make();
    ch.start();
    last().open();
    last().onmessage?.({ data: "not json" });
    last().receive({ type: "something-else" });
    expect(onView).not.toHaveBeenCalled();
    ch.stop();
  });
});

describe("OrchChannel.announce", () => {
  beforeEach(() => { FakeSocket.all = []; });

  it("says hello again, with the machine as it is now", () => {
    let machine = "";
    const { ch } = make({ machine: () => machine });
    ch.start();
    ch.announce(); // not connected yet: nothing to send to
    last().open();
    machine = "local:mbp";
    ch.announce();
    expect(last().sent.map((m) => JSON.parse(m))).toEqual([
      { type: "hello", machine: "" },
      { type: "hello", machine: "local:mbp" },
    ]);
    ch.stop();
  });
});
