// @vitest-environment node
//
// #300: a Mac build without VITE_RECK_STATION_ROOT boots to
// "Boot error: VITE_RECK_STATION_ROOT is required at build time" and
// cuts the Mac off from the station. These tests cover the three
// guards: the build refuses to start without the value, the installer
// refuses a bundle without it, and the boot check fails on a boot error.

import { describe, it, expect, beforeEach, afterEach } from "vitest";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn, spawnSync } from "node:child_process";
import { stationRootEnv } from "./station-root-env.mjs";
import { readAsar, checkRendererBundle, checkBuiltApp, expectedRoot } from "./built-app-check.mjs";
import { supportsBootCheck, parseBootLine, bootCheck, launchEnv } from "./boot-check.mjs";

const ROOT = "/home/someone/projects";

/** Write a minimal asar archive (the format electron uses) holding `files`. */
function writeAsar(file: string, files: Record<string, string>): void {
  type Node = { files?: Record<string, Node>; size?: number; offset?: string };
  const tree: Node = { files: {} };
  const bodies: Buffer[] = [];
  let offset = 0;
  for (const [rel, text] of Object.entries(files)) {
    const parts = rel.split("/");
    let dir = tree;
    for (const p of parts.slice(0, -1)) {
      dir.files![p] ??= { files: {} };
      dir = dir.files![p];
    }
    const body = Buffer.from(text, "utf8");
    dir.files![parts[parts.length - 1]] = { size: body.length, offset: String(offset) };
    bodies.push(body);
    offset += body.length;
  }
  const json = Buffer.from(JSON.stringify(tree), "utf8");
  const padded = Math.ceil(json.length / 4) * 4;
  const header = Buffer.alloc(16 + padded);
  header.writeUInt32LE(4, 0);
  header.writeUInt32LE(8 + padded, 4);
  header.writeUInt32LE(4 + padded, 8);
  header.writeUInt32LE(json.length, 12);
  json.copy(header, 16);
  fs.writeFileSync(file, Buffer.concat([header, ...bodies]));
}

/** A fake `<name>.app` whose app.asar holds the given renderer boot chunk. */
function fakeApp(dir: string, bootChunk: string): string {
  const app = path.join(dir, "Reck Connect Satellite.app");
  const res = path.join(app, "Contents", "Resources");
  fs.mkdirSync(res, { recursive: true });
  writeAsar(path.join(res, "app.asar"), {
    "package.json": "{}",
    "dist/renderer/index.html": "<html></html>",
    "dist/renderer/assets/boot-abc123.js": bootChunk,
    "dist/renderer/assets/other-def456.js": "console.log(1)",
  });
  return app;
}

const GOOD = `const Sp={BASE_URL:"./",PROD:!0,VITE_RECK_STATION_ROOT:"${ROOT}"};function x(){}`;
const BAD = `const Sp={BASE_URL:"./",PROD:!0};function r(e){const v=Sp[e];if(!v)throw new Error(\`\${e} is required at build time (Vite env)\`);return v}`;

describe("stationRootEnv (vite build)", () => {
  it("keeps a VITE_RECK_STATION_ROOT that is set", () => {
    expect(stationRootEnv({ VITE_RECK_STATION_ROOT: ROOT })).toEqual({ VITE_RECK_STATION_ROOT: ROOT });
  });

  it("copies RECK_STATION_ROOT from satellite.env into the VITE_ name", () => {
    expect(stationRootEnv({ RECK_STATION_ROOT: ROOT })).toEqual({ VITE_RECK_STATION_ROOT: ROOT });
  });

  it("refuses to build without either, and says how to fix it", () => {
    expect(() => stationRootEnv({})).toThrow(/satellite\.env|build-app\.sh/);
  });

  it("refuses an empty value", () => {
    expect(() => stationRootEnv({ RECK_STATION_ROOT: "  " })).toThrow();
  });
});

