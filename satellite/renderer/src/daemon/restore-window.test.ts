import { describe, expect, it, vi } from "vitest";
import { mayStillRestore } from "./restore-window";

describe("mayStillRestore", () => {
  it.each([
    [5, true],
    [119, true],
    [120, false],
    [90_000, false],
  ])("daemon up %i s → %s", async (uptime_sec, want) => {
    expect(await mayStillRestore(["station"], async () => ({ uptime_sec }))).toBe(want);
  });
  it("is true when one of the daemons is new, or does not answer", async () => {
    const up = { station: 9000, local: 3 };
    expect(await mayStillRestore(["station", "local"], async (h) => ({ uptime_sec: up[h] }))).toBe(true);
    expect(await mayStillRestore(["station"], async () => Promise.reject(new Error("down")))).toBe(true);
  });
  it("asks nobody when no host misses a tab", async () => {
    const health = vi.fn();
    expect(await mayStillRestore([], health)).toBe(false);
    expect(health).not.toHaveBeenCalled();
  });
});
