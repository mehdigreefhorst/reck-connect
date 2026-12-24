import { describe, it, expect, vi } from "vitest";
import { HttpError } from "@client-core/api/client";
import { ORCH_BRIDGE_OPS, type ChatReport, type OrchBridgeOp } from "@proto/proto";
import { BRIDGE_CALL_TIMEOUT_MS, handleBridge, ReportRelay, type BridgeApi } from "./bridge";

function fakeApi() {
  return {
    listChats: vi.fn(async () => ({ chats: [] })),
    searchChats: vi.fn(async () => ({ hits: [], truncated: false })),
    readChat: vi.fn(async () => ({ chat: {}, messages: [] })),
    listProjects: vi.fn(async () => ({ projects: [] })),
    openChat: vi.fn(async () => ({ pane_id: "pp" })),
    resumeChat: vi.fn(async () => ({ pane_id: "pr" })),
    deletePane: vi.fn(async () => ({ ok: true })),
    sendChat: vi.fn(async () => ({ queued: true })),
    unarchiveProject: vi.fn(async () => ({ archived: false })),
    answerQuestion: vi.fn(async () => ({ answers: { "Q?": "A" } })),
    setChatModel: vi.fn(async () => ({ status: "applied" })),
  };
}
const req = (op: string, args?: unknown) => ({ type: "bridge_request" as const, id: "1", op, args });
const CHAT = "local:mbp|notes|s:abc";
// Sending waits for a starting agent, and search reads transcripts: these
// get longer than the client's usual five seconds, but less than the
// fifteen the daemon waits for the bridge.
const SLOW = { timeoutMs: BRIDGE_CALL_TIMEOUT_MS };

// Each operation: the arguments the daemon sends, the client call they
// become, and what goes back.
const CASES: Record<OrchBridgeOp, { args: unknown; call: [keyof ReturnType<typeof fakeApi>, unknown[]]; result: unknown }> = {
  "chats.list": { args: { project_id: "notes", states: ["closed"], awake_only: true }, call: ["listChats", [{ projectId: "notes", states: ["closed"], awake: true }]], result: { chats: [] } },
  "chats.search": { args: { q: "escape", limit: 20 }, call: ["searchChats", ["escape", { limit: 20, timeoutMs: BRIDGE_CALL_TIMEOUT_MS }]], result: { hits: [], truncated: false } },
  "chats.read": { args: { chat_id: CHAT, messages: 5 }, call: ["readChat", [CHAT, 5, SLOW]], result: { chat: {}, messages: [] } },
  "projects.list": { args: {}, call: ["listProjects", []], result: { projects: [] } },
  "pane.create": {
    args: { project_id: "notes", name: "fix-login", start: { model: "opus", remote_control: "on" } },
    call: ["openChat", ["notes", { name: "fix-login", start: { model: "opus", remote_control: "on" }, ...SLOW }]],
    result: { pane_id: "pp" },
  },
  "pane.resume": { args: { chat_id: CHAT }, call: ["resumeChat", [CHAT, SLOW]], result: { pane_id: "pr" } },
  "pane.close": { args: { project_id: "notes", pane_id: "p1" }, call: ["deletePane", ["notes", "p1"]], result: {} },
  "pane.input": { args: { chat_id: CHAT, text: "hello" }, call: ["sendChat", [CHAT, "hello", SLOW]], result: { queued: true } },
  "project.unarchive": { args: { project_id: "notes" }, call: ["unarchiveProject", ["notes"]], result: {} },
  "question.answer": {
    args: { chat_id: CHAT, question_id: "ev_1", answers: [{ options: ["2"] }, { other: "mango" }], orchestrator: "main", orchestrator_machine: "station" },
    call: ["answerQuestion", [{ chat_id: CHAT, question_id: "ev_1", answers: [{ options: ["2"] }, { other: "mango" }], orchestrator: "main", orchestrator_machine: "station" }, SLOW]],
    result: { answers: { "Q?": "A" } },
  },
  "chat.model": {
    args: { chat_id: CHAT, model: "sonnet", effort: "high", anyway: true },
    call: ["setChatModel", [{ chat_id: CHAT, model: "sonnet", effort: "high", anyway: true }, SLOW]],
    result: { status: "applied" },
  },
};

