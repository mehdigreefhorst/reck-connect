// Tests for station-folder-inspect.ts — the read-only look at a folder that
// already sits where a new project wanted to go. What matters:
//
//   1. **It never writes.** The command is `cd` + `git config --get`; the
//      import flow relies on that to promise the folder is left untouched.
//   2. **The slug is validated before anything spawns**, same boundary as the
//      clone and rsync handlers.
//   3. **Credentials embedded in `origin` never reach the renderer.**

import { describe, it, expect, beforeEach, vi } from "vitest";
import { EventEmitter } from "node:events";

const STATION_ROOT = process.env.RECK_STATION_ROOT ?? "/Users/reck-connect/projects";
process.env.RECK_STATION_ROOT = STATION_ROOT;

type IpcHandler = (event: unknown, ...args: unknown[]) => unknown;
const handlers = new Map<string, IpcHandler>();

vi.mock("electron", () => ({
  ipcMain: {
    handle: (channel: string, fn: IpcHandler) => {
      handlers.set(channel, fn);
    },
  },
}));

class FakeChildProcess extends EventEmitter {
  stdout = new EventEmitter();
  stderr = new EventEmitter();
}

type SpawnCall = { bin: string; args: string[]; proc: FakeChildProcess };
const spawned: SpawnCall[] = [];
let onSpawn: (call: SpawnCall) => void = () => {};

vi.mock("node:child_process", () => {
  const spawn = (bin: unknown, args: unknown) => {
    const proc = new FakeChildProcess();
    const call: SpawnCall = {
      bin: String(bin),
      args: Array.isArray(args) ? (args as string[]).map(String) : [],
      proc,
    };
    spawned.push(call);
    Promise.resolve().then(() => onSpawn(call));
    return proc;
  };
  return { spawn, ChildProcess: class ChildProcess {}, default: { spawn } };
});

const { registerStationFolderInspectIpc, buildInspectCommand, parseInspectOutput } = await import(
  "./station-folder-inspect"
);

registerStationFolderInspectIpc();

const inspect = (slug: string) =>
  handlers.get("git:inspect-existing")!(null, slug) as Promise<{
    ok: boolean;
    kind?: string;
    origin?: string | null;
    error?: string;
  }>;

const reply = (stdout: string, code = 0) => (call: SpawnCall) => {
  call.proc.stdout.emit("data", Buffer.from(stdout, "utf8"));
  call.proc.emit("exit", code);
};

beforeEach(() => {
  spawned.length = 0;
  onSpawn = () => {};
});

describe("buildInspectCommand", () => {
  it("quotes the target and contains no mutating command", () => {
    const cmd = buildInspectCommand(`${STATION_ROOT}/demo`);
    expect(cmd).toContain(`'${STATION_ROOT}/demo'`);
    expect(cmd).not.toMatch(/\b(rm|mkdir|mv|git (clone|pull|fetch|init|remote set-url))\b/);
  });
});

describe("parseInspectOutput", () => {
  it("reads a git repo with an origin", () => {
    expect(parseInspectOutput("reck-folder:repo\ngit@github.com:a/b.git\n")).toEqual({
      kind: "repo",
      origin: "git@github.com:a/b.git",
    });
  });

  it("reads a git repo without an origin", () => {
    expect(parseInspectOutput("reck-folder:repo\n")).toEqual({ kind: "repo", origin: null });
  });

  it("reads a plain folder", () => {
    expect(parseInspectOutput("reck-folder:plain\n")).toEqual({ kind: "plain", origin: null });
  });

  it("reads something that is not a real directory", () => {
    expect(parseInspectOutput("reck-folder:not-a-directory\n")).toEqual({
      kind: "not-a-directory",
      origin: null,
    });
  });

  it("masks credentials embedded in the origin", () => {
    expect(parseInspectOutput("reck-folder:repo\nhttps://ghp_secret@github.com/a/b\n")).toEqual({
      kind: "repo",
      origin: "https://***@github.com/a/b",
    });
  });

  it("ignores shell startup chatter before the answer", () => {
    expect(parseInspectOutput("Welcome to the station!\nreck-folder:repo\ngit@h:a/b\n")).toEqual({
      kind: "repo",
      origin: "git@h:a/b",
    });
  });

  it("returns null for output it does not recognise", () => {
    expect(parseInspectOutput("")).toBeNull();
    expect(parseInspectOutput("bash: something odd\n")).toBeNull();
  });
});

describe("git:inspect-existing", () => {
  it("rejects an invalid slug without spawning", async () => {
    const r = await inspect("../etc");
    expect(r.ok).toBe(false);
    expect(spawned.length).toBe(0);
  });

  it("runs one ssh command against the slug's station path", async () => {
    onSpawn = reply("reck-folder:repo\nhttps://github.com/a/demo.git\n");
    const r = await inspect("demo");
    expect(r).toEqual({ ok: true, kind: "repo", origin: "https://github.com/a/demo.git" });
    expect(spawned.length).toBe(1);
    expect(spawned[0].bin).toBe("ssh");
    expect(spawned[0].args[spawned[0].args.length - 1]).toContain(`'${STATION_ROOT}/demo'`);
  });

  it("reports an ssh failure instead of guessing", async () => {
    onSpawn = (call) => {
      call.proc.stderr.emit("data", Buffer.from("ssh: connect timed out", "utf8"));
      call.proc.emit("exit", 255);
    };
    const r = await inspect("demo");
    expect(r.ok).toBe(false);
    expect(r.error).toContain("timed out");
  });

  it("reports a spawn error", async () => {
    onSpawn = (call) => call.proc.emit("error", new Error("ENOENT ssh"));
    const r = await inspect("demo");
    expect(r).toEqual({ ok: false, error: "ENOENT ssh" });
  });
});
