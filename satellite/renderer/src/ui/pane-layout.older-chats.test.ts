// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { allTabs, switchTab, type LeafNode, type SplitNode, type TreeNode } from "../layout/split-tree";
import type { PaneSleepInfo } from "../layout/pane-sleep";

const made = vi.hoisted(() => ({ urls: [] as string[], disposed: [] as string[] }));
vi.mock("@client-core/terminal/terminal-pane", () => ({
  TerminalPane: class {
    container = document.createElement("div");
    private url: string;
    constructor(props: { wsUrl: string }) {
      this.url = props.wsUrl;
      made.urls.push(this.url);
    }
    dispose() {
      made.disposed.push(this.url);
    }
    mount() {}
    setVisible() {}
    refit() {
      return true;
    }
    focus() {}
    isAtBottom() {
      return true;
    }
    scrollToBottom() {}
    getViewportOffsetFromBottom() {
      return 0;
    }
  },
}));

import { PaneLayout, type PaneLayoutCallbacks } from "./pane-layout";
import { closeContextMenu } from "./context-menu";

const leaf = (id: string, ids: string[], active = ids[0]): LeafNode => ({
  kind: "leaf",
  id,
  tabs: ids.map((t) => ({ id: t, paneId: "p_" + t, title: "Chat " + t, kind: "claude", host: "station" })),
  activeTabId: active,
});
const split = (a: TreeNode, b: TreeNode): SplitNode => ({ kind: "split", id: "s", dir: "vertical", ratio: 0.5, a, b });
const daysAgo = (d: number) => new Date(Date.now() - d * 86_400_000).toISOString();

let root: HTMLElement;
let sleep: Map<string, PaneSleepInfo>;
let saved: (TreeNode | null)[];
let layout: PaneLayout;
let reorders: unknown[][];

function asleep(tabId: string, days: number): void {
  sleep.set("p_" + tabId, {
    hibernated: true,
    keepAwake: false,
    lastSleep: { slept_at: daysAgo(days), reason: "memory_floor" },
  });
}
const titles = () => [...root.querySelectorAll(".tab .tab-title")].map((e) => e.textContent);
const button = () => root.querySelector<HTMLButtonElement>(".tab-older");
const rows = () => [...document.querySelectorAll<HTMLButtonElement>(".context-menu button")];

beforeEach(() => {
  made.urls.length = made.disposed.length = 0;
  sleep = new Map();
  saved = [];
  reorders = [];
  root = document.createElement("div");
  document.body.appendChild(root);
  const cb = {
    root,
    buildWsUrl: (id: string) => id,
    buildWsSubprotocols: () => [],
    onActiveLeafChange: () => {},
    onStoplightChange: () => {},
    onExit: () => {},
    onTreeChange: (t: TreeNode | null) => saved.push(t),
    getStoplight: () => "gray",
    getPaneSleep: (id: string) => sleep.get(id),
    onSwitchTab: (l: string, t: string) => {
      layout.setTree(switchTab(layout.getTree()!, l, t));
      layout.focusLeaf(l);
    },
    onReorderTab: (...a: unknown[]) => reorders.push(a),
  } as unknown as PaneLayoutCallbacks;
  layout = new PaneLayout(cb);
});
afterEach(() => {
  closeContextMenu();
  layout.dispose();
  root.remove();
});

describe("PaneLayout older chats", () => {
  it("opens no terminal for a folded tab, and keeps it in the tree", () => {
    layout.setTree(leaf("l", ["a", "b", "c"], "c"), { persist: false, folded: new Set(["b", "c"]) });
    expect(made.urls).toEqual(["p_a"]);
    expect(titles()).toEqual(["Chat a"]);
    expect(button()!.textContent).toContain("2 older");
    expect(allTabs(layout.getTree())).toHaveLength(3);
    // "Active" is what is on screen, so ⌘W cannot reach a folded chat.
    expect((layout.getTree() as LeafNode).activeTabId).toBe("a");
  });

  it("has no button without folded tabs", () => {
    layout.setTree(leaf("l", ["a"]));
    expect(button()).toBeNull();
  });

  it("lists them newest first and opens the one clicked, in its own box", () => {
    asleep("b", 9);
    asleep("c", 3);
    layout.setTree(split(leaf("l1", ["a"]), leaf("l2", ["b", "c"])), { persist: false, folded: new Set(["b", "c"]) });
    expect(root.querySelectorAll(".pane-leaf")).toHaveLength(1);
    button()!.click();
    expect(rows().map((r) => r.textContent)).toEqual(["Chat c · 3 d ago", "Chat b · 9 d ago"]);
    rows()[1].click();
    expect(made.urls).toEqual(["p_a", "p_b"]);
    expect(root.querySelectorAll(".pane-leaf")).toHaveLength(2);
    expect(layout.getActiveLeafId()).toBe("l2");
    expect(button()!.textContent).toContain("1 older");
    expect(allTabs(saved.at(-1)!)).toHaveLength(3);
  });

  it("lists the older chats in the pane area when nothing else is there", () => {
    asleep("a", 2);
    layout.setTree(leaf("l", ["a", "b"]), { persist: false, folded: new Set(["a", "b"]) });
    expect(made.urls).toEqual([]);
    expect(layout.getShownTree()).toBeNull();
    const list = [...root.querySelectorAll<HTMLButtonElement>(".older-chats button")];
    expect(list.map((b) => b.textContent)).toEqual(["Chat a · 2 d ago", "Chat b"]);
    list[0].click();
    expect(titles()).toEqual(["Chat a"]);
    expect(root.querySelector(".empty-state")).toBeNull();
  });

  it("does not keep a box active once only folded tabs are left in it", () => {
    const tree = split(leaf("l1", ["a"]), leaf("l2", ["b", "c"]));
    layout.setTree(tree, { folded: new Set(["c"]) });
    layout.focusLeaf("l2");
    layout.setTree(split(leaf("l1", ["a"]), leaf("l2", ["c"])));
    expect(layout.getActiveLeafId()).toBe("l1");
    expect(made.disposed).toEqual(["p_b"]);
    layout.focusLeaf("l2");
    expect(layout.getActiveLeafId()).toBe("l1");
  });

  it("shows a folded chat that woke up, but not one whose state is unknown", () => {
    asleep("b", 5);
    asleep("c", 5);
    layout.setTree(leaf("l", ["a", "b", "c"]), { folded: new Set(["b", "c"]) });
    sleep.set("p_b", { hibernated: false, keepAwake: false });
    sleep.delete("p_c"); // the daemon restarted: pane ids are new
    layout.refresh();
    expect(titles()).toEqual(["Chat a", "Chat b"]);
  });

  it("counts folded tabs in the index of a drop", () => {
    layout.setTree(leaf("l", ["x", "a", "y", "b"], "a"), { folded: new Set(["x", "y"]) });
    const [a, b] = [...root.querySelectorAll<HTMLElement>(".tab")];
    b.dispatchEvent(new Event("dragstart"));
    a.dispatchEvent(new MouseEvent("drop", { clientX: -1 }));
    expect(reorders).toEqual([["l", "b", 1]]);
  });
});
