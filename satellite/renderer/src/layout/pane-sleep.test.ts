import { describe, it, expect } from "vitest";
import type { Pane } from "@proto/proto";
import { PaneSleepStore } from "./pane-sleep";

function pane(id: string, over: Partial<Pane> = {}): Pane {
  return { id, kind: "claude", state: "running", stoplight: "gray", ...over } as Pane;
}

describe("PaneSleepStore", () => {
  it("reports hibernated and keep-awake from the daemon's pane list", () => {
    const s = new PaneSleepStore();
    s.update("station", [
      pane("a", { state: "hibernated" }),
      pane("b", { keep_awake: true }),
      pane("c"),
    ]);
    expect(s.get("a")).toEqual({ hibernated: true, keepAwake: false });
    expect(s.get("b")).toEqual({ hibernated: false, keepAwake: true });
    expect(s.get("c")).toEqual({ hibernated: false, keepAwake: false });
    expect(s.get("unknown")).toBeUndefined();
  });

  it("update returns true only when something visible changed", () => {
    const s = new PaneSleepStore();
    expect(s.update("station", [pane("a")])).toBe(true);
    expect(s.update("station", [pane("a")])).toBe(false);
    expect(s.update("station", [pane("a", { state: "hibernated" })])).toBe(true);
    expect(s.update("station", [pane("a", { state: "hibernated" })])).toBe(false);
    expect(s.update("station", [pane("a", { state: "running" })])).toBe(true);
  });

  it("forgets panes of that host that are gone, but leaves other hosts alone", () => {
    const s = new PaneSleepStore();
    s.update("station", [pane("a", { state: "hibernated" })]);
    s.update("local", [pane("l", { state: "hibernated" })]);
    expect(s.update("station", [])).toBe(true);
    expect(s.get("a")).toBeUndefined();
    expect(s.get("l")).toEqual({ hibernated: true, keepAwake: false });
  });

  it("setKeepAwake applies an optimistic local change", () => {
    const s = new PaneSleepStore();
    s.update("station", [pane("a")]);
    s.setKeepAwake("a", true);
    expect(s.get("a")).toEqual({ hibernated: false, keepAwake: true });
    s.setKeepAwake("ghost", true);
    expect(s.get("ghost")).toBeUndefined();
  });
});

describe("PaneSleepStore sleep records", () => {
  const record = { slept_at: "2026-12-04T09:23:00Z", reason: "memory_floor" as const, floor_percent: 25 };

  it("keeps the pane's last sleep record", () => {
    const s = new PaneSleepStore();
    s.update("station", [pane("a", { state: "hibernated", last_sleep: record })]);
    expect(s.get("a")?.lastSleep).toEqual(record);
    s.update("station", [pane("a", { state: "hibernated" })]);
    expect(s.get("a")?.lastSleep).toBeUndefined();
  });

  it("a new record counts as a change", () => {
    const s = new PaneSleepStore();
    s.update("station", [pane("a", { state: "hibernated" })]);
    expect(s.update("station", [pane("a", { state: "hibernated", last_sleep: record })])).toBe(true);
    expect(s.update("station", [pane("a", { state: "hibernated", last_sleep: { ...record } })])).toBe(false);
    expect(
      s.update("station", [pane("a", { state: "hibernated", last_sleep: { ...record, reason: "memory_budget" } })]),
    ).toBe(true);
  });
});