describe("handleBridge", () => {
  it("covers exactly the operations the daemon may ask for", () => {
    expect(Object.keys(CASES).sort()).toEqual([...ORCH_BRIDGE_OPS].sort());
  });

  it.each(ORCH_BRIDGE_OPS)("%s maps to the right client call", async (op) => {
    const api = fakeApi();
    const c = CASES[op];
    const res = await handleBridge(req(op, c.args), api as unknown as BridgeApi);
    expect(res).toEqual({ type: "bridge_response", id: "1", ok: true, result: c.result });
    expect(api[c.call[0]]).toHaveBeenCalledWith(...c.call[1]);
    const others = Object.entries(api).filter(([name]) => name !== c.call[0]);
    for (const [, fn] of others) expect(fn).not.toHaveBeenCalled();
  });

  it("refuses an operation outside the list", async () => {
    const api = fakeApi();
    for (const op of ["pane.delete_everything", "", "__proto__", "toString", "chats.list "]) {
      const res = await handleBridge(req(op, {}), api as unknown as BridgeApi);
      expect(res).toEqual({ type: "bridge_response", id: "1", ok: false, error: "operation not allowed" });
    }
    for (const fn of Object.values(api)) expect(fn).not.toHaveBeenCalled();
  });

  it("passes on which orchestrator sends, so the turn is reported back to it", async () => {
    const api = fakeApi();
    await handleBridge(req("pane.input", { chat_id: CHAT, text: "go", orchestrator: "o-0123abcd" }), api as unknown as BridgeApi);
    expect(api.sendChat).toHaveBeenCalledWith(CHAT, "go", { ...SLOW, orchestrator: "o-0123abcd" });
  });

  it("passes on the machine that orchestrator runs on, so only that daemon gets the report", async () => {
    const api = fakeApi();
    await handleBridge(
      req("pane.input", { chat_id: CHAT, text: "go", orchestrator: "main", orchestrator_machine: "station" }),
      api as unknown as BridgeApi,
    );
    expect(api.sendChat).toHaveBeenCalledWith(CHAT, "go", { ...SLOW, orchestrator: "main", orchestratorMachine: "station" });
  });

  it("refuses a malformed answer before calling the daemon", async () => {
    const api = fakeApi();
    for (const args of [
      { chat_id: CHAT, answers: [{ options: ["1"] }] },
      { chat_id: CHAT, question_id: "ev_1", answers: "1" },
      { chat_id: CHAT, question_id: "ev_1", answers: [{ options: [1] }] },
      { chat_id: CHAT, question_id: "ev_1", answers: [{ other: 3 }] },
      { chat_id: CHAT, question_id: "ev_1", answers: [null] },
      { chat_id: CHAT, question_id: "ev_1", answers: [{ options: ["1"] }], orchestrator: "evil" },
      { chat_id: CHAT, question_id: "ev_1", answers: [{ options: ["1"] }], orchestrator_machine: "mars" },
    ]) {
      const res = await handleBridge(req("question.answer", args), api as unknown as BridgeApi);
      expect(res.ok).toBe(false);
    }
    expect(api.answerQuestion).not.toHaveBeenCalled();
  });

  it("refuses when the other daemon is not enabled", async () => {
    const res = await handleBridge(req("chats.list", {}), null);
    expect(res).toEqual({ type: "bridge_response", id: "1", ok: false, error: "machine not connected" });
  });

  it("passes on the projects a search is narrowed to", async () => {
    const api = fakeApi();
    await handleBridge(req("chats.search", { q: "x", limit: 20, projects: ["web", "notes"] }), api as unknown as BridgeApi);
    expect(api.searchChats).toHaveBeenCalledWith("x", { limit: 20, projects: ["web", "notes"], ...SLOW });
  });

  it("refuses arguments of the wrong shape without calling the daemon", async () => {
    const api = fakeApi();
    const bad: [string, unknown][] = [
      ["pane.input", { chat_id: CHAT }],
      ["pane.input", { chat_id: 7, text: "x" }],
      ["pane.input", { chat_id: CHAT, text: "x", orchestrator: "../evil" }],
      ["pane.input", { chat_id: CHAT, text: "x", orchestrator: "main", orchestrator_machine: "station|x" }],
      ["pane.close", { project_id: "notes" }],
      ["chat.model", { model: "opus" }],
      ["chat.model", { chat_id: CHAT, model: 5 }],
      ["chat.model", { chat_id: CHAT, effort: "low", anyway: "yes" }],
      ["chats.read", { chat_id: CHAT, messages: "many" }],
      ["chats.list", { states: "closed" }],
      ["chats.search", { q: "x", limit: 20, projects: "web" }],
      ["chats.search", { q: "x", limit: 20, projects: [7] }],
      ["chats.search", { q: "x", limit: 20, projects: [""] }],
      ["pane.create", null],
      ["pane.create", { project_id: "notes", name: 7 }],
      ["pane.create", { project_id: "notes", start: "opus" }],
      ["pane.create", { project_id: "notes", start: { model: 4 } }],
      ["project.unarchive", "notes"],
    ];
    for (const [op, args] of bad) {
      const res = await handleBridge(req(op, args), api as unknown as BridgeApi);
      expect(res).toMatchObject({ ok: false, error: "invalid arguments" });
    }
    for (const fn of Object.values(api)) expect(fn).not.toHaveBeenCalled();
  });

  it("turns a daemon refusal into ok:false with the daemon's own words", async () => {
    const api = fakeApi();
    api.sendChat.mockRejectedValue(new HttpError(409, "Conflict", "That chat is waiting on a question or permission prompt.\n"));
    const res = await handleBridge(req("pane.input", { chat_id: CHAT, text: "x" }), api as unknown as BridgeApi);
    expect(res).toEqual({ type: "bridge_response", id: "1", ok: false, error: "That chat is waiting on a question or permission prompt." });
  });

  it("turns any other failure into ok:false with its message", async () => {
    const api = fakeApi();
    api.listChats.mockRejectedValue(new TypeError("Failed to fetch"));
    const res = await handleBridge(req("chats.list", {}), api as unknown as BridgeApi);
    expect(res).toMatchObject({ ok: false, error: "Failed to fetch" });
  });
});

