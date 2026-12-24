import { describe, it, expect, vi } from "vitest";
import type { Chat, OrchViewEntry, OrchViewMessage } from "@proto/proto";
import type { HostRef } from "../host";
import { allTabs, findTab, type LeafNode, type SplitNode, type TreeNode } from "../layout/split-tree";
import { OrchestrateController, type OrchDeps } from "./controller";
import { ORCH_LEAF_RIGHT, ORCH_SPLIT, ORCH_TAB_ID, orchestratorTabId, orchTabId } from "./tree";

const T0 = Date.parse("2026-12-02T10:00:00Z");

function chat(id: string, over: Partial<Chat> = {}): Chat {
  return {
    id, machine: id.split("|")[0], project_id: "web", project_name: "Web Shop", name: id.split(":").pop()!,
    kind: "claude", state: "running", awake: true, last_active_at: new Date(T0).toISOString(), pane_id: "p_" + id.split(":").pop(), ...over,
  };
}
const A = "station|web|s:a";
const B = "station|web|s:b";
const L = "local:mbp|notes|s:l";

function setup(over: Partial<OrchDeps> = {}) {
  const chats: Record<HostRef, Chat[]> = { station: [chat(A), chat(B, { last_active_at: new Date(T0 - 60_000).toISOString() })], local: [chat(L, { project_id: "notes", project_name: "Notes", last_active_at: new Date(T0 - 120_000).toISOString() })] };
  let tree: TreeNode | null = null;
  let paneN = 0;
  const station = {
    openOrchestrator: vi.fn(async () => ({ project_id: "__reck_orchestrator__", pane_id: `p_orch${paneN++ || ""}` })),
    resetOrchestrator: vi.fn(async () => ({})),
    removeFromOrchestrateView: vi.fn(async () => ({})),
    listChats: vi.fn(async () => ({ chats: chats.station })),
    deletePane: vi.fn(),
  };
  const local = { ...station, openOrchestrator: vi.fn(), resetOrchestrator: vi.fn(), removeFromOrchestrateView: vi.fn(), listChats: vi.fn(async () => ({ chats: chats.local })), deletePane: vi.fn() };
  const deps: OrchDeps = {
    home: "station",
    hosts: () => ["station", "local"],
    api: (h) => (h === "station" ? station : local) as unknown as ReturnType<OrchDeps["api"]>,
    setTree: vi.fn((t: TreeNode) => { tree = t; }),
    getTree: () => tree,
    raiseWindow: vi.fn(),
    requestOpen: vi.fn(async () => { await c.open(); }),
    confirmReset: vi.fn(async () => true),
    persist: vi.fn(),
    initial: { format: "split", ratio: 0.42 },
    localMachine: () => "local:mbp",
    now: () => now,
    ...over,
  };
  let now = T0 + 1000;
  const c = new OrchestrateController(deps);
  const view = (v: Partial<OrchViewMessage> = {}, first = false) =>
    c.onView({ type: "view", machine: "station", pane_id: "p_orch", stoplight: "gray", placed: [], ...v }, first);
  const right = () => ((tree as SplitNode).b as LeafNode);
  const chatIds = () => allTabs(tree).filter((t) => !t.pinned).map((t) => t.id.slice(2));
  return { c, deps, station, local, chats, view, right, chatIds, tree: () => tree, setNow: (n: number) => { now = n; }, setTree: (t: TreeNode) => { tree = t; } };
}

