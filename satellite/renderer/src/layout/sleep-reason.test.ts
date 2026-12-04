import { describe, it, expect } from "vitest";
import type { SleepRecord } from "@proto/proto";
import { sleepReasonLine } from "./sleep-reason";

// Local times, so the expected clock text does not depend on the zone the
// tests run in.
const now = new Date(2026, 11, 4, 11, 0);
const at = (h: number, m: number, day = 4) => new Date(2026, 11, day, h, m).toISOString();
const rec = (over: Partial<SleepRecord>): SleepRecord => ({
  slept_at: at(9, 23),
  reason: "other",
  ...over,
});

describe("sleepReasonLine", () => {
  it("free memory below the floor", () => {
    const r = rec({ reason: "memory_floor", available_mb: 2949, total_mb: 16384, floor_percent: 25 });
    expect(sleepReasonLine(r, now)).toBe("Asleep since 09:23 — free memory was 18% (floor 25%)");
  });

  it("free memory below the floor, total unknown", () => {
    const r = rec({ reason: "memory_floor", floor_percent: 25 });
    expect(sleepReasonLine(r, now)).toBe("Asleep since 09:23 — free memory was low (floor 25%)");
  });

  it("chats over the memory budget", () => {
    const r = rec({ reason: "memory_budget", chats_mb: 7066, budget_mb: 6144 });
    expect(sleepReasonLine(r, now)).toBe("Asleep since 09:23 — chats used 6.9 GB (limit 6 GB)");
  });

  it("budget figures under a gigabyte stay in MB", () => {
    const r = rec({ reason: "memory_budget", chats_mb: 600, budget_mb: 512 });
    expect(sleepReasonLine(r, now)).toBe("Asleep since 09:23 — chats used 600 MB (limit 512 MB)");
  });

  it("restart without enough memory", () => {
    const r = rec({ reason: "restart_low_memory", slept_at: at(10, 24), available_mb: 200, total_mb: 1000 });
    expect(sleepReasonLine(r, now)).toBe(
      "Asleep since the daemon restarted at 10:24 — not enough memory to wake every chat",
    );
  });

  it("restart of a chat from before the awake flag", () => {
    const r = rec({ reason: "restart_legacy", slept_at: at(10, 24) });
    expect(sleepReasonLine(r, now)).toBe("Asleep since the daemon restarted at 10:24");
  });

  it("put to sleep by the user", () => {
    expect(sleepReasonLine(rec({ reason: "user" }), now)).toBe("Asleep since 09:23 — you put it to sleep");
  });

  it("other and unknown reasons say only when", () => {
    expect(sleepReasonLine(rec({ reason: "other" }), now)).toBe("Asleep since 09:23");
    expect(sleepReasonLine(rec({ reason: "something_new" as SleepRecord["reason"] }), now)).toBe(
      "Asleep since 09:23",
    );
  });

  it("names the day when it was not today", () => {
    const r = rec({ reason: "other", slept_at: at(22, 5, 3) });
    expect(sleepReasonLine(r, now)).toBe("Asleep since 3 Dec 22:05");
  });

  it("no record, or no usable time, gives no line", () => {
    expect(sleepReasonLine(undefined, now)).toBeNull();
    expect(sleepReasonLine(null, now)).toBeNull();
    expect(sleepReasonLine(rec({ slept_at: "not a time" }), now)).toBeNull();
  });
});
