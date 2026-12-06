#!/usr/bin/env node
// boot-check.mjs — start a built app once, on its own, and check that it
// boots (#300).
//
//   node scripts/boot-check.mjs "<path>/Reck Connect Satellite.app"
//
// Runs the app's binary with RECK_BOOT_CHECK=1, an empty HOME and a fresh
// --user-data-dir. In that mode (main/boot-check-mode.ts) the app opens its
// window, waits for the renderer to boot or show "Boot error: …", prints
// `RECK_BOOT_CHECK {"ok":…}` and exits; it never starts the local daemon
// and never touches the real app's data. A build without that mode (older
// than #300) is refused rather than started: starting one reads and writes
// the real settings. Exit 0 when the app booted, 1 with the reason on stderr.

import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn, execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { readAsar } from "./built-app-check.mjs";

const LINE = "RECK_BOOT_CHECK ";
const LIMIT_MS = 60_000;

/** @param {Map<string, Buffer>} files the app.asar contents */
export function supportsBootCheck(files) {
  const main = files.get("dist/main/main.js");
  return !!main && main.toString("utf8").includes("RECK_BOOT_CHECK");
}

/**
 * @param {string} stdout everything the app printed
 * @returns {{ ok: true } | { ok: false, reason: string } | null}
 */
export function parseBootLine(stdout) {
  const line = stdout.split("\n").find((l) => l.startsWith(LINE));
  if (!line) return null;
  try {
    const r = JSON.parse(line.slice(LINE.length));
    if (r && r.ok === true) return { ok: true };
    return { ok: false, reason: String(r?.reason ?? "no reason given") };
  } catch {
    return { ok: false, reason: `unreadable boot-check line: ${line}` };
  }
}

/**
 * The environment macOS gives the app from its Info.plist LSEnvironment
 * (after-pack.js bakes RECK_STATION_ROOT there). Started directly, the
 * binary doesn't get it, so the boot check passes it on itself.
 * @param {string} appPath
 * @returns {Record<string, string>}
 */
export function launchEnv(appPath) {
  const plist = path.join(appPath, "Contents", "Info.plist");
  try {
    const json = execFileSync("plutil", ["-extract", "LSEnvironment", "json", "-o", "-", plist], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    });
    const env = JSON.parse(json);
    return Object.fromEntries(Object.entries(env).filter(([, v]) => typeof v === "string"));
  } catch {
    return {};
  }
}

/** @param {string} appPath */
export async function bootCheck(appPath) {
  const asar = path.join(appPath, "Contents", "Resources", "app.asar");
  if (!fs.existsSync(asar)) return { ok: false, reason: `no app.asar in ${appPath}` };
  if (!supportsBootCheck(readAsar(asar))) {
    return { ok: false, reason: "this build has no boot-check mode (older than #300); not starting it, since it would use the real app data" };
  }
  const name = path.basename(appPath, ".app");
  const exe = path.join(appPath, "Contents", "MacOS", name);
  if (!fs.existsSync(exe)) return { ok: false, reason: `no app binary at ${exe}` };

  const home = fs.mkdtempSync(path.join(os.tmpdir(), "reck-boot-home-"));
  const userData = fs.mkdtempSync(path.join(os.tmpdir(), "reck-boot-userdata-"));
  const env = { ...process.env, ...launchEnv(appPath), HOME: home, RECK_BOOT_CHECK: "1" };
  for (const k of ["VITE_DEV_SERVER_URL", "NODE_ENV", "ELECTRON_RUN_AS_NODE", "NODE_OPTIONS"]) delete env[k];
  try {
    return await new Promise((resolve) => {
      const child = spawn(exe, [`--user-data-dir=${userData}`, "--use-mock-keychain"], { env, stdio: ["ignore", "pipe", "pipe"] });
      let out = "";
      child.stdout.on("data", (d) => (out += d));
      child.stderr.on("data", () => {});
      const timer = setTimeout(() => {
        child.kill("SIGKILL");
        resolve({ ok: false, reason: `no answer within ${LIMIT_MS / 1000} s` });
      }, LIMIT_MS);
      child.on("error", (e) => {
        clearTimeout(timer);
        resolve({ ok: false, reason: e.message });
      });
      // "close", not "exit": the verdict line may still be in the pipe at exit.
      child.on("close", (code) => {
        clearTimeout(timer);
        resolve(parseBootLine(out) ?? { ok: false, reason: `the app exited (code ${code}) without a verdict` });
      });
    });
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
    fs.rmSync(userData, { recursive: true, force: true });
  }
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) {
  const appPath = process.argv[2];
  if (!appPath) {
    console.error("usage: boot-check.mjs <path to .app>");
    process.exit(2);
  }
  bootCheck(path.resolve(appPath)).then((v) => {
    if (!v.ok) {
      console.error(`refused: the built app did not boot: ${v.reason}`);
      process.exit(1);
    }
  });
}