describe("ReportRelay", () => {
  const rep = (seq: number): ChatReport => ({ seq, chat_id: "c" + seq, project: "P", chat_name: "n", outcome: "finished", summary: "", at: "" });
  function setup(epoch = "e1") {
    const state = { epoch, reports: [] as ChatReport[], fail: false, connected: true };
    const sent: ChatReport[][] = [];
    const api = {
      chatReports: vi.fn(async (after: number) => {
        if (state.fail) throw new Error("down");
        return { epoch: state.epoch, reports: state.reports.filter((r) => r.seq > after) };
      }),
    };
    const relay = new ReportRelay(api, (r) => {
      if (!state.connected) return false;
      sent.push(r);
      return true;
    });
    return { state, sent, api, relay };
  }

  it("starts from the newest report, not from 0", async () => {
    const s = setup();
    s.state.reports = [rep(1), rep(2)];
    await s.relay.tick();
    expect(s.sent).toEqual([]);
    s.state.reports.push(rep(3));
    await s.relay.tick();
    expect(s.sent).toEqual([[rep(3)]]);
  });

  it("forwards new reports once and advances its cursor", async () => {
    const s = setup();
    await s.relay.tick();
    s.state.reports = [rep(1), rep(2)];
    await s.relay.tick();
    await s.relay.tick();
    expect(s.sent).toEqual([[rep(1), rep(2)]]);
    expect(s.api.chatReports).toHaveBeenLastCalledWith(2);
  });

  it("after a failed poll, retries from the same cursor", async () => {
    const s = setup();
    await s.relay.tick();
    s.state.reports = [rep(1)];
    s.state.fail = true;
    await s.relay.tick();
    s.state.fail = false;
    await s.relay.tick();
    expect(s.sent).toEqual([[rep(1)]]);
  });

  it("keeps reports it could not send, and sends them later", async () => {
    const s = setup();
    await s.relay.tick();
    s.state.reports = [rep(1)];
    s.state.connected = false;
    await s.relay.tick();
    s.state.connected = true;
    await s.relay.tick();
    expect(s.sent).toEqual([[rep(1)]]);
  });

  it("starts over when the daemon restarted", async () => {
    const s = setup();
    s.state.reports = [rep(1), rep(2), rep(3)];
    await s.relay.tick();
    s.state.epoch = "e2";
    s.state.reports = [rep(1)];
    await s.relay.tick();
    expect(s.sent).toEqual([[rep(1)]]);
  });

  it("does not overlap ticks", async () => {
    const s = setup();
    await Promise.all([s.relay.tick(), s.relay.tick()]);
    expect(s.api.chatReports).toHaveBeenCalledTimes(1);
  });
});

describe("bridge timeout", () => {
  it("is longer than a daemon's wait for a starting agent and shorter than the bridge's own", () => {
    expect(BRIDGE_CALL_TIMEOUT_MS).toBeGreaterThan(12_000);
    expect(BRIDGE_CALL_TIMEOUT_MS).toBeLessThan(15_000);
  });
});