describe("built app check (installer)", () => {
  let dir: string;
  beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), "reck-guard-"));
  });
  afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

  it("reads files back out of an asar archive", () => {
    const a = path.join(dir, "a.asar");
    writeAsar(a, { "x/y.txt": "hello", "z.txt": "world" });
    const files = readAsar(a);
    expect(files.get("x/y.txt")?.toString()).toBe("hello");
    expect(files.get("z.txt")?.toString()).toBe("world");
  });

  it("accepts a renderer with the station root compiled in", () => {
    expect(checkRendererBundle([{ name: "boot-abc.js", text: GOOD }], ROOT)).toEqual({ ok: true });
  });

  it("refuses a renderer where the value is missing", () => {
    const r = checkRendererBundle([{ name: "boot-abc.js", text: BAD }], ROOT);
    expect(r.ok).toBe(false);
    expect(r.reason).toMatch(/VITE_RECK_STATION_ROOT/);
  });

  it("refuses a renderer built for another station root", () => {
    const r = checkRendererBundle([{ name: "boot-abc.js", text: GOOD }], "/other/root");
    expect(r.ok).toBe(false);
    expect(r.reason).toMatch(/other station root|not compiled in/);
  });

  it("reads the station root from satellite.env, quotes and comments stripped", () => {
    const env = path.join(dir, "satellite.env");
    fs.writeFileSync(env, `# comment\nexport RECK_STATION_ROOT="${ROOT}"   # the station\nSTATION_HOST=x\n`);
    expect(expectedRoot({ RECK_SATELLITE_ENV: env })).toBe(ROOT);
  });

  it("accepts a good build even if the error text survives somewhere", () => {
    const both = GOOD + ';const m="x is required at build time"';
    expect(checkRendererBundle([{ name: "boot-abc.js", text: both }], ROOT)).toEqual({ ok: true });
  });

  it("checks a whole .app: good and bad", () => {
    expect(checkBuiltApp(fakeApp(path.join(dir, "g"), GOOD), ROOT).ok).toBe(true);
    expect(checkBuiltApp(fakeApp(path.join(dir, "b"), BAD), ROOT).ok).toBe(false);
  });

  it("refuses a path that is not a built app", () => {
    const r = checkBuiltApp(path.join(dir, "nothing.app"), ROOT);
    expect(r.ok).toBe(false);
    expect(r.reason).toMatch(/app\.asar/);
  });
});

