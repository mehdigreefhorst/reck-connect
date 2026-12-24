import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { shareRemount } from "./share-remount";

describe("shareRemount", () => {
  beforeEach(() => void vi.useFakeTimers());
  afterEach(() => void vi.useRealTimers());

  it("windows asking together share one remount", async () => {
    const remount = vi.fn(async () => ({ ok: true }));
    const ask = shareRemount(remount, 15_000);
    await Promise.all([ask(), ask()]);
    expect(remount).toHaveBeenCalledOnce();
  });

  it("shares one that worked for a while, then remounts again", async () => {
    const remount = vi.fn(async () => ({ ok: true }));
    const ask = shareRemount(remount, 15_000);
    await ask();
    vi.advanceTimersByTime(14_000);
    await ask();
    expect(remount).toHaveBeenCalledTimes(1);
    vi.advanceTimersByTime(2_000);
    await ask();
    expect(remount).toHaveBeenCalledTimes(2);
  });

  it("never shares one that failed: Retry tries again", async () => {
    const remount = vi.fn().mockResolvedValueOnce({ ok: false }).mockRejectedValueOnce(new Error("x")).mockResolvedValue({ ok: true });
    const ask = shareRemount(remount, 15_000);
    expect(await ask()).toEqual({ ok: false });
    await expect(ask()).rejects.toThrow("x");
    expect(await ask()).toEqual({ ok: true });
  });

  it("shares a slow one however long it takes", async () => {
    let finish: (r: { ok: boolean }) => void = () => {};
    const remount = vi.fn(() => new Promise<{ ok: boolean }>((r) => { finish = r; }));
    const ask = shareRemount(remount, 15_000);
    const a = ask();
    vi.advanceTimersByTime(60_000);
    const b = ask();
    finish({ ok: true });
    await Promise.all([a, b]);
    expect(remount).toHaveBeenCalledOnce();
  });
});
