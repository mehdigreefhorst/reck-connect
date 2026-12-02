import { describe, it, expect } from "vitest";
import { allTabs, isValidTreeNode, type LeafNode, type SplitNode } from "../layout/split-tree";
import { buildOrchTree, orchTabId, ORCH_LEAF_LEFT, ORCH_LEAF_RIGHT, ORCH_SPLIT } from "./tree";
import type { OrchTab } from "./view-model";

function ot(id: string, over: Partial<OrchTab> = {}): OrchTab {
  return {
    chatId: id, host: "station", projectId: "web", projectName: "Web Shop", projectTag: "ws",
    paneId: "p_" + id, title: id, kind: "claude", sleeping: false, lastActiveAt: 0, placed: false, ...over,
  };
}
const base = { orchestratorPaneId: "p_orch", home: "station" as const, previous: null, ratio: 0.42 };

describe("buildOrchTree", () => {
  it("split: left leaf holds only the pinned orchestrator tab, right leaf the chats", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("a"), ot("b", { host: "local" })], format: "split" }) as SplitNode;
    expect(tree).toMatchObject({ kind: "split", id: ORCH_SPLIT, dir: "vertical", ratio: 0.42 });
    const left = tree.a as LeafNode;
    const right = tree.b as LeafNode;
    expect(left.id).toBe(ORCH_LEAF_LEFT);
    expect(left.tabs).toHaveLength(1);
    expect(left.tabs[0]).toMatchObject({ pinned: true, paneId: "p_orch", title: "Orchestrator", kind: "claude", host: "station" });
    expect(right.id).toBe(ORCH_LEAF_RIGHT);
    expect(right.tabs.map((t) => t.paneId)).toEqual(["p_a", "p_b"]);
    expect(right.tabs[1]).toMatchObject({ host: "local", projectId: "web", projectTag: "ws" });
    expect(right.tabs.some((t) => t.pinned)).toBe(false);
    expect(right.activeTabId).toBe(right.tabs[0].id);
    expect(isValidTreeNode(tree)).toBe(true);
  });

  it("single: one leaf, orchestrator tab first and pinned", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("a"), ot("b")], format: "single" }) as LeafNode;
    expect(tree.kind).toBe("leaf");
    expect(tree.id).toBe(ORCH_LEAF_LEFT);
    expect(tree.tabs.map((t) => t.paneId)).toEqual(["p_orch", "p_a", "p_b"]);
    expect(tree.tabs[0].pinned).toBe(true);
    expect(tree.activeTabId).toBe(tree.tabs[0].id);
    expect(isValidTreeNode(tree)).toBe(true);
  });

  it("keeps the previously active tab active when it is still present", () => {
    const first = buildOrchTree({ ...base, tabs: [ot("a"), ot("b")], format: "split" }) as SplitNode;
    const chosen = { ...first, b: { ...(first.b as LeafNode), activeTabId: orchTabId("station", "p_b") } };
    const next = buildOrchTree({ ...base, tabs: [ot("c"), ot("b"), ot("a")], format: "split", previous: chosen }) as SplitNode;
    expect((next.b as LeafNode).activeTabId).toBe(orchTabId("station", "p_b"));
    const gone = buildOrchTree({ ...base, tabs: [ot("c"), ot("a")], format: "split", previous: chosen }) as SplitNode;
    expect((gone.b as LeafNode).activeTabId).toBe(orchTabId("station", "p_c"));

    const single = buildOrchTree({ ...base, tabs: [ot("a"), ot("b")], format: "single" }) as LeafNode;
    const onB = { ...single, activeTabId: orchTabId("station", "p_b") };
    expect((buildOrchTree({ ...base, tabs: [ot("b"), ot("a")], format: "single", previous: onB }) as LeafNode).activeTabId)
      .toBe(orchTabId("station", "p_b"));
    expect((buildOrchTree({ ...base, tabs: [ot("a")], format: "single", previous: onB }) as LeafNode).activeTabId)
      .toBe(orchTabId("station", "p_orch"));
  });

  it("keeps the user's split position", () => {
    const first = buildOrchTree({ ...base, tabs: [ot("a")], format: "split" }) as SplitNode;
    const dragged = { ...first, ratio: 0.6 };
    expect((buildOrchTree({ ...base, tabs: [ot("a")], format: "split", previous: dragged }) as SplitNode).ratio).toBe(0.6);
  });

  it("with no chats, split format still renders the orchestrator alone", () => {
    const tree = buildOrchTree({ ...base, tabs: [], format: "split" }) as LeafNode;
    expect(tree.kind).toBe("leaf");
    expect(tree.id).toBe(ORCH_LEAF_LEFT);
    expect(tree.tabs.map((t) => t.paneId)).toEqual(["p_orch"]);
  });

  it("tab ids are stable: o_<host>_<paneId>", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("a", { host: "local" })], format: "single" });
    expect(allTabs(tree).map((t) => t.id)).toEqual(["o_station_p_orch", "o_local_p_a"]);
  });

  it("carries the chat's session id and marks nothing as ended", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("a", { sessionId: "sid" })], format: "single" });
    expect(allTabs(tree)[1]).toMatchObject({ sessionId: "sid" });
    expect(allTabs(tree).some((t) => t.ended)).toBe(false);
  });
});
