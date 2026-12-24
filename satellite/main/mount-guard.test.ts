import { describe, expect, it, vi } from "vitest";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { askMount, createMountGuard, createProbe, MAX_MOUNT_CALLS, MountUnavailableError, resolveGuarded } from "./mount-guard";

const MOUNT = "/Users/x/reck/projects";
const FILE = `${MOUNT}/app/.claude/worktrees/w/a.md`;

/** A file call on a dead mount: pending until the mount is taken down. */
function hanging() {
  let fail!: (e: Error) => void;
  const op = vi.fn(() => new Promise<string>((_, reject) => { fail = reject; }));
  return { op, unmount: () => fail(new Error("ENXIO")) };
}

describe("createMountGuard (#353)", () => {
  it("passes results and errors through on a healthy mount", async () => {
    const g = createMountGuard(MOUNT, 20);
    await expect(g.run(FILE, async () => "ok")).resolves.toBe("ok");
    await expect(g.run(FILE, async () => { throw new Error("ENOENT"); })).rejects.toThrow("ENOENT");
  });

  it("gives up on a call that hangs, and starts no more until it settles", async () => {
    const g = createMountGuard(MOUNT, 20);
    const dead = hanging();
    await expect(g.run(FILE, dead.op)).rejects.toBeInstanceOf(MountUnavailableError);
    const next = vi.fn(async () => "ok");
    await expect(g.run(FILE, next)).rejects.toBeInstanceOf(MountUnavailableError);
    expect(next).not.toHaveBeenCalled();
    dead.unmount();
    await new Promise((r) => setTimeout(r, 0));
    await expect(g.run(FILE, next)).resolves.toBe("ok");
  });

  it("leaves files outside the mount alone, also while the mount hangs", async () => {
    const g = createMountGuard(MOUNT, 20);
    await expect(g.run(FILE, hanging().op)).rejects.toBeInstanceOf(MountUnavailableError);
    await expect(g.run("/Users/x/notes.md", async () => "ok")).resolves.toBe("ok");
    await expect(g.run(`${MOUNT}-backup/a.md`, async () => "ok")).resolves.toBe("ok");
  });
});

describe("createMountGuard limits calls at a time", () => {
  it("never holds more than its share of threads, however many clicks come at once", async () => {
    const g = createMountGuard(MOUNT, 20);
    const dead = hanging();
    const all = await Promise.allSettled(Array.from({ length: 6 }, () => g.run(FILE, dead.op)));
    expect(all.every((r) => r.status === "rejected" && r.reason instanceof MountUnavailableError)).toBe(true);
    expect(dead.op.mock.calls.length).toBeLessThanOrEqual(MAX_MOUNT_CALLS);
  });

  it("runs queued calls as others finish", async () => {
    const g = createMountGuard(MOUNT, 500);
    let now = 0, most = 0;
    const op = async () => {
      most = Math.max(most, ++now);
      await new Promise((r) => setTimeout(r, 2));
      now--;
      return "ok";
    };
    await expect(Promise.all(Array.from({ length: 9 }, () => g.run(FILE, op)))).resolves.toHaveLength(9);
    expect(most).toBe(MAX_MOUNT_CALLS);
  });

  it("a slow but working mount is not called unreachable: queued calls wait for slow reads", async () => {
    const g = createMountGuard(MOUNT, 10, 500);
    const slowRead = () => new Promise<string>((r) => setTimeout(() => r("text"), 60));
    const reads = [1, 2].map(() => g.run(FILE, slowRead, { limitMs: 500 }));
    await expect(g.run(FILE, async () => "ok")).resolves.toBe("ok");
    await expect(Promise.all(reads)).resolves.toEqual(["text", "text"]);
  });

  it("queued calls fail as soon as a running one proves the mount dead", async () => {
    const g = createMountGuard(MOUNT, 20, 60_000);
    const dead = hanging();
    const started = Date.now();
    await Promise.allSettled(Array.from({ length: 5 }, () => g.run(FILE, dead.op)));
    expect(Date.now() - started).toBeLessThan(2_000);
  });

  it("waits for a write however long it takes, and reports its real result", async () => {
    const g = createMountGuard(MOUNT, 5);
    const slow = () => new Promise<string>((r) => setTimeout(() => r("written"), 40));
    await expect(g.run(FILE, slow, { limitMs: null })).resolves.toBe("written");
  });
});

describe("resolveGuarded", () => {
  it("opens a local file while the mount is dead, and refuses one outside the roots", async () => {
    const tmp = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "reck-guard-")));
    try {
      const mount = path.join(tmp, "mount");
      const file = path.join(tmp, "home", "a.md");
      fs.mkdirSync(mount);
      fs.mkdirSync(path.dirname(file));
      fs.writeFileSync(file, "x");
      const g = createMountGuard(mount, 10);
      await expect(g.run(mount, hanging().op)).rejects.toBeInstanceOf(MountUnavailableError);
      await expect(resolveGuarded(g, [mount, path.dirname(file)], file)).resolves.toBe(file);
      await expect(resolveGuarded(undefined, [mount], file)).resolves.toBeNull();
      await expect(resolveGuarded(createMountGuard(mount, 1000), [mount], file)).resolves.toBeNull();
    } finally {
      fs.rmSync(tmp, { recursive: true, force: true });
    }
  });
});

describe("createProbe (#353)", () => {
  it("never has more than one check outstanding, and recovers when it settles", async () => {
    const dead = hanging();
    const probe = createProbe(dead.op, 10);
    for (let i = 0; i < 5; i++) await expect(probe()).rejects.toThrow("stat timeout");
    expect(dead.op).toHaveBeenCalledTimes(1);
    dead.unmount();
    await new Promise((r) => setTimeout(r, 0));
    dead.op.mockImplementation(async () => "ok");
    await expect(probe()).resolves.toBeUndefined();
  });
});

describe("askMount", () => {
  const sentinel = `${MOUNT}/.reck-mount-sentinel`;
  const enoent = () => Promise.reject(Object.assign(new Error("no such file"), { code: "ENOENT" }));

  it("asks for a new name each time, and takes 'no such file' as a live answer", async () => {
    const asked: string[] = [];
    const stat = (p: string) => { asked.push(p); return p === sentinel ? Promise.resolve() : enoent(); };
    await askMount(sentinel, stat);
    await askMount(sentinel, stat);
    expect(new Set(asked).size).toBe(3);
  });

  it("does not take a cached sentinel on a dead mount for a live one", async () => {
    const stat = (p: string) => (p === sentinel ? Promise.resolve() : new Promise(() => {}));
    await expect(createProbe(() => askMount(sentinel, stat), 10)()).rejects.toThrow("stat timeout");
  });

  it("fails when there is no sentinel (nothing mounted)", async () => {
    await expect(askMount(sentinel, enoent)).rejects.toThrow("no such file");
  });
});
