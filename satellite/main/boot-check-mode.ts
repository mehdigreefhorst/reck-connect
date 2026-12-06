// boot-check-mode.ts — let the installer start a built app once, on its
// own, and learn whether it boots (#300).
//
// `RECK_BOOT_CHECK=1 <App>/Contents/MacOS/<App> --user-data-dir=<tmp>`
// opens the main window, waits until the renderer has booted or shown
// "Boot error: …", prints one line `RECK_BOOT_CHECK {"ok":…}` on stdout
// and exits (0 booted, 1 not). It never starts the local daemon. Without
// --user-data-dir it refuses at once, so it can't read or write the real
// app's settings. `--user-data-dir` is honoured in every mode: main.ts's
// app.setName() otherwise repoints userData to the real folder.

export const BOOT_CHECK_LINE = "RECK_BOOT_CHECK ";

export type BootCheckMode =
  | { active: false; userData: string | null }
  | { active: true; userData: string; switches: string[] }
  | { active: true; refuse: string };

export function bootCheckMode(
  env: NodeJS.ProcessEnv | Record<string, string | undefined>,
  getSwitch: (name: string) => string,
): BootCheckMode {
  const userData = getSwitch("user-data-dir").trim() || null;
  if (env.RECK_BOOT_CHECK !== "1") return { active: false, userData };
  if (!userData) {
    return { active: true, refuse: "a boot check needs its own --user-data-dir; refusing to touch the real app data" };
  }
  // use-mock-keychain: safeStorage must not ask macOS for its Keychain
  // key; that puts a SecurityAgent password prompt on the user's screen.
  return { active: true, userData, switches: ["use-mock-keychain"] };
}

export interface BootState {
  status: string;
  splashGone: boolean;
}

export type BootVerdict = { done: false } | { done: true; ok: true } | { done: true; ok: false; reason: string };

export function bootVerdict(s: BootState): BootVerdict {
  const status = (s.status ?? "").trim();
  if (/^boot error/i.test(status)) return { done: true, ok: false, reason: status };
  // The splash goes only when boot() dismisses it, or after the boot-error
  // handler has written its message, so gone-without-error means booted.
  if (!s.splashGone) return { done: false };
  return { done: true, ok: true };
}

/** Run in the renderer: the status bar and whether the splash is gone. */
export const BOOT_STATE_SCRIPT = `(() => {
  const el = document.getElementById("boot-splash");
  return {
    status: document.getElementById("status-bar")?.textContent ?? "",
    splashGone: !el || el.classList.contains("boot-splash-dismissed"),
  };
})()`;

export async function runBootProbe(
  read: () => Promise<BootState>,
  opts: { limitMs: number; everyMs: number; readMs?: number },
): Promise<{ ok: true } | { ok: false; reason: string }> {
  const readMs = opts.readMs ?? 2_000;
  const readWithLimit = () =>
    new Promise<BootState>((resolve, reject) => {
      const t = setTimeout(() => reject(new Error("no answer from the page")), readMs);
      read().then(
        (v) => { clearTimeout(t); resolve(v); },
        (e) => { clearTimeout(t); reject(e); },
      );
    });
  const t0 = Date.now();
  let last = "";
  for (;;) {
    try {
      const s = await readWithLimit();
      last = s.status;
      const v = bootVerdict(s);
      if (v.done) return v.ok ? { ok: true } : { ok: false, reason: v.reason };
    } catch (e) {
      last = e instanceof Error ? e.message : String(e);
    }
    if (Date.now() - t0 > opts.limitMs) {
      return { ok: false, reason: `did not finish booting in ${Math.round(opts.limitMs / 1000)} s (last: ${last || "empty"})` };
    }
    await new Promise((r) => setTimeout(r, opts.everyMs));
  }
}

type ProcessLike = {
  env: Record<string, string | undefined>;
  on(event: "uncaughtException" | "unhandledRejection", fn: (e: unknown) => void): unknown;
  stdout: { write(s: string, cb?: () => void): unknown };
  exit(code: number): never | void;
};

/** In boot-check mode, turn any uncaught main-process error into a failed verdict. */
export function installBootCheckGuard(proc: ProcessLike): boolean {
  if (proc.env.RECK_BOOT_CHECK !== "1") return false;
  const fail = (e: unknown) => {
    const msg = e instanceof Error ? e.stack ?? e.message : String(e);
    writeVerdictThenExit(proc, { ok: false, reason: `main process: ${msg}` });
  };
  proc.on("uncaughtException", fail);
  proc.on("unhandledRejection", fail);
  return true;
}

type ExitLike = {
  stdout: { write(s: string, cb?: () => void): unknown };
  exit(code: number): never | void;
};

/**
 * Print the verdict line, then exit once it has been flushed: on a pipe,
 * exiting right after write() can lose the line. Falls back to exiting
 * after `fallbackMs` if the flush never calls back.
 */
export function writeVerdictThenExit(
  proc: ExitLike,
  result: { ok: true } | { ok: false; reason: string },
  opts: { fallbackMs: number } = { fallbackMs: 2_000 },
): void {
  const code = result.ok ? 0 : 1;
  let done = false;
  const exit = () => {
    if (done) return;
    done = true;
    proc.exit(code);
  };
  setTimeout(exit, opts.fallbackMs);
  proc.stdout.write(BOOT_CHECK_LINE + JSON.stringify(result) + "\n", exit);
}
