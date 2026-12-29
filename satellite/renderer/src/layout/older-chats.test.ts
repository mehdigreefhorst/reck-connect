import { describe, expect, it } from "vitest";
import type { Pane, SleepRecord } from "@proto/proto";
import type { LeafNode, SplitNode, TreeNode } from "./split-tree";
import { hideTabs, isOlderChat, lastActive, olderTabIds, settleActiveTabs } from "./older-chats";

const NOW = Date.parse("2026-12-29T12:00:00Z");
const H = 3_600_000;
const at = (hoursAgo: number) => new Date(NOW - hoursAgo * H).toISOString();
const sleep = (over: Partial<SleepRecord>): SleepRecord => ({ slept_at: at(1), reason: "memory_floor", ...over });
const pane = (over: Partial<Pane> = {}): Pane =>
  ({ id: "p", kind: "claude", state: "hibernated", stoplight: "gray", ...over }) as Pane;

const leaf = (id: string, ids: string[], active = ids[0]): LeafNode => ({
  kind: "leaf",
  id,
  tabs: ids.map((t) => ({ id: t, paneId: "p_" + t, title: t, kind: "claude", host: "station" })),
  activeTabId: active,
});
const split = (id: string, a: TreeNode, b: TreeNode): SplitNode => ({ kind: "split", id, dir: "vertical", ratio: 0.3, a, b });

describe("lastActive", () => {
  it("takes the idle time off the moment it fell asleep", () => {
    expect(lastActive(sleep({ slept_at: at(2), idle_seconds: 3 * 3600 }))).toBe(NOW - 5 * H);
  });
  it("counts a wake after that sleep", () => {
    expect(lastActive(sleep({ slept_at: at(90), woke_at: at(3) }))).toBe(NOW - 3 * H);
  });
});

describe("isOlderChat", () => {
  it.each([
    ["asleep, active 23 h ago", pane({ last_sleep: sleep({ slept_at: at(23) }) }), false],
    ["asleep, active exactly 24 h ago", pane({ last_sleep: sleep({ slept_at: at(24) }) }), false],
    ["asleep, active 25 h ago", pane({ last_sleep: sleep({ slept_at: at(25) }) }), true],
    ["slept lately after two idle days", pane({ last_sleep: sleep({ slept_at: at(1), idle_seconds: 48 * 3600 }) }), true],
    ["asleep without a record", pane(), true],
    ["a date that does not parse", pane({ last_sleep: sleep({ slept_at: "?" }) }), false],
    ["running since long ago", pane({ state: "running", last_sleep: sleep({ slept_at: at(200) }) }), false],
    ["a shell", pane({ kind: "shell" }), false],
    ["codex", pane({ kind: "codex" }), false],
  ])("%s → %s", (_name, p, want) => {
    expect(isOlderChat(p as Pane, NOW)).toBe(want);
  });
});

describe("olderTabIds", () => {
  it("matches host and pane, and leaves ended tabs alone", () => {
    const tree = leaf("l", ["a", "b", "c"]);
    tree.tabs[1].host = "local";
    tree.tabs[2].ended = true;
    const old = ["a", "b", "c"].map((t) => pane({ id: "p_" + t }));
    expect([...olderTabIds(tree, { station: old }, NOW)]).toEqual(["a"]);
    expect(olderTabIds(null, { station: old }, NOW).size).toBe(0);
  });
});

describe("hideTabs", () => {
  it("returns the same tree when nothing is hidden", () => {
    const tree = split("s", leaf("l1", ["a"]), leaf("l2", ["b"]));
    expect(hideTabs(tree, new Set())).toBe(tree);
  });
  it("collapses a box left empty and keeps the other ids", () => {
    const tree = split("s1", leaf("l1", ["a"]), split("s2", leaf("l2", ["b"]), leaf("l3", ["c", "d"], "d")));
    expect(hideTabs(tree, new Set(["b", "c"]))).toEqual(split("s1", leaf("l1", ["a"]), leaf("l3", ["d"])));
  });
  it("is null when every tab is hidden", () => {
    expect(hideTabs(split("s", leaf("l1", ["a"]), leaf("l2", ["b"])), new Set(["a", "b"]))).toBeNull();
  });
});

describe("settleActiveTabs", () => {
  it("moves the active tab off a hidden one, keeping every tab", () => {
    const out = settleActiveTabs(leaf("l", ["a", "b", "c"], "c"), new Set(["c"])) as LeafNode;
    expect(out.activeTabId).toBe("b");
    expect(out.tabs).toHaveLength(3);
  });
  it("leaves a box alone when all of it is hidden, or its active tab is shown", () => {
    const all = leaf("l", ["a", "b"], "b");
    expect(settleActiveTabs(all, new Set(["a", "b"]))).toBe(all);
    expect(settleActiveTabs(all, new Set(["a"]))).toBe(all);
  });
});
