import { describe, it, expect } from "vitest";
import { bootCheckMode, bootVerdict, runBootProbe, BOOT_CHECK_LINE, installBootCheckGuard, writeVerdictThenExit } from "./boot-check-mode";

// #300: the installer starts a built app once before installing it. That
// copy must never touch the real app's data: on 6 Dec a packaged build
// ignored --user-data-dir (main.ts calls app.setName, which repoints
// userData) and wrote the real settings.json.

describe("bootCheckMode", () => {
  const sw = (v: string) => (name: string) => (name === "user-data-dir" ? v : "");

  it("is off without RECK_BOOT_CHECK, and still honours --user-data-dir", () => {
    expect(bootCheckMode({}, sw(""))).toEqual({ active: false, userData: null });
    expect(bootCheckMode({}, sw("/tmp/u"))).toEqual({ active: false, userData: "/tmp/u" });
  });

  it("runs with its own user-data folder and a mock keychain", () => {
    // Without the mock keychain, safeStorage asks macOS to create its key
    // and SecurityAgent puts a password prompt on the user's screen (6 Dec).
    expect(bootCheckMode({ RECK_BOOT_CHECK: "1" }, sw("/tmp/u"))).toEqual({
      active: true,
      userData: "/tmp/u",
      switches: ["use-mock-keychain"],
    });
  });

  it("refuses to run on the real data: no --user-data-dir, no boot check", () => {
    const m = bootCheckMode({ RECK_BOOT_CHECK: "1" }, sw(""));
    expect(m.active).toBe(true);
    expect("refuse" in m && m.refuse).toMatch(/user-data-dir/);
  });
});

describe("bootVerdict", () => {
  it("fails on the renderer's boot error", () => {
    const v = bootVerdict({ status: "Boot error: VITE_RECK_STATION_ROOT is required at build time (Vite env)", splashGone: true });
    expect(v).toMatchObject({ done: true, ok: false });
    expect(v.done && !v.ok && v.reason).toMatch(/required at build time/);
  });

  it("waits while the splash is up", () => {
    expect(bootVerdict({ status: "Loading…", splashGone: false })).toEqual({ done: false });
  });

  it("passes once the splash is gone without a boot error", () => {
    // The splash goes only when boot() dismisses it, or after the
    // boot-error handler has written its message.
    expect(bootVerdict({ status: "Loading…", splashGone: true })).toEqual({ done: true, ok: true });
  });
});

describe("runBootProbe", () => {
  it("polls the page until it has a verdict", async () => {
    const states = [
      { status: "Loading…", splashGone: false },
      { status: "Loading…", splashGone: false },
      { status: "Connected", splashGone: true },
    ];
    let i = 0;
    const r = await runBootProbe(async () => states[Math.min(i++, states.length - 1)], { limitMs: 5_000, everyMs: 1 });
    expect(r).toEqual({ ok: true });
    expect(i).toBe(3);
  });

  it("reports the boot error", async () => {
    const r = await runBootProbe(async () => ({ status: "Boot error: boom", splashGone: true }), { limitMs: 5_000, everyMs: 1 });
    expect(r).toEqual({ ok: false, reason: "Boot error: boom" });
  });

  it("gives up after the limit", async () => {
    const r = await runBootProbe(async () => ({ status: "Loading…", splashGone: false }), { limitMs: 20, everyMs: 5 });
    expect(r.ok).toBe(false);
    expect(!r.ok && r.reason).toMatch(/did not finish booting/);
  });

  it("gives up even when a read never answers", async () => {
    const r = await runBootProbe(() => new Promise<never>(() => {}), { limitMs: 30, everyMs: 5, readMs: 10 });
    expect(r.ok).toBe(false);
    expect(!r.ok && r.reason).toMatch(/did not finish booting.*no answer from the page/);
  });

  it("reports a page that can't be read", async () => {
    const r = await runBootProbe(async () => { throw new Error("render process gone"); }, { limitMs: 20, everyMs: 5 });
    expect(r).toMatchObject({ ok: false });
    expect(!r.ok && r.reason).toMatch(/render process gone/);
  });
});

describe("BOOT_CHECK_LINE", () => {
  it("is a stable prefix the script can find in the app's stdout", () => {
    expect(BOOT_CHECK_LINE).toBe("RECK_BOOT_CHECK ");
  });
});

describe("installBootCheckGuard", () => {
  function fakeProc(env: Record<string, string>) {
    const handlers: Record<string, (e: unknown) => void> = {};
    const out: string[] = [];
    const exits: number[] = [];
    return {
      handlers, out, exits,
      proc: {
        env,
        on: (ev: string, fn: (e: unknown) => void) => { handlers[ev] = fn; },
        stdout: { write: (s: string, cb?: () => void) => { out.push(s); cb?.(); } },
        exit: (c: number) => { exits.push(c); },
      },
    };
  }

  it("does nothing outside a boot check", () => {
    const f = fakeProc({});
    expect(installBootCheckGuard(f.proc)).toBe(false);
    expect(Object.keys(f.handlers)).toEqual([]);
  });

  it("turns an uncaught error into a failed verdict and exits", () => {
    const f = fakeProc({ RECK_BOOT_CHECK: "1" });
    expect(installBootCheckGuard(f.proc)).toBe(true);
    f.handlers.uncaughtException(new Error("cannot read ~/.config"));
    expect(f.out.join("")).toMatch(/^RECK_BOOT_CHECK \{"ok":false,"reason":"main process: Error: cannot read ~\/.config/);
    expect(f.exits).toEqual([1]); // exits once the line is written (the fake writes at once)
  });

  it("does the same for an unhandled rejection", () => {
    const f = fakeProc({ RECK_BOOT_CHECK: "1" });
    installBootCheckGuard(f.proc);
    f.handlers.unhandledRejection("nope");
    expect(f.out.join("")).toContain('"reason":"main process: nope"');
  });
});

describe("writeVerdictThenExit", () => {
  it("exits only after the line has been flushed", () => {
    const calls: string[] = [];
    let flush: (() => void) | undefined;
    writeVerdictThenExit(
      { stdout: { write: (s: string, cb?: () => void) => { calls.push("write " + s.trim()); flush = cb; return true; } }, exit: (c: number) => { calls.push("exit " + c); } },
      { ok: true },
      { fallbackMs: 10_000 },
    );
    expect(calls).toEqual(['write RECK_BOOT_CHECK {"ok":true}']);
    flush!();
    expect(calls).toEqual(['write RECK_BOOT_CHECK {"ok":true}', "exit 0"]);
  });

  it("exits anyway if the flush never calls back", async () => {
    const calls: string[] = [];
    writeVerdictThenExit(
      { stdout: { write: () => true }, exit: (c: number) => { calls.push("exit " + c); } },
      { ok: false, reason: "x" },
      { fallbackMs: 5 },
    );
    await new Promise((r) => setTimeout(r, 30));
    expect(calls).toEqual(["exit 1"]);
  });
});
