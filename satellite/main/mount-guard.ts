// Keeps a dead projects mount from freezing the app (#353).
//
// When the fuse-t/sshfs connection behind ~/reck/projects dies, a file call
// inside it doesn't fail: it never returns. Made synchronously it stops the
// main thread. Made asynchronously it holds one of libuv's four threads, so
// a few of them stop every other file call in the app. Node can't cancel
// either, so the answer is a time limit plus never adding a second call
// while one is known to hang.

import { brand } from "./brand";
import { randomUUID } from "node:crypto";
import fsp from "node:fs/promises";
import path from "node:path";

import { resolveInsideAllowedRoots } from "./file-allowlist";

/** A healthy mount answers in well under a second, also uncached. */
export const MOUNT_CALL_TIMEOUT_MS = 5_000;
/** For reading a whole file, which a slow link may stretch. */
export const MOUNT_READ_TIMEOUT_MS = 20_000;

export class MountUnavailableError extends Error {
  constructor() {
    super(`the station's files aren't reachable right now. ${brand.shortName} is reconnecting; try again in a moment.`);
    this.name = "MountUnavailableError";
  }
}

const TIMED_OUT = Symbol("timed out");

/** `op`'s result, or TIMED_OUT after `ms`; `op` itself keeps running. */
async function within<T>(op: Promise<T>, ms: number): Promise<T | typeof TIMED_OUT> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<typeof TIMED_OUT>((resolve) => {
    timer = setTimeout(() => resolve(TIMED_OUT), ms);
  });
  try {
    return await Promise.race([op, timeout]);
  } finally {
    clearTimeout(timer);
  }
}

export interface GuardOptions {
  /** How long to wait for the call; null for a write, which must not be reported failed while it may still land. */
  limitMs?: number | null;
}

export interface MountGuard {
  /** Whether `target` is the mount or inside it, by name. */
  covers(target: string): boolean;
  /**
   * Run `op`, which touches `target`. Rejects with MountUnavailableError
   * when it takes too long, and at once while an earlier one still hangs.
   * A target outside the mount runs without a limit. Don't nest: an `op`
   * that calls `run` waits for a slot it may be holding itself.
   */
  run<T>(target: string, op: () => Promise<T>, opts?: GuardOptions): Promise<T>;
}

/** Calls into the mount at a time: with the sentinel check that is 3 of libuv's 4 threads. */
export const MAX_MOUNT_CALLS = 2;

export function createMountGuard(
  mountPoint: string,
  timeoutMs = MOUNT_CALL_TIMEOUT_MS,
  /** For a slot: as long as the slowest read, so slow isn't taken for dead. */
  queueMs = MOUNT_READ_TIMEOUT_MS,
): MountGuard {
  const root = path.resolve(mountPoint);
  // Calls past their limit. Unmounting fails them, which empties this again.
  const hung = new Set<Promise<unknown>>();
  let running = 0;
  const queue: Array<(granted: boolean) => void> = [];

  /** A slot is held until the call settles, not until we stop waiting for it. */
  const release = () => {
    const next = queue.shift();
    if (next) next(true);
    else running--;
  };
  const acquire = async (): Promise<void> => {
    if (running < MAX_MOUNT_CALLS) {
      running++;
      return;
    }
    let answer!: (granted: boolean) => void;
    const answered = new Promise<boolean>((resolve) => { answer = resolve; });
    queue.push(answer);
    const res = await within(answered, queueMs);
    if (res === true) return;
    const at = queue.indexOf(answer);
    if (at >= 0) queue.splice(at, 1);
    else if (res === TIMED_OUT) void answered.then((granted) => granted && release()); // answered at the same moment
    throw new MountUnavailableError();
  };

  const covers = (target: string) => {
    const p = path.resolve(target);
    return p === root || p.startsWith(root + path.sep);
  };
  return {
    covers,
    async run(target, op, { limitMs = timeoutMs } = {}) {
      if (!covers(target)) return op();
      if (hung.size > 0) throw new MountUnavailableError();
      await acquire();
      if (hung.size > 0) {
        release();
        throw new MountUnavailableError();
      }
      const pending = Promise.resolve().then(op);
      const settled = () => {
        hung.delete(pending);
        release();
      };
      pending.then(settled, settled);
      if (limitMs === null) return pending;
      const res = await within(pending, limitMs);
      if (res !== TIMED_OUT) return res;
      hung.add(pending);
      for (const refuse of queue.splice(0)) refuse(false);
      throw new MountUnavailableError();
    },
  };
}

/**
 * `resolveInsideAllowedRoots` that can't hang: throws MountUnavailableError
 * instead. A target outside the mount is checked against the other roots
 * first, so a local file opens while the mount is dead.
 */
export async function resolveGuarded(
  guard: MountGuard | undefined,
  roots: readonly string[],
  target: string,
): Promise<string | null> {
  if (!guard) return resolveInsideAllowedRoots(roots, target);
  if (guard.covers(target)) return guard.run(target, () => resolveInsideAllowedRoots(roots, target));
  const mounted = roots.filter((r) => guard.covers(r));
  const local = await resolveInsideAllowedRoots(roots.filter((r) => !guard.covers(r)), target);
  if (local !== null || mounted.length === 0) return local;
  return guard.run(mounted[0], () => resolveInsideAllowedRoots(mounted, target));
}

/**
 * Resolves when the mount really answers. Its sentinel alone isn't proof:
 * macOS answers that from its cache after the mount has died (#355). A name
 * nobody asked for before has to go to the mount, so "no such file" is a
 * live answer.
 */
export async function askMount(sentinel: string, stat: (p: string) => Promise<unknown> = fsp.stat): Promise<void> {
  await stat(sentinel);
  const unseen = path.join(path.dirname(sentinel), `.reck-mount-probe-${randomUUID()}`);
  await stat(unseen).catch((e: NodeJS.ErrnoException) => {
    if (e.code !== "ENOENT") throw e;
  });
}

/**
 * A repeatable check that never has more than one `op` outstanding: while
 * one hangs, the next calls wait on that same one, up to `timeoutMs` each.
 */
export function createProbe(op: () => Promise<unknown>, timeoutMs: number): () => Promise<void> {
  let pending: Promise<unknown> | null = null;
  return async () => {
    if (!pending) {
      const started = op();
      pending = started;
      const settled = () => { pending = null; };
      started.then(settled, settled);
    }
    if ((await within(pending, timeoutMs)) === TIMED_OUT) throw new Error("stat timeout");
  };
}
