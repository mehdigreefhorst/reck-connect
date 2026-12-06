import { describe, it, expect } from "vitest";
import type { PaneArtifact } from "@proto/proto";
import { PendingRemovals } from "./pending-removals";

function art(id: string): PaneArtifact {
  return { url: `https://claude.ai/artifact/${id}`, title: id, updated_at: "" };
}
const ids = (list: readonly PaneArtifact[]) => list.map((a) => a.title);

describe("PendingRemovals", () => {
  it("hides a removed artifact and returns the same list when nothing is pending", () => {
    const p = new PendingRemovals();
    const list = [art("b"), art("a")];
    expect(p.filter(list)).toBe(list);
    p.add(art("b").url);
    expect(ids(p.filter(list))).toEqual(["a"]);
    expect(list).toHaveLength(2);
  });

  it("keeps hiding it while a stale list still holds it, also after the daemon confirmed", () => {
    const p = new PendingRemovals();
    const stale = [art("b"), art("a")];
    p.add(art("b").url);
    p.settle(stale);
    p.confirm(art("b").url);
    p.settle(stale); // a poll sent before the removal, answered after it
    expect(ids(p.filter(stale))).toEqual(["a"]);
    expect(p.size).toBe(1);
  });

  it("forgets a confirmed removal once a list arrives without it", () => {
    const p = new PendingRemovals();
    p.add(art("b").url);
    p.settle([art("a")]); // not confirmed yet: still pending
    expect(p.size).toBe(1);
    p.confirm(art("b").url);
    p.settle([art("a")]);
    expect(p.size).toBe(0);
    // Published again later: it shows.
    expect(ids(p.filter([art("b"), art("a")]))).toEqual(["b", "a"]);
  });

  it("a cancelled removal shows the artifact again", () => {
    const p = new PendingRemovals();
    p.add(art("b").url);
    p.cancel(art("b").url);
    expect(ids(p.filter([art("b")]))).toEqual(["b"]);
    p.confirm(art("b").url); // a late confirm of something not pending is ignored
    expect(p.size).toBe(0);
  });
});
