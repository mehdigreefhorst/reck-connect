// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { COLOR_VARS, brandHtml, brandStyle, loadBrand, shownBrand, splashHead } from "./brand.cjs";
import { readBrand } from "../main/brand";

const SATELLITE = path.resolve(__dirname, "..");
const OTHER = {
  productName: "Acme Deck",
  name: "Acme Deck",
  shortName: "Acme",
  wordmark: ["Acme"],
  edition: "",
  maker: "",
  copyright: "© 2026 Acme",
  appId: "com.acme.deck",
  icon: "acme.icns",
  logo: "",
  colors: Object.fromEntries(Object.keys(COLOR_VARS).map((k) => [k, "#0a0b0c"])),
};

describe("brand", () => {
  let dir: string;
  beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), "reck-brand-"));
    fs.writeFileSync(path.join(dir, "acme.icns"), "");
  });
  afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

  const write = (b: object): string => {
    const f = path.join(dir, "acme.json");
    fs.writeFileSync(f, JSON.stringify(b));
    return f;
  };

  it("is today's brand when nothing is chosen", () => {
    for (const env of [{}, { RECK_BRAND: "" }, { RECK_BRAND: "reck" }]) {
      const b = loadBrand(env);
      expect(b.productName).toBe("Reck Connect Satellite");
      expect(b.appId).toBe("com.reckonlabs.reckconnect.satellite");
      expect(fs.existsSync(b.icon)).toBe(true);
    }
  });

  it("reads a brand from outside the repository, its icon next to it", () => {
    const b = loadBrand({ RECK_BRAND: write(OTHER) });
    expect(b.productName).toBe("Acme Deck");
    expect(b.icon).toBe(path.join(dir, "acme.icns"));
    expect(shownBrand(b)).not.toHaveProperty("icon");
  });

  it("refuses an unknown brand and one it can't use", () => {
    expect(() => loadBrand({ RECK_BRAND: "nope" })).toThrow(/can't be read/);
    expect(() => loadBrand({ RECK_BRAND: "../x" })).toThrow(/RECK_BRAND/);
    expect(() => loadBrand({ RECK_BRAND: "brands/reck.json" })).toThrow(/full path/);
    for (const bad of [
      { name: "" },
      { name: "<b>x</b>" },
      { productName: "../../evil" },
      { productName: undefined },
      { productName: "Acme (Pro)" },
      { appId: "acme" },
      { wordmark: [] },
      { wordmark: ["a", "b", "c"] },
      { icon: "missing.icns" },
      { logo: "missing.svg" },
      { logo: "logo.png" },
      { colors: undefined },
      { colors: { ...OTHER.colors, accent: "red;}" } },
      { colors: { ...OTHER.colors, acent: "#000000" } },
    ]) {
      expect(() => loadBrand({ RECK_BRAND: write({ ...OTHER, ...bad }) }), JSON.stringify(bad)).toThrow(/brand/);
    }
  });

  it("shows one word and no maker line when that is the brand", () => {
    const head = splashHead(OTHER);
    expect(head).toContain("<span>Acme</span>");
    expect(head).not.toContain("by ");
    const reck = splashHead(loadBrand({}));
    expect(reck).toContain("by Reckon Labs");
    expect(reck).toMatch(/<span>Reck<\/span>.*boot-splash-dot.*<span>Connect<\/span>/);
  });

  it("shows the brand's logo instead of the dot", () => {
    fs.writeFileSync(path.join(dir, "acme.svg"), "<svg xmlns='http://www.w3.org/2000/svg'/>");
    const b = loadBrand({ RECK_BRAND: write({ ...OTHER, logo: "acme.svg" }) });
    expect(splashHead(b)).toContain('<img class="brand-logo" src="data:image/svg+xml;base64,');
    expect(splashHead(b)).not.toContain("boot-splash-dot");
  });

  it("sets every colour, also in the form rgba() needs", () => {
    const css = brandStyle({ ...OTHER, colors: { ...OTHER.colors, accent: "#0010ff" } });
    for (const v of Object.values(COLOR_VARS)) expect(css).toContain(`${v}:#`);
    expect(css).toContain("--claude-orange:#0010ff");
    expect(css).toContain("--claude-orange-rgb:0, 16, 255");
  });

  it("has the default brand's colours in the style sheet, and only there", () => {
    const css = fs.readFileSync(path.join(SATELLITE, "renderer/src/styles.css"), "utf8");
    const b = loadBrand({});
    const [, vars] = brandStyle(b).match(/\{(.*)\}/)!;
    const root = css.slice(css.indexOf(":root {"), css.indexOf("}", css.indexOf(":root {")));
    for (const v of vars.split(";")) expect(root).toContain(`${v.replace(":", ": ")};`);
    const rest = css.replace(root, "");
    for (const hex of [b.colors.accent, b.colors.accentGlow, b.colors.background, b.colors.darkBackground]) expect(rest).not.toContain(hex);
    expect(rest).not.toMatch(/rgba\((212, ?104, ?58|232, ?135, ?92)/);
  });

  it("fills every mark in the html files", () => {
    const b = loadBrand({ RECK_BRAND: write(OTHER) });
    const pages = fs.readdirSync(path.join(SATELLITE, "renderer")).filter((f) => f.endsWith(".html"));
    expect(pages).toEqual(expect.arrayContaining(["index.html", "popout.html", "file-viewer.html"]));
    for (const f of pages) {
      const source = fs.readFileSync(path.join(SATELLITE, "renderer", f), "utf8");
      const html = brandHtml(source, b);
      expect(html, f).not.toMatch(/%BRAND_|Reck/);
      if (source.includes("%BRAND_")) expect(html, f).toContain("Acme");
    }
  });

  it("gives the main process the brand build:main wrote", () => {
    fs.mkdirSync(path.join(dir, "main"));
    fs.writeFileSync(path.join(dir, "brand.json"), JSON.stringify(OTHER));
    expect(readBrand(path.join(dir, "main")).productName).toBe("Acme Deck");
  });

  it("prints a field for the build script, and fails on a bad brand", () => {
    const run = (env: Record<string, string>) =>
      spawnSync(process.execPath, [path.join(SATELLITE, "scripts", "brand.cjs"), "get", "productName"], { encoding: "utf8", env: { ...process.env, ...env } });
    expect(run({ RECK_BRAND: write(OTHER) }).stdout.trim()).toBe("Acme Deck");
    expect(run({ RECK_BRAND: "nope" }).status).toBe(1);
  });

  it("packages under the chosen name, and keeps the name the settings are stored under", () => {
    const r = spawnSync(process.execPath, ["-p", "JSON.stringify(require('./electron-builder.config.cjs'))"], {
      cwd: SATELLITE,
      encoding: "utf8",
      env: { ...process.env, RECK_BRAND: write(OTHER) },
    });
    const c = JSON.parse(r.stdout);
    expect(c).toMatchObject({ appId: "com.acme.deck", productName: "Acme Deck" });
    expect(c.extraMetadata).not.toHaveProperty("name");
    expect(JSON.parse(fs.readFileSync(path.join(SATELLITE, "package.json"), "utf8")).name).toBe("reck-connect-satellite");
    expect(fs.readFileSync(path.join(SATELLITE, "main", "main.ts"), "utf8")).toContain('app.setName("reck-connect-satellite")');
  });

  it("leaves no brand text in the app's own code", () => {
    const bad: string[] = [];
    const walk = (d: string) => {
      for (const e of fs.readdirSync(d, { withFileTypes: true })) {
        const p = path.join(d, e.name);
        if (e.isDirectory()) walk(p);
        else if (e.name.endsWith(".ts") && !e.name.endsWith(".test.ts") && e.name !== "tts-harness.ts") {
          fs.readFileSync(p, "utf8").split("\n").forEach((line, i) => {
            if (/^\s*(\/\/|\*|\/\*)/.test(line)) return;
            if (/\bReck\b|Reckon/.test(line.replace(/(^|\s)\/\/.*$/, ""))) bad.push(`${path.relative(SATELLITE, p)}:${i + 1}`);
          });
        }
      }
    };
    for (const d of ["main", "preload", "renderer/src"]) walk(path.join(SATELLITE, d));
    expect(bad).toEqual([]);
  });
});
