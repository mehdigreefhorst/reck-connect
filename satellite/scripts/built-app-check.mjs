#!/usr/bin/env node
// built-app-check.mjs — refuse a built app whose renderer lacks the
// station root (#300).
//
//   node scripts/built-app-check.mjs "<path>/Reck Connect Satellite.app"
//
// Reads the renderer chunks out of Contents/Resources/app.asar and checks
// that VITE_RECK_STATION_ROOT is compiled in with this Mac's value
// (RECK_STATION_ROOT from the environment or ~/.config/reck/satellite.env).
// Exit 0 when the build is fine, 1 with the reason on stderr otherwise.

import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

/**
 * Read every file in an asar archive. The format: an 8-byte pickle
 * holding the header size, then a pickle holding the JSON index, then
 * the file bodies; each index entry gives its body's offset and size.
 * @param {string} file
 * @returns {Map<string, Buffer>}
 */
export function readAsar(file) {
  const buf = fs.readFileSync(file);
  const headerSize = buf.readUInt32LE(4);
  const jsonLen = buf.readUInt32LE(12);
  const index = JSON.parse(buf.subarray(16, 16 + jsonLen).toString("utf8"));
  const base = 8 + headerSize;
  const out = new Map();
  const walk = (node, prefix) => {
    for (const [name, entry] of Object.entries(node.files ?? {})) {
      const rel = prefix ? `${prefix}/${name}` : name;
      if (entry.files) walk(entry, rel);
      else if (!entry.unpacked && entry.offset !== undefined) {
        const start = base + Number(entry.offset);
        out.set(rel, buf.subarray(start, start + entry.size));
      }
    }
  };
  walk(index, "");
  return out;
}

/**
 * @param {{ name: string, text: string }[]} chunks renderer JS files
 * @param {string} root the station root this Mac expects
 * @returns {{ ok: true } | { ok: false, reason: string }}
 */
export function checkRendererBundle(chunks, root) {
  if (chunks.some((c) => c.text.includes(`VITE_RECK_STATION_ROOT:${JSON.stringify(root)}`))) return { ok: true };
  // Not there: say why as precisely as the bundle allows.
  const missing = chunks.find((c) => c.text.includes("is required at build time"));
  if (missing) {
    return {
      ok: false,
      reason: `the renderer (${missing.name}) was built without VITE_RECK_STATION_ROOT: the app would boot to an error`,
    };
  }
  if (!chunks.some((c) => c.text.includes("VITE_RECK_STATION_ROOT"))) {
    return { ok: false, reason: "VITE_RECK_STATION_ROOT is not compiled into the renderer" };
  }
  return {
    ok: false,
    reason: "the renderer was built for another station root than this Mac's satellite.env (or it is not compiled in)",
  };
}

/**
 * @param {string} appPath path to the built `.app`
 * @param {string} root
 */
export function checkBuiltApp(appPath, root) {
  const asar = path.join(appPath, "Contents", "Resources", "app.asar");
  if (!fs.existsSync(asar)) return { ok: false, reason: `no app.asar in ${appPath}` };
  let files;
  try {
    files = readAsar(asar);
  } catch (e) {
    return { ok: false, reason: `app.asar could not be read: ${e.message}` };
  }
  const chunks = [...files]
    .filter(([rel]) => rel.startsWith("dist/renderer/") && rel.endsWith(".js"))
    .map(([rel, body]) => ({ name: path.basename(rel), text: body.toString("utf8") }));
  if (chunks.length === 0) return { ok: false, reason: "no renderer scripts in app.asar" };
  return checkRendererBundle(chunks, root);
}

/** RECK_STATION_ROOT from the environment, else from satellite.env. */
export function expectedRoot(env = process.env) {
  if (env.RECK_STATION_ROOT?.trim()) return env.RECK_STATION_ROOT.trim();
  const file = env.RECK_SATELLITE_ENV || path.join(os.homedir(), ".config", "reck", "satellite.env");
  if (!fs.existsSync(file)) return "";
  const line = fs
    .readFileSync(file, "utf8")
    .split("\n")
    .map((l) => l.replace(/^\s*export\s+/, "").trim())
    .find((l) => l.startsWith("RECK_STATION_ROOT="));
  if (!line) return "";
  let v = line.slice("RECK_STATION_ROOT=".length).trim();
  const q = v.match(/^(["'])(.*?)\1/);
  v = q ? q[2] : v.replace(/\s+#.*$/, "");
  return v.trim();
}

if (process.argv[1] && fileURLToPath(import.meta.url) === path.resolve(process.argv[1])) {
  const appPath = process.argv[2];
  if (!appPath) {
    console.error("usage: built-app-check.mjs <path to .app>");
    process.exit(2);
  }
  const root = expectedRoot();
  if (!root) {
    console.error("refused: no RECK_STATION_ROOT in the environment or in satellite.env to check the build against");
    process.exit(1);
  }
  const r = checkBuiltApp(appPath, root);
  if (!r.ok) {
    console.error(`refused: ${r.reason}`);
    process.exit(1);
  }
}