describe("OrchestrateController", () => {
  it("open() starts the orchestrator on the home host and shows it pinned, with the awake chats", async () => {
    const s = setup();
    expect(s.c.isOpen()).toBe(false);
    await s.c.open();
    expect(s.station.openOrchestrator).toHaveBeenCalledTimes(1);
    expect(s.local.openOrchestrator).not.toHaveBeenCalled();
    expect(s.c.isOpen()).toBe(true);
    const tabs = allTabs(s.tree());
    expect(tabs[0]).toMatchObject({ id: ORCH_TAB_ID, pinned: true, paneId: "p_orch", host: "station" });
    expect(s.chatIds()).toEqual([A, B, L]);
    expect(findTab(s.tree(), orchTabId(L))!.tab).toMatchObject({ host: "local", projectId: "notes" });
  });

  it("open() sends the launch flags regular Claude chats get", async () => {
    const s = setup({ launchExtras: async () => ["--remote-control", "--chrome"] });
    await s.c.open();
    expect(s.station.openOrchestrator).toHaveBeenCalledWith({ extra_args: ["--remote-control", "--chrome"] });
  });

  it("open() still starts the orchestrator when the launch flags cannot be read", async () => {
    const s = setup({ launchExtras: async () => { throw new Error("no config"); } });
    await s.c.open();
    expect(s.station.openOrchestrator).toHaveBeenCalledWith({});
    expect(s.c.isOpen()).toBe(true);
  });

  it("does not start the orchestrator again every second when it keeps going away", async () => {
    const s = setup();
    await s.c.open();
    expect(s.station.openOrchestrator).toHaveBeenCalledTimes(1);
    s.view({}, true);
    for (let i = 0; i < 5; i++) {
      s.view({ pane_id: undefined });
      await Promise.resolve();
      await Promise.resolve();
    }
    // One start again at once, then none until the pause has passed.
    expect(s.station.openOrchestrator).toHaveBeenCalledTimes(2);
    await new Promise((r) => setTimeout(r, 0)); // let that start finish
    s.setNow(T0 + 1000 + 10_000);
    s.view({ pane_id: undefined });
    await Promise.resolve();
    expect(s.station.openOrchestrator).toHaveBeenCalledTimes(3);
  });

  it("a refused start from the view does not escape as an unhandled rejection", async () => {
    const s = setup();
    await s.c.open();
    s.station.openOrchestrator.mockRejectedValueOnce(new Error("503 back-off"));
    s.view({ pane_id: undefined });
    await new Promise((r) => setTimeout(r, 0));
    expect(s.c.isOpening()).toBe(false);
  });

  it("does not take the split position from a project's layout it replaces", async () => {
    const s = setup();
    s.setTree({ kind: "split", id: "s_project", dir: "vertical", ratio: 0.9, a: { kind: "leaf", id: "x", tabs: [], activeTabId: "" }, b: { kind: "leaf", id: "y", tabs: [], activeTabId: "" } });
    await s.c.open();
    expect((s.tree() as SplitNode).ratio).toBe(0.42);
  });

  it("re-renders when chats or the placed list change, keeping the active tab", async () => {
    const s = setup();
    await s.c.open();
    s.setTree({ ...(s.tree() as SplitNode), b: { ...s.right(), activeTabId: orchTabId(B) } });
    s.chats.station.push(chat("station|web|s:c", { last_active_at: new Date(T0 + 500).toISOString() }));
    await s.c.refresh();
    expect(s.chatIds()[0]).toBe("station|web|s:c");
    expect(s.right().activeTabId).toBe(orchTabId(B));

    const asleep = "station|web|s:z";
    s.chats.station.push(chat(asleep, { state: "asleep", awake: false }));
    await s.c.refresh();
    expect(s.chatIds()).not.toContain(asleep);
    s.view({ placed: [asleep] });
    expect(s.chatIds()).toContain(asleep);
  });

  it("does not call setTree when nothing changed", async () => {
    const s = setup();
    await s.c.open();
    const n = (s.deps.setTree as ReturnType<typeof vi.fn>).mock.calls.length;
    await s.c.refresh();
    s.view();
    expect((s.deps.setTree as ReturnType<typeof vi.fn>).mock.calls.length).toBe(n);
  });

  it("does not reorder while the strip is hovered, and catches up on leave", async () => {
    const s = setup();
    await s.c.open();
    s.c.setStripHover(true);
    s.chats.station[1] = chat(B, { last_active_at: new Date(T0 + 5000).toISOString() });
    await s.c.refresh();
    expect(s.chatIds()).toEqual([A, B, L]);
    s.c.setStripHover(false);
    expect(s.chatIds()).toEqual([B, A, L]);
  });

  // #343: a chat another orchestrator drives works all the time; closing
  // its tab must stick until it has slept and woken again.
  it("removeTab hides an awake chat while it keeps working, and never closes the chat", async () => {
    const s = setup();
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    expect(s.chatIds()).toEqual([B, L]);
    expect(s.station.removeFromOrchestrateView).not.toHaveBeenCalled();
    s.chats.station[0] = chat(A, { last_active_at: new Date(T0 + 60_000).toISOString() });
    await s.c.refresh();
    expect(s.chatIds()).toEqual([B, L]);
    s.chats.station[0] = chat(A, { state: "asleep", awake: false });
    await s.c.refresh();
    s.chats.station[0] = chat(A, { last_active_at: new Date(T0 + 90_000).toISOString() });
    await s.c.refresh();
    expect(s.chatIds()).toContain(A);
    expect(s.station.deletePane).not.toHaveBeenCalled();
  });

  it("a closed chat that stopped (gone from the list) comes back when it starts again (#343)", async () => {
    const s = setup();
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    const keep = s.chats.station.splice(0, 1);
    await s.c.refresh();
    s.chats.station.unshift(...keep);
    await s.c.refresh();
    expect(s.chatIds()).toContain(A);
  });

  it("a closed tab stays closed over a reload", async () => {
    const s = setup();
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    const saved = (s.deps.persist as ReturnType<typeof vi.fn>).mock.lastCall![0];
    expect(saved.closed).toEqual({ main: [A] });
    const again = setup({ initial: saved });
    await again.c.open();
    expect(again.chatIds()).toEqual([B, L]);
  });

  it("keeps at most 200 closed tabs per orchestrator, dropping the oldest", async () => {
    const many = Array.from({ length: 200 }, (_, i) => `other-mac|web|s:old${i}`); // a machine not polled here
    const s = setup({ initial: { format: "split", ratio: 0.42, closed: { main: many } } });
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    const saved = (s.deps.persist as ReturnType<typeof vi.fn>).mock.lastCall![0];
    expect(saved.closed.main).toHaveLength(200);
    expect(saved.closed.main.at(-1)).toBe(A);
    expect(saved.closed.main[0]).toBe("other-mac|web|s:old1");
  });

  it("removeTab takes a placed chat out of the view on the daemon", async () => {
    const s = setup();
    await s.c.open();
    s.view({ placed: [B] });
    s.c.removeTab(orchTabId(B));
    expect(s.station.removeFromOrchestrateView).toHaveBeenCalledWith(B);
    expect(s.chatIds()).toEqual([A, L]);
  });

  it("removeTab ignores the orchestrator's own tab", async () => {
    const s = setup();
    await s.c.open();
    s.c.removeTab(ORCH_TAB_ID);
    expect(allTabs(s.tree())[0].id).toBe(ORCH_TAB_ID);
  });

  it("Show: activates the chat's tab and raises the window", async () => {
    const s = setup();
    s.view({ show: { chat_id: A, seq: 3 } }, true); // baseline: a replayed Show is not acted on
    await s.c.open();
    expect(s.deps.raiseWindow).not.toHaveBeenCalled();
    s.view({ placed: [B], show: { chat_id: B, seq: 4 } });
    await vi.waitFor(() => expect(s.deps.raiseWindow).toHaveBeenCalledWith("p_b"));
    expect(s.right().activeTabId).toBe(orchTabId(B));
  });

  it("Show opens the view when it is closed", async () => {
    const s = setup();
    s.view({}, true);
    s.view({ placed: [L], show: { chat_id: L, seq: 1 } });
    await vi.waitFor(() => expect(s.deps.raiseWindow).toHaveBeenCalledWith("p_l"));
    expect(s.deps.requestOpen).toHaveBeenCalledTimes(1);
    expect(s.c.isOpen()).toBe(true);
    expect(s.right().activeTabId).toBe(orchTabId(L));
  });

  it("Show brings back a chat the user had closed here", async () => {
    const s = setup();
    s.view({}, true);
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    s.view({ placed: [A], show: { chat_id: A, seq: 1 } });
    await vi.waitFor(() => expect(s.deps.raiseWindow).toHaveBeenCalledWith("p_a"));
    expect(s.chatIds()).toContain(A);
  });

  it("the same Show seq is applied once, and a reconnect does not replay it", async () => {
    const s = setup();
    s.view({}, true);
    await s.c.open();
    s.view({ show: { chat_id: B, seq: 2 } });
    await vi.waitFor(() => expect(s.deps.raiseWindow).toHaveBeenCalledTimes(1));
    s.view({ show: { chat_id: B, seq: 2 } });
    s.view({ show: { chat_id: B, seq: 2 } }, true);
    await s.c.refresh();
    expect(s.deps.raiseWindow).toHaveBeenCalledTimes(1);
  });

  it("ignores a Show for a chat on a machine this satellite cannot reach", async () => {
    const s = setup();
    s.view({}, true);
    s.view({ show: { chat_id: "local:other|x|s:q", seq: 1 } });
    await Promise.resolve();
    expect(s.deps.requestOpen).not.toHaveBeenCalled();
    expect(s.deps.raiseWindow).not.toHaveBeenCalled();
  });

  it("toggleFormat switches split/single and persists", async () => {
    const s = setup();
    await s.c.open();
    expect(s.tree()!.kind).toBe("split");
    s.c.toggleFormat();
    expect(s.tree()!.kind).toBe("leaf");
    expect(s.deps.persist).toHaveBeenLastCalledWith({ format: "single", ratio: 0.42 });
    s.c.toggleFormat();
    expect(s.tree()!.id).toBe(ORCH_SPLIT);
    expect(s.deps.persist).toHaveBeenLastCalledWith({ format: "split", ratio: 0.42 });
  });

  it("remembers a dragged split position", async () => {
    const s = setup();
    await s.c.open();
    const dragged = { ...(s.tree() as SplitNode), ratio: 0.6 };
    s.setTree(dragged);
    s.c.noteTree(dragged);
    expect(s.deps.persist).toHaveBeenLastCalledWith({ format: "split", ratio: 0.6 });
    s.c.toggleFormat();
    s.c.toggleFormat();
    expect((s.tree() as SplitNode).ratio).toBe(0.6);
  });

  it("reset asks for confirmation, starts a new conversation and shows the new pane", async () => {
    const s = setup();
    await s.c.open();
    (s.deps.confirmReset as ReturnType<typeof vi.fn>).mockResolvedValueOnce(false);
    await s.c.reset();
    expect(s.station.resetOrchestrator).not.toHaveBeenCalled();
    await s.c.reset();
    expect(s.station.resetOrchestrator).toHaveBeenCalledTimes(1);
    expect(allTabs(s.tree())[0]).toMatchObject({ id: ORCH_TAB_ID, paneId: "p_orch1" });
  });

  it("follows the orchestrator pane when the daemon replaces it", async () => {
    const s = setup();
    await s.c.open();
    s.view({ pane_id: "p_other" });
    expect(allTabs(s.tree())[0].paneId).toBe("p_other");
  });

  it("close() stops rendering; a late answer does not repaint over a project", async () => {
    const s = setup();
    await s.c.open();
    const pending = s.c.refresh();
    s.c.close();
    const marker: TreeNode = { kind: "leaf", id: "project", tabs: [], activeTabId: "" };
    s.setTree(marker);
    await pending;
    s.view({ placed: [A] });
    expect(s.c.isOpen()).toBe(false);
    expect(s.tree()).toBe(marker);
  });

  it("projectIdForPane resolves the orchestrator and tabs of other projects", async () => {
    const s = setup();
    await s.c.open();
    expect(s.c.projectIdForPane("p_orch")).toBe("__reck_orchestrator__");
    expect(s.c.projectIdForPane("p_l")).toBe("notes");
    expect(s.c.projectIdForPane("p_a")).toBe("web");
    expect(s.c.projectIdForPane("nope")).toBeNull();
  });

  it("reports its state: open, and the orchestrator's stoplight", async () => {
    const onState = vi.fn();
    const s = setup({ onState });
    s.view({ stoplight: "orange" }, true);
    expect(onState).toHaveBeenLastCalledWith({ open: false, stoplight: "orange" });
    await s.c.open();
    expect(onState).toHaveBeenLastCalledWith({ open: true, stoplight: "orange" });
    s.c.close();
    expect(onState).toHaveBeenLastCalledWith({ open: false, stoplight: "orange" });
  });

  it("a host that fails to answer contributes no chats, and the rest still show", async () => {
    const s = setup();
    s.local.listChats.mockRejectedValue(new Error("down"));
    await s.c.open();
    expect(s.chatIds()).toEqual([A, B]);
  });

  it("hands each host's chats to the caller", async () => {
    const onChats = vi.fn();
    const s = setup({ onChats });
    await s.c.open();
    expect(onChats).toHaveBeenCalledWith("station", s.chats.station);
    expect(onChats).toHaveBeenCalledWith("local", s.chats.local);
    expect(s.station.listChats).toHaveBeenCalledWith({ states: ["running", "asleep"] });
  });
});

