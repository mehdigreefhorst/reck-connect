import { describe, it, expect } from "vitest";
import type { Pane, PaneArtifact } from "@proto/proto";
import { PaneArtifactStore, sameArtifacts } from "./pane-artifacts";

function art(id: string, title = id): PaneArtifact {
  return { url: `https://claude.ai/artifact/${id}`, title, updated_at: "2026-12-06T12:00:00Z" };
}

function pane(id: string, artifacts?: PaneArtifact[]): Pane {
  return { id, kind: "claude", state: "running", stoplight: "gray", artifacts } as Pane;
}

describe("PaneArtifactStore", () => {
  it("keeps each pane's artifacts in the daemon's order", () => {
    const s = new PaneArtifactStore();
    s.update("station", [pane("a", [art("two"), art("one")]), pane("b")]);
    expect(s.get("a").map((x) => x.title)).toEqual(["two", "one"]);
    expect(s.get("b")).toEqual([]);
    expect(s.get("unknown")).toEqual([]);
  });

  it("update returns true only when a strip changed", () => {
    const s = new PaneArtifactStore();
    expect(s.update("station", [pane("a")])).toBe(false);
    expect(s.update("station", [pane("a", [art("one")])])).toBe(true);
    expect(s.update("station", [pane("a", [art("one")])])).toBe(false);
    expect(s.update("station", [pane("a", [art("one", "renamed")])])).toBe(true);
    expect(s.update("station", [pane("a", [art("two"), art("one", "renamed")])])).toBe(true);
    expect(s.update("station", [pane("a", [art("one", "renamed"), art("two")])])).toBe(true);
    expect(s.update("station", [pane("a")])).toBe(true);
    expect(s.update("station", [pane("a")])).toBe(false);
  });

  it("forgets that host's panes that are gone, and leaves other hosts alone", () => {
    const s = new PaneArtifactStore();
    s.update("station", [pane("a", [art("one")])]);
    s.update("local", [pane("l", [art("two")])]);
    expect(s.update("station", [])).toBe(true);
    expect(s.get("a")).toEqual([]);
    expect(s.get("l")).toHaveLength(1);
  });

  it("remove hides one artifact at once, without touching the list it was given", () => {
    const s = new PaneArtifactStore();
    const given = [art("two"), art("one")];
    s.update("station", [pane("a", given)]);
    s.remove("a", "https://claude.ai/artifact/two");
    expect(s.get("a").map((x) => x.title)).toEqual(["one"]);
    expect(given).toHaveLength(2);
    s.remove("unknown", "x");
  });

  it("a poll that still lists a removed artifact does not bring it back", () => {
    const s = new PaneArtifactStore();
    const two = "https://claude.ai/artifact/two";
    s.update("station", [pane("a", [art("two"), art("one")])]);
    s.remove("a", two);
    // Sent before the removal, answered after it: nothing changes on screen.
    expect(s.update("station", [pane("a", [art("two"), art("one")])])).toBe(false);
    expect(s.get("a").map((x) => x.title)).toEqual(["one"]);
    s.confirmRemoval("a", two);
    expect(s.update("station", [pane("a", [art("two"), art("one")])])).toBe(false);
    expect(s.get("a").map((x) => x.title)).toEqual(["one"]);
    // The daemon's list agrees: still no visible change, and the removal is done.
    expect(s.update("station", [pane("a", [art("one")])])).toBe(false);
    // Published again later: it shows.
    expect(s.update("station", [pane("a", [art("two"), art("one")])])).toBe(true);
    expect(s.get("a").map((x) => x.title)).toEqual(["two", "one"]);
  });

  it("removing the last artifact empties the strip and survives the daemon agreeing", () => {
    const s = new PaneArtifactStore();
    const one = "https://claude.ai/artifact/one";
    s.update("station", [pane("a", [art("one")])]);
    s.remove("a", one);
    expect(s.get("a")).toEqual([]);
    expect(s.update("station", [pane("a", [art("one")])])).toBe(false);
    s.confirmRemoval("a", one);
    expect(s.update("station", [pane("a")])).toBe(false);
    expect(s.get("a")).toEqual([]);
    expect(s.update("station", [pane("a", [art("one")])])).toBe(true);
  });

  it("a refused removal shows the artifact again, with what was published meanwhile", () => {
    const s = new PaneArtifactStore();
    const two = "https://claude.ai/artifact/two";
    s.update("station", [pane("a", [art("two"), art("one")])]);
    s.remove("a", two);
    s.update("station", [pane("a", [art("three"), art("two"), art("one")])]);
    s.cancelRemoval("a", two);
    expect(s.get("a").map((x) => x.title)).toEqual(["three", "two", "one"]);
    s.cancelRemoval("unknown", two);
  });
});

describe("sameArtifacts", () => {
  it("compares url, title and order", () => {
    expect(sameArtifacts([], [])).toBe(true);
    expect(sameArtifacts([art("a")], [art("a")])).toBe(true);
    expect(sameArtifacts([art("a")], [art("a", "x")])).toBe(false);
    expect(sameArtifacts([art("a"), art("b")], [art("b"), art("a")])).toBe(false);
    expect(sameArtifacts([art("a")], [])).toBe(false);
  });
});