describe("boot check script", () => {
  it("parses the app's verdict line", () => {
    expect(parseBootLine('noise\nRECK_BOOT_CHECK {"ok":true}\n')).toEqual({ ok: true });
    expect(parseBootLine('RECK_BOOT_CHECK {"ok":false,"reason":"Boot error: x"}')).toEqual({ ok: false, reason: "Boot error: x" });
    expect(parseBootLine("nothing here")).toBeNull();
    expect(parseBootLine("RECK_BOOT_CHECK {broken").ok).toBe(false);
  });

  it("knows whether a build has the boot-check mode", () => {
    expect(supportsBootCheck(new Map([["dist/main/main.js", Buffer.from('if(e.RECK_BOOT_CHECK==="1")')]]))).toBe(true);
    expect(supportsBootCheck(new Map([["dist/main/main.js", Buffer.from("app.setName(x)")]]))).toBe(false);
    expect(supportsBootCheck(new Map())).toBe(false);
  });

  it("starts the app with the environment its Info.plist gives it (as macOS does)", () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "reck-guard-"));
    try {
      const app = fakeApp(dir, GOOD);
      const plist = path.join(app, "Contents", "Info.plist");
      fs.writeFileSync(plist, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>LSEnvironment</key><dict><key>RECK_STATION_ROOT</key><string>${ROOT}</string></dict></dict></plist>`);
      expect(launchEnv(app)).toEqual({ RECK_STATION_ROOT: ROOT });
      fs.writeFileSync(plist, `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict></dict></plist>`);
      expect(launchEnv(app)).toEqual({});
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });

  it("refuses to start a build without the mode, since it would use the real app data", async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "reck-guard-"));
    try {
      const r = await bootCheck(fakeApp(dir, GOOD));
      expect(r.ok).toBe(false);
      expect(!r.ok && r.reason).toMatch(/real app data/);
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe("ops/install-mac-app.sh", () => {
  let dir: string;
  beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), "reck-install-"));
  });
  afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

  const script = path.resolve(__dirname, "..", "..", "ops", "install-mac-app.sh");

  function run(app: string, extra: Record<string, string> = {}) {
    const dest = path.join(dir, "Applications");
    fs.mkdirSync(dest, { recursive: true });
    fs.writeFileSync(path.join(dest, "marker"), "installed app stays");
    const daemonDir = path.join(dir, "bin");
    fs.mkdirSync(daemonDir, { recursive: true });
    fs.writeFileSync(path.join(daemonDir, "reck-stationd"), "old daemon");
    const newDaemon = path.join(dir, "reck-stationd.new");
    fs.writeFileSync(newDaemon, "new daemon", { mode: 0o755 });
    const r = spawnSync("bash", [script, app, newDaemon], {
      encoding: "utf8",
      env: {
        ...process.env,
        RECK_STATION_ROOT: ROOT,
        RECK_INSTALL_APPS_DIR: dest,
        RECK_INSTALL_DAEMON: path.join(daemonDir, "reck-stationd"),
        RECK_INSTALL_LOG: path.join(dir, "install.log"),
        RECK_INSTALL_SKIP_BOOT_CHECK: "1",
        RECK_INSTALL_NO_WAIT: "1",
        ...extra,
      },
    });
    return { r, dest, daemon: path.join(daemonDir, "reck-stationd"), log: path.join(dir, "install.log") };
  }

  it("refuses a build without the station root and installs nothing", () => {
    const { r, dest, daemon, log } = run(fakeApp(path.join(dir, "b"), BAD));
    expect(r.status).not.toBe(0);
    expect(fs.readdirSync(dest)).toEqual(["marker"]);
    expect(fs.readFileSync(daemon, "utf8")).toBe("old daemon");
    expect(fs.readFileSync(log, "utf8")).toMatch(/refused/i);
  });

  it("refuses when satellite.env gives no station root to check against", () => {
    const { r, dest } = run(fakeApp(path.join(dir, "g"), GOOD), { RECK_STATION_ROOT: "", RECK_SATELLITE_ENV: path.join(dir, "none.env") });
    expect(r.status).not.toBe(0);
    expect(fs.readdirSync(dest)).toEqual(["marker"]);
  });

  it("leaves the installed app and daemon alone when the new app can't be copied in", () => {
    const dest = path.join(dir, "Applications");
    const old = path.join(dest, "Reck Connect Satellite.app");
    fs.mkdirSync(old, { recursive: true });
    fs.writeFileSync(path.join(old, "old-marker"), "old app");
    fs.chmodSync(dest, 0o555); // nothing can be created in Applications
    try {
      const daemonDir = path.join(dir, "bin");
      fs.mkdirSync(daemonDir, { recursive: true });
      fs.writeFileSync(path.join(daemonDir, "reck-stationd"), "old daemon");
      const newDaemon = path.join(dir, "reck-stationd.new");
      fs.writeFileSync(newDaemon, "new daemon", { mode: 0o755 });
      const r = spawnSync("bash", [script, fakeApp(path.join(dir, "g"), GOOD), newDaemon], {
        encoding: "utf8",
        env: {
          ...process.env,
          RECK_STATION_ROOT: ROOT,
          RECK_INSTALL_APPS_DIR: dest,
          RECK_INSTALL_DAEMON: path.join(daemonDir, "reck-stationd"),
          RECK_INSTALL_LOG: path.join(dir, "install.log"),
          RECK_INSTALL_BACKUP_DIR: path.join(dir, "bk"),
          RECK_INSTALL_SKIP_BOOT_CHECK: "1",
          RECK_INSTALL_NO_WAIT: "1",
          RECK_INSTALL_NO_OPEN: "1",
        },
      });
      expect(r.status).not.toBe(0);
      expect(fs.readFileSync(path.join(old, "old-marker"), "utf8")).toBe("old app");
      expect(fs.readFileSync(path.join(daemonDir, "reck-stationd"), "utf8")).toBe("old daemon");
      expect(fs.readdirSync(daemonDir)).toEqual(["reck-stationd"]);
    } finally {
      fs.chmodSync(dest, 0o755);
    }
  });

  it.skipIf(process.platform !== "darwin")("won't install next to the app running under another brand", async () => {
    const other = path.join(fs.realpathSync(dir), "Applications", "Other Brand.app", "Contents");
    fs.mkdirSync(path.join(other, "MacOS"), { recursive: true });
    fs.mkdirSync(path.join(other, "Resources"));
    fs.writeFileSync(path.join(other, "Resources", "app.asar"), '{"name": "reck-connect-satellite"}');
    const bin = path.join(other, "MacOS", "Other Brand");
    fs.copyFileSync(process.execPath, bin);
    fs.chmodSync(bin, 0o755);
    const child = spawn(bin, ["-e", "setTimeout(() => {}, 30000)"], { stdio: "ignore" });
    try {
      await new Promise((ok, fail) => child.once("spawn", ok).once("error", fail));
      const extra = { RECK_INSTALL_NO_WAIT: "", RECK_INSTALL_WAIT_SECS: "1", RECK_INSTALL_NO_OPEN: "1", RECK_INSTALL_APPS_DIR: path.join(fs.realpathSync(dir), "Applications") };
      const { r, dest, daemon } = run(fakeApp(path.join(dir, "g"), GOOD), extra);
      expect(r.stderr).toMatch(/other name/);
      expect(r.status).not.toBe(0);
      expect(fs.readdirSync(dest).sort()).toEqual(["Other Brand.app", "marker"]);
      expect(fs.readFileSync(daemon, "utf8")).toBe("old daemon");
    } finally {
      child.kill("SIGKILL");
    }
  });

  it("refuses a path that isn't an .app bundle", () => {
    const notApp = path.join(dir, "folder");
    fs.mkdirSync(notApp);
    const { r, dest } = run(notApp);
    expect(r.status).not.toBe(0);
    expect(fs.readdirSync(dest)).toEqual(["marker"]);
  });

  it("replaces an installed app and leaves no staging copies behind", () => {
    const dest = path.join(dir, "Applications");
    fs.mkdirSync(path.join(dest, "Reck Connect Satellite.app"), { recursive: true });
    fs.writeFileSync(path.join(dest, "Reck Connect Satellite.app", "old-marker"), "old");
    const { r } = run(fakeApp(path.join(dir, "g"), GOOD), { RECK_INSTALL_NO_OPEN: "1", RECK_INSTALL_BACKUP_DIR: path.join(dir, "bk") });
    expect(r.status).toBe(0);
    expect(fs.readdirSync(dest).sort()).toEqual(["Reck Connect Satellite.app", "marker"]);
    expect(fs.existsSync(path.join(dest, "Reck Connect Satellite.app", "old-marker"))).toBe(false);
    expect(fs.readdirSync(path.join(dir, "bk"))).toHaveLength(1);
  });

  it("installs a good build and keeps the old daemon as a backup", () => {
    const { r, dest, daemon } = run(fakeApp(path.join(dir, "g"), GOOD), { RECK_INSTALL_NO_OPEN: "1" });
    expect(r.stderr + r.stdout).toBe("");
    expect(r.status).toBe(0);
    expect(fs.existsSync(path.join(dest, "Reck Connect Satellite.app", "Contents", "Resources", "app.asar"))).toBe(true);
    expect(fs.readFileSync(daemon, "utf8")).toBe("new daemon");
    const backups = fs.readdirSync(path.dirname(daemon)).filter((f) => f.startsWith("reck-stationd.bak-"));
    expect(backups).toHaveLength(1);
  });
});