describe("OrchestrateController: slow daemons and races", () => {
  const fail = async (): Promise<never> => { throw new Error("timeout"); };

  it("one failed poll keeps that host's tabs; a daemon that stays away loses them", async () => {
    const s = setup();
    await s.c.open();
    expect(s.chatIds()).toEqual([A, B, L]);
    s.station.listChats.mockImplementationOnce(fail);
    await s.c.refresh();
    expect(s.chatIds()).toEqual([A, B, L]);
    s.station.listChats.mockImplementation(fail);
    await s.c.refresh();
    expect(s.chatIds()).toEqual([A, B, L]);
    await s.c.refresh(); // the third miss in a row
    expect(s.chatIds()).toEqual([L]);
  });

  it("polls do not overlap", async () => {
    const s = setup();
    await s.c.open();
    s.station.listChats.mockClear();
    let release!: () => void;
    s.station.listChats.mockImplementationOnce(
      () => new Promise((r) => { release = () => r({ chats: s.chats.station }); }),
    );
    const a = s.c.refresh();
    const b = s.c.refresh();
    release();
    await Promise.all([a, b]);
    expect(s.station.listChats).toHaveBeenCalledTimes(1);
  });

  it("says it is opening until the orchestrator answers", async () => {
    const s = setup();
    let release!: () => void;
    s.station.openOrchestrator.mockImplementationOnce(
      () => new Promise((r) => { release = () => r({ project_id: "__reck_orchestrator__", pane_id: "p_orch" }); }),
    );
    const opening = s.c.open();
    expect(s.c.isOpening()).toBe(true);
    expect(s.c.isOpen()).toBe(false);
    release();
    await opening;
    expect(s.c.isOpening()).toBe(false);
    expect(s.c.isOpen()).toBe(true);
  });

  it("a reset does not reopen the view when the user left it meanwhile", async () => {
    const s = setup();
    await s.c.open();
    let release!: () => void;
    s.station.resetOrchestrator.mockImplementationOnce(() => new Promise((r) => { release = () => r({}); }));
    const resetting = s.c.reset();
    await vi.waitFor(() => expect(s.station.resetOrchestrator).toHaveBeenCalled());
    s.c.close(); // the user clicked a project
    release();
    await resetting;
    expect(s.c.isOpen()).toBe(false);
    expect(s.station.openOrchestrator).toHaveBeenCalledTimes(1);
  });

  it("a Show issued while the channel was reconnecting is acted on", async () => {
    const s = setup();
    await s.c.open();
    s.view({ show: { chat_id: A, seq: 3 } }, true); // first connection: baseline
    s.view({ show: { chat_id: B, seq: 4 } }, true); // reconnect, with a newer Show
    await vi.waitFor(() => expect(s.right().activeTabId).toBe(orchTabId(B)));
  });

  it("a daemon restart (the sequence starts over) is a new baseline, not a Show", async () => {
    const s = setup();
    await s.c.open();
    s.view({ show: { chat_id: A, seq: 9 } }, true);
    const before = s.right().activeTabId;
    s.view({}, true); // restarted: no Show yet
    s.view({ show: { chat_id: B, seq: 1 } });
    await vi.waitFor(() => expect(s.right().activeTabId).toBe(orchTabId(B)));
    expect(before).not.toBe(orchTabId(B));
  });

  it("a removed chat stays out even when its machine's clock is ahead of this one", async () => {
    const s = setup();
    const ahead = new Date(T0 + 3_600_000).toISOString();
    s.chats.station[0] = chat(A, { last_active_at: ahead });
    await s.c.open();
    s.c.removeTab(orchTabId(A));
    await s.c.refresh();
    expect(s.chatIds()).not.toContain(A);
    // New activity does not bring it back (#343).
    s.chats.station[0] = chat(A, { last_active_at: new Date(T0 + 3_660_000).toISOString() });
    await s.c.refresh();
    expect(s.chatIds()).not.toContain(A);
  });

  it("an orchestrator's strip is made of its own chat and the Claude chats in its view, on both machines", async () => {
    const s = setup();
    s.chats.station.push(chat("station|web|s:sh", { kind: "shell" }));
    await s.c.open();
    s.view({}, true);
    await s.c.refresh();
    const sources = s.c.artifactSourcesFor("p_orch")!;
    expect(sources[0]).toMatchObject({ host: "station", projectId: "__reck_orchestrator__", paneId: "p_orch", projectTag: "" });
    expect(sources.slice(1).map((x) => [x.host, x.paneId, x.projectTag, x.projectName])).toEqual([
      ["station", "p_a", "ws", "Web Shop"],
      ["station", "p_b", "ws", "Web Shop"],
      ["local", "p_l", "no", "Notes"],
    ]);
    expect(s.c.artifactSourcesFor("p_a")).toBeNull();
  });

  describe("the panel and the strip from the daemon (reck.db)", () => {
    const flush = async () => { for (let i = 0; i < 4; i++) await new Promise((r) => setTimeout(r, 0)); };
    const withRoutes = (s: ReturnType<typeof setup>, artifacts: () => Promise<unknown>) => {
      const st = s.station as Record<string, unknown>;
      st.putOrchestratorPanel = vi.fn(async () => ({}));
      st.orchestratorArtifacts = vi.fn(artifacts);
      return st as unknown as { putOrchestratorPanel: ReturnType<typeof vi.fn>; orchestratorArtifacts: ReturnType<typeof vi.fn> };
    };

    it("sends its panel's chats once per change, not on every poll", async () => {
      const s = setup();
      const st = withRoutes(s, async () => ({ artifacts: [] }));
      await s.c.open();
      s.view({}, true);
      await s.c.refresh();
      await s.c.refresh();
      await flush();
      expect(st.putOrchestratorPanel).toHaveBeenCalledTimes(1);
      expect(st.putOrchestratorPanel).toHaveBeenCalledWith([A, B, L], undefined);
      s.chats.station.pop();
      await s.c.refresh();
      await flush();
      expect(st.putOrchestratorPanel).toHaveBeenCalledTimes(2);
      expect(st.putOrchestratorPanel).toHaveBeenLastCalledWith([A, L], undefined);
    });

    it("shows the daemon's chips, credited to the chats in its panel", async () => {
      const s = setup();
      withRoutes(s, async () => ({
        artifacts: [{
          url: "https://claude.ai/artifact/AAAAAAAAAAAA", title: "Plan", updated_at: new Date(T0).toISOString(),
          sources: [
            { chat_id: B, updated_at: new Date(T0).toISOString() },
            { chat_id: "station|__reck_orchestrator__|s:me", updated_at: new Date(T0 - 1).toISOString() },
          ],
        }],
      }));
      await s.c.open();
      s.view({}, true);
      await s.c.refresh();
      await flush();
      const chips = s.c.stripFor("p_orch")!;
      expect(chips).toHaveLength(1);
      expect(chips[0]).toMatchObject({ title: "Plan", tag: "ws", from: "Web Shop / b" });
      expect(chips[0].sources.map((x) => x.paneId)).toEqual(["p_b", "p_orch"]);
      expect(s.c.stripFor("p_a")).toBeNull();
    });

    it("asks a daemon without reck.db once a minute, not on every poll", async () => {
      const s = setup();
      const no = Object.assign(new Error("503 no reck.db"), { status: 503 });
      const st = withRoutes(s, async () => { throw no; });
      st.putOrchestratorPanel.mockImplementation(async () => { throw no; });
      await s.c.open();
      s.view({}, true);
      for (let i = 0; i < 4; i++) { await s.c.refresh(); await flush(); }
      expect(st.putOrchestratorPanel).toHaveBeenCalledTimes(1);
      expect(st.orchestratorArtifacts).toHaveBeenCalledTimes(1);
      s.setNow(T0 + 1000 + 61_000);
      await s.c.refresh();
      await flush();
      expect(st.putOrchestratorPanel).toHaveBeenCalledTimes(2);
    });

    it("falls back to gathering when the daemon has no strip route", async () => {
      const s = setup();
      withRoutes(s, async () => { throw new Error("503"); });
      await s.c.open();
      s.view({}, true);
      await s.c.refresh();
      await flush();
      expect(s.c.stripFor("p_orch")).toBeNull();
    });
  });

  describe("more than one orchestrator", () => {
    const OB = "o-0000000b";
    const two = (s: ReturnType<typeof setup>) => {
      (s.station as Record<string, unknown>).setFrontOrchestrator = vi.fn(async () => {});
      (s.station as Record<string, unknown>).listOrchestrators = vi.fn(async () => ({
        orchestrators: [
          { id: "main", name: "Orchestrator", first: true, stoplight: "gray" },
          { id: OB, name: "Research", first: false, stoplight: "gray" },
        ],
      }));
      s.station.openOrchestrator.mockImplementation(async (body: { orchestrator?: string } = {}) => ({
        project_id: "__reck_orchestrator__", pane_id: body.orchestrator ? "p_b" : "p_orch", orchestrator: body.orchestrator ?? "main",
      }));
    };
    const multiView = (s: ReturnType<typeof setup>, over: { a?: Partial<OrchViewEntry>; b?: Partial<OrchViewEntry> } = {}, first = false) =>
      s.view({ orchestrators: [
        { id: "main", name: "Orchestrator", first: true, pane_id: "p_orch", stoplight: "gray", placed: [], ...over.a },
        { id: OB, name: "Research", first: false, pane_id: "p_b", stoplight: "gray", placed: [], ...over.b },
      ] }, first);
    const pinnedTabs = (s: ReturnType<typeof setup>) => allTabs(s.tree()).filter((t) => t.pinned);
    const selectTab = (s: ReturnType<typeof setup>, tabId: string) => {
      const tree = s.tree() as SplitNode;
      const next = { ...tree, a: { ...(tree.a as LeafNode), activeTabId: tabId } };
      s.setTree(next);
      s.c.noteTree(next);
    };

    it("open() starts every orchestrator and pins one tab for each: the switcher", async () => {
      const s = setup({ launchExtras: async () => ["--remote-control"] });
      two(s);
      await s.c.open();
      expect(s.station.openOrchestrator).toHaveBeenCalledWith({ extra_args: ["--remote-control"] });
      expect(s.station.openOrchestrator).toHaveBeenCalledWith({ extra_args: ["--remote-control"], orchestrator: OB });
      expect(pinnedTabs(s).map((t) => [t.id, t.paneId, t.title])).toEqual([
        [ORCH_TAB_ID, "p_orch", "Orchestrator"],
        [orchestratorTabId(OB), "p_b", "Research"],
      ]);
      expect(s.c.projectIdForPane("p_b")).toBe("__reck_orchestrator__");
    });

    it("each orchestrator's strip gathers only its own view's chats", async () => {
      const s = setup();
      two(s);
      const onlyA = "station|web|s:only-a";
      const onlyB = "station|web|s:only-b";
      s.chats.station.push(chat(onlyA, { state: "asleep", awake: false }), chat(onlyB, { state: "asleep", awake: false }));
      await s.c.open();
      multiView(s, { a: { placed: [onlyA] }, b: { placed: [onlyB] } }, true);
      await s.c.refresh();
      const panes = (paneId: string) => s.c.artifactSourcesFor(paneId)!.map((x) => x.paneId);
      expect(panes("p_orch")).toContain("p_only-a");
      expect(panes("p_orch")).not.toContain("p_only-b");
      expect(panes("p_b")).toContain("p_only-b");
      expect(panes("p_b")).not.toContain("p_only-a");
      expect(s.c.artifactSourcesFor("p_b")![0]).toMatchObject({ paneId: "p_b", title: "Research" });
    });

    it("switching orchestrators shows each one's own chats", async () => {
      const s = setup();
      two(s);
      const onlyA = "station|web|s:only-a";
      const onlyB = "station|web|s:only-b";
      s.chats.station.push(chat(onlyA, { state: "asleep", awake: false }), chat(onlyB, { state: "asleep", awake: false }));
      await s.c.open();
      multiView(s, { a: { placed: [onlyA] }, b: { placed: [onlyB] } }, true);
      await s.c.refresh();
      expect(s.chatIds()).toContain(onlyA);
      expect(s.chatIds()).not.toContain(onlyB);
      selectTab(s, orchestratorTabId(OB));
      expect(s.chatIds()).toContain(onlyB);
      expect(s.chatIds()).not.toContain(onlyA);
      expect((s.tree() as SplitNode).a).toMatchObject({ activeTabId: orchestratorTabId(OB) });
      expect(s.deps.persist).toHaveBeenLastCalledWith(expect.objectContaining({ selected: OB }));
      // #283: the daemon is told which orchestrator is in front, once per switch.
      const front = (s.station as unknown as { setFrontOrchestrator: ReturnType<typeof vi.fn> }).setFrontOrchestrator;
      expect(front.mock.calls.map((c) => c[0])).toEqual(["main", OB]);
      // Closing a chat's tab takes it out of that orchestrator's view.
      s.c.removeTab(orchTabId(onlyB));
      expect(s.station.removeFromOrchestrateView).toHaveBeenCalledWith(onlyB, OB);
      selectTab(s, ORCH_TAB_ID);
      expect(s.chatIds()).toContain(onlyA);
    });

    it("closing a chat's tab hides it in that orchestrator's view only", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, {}, true);
      await s.c.refresh();
      expect(s.chatIds()).toContain(A);
      s.c.removeTab(orchTabId(A));
      expect(s.chatIds()).not.toContain(A);
      selectTab(s, orchestratorTabId(OB));
      expect(s.chatIds()).toContain(A);
      selectTab(s, ORCH_TAB_ID);
      expect(s.chatIds()).not.toContain(A);
    });

    // #283: a session orchestrator's panel holds only its own chats.
    it("own chats only: the session shows its placed chats, main every other awake one (#343)", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { placed: [B], own_chats_only: true } }, true);
      await s.c.refresh();
      expect(s.chatIds()).toEqual([A, L]);
      selectTab(s, orchestratorTabId(OB));
      expect(s.chatIds()).toEqual([B]);
      selectTab(s, ORCH_TAB_ID);
      expect(s.chatIds()).toEqual([A, L]);
    });

    it("a chat placed by a hidden orchestrator stays in main's view (#343)", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { placed: [B], hidden: true } }, true);
      await s.c.refresh();
      expect(s.chatIds()).toEqual([A, B, L]);
    });

    it("removeChat acts on the view the user was asked about, even after a switch (#351)", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, {}, true);
      await s.c.refresh();
      const asked = s.c.removable(orchTabId(A))!;
      expect(asked).toMatchObject({ chatId: A, orchestratorId: "main" });
      expect(s.c.removable(ORCH_TAB_ID)).toBeNull();
      selectTab(s, orchestratorTabId(OB));
      s.c.removeChat(asked);
      expect(s.chatIds()).toContain(A);
      selectTab(s, ORCH_TAB_ID);
      expect(s.chatIds()).not.toContain(A);
    });

    it("a view sent before the daemon took in a × does not bring the chat back (#343)", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { placed: [B] } }, true);
      await s.c.refresh();
      selectTab(s, orchestratorTabId(OB));
      s.c.removeTab(orchTabId(B));
      multiView(s, { b: { placed: [B] } }); // stale
      multiView(s, { b: { placed: [] } });
      expect(s.chatIds()).not.toContain(B);
      multiView(s, { b: { placed: [B] } }); // placed again
      expect(s.chatIds()).toContain(B);
    });

    it("a chat another orchestrator placed comes back to main when that one closes (#343)", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { placed: [B] } }, true);
      await s.c.refresh();
      expect(s.chatIds()).toEqual([A, L]);
      multiView(s, { b: { placed: [B], closed: true } });
      expect(s.chatIds()).toEqual([A, B, L]);
    });

    it("a chat closed here comes back when its orchestrator places it again", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { placed: [B], own_chats_only: true } }, true);
      await s.c.refresh();
      selectTab(s, orchestratorTabId(OB));
      s.c.removeTab(orchTabId(B));
      multiView(s, { b: { placed: [], own_chats_only: true } });
      expect(s.chatIds()).toEqual([]);
      multiView(s, { b: { placed: [B], own_chats_only: true } });
      expect(s.chatIds()).toEqual([B]);
    });

    it("a Show from another orchestrator switches to it and shows the chat", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { b: { show: { chat_id: A, seq: 1 } } }, true); // baseline
      multiView(s, { b: { show: { chat_id: B, seq: 2 } } });
      await vi.waitFor(() => expect(s.right().activeTabId).toBe(orchTabId(B)));
      expect((s.tree() as SplitNode).a).toMatchObject({ activeTabId: orchestratorTabId(OB) });
    });

    it("New conversation on an orchestrator's tab resets that orchestrator only", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      await s.c.reset(orchestratorTabId(OB));
      expect(s.station.resetOrchestrator).toHaveBeenCalledWith(OB);
      await s.c.reset(ORCH_TAB_ID);
      expect(s.station.resetOrchestrator).toHaveBeenLastCalledWith();
    });

    it("a closed orchestrator is not started, has no tab, and is not started again by the view", async () => {
      const s = setup();
      two(s);
      (s.station as Record<string, unknown>).listOrchestrators = vi.fn(async () => ({
        orchestrators: [
          { id: "main", name: "Orchestrator", first: true, stoplight: "gray" },
          { id: OB, name: "Research", first: false, stoplight: "gray", closed: true },
        ],
      }));
      await s.c.open();
      expect(s.station.openOrchestrator).toHaveBeenCalledTimes(1);
      expect(pinnedTabs(s).map((t) => t.id)).toEqual([ORCH_TAB_ID]);
      multiView(s, { b: { closed: true, pane_id: undefined } }, true);
      s.setNow(T0 + 60_000);
      multiView(s, { b: { closed: true, pane_id: undefined } });
      await Promise.resolve();
      expect(s.station.openOrchestrator).toHaveBeenCalledTimes(1);
      expect(s.c.closedOrchestrators()).toEqual([{ id: OB, name: "Research" }]);
    });

    // #283 round 2: a hidden orchestrator keeps running but has no tab.
    it("a hidden orchestrator, main too, has no tab and is offered to Show", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, { a: { hidden: true } }, true);
      expect(pinnedTabs(s).map((t) => t.id)).not.toContain(ORCH_TAB_ID);
      expect(pinnedTabs(s)).toHaveLength(1);
      expect(s.c.hiddenOrchestrators()).toEqual([{ id: "main", name: "Orchestrator" }]);
      expect(s.c.closedOrchestrators()).toEqual([]);
      multiView(s, {});
      expect(pinnedTabs(s)).toHaveLength(2);
      expect(s.c.hiddenOrchestrators()).toEqual([]);
    });

    it("hiding the selected orchestrator shows and reports a visible one", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, {}, true);
      multiView(s, { a: { hidden: true } });
      expect((s.tree() as SplitNode).a).toMatchObject({ activeTabId: orchestratorTabId(OB) });
      const front = (s.station as unknown as { setFrontOrchestrator: ReturnType<typeof vi.fn> }).setFrontOrchestrator;
      expect(front.mock.calls.at(-1)?.[0]).toBe(OB);
    });

    it("an orchestrator closed while shown loses its tab, even with its last pane known", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, {}, true);
      expect(pinnedTabs(s)).toHaveLength(2);
      multiView(s, { b: { closed: true, pane_id: undefined } });
      expect(pinnedTabs(s).map((t) => t.id)).toEqual([ORCH_TAB_ID]);
    });

    it("refreshList() takes in a new or reopened orchestrator and starts it", async () => {
      const s = setup();
      await s.c.open();
      two(s);
      await s.c.refreshList();
      expect(s.station.openOrchestrator).toHaveBeenLastCalledWith({ orchestrator: OB });
      expect(pinnedTabs(s).map((t) => [t.id, t.title])).toEqual([
        [ORCH_TAB_ID, "Orchestrator"],
        [orchestratorTabId(OB), "Research"],
      ]);
      expect(s.c.entry(OB)).toMatchObject({ name: "Research", first: false });
    });

    it("an orchestrator removed in Settings leaves the switcher", async () => {
      const s = setup();
      two(s);
      await s.c.open();
      multiView(s, {}, true);
      selectTab(s, orchestratorTabId(OB));
      s.view({});
      expect(pinnedTabs(s).map((t) => t.id)).toEqual([ORCH_TAB_ID]);
      expect((s.tree() as SplitNode).a).toMatchObject({ activeTabId: ORCH_TAB_ID });
    });
  });

  // #332: several Reck windows, each on its own orchestrator.
  describe("several windows", () => {
    const OB = "o-0000000b";
    const viewOf = (s: ReturnType<typeof setup>, seq: number, over: { main?: object; b?: object } = {}, first = false) =>
      s.view({
        orchestrators: [
          { id: "main", name: "Orchestrator", first: true, pane_id: "p_orch", placed: [], ...over.main },
          { id: OB, name: "Research", first: false, pane_id: "p_b", placed: [], show: { seq, chat_id: B }, ...over.b },
        ] as unknown as OrchViewEntry[],
      }, first);
    const opened = async (over: Partial<OrchDeps>) => {
      const s = setup(over);
      const st = s.station as unknown as Record<string, unknown>;
      st.setFrontOrchestrator = vi.fn(async () => ({}));
      st.listOrchestrators = vi.fn(async () => ({
        orchestrators: [
          { id: "main", name: "Orchestrator", first: true },
          { id: OB, name: "Research", first: false },
        ],
      }));
      s.c.takeForOpen();
      await s.c.open();
      viewOf(s, 0, {}, true);
      await s.c.refresh();
      return { ...s, front: st.setFrontOrchestrator as ReturnType<typeof vi.fn> };
    };
    const activeLeft = (s: { tree: () => TreeNode | null }) => {
      const t = s.tree()!;
      return ((t.kind === "split" ? t.a : t) as LeafNode).activeTabId;
    };
    const free = (taken: string[] = []) =>
      vi.fn((ids: string[]) => ({ id: ids.find((i) => !taken.includes(i)) ?? null, show: null as string | null }));

    it("opens on the first orchestrator no other window shows", async () => {
      const s = await opened({ claim: free(["main"]) , initial: { format: "split", ratio: 0.4 } });
      // The list is not known before the first open: it settles after it.
      expect(activeLeft(s)).toBe(orchestratorTabId(OB));
    });

    it("does not open when every orchestrator is taken", () => {
      const s = setup({ claim: free(["main"]) });
      expect(s.c.takeForOpen()).toBe(false);
    });

    it("refuses a tab another window shows, and stays where it was", async () => {
      const s = await opened({ claim: free([OB]) });
      expect(s.c.maySwitchTo(orchestratorTabId(OB))).toBe(false);
      expect(s.c.maySwitchTo(orchTabId(A))).toBe(true);
      expect(activeLeft(s)).toBe(ORCH_TAB_ID);
    });

    it("moves to a free orchestrator when its own is hidden, else leaves the view", async () => {
      const taken: string[] = [];
      const leave = vi.fn();
      const s = await opened({ claim: free(taken), leave });
      taken.push(OB);
      viewOf(s, 0, { main: { hidden: true } });
      expect(leave).toHaveBeenCalledOnce();
    });

    it("a Show another window must handle changes nothing here", async () => {
      const s = await opened({ claim: free(), mayShow: () => false });
      viewOf(s, 1);
      await s.c.refresh();
      expect(activeLeft(s)).toBe(ORCH_TAB_ID);
      expect(s.deps.raiseWindow).not.toHaveBeenCalled();
    });

    it("a Show for this window's orchestrator shows the chat", async () => {
      const s = await opened({ claim: free(), mayShow: (id) => id === OB });
      viewOf(s, 1);
      await s.c.refresh();
      expect(activeLeft(s)).toBe(orchestratorTabId(OB));
      expect(s.deps.raiseWindow).toHaveBeenCalledWith("p_b");
    });

    it("shows the marked chat when a marked orchestrator is opened", async () => {
      const s = await opened({ claim: vi.fn((ids: string[]) => ({ id: ids[0], show: ids[0] === OB ? B : null })) });
      const tree = s.tree() as SplitNode;
      s.c.noteTree({ ...tree, a: { ...(tree.a as LeafNode), activeTabId: orchestratorTabId(OB) } });
      await s.c.refresh();
      expect(s.right().activeTabId).toBe(orchTabId(B));
    });

    it("a click tells the daemon again after another window was in front; a repaint does not", async () => {
      const s = await opened({ claim: free() });
      expect(s.front).toHaveBeenCalledTimes(1);
      s.c.lostFront();
      await s.c.refresh();
      expect(s.front).toHaveBeenCalledTimes(1);
      s.c.tellFront();
      s.c.tellFront();
      expect(s.front).toHaveBeenCalledTimes(2);
    });

    it("leaves the panel of an orchestrator another window shows to that window", async () => {
      const put = vi.fn(async () => ({}));
      const s = await opened({ claim: free([OB]), shownElsewhere: (id) => id === OB });
      (s.station as unknown as Record<string, unknown>).putOrchestratorPanel = put;
      await s.c.refresh();
      expect(put.mock.calls.map((c) => (c as unknown[])[1])).toEqual([undefined]);
    });
  });
});
