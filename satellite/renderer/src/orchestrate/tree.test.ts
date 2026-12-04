import { describe, it, expect } from "vitest";
import { allTabs, isValidTreeNode, type LeafNode, type SplitNode } from "../layout/split-tree";
import { buildOrchTree, orchestratorOfTab, orchestratorTabId, orchTabId, ORCH_LEAF_LEFT, ORCH_LEAF_RIGHT, ORCH_SPLIT, ORCH_TAB_ID } from "./tree";
import type { OrchTab } from "./view-model";

function ot(id: string, over: Partial<OrchTab> = {}): OrchTab {
  return {
    chatId: id, host: "station", projectId: "web", projectName: "Web Shop", projectTag: "ws",
    paneId: "p_" + id, title: id, kind: "claude", sleeping: false, lastActiveAt: 0, placed: false, ...over,
  };
}
const base = { orchestrators: [{ id: "main", paneId: "p_orch", title: "Orchestrator" }], selected: "main", home: "station" as const, previous: null, ratio: 0.42 };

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
    const chosen = { ...first, b: { ...(first.b as LeafNode), activeTabId: orchTabId("b") } };
    const next = buildOrchTree({ ...base, tabs: [ot("c"), ot("b"), ot("a")], format: "split", previous: chosen }) as SplitNode;
    expect((next.b as LeafNode).activeTabId).toBe(orchTabId("b"));
    const gone = buildOrchTree({ ...base, tabs: [ot("c"), ot("a")], format: "split", previous: chosen }) as SplitNode;
    expect((gone.b as LeafNode).activeTabId).toBe(orchTabId("c"));

    const single = buildOrchTree({ ...base, tabs: [ot("a"), ot("b")], format: "single" }) as LeafNode;
    const onB = { ...single, activeTabId: orchTabId("b") };
    expect((buildOrchTree({ ...base, tabs: [ot("b"), ot("a")], format: "single", previous: onB }) as LeafNode).activeTabId)
      .toBe(orchTabId("b"));
    expect((buildOrchTree({ ...base, tabs: [ot("a")], format: "single", previous: onB }) as LeafNode).activeTabId)
      .toBe(ORCH_TAB_ID);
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

  it("tab ids follow the chat, not the pane, so a resumed chat keeps its tab", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("station|web|s:abc", { host: "local", paneId: "p_new" })], format: "single" });
    expect(allTabs(tree).map((t) => t.id)).toEqual(["o_orchestrator", "o_station|web|s:abc"]);
  });

  it("carries the chat's session id and marks nothing as ended", () => {
    const tree = buildOrchTree({ ...base, tabs: [ot("a", { sessionId: "sid" })], format: "single" });
    expect(allTabs(tree)[1]).toMatchObject({ sessionId: "sid" });
    expect(allTabs(tree).some((t) => t.ended)).toBe(false);
  });

  it("gives every orchestrator a pinned tab, the switcher, with the selected one active", () => {
    const two = { ...base, orchestrators: [...base.orchestrators, { id: "o-0000000b", paneId: "p_b", title: "Research" }], selected: "o-0000000b" };
    const split = buildOrchTree({ ...two, tabs: [ot("a")], format: "split" }) as SplitNode;
    const left = split.a as LeafNode;
    expect(left.tabs.map((t) => [t.id, t.paneId, t.title, t.pinned])).toEqual([
      [ORCH_TAB_ID, "p_orch", "Orchestrator", true],
      [orchestratorTabId("o-0000000b"), "p_b", "Research", true],
    ]);
    expect(left.activeTabId).toBe(orchestratorTabId("o-0000000b"));
    const single = buildOrchTree({ ...two, tabs: [ot("a")], format: "single", previous: { ...left, activeTabId: ORCH_TAB_ID } }) as LeafNode;
    expect(single.tabs.map((t) => t.id)).toEqual([ORCH_TAB_ID, orchestratorTabId("o-0000000b"), orchTabId("a")]);
    expect(single.activeTabId).toBe(orchestratorTabId("o-0000000b"));
    expect(orchestratorOfTab(orchestratorTabId("o-0000000b"))).toBe("o-0000000b");
    expect(orchestratorOfTab(ORCH_TAB_ID)).toBe("main");
    expect(orchestratorOfTab(orchTabId("station|web|s:a"))).toBeNull();
  });
});
