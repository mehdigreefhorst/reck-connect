import { describe, it, expect } from "vitest";

import { WebglBudget, type WebglBudgetHolder, DEFAULT_MAX_WEBGL_PANES } from "./webgl-budget";

// A holder that records what the budget asked of it. `onSlotFree`
// re-acquires the way TerminalPane does, so grant chains are exercised.
function holder(budget: WebglBudget, name: string) {
  const log: string[] = [];
  const h: WebglBudgetHolder & { log: string[]; name: string } = {
    name,
    log,
    onWebglEvicted() {
      log.push("evicted");
    },
    onWebglSlotFree() {
      log.push("slot-free");
      budget.acquire(h);
    },
  };
  return h;
}

describe("WebglBudget", () => {
  it("defaults to a cap well under Chromium's 16 contexts per renderer", () => {
    expect(DEFAULT_MAX_WEBGL_PANES).toBeGreaterThanOrEqual(8);
    expect(DEFAULT_MAX_WEBGL_PANES).toBeLessThanOrEqual(12);
  });

  it("grants slots up to the cap without evicting anyone", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    const c = holder(b, "c");
    b.acquire(a);
    b.acquire(c);
    expect(b.holderCount()).toBe(2);
    expect(a.log).toEqual([]);
    expect(c.log).toEqual([]);
  });

  it("evicts the least recently shown holder when the cap is reached", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    const c = holder(b, "c");
    const d = holder(b, "d");
    b.acquire(a);
    b.acquire(c);
    b.acquire(d);
    expect(a.log).toEqual(["evicted"]);
    expect(c.log).toEqual([]);
    expect(b.holds(a)).toBe(false);
    expect(b.holds(c)).toBe(true);
    expect(b.holds(d)).toBe(true);
    expect(b.holderCount()).toBe(2);
  });

  it("re-acquiring a held slot marks it most recently shown (LRU order)", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    const c = holder(b, "c");
    const d = holder(b, "d");
    b.acquire(a);
    b.acquire(c);
    b.acquire(a); // a is shown again: c is now the oldest
    b.acquire(d);
    expect(c.log).toEqual(["evicted"]);
    expect(a.log).toEqual([]);
    expect(b.holds(a)).toBe(true);
  });

  it("hands a freed slot to an evicted holder that still wants one", () => {
    const b = new WebglBudget(1);
    const a = holder(b, "a");
    const c = holder(b, "c");
    b.acquire(a);
    b.acquire(c); // evicts a; a is still visible, so it waits
    expect(b.isWaiting(a)).toBe(true);
    b.release(c);
    expect(a.log).toEqual(["evicted", "slot-free"]);
    expect(b.holds(a)).toBe(true);
    expect(b.isWaiting(a)).toBe(false);
  });

  it("does not hand a slot to a waiting holder that was released (hidden or closed)", () => {
    const b = new WebglBudget(1);
    const a = holder(b, "a");
    const c = holder(b, "c");
    b.acquire(a);
    b.acquire(c);
    b.release(a); // a was waiting; hiding it takes it out of the queue
    b.release(c);
    expect(a.log).toEqual(["evicted"]);
    expect(b.holderCount()).toBe(0);
  });

  it("tryAcquire takes a free slot but never evicts", () => {
    const b = new WebglBudget(1);
    const a = holder(b, "a");
    const c = holder(b, "c");
    expect(b.tryAcquire(a)).toBe(true);
    expect(b.tryAcquire(c)).toBe(false);
    expect(a.log).toEqual([]);
    expect(b.holds(a)).toBe(true);
    expect(b.holds(c)).toBe(false);
  });

  it("tryAcquire on a held slot keeps it without reordering the LRU", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    const c = holder(b, "c");
    const d = holder(b, "d");
    b.acquire(a);
    b.acquire(c);
    expect(b.tryAcquire(a)).toBe(true);
    b.acquire(d); // a is still the oldest
    expect(a.log).toEqual(["evicted"]);
    expect(c.log).toEqual([]);
  });

  it("has no withdraw(): release covers hidden panes", () => {
    expect((new WebglBudget(1) as unknown as Record<string, unknown>).withdraw).toBeUndefined();
  });

  it("lets a holder wait for a slot after losing its context", () => {
    const b = new WebglBudget(1);
    const a = holder(b, "a");
    const c = holder(b, "c");
    b.acquire(a);
    b.release(a);
    b.wait(a);
    expect(b.isWaiting(a)).toBe(true);
    b.acquire(c);
    b.release(c);
    expect(b.holds(a)).toBe(true);
  });

  it("release is idempotent and safe for holders it never saw", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    expect(() => b.release(a)).not.toThrow();
    b.acquire(a);
    b.release(a);
    b.release(a);
    expect(b.holderCount()).toBe(0);
  });

  it("acquire removes the holder from the waiting list", () => {
    const b = new WebglBudget(2);
    const a = holder(b, "a");
    b.wait(a);
    b.acquire(a);
    expect(b.isWaiting(a)).toBe(false);
    expect(b.holds(a)).toBe(true);
  });

  it("never lets the holder count exceed the cap", () => {
    const b = new WebglBudget(3);
    const hs = Array.from({ length: 20 }, (_, i) => holder(b, `h${i}`));
    for (const h of hs) b.acquire(h);
    expect(b.holderCount()).toBe(3);
    expect(hs.slice(-3).every((h) => b.holds(h))).toBe(true);
  });

  it("rejects a non-positive cap", () => {
    expect(() => new WebglBudget(0)).toThrow();
  });
});
